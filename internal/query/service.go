package query

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/yogel/db-access-gateway/internal/authz"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/target"
)

type Service struct {
	store    *control.Store
	registry *target.Registry
}

func NewService(store *control.Store, registry *target.Registry) *Service {
	return &Service{store: store, registry: registry}
}

type Table struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type Column struct {
	Name       string  `json:"name"`
	DataType   string  `json:"data_type"`
	ColumnType string  `json:"column_type"`
	Nullable   bool    `json:"nullable"`
	Key        string  `json:"key,omitempty"`
	Default    *string `json:"default,omitempty"`
	Extra      string  `json:"extra,omitempty"`
}

func (s *Service) VisibleResources(ctx context.Context, principal control.Principal) ([]control.Resource, error) {
	return s.store.VisibleResources(ctx, principal.ID)
}

func (s *Service) ListTables(ctx context.Context, principal control.Principal, resourceKey string) ([]Table, error) {
	resource, err := s.schemaResource(ctx, principal, resourceKey)
	if err != nil {
		return nil, err
	}
	db, err := s.registry.Get(ctx, resource)
	if err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, effectiveTimeout(resource.StatementTimeoutMS, nil))
	defer cancel()
	execution, err := target.StartExecution(queryCtx, db, resource, "")
	if err != nil {
		return nil, err
	}
	defer execution.Close()
	rows, err := execution.QueryContext(queryCtx, `SELECT TABLE_NAME, TABLE_TYPE FROM information_schema.TABLES
		WHERE TABLE_SCHEMA=? ORDER BY TABLE_NAME`, resource.DatabaseName)
	if err != nil {
		return nil, errors.New("schema query failed")
	}
	defer rows.Close()
	out := make([]Table, 0)
	for rows.Next() {
		var item Table
		if err := rows.Scan(&item.Name, &item.Type); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Service) DescribeTable(ctx context.Context, principal control.Principal, resourceKey, tableName string) (TableDescription, error) {
	if strings.TrimSpace(tableName) == "" {
		return TableDescription{}, errors.New("table is required")
	}
	resource, err := s.schemaResource(ctx, principal, resourceKey)
	if err != nil {
		return TableDescription{}, err
	}
	db, err := s.registry.Get(ctx, resource)
	if err != nil {
		return TableDescription{}, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, effectiveTimeout(resource.StatementTimeoutMS, nil))
	defer cancel()
	rules, err := s.store.MaskRules(queryCtx, resource.ID)
	if err != nil {
		return TableDescription{}, errors.New("masking policy unavailable")
	}
	execution, err := target.StartExecution(queryCtx, db, resource, "")
	if err != nil {
		return TableDescription{}, err
	}
	defer execution.Close()
	rows, err := execution.QueryContext(queryCtx, `SELECT c.COLUMN_NAME, c.DATA_TYPE, c.COLUMN_TYPE, c.IS_NULLABLE, c.COLUMN_KEY,
		c.COLUMN_DEFAULT, c.EXTRA, t.TABLE_TYPE FROM information_schema.COLUMNS c
		JOIN information_schema.TABLES t ON t.TABLE_SCHEMA=c.TABLE_SCHEMA AND t.TABLE_NAME=c.TABLE_NAME
		WHERE c.TABLE_SCHEMA=? AND c.TABLE_NAME=? ORDER BY c.ORDINAL_POSITION`,
		resource.DatabaseName, tableName)
	if err != nil {
		return TableDescription{}, errors.New("schema query failed")
	}
	defer rows.Close()
	out := make([]Column, 0)
	var tableType string
	for rows.Next() {
		var item Column
		var nullable string
		var defaultValue sql.NullString
		if err := rows.Scan(&item.Name, &item.DataType, &item.ColumnType, &nullable, &item.Key, &defaultValue, &item.Extra, &tableType); err != nil {
			return TableDescription{}, err
		}
		item.Nullable = nullable == "YES"
		if defaultValue.Valid {
			value := defaultValue.String
			for _, rule := range rules {
				if rule.TableName == tableName && strings.EqualFold(rule.ColumnName, item.Name) && rule.Mode != "plain" {
					value = "******"
					break
				}
			}
			item.Default = &value
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return TableDescription{}, err
	}
	if err := rows.Close(); err != nil {
		return TableDescription{}, err
	}
	// Views have columns but do not own indexes; SHOW INDEX only accepts base tables.
	if tableType != "BASE TABLE" {
		return TableDescription{Columns: out, Indexes: []Index{}}, nil
	}
	indexes, err := readIndexes(queryCtx, execution, resource.DatabaseName, tableName)
	if err != nil {
		return TableDescription{}, err
	}
	return TableDescription{Columns: out, Indexes: indexes}, nil
}

func (s *Service) schemaResource(ctx context.Context, principal control.Principal, resourceKey string) (control.Resource, error) {
	resource, err := s.store.GetResourceByKey(ctx, strings.TrimSpace(resourceKey))
	if err != nil {
		return control.Resource{}, errors.New("resource is not available")
	}
	_, err = s.authorize(ctx, principal, resource, authz.SchemaRead)
	return resource, err
}

// authorize re-reads the current user, resource version and grants, so callers
// can repeat it after a statement ran to detect policy changes.
func (s *Service) authorize(ctx context.Context, principal control.Principal, resource control.Resource, action authz.Action) (authz.Decision, error) {
	current, err := s.store.GetPrincipal(ctx, principal.ID)
	if err != nil || current.Status != "active" {
		return authz.Decision{}, errors.New("principal is disabled")
	}
	latest, err := s.store.GetResource(ctx, resource.ID)
	if err != nil || !latest.Enabled || latest.Version != resource.Version {
		return authz.Decision{}, errors.New("resource policy changed")
	}
	grants, err := s.store.EffectiveGrants(ctx, principal.ID, resource.ID)
	if err != nil {
		return authz.Decision{}, err
	}
	decision := authz.Evaluate(grants, action)
	if !decision.Allowed {
		return decision, errors.New("forbidden")
	}
	return decision, nil
}

func effectiveRows(resourceLimit uint32, grantLimit *uint32, requested uint32) uint32 {
	limit := resourceLimit
	if limit == 0 || limit > 1000 {
		limit = 1000
	}
	if grantLimit != nil && *grantLimit < limit {
		limit = *grantLimit
	}
	if requested > 0 && requested < limit {
		limit = requested
	}
	return limit
}

func effectiveTimeout(resourceMS uint32, grantMS *uint32) time.Duration {
	ms := resourceMS
	if ms == 0 || ms > 10000 {
		ms = 10000
	}
	if grantMS != nil && *grantMS < ms {
		ms = *grantMS
	}
	if ms < 100 {
		ms = 100
	}
	return time.Duration(ms) * time.Millisecond
}

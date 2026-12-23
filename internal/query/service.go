package query

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/yogel/db-access-gateway/internal/authz"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/masking"
	"github.com/yogel/db-access-gateway/internal/sqlrows"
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
	var tables []Table
	err := s.withSchema(ctx, principal, resourceKey, func(ctx context.Context, resource control.Resource, db *target.Execution) error {
		rows, err := db.QueryContext(ctx, `SELECT TABLE_NAME, TABLE_TYPE FROM information_schema.TABLES
			WHERE TABLE_SCHEMA=? ORDER BY TABLE_NAME`, resource.DatabaseName)
		if err != nil {
			return errors.New("schema query failed")
		}
		tables, err = sqlrows.Collect(rows, func(row sqlrows.Scanner) (t Table, err error) {
			err = row.Scan(&t.Name, &t.Type)
			return t, err
		})
		return err
	})
	return tables, err
}

func (s *Service) DescribeTable(ctx context.Context, principal control.Principal, resourceKey, tableName string) (TableDescription, error) {
	if strings.TrimSpace(tableName) == "" {
		return TableDescription{}, errors.New("table is required")
	}
	var out TableDescription
	err := s.withSchema(ctx, principal, resourceKey, func(ctx context.Context, resource control.Resource, db *target.Execution) error {
		rules, err := s.store.MaskRules(ctx, resource.ID)
		if err != nil {
			return errors.New("masking policy unavailable")
		}
		columns, tableType, err := readColumns(ctx, db, resource.DatabaseName, tableName)
		if err != nil {
			return err
		}
		for i := range columns {
			hideDefault(&columns[i], rules, tableName)
		}
		out = TableDescription{Columns: columns, Indexes: []Index{}}
		// Views have columns but do not own indexes; SHOW INDEX only accepts base tables.
		if tableType == "BASE TABLE" {
			out.Indexes, err = readIndexes(ctx, db, resource.DatabaseName, tableName)
		}
		return err
	})
	if err != nil {
		return TableDescription{}, err
	}
	return out, nil
}

// withSchema runs read on the target once the user is known to hold schema_read.
func (s *Service) withSchema(ctx context.Context, principal control.Principal, resourceKey string, read func(context.Context, control.Resource, *target.Execution) error) error {
	resource, err := s.store.GetResourceByKey(ctx, strings.TrimSpace(resourceKey))
	if err != nil {
		return errors.New("resource is not available")
	}
	if _, err := s.authorize(ctx, principal, resource, authz.SchemaRead); err != nil {
		return err
	}
	db, err := s.registry.Get(ctx, resource)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, effectiveTimeout(resource.StatementTimeoutMS, nil))
	defer cancel()
	execution, err := target.StartExecution(ctx, db, resource, "")
	if err != nil {
		return err
	}
	defer execution.Close()
	return read(ctx, resource, execution)
}

func readColumns(ctx context.Context, db masking.Queryer, database, table string) ([]Column, string, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.COLUMN_NAME, c.DATA_TYPE, c.COLUMN_TYPE, c.IS_NULLABLE = 'YES', c.COLUMN_KEY,
		c.COLUMN_DEFAULT, c.EXTRA, t.TABLE_TYPE FROM information_schema.COLUMNS c
		JOIN information_schema.TABLES t ON t.TABLE_SCHEMA=c.TABLE_SCHEMA AND t.TABLE_NAME=c.TABLE_NAME
		WHERE c.TABLE_SCHEMA=? AND c.TABLE_NAME=? ORDER BY c.ORDINAL_POSITION`, database, table)
	if err != nil {
		return nil, "", errors.New("schema query failed")
	}
	var tableType string
	columns, err := sqlrows.Collect(rows, func(row sqlrows.Scanner) (c Column, err error) {
		err = row.Scan(&c.Name, &c.DataType, &c.ColumnType, &c.Nullable, &c.Key, &c.Default, &c.Extra, &tableType)
		return c, err
	})
	return columns, tableType, err
}

// hideDefault masks a default value, which is data, on a sensitive column.
func hideDefault(column *Column, rules []control.MaskRule, table string) {
	if column.Default == nil {
		return
	}
	for _, rule := range rules {
		if rule.Masks() && rule.Matches(table, column.Name) {
			hidden := masking.Hidden
			column.Default = &hidden
			return
		}
	}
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
	if limit == 0 || limit > control.MaxRows {
		limit = control.MaxRows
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
	if ms == 0 || ms > control.MaxStatementTimeoutMS {
		ms = control.MaxStatementTimeoutMS
	}
	if grantMS != nil {
		ms = min(ms, *grantMS)
	}
	return time.Duration(max(ms, control.MinStatementTimeoutMS)) * time.Millisecond
}

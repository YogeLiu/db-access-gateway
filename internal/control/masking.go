package control

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	MaskPlain   = "plain"
	MaskPartial = "partial"
	MaskName    = "name"
	MaskContent = "content"
	MaskFull    = "full"

	maxMaskKeep = 64
)

var (
	ErrMaskMode   = errors.New("mode must be plain, partial, name, content or full")
	ErrMaskFormat = errors.New("prefix and suffix must be 0..64")
)

type MaskRule struct {
	ResourceID string `json:"resource_id"`
	TableName  string `json:"table_name"`
	ColumnName string `json:"column_name"`
	Mode       string `json:"mode"`
	KeepPrefix *int   `json:"keep_prefix,omitempty"`
	KeepSuffix *int   `json:"keep_suffix,omitempty"`
}

// Validate reports ErrMaskMode or ErrMaskFormat.
func (r MaskRule) Validate() error {
	switch r.Mode {
	case MaskPlain, MaskPartial, MaskName, MaskContent, MaskFull:
	default:
		return ErrMaskMode
	}
	for _, n := range []*int{r.KeepPrefix, r.KeepSuffix} {
		if n != nil && (*n < 0 || *n > maxMaskKeep) {
			return ErrMaskFormat
		}
	}
	return nil
}

func (r MaskRule) Matches(table, column string) bool {
	return r.TableName == table && strings.EqualFold(r.ColumnName, column)
}

// Masks reports whether the rule hides anything. An invalid mode counts as
// masking, so that a bad rule is rejected rather than ignored.
func (r MaskRule) Masks() bool { return r.Mode != MaskPlain }

func (s *Store) MaskRules(ctx context.Context, resourceID string) ([]MaskRule, error) {
	return queryAll(ctx, s.db, func(row scanner) (MaskRule, error) {
		var r MaskRule
		err := row.Scan(&r.ResourceID, &r.TableName, &r.ColumnName, &r.Mode, &r.KeepPrefix, &r.KeepSuffix)
		return r, err
	}, `SELECT resource_id, table_name, column_name, mode, keep_prefix, keep_suffix
		FROM masking_rules WHERE resource_id=? ORDER BY table_name, column_name`, resourceID)
}

// Updating the resource version invalidates in-flight reads using old policy.
func (s *Store) SaveMaskRule(ctx context.Context, rule MaskRule) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, "UPDATE database_resources SET version=version+1 WHERE id=?", rule.ResourceID)
	if err != nil {
		return err
	}
	count, _ := result.RowsAffected()
	if count != 1 {
		return sql.ErrNoRows
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO masking_rules(resource_id,table_name,column_name,mode,keep_prefix,keep_suffix) VALUES (?,?,?,?,COALESCE(?,1),COALESCE(?,1))
 ON DUPLICATE KEY UPDATE mode=VALUES(mode),keep_prefix=VALUES(keep_prefix),keep_suffix=VALUES(keep_suffix)`, rule.ResourceID, rule.TableName, rule.ColumnName, rule.Mode, rule.KeepPrefix, rule.KeepSuffix)
	if err != nil {
		return err
	}
	return tx.Commit()
}

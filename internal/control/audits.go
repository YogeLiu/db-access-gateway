package control

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/go-sql-driver/mysql"
)

func (s *Store) InsertAudit(ctx context.Context, e AuditEvent) (uint64, error) {
	result, err := s.db.ExecContext(ctx, `INSERT INTO audit_logs
		(request_id, principal_id, resource_id, tool, action, sql_fingerprint, sql_text, reason, outcome, row_count, duration_ms, error_code)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, e.RequestID, e.PrincipalID, e.ResourceID, e.Tool, e.Action,
		e.SQLFingerprint, e.SQLText, e.Reason, e.Outcome, e.RowCount, e.DurationMS, e.ErrorCode)
	if err != nil {
		return 0, err
	}
	auditID, err := result.LastInsertId()
	return uint64(auditID), err
}

func (s *Store) UpdateAudit(ctx context.Context, auditID uint64, e AuditEvent) error {
	_, err := s.db.ExecContext(ctx, `UPDATE audit_logs SET action=?, reason=?, outcome=?, row_count=?, duration_ms=?,
		error_code=?, truncated=?, truncation_reason=? WHERE id=?`, e.Action, e.Reason, e.Outcome, e.RowCount, e.DurationMS,
		e.ErrorCode, e.TruncationReason != "", e.TruncationReason, auditID)
	return err
}

// UpdateQuerySensitivity runs before execution so later failures keep the analysis.
func (s *Store) UpdateQuerySensitivity(ctx context.Context, auditID uint64, status string, refs []SensitiveColumn) error {
	if refs == nil {
		refs = []SensitiveColumn{}
	}
	data, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	// Bound audit size without presenting incomplete analysis as a negative result.
	if len(data) > 8192 {
		status, data = "unknown", []byte("[]")
	}
	_, err = s.db.ExecContext(ctx, `UPDATE audit_logs SET sensitivity_status=?, sensitive_columns=? WHERE id=?`, status, string(data), auditID)
	return err
}

// ListAudits pages backwards by ID. beforeID is an exclusive cursor; zero starts at the newest record.
func (s *Store) ListAudits(ctx context.Context, beforeID uint64, pageSize int) (AuditPage, error) {
	// Bound both pool waits and execution independently of the HTTP proxy timeout.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	where := ""
	args := []any{}
	if beforeID != 0 {
		where = "a.id < ? AND "
		args = append(args, beforeID)
	}
	args = append(args, pageSize+1)
	// Read newest IDs first. The covering request index keeps legacy duplicate
	// requests out of the result without grouping or sorting the entire history.
	items, err := queryAll(ctx, s.db, scanAudit, `SELECT /*+ MAX_EXECUTION_TIME(2000) */
		a.id, a.request_id, a.principal_id, p.username, a.resource_id, r.resource_key, a.tool, a.action,
		a.sql_fingerprint, a.sql_text, a.reason, a.outcome, a.row_count, a.duration_ms, a.error_code, a.created_at,
		a.sensitivity_status, a.sensitive_columns, a.truncated, a.truncation_reason
		FROM audit_logs a FORCE INDEX (PRIMARY)
		LEFT JOIN principals p ON p.id=a.principal_id
		LEFT JOIN database_resources r ON r.id=a.resource_id
		WHERE `+where+`NOT EXISTS (
			SELECT 1 FROM audit_logs newer FORCE INDEX (idx_audit_request)
			WHERE newer.request_id=a.request_id AND newer.id>a.id LIMIT 1
		)
		ORDER BY a.id DESC LIMIT ?`, args...)
	// MySQL can report the execution budget error before or while reading rows.
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 3024 {
		err = context.DeadlineExceeded
	}
	if err != nil {
		return AuditPage{}, err
	}
	page := AuditPage{Items: items, PageSize: pageSize}
	if len(items) > pageSize {
		page.Items = items[:pageSize]
		page.NextCursor = strconv.FormatUint(page.Items[pageSize-1].ID, 10)
	}
	return page, nil
}

func scanAudit(row scanner) (AuditLog, error) {
	var a AuditLog
	var sensitiveJSON string
	err := row.Scan(&a.ID, &a.RequestID, &a.PrincipalID, &a.Username, &a.ResourceID, &a.ResourceKey, &a.Tool, &a.Action,
		&a.SQLFingerprint, &a.SQLText, &a.Reason, &a.Outcome, &a.RowCount, &a.DurationMS, &a.ErrorCode, &a.CreatedAt,
		&a.SensitivityStatus, &sensitiveJSON, &a.Truncated, &a.TruncationReason)
	if err == nil && json.Unmarshal([]byte(sensitiveJSON), &a.SensitiveColumns) != nil {
		a.SensitivityStatus, a.SensitiveColumns = "unknown", []SensitiveColumn{}
	}
	return a, err
}

func (s *Store) InsertAdminAudit(ctx context.Context, requestID, action, objectType, objectID, outcome string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO admin_audit_logs(request_id, action, object_type, object_id, outcome) VALUES (?,?,?,?,?)`,
		requestID, action, objectType, objectID, outcome)
	return err
}

package query

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yogel/db-access-gateway/internal/authz"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/id"
	"github.com/yogel/db-access-gateway/internal/masking"
	"github.com/yogel/db-access-gateway/internal/sqlguard"
	"github.com/yogel/db-access-gateway/internal/target"
)

const maxResultBytes = 1 << 20

type Result struct {
	RequestID        string   `json:"request_id"`
	ResourceKey      string   `json:"resource_key"`
	Action           string   `json:"action"`
	Columns          []string `json:"columns,omitempty"`
	Rows             [][]any  `json:"rows,omitempty"`
	RowCount         int64    `json:"row_count"`
	AffectedRows     int64    `json:"affected_rows,omitempty"`
	TruncationReason string   `json:"truncation_reason,omitempty"`
	Truncated        bool     `json:"truncated"`
	DurationMS       int64    `json:"duration_ms"`
}

// request carries one audited query_sql call from admission to its final state.
type request struct {
	*Service
	principal control.Principal
	resource  control.Resource
	plan      sqlguard.Plan
	params    []any
	auditID   uint64
	audit     control.AuditEvent
	started   time.Time
}

// Execute audits the attempt before validating it, then runs it under the
// strictest matching limits. A result is returned only once it is audited.
func (s *Service) Execute(ctx context.Context, principal control.Principal, resourceKey, sqlText string, params []any, requestedRows uint32, reason string) (Result, error) {
	started := time.Now()
	resource, err := s.store.GetResourceByKey(ctx, strings.TrimSpace(resourceKey))
	if err != nil || !resource.Enabled {
		return Result{}, errors.New("resource is not available")
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(sqlText)))
	fingerprint := hex.EncodeToString(sum[:])
	r := &request{Service: s, principal: principal, resource: resource, params: params, started: started,
		audit: control.AuditEvent{RequestID: id.New(), PrincipalID: &principal.ID, ResourceID: &resource.ID,
			Tool: "query_sql", SQLFingerprint: &fingerprint, SQLText: optionalString(sqlText), Outcome: "RECEIVED"}}
	if r.auditID, err = s.store.InsertAudit(ctx, r.audit); err != nil {
		return Result{}, errors.New("audit store is unavailable")
	}
	if len([]rune(reason)) > 255 {
		return Result{}, r.fail("REJECTED", "invalid_reason", errors.New("reason must be at most 255 characters"))
	}
	r.audit.Reason = optionalString(reason)

	if r.plan, err = sqlguard.Inspect(sqlText, resource.DatabaseName); err != nil {
		return Result{}, r.fail("REJECTED", "sql_rejected", err)
	}
	r.audit.Action = optionalString(string(r.plan.Action))
	decision, err := s.authorize(ctx, principal, resource, r.plan.Action)
	if err != nil {
		return Result{}, r.fail("DENIED", "forbidden", err)
	}
	if decision.Constraints.RequireReason && r.audit.Reason == nil {
		return Result{}, r.fail("DENIED", "reason_required", errors.New("this grant requires a reason"))
	}
	if r.plan.Action == authz.QueryRead {
		if err := r.plan.ValidateReadLimits(effectiveRows(resource.MaxRows, decision.Constraints.RowLimit, 0), params); err != nil {
			return Result{}, r.fail("REJECTED", "read_limit", err)
		}
	}

	db, err := s.registry.Get(ctx, resource)
	if err != nil {
		return Result{}, r.fail("FAILED", executionErrorCode(err, "target_unavailable"), err)
	}
	ctx, cancel := context.WithTimeout(ctx, effectiveTimeout(resource.StatementTimeoutMS, decision.Constraints.StatementTimeoutMS))
	defer cancel()
	execution, err := target.StartExecution(ctx, db, resource, r.audit.RequestID)
	if err != nil {
		return Result{}, r.fail("FAILED", executionErrorCode(err, "target_unavailable"), err)
	}
	defer execution.Close()
	outputRules, err := r.applyMaskingPolicy(ctx, execution)
	if err != nil {
		return Result{}, err
	}
	if r.plan.Action == authz.QueryWrite {
		return r.write(ctx, execution)
	}
	return r.read(ctx, execution, effectiveRows(resource.MaxRows, decision.Constraints.RowLimit, requestedRows), outputRules)
}

// applyMaskingPolicy records which sensitive columns the SQL touches and returns
// one rule per output column, or nil when no masking applies.
func (r *request) applyMaskingPolicy(ctx context.Context, execution *target.Execution) ([]control.MaskRule, error) {
	rules, err := r.store.MaskRules(ctx, r.resource.ID)
	if err != nil {
		return nil, r.fail("FAILED", "masking_unavailable", errors.New("masking policy unavailable"))
	}
	var fields []masking.Field
	var maskErr error
	if masking.Active(rules) {
		fields, maskErr = masking.Schema(ctx, execution, r.resource.DatabaseName, masking.ReferencedTables(r.plan.Statement))
	}
	status := "unknown"
	var refs []control.SensitiveColumn
	var outputRules []control.MaskRule
	if maskErr == nil {
		status, refs, outputRules, maskErr = queryPolicy(r.plan, rules, fields)
	}
	if err := r.store.UpdateQuerySensitivity(ctx, r.auditID, status, refs); err != nil {
		return nil, r.fail("FAILED", "audit_unavailable", errors.New("audit store is unavailable"))
	}
	if maskErr != nil {
		return nil, r.fail("REJECTED", "masking_rejected", fmt.Errorf("query cannot be safely executed with masking policy: %w", maskErr))
	}
	return outputRules, nil
}

func (r *request) read(ctx context.Context, db *target.Execution, limit uint32, outputRules []control.MaskRule) (Result, error) {
	queryFailed := func(err error) (Result, error) {
		return Result{}, r.failExecution(db, err, "query_failed", "query execution failed")
	}
	rows, err := db.QueryContext(ctx, r.plan.SQL, r.params...)
	if err != nil {
		return queryFailed(err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return queryFailed(err)
	}
	if outputRules != nil && len(outputRules) != len(columns) {
		return Result{}, r.fail("FAILED", "masking_output_mismatch", errors.New("masking output column mismatch; result withheld"))
	}
	result := r.result()
	result.Columns, result.Rows = columns, make([][]any, 0)
	masker := rowMasker{rules: outputRules, contentBudget: masking.MaxContentQueryBytes}
	bytesUsed := 0
	for rows.Next() {
		if uint32(len(result.Rows)) >= limit {
			result.TruncationReason = "row_limit"
			break
		}
		values := make([]any, len(columns))
		scan := make([]any, len(columns))
		for i := range values {
			scan[i] = &values[i]
		}
		if err := rows.Scan(scan...); err != nil {
			return queryFailed(err)
		}
		if err := masker.apply(ctx, values); err != nil {
			return queryFailed(err)
		}
		for _, value := range values {
			bytesUsed += len(fmt.Sprint(value))
		}
		if bytesUsed > maxResultBytes {
			result.TruncationReason = "result_bytes"
			break
		}
		result.Rows = append(result.Rows, values)
	}
	if err := rows.Err(); err != nil {
		return queryFailed(err)
	}
	if _, err := r.authorize(ctx, r.principal, r.resource, r.plan.Action); err != nil {
		return Result{}, r.fail("DENIED", "policy_changed", errors.New("authorization changed while query was running"))
	}
	result.Truncated = result.TruncationReason != ""
	result.RowCount = int64(len(result.Rows))
	if err := r.succeed(ctx, "SUCCEEDED", &result); err != nil {
		return Result{}, errors.New("audit store failed; result withheld")
	}
	return result, nil
}

func (r *request) write(ctx context.Context, db *target.Execution) (Result, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, r.failExecution(db, err, "write_failed", "write transaction failed")
	}
	defer func() { _ = tx.Rollback() }()
	execResult, err := tx.ExecContext(db.Context(), r.plan.SQL, r.params...)
	if err != nil {
		return Result{}, r.failExecution(db, err, "write_failed", "write execution failed; not committed")
	}
	affected, err := execResult.RowsAffected()
	if err != nil {
		return Result{}, r.fail("FAILED", "write_failed", errors.New("write outcome unavailable"))
	}
	if affected > int64(r.resource.MaxWriteRows) {
		return Result{}, r.fail("REJECTED", "write_row_limit",
			fmt.Errorf("write affected %d rows, exceeding limit %d; rolled back", affected, r.resource.MaxWriteRows))
	}
	if _, err := r.authorize(ctx, r.principal, r.resource, authz.QueryWrite); err != nil {
		return Result{}, r.fail("DENIED", "policy_changed", errors.New("authorization changed while write was running; rolled back"))
	}
	if err := db.Commit(ctx, tx); errors.Is(err, target.ErrCommitUnknown) {
		return Result{}, r.fail("UNKNOWN", "commit_unknown", err)
	} else if err != nil {
		// COMMIT was never sent: the transaction is rolled back, not committed.
		return Result{}, r.failExecution(db, err, "write_failed", "write not committed")
	}
	result := r.result()
	result.AffectedRows, result.RowCount = affected, affected
	if err := r.succeed(ctx, "COMMITTED", &result); err != nil {
		return Result{}, errors.New("write committed but final audit failed; do not retry automatically")
	}
	return result, nil
}

func (r *request) result() Result {
	return Result{RequestID: r.audit.RequestID, ResourceKey: r.resource.ResourceKey, Action: string(r.plan.Action)}
}

func (r *request) succeed(ctx context.Context, outcome string, result *Result) error {
	result.DurationMS = time.Since(r.started).Milliseconds()
	r.audit.Outcome, r.audit.RowCount, r.audit.DurationMS = outcome, &result.RowCount, &result.DurationMS
	r.audit.TruncationReason = result.TruncationReason
	return r.store.UpdateAudit(context.WithoutCancel(ctx), r.auditID, r.audit)
}

// fail audits the final state on its own deadline: the request may already be cancelled.
func (r *request) fail(outcome, code string, err error) error {
	duration := time.Since(r.started).Milliseconds()
	r.audit.Outcome, r.audit.ErrorCode, r.audit.DurationMS = outcome, &code, &duration
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = r.store.UpdateAudit(ctx, r.auditID, r.audit)
	return err
}

// failExecution audits a failure that happened after the target execution started.
func (r *request) failExecution(execution *target.Execution, err error, fallbackCode, fallbackMessage string) error {
	code, message := classifyExecutionFailure(execution.CancellationStatus(), execution.Err(), err, fallbackCode, fallbackMessage)
	return r.fail("FAILED", code, errors.New(message))
}

// rowMasker converts driver values for JSON and masks them. contentBudget bounds
// the bytes scanned by content masking across the whole query.
type rowMasker struct {
	rules         []control.MaskRule
	contentBudget int
}

func (m *rowMasker) apply(ctx context.Context, values []any) error {
	for i, value := range values {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch v := value.(type) {
		case []byte:
			value = string(v)
		case time.Time:
			value = v.Format(time.RFC3339Nano)
		}
		if m.rules != nil {
			var err error
			if value, err = m.mask(ctx, value, m.rules[i]); err != nil {
				return err
			}
		}
		values[i] = value
	}
	return nil
}

func (m *rowMasker) mask(ctx context.Context, value any, rule control.MaskRule) (any, error) {
	text, isText := value.(string)
	if rule.Mode != control.MaskContent || !isText {
		// Apply hides non-text values of content columns entirely.
		return masking.Apply(value, rule), nil
	}
	// Charge the budget even for oversized cells, so later cells cannot bypass it.
	if len(text) > m.contentBudget {
		m.contentBudget = 0
		return masking.Apply(value, rule), nil
	}
	m.contentBudget -= len(text)
	masked, err := masking.ApplyContent(ctx, text)
	return masked.MaskedSample, err
}

func optionalString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

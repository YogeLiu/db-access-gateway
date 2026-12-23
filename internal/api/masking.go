package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/masking"
)

func (h *AdminHandler) listMasking(w http.ResponseWriter, r *http.Request) {
	rules, err := h.store.MaskRules(r.Context(), r.PathValue("id"))
	respond(w, rules, err)
}

func (h *AdminHandler) listMaskingTables(w http.ResponseWriter, r *http.Request) {
	tables, err := onTarget(h, r, masking.Tables)
	respond(w, tables, err)
}

func (h *AdminHandler) maskingFields(r *http.Request, table string) ([]masking.Field, error) {
	return onTarget(h, r, func(ctx context.Context, db masking.Queryer, database string) ([]masking.Field, error) {
		return masking.Schema(ctx, db, database, []string{table})
	})
}

// onTarget runs a bounded schema read against the resource named in the path.
func onTarget[T any](h *AdminHandler, r *http.Request, read func(ctx context.Context, db masking.Queryer, database string) (T, error)) (T, error) {
	var zero T
	resource, err := h.store.GetResource(r.Context(), r.PathValue("id"))
	if err != nil {
		return zero, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	db, err := h.registry.Get(ctx, resource)
	if err != nil {
		return zero, err
	}
	return read(ctx, db, resource.DatabaseName)
}

func (h *AdminHandler) listMaskingFields(w http.ResponseWriter, r *http.Request) {
	table := r.URL.Query().Get("table")
	if table == "" {
		writeError(w, 400, "table_required", "select a table first")
		return
	}
	fields, err := h.maskingFields(r, table)
	respond(w, fields, err)
}

func (h *AdminHandler) saveMasking(w http.ResponseWriter, r *http.Request) {
	var rule control.MaskRule
	if !decodeJSON(w, r, &rule) {
		return
	}
	rule.ResourceID = r.PathValue("id")
	if err := rule.Validate(); err != nil {
		code := "invalid_mode"
		if errors.Is(err, control.ErrMaskFormat) {
			code = "invalid_mask_format"
		}
		writeError(w, 400, code, err.Error())
		return
	}
	fields, err := h.maskingFields(r, rule.TableName)
	if err != nil {
		writeError(w, 422, "schema_unavailable", "cannot validate database fields")
		return
	}
	if !slices.ContainsFunc(fields, func(f masking.Field) bool {
		return f.Table == rule.TableName && f.Column == rule.ColumnName && f.InBaseTable()
	}) {
		writeError(w, 400, "invalid_field", "choose an existing base-table column")
		return
	}
	if err := h.store.SaveMaskRule(r.Context(), rule); err != nil {
		respond(w, nil, err)
		return
	}
	h.registry.Invalidate(rule.ResourceID)
	h.adminAudit(r.Context(), "update_masking", "resource", rule.ResourceID)
	writeJSON(w, 200, rule)
}

// previewMasking only processes the supplied sample; it never reads target data
// or persists the sample, rule, resource version, or audit entry.
func (h *AdminHandler) previewMasking(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var body struct {
		Mode   string `json:"mode"`
		Sample string `json:"sample"`
	}
	// JSON escaping can expand a 256 KiB sample up to sixfold.
	if !decodeJSONLimit(w, r, &body, 2<<20) {
		return
	}
	if body.Mode != control.MaskContent {
		writeError(w, http.StatusBadRequest, "invalid_mode", "preview mode must be content")
		return
	}
	if len(body.Sample) > masking.MaxContentBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "sample_too_large", "sample must not exceed 256 KiB")
		return
	}
	if _, err := h.store.GetResource(ctx, r.PathValue("id")); err != nil {
		writeStoreError(w, err, "resource not found", "operation failed")
		return
	}
	result, err := masking.ApplyContent(ctx, body.Sample)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "preview_timeout", "preview was cancelled or timed out; try a smaller sample")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

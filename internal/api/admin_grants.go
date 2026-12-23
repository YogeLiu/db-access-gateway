package api

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/yogel/db-access-gateway/internal/authz"
	"github.com/yogel/db-access-gateway/internal/control"
)

func (h *AdminHandler) listGrants(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.ListGrants(r.Context())
	respond(w, items, err)
}
func (h *AdminHandler) upsertGrant(w http.ResponseWriter, r *http.Request) {
	var body control.Grant
	if !decodeJSON(w, r, &body) {
		return
	}
	if !validateGrant(w, body) {
		return
	}
	item, err := h.store.UpsertGrant(r.Context(), body)
	if err != nil {
		writeError(w, 400, "invalid_grant", "grant references an unknown user or resource")
		return
	}
	h.adminAudit(r.Context(), "upsert_grant", "grant", item.ID)
	writeJSON(w, 201, item)
}

func (h *AdminHandler) updateGrant(w http.ResponseWriter, r *http.Request) {
	var body control.Grant
	if !decodeJSON(w, r, &body) {
		return
	}
	if !validateGrant(w, body) {
		return
	}
	body.ID = r.PathValue("id")
	item, err := h.store.UpdateGrant(r.Context(), body)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, 404, "not_found", "grant not found")
		return
	}
	if err != nil {
		writeError(w, 400, "invalid_grant", "grant conflicts with an existing authorization or references an unknown user or resource")
		return
	}
	h.adminAudit(r.Context(), "update_grant", "grant", item.ID)
	writeJSON(w, 200, item)
}

// validateGrant writes the error response itself when it returns false.
func validateGrant(w http.ResponseWriter, body control.Grant) bool {
	if _, err := authz.ParseAction(body.Action); err != nil {
		writeError(w, 400, "invalid_action", "action must be schema_read, query_read or query_write")
		return false
	}
	if body.RowLimit != nil && (*body.RowLimit == 0 || *body.RowLimit > control.MaxRows) {
		writeError(w, 400, "invalid_constraint", "row_limit must be 1..1000")
		return false
	}
	if body.StatementTimeoutMS != nil && (*body.StatementTimeoutMS < control.MinStatementTimeoutMS || *body.StatementTimeoutMS > control.MaxStatementTimeoutMS) {
		writeError(w, 400, "invalid_constraint", "statement_timeout_ms must be 100..10000")
		return false
	}
	return true
}
func (h *AdminHandler) revokeGrant(w http.ResponseWriter, r *http.Request) {
	err := h.store.RevokeGrant(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err, "grant not found", "revoke failed")
		return
	}
	h.adminAudit(r.Context(), "revoke_grant", "grant", r.PathValue("id"))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (h *AdminHandler) testAuthorization(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PrincipalID string `json:"principal_id"`
		ResourceID  string `json:"resource_id"`
		Action      string `json:"action"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	action, err := authz.ParseAction(body.Action)
	if err != nil {
		writeError(w, 400, "invalid_action", "invalid action")
		return
	}
	principal, err := h.store.GetPrincipal(r.Context(), body.PrincipalID)
	if err != nil || principal.Status != "active" {
		writeJSON(w, 200, map[string]any{"allowed": false, "reason": "principal is not active"})
		return
	}
	resource, err := h.store.GetResource(r.Context(), body.ResourceID)
	if err != nil || !resource.Enabled {
		writeJSON(w, 200, map[string]any{"allowed": false, "reason": "resource is not enabled"})
		return
	}
	grants, err := h.store.EffectiveGrants(r.Context(), body.PrincipalID, body.ResourceID)
	if err != nil {
		writeError(w, 500, "internal", "authorization lookup failed")
		return
	}
	decision := authz.Evaluate(grants, action)
	writeJSON(w, 200, map[string]any{"allowed": decision.Allowed, "constraints": decision.Constraints})
}

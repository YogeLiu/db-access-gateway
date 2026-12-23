package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/yogel/db-access-gateway/internal/auth"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/id"
	"github.com/yogel/db-access-gateway/internal/target"
)

type AdminHandler struct {
	store      *control.Store
	registry   *target.Registry
	adminToken string
	webAuth    *WebAuth
}

func NewAdminHandler(store *control.Store, registry *target.Registry, adminToken string, webAuth *WebAuth) *AdminHandler {
	return &AdminHandler{store: store, registry: registry, adminToken: adminToken, webAuth: webAuth}
}

func (h *AdminHandler) Register(mux *http.ServeMux) {
	for pattern, handler := range map[string]http.HandlerFunc{
		"GET /audits":                          h.listAudits,
		"POST /authorize":                      h.testAuthorization,
		"GET /grants":                          h.listGrants,
		"POST /grants":                         h.upsertGrant,
		"PATCH /grants/{id}":                   h.updateGrant,
		"DELETE /grants/{id}":                  h.revokeGrant,
		"GET /resources":                       h.listResources,
		"POST /resources":                      h.createResource,
		"POST /resources/batch":                h.createResourceBatch,
		"PATCH /resources/{id}":                h.updateResource,
		"GET /resources/{id}/fields":           h.listMaskingFields,
		"GET /resources/{id}/masking":          h.listMasking,
		"PUT /resources/{id}/masking":          h.saveMasking,
		"POST /resources/{id}/masking/preview": h.previewMasking,
		"GET /resources/{id}/tables":           h.listMaskingTables,
		"POST /resources/{id}/test":            h.testResource,
		"GET /users":                           h.listUsers,
		"POST /users":                          h.createUser,
		"PATCH /users/{id}":                    h.updateUser,
	} {
		method, path, _ := strings.Cut(pattern, " ")
		mux.Handle(method+" /api/v1/admin"+path, h.protect(handler))
	}
}

func (h *AdminHandler) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.webAuth != nil {
			if principal, err := h.webAuth.Principal(r); err == nil && principal.Role == "admin" {
				next.ServeHTTP(w, r)
				return
			}
		}
		token, err := auth.Bearer(r.Header.Get("Authorization"))
		if err != nil || subtle.ConstantTimeCompare([]byte(token), []byte(h.adminToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="DB Access Gateway Admin"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid admin token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *AdminHandler) adminAudit(ctx context.Context, action, objectType, objectID string) {
	_ = h.store.InsertAdminAudit(ctx, id.New(), action, objectType, objectID, "SUCCEEDED")
}

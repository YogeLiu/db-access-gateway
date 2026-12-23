package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yogel/db-access-gateway/internal/control"
)

func (h *AdminHandler) listResources(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.ListResources(r.Context())
	respond(w, items, err)
}

// connectionSettings are shared by every resource in a batch.
type connectionSettings struct {
	Host               string `json:"host"`
	Port               uint16 `json:"port"`
	Username           string `json:"username"`
	Password           string `json:"password"`
	TLSMode            string `json:"tls_mode"`
	MaxRows            uint32 `json:"max_rows"`
	MaxWriteRows       uint32 `json:"max_write_rows"`
	StatementTimeoutMS uint32 `json:"statement_timeout_ms"`
	Enabled            bool   `json:"enabled"`
}

// resourceIdentity names one database behind a connection.
type resourceIdentity struct {
	ResourceKey  string `json:"resource_key"`
	DisplayName  string `json:"display_name"`
	DatabaseName string `json:"database_name"`
}

type resourceRequest struct {
	resourceIdentity
	connectionSettings
	SecretRef string `json:"secret_ref"` // Deprecated compatibility path.
	Version   uint64 `json:"version"`
}

type resourceBatchRequest struct {
	connectionSettings
	Resources []resourceIdentity `json:"resources"`
}

var tlsModes = []string{"required", "preferred", "skip_verify", "disabled"}

// validateResource trims names, fills in defaults and enforces the hard caps.
func validateResource(body resourceRequest, requirePassword bool) (control.Resource, error) {
	r := control.Resource{
		ResourceKey:        strings.TrimSpace(body.ResourceKey),
		DisplayName:        strings.TrimSpace(body.DisplayName),
		Host:               strings.TrimSpace(body.Host),
		Port:               cmp.Or(body.Port, 3306),
		DatabaseName:       strings.TrimSpace(body.DatabaseName),
		Username:           strings.TrimSpace(body.Username),
		Password:           body.Password,
		SecretRef:          strings.TrimSpace(body.SecretRef),
		TLSMode:            cmp.Or(body.TLSMode, "required"),
		MaxRows:            cmp.Or(body.MaxRows, control.MaxRows),
		MaxWriteRows:       cmp.Or(body.MaxWriteRows, control.DefaultMaxWriteRows),
		StatementTimeoutMS: cmp.Or(body.StatementTimeoutMS, control.MaxStatementTimeoutMS),
		Enabled:            body.Enabled,
		Version:            body.Version,
	}
	switch {
	case r.ResourceKey == "" || r.Host == "" || r.DatabaseName == "" || r.Username == "":
		return control.Resource{}, errors.New("resource_key, host, database_name and username are required")
	case requirePassword && strings.TrimSpace(r.Password) == "" && r.SecretRef == "":
		return control.Resource{}, errors.New("password is required when creating a resource")
	case body.Password != "" && body.SecretRef != "":
		return control.Resource{}, errors.New("use password instead of secret_ref")
	case r.MaxRows > control.MaxRows:
		return control.Resource{}, fmt.Errorf("max_rows cannot exceed %d", control.MaxRows)
	case r.MaxWriteRows > control.MaxWriteRows:
		return control.Resource{}, fmt.Errorf("max_write_rows cannot exceed %d", control.MaxWriteRows)
	case r.StatementTimeoutMS > control.MaxStatementTimeoutMS:
		return control.Resource{}, fmt.Errorf("statement_timeout_ms cannot exceed %d", control.MaxStatementTimeoutMS)
	case !slices.Contains(tlsModes, r.TLSMode):
		return control.Resource{}, errors.New("invalid tls_mode")
	}
	return r, nil
}

func (h *AdminHandler) createResource(w http.ResponseWriter, r *http.Request) {
	var body resourceRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	resource, err := validateResource(body, true)
	if err != nil {
		writeError(w, 400, "invalid_resource", err.Error())
		return
	}
	items, err := h.store.CreateResources(r.Context(), []control.Resource{resource})
	if err != nil {
		writeError(w, 409, "resource_exists", "resource_key already exists")
		return
	}
	item := items[0]
	h.adminAudit(r.Context(), "create_resource", "resource", item.ID)
	writeJSON(w, 201, item)
}

func validateResourceBatch(body resourceBatchRequest) ([]control.Resource, error) {
	if len(body.Resources) == 0 {
		return nil, errors.New("resources must contain at least one database")
	}
	if len(body.Resources) > 50 {
		return nil, errors.New("resources cannot contain more than 50 databases")
	}
	seenKeys := make(map[string]struct{}, len(body.Resources))
	resources := make([]control.Resource, 0, len(body.Resources))
	for _, item := range body.Resources {
		resource, err := validateResource(resourceRequest{resourceIdentity: item, connectionSettings: body.connectionSettings}, true)
		if err != nil {
			return nil, err
		}
		if _, exists := seenKeys[resource.ResourceKey]; exists {
			return nil, fmt.Errorf("duplicate resource_key %q", resource.ResourceKey)
		}
		seenKeys[resource.ResourceKey] = struct{}{}
		resources = append(resources, resource)
	}
	return resources, nil
}

func (h *AdminHandler) createResourceBatch(w http.ResponseWriter, r *http.Request) {
	var body resourceBatchRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	resources, err := validateResourceBatch(body)
	if err != nil {
		writeError(w, 400, "invalid_resource_batch", err.Error())
		return
	}
	items, err := h.store.CreateResources(r.Context(), resources)
	if err != nil {
		writeError(w, 409, "resource_exists", "one or more resource_key values already exist")
		return
	}
	for _, item := range items {
		h.adminAudit(r.Context(), "create_resource", "resource", item.ID)
	}
	writeJSON(w, 201, items)
}

func (h *AdminHandler) updateResource(w http.ResponseWriter, r *http.Request) {
	var body resourceRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	resource, err := validateResource(body, false)
	if err != nil {
		writeError(w, 400, "invalid_resource", err.Error())
		return
	}
	resource.ID = r.PathValue("id")
	item, err := h.store.UpdateResource(r.Context(), resource, body.Version)
	if errors.Is(err, control.ErrConflict) {
		writeError(w, 409, "version_conflict", "resource was changed by another request")
		return
	}
	if err != nil {
		writeError(w, 500, "internal", "resource update failed")
		return
	}
	h.registry.Invalidate(item.ID)
	h.adminAudit(r.Context(), "update_resource", "resource", item.ID)
	writeJSON(w, 200, item)
}
func (h *AdminHandler) testResource(w http.ResponseWriter, r *http.Request) {
	resource, err := h.store.GetResource(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "not_found", "resource not found")
		return
	}
	h.registry.Invalidate(resource.ID)
	db, err := h.registry.Get(r.Context(), resource)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		err = db.PingContext(ctx)
	}
	if err != nil {
		writeError(w, 422, "connection_failed", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

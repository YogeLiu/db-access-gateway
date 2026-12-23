package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
)

func (h *AdminHandler) listAudits(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	// Accept legacy first-page URLs, but not costly deep offset pagination.
	if page := query.Get("page"); page != "" && page != "1" {
		writeError(w, 400, "invalid_pagination", "use cursor pagination instead of page")
		return
	}
	var beforeID uint64
	if cursor := query.Get("cursor"); cursor != "" {
		var err error
		beforeID, err = strconv.ParseUint(cursor, 10, 64)
		if err != nil || beforeID == 0 {
			writeError(w, 400, "invalid_cursor", "cursor must be a positive audit ID")
			return
		}
	}
	pageSize := 20
	if value := query.Get("page_size"); value != "" {
		var err error
		pageSize, err = strconv.Atoi(value)
		if err != nil || pageSize < 1 || pageSize > 100 {
			writeError(w, 400, "invalid_page_size", "page_size must be between 1 and 100")
			return
		}
	}
	items, err := h.store.ListAudits(r.Context(), beforeID, pageSize)
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusServiceUnavailable, "audit_timeout", "audit query timed out; retry later")
		return
	}
	respond(w, items, err)
}

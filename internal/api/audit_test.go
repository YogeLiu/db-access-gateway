package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuditPaginationRejectsUnboundedOrInvalidRequests(t *testing.T) {
	mux := http.NewServeMux()
	NewAdminHandler(nil, nil, "test-administrator-token", nil).Register(mux)
	for _, query := range []string{
		"page=2", "page=-1", "page=abc", "page=9999999999999999999999999",
		"cursor=0", "cursor=-1", "cursor=abc", "cursor=18446744073709551616",
		"page_size=0", "page_size=-1", "page_size=101", "page_size=abc",
	} {
		t.Run(query, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/audits?"+query, nil)
			req.Header.Set("Authorization", "Bearer test-administrator-token")
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status=%d, body=%s", res.Code, res.Body.String())
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/audits", nil)
	res := httptest.NewRecorder()
	mux.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("audit auth bypass: %d", res.Code)
	}
}

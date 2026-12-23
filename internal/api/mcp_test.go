package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yogel/db-access-gateway/internal/auth"
	"github.com/yogel/db-access-gateway/internal/control"
)

const mcpTestPepper = "mcp-test-pepper"
const mcpLegacyProtocol = "2025-06-18"
const mcpCancellationProtocol = "2026-07-28"
const mcpInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`

type mcpPrincipalStub struct {
	mu         sync.Mutex
	principals map[[32]byte]control.Principal
}

func newMCPPrincipalStub() *mcpPrincipalStub {
	s := &mcpPrincipalStub{principals: map[[32]byte]control.Principal{}}
	for _, user := range []string{"alice", "bob"} {
		s.set(user+"-token", control.Principal{ID: user, Role: "user", DisplayName: user, Status: "active"})
	}
	return s
}
func (s *mcpPrincipalStub) PrincipalByTokenDigest(_ context.Context, digest [32]byte) (control.Principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.principals[digest]
	if !ok || p.Status != "active" {
		return control.Principal{}, sql.ErrNoRows
	}
	return p, nil
}
func (s *mcpPrincipalStub) set(token string, p control.Principal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.principals[auth.Digest(mcpTestPepper, token)] = p
}
func (s *mcpPrincipalStub) revoke(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.principals, auth.Digest(mcpTestPepper, token))
}

type mcpHTTPFixture struct {
	server   *httptest.Server
	store    *mcpPrincipalStub
	protocol string
}

func newMCPHTTPFixture(t *testing.T, configure func(*mcp.Server)) *mcpHTTPFixture {
	t.Helper()
	h := NewMCPHandler(nil, nil, mcpTestPepper)
	store := newMCPPrincipalStub()
	h.store = store
	if configure != nil {
		server := h.newServer()
		configure(server)
		// Use the same transport options as production, including cancellation.
		h.handler = h.withRequestContext(newMCPTransport(server))
	}
	server := httptest.NewServer(h)
	server.Client().Timeout = 5 * time.Second
	t.Cleanup(server.Close)
	return &mcpHTTPFixture{server: server, store: store, protocol: mcpLegacyProtocol}
}
func (f *mcpHTTPFixture) rpc(t *testing.T, id any, method string, params map[string]any) string {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	if f.protocol == mcpCancellationProtocol && id != nil {
		params["_meta"] = map[string]any{mcp.MetaKeyProtocolVersion: f.protocol, mcp.MetaKeyClientInfo: map[string]string{"name": "gateway-test", "version": "1"}, mcp.MetaKeyClientCapabilities: map[string]any{}}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
func (f *mcpHTTPFixture) request(ctx context.Context, method, body, session, token, requestID string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, f.server.URL+"/mcp", strings.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Protocol-Version", f.protocol)
	if f.protocol == mcpCancellationProtocol && method == http.MethodPost {
		var rpc struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(body), &rpc); err != nil {
			return 0, nil, nil, err
		}
		req.Header.Set("Mcp-Method", rpc.Method)
		if rpc.Params.Name != "" {
			req.Header.Set("Mcp-Name", rpc.Params.Name)
		}
	}

	req.Header.Set("Mcp-Session-Id", session)
	req.Header.Set("X-Request-Id", requestID)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := f.server.Client().Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, data, err
}
func (f *mcpHTTPFixture) mustRequest(t *testing.T, method, body, session, token, requestID string, want int) (http.Header, []byte) {
	t.Helper()
	status, header, data, err := f.request(context.Background(), method, body, session, token, requestID)
	if err != nil {
		t.Fatal(err)
	}
	if status != want {
		t.Fatalf("%s %s: status=%d want=%d body=%s", method, requestID, status, want, data)
	}
	if header.Get("Mcp-Session-Id") != "" {
		t.Fatal("stateless response issued a session ID")
	}
	return header, data
}
func mcpResult(t *testing.T, data []byte) json.RawMessage {
	t.Helper()
	var response struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Error) != 0 || len(response.Result) == 0 {
		t.Fatalf("RPC failed: %s", data)
	}
	return response.Result
}

func TestMCPHandlerAuthenticatedMethods(t *testing.T) {
	f := newMCPHTTPFixture(t, nil)
	for _, method := range []string{"GET", "DELETE", "POST"} {
		for _, token := range []string{"", "invalid-token", "revoked-token"} {
			header, _ := f.mustRequest(t, method, mcpInitialize, "old-private-session", token, "unauthorized-"+method, 401)
			if header.Get("WWW-Authenticate") == "" || header.Get("Allow") != "" {
				t.Fatal("method bypassed authentication")
			}
		}
	}
	for _, method := range []string{"GET", "DELETE"} {
		header, _ := f.mustRequest(t, method, "", "old-private-session", "alice-token", "not-offered-"+method, 405)
		if header.Get("Allow") != "POST" {
			t.Fatalf("Allow=%q", header.Get("Allow"))
		}
	}
}

func TestMCPHandlerStatelessProtocols(t *testing.T) {
	for _, protocol := range []string{mcpLegacyProtocol, mcpCancellationProtocol} {
		t.Run(protocol, func(t *testing.T) {
			f := newMCPHTTPFixture(t, nil)
			f.protocol = protocol
			if protocol == mcpLegacyProtocol {
				f.mustRequest(t, "POST", mcpInitialize, "stale-private-session", "alice-token", "stateless-initialize", 200)
				f.mustRequest(t, "POST", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "", "alice-token", "stateless-initialized", 202)
			} else {
				_, data := f.mustRequest(t, "POST", f.rpc(t, 1, "server/discover", nil), "stale-private-session", "alice-token", "stateless-discover", 200)
				var result struct {
					SupportedVersions []string `json:"supportedVersions"`
				}
				if err := json.Unmarshal(mcpResult(t, data), &result); err != nil || !slices.Contains(result.SupportedVersions, protocol) {
					t.Fatalf("discover: %s error=%v", data, err)
				}
			}
			// The next POST needs no remembered handshake or session ID.
			_, data := f.mustRequest(t, "POST", f.rpc(t, 2, "tools/list", nil), "", "alice-token", "stateless-list", 200)
			var result struct {
				Tools []mcp.Tool `json:"tools"`
			}
			if err := json.Unmarshal(mcpResult(t, data), &result); err != nil || len(result.Tools) != 4 {
				t.Fatalf("tools/list: %s error=%v", data, err)
			}
			// This production tool validates arguments before accessing the database.
			_, data = f.mustRequest(t, "POST", f.rpc(t, 3, "tools/call", map[string]any{"name": "describe_table", "arguments": map[string]any{"resource_key": "test", "table": ""}}), "stale-private-session", "alice-token", "stateless-call", 200)
			var call mcp.CallToolResult
			if err := json.Unmarshal(mcpResult(t, data), &call); err != nil || !call.IsError || !strings.Contains(string(data), "table is required") {
				t.Fatalf("tools/call: %s error=%v", data, err)
			}
			// A separate handler can accept the next request without session affinity.
			other := newMCPHTTPFixture(t, nil)
			other.protocol = protocol
			_, data = other.mustRequest(t, "POST", other.rpc(t, 4, "tools/list", nil), "stale-private-session", "alice-token", "stateless-other-handler", 200)
			_ = mcpResult(t, data)
		})
	}
}

func addMCPIdentityTool(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{Name: "test_identity"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, map[string]string, error) {
		p, err := principalFrom(ctx)
		return &mcp.CallToolResult{}, map[string]string{"principal_id": p.ID, "role": p.Role, "display_name": p.DisplayName}, err
	})
}
func TestMCPHandlerPrincipalPerRequest(t *testing.T) {
	for _, protocol := range []string{mcpLegacyProtocol, mcpCancellationProtocol} {
		t.Run(protocol, func(t *testing.T) {
			f := newMCPHTTPFixture(t, addMCPIdentityTool)
			f.protocol = protocol
			identity := func(token string, want control.Principal) {
				t.Helper()
				// Both users deliberately carry the same legacy ID. It must not own identity.
				_, data := f.mustRequest(t, "POST", f.rpc(t, 2, "tools/call", map[string]any{"name": "test_identity", "arguments": map[string]any{}}), "prior-alice-session", token, "identity-"+want.ID, 200)
				var result struct {
					StructuredContent map[string]string `json:"structuredContent"`
					IsError           bool              `json:"isError"`
				}
				if err := json.Unmarshal(mcpResult(t, data), &result); err != nil {
					t.Fatal(err)
				}
				got := result.StructuredContent
				if result.IsError || got["principal_id"] != want.ID || got["role"] != want.Role || got["display_name"] != want.DisplayName {
					t.Fatalf("stale or incorrect principal: %s", data)
				}
			}
			identity("alice-token", control.Principal{ID: "alice", Role: "user", DisplayName: "alice"})
			identity("bob-token", control.Principal{ID: "bob", Role: "user", DisplayName: "bob"})
			updated := control.Principal{ID: "alice", Role: "admin", DisplayName: "updated-alice", Status: "active"}
			f.store.set("alice-token", updated)
			identity("alice-token", updated)
			f.store.revoke("alice-token")
			for _, method := range []string{"GET", "POST", "DELETE"} {
				f.mustRequest(t, method, f.rpc(t, 3, "tools/list", nil), "prior-alice-session", "alice-token", "revoked-"+method, 401)
			}
			f.store.set("bob-token", control.Principal{ID: "bob", Status: "disabled"})
			f.mustRequest(t, "POST", f.rpc(t, 4, "tools/list", nil), "prior-alice-session", "bob-token", "disabled-user", 401)
		})
	}
}

func TestMCPHandlerRequestCancellationIsolation(t *testing.T) {
	for _, protocol := range []string{mcpLegacyProtocol, mcpCancellationProtocol} {
		t.Run(protocol, func(t *testing.T) {
			testMCPHandlerRequestCancellationIsolation(t, protocol)
		})
	}
}

func testMCPHandlerRequestCancellationIsolation(t *testing.T, protocol string) {
	started := make(chan string, 3)
	cancelled := make(chan string, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(finish)
	type args struct {
		Label string `json:"label"`
	}
	f := newMCPHTTPFixture(t, func(server *mcp.Server) {
		mcp.AddTool(server, &mcp.Tool{Name: "wait"}, func(ctx context.Context, _ *mcp.CallToolRequest, a args) (*mcp.CallToolResult, map[string]string, error) {
			started <- a.Label
			if a.Label != "quick" {
				select {
				case <-ctx.Done():
					cancelled <- a.Label
					return nil, nil, ctx.Err()
				case <-release:
				case <-time.After(3 * time.Second):
					return nil, nil, fmt.Errorf("test tool timed out")
				}
			}
			return &mcp.CallToolResult{}, map[string]string{"label": a.Label}, nil
		})
	})
	f.protocol = protocol
	type outcome struct {
		status int
		data   []byte
		err    error
	}
	start := func(ctx context.Context, label string) <-chan outcome {
		body := f.rpc(t, 7, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"label": label}})
		done := make(chan outcome, 1)
		go func() {
			status, _, data, err := f.request(ctx, "POST", body, "same-ignored-session", "alice-token", "concurrent-"+label)
			done <- outcome{status, data, err}
		}()
		return done
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	interrupted := start(ctx, "interrupted")
	survivor := start(context.Background(), "survivor")
	for range 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("concurrent tools did not both start")
		}
	}
	// Both POSTs use RPC id 7. Aborting one HTTP request must cancel only its tool.
	cancel()
	select {
	case label := <-cancelled:
		if label != "interrupted" {
			t.Fatalf("cancelled the wrong request: %s", label)
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP cancellation did not reach tool context")
	}
	select {
	case got := <-interrupted:
		if !errors.Is(got.err, context.Canceled) {
			t.Fatalf("original POST error=%v", got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("original POST did not stop")
	}
	finish()
	select {
	case got := <-survivor:
		if got.err != nil || got.status != 200 {
			t.Fatalf("other request failed: status=%d error=%v", got.status, got.err)
		}
		if !strings.Contains(string(mcpResult(t, got.data)), `"label":"survivor"`) {
			t.Fatalf("other tool did not complete: %s", got.data)
		}
	case <-time.After(time.Second):
		t.Fatal("other request did not finish")
	}
	select {
	case label := <-cancelled:
		t.Fatalf("unrelated tool was cancelled: %s", label)
	default:
	}
	_, data := f.mustRequest(t, "POST", f.rpc(t, 7, "tools/call", map[string]any{"name": "wait", "arguments": map[string]any{"label": "quick"}}), "", "alice-token", "after-cancellation", 200)
	if !strings.Contains(string(mcpResult(t, data)), `"label":"quick"`) {
		t.Fatalf("subsequent call failed: %s", data)
	}
}

package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Exercise the real SDK: an initialized session must survive its initialization
// POST, while disconnecting a later tool POST must cancel that tool's context.
func TestMCPToolCancellation(t *testing.T) {
	for _, mode := range []string{"disconnect", "notification"} {
		t.Run(mode, func(t *testing.T) {
			h := &MCPHandler{}
			server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "test"}, nil)
			server.AddReceivingMiddleware(h.cancelOnDisconnect)
			started, stopped := make(chan struct{}), make(chan struct{})
			mcp.AddTool(server, &mcp.Tool{Name: "block"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
				if ctx.Err() != nil {
					t.Error("tool inherited ended initialization context")
				}
				close(started)
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
				close(stopped)
				return nil, nil, ctx.Err()
			})
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{JSONResponse: true})
			ts := httptest.NewServer(h.withRequestContext(handler))
			defer ts.Close()
			client := ts.Client()
			post := func(ctx context.Context, body, session string) (*http.Response, error) {
				req, _ := http.NewRequestWithContext(ctx, "POST", ts.URL, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				req.Header.Set("Mcp-Protocol-Version", "2025-03-26")
				if session != "" {
					req.Header.Set("Mcp-Session-Id", session)
				}
				return client.Do(req)
			}
			res, err := post(context.Background(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`, "")
			if err != nil {
				t.Fatal(err)
			}
			session := res.Header.Get("Mcp-Session-Id")
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			res, err = post(context.Background(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`, session)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				res, err := post(ctx, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"block","arguments":{}}}`, session)
				if err == nil {
					var body any
					_ = json.NewDecoder(res.Body).Decode(&body)
					_ = res.Body.Close()
				}
			}()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("tool did not start")
			}
			if mode == "disconnect" {
				cancel()
			} else {
				res, err := post(context.Background(), `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2,"reason":"user stopped"}}`, session)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
			}
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP disconnect did not cancel SQL tool")
			}
			<-finished

		})
	}
}

func TestMCPDoesNotStartToolAfterPOSTEnded(t *testing.T) {
	h := &MCPHandler{}
	handler := h.cancelOnDisconnect(func(context.Context, string, mcp.Request) (mcp.Result, error) {
		t.Fatal("SQL tool started after its POST ended")
		return nil, nil
	})
	req := &mcp.CallToolRequest{Extra: &mcp.RequestExtra{Header: http.Header{}}}
	req.Extra.Header.Set(requestContextHeader, "already-removed")
	_, err := handler(context.Background(), "tools/call", req)
	if err != context.Canceled {
		t.Fatalf("got %v, want cancellation", err)
	}
}

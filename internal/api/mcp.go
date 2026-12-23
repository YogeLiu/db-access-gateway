package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yogel/db-access-gateway/internal/auth"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/id"
	queryservice "github.com/yogel/db-access-gateway/internal/query"
)

type principalContextKey struct{}

type mcpPrincipalStore interface {
	PrincipalByTokenDigest(context.Context, [32]byte) (control.Principal, error)
}

type MCPHandler struct {
	store       mcpPrincipalStore
	service     *queryservice.Service
	tokenPepper string
	handler     http.Handler
	requests    sync.Map
}

func NewMCPHandler(store *control.Store, service *queryservice.Service, tokenPepper string) *MCPHandler {
	h := &MCPHandler{store: store, service: service, tokenPepper: tokenPepper}
	h.handler = h.withRequestContext(newMCPTransport(h.newServer()))
	return h
}

func newMCPTransport(server *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		PropagateRequestCancellation: true,
	})
}

func (h *MCPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, err := auth.Bearer(r.Header.Get("Authorization"))
	if err != nil {
		h.unauthorized(w)
		return
	}
	principal, err := h.store.PrincipalByTokenDigest(r.Context(), auth.Digest(h.tokenPepper, token))
	if err != nil {
		h.unauthorized(w)
		return
	}
	// The stateless transport offers neither standalone SSE (GET) nor sessions (DELETE).
	if r.Method == http.MethodGet || r.Method == http.MethodDelete {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not offered; use POST", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	h.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalContextKey{}, principal)))
}
func (h *MCPHandler) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="DB Access Gateway MCP"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}
func principalFrom(ctx context.Context) (control.Principal, error) {
	p, ok := ctx.Value(principalContextKey{}).(control.Principal)
	if !ok {
		return control.Principal{}, errors.New("principal missing")
	}
	return p, nil
}

type noArgs struct{}
type resourceArgs struct {
	ResourceKey string `json:"resource_key" jsonschema:"Logical resource key returned by list_databases"`
}
type tableArgs struct {
	ResourceKey string `json:"resource_key"`
	Table       string `json:"table"`
}
type queryParam struct {
	Type  string `json:"type" jsonschema:"string,int,float,bool,null"`
	Value string `json:"value,omitempty"`
}
type queryArgs struct {
	ResourceKey string       `json:"resource_key"`
	SQL         string       `json:"sql"`
	Params      []queryParam `json:"params,omitempty"`
	MaxRows     uint32       `json:"max_rows,omitempty"`
	Reason      string       `json:"reason,omitempty"`
}
type resourceView struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Database string `json:"database"`
}
type listResourcesResult struct {
	Resources []resourceView `json:"resources"`
}
type tablesResult struct {
	ResourceKey string               `json:"resource_key"`
	Tables      []queryservice.Table `json:"tables"`
}
type describeResult struct {
	ResourceKey string                `json:"resource_key"`
	Table       string                `json:"table"`
	Columns     []queryservice.Column `json:"columns"`
	Indexes     []queryservice.Index  `json:"indexes"`
}

func (h *MCPHandler) newServer() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "db-access-gateway", Version: "0.1.0"}, nil)
	server.AddReceivingMiddleware(logMCPMethod, h.cancelOnDisconnect)
	mcp.AddTool(server, &mcp.Tool{Name: "list_databases", Description: "List only the database resources granted to the authenticated user. Credentials and physical hosts are never returned."}, h.listResources)
	mcp.AddTool(server, &mcp.Tool{Name: "list_tables", Description: "List tables and views for one granted database resource. Requires schema_read or a higher action."}, h.listTables)
	mcp.AddTool(server, &mcp.Tool{Name: "describe_table", Description: "Describe columns and index key parts for one table on a granted database resource. Index parts are ordered by name and seq_in_index, including uniqueness, prefix length, and type. Read this before writing SQL for an unfamiliar table. Requires schema_read or a higher action."}, h.describeTable)
	mcp.AddTool(server, &mcp.Tool{Name: "query_sql", Description: "Execute one MySQL SELECT, INSERT, UPDATE, DELETE, SHOW INDEX FROM table, or EXPLAIN SELECT. SHOW INDEX requires schema_read and no LIMIT. EXPLAIN requires query_read; only TRADITIONAL format is supported, never ANALYZE. SELECT (also inside EXPLAIN) requires query_read and an explicit LIMIT; OFFSET is optional. Table-reading SELECTs, including subqueries and UNION branches, require WHERE. SELECT LIMIT and each IN/NOT IN list must not exceed the effective resource/grant row cap. LIMIT placeholders must use int parameters. DML requires query_write. DDL, other SHOW commands, multiple statements, cross-database access, locking SELECT, comments, dangerous functions, UPDATE/DELETE without WHERE are rejected."}, h.querySQL)
	return server
}

func (h *MCPHandler) listResources(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, listResourcesResult, error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return toolError("unauthorized"), listResourcesResult{}, nil
	}
	items, err := h.service.VisibleResources(ctx, p)
	if err != nil {
		return toolError("failed to load resources"), listResourcesResult{}, nil
	}
	out := listResourcesResult{Resources: make([]resourceView, 0, len(items))}
	for _, item := range items {
		out.Resources = append(out.Resources, resourceView{Key: item.ResourceKey, Name: item.DisplayName, Database: item.DatabaseName})
	}
	return &mcp.CallToolResult{}, out, nil
}
func (h *MCPHandler) listTables(ctx context.Context, _ *mcp.CallToolRequest, args resourceArgs) (*mcp.CallToolResult, tablesResult, error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return toolError("unauthorized"), tablesResult{}, nil
	}
	items, err := h.service.ListTables(ctx, p, args.ResourceKey)
	if err != nil {
		return toolError(safeMessage(err)), tablesResult{}, nil
	}
	return &mcp.CallToolResult{}, tablesResult{ResourceKey: args.ResourceKey, Tables: items}, nil
}
func (h *MCPHandler) describeTable(ctx context.Context, _ *mcp.CallToolRequest, args tableArgs) (*mcp.CallToolResult, describeResult, error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return toolError("unauthorized"), describeResult{}, nil
	}
	items, err := h.service.DescribeTable(ctx, p, args.ResourceKey, args.Table)
	if err != nil {
		return toolError(safeMessage(err)), describeResult{}, nil
	}
	return &mcp.CallToolResult{}, describeResult{ResourceKey: args.ResourceKey, Table: args.Table, Columns: items.Columns, Indexes: items.Indexes}, nil
}
func (h *MCPHandler) querySQL(ctx context.Context, _ *mcp.CallToolRequest, args queryArgs) (*mcp.CallToolResult, queryservice.Result, error) {
	p, err := principalFrom(ctx)
	if err != nil {
		return toolError("unauthorized"), queryservice.Result{}, nil
	}
	params := make([]any, 0, len(args.Params))
	for _, param := range args.Params {
		value, err := decodeParam(param)
		if err != nil {
			return toolError(err.Error()), queryservice.Result{}, nil
		}
		params = append(params, value)
	}
	result, err := h.service.Execute(ctx, p, args.ResourceKey, args.SQL, params, args.MaxRows, args.Reason)
	if err != nil {
		return toolError(safeMessage(err)), queryservice.Result{}, nil
	}
	return &mcp.CallToolResult{}, result, nil
}

func decodeParam(param queryParam) (any, error) {
	switch strings.ToLower(strings.TrimSpace(param.Type)) {
	case "string", "":
		return param.Value, nil
	case "int":
		return strconv.ParseInt(param.Value, 10, 64)
	case "float":
		return strconv.ParseFloat(param.Value, 64)
	case "bool":
		return strconv.ParseBool(param.Value)
	case "null":
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported parameter type %q", param.Type)
	}
}
func toolError(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: message}}}
}
func safeMessage(err error) string {
	if err == nil {
		return ""
	}
	message := strings.TrimSpace(err.Error())
	if json.Valid([]byte(message)) {
		return "request failed"
	}
	return message
}

// logMCPMethod records who called what and how it ended, never arguments or results.
func logMCPMethod(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		started := time.Now()
		result, err := next(ctx, method, req)
		fields := []any{"rpc_method", method, "duration_ms", time.Since(started).Milliseconds()}
		if params, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
			fields = append(fields, "tool_name", params.Name)
		}
		if principal, principalErr := principalFrom(ctx); principalErr == nil {
			fields = append(fields, "principal_id", principal.ID)
		}
		call, isCall := result.(*mcp.CallToolResult)
		if err != nil || isCall && call.IsError {
			slog.WarnContext(ctx, "mcp request failed", append(fields, "error_type", fmt.Sprintf("%T", err))...)
		} else {
			slog.InfoContext(ctx, "mcp request completed", fields...)
		}
		return result, err
	}
}

// Legacy protocol handlers can outlive their HTTP request. Bind each tool to
// its own POST, never to an initialization request or a standalone SSE GET.
const requestContextHeader = "X-Gateway-Request-Context"

func (h *MCPHandler) cancelOnDisconnect(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if method != "tools/call" || req.GetExtra() == nil {
			return next(ctx, method, req)
		}
		key := req.GetExtra().Header.Get(requestContextHeader)
		if key == "" {
			return next(ctx, method, req)
		}
		value, ok := h.requests.Load(key)
		if !ok {
			// The POST may already have disconnected while SDK dispatch was queued.
			return nil, context.Canceled
		}
		requestCtx := value.(context.Context)
		ctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(requestCtx, cancel)
		defer stop()
		defer cancel()
		if requestCtx.Err() != nil {
			cancel()
		}
		return next(ctx, method, req)
	}
}

func (h *MCPHandler) withRequestContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := id.New()
		r.Header.Set(requestContextHeader, key)
		h.requests.Store(key, r.Context())
		defer h.requests.Delete(key)
		next.ServeHTTP(w, r)
	})
}

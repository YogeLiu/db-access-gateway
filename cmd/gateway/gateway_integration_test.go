package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/yogel/db-access-gateway/internal/config"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/target"
)

type client struct {
	t     *testing.T
	base  string
	token string
	http  *http.Client
}

func newClient(t *testing.T, base, token string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, token: token, http: &http.Client{Jar: jar, Timeout: 20 * time.Second}}
}

func (c *client) send(ctx context.Context, method, path string, body any) (int, []byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, strings.NewReader(string(data)))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	return res.StatusCode, out, err
}

func (c *client) call(method, path string, body, out any, want int) {
	c.t.Helper()
	status, data, err := c.send(context.Background(), method, path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	if status != want {
		c.t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, status, want, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatal(err)
		}
	}
}

func toolCall(name string, args map[string]any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}}
}

// tool returns the structured result, or the error text when the tool failed.
func (c *client) tool(name string, args map[string]any) (map[string]any, string) {
	c.t.Helper()
	var response struct {
		Result struct {
			IsError bool             `json:"isError"`
			Content []map[string]any `json:"content"`
			Data    map[string]any   `json:"structuredContent"`
		} `json:"result"`
	}
	c.call("POST", "/mcp", toolCall(name, args), &response, 200)
	if response.Result.IsError {
		return nil, fmt.Sprint(response.Result.Content[0]["text"])
	}
	return response.Result.Data, ""
}

// TestGatewayEndToEnd drives the real HTTP surface against a disposable MySQL
// server: console login, resources, grants, masking, MCP queries, cancellation
// and audit. TEST_MYSQL_DSN needs CREATE/DROP DATABASE; never use production.
func TestGatewayEndToEnd(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set")
	}
	dbConfig, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	dbConfig.DBName = ""
	admin, err := sql.Open("mysql", dbConfig.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close() }()
	admin.SetMaxOpenConns(1)
	suffix := time.Now().UnixNano()
	controlDB, targetDB := fmt.Sprintf("gateway_control_%d", suffix), fmt.Sprintf("gateway_target_%d", suffix)
	rows := make([]string, 0, 3000)
	for i := 1; i <= 3000; i++ {
		rows = append(rows, fmt.Sprintf("(%d,'138%08d','{\"phone\":\"13812345678\"}','2026-01-02 03:04:05')", i, i))
	}
	defer func() {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + controlDB)
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + targetDB)
	}()
	for _, statement := range []string{
		"CREATE DATABASE " + controlDB, "CREATE DATABASE " + targetDB,
		"CREATE TABLE " + targetDB + ".users (id INT PRIMARY KEY, phone VARCHAR(20), profile TEXT, seen TIMESTAMP NULL, KEY idx_phone (phone))",
		"SET time_zone='+00:00'",
		"INSERT INTO " + targetDB + ".users VALUES " + strings.Join(rows, ","),
	} {
		if _, err := admin.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	dbConfig.DBName = controlDB
	cfg := config.Config{TokenPepper: rand.Text() + rand.Text(), AdminToken: rand.Text(),
		WebDir: t.TempDir(), TargetLocation: time.FixedZone("+08:00", 8*3600)}
	store, err := control.Open(dbConfig.FormatDSN(), cfg.TokenPepper)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := prepareControlStore(context.Background(), store); err != nil {
		t.Fatal(err)
	}
	registry := target.NewRegistry(cfg.TargetLocation)
	defer func() { _ = registry.Close() }()
	server := httptest.NewServer(newMux(cfg, store, registry))
	defer server.Close()

	// Console: the default administrator provisions a user and a resource.
	console := newClient(t, server.URL, "")
	console.call("GET", "/api/v1/admin/users", nil, nil, 401)
	console.call("POST", "/api/v1/auth/login", map[string]string{"username": "admin", "password": "admin_123"}, nil, 200)
	console.call("POST", "/api/v1/auth/password", map[string]string{"current_password": "admin_123", "new_password": "changed_123"}, nil, 200)
	console.call("GET", "/api/v1/auth/me", nil, nil, 200)
	console.call("GET", "/api/v1/me/tokens", nil, nil, 403)
	var user, resource struct {
		ID string `json:"id"`
	}
	console.call("POST", "/api/v1/admin/users", map[string]string{"username": "alice", "password": "alice_123"}, &user, 201)
	host, port, err := net.SplitHostPort(dbConfig.Addr)
	if err != nil {
		t.Fatal(err)
	}
	portNumber, _ := strconv.Atoi(port)
	console.call("POST", "/api/v1/admin/resources", map[string]any{"resource_key": "app", "host": host, "port": portNumber, "database_name": targetDB,
		"username": dbConfig.User, "password": dbConfig.Passwd, "tls_mode": "disabled", "max_rows": 100, "max_write_rows": 2, "enabled": true}, &resource, 201)
	resourcePath := "/api/v1/admin/resources/" + resource.ID
	console.call("POST", resourcePath+"/test", map[string]any{}, nil, 200)
	console.call("PUT", resourcePath+"/masking", map[string]any{"table_name": "users", "column_name": "phone", "mode": "partial", "keep_prefix": 3, "keep_suffix": 4}, nil, 200)
	console.call("PUT", resourcePath+"/masking", map[string]any{"table_name": "users", "column_name": "profile", "mode": "content"}, nil, 200)
	console.call("PUT", resourcePath+"/masking", map[string]any{"table_name": "users", "column_name": "missing", "mode": "full"}, nil, 400)
	var preview struct {
		MaskedSample string `json:"masked_sample"`
	}
	console.call("POST", resourcePath+"/masking/preview", map[string]string{"mode": "content", "sample": "手机号：13812345678"}, &preview, 200)
	if preview.MaskedSample != "手机号：138****5678" {
		t.Fatalf("preview=%+v", preview)
	}

	// The user creates a personal token; without grants nothing is readable.
	alice := newClient(t, server.URL, "")
	alice.call("POST", "/api/v1/auth/login", map[string]string{"username": "alice", "password": "alice_123"}, nil, 200)
	alice.call("GET", "/api/v1/admin/users", nil, nil, 401)
	var token struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	alice.call("POST", "/api/v1/me/tokens", map[string]any{"name": "e2e", "expires_in_days": 1}, &token, 201)
	var secret map[string]string
	alice.call("GET", "/api/v1/me/tokens/"+token.ID+"/secret", nil, &secret, 200)
	if secret["token"] != token.Token {
		t.Fatal("stored token does not match")
	}
	mcp := newClient(t, server.URL, token.Token)
	query := func(text string) (map[string]any, string) {
		t.Helper()
		return mcp.tool("query_sql", map[string]any{"resource_key": "app", "sql": text})
	}
	const read = "SELECT phone, profile, seen FROM users WHERE id = 1 LIMIT 1"
	if _, message := query(read); message != "forbidden" {
		t.Fatalf("ungranted query: %q", message)
	}
	grant := func(action string) {
		t.Helper()
		console.call("POST", "/api/v1/admin/grants", map[string]any{"principal_id": user.ID, "resource_id": resource.ID, "action": action}, nil, 201)
	}
	grant("query_read")

	result, message := query(read)
	if message != "" {
		t.Fatal(message)
	}
	row := result["rows"].([]any)[0].([]any)
	if row[0] != "138****0001" || row[1] != `{"phone":"138****5678"}` || row[2] != "2026-01-02T11:04:05+08:00" {
		t.Fatalf("row=%v", row)
	}
	if result, message = mcp.tool("query_sql", map[string]any{"resource_key": "app", "sql": "SELECT id FROM users WHERE id > 0 LIMIT 50", "max_rows": 5}); message != "" ||
		len(result["rows"].([]any)) != 5 || result["truncation_reason"] != "row_limit" || result["truncated"] != true {
		t.Fatalf("truncation: %v %q", result, message)
	}
	if result, message = mcp.tool("describe_table", map[string]any{"resource_key": "app", "table": "users"}); message != "" ||
		len(result["columns"].([]any)) != 4 || len(result["indexes"].([]any)) != 2 {
		t.Fatalf("describe: %v %q", result, message)
	}
	for _, text := range []string{"SHOW INDEX FROM users", "EXPLAIN SELECT id FROM users WHERE id = 1 LIMIT 1"} {
		if _, message := query(text); message != "" {
			t.Fatalf("%s: %s", text, message)
		}
	}
	for text, want := range map[string]string{
		"SELECT id FROM users WHERE id > 0":           "without LIMIT",
		"SELECT id FROM users LIMIT 1":                "without WHERE",
		"SELECT id FROM users WHERE id > 0 LIMIT 500": "exceeds effective row limit",
		"UPDATE users SET phone='x' WHERE id = 1":     "forbidden",
		"DROP TABLE users":                            "allowed",
	} {
		if _, message := query(text); !strings.Contains(message, want) {
			t.Fatalf("%s: %q, want %q", text, message, want)
		}
	}

	// Aborting the HTTP request must stop the statement on the server.
	slow := "SELECT COUNT(*) AS n FROM users a JOIN users b JOIN users c WHERE a.id > 0 LIMIT 1"
	running := func() (n int) {
		t.Helper()
		if err := admin.QueryRow("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE INFO = ? AND DB = ?", slow, targetDB).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	aborted := make(chan error, 1)
	go func() {
		_, _, err := mcp.send(ctx, "POST", "/mcp", toolCall("query_sql", map[string]any{"resource_key": "app", "sql": slow}))
		aborted <- err
	}()
	eventually(t, "statement to start", func() bool { return running() == 1 })
	cancel()
	if err := <-aborted; !errors.Is(err, context.Canceled) {
		t.Fatalf("aborted request: %v", err)
	}
	eventually(t, "statement to stop", func() bool { return running() == 0 })

	// Writes above the row cap roll back.
	console.call("PUT", resourcePath+"/masking", map[string]any{"table_name": "users", "column_name": "phone", "mode": "plain"}, nil, 200)
	console.call("PUT", resourcePath+"/masking", map[string]any{"table_name": "users", "column_name": "profile", "mode": "plain"}, nil, 200)
	grant("query_write")
	if _, message := query("DELETE FROM users WHERE id > 2990"); !strings.Contains(message, "rolled back") {
		t.Fatalf("oversized write: %q", message)
	}
	if result, message = query("DELETE FROM users WHERE id = 3000"); message != "" || result["affected_rows"] != float64(1) {
		t.Fatalf("write: %v %q", result, message)
	}
	var remaining int
	if err := admin.QueryRow("SELECT COUNT(*) FROM " + targetDB + ".users").Scan(&remaining); err != nil || remaining != 2999 {
		t.Fatalf("remaining=%d err=%v", remaining, err)
	}

	type audit struct {
		Outcome   string  `json:"outcome"`
		ErrorCode string  `json:"error_code"`
		SQLText   string  `json:"sql_text"`
		Status    string  `json:"sensitivity_status"`
		Refs      []any   `json:"sensitive_columns"`
		RowCount  float64 `json:"row_count"`
	}
	findAudit := func(text, outcome string) audit {
		t.Helper()
		var page struct {
			Items []audit `json:"items"`
		}
		console.call("GET", "/api/v1/admin/audits?page_size=100", nil, &page, 200)
		for _, item := range page.Items {
			if item.SQLText == text && item.Outcome == outcome {
				return item
			}
		}
		return audit{}
	}
	eventually(t, "cancellation audit", func() bool { return findAudit(slow, "FAILED").ErrorCode == "query_cancelled" })
	if item := findAudit(read, "SUCCEEDED"); item.RowCount != 1 || item.Status != "complete" || len(item.Refs) != 2 {
		t.Fatalf("read audit: %+v", item)
	}
	if item := findAudit(read, "DENIED"); item.ErrorCode != "forbidden" {
		t.Fatalf("denied audit: %+v", item)
	}
	if item := findAudit("DELETE FROM users WHERE id > 2990", "REJECTED"); item.ErrorCode != "write_row_limit" {
		t.Fatalf("oversized write audit: %+v", item)
	}

	// Disabling the account cuts off its token immediately.
	console.call("PATCH", "/api/v1/admin/users/"+user.ID, map[string]string{"status": "disabled"}, nil, 200)
	status, _, err := mcp.send(context.Background(), "POST", "/mcp", toolCall("list_databases", map[string]any{}))
	if err != nil || status != http.StatusUnauthorized {
		t.Fatalf("disabled user: status=%d err=%v", status, err)
	}
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if condition() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

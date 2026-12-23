package sqlguard

import (
	"strings"
	"testing"

	"github.com/yogel/db-access-gateway/internal/authz"
)

func TestInspectAllowsExpectedStatements(t *testing.T) {
	tests := []struct {
		sql    string
		action authz.Action
	}{
		{"SELECT id FROM users WHERE id = ? LIMIT 200", authz.QueryRead},
		{"SELECT id FROM app.users WHERE id = 1 LIMIT 200 OFFSET 0", authz.QueryRead},
		{"INSERT INTO users(name) VALUES (?)", authz.QueryWrite},
		{"UPDATE users SET name=? WHERE id=?", authz.QueryWrite},
		{"DELETE FROM users WHERE id=?", authz.QueryWrite},
	}
	for _, tc := range tests {
		plan, err := Inspect(tc.sql, "app")
		if err != nil {
			t.Fatalf("%s: %v", tc.sql, err)
		}
		if plan.Action != tc.action {
			t.Fatalf("%s action=%s", tc.sql, plan.Action)
		}
	}
}

func TestInspectRequiresSelectWhereAndLimit(t *testing.T) {
	queries := []string{
		"SELECT id FROM users WHERE id = 1",
		"SELECT 1",
		"SELECT id FROM users LIMIT 200",
		"SELECT id FROM users WHERE id IN (SELECT id FROM archived_users) LIMIT 200",
		"SELECT id FROM (SELECT id FROM users) AS u WHERE id = 1 LIMIT 200",
		"SELECT id FROM users WHERE id = 1 UNION SELECT id FROM archived_users LIMIT 200",
		"SELECT id FROM users WHERE id = 1 UNION SELECT id FROM archived_users WHERE id = 1",
	}
	for _, query := range queries {
		t.Run(query, func(t *testing.T) {
			if _, err := Inspect(query, "app"); err == nil {
				t.Fatalf("expected rejection: %s", query)
			}
		})
	}
}

func TestValidateReadLimits(t *testing.T) {
	inList := func(count int) string { return strings.Repeat("1,", count-1) + "1" }
	tests := []struct {
		name    string
		sql     string
		limit   uint32
		params  []any
		wantErr bool
	}{
		{name: "limit only", sql: "SELECT id FROM users WHERE id = 1 LIMIT 200", limit: 200},
		{name: "offset optional", sql: "SELECT id FROM users WHERE id = 1 LIMIT 200 OFFSET 10", limit: 200},
		{name: "comma offset", sql: "SELECT id FROM users WHERE id = 1 LIMIT 10, 200", limit: 200},
		{name: "zero limit", sql: "SELECT id FROM users WHERE id = 1 LIMIT 0", limit: 200},
		{name: "no table", sql: "SELECT 1 LIMIT 1", limit: 200},
		{name: "excess limit", sql: "SELECT id FROM users WHERE id = 1 LIMIT 201", limit: 200, wantErr: true},
		{name: "stricter grant", sql: "SELECT id FROM users WHERE id = 1 LIMIT 200", limit: 100, wantErr: true},
		{name: "changed grant", sql: "SELECT id FROM users WHERE id = 1 LIMIT 500", limit: 500},
		{name: "in boundary", sql: "SELECT id FROM users WHERE id IN (" + inList(200) + ") LIMIT 200", limit: 200},
		{name: "excess in", sql: "SELECT id FROM users WHERE id IN (" + inList(201) + ") LIMIT 200", limit: 200, wantErr: true},
		{name: "not in", sql: "SELECT id FROM users WHERE id NOT IN (" + inList(201) + ") LIMIT 200", limit: 200, wantErr: true},
		{name: "in changed grant", sql: "SELECT id FROM users WHERE id IN (" + inList(201) + ") LIMIT 200", limit: 500},
		{name: "in subquery", sql: "SELECT id FROM users WHERE id IN (SELECT id FROM archived_users WHERE active = 1) LIMIT 200", limit: 200},
		{name: "nested limit", sql: "SELECT id FROM (SELECT id FROM users WHERE active = 1 LIMIT 201) AS u WHERE id = 1 LIMIT 200", limit: 200, wantErr: true},
		{name: "nested in", sql: "SELECT id FROM users WHERE id IN (SELECT id FROM archived_users WHERE id IN (" + inList(201) + ")) LIMIT 200", limit: 200, wantErr: true},
		{name: "union", sql: "SELECT id FROM users WHERE id = 1 UNION SELECT id FROM archived_users WHERE id = 1 LIMIT 200", limit: 200},
		{name: "union limit", sql: "SELECT id FROM users WHERE id = 1 UNION SELECT id FROM archived_users WHERE id = 1 LIMIT 201", limit: 200, wantErr: true},
		{name: "limit parameter", sql: "SELECT id FROM users WHERE id = ? LIMIT ?", limit: 200, params: []any{int64(1), int64(200)}},
		{name: "excess parameter", sql: "SELECT id FROM users WHERE id = ? LIMIT ?", limit: 200, params: []any{int64(1), int64(201)}, wantErr: true},
		{name: "comma parameter", sql: "SELECT id FROM users WHERE id = ? LIMIT ?, ?", limit: 200, params: []any{int64(1), int64(10), int64(200)}},
		{name: "offset parameter", sql: "SELECT id FROM users WHERE id = ? LIMIT ? OFFSET ?", limit: 200, params: []any{int64(1), int64(200), int64(10)}},
		{name: "missing parameter", sql: "SELECT id FROM users WHERE id = 1 LIMIT ?", limit: 200, wantErr: true},
		{name: "string parameter", sql: "SELECT id FROM users WHERE id = 1 LIMIT ?", limit: 200, params: []any{"200"}, wantErr: true},
		{name: "negative parameter", sql: "SELECT id FROM users WHERE id = 1 LIMIT ?", limit: 200, params: []any{int64(-1)}, wantErr: true},
		{name: "overflow limit", sql: "SELECT id FROM users WHERE id = 1 LIMIT 18446744073709551616", limit: 200, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := Inspect(tc.sql, "app")
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			err = plan.ValidateReadLimits(tc.limit, tc.params)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateReadLimits error=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestInspectRejectsDangerousStatements(t *testing.T) {
	queries := []string{
		"SELECT 1 LIMIT 1; DELETE FROM users WHERE id=1",
		"UPDATE users SET active=0",
		"DELETE FROM users",
		"DROP TABLE users",
		"SELECT * FROM mysql.user WHERE id=1 LIMIT 200",
		"SELECT SLEEP(5) LIMIT 1",
		"SELECT /*+ MAX_EXECUTION_TIME(999999) */ 1 LIMIT 1",
		"SELECT * FROM users WHERE id=1 LIMIT 200 FOR UPDATE",
		"REPLACE INTO users(id) VALUES (1)",
	}
	for _, query := range queries {
		if _, err := Inspect(query, "app"); err == nil {
			t.Fatalf("expected rejection: %s", query)
		}
	}
}

func TestInspectQueryMetadata(t *testing.T) {
	for _, tc := range []struct {
		sql, kind string
		action    authz.Action
	}{
		{"SHOW INDEX FROM users", "show_index", authz.SchemaRead},
		{"show indexes in `app`.`order`;", "show_index", authz.SchemaRead},
		{"SHOW KEYS FROM users FROM app", "show_index", authz.SchemaRead},
		{"SHOW INDEX IN `a``b` IN `app`", "show_index", authz.SchemaRead},
		{"EXPLAIN SELECT id FROM users WHERE id = ? LIMIT ?", "explain", authz.QueryRead},
		{"explain format = traditional SELECT id FROM app.users WHERE id=1 LIMIT 20;", "explain", authz.QueryRead},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			plan, err := Inspect(tc.sql, "app")
			if err != nil {
				t.Fatal(err)
			}
			if plan.Kind != tc.kind || plan.Action != tc.action {
				t.Fatalf("plan=%+v", plan)
			}
			if err := plan.ValidateReadLimits(20, []any{int64(1), int64(20)}); err != nil {
				t.Fatal(err)
			}
			if tc.kind == "explain" && !strings.HasPrefix(plan.SQL, "EXPLAIN FORMAT=TRADITIONAL ") {
				t.Fatalf("explain output format must be fixed: %s", plan.SQL)
			}
		})
	}
}

func TestInspectRejectsUnsafeQueryMetadata(t *testing.T) {
	for _, query := range []string{
		"SHOW INDEX FROM other.users", "SHOW INDEX FROM mysql.user", "SHOW INDEX FROM users FROM other",
		"SHOW INDEX FROM app.users FROM app", "SHOW INDEX", "SHOW TABLES", "SHOW CREATE TABLE users",
		"SHOW INDEX FROM users; SELECT 1 LIMIT 1", "SHOW INDEX FROM users; DROP TABLE users",
		"SHOW INDEX FROM users WHERE Key_name='PRIMARY'", "SHOW INDEX FROM users /* comment */",
		"SHOW INDEX FROM users /*!; DROP TABLE users */", "SHOW INDEX FROM 'users'", "SHOW INDEX FROM users junk",
		"EXPLAIN ANALYZE SELECT id FROM users WHERE id=1 LIMIT 20",
		"EXPLAIN FORMAT=JSON SELECT id FROM users WHERE id=1 LIMIT 20",
		"EXPLAIN FORMAT=TREE SELECT id FROM users WHERE id=1 LIMIT 20",
		"EXPLAIN UPDATE users SET name='x' WHERE id=1", "EXPLAIN DELETE FROM users WHERE id=1",
		"EXPLAIN users", "EXPLAIN FOR CONNECTION 1", "EXPLAIN EXPLAIN SELECT 1 LIMIT 1",
		"EXPLAIN SELECT id FROM users LIMIT 20", "EXPLAIN SELECT id FROM users WHERE id=1",
		"EXPLAIN SELECT id FROM users WHERE id IN (SELECT id FROM other_users) LIMIT 20",
		"EXPLAIN SELECT id FROM other.users WHERE id=1 LIMIT 20", "EXPLAIN SELECT * FROM mysql.user WHERE id=1 LIMIT 20",
		"EXPLAIN SELECT SLEEP(1) LIMIT 1", "EXPLAIN SELECT /* comment */ id FROM users WHERE id=1 LIMIT 20",
		"EXPLAIN SELECT id FROM users WHERE id=1 LIMIT 20 FOR UPDATE",
		"EXPLAIN SELECT id FROM users WHERE id=1 LIMIT 20; DELETE FROM users WHERE id=1",
	} {
		t.Run(query, func(t *testing.T) {
			if _, err := Inspect(query, "app"); err == nil {
				t.Fatalf("expected rejection: %s", query)
			}
		})
	}
}

func TestExplainReadLimits(t *testing.T) {
	for _, query := range []string{
		"EXPLAIN SELECT id FROM users WHERE id=1 LIMIT 21",
		"EXPLAIN SELECT id FROM users WHERE id IN (" + strings.Repeat("1,", 20) + "1) LIMIT 20",
		"EXPLAIN SELECT id FROM users WHERE id=? LIMIT ?",
	} {
		plan, err := Inspect(query, "app")
		if err != nil {
			t.Fatal(err)
		}
		if err := plan.ValidateReadLimits(20, []any{int64(1), int64(21)}); err == nil {
			t.Fatalf("expected read limit rejection: %s", query)
		}
	}
}

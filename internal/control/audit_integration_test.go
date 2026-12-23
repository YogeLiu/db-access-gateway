package control

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestAuditCursorMySQL(t *testing.T) {
	store := newTestStore(t)
	db := store.db
	db.SetMaxOpenConns(1)
	var err error
	const count = 30000
	for start := 1; start <= count; start += 1000 {
		values := make([]string, 0, 1000)
		for i := start; i < start+1000; i++ {
			// Give historical requests two audit events. Latest events must appear once.
			values = append(values, fmt.Sprintf("('%036d','query_sql','','SUCCEEDED')", (i+1)/2))
		}
		if _, err = db.Exec("INSERT INTO audit_logs (request_id,tool,sql_text,outcome) VALUES " + strings.Join(values, ",")); err != nil {
			t.Fatal(err)
		}
	}
	readCount := func() uint64 {
		rows, err := db.Query("SHOW SESSION STATUS LIKE 'Handler_read%'")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		var total uint64
		for rows.Next() {
			var key string
			var value uint64
			if err := rows.Scan(&key, &value); err != nil {
				t.Fatal(err)
			}
			total += value
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return total
	}
	before := readCount()
	first, err := store.ListAudits(context.Background(), 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 20 || first.Items[0].ID != count || first.Items[19].ID != count-38 || first.NextCursor != "29962" {
		t.Fatalf("first page: %+v", first)
	}
	if reads := readCount() - before; reads > 1000 {
		t.Fatalf("first page read %d index/table entries for 20 requests; query must not scan history", reads)
	}
	// New writes must not shift the exclusive cursor or repeat old requests.
	if _, err = db.Exec("INSERT INTO audit_logs (request_id,tool,sql_text,outcome) VALUES ('new-request','query_sql','','SUCCEEDED')"); err != nil {
		t.Fatal(err)
	}
	cursor, err := strconv.ParseUint(first.NextCursor, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.ListAudits(context.Background(), cursor, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 20 || second.Items[0].ID != count-40 {
		t.Fatalf("unstable second page: %+v", second)
	}
	last, err := store.ListAudits(context.Background(), 4, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(last.Items) != 1 || last.Items[0].ID != 2 || last.NextCursor != "" {
		t.Fatalf("duplicate leaked into last page: %+v", last)
	}
	empty, err := store.ListAudits(context.Background(), 2, 20)
	if err != nil || len(empty.Items) != 0 || empty.Items == nil || empty.NextCursor != "" {
		t.Fatalf("empty page=%+v, err=%v", empty, err)
	}
	// Even a deep page should seek straight to its ID rather than discard OFFSET rows.
	before = readCount()
	if _, err := store.ListAudits(context.Background(), 1000, 20); err != nil {
		t.Fatal(err)
	}
	if reads := readCount() - before; reads > 1000 {
		t.Fatalf("deep page scanned %d entries", reads)
	}
}

package control

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/yogel/db-access-gateway/internal/testdb"
)

var auditColumns = strings.Split("id,request_id,principal_id,username,resource_id,resource_key,tool,action,sql_fingerprint,sql_text,reason,outcome,row_count,duration_ms,error_code,created_at,sensitivity_status,sensitive_columns,truncated,truncation_reason", ",")

func auditRows(err error, ids ...int64) *testdb.Rows {
	rows := &testdb.Rows{Names: auditColumns, Err: err}
	for _, id := range ids {
		rows.Values = append(rows.Values, []driver.Value{id, "request", nil, nil, nil, nil, "query_sql", nil, nil, nil, nil, "SUCCEEDED", nil, nil, nil, time.Now(), "unknown", "[]", false, ""})
	}
	return rows
}

func TestListAuditsAvoidsWholeHistoryAggregation(t *testing.T) {
	calls := 0
	db := testdb.Scripted(t, func(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
		calls++
		upper := strings.ToUpper(q)
		for _, forbidden := range []string{"COUNT(", "GROUP BY", "OFFSET"} {
			if strings.Contains(upper, forbidden) {
				return nil, errors.New("unbounded audit query: " + forbidden)
			}
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 3*time.Second {
			t.Error("audit query needs its own bounded deadline")
		}
		for _, required := range []string{"MAX_EXECUTION_TIME(2000)", "NOT EXISTS", "FORCE INDEX (idx_audit_request)", "ORDER BY a.id DESC LIMIT ?"} {
			if !strings.Contains(q, required) {
				t.Errorf("missing bounded lookup: %s", required)
			}
		}
		if len(args) != 1 || args[0].Value != int64(21) {
			t.Errorf("first page must only fetch page_size+1: %v", args)
		}
		return auditRows(nil), nil
	})
	page, err := (&Store{db: db}).ListAudits(context.Background(), 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if page.Items == nil || len(page.Items) != 0 || page.NextCursor != "" || calls != 1 {
		t.Fatalf("empty page=%+v, query count=%d", page, calls)
	}
}

func TestListAuditsCursorAndLookahead(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ids        []int64
		wantCursor string
	}{
		{"lookahead", []int64{9007199254740995, 9007199254740994, 9007199254740993}, "9007199254740994"},
		{"exact last page", []int64{3, 2}, ""},
		{"short last page", []int64{1}, ""},
		{"empty last page", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.Scripted(t, func(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
				if !strings.Contains(q, "a.id < ? AND NOT EXISTS") || len(args) != 2 || args[0].Value != int64(9007199254740996) || args[1].Value != int64(3) {
					t.Fatalf("cursor must be an indexed exclusive bound: %s %v", q, args)
				}
				return auditRows(nil, tc.ids...), nil
			})
			page, err := (&Store{db: db}).ListAudits(context.Background(), 9007199254740996, 2)
			if err != nil {
				t.Fatal(err)
			}
			wantSize := min(2, len(tc.ids))
			if len(page.Items) != wantSize || page.PageSize != 2 || page.NextCursor != tc.wantCursor {
				t.Fatalf("page=%+v", page)
			}
			for i, item := range page.Items {
				if item.ID != uint64(tc.ids[i]) {
					t.Fatalf("unexpected item: %+v", item)
				}
			}
		})
	}
}

func TestListAuditsTimeout(t *testing.T) {
	t.Run("caller deadline", func(t *testing.T) {
		db := testdb.Scripted(t, func(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		if _, err := (&Store{db: db}).ListAudits(ctx, 0, 20); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("caller deadline not preserved: %v", err)
		}
	})
	for _, readingRows := range []bool{false, true} {
		t.Run(fmt.Sprintf("server budget readingRows=%v", readingRows), func(t *testing.T) {
			db := testdb.Scripted(t, func(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
				err := &mysql.MySQLError{Number: 3024, Message: "maximum statement execution time exceeded"}
				if readingRows {
					return auditRows(err, 2), nil
				}
				return nil, err
			})
			page, err := (&Store{db: db}).ListAudits(context.Background(), 0, 20)
			if !errors.Is(err, context.DeadlineExceeded) || len(page.Items) != 0 {
				t.Fatalf("timeout must discard partial results: %+v, %v", page, err)
			}
		})
	}
}

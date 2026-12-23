package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/yogel/db-access-gateway/internal/authz"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/masking"
	"github.com/yogel/db-access-gateway/internal/sqlguard"
)

type metadataConnector struct {
	query func(string) (driver.Rows, error)
}

func (c metadataConnector) Connect(context.Context) (driver.Conn, error) { return metadataConn{c}, nil }
func (c metadataConnector) Driver() driver.Driver                        { return metadataDriver{} }

type metadataDriver struct{}

func (metadataDriver) Open(string) (driver.Conn, error) { return nil, errors.New("use connector") }

type metadataConn struct{ metadataConnector }

func (metadataConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (metadataConn) Close() error              { return nil }
func (metadataConn) Begin() (driver.Tx, error) { return nil, errors.New("unexpected transaction") }
func (c metadataConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	return c.query(q)
}

type metadataRows struct {
	columns []string
	values  [][]driver.Value
	err     error
}

func (r *metadataRows) Columns() []string { return r.columns }
func (r *metadataRows) Close() error      { return nil }
func (r *metadataRows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		if r.err != nil {
			return r.err
		}
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}

func TestReadIndexes(t *testing.T) {
	for _, modern := range []bool{false, true} {
		t.Run(map[bool]string{false: "mysql57", true: "mysql8"}[modern], func(t *testing.T) {
			columns := strings.Split("Table,Non_unique,Key_name,Seq_in_index,Column_name,Collation,Cardinality,Sub_part,Packed,Null,Index_type,Comment,Index_comment", ",")
			values := [][]driver.Value{
				{"order", int64(1), "idx_user_time", int64(2), "created_at", "D", nil, nil, nil, "", "BTREE", "", ""},
				{"order", int64(0), "PRIMARY", int64(1), "id", "A", int64(100), nil, nil, "", "BTREE", "", ""},
				{"order", int64(1), "idx_user_time", int64(1), "user_id", "A", int64(80), int64(16), nil, "", "BTREE", "", ""},
			}
			if modern {
				columns = append(columns, "Visible", "Expression")
				for i := range values {
					values[i] = append(values[i], "YES", nil)
				}
				values = append(values, []driver.Value{"order", int64(1), "idx_expression", int64(1), nil, "A", nil, nil, nil, "", "BTREE", "", "", "NO", "lower(`name`)"})
			}
			db := sql.OpenDB(metadataConnector{query: func(q string) (driver.Rows, error) {
				if q != "SHOW INDEX FROM `app`.`a``b`" {
					t.Fatalf("unsafe or incorrect table quoting: %s", q)
				}
				return &metadataRows{columns: columns, values: values}, nil
			}})
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Errorf("close test database: %v", err)
				}
			})
			indexes, err := readIndexes(context.Background(), db, "app", "a`b")
			if err != nil {
				t.Fatal(err)
			}
			if len(indexes) != len(values) || indexes[0].Name != "PRIMARY" || indexes[0].NonUnique || *indexes[0].ColumnName != "id" {
				t.Fatalf("primary index=%+v", indexes)
			}
			parts := indexes[len(indexes)-2:]
			if !parts[0].NonUnique || parts[0].Sequence != 1 || *parts[0].ColumnName != "user_id" || *parts[0].SubPart != 16 ||
				parts[1].Sequence != 2 || *parts[1].ColumnName != "created_at" || *parts[1].Collation != "D" || parts[1].Cardinality != nil {
				t.Fatalf("compound index order/details=%+v", parts)
			}
			if modern && (indexes[1].ColumnName != nil || *indexes[1].Expression != "lower(`name`)" || *indexes[1].Visible != "NO") {
				t.Fatalf("functional index=%+v", indexes[1])
			}
		})
	}
}

func TestReadIndexesEmptyAndFailure(t *testing.T) {
	for _, failure := range []string{"", "query", "rows"} {
		t.Run(failure, func(t *testing.T) {
			db := sql.OpenDB(metadataConnector{query: func(string) (driver.Rows, error) {
				if failure == "query" {
					return nil, errors.New("private target error")
				}
				rows := &metadataRows{columns: []string{"Key_name"}}
				if failure == "rows" {
					rows.err = errors.New("rows failed")
				}
				return rows, nil
			}})
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Errorf("close test database: %v", err)
				}
			})
			indexes, err := readIndexes(context.Background(), db, "app", "users")
			if failure == "" && (err != nil || indexes == nil || len(indexes) != 0) {
				t.Fatalf("empty indexes=%v, error=%v", indexes, err)
			}
			if failure != "" && (err == nil || strings.Contains(err.Error(), "private")) {
				t.Fatalf("failure not propagated safely: %v", err)
			}
		})
	}
}

func TestMetadataQueryPolicy(t *testing.T) {
	rules := []control.MaskRule{{TableName: "users", ColumnName: "mobile", Mode: "full"}}
	fields := []masking.Field{{Table: "users", Column: "mobile", Type: "varchar", TableType: "BASE TABLE"}}
	for _, prefix := range []string{"", "EXPLAIN "} {
		plan, err := sqlguard.Inspect(prefix+"SELECT mobile FROM users WHERE mobile=? LIMIT 10", "app")
		if err != nil {
			t.Fatal(err)
		}
		status, refs, output, err := queryPolicy(plan, rules, fields)
		if err != nil || status != "complete" || len(refs) != 2 {
			t.Fatalf("%s: status=%s, refs=%+v, error=%v", prefix, status, refs, err)
		}
		if prefix == "" && (len(output) != 1 || output[0].Mode != "full") {
			t.Fatalf("SELECT lost business output masking: %+v", output)
		}
		if prefix != "" && output != nil {
			t.Fatalf("execution plan must not use business column positions: %+v", output)
		}
	}
	plan, err := sqlguard.Inspect("SHOW INDEX FROM users", "app")
	if err != nil {
		t.Fatal(err)
	}
	status, refs, output, err := queryPolicy(plan, rules, nil)
	if err != nil || status != "complete" || len(refs) != 0 || output != nil {
		t.Fatalf("index metadata blocked by business masking: %s %+v %+v %v", status, refs, output, err)
	}
	plan, err = sqlguard.Inspect("EXPLAIN SELECT custom_function(mobile) FROM users WHERE mobile=? LIMIT 10", "app")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := queryPolicy(plan, rules, fields); err == nil {
		t.Fatal("EXPLAIN bypassed masked-resource function restrictions")
	}
}

func TestMetadataQueryPermissions(t *testing.T) {
	for _, tc := range []struct {
		sql     string
		allowed bool
	}{
		{"SHOW INDEX FROM users", true},
		{"EXPLAIN SELECT id FROM users WHERE id=1 LIMIT 10", false},
	} {
		plan, err := sqlguard.Inspect(tc.sql, "app")
		if err != nil {
			t.Fatal(err)
		}
		decision := authz.Evaluate([]control.Grant{{Action: "schema_read"}}, plan.Action)
		if decision.Allowed != tc.allowed {
			t.Fatalf("schema_read permission for %s: %+v", tc.sql, decision)
		}
	}
}

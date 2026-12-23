// Package testdb provides database fixtures for tests: a disposable MySQL
// schema, and a scripted connection for tests that need no server.
package testdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Config reads TEST_MYSQL_DSN and skips the test when it is not set. The account
// needs CREATE/DROP DATABASE on a disposable server; never use production.
func Config(t testing.TB) *mysql.Config {
	t.Helper()
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN is not set (disposable MySQL required)")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid TEST_MYSQL_DSN")
	}
	return cfg
}

// Open returns a pool that is closed when the test ends.
func Open(t testing.TB, cfg *mysql.Config) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// NewDatabase creates an empty schema, drops it when the test ends, and returns
// a configuration that selects it.
func NewDatabase(t testing.TB) *mysql.Config {
	t.Helper()
	cfg := Config(t)
	cfg.DBName = ""
	admin := Open(t, cfg)
	name := fmt.Sprintf("gateway_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE " + name) })
	cfg.DBName = name
	return cfg
}

type QueryFunc func(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error)

// Scripted returns a pool whose queries are answered by query.
func Scripted(t testing.TB, query QueryFunc) *sql.DB {
	db := sql.OpenDB(connector{query})
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Rows yields Values and then Err, or a normal end when Err is nil.
type Rows struct {
	Names  []string
	Values [][]driver.Value
	Err    error
}

func (r *Rows) Columns() []string { return r.Names }
func (r *Rows) Close() error      { return nil }
func (r *Rows) Next(dest []driver.Value) error {
	if len(r.Values) == 0 {
		if r.Err != nil {
			return r.Err
		}
		return io.EOF
	}
	copy(dest, r.Values[0])
	r.Values = r.Values[1:]
	return nil
}

type connector struct{ query QueryFunc }

func (c connector) Connect(context.Context) (driver.Conn, error) { return conn(c), nil }
func (c connector) Driver() driver.Driver                        { return c }
func (c connector) Open(string) (driver.Conn, error)             { return conn(c), nil }

type conn struct{ query QueryFunc }

func (conn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unexpected prepare") }
func (conn) Close() error                        { return nil }
func (conn) Begin() (driver.Tx, error)           { return nil, errors.New("unexpected transaction") }
func (c conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(ctx, query, args)
}

package target

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/yogel/db-access-gateway/internal/control"
)

const heavyScanSQL = "SELECT COUNT(*) FROM information_schema.COLUMNS a, information_schema.COLUMNS b, information_schema.COLUMNS c WHERE a.ORDINAL_POSITION > 0"

// Opt-in only: use a disposable MySQL instance, never a production DSN.
func TestExecutionMySQLCancellation(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN is not set (disposable MySQL required)")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	if cfg.Net != "tcp" || cfg.Passwd == "" {
		t.Fatal("test DSN must use tcp and a password")
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		t.Fatal("invalid test address")
	}
	portNo, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatal("invalid test port")
	}
	resource := control.Resource{Host: host, Port: uint16(portNo), DatabaseName: cfg.DBName, Username: cfg.User, Password: cfg.Passwd, TLSMode: "disabled"}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("open fixture failed")
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	observer, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("open observer failed")
	}
	defer observer.Close()
	for _, mode := range []string{"manual", "deadline", "parameterized", "server_timeout"} {
		t.Run(mode, func(t *testing.T) {
			budget := 5 * time.Second
			if mode == "deadline" {
				budget = 1500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), budget)
			defer cancel()
			execution, err := StartExecution(ctx, db, resource, "integration")
			if err != nil {
				t.Fatal(err)
			}
			defer execution.Close()
			// Disable the SELECT backstop only in cancellation fixtures so a
			// passing test proves KILL worked, not a competing server timer.
			if mode != "server_timeout" {
				if _, err := execution.conn.ExecContext(execution.ctx, "SET SESSION max_execution_time=0"); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := execution.conn.ExecContext(execution.ctx, "SET SESSION max_execution_time=200"); err != nil {
					t.Fatal(err)
				}
			}
			var connectionID uint64
			if err := execution.conn.QueryRowContext(execution.ctx, "SELECT CONNECTION_ID()").Scan(&connectionID); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				query := "SELECT SLEEP(30), 1"
				var args []any
				if mode == "parameterized" {
					query = "SELECT SLEEP(?), 1"
					args = []any{30}
				}
				if mode == "server_timeout" {
					// An interrupted SLEEP() returns 1 instead of an error, so the
					// server timer needs a real scan to raise 3024.
					query = heavyScanSQL
				}
				rows, err := execution.conn.QueryContext(execution.ctx, query, args...)
				if rows != nil {
					for rows.Next() {
					}
					if err == nil {
						err = rows.Err()
					}
					rows.Close()
				}
				result <- err
			}()
			// Confirm the server is executing the statement before cancellation.
			checkCtx, finish := context.WithTimeout(context.Background(), 5*time.Second)
			defer finish()
			for {
				var running int
				if err := observer.QueryRowContext(checkCtx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID=? AND (INFO LIKE 'SELECT SLEEP%' OR INFO = ?)", connectionID, heavyScanSQL).Scan(&running); err != nil {
					t.Fatal(err)
				}
				if running == 1 {
					break
				}
				select {
				case <-checkCtx.Done():
					t.Fatal("fixture query never became active")
				case <-time.After(10 * time.Millisecond):
				}
			}
			if mode == "manual" || mode == "parameterized" {
				cancel()
			}
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("long query completed without cancellation error")
				}
				if mode == "server_timeout" {
					var myErr *mysql.MySQLError
					if !errors.As(err, &myErr) || myErr.Number != 3024 {
						t.Fatalf("expected server timeout 3024, got %v", err)
					}
				}
			case <-checkCtx.Done():
				t.Fatal("query did not stop")
			}
			if mode != "server_timeout" {
				// The cancellation must report that the thread left PROCESSLIST,
				// not merely that KILL was sent.
				if status := execution.CancellationStatus(); status != CancelConfirmed {
					t.Fatalf("cancellation status %q, want confirmed", status)
				}
				// Check before closing Execution: local cleanup must not mask
				// a failed server-side KILL. A Killed thread may need cleanup.
				for {
					var remaining int
					if err := observer.QueryRowContext(checkCtx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID=?", connectionID).Scan(&remaining); err != nil {
						t.Fatal(err)
					}
					if remaining == 0 {
						break
					}
					select {
					case <-checkCtx.Done():
						t.Fatal("cancelled server thread remains")
					case <-time.After(10 * time.Millisecond):
					}
				}
			}
			execution.Close()
		})
	}
}

// Opt-in: creates and drops its own schema on a disposable MySQL.
func TestExecutionMySQLWriteCancellation(t *testing.T) {
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN is not set (disposable MySQL required)")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || cfg.Passwd == "" {
		t.Fatal("test DSN must use tcp and a password")
	}
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close() }()
	cfg.DBName = fmt.Sprintf("gateway_lock_%d", time.Now().UnixNano())
	defer func() { _, _ = admin.Exec("DROP DATABASE IF EXISTS " + cfg.DBName) }()
	for _, statement := range []string{
		"CREATE DATABASE " + cfg.DBName,
		"CREATE TABLE " + cfg.DBName + ".lock_target (id INT PRIMARY KEY, v INT NOT NULL)",
		"INSERT INTO " + cfg.DBName + ".lock_target VALUES (1, 0)",
	} {
		if _, err := admin.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	dsn = cfg.FormatDSN()
	host, port, _ := net.SplitHostPort(cfg.Addr)
	portNo, _ := strconv.ParseUint(port, 10, 16)
	resource := control.Resource{Host: host, Port: uint16(portNo), DatabaseName: cfg.DBName, Username: cfg.User, Password: cfg.Passwd, TLSMode: "disabled"}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	observer, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = observer.Close() }()
	readValue := func() int {
		var v int
		if err := observer.QueryRow("SELECT v FROM lock_target WHERE id=1").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := readValue()
	for _, mode := range []string{"kill", "lock_timer"} {
		t.Run(mode, func(t *testing.T) {
			// Hold the row lock so the gateway's UPDATE blocks in lock wait.
			holder, err := observer.BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = holder.Rollback() }()
			if _, err := holder.Exec("SELECT v FROM lock_target WHERE id=1 FOR UPDATE"); err != nil {
				t.Fatal(err)
			}
			// Distinct statement text per case so PROCESSLIST identifies it.
			update := "UPDATE lock_target SET v=v+1 WHERE id=1 AND v >= 0"
			budget := 5 * time.Second
			if mode == "lock_timer" {
				update = "UPDATE lock_target SET v=v+1 WHERE id=1 AND v > -1"
				// A 3.5s budget gives a 2s lock wait limit (floor - 1).
				budget = 3500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), budget)
			defer cancel()
			var execution *Execution
			if mode == "kill" {
				execution, err = StartExecution(ctx, db, resource, "integration-write")
			} else {
				// KILL is slow and then fails. Holding the callback past the lock
				// wait timeout keeps the driver context alive, so the only thing
				// that can end the UPDATE is the server's own timer (1205).
				execution, err = startExecution(ctx, db, nil, func(killCtx context.Context, _ uint64, _ string) (killOutcome, error) {
					select {
					case <-time.After(4500 * time.Millisecond):
					case <-killCtx.Done():
					}
					return killOutcome{status: CancelFailed}, errors.New("kill denied")
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			defer execution.Close()
			var connectionID uint64
			if err := execution.conn.QueryRowContext(execution.ctx, "SELECT CONNECTION_ID()").Scan(&connectionID); err != nil {
				t.Fatal(err)
			}
			tx, err := execution.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			started := time.Now()
			result := make(chan error, 1)
			go func() {
				_, err := tx.ExecContext(execution.Context(), update)
				result <- err
			}()
			// Prove the UPDATE reached the server and is waiting on the lock
			// before anything is cancelled.
			waitThreadRunning(t, observer, connectionID, update, time.Second)
			switch mode {
			case "kill":
				cancelled := time.Now()
				cancel()
				if err := <-result; err == nil {
					t.Fatal("blocked write completed")
				}
				if status := execution.CancellationStatus(); status != CancelConfirmed {
					t.Fatalf("cancellation status %q, want confirmed", status)
				}
				waitThreadGone(t, observer, connectionID, 2*time.Second)
				t.Logf("thread gone %s after cancellation", time.Since(cancelled).Round(time.Millisecond))
			case "lock_timer":
				err := <-result
				elapsed := time.Since(started)
				var myErr *mysql.MySQLError
				if !errors.As(err, &myErr) || myErr.Number != 1205 {
					t.Fatalf("expected server lock wait timeout 1205, got %v", err)
				}
				// The 2s limit fires at about 2s on 8.x and about 3s on 5.7; both
				// are inside the 3.5s budget. The fake KILL fails only 4.5s after
				// the deadline, so 1205 here must come from the server timer.
				if elapsed < 1800*time.Millisecond || elapsed > 3500*time.Millisecond {
					t.Fatalf("lock wait ended after %s, want within the 3.5s budget", elapsed)
				}
				t.Logf("server lock wait timeout after %s", elapsed.Round(time.Millisecond))
			}
			_ = holder.Rollback()
			if got := readValue(); got != before {
				t.Fatalf("cancelled write changed row: %d -> %d", before, got)
			}
		})
	}
}

func waitThreadGone(t *testing.T, observer *sql.DB, id uint64, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		var n int
		if err := observer.QueryRow("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID=?", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled server thread remains")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitThreadRunning waits until the thread is executing exactly statement.
func waitThreadRunning(t *testing.T, observer *sql.DB, id uint64, statement string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		var n int
		if err := observer.QueryRow("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID=? AND COMMAND='Query' AND INFO=?", id, statement).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("statement never became active on the server")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

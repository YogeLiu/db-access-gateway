package target

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type executionConnector struct {
	started, killed chan struct{}
	closed          atomic.Int32
	limit           atomic.Bool
	timeoutMS       atomic.Int64
	uuid            string
	kills           atomic.Int32
	setupErr        error
	killErr         error
	commitErr       error
	commitStarted   chan struct{}
	commitRelease   chan struct{}
	commits         atomic.Int32
	startedOnce     sync.Once
	// listedPolls is how many PROCESSLIST polls still see the killed thread;
	// a negative value keeps it listed forever.
	listedPolls atomic.Int32
	polls       atomic.Int32
	lockWaitS   atomic.Int64
	confirmErr  error
	// failAfterPolls makes polls after this many return confirmErr.
	failAfterPolls int32
}

func (c *executionConnector) Connect(context.Context) (driver.Conn, error) {
	return &executionConn{c}, nil
}
func (c *executionConnector) Driver() driver.Driver { return executionDriver{} }

type executionDriver struct{}

func (executionDriver) Open(string) (driver.Conn, error) { return nil, errors.New("unexpected Open") }

type executionConn struct{ c *executionConnector }

func (c *executionConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected Prepare")
}
func (c *executionConn) Begin() (driver.Tx, error) { return &executionTx{c.c}, nil }
func (c *executionConn) Close() error              { c.c.closed.Add(1); return nil }
func (c *executionConn) ExecContext(ctx context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.HasPrefix(q, "KILL CONNECTION ") {
		c.c.kills.Add(1)
		return driver.RowsAffected(0), c.c.killErr
	}
	if strings.HasPrefix(q, "SET SESSION innodb_lock_wait_timeout = ") {
		var a, b int64
		if _, err := fmt.Sscanf(q, "SET SESSION innodb_lock_wait_timeout = %d, lock_wait_timeout = %d", &a, &b); err != nil {
			return nil, err
		}
		if a != b {
			return nil, errors.New("lock wait timeouts differ")
		}
		c.c.lockWaitS.Store(a)
		return driver.RowsAffected(0), nil
	}
	if !strings.HasPrefix(q, "SET SESSION max_execution_time = ") {
		return nil, errors.New("unexpected exec")
	}
	if c.c.setupErr != nil {
		return nil, c.c.setupErr
	}
	var ms int64
	_, _ = fmt.Sscanf(q, "SET SESSION max_execution_time = %d", &ms)
	c.c.timeoutMS.Store(ms)
	c.c.limit.Store(true)
	return driver.RowsAffected(0), nil
}
func (c *executionConn) QueryContext(ctx context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	if q == "SELECT CONNECTION_ID(), @@server_uuid" {
		return &identityRows{values: []driver.Value{int64(42), c.c.uuid}}, nil
	}
	if q == "SELECT @@server_uuid" {
		return &identityRows{values: []driver.Value{c.c.uuid}}, nil
	}
	if q == "SELECT 1" {
		return &idRows{}, nil
	}
	if strings.HasPrefix(q, "SELECT COMMAND, IFNULL(STATE, ''), IFNULL(TIME, 0) FROM information_schema.PROCESSLIST") {
		n := c.c.polls.Add(1)
		if c.c.confirmErr != nil && n > c.c.failAfterPolls {
			return nil, c.c.confirmErr
		}
		if left := c.c.listedPolls.Load(); left != 0 {
			if left > 0 {
				c.c.listedPolls.Add(-1)
			}
			return &identityRows{values: []driver.Value{"Killed", "rolling back", int64(3)}}, nil
		}
		return &identityRows{done: true}, nil
	}
	c.c.startedOnce.Do(func() { close(c.c.started) })
	select {
	case <-c.c.killed:
		return nil, errors.New("server killed connection")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type idRows struct{ read bool }

func (*idRows) Columns() []string { return []string{"id"} }
func (*idRows) Close() error      { return nil }
func (r *idRows) Next(v []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	v[0] = int64(42)
	return nil
}

func TestExecutionCancellation(t *testing.T) {
	for _, mode := range []string{"manual", "deadline", "kill_failure"} {
		t.Run(mode, func(t *testing.T) {
			fixture := &executionConnector{started: make(chan struct{}), killed: make(chan struct{})}
			db := sql.OpenDB(fixture)
			defer func() { _ = db.Close() }()
			// A saturated pool cannot prevent the independent cancellation callback.
			db.SetMaxOpenConns(1)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			if mode == "deadline" {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 40*time.Millisecond)
			}
			defer cancel()
			killed := make(chan uint64, 1)
			e, err := startExecution(ctx, db, nil, func(kctx context.Context, id uint64, uuid string) (killOutcome, error) {
				if kctx.Err() != nil {
					t.Error("kill inherited cancelled context")
				}
				if fixture.closed.Load() != 0 {
					t.Error("connection closed before kill")
				}
				killed <- id
				if mode == "kill_failure" {
					return killOutcome{status: CancelFailed}, errors.New("kill denied")
				}
				close(fixture.killed)
				return killOutcome{status: CancelConfirmed}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { _, err := e.QueryContext(ctx, "SELECT expensive"); result <- err }()
			<-fixture.started
			if mode != "deadline" {
				cancel()
			}
			select {
			case id := <-killed:
				if id != 42 {
					t.Fatalf("wrong connection %d", id)
				}
			case <-time.After(time.Second):
				t.Fatal("SQL was not killed")
			}
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("cancel succeeded unexpectedly")
				}
			case <-time.After(time.Second):
				t.Fatal("query did not exit")
			}
			e.Close()
			if fixture.closed.Load() != 1 {
				t.Fatal("cancelled connection was returned to pool")
			}
			if !fixture.limit.Load() {
				t.Fatal("server timeout missing")
			}
		})
	}
}

func TestExecutionSuccessDoesNotKillReusedConnection(t *testing.T) {
	fixture := &executionConnector{started: make(chan struct{}), killed: make(chan struct{})}
	db := sql.OpenDB(fixture)
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	var kills atomic.Int32
	e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
		kills.Add(1)
		return killOutcome{status: CancelConfirmed}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.QueryContext(ctx, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	e.Close()
	cancel()
	rows, err = db.QueryContext(context.Background(), "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	if kills.Load() != 0 {
		t.Fatal("late cancellation killed next query")
	}
}

func TestExecutionCloseWaitsForKill(t *testing.T) {
	fixture := &executionConnector{started: make(chan struct{}), killed: make(chan struct{})}
	db := sql.OpenDB(fixture)
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	entered, release := make(chan struct{}), make(chan struct{})
	e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
		close(entered)
		<-release
		return killOutcome{status: CancelConfirmed}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	<-entered
	done := make(chan struct{})
	go func() { e.Close(); close(done) }()
	select {
	case <-done:
		t.Fatal("released original connection before KILL finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close blocked")
	}
}

type identityRows struct {
	values []driver.Value
	read   bool
	done   bool
}

func (r *identityRows) Columns() []string {
	if r.done {
		return []string{"COMMAND", "STATE", "TIME"}
	}
	return make([]string, len(r.values))
}
func (*identityRows) Close() error { return nil }
func (r *identityRows) Next(v []driver.Value) error {
	if r.read || r.done {
		return io.EOF
	}
	r.read = true
	copy(v, r.values)
	return nil
}

type executionTx struct{ c *executionConnector }

func (t *executionTx) Rollback() error { return nil }
func (t *executionTx) Commit() error {
	t.c.commits.Add(1)
	if t.c.commitStarted != nil {
		close(t.c.commitStarted)
		<-t.c.commitRelease
	}
	return t.c.commitErr
}

func TestKillConnectionChecksBackendBeforeKill(t *testing.T) {
	for _, tc := range []struct {
		name, uuid string
		wantErr    bool
		wantKills  int32
	}{
		{"same", "server-a", false, 1}, {"different", "server-b", true, 0}, {"empty", "", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &executionConnector{uuid: tc.uuid}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, err = killConnection(context.Background(), conn, 42, "server-a")
			if (err != nil) != tc.wantErr || f.kills.Load() != tc.wantKills {
				t.Fatalf("err=%v kills=%d", err, f.kills.Load())
			}
		})
	}
}

func TestCommitCancellationBoundary(t *testing.T) {
	for _, mode := range []string{"cancel_before", "cancel_during", "commit_error"} {
		t.Run(mode, func(t *testing.T) {
			f := &executionConnector{commitStarted: make(chan struct{}), commitRelease: make(chan struct{})}
			if mode == "commit_error" {
				f.commitErr = errors.New("lost COMMIT response")
			}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var kills atomic.Int32
			e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
				kills.Add(1)
				return killOutcome{status: CancelConfirmed}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			tx, err := e.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if mode == "cancel_before" {
				cancel()
				if err := e.Commit(ctx, tx); !errors.Is(err, context.Canceled) {
					t.Fatalf("got %v", err)
				}
				if f.commits.Load() != 0 {
					t.Fatal("cancelled transaction committed")
				}
				return
			}
			result := make(chan error, 1)
			go func() { result <- e.Commit(ctx, tx) }()
			<-f.commitStarted
			cancel()
			if kills.Load() != 0 {
				t.Fatal("KILL raced with COMMIT")
			}
			close(f.commitRelease)
			err = <-result
			if mode == "commit_error" && !errors.Is(err, ErrCommitUnknown) {
				t.Fatalf("expected unknown outcome, got %v", err)
			}
			if mode == "cancel_during" && err != nil {
				t.Fatalf("successful COMMIT misreported: %v", err)
			}
			if kills.Load() != 0 {
				t.Fatal("late KILL after COMMIT")
			}
		})
	}
}

func TestExecutionTimeoutRefreshedAndConnectionDiscarded(t *testing.T) {
	f := &executionConnector{}
	db := sql.OpenDB(f)
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
		return killOutcome{status: CancelConfirmed}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := f.timeoutMS.Load()
	time.Sleep(20 * time.Millisecond)
	rows, err := e.QueryContext(ctx, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	if f.timeoutMS.Load() >= initial {
		t.Fatal("main SELECT reused stale budget")
	}
	e.Close()
	if f.closed.Load() != 1 {
		t.Fatal("session timeout leaked into pooled connection")
	}
}

func TestExecutionCloseRacesCancellation(t *testing.T) {
	for i := 0; i < 50; i++ {
		f := &executionConnector{}
		db := sql.OpenDB(f)
		ctx, cancel := context.WithCancel(context.Background())
		e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
			if f.closed.Load() != 0 {
				t.Error("KILL attempted after releasing original connection")
			}
			return killOutcome{status: CancelConfirmed}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan struct{})
		go func() { <-start; cancel(); close(done) }()
		close(start)
		e.Close()
		<-done
		_ = db.Close()
	}
}

func TestKillConnectionUnknownThreadAndFailure(t *testing.T) {
	for _, number := range []uint16{1094, 1095} {
		t.Run(fmt.Sprint(number), func(t *testing.T) {
			f := &executionConnector{uuid: "server-a", killErr: &mysql.MySQLError{Number: number}}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, err = killConnection(context.Background(), conn, 42, "server-a")
			if (number == 1094) != (err == nil) {
				t.Fatalf("unexpected kill result: %v", err)
			}
		})
	}
}

func TestUnsupportedTimeoutFailsBeforeBusinessQuery(t *testing.T) {
	f := &executionConnector{setupErr: &mysql.MySQLError{Number: 1193}}
	db := sql.OpenDB(f)
	defer func() { _ = db.Close() }()
	_, err := startExecution(context.Background(), db, nil, func(context.Context, uint64, string) (killOutcome, error) {
		return killOutcome{status: CancelConfirmed}, nil
	})
	if err == nil || !strings.Contains(err.Error(), "query not executed") {
		t.Fatalf("got %v", err)
	}
	if f.closed.Load() != 1 {
		t.Fatal("failed setup connection not discarded")
	}
}

func TestCancellationUsesIndependentPool(t *testing.T) {
	original := &executionConnector{uuid: "server-a", started: make(chan struct{}), killed: make(chan struct{})}
	queryPool := sql.OpenDB(original)
	defer func() { _ = queryPool.Close() }()
	queryPool.SetMaxOpenConns(1)
	killer := &executionConnector{uuid: "server-a"}
	killPool := sql.OpenDB(killer)
	defer func() { _ = killPool.Close() }()
	killPool.SetMaxIdleConns(0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e, err := startExecution(ctx, queryPool, nil, func(ctx context.Context, id uint64, uuid string) (killOutcome, error) {
		return killPoolConnection(ctx, killPool, id, uuid)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	result := make(chan error, 1)
	go func() { _, err := e.QueryContext(ctx, "SELECT expensive"); result <- err }()
	<-original.started
	cancel()
	select {
	case <-result:
	case <-time.After(time.Second):
		t.Fatal("saturated query pool blocked KILL")
	}
	e.Close()
	if killer.kills.Load() != 1 {
		t.Fatalf("KILL commands=%d", killer.kills.Load())
	}
	if killer.closed.Load() != 1 {
		t.Fatal("identity check and KILL did not share one connection")
	}
}

func TestKillConnectionConfirmsThreadGone(t *testing.T) {
	for _, tc := range []struct {
		name   string
		listed int32
		want   CancelStatus
		state  string
	}{
		{"gone_after_polls", 2, CancelConfirmed, ""},
		{"still_listed", -1, CancelUnconfirmed, "rolling back"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &executionConnector{uuid: "server-a"}
			f.listedPolls.Store(tc.listed)
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			outcome, err := killConnection(ctx, conn, 42, "server-a")
			if err != nil {
				t.Fatal(err)
			}
			if outcome.status != tc.want || outcome.state != tc.state {
				t.Fatalf("outcome=%+v", outcome)
			}
			if f.kills.Load() != 1 {
				t.Fatalf("KILL commands=%d", f.kills.Load())
			}
			if tc.want == CancelConfirmed && f.polls.Load() != 3 {
				t.Fatalf("expected confirmation after 3 polls, got %d", f.polls.Load())
			}
		})
	}
}

func TestKillConnectionOutcomeStatuses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		uuid    string
		killErr error
		want    CancelStatus
		wantErr bool
	}{
		{"unknown_thread", "server-a", &mysql.MySQLError{Number: 1094}, CancelAlreadyGone, false},
		{"denied", "server-a", &mysql.MySQLError{Number: 1095}, CancelFailed, true},
		{"backend_mismatch", "server-b", nil, CancelFailed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &executionConnector{uuid: tc.uuid, killErr: tc.killErr}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			outcome, err := killConnection(context.Background(), conn, 42, "server-a")
			if outcome.status != tc.want || (err != nil) != tc.wantErr {
				t.Fatalf("outcome=%+v err=%v", outcome, err)
			}
			if f.polls.Load() != 0 {
				t.Fatal("confirmation polled without an accepted KILL")
			}
		})
	}
}

func TestExecutionReportsCancellationStatus(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
		kill   killOutcome
		err    error
		want   CancelStatus
	}{
		{"not_requested", false, killOutcome{}, nil, CancelNotRequested},
		{"confirmed", true, killOutcome{status: CancelConfirmed}, nil, CancelConfirmed},
		{"unconfirmed", true, killOutcome{status: CancelUnconfirmed}, nil, CancelUnconfirmed},
		{"error_is_failure", true, killOutcome{status: CancelConfirmed}, errors.New("connect refused"), CancelFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &executionConnector{}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered := make(chan struct{})
			e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
				close(entered)
				return tc.kill, tc.err
			})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if tc.cancel {
				cancel()
				<-entered
			}
			if got := e.CancellationStatus(); got != tc.want {
				t.Fatalf("status=%q want %q", got, tc.want)
			}
		})
	}
}

func TestBeginTxBoundsLockWaits(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget time.Duration
		want   int64
	}{
		{"floor_minus_one", 3500 * time.Millisecond, 2},
		{"minimum_one_second", 1500 * time.Millisecond, 1},
		{"no_deadline_cap", 0, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &executionConnector{}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			ctx := context.Background()
			if tc.budget > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.budget)
				defer cancel()
			}
			e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) { return killOutcome{}, nil })
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			tx, err := e.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if got := f.lockWaitS.Load(); got != tc.want {
				t.Fatalf("lock wait timeout=%d want %d", got, tc.want)
			}
		})
	}
}

// A caller that observed cancellation and then asks for the status must never
// stop the watcher before KILL: select picks randomly between ready channels.
func TestCancellationStatusAfterObservedCancelAlwaysKills(t *testing.T) {
	for i := 0; i < 300; i++ {
		f := &executionConnector{}
		db := sql.OpenDB(f)
		ctx, cancel := context.WithCancel(context.Background())
		var kills atomic.Int32
		e, err := startExecution(ctx, db, nil, func(context.Context, uint64, string) (killOutcome, error) {
			kills.Add(1)
			return killOutcome{status: CancelConfirmed}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		if ctx.Err() == nil {
			t.Fatal("cancel not observed")
		}
		status := e.CancellationStatus()
		e.Close()
		_ = db.Close()
		if kills.Load() != 1 || status != CancelConfirmed {
			t.Fatalf("iteration %d: kills=%d status=%q", i, kills.Load(), status)
		}
	}
}

func TestConfirmationQueryFailureIsNotReportedAsListed(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		wantPolls func(int32) bool
	}{
		{"broken_connection_stops", mysql.ErrInvalidConn, func(n int32) bool { return n == 1 }},
		{"transient_error_retries", errors.New("read timeout"), func(n int32) bool { return n > 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &executionConnector{uuid: "server-a", confirmErr: tc.err}
			db := sql.OpenDB(f)
			defer func() { _ = db.Close() }()
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			outcome, err := killConnection(ctx, conn, 42, "server-a")
			if err != nil {
				t.Fatal(err)
			}
			if outcome.status != CancelUnconfirmed || outcome.listed || outcome.confirmErr == nil {
				t.Fatalf("outcome=%+v", outcome)
			}
			if !tc.wantPolls(f.polls.Load()) {
				t.Fatalf("polls=%d", f.polls.Load())
			}
		})
	}
}

func TestConfirmationFailureAfterSnapshotIsUnknownNotRunning(t *testing.T) {
	f := &executionConnector{uuid: "server-a", confirmErr: mysql.ErrInvalidConn, failAfterPolls: 1}
	f.listedPolls.Store(-1)
	db := sql.OpenDB(f)
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	outcome, err := killConnection(ctx, conn, 42, "server-a")
	if err != nil {
		t.Fatal(err)
	}
	// First poll listed the thread, second poll lost the connection.
	if outcome.status != CancelUnconfirmed || outcome.listed || outcome.confirmErr == nil {
		t.Fatalf("outcome=%+v", outcome)
	}
	if outcome.command != "Killed" || outcome.observedAt.IsZero() {
		t.Fatalf("last snapshot not kept as history: %+v", outcome)
	}
	if f.polls.Load() != 2 {
		t.Fatalf("polls=%d, want stop after broken connection", f.polls.Load())
	}
}

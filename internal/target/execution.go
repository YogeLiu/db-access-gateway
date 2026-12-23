package target

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/yogel/db-access-gateway/internal/control"
)

// CancelStatus is the server-side outcome of a cancellation attempt. A KILL
// that the server accepted is not proof that the statement stopped: MySQL only
// flags the thread, which may linger (for example while rolling back).
type CancelStatus string

const (
	// CancelNotRequested means no KILL was attempted for this execution.
	CancelNotRequested CancelStatus = ""
	// CancelConfirmed means KILL was accepted and the thread left PROCESSLIST.
	CancelConfirmed CancelStatus = "confirmed"
	// CancelAlreadyGone means the verified backend no longer had the thread.
	CancelAlreadyGone CancelStatus = "already_gone"
	// CancelUnconfirmed means KILL was accepted but the thread was still
	// listed when the cancellation budget ran out.
	CancelUnconfirmed CancelStatus = "unconfirmed"
	// CancelFailed means KILL could not be delivered (connect, permission,
	// backend mismatch or timeout). Only the server-side timer remains.
	CancelFailed CancelStatus = "failed"
)

const (
	// cancellationBudget bounds connect, identity check, KILL and confirmation.
	cancellationBudget = 5 * time.Second
	killNetworkTimeout = 2 * time.Second
	confirmPollDelay   = 20 * time.Millisecond
)

type killOutcome struct {
	status  CancelStatus
	command string
	state   string
	seconds int64
	// listed is true only when the final confirmation poll succeeded and still
	// showed the thread. command/state/seconds and observedAt describe the last
	// successful snapshot, which may be older when the final poll failed.
	listed     bool
	observedAt time.Time
	confirmErr error
}

type killFunc func(ctx context.Context, connectionID uint64, serverUUID string) (killOutcome, error)

// Execution owns one physical connection until both SQL and cancellation finish.
// KILL CONNECTION (rather than KILL QUERY) also covers cancellation just before
// a statement is dispatched; the killed connection can never run another query.
type Execution struct {
	conn     *sql.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
	stopOnce sync.Once
	source   context.Context
	// status is written by the watcher before done is closed and read only
	// after waiting on done.
	status CancelStatus
}

// StartExecution pins a connection for one request. auditRequestID is only
// used to correlate cancellation logs with the audit record.
func StartExecution(ctx context.Context, db *sql.DB, resource control.Resource, auditRequestID string) (*Execution, error) {
	config, err := connectionConfig(resource)
	if err != nil {
		return nil, err
	}
	labels := []any{"resource_id", resource.ID, "audit_request_id", auditRequestID}
	return startExecution(ctx, db, labels, func(killCtx context.Context, connectionID uint64, serverUUID string) (killOutcome, error) {
		// Use the same database identity, but not the possibly saturated query pool.
		config.DialTimeout = killNetworkTimeout
		config.ReadTimeout = killNetworkTimeout
		config.WriteTimeout = killNetworkTimeout
		killer := &MySQLDB{}
		if err := killer.Connect(killCtx, config); err != nil {
			return killOutcome{status: CancelFailed}, err
		}
		defer func() { _ = killer.Close() }()
		return killPoolConnection(killCtx, killer.SQLDB(), connectionID, serverUUID)
	})
}

func startExecution(ctx context.Context, db *sql.DB, labels []any, kill killFunc) (*Execution, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	var connectionID uint64
	var serverUUID string
	if err := conn.QueryRowContext(ctx, "SELECT CONNECTION_ID(), @@server_uuid").Scan(&connectionID, &serverUUID); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := setExecutionTimeout(ctx, ctx, conn); err != nil {
		discardConnection(conn)
		return nil, err
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e := &Execution{conn: conn, ctx: runCtx, cancel: cancel, source: ctx, stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(e.done)
		select {
		case <-e.stop:
			// select picks randomly when both channels are ready. A caller that
			// already observed cancellation (ctx.Err is monotonic) must still get
			// a KILL; only a stop before cancellation skips it.
			if ctx.Err() == nil {
				return
			}
		case <-ctx.Done():
		}
		// Keep the original connection alive and pinned until KILL has completed.
		// Cancelling the driver's context first would only close its socket.
		started := time.Now()
		killCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), cancellationBudget)
		outcome, err := kill(killCtx, connectionID, serverUUID)
		finish()
		if err != nil {
			outcome.status = CancelFailed
		}
		e.status = outcome.status
		logCancellation(labels, ctx.Err(), connectionID, serverUUID, outcome, err, time.Since(started))
		cancel()
	}()
	return e, nil
}

func logCancellation(labels []any, cause error, connectionID uint64, serverUUID string, outcome killOutcome, err error, elapsed time.Duration) {
	reason := "cancelled"
	if errors.Is(cause, context.DeadlineExceeded) {
		reason = "deadline"
	}
	fields := append([]any{}, labels...)
	fields = append(fields, "connection_id", connectionID, "server_uuid", serverUUID, "cancel_reason", reason,
		"cancel_status", string(outcome.status), "elapsed_ms", elapsed.Milliseconds())
	switch {
	case err != nil:
		fields = append(fields, "error_type", fmt.Sprintf("%T", err), "error_code", cancellationErrorCode(err))
		slog.Error("target SQL cancellation failed", fields...)
	case outcome.status == CancelUnconfirmed && outcome.listed:
		fields = append(fields, "thread_command", outcome.command, "thread_state", outcome.state, "thread_time_s", outcome.seconds)
		slog.Error("target SQL still running after KILL", fields...)
	case outcome.status == CancelUnconfirmed:
		// The current state is unknown. A thread seen earlier is history, not
		// evidence that it is still running.
		fields = append(fields, "confirm_error_type", fmt.Sprintf("%T", outcome.confirmErr), "confirm_error_code", cancellationErrorCode(outcome.confirmErr))
		if !outcome.observedAt.IsZero() {
			fields = append(fields, "last_observed_command", outcome.command, "last_observed_state", outcome.state,
				"last_observed_time_s", outcome.seconds, "last_observed_age_ms", time.Since(outcome.observedAt).Milliseconds())
		}
		slog.Error("target SQL termination could not be confirmed", fields...)
	default:
		slog.Info("target SQL cancelled", fields...)
	}
}

func (e *Execution) Context() context.Context { return e.ctx }

// Err reports why the request that owns this execution ended, if it has.
func (e *Execution) Err() error { return e.source.Err() }

// CancellationStatus stops watching for new cancellations, waits for an
// already-started KILL and its confirmation, and returns the outcome.
func (e *Execution) CancellationStatus() CancelStatus {
	e.stopCancellation()
	return e.status
}

func (e *Execution) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := setExecutionTimeout(ctx, e.ctx, e.conn); err != nil {
		return nil, err
	}
	return e.conn.QueryContext(e.ctx, query, args...)
}

// BeginTx also bounds each row and metadata lock wait by the request budget:
// max_execution_time does not apply to DML, so a write blocked on a lock would
// otherwise outlive a failed KILL until innodb_lock_wait_timeout (50s default).
// The limits apply per lock acquisition, not to the statement as a whole; a
// statement waiting on several locks can exceed the budget. Only KILL (and its
// confirmation) bounds the whole statement.
func (e *Execution) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := setLockWaitTimeout(ctx, e.ctx, e.conn); err != nil {
		return nil, err
	}
	return e.conn.BeginTx(e.ctx, opts)
}

func (e *Execution) Close() {
	e.once.Do(func() {
		e.stopCancellation()
		e.cancel()
		// Discard even on success: database/sql can hand a connection straight
		// to a waiter despite MaxIdleConns=0, leaking our session timeout.
		discardConnection(e.conn)
	})
}

var errCancellationBackendMismatch = errors.New("cancellation backend differs from execution backend; KILL refused")

var ErrCommitUnknown = errors.New("commit outcome unknown; do not retry automatically")

// Commit stops cancellation before sending COMMIT. Once COMMIT is in flight,
// a network error cannot tell us whether the server committed the transaction.
func (e *Execution) Commit(ctx context.Context, tx *sql.Tx) error {
	e.stopCancellation()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.source.Err(); err != nil {
		return err
	}
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return ErrCommitUnknown
	}
	return nil
}

func (e *Execution) stopCancellation() {
	e.stopOnce.Do(func() { close(e.stop) })
	<-e.done
}

func discardConnection(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

// remainingBudget returns the request's remaining time, capped at the hard statement limit.
func remainingBudget(budget context.Context) (time.Duration, error) {
	if err := budget.Err(); err != nil {
		return 0, err
	}
	remaining := control.MaxStatementTimeoutMS * time.Millisecond
	if deadline, ok := budget.Deadline(); ok {
		left := time.Until(deadline)
		if left < time.Millisecond {
			return 0, context.DeadlineExceeded
		}
		if left < remaining {
			remaining = left
		}
	}
	return remaining, nil
}

func setExecutionTimeout(budget, run context.Context, conn *sql.Conn) error {
	remaining, err := remainingBudget(budget)
	if err != nil {
		return err
	}
	_, err = conn.ExecContext(run, fmt.Sprintf("SET SESSION max_execution_time = %d", remaining.Milliseconds()))
	var myErr *mysql.MySQLError
	if errors.As(err, &myErr) && myErr.Number == 1193 {
		return errors.New("target requires MySQL 5.7.8+ max_execution_time support; query not executed")
	}
	return err
}

func setLockWaitTimeout(budget, run context.Context, conn *sql.Conn) error {
	remaining, err := remainingBudget(budget)
	if err != nil {
		return err
	}
	// Both variables take whole seconds. MySQL 5.7
	// reports a row lock wait timeout about one second after the limit
	// (measured: limit 2s -> 1205 at 3.0s), so use floor(budget) - 1 to end
	// inside the budget. On 8.x the timer is precise and ends a second early.
	seconds := int64(remaining/time.Second) - 1
	if seconds < 1 {
		seconds = 1
	}
	_, err = conn.ExecContext(run, fmt.Sprintf("SET SESSION innodb_lock_wait_timeout = %d, lock_wait_timeout = %d", seconds, seconds))
	return err
}

func killPoolConnection(ctx context.Context, pool *sql.DB, connectionID uint64, serverUUID string) (killOutcome, error) {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return killOutcome{status: CancelFailed}, err
	}
	defer func() { _ = conn.Close() }()
	return killConnection(ctx, conn, connectionID, serverUUID)
}

// Identity check, KILL and confirmation must use the same physical connection.
// A pool-level query followed by Exec can use different backends (including
// with MaxIdle=0), and PROCESSLIST IDs are only meaningful per server.
func killConnection(ctx context.Context, conn *sql.Conn, connectionID uint64, serverUUID string) (killOutcome, error) {
	var currentUUID string
	if err := conn.QueryRowContext(ctx, "SELECT @@server_uuid").Scan(&currentUUID); err != nil {
		return killOutcome{status: CancelFailed}, err
	}
	if serverUUID == "" || currentUUID != serverUUID {
		return killOutcome{status: CancelFailed}, errCancellationBackendMismatch
	}
	_, err := conn.ExecContext(ctx, fmt.Sprintf("KILL CONNECTION %d", connectionID))
	var myErr *mysql.MySQLError
	if errors.As(err, &myErr) && myErr.Number == 1094 {
		return killOutcome{status: CancelAlreadyGone}, nil
	}
	if err != nil {
		return killOutcome{status: CancelFailed}, err
	}
	return confirmThreadGone(ctx, conn, connectionID), nil
}

// confirmThreadGone polls PROCESSLIST until the killed thread disappears. An
// account can always see its own threads, so no PROCESS privilege is needed.
// A failed confirmation query is reported as such, never as "still running":
// listed reflects only the final poll, so a failure after an earlier
// successful snapshot leaves the current state unknown.
func confirmThreadGone(ctx context.Context, conn *sql.Conn, connectionID uint64) killOutcome {
	last := killOutcome{status: CancelUnconfirmed}
	for {
		var command, state string
		var seconds int64
		err := conn.QueryRowContext(ctx, "SELECT COMMAND, IFNULL(STATE, ''), IFNULL(TIME, 0) FROM information_schema.PROCESSLIST WHERE ID = ?", connectionID).Scan(&command, &state, &seconds)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return killOutcome{status: CancelConfirmed}
		case err == nil:
			last = killOutcome{status: CancelUnconfirmed, command: command, state: state, seconds: seconds, listed: true, observedAt: time.Now()}
		default:
			// Keep the last snapshot as history only.
			last.listed = false
			last.confirmErr = err
			// The confirmation connection is unusable; further polls cannot succeed.
			if errors.Is(err, driver.ErrBadConn) || errors.Is(err, mysql.ErrInvalidConn) {
				return last
			}
		}
		select {
		case <-ctx.Done():
			return last
		case <-time.After(confirmPollDelay):
		}
	}
}

func cancellationErrorCode(err error) string {
	if errors.Is(err, errCancellationBackendMismatch) {
		return "backend_mismatch"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "kill_timeout"
	}
	var myErr *mysql.MySQLError
	if errors.As(err, &myErr) {
		return fmt.Sprintf("mysql_%d", myErr.Number)
	}
	return "kill_failed"
}

package query

import (
	"context"
	"errors"

	"github.com/go-sql-driver/mysql"

	"github.com/yogel/db-access-gateway/internal/target"
)

// classifyExecutionFailure maps a failure to an audit code and a client message.
// When the request was cancelled or timed out, the code carries the server-side
// termination outcome so that "KILL sent" is never reported as "SQL stopped":
//
//	query_cancelled / query_timeout                          thread confirmed gone (or statement already ended)
//	query_cancelled_unconfirmed / query_timeout_unconfirmed  KILL accepted, thread still listed
//	query_cancelled_kill_failed / query_timeout_kill_failed  KILL not delivered
func classifyExecutionFailure(status target.CancelStatus, requestErr, err error, fallbackCode, fallbackMessage string) (string, string) {
	var base, message string
	switch {
	case isServerTimeout(err):
		// The server's own timer ended the statement (max_execution_time for
		// SELECT, lock wait timeout for DML). That proves termination; a later
		// KILL outcome is logged, not audited here.
		return "query_timeout", "query timed out"
	case isStatementError(err):
		// The server rejected the statement on its own (for example 1062) before
		// any KILL could affect it. A later cancellation only cleans up the
		// connection; it must not replace the real failure.
		return executionErrorCode(err, fallbackCode), fallbackMessage
	case status == target.CancelNotRequested && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded):
		// The statement ended with its own error before any cancellation was
		// observed; nothing is left running, so report the real failure.
		return executionErrorCode(err, fallbackCode), fallbackMessage
	case errors.Is(requestErr, context.DeadlineExceeded):
		base, message = "query_timeout", "query timed out"
	case requestErr != nil:
		base, message = "query_cancelled", "query cancelled"
	default:
		return executionErrorCode(err, fallbackCode), fallbackMessage
	}
	if fallbackCode == "write_failed" {
		message += "; write not committed"
	}
	switch status {
	case target.CancelUnconfirmed:
		return base + "_unconfirmed", message + "; server-side termination not confirmed"
	case target.CancelFailed:
		return base + "_kill_failed", message + "; server-side termination failed"
	}
	return base, message
}

// 3024: max_execution_time exceeded; 1205: lock wait timeout exceeded.
func isServerTimeout(err error) bool {
	var myErr *mysql.MySQLError
	return errors.As(err, &myErr) && (myErr.Number == 3024 || myErr.Number == 1205)
}

// isStatementError reports a server error that the statement produced itself.
// Errors a KILL can cause are excluded: 1317 (query interrupted), 1927
// (connection killed), 2013 (lost connection) and 1053 (server shutdown).
// Driver-level errors (closed socket, EOF) are not MySQLError at all.
func isStatementError(err error) bool {
	var myErr *mysql.MySQLError
	if !errors.As(err, &myErr) {
		return false
	}
	switch myErr.Number {
	case 1317, 1927, 2013, 1053:
		return false
	}
	return true
}

func executionErrorCode(err error, fallback string) string {
	if errors.Is(err, context.Canceled) {
		return "query_cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "query_timeout"
	}
	return fallback
}

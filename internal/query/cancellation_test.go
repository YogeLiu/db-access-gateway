package query

import (
	"context"
	"errors"
	"testing"

	"github.com/go-sql-driver/mysql"

	"github.com/yogel/db-access-gateway/internal/target"
)

func TestClassifyExecutionFailure(t *testing.T) {
	queryErr := errors.New("server killed connection")
	for _, tc := range []struct {
		name        string
		status      target.CancelStatus
		requestErr  error
		err         error
		fallback    string
		wantCode    string
		wantMessage string
	}{
		{"plain_failure", target.CancelNotRequested, nil, queryErr, "query_failed", "query_failed", "query execution failed"},
		{"server_timer", target.CancelNotRequested, nil, &mysql.MySQLError{Number: 3024}, "query_failed", "query_timeout", "query timed out"},
		{"cancel_confirmed", target.CancelConfirmed, context.Canceled, queryErr, "query_failed", "query_cancelled", "query cancelled"},
		{"cancel_already_gone", target.CancelAlreadyGone, context.Canceled, queryErr, "query_failed", "query_cancelled", "query cancelled"},
		{"cancel_observed_by_caller", target.CancelNotRequested, context.Canceled, context.Canceled, "query_failed", "query_cancelled", "query cancelled"},
		{"own_error_before_cancel", target.CancelNotRequested, context.Canceled, queryErr, "query_failed", "query_failed", "query execution failed"},
		{"server_timer_beats_failed_kill", target.CancelFailed, context.DeadlineExceeded, &mysql.MySQLError{Number: 3024}, "query_failed", "query_timeout", "query timed out"},
		{"lock_timer_is_timeout", target.CancelFailed, context.DeadlineExceeded, &mysql.MySQLError{Number: 1205}, "write_failed", "query_timeout", "query timed out"},
		// Real race: 1062 returned, then the client cancelled and KILL ran.
		{"statement_error_then_cancel_confirmed", target.CancelConfirmed, context.Canceled, &mysql.MySQLError{Number: 1062}, "write_failed", "write_failed", "query execution failed"},
		{"statement_error_then_kill_failed", target.CancelFailed, context.Canceled, &mysql.MySQLError{Number: 1062}, "write_failed", "write_failed", "query execution failed"},
		{"interrupted_by_kill", target.CancelConfirmed, context.Canceled, &mysql.MySQLError{Number: 1317}, "query_failed", "query_cancelled", "query cancelled"},
		{"lost_connection_after_kill", target.CancelUnconfirmed, context.Canceled, &mysql.MySQLError{Number: 2013}, "query_failed", "query_cancelled_unconfirmed", "query cancelled; server-side termination not confirmed"},
		{"server_timer_beats_unconfirmed", target.CancelUnconfirmed, context.DeadlineExceeded, &mysql.MySQLError{Number: 3024}, "query_failed", "query_timeout", "query timed out"},
		{"timeout_unconfirmed", target.CancelUnconfirmed, context.DeadlineExceeded, queryErr, "query_failed", "query_timeout_unconfirmed", "query timed out; server-side termination not confirmed"},
		{"cancel_kill_failed", target.CancelFailed, context.Canceled, queryErr, "query_failed", "query_cancelled_kill_failed", "query cancelled; server-side termination failed"},
		{"write_cancelled", target.CancelConfirmed, context.Canceled, queryErr, "write_failed", "query_cancelled", "query cancelled; write not committed"},
		{"write_timeout_kill_failed", target.CancelFailed, context.DeadlineExceeded, queryErr, "write_failed", "query_timeout_kill_failed", "query timed out; write not committed; server-side termination failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, message := classifyExecutionFailure(tc.status, tc.requestErr, tc.err, tc.fallback, "query execution failed")
			if code != tc.wantCode || message != tc.wantMessage {
				t.Fatalf("got (%q, %q), want (%q, %q)", code, message, tc.wantCode, tc.wantMessage)
			}
			if len(code) > 64 {
				t.Fatal("error code exceeds audit column width")
			}
		})
	}
}

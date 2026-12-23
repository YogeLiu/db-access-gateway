# Target SQL cancellation

MCP tool calls follow disconnection of their own HTTP POST under both legacy and new protocols. Closing an initialization POST or an idle SSE GET does not cancel another tool call. A tool queued after its POST has ended is rejected before execution. The production transport is stateless: a cancellation notification sent in another POST has no retained session through which to find the original call, so clients must abort that call's POST.

## Execution and cancellation

Each execution pins a physical connection and records `CONNECTION_ID()` and `@@server_uuid`. Before each target SELECT, the gateway sets `SESSION max_execution_time` to the remaining request budget (at most 10 seconds), including time already spent reading masking policy or schema. This requires MySQL 5.7.8+ support. Unsupported servers or rejected SET statements fail before the business query; there is no silent fallback that removes the server-side protection. This timer applies to eligible read-only SELECTs, not writes.

On cancellation, the gateway opens an independent connection using the same target account. It pins that connection, verifies its `@@server_uuid`, and only then sends `KILL CONNECTION <id>`. A backend mismatch refuses KILL. The cancellation connection does not borrow from the query pool.

The target address must provide stable routing to a database instance. Identity verification cannot make a proxy that switches backend servers between statements safe. Validate routing and the account's ability to kill its own sessions before deployment. No administrator credential is used.

KILL CONNECTION deliberately covers cancellation racing with statement dispatch. The execution connection remains pinned until the cancellation attempt completes. All execution connections are discarded on close, including successful ones: even a pool with MaxIdleConns=0 can hand a connection directly to a waiter, so returning a session with a modified timeout could affect a management query.

### Confirming termination

An accepted KILL only flags the server thread; it can linger, for example while rolling back. After KILL, the gateway polls `information_schema.PROCESSLIST` on the same verified connection until the thread disappears. The account can always see its own threads, so no PROCESS privilege is required. Each attempt has an outcome:

| Status | Meaning | Log |
|---|---|---|
| `confirmed` | KILL accepted, thread left PROCESSLIST | INFO `target SQL cancelled` |
| `already_gone` | Error 1094 on the verified backend | INFO `target SQL cancelled` |
| `unconfirmed` | KILL accepted, but disappearance not confirmed by the end of the budget | If a successful snapshot still listed the thread: ERROR `target SQL still running after KILL`, with `thread_command`, `thread_state`, `thread_time_s`. If the final confirmation query failed: ERROR `target SQL termination could not be confirmed`, with `confirm_error_type` / `confirm_error_code`, plus `last_observed_*` and `last_observed_age_ms` when an earlier snapshot exists (history only; polling stops early on a broken connection) |
| `failed` | Connect, permission, backend mismatch or timeout | ERROR `target SQL cancellation failed`, with `error_code` |

Connect, identity check, KILL and confirmation share a five-second budget (two-second network timeouts). Logs carry `resource_id`, `audit_request_id`, the HTTP `request_id`, `connection_id` and `server_uuid`. The local driver context is cancelled once the attempt ends. Alert on the two ERROR messages: an HTTP response is not proof that server execution has stopped.

The audit record carries the same outcome in `error_code` (no schema change):

| error_code | Meaning |
|---|---|
| `query_cancelled` / `query_timeout` | Thread confirmed gone, or the statement had already ended |
| `query_cancelled_unconfirmed` / `query_timeout_unconfirmed` | KILL accepted, disappearance not confirmed (still listed, or confirmation failed) |
| `query_cancelled_kill_failed` / `query_timeout_kill_failed` | KILL not delivered; only server-side timers remain |

Statement outcome and connection cleanup are classified separately, in this order:

1. The server's own timer ended the statement: 3024 (`max_execution_time`) or 1205 (lock wait timeout). Audited as `query_timeout` even if a concurrent KILL later fails, because the error already proves the statement stopped. The KILL outcome is still logged.
2. Any other MySQL server error (for example 1062) is the statement's own failure and keeps its real code (`query_failed` / `write_failed`), even if cancellation and KILL happened afterwards. The exceptions are errors a KILL can cause: 1317, 1927, 2013 and 1053. On MySQL 5.7.44 and 8.4.11 a killed connection surfaces as the driver error `invalid connection`, not as a server error.
3. Otherwise, if the request was cancelled or timed out, the cancellation codes above apply.

A caller that has observed cancellation always gets a KILL before the watcher stops. Reading the cancellation status, `Commit` and `Close` all stop the watcher, but a stop after cancellation proceeds with KILL rather than skipping it. Client messages state when termination is not confirmed and, for writes, that nothing was committed.

### Server-side backstops

SELECT keeps `max_execution_time`. That timer does not apply to DML, so before a write transaction the gateway also sets `SESSION innodb_lock_wait_timeout` and `lock_wait_timeout` to the remaining budget in whole seconds minus one (minimum 1, so at most 9). MySQL 5.7 reports a row lock wait timeout about one second after the limit (measured on 5.7.44: a 2-second limit returned 1205 at 3.0 seconds, four runs out of four), so subtracting one second keeps the backstop inside the budget. On 8.x the timer is precise, so the wait ends about a second early. If KILL fails, each single row or metadata lock wait then ends within that limit instead of the 50-second InnoDB default. These limits apply per lock acquisition, not to the whole statement: a write that waits on several locks in turn, or that runs long without waiting, can exceed the budget. Only KILL and its confirmation bound the whole statement. Network failures, account connection limits, or denied KILL permissions can still prevent active termination; they are reported as above.

## Transaction outcome

Before COMMIT, the gateway stops the cancellation watcher and waits for any already-started KILL attempt. If the request has been cancelled, it does not submit COMMIT. Once COMMIT begins, a new cancellation does not issue KILL; the driver's configured network timeout bounds the wait for the response. This avoids creating an ambiguous commit by killing a transaction while it commits.

A COMMIT error is recorded as outcome `UNKNOWN`, error code `commit_unknown`, and returned as `commit outcome unknown; do not retry automatically`. A successful COMMIT is recorded as committed even if cancellation arrived during the commit. Cancellation cannot undo an already committed write. Rollback after killing an active write may also take time.

Pool-wait cancellation and deadline errors use `query_cancelled` / `query_timeout`, rather than `target_unavailable`.

## Verification

```sh
go test -race ./internal/target ./internal/api ./internal/query ./internal/masking
```

Fake-driver tests cover cancellation/deadline coordination, status reads racing an already-observed cancellation (300 iterations; this fails without the fix), confirmation-query failures, backend identity mismatch, unknown thread and KILL failure, PROCESSLIST confirmation (thread gone after polls, thread still listed), cancellation status reporting, lock-wait bounds for writes, refusal of unsupported timeout configuration, per-statement budget refresh, connection disposal, cancellation racing with close, and the COMMIT boundary. Pool coordination tests use fake drivers, including the shared production KILL helper on a separate pool while the query pool is saturated. Real MCP SDK tests cover production stateless POST disconnects and concurrent-call isolation under both protocols, plus a POST ending before tool dispatch. A separate stateful fixture retains helper-level notification cancellation coverage; this does not establish cross-POST notification support in production. `internal/query` tests map every cancellation outcome to its audit code and client message.

### Real MySQL

The opt-in tests need a disposable MySQL TCP instance and an account that can create and drop databases. Never use production.

```sh
TEST_MYSQL_DSN='root:password@tcp(127.0.0.1:3306)/mysql' go test ./internal/target ./cmd/gateway -v -count=1
```

`internal/target` cancels a running SELECT and a write blocked on a row lock, requires status `confirmed`, and checks that the thread is gone and the row unchanged. It also proves that the server timers work when KILL does not. `cmd/gateway` aborts a real `/mcp` HTTP request and requires the statement to leave PROCESSLIST and the audit to record `query_cancelled`.

A proxy in front of the gateway must close the upstream request when the client disconnects. If it keeps the original POST open, disconnect cancellation never reaches the gateway; only the server-side timers remain. Verify this, and stable routing to one MySQL backend, in the target environment.

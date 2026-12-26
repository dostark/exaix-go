# Solo Daemon Lifecycle

`exaix daemon` runs a foreground local service that owns one workspace, journals its lifecycle
to `<root>/<paths.runtime>/journal.db`, polls `<root>/<paths.workspace>/<paths.requests>` for
stable Markdown request files, and serves authenticated local control commands. See the [portal broker guide](portal-broker.md)
for portal commands and refusals.

## Profile and capability posture

The supported host profile is `solo-local-linux` (Linux, standard library only: Unix domain
socket, `SO_PEERCRED` peer UID verification, and `flock`). Non-Linux targets compile cleanly
and refuse startup with `daemon error: unsupported_profile` (exit 1).

At startup, the daemon emits a `daemon.starting` journal row and a `daemon.profile` `slog`
record reporting its capability posture:

- `profile`: `solo-local-linux`
- `edition`: `solo`
- `control_auth`: `so_peercred_uid`
- `journal`: `sqlite_acknowledged`
- `worker_isolation`: `enabled` only when the latest host attestation admits worker runs, which needs rootless Podman. The daemon attests once at startup, within 10 seconds, and again before each attempt, so `daemon status` follows the latest result. A host with only Docker, rootful Podman or no trusted binary reports `unavailable`. See [attempt isolation](attempt-isolation.md#running-an-attempt).
- `portal_broker`: `enabled` when the daemon has a portal broker
- `grant_alerts`: number of unacknowledged portal grant issues. It is rebuilt from the
  journal on startup, so it survives a restart until the owner runs `exactl portal grant ack`.
- `journal_signing`: `enabled` when signed journal checkpoints are installed, or `unavailable`
  when no signing key is available. With a key, the daemon signs a `journal.checkpoint` row
  after every 256 acknowledged non-checkpoint rows and writes one final checkpoint at a clean
  stop when rows follow the last checkpoint. The signing key is a 32-byte Ed25519 seed stored
  in the Secret Service default collection with the exact attributes `application=exaix`,
  `purpose=journal-signing` and `workspace=<digest>`, where `<digest>` is the lowercase
  SHA-256 of the canonical workspace root. [The journal guide](tooling.md#journal-checkpoints-and-signing)
  documents the `exactl log key init` setup command. Without the key the daemon logs
  `daemon.checkpoint.unavailable`, reports `journal_signing=unavailable` in `status` and
  writes no checkpoint. A checkpoint sign or append failure logs `daemon.checkpoint.failed`,
  never fails the original append, and retries with the next acknowledged rows.
- `request_planning`: `factory_slice` when a digest-pinned `[planning] image` and a worker backend are
  configured, or `unavailable` otherwise. See [request planning](request-planning.md).
- `network_ingress`: `disabled`
- `provider_egress`: `brokered` when the worker runtime and a qualified provider policy are active,
  or `unavailable` otherwise. Status uses startup policy and performs no credential lookup,
  DNS lookup or connection. See [Provider egress settings](config.md#provider-egress-settings) and
  the [provider egress guide](provider-egress.md).

Startup performs zero outbound network calls.

## Runtime directory and files

All daemon state lives under `<root>/<paths.runtime>` (default `.exa`):

- `journal.db`: hash-chained SQLite activity journal. Existing files are verified before any
  write; foreign SQLite databases are refused without modification.
- `daemon.lock`: non-blocking exclusive `flock` file (`0600`) enforcing one owner per
  workspace.
- `daemon.sock`: local Unix domain socket (`0600`) for daemon and portal control.
- `daemon.log`: `stdout` and `stderr` of a daemon that `exactl daemon start` launched (`0600`).
  Each start replaces it.

The runtime directory must be a local relative path (not `.`), contain no symlink on any
segment, be owned by the effective user, and carry no group or other permissions (`0700` max).
Linux limits Unix socket paths to 107 bytes; longer paths fail with `endpoint_path_too_long`.

## Starting a detached daemon

`exactl daemon start` launches `exaix daemon` in the background and returns when that daemon is ready:

```bash
exactl daemon start --config ./exa.config.toml
exactl daemon start --config ./exa.config.toml -o json
```

The command runs the `exaix` program from the directory that holds `exactl`. It resolves the
configuration path, passes it to the daemon as `--config <absolute path>`, and starts the daemon in a
new session with `stdin` closed and its output in `<root>/<paths.runtime>/daemon.log`. Then it waits
until all of these are true:

- `journal.db` has a `daemon.ready` row that was written after the command started;
- `status` on the control socket reports `running` with the PID of the launched process;
- the reported `instance_id` has its own `daemon.ready` row.

A ready row or a status answer from another daemon instance never ends the wait. End-to-end
tests in `cmd/exaix/scenarios_e2e_test.go` start and stop each workspace daemon with these commands.

| Option | Default | Meaning |
| --- | --- | --- |
| `--config <path>` | `EXA_CONFIG_PATH`, then `exa.config.toml` in the current directory | Configuration of the workspace to start. |
| `--ready-timeout <sec>` | `30` | Readiness limit, `1` to `3600` seconds. |
| `-o <text\|json>` | `text` | Output format. |

On success, text output is one line:

```text
daemon.started pid=<pid> instance_id=<instance_id>
```

JSON output uses two-space indent:

```json
{
  "event": "daemon.started",
  "pid": 852823,
  "instance_id": "45f6b0c0-72d0-4504-b83c-aba809ba4876",
  "status": "running"
}
```

When a daemon already runs for the workspace and its instance has a `daemon.ready` row, the command
starts nothing, exits `0`, and prints `daemon.already_running pid=<pid>`. The JSON event is
`daemon.already_running`.

When the start fails, `stdout` stays empty and `stderr` carries one `daemon.start` record. A record
for a launched process adds its `pid` and the `log` path:

```json
{"level":"INFO","msg":"daemon.start","outcome":"failed","reason":"daemon_exited_before_ready","pid":852917,"log":"/srv/ws/.exa/daemon.log"}
```

| Reason | Meaning |
| --- | --- |
| `daemon_exited_before_ready` | The launched daemon exited before it was ready. `daemon.log` holds its refusal, for example `daemon error: plan_image_invalid`. |
| `ready_timeout` | The launched daemon was not ready within `--ready-timeout` (exit `124`). The command stops that process. |
| `interrupted` | `SIGINT` or `SIGTERM` arrived before readiness. The command stops the launched process. |
| `instance_unverified` | A daemon answers `running`, but its instance has no `daemon.ready` row in this journal. |
| `spawn_failed` | The `exaix` program beside `exactl` could not be started. |

A configuration that does not load fails with its category, for example `syntax_error`, before
anything is launched. Runtime directory refusals use the reasons in
[Refusal and failure reasons](#refusal-and-failure-reasons), and journal read failures use
`journal_<kind>`. On a timeout or an interruption, the command stops only the process that it
launched. A daemon that another command started keeps running.

## Starting and waiting for readiness

Start the daemon in the foreground:

```bash
exaix daemon --config ./exa.config.toml
```

A running process is **starting** until its control socket is listening, its watcher baseline
is recorded, and `daemon.ready` is acknowledged in `journal.db`. Wait for readiness from a
clean workspace before sending requests:

```bash
exactl log wait --db ./.exa/journal.db --event daemon.ready --since-rowid 0
```

Once `daemon.ready` commits, `status` reports `Status: Running ✓` and any stable `.md` file
written into `<root>/<paths.workspace>/<paths.requests>` produces one `file.detected` row.

A signal that arrives during start is an ordered stop: the daemon exits `0` and writes no
`daemon.start_failed` row.

## Journal rows

Daemon lifecycle rows have actor `system` and use the daemon instance ID as their trace ID.
A portal state refusal uses the trace ID returned in that refusal. Daemon rows omit host paths.
The [portal broker guide](portal-broker.md) describes the broker rows.

| Action | Written | Payload keys |
| --- | --- | --- |
| `daemon.starting` | After the journal schema is ready | `instance_id`, `config_generation`, `config_source`, `profile`, `capabilities` |
| `daemon.ready` | The control socket and the watcher are active | `instance_id`, `config_generation` |
| `file.detected` | A stable request file; the target is its relative path | `instance_id`, `size` |
| `daemon.control.refused` | A control request is refused for `unauthorized`, `stale_instance` or a readiness check | `instance_id`, `op`, `reason`, `outcome` (`denied`) |
| `daemon.start_failed` | A start fails after `daemon.starting` | `instance_id`, `config_generation`, `reason` |
| `daemon.stopping` | The daemon begins to stop | `instance_id`, `config_generation`, `reason`; an operator stop adds `op` and `authn_method` |
| `daemon.stopped` | The watcher and the control channel ended | `instance_id`, `config_generation`, `reason` |
| `journal.checkpoint` | After every 256 acknowledged non-checkpoint rows and at a clean stop when rows follow the last checkpoint | `seq`, `covered_row_id`, `covered_head`, `key_id`, `public_key`, `signature`; the row joins the hash chain and uses actor `system` and target `exaix` |

The stop reasons are `signal`, `operator`, `watch_failed`, `journal_failed` and
`control_failed`. `journal_failed` means that an append failed; `watch_failed` means that the
request directory scan failed. The `daemon.failed` record on `stderr` carries the same value as
`stop_reason`, next to the detailed `reason`.

## Checking status

```bash
exactl daemon status --config ./exa.config.toml
exactl daemon status --config ./exa.config.toml -o json
```

Text output prints `Status: Running ✓`, `Status: Starting`, `Status: Stopping`, or
`Status: Stopped ✗`, followed by `PID`, `Uptime`, `Instance`, `Config`, `Profile`,
`Capabilities` and `Provider` (`-` when absent). The `Capabilities` line includes
`grant_alerts=<n>` and `journal_signing=<state>`. JSON output uses two-space indent with no HTML escaping and
returns `status` (`running`, `starting`, `stopping`, or `stopped`), `pid`, `uptime`,
`instance_id`, `config_generation`, `profile`, `capabilities`, `provider` and `provider_source`.
The capabilities object carries `grant_alerts` and `journal_signing`.

`provider` names the provider that the daemon selected at startup, for example `mock`.
`provider_source` is `env` when `EXA_LLM_PROVIDER` selected it and `config` otherwise. The
text line shows both, for example `Provider: mock (env)`. Both are `null` when no daemon runs.
`provider_egress` reports only the remote egress path, so a mock selection keeps it `unavailable`.

When no daemon is running or the runtime directory is absent, `status` prints `Stopped ✗` and
exits `0` without creating the runtime directory.

## Stopping an instance

```bash
exactl daemon stop --config ./exa.config.toml
exactl daemon stop --config ./exa.config.toml -o json
```

`stop` reads the active `instance_id` from `status`, sends an authenticated stop request bound
to that instance, and waits up to 10 s for the daemon to drain, journal `daemon.stopping` and
`daemon.stopped`, unlink `daemon.sock`, and release `daemon.lock`. Text mode prints nothing;
JSON mode prints `{"id":"daemon","action":"stop","status":"stopped"}` or `"not_running"`.

A stop that is accepted while the daemon is starting ends it without a `daemon.ready` row.

During teardown the daemon removes `daemon.sock` before it writes `daemon.stopped`. `status` can
therefore print `Stopped ✗` while the daemon still holds `daemon.lock`.
A successful `stop` shows that the workspace is free. Use it, or the exit of the daemon process,
before a restart.

## Portal control protocol

Protocol version `1` accepts these portal operations:

| Operation | Request fields |
| --- | --- |
| `portal.activate` | `portal` |
| `portal.deactivate` | `portal` |
| `portal.grant.issue` | `portal` and optional `ttl_seconds` |
| `portal.grant.revoke` | `grant_id` |
| `portal.grant.ack` | none |
| `portal.file.read` | `portal`, `grant_id`, and `path` |

The same protocol carries `attempt.run` with one `attempt` object. [Attempt isolation](attempt-isolation.md#running-an-attempt) describes its fields, limits and results.

The daemon takes the UID from `SO_PEERCRED` before it reads the line. Portal requests
run only in state `ready`. An early request receives `not_ready`, and a request during
teardown receives `stopping`. Both produce a `daemon.control.refused` row.

A control line includes its terminating newline. Portal and completion requests allow
8192 bytes. Ordinary requests, including `status`, `stop` and probe attempts, allow
1024 bytes. A portal path allows up to 1024 bytes and excludes control characters.
The request read deadline is 5 s. The portal dispatch, response write and client exchange
use a 10 s limit. Completion replies allow 16 KiB. Other replies use 4096 bytes, with room
for the base64 encoding of a 1 MiB file on `portal.file.read`.

The decoder refuses unknown, duplicate and operation-specific forbidden fields, including
wire identity claims. The broker journals a refused owner line when it is a complete JSON
object with one identifiable portal operation. Portal replies from the broker carry
`trace_id`. Transport refusals before request identification keep the existing reply shape.

## Plan control protocol

Protocol version `1` accepts two plan operations on `daemon.sock`:

| Operation | Request fields |
| --- | --- |
| `plan.show` | `run_id` |
| `plan.approve` | `run_id`, `plan_digest` and `request_id` |

Each line also has `v` and `op`. The decoder refuses a missing, unknown, duplicate or forbidden
member with `bad_request`.

- The daemon takes the UID from `SO_PEERCRED`. A user other than the daemon owner gets
  `unauthorized` before the daemon reads the run. The request JSON carries no identity. A direct
  in-process request that omits the peer carries UID 0 and passes only when the daemon owner UID is
  0.
- A request line with its newline has at most `1024` bytes. A reply has at most `4096` bytes. Each
  exchange has a limit of 10 seconds. The handler does not watch for a client disconnect; it stops
  at this limit, so an approval can still commit after the client stops waiting.
- The operations are served only in state `ready`. An early request gets `not_ready` and a request
  during teardown gets `stopping`, each with a `daemon.control.refused` row.
- The daemon runs one approval at a time, so grant-slot cleanup cannot remove another in-flight
  approval's slot.

A success reply carries one `plan` object with the
[result fields](request-planning.md#result-fields). A refusal carries `reason`, and a wrong run
state also carries `message`. The reasons are `bad_request`, `not_found`, `unauthorized`,
`STATE_CONFLICT`, `plan_digest_stale`, `unsupported_repository`, `approval_binding_missing`,
`unsupported_execution_plan`, `unsupported_execution_tool`, `store_error`, `not_ready`, `stopping`
and `busy`. [Plan refusals](request-planning.md#plan-refusals) explains each one.

`plan.approve` is idempotent by `request_id`. The daemon first looks for the committed approval of
that ID. The lookup reads committed `plan.approved` rows newest first and strictly decodes each row
until `replay_request_id` matches; a malformed row fails the lookup closed, and the lookup cost
grows with the number of approval rows. The same run and plan digest return the stored result and
write no new row, slot or view. The replay does not read or verify the grant slot, and its `state`
is the stored `awaiting_plan_approval`. Another run or digest gives `STATE_CONFLICT`. `plan show`
folds the current state and validates the approval against the stored grant slot and the current
configuration generation, policy revision and validation digest. The approval leaves the run in
`awaiting_plan_approval`.

A new approval adds these rows. A refused approval adds no approval row.

| Row | Written when |
| --- | --- |
| `factory.grant.state_changed` | Twice in the approval transaction: `approved`, then `consumed` |
| `plan.approved` | Once for the run, in the same transaction. The [Factory model](factory-model.md#plan-approval-records) gives the payload |
| `plan.view.write_failed` | The approved view was not published. The payload has `run_id`, `request_id` and `reason` |

The approval appends no `factory.run.state_changed` row. The daemon writes three log records:
`plan.approved` with `run_id`, `request_id`, `plan_digest`, `approved_by` and
`approval_grant_id`; `plan.view.write_failed` with `run_id`, `request_id` and `reason`; and
`plan.grant_slot_cleanup_failed` with `run_id`, `item` and `reason`. The last record reports a
grant slot without a committed approval that was not removed. Such a slot grants nothing.

## Exit statuses

| Exit | `exaix daemon` | `exactl daemon start` | `exactl daemon status` | `exactl daemon stop` |
| --- | --- | --- | --- | --- |
| `0` | Ordered stop by signal or operator | Ready, or already running | State printed (including `stopped`) | Process ended or `not_running` |
| `1` | Start or run failure (`daemon error: <reason>`) | Config error, launch failure, early exit or interruption (`daemon.start` record) | Refused (`daemon control error: <reason>`) or config error (`config error: <category>`) | Refused or config error |
| `2` | Usage error | Usage error | Usage error | Usage error |
| `4` | Workspace already owned (`already_running`) | — | — | — |
| `5` | — | — | Endpoint accepted and did not answer (`unavailable`) | Same |
| `124` | — | Not ready in time (`ready_timeout`) | — | Accepted, did not finish in 10 s (`stop_timeout`) |

## Refusal and failure reasons

| Reason | Meaning |
| --- | --- |
| `runtime_dir_unsafe` | Runtime directory is non-local, `.`, symlinked, not owned by effective UID, wider than `0700`, or has a symlinked `journal.db`. |
| `already_running` | Another daemon holds `daemon.lock` for this workspace (exit `4`). |
| `endpoint_unsafe` | Existing `daemon.sock` is not a socket owned by the effective UID, or bind/chmod failed. |
| `endpoint_path_too_long` | Socket path exceeds the 107-byte Linux Unix socket limit. |
| `journal_<kind>` | Journal open, schema check, or append failed (for example `journal_unsafe_mode`, `journal_not_journal`, `journal_write_failed`). |
| `watch_failed` | Request directory is unsafe, exceeds the 1024-entry bound, or disappeared during run. |
| `unsupported_profile` | Host OS is not Linux. |
| `provider_unsupported`, `capture_unsupported`, `mock_fixture_invalid`, `profile_mismatch` | The provider selection or the mock fixtures stop the start. The [mock provider guide](mock-provider.md#refusal-reasons) explains each reason. |
| `unauthorized` | Peer UID from `SO_PEERCRED` does not match the daemon owner. |
| `bad_request` | Malformed, unknown-field, wrong-version, or oversized control line. |
| `stale_instance` | `stop` targeted a different `instance_id` than the running instance. |
| `not_ready` | A portal, request or plan operation arrived before readiness. |
| `unregistered_action` | The control line names an unknown portal operation. |
| `stopping` | A portal, request or plan operation, or a second `stop`, arrived during teardown. |
| `busy` | All 8 concurrent control connection slots are occupied. |
| `unavailable` | Control socket accepted a connection but did not answer within the operation deadline (exit `5`). |
| `stop_timeout` | Accepted `stop` did not release the workspace within 10 s (exit `124`). |
| `drain_timeout` | Background watcher or request controller did not stop within the 10 s drain limit; `daemon.stopped` is omitted. |

If `journal.db` rejects appends during teardown, the daemon emits a bounded
`daemon.audit.degraded` error record to `stderr`, unlinks `daemon.sock`, and releases
`daemon.lock` so emergency stop still completes.

## Recovery after interruption

If the daemon is killed abruptly (for example `SIGKILL`), the kernel releases `daemon.lock`
automatically while `daemon.sock` may remain as a stale socket owned by your UID.

1. Start the daemon again (`exaix daemon --config <path>`). It verifies ownership of
   the stale socket, replaces it, and appends a new `daemon.starting` / `daemon.ready` pair to
   the existing chain.
1. Verify journal integrity:

   ```bash
   exactl log verify --db ./.exa/journal.db
   ```

   The command opens the journal read-only and prints the six-line report, including
   `checkpoints` and `pin`, without appending an outcome row or recovering a hot rollback journal.
   Without `--checkpoint`, the check trusts the public key embedded in each checkpoint row (an
   unpinned check) and cannot detect a same-user rewrite that replaces that key. With a signing
   key, keep an exported checkpoint pin off-host with
   `exactl log checkpoint export --db ./.exa/journal.db --out journal-pin.json` and pass
   `--checkpoint journal-pin.json` to `log verify` (a pinned check that detects rollback,
   truncation behind the pin and key changes). Signing runs on the supported host profiles in
   [Attempt isolation](attempt-isolation.md#supported-profiles); without the key, `status` reports
   `journal_signing=unavailable` and no checkpoint is written. See [the journal guide](tooling.md#journal-verify)
   and [journal checkpoints and signing](tooling.md#journal-checkpoints-and-signing).

An interrupted run is visible in the journal as a `daemon.ready` row with no matching
`daemon.stopped` row for that `instance_id`.

## Security residual

`SO_PEERCRED` authenticates the local peer by effective UID. Any other process running under
the same user ID can read `status`, request `stop`, activate portals, issue portal grants,
read granted portal files and show and approve plans. Isolated attempt workers must run under
a separate identity or without access to the runtime directory.

## Request planning

The watcher admits each stable `Workspace/Requests/*.md` file once by ingress key and committed
run events. Admission writes the canonical `request` and `run` objects under
`<runtime>/runs/<run-id>/` and commits `Queued → Planning`. The continuation loads the Blueprint
and skills, assembles the planning prompt, runs one `exaix agent plan` container under the
configured `[planning] image`, stores the canonical plan as `plan/plan-v1`, commits
`Planning → AwaitingPlanApproval` and renders the plan view. The [plan control
protocol](#plan-control-protocol) records an approval and leaves the run in that state. Validation
retries, failure and parking paths are documented in [request-planning.md](request-planning.md). A restart reconciles
existing files and journals `request.skipped` for a duplicate ingress. The daemon becomes ready
without waiting for that backlog: one feeder queues the existing files as the controller takes
them. A stop cancels the active planning attempt and waits for its cleanup and final journal row
before it journals `daemon.stopped`; a controller that does not stop in time gives
`drain_timeout` and the `daemon.request_controller.drain_timeout` log record.

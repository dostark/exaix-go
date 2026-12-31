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

Startup performs zero outbound network calls. Startup also resolves trusted `git` and checks
its version. The daemon refuses to start with `daemon error: git_version_unsupported` when no
trusted `git` exists in the fixed system directories or its reported version is below `2.30.0` or
malformed. This check runs even when no portal is configured.

## Runtime directory and files

All daemon state lives under `<root>/<paths.runtime>` (default `.exa`):

- `journal.db`: hash-chained SQLite activity journal. The daemon verifies the existing hash chain
  before any write; a broken chain stops startup with `journal_failed`. Foreign SQLite databases
  are refused without modification.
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
written into `<root>/<paths.workspace>/<paths.requests>` produces one `file.detected` row. The
daemon then starts the execution scheduler and runs its startup reconciliation before the worker
accepts execution work. A reconciliation error ends the daemon with stop reason `journal_failed`
after the drain completes.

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

Protocol version `1` accepts four plan operations on `daemon.sock`:

| Operation | Request fields |
| --- | --- |
| `plan.show` | `run_id` |
| `plan.approve` | `run_id`, `plan_digest` and `request_id` |
| `plan.reject` | `run_id`, `plan_digest` and `request_id` |
| `plan.revise` | `run_id`, `plan_digest`, `request_id` and `feedback` |

Each line also has `v` and `op`. The decoder refuses a missing, unknown, duplicate or forbidden
member with `bad_request`. `feedback` must be non-empty printable UTF-8 of at most 2048 bytes with
no control, format or line-separator characters. `plan.reject` refuses non-empty feedback.

- The daemon takes the UID from `SO_PEERCRED`. A user other than the daemon owner gets
  `unauthorized` before the daemon reads the run. The request JSON carries no identity. A direct
  in-process request that omits the peer carries UID 0 and passes only when the daemon owner UID is
  0.
- The daemon caps a plan request line at `13312` bytes, which leaves room for 2048 feedback bytes
  and JSON escaping. A plan reply has at most `4096` bytes. Each exchange has a limit of 10
  seconds. The handler does not watch for a client disconnect; it stops at this limit, so a
  decision can still commit after the client stops waiting.
- The operations are served only in state `ready` and after startup recovery completes. An early
  request gets `not_ready` and a request during teardown gets `stopping`, each with a
  `daemon.control.refused` row.
- The daemon runs one plan decision at a time, so grant-slot cleanup cannot remove another
  in-flight approval's slot.

Every decision operation resolves the active plan revision `plan/plan-v<n>` and requires the
awaiting plan state, a latest state change naming the presented digest, and the daemon owner.
`approve` also checks the portal binding, plan tools and write actions for a code-change run; a
non-code run completes at `completed` with zero Git commits and can be a workspace run. `reject`
and `revise` require the active revision digest; `revise` refuses at revision 3 with
`revision_limit_reached`. All three use the same immediate journal write transaction, so concurrent
clients commit exactly one decision and the loser gets `STATE_CONFLICT`.

A success reply carries one `plan` object with the
[result fields](request-planning.md#result-fields). A refusal carries `reason`, and a wrong run
state also carries `message`. The reasons are `bad_request`, `not_found`, `unauthorized`,
`STATE_CONFLICT`, `plan_digest_stale`, `revision_limit_reached`, `journal_busy`,
`unsupported_repository`, `approval_binding_missing`, `unsupported_execution_plan`,
`unsupported_execution_tool`, `invalid_write_action`, `store_error`, `not_ready`, `stopping` and
`busy`. [Plan refusals](request-planning.md#plan-refusals) explains each one.

`plan.approve`, `plan.reject` and `plan.revise` are idempotent by `request_id`. The daemon first
looks for a committed decision of that ID across `plan.approved`, `plan.rejected` and
`plan.revised`. The lookup reads those rows newest first and strictly decodes each row until
`replay_request_id` matches; a malformed row fails the lookup closed, and the lookup cost grows
with the number of decision rows. The same action, run, digest and revise feedback return the
stored result and write no new row, slot, view or revision. Approval replay does not read or verify
the grant slot. It calls the same idempotent approved-run handoff and returns the stored approval
fields with the current folded run state, so a replay after the transition answers `executing`.
Reject and revise replay return the stored result with the current folded state and do not repeat
the revision continuation. Another action, run, digest or revise feedback gives `STATE_CONFLICT`.
`plan show` folds the current state. For a portal run it validates the approval against the stored
grant slot and the current configuration generation, policy revision and validation digest; for a
workspace run it returns the state, plan digest and repository ID.

A stale `--plan-digest` appends one `plan.digest_stale` row with `run_id`, `request_id`,
`replay_request_id`, `operation`, `presented_plan_digest`, `current_plan_digest`,
`current_plan_revision` and `refused_at`, changes no state, and returns `plan_digest_stale`. A
retryable journal write contention returns `journal_busy`. A plan `revise` commits the planning
state and `plan.revised` row, then a background continuation plans the next revision with the
feedback; a continuation error logs `plan.revision.continuation_failed` with `run_id`,
`plan_revision` and `reason`.

After a code-change approval transaction commits, the daemon runs the approved-run handoff
independently of view publication. The handoff validates the committed approval row, the v2 grant
slot, the plan digest, the run request IDs, the action tools and the write actions, consumes the
plan decision and appends one `AwaitingPlanApproval → Executing` transition with actor `system` in
its own journal transaction. A valid plan with a configured execution image and worker runtime is
queued in the serial scheduler. A replayed approval or startup reconciliation accepts an already
`Executing` run as a no-op. A plan with another tool is refused with `unsupported_execution_tool`,
and a plan with an unsafe write is refused with `invalid_write_action`. Both leave the run in
`awaiting_plan_approval` with no attempt. A handoff refusal or failure logs
`execution.handoff.failed` with `run_id` and `reason`, keeps the approval, and leaves the run
recoverable. The approval itself adds no `factory.run.state_changed` row. Startup also retries an
approved run that has no execution transition.

A new decision adds these rows. A refused decision adds no decision row, except its stale digest
audit row.

| Row | Written when |
| --- | --- |
| `factory.grant.state_changed` | Twice in the approval transaction: `approved`, then `consumed` |
| `plan.approved` | Once for the run, in the approval transaction. The [Factory model](factory-model.md#plan-approval-records) gives the payload |
| `plan.rejected` | In the reject transaction with `run_id`, `request_id`, `replay_request_id`, `plan_digest`, `plan_revision`, `rejected_by`, `rejected_at` and optional bounded `reason` |
| `plan.revised` | In the revise transaction with `run_id`, `request_id`, `replay_request_id`, `plan_digest`, `plan_revision`, `revised_by`, `revised_at` and `feedback` |
| `plan.digest_stale` | After a stale digest refusal, with no state or decision change |
| `plan.view.write_failed` | The approved view was not published. The payload has `run_id`, `request_id` and `reason` |

The daemon writes these log records:
`plan.approved` with `run_id`, `request_id`, `plan_digest`, `approved_by` and
`approval_grant_id`; `plan.rejected` and `plan.revised` with `run_id`, `request_id`,
`plan_digest`, `plan_revision` and `rejected_by` or `revised_by`; `plan.view.write_failed` with
`run_id`, `request_id` and `reason`; and `plan.grant_slot_cleanup_failed` with `run_id`, `item` and
`reason`. The last record reports a grant slot without a committed approval that was not removed.
Such a slot grants nothing. A successful handoff writes `execution.run.started` with `run_id`,
`request_id`, `plan_digest` and `step_count`; a refused handoff writes `execution.handoff.failed`
with `run_id` and `reason`. A non-code approval writes `run.completed_non_code` with `run_id`,
`request_id`, `plan_digest` and `deliverable`.

## Re-verify control protocol

The control protocol accepts `run.reverify` on `daemon.sock` for the daemon owner peer. The request
line has `v`, `op`, `run_id` and `request_id`, at most 1024 bytes, and the reply at most 4096 bytes.
The operation is served only in state `ready` and after startup recovery completes. A non-owner
gets `unauthorized`; an early request gets `not_ready` and a teardown request gets `stopping`.

```json
{"v":1,"op":"run.reverify","run_id":"<run-id>","request_id":"reverify-1"}
```

The handler requires a run in `awaiting_integration_approval`, a portal binding, a valid factory
branch `refs/heads/factory/<run-id>` and a tree hash that differs from the latest bound tree. It
reads `StepProgress` and the committed `run.tree_reverified` history, requires each boundary to
chain from the committed tree, then commits one strict `run.tree_reverified` row and the
`AwaitingIntegrationApproval → Verifying` transition in one transaction. It logs `run.tree_reverified`
with `run_id`, `request_id`, `previous_tree_hash`, `new_tree_hash` and `reverified_by`, then wakes
the scheduler to rerun Pass-1 validation against the new tree without a merge. A replay of the same
`request_id` for the same run returns the stored row with the current folded state and writes
nothing; another run gives `STATE_CONFLICT`. Refusals are `bad_request`, `unauthorized`,
`STATE_CONFLICT`, `factory_branch_missing`, `tree_invalid`, `tree_unchanged`,
`approval_binding_missing`, `unsupported_repository`, `store_error`, `not_ready`, `stopping` and
`busy`. The [request planning guide](request-planning.md#manual-re-verify) lists the command
output.

## Dependency control protocol

The control protocol accepts `dependency.approve` on `daemon.sock` for the daemon owner peer.
The request line has `v`, `op`, `run_id` and `toolchain`, with `toolchain` one of `go`, `node`
or `python`. The line is at most 1024 bytes and the reply at most 4096 bytes. The operation is
served only in state `ready`, and the daemon refuses a non-owner peer with `unauthorized`.

```json
{"v":1,"op":"dependency.approve","run_id":"<run-id>","toolchain":"go"}
```

The daemon verifies that the run is parked at `needs_dependency` with the matching escalation and
toolchain, checks the dependency manifests and the pinned registry egress binding, then commits
one single-use grant, the `run_command.dependency_approved` row and the `Parked → Executing`
transition before the host prefetch. Approval works only while the parked attempt waits in the
same daemon process; a daemon restart discards the pending approval state, and a later
`dependency.approve` refuses with `needs_dependency_not_pending`. A successful reply carries `ok`
and the run ID as `trace_id`. Refusals carry `reason`: `needs_dependency_not_pending`,
`dependency_local_only_refused`, `dependency_egress_denied`, `dependency_manifest_refused`,
`manifest_escape_refused`, `dependency_already_approved`, `dependency_prefetch_failed`,
`bad_request`, `unauthorized`, `not_ready` or `stopping`.
[Attempt isolation](attempt-isolation.md#dependency-prefetch-and-retained-cache) lists the
manifest, egress and cache rules.

## Execution lifecycle and recovery

With an execution image and worker runtime configured, `plan.approve` and startup recovery feed
the serial `StepScheduler`. The scheduler owns one worker goroutine, a pending run set, a wake
channel, a stop channel and a `ready` barrier. `Reconcile` closes the barrier on every return,
including errors, and the worker waits on the barrier, the context and the stop channel. A
reconcile error fails the lifecycle with `journal_failed` and drains before `daemon.stopped`. A
signal during reconciliation is an ordered stop with reason `signal`.

Planning and execution share one attempt slot. A run that meets a busy slot waits, takes the slot
after the other attempt ends and continues without a restart. The scheduler is serial, so later runs
wait too. A daemon stop ends the wait at once.

An execution error parks the run once. The `run.parked` record and the escalation carry the reason:

| Park reason | Cause |
| --- | --- |
| `execution_config_invalid` | The configuration gives no valid step task, for example a fractional `max_iterations` |
| The refusal reason of the attempt, for example `backend_unqualified` or `worker_isolation_unavailable` | The daemon could not prepare the attempt |
| `unsupported_tree_entry` | The work tree without its ignored paths is not a valid tree |
| `invalid_write_action` | A write action of the stored plan has a missing, unsafe or ambiguous path, or an `overwrite` that is not a boolean. Submit the request again |
| `move_destination_ignored` | Git ignores the destination of an approved move, so a commit would lose the file. The step makes no commit. Change the destination or the tracked `.gitignore`, then submit the request again |
| `prompt_budget_exceeded` | The step does not fit the prompt budget. [Prompt budgets](attempt-isolation.md#prompt-budgets-and-skills) gives the causes and the repair of each one |
| `execution_task_too_large` | The encoded step task is over 2 MiB. Divide the step or shorten its actions, then submit the request again |
| `skill_load_failed` | The skills of the plan are missing, changed or not readable. The record `execution.skills.refused` gives the [cause](#causes-of-a-skill-refusal) |
| `attempt_timeout` | The attempt ran out of time, or `agents.timeout_sec` is below `5`. Increase `agents.timeout_sec`, at most to `300`, or divide the step. Then submit the request again |
| `attempt_cancelled` | The attempt was cancelled. Submit the request again |
| The provider refusal, for example `context_budget_exceeded`, `response_invalid` or `scope_denied` | The provider path refused a model turn. The [refusal reasons](provider-egress.md#refusal-reasons) give the action |
| `effect_failed` | Reconciliation found that the Git ref did not move |
| `effect_reconciliation_required` | The state of a Git effect or a local CAS merge cannot be read or settled, or its slot cannot be removed |
| `approval_binding_missing` | The approval, the stored plan or the portal binding of the run is missing, damaged or no longer valid |
| `verification_unported` | The plan finished, but command execution or Pass-1 finalization is not configured, for example with `[tools.run_command] enabled = false` |
| `needs_dependency` | A command reported a missing dependency. Approve it with `dependency.approve` on `daemon.sock` while the parked attempt waits in the same daemon process; the run resumes after the host prefetch. A daemon restart discards the pending approval state, and approval then refuses with `needs_dependency_not_pending` |
| `tamper_rule` | An edit, deletion or new protected configuration path violated the immutable protected paths. The run makes no commit and the escalation kind is `tamper_detected` |
| `validation_failed` | Pass-1 base-test validation could not run or exited non-zero. The record `execution.pass1_failed` gives bounded output. Normal finalization retries up to three repair rounds from the journal fix count; a `verifying` or manual re-verify validation failure parks immediately |
| `fix_limit` | The fourth Pass-1 validation failure in the fixed repair loop. The escalation kind is `fix_limit` and the cap is fixed at three |
| `run_content_unrecoverable` | Startup recovery found missing, corrupt or swapped `request/source`, `request/ingress`, `run/definition` or plan content |
| `base_moved` | The base ref moved before the local CAS merge. The merge did not overwrite it. The record `execution.cas_rejected` gives the expected and observed refs |
| `attempt_failed` | Any other execution error |

A copy to a path that Git ignores does not park the run. The step commits its other changes. When the
plan also deletes the source of that copy, the commit has only the deletion. Before you approve such a
plan, check that Git does not ignore the destination.

A step attempt classifies its result into a bounded Surface A `StepOutcomeEnvelope` in the daemon.
`ok` continues to the scope and commit checks. `needs_dependency` registers a dependency approval
through the dependency gate, or releases the workspace and parks with `needs_dependency`. `blocked`
parks `attempt_failed` for an unheld workspace. `needs_handover` appends
`execution.step.handover_deferred` with `run_id`, `step`, `round` and `status: "needs_handover"`,
logs the same record, removes the run from the pending set, and changes no run state. The
`handover` run state has the legal moves `executing → handover`, `handover → executing` and
`handover → parked`, but no command or scheduler path enters it.

After a commit error the scheduler settles the Git effect before it parks. When the ref already
moved, it records the one commit and continues with the next step. A stop leaves the run in
`executing` with no park. After the next start the run
[waits for its portal](#runs-that-wait-for-a-portal). When the park itself cannot be written, the
daemon logs `execution.park_failed` and does not retry; the run stays in `executing` for the next start.

A deactivation of the portal during a commit can leave the effect as `outcome_unknown`. The run then
parks with `effect_reconciliation_required`, and the branch `factory/<run-id>` can have a commit that
the journal does not record. A later activation does not settle the effect or resume the run. Compare
the branch with the `git.commit.created` rows of the run before you use it.

Startup reconciliation does these steps in order:

1. Retries committed approvals that never entered `executing` through the handoff.
1. Scans every non-terminal run once in run-ID order. Terminal states (`integrated`, `completed`,
   `cancelled`, `escalated`, `failed`) are skipped. For each run, recovery validates the run
   definition digest and then handles the folded state:
   - `planning`: rebuilds admission from persisted `request/source`, `request/ingress` and
     `run/definition`, verifies it against the `factory.ingress.admitted` row, and resumes initial
     planning or the pending revision with the latest revision feedback. A matching orphan plan
     slot is accepted; differing bytes park as `run_content_unrecoverable`.
   - `awaiting_plan_approval`: resolves the active plan revision and re-renders the plan view
     atomically with the committed revision timestamp. A view write failure logs bounded
     `plan.view.write_failed` and keeps the state.
   - `executing`: follows the steps below.
   - `verifying`: reads the grant, validates the grant and run content, and re-runs Pass-1
     validation against the bound candidate tree without a merge. Success moves to
     `awaiting_integration_approval`; failure or tamper parks.
   - `awaiting_integration_approval` and `integrating`: validate the grant, approval binding,
     active plan, run content and portal binding and re-render the plan view without a merge or
     other effect.
   - `handover`: validates admission and plan content and leaves the run unchanged.
   Missing, corrupt or swapped admission or plan content parks with `run_content_unrecoverable`.
   A legal bridge state is written first when the current state has no direct `parked` edge
   (`awaiting_plan_approval → planning`, `awaiting_integration_approval` or `integrating → executing`).
   Recovery logs `run.recovered` with `run_id`, `state` and a bounded `reason`; a failed park logs
   `execution.park_failed` and no success record.
1. For an `executing` run, reads the single grant slot. A missing, malformed or multiple grant parks
   the run with `approval_binding_missing` and drops it from the pending set.
1. Reads durable `StepProgress` from the journal and run slots. A held or quarantined attempt is
   never queued, re-run, reclaimed or removed. For a latest state that is still `executing`, recovery
   completes one idempotent park with `out_of_scope_change` or the attempt reason.
1. Reclaims a stale attempt container of a pending attempt. A failed reclaim logs
   `execution.scheduler.resume` with reason `reclaim_failed`, parks the run with
   `effect_reconciliation_required` and also stops this start with `journal_failed`. Remove the
   container `exaix-attempt-<attempt-id>`, then start the daemon again.
1. Finalizes the run when the committed step count reaches the plan step count, no repair work
   remains and no effect is pending. With finalization configured, Pass-1 base-test validation and
   the local CAS merge run after the portal binding is available. Without that configuration, the
   run parks with `verification_unported`.
1. Checks the portal binding of the run. After a restart the portal is not active yet, so the run
   [waits for its portal](#runs-that-wait-for-a-portal) and stays `executing`. The steps below then
   follow the activation.
1. Reconciles a selected pending effect through `ReconcilePendingEffect`. A parked outcome drops
   the run from the pending set; an active outcome updates progress and continues.
1. Journals `execution.scheduler.resume` with `run_id`, `step`, `round` and reason
   (`executing_run` or `stale_attempt_reclaimed`), logs the same record at info level with `run_id`,
   `step` and `reason`, and queues the run.

A damaged run does not stop the start. A missing, corrupt or undecodable stored plan in an
`executing` path with an external approval parks that run with `approval_binding_missing`, while
non-terminal admission or plan content damage in the recovery states parks with
`run_content_unrecoverable`. An effect slot that is absent for a recorded intent, does not
decode or names another run or effect parks the run with `effect_reconciliation_required`. A run with
a damaged plan and a pending effect waits for its portal first, so that a commit is recorded. It then
parks once: with `attempt_failed` when the branch moved, or with `effect_failed` when it did not. An
approved run that is not `executing` cannot park and logs `execution.handoff.failed`. A run that
cannot be parked logs `execution.park_failed` and stays `executing`. Contradictory journal rows, a
failed journal read and a failed container removal still stop the start.

Plan control operations and `run.reverify` return `not_ready` until reconciliation completes. The
request controller does not start admission until reconciliation completes. Portal activation stays
available while recovery runs.

### Runs that wait for a portal

A restart clears all portal activations. An `executing` run that still needs Git therefore waits until
the owner activates its portal again. It holds no attempt slot, so other runs and planning continue. A
stop ends at once while a run waits, and the run waits again after the next start.

```bash
exactl log list --db ./.exa/journal.db --filter execution.portal.waiting
exactl plan show <run-id> --config ./exa.config.toml
exactl portal activate <alias> --config ./exa.config.toml
```

The first command lists the waiting rows. The daemon also logs the warning `execution.portal.waiting`.
`plan show` prints the state `executing` for a waiting run only while the configuration is the approved one.
After the daemon loads an edited configuration, the command exits 4 with `approval_binding_missing`, as
[request planning](request-planning.md#request-ids-and-retries) explains. The run can still wait and
resume. Use the journal to decide: a run waits when no `execution.portal.rebound` or
`factory.run.state_changed` row of the run follows its last waiting row.

The activation wakes each run that waits for the alias. When all facts match, the run journals
`execution.portal.rebound`, settles a pending effect and then journals one `execution.scheduler.resume`
row. A run that stopped after it recorded an effect intent and before Git updated the branch does not
resume, also after a graceful stop. After the activation it parks with `effect_failed` and makes no
further commit. No command cancels a waiting run in this release.

The daemon writes one waiting row for each start and one for each activation that does not match the
run. A plan from before the restart that you approve while its portal is inactive also writes one:

| Wait reason | Cause | Action |
| --- | --- | --- |
| `portal_inactive` | The portal is not active in this daemon process | Activate the portal |
| `portal_target_mismatch` | The alias now names another target path | Restore `target_path`, restart the daemon and activate the portal |
| `portal_repository_mismatch` | The recorded base commit is missing, or `factory/<run-id>` is not at the recorded commit | Restore the repository or the branch, then activate the portal again |
| `portal_git_unavailable` | Git could not read the repository | Correct the repository, then activate the portal again |

A second activation ends the authority of each run that already works under the first one, and that run
parks. Before you activate a portal again, let the other runs of this portal finish.

These cases do not wait. They park the run with `approval_binding_missing`:

- The portal was deactivated, activated again or failed to activate before the restart.
- The portal policy revision is different.
- The portal binding of the run is missing or malformed.

A run with a damaged grant slot parks with `approval_binding_missing`, and a run with a damaged effect
slot parks with `effect_reconciliation_required`. Both park before the daemon removes a stale attempt
container, and no later start removes it. Take the `attempt_id` from the last `execution.step.started`
row of the run and remove only the container `exaix-attempt-<attempt-id>` with the
[Quarantine recovery](attempt-isolation.md#quarantine-recovery) commands.

The pending step and round come only from durable journal state:

- Pending attempt: the latest `execution.step.started` row with no later terminal
  `attempt.finished` or `attempt.quarantined` row selects that attempt's step and round.
- Pending effect: the greatest round of the last committed step whose folded effect is `intended`
  or `outcome_unknown` selects that round for reconciliation.
- Started repair round: an `execution.step.started` row for the committed step and the next round
  with no matching effect or commit row resumes that round after a crash before intent.
- Otherwise the next uncommitted step at round `1` is selected.

`l1.NextRound` is the single round producer. It returns `1` for the next uncommitted step and
`progress.Round + 1` for the last committed step. A new round gets a distinct effect ID, operation
ID, slot and idempotency key, so a repair round on a committed step can commit. A retry of the same
non-terminal round keeps its round and stays idempotent. A started repair round keeps its step and
round in `execution.step.started` so the run continues with the same round, not the next step. An older
unmatched started row is stale and never becomes pending after a newer attempt starts.

Teardown drains the execution scheduler before `daemon.stopped` and journal close in
`finishLifecycle`, `stopOnSignal` and `abortStart`. The scheduler wait is nil-safe for a daemon
without execution. While an attempt is in flight, the drain limit adds the attempt cleanup budget
and, during a provider completion, the terminal provider audit budget. A scheduler that does not
stop within the drain limit logs `execution.scheduler.drain_timeout` with `operation` and
`timeout_ms` and makes the stop return `drain_timeout`; `daemon.stopped` is omitted.

## Execution log records

These structured `slog` records report execution without host paths, content, tokens or secrets:

| Record | Level | Fields |
| --- | --- | --- |
| `execution.run.started` | info | `run_id`, `request_id`, `plan_digest`, `step_count` |
| `execution.handoff.failed` | warn | `run_id`, `reason` |
| `execution.scheduler.resume` | info | `run_id`, `step`, `reason` |
| `execution.portal.waiting` | warn | `run_id`, `step`, `portal`, `reason` |
| `execution.scheduler.drain_timeout` | error | `operation`, `timeout_ms` |
| `execution.step.commit_failed` | warn | `run_id`, `step`, `reason` |
| `execution.park_failed` | warn | `run_id`, `reason` |
| `execution.scope_refused` | warn | `run_id`, `step`, `reason`, `path_count` |
| `execution.prompt.truncated` | warn | `run_id`, `step`, `sections` |
| `execution.skills.dropped` | warn | `run_id`, `step`, `dropped` |
| `execution.skills.refused` | warn | `run_id`, `step`, `cause`, `skills` (at most 16 names), `skill_count` |
| `execution.native.refused` | warn | `attempt_id`, `run_id`, `step`, `call_index`, `cause` |
| `attempt.directory.kept` | error | `attempt_id` |
| `execution.attempt.quarantined` | warn | `run_id`, `step`, `attempt_id`, `directory` |
| `execution.held_change_failed` | warn | `run_id`, `step`, `attempt_id`, `reason` |
| `execution.effect_slot_cleanup_failed` | warn | `run_id`, `item`, `reason` |
| `execution.step.progress_failed` | warn | `run_id`, `step`, `reason` |
| `execution.step.handover_deferred` | info | `run_id`, `step`, `round`, `status` (`needs_handover`) |
| `run.recovered` | info | `run_id`, `state`, `reason` |
| `run.tree_reverified` | info | `run_id`, `request_id`, `previous_tree_hash`, `new_tree_hash`, `reverified_by` |
| `run.completed_non_code` | info | `run_id`, `request_id`, `plan_digest`, `deliverable` |
| `run_command.offer_withheld` | info | `run_id`, `trace_id`, `step`, `reason` |
| `run_command.dependency_unavailable` | warn | `run_id`, `trace_id`, `reason`, `toolchain` |
| `run_command.needs_dependency_parked` | warn | `run_id`, `trace_id`, `reason`, `toolchain` |
| `run_command.dependency_approved` | info | `run_id`, `trace_id`, `toolchain` |
| `execution.tamper_parked` | warn | `run_id`, `trace_id`, `step`, `round`, `reason`, `path_count`, `paths` (at most 20 sorted) |
| `execution.cas_rejected` | warn | `run_id`, `trace_id`, `step`, `round`, `target_ref`, `expected_base_sha`, `observed_ref_sha`, `reason` |
| `execution.cas_outcome_unknown` | warn | `run_id`, `trace_id`, `step`, `round`, `target_ref`, `expected_base_sha`, `reason` |
| `execution.cas_merged` | info | `run_id`, `trace_id`, `step`, `round`, `target_ref`, `commit` |
| `execution.pass1_failed` | warn | `run_id`, `trace_id`, `step`, `round`, `exit_code`, `truncated`, `object_format`, `stdout`, `stderr`, optional `error` |
| `execution.validation_cleanup_failed` | warn | `run_id`, `reason` (`release_failed` or `reclaim_failed`), `error` |
| `oci.run_command.started` | info | `command_id` |
| `oci.run_command.finished` | info | `command_id`, `exit_code`, `reason` (`ok`, `timed_out`, `stalled`, `work_disk_limit`, `cleanup_failed` or `failed`) |
| `run.parked` | warn | `run_id`, `escalation_id`, `kind`, `reason`, plus the caller's extra fields when present |

`execution.held_change_failed` reasons are `workspace_release_failed`, `invalid_attempt_id`,
`invalid_kept_dir`, `invalid_manifest`, `invalid_changed_path`, `changed_paths_limit`,
`descriptor_encode_failed`, `descriptor_publish_failed` and `held_change_missing`. The journal rows
of execution, scope, HITL and effects are in the [Factory model](factory-model.md#core-step-execution).

Planning log records are `t_claim.drift_injected` with `run_id`, `submitted_base_sha`,
`current_base_sha`, `entries`, `additions` and `deletions`, and `plan.revision.continuation_failed`
with `run_id`, `plan_revision` and `reason` (`canceled`, `deadline_exceeded` or
`continuation_failed`). Plan decision logs and rows are in the
[plan control protocol](#plan-control-protocol).

`execution.prompt.truncated` and `execution.skills.dropped` do not stop the step. The names in
`sections` are `system_prompt`, `request`, `plan`, `portal_context`, `tool_guidance` and
`approved_actions`. The last one means that the prompt does not show a complete `content`, `search` or
other value of an approved action. The tool, the paths and `overwrite` are always complete. For
`attempt.directory.kept`, see
[Directories that the daemon could not remove](attempt-isolation.md#directories-that-the-daemon-could-not-remove).

The daemon writes one `execution.attempt.quarantined` record for each quarantined step, before it parks
the run. `directory` is the name of the kept directory, below the temporary directory of the daemon. The
reason is in the `run.parked` record. A start with `exactl daemon start` replaces `daemon.log`, so copy
the log first. To use the name, see
[Cleaning up after a daemon crash](attempt-isolation.md#cleaning-up-after-a-daemon-crash).

### Causes of a skill refusal

A run parked with `skill_load_failed` does not resume. After the repair, submit the request again with a new trace ID.

| Cause | Meaning | Action before you submit again |
| --- | --- | --- |
| `slot_missing` | The run has no stored skills. An older version planned it | None |
| `slot_unreadable` | The stored skills are damaged or cannot be read | Check the storage of the runtime directory |
| `skill_changed` | A skill is changed or deleted since the plan | Review the skill |
| `skill_unreadable` | The files of a skill do not load | Repair the skill files |

After an upgrade from a version that stored no skills, each approved run that did not finish parks
with `slot_missing`.

### Causes of a native refusal

The daemon refuses a model reply before a tool runs. It logs each cause one time for each attempt.

| Cause | Action |
| --- | --- |
| `too_many_calls` | Increase `tools.max_response_calls` |
| `arguments_too_large` | Increase `tools.max_call_argument_bytes`, or divide the step |
| `round_too_large` | Increase `tools.max_round_replay_bytes`, or divide the step |
| `invalid_call` | No setting applies. The reply has a malformed or repeated call. Run the request again or use another model |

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
| `journal_failed` | The existing journal hash chain does not verify; the daemon stops before it appends a row. |
| `watch_failed` | Request directory is unsafe, exceeds the 1024-entry bound, or disappeared during run. |
| `unsupported_profile` | Host OS is not Linux. |
| `git_version_unsupported` | No trusted `git` exists in the fixed system directories, or its reported version is below `2.30.0` or malformed. The daemon start is refused. |
| `provider_unsupported`, `capture_unsupported`, `mock_fixture_invalid`, `profile_mismatch` | The provider selection or the mock fixtures stop the start. The [mock provider guide](mock-provider.md#refusal-reasons) explains each reason. |
| `unauthorized` | Peer UID from `SO_PEERCRED` does not match the daemon owner. |
| `bad_request` | Malformed, unknown-field, wrong-version, or oversized control line. |
| `stale_instance` | `stop` targeted a different `instance_id` than the running instance. |
| `not_ready` | A portal, request or plan operation arrived before readiness, or a plan or re-verify operation arrived before startup recovery completed. |
| `unregistered_action` | The control line names an unknown portal operation. |
| `stopping` | A portal, request or plan operation, or a second `stop`, arrived during teardown. |
| `busy` | All 8 concurrent control connection slots are occupied. |
| `unavailable` | Control socket accepted a connection but did not answer within the operation deadline (exit `5`). |
| `stop_timeout` | Accepted `stop` did not release the workspace within 10 s (exit `124`). |
| `drain_timeout` | Background watcher, request controller or execution scheduler did not stop within its drain limit; `daemon.stopped` is omitted. A long cleanup of an attempt directory can cause this. |

If `journal.db` rejects appends during teardown, the daemon emits a bounded
`daemon.audit.degraded` error record to `stderr`, unlinks `daemon.sock`, and releases
`daemon.lock` so emergency stop still completes.

## Recovery after interruption

If the daemon is killed abruptly (for example `SIGKILL`), the kernel releases `daemon.lock`
automatically while `daemon.sock` may remain as a stale socket owned by your UID.

1. Start the daemon again (`exaix daemon --config <path>`). It verifies the existing journal hash
   chain before it appends any row. A broken chain stops the start with `daemon error:
   journal_failed` (stop reason `journal_failed`) and adds no row. It then verifies ownership of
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

Execution recovery starts after the restarted daemon becomes ready. The daemon scans every
non-terminal run once in run-ID order and logs `run.recovered` with `run_id`, `state` and a bounded
`reason` on success. Until recovery completes, plan control and `run reverify` return `not_ready`,
and request admission waits; portal activation remains available. An approved run without its
`executing` transition is handed off again. A `planning` run resumes initial planning or its
pending revision from `request/source`, `request/ingress` and `run/definition`; an orphan
`plan-v<n>` slot with matching bytes commits and differing bytes park the run with
`run_content_unrecoverable`. An `awaiting_plan_approval` run validates its active plan and
re-renders the plan view atomically from the committed revision timestamp; a view write failure logs
bounded `plan.view.write_failed` and keeps the state. A `verifying` run reruns Pass-1 validation
without a merge and returns to `awaiting_integration_approval` or parks. Integration states validate
their grant, approval, plan and portal binding and re-render the view without effects. A `handover`
run validates its content and stays unchanged with reason `handover_deferred`. Missing, corrupt or
swapped admission or plan content parks with `run_content_unrecoverable`.

An `executing` run first has its stale attempt container
removed, unless its [grant or effect slot is damaged](#runs-that-wait-for-a-portal). It then
[waits](#runs-that-wait-for-a-portal) until the owner activates its portal. After the activation it reconciles any pending effect and continues from durable `StepProgress`. Recovery never
queues a held or quarantined attempt. A held or quarantined attempt completes its one durable
park while the run is still `executing`; a held marker with no descriptor logs
`execution.held_change_failed` with reason `held_change_missing` and preserves the kept directory.
No restart removes a kept workspace or descriptor. A run whose plan is complete runs finalization when configured, or parks with `verification_unported` otherwise.

## Security residual

`SO_PEERCRED` authenticates the local peer by effective UID. Any other process running under
the same user ID can read `status`, request `stop`, activate portals, issue portal grants,
read granted portal files, show, approve, reject and revise plans, and call `run reverify`.
Isolated attempt workers must run under a separate identity or without access to the runtime
directory.

## Request planning

The watcher admits each stable `Workspace/Requests/*.md` file once by ingress key and committed
run events. Admission writes `request/source`, `request/ingress`, `run/definition` and the optional
quality or enrichment slots under `<runtime>/runs/<run-id>/` and commits `Queued → Planning`. The
continuation loads the Blueprint and skills, assembles the planning prompt with any bounded queued
drift notice, runs one `exaix agent plan` container under the configured `[planning] image`, parses
the strict Surface A reply, stores the active plan revision `plan/plan-v<n>`, commits
`Planning → AwaitingPlanApproval` and renders the plan view. The [plan control
protocol](#plan-control-protocol) records an approval, rejection or revision. A code-change approval
hands off to `executing` when the execution image and worker runtime are configured; a non-code
approval completes at `completed` with zero Git commits. Validation retries, failure, drift and
parking paths are documented in [request-planning.md](request-planning.md). A restart reconciles
existing files and journals `request.skipped` for a duplicate ingress. The daemon becomes ready
without waiting for that backlog: one feeder queues the existing files as the controller takes
them after startup recovery completes. A stop cancels the active planning attempt and waits for its
cleanup and final journal row before it journals `daemon.stopped`; a controller that does not stop
in time gives `drain_timeout` and the `daemon.request_controller.drain_timeout` log record.

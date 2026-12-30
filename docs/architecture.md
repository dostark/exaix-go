# Runtime architecture

This page shows the processes of one workspace, the channels between them and the trust boundary that each channel enforces. The [layout](layout.md) gives the package layers, and the [Factory model](factory-model.md) gives the workflow and its security contract. The [daemon guide](daemon.md) and [attempt isolation](attempt-isolation.md) give the details of each channel.

## Processes

| Process | Program | Runs as | Role |
| --- | --- | --- | --- |
| Daemon | `exaix daemon` | The workspace owner | Owns one workspace and its runtime directory. Journals every state change, serves control requests and runs attempts. |
| Controller | `exactl` | The workspace owner | Sends one control request per command and prints the answer. Journal commands open the journal file directly. |
| Attempt worker | `exaix agent probe`, `exaix agent complete`, `exaix agent plan` or `exaix agent execute-step` in an OCI container | UID `65532` in a rootless Podman user namespace, mapped to a subordinate UID of the workspace owner | Runs one attempt with no network, a read-only root file system, four bind mounts and the Exaix seccomp allowlist. An `execute-step` attempt also gets a read-write `/work` mount. |
| Command container | The digest-pinned command image in a rootless Podman container | UID `65532` in a rootless Podman user namespace, mapped to a subordinate UID of the workspace owner | Runs one allowlisted `run_command` or the Pass-1 base-test validator with no network, a read-only root file system, `/work`, `/deps:ro`, a bounded exec `/tmp` and the runtime default seccomp profile. It has no worker token, socket or staging mount. |

```text
 exactl ──daemon.sock──▶ exaix daemon ──journal.db
                             │ ──HTTPS──▶ provider
                             │
                             │ rootless Podman
                             ▼
              attempt worker ──worker.sock──▶ exaix daemon
```

## Channels

| Channel | Location | Between | Trust boundary |
| --- | --- | --- | --- |
| `daemon.sock` | `<root>/<paths.runtime>/`, mode `0600` | Controller and daemon | The daemon reads the peer UID with `SO_PEERCRED` before it reads the request, and refuses any UID other than its own (`so_peercred_uid`). Each line is strict JSON with a closed operation set and size and time limits. The operations include `plan.show`, `plan.approve` and `dependency.approve`. |
| `journal.db` | `<root>/<paths.runtime>/` | Daemon, and controller journal commands | Hash-chained SQLite journal. The daemon reports a state change only after its append is acknowledged (`sqlite_acknowledged`). With a signing key in the Secret Service it appends Ed25519-signed `journal.checkpoint` rows every 256 rows and at a clean stop; `exactl log verify` checks the chain and checkpoints read-only, and an exported checkpoint pin detects rollback. |
| `worker.sock` | The attempt's own `ipc` directory, mode `0666` in a `0711` directory, mounted at `/run/exaix/worker.sock` | Attempt worker and daemon | Every request carries the attempt token from `EXA_ATTEMPT_TOKEN`. A missing, wrong or foreign token gets `unauthorized` and a journal row. One socket serves one attempt. An offered `run_command` call crosses this channel and runs in a separate command container. |

| Provider connection | Outbound from the daemon | Daemon and a registered provider | One connection per approved request, to a checked public address with TLS hostname verification, or to an opted-in `127.0.0.1` fixture. No proxy and no redirect. Each route has its own circuit breaker and each send has its own permit. |

The worker never sees `daemon.sock` or `journal.db`. Its only path back to the daemon is its own `worker.sock`. It has no network, so it reaches a provider only through `provider_complete`.

## Operations that cross a boundary

- `attempt.run` on `daemon.sock` starts one attempt. The daemon attests the backend, qualifies the image, stages the Blueprint and skills read-only, opens the worker socket and journals each step under one trace ID.
- `portal.grant.issue` on `daemon.sock` issues a portal grant. A portal file read needs a live grant for that portal. The portal broker in the daemon resolves the path. The controller never opens portal files itself.
- `provider_complete` on `worker.sock` asks for one model completion. The daemon checks the task and prompt, resolves the route from its boot route plan, authorizes the destination, journals the permit, reads the key and sends the request; it may fall back to the next chain route when the call is not restricted. The [provider egress guide](provider-egress.md) gives the details. When the mock provider is selected, the daemon answers the request itself: it reads no key, opens no provider connection and writes no permit. The [mock provider guide](mock-provider.md) gives the details.
- `execution_complete` on `worker.sock` asks for one ReAct model turn of an `execute-step` attempt. The request carries the prompt, call index, `max_tokens`, `temperature`, bounded parse errors and, in native mode, the tool results, at most 2 MiB. The daemon verifies the attempt token, task and round overrides, journals each reported parse error as `agent.react_action_parse_failed`, and admits one provider round. In text mode the round has no tool definitions. In [native mode](attempt-isolation.md#native-tool-turns) the daemon adds the tool definitions and the conversation, and accepts results only for the open call IDs. The response is at most 1 MiB. The daemon records no provider turn for a refused request.
- Planning tool rounds stay inside the daemon and the broker. The daemon holds the planning conversation, appends each round's tool rows and `llm.call.started` in one acknowledged batch, and asks the broker to execute the confined read calls under the run-bound grant, one activation lease and one acknowledged permit per round. The broker's scoped root opens only regular files inside the activated portal, refuses symlinks, files with a link count above one, special files and mount crossings, and returns portal-relative results. The planner worker never sees a tool call or a tool result. Engaged rounds are admitted as `restricted`; a remote round also needs a destination ceiling that allows `restricted`.
- `config.reload` on `daemon.sock` re-reads the startup config file. The daemon journals `config.reload.applied` with `previous_generation` and `generation`, or `config.reload.failed` with a bounded `reason` while keeping the last good config. `SIGHUP` triggers the same reload. `[tools]` policy changes apply from the next planning round; `[planning]` and `[request_analysis]` changes apply from the next run.
- `plan.show` and `plan.approve` on `daemon.sock` read a stored plan and record its approval. Only the daemon owner can call them. After the approval transaction commits, the daemon runs the approved-run handoff and notifies the execution scheduler.
- `run_command` on `worker.sock` asks for one command from an execute-step task that offers it. The worker sends `command`, `args` and an optional relative `cwd`; the daemon validates the allowlist and launches a separate rootless Podman command container with `/work` and `/deps:ro`. The worker gets the bounded result and never starts a command itself.
- `dependency.approve` on `daemon.sock` approves one `needs_dependency` park. The daemon verifies the parked state, manifests, taint and egress binding, commits a single-use grant, prefetches into the retained run cache and resumes the run. Approval works only while the parked attempt waits in the same daemon process; a daemon restart discards the pending approval state, and approval then refuses with `needs_dependency_not_pending`.
- `stop` and `status` on `daemon.sock` need the same peer UID as every other operation.

## Provider routes, fallback and circuits

The daemon resolves one immutable route plan at startup from `[agents].default_model`,
`[models]` and `[provider_strategy]`. `EXA_LLM_PROVIDER` and `EXA_LLM_MODEL` select one
overridden route and bypass chains. A chain runs in its configured order after a failed route
only when the failure is fallback-eligible; planning tool rounds and portal content stay on
their route and send no fallback permit.

A route is a compatible `openai-chat` route or an `openrouter` route. The OpenRouter route
uses the pinned origin `https://openrouter.ai` and path `/api/v1/chat/completions` and reads
its model capabilities and prices from a recorded static table. The daemon never fetches the
model catalog. A model absent from the table is unpriced and fails closed with
`pricing_unavailable` for a paid call; a recorded entry without `tools` refuses a tool-bearing
request and suppresses planning tool offers. OpenRouter privacy pins and forced `zdr`,
`data_collection` and `allow_fallbacks` values are evaluated before any request body or
egress permit exists.

The daemon owns the fallback loop and the circuit breaker. Each candidate hop passes one
ordered admission: restriction, target support, OpenRouter privacy, destination registry,
`allow_net`, purpose and classification ceiling, credential availability, circuit, then token
and paid budget. Every dispatched hop gets its own permit ordinal, body digest, destination
and budget reservation; skipped hops send nothing and consume no permit. One attempt budget
covers retries and hops of the logical call. A separate in-memory circuit breaker per
`destination_id`, `provider_id` and `model` opens after 5 counted failures for 60 s or after
an open-at-once status for 15 min, allows one half-open probe after the wait, and closes
after 2 half-open successes. A plain HTTP `429` starts a 60 s route cooldown with no usable
`Retry-After`. Restart starts every circuit closed. Fallback, circuit and paid settlement
state is durable in the journal rows; static capability lookup, route resolution and privacy
planning emit no log record.

## Residual risk

The peer UID check cannot tell apart processes of the same user. Any process of the workspace owner can use `daemon.sock`, including another AI coding agent or editor extension that runs as that user. Such a process can issue portal grants, read granted files, approve plans, start attempts and spend provider budget within the configured rate limits.

Attempt workers and command containers run untrusted code, and neither gets a path to `daemon.sock`. Their container user maps to a subordinate UID of the workspace owner, not to the workspace owner, so a process that escapes a container runs as that subordinate UID; the host kernel and rootless runtime stay trusted. Command containers also have no `worker.sock`, `/staging` or `EXA_ATTEMPT_TOKEN`.

## Request-to-plan path

The request watcher hands a stable file to the run controller. The controller parses the kept
frontmatter, publishes the `request` and `run` objects under the single `runs/<run-id>/` prefix,
and commits admission in one journal transaction. The continuation assembles the trusted prompt
from the Blueprint, selected skills and any broker-listed portal names, then runs one isolated
`exaix agent plan` attempt. The worker sends the prompt digest over `plan_complete`; the daemon
parses the bounded reply, publishes `plan/plan-v1`, commits `Planning → AwaitingPlanApproval`,
and writes the rendered view only after the state commit. A failed view write is logged as
`plan.view.write_failed` and never changes the run state. Each run captures one planning config
snapshot at the start; the planning tool session refreshes the `[tools]` round policy before each
round, while a reload keeps an in-flight round and run on their captured snapshot.

## Plan approval path

`exactl plan approve` sends `plan.approve` on `daemon.sock`. The daemon checks the peer UID, reads
the run definition and the stored plan from the run directory, and compares the requested digest
with the stored plan. It then publishes one grant slot and commits one journal transaction with the
`approved` and `consumed` grant events and the `plan.approved` row. The journal is the authority.
The daemon handles one approval at a time. A repeated request ID returns the stored result without
reading the grant slot; the handler does not watch for client disconnect, so an approval can still
commit after the client stops waiting.

After the commit, the daemon runs the approved-run handoff and publishes the approved view through
scoped roots for the Plans, Active and Archive directories. The daemon also holds a scoped root for
Requests. Startup refuses unsafe overlaps among these four roots; Plans and Active may name one
directory, where the approved view replaces the source with a rename. A failed publication keeps the
decision, appends `plan.view.write_failed` and never suppresses the handoff. A FUSE or double-mount
directory identity can misclassify one directory, and a crash between the archive link and Active
removal can leave both entries. The view is never authority. `plan show` folds the current state and
validates the stored approval against the stored grant slot and the current configuration
generation, policy revision and validation digest.

The handoff validates the committed approval row, grant slot, plan digest, action tools and write
actions, then appends one `awaiting_plan_approval → executing` transition in one journal transaction.
When the daemon has no execution image or worker runtime, the run stays in `awaiting_plan_approval`.
A plan with another tool or an unsafe write is refused, leaves the run in `awaiting_plan_approval`,
and starts no attempt. Startup and approval replay recover a
committed approval that has no execution transition. Approval and handoff make no network call and
start no worker container; the [request planning guide](request-planning.md#show-and-approve-a-plan)
gives the commands, and the [Factory model](factory-model.md#plan-approval-records) gives the records.

## Approved-run execution path

After the handoff commits `Executing`, the serial `StepScheduler` runs one `execute-step` attempt for
one plan step at a time. The handoff is idempotent and notifies the scheduler. The scheduler
recovers approved runs without a transition, reclaims stale attempts, reconciles pending effects and
parks held or quarantined attempts once. The worker receives the step task and a read-write `/work`
mount. The executor, not the worker, resolves the base commit through the portal Git port and
exports the base tree into `/work` through the broker. It also loads the skills of the plan and fits
the prompt to its budget. The worker runs the ReAct loop with the
[ten file tools](factory-model.md#core-step-execution) and stages a strict `step_result.json`. When
the task offers `run_command`, each call goes over `worker.sock` to the daemon and runs in a
separate command container. The worker never starts a repository command itself.

After the worker exits and the container is removed, the daemon reclaims staging and `/work`, walks
`/work` with `Lstat`, hashes the candidate tree, diffs it against the exported base and applies the
step scope, ignored-output, sensitive-path and HITL rules. An immutable protected-path change parks
`tamper_rule` with no commit. An out-of-scope change quarantines the step and keeps its held
changes. An accepted candidate gets one round-scoped effect intent in the journal and effect slot,
then the broker builds the exact tree, commit and trailers and updates `refs/heads/factory/<run-id>`
with compare-and-swap. The result is one `git.commit.created` row and `execution.step.finished` row
per committed step. A failed effect and its park commit together; an unknown outcome parks for
reconciliation and exits only through reconciliation against the ref.

After the last step commits, finalization runs Pass-1 base-test validation in a standalone
read-only command container over an owner-only validation tree with protected base paths restored,
then advances the base ref through a local compare-and-swap merge. A validation failure parks
`validation_failed`, a moved base parks `base_moved` without overwriting it, and an unknown merge
outcome parks `effect_reconciliation_required`. Without `run_command` wired, the last step parks
`verification_unported`. The [Factory model](factory-model.md#core-step-execution) gives the rules
and records, and [Attempt isolation](attempt-isolation.md#step-execution-task) gives the worker and
`/work` details.

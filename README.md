# exaix-go

Go implementation of Exaix. It builds the Exaix runtime together with the Factory workflow:
authorization, isolated attempts, validation and recovery, each under explicit security
boundaries. The [Factory and security contract](docs/factory-model.md#security-and-the-factory-lifecycle)
defines how these parts fit together. The [glossary](docs/glossary.md) fixes the terms.

## Status

The module provides the `exaix` and `exactl` programs, the `internal/platform` seam,
and the engineering gates: the pinned linter, the layer checker, the vulnerability scanner,
and the commit-message validator.

## Commands

`cmd/exaix` builds two programs, and the program name selects the commands. `exaix` runs the
daemon. `exactl` is the controller. Build both from the module root. The daemon mounts its own
executable into each attempt container, so build it statically with `CGO_ENABLED=0`:

```bash
CGO_ENABLED=0 go build -o exaix ./cmd/exaix
CGO_ENABLED=0 go build -o exactl ./cmd/exaix
```

Run `exaix --help` or `exactl --help` for the installed command's usage. Run either
program with `--version` to see its module version, edition, target, and source revision.
A local build can report `(devel)`. The revision is `unknown` when the build has no
version-control metadata. When present, `modified` reports whether the source tree was
modified at build time. Both options write to standard output and exit with status 0.

- `exaix daemon [--config <path>]` runs the foreground Linux workspace daemon. [Daemon guide](docs/daemon.md) lists profile controls, files, readiness, refusals and recovery.
- `exactl daemon start [--config <path>] [--ready-timeout <sec>] [-o <text|json>]` starts the daemon in the background and returns when it is ready.
- `exactl daemon status [--config <path>] [-o <text|json>]` queries authenticated local daemon state.
- `exactl daemon stop [--config <path>] [-o <text|json>]` stops the running instance and waits for lock release.
- `exactl portal activate|deactivate|grant issue|grant revoke|grant ack|read` manages configured portals and reads one granted regular file through the running daemon. The [portal broker guide](docs/portal-broker.md) lists the commands, limits and refusal reasons.
- `exactl config check-file <path>` checks one configuration file.
- `exactl config get <key>` prints the effective value of any registered setting. Pattern keys such as `paths.*` and `models.*.model` resolve one concrete dotted segment.
- `exactl config set <key> <value>` and `exactl config unset <key>` write one override to `<root>/.exa/config.db` and ask a running daemon to reload. They store swap class `hot` and parse the value as JSON, JavaScript Number, boolean or text; a JSON string list stores as JSON array text. A stored override takes precedence over the startup file.
- `exactl config history guardrail.screen_timeout_ms`, `exactl config rollback <key> <id>` and `exactl config compact [--recover]` inspect history, append a rollback row and compact or recover the override table. Rollback keeps the target row's swap class; startup and reload skip unset override rows.
- `exactl config lock add|remove|list` and `exactl config block add|remove|list` lock keys and block patterns against config writes.
- `exactl memory search <query>` ranks Memory entries from the derived FTS5 index and `exactl memory rebuild-index` rebuilds it from the canonical Memory files. `exactl memory project|execution|global` shows the canonical views and `exactl memory delete <id>` writes a durable tombstone. See [memory](docs/memory.md) for ranking fields, provenance, deletion, rebuild rules and the `search_memory` planning tool.
- `exactl cost report` prints the LLM cost table from journal `llm.usage` and `provider.call.settled` rows with trace, portal, model and grouping filters. See [configuration](docs/config.md#cost-report) for fields, unknown rules and grouping.
  See [configuration tooling](docs/tooling.md#configuration-get) and [configuration](docs/config.md#durable-overrides) for flags, precedence and refusal categories.
- `exactl factory fold <snapshot.json>` prints the run state and the open reachability keys of one exported snapshot. It reads one file, opens no journal database and writes nothing. [Tooling](docs/tooling.md#factory-snapshot-fold) lists the input shape, limits and status codes.
- `exactl log list --db <path>` lists the newest 50 rows from an existing journal. [Tooling](docs/tooling.md#journal-list) describes table and JSON output.
- `exactl log wait --db <path> --event <name>` waits for a committed event. [Tooling](docs/tooling.md#journal-wait) describes the cursors and exit statuses.
- `exactl log key init [--config <path>]` prints a new journal signing seed and the `secret-tool store` command for the workspace key without writing a file or Secret Service item. [Tooling](docs/tooling.md#journal-checkpoints-and-signing) lists key setup and pin trust.
- `exactl log verify --db <path> [--checkpoint <file>]` verifies one journal hash chain and any signed checkpoints read-only, and checks an optional exported pin. [Tooling](docs/tooling.md#journal-verify) lists the report, store error kinds and exit codes.
- `exactl log checkpoint export --db <path> --out <file>` writes the latest signed checkpoint pin with mode `0600` without replacing an existing file. [Tooling](docs/tooling.md#journal-checkpoints-and-signing) lists key setup and pin trust.
- `exactl attempt qualify --image <ref@sha256:...>` qualifies the local Linux OCI attempt backend (Podman preferred, Docker accepted) across all 7 containment and cleanup checks. [Attempt isolation](docs/attempt-isolation.md) lists supported profiles, checks, failure reasons and quarantine recovery.
- `exactl attempt run --image <ref@sha256:...> [--role <name>] [--lang <go|ts>]` runs one isolated worker attempt through the running daemon. Worker runs need rootless Podman. [Attempt isolation](docs/attempt-isolation.md#running-an-attempt) lists the flags, the result categories, the worker channel, Blueprint and skill delivery, and recovery of a kept attempt directory.
- `exactl attempt run --image <ref@sha256:...> --task complete --prompt-file <path>` gets one model completion through the daemon. The worker never holds the provider key. The [provider egress guide](docs/provider-egress.md) shows the setup, limits and refusal reasons. With `EXA_LLM_PROVIDER=mock`, the daemon answers from the built-in mock provider, with no key and no network. The [mock provider guide](docs/mock-provider.md) shows the strategies, recorded fixtures and call sites.
- `exactl plan show <run-id> [--config <path>] [-o <format>]` prints the stored plan digest, the run state and the approval of one run through the running daemon. [Request planning](docs/request-planning.md#show-and-approve-a-plan) lists the fields and refusals.
- `exactl plan approve <run-id> --plan-digest <digest> [--request-id <id>] [--config <path>] [-o <format>]` records the approval of that exact plan and publishes the approved view. After the approval commit, the daemon runs the approved-run handoff and starts a core step execution when the execution image and worker runtime are configured. [Request planning](docs/request-planning.md#show-and-approve-a-plan) lists the execution handoff and refusals. [Tooling](docs/tooling.md#plan-commands) lists the syntax and exit statuses.
- `exaix agent probe` runs inside the attempt container.

The [runtime architecture](docs/architecture.md) shows the processes, the channels between them and the trust boundary of each channel.

## Environment setup

Every gate needs the pinned Go toolchain. The steps below are verified on Linux x86_64
(including WSL2). Other hosts: [docs/tooling.md](docs/tooling.md#toolchain-setup).

1. Install the host tools: `git`, `make`, `curl`, `tar`, `sha256sum` and a C compiler
   (`gcc` or `clang`). `make test RACE=1` needs the C compiler for the race detector.
1. Install Go 1.27.5, the version in [go.mod](go.mod). The user-level install needs no `sudo`:

   ```bash
   cd "$(mktemp -d)"
   curl -fsSLO https://go.dev/dl/go1.27.5.linux-amd64.tar.gz
   echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  go1.27.5.linux-amd64.tar.gz" | sha256sum -c -
   mkdir -p ~/sdk && tar -C ~/sdk -xzf go1.27.5.linux-amd64.tar.gz && mv ~/sdk/go ~/sdk/go1.27.5
   ```

1. Put Go on `PATH`. In `~/.bashrc`, add the line above the "not running interactively"
   guard, so that git hooks and editor tasks also find Go:

   ```bash
   export PATH="$HOME/sdk/go1.27.5/bin:$PATH"
   ```

1. Check the install in a new shell: `go version` must print `go1.27.5 linux/amd64`.
1. Run `make check`. The first run downloads the modules, the pinned `golangci-lint` and the
   `govulncheck` database, so it needs network access.
1. Run `make hooks` once. It installs the pre-commit and commit-msg hooks.

`make check` stops with `Unstaged tracked changes are present` when the worktree has
unstaged edits. Stage or revert them first.

## Layout

- `cmd/` — edition entry points (`cmd/exaix`).
- `internal/leaf` — leaf layer with no internal imports.
- `internal/schemas` — schema layer that imports only leaf.
- `internal/core/l0` — Layer 0 with no Layer 1 or platform I/O imports.
- `internal/core/l1` — Layer 1 boundary.
- `internal/platform` — the platform seam.
- `tools/` — the linter bootstrap, the layer checker, the documentation checker, and the
  commit-message validator.
- `docs/` — [runtime architecture](docs/architecture.md), [layout](docs/layout.md), [tooling](docs/tooling.md), [daemon](docs/daemon.md), [configuration](docs/config.md),
  [attempt isolation](docs/attempt-isolation.md), [provider egress](docs/provider-egress.md), [mock provider](docs/mock-provider.md), [style](docs/style.md), [dependencies](docs/dependencies.md), the
  [Factory model](docs/factory-model.md) and the [glossary](docs/glossary.md).

## Core step execution

An approved plan runs through one `execute-step` attempt per step in a serial scheduler. A step has
ten file tools that read, search, write, move, copy, patch and delete inside a read-write `/work`
mount. Each write must use the tool and the paths of an approved action. An approval does not fix the
content, so [review the commit](docs/request-planning.md#what-an-approval-permits) before you use it.
The daemon exports the bound base tree into `/work`, checks the step scope, the ignored output and the
sensitive paths, and creates one exact commit on `refs/heads/factory/<run-id>` through the portal broker. A durable effect record binds
the commit.

With `[tools.run_command] enabled = true`, a Blueprint that lists `run_command` in
`permitted_tools`, a digest-pinned command image and a rootless Podman backend, the step also
offers `run_command`. It is execution-time only and is never a plan action. The worker sends each
call over `worker.sock`; the daemon runs it in a separate command container with `--network=none`,
`--read-only`, cgroup limits, a bounded exec `/tmp`, `/work` and `/deps:ro`. The container has no
`worker.sock`, `/staging` or `EXA_ATTEMPT_TOKEN`. Command output is bounded to a 48 KiB head-and-tail
excerpt, with a timeout, an output-stall watchdog and a host-side work disk cap. A missing
dependency parks the run at `needs_dependency`; the owner approves with `dependency.approve` on
`daemon.sock`, and the daemon prefetches with lifecycle scripts disabled into the retained per-run
cache under `<paths.deps>/<run-id>` (default `.exa-deps`).

After the last step commits, the daemon checks the protected paths, runs Pass-1 base-test validation
in a standalone read-only container over an owner-only validation tree with protected base paths
restored and the retained `/deps` cache mounted, and advances the base ref with a local
compare-and-swap merge through the portal broker. An immutable protected-path edit parks at
`tamper_rule` with no commit, a failed validation parks at `validation_failed`, and a moved base
parks at `base_moved` without overwriting the ref. Without `run_command` wired, the run parks at
`verification_unported`.

- [Step execution settings](docs/config.md#core-step-execution-settings): `[react]`, file and search
  limits, the cost target, native tool calls and `[tools.run_command]`.
- [Workspace paths](docs/config.md#workspace-paths): `paths.deps`, the retained per-run dependency
  cache location.
- [Attempt isolation](docs/attempt-isolation.md#step-execution-task): the tools, the prompt budget, the
  container, and the recovery of a kept directory.
- [Attempt isolation command containers](docs/attempt-isolation.md#command-containers): isolation,
  offline environment, dependency prefetch and Pass-1 validation.
- [Park reasons and log records](docs/daemon.md#execution-lifecycle-and-recovery): what stopped a run and
  what to do.
- [Factory model](docs/factory-model.md#core-step-execution) and
  [Portal broker](docs/portal-broker.md#trusted-git-export-and-commit): the scope, validation, CAS
  merge and commit rules.

Known limits: `run_command` uses an explicit argument vector and no shell. A run parked at
`needs_dependency` resumes after owner approval only while the parked attempt waits in the same
daemon process; a daemon restart discards the pending approval state and approval refuses with
`needs_dependency_not_pending`. Other parks do not resume. Real container isolation
of a step is proven only by a receipt of the [live test](docs/tooling.md#attempt-runs) on your host. A
skipped test is no proof.

## Gates

```bash
make check        # local gate list; RACE=1 adds the race detector
make ci           # check with the race detector, the vulnerability scan and every release target
make hooks        # install the pre-commit and commit-msg hooks
make lint         # pinned golangci-lint and formatters
make layercheck   # cross-OS cgo and pure-layer test checks
make vuln         # pinned govulncheck against the module
make test         # host test suite; RACE=1 adds the race detector
```

The gate details are in [docs/tooling.md](docs/tooling.md). Agent procedures are in
[AGENTS.md](AGENTS.md) and [.agents/skills](.agents/skills).

## Request planning

`exactl request create --file request.md --agent default` writes a request into
`Workspace/Requests/`. The daemon admits it, runs one digest-pinned planning attempt, stores the
canonical plan under the run directory and renders `Workspace/Plans/<request-id>_plan.md`. Use
`--portal` to bind a portal request before publication. The full guide is
[docs/request-planning.md](docs/request-planning.md).

When the `[quality_gate]` holds a request for clarification, no run exists yet. Only the daemon
owner can list and answer the open questions:

```bash
exactl request clarify request-1a2b3c4d
exactl request clarify request-1a2b3c4d --answer "q1-1=Update src/parser.go to parse JSON and verify that the API returns the expected result."
```

The first command prints each open question as `<question-id>: <text>` and writes nothing. The
second command prints `request <id> answered round <n>` and appends a `## Clarification round <n>` section
to the request file. The daemon then assesses the new revision again. After
`max_clarification_rounds` answered rounds, a request that still needs clarification is
refused with `request.clarification.exhausted`. A refused command prints `request error:
<reason>`: `request_id_invalid`, `peer_refused`, `not_held`, `stale_round`,
`unknown_question`, `answer_invalid`, `request_too_large`, `request_missing`,
`request_unwritable`, `journal_unavailable` or `daemon_unavailable`. A second answer to a round
that is already answered, or an answer after the request file changed, gives `stale_round`. A
request with no open round gives `not_held`. A request ID whose file is missing or unreadable,
does not parse or has no valid `trace_id` gives `request_missing`. A failed write of the answered
file, for example on a full disk, gives `request_unwritable`, and the file keeps its content. A
daemon that is not running or does not answer gives `daemon_unavailable`. A
refused answer also writes a `request.clarification.refused` journal row. Without a
`[planning] image` and a worker backend, the daemon does not plan requests, and the command
prints `request error: bad_request`. The [configuration guide](docs/config.md#request-quality-gate-settings) lists the gate modes
and outcomes, and the [Factory model](docs/factory-model.md#request-intake-before-admission)
explains how a held request differs from a parked run.

### Plan approval

`exactl plan show` prints the digest of a stored plan, and `exactl plan approve` approves exactly
that digest. An approval records the decision and publishes the approved view. After the
approval commits, the daemon runs the approved-run handoff. When the execution image and worker
runtime are configured, the handoff validates the stored plan and moves the run from
`awaiting_plan_approval` to `executing` once. A plan with another tool is refused with
`unsupported_execution_tool`, and a plan with an unsafe write with `invalid_write_action`. Without an execution image, the run stays in
`awaiting_plan_approval`. Only a run with a portal can be approved.

```bash
exactl plan show 11111111-1111-4111-8111-111111111111
exactl plan approve 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> --request-id approve-1
```

Without `--request-id`, the command generates a UUIDv4 and does not print it. A lost reply cannot
reuse that generated ID; run `plan show` to read the recorded approval. A repeat with the same
request ID, run and digest returns the stored first result and writes no new row, slot or view.
The replay does not read the grant slot. It runs the same idempotent handoff and returns the
stored approval fields with the current folded run state, so a replay after the handoff
answers `executing`; `plan show` reports the current folded state and checks the approval
against the current configuration and validation settings.

With the default paths, the approved view is `Workspace/Active/<request-id>_plan.md`, an earlier
Active view moves to `Workspace/Archive/<request-id>_plan_archived_<timestamp>.md`, and the source
leaves `Workspace/Plans/`. When `paths.plans` and `paths.active` name one directory, the approved
view replaces the source under that name and the archive keeps a copy. Startup refuses unsafe
overlaps among the Requests, Plans, Active and Archive roots. A view failure leaves the journal
decision in place and never suppresses the approval handoff; a crash between archive and Active
removal, or a FUSE or double-mount directory identity, can leave the view stale or duplicated.
The view is never authority.
[Request planning](docs/request-planning.md#show-and-approve-a-plan) is the full guide, and
[tooling](docs/tooling.md#plan-commands) lists the command syntax.

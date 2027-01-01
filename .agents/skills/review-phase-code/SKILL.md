---
name: review-phase-code
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Review Go Phase Code"
description: Verify a completed Go phase against its parent plan and write gaps into the plan.
short_summary: "Verify a completed Go phase against its parent plan and write gaps into the plan."
version: "1.4.1"
topics: ["go", "workflow"]
qwen_skill: review-phase-code
---

```text
Key points

- POST-implementation review: verify what was built against what the parent Go plan promised.
- Derive the required outcomes from the problem statement independently of the plan's completed
  step criteria; falsify each with production evidence and an adversarial case.
- A documented limitation, deferral or workaround is NOT resolved because it is tracked. It
  stays a gap when it prevents a required outcome.
- Read the plan, then every Go file it references.
- Run the close tier of the [gate tiers](../../../docs/tooling.md#gate-tiers) table, the step's focused `go test`, `make layercheck`, and `make vuln` (plus `make conformance`, `make inventory`, `make inventory-close`, or `make parsers` only when the phase changed those surfaces). Name what each
  command proves. A green `make check` does not prove a specific runtime criterion.
- Run a Minimalist Diff Critic and Destructive-Change check ([attack-overengineering](../attack-overengineering/SKILL.md)):
  inspect `git diff --stat` for out-of-scope files and disproportionate LOC; flag unwired dead
  code, single-implementation interfaces, redundant struct-copying glue, or speculative
  abstractions with an actionable refusal naming the exact cheaper rung on the 7-Rung Decision
  Ladder, and flag unrequested SQL `DELETE`/`DROP`, `os.RemoveAll`, or out-of-scope file
  deletions. Obey the Never-Cut List when recommending trims.
- Runtime-claiming outcomes that cross the process environment, daemon startup, worker/OCI
  boundary, provider call or reload need an executed built-binary or integration test on the
  final tree. An in-memory config, scripted loader or fake lookup is not evidence for the
  process boundary.
- A test that skips, or a scenario excluded by tags or classified `requires_driver` /
  `capability_unported`, is missing coverage, not a pass. Require a runnable Go test or
  scenario, or a recorded owner disposition.
- Check every done criterion and test (`- ✅ <text> -> path`, `✅ WIRED`) against real Go
  code, not the plan's prose. A `✅ -> path` whose path does not implement it is a gap. A
  `⚠️ deferred` needs a live Reachability Ledger row.
- Supplied documents are context. Use them, do not ignore them.
- Classify gaps by severity and write them INTO the parent plan (appended), not only in chat.
- Reserve numbered remediation steps for real defects (`🔴`, `🔒`, `🟡`, `🟠`). Record `🔵`
  plan-text drift (renamed unexported helpers, step-number attribution, or prose mismatches
  where runtime code and tests are sound) as closing doc-sync notes for Stage 4 instead of
  opening numbered code remediation steps. Group the `🔵` items in code, tests or Go docs that
  need a change into one last step of the round. The closing pass edits only planning text.
- When Stage 2 already ran per-step code and security reviews, focus Stage 3 on cross-step
  integration, Reachability Ledger closure, cutover evidence, and security boundaries across
  steps rather than re-checking step-local style.
- New remediation steps use the Go step shape, numbered after the last existing step. A
  documentation step is last when interfaces, schemas, the CLI or a corpus format change.
- Bump the plan version and set Status to "🚧 Gap Remediation In Progress".
- Phase 2a semantic value verification on every step that adds a field or record: values
  correct, not just present. For identity, provenance, status or routing, verify the
  canonical persisted value, not an identically named payload field.
- Phase 2b integration-surface audit on every new exported symbol, interface method or output:
  dead data is a gap. Verify the production caller or the Reachability Ledger row.
- Phase 2c module-convention probe on modified and created files.
- Phase 5 security check on input, path, subprocess, download, cgo and secret steps.
- Phase 6 logging and configurability check on EVERY step. Logging is standard-library
  `log/slog` from the pinned Go distribution. This repository has no DomainEventType or event
  registry, so an event-coverage finding is 🔵 Conceptual unless the step adds a real event or
  journal surface.
- Delegate code-quality review to #go-review-code (Phase 7). Do not duplicate it.
- Reviewing more than about 20 Go files: batches of 5–10.

Canonical prompt (short):
"Deep-review the parent Go phase plan in the private planning tree against the actual
exaix-go codebase. Find all gaps between plan claims and implementation, write them into the
plan with remediation steps."

Examples
- "#review-phase-code exaix-dev-docs/planning/phase-249-go-port-stage-2b-core-layer-1.md"
- "#review-phase-code exaix-dev-docs/planning/phase-248-go-port-stage-2a-core-layer-0.md
   Additional context: exaix-go/docs/layout.md, exaix-go/tools/layercheck"

Do / Don't
- ✅ Before reporting a guard or validation as inert, trace every layer that can enforce it
  (decoder, validator, caller) and write a characterization test. Report a gap only when it
  fails.
- ✅ Read actual Go source. Never trust the plan's description.
- ✅ Run every planned test the steps cite. `make check RACE=1` runs the race suite, but it does not
  prove that a named test exists, asserts the claimed value or fails without the change.
- ✅ Verify every criterion against real Go code and `_test.go` files.
- ✅ Cross-check each step against the Go step shape (Goal, Dependencies, Actions,
  Architecture Notes, Planned Tests, Success Criteria, step-manifest).
- ✅ Classify gaps 🔴 Critical / 🔒 Security / 🟡 Feasibility / 🟠 Testing / 🔵 Conceptual.
- ✅ Verify values, not presence (Phase 2a).
- ✅ Derive outcomes independently and record falsification evidence.
- ✅ Require executed built-binary or live evidence for process-boundary and environment-driven
  behavior; skipped tests and excluded scenarios are gaps.
- ❌ Accept an in-memory config or fake-lookup test as live evidence, or close on a receipt
  from an earlier production commit.
- ✅ Exercise lifecycle alternatives: success, failure, cancellation, abandonment and early
  exit, not only the happy path and one error return.
- ✅ Verify canonical persisted or indexed values for identity, provenance, status and routing.
- ✅ Trace exported symbols to production callers (Phase 2b) and check the Reachability Ledger.
- ✅ Check new code against module conventions (Phase 2c).
- ✅ Run Phase 5 on input, path, subprocess, download, cgo and secret steps.
- ✅ Include a numbered gap summary table.
- ✅ Write remediation steps in the full Go step shape, each with a valid step-manifest.
- ✅ Add a documentation step last on interface, schema, CLI or corpus-format changes.
- ✅ Bump the plan version and update the frontmatter status.
- ✅ Use supplied documents as context.
- ✅ Run Phase 6 on every step. Audit `log/slog` use, key-value pairs, levels and secret
  handling. Treat an event-coverage finding as 🔵 Conceptual unless a real event surface
  exists; then verify the typed record, field order and hash-chain inputs.
- ✅ Run Phase 4 corpus coverage on behavior-affecting steps.
- ✅ Reconcile every frozen conformance case, inventory entry and parser category against
  runtime evidence when the phase claims exhaustive coverage. Representative cases are not
  enough.
- ✅ Delegate Phase 7 (format, lint, vet, error handling, allocation, dependencies) to
  #go-review-code. Do not re-check it.
- ❌ Accept a test that pins a phase's historical plan, status, frozen inventory or old caller
  path. Review live behavior or a committed baseline.
- ❌ Mark a step gap-free without verifying its `_test.go` files.
- ❌ Skip Phase 5 on external-data, path or cgo steps.
- ❌ Invent remediation steps for code that exists and passes.
- ❌ Report gaps only in chat. Write them into the parent plan.
- ❌ Skip the gap summary table.
- ❌ Renumber existing steps. New steps continue the sequence.
- ❌ Accept hardcoded thresholds, timeouts or limits. Require named constants or a config field.
- ❌ Accept a tracked limitation that prevents a required outcome.
- ❌ Add Deno or TypeScript work to this repository. The parent owns the exaport prototype and
  the conformance-case generator. This repository consumes frozen JSON.
- ❌ Re-run #go-review-code's checklist. Use its report.
- ✅ Tag each gap `plan`, `evidence` or `impl` in the Gap Summary `Origin` column.
- ✅ Append the Outcome row to `## Planning Quality` when the verdict is
  `✅ IMPLEMENTATION COMPLETE`.

Related: #review-phase-plan; #plan; #next-steps; #commit; #go-review-code (Phase 7);
#go-test-development; #audit-security.

Workflow chain: #plan → #review-phase-plan → #next-steps → **#review-phase-code** →
#remediate-plan-gaps or #remediate-code-gaps → #commit → #self-improvement
```

## See also

- [plan](../plan/SKILL.md) — step shape, Go requirements, manifest
- [review-phase-plan](../review-phase-plan/SKILL.md) — pre-implementation analysis
- [go-review-code](../go-review-code/SKILL.md) — delegated code-quality review (Phase 7)
- [go-test-development](../go-test-development/SKILL.md) — test placement and style
- [AGENTS.md](../../../AGENTS.md) — branches, layers, gates, owner actions
- [docs/layout.md](../../../docs/layout.md) — reserved trees and layer rules
- [docs/tooling.md](../../../docs/tooling.md) — gate list and target commands
- [docs/dependencies.md](../../../docs/dependencies.md) — parser versions and logging decision
- [docs/factory-model.md](../../../docs/factory-model.md) — keep, redesign, omit, move

---

## Instructions for Agent

Deep post-implementation review. Output: (1) a chat summary; (2) edits written directly into
the parent plan: the required-outcome matrix, gap table, detailed gap entries, and numbered
remediation steps appended after the last step.

The parent plan lives in the private `exaix-dev-docs` planning tree. Name it in prose or in
inline code, not as a Markdown link: the link checker in this repository treats parent paths as
external references, and the private tree must not appear as a rendered link here.

### Phase 1 — Ingest

Read the whole plan: version, status, every step and completion marker, every Go path and
symbol. Read the supplied documents as ground truth. Read the problem statement, executive
summary, goal and success metrics as requirements in their own right, not as superseded by a
done step.

Read the repository rules that the plan must satisfy:

- [AGENTS.md](../../../AGENTS.md) for branches, owner actions and the gate list.
- [docs/layout.md](../../../docs/layout.md) for the reserved trees, the layer rules and the
  `import "C"` boundary.
- [docs/tooling.md](../../../docs/tooling.md) for the commands and what each one checks.
- [docs/dependencies.md](../../../docs/dependencies.md) for parser versions, licences and the
  `log/slog` decision.
- [docs/factory-model.md](../../../docs/factory-model.md) for the keep, redesign, omit and
  move classes.

### Phase 1b — Required Outcome & Falsification Matrix

Start from the plan's `## Falsification Matrix`: run each of its rows against the code, and
record a row whose planned test does not fail when the case is introduced as a gap. Then
derive the system-level outcomes that the problem statement requires, INDEPENDENTLY of the
done criteria, and add the rows the plan missed:

| Required outcome      | Production evidence                        | Adversarial case      | Verdict     |
| --------------------- | ------------------------------------------ | --------------------- | ----------- |
| <observable property> | <real call path / stored value / consumer> | <the way it can fail> | ✅ / gap ID |

Record independent findings before reading the delegated `#go-review-code` report; mark each
gap `own` or `delegated` in the Post-Gap Analysis. Verify each Falsification Matrix cell the
same way: the named test must assert the concrete adversarial input and outcome; a shared or
generic test name that does not name the case, or an assertion that would stay green when the
case breaks, is a gap.

Use outcomes that the problem statement, executive summary, goal, interfaces or metrics
materially imply. Go-specific adversarial cases:

- A lifecycle or replay: cancellation, abandonment, early exit and partial completion.
- A constrained output: an invalid-but-well-typed value.
- A decoder: a missing field against a null field, and a duplicate key.
- A layer guard: a seeded forbidden import under each supported target context.
- A conformance reader: a changed byte, wrong revision, duplicate case, missing case, extra
  file and a symlink.
- A parser: each recorded rejection category and each D28-pending correction.
- A classification: an entry whose only evidence is planned, not verified.
- Environment input or process boundary: a set/unset default, parsing, daemon-start read or
  worker/provider crossing needs an executed built-binary or live test, not only a unit test
  through an injected config or fake lookup. Run it with the default configuration, across a
  restart and with a failing dependency. A test that gates an event or changes a default that
  production does not is not evidence for the production sequence.
- Status surface: for a health or readiness endpoint, name the probe source per dependency
  (live at call time or static at construction) and probe the stated semantics: a dependency
  that fails after startup must produce the stated response. A static constructor-only check
  that reports ready after such a failure is a gap against any outcome claiming readiness
  reflects dependency health.
- Synchronous hook: for a notifier or hook invoked inline on a lifecycle path (for example
  a park notifier), state the worst-case delay to its caller from its named deadline and
  probe the wedged-endpoint case. A failure-only test (the hook returning an error) does
  not cover the delay a hanging hook adds to the caller.

A done step does not prove an outcome. If an outcome can fail while every criterion passes, it
needs its own trace and probe. A tracked limitation stays a gap when it prevents a required
outcome.

A step that relaxes a filter, guard or default (an unknown value passes, a missing field is
allowed) needs a probe over every registered subject. List the subjects from the real
implementation and record which ones newly pass: every target context (`linux/amd64`,
`linux/arm64`, `darwin/arm64`, `windows/amd64`), every parser category, every inventory class
and every conformance suite. A rule written for one subject usually applies to all of them.

### Phase 2 — Implementation Verification

For every completed step: verify that the implementation exists, that the planned `_test.go`
tests exist and pass, and that each criterion is met against real Go code. Stage the Go changes
before running `make check`: `make check` refuses unstaged tracked changes, because a staged
snapshot must not hide a worktree fix.

Run the step's focused tests directly:

```bash
cd exaix-go
go test ./internal/<package> -run '<TestName>' -v
```

A green race suite is not evidence that a named test asserts the claimed value. When a full-suite
run lists failures, classify each one at the phase's base commit, not at HEAD without the
latest step. From the parent checkout use `git -C exaix-go merge-base HEAD go-port`; inside this
repository use `git merge-base HEAD go-port`. Compare with the dependency commit named in the
plan. For every incomplete step: check whether it was implemented anyway with the plan
un-updated (🔵 Conceptual).

For automated checks, require positive execution evidence and reconcile the intended input
population against the observed subjects, including exclusions and parse failures. Zero
diagnostics alone can mean the check never ran. Verify a seeded violation fails through the real
entry point:

- `make layercheck`: plant a forbidden import and require the filename and rule
  (`leaf`, `schemas`, `l0-layer`, `l0-io`, `cgo`, `parse`, `walk`).
- `make conformance`: change a case byte, the reference revision or a digest and require a
  rejection.
- `make inventory-close`: remove the verified evidence and require a closure failure.
- `make parsers`: seed a scalar coercion or a different error category and require a failure.
- `go run ./tools/agentsdoc`: break a link, a skill name or a frontmatter field and require a
  failure.

For generated or installed artifacts, compare the producer revision and configuration with the
current inputs. Checksums prove integrity, not freshness. Check the conformance generation and
generator version, the linter lock digest, and the vulnerability database URL and update time.
Run the deployed consumer against a known violation rather than treating a valid manifest as
proof of current behavior.

**Step evidence counts.** Check each step's recorded evidence against the command output: it
names the exact command, exit status and observed pass/fail/skip counts; a bare "passed" or
missing count is an evidence gap.

### Phase 2a — Semantic Value Verification

Per new or modified field in a record, schema, config or output:

1. Value correct, not just present. It must agree with the injected dependencies, configuration
   and state.
1. Cross-validate against the component capability. Trace constructor or loader to emission.
1. Canonical storage and lookup: for identity, provenance, status, routing or authorization,
   trace through the write and the read boundary. A payload, log or cache match is not proof.
1. Go type fidelity: an integer stays an integer, a string stays a string, a bool stays a bool.
   A JSON decode that silently changes the type is a gap.
1. Absent against null, and an empty value against a missing value, stay distinct where the
   contract requires it.
1. Error categories are stable and are the recorded category, not any error.

### Phase 2b — Integration Surface Audit

Per new exported symbol, interface method or output field:

1. Grep the production callers, excluding `_test.go` files. Zero readers means dead data (🟠 if
   test-only, 🔵 if production-unused).
1. Trace each caller end to end. A claimed integration with another package must be wired.
1. Orphaned interface methods: the plan says package X calls the method, but it never does. 🔴 if
   the plan requires the integration, 🔵 if forward-compatibility only.
1. For every optional constructor argument, functional option or call parameter, grep the
   production call-site and confirm that it supplies each optional input. A caller that omits one
   leaves the feature dead even when the symbol is wired and its unit tests pass.
1. Verify constructor wiring: every new type is imported and constructed by production code.
   Test-only construction is production-dead (🔴 if the plan requires it, 🔵 if
   intentional-undocumented). Services are injected through the bootstrap or the caller, or they
   are dead regardless of test counts.
1. Audit the Reachability Ledger against real call-sites, not its own prose. This repository has
   no mechanized ledger checker, so grep the production callers directly. A row that names a
   test, a future step or an unbuilt command is not a production caller. Verify flagged rows by
   hand, first not last.
1. An exported symbol under `internal/` that no `cmd/` binary or parent consumer can reach needs
   a ledger row. The reachability rule applies across the module boundary, including the nested
   `editionstub` module.
1. Reconcile declared limitations with required outcomes. A deferral explains absence; it does
   not prove that the phase solves its problem.
1. Catalog additions: list every consumer that mirrors the catalog (validation, dispatch,
   prompt/ACI guidance, refusal lists and docs). For each new tool, action, option, config key,
   refusal reason or enum value, confirm each consumer has an entry. Confirm a test covers the
   full offered set, both default and enabled.

### Phase 2c — Module Convention Probe

Per modified or created file: survey 5–10 same-concern examples in the repository. Go
conventions to check:

- Table-driven tests with a case name and a clear failure message.
- Error wrapping with `%w`, sentinel errors, or a named error type.
- Functional options or an explicit constructor, as the neighbouring packages do.
- Package doc comments and exported-symbol comments.
- `testdata` placement and fixture naming.
- File naming, package naming and one concern per file.

Divergence is 🔵 Conceptual. An intentional divergence needs an Architecture Note
justification, or the step is underspecified.

### Phase 3 — Step and Documentation Compliance

Check every step for the Go step shape:

- Goal and dependencies.
- Actions with exact Go paths.
- Architecture Notes: layer tree, dependency injection, the Factory classification and the
  `import "C"` boundary where relevant.
- Planned Go tests and the gate commands.
- Success criteria with observable evidence.
- A `step-manifest` YAML block.

Check that each action is implementable in this repository with `make check`. Check that the
plan does not require Deno or TypeScript work here. Check that a documentation step is last when
public interfaces, schemas, the CLI or a corpus format change.

Reconcile the plan's symbol and file inventory with the committed diff: every symbol, file and
test named in Interfaces, Key Files, Actions and the Reachability Ledger exists with the named
role (or the plan says it was replaced); every shipped helper or test beyond the Planned Tests
appears in the step actions or evidence; and each Ledger `Added in` names the introducing
commit. A missing or renamed symbol, an unlisted shipped test/helper, or a misattributed Ledger
row is a gap.

### Phase 4 — Corpus and Replay Coverage

For behavior-affecting steps, verify that the conformance suites, inventory entries and parser
cases exercise the behavior. Ask of each assertion: would it fail if the feature were removed?

- Conformance: verify the suite ID, reference parent and lockfile, generation digest, every case
  digest, the case set and the path rules. Add a reconciliation table when the plan claims
  exhaustive coverage. Every row cites a test that replays the real reader.
- Inventory: verify the class, concept, reason and known callers. A kept entry needs a suite that
  replays; a redesign needs a passing spec test; an omission needs a disposition; a move needs an
  existing target phase. `make inventory` accepts planned evidence; `make inventory-close`
  requires verified evidence.
- Parsers: verify the reference versions, each rejection category, absent against null, and the
  D28-pending corrections with their recorded reference outcome.
- Negative cases: a drifted input, a changed digest, a symlink escape and a duplicate key must be
  refused.

The parent owns the exaport prototype, the conformance-case generator and the scenario
framework. This repository consumes frozen JSON. If the plan claims scenario behavior, verify the
parent scenario result or require a Go-side replay; do not add the scenario framework here.
- Live and scenario coverage: a test skipped by its environment gate and a scenario excluded by
  tags or classified `requires_driver` / `capability_unported` are not coverage. For a
  runtime-claiming behavior require a runnable Go test or scenario, or an explicit owner
  disposition; a live receipt from before a production change does not cover the final tree.

For lifecycle, streaming, transaction or retry operations, enumerate the terminal alternatives
(completion, failure, cancellation, abandonment, early exit) and verify that each has an
observable outcome and a test where behavior is new.

### Phase 5 — Security Gap Analysis

Per step that touches input, the filesystem, a path, a subprocess, a download, cgo, secrets or
shared state, verify each item. Each failure is 🔒.

1. Every input is validated before use, including empty, oversized and malformed values.
1. Every path is validated for containment. Reject an absolute path, `..` and a symlink escape
   where the contract requires containment.
1. A subprocess receives an argument vector, never a shell string built from input.
1. A downloaded artifact is verified (digest, size, source) before execution.
1. Every error on a security-relevant path is checked. No silent ignore.
1. `import "C"` appears only under `cmd/exaix_native`. Layer 0 imports no `os`, `net`, `os/exec`
   or `syscall`.
1. Secrets and whole environment maps are never logged.
1. A network read and a file read are bounded by a timeout and a maximum size.
1. A hostile case fails through the real entry point, not only a unit helper.
1. Platform-specific path and symlink behavior is verified for every supported target context.

### Phase 6 — Traceability, Logging and Configurability

Run this on every step, not only on steps that claim observability.

**Logging.** Logging is standard-library `log/slog` from the pinned Go distribution. No external
logging module is added. Verify:

- The handler is constructed once at the boundary and passed down, not created per call.
- The level is explicit and matches the planned behavior.
- Key-value pairs use stable keys. An error is an `error` attribute, not a formatted string.
- A trace or request identifier is attached wherever a real correlation field exists.
- No secret, token or whole environment map appears.
- No `fmt.Printf`, `log.Printf` or `println` remains as production logging.
- A new behavior that claims an observable log has a test that observes the handler output.

This repository has no `DomainEventType`, event registry or audit event surface. An
event-coverage finding on a Go tool is therefore 🔵 Conceptual unless the step adds a real event
or journal surface. If it does, verify the typed record, the field order, the timestamp and
correlation fields, the hash-chain inputs and a test that drives the real writer. A described
state change with no observable record is a gap even if the criteria never claimed one. A
load-bearing component with no log, no ledger row and no other observable output is 🔵
Conceptual.

**Configurability.** Every threshold, timeout, limit and size bound is a named constant or a
config field. `mnd` catches an unexplained literal; a named literal is still a gap when the plan
says the value is tunable. Verify the default, the validation, and the enable and disable path.
A caller-supplied zero value that silently disables a guard is a gap.

**Traceability.** Every new symbol has a production caller or a Reachability Ledger row. Verify
the row against the real call-site.

### Phase 7 — Code Quality Review

Read the delegated `#go-review-code` report only after the independent Phase 1b and Phases 2–6
pass has recorded its own findings; mark each gap `own` or `delegated`. Delegate to
#go-review-code. Run it on every touched Go file **in the same review pass** (before
opening remediation steps) so plan-vs-code gaps and Go quality/security findings enter one
combined remediation cycle instead of triggering a second closure pass. A finding INTRODUCED by
this phase's implementation is a gap classified per Phase 8. Use #go-review-code's report; do not
re-run its checklist. Verify each delegated finding against the code before you write it as a
gap. A finding that calls a guard redundant or inert follows the characterization rule in Do /
Don't: trace every layer that accepts the value and prove that removing the guard changes
nothing. A phase whose status says "review-code pending" is not closeable. Record the
delegated report in the Post-Gap Analysis, or leave both status fields open.

### Phase 8 — Gap Classification

| Symbol         | Meaning                                                                                                                                     |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------- |
| 🔴 Critical    | Blocks correctness; fail-open security; an import cycle or layer inversion; a panic on valid input; a corrupt or stale fixture treated as valid |
| 🔒 Security    | OWASP violation; missing control; path traversal; unvalidated subprocess argument; secret logged; unbounded read or goroutine; missing timeout; silent swallow on a sensitive path; `import "C"` outside `cmd/exaix_native` |
| 🟡 Feasibility | Unverifiable or risky claim; blocking I/O on a hot path; missing fallback; redundant I/O; a supported target that does not build                                |
| 🟠 Testing     | Missing or underspecified test; a test that never asserts the claim; missing negative case; uncovered edge; flaky fixture                                        |
| 🔵 Conceptual  | Minor mismatch; missing doc marker; style divergence from the module convention; unused export; missing Factory classification                                  |

Build a gap summary table before the detailed entries.

**Gap origin.** Tag each gap with one origin in the Gap Summary `Origin` column. Ask: would a
correct implementation of the plan as written still have this gap?

| Origin     | Use when                                                                                         |
| ---------- | ------------------------------------------------------------------------------------------------ |
| `plan`     | Yes. The plan was missing, ambiguous or wrong.                                                   |
| `evidence` | The planned tests or acceptance checks could not show the criterion.                             |
| `impl`     | No. The plan was clear and the code diverged. Quote the plan text that the code did not follow. |

**Missed by.** Tag each `plan` and `evidence` gap in the Gap Summary `Missed by` column with
the process check that should have found it: `review-phase-plan Gate <n>` (Gates 1–4) only
when the approved plan text, contract or test plan already carried the defect and the review
read past it; for a later evidence record, step note or closing record produced after
approval, name the owning later check (`next-steps step 14a`, `review-phase-code Phase 2`,
`phase-pipeline Stage 4`) instead. Use `no check` when no rule covers it. Write `—` for an
`impl` gap. Each `no check` row is a mandatory skill patch in #self-improvement-retro.

**Documented sets.** For every set of values that the code defines and a document lists
(refusal reasons, states, record names, exit codes), derive the set from the code: the
constants or the switch that returns them. Compare it with the set in the README, `docs/`
and the plan. A value in one and not the other is a gap. Do not pin a count.

**Defense-layer accumulation.** When a gap's fix adds another runtime package or defense layer
to a capability that already needed others, write two options into its Resolution: the code fix,
and narrowing or dropping the requirement that creates the surface. Flag the choice for the user
in the verdict. A review that only adds defenses grows the capability without anyone deciding
that its requirements are worth the cost.

### Phase 9 — Write Gaps and Remediation Steps Into the Parent Plan

Append using exactly this structure:

````markdown
---

## Post-Gap Analysis — <ISO date> — Verdict: ⚠️ GAPS FOUND / ✅ IMPLEMENTATION COMPLETE

<!-- GAP-N numbering is scoped to THIS Post-Gap section. A pre-existing Pre-Gap section has a
     separate numbering scope. Do not renumber or continue it. When the plan already has a
     Pre-Gap section, write this section's ids as PG-N so that a grep for one id has one
     meaning. -->

### Required Outcome & Falsification Matrix

| Required outcome | Production evidence | Adversarial case | Verdict |
| ---------------- | ------------------- | ---------------- | ------- |

### Gap Summary

| # | Step | Severity | Origin | Missed by | Description |
| - | ---- | -------- | ------ | ----------- |

### Gap Detail

#### GAP-1 — 🔴 Critical — Step N: <title>

**Finding:** <detailed explanation>
**Expected (plan says):** <quoted plan text>
**Actual (code shows):** <reality>
**Impact:** <consequence if not fixed>

---

## Gap Remediation Plan

### Step <N+1> — Remediate GAP-1: <title>

**Goal:** <observable outcome of the fix>

**Dependencies:** Step <N>.

**Actions:**

1. `<exact Go path>`: <specific change>

**Architecture Notes:** <layer tree, dependency injection, Factory classification>

**Planned Tests:**

- [ ] Go: `<package>`: "<test name>" — <what it verifies>.
- [ ] Gate: `make <gate>` — <the seeded or real condition it must reject>.

**Success Criteria:**

- [ ] <measurable criterion>

```yaml
# step-manifest
step: <N+1>
title: "<remediation step title>"
agent_role: senior-coder
skills: [go-development, go-tdd-workflow]
portal: exaix-self
target_branch: feat/phase-NN
depends_on: [<previous step>]
acceptance:
  tests:
    - "<the step's key planned test>"
  outcomes:
    - "<the observable outcome>"
```
````

Every remediation step MUST end with a `step-manifest` and use the same `target_branch` as the
rest of the plan. The parent pre-commit gate rejects the commit with "A phase
plan step is missing or has an invalid step-manifest" otherwise, at commit time only. Author
criteria as `- [ ] <text>` and tests as a backticked name without a `->` path. The #next-steps
skill rewrites met items to the done form; the gate blocks any `- [ ]` left in a committed step.

No plan review reads these steps. Before the commit, check each step that changes behavior
against the Falsification Matrix and Gates 1–2 of
[review-phase-plan](../review-phase-plan/SKILL.md#the-4-blocking-gates-strict-review-scope),
and add a documentation Action for each effect that an operator can see.

State in the step's Actions when the work is Go-only and cite exact paths inside this
repository. State when a parent file or the parent conformance-case generator must change, and
mark that part as owner-gated when it needs an owner action.

### Phase 10 — Finalize

1. Bump the plan's frontmatter version.
1. Set Status to `🚧 Gap Remediation In Progress` when gaps are open.
1. Verify live and env-gated test receipts postdate the last production change on the final
   tree; a skipped live test or excluded scenario is a recorded gap, not a pass.
1. Outcome score. When the verdict is `✅ IMPLEMENTATION COMPLETE`, append one Outcome row to
   the plan's `## Planning Quality` section (create the section after `## Success Metrics` if
   it is missing). Use the severity weights `w` 🔴 5, 🔒 5, 🟡 3, 🟠 2, 🔵 1 and:
   - `N`: original steps, that is, the steps the plan had when implementation started.
   - `M`: remediation steps added for post-implementation gaps (`PG-n`). Steps from a
     pre-implementation remediation do not count.
   - `D = Σ w × f / N` over all post-implementation gaps of the phase, with `f` = 1 for
     `plan`, 0.5 for `evidence` and 0 for `impl`. An untagged gap counts as `plan`.
   - `O = 100 − min(45, 9 × D) − min(25, 20 × M / N) − min(10, 5 × extra rounds) − min(10, 2 × residuals)`.
     An extra round is a post-implementation review after the first that found gaps. A
     residual is an open item at closure: a waived or accepted criterion, a
     `PENDING VERIFICATION` row, a non-✅ ledger row or an owner item.

   ```markdown
   | Outcome | Band | D | RR | Post rounds | Residuals | Escape rate | Implementation fidelity |
   | ------- | ---- | - | -- | ----------- | --------- | ----------- | ----------------------- |
   ```

   Bands: Strong ≥ 80, Adequate 65–79, Weak 50–64, Poor < 50. `RR = M / N`. The escape rate
   is post-implementation gaps divided by all gaps of the phase. Implementation fidelity is
   the weighted `impl` gaps per original step. It is not part of `O`.
1. Closing-record check. Before reporting `✅ IMPLEMENTATION COMPLETE` and before any closing
   commit sets `COMPLETED`, verify the committed plan contains every required closing section:
   `## Post-Gap Analysis — <date> — Verdict: ✅ IMPLEMENTATION COMPLETE`,
   `### Required Outcome & Falsification Matrix`, `### Gap Summary`, `### Gap Detail` for each
   gap when gaps exist, `### Delegated Go Code Review Report (#go-review-code)`, and the
   Outcome row in `## Planning Quality`. Read the committed plan (for example
   `git show HEAD:<plan-path>`) or re-read the file after the commit. A claim in the commit
   message or chat that a section was appended is not proof; a missing section reopens the
   phase.
1. Run the parent's Markdown lint from the parent checkout. Do not add a Markdown linter to this
   repository.
1. If this repository's own Markdown changed, run `go run ./tools/agentsdoc`.
1. Do not add Deno or TypeScript work to this repository.

## Output format

1. Chat summary: gaps by severity and origin, and plan health.
1. The Outcome row, when the verdict is `✅ IMPLEMENTATION COMPLETE`.
1. Gap summary table.
1. Confirmation that the parent plan got Go-shaped remediation steps with manifests.
1. Blocking critical and security gaps that need immediate attention.
1. Commit payload. A findings-only plan edit is a documentation commit in the private planning
   tree from the parent checkout. An edit that ALSO marks criteria or tests done is a plan-step
   commit through the parent plan-step orchestrator with `plan: <doc>#<step>`. Do not commit the
   documentation child or `exaix-go` first.

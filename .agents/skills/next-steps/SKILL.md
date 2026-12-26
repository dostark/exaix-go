---
name: next-steps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Next Steps"
description: Implement a parent phase plan one Go step at a time with evidence.
short_summary: "Implement a parent phase plan one Go step at a time with evidence."
version: "1.4.4"
topics: ["go", "plan", "workflow", "tdd"]
qwen_skill: next-steps
---

```text
Key points

- Work through the parent plan's steps one by one. Never skip ahead.

- Each step is RED → GREEN → VERIFY → REFACTOR → CI → DOC.

- After each step: run the Success Criterion Verification Gate (step 14), rewrite each met
  criterion and test to `- ✅ <text> → <staged-path>` (or `- ⚠️ deferred <text> →
  <token>` plus a ledger row), stage every file, run `make check`, and commit through the
  parent plan-step orchestrator. No `- [ ]` stays in an implemented step.

- Interrupted? **Chat and session memory are not evidence.** After a compaction, a resumed
  session, or when another agent may have worked on the phase, cross-check
  `git log --oneline -N` in the parent, the planning tree and this repository, plus the
  plan's per-step `**Status:**` markers, before writing code. Trusting stale chat
  re-implements committed work or drafts against a changed design.

- Use focused, file-scoped `go test ./path/...` during RED, GREEN and fixes. Run
  `make check-step` once at the commit boundary for `internal/`-only steps, or full
  `make check` for `cmd/`, cutover, and multi-tree steps. The pre-commit hook then skips
  the rerun on the same tree.

- Keep implementations minimal ([attack-overengineering](../attack-overengineering/SKILL.md)):
  do not add speculative interfaces, dead exported symbols, custom RPC/SQL/Git
  reimplementations, or extra wrapper structs beyond what the current step consumes.
- **Tests must RUN and pass before a step is complete.** A `_test.go` file that was only
  written and compiled does not count. Go caches passing results: use `-count=1` when you
  need proof of a fresh run.

- **Skipped live tests are not passes.** An environment-gated or live test counts only when
  it executes on the final tree. When production behavior changes after a live receipt,
  rerun the affected live suite before claiming completion, and record the command and final
  commit; otherwise record the behavior as pending verification.

- **Port steps start from the §2K parity row.** Read the frozen TS behavior for the step and
  name the recorded parity case. A `keep` row with no replaying test is not done. A
  `redesign`/`omit` must already carry its decision and Requirement Cost row; do not invent a
  new divergence during implementation.

- Reading more than ~20 files: batches of 5–10. Read a batch, record findings, continue.

- **The Reachability Ledger lives IN THE PARENT PLAN**: a step adding a symbol with no
  production importer appends a ⏳ row; a later step wires it and flips it ✅ in its commit.
  The phase stays open while any row is ⏳. A green unit test proves correctness, NOT that
  production calls the code — the test is the only caller.

- **Success criteria are not tests.** A passing test proves a function. A criterion proves a
  system behavior at the right level. Verify each criterion independently.

- No next `### Step N` but Success Metrics open? This is a real stop. Drafting a new step is
  the plan skill's job. Surface the open metrics and ask how to close them. No invented
  scope, no silent "done".

- A run that surfaces a shared-code bug outside the step's scope: fix it in a SEPARATE
  ordinary (non-plan-step) TDD commit. Never fold it into the step's commit, and do not
  block the step unless the bug is in its declared scope.

Canonical prompt (short):
"Continue with implementation of the next steps one at a time in TDD red-green-refactor
manner. For each completed step, mark implemented success criteria and tests, run the
focused Go tests and `make check`, and make one commit per completed step with a message
that describes the rationale and what changed."

Workflow per step
─────────────────
Validation policy
   0a. Default to file-scoped: `go test ./internal/schemas/...` or the touched packages.
       Add `-run` to isolate one case while iterating.
   0b. No full-suite run for every edit. The [gate tiers](../../../docs/tooling.md#gate-tiers) table names what the step, close
       and CI tiers run. `make check` already runs the suite over `./...`, so do not run
       `go test ./...` or `make test` before it. That duplicate costs one full suite.
       Run each of the cross-repository gates in the [commit skill](../commit/SKILL.md) whose trigger the step meets
       before the commit.
   0c. The pre-commit hook runs `make check-cached`, so `make check-step` (for
       `internal/`-only steps) or `make check` (for `cmd/`, cutover, or multi-tree steps)
       is the commit gate, not the inner loop. During RED, GREEN and fixes use focused
       tests. Before the step's commit, stage all changes and run `make check-step` or
       `make check` once. The hook then skips the rerun on the same tree. Follow the gate
       order in the commit skill. `make hooks` installs the pre-commit and commit-msg hooks
       once per clone.
       `make check` starts with `check-index`, which
       refuses to run while unstaged tracked changes exist: a staged snapshot must not hide
       a worktree fix.
       Run the narrower targets when a step touches one area and you want a fast signal:
       `make fmt`, `make vet`, `make lint`, `make layercheck`, `make conformance`,
       `make parsers`, `make inventory`, `make inventory-close`.
       Coverage is manual-only. Do not add it to a step gate unless the user asks.
   0d. After renaming or removing an exported Go symbol, or changing its signature, grep
       every importer: `grep -rn "\bOldName\b" --include='*.go' .`. Include `_test.go`
       files and `tools/`. Then run `go build ./...` and the owning package's tests once.
       A file-scoped run misses importers outside the step's test set.
       When a step deletes or renames a test that an earlier step's `✅` line cites, add a
       dated "Later change" note under that earlier step in the same commit.
   0e. A change under `editionstub/` or a build-tagged file also needs `make build-all` and
       `make stub`. `make test` covers the root module only, so the nested module needs its
       own `cd editionstub && go test ./...`.

RED phase
   1. Restate the step: read its Architecture Notes, Success Criteria and Planned Tests.
      Confirm what will be built.
      If the step changes a reader-facing contract, apply [doc](../doc/SKILL.md) before
      writing the test. Use this rule even when an older manifest omits the skill.
   1a. **Verify the previous step first.** When Step N-1 passed Stage 2 step review in the
       current pipeline, run the parent boundary script from the parent checkout:
       `deno run -A scripts/check_step_boundary.ts --plan <plan> --step <N-1> --check-clean`.
       Otherwise re-read Step N-1 Success Criteria and confirm each is ✅ and verifiable by
       a passing test or a production grep (re-run if needed), or is a tracked gap. A
       previous-step gap contaminates everything above it. Determine "which step am I on"
       from `git log --oneline` in the parent, the planning tree and this repository, plus
       the plan's `**Status:**` markers — not chat memory.
   1b. **TS parity.** Read the plan's §2K row for this step and the frozen TS source at the
       commit named in Sources. A `keep` row names the recorded case or test that replays
       the TS output; that test is part of the step's RED/GREEN set. A `redesign` or `omit`
       already carries its Requirement Cost row and user decision. No §2K row for a ported
       behavior means the plan is not ready: stop and surface the missing plan row; do not
       choose a divergence during implementation.
   2. Cross-reference the pre-gap analysis findings for this step. Confirm the step's tests
      and notes cover them.
   3. Add the test case in `_test.go` next to the package under test. Use the same package
      (`package foo`) so unexported behavior is testable, unless the plan requires an
      external test package. Put passive fixtures under `testdata`, which Go tooling
      ignores. No planned tests? Say so, skip RED/GREEN test creation, implement the
      source, then REFACTOR and CI, and note the absence in the commit body.
   4. Add the package doc: a `doc.go` with a package comment for a package with no obvious
      home file, and a doc comment on every new exported identifier that starts with its
      name. `revive` fails a missing exported comment.
   5. Write all planned tests importing the not-yet-existing symbol so `go test` fails to
      build or fails the assertion.
   5a. Right after writing the tests, lint the package:
       `GOWORK=off go run ./tools/lint run ./path/to/package/` (add `--build-tags <tag>` for
       a tagged file). Fix the new test file's `lll`, `gocognit`/`gocyclo` above 15,
       `govet` shadow and `gosec` findings now, not after GREEN.
   6. Confirm RED: `go test ./path/to/package` fails for the intended reason. A compile
      error that proves only a missing symbol is acceptable RED for a new symbol; add one
      behavioral assertion before moving on.

GREEN phase
   7. Create the source in its reserved tree: `internal/leaf`, `internal/schemas`,
      `internal/core/l0`, `internal/core/l1` or `cmd/exaix_native`. Write the minimum
      implementation that passes. Keep the import direction from
      [docs/layout.md](../../../docs/layout.md).
   8. Run `go test ./path/to/package`. All cases pass.
   9. Fix failures. Do not skip a case to get a pass.

VERIFY phase — value correctness, wiring, consumers, conventions
  10. Verify field VALUES, not just presence. Trace injected dependencies and configuration
      so the runtime value matches what construction dictates. A struct field that is set
      but never read is dead data.
  11. Verify construction wiring. Do not accept "a later step will wire it".
      - `grep -rn "NewType\|Type{" --include='*.go' .` and exclude `_test.go`. Only
        constructed in tests? It is PRODUCTION-DEAD, invisible to TDD and coverage.
      - Consumer exists now: inject it through a struct field or constructor into that
        consumer, or register it at the entry point (`cmd/exaix/main.go:main`,
        `runtime.Bootstrap.Run`, or the `cmd/exaix_native` boundary).
      - No consumer yet: append a ⏳ row to the plan's Reachability Ledger (create the
        section if absent — template in step 24a), naming the symbol, the adding step and
        the named later step that wires it. Allocate only to a step IN THIS PLAN that
        really contains the wiring, not to "follow-ups" or "future phases". Stage the doc
        edit in this commit.
      - Wires an earlier step's row: flip it ✅, fill the call-site, and verify the
        call-site by grep. The ledger checker is a parent tool; this repository has none.
      Every ledger row must be ✅ before the phase closes (gate G2).
      Optional dependencies: for every optional field, option or parameter the step adds or
      relies on, grep the production call-site and confirm production supplies it. A test
      that injects the dependency proves nothing about production, and a caller that omits
      it leaves the feature dead. A nil check that returns early is a silent no-op; prove
      the non-nil path.
  12. Trace every new output field and every configuration input to a consumer. Zero readers
      means dead data. For each config field the step says reaches a component, grep the
      constructor that passes it and test a non-default value through the real constructor.
      A field that is registered but never read is dead too. Presence is not propagation:
      verify the value flows and is read. Flag a STORED-BUT-NEVER-READ field.
  13. Check conventions: survey 5–10 same-concern examples and flag divergence without a
      documented justification. Verify observability for state-changing or cross-component
      functions per the plan's §2B: "no record needed" must be an explicit documented
      decision. Name the `log/slog` record constant and its fields, and assert them in a
      test with `slog.NewJSONHandler`. Go has no AST event checker; this is a hand check
      plus `make layercheck` for imports and `make lint` for `gosec` and `depguard`.

SECURITY gate (input parsing, file paths, DB or fixture reads, subprocesses, HTTP
  handlers, auth, secrets, cgo)
  13a. Read the plan's security section and address all applicable items.
  13b. New input, path or subprocess? Confirm a rejection-by-validation test exists:
       traversal, absolute path, symlink, duplicate, missing file, extra file, oversized
       input.
  13c. Security-relevant file touched? Run `make lint` (which includes `gosec`) and the
       package's security tests.
  13d. Layer boundary touched? Run `make layercheck`. Confirm no `os`, `net`, `os/exec` or
       `syscall` in Layer 0, no `import "C"` outside `cmd/exaix_native`, and no
       `internal/core/l1` import from Layer 0.
  13e. A criterion that claims containment — a path rule, an allow-list, a sandbox — needs a
       test that tries to escape it with a hostile case. Reading a flag list proves nothing
       about what it stops.

SUCCESS CRITERION VERIFICATION GATE — mandatory, before the doc update
  14. Read the step's full Success Criteria. For each criterion do ONE of:
      - Point to a passing test that directly asserts the behavior (name plus file). It must
        exercise runtime behavior, not just compile.
      - Show the production lines by grep when no dedicated test exists and the behavior is
        trivially visible.
      - Flag NOT MET if neither applies — a blocking gap. Do not commit; surface it.
  14a. Re-read the criteria AFTER implementation and annotate each with evidence (test
       path:line or source path:line). Record in the plan step evidence the exact command,
       exit status and observed pass/fail/skip counts for each RED, GREEN and gate run; a bare
       "passed" or cached summary is incomplete. An unannotatable criterion means the step is
       not done.
  14b. Check the final diff for additional changes to a reader-facing contract. Apply
       [doc](../doc/SKILL.md) to each affected contract. Record the owning documentation
       and the result observed through the reader's interface before closing the step.
       For a changed limit, retry, wait or refusal, the guide states what the operator sees
       on the first call, in an outage, after a restart and after an upgrade.

REFACTOR + CI gates
  15. `gofmt` and `goimports` the touched files. `make fmt` checks both in list mode.
  16. `go vet ./...` for the touched module. `make vet` covers the root module and
      `editionstub`.
  17. `make lint` — `tools/lint` runs the pinned golangci-lint. Fix `revive` comments, `mnd`
      literals, `gocyclo` and `gocognit` above 15, `dupl`, `gosec` and `depguard`.
  18. `make layercheck` — zero diagnostics. It parses imports directly across four target
      contexts, so build tags, platform suffixes and cgo files are visible even when they
      are not active on the host.
  19. `make conformance` (`tools/conformance`) when the step touches a suite, the reader or a
      digest. `make parsers` (`tools/parsers`) when it touches YAML, TOML or a parser case.
      `make inventory` (`tools/inventory`) when it touches a ported area; `make
      inventory-close` when it claims verified evidence.
  20. `make tidy` when a module requirement changes. `make vuln` when a module is added or
      updated. Fix the first failing gate, do not bypass it.
  21. `make build-all` when the step adds a platform file, a build tag or a cgo file. It
      cross-compiles `linux/amd64`, `linux/arm64`, `darwin/arm64` and `windows/amd64` with
      `CGO_ENABLED=0`, after the host build. `make build`, which `make check` runs, builds
      `linux/amd64` only. `make stub` when `editionstub` changes and
      must print `edition stub ok`.
  22. Stage every change, then run `make check-step` (for `internal/`-only steps) or
      `make check` (for `cmd/`, cutover, or multi-tree steps) once. Both start with
      `check-index`, so an unstaged tracked change fails by design. Fix that first, not the
      gate. Keep step evidence in the plan concise (commands, counts, commit SHAs); put
      detailed mutation transcripts in the commit body or pipeline record.
  22a. Execute every test the step implements before marking anything done. A scenario or
       fixture test that was only parsed but never run does not satisfy this gate. If the
       environment cannot run it, either DEFER the criterion (`- ⚠️ deferred <text> →
       <token>` plus a ledger row) or do not commit yet. Never flip an unverified criterion
       to ✅ to pass the gate.

Planning doc update
  23. Rewrite each met criterion to `- ✅ <text> → <path>` — backticked, and a file staged
      in this commit, not a command. Multiple files are comma-separated. A deferred
      criterion becomes `- ⚠️ deferred <text> → <LedgerSymbol>` plus a ledger row. No
      `- [ ]` remains in an implemented step.
  24. Rewrite each planned-test bullet to `- ✅ <name> → <test-path>` only after the test
      runs and passes. Inspect the done-mark in the SAME change that implements it. A
      planned-test label is not always the Go test name; when they differ, include the exact
      `TestName` or table case name.
  24. Add the reachability status line after the tests:
      - **✅ WIRED** — `<src path>`, N/N tests passing, reached by `<call-site file:Symbol>`.
        Only when a production consumer invokes it.
      - **✅ CORE** — `<src path>`, N/N passing; NOT yet reached by production. The symbol
        is on the pending-consumer ledger; NAME the wiring step.
      Only these two labels exist. A runtime-claiming step is WIRED or not done. Use CORE
      only when a named later step wires it. Never WIRED while the ledger row is ⏳.
  24a. Maintain the Reachability Ledger every step:

         ## Reachability Ledger (pending production consumers)

         | Symbol | Added in | Wiring step | Production call-site | Status |
         | ------ | -------- | ----------- | -------------------- | ------ |
         | `Reader` | Step 2 | Step 5 | `cmd/exaix/main.go:main` | ⏳ |

      Append ⏳ on production-dead symbols; flip ✅ and fill the call-site when wired. Stage
      the doc edit in the same commit. The ledger is the residual to-do list, and the phase
      closes only when every row is ✅ or the table is empty.

Commit (plan-step — spans the parent, the planning tree and this repository)
  25. Stage BOTH the planning tree and this repository. The plan doc's ✅ and deferred lines
      must be added lines of the diff, and every `→ path` must name a file staged in this
      commit. When a criterion's module IS the plan doc, use the docs gitlink arrow
      (`→ exaix-dev-docs`) in backticks, never the internal plan path: it is not a parent
      staged file and the gate rejects it. A Go-source criterion, or a gate that reran
      unchanged tests, cites `exaix-go`: see
      [remediate-code-gaps](../remediate-code-gaps/SKILL.md).
  26. Run the parent orchestrator from the parent checkout:
      `deno run -A scripts/commit_plan_step.ts <message-file> --commit`.
      The orchestrator validates plan provenance and commits the children, then records
      their gitlinks in the parent. Never commit `exaix-dev-docs` or `exaix-go` first.
      The commit message follows [commit](../commit/SKILL.md): subject, `what:`,
      `rationale:`, `tests:`, `who:`, `impact:`, and the optional
      `plan: exaix-dev-docs/planning/<phase>.md#<N>`.
      `tools/commitmsg` validates the same shape in the commit-msg hook; run
      `go run ./tools/commitmsg -files <count> <message-file>` here if you want the check
      before staging. More than three changed files needs at least two `what:` bullets.
  26a. Orchestrator blocks because the planning tree was committed separately? Roll it back
       with `git -C <planning-checkout> reset --soft HEAD~1`, then rerun step 26. Blocks on
       a missing or un-backticked `→ path`, or a lingering `- [ ]`? Fix the doc line,
       re-stage and retry.
  26b. The planning-tree commit succeeded but the parent gate rejects the plan-doc lines?
       Amend that commit (`git -C <planning-checkout> add <doc> && git -C
       <planning-checkout> commit --amend --no-edit`), re-stage the pointer and commit the
       parent directly.
  26c. Check `git branch --show-current` before and after the commit. Concurrent sessions
       share one worktree, so a branch switch lands the commit on the wrong branch.
       A working branch is cut from `go-port`, never `main`.

PHASE-COMPLETION GATE (ONCE, after the last step, before declaring the phase complete)
  MANDATORY — a "finalize" or "wrap up" instruction triggers it; it does not waive it.
  Green tests and "no open 🔴" are NOT evidence it passed.
  G1. Integration-surface audit: every symbol the phase added — grep production Go for a
      real importer or caller. A runtime-claiming symbol still production-dead is BLOCKING.
      G1 also requires that the production caller passes each optional dependency the symbol
      needs, and that every `keep` row in the plan's §2K inventory has a passing replaying
      test.
  G2. Reachability Ledger: every row ✅ or the table empty. Any ⏳ is BLOCKING — drain it;
      that is the terminal cutover step's job. A step marked ✅ WIRED whose ledger row is
      still ⏳ contradicts itself — trust the ⏳, wire it or relabel to ✅ CORE. Confirm each
      ✅ row's call-site by a G1 grep.
  G3. Every opt-in field introduced has a test that sets the REAL config struct and asserts
      the observable behavior, not a unit test of the gated component. "Flag does nothing"
      is BLOCKING.
  G4. G1–G3 fail? Do not close. Implement the wiring as more steps, or surface the
      production-dead set with the explicit claim that the feature would ship non-functional.
  G5. Every test implemented was EXECUTED and passed. Run the close tier of the [gate tiers](../../../docs/tooling.md#gate-tiers)
      table once (and `cd editionstub && go test -count=1 ./...` when that module
      changed). Go caches a passing result, so a cached line is not fresh evidence; the
      close tier sets `-count=1`. Do not run a separate `go test ./...` beside it. Record the
      slowest package time. Above half of the `go test` time limit, raise the limit. Env-gated
      and live tests count only when they execute on the final tree: a skipped test is not
      a pass, and a live receipt older than the last production change must be rerun or
      recorded as pending verification.
  G6. Observability and boundaries: read every record the phase added and confirm a test
      asserts its name and fields. Run `make layercheck` and `make lint`. A confirmed
      missing record on a state-changing or cross-component function is BLOCKING: add the
      record or document why none applies. Findings on untouched files are pre-existing debt
      and out of scope.
  G7. Phase-doc status hygiene: bump BOTH the plan frontmatter `status:` and the prose
      `**Status**:` header in the SAME closing commit. Two separate fields; one without the
      other leaves the phase invisible or stuck open. Reconcile the parent phase registry:
      remove or close every mention per its "completed phases are not listed" rule.
      In the same closing commit, append the Outcome row to the plan's `## Planning Quality`
      section with the formula in [review-phase-code](../review-phase-code/SKILL.md) Phase 10,
      unless a review-phase-code run with verdict `✅ IMPLEMENTATION COMPLETE` already wrote it.
      Count every post-implementation gap of the phase, including the gaps that remediation
      steps closed. Record live receipt commands with the final production commit; a receipt
      from an earlier tree does not close the phase.
      Also in the closing commit, add a `## Delivered Summary` section immediately after the
      planning-time `## Executive Summary`. Write a concise plain-English summary for a reader
      who did not follow the steps: the user-visible capabilities the phase delivered,
      authority and security boundaries, verification actually performed, and intentional
      non-goals or recorded divergences. Keep it in short bullets and omit file-by-file or
      step-by-step detail. Do not replace the planning-time Executive Summary.
  G8. Delegated review report: run [go-review-code](../go-review-code/SKILL.md) in the same
      post-implementation review pass as [review-phase-code](../review-phase-code/SKILL.md)
      (before starting gap remediation) so plan gaps and Go quality findings close in one cycle.
      The status cannot move to COMPLETED until both reports are recorded and remediated.

Do / Don't
- ✅ Write the test BEFORE the source (RED first).
- ✅ Read the plan's §2K row and the frozen TS source for a port step before writing RED.
- ✅ Replay the recorded TS output for every `keep` row; stop if a ported behavior has no
  parity row or decision.
- ❌ Invent a `redesign`/`omit` during implementation, or mark a `keep` criterion done with
  only a unit test of the gated component.
- ✅ Run `go test -count=1` at the criterion gate; a cached pass is not fresh evidence.
- ✅ Tag every new exported identifier with a doc comment that starts with its name.
- ✅ Run `make fmt` before staging.
- ✅ Stage every change before `make check`; `check-index` fails on an unstaged tracked
  change.
- ✅ Rewrite met criteria and tests to `- ✅ … → <path>` (or deferred plus a ledger row)
  with the WIRED or CORE label before commit; stage the doc edit with the plan-step commit.
- ✅ Keep names idiomatic Go: short, lower-case, no stutter. A constant instead of a literal.
- ✅ Keep test execution proportional to scope.
- ✅ Verify field values, production wiring, output consumers, conventions and observability
  (steps 10–13).
- ✅ Treat "no production importer" as blocking ledger debt, never done.
- ✅ Re-read criteria after implementation (step 14a).
- ✅ Keep the ledger current in the plan every step.
- ✅ Re-ground on `git log --oneline` after a session gap; never trust chat alone.
- ✅ Execute relevant env-gated/live tests and real-boundary scenarios on the final tree
  before closing; record the command and commit.
- ❌ Treat a skipped env-gated test or an unavailable/excluded scenario as a pass.
- ✅ Bump BOTH the frontmatter status and the prose header in the closing commit (G7).
- ✅ Add the plain-English `## Delivered Summary` after `## Executive Summary` in the
  closing commit (G7).
- ❌ Implement source before the failing test.
- ❌ Batch multiple steps into one commit.
- ❌ Commit without checking `git branch --show-current`, or commit on `main`.
- ❌ Commit the planning tree or this repository before the parent orchestrator.
- ❌ Proceed past a failing gate. A gate failure you cannot resolve inside the step's file
  scope: document it, pause, and surface the command and file.
- ❌ Use `map[string]any` where a typed struct is possible.
- ❌ Treat a green package-unit test as proof a runtime criterion is met.
- ❌ Defer wiring to "follow-ups" — re-sequence into this phase, or surface it.
- ❌ Invent status labels beyond ✅ WIRED and ✅ CORE.
- ❌ Mark a planned test ✅ if it was only written or compiled, not run.
- ❌ Close a criterion whose only test is a never-run fixture or binary test — leave
  `[ ]` and note the environment.
- ❌ Assume a green suite means criteria are met — run step 14.
- ❌ Start the current step without verifying the previous step's criteria.
- ❌ Edit the plan doc by computed line index, or run a formatter in fix mode on it and skip
  the manifest re-verify. One off-by-one splice drops `step: N` from every fence below it.
  See [plan](../plan/SKILL.md) for the safe edit rule.
- ❌ Add any Deno or TypeScript source to this repository. The parent owns the exaport
  prototype and the conformance-case generator; the Go side consumes frozen JSON.
- ❌ Use `--no-verify` or any bypass flag.

Related skills
- [plan](../plan/SKILL.md) — create or extend the plan (precedes)
- [review-phase-plan](../review-phase-plan/SKILL.md) — validate the plan (precedes)
- [remediate-plan-gaps](../remediate-plan-gaps/SKILL.md) — close pre-gap findings
- [review-phase-code](../review-phase-code/SKILL.md) — deep review after all steps
- [go-review-code](../go-review-code/SKILL.md) — Go correctness, security and test review
- [commit](../commit/SKILL.md) — structured message per step
- [go-tdd-workflow](../go-tdd-workflow/SKILL.md) — full TDD reference per component
- [go-test-development](../go-test-development/SKILL.md) — placement, table cases, fixtures
- [refactor](../refactor/SKILL.md) — duplication and complexity cleanup
- [fix-bug](../fix-bug/SKILL.md) — for bugs found during implementation
- [audit-security](../audit-security/SKILL.md) — when 3 or more security findings appear
- [self-improvement](../self-improvement/SKILL.md) — when the step exposes a guidance gap

Workflow chain (typical):
  plan → review-phase-plan → **next-steps** → review-phase-code → commit
```

## Related

- [AGENTS.md](../../../AGENTS.md) — branches, owner actions, gates and layout
- [docs/layout.md](../../../docs/layout.md) — reserved trees and layer rules
- [docs/tooling.md](../../../docs/tooling.md) — the single gate list
- [docs/style.md](../../../docs/style.md) — doc comments, errors, complexity

## Output format

1. Step selected and why.
1. RED evidence (failing `go test` command, exit status and observed failure counts).
1. GREEN evidence (passing `go test` command, exit status and observed pass/fail/skip counts).
1. VERIFY evidence: call-site grep, consumer trace, record assertion, and the §2K parity
   case for a port step.
1. REFACTOR and CI gate results, including `make check`.
1. Planning doc updates (done-marks, ledger) and the commit payload.

## Examples

- `#next-steps` — execute the next unstarted step in the current phase
- `#next-steps Step 2: add the Reader interface in internal/schemas and inject it`
- `#next-steps Continue the Stage 1 phase — pick up from the last completed step`
- `#next-steps Resume after a compaction: re-check both git logs first`

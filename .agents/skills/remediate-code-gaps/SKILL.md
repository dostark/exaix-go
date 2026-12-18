---
name: remediate-code-gaps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Remediate Go Code Gaps"
description: Close code-level gaps found by the Go phase review.
short_summary: "Close code-level gaps found by the Go phase review."
version: "1.2.1"
topics: ["go", "workflow"]
qwen_skill: remediate-code-gaps
---

```text
Key points

- Consume the parent plan's Post-Gap Analysis. Close every code gap by editing Go source.
- Close only the gaps that the analysis explicitly opened. No extra refactoring and no polish.
- Per gap: read the affected source, then edit it to satisfy the gap's Resolution (the
  remediation step that review-phase-code added to the plan).
- TDD: new behavior starts with a failing `_test.go` case, then the minimum implementation.
- Do NOT rewrite the remediation step's Actions or prose. review-phase-code owns those.
  Except for a plan-text reconciliation that a remediation step's Actions explicitly require
  (for example updated matrix citations or evidence wording), the ONLY plan-document edit is
  marking its Success Criteria and Planned Tests done:
  `- ✅ <text> → <staged path>` (or `- ⚠️ deferred <text> → <LedgerSymbol>` plus a Reachability
  Ledger row). This is plan-step completion, so the plan-step commit gate applies.
- When a remediation adds or strengthens a test cited by the Falsification Matrix or a
  State × Trigger matrix, update the affected rows in the same plan-step commit so each row
  cites the test that fails on its adversarial case.
- Go verification: the focused `go test`, `make check`, `make layercheck` (layer imports and the
  cgo/addon boundary), `make conformance` (suite ID, reference revision, digest and case set),
  `make inventory`, `make inventory-close`, `make parsers` (reference versions and rejection
  categories) and `make vuln`.
- `make check` refuses unstaged tracked changes. Stage the Go change before running it.
- Done: re-run the affected tests and gates, then commit the plan document, this repository and
  the parent through `scripts/commit_plan_step.ts <msg> --commit` from the parent checkout, with
  `plan: <doc>#<step>`. No `- [ ]` may remain in a claimed remediation step.
- Exhaustive coverage claimed? Reconcile every conformance case digest, inventory entry and
  parser category against attributable test evidence. Representative coverage is not
  completion.
- Logging is standard-library `log/slog` from the pinned Go distribution. This repository has no
  DomainEventType or event registry, so an event-coverage gap is 🔵 Conceptual unless the step
  adds a real event or journal surface. If it does, test the real writer.
- Loop end: a remediation that fixes a 🔴 or 🔒 gap needs a new #review-phase-code pass. The
  loop closes when a review finds no 🔴 and no 🔒 gap. Remediate the other gaps of that review;
  they need no further review.
- Before the phase is done: run #self-improvement and disposition every process finding PATCHED,
  DEFERRED or REJECTED.
- This repository is pure Go. The parent owns the exaport prototype, the conformance-case
  generator and the scenario framework. This repository consumes frozen JSON.

Canonical prompt (short):
"Remediate the code gaps in the parent Go phase plan's Post-Gap Analysis remediation steps. Edit
Go source to close each gap, re-run tests and gates, commit through the parent orchestrator."

Examples
- "#remediate-code-gaps exaix-dev-docs/planning/phase-249-go-port-stage-2b-core-layer-1.md"

Do / Don't
- ✅ Read each gap's remediation step (Actions, Architecture Notes, Planned Tests, Success
  Criteria) before editing.
- ✅ Scope edits to exactly the gap resolution.
- ✅ Escalate scope instead of growing it: when closing a gap needs a new runtime package or
  defense layer, or one capability keeps growing across steps, stop and ask the user whether to
  narrow the requirement. Present both options with their cost. Never add the code silently and
  never drop the requirement silently.
- ✅ Write the failing `_test.go` case first when adding behavior. Confirm RED, then GREEN.
- ✅ Stage the Go change, then run `make check`. `make check` refuses unstaged tracked changes.
  The pre-commit hook skips the rerun when `make check` passed on the same staged tree.
- ✅ Run the gates that the step names: `make layercheck`, `make conformance`, `make inventory`,
  `make inventory-close`, `make parsers`, `make vuln`.
- ✅ Keep `import "C"` under `cmd/exaix_native`. Keep Layer 0 free of `os`, `net`, `os/exec` and
  `syscall`.
- ✅ Mark the remediation step's criteria and tests done in the plan document, then commit
  through the parent plan-step orchestrator with a `plan:` field.
- ✅ Verify that each remediation step header is an integer `### Step N` that matches its
  step-manifest `step:` field. Renumber a dotted header first: the parent gate resolves steps by
  integer and otherwise silently targets an earlier section.
- ✅ Check whether the gap's test already exists in `HEAD` before adding a duplicate. If it does,
  strengthen it to cover the gap's exact adversarial case.
- ✅ Cite `exaix-go` (the parent gitlink) after `→` for a Go-source criterion. A parent
  plan-step commit records the gitlink, not the file inside the submodule.
- ✅ Verify each new exported symbol has a production caller or a live Reachability Ledger row.
- ✅ Verify conformance evidence by suite ID, reference revision and lockfile, generation digest,
  case digest and case set. Verify parser evidence by reference version and error category.
- ✅ When a fix moves parent code, update the parent workspace, root lock, lint and
  duplication exemptions and the owning tests in the same change.
- ❌ Add refactoring or polish beyond the named gaps.
- ❌ Commit without checking `git branch --show-current` before and after the orchestrator.
  Concurrent sessions share one worktree, so a branch switch misplaces the commit.
- ❌ String-replace a test block after `gofmt` reflowed it. Re-read the exact range first.
- ❌ Rewrite the remediation step's Actions or prose. Flip only its criteria and tests.
- ❌ Skip tests for any remediation.
- ❌ Run a bare `git commit` in this repository for a remediation that flips plan criteria. The
  parent gate blocks it, or the plan and the code fall out of sync.
- ❌ Bypass a gate with a flag, a skip or a weakened assertion.
- ❌ Add Deno or TypeScript source or tooling to this repository.

Related: #review-phase-code (produces the steps); #go-review-code; #go-tdd-workflow;
#go-test-development; #conformance-corpus; #self-improvement; #fix-bug; #commit.

Workflow chain: #plan → #review-phase-plan → #remediate-plan-gaps → #next-steps →
#review-phase-code → **#remediate-code-gaps** → #commit → #self-improvement
```

## See also

- [review-phase-code](../review-phase-code/SKILL.md) — produces the remediation steps
- [go-development](../go-development/SKILL.md) — package placement, layers, conventions
- [go-tdd-workflow](../go-tdd-workflow/SKILL.md) — RED, GREEN, REFACTOR for Go
- [go-test-development](../go-test-development/SKILL.md) — test placement and style
- [go-review-code](../go-review-code/SKILL.md) — code-quality checklist
- [conformance-corpus](../conformance-corpus/SKILL.md) — frozen suite replay
- [commit](../commit/SKILL.md) — message schema and the plan-step orchestrator
- [AGENTS.md](../../../AGENTS.md) — branches, owner actions, gates
- [docs/tooling.md](../../../docs/tooling.md) — every gate command
- [docs/layout.md](../../../docs/layout.md) — reserved trees and cgo boundary
- [docs/dependencies.md](../../../docs/dependencies.md) — parser versions, logging decision

---

## Instructions for Agent

Close every code gap in the parent plan's Post-Gap Analysis remediation steps by editing Go
source.

### Phase 1 — Ingest

1. Read the Post-Gap Analysis section. Each remediation step has Actions, Architecture Notes,
   Planned Tests and Success Criteria.
1. Read every Go file referenced in the Actions.
1. Read the code at each affected symbol. Read its production callers, not only the symbol.
1. Read the parent plan's Reachability Ledger.
1. Confirm the remediation step number and its step-manifest. The step continues after the last
   existing step and uses the same `target_branch`.
1. Read [AGENTS.md](../../../AGENTS.md), [layout](../../../docs/layout.md) and
   [tooling](../../../docs/tooling.md) before editing.

### Phase 2 — Remediate (TDD)

Per remediation step, in order:

1. **RED**: for new behavior, write the failing `_test.go` case at the package the Planned Tests
   names. Run `go test ./<package> -run <Test>` and confirm the intended failure.
1. **GREEN**: edit the source to satisfy the step's Actions, strictly in scope. Use the
   neighbouring package conventions for errors, options and naming.
1. **REFACTOR**: stage the Go change, then run `make check`. Fix the first failing gate, not the
   test.
1. If the package belongs to a layer, confirm that its imports stay inside the layer table and
   that no `import "C"` appears outside `cmd/exaix_native`.

### Phase 3 — Validate and mark done

1. Re-run every test in the step's Planned Tests.
1. Run `make check`. It covers index, format, documentation, layer, conformance, inventory,
   inventory closure, parser replay, vet, tidy, lint, vulnerability scan, race tests, target
   builds and the edition stub. Do not replace it with `go build` or a hand-picked subset.
1. Run the named gates explicitly and record each result:
   - `make layercheck` — layer imports and the cgo/addon boundary across the four target
     contexts.
   - `make conformance` — suite ID, reference revision, generation digest, case digest and case
     set.
   - `make inventory` and `make inventory-close` — classification evidence and verified
     closure.
   - `make parsers` — reference versions and stable error categories.
   - `make vuln` — the pinned scanner and database.
1. Re-read the source to confirm that the Finding is resolved, not merely that the test passes.
1. Confirm that each new exported symbol has a production caller or a live Reachability Ledger
   row.
1. In the plan document, rewrite each satisfied criterion and test to `- ✅ <text> → <staged
   path>`. A deferred one becomes `- ⚠️ deferred <text> → <LedgerSymbol>` plus a ledger row. No
   `- [ ]` remains in a claimed step.
   - A Go-source criterion cites `exaix-go` after the arrow, because the parent commit records
     the gitlink. When the step also changes a parent file or the parent conformance generator,
     list that parent path as well.
   - A criterion whose module is the plan document itself uses the `exaix-dev-docs` gitlink.
1. **Canary trap**: a criterion satisfied by a canary (break the source, confirm RED, restore it
   byte-identical) cites the TEST file or the `exaix-go` gitlink, never the canaried source. A
   byte-identical restore has zero net diff and cannot be staged. Verify with
   `git status --short <source-file>` before writing the citation.
1. **Truncation trap**: a long single-line criterion can be shown with a trailing `...`. Never
   copy truncated text into an edit; it deletes the rest of the line. Re-read a narrow range and
   confirm that no `...` remains, or replace the exact substring and verify with `git diff`.
1. **Arrow sweep trap**: every backticked span after `→` on a `- ✅` or `- ⚠️ deferred` line must
   be a staged parent path. A backticked test name, symbol or submodule file after the arrow
   blocks the commit. Put an incidental mention before the arrow. Put only the real staged paths
   after it, comma-separated. For Go code, that path is `exaix-go`; do not cite
   `exaix-go/internal/...` after the arrow.
1. Exhaustive coverage claim? Build a reconciliation table from the source declarations:
   conformance case digests, inventory entries and parser categories. Each row cites a test that
   drives the real reader or writer. Mocks, a global lookup, presence without value, and one
   representative case standing in for a category are insufficient.
1. Logging check: new production logging uses `log/slog`. No `fmt.Printf`, `log.Printf` or
   `println` remains. No secret or whole environment map is logged. If the step adds a real event
   or journal surface, test the real writer. With no DomainEventType in this repository, an
   event-coverage gap stays 🔵 Conceptual otherwise.
1. Did this remediation fix a 🔴 or 🔒 gap? Then run #review-phase-code again before the next
   step. The loop closes only when a review finds no 🔴 and no 🔒 gap.
1. Run #self-improvement before the final completion claim. It owns the terminal status and the
   disposition of process findings. Do not mark the phase complete with an open finding.

### Phase 4 — Commit (plan-step)

The commit spans the private plan document (the ✅ and deferred marks), this repository and the
parent gitlinks. Work from the parent checkout.

1. Stage the plan document in the `exaix-dev-docs` tree. The ✅ and deferred lines must be added
   lines of this diff.
1. Stage the Go source and test files in this repository. The parent-visible change is the
   `exaix-go` gitlink. Do not commit this repository first.
1. Write the structured message with #commit: type `fix`; `what:`, `rationale:`, `tests:`,
   `who:`, `impact:`; name the covered GAPs inside `what:`; include the mandatory
   `plan: <doc>#<step>`. There is no separate `remediation:` field.
1. Run `deno run -A scripts/commit_plan_step.ts <msg-file> --commit` from the parent checkout.
   The orchestrator commits the plan tree, this repository and the parent gitlinks.
1. Preflight the message: each `impact:` entry is a separate `Component: detail` span, every
   component word appears in `what:`, and four or more changed files need at least two `what:`
   bullets.
1. Multiple steps touching the SAME Go file: group them into ONE commit, mark ALL grouped steps'
   criteria done in that same commit, and name every covered GAP and step in the body.
1. Check `git branch --show-current` before and after the orchestrator. A concurrent session can
   switch the shared worktree branch and misplace the commit.
1. The plan tree was committed separately? `git -C exaix-dev-docs reset --soft HEAD~1`, then
   re-run the orchestrator.
1. The plan-tree commit succeeded but a parent gate rejects? Do not roll it back. Confirm
   `git -C exaix-dev-docs log --oneline -1`, fix the message or the offending file, then commit
   the parent directly (`git add <parent files> exaix-dev-docs exaix-go && git commit -F <msg>`).
1. The parent rejects the arrow convention itself? Amend the plan-tree commit so every item line
   stays an added line of `HEAD~1..HEAD`, re-stage the pointer, then commit the parent directly.

## Output Format

1. Gaps closed (count by severity).
1. Files edited, with what changed.
1. Test and gate results: focused `go test`, `make check`, layer, conformance, inventory, parser
   and vulnerability results.
1. Confirmation that the plan criteria and tests are marked done and the manifests are valid.
1. Commit payload.

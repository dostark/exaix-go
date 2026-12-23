---
name: remediate-plan-gaps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Remediate Go Plan Gaps"
description: Close plan-level gaps in the parent Go phase plan.
short_summary: "Close plan-level gaps in the parent Go phase plan."
version: "1.6.0"
topics: ["go", "workflow"]
qwen_skill: remediate-plan-gaps
---

```text
Key points

- Consume the parent plan's Pre-Gap Analysis. Close every non-trivial gap by editing the step
  definitions: Actions, Architecture Notes, Planned Tests and Success Criteria.
- Close the gaps that the analysis opened. **Close the whole class**: fix every instance of a
  gap's defect in the steps and contracts you touch, and in each step that consumes a contract
  you change, not only the named example. No new scope:
  a new step, capability or decision needs a gap or an owner decision.
- Ask every owner question of the round in one batch before you edit.
- Per gap: read the step text, then edit it to satisfy the gap's Resolution. Clarify an
  imprecise Resolution from the Finding, but stay in the gap's scope.

- **Parity changes carry a §2K row.** A resolution that changes a kept TS behavior adds or
  updates the plan's §2K row and the divergence decision in the same remediation.
- Go shape: Actions name exact paths in this repository, Planned Tests name `_test.go` cases,
  and Success Criteria name the observable evidence and the gate command.
- A remediation step must be implementable in Go with `make check`. Do not add Deno or
  TypeScript work to this repository.
- Layer and boundary: a step that adds a package names its reserved tree, keeps its imports
  inside the layer table and keeps `import "C"` under `cmd/exaix_native` only.
- A conformance step names the suite, reference revision, generation digest and case set. A
  parser step names the reference versions and the rejection categories. An inventory step
  names the class and the verified evidence.
- An owner action (branch protection, hosted scan, owner decision) is marked owner-gated, not
  written as an agent step.
- New remediation steps continue after the last step, use the same `target_branch`, and carry a
  valid `step-manifest`. If closing a dependency gap makes a pending step depend on a higher
  pending step number, renumber the pending steps immediately so execution order stays
  strictly topological (`depends_on` always `< step`). A documentation step is final when
  interfaces, schemas, the CLI or a corpus format change.
- Collapse prior remediation records into a brief index when a phase goes through multiple
  cycles so the active plan remains concise for downstream subagents.
- After remediation: re-run the planned Go tests and the gates the steps name, bump the
  document version and update the Status line.
- Self-verify before finalizing (Phase 2A). Check every claim the remediation adds or changes
  against the code, the way #review-phase-plan checks a plan: the symbol and its signature,
  the call path from the entry point with the callee's refusal branches, the default of every
  config value the text relies on, and Falsification Matrix rows for each new outcome. Record
  one evidence line per closed gap. A claim you did not trace stays `⛔ UNVERIFIED`, and its
  gap stays open.
- Trace every new or widened contract back to code that exists, not one step back, and record
  it in the **New contracts** table, with one representative call read at both ends. The next
  review traces one step further than you did.
- A step added for new scope (an owner decision, not a narrow fix) is plan authoring: write it
  in full plan form under the [plan](../plan/SKILL.md) rules, run the review passes of
  #review-phase-plan on it before you finalize, and list it in the record as new so that the
  re-review reads it in full.
- Status follows the gaps, but only #review-phase-plan sets READY, because only it computes
  the score. Every gap closed: `status: RE_REVIEW_REQUIRED` and Status line "🔁 Remediated —
  re-review required". Any gap still open: `status: GAP_REMEDIATION_IN_PROGRESS` and "🚧 Gap
  Remediation In Progress". An ordering dependency on another phase is not an open gap. Name it
  in the Status line.
- Work gaps in severity order: 🔴 → 🔒 → 🟡 → 🟠 → 🔵.

Canonical prompt (short):
"Remediate the gaps in the parent Go phase plan's Pre-Gap Analysis section. Edit each step to
close its gaps, re-run the Go tests and gates, bump the version, update Status."

Examples
- "#remediate-plan-gaps exaix-dev-docs/planning/phase-249-go-port-stage-2b-core-layer-1.md"

Do / Don't
- ✅ Read each gap entry and its Resolution before editing.
- ✅ Add or update the plan's §2K row when a resolution changes a kept TS behavior.
- ✅ Keep a `keep` row's replaying test; record a `redesign`/`omit` decision and Requirement
  Cost row.
- ❌ Close a parity gap by naming a TS module without its behavior, or drop a kept behavior
  without a decision.
- ✅ Scope edits to exactly what the gap resolution requires.
- ✅ Escalate scope instead of growing it: when closing a gap needs a new runtime package or
  defense layer, or one capability keeps growing across steps, stop and ask the user whether
  to narrow the requirement. Present both options with their cost. Never add the code
  silently and never drop the requirement silently.
- ✅ Re-run the affected Go tests and gates after each edit.
- ✅ Bump the version. Set Status to "🔁 Remediated — re-review required" when every gap is
  closed, or to "🚧 Gap Remediation In Progress" while any gap is open.
- ✅ Self-verify every added or changed claim against the code before finalizing (Phase 2A).
- ❌ Set `READY_FOR_IMPLEMENTATION` or a ✅ READY verdict. Only #review-phase-plan sets them,
  after it scores the plan.
- ✅ Fix another instance of a gap's defect, or a mechanical contract fix, in the steps and
  contracts you touch and in the consumers of a contract you change, and list it in the record.
- ❌ Fix a defect elsewhere in the plan, or one that needs a new decision. Report it as a
  candidate for the next review.
- ❌ Leave "Gap Remediation In Progress" on a plan whose gaps are all closed.
- ✅ Add a documentation step last if interfaces, schemas, the CLI or a corpus format changed.
- ✅ Keep owner actions owner-gated.
- ✅ Keep the plan self-contained: an agent step needs an exact Go path and a gate command.
- ❌ Add new gaps or new scope. Close the existing gaps and the other instances of their defects.
- ❌ Change a step that has no open gap, no other instance of a gap's defect and no affected
  consumer of a contract you change.
- ❌ Edit Go source files. This skill edits the planning document only.
- ❌ Renumber completed steps.
- ❌ Write a Deno or TypeScript step for work in this repository.
- ❌ Reference the private planning tree as a Markdown link from this repository. Name it in
  prose or inline code.

Related: #review-phase-plan (produces the gaps); #next-steps; #review-phase-code; #commit;
#go-test-development; #conformance-corpus.

Workflow chain: #plan → #review-phase-plan → **#remediate-plan-gaps** → #next-steps →
#review-phase-code → #remediate-code-gaps → #commit → #self-improvement
```

## See also

- [plan](../plan/SKILL.md) — step shape, Go requirements, step-manifest
- [review-phase-plan](../review-phase-plan/SKILL.md) — produces the Pre-Gap Analysis
- [next-steps](../next-steps/SKILL.md) — implements the remediated steps
- [AGENTS.md](../../../AGENTS.md) — branches, layers, gates, owner actions
- [docs/tooling.md](../../../docs/tooling.md) — the gate commands
- [docs/layout.md](../../../docs/layout.md) — reserved trees and the cgo boundary
- [docs/factory-model.md](../../../docs/factory-model.md) — keep, redesign, omit, move
- [docs/dependencies.md](../../../docs/dependencies.md) — parser versions and corrections

---

## Instructions for Agent

Close every gap in the parent plan's Pre-Gap Analysis by editing its step definitions. Do not
edit Go source.

### Phase 1 — Ingest

1. Read the plan in full: version, status, every step, the Pre-Gap Analysis and the
   Reachability Ledger.
1. Read each gap entry: Finding, Impact and Resolution.
1. Identify which steps each gap affects.
1. Read this repository's [AGENTS.md](../../../AGENTS.md), [layout](../../../docs/layout.md) and
   [tooling](../../../docs/tooling.md) so that the edited steps stay inside the real layer and
   gate rules.
1. Read the Factory classification for a ported area in
   [docs/factory-model.md](../../../docs/factory-model.md).
1. Ask every owner question of this round in one batch before you edit: the review's
   `### Owner Decisions` list and each other Resolution that needs a choice. Do not ask again
   in the middle of the remediation unless self-verification finds a new question.

### Phase 2 — Remediate

Severity order; per gap:

1. Locate the affected step or steps.
1. Apply the Resolution to the step's Actions, Architecture Notes, Planned Tests or Success
   Criteria.
1. **Parity.** If the gap changes a kept TS behavior, add or update the §2K row: TS source,
   observable behavior, Go step, class, Requirement Cost and user decision. A `keep` names
   the replaying test; a `redesign`/`omit` names the decision.
1. Ambiguous Resolution? Clarify it from the Finding and stay in scope.
1. **Close the whole class.** A gap names an example: one missing field, one omitted
   behavior, one unbounded input. Find every instance of the same defect in the same step,
   contract, table or inventory, fix each one, and list it under the gap in the record.
1. **Follow the consumers.** When a fix changes a contract (a field, value set, parameter,
   carrier or refusal), search the whole plan for it: every step, decision, Exact values row,
   planned test, Falsification Matrix row and Reachability Ledger row that names it. Fix each
   consumer whose obligation the change affects, and list it under the gap. Stop at a consumer
   whose obligation does not change. Do NOT change a step that has no open gap, no other
   instance of the defect and no affected consumer.

Write Go-specific detail into the step:

- Actions: the exact package path, file and function or type.
- Architecture Notes: the reserved tree, the allowed imports, the cgo and addon boundary, the
  dependency injection point and the Factory class.
- Planned Tests: the `_test.go` case name, the package, and the observable assertion.
- Gates: `go test ./<package> -run <Test>` for the focused case, then `make check`. Name
  `make layercheck`, `make conformance`, `make inventory`, `make inventory-close`, `make parsers`
  or `make vuln` when the gap concerns that surface.
- Conformance evidence: suite ID, reference revision and lockfile, generation digest, case set
  and the expected rejection categories.
- Parser evidence: the reference versions and the D28-pending corrections with their recorded
  reference outcome.
- Inventory evidence: the class and the verified evidence that closes it. Planned evidence
  classifies, verified evidence closes.
- Owner action: mark it owner-gated. Do not write it as an agent step.

If the gap needs a new step, append it after the last existing step and keep the sequence
continuous. Do not renumber an existing step. Write a new step in full plan form: Goal,
Dependencies, Actions, Architecture Notes, Planned Tests, Success Criteria, step-manifest,
Falsification Matrix rows, Reachability Ledger rows and §2K rows.

### Phase 2A — Self-verify the changed text

A remediation edit is a new, unreviewed claim. The next review counts every gap that it
introduces, so check each claim before you finalize.

1. List every claim the remediation added or changed: a symbol, signature, file path, call
   site, config value or default, test file, command, script, and every new step or decision.
1. Verify each claim against the code with the checks of
   [review-phase-plan](../review-phase-plan/SKILL.md):
   - Symbol and signature (review Phase 2A): grep the symbol and read its signature and
     fields. A seam that the text passes new data through must already carry that data, or
     the text must say how the seam is widened. A widening is a new claim: trace where its
     value comes from, then where that value comes from. Stop only at existing code, or at a
     step of this plan whose own producer you traced.
   - Call path (review Phase 2B): trace from the entry point to the named call site, and read
     the callee's refusal and limit branches. Name the carrier of every value that crosses a
     component, a process or a restart.
   - Defaults: read the default of every config value the text relies on, and state what the
     change does on a default config.
   - Scripts and tools: read the inputs of every script or tool the text names, not only its
     usage line.
   - Failure modes (review Phase 2E): add Falsification Matrix rows for each new outcome.
   - TS parity (plan §2K): read the frozen TS source and confirm the row and the recorded
     case for a kept behavior; a missing row or decision stays unverified.
1. Record every new or widened symbol, field, parameter, carrier and step in a **New
   contracts** table in the remediation record: `| Contract | Producer | Consumer | Evidence |`.
   The producer is existing code (`file:Symbol`) or a traced step of this plan. A row without
   one is `⛔ UNVERIFIED`, and its gap stays open. In the Evidence cell, link one
   representative call that you read at both ends: where the producer supplies the value and
   where the consumer reads it (`file:Symbol`, or the step for a planned side).
1. A new step (a split or an owner decision): run the review passes of
   [review-phase-plan](../review-phase-plan/SKILL.md) on it (integration trace, failure modes,
   TS parity, security) before you finalize, and close what they find.
1. Record the evidence in the remediation record: one line per gap with the claim, the grep or
   file read, and the result.
1. A claim you could not verify is `⛔ UNVERIFIED`, and its gap stays open.
1. A defect that self-verification finds:
   - The same kind as a gap of this round, or a mechanical contract fix (a missing field, enum
     value or parameter whose content the plan already fixes), in a step or contract you
     touch or in a consumer of a contract you changed: fix it and list it in the record.
   - Anywhere else, or when it needs a new decision: do not fix it. List it in the output as
     a candidate for the next review.

### Phase 3 — Validate

1. Re-run each affected step's Planned Tests; confirm they pass. A `keep` parity case must
   run; a `keep` row with no replaying test is not closed.
1. Run `make check` from this repository. Stage any Go change first: `make check` refuses
   unstaged tracked changes.
1. Run the gates that the edited steps name, even when `make check` also runs them. Record the
   result for each: `make layercheck`, `make conformance`, `make inventory`,
   `make inventory-close`, `make parsers`, `make vuln`.
1. A test that now fails because the Resolution changed behavior? Update the test only when the
   old expectation is wrong. Otherwise fix the step or the source. Never bypass a gate.
1. Confirm that no new test claims a behavior that has no production caller. A pending symbol
   needs a live Reachability Ledger row.

### Phase 4 — Finalize

1. Bump the document version (for example 2.0 to 2.1).
1. Count the open gaps. A gap is open while its Resolution is unapplied, its pre-implementation
   action is `⛔ UNVERIFIED` or `⏳ DEFERRED-TO-IMPLEMENTATION`, or a decision it needs is
   unmade.
   - No open gap: set frontmatter `status: RE_REVIEW_REQUIRED` and the Status line to
     `🔁 Remediated — re-review required`. Keep the Pre-Gap verdict heading as the review wrote
     it and add "gaps closed in version <N>". Only #review-phase-plan sets
     `READY_FOR_IMPLEMENTATION` and `✅ READY TO IMPLEMENT`, after it scores the plan.
   - Any open gap: set frontmatter `status: GAP_REMEDIATION_IN_PROGRESS` and the Status line
     to `🚧 Gap Remediation In Progress`, and list the open gaps.
   - A step that waits for another phase's task is not an open gap when that task is in the
     other plan. Name the dependency in the Status line.
1. Interfaces, schemas, the CLI or a corpus format changed? Ensure that a documentation step is
   final.
1. A gap changed parity? Confirm the §2K row, Requirement Cost and decision record are
   updated and the `keep` replaying test is named in the step.
1. Validate every `step-manifest` from the parent checkout with the parent's manifest checker
   (`scripts/check_step_manifests.ts`). A missing or invalid manifest fails the parent gate at
   commit time, not at write time.
1. Run the parent's Markdown lint on the plan from the parent checkout.
1. Every new step keeps a valid internal path. Do not add a Deno or TypeScript instruction for
   work inside this repository.

### Phase 5 — Commit

Use #commit. Type: `fix`. Fields: `what:`, `rationale:`, `tests:`, `who:`, `impact:`.

- A plan-only edit that changes step definitions and adds steps is a documentation commit in
  the private `exaix-dev-docs` tree from the parent checkout, followed by the parent pointer
  commit. Do not commit the child repositories first.
- When the edit also marks step criteria or tests done, it is a plan-step commit through the
  parent plan-step orchestrator (`scripts/commit_plan_step.ts <message> --commit`) with
  `plan: <doc>#<step>`. The orchestrator commits the plan tree, this repository and the parent
  gitlinks.
- Check `git branch --show-current` before and after the commit. Concurrent sessions share one
  worktree, so a branch switch misplaces the commit.

## Direction 2 Triage and Witness Replay

1. **Consume independent triage before editing.** Start from the adjudicated Direction 2 table
   (dispositions: `accept`, `correct in place`, `defer with owner`, `reject`, `duplicate`,
   `split scope`) recorded by an independent adjudicator. Retain reopened finding history and
   never close a reopened finding by relabeling without fresh verification.
2. **Re-verify contracts with compiled witnesses.** After every contract edit on a cross-package
   or persistent boundary, re-run Direction 1 scratch replay or `make witness` (per
   [docs/tooling.md](../../../docs/tooling.md#witness-gate)) and record updated revisions, digests,
   negative controls, behavioral examples, and `New Contracts` entries. Check child workload
   balance when edits add steps or assertions.
3. **Never self-score or set READY.** When every open gap is closed and verified, set frontmatter
   `status: RE_REVIEW_REQUIRED` and hand off to a fresh independent `#review-phase-plan` session
   for scoring (`R ≥ 80`, all floors, zero blockers).

## Output Format

1. Gaps closed (count by severity).
1. Steps edited, and what changed in each.
1. Confirmation that the planned Go tests and the named gates pass.
1. Self-verification evidence, one line per gap, the New contracts table, the other instances
   fixed, and the candidates for the next review.
1. Version bump and Status update (re-review required, or the open gaps that keep it in remediation).
1. Commit payload.

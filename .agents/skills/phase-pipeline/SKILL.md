---
name: phase-pipeline
agent: general
tools:
  - read_file
  - patch_file
  - run_command
  - subagent
scope: dev
title: "Phase Pipeline (#phase-pipeline)"
description: Run a complete Go phase through a master orchestrator that launches a fresh subagent for every plan review, step implementation, step review, code review, remediation, closing, and optional process retrospective.
short_summary: "Orchestrate a full Go phase through fresh subagents for cycled plan review, per-step implementation and review, cycled code review, closing, and optional process retrospective."
version: "2.0.1"
topics: ["go", "workflow", "plan", "pipeline", "subagents"]
qwen_skill: phase-pipeline
---

# Phase Pipeline (#phase-pipeline)

Use this skill to run a complete Exaix Go phase implementation loop. The master orchestrator
coordinates the loop and launches a fresh subagent for every stage and every numbered step.
The orchestrator does not implement code, edit the plan, review code, or commit changes.

## Key points

- **Fresh subagent for every step.** Launch a new subagent session for every plan review,
  plan remediation, plan re-review, numbered implementation step, step review, step review
  repair, code review, code remediation, closing pass, and optional retrospective. Never reuse a subagent across two
  steps, stages, or cycles.
- **The master orchestrator only coordinates.** It selects the next stage, passes complete
  context, checks reports and artifacts, tracks cycles, and escalates to the owner. It does
  not author code, edit plan text, review its own subagents' work, or commit repository
  changes. Read-only `git status`, `git log`, and file reads are allowed for state checks.
- **Every implementation step verifies the previous step boundary first.** When Step N-1
  just passed Step Review with a clean worktree, run the parent
  `scripts/check_step_boundary.ts --plan <plan> --step <N-1> --check-clean` script to
  verify the boundary mechanically instead of re-running prose verification. Fall back to
  manual verification only if Step N-1 was not reviewed in this session or the script fails.
  If verification fails, the subagent must not edit Step N; the orchestrator repairs the
  previous step with a fresh subagent and relaunches a fresh Step N subagent.
- **Review every step before the next step starts.** A fresh read-only reviewer checks each
  step commit, so that a defect does not stay under later steps. This review does not replace
  Stage 3.
- **The subagent that changes files owns the commit.** Plan-step implementers and code
  remediators follow `commit` and use the parent `commit_plan_step.ts` orchestrator from the
  parent checkout. Plan review/remediation and closing subagents commit their planning-tree
  changes and parent pointer per `commit` and the submodule rules. Step reviewers and Go code
  reviewers are read-only.
- **Run write-capable subagents sequentially.** Do not run two subagents that can modify the
  same worktree at the same time. Read-only reviewers may run in parallel only after the
  tree is clean and no writer is active.
- **Cap each loop at three cycles.** A cycle is one fresh review verdict or one fresh
  attempt. Count plan review rounds, step attempts, step review rounds, and code review
  rounds separately. Stop
  and ask the owner when a loop reaches three cycles without meeting its stop condition.
- **Stop for owner decisions.** Do not decide scope, requirement cost, accepted residuals,
  merge, push, opening a pull request, or branch-protection changes. Ask the owner and resume
  only after the answer is recorded.
- **No push, pull request, merge, or `main` commit.** The pipeline ends with the closing
  commit on the phase branch and a report for the owner.
- **Keep scope free of overengineering.** Plan reviews apply
  [attack-overengineering](../attack-overengineering/SKILL.md) before coding starts. Do not
  open extra remediation cycles for speculative abstractions, single-implementation wrappers,
  brittle Markdown substring-grep tests, or dead inventory bookkeeping.
- **Optional retrospective only for major process problems.** Run `self-improvement` only
  when the trigger in Stage 5 is met or the owner requests it. Do not run it for ordinary
  phase-domain implementation findings.

## Roles and independence

| Role | Owning skill | Writes to repository? | Commits? | Fresh subagent needed for |
| --- | --- | --- | --- | --- |
| Master orchestrator | This skill | No | No | Current session only |
| Plan reviewer | [review-phase-plan](../review-phase-plan/SKILL.md) | Plan document only | Yes, planning docs | Every review and re-review |
| Plan remediator | [remediate-plan-gaps](../remediate-plan-gaps/SKILL.md) | Plan document only | Yes, planning docs | Every remediation pass |
| Step implementer | [next-steps](../next-steps/SKILL.md), [go-development](../go-development/SKILL.md), [go-tdd-workflow](../go-tdd-workflow/SKILL.md) | Plan, Go code/tests, docs, tooling | Yes, parent plan-step commit | Every numbered step and every repair attempt |
| Step reviewer | [go-review-code](../go-review-code/SKILL.md), [review-phase-code](../review-phase-code/SKILL.md) Phases 2a and 2b | No | No | Every step review round |
| Step security reviewer | [audit-security](../audit-security/SKILL.md) | No | No | Every step review round that meets the security trigger |
| Step review repair | [fix-bug](../fix-bug/SKILL.md) | Go code/tests; plan only for stale evidence | Yes, ordinary commit without `plan:` | Every repair pass |
| Go code reviewer | [go-review-code](../go-review-code/SKILL.md) | No | No | Every code review round |
| Phase code reviewer | [review-phase-code](../review-phase-code/SKILL.md) | Plan document only | Yes, planning docs | Every code review round |
| Code remediator | [remediate-code-gaps](../remediate-code-gaps/SKILL.md) | Plan and Go code/tests | Yes, parent plan-step commit | Every remediation step and every repair attempt |
| Closing subagent | This skill, `next-steps` phase-completion gate, `commit` | Plan and phase registry | Yes, closing planning commit | Every closing pass |
| Retro subagent | [self-improvement](../self-improvement/SKILL.md) | Guidance and phase retrospective | Yes, guidance commit | At most once when triggered |

## Master orchestrator protocol

### Preflight

1. Identify the phase ID, phase plan path in `exaix-dev-docs/planning/`, worktree, branch
   `feat/<phase>`, and current commits in the parent, `exaix-dev-docs`, and `exaix-go`.
2. Read [AGENTS.md](../../../AGENTS.md) and confirm the worktree has no unexplained staged or
   unstaged changes. If the worktree is dirty or the branch is not the phase branch, stop and
   ask the owner.
3. Read the plan status and step headings. Record the original numbered step count and the
   current plan version in the pipeline record.
4. Maintain a pipeline record in your own session notes. For each subagent, record its role,
   stage or step, cycle number, new session ID, inputs, verdict, commits, gate results, and
   open owner decisions. Do not create scratch files inside the repository.

### Subagent prompt contract

Every subagent prompt must contain all of these fields:

- Role and stage or step number, including the cycle number.
- Repository worktree path, parent checkout path, branch, phase ID, plan path, and current
  commit hashes.
- The exact skill files the subagent must read. Tell it to follow the owning skill.
- Whether the subagent may write files and whether it must commit.
- A scratch directory outside the repository that no other subagent uses.
- The inputs from earlier subagents needed for the task: plan version, previous step commit
  and verification evidence, review findings, owner decisions, and current cycle count.
- For every step implementation or step remediation: the instruction to verify the previous
  numbered step first and to stop without editing when that verification fails.
- Required output fields: verdict or status, evidence and file paths, tests and gate
  results, commit SHAs, open findings with severity, owner decisions, and any blocker.
- The rule never to push, merge, open a pull request, commit on `main`, or bypass a gate.

Do not pass hidden reasoning between subagents. Pass only reports, commits, plan text, and
repository evidence.

### Report discipline

1. The orchestrator checks each report against the repository before the next stage. It may
   read `git log`, `git status`, and plan lines. It must not edit files or rerun a subagent's
   review in place of the subagent.
2. Reject an incomplete report. Launch a fresh subagent for the missing work and count the
   attempt. Do not silently fill gaps yourself.
3. If a subagent reports an owner decision or blocker, pause the pipeline and ask the owner.
   Record the answer, then launch a fresh subagent for the affected stage.
4. After any write-capable subagent, confirm the worktree is clean and the reported commit
   exists before starting the next stage.

### Loop and stop rules

1. Plan review loop: **guaranteed ≤ 3 rounds** via the monotonic convergence ratchet in
   [review-phase-plan](../review-phase-plan/SKILL.md) (`v2.1.0`). Only `🔴 Critical`,
   `🔒 Security`, and open Owner Decisions block `READY_FOR_IMPLEMENTATION`; `🟡`/`🟠`/`🔵`
   are recorded as non-blocking Implementation Notes. Round 1 runs the 4-gate audit (≤ 8
   blockers); Round 2 is **closure-only** (no new `🟡`/`🟠`/`🔵` or untouched-section
   re-audits); Round 3 is the **final arbiter** (fix narrow remaining contract in-place and
   mark ready, or escalate the unresolved `🔴`/`🔒` to the owner as a binary choice and stop).
2. Step implementation loop: at most three fresh attempts per numbered step, including
   previous-step verification failures and incomplete reports. At the cap, stop and report
   the failed step and evidence.
3. Step review loop: at most three fresh review rounds per numbered step. If the third round
   still reports a blocking finding, stop and report it.
4. Code review loop: at most three fresh code review rounds. If the third round reports a
   `🔴` or `🔒` gap, stop and report it. If it reports only `🟡` or `🟠` gaps, remediate them,
   then launch one fresh phase code reviewer. It applies `go-review-code` and
   `review-phase-code` to the remediation diff and its callers and writes the final verdict.
   If it finds a blocking gap, stop and report it.
5. Closing: one fresh closing subagent attempt. If a closing precondition fails, return to the
   code review loop with a fresh reviewer and count that round against the code review cap.
6. Retrospective: at most one run per phase, only when the Stage 5 trigger is met or the owner
   asks for it.

## Stage 1 — Cycled plan review (Guaranteed ≤ 3-Round Convergence)

**Entry.** The phase has a plan document in `exaix-dev-docs/planning/`. The plan is not yet
`READY_FOR_IMPLEMENTATION` with zero open `🔴`/`🔒` blockers.

**Stop condition (Binary Verdict — Phase 9A Readiness Score retired).** The latest fresh
plan-reviewer verdict is `✅ READY TO IMPLEMENT`, with **zero open `🔴 Critical` or
`🔒 Security` gaps**, **no unresolved Owner Decisions**, and a valid `step-manifest` for
every step (`scripts/check_step_manifests.ts` passes). Non-blocking `🟡`/`🟠`/`🔵` notes go
to `### Implementation Notes` for Stage 2 and never block Stage 1.

1. **Round 1 — Full 4-Gate Audit:** Launch a fresh **plan-reviewer** subagent following
   [review-phase-plan](../review-phase-plan/SKILL.md) (`v2.1.0`, Gates 1–4 only). It verifies
   security boundaries, reachability, owner decisions, and anti-overengineering against real
   Go source, replaces any prior `## Pre-Gap Analysis`, commits planning changes per
   [commit](../commit/SKILL.md), and reports verdict, `🔴`/`🔒` blockers, owner decisions,
   and commit SHAs.
2. If the verdict is `✅ READY TO IMPLEMENT` and no owner decision is open, go to Stage 2.
3. If an owner decision is open, ask the owner once and pause. After the answer, launch a
   fresh **plan-remediator** subagent (`v2.0.0`, contract-only, zero prose pseudo-code) to
   apply the decision and close `🔴`/`🔒` blockers.
4. If `🔴`/`🔒` blockers are open, launch a fresh **plan-remediator** subagent following
   [remediate-plan-gaps](../remediate-plan-gaps/SKILL.md) (`v2.0.0`). It closes only the
   open `🔴`/`🔒` blockers using concise contract/invariant edits (no invented helper
   signatures or multi-hundred-line tables), validates `check_step_manifests.ts`, commits,
   and reports each closed blocker.
5. **Round 2 — Closure-Only Re-Review:** Launch a fresh **plan re-reviewer** subagent. It
   verifies **only** whether Round 1's `🔴`/`🔒` blockers closed and whether the diff
   introduced a new `🔴`/`🔒` regression — strictly forbidden from opening `🟡`/`🟠`/`🔵`
   gaps or re-auditing untouched sections. If 0 `🔴`/`🔒` remain, go to Stage 2.
6. **Round 3 — Final Arbiter (Hard Exit):** If any `🔴`/`🔒` survives Round 2, run one final
   remediation + fresh Round-3 arbiter. The Round-3 reviewer either applies any remaining
   narrow contract fix in-place and marks `READY_FOR_IMPLEMENTATION`, or escalates the exact
   unresolved `🔴`/`🔒` to the owner as a concrete binary choice and **stops**. Never exceed
   three rounds.

## Stage 2 — Step-by-step implementation

**Entry.** The plan is ready and the latest plan-reviewer report has no open owner decision.
Determine the ordered numbered steps from the plan. Do not skip, merge, or reorder steps.

**Per-step protocol.** For Step `N` from 1 through the last planned step:

1. Launch a fresh **step implementer** subagent for Step `N`. Tell it to read
   [next-steps](../next-steps/SKILL.md), [go-development](../go-development/SKILL.md),
   [go-tdd-workflow](../go-tdd-workflow/SKILL.md), and any step skill or portal skill named
   by the plan or step-manifest.
2. Require the subagent to verify Step `N-1` before it edits Step `N`:
   - When Step `N-1` passed Stage 2 Step Review cleanly, run the parent boundary script:
     `deno run -A scripts/check_step_boundary.ts --plan <plan> --step <N-1> --check-clean`
     (from the parent checkout) and confirm it exits 0.
   - If Step `N-1` was not reviewed in this pipeline session or the script reports a failure,
     perform full manual verification of Step `N-1` Success Criteria, planned tests, and
     Reachability Ledger rows before proceeding.
   - Report `previous_step: PASSED` with the command and output, or `previous_step: FAILED`
     with the failing criterion, test, or commit.
   - For Step 1, verify the plan is ready, the base commit is the expected clean base, and
     the worktree is clean instead of verifying Step 0.
3. If the subagent reports `previous_step: FAILED`, it must stop without editing Step `N`.
   The orchestrator launches a fresh **step repair** subagent to fix Step `N-1` with a
   failing test first and a compliant commit, then launches a new fresh Step `N` subagent to
   verify Step `N-1` again. Count the attempt. At three attempts, stop and ask the owner.
4. When previous-step verification passes, the same Step `N` subagent implements Step `N`
   through RED → GREEN → VERIFY → REFACTOR → CI → DOC. It must:
   - Mark every met Success Criterion and Planned Test `✅` with the required parent
     repository path, keep every Reachability Ledger row current, and leave no `- [ ]` in
     Step `N`. Keep step evidence concise (commands, counts, commit SHAs); put detailed
     mutation transcripts in commit messages or the pipeline record.
   - Run focused tests, the owning gates, and `make check-step` (for `internal/`-only steps)
     or `make check` (for `cmd/`, cutover, or multi-tree steps) once at the step boundary.
   - Stage every file and commit the plan step through the parent
     `commit_plan_step.ts` orchestrator with the required `plan:` field from
     [commit](../commit/SKILL.md) and the parent checkout. Check the branch before and after
     the commit.
   - Return `previous_step: PASSED`, step status, tests and gate results, planned-test and
     ledger evidence, commit SHAs in every repository, and any blocker.
5. The orchestrator checks that Step `N` has no `- [ ]`, the reported commits exist, and the
   worktree is clean. Otherwise it launches a fresh Step `N` repair subagent and counts an
   attempt. At three attempts, stop and report.
6. Run the step review below. Start Step `N+1` only after Step `N` has no open blocking
   finding. Give the Step `N+1` implementer the final review verdict and the repair commits.
7. After the last planned step, do not skip the code review stage. The next fresh reviewers
   verify the final step and the complete tree.

### Step review

Run this for every numbered step, the last step included.

1. Launch a fresh **step reviewer** subagent. Give it the base and head commits of Step `N`,
   which include any repair commits. Tell it to read and follow
   [go-review-code](../go-review-code/SKILL.md) on that diff. Also tell it to apply only
   Phase 2a (semantic values) and Phase 2b (integration surface) of
   [review-phase-code](../review-phase-code/SKILL.md) to the Step `N` plan text.
   - A Reachability Ledger row that is `⏳` and names a later step is not a finding.
   - Missing work that a later step owns is not a finding.
   - Use the implementer's `make check-step` or `make check` result as gate evidence. Run
     only the focused tests and checks that a finding needs.
2. Launch a fresh **step security reviewer** subagent when Step `N` touches external input, a
   path, a subprocess, the network, a download, cgo or a secret, or when the step reviewer
   reports three or more `🔒` findings. Tell it to read and follow
   [audit-security](../audit-security/SKILL.md) on the Step `N` diff. It reports findings
   only: it must not edit source or plan files. It can run in parallel with the step reviewer.
3. Both reviewers are read-only. Each returns a verdict and findings with severity, file,
   symbol, line and evidence.
4. `🔴`, `🔒`, `🟡` and `🟠` findings block Step `N+1`. Record `🔵` findings in the pipeline
   record and give them to the Stage 3 Go code reviewer.
5. If the correct fix needs a change to the plan's scope, design or criteria, pause and ask
   the owner.
6. For blocking findings, launch one fresh **step review repair** subagent. Tell it to read
   and follow [fix-bug](../fix-bug/SKILL.md). It must verify each finding against the code
   before it edits, change only what the findings need, and run `make check-step` (for
   `internal/`-only repairs) or `make check` (when files outside `internal/` change).
   - For a behavior defect, write the failing test first. For a missing test, show that the
     new test fails when the behavior is broken.
   - Commit in `exaix-go`, then commit the gitlink in the parent, per
     [commit](../commit/SKILL.md). These are ordinary commits without `plan:`. The plan-step
     gate requires every done line of Step `N` to be new in the commit diff, so it rejects a
     second plan-step commit.
   - If the repair makes a Step `N` live receipt stale, rerun it, update the
     record in the plan and commit the planning tree. If the repair renames or removes a cited
     test, add the "Later change" note that [next-steps](../next-steps/SKILL.md) requires.
   - Report each finding as fixed or rejected with evidence, the gate results and the commits.
7. Launch new reviewers for the next round. A rejected finding stays open until a new reviewer
   accepts the evidence or the owner accepts it.

## Stage 3 — Cycled code review

**Entry.** Every numbered implementation step is committed and has passed its step review, and
the worktree is clean.

**Stop condition.** The latest fresh **Go code reviewer** verdict is `✅ Approved` with no
open blocking findings (`🔴`, `🔒`, `🟡`, `🟠`), and the latest fresh **phase code reviewer**
verdict is `✅ IMPLEMENTATION COMPLETE` with zero open `🔴`, `🔒`, `🟡`, or `🟠` gaps, all
Reachability Ledger rows `✅`, all Success Metrics `- [x]`, and an Outcome row in
`## Planning Quality`. A ledger row or a metric can stay open only when a plan decision
records that the owner accepted that item by name. It counts as a residual. Open `🔵`
plan-text drift items (renamed private helpers, step-number attribution, or prose wording
with no runtime or test defect) do not block Stage 3 and are reconciled in one doc-sync pass
during Stage 4 closing instead of creating numbered Stage 3 remediation steps.

**Scope focus (de-duplication with Stage 2).** Because Stage 2 already reviewed each step's
local implementation and security diff, Stage 3 focuses on cross-step integration,
Reachability Ledger closure, end-to-end cutover behavior, security boundaries spanning
multiple steps, and carried `🔵` triage rather than re-auditing step-reviewed local style.

1. Launch a fresh **Go code reviewer** subagent. Tell it to read and follow
   [go-review-code](../go-review-code/SKILL.md) on the full phase diff from the base commit,
   including the [attack-overengineering](../attack-overengineering/SKILL.md) Mode 2 pass over
   `git diff <base>..HEAD` (checking for mid-phase WIP scaffolding, single-implementation
   interfaces, unused config-bag fields, and what can be deleted or inlined without touching
   the Never-Cut List). Give it the `🔵` findings from the step reviews.
   It is read-only: it must not edit source or plan files. It returns its verdict, findings
   with severity/file/symbol/line/evidence, and gate evidence.
2. Launch a fresh **phase code reviewer** subagent. Tell it to read and follow
   [review-phase-code](../review-phase-code/SKILL.md). It must complete its own Phase 1b and
   Phases 2–6 pass and record its findings **before** reading the separate delegated Go review
   report; it then verifies each delegated finding against the code itself, marks each gap
   `own` or `delegated`, and records every open finding as a gap. Give it the delegated Go
   review report after its independent findings are written. It must:
   - Derive required outcomes independently and verify the plan's claims against real Go
     code, tests, docs, and fresh gate output.
   - Write the Post-Gap Analysis, gap table with severity and origin, and any numbered
     remediation steps into the plan as the skill requires; set plan status/version as
     required; commit planning changes per [commit](../commit/SKILL.md).
   - Return the verdict, gap summary with origins and missed-by values, Outcome row when
     complete, evidence, and owner decisions.
   - Never return `IMPLEMENTATION COMPLETE` while the Go review report has an open finding
     or while any gap is open.
3. If both reports meet the stop condition, go to Stage 4.
4. If an owner decision is open, pause and ask the owner. After the answer, apply it through
   a fresh remediation subagent and start a fresh review round.
5. If gaps or open Go review findings exist, launch fresh **code remediator** subagents for
   the plan's numbered remediation steps in order. Give each remediation step its own fresh
   subagent. Tell it to read and follow
   [remediate-code-gaps](../remediate-code-gaps/SKILL.md), verify the previous numbered step
   evidence first, edit only the named gap scope, run focused tests and `make check`, mark
   the remediation step criteria/tests done, and commit through the parent
   `commit_plan_step.ts` orchestrator per [commit](../commit/SKILL.md).
6. After all remediation steps commit, start a new code review round with a fresh Go code
   reviewer and a fresh phase code reviewer. Count the round. After three rounds
   without the stop condition, follow rule 4 of the loop and stop rules.
7. When a round leaves only `🔵` items, one commit can close those in tests or Go docs. It
   changes no production code, and the phase code reviewer checks it before the verdict. A
   `🔵` item that needs a production change stays an accepted note in the Gap Summary.

## Stage 4 — Phase closing

**Entry.** The latest Stage 3 reports meet the stop condition and the phase branch is clean.

1. Launch one fresh **closing** subagent. Tell it to read this skill, the
   `next-steps` phase-completion gate, and [commit](../commit/SKILL.md).
2. The closing subagent verifies the closing preconditions from the plan text:
   - Every numbered step has no `- [ ]`; every criterion/test is done or has an explicit
     ledger row.
   - Every Reachability Ledger row is `✅` and every Success Metric is `- [x]`, except an item
     that the owner accepted by name in a plan decision. The Delivered Summary names each
     exception and its owner. The Outcome row is present and computed from the final gaps.
   - The plan contains the closing `## Post-Gap Analysis` with the
     `### Required Outcome & Falsification Matrix`, the delegated `#go-review-code` report,
     and the Outcome row. A section claimed in a report but absent from the committed plan
     blocks closing.
   - The latest phase review verdict is `✅ IMPLEMENTATION COMPLETE` and the latest Go review
     verdict is `✅ Approved`.
   - No owner decision is open, and each residual has an owner decision. If a precondition is
     missing, stop without closing and report it so the orchestrator returns to Stage 3.
3. Apply the closing document state:
   - Reconcile any carried `🔵` plan-text drift items (renamed private helpers, step-number
     attribution, wording mismatches) in the plan document in this pass.
   - Add `## Delivered Summary` immediately after the planning-time Executive Summary if it
     is missing. Keep it short and plain-English.
   - Set frontmatter `status: COMPLETED` and the prose `**Status**:` header in the same
     commit. Bump the plan version.
   - Remove the completed phase from `PHASE_REGISTRY.md` open-work rows and bump the
     registry version. Update dependency markers for following phases without adding
     completed-phase history.
   - Do not edit production code in this pass.
4. Run the parent Markdown validators for the plan and registry and the step-manifest
   checker. Run `agentsdoc` when Go documentation changed. Fix failures in the plan before
   committing, or stop and report a blocker.
5. Commit planning-tree changes and the parent pointer per [commit](../commit/SKILL.md) and
   the submodule workflow. Do not push or merge. Run `make audit-bloat` (read-only) in
   `exaix-go` to include the 4-metric health snapshot in the closing report. Return the
   closing commits, validator results, bloat snapshot, final plan version/status, registry
   version, and any remaining owner actions.

## Stage 5 — Optional self-improvement retrospective

Evaluate the trigger after Stage 4, using the final `Post-Gap Analysis` Gap Summary and the
pipeline record.

Run the retrospective only when one of these conditions is true:

- Any post-implementation gap has `Origin` `plan` or `evidence` and
  `Missed by: no check`.
- Two or more post-implementation gaps have `Origin` `plan` or `evidence` and show a
  process-level escape rather than a phase-specific implementation detail.
- The owner explicitly requests the retrospective.

Do not run the retrospective for phase-domain `impl` findings, ordinary test edge cases, or
a single phase-specific technical correction.

If triggered, launch one fresh **retro** subagent. Tell it to read and follow
[self-improvement](../self-improvement/SKILL.md). It must run the two-pass phase-loop retro,
ask the owner about every `DECISION` finding through the orchestrator, apply minimal
validated guidance patches, run required guidance checks, append a short
`## Retrospective (self-improvement-retro)` section to the phase plan, and commit its
guidance changes per the skill. It must not edit production code except for a separate
tooling step required by the skill. The orchestrator pauses for owner decisions and records
each finding disposition.

If not triggered, skip the stage and record `retro: skipped — trigger not met` in the final
report. Never invent a retrospective run or patch.

## Do / Don't

- ✅ Launch a new subagent session for every plan review, plan remediation, step, step review,
  step review repair, review
  round, remediation step, closing, and triggered retrospective.
- ✅ Tell every step implementer and code remediator to verify the previous numbered step
  before editing.
- ✅ Let the subagent that changes files own its commit; use the parent plan-step
  orchestrator for plan-step commits.
- ✅ Run write-capable subagents sequentially and check the worktree after each report.
- ✅ Pause for owner decisions, blockers, and loop-cap escalation.
- ✅ Keep the plan, commits, gates, and owner actions traceable in the orchestrator report.
- ❌ Do not let the orchestrator implement, edit, review, or commit.
- ❌ Do not reuse a subagent for another step, stage, or cycle.
- ❌ Do not let a step subagent skip verification of the previous step.
- ❌ Do not start the next step while a step review has an open blocking finding.
- ❌ Do not treat a passed step review as a substitute for Stage 3.
- ❌ Do not enter closing with an open gap, open Go review finding, open owner decision, or
  unmet Metrics/Ledger row.
- ❌ Do not run the self-improvement retrospective for ordinary phase-specific findings.
- ❌ Do not push, open a pull request, merge, change protection, or commit on `main`.

## Output format

The master orchestrator's final report must list:

1. Phase, plan path, branch, final version and status.
2. Outcome score and review verdicts, or the blocking findings if the pipeline stopped.
3. Each stage and numbered step with cycle count and fresh subagent session ID, and for each
   step the review verdict, the findings and the repair commits.
4. Commits in the parent, planning tree, and Go repository.
5. Gate and test evidence, including any failed or skipped check.
6. Owner decisions and remaining owner actions (push, PR, merge).
7. `retro: run` with its result or `retro: skipped — trigger not met`.

## Related

- [Review phase plan](../review-phase-plan/SKILL.md)
- [Remediate plan gaps](../remediate-plan-gaps/SKILL.md)
- [Next steps](../next-steps/SKILL.md)
- [Go review](../go-review-code/SKILL.md)
- [Security audit](../audit-security/SKILL.md)
- [Fix a bug](../fix-bug/SKILL.md)
- [Review phase code](../review-phase-code/SKILL.md)
- [Remediate code gaps](../remediate-code-gaps/SKILL.md)
- [Commit](../commit/SKILL.md)
- [Self improvement](../self-improvement/SKILL.md)
- [Go development](../go-development/SKILL.md)
- [Go TDD workflow](../go-tdd-workflow/SKILL.md)
- [AGENTS.md](../../../AGENTS.md)

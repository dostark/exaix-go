---
name: self-improvement
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Improve Go Agent Guidance"
description: Patch Go instructions when a repeated task exposes a guidance gap.
short_summary: "Patch Go instructions when a repeated task exposes a guidance gap."
version: "1.2.2"
topics: ["go", "workflow"]
qwen_skill: self-improvement
---

````text
Key points

- Two modes:
  1. **Instruction Adequacy Check** (before or mid-task): does the Go guidance cover the
     task and its verification? If not, run a **Doc Patch Loop** — the smallest
     task-scoped update to AGENTS.md or .agents/skills/, validate, continue the task.
  2. **Phase-loop retro** (terminal step): after `#remediate-code-gaps` closes, review the
     completed loop (plan → review-phase-plan → remediate-plan-gaps → next-steps ×N →
     review-phase-code → remediate-code-gaps) and fix every problem it revealed: skill
     defects, confusing instructions, missing commands, structural gaps.
- Keep updates grounded: a path, a command, a checklist. No speculative "nice-to-have"
  prose.
- Treat a guidance change like code: minimal diff, a clear success test, and a regression
  check where the repository can enforce it.
- The retro is what makes the loop self-improving. It must close with real patches, or an
  explicit no-fix rationale per finding — never a summary alone.
- Validate each proposal against the existing skill and document text before reporting it.
  A finding already covered by an instruction is an execution miss, not a proposal: mark it
  REJECTED and cite the rule instead of adding a duplicate patch.
- The retro runs in two passes: propose, then patch. First present every finding with its
  proposed fix. A finding marked **DECISION** waits for the owner; the second pass patches
  the rest. When the owner asks for proposals only, stop after the first pass.
- Any correction the owner makes during the retro is a finding against this skill. Give it
  PATCHED, DEFERRED or REJECTED like every other finding.
- This repository is pure Go. Never add Deno, TypeScript, npm or `.copilot/` guidance here.
  The parent owns that toolchain and its documentation tree.
- Keep parent public documents free of stealth-repository references. The Go port and this
  repository stay private to the parent planning tree.

Canonical prompt (short):
- Mid-task: "Before implementing changes, run an Instruction Adequacy Check against
  AGENTS.md and the owning skill. If the guidance is insufficient, patch the smallest
  instruction that prevents the failure, run go run ./tools/agentsdoc and make check, then
  proceed with the primary task."
- Retro (terminal, phase loop): "Run the self-improvement-retro for phase-NN: review the
  loop we just ran (plan → review-phase-plan → remediate-plan-gaps → next-steps →
  review-phase-code → remediate-code-gaps), compare R with O and group the escaped gaps by
  class, answer the four retro questions from session evidence, list every gap the loop
  revealed, present the proposals and ask the owner on each DECISION finding, patch the
  smallest fix for each, add a Go
  test where friction recurred, validate the guidance, and write the Retrospective into
  the phase doc."
````

## Instruction adequacy check

Use this at the start of a session or before a multi-step change.

1. **Classify the task**
   - Go package, layer boundary, tool, conformance replay, parser decision, inventory
     classification, docs, commit, security or plan step.

2. **Retrieve relevant instructions**
   - Start with [AGENTS.md](../../../AGENTS.md). It names the skill chain and the branch,
     gate and documentation contract.
   - Read the owning skill under `.agents/skills/`. The chain is `plan`,
     `review-phase-plan`, `next-steps`, `go-development`, `go-tdd-workflow`,
     `go-test-development`, `go-review-code`, `review-phase-code`,
     `remediate-plan-gaps`, `remediate-code-gaps`, `fix-bug`, `refactor`, `explore`,
     `audit-security`, `commit`, `self-improvement` and `doc`.
   - Read the owning fact document: [docs/layout.md](../../../docs/layout.md) for layers,
     [docs/tooling.md](../../../docs/tooling.md) for gates, and
     [docs/dependencies.md](../../../docs/dependencies.md) for pinned modules and parser
     decisions.
   - Read the phase step in the parent planning tree. Verify those links from an
     initialized parent checkout, not from this repository alone.

3. **Adequacy verdict**
   - ✅ Adequate if the guidance states:
     - which tree or package owns the change, and which layer imports are legal
     - which invariant must not change
     - which gate and which focused test prove the change
   - ❌ Inadequate if any of these is missing or ambiguous.

## Phase-loop retro (terminal step: self-improvement-retro)

Run this ONCE per phase, after `#remediate-code-gaps` closes and before the phase is
declared done.

Run it when the code loop closes, even if external closure rows remain. Verify first that
`#review-phase-code` and `#remediate-code-gaps` are closed: a retro written before the
review is invalidated when the review reopens the phase. A later `#review-phase-code` pass
can reopen a phase after an earlier completion: read the current frontmatter, prose header
and ledger before writing the Retrospective. If the ledger still has external rows (push,
publish, branch protection), keep the header caveat and do not flatten the status to
complete. The purpose is to make the NEXT phase easier: every friction point of the loop
just completed becomes a concrete improvement to the agent instructions.

Position in the loop — this skill is the terminal step:

```text
#plan → #review-phase-plan → #remediate-plan-gaps → #next-steps (×N) →
#review-phase-code → #remediate-code-gaps → #self-improvement-retro
```

1. **Gather the session evidence**
   - The phase planning document in the parent tree: its Pre-Gap Analysis, Post-Gap
     Analysis, remediation steps and Reachability Ledger.
   - The session log: every skill invocation, failed tool call, blocked or rolled-back
     commit, gate failure, re-read and "I had to figure this out" moment.
   - `git log` for the phase in each repository: the parent, `exaix-dev-docs` and
     `exaix-go`. Compare what happened with what the plan predicted.
   - **Live evidence audit:** list every env-gated/live test and scenario related to the
     phase, the final production commit each receipt covers, every skipped test, and every
     unavailable or excluded scenario. A skipped live test, a receipt older than the last
     production change, or behavior covered only by in-memory doubles is a Testing gap, not a
     documentation note.
   - The Readiness score (R) from the plan review and the Outcome score (O) from the
     Closing Review, as the planning quality metric note defines them
     (`exaix-dev-docs/dev/Exaix_Phase_Planning_Quality_Metric.md`, parent checkout).

   Find the systemic causes before you list the session friction:
   - Compare R with O. A high R with a low O means the plan review scored parts that did not
     predict the outcome. Name the part that over-scored, and record the pair as a
     calibration point in the metric note.
   - Group the escaped gaps by class (contract, failure mode, test double, documentation,
     gate cost) and by their `Missed by` column. Two or more escapes in one class are one
     process finding, not separate glitches.
   - Search the Retrospectives of earlier phases for the same class. A class that recurs
     names the process step that lets it through.
   - Ask "which process step let this class through?" before "what went wrong in this
     step?". Report these process findings first, then the friction from step 2.

2. **Answer the four retro questions (mandatory — one honest answer each)**
   - **Q1 — Session issues**: What slowed this session — failed tool calls, blocked or
     rolled-back commits, gate surprises, wrong assumptions that cost rework?
   - **Q2 — Confusing guidance**: Which documents, prompts or wording took effort to
     understand? Name the exact file and wording.
   - **Q3 — Final thoughts**: Anything about the phase process the other questions missed?
   - **Q4 — Minor items**: Small inconsistencies, stale cross-links, nits? They count.

3. **Route every finding to a fix** (do not stop at "good to know")
   - **Validate against the corpus FIRST.** Search the owning skill and the documents it
     cites for the rule. If the guidance already covers the finding, mark it REJECTED as an
     execution miss and cite the file and section. Do not propose a duplicate patch.
   - **Classify the finding FIRST: general process defect, or phase/domain detail?** A
     general skill must carry guidance true for every phase and every area. If the finding
     describes one phase's scenario, one parser case, one tool flag or one file's exact
     behavior, it is domain-specific. Route it to the owning document —
     [layout](../../../docs/layout.md), [tooling](../../../docs/tooling.md),
     [dependencies](../../../docs/dependencies.md),
     [factory model](../../../docs/factory-model.md), [style](../../../docs/style.md),
     a package `README.md` — or to the phase document's Retrospective, written as
     general guidance led by the concrete example.
   - **Skill defect** (wrong or missing guidance) → patch `.agents/skills/<name>/SKILL.md`,
     which is canonical. `.claude` and `.cursor` are top-level symlinks to `.agents`, and
     `tools/agentsdoc` requires both aliases, so one edit updates every mirror. Verify with
     `ls -la .` before copying anything.
   - **Agent contract defect** (branch, gate, layout or cross-repository rule) → patch
     [AGENTS.md](../../../AGENTS.md). Do not restate the rule in a skill that already
     links to it.
   - **Discovery or contract defect** (a skill missing from the chain, a wrong gate name)
     → update the chain in `AGENTS.md` and
     [tooling](../../../docs/tooling.md), and add the skill to `requiredSkills` in
     [tools/agentsdoc/main.go](../../../tools/agentsdoc/main.go) when it joins the
     required set.
   - **Recurring-friction gap** (a missing instruction already caused a real failure) →
     add a focused Go test where the repository can enforce the rule, or extend
     `tools/agentsdoc` with a Go test for the new check. A prose-only rule stays prose and
     says so in the Retrospective.
   - **Tooling or infrastructure defect** (a slow or missing gate, a commit script that
     cannot recover, a costly test harness) → a code change, test-first, as its own step on
     the phase branch. Keep its Retrospective row PENDING until the change lands, then mark
     it PATCHED with the commit.
   - **Process-level gap with no file to patch** → note it in the phase document's
     Retrospective section, with the owner who decides it.
   - **Which tree to patch.** A finding about the phase loop (plan, review, remediation,
     next-steps, commit, retro) patches the skill in both trees: `.agents/skills/` here and
     the parent's `.copilot/skills/`. A toolchain finding patches only the tree that owns
     the toolchain: Go tooling here, Deno tooling in the parent.
   - **A fix states its measure.** A fix that targets time, cost or an escape rate names the
     number it should move, and its Retrospective row records the number before and after.
   - **DECISION**: a fix that adds work to every later phase, or that has real alternatives,
     is the owner's choice. Ask with the options and the cost of each (the parent's
     brainstorm skill structures this). Record the choice and its date in a Decisions
     section of the metric note, then patch. Do not patch a DECISION finding before the
     owner answers.
   - **Escaped gap with `Missed by: no check`** (the Post-Gap Gap Summary) → a mandatory
     patch: add the missing check to the review skill phase that owns the area. It cannot
     be DEFERRED or REJECTED. When an existing rule covers the gap, the tag is wrong: correct
     it to name that rule, and treat the gap as an execution miss.
   - Each finding gets one of: **PATCHED** (with the diff), **DEFERRED** (with reason and
     owner), **REJECTED** (with rationale), **DECISION** (waiting for the owner) or
     **PENDING** (a code step that has not landed). No finding dies silently.

4. **Patch, validate, then write the Retrospective**
   - Apply the smallest patch per finding, following the Doc Patch Loop below.
   - Validate the guidance with `go run ./tools/agentsdoc` and `make check`.
   - **Bump the phase document's own `**Status**:` header** when every step is done — see
     "Phase-doc status hygiene" below. This is the most common gap this retro finds: the
     last step lands its own `✅` marker, but the top-line status never moves and stays
     `🚧 Planning` or `🚧 In Progress`.
   - **Reconcile `exaix-dev-docs/planning/PHASE_REGISTRY.md` with the terminal verdict**:
     remove a completed phase from the open and recommended-pickup rows, and search the
     registry for stale occurrences of the phase ID before declaring the retro complete.
     The registry lists open work only, so a completed phase gets no history entry there.
   - Append a short `## Retrospective (self-improvement-retro)` section to the phase
     planning document: the four answers condensed, a findings table (finding → fix →
     status) and what the next phase should do differently. Keep it near 15 lines. The
     fixes live in the corpus; this section is the index.

## Phase-doc status hygiene

A phase document's top-line `**Status**:` header in the parent planning tree goes stale far
more often than the step-level content: whoever lands the last step marks that step done and
moves on without bumping the header a few lines above it. The header then keeps reading
`🚧 Planning` or `🚧 Gap Remediation In Progress` while every step underneath is done. The
header is the first thing anyone reads and the last thing updated.

**When**: as part of Phase-loop retro step 4 above (your own just-finished phase), and
periodically as a standalone sweep across the parent `planning/` corpus.

**Verify at the step level — never trust the header text alone**:

1. Locate every step's own completion marker. The convention differs by document era:
   older documents use `- [ ]` and `- [x]` checkboxes; newer documents use prose bullets
   with a leading `- ✅` for a completed item that names its path, or a leading
   `- ⚠️ deferred` for a ledger-tracked exception, plus a per-step `**Status**: ✅ WIRED`
   or `✅ IMPLEMENTED` line. Zero `- [ ]` matches is not proof of completion in a
   prose-bullet document: check for `⚠️` instead.
1. A document can have every step checked and still be honestly not closeable. Search for
   blocking language that survives past the last checked box: `⏳ PENDING`,
   `GAPS FOUND — NOT READY`, or a stated but unexecuted closing ritual. Write the corrected
   header to say exactly that (steps done, closure ritual pending), not a flattened
   `✅ Complete`.
1. An explicit `⚠️ deferred (<reason>)`, `🗄️ Postponed` or `❌ Cancelled` item does not by
   itself block a `✅ Complete` verdict. It is an accepted, ledger-tracked exception. Note
   the caveat in the header instead of hiding it. A live criterion that failed and was
   accepted by decision has the same standing: rewrite it as
   `- ⚠️ accepted <date>: <text>`, cite the evidence file with no arrow, keep its
   Reachability Ledger row as `⚠️ accepted`, and list it in the header caveat and in the
   registry's not-fully-closed table. Never tick it and never leave a bare `- [ ]`.
1. When a document uses neither checkboxes nor `### Step N` headings to track completion,
   do not guess from indirect signals. Leave the header untouched and say so.
1. **The prose `**Status**:` header and the frontmatter `status:` field are two separate
   fields.** Bumping one does not bump the other, and both need it. The registry's canonical
   completed-phase query reads the frontmatter field only — `grep -l '^status: COMPLETED'`
   over `planning/phase-*.md`. A phase whose prose header says `✅ Complete` but whose
   frontmatter still says `status: PLANNING` stays invisible to that query and keeps
   surfacing as open work. Update both in the same pass.

**Draft the replacement in the document's own voice**: cite the evidence you actually read
(step count, test counts, gap counts, key symbols). Never invent a number the document does
not state. Match the register used by correctly labeled phases in the same corpus.

**A Markdown reflow can split a backtick span across a line break**, and the parent path
checker tracks backtick state per line. A path that is visibly backticked when both lines
are read together can still be flagged as a bare path once the sentence wraps. Shorten or
restructure the sentence so no backtick span straddles a likely wrap point. A long
`command --flag value` span is the usual cause.

## Doc patch loop (when inadequate)

1. **List the gaps** (actionable, not vague)
   - Examples:
     - "No guidance on which tree owns this tool."
     - "No command that validates a skill after the edit."
     - "No Go example of the layer diagnostic."

2. **Choose the smallest fix**
   - Add a section to an existing skill when the topic belongs there.
   - Patch [AGENTS.md](../../../AGENTS.md) when the rule binds every task.
   - Add a cross-reference when discovery is the only problem. Do not restate the target
     document.

3. **Apply the patch (minimal diff)**
   - Keep the change directly relevant to the current task.
   - Prefer a checklist and a working command over narrative.

4. **Validate the guidance**
   - Run `go run ./tools/agentsdoc`. It checks:
     - the required skill set and each skill's `name`, `description` and `version`
       frontmatter, and that `name` matches its directory
     - the aliases `.claude` → `.agents`, `.cursor` → `.agents` and
       `.github/copilot-instructions.md` → the repository root `AGENTS.md`
     - every Markdown link in `AGENTS.md`, `README.md`, `docs/`, `.agents/` and `.github/`.
       A link escapes the repository, or points at a missing file, when it is broken. A
       private planning-tree reference must be repository-qualified
       (`exaix-dev-docs/...` or `../exaix-dev-docs/...`) or written as plain text.
   - Write every in-repo path as a relative Markdown link. A bare backticked path still
     fails the parent path checker.
   - Run `make check`, the step tier of the [gate tiers](../../../docs/tooling.md#gate-tiers) table.
   - A delegated skill edit is not accepted until `go run ./tools/agentsdoc` passes and the
     parent checkout's `deno task check:md-path` passes.
   - There is no manifest, chunk index or prompt wrapper to rebuild in this repository.
   - A private planning-tree edit is validated by the parent checkout's documentation
     gates. The Go repository does not run them, and it must not add them to `make check`.

5. **Add enforcement (when it prevents recurrence)**
   - If a gap caused real friction, add a Go test next to the owning tool, or extend
     `tools/agentsdoc` with a test for the new check. A behavior change starts with a
     failing test.

6. **Resume the primary task**
   - Re-read the patched section and apply it to the work in progress.

## Gap taxonomy (what to look for)

- **Missing examples**: no concrete Go snippet for the task.
- **Missing commands**: no "what to run" for a gate, build or validation step.
- **Missing invariants**: unclear which layer rule, boundary or behavior must not change.
- **Missing cross-links**: a document exists but is hard to discover from `AGENTS.md`.
- **Missing gate mapping**: advice exists but names no `make` target or focused test.
- **Missing tests**: a guidance change is unguarded and can regress.
- **Stale references**: an instruction points at a path that no longer exists — the retired
  Deno tree, a moved tool or a renamed gate. Search the path before trusting it.
- **Loop disconnects**: a skill's workflow chain omits the step that actually precedes or
  follows it.
- **Stale phase-document status**: the top-line status says planning or in progress while
  every step below is done — verify at the step level, never from the header text alone.
- **Wrong toolchain**: a patch that adds a Deno, TypeScript or parent-only command to the
  Go gate list.

Do / Don't

- ✅ Do keep guidance updates minimal and scoped to the current task.
- ✅ Do ask one to three clarifying questions when the requirement is ambiguous.
- ✅ Do run `go run ./tools/agentsdoc` and `make check` after a guidance edit.
- ✅ Do add a Go test when a missing instruction caused a real failure.
- ✅ Do run the retro only at the terminal step of the phase loop, after
  `#remediate-code-gaps`.
- ✅ Do validate each proposal against the existing skill and document text. An
  already-documented rule is an execution miss, not a proposal.
- ✅ Do answer all four retro questions from session evidence.
- ✅ Do route every retro finding to PATCHED, DEFERRED, REJECTED, DECISION or PENDING.
  Findings without a disposition are noise.
- ✅ Do compare R with O and group the escaped gaps by class before you list session
  friction.
- ✅ Do audit skipped live/env-gated tests, stale live receipts and excluded/unavailable
  scenarios before writing findings; missing runtime evidence is a Testing gap.
- ✅ Do ask the owner before you patch a DECISION finding.
- ✅ Do treat an owner correction during the retro as a finding against this skill.
- ✅ Do remember that `.claude` and `.cursor` are symlinks to `.agents`, so one edit updates
  every mirror. Verify with `ls -la .`.
- ✅ Do keep general skills general. A phase or domain detail belongs in the owning
  document or the phase Retrospective.
- ✅ Do keep the stealth repository out of parent public documents.
- ❌ Don't broaden scope into general best practices unrelated to Exaix.
- ❌ Don't update many documents at once without a clear gap list.
- ❌ Don't rewrite a skill wholesale to fix one friction point. Patch the smallest section.
- ❌ Don't declare a retro complete on a summary alone. A retro with zero patches must say
  why every finding was REJECTED or DEFERRED.
- ❌ Don't propose a new rule before proving the corpus does not already state it.
- ❌ Don't route a tooling defect to a Retrospective note. Fix it as a code step.
- ❌ Don't copy parent toolchain guidance into this repository: no Deno, TypeScript, npm or
  `.copilot/` content.
- ❌ Don't trust a phase document's top-line status before checking the step markers.
- ❌ Don't chase a parent path-checker finding on a path that already looks backticked.
  A line wrap can desync the checker; shorten the sentence instead.

## Examples

- **Example: Missing gate guidance**
  - Task: "Add a new layer rule to the checker."
  - Gap: the skill names no command that proves the rule on every target context.
  - Patch: add the `make layercheck` command and the `linux/amd64`, `linux/arm64`,
    `darwin/arm64` and `windows/amd64` contexts to the owning skill; add a layercheck
    fixture test that fails when a rule regresses.

- **Example: Wrong toolchain in guidance**
  - Task: "Document how to validate a skill edit."
  - Gap: a previous patch copied the parent `deno run` rebuild command into the Go skill.
  - Patch: replace it with `go run ./tools/agentsdoc` and `make check`; state that this
    repository has no manifest rebuild step.

- **Example: Phase-loop retro finding**
  - Session: during #next-steps the agent twice ran a bare `git commit` for a plan step,
    because the plan-step rule was one line deep in the commit skill.
  - Q1 answer: "blocked twice on the plan-step provenance check; the rule was hard to find."
  - Gaps: (1) the commit skill buries the plan-step staging rule; (2) the commit skill does
    not say that `make check` rejects an unstaged tracked change.
  - Patch: move both rules into the commit skill's Key points and Do/Don't list, validate
    with `tools/agentsdoc`, and append the Retrospective section to the phase document.

- **Example: Systemic finding**
  - Evidence: the plan review scored R = 100, and the Closing Review scored O = 66.7. All six
    plan-origin escapes were failure modes that no readiness part scored.
  - Wrong first answer: six separate fixes, one per escape. The owner asked for general gaps.
  - Finding: the readiness score has no failure-mode part. Marked DECISION because it adds
    work to every later plan.
  - Owner decision: a Falsification Matrix and a new readiness part F, written to the
    Decisions section of the metric note with the date; both skill trees patched.

- **Example: Phase-document status audit**
  - Task: "Update the status of every phase that is actually complete."
  - Method: scan each parent `planning/phase-*.md` for step markers and header text, then
    verify every non-obvious candidate against step-level evidence before editing.
  - Findings: a self-contradicting header, and one nuanced case whose steps were done but
    whose closure gate had not run. Correct the headers to say exactly that.
  - Patch: correct the stale headers in place, citing only evidence read in each document.

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, gate and documentation contract
- [docs/tooling.md](../../../docs/tooling.md) — gate list, hook install and skill validation
- [docs/layout.md](../../../docs/layout.md) — layer rules that a guidance patch must preserve
- [docs/dependencies.md](../../../docs/dependencies.md) — pinned modules and parser decisions
- [docs/factory-model.md](../../../docs/factory-model.md) — classification vocabulary

## See also

- [plan](../plan/SKILL.md) — phase planning documents (precedes the loop)
- [review-phase-plan](../review-phase-plan/SKILL.md) — plan validation before implementation
- [review-phase-code](../review-phase-code/SKILL.md) — post-implementation review against plan
- [commit](../commit/SKILL.md) — structured commit messages and plan-step provenance
- [doc](../doc/SKILL.md) — documentation targets and validation

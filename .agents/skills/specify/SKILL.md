---
name: specify
agent: general
tools:
  - read_file
  - run_command
scope: dev
title: "Specify Go Work"
description: Write a Specification, the pre-plan for one or more Go phases, with EARS criteria, decisions, risks and a sized phase list.
short_summary: "Write a Specification ahead of the Go phases: problem, scope, decisions, EARS criteria with stable IDs, risks, requirement cost and a sized phase list. No steps and no Go code names."
version: "1.7.0"
topics: ["go", "workflow", "requirements"]
qwen_skill: specify
---

```text
Key points

- A Specification is the pre-plan. It says what and why, never how.

- It can be written phases ahead, so it names no Go symbol, signature, line, test name or step.
  Code drifts before the phase starts. #plan names code at phase start. Do not mandate new
  Dafny formal components, speculative SDK/multi-tenant seams, or custom governance tooling
  for simple branching logic; apply #attack-overengineering before locking requirements.

- The Specification lives in the private parent planning tree. Do not write it inside
  exaix-go.

- Evidence first. Read this repository, the reference implementation and the planning tree
  before you ask the user.

- Ask one question at a time, about the open decision with the largest effect on the
  criteria. Give two or more answers, the criteria and one recommendation.

- Every acceptance criterion is an EARS sentence with a stable ID. The same criterion keeps
  its ID in every revision, and a retired ID never names another criterion.

- The phase list gives each phase depends_on, its criteria IDs and a size estimate. It has
  no steps.

- Write nothing before the user confirms the draft.

Workflow chain: #specify → #plan (at phase start) → #review-phase-plan → #next-steps →
#review-phase-code → #commit
```

## See also

- [plan](../plan/SKILL.md) — writes each phase plan from the Specification
- [attack-overengineering](../attack-overengineering/SKILL.md) — keeps requirements free of speculative ceremony and unnecessary machinery
- [review-phase-plan](../review-phase-plan/SKILL.md) — reviews the plan, and the
  Specification for design only
- [docs/factory-model.md](../../../docs/factory-model.md) — keep, redesign, omit, move
- [docs/glossary.md](../../../docs/glossary.md) — the Go terms

---

## Instructions for Agent

### 1. Read the evidence

- Read the request, the phase registry of the parent planning tree, the existing
  Specifications and the open Go phase plans. Report an open phase or Specification that already covers
  the goal, and stop. A change to an existing Specification is a revision, not a duplicate
  (see Where it lives).
- Read [AGENTS.md](../../../AGENTS.md), [docs/layout.md](../../../docs/layout.md) and
  [docs/factory-model.md](../../../docs/factory-model.md). A port names the reference area
  and its Factory class: keep, redesign, omit or move.
- Record the source of each fact. Never ask for a fact you can read.

### 2. Frame the problem

- State the problem, who has it and the result they need.
- State the do-nothing baseline.
- Name the owner of the Specification.

### 3. Interview

- Keep a decision ledger: facts, decisions, assumptions and pending questions.
- Rank the open decisions by their effect on the criteria, then by the cost of delay. Ask
  only about the top one.
- For a consequential, hard-to-reverse decision, compare three or more options, including
  do-nothing. This repository has no brainstorm skill, so the comparison happens here. Name the
  criteria before the recommendation, and record each option's failure mode and reversal cost.
- On a changed answer, list each dependent decision, assumption and criterion as stale.
- On "I don't know", offer the cheapest evidence step. Otherwise record
  `PENDING USER DECISION` with the affected criteria.
- Park new scope in Open questions. Do not reopen a settled decision without new evidence.

### 4. Write the acceptance criteria

- One EARS pattern per criterion:
  - Ubiquitous: "THE <system> SHALL <response>."
  - Event: "WHEN <trigger>, the <system> SHALL <response>."
  - State: "WHILE <state>, the <system> SHALL <response>."
  - Unwanted behavior: "IF <condition>, then the <system> SHALL <response>."
  - Optional feature: "WHERE <feature>, the <system> SHALL <response>."
- Keep the leading keyword and SHALL uppercase before hashing. Preserve all other text.
- IDs are `AC-01`, `AC-02` and so on. The same criterion keeps its ID in every revision.
  Never give a retired ID to another criterion.
- Each criterion is a pass or fail check that a Go test, a Make target or a Dafny proof can
  decide.
- A non-functional criterion names its quality by its ISO/IEC 25010:2023 name:
  `performance-efficiency`, `compatibility`, `interaction-capability`, `reliability`,
  `security`, `maintainability`, `flexibility` or `safety`. A functional criterion is
  `functional-suitability`.

### 5. Name the formal components

Do this step when the criteria touch a component of one of three kinds: a state machine, a
security or authorization rule, or decision logic that other components trust.

- List each such component. Record a decision for each: formal, with the criteria IDs that its
  proofs must cover, or tests only, with a reason. Ask the owner to confirm the list. The owner
  or the Specification reviewer can change a decision; the change is a new revision.
- For each formal component, write a Dafny model in `<component>.dfy`, in a module named
  `<Component>Model`. Put the state or data in datatypes. A state machine gets its initial
  predicate `Init` and its next-state relation `Next`. Mark the model functions and predicates
  `ghost`, `Init` and `Next` among them.
- Write the model in the allowed subset of the formal-layer gate
  ([Formal-layer gate](../../../docs/tooling.md#formal-layer-gate)). The file holds only the
  module `<Component>Model`: no `include`, no `import`, no `expect`, no `print`, no
  `{:extern}` attribute, and no form outside the subset, such as `newtype`, `calc` or
  `assert ... by`. A model outside the subset fails `make verify` at #plan, and the fix is a new
  revision.
- The model states what, never how. It names no Go symbol, file or test.
- Prove each criterion as a lemma over `Init` and `Next`, or as an invariant that `Init` sets up
  and every `Next` step keeps. Add one witness lemma: a state that meets every state criterion.
  The witness shows only that the criteria are not vacuous.
- Exclude multisets throughout. Before acceptance, ask an independent reviewer to
  derive an allowed trace and a forbidden trace from the criteria first. Check them
  against the model and challenge one omitted condition. Record the traces and result.
  For a persistent rule, prove an invariant over all steps. A one-step check can miss
  cancellation followed by reset and completion. Resolve discrepancies before freezing.
  Model each required action and its allowed results. Specify how invalid actions
  are refused and whether they preserve state.
  Match the component folder exactly, including case. For lifecycle use lifecycle.dfy
  and LifecycleModel. Start with these two declarations inside the model. Add the
  criterion lemma, initial state and reachable witness before review.

      datatype State = Open | Closed
      ghost predicate Next(s: State, t: State) { s.Closed? ==> t.Closed? }

  Use non-variant, unbounded type parameters (including characteristics such as `T(==)`,
  `(0)`, `(00)` or `(!new)` when needed) and match them on both the method and its precondition.
- Use Dafny 4.11.0 from the pinned toolchain image. Run `dafny verify` without
  `--allow-warnings`, then `dafny audit`. `dafny audit` exits 0 even when it reports a finding,
  so read its report. Stop on any warning or audit finding: a model has no approved finding. Do
  not use `expect`.
- Adapter rule: Go adapters convert every string for Dafny through one helper that refuses
  invalid UTF-8 with `invalidInput("<field>: invalid UTF-8")` before `UnicodeSeqOfUtf8Bytes`.
  Convert back with `VerbatimString(false)` and use comma-ok type assertions.
- Return idiom: Dafny implementations assign the result to the return variable (`r := ...`)
  instead of ending with `return ...`. Contract methods are total with `<M>Pre = true` and
  return typed result datatypes, so generated Go keeps `govet` clear.

### 6. Price the requirements

For each requirement that needs a new module, tool, generated artifact or gate, record the
standard-library or configuration-only alternative and what it gives up. A new module also
needs a [dependency decision](../../../docs/dependencies.md) at plan time. Ask the owner to keep or drop a
costly requirement.

### 7. Split into phases

- Split only when one phase is too large to review and verify.
- For each phase: an ID, a title, depends_on, the criteria IDs it delivers, and a size
  estimate of S, M or L with a short reason. Do not write steps.

### 8. Stop and confirm

Stop when no open question can change the criteria, or each one is
`PENDING USER DECISION`. Show the draft, ask for explicit confirmation, then write the file.
The status stays `DRAFT` while a criterion depends on a `PENDING USER DECISION`. Set
`ACCEPTED` only when the owner accepts the revision.

### Specification sections, in this order

1. Frontmatter: `spec_id`, `revision`, `title`, `status` (`DRAFT` or `ACCEPTED`), `owner`,
   `created`, `supersedes` (the path of the replaced revision file, or
   `none`).
1. Problem.
1. Scope and exclusions.
1. Decision ledger: ID, decision, reason, source, owner. Assumptions and pending items follow.
1. ADR candidates: only consequential, hard-to-reverse tradeoffs.
1. Acceptance criteria: ID, EARS sentence, quality, source decision.
1. Risks: risk, effect, mitigation.
1. Requirement cost: requirement, module or tool, configuration-only alternative, what it
   gives up.
1. Phases: ID, title, depends_on, criteria IDs, size estimate.
1. Formal components: each component of the three kinds, its kind, its decision (formal with
   criteria IDs, or tests only with a reason) and, when formal, its model file path relative to
   the models folder.
1. Open questions.

Some sections map to fields of the factory's `schemas.Specification` and `schemas.Phase`:
`spec_id`, problem, scope, the decision ledger, ADR candidates, criterion IDs, and each phase's
ID and dependencies. The other frontmatter fields, risks, requirement cost, open questions, and
each phase's title, criteria IDs and size are Markdown only. The formal components are Markdown
and Dafny files only. The factory has no field for them
yet. In the factory, a revision names the digest of the revision it replaces, not its path.

### Where it lives

- `planning/specifications/<kebab-slug>-r<N>.md` in the private parent planning tree. `N` is
  the revision, from 1. Each revision is its own file.
- The Dafny models of revision N live in `planning/specifications/<kebab-slug>-r<N>-formal/`, one
  `<component>.dfy` file per formal component. They belong to the revision and are frozen with it:
  a change is a new revision with a new folder.
- The revision digest is the SHA-256 of the sorted `sha256sum` lines of the revision file and
  every file of its models folder, with paths relative to the specifications folder and no `./`
  prefix.
  Define this Bash function once with GNU tools. From the specifications folder,
  pass the revision stem and every declared model basename in exact case.
  Use spec_revision_digest example-r1 lifecycle.dfy for the lifecycle component.
  Use spec_revision_digest example-r1 for no models. Stop on failure.

  ```bash
  spec_revision_digest() (
    set -uo pipefail
    [[ $# -ge 1 && $1 =~ ^[a-z0-9][a-z0-9-]*-r[1-9][0-9]*$ ]] || exit 1
    rev=$1
    shift
    models=("$@")
    dir=$rev-formal
    files=("$rev.md")
    [[ ! -L $dir ]] || exit 1
    if [[ -e $dir ]]; then
      [[ -d $dir && -r $dir && -x $dir ]] || exit 1
      entries=$(find "$dir" -mindepth 1 -maxdepth 1 -printf x) || exit 1
      (( ${#entries} == ${#models[@]} )) || exit 1
    fi
    for name in "${models[@]}"; do
      [[ $name == *.dfy && $name != */* ]] || exit 1
      for path in "${files[@]}"; do
        [[ $path != "$dir/$name" ]] || exit 1
      done
      files+=("$dir/$name")
    done
    for path in "${files[@]}"; do
      [[ -f $path && -r $path && ! -L $path ]] || exit 1
    done
    result=$(sha256sum -- "${files[@]}" | LC_ALL=C sort | sha256sum) || exit 1
    printf '%s\n' "$result"
  )
  ```

- Do not edit an `ACCEPTED` revision. To change it, write revision N+1 as a new file with the
  same `spec_id`, set `supersedes` to the path of revision N, and keep the criteria IDs.
- When the owner accepts revision N+1, set its status to `ACCEPTED`. Do not change revision N:
  a change to its file would change its digest and break every pin of it.
- The accepted head of a `spec_id` is the `ACCEPTED` revision that no other `ACCEPTED` revision
  supersedes. #plan pins its `spec_id`, its revision digest and the phase.
- A phase plan written from an older revision is stale, and #plan writes it again.

## Output format

1. Evidence with a source per fact, and any overlap with open phases.
1. Decision ledger and the ranked open decisions.
1. One question at a time, with its answers, criteria and recommendation.
1. The Specification draft in the sections above, and the verified Dafny models.
1. The confirmation request, then the path of the written file in the parent planning tree.

## Examples

- "#specify the portal scope storage for the Go port"
- "#specify a token budget for agent sessions, phases ahead"

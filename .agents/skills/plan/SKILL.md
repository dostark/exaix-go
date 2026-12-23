---
name: plan
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Plan a Go Phase"
description: Create a Go phase plan with TDD steps, layers, gates and conformance evidence.
short_summary: "Create a Go phase plan with TDD steps, layers, gates and conformance evidence."
version: "1.10.3"
topics: ["go", "workflow"]
qwen_skill: plan
---

```text
Key points

- Entry point for EVERY new Go phase, feature or refactor.

- The phase document lives in the private parent planning tree. This repository holds Go
  code, gates and fixtures. Do not draft a plan inside exaix-go.

- Test-Driven Design: specify Planned Go Tests BEFORE implementation steps.
  A behavior change starts with a failing `_test.go`.

- Go Core Principles:

  1. Traceability: a state change or cross-component call names its structured `log/slog`
     record (constant name plus fields) and the test that asserts it. A cross-component
     call invokes an injected interface or a struct field, never a package-level shortcut.

  2. Durability: plans result in an atomic file replace or a single committed unit.
     No partially written fixture, manifest or index.

  3. Configurability: no magic numbers or strings. Name a constant, give it a default and
     show the read site. `mnd` fails unmarked literals.

  4. Security: apply the security checks in §2A (traversal, injection, secrets, cgo,
     Layer 0 I/O) during design, not during review.

- §3D: every interface or schema change REQUIRES a matching documentation step.

- Name the doc `phase-NN-<kebab-slug>.md` in the parent planning tree (NN = next free
  number). Refer to it in prose, not as a Markdown link, because this checker cannot
  resolve a parent path.

- Keep 6–8 implementation steps max (1–2 related capabilities per phase). Split larger
  multi-subsystem features into sequential phases before drafting steps.

- **Phase 0: Decisions & Boundary Grounding (before writing steps).** Survey existing Go
  boundary gates (admission, egress, credentials, schemas) and the frozen TS §2K deltas
  (`redesign`/`omit`) first. Resolve contradictions against existing gates and batch every
  owner decision before drafting step actions or a Falsification Matrix.

- **Simplicity & Anti-Overengineering Gate (#attack-overengineering):** Walk the 7-Rung
  Decision Ladder in order (write nothing → reuse project → Go stdlib → platform/tool →
  declared dep → inline concrete code → new abstraction last) and run the four-question
  Simplicity Gate before locking any step; stop at the first rung that works while keeping
  every Never-Cut List guard intact. Do not add Dafny formal components for simple
  branching rules, single-implementation interfaces, micro-packages, custom Unix-socket RPC
  framing (prefer `net/http` over Unix sockets), custom SQL DDL lexers (prefer `PRAGMA
  user_version`), custom Git/wildmatch/JSON-Schema reimplementations, echo-chamber containers
  for trusted daemon calls, bulk-ported unused TS symbols, `planwitness`/inventory ceremony,
  brittle Markdown substring-grep tests, or premature SDK/Team scaffolding before a real
  caller ships.

- **Specify contracts and invariants, not unexported internal helper layout.** Pin public
  and cross-layer contracts, State × Trigger matrices, exact reason/event/config
  vocabularies, security invariants, and acceptance tests. Do not prescribe unexported
  helper signatures or step-to-step internal plumbing in prose; let the Go compiler and
  step tests own internal factoring.

- **Keep pending step numbers strictly topological.** When splitting or re-ordering
  pending steps, renumber them so `depends_on` never references a higher step number.

- **Keep the active plan lean.** Record concise commit SHAs, test names, and gate pass
  lines in the plan; keep verbose RED/GREEN/canary transcripts in commit messages or
  pipeline records so the plan stays short and readable for fresh subagents.

- Balance step workload (§2I) during drafting. Split overloaded steps into bounded
  checkpoints with separate Success Criteria and Planned Tests. Do not merge work to meet
  the step limit.

- Assess conformance and inventory coverage (§3E) when the change touches the parse →
  schema → layer → command pipeline or a frozen suite.

- **Specify exact values**: state each component's concrete enum, variant or sentinel and
  its emission conditions. Listing only possible values is a pre-gap.

- **Trace every output to its consumer**: name the consuming function for every struct
  field and record field. Zero-reader fields are dead data.

- **Survey Go conventions**: read 5–10 existing examples before choosing a shape.
  Document divergence in Architecture Notes. `internal/leaf`, `internal/schemas`,
  `internal/core/l0`, `internal/core/l1` and `cmd/exaix_native` each have one idiom.

- **Mechanized boundary audit**: `tools/layercheck` and `depguard` scan imports, not
  events. Name the record constant and its test; do not assume a Go tool proves
  observability.

- **Ground library and reference decisions**: pin the module in `go.mod`, record the
  licence and rejected alternatives in [dependencies](../../../docs/dependencies.md), and cite the release.
  An unpinned `go get` is a gap.

- **Ground every code-facing claim in real source (§2G)**: grep the Go symbol and read its
  call site before drafting a step that references existing code.

- **Inventory kept TS behaviors (§2K)**: a port phase names each observable TypeScript
  behavior and its keep/redesign/omit/move class before drafting steps. The inventory includes
  environment inputs (names, defaults, parsing). A behavior with no row and no recorded
  decision is a pre-gap. A kept behavior that reads process environment or crosses a process,
  daemon, worker or provider boundary needs a planned executable test at that boundary, not
  only a config-struct unit test.

- **Map prose claims to named tests**: every behavioral claim gets a named Go test.

- **Reachability over layering (§2E)**: sequence the smallest end-to-end slice before
  breadth. Reject a horizontal "all schemas, then all core, then wire it" order.
  Use the bounded migration exception only when independent slices cannot land.

- **Integration anchor per runtime-claiming step**: name (a) the production call-site
  (`file:Symbol`, for example `cmd/exaix/main.go:main`) and (b) a named Go integration
  test driving it. A package-unit-only test is a pre-gap.

- **No forward-deferral chains**: a step may not consume a later step's output.
  A wiring deferral to Step M requires concrete wiring in Step M's Actions.

- **One non-deferrable "Integration & cutover" step**. Its Success Criterion builds the
  binary and runs the real entry point on a fixture.

- **Opt-in toggles must do something**: metric form "with `feature.enabled=true`, behavior
  B occurs", backed by a test that sets the REAL config field.

- Reading existing source: batches of 5–10 files.

Canonical prompt (short):
"Draft a new Go phase plan for <FEATURE> in the parent planning tree. Follow the parent
planning template. Include security (§2A), traceability/configurability (§2B), the
kept-behavior parity inventory (§2K) for a port, a §3D documentation step, and Go gate
evidence (`make check`, focused `go test`)."

Example prompt:
"#plan Implement the précis tokenizer in internal/schemas. Keep Layer 0 free of os and
net, add table-driven cases, and prove the parser cases with `make parsers`."

Do / Don't

- ✅ Identify every affected Go file and its gap in a table.

- ✅ Specify constructor and struct-field signatures for new or modified types.

- ✅ Include a flow diagram or ordered Input → Process → Output block for complex logic.

- ✅ Include a **State × Trigger transition matrix** for any phase that introduces a long-running
  service, lifecycle state machine or multi-goroutine loop: enumerate every state against
  `{normal, signal, operator cancel, subsystem error, timeout}` before `READY_FOR_IMPLEMENTATION`.

- ✅ Classify risks and gaps with 🔴 🔒 🟡 🟠 🔵.

- ✅ Specify the exact value each component emits — not just the set.

- ✅ Trace every output field to a named consumer.

- ✅ Survey the package's conventions before choosing a pattern. Document divergence.

- ✅ Name the record constant and its test for state-changing or cross-component steps.

- ✅ Pin a new module, record its licence and rejected alternatives.

- ✅ Price every requirement that forces runtime code (§2J). Record its standard-library or
  configuration-only alternative and what that alternative gives up. Let the user choose.

- ✅ Ground every code-facing claim in real source (§2G).

- ✅ Build the §2K kept-behavior inventory from the frozen TS reference before drafting
  steps, and give every behavior a keep/redesign/omit/move row.
- ✅ Include environment inputs in the §2K inventory and plan process-boundary tests.
- ❌ Rely only on an in-memory config or fake lookup for environment-driven or process-boundary
  behavior.
- ❌ Count a CI-excluded or requires-driver scenario as planned coverage.

- ✅ Record every `redesign` or `omit` in the Requirement Cost table with the user decision.

- ✅ Keep the audit behavioral: the Go layers, RE2, portal-relative paths and hard-link
  checks are deliberate redesigns, not TS structure to copy.

- ❌ Cite a TS module without its behaviors, or port a behavior with no §2K row.

- ❌ Treat the TS source as a structural template.

- ✅ Map every prose behavioral claim to a named Go test.

- ✅ Anchor every runtime-claiming step to a call-site AND an integration test.

- ✅ End the phase with a non-deferrable cutover step proving a real binary run.

- ✅ Order steps: no step consumes a later step's output. Use §2E for a bounded migration.

- ✅ Include a Step Workload Assessment and divide disproportionate workloads before review.

- ✅ Name the doc `phase-NN-<kebab-slug>.md`.

- ✅ Keep phases to 8–10 steps.

- ✅ Give EVERY step-manifest the SAME `target_branch: feat/phase-NN`, cut from `go-port`.

- ✅ Author criteria and metric checkboxes as `- [ ] <text>` without an arrow path.
  Add evidence later. The next-steps skill rewrites met criteria to
  `- ✅ <text> → <path>`. Deferred criteria use `- ⚠️ deferred <text> → <LedgerSymbol>`.
  The parent plan-step gate blocks open checkboxes in a committed step.

- ✅ Point every `→ `path`` at a real changed file in this repository — never a command,
  task or prose. A command such as `make check` cannot serve as the path. Point at the
  file whose correctness the command proves.

- ✅ Keep Success Metrics checkboxes `- [ ]` during step execution. At phase closure, check
  each met metric with a citation. A completed phase with all metrics unchecked is a trust
  gap.

- ✅ Use plain prose for step outputs at authoring time. The next-steps skill adds
  `✅ WIRED` or `✅ CORE` only after verification.

- ✅ Give every h2 its own content before sub-headings. An h2 followed immediately by a
  sub-heading is an empty container.

- ❌ Use `any` or `map[string]any` where a typed struct is possible.

- ❌ Skip Planned Tests on any step.

- ❌ Leave several independent capabilities under one step's acceptance gate.

- ❌ Let a runtime criterion be satisfiable by a package-unit test alone.

- ❌ Use horizontal layers for a feature, or the migration exception to defer wiring.

- ❌ Design a library integration from memory when the module's current API is one
  `go doc` away.

- ❌ Defer documentation updates — they land as the final phase step.

- ❌ Add any `deno`, `npm` or TypeScript source to this repository. The parent owns the
  exaport prototype and the conformance-case generator; the Go side consumes frozen JSON.

- ❌ Add guidance for this repository to parent public documents. The repository is
  stealth; guidance stays here and in the private planning tree.

Prototypes & validation:

- #review-phase-plan re-verifies the plan against the Go source (a second pass, not first
  discovery). #review-phase-code verifies the implementation against the plan.

Workflow chain: #specify (ahead, optional) → #plan → #review-phase-plan → #next-steps →
#review-phase-code → #commit

Parent handoff: the plan-step commit spans the parent, the private planning tree and this
repository. Run the parent orchestrator from the parent checkout. Never commit this
repository first.
```

## See also

- [next-steps](../next-steps/SKILL.md) — step-by-step execution
- [review-phase-plan](../review-phase-plan/SKILL.md) — plan validation
- [review-phase-code](../review-phase-code/SKILL.md) — post-implementation review
- [go-development](../go-development/SKILL.md) — layers, gates, Factory classes
- [go-test-development](../go-test-development/SKILL.md) — placement, table cases, fixtures
- [conformance-corpus](../conformance-corpus/SKILL.md) — frozen suites and digests

---

## Instructions for Agent

Refine the goal into a formal planning document in the private parent planning tree at
`planning/phase-NN-<kebab-slug>.md`. The Go repository holds code, gates and fixtures only.

### 0. Resolve decisions before drafting

- Specification first. When the parent `planning/specifications/` holds a Specification
  for the phase, read it before anything else. Use its accepted head: the revision of its
  `spec_id` with status `ACCEPTED` that no other `ACCEPTED` revision supersedes. Record its
  `spec_id`, its revision digest and the phase in the plan. The #specify skill gives the command
  for the revision digest over the revision file and its models folder. A new accepted revision
  makes the plan stale, and #plan writes it again. Stop and report when no revision is the head
  or when two are.
  Intersect each formal component's criterion IDs with this phase's IDs. Use all IDs for a
  standalone Specification. Keep empty intersections as context only. For each nonempty set,
  copy or verify the pinned model byte for byte. Map each criterion to its lemma, contract,
  witness, refining step and adapter test. Recheck existing refinements in place. Review any
  changed contract and renew its evidence. Keep decisions in Dafny. Test conversion errors
  and replay the independent traces through both generated Go and the adapter.
  Prefer a total public method with a typed refusal. For a partial method require a proved
  domain check before any call. List the adapter's allowed operations and conversions.
  Adapter rule: every string converted for Dafny goes through one helper that refuses invalid
  UTF-8 with `invalidInput("<field>: invalid UTF-8")` before `UnicodeSeqOfUtf8Bytes`; conversion
  back uses `VerbatimString(false)` and comma-ok type assertions.
  Return idiom: Dafny implementations assign `r := ...` instead of ending with `return ...`;
  contract methods are total with `<M>Pre = true` and return typed result datatypes so generated
  Go keeps `govet` clear.
  Test each required action and invalid inputs. Treat a changed live contract and its
  refinement as one verified implementation change.
  Also stop when a criterion of this phase depends on a `PENDING USER DECISION`.
  Take the head's scope, decisions and
  criteria IDs as given. Each Success Criterion names the criteria IDs it proves. Reopen a
  decision only with new evidence, as a new revision through #specify. A phase with no
  Specification is planned as before.

Read the [glossary](../../../docs/glossary.md), the relevant accepted decisions and the user's recorded choices.
Use established meanings in the plan and its acceptance criteria. If a term has multiple
meanings, use a concrete scenario to establish which meaning affects the required result.

Keep a concise decision record in the plan. Link material choices and their rationale to
affected acceptance criteria and Requirement Cost rows (§2J). Record settled choices
without asking again. Inspect available facts before asking about an unresolved choice that
changes scope, behavior, cost or risk. Mark affected criteria `PENDING USER DECISION` until
the user answers.

When a decision changes the Go shape — a new layer, a new module, a build tag, a cgo
boundary — it is consequential. Name the alternative and its cost. Keep ordinary choices in
the decision record. Propose a separate ADR only for a tradeoff that is hard to reverse and
unclear without its rationale. Do not create an ADR or a glossary hierarchy automatically.

### 1. Structure (mandatory — follows the parent planning template)

1. **Executive Summary**: Problem, Solution, Goal.
1. **Current State Analysis**: Key Files table with Go paths, Constraints, Affected
   Interfaces.
1. **Technical Architecture**: Schemas (Go structs and validation), Interfaces (Go
   interfaces), Logic Flows (Mermaid or ordered text), Design Decisions. A ported area also
   carries the kept-behavior parity inventory (§2K).
1. **Implementation Plan**: numbered TDD-first steps (Actions, Architecture Notes, Planned
   Tests, Success Criteria), sequenced as a small vertical slice first. Include a Step
   Workload Assessment table (§2I).
1. **Integration & Cutover (§2E)**: a mandatory, non-deferrable penultimate step proving a
   real binary run.
1. **Reachability Ledger (§2E)**: a seeded table. #next-steps maintains it. The phase
   cannot close while a row is ⏳.
1. **Falsification Matrix**: for each required outcome, the adversarial cases of the five
   [review-phase-plan Phase 2E](../review-phase-plan/SKILL.md#phase-2e--falsification-matrix-failure-modes)
   categories, each with the planned test that fails when the case breaks the outcome.
1. **Documentation Updates (§3D)**: mandatory final step.
1. **Success Metrics**: quantitative targets. An opt-in reachability metric per
   `enabled`-style field.
1. **Step Manifests**: every step ends with a fenced YAML `step-manifest`
   (`step`, `title`, `agent_role`, `skills`, `portal`, `target_branch`, `depends_on`,
   `acceptance`). Use the same `target_branch: feat/phase-NN` on every step.

   ```yaml
   # step-manifest
   step: 1
   title: Schema and constants
   agent_role: senior-coder
   skills: [go-development, go-tdd-workflow, doc]
   portal: exaix-go
   target_branch: feat/phase-NN
   depends_on: []
   acceptance:
     tests:
       - "absent and null stay distinct in the decoded result"
       - "[regression] each Layer 0 constant accepts and returns its declared type"
     outcomes:
       - "the format guide shows both inputs and the decoder fixture verifies their results"
       - "make check clean"
       - "go test ./internal/schemas/... passes"
   ```

   **`skills:` constraint — Go skills only.** Use a folder name from `.agents/skills/*/SKILL.md`
   for each entry. Examples: `go-development`, `go-tdd-workflow`, `go-test-development`,
   `conformance-corpus`, `commit`, `review-phase-code`, `fix-bug`, `refactor` and `plan`.
   Do not list parent-only runtime skills such as `exaix-development` or `tdd-methodology`;
   they describe TypeScript packages and load no Go guidance.

   For each step that changes a reader-facing contract, include [doc](../doc/SKILL.md) in
   its `skills:` list. Name the reader, where they will find the contract, and the example
   or fixture that will verify it. Use the final documentation step to check the whole guide.

   **Self-check:** run the parent manifest checker from the parent checkout against the
   plan path after drafting. The parent CI runs it across all planning docs. A manifest-less
   step blocks. This repository has no Deno and does not run the checker.

### 2. Core principles

#### A. Security

For each step, verify input validation at the parse boundary and path containment for every
fixture read. Check permission before each side effect. Never log a secret or store one in
plain text.

Go-specific controls:

- No `os`, `net`, `os/exec` or `syscall` in `internal/core/l0`.
- No `import "C"` outside `cmd/exaix_native`.
- Fixture readers reject traversal, absolute paths, symlinks, duplicates, missing files and
  extra files. The conformance reader is the reference implementation.
- A subprocess runs only from `internal/core/l1` or a command tree, through an explicit
  argument vector, never a shell string.
- A containment criterion needs a hostile case that tries to escape the control.

#### B. Traceability & configurability

- Timeouts, thresholds and toggles become named constants with a default and one read site.
  A tunable value that a user changes becomes a field on the config struct in
  `internal/schemas`; the plan names the field, the default and the consumer.
- Every state transition or cross-component call names its `log/slog` record in
  Architecture Notes: the constant name, the level and the field set.
- Record fields use a typed struct, never `map[string]any`.
- Go has no AST event-coverage tool. The mechanized substitutes are `tools/layercheck`
  (import boundaries), `depguard` (layer rules) and `gosec` (via `make lint`). Event
  coverage stays a hand check: a named constant plus a test that asserts the record.

#### C. Durability & atomic changes

Group file modifications into one reviewable unit. A generated artifact — a suite
manifest, an inventory file, a selected generation — is written to a temporary path and
published by atomic rename. A failed regeneration keeps the previous artifact replayable.
Name the recovery path for each write.

#### D. Field specification & consumer tracing

For every new or modified struct, interface or JSON field: state the exact per-component
values and conditions. Name the reading function. Document the end-to-end flow and require
a named test that exercises the complete chain. A field present but never read is dead
data, even when the gate is green.

Each row of a table that defines behavior (a State × Trigger matrix, an exact-values list,
a refusal-reason list) names the planned test that covers it, or one table-driven test
walks the whole table.

#### E. Reachability & integration anchoring (the production-dead guard)

TDD, coverage and grounding all pass on production-dead code. Go makes this easy to miss:
an unused package still builds, vets and tests cleanly. A test-only consumer keeps it
"alive". Guard in the plan:

- **Vertical slice first.** Deliver the smallest complete end-to-end path before adding
  breadth. A necessary prerequisite step needs its own independent test and an explicit
  wiring owner in the Reachability Ledger.
- **Bounded migration exception.** Use expand, migrate and contract only for a broad
  mechanical change that cannot land as independent slices. Record why slices cannot land
  and name the blocking dependencies. Expand with compatible old and new contracts. Move
  callers in bounded, named batches. Contract only after the last caller moves. For each
  stage, name compatibility checks, focused tests and rollback conditions. Keep runtime
  anchors, the ledger and the terminal cutover. Do not use the exception to postpone
  feature wiring.
- **Integration anchor.** Every runtime-claiming step names the call-site
  (`file:Symbol`, for example `cmd/exaix/main.go:main`) and a Go integration test that
  drives it. `go test ./pkg` with only a package-internal caller is not an anchor.
- **No forward-deferral.** "Wired in Step M" requires the concrete wiring in Step M.
- **Terminal cutover (non-deferrable).** The Success Criterion builds and runs the real
  entry point. Example: `go build -o exactl ./cmd/exaix` then `./exactl <fixture>` prints the
  expected line. A `go build ./...` pass, a package-level test or a manifest count is
  INVALID as cutover evidence. An unused package compiles; it does not run.
- **Opt-in proof.** For an `enabled` field: "with field=true, behavior B occurs", tested
  through the REAL config struct, not a gated component alone.
- **Seed the Reachability Ledger** (`Symbol | Added in | Wiring step | Production
  call-site | Status`). A row flips ✅ ONLY in the commit that adds the call-site. A step
  whose row is ⏳ may not carry a `✅ WIRED` label. A deferred item's token names a row.
- Feature too large for one phase? Split so EACH phase delivers a reachable vertical slice.
  A "package now, wire next phase" split needs the package phase's metrics to avoid claiming
  runtime behavior.

#### F. Library and reference research (capability grounding)

A Go module's API and maintenance state drift. Before designing around a package:

- Read the current module documentation with `go doc` and the module's own release notes.
- Record the exact version, licence and source in [dependencies](../../../docs/dependencies.md).
- Compare at least two alternatives and record why the others were rejected. The parser
  decision record is the model.
- Prefer the standard library. A new module is a user decision (§2J).
- Prefer the documented first-class API. A fork, a code copy or an undocumented flag needs
  a written justification and a test that pins the behavior.
- Record observed behavior and the date. Keep official and community sources separate.
- For a parser or format library, record the divergences as cases in
  [parser_cases.json](../../../port/decisions/parser_cases.json) and replay them with `make parsers`.

#### G. Codebase grounding — pre-draft

Run before writing any step's Actions or Notes:

1. **Symbol verification** — locate each existing type, interface and function the plan
   extends. Use `grep -rn "func Name" --include='*.go' .` and `go doc ./<pkg> Symbol`.
   For EXISTS-MATCH, proceed. For EXISTS-MISMATCH, read the real signature and adjust. For
   NOT-FOUND, identify a new symbol or correct the name.
2. **Call-site tracing** — read each claimed call or data flow at its real call site. Check
   parameters, return types, error returns and hidden indirection. Do not claim an option
   reaches a function unless its signature accepts it. For each call the plan adds into an
   existing component, read the callee's refusal and limit branches (mode, scope, size,
   authorization, locks) and state how the new caller meets each. A matching signature is
   not a trace.
3. **Side-effect audit** — `os.Getenv` at request time, package-level mutable state,
   `init()` functions, goroutines, `time.Now`, filesystem writes. Note whether each side
   effect is removed or preserved.
4. **Record what was checked** in a Codebase Grounding Summary within Technical
   Architecture. List symbol results (MATCH/MISMATCH/NOT-FOUND), call sites read and side
   effects with their disposition.

#### H. Observability and boundary verification

Name the exact `log/slog` record for each state-changing or cross-component step so the
test has a target. Verify each claim by hand. Go has no `@visible` tag and no event-AST
checker:

- A record name is a constant in the owning package. A raw string at the call site is a gap.
- A record's fields are a typed struct or explicit key-value pairs with stable names.
- A request-scoped trace or correlation ID is on every record of the operation.
- Plan a test that captures the handler output with `slog.NewJSONHandler` and asserts the
  record name and each field value.
- `tools/layercheck` proves the import boundary. It cannot prove that a record fires.
  Missing handler injection previously left code silent while every gate passed.

For each step, also state the boundary evidence: `make layercheck` for imports, `make lint`
for `gosec` and `depguard`, `make vuln` for a new module.

#### I. Step scope & workload balance

Design steps as separate implementation and validation checkpoints. Keep their workloads
reasonably even. Compare actual complexity and testing effort, not the number of files.

1. **Assess the draft** — add a Step Workload Assessment table within the Implementation
   Plan. For every step, record deliverables, affected layers, dependencies, relative
   effort, testing burden and a balance verdict with reasons. Consider new algorithms,
   fixture migration, security boundaries, production wiring and design uncertainty.
   Explain smaller documentation or final validation steps.
2. **Find overloaded steps** — compare each step with its peers, including Step 1 and the
   final cutover. Several independent behaviors, changes across the whole layer stack, or
   many unrelated test suites can indicate excessive scope. A small path through several
   layers is acceptable when its workload stays bounded.
3. **Split before handoff** — divide an overloaded step into separately numbered steps.
   Give each a title, bounded deliverables, exclusions and explicit dependencies. Each needs
   its own Actions, Architecture Notes, Planned Tests, measurable Success Criteria and
   step-manifest. Preserve every original deliverable and map its criteria and tests to the
   resulting steps. Do not replace a split with sub-bullets or defer the scope decision to
   implementation.
4. **Make each checkpoint testable** — name the `_test.go` files and cases that prove the
   step's criteria, including failure paths. Its focused tests and applicable gates must
   pass without unfinished later work. If an interface needs a prerequisite step, keep it
   small, independently testable and tracked under §2E.
5. **Preserve integration and scope** — keep early production reachability and the final
   cutover evidence. Add capabilities after the first small path. Do not collect all wiring
   at the end. If bounded steps exceed the phase limit, divide the feature into sequential
   phases under §2E instead of merging overloaded steps. State which deliverables belong to
   each phase.
6. **Recheck the result** — reassess workloads after splitting. Synchronize numbering,
   dependencies, manifests and ledger wiring references. Confirm that all deliverables,
   criteria and planned tests remain covered before recommending #review-phase-plan.

#### J. Requirement cost and the standard-library alternative

Before a requirement or user decision becomes steps, ask what runtime code it forces.
Record an alternative for each requirement that adds a runtime package, a generated
artifact, a new module dependency or a tool-specific setting.

1. **Find the simplest shape** that meets the goal with configuration only. Consider an
   existing tool, a build tag, an existing check, a small doc change or the standard
   library.
2. **Write a Requirement Cost table** in Technical Architecture: requirement, runtime code
   it forces, standard-library or configuration-only alternative, what the alternative
   gives up.
3. **Resolve the cost decision.** Reuse an explicit settled user choice and record its
   source. Otherwise, ask the user to keep or drop the costly requirement. If new evidence
   changes the cost, explain that change and ask only for the affected decision. Never drop
   or accept a requirement silently.
4. **A dependency is a lasting cost.** It adds licence review, `make vuln` surface, upgrade
   work and a [dependencies](../../../docs/dependencies.md) row. The alternative that avoids it deserves a hearing.

Example: a format-normalization requirement can sometimes be met by recording the
divergence as a parser case and returning the reference result. That costs one test case and
no new runtime package. The package may still win — but the tradeoff belongs in the plan.

#### K. Kept-behavior parity inventory (port phases)

A Go port keeps the TypeScript implementation's observable behavior unless the plan records
a deliberate divergence. Before drafting steps for a ported area, read the frozen TS
reference at the commit named in Sources and inventory the behaviors, not only the modules.

| TS source (`module:symbol`) | Observable behavior | Go step | Class | Divergence decision |
| --------------------------- | ------------------- | ------- | ----- | ------------------- |
| `packages/request/src/analysis/persistence.ts:saveAnalysis` | writes `<stem>_analysis.json` with camelCase JSON | 13 | redesign | run slot `analysis`; scenario receipt and D-263-17 |
| `packages/ai/src/types.ts:IProviderAssistantReplay` | keeps assistant content, reasoning details and the raw `toolCalls` | 1, 7 | keep | recorded in `compatible_chat_tools.json` |
| `packages/tool-runtime/src/path_security.ts:resolveWithinRoots` | `realPath` and root containment; no link-count/device check | 3, 4 | redesign | Go adds the D-263-15 hard-link and mount checks |

1. **Enumerate behaviors**, not symbols: input → output, persistence path and JSON shape,
   event payloads, environment inputs (names, defaults, parsing), config defaults and reload,
   prompt context, provider request/response and replay fields, error categories, path
   normalization and CLI output. Read the TS source; do not infer from the plan's previous
   citations.
1. **Class each row** `keep`, `redesign`, `omit` or `move` per [factory model](../../../docs/factory-model.md).
1. **Name the evidence.** A `keep` names the recorded reference case or Go test that replays
   the TS output. A `redesign` or `omit` records its Requirement Cost row (§2J) and the user
   decision. A behavior with no row and no decision is a pre-gap.
1. **Plan boundary evidence.** For a behavior that reads process environment or crosses a
   process, daemon, worker or provider boundary, name the executable test at that boundary:
   set/unset parsing plus a built-binary or scenario test where the platform permits. A
   scripted-double-only plan is a pre-gap.
1. **Treat a TS residual as a redesign.** A behavior the Go port deliberately hardens — for
   example hard-link or mount containment that TS `path_security` does not check — is a
   recorded `redesign` with the reason, not a parity gap.
1. **Keep the inventory in the plan.** It cites the frozen reference and recorded cases; it
   is not a Deno or TypeScript step in this repository.
1. **Sources.** Name the frozen TS commit, the modules read and the reference cases. A
   behavior in the inventory without a source path is ungrounded.

### 3. Documentation update protocol (§3D)

The final step updates the applicable documents in this repository:

- [layout](../../../docs/layout.md) for a new tree, layer or import rule.
- [tooling](../../../docs/tooling.md) for a new gate, Make target or pinned tool.
- [dependencies](../../../docs/dependencies.md) for a new module, version, licence or parser decision.
- [style](../../../docs/style.md) for a new local convention.
- [factory model](../../../docs/factory-model.md) for a class or Factory-concept change.
- [inventory README](../../../port/inventory/README.md) for an inventory format or mode change.
- `AGENTS.md` for the skill chain, gates or layout summary.
- `README.md` for a user-visible command or entry point.

Include "documentation updated" in the Planned Tests and stage the edit in the same commit.
Grep the owning file before closing. A doc-only edit never substitutes for a code change.
After editing a file listed above, run `go run ./tools/agentsdoc` (also part of `make check`)
to validate frontmatter and internal links.

### 3E. Conformance and inventory coverage

Does the change touch the parse → schema → layer → command pipeline, a frozen conformance
suite or an inventory row?

- **Conformance** — name the suite ID, reference revision, lockfile and generation digest.
  `make conformance` replays the selected frozen suite. Add a case for a new observable
  behavior. Do not edit a published generation; publish a new one and keep the old suite
  replayable.
- **Inventory** — a ported area is keyed by the frozen repository-relative TypeScript
  module and the exported symbol, and classified keep, redesign, omit or move. `make
  inventory` accepts planned evidence; `make inventory-close` requires verified evidence.
  A new area without a class is a pre-gap.
- **Parsers** — a parser or format change names its cases in
  [parser_cases.json](../../../port/decisions/parser_cases.json) and reproduces them with `make parsers`. A D28-pending
  divergence records the reference outcome and the owner decision.

### 4. Derived best practices

- Phase dependencies listed. Risk L/M/H with justification. `file:Symbol` references.
- Gate evidence: each step names its focused tests and the tier of the [gate tiers](../../../docs/tooling.md#gate-tiers) table
  it runs, plus each of the cross-repository gates in the [commit skill](../commit/SKILL.md) whose
  trigger it meets.
- Convention survey: 5–10 examples in the package before choosing a shape. Divergence noted.
- Claim-to-test mapping: every prose behavioral claim has a named Go test.
- Library grounding (§2F) with version, licence and date.
- Step-manifest convention per step (additive, beside the prose).
- Codebase-ground every claim before writing it (§2G). A port also inventories the frozen
  TS behavior surface (§2K) with a keep/redesign/omit/move class.
- Cross-target impact: `tools/layercheck` evaluates `linux/amd64`, `linux/arm64`,
  `darwin/arm64` and `windows/amd64`. A plan that adds a platform file states which
  targets it changes.

---

## Related

- [AGENTS.md](../../../AGENTS.md) — branches, owner actions, gates and layout
- [docs/layout.md](../../../docs/layout.md) — reserved trees and layer rules
- [docs/tooling.md](../../../docs/tooling.md) — gates, pins and targets
- [docs/factory-model.md](../../../docs/factory-model.md) — keep, redesign, omit, move

## Output format

1. Brief chat summary of the approach and key risks.
1. Path to the new or updated plan in the parent planning tree.
1. Each step includes a fenced step-manifest.
1. Step Workload Assessment table showing balanced scope and justified differences.
1. A Sources block when a library or reference decision was researched (version, licence,
   URL, date).
1. Parent-side validation, run from the parent checkout because this repository has no
   Deno: the manifest checker over the plan path and the parent Markdown lint in
   check-only mode. Never run a formatter with fix mode on a committed plan.
1. Recommend #review-phase-plan.
1. Commit payload — use [commit](../commit/SKILL.md).

### Editing an existing plan doc safely

A plan doc is structured data. Every `### Step N` heading owns a fenced `step-manifest`
block. The parent checker pairs each heading with its block by position. Preserve this
structure when #next-steps writes per-step done-marks or #remediate-plan-gaps edits step
definitions.

Use **targeted text replacement against a unique anchor**. Choose the step heading, a
criterion, a planned-test line or the manifest fence line.

- ❌ Never insert or delete by computed line number (`lines.insert(idx, …)`, `sed -i N
  ...`, any scripted splice). An off-by-one error shifts later fences.
  This previously removed nine `step: N` keys before the checker caught it at commit time.
- ✅ Replace an existing anchor at the insertion point. Replace the final criterion line and
  its following fence as one string. Do not compute an index.
- ✅ Verify structure after every edit. The `step:` count must equal the number of
  `### Step N` headings. The top-level fence count must remain even.

  ```bash
  grep -c '^step: ' <doc>                 # == number of '### Step N' headings
  grep -c '^```' <doc>                    # must be even
  ```

- **Recovery when it goes wrong**: do not hand-repair the fences. Restore the doc from the
  last good commit in the private planning repository with
  `git -C <planning-checkout> checkout <commit> -- <doc>`. Reapply the edit as textual
  replacements and verify again. That is faster and safer than reconstructing lost
  `step: N` lines by hand.
- If the plan-step orchestrator already committed the planning repository, roll that commit
  back first with `git -C <planning-checkout> reset --soft HEAD~1`. Then restore and reapply
  as described in [next-steps](../next-steps/SKILL.md).

## Compiled Caller Witnesses (Directions 1 and 3)

Every Go phase plan that introduces or modifies a cross-package or persistent boundary must attach
executable caller-witness evidence before first review and after every contract edit. Choose one of
two contracts (template in parent `exaix-dev-docs/planning/README.md`):

1. **Direction 1 — Disposable scratch replay (untagged, per step).** Export the clean Go base into a
   sibling scratch directory outside the repo, overlay only the target step and its transitive
   `depends_on` ancestors onto real declarations, implementers, and test doubles (never future
   steps or shadow types), and record: `plan`, `step`, `base_sha`, `plan_revision`,
   `plan_digest`, `overlay_digest`, `closure_steps`, `changed_declarations`,
   `real_caller_contexts`, `expected_files`, `observed_files`, `implementation_line_count`,
   `proof_ratio`, `go_version`, `GOOS/GOARCH`, `CGO_ENABLED`, `commands`, `results`,
   `negative_control` (failing mutation proving the caller breaks when the contract drifts),
   and `behavioral_example` (concrete refusal, screening, data-preservation, or confinement
   check for non-compiler obligations). `overlay_digest` is the SHA-256 of sorted
   `path:sha256(file bytes)` lines with each line newline-terminated and a trailing newline;
   `closure_steps` is the ancestor-only step closure or the stated full committed phase span;
   `proof_ratio` is the formal proof ratio or `N/A — <reason>` when the phase has no formal
   proof surface.
2. **Direction 3 — Committed test-only witness (`*_planwitness_test.go`).** Allowed only in the
   root module with first-line `//go:build planwitness` or a strict target conjunction over
   `{linux, darwin, windows, unix, amd64, arm64}`, validated via `make witness` per
   [docs/tooling.md](../../../docs/tooling.md#witness-gate). Name the finding ID, contract symbol,
   owning implementation step, and removal/replacement condition in the file header; pair every
   non-compiler obligation with a named behavioral example.

Reject empty `expected_files`, observed/expected mismatches, stale `base_sha`/`plan_revision`/
`overlay_digest`, mixed tagged/untagged runs, or future-step declarations.

## Examples

- `#plan Stage 1: add the schema validation boundary in internal/schemas`
- `#plan Stage 2a: port the Layer 0 scan primitives with table-driven cases`
- `#plan Add the conformance reader rejection cases for traversal and symlinks`

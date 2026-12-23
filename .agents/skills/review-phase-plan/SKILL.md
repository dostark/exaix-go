---
name: review-phase-plan
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Review a Go Phase Plan"
description: Find gaps in a Go phase plan before implementation starts.
short_summary: "Find gaps in a Go phase plan before implementation starts."
version: "1.6.3"
topics: ["go", "workflow"]
qwen_skill: review-phase-plan
---

```text
Key points

- PRE-implementation analysis — no Go code exists yet. Make the plan SAFE to implement.

- Read the parent plan, then every Go path it names, and verify assumptions against the
  source. Supplied documents are context — use them.

- **A claim about unreadable code is `⛔ UNVERIFIED`, never a finding.** If the plan depends
  on an uninitialized parent submodule or a missing planning checkout, STOP and record the
  prerequisite as a gap. A review of code you cannot read is guesswork.

- **A Go plan needs the real entry path, not a package list.** Whenever a plan asserts
  runtime behavior, trace the call from `cmd/exaix/main.go:main` (or `cmd/exaix_native`)
  into the named package. A package that compiles and passes its own tests can still have
  no importer. `go build ./...` proves syntax and types, never reachability.

- **The edition stub is a runtime, not a tier label.** Only when a plan claims edition-seam
  or public `sdk/`/`runtime/` changes, verify `editionstub/` and `make stub`. Do not require
  premature nested SDK modules or multi-module edition scaffolding ahead of real consumers.

- **Mandatory Overengineering Check (#attack-overengineering):** Reject unnecessary
  abstractions and ceremony BEFORE coding starts. Flag as `🟡 Feasibility` any step that
  introduces Dafny for simple branching logic, single-implementation interfaces or logger
  wrappers, custom Unix-socket framing instead of `net/http`, custom SQL DDL lexers instead
  of `PRAGMA user_version`, re-implemented Git/wildmatch/JSON-Schema logic, echo-chamber
  containers for trusted daemon work, redundant inner Landlock/qualification layers, dead
  bulk-ported TS vocabulary, `planwitness`/inventory row-closing theater, brittle Markdown
  substring-grep tests, or premature SDK/Team scaffolding. Keep real security boundaries
  intact.

- Classify gaps by severity and write them INTO the plan (appended), plus amendments.

- **Compute the Readiness score on every review (Phase 9A).** The verdict is
  `✅ READY TO IMPLEMENT` only when no 🔴, 🔒 or 🟡 gap is open, `R ≥ 80`, and each part
  reaches 70 % of its maximum. After a remediation round, score the remediated plan text.

- Phase 2 architectural alignment and necessity is MANDATORY for every plan: does it fill
  a real gap or duplicate existing Go infrastructure? Redundancy hides in the NEGATIVE
  SPACE — survey `internal/`, `tools/`, `runtime/`, `sdk/`, `port/decisions/` and
  `port/inventory/` independently by capability before answering "does it exist". Verifying
  the plan's own citations can never reveal what it failed to cite. Flag 🟡 Feasibility or
  recommend cancellation or postponement when the value is already covered.

- **Port-phase TS parity (Phase 2F)**: enumerate the frozen TypeScript behavior surface
  independently and compare it to the plan's §2K inventory. The surface includes environment
  inputs (names, defaults, parsing). A `keep` with no replaying test, or a `redesign`/`omit`
  with no recorded decision, is a gap. A kept behavior that reads process environment or
  crosses a process, daemon, worker or provider boundary needs a planned executable test at
  that boundary, not only a config-struct unit test.
- **Scenario reachability**: a scenario excluded by CI tags or classified `requires_driver` /
  `capability_unported` is not planned coverage unless the plan names a runnable Go test or
  scenario, or records an explicit owner disposition.

- Phase 6 security is mandatory for input, path, secrets, subprocess, cgo and network
  steps. Findings are 🔒 and rank above 🟡.

- Phase 7 traceability and configurability is mandatory for state-change, cross-component,
  new-record, threshold, timeout and opt-in steps. Go has no AST event checker, so a
  missing record is a hand finding. An untyped `map[string]any` payload is a gap. A
  load-bearing component with no named record is 🔵 Conceptual at minimum.

- Phase 8 integration feasibility and reachability is MANDATORY and is the most valuable
  phase in Go: Phase 3 proves symbols resolve, never that a step WIRES them. Verify a
  production call-site plus an integration test for each runtime-claiming step, no
  forward-deferral chains, a non-deferrable cutover, opt-in proof and a seeded Reachability
  Ledger. A runtime criterion with no wiring path is 🔴 Critical.

- Phase 4A step workload balance is MANDATORY: compare implementation effort across steps.
  Flag overloaded steps and propose smaller steps with their own criteria and tests.

- Phase 2D is MANDATORY: plan sufficiency is not runtime completion, and pending code is
  not a defect.

- A blocker cites the exact requirement and the plan evidence. A preference without a
  violated requirement is a suggestion.

- Reviewing more than ~20 files: read in batches of 5–10.

- **Trivial gaps (typos, wrong paths, formatting, a clarifying sentence) and mechanical
  contract fixes are fixed IN-PLACE — no gap entry.** A mechanical contract fix adds a missing
  field, enum value, step ordering, or parameter whose name, type and producer the plan
  already fixes; trace it to existing code first. During a re-review, when at most two
  non-security mechanical wiring or ordering fixes remain with no design ambiguity, apply
  them in-place with diff evidence instead of opening a new gap that drops `V` below its
  floor and halts the pipeline. Only non-trivial or security-boundary gaps get full entries.
  Append an "In-Place Fixes" subsection afterward.

- **A first review reads every step; a re-review reads the remediation diff** (Review
  scope), plus the unchanged text of each authority, persistence or scope boundary that the
  diff changes. The rule version of the first review applies to the whole review cycle.

- Collect every gap that needs an owner decision in one `### Owner Decisions` list.

- Bump the plan version after writing gaps in.

Canonical prompt (short):
"Pre-gap-analyse the Go phase plan <phase>.md in the parent planning tree. Read every Go
file it references and report every ambiguity, missing contract and implementation risk
before we start coding. Write the gaps into the document."

Examples:
- "#review-phase-plan a Go phase plan"
- "#review-phase-plan planning/phase-248-go-port-stage-2a-core-layer-0.md, plus
  internal/core/l0, docs/layout.md and docs/dependencies.md"

Do / Don't

- ✅ Apply the Phase 2 architectural-alignment checklist to EVERY plan before touching
  source — verify it fills a real gap, not duplicate infrastructure.

- ✅ Survey the subsystem INDEPENDENTLY before accepting its problem statement — real
  functions, the reserved trees, the conformance reader, the parser case record, the
  inventory file and same-domain helpers by capability grep.

- ✅ Read every cited Go file — never trust the plan's description.

- ✅ Price each costly requirement against its standard-library or configuration-only
  alternative (Phase 2 requirement-cost check) before adding defenses for it.

- ✅ Check `git submodule status` and the planning checkout FIRST. An uninitialized
  submodule the plan depends on is a blocking prerequisite, not a note.

- ✅ Trace the entry path from `cmd/exaix/main.go:main` into every runtime-claiming symbol.

- ✅ Read the Makefile `stub` target, `editionstub/` and `cmd/exaix_native` before accepting
  an edition claim.

- ✅ Follow every input/output data-flow chain end-to-end.

- ✅ Require a **State × Trigger transition matrix** for any stateful service or multi-goroutine
  lifecycle (every state × `{normal, signal, operator cancel, subsystem error, timeout}`); prose
  logic flow alone is a 🟡 Feasibility gap.

- ✅ Check constructor, struct-field and interface signatures of every new dependency.

- ✅ Verify that an absent value and a null value stay distinct through the parser and the
  schema boundary.

- ✅ Verify exported identifiers have doc comments that start with the identifier.

- ✅ `ls` and `stat` every doc path the §3D step names — a missing path is 🟡 Feasibility,
  not implementation-time discovery.

- ✅ Verify value-specification depth — which value each component emits, not just the set.

- ✅ Survey package conventions before accepting a pattern choice.

- ✅ Trace every prose behavioral claim to a named Go test.

- ✅ Run Phase 2F on every Go port plan: read the frozen TS reference and enumerate its
  behaviors, not only the modules the plan cites.
- ✅ Require a planned built-binary or live test for environment-driven and process-boundary
  behavior, and a runnable Go test/scenario or owner disposition for excluded scenarios.
- ❌ Count a CI-excluded, requires-driver or capability-unported scenario as coverage.

- ✅ Flag a TS behavior the plan omits or silently redesigns. The Go layer and security
  differences are not a reason to drop behavior without a decision.

- ❌ Accept a plan whose §2K inventory is only a module list or only the plan's cited symbols.

- ❌ Treat "the plan says it is out of scope" as evidence without a recorded user decision.

- ✅ Check the decision record, terminology and ADR threshold before calling a plan ready.

- ❌ Require expand/migrate/contract for ordinary feature work.

- ❌ Treat a design preference as a blocker without a cited requirement.

- ✅ Compare every step's workload under Phase 4A and specify concrete splits for overloaded
  steps before implementation.

- ❌ Treat sub-bullets inside one large step as separate acceptance checkpoints.

- ✅ Look for magic numbers and strings that belong in named constants (`mnd` will fail
  them).

- ✅ Classify gaps 🔴/🔒/🟡/🟠/🔵 and include a numbered gap summary table.

- ✅ Run Phase 6 security on input, auth, path, secrets, subprocess and cgo steps.

- ✅ Write all gaps and a Pre-Implementation Actions list into the doc.

- ✅ Grep-verify every action that claims a Go source change. A doc-only edit claiming code
  changed is `⛔ UNVERIFIED`; the grep must find the symbol in production Go.

- ❌ Accept a doc-only edit as resolving a code-change gap. Editing the plan does not create
  the field.

- ✅ Re-read the ACTUAL current text of every section a Resolution names before marking
  ✅ APPLIED. A Resolution is an unverified claim about the edit, not the edit.

- ❌ Mark a 🔴/🔒 ✅ APPLIED when its Resolution defers the decision to
  "before/during implementation" — mark `⏳ DEFERRED-TO-IMPLEMENTATION` and keep the
  verdict `⚠️ GAPS FOUND`.

- ✅ Run Phase 7 on state-change, cross-component, new-record, threshold and opt-in steps —
  check for MISSING observability, not only typing.

- ✅ Run Phase 5 conformance and inventory coverage on parse → schema → layer → command
  steps.

- ✅ Run Phase 8 reachability on every plan: call-site plus integration test per runtime
  step; flag non-terminating deferral chains, ordering inversion, missing cutover, an opt-in
  field with no real-config proof, and a missing Reachability Ledger.

- ✅ Escalate a runtime criterion with no wiring path to 🔴 Critical.

- ❌ Pass a plan as READY TO IMPLEMENT with an open 🔴 reachability gap.

- ❌ Accept "wired in a later step" without the concrete wiring in that step's Actions.

- ❌ Trust `go build ./...` as proof the tree is wired — an unused package still builds.

- ❌ Trust `go vet` or a green `go test ./...` for layering. The compiler allows the
  import; `tools/layercheck` and `depguard` reject it.

- ❌ Trust the compiler to enforce the cgo or Layer 0 I/O rule. `import "C"` and `os` both
  compile. Only `tools/layercheck` fails them.

- ❌ Accept a conformance claim without the suite ID, reference revision and digest.

- ❌ Accept a parser divergence without a case in [parser_cases.json](../../../port/decisions/parser_cases.json).

- ❌ Accept a new module without a `docs/dependencies.md` row, licence and rejection note.

- ❌ Accept an `editionstub`-only build as an edition runtime.

- ❌ Mark a step gap-free without fully specified sources, types and tests.

- ❌ Skip Phase 2 for any plan, even a straightforward one.

- ❌ Satisfy Phase 2 from the plan's cited symbols or problem statement — survey
  independently.

- ❌ Skip Phase 6 on external-data or path steps.

- ❌ Report gaps only in chat.

- ❌ Skip the gap summary table.

- ❌ Ignore backward-compatibility risk on a frozen suite, manifest or inventory file.

- ❌ Assume tests cover a path the planned tests do not name.

- ❌ Accept an unexplained literal threshold or timeout.

- ❌ Register trivial gaps or mechanical contract fixes as full entries — fix in-place and
  note it.

- ❌ Reread the whole plan in a re-review, or apply a check that was added after the first
  review of the cycle.
- ✅ Record a Readiness row in `## Planning Quality` on every review, with the counts behind
  each part.
- ❌ Pass a plan as READY TO IMPLEMENT when `R < 80`, a part is below its floor, or a 🔴,
  🔒 or 🟡 gap is open.

- ❌ Add any Deno or TypeScript work to this repository, or a plan step that needs it.

Related: [plan](../plan/SKILL.md); [remediate-plan-gaps](../remediate-plan-gaps/SKILL.md);
[next-steps](../next-steps/SKILL.md); [review-phase-code](../review-phase-code/SKILL.md);
[commit](../commit/SKILL.md); [go-test-development](../go-test-development/SKILL.md).

Workflow chain: plan → review-phase-plan → remediate-plan-gaps → next-steps →
review-phase-code → commit
```

## See also

- [plan](../plan/SKILL.md) — structure, remediation format
- [remediate-plan-gaps](../remediate-plan-gaps/SKILL.md) — closes these gaps
- [review-phase-code](../review-phase-code/SKILL.md) — post-implementation review
- [go-development](../go-development/SKILL.md) — layers, gates, Factory classes

---

## Instructions for Agent

Pre-implementation gap analysis. Output: (1) chat summary; (2) edits into the parent plan —
gap table, detailed entries, Pre-Implementation Actions list.

**Review passes.** After Phase 1, review in three narrow passes, then score. Each pass reads
the plan again with only its own checklist and records its findings before the next pass
starts. A long single pass dilutes attention: a contract that one phase would catch is
read past while the reviewer checks another. When the session can start subagents, a pass
may run as its own agent with the plan, its checklist and the repository.

1. Integration trace: Phases 2A, 2B, 2C, 3 and 8.
1. Failure modes: Phase 2E.
1. TS parity: Phase 2F.
1. Security: Phase 6.
1. Then Phases 2, 2D, 4, 4A, 5 and 7, the Phase 9 classification and the Phase 9A score.

**Review scope.** Read the earlier Pre-Gap sections and remediation records first.

- **First review**: the plan has no earlier Pre-Gap section, or its design changed after the
  last one. Run every pass on every step. Write a `### Review Coverage` table into the review:
  one row per step, one column per pass, and in each cell the seams and call paths you traced.
  Score only when every cell is filled. When the session can start subagents, run the passes
  in parallel.
- **Re-review**: the plan status is `RE_REVIEW_REQUIRED`. Verify each Resolution in the text
  (Phase 10 verification rules). Then run every pass on the remediation diff
  (`git -C <planning-checkout> diff <commit of the last review> -- <plan>`) and on every
  symbol, carrier and step that the diff adds or changes. Trace each producer in the
  remediation's New contracts table to existing code. Read each step that the record lists as
  new in full, as in a first review. Do not reread the unchanged text in full, except for the
  boundary pass.
- **Boundary pass**: when the diff changes an authority, persistence or scope boundary (a
  permission, classification or path rule; a write or stored state; added scope), also run the
  security pass on the unchanged text of that boundary. Read every step, decision and Exact
  values row that names the changed component, and its call path from producer to consumer.
  List the boundary and the sections you read in the review. A changed caller can break the
  security reasoning of text that did not change.
- A gap that you find in unchanged text during a re-review is a miss of an earlier review.
  Register it with its real severity and add `Missed by: <pass and phase>` to its Finding, so
  that the retro patches the check that missed it.

**Rule version.** The first review of a cycle writes the version and commit of this skill in
its evidence line: `Rules: review-phase-plan <version> at <commit>`. Later reviews of the same
plan apply that version; read it with `git show <commit>:.agents/skills/review-phase-plan/SKILL.md`.
A check that was added later applies from the next phase. When the owner asks to apply it
now, run it once as its own pass and register all of its gaps in that round.

### Phase 1 — Ingest

Read the whole plan: version, status, goals, metrics, every step and sub-section, every Go
path, symbol, field and constant. Read supplied documents as ground truth; note conflicts.

**Readability gate (run before anything else).** From the repository and the parent
checkout, run:

```bash
git submodule status
git -C <planning-checkout> status --short
go version && go env GOTOOLCHAIN
```

- **Initialized and readable** → proceed.
- **Uninitialized or missing** (`-<sha>` prefix, empty directory, no checkout) → this is a
  blocking prerequisite. Either get it initialized (it needs repository access, so ask),
  or continue with a hard rule: every finding, resolution and action touching that tree is
  `⛔ UNVERIFIED`, and do NOT adjudicate the design question it underpins. Record the
  prerequisite as a 🔴 gap of its own.
- **Toolchain mismatch** → a plan that requires a Go version other than the pinned 1.27.5
  is a 🟡 Feasibility gap. Read `go.mod` and the workflow pin.

Why this gate exists: a review that assesses a mechanism while its source is unreadable
produces confident, wrong verdicts. Findings about _presence_ (paths, names) look verified
because the plan supplied them. Findings about _mechanism_ silently become assumptions.
Treat "I cannot read the subsystem" as the first finding, not a caveat.

**Edition-runtime gate (only when the plan asserts edition-gated behavior).** Read the
build, not the tier map:

```bash
grep -n "^stub:\|^build:\|TARGETS" Makefile
find editionstub cmd/exaix_native -name '*.go' | sort
grep -rn "go:build" --include='*.go' .
make stub
```

A capability table or a tier enum proves only that a tier _ranks high enough_. It never
proves that the artifact shipping the feature exists, builds or can import the seam the plan
reuses. The stub must build and print `edition stub ok`. `make build` cross-compiles four
targets; a plan that adds a platform-specific file must say which targets change. If the
edition entry point is a placeholder, its runtime criteria are unsatisfiable no matter how
correct the mapping is.

**Conformance-claim gate (only when the plan asserts replay).** Read the plan's suite ID,
generation digest, reference revision and lockfile. Run `make conformance` when the suite
exists. A claimed replay with no digest, or an edited published generation, is 🔴 Critical:
the corpus is immutable by contract.

### Phase 2 — Architectural Alignment & Necessity Check

BEFORE verifying source. Failure → 🟡 Feasibility, or recommend cancellation.

1. **Independently survey the repository first** — never answer "does it already exist"
   from the plan or memory. Map where the capability would ALREADY be represented: the
   reserved trees (`internal/leaf`, `internal/schemas`, `internal/core/l0`,
   `internal/core/l1`), `internal/platform`, `runtime/`, `sdk/`, `parsers/`, `tools/` and
   `cmd/`. Grep by capability (`*parse*`, `*validat*`, `*normal*`, `*digest*`, `*layer*`,
   `*inventory*`), including built-but-dormant code. **Redundancy lives in the negative
   space** — the components the plan never cites.
2. **Map each claimed improvement to existing Go infrastructure** — does it exist already?
   Can it reach the goal with a minimal change (a new schema field, a validator rule, a
   layer rule, a parser case) without a new package? Document as a table.
3. **Devil's advocate** per new concept: what does it buy that a simpler shape cannot? Is
   this a real runtime problem or author discipline, where a doc or test is cheaper? Who
   races or conflicts in a local-first, single-user system? Can an operator with filesystem
   access bypass it, and what boundary does it really provide?
4. **Architectural drift**: does it align with file-driven, artifact-centric, local-first,
   single-user, human-governed behavior? Does it bypass the layer contract or the cgo
   boundary? Does it behave identically on all four supported targets?
5. **Complexity-to-value ratio**: implementation surface versus how often it is exercised.
   A poor ratio → 🟡 plus a simpler alternative or postponement. A "should not proceed"
   conclusion → 🟡 Feasibility with `Resolution: "Recommend cancellation — see Phase 2
   findings"`, written into the doc.
6. **Requirement-cost check** (plan §2J): for each requirement or user decision that forces
   a runtime package, generated artifact, new module or tool setting, confirm the plan
   records the standard-library or configuration-only alternative and what it gives up.
   Missing → 🟡 Feasibility, Resolution "ask the user to keep or drop the requirement". A
   security gap whose only fix adds another defense layer gets two options: the defense, and
   narrowing or dropping the requirement that creates the attack surface.
7. **Delivery-vehicle check** (mandatory when the plan gates on an edition, a feature field
   or an optional package): name the exact binary and command that will exercise the new
   behavior, and prove the binary can reach the code. "The edition enables it" is not an
   answer. Identify the entry point (`cmd/exaix/main.go:main`,
   `runtime.Bootstrap.Run`, `cmd/exaix_native`) and the selector, then confirm the entry
   point is a real runtime rather than a placeholder. If no artifact exists, every runtime
   Success Criterion in the plan is 🔴 Critical.

### Phase 2A — Interface Verification (codebase-level)

Verify every Go type, interface, function and schema field the plan creates or extends:

1. Catalogue create/extend references and locate each one with
   `grep -rn "<Symbol>" --include='*.go' .` plus `go doc ./<pkg> <Symbol>`. Classify:
   🟢 EXISTS-MATCH; 🟡 EXISTS-MISMATCH (real signature → gap); 🔴 NOT-FOUND-NEW (expected);
   🔴 NOT-FOUND-EXTEND (says "extend" but the symbol does not exist → Critical); ⚪
   NOT-FOUND-DELETED (expected).
1. Check placement: a shared contract belongs in `internal/schemas`; a leaf primitive in
   `internal/leaf`; platform reads in `internal/core/l1`. A type in the wrong tree is a
   🟡 Feasibility gap naming the correct tree.
1. Check the export boundary: a symbol consumed outside its package is exported and has a
   doc comment that starts with its name. An `internal/` symbol consumed from `cmd/` is
   legal only inside this module; a cross-module consumer needs a public package.
1. `ls` and `stat` every §3D doc path — a missing path is 🟡 Feasibility naming the real
   file. Grep `docs/*.md` and `AGENTS.md` for the nearest section. A hedged "(or the
   tooling guide)" is undecided, not resolved.

Rationale: "extend IModelOptions" for a symbol that does not exist is invisible to Phase 3,
which reads only the files the plan names.

### Phase 2B — Call-Site Tracing (codebase-level)

For every function, method or call chain the plan claims to modify or rely on, read the
actual call site. Extract behavioral claims ("X calls Y with Z", "Parse takes options",
"the reader rejects extra files"), read each and classify: 🟢 CLAIM-MATCHES; 🟡
CLAIM-OMISSION (unmentioned behavior such as environment reads or caching); 🔴
CLAIM-CONTRADICTS (the plan is wrong about a core dependency → revision); ⚪
CLAIM-AMBIGUOUS. Trace injection chains: read the signature plus every construction site;
verify field order, types, optionality and error returns. Phase 3 proves files and symbols
exist; 2B proves the code WORKS THE WAY the plan thinks.

Go adds three checks:

- **Interface satisfaction** — a struct claimed to implement an interface compiles or does
  not. Name the interface, the method set and the assignment site.
- **`context.Context`** — a cancellable call takes `ctx` as its first parameter. A plan that
  adds a timeout without a context is a CLAIM-OMISSION.
- **Error contract** — a caller that must inspect an error needs `%w` wrapping. A plan that
  adds a sentinel error without `errors.Is` at the consumer is incomplete.
- **Refusal branches** — for every call the plan adds into an existing component, read the
  callee's refusal and limit branches: mode or scope checks, size bounds, authorization,
  locks, and the frame or response limits on the path. Name each one and how the new caller
  meets it. A matching signature is not a trace. A planned test double that skips one of
  these checks hides it: that is a CLAIM-OMISSION.
- **Comparison sources and symmetry** — for every validation or refusal branch the plan adds
  or relies on, name the independent source of each compared side; reject a check that
  compares a value with itself or a copy of itself (for example a stored grant field compared
  with the same stored field instead of current config). For each encoder/decoder or
  client/server pair, compare bounds, defaults and refusal sets symmetrically. For every
  timeout, dial or deadline the plan relies on, name its context or deadline source and show
  it derives from the operation contract.

Configuration claims need the same trace. For every config field or block the plan says
reaches a component, name the schema field, the constructor or factory that passes it and
the consumer that reads it. Grep each one. Require a planned test that sets a non-default
value through the real constructor and observes the effect. A field that is set and never
read is dead.

### Phase 2C — Side-Effect Audit (codebase-level)

Scan each touched function for:

- `os.Getenv` and friends. A request-time read is a gap; a boot-time read into a struct
  field is acceptable when documented.
- `init()` functions and package-level mutable state. Timeliness: boot, not lazy.
- Goroutines and shared state without synchronization.
- `time.Now` used for logic rather than a stamp. An uninjected clock blocks deterministic
  tests.
- Filesystem writes: temporary file plus atomic rename, or a plain write. A half-written
  manifest is a durability gap.
- `os/exec` and `syscall`. Allowed only in `internal/core/l1` or a command tree.
- `import "C"`. Allowed only under `cmd/exaix_native`.

Classify: 🟢 ACCEPTABLE (boot-scoped and documented); 🟡 UNMENTIONED (the model is
incomplete); 🔴 RETAINED (the plan replaces X but leaves a side effect unhandled); 🔴
VESTIGIAL (a helper that exists only to mutate state before a constructor — a bypass). A
plan-proposed new impure pattern: boot-time or request-time? Lifecycle? Concurrent access?

### Phase 2D — Plan sufficiency, decisions and migrations

Run this on every plan. It decides whether the plan is ready to implement, not whether the
feature already works.

1. **Decision record** — verify the plan carries the accepted terms, the recorded decisions
   and the selective ADR threshold. A term the plan redefines without evidence is a
   blocker; a reversible label choice is not.
1. **Migration form** — expand/migrate/contract belongs to a broad migration with mixed
   callers. Reject it for ordinary feature work. When a migration is real, verify
   compatibility and dependency edges, per-batch tests, rollback conditions and final
   contraction evidence. A migrate batch that depends on an unlisted batch is a blocker.
   Contracting while an old caller remains is a blocker.
1. **Fixture and artifact compatibility** — a schema or JSON change states whether existing
   frozen suites still decode, whether a field is optional, and whether a published
   generation is replaced or kept. An edited published generation is 🔴 Critical.
1. **Inventory class** — a ported area has a class (keep, redesign, omit, move) and its
   class-specific evidence. A missing class is 🟡 Feasibility.
1. **Sufficiency, not status** — check that decisions, contracts, dependency edges and
   planned verification are sufficient for implementation. Pending code alone is not a
   planning defect. Do not demand implemented behavior from a pre-implementation plan.
1. **Evidence rule** — a blocker cites the exact requirement and the plan location that
   fails it. An unsupported design preference is a suggestion. A missing contract is a cited
   blocker.

### Phase 2E — Falsification Matrix (failure modes)

Run on every plan. The plan's `## Falsification Matrix` section lists each required outcome
(the Goal and every runtime Success Criterion) with the adversarial cases that would break
it. Verify the rows and add the missing ones. For each outcome, check every category:

1. **Partial failure and retry** — a later write, commit or publish fails after an earlier
   one succeeded. State what the retry produces. A write-once or immutable artifact that
   comes from a non-deterministic source (model output, the clock, a random ID) is reused or
   regenerated by a stated rule.
1. **Identity and keys** — a reused name, a colliding ID, a renamed or replaced file. Each
   stored state names its key, and the key is the identity that admits or owns the entity.
1. **Every mode through the real component** — each value of a mode or opt-in setting,
   against the real collaborator (the configured provider, store or binary), not a scripted
   double.
1. **Hostile input and output** — oversized, malformed or non-UTF-8 input; model or user
   text that is printed to a terminal or a log (control and bidirectional characters).
1. **Repetition and concurrency** — the same action twice, two actors at once, a stale
   request after a state change.

Each row names the planned test that fails when the case breaks the outcome. A row with no
planned test is a 🟡 Feasibility gap when the behavior is undecided and a 🟠 Testing gap when
only the test is missing. A category that does not apply to an outcome says why in one line.
Every named test in the matrix resolves to an existing test or a Planned Tests entry whose
description covers that row's adversarial case. Score one cell for each required outcome ×
applicable Phase 2E category. A cell is covered only when the row quotes the Planned Tests
sentence that names the concrete adversarial input and the asserted outcome; a shared or
generic test name that does not name the case, or a row whose test plans no assertion for the
case, is an uncovered cell and an 🟠 Testing gap. #review-phase-code Phase 1b runs the same
matrix against the code.

### Phase 2F — TS Parity Audit (port phases)

For a Go port, the TypeScript implementation at the frozen reference commit is the behavior
source. Verify the plan's §2K inventory independently; do not trust the plan's citation list.

1. **Read the frozen TS commit** named in Sources. Enumerate the observable behavior surface
   of the ported area: input → output, persistence path and JSON shape, event payloads,
   environment inputs (names, defaults, parsing), config defaults and reload, prompt context,
   provider request/response and replay fields, error categories, path normalization and CLI
   output.
1. **Classify and compare.** For each behavior, assign `keep`, `redesign`, `omit` or `move`
   and compare with the plan's §2K row and Go step.
1. **Flag parity gaps.** A `keep` with no named recorded case or Go test; a `redesign` or
   `omit` with no Requirement Cost row and user decision; a behavior with no row at all; a
   row that cites a TS module but not a behavior; an environment or process-boundary behavior
   with no planned executable test at that boundary.
1. **Parser/serializer redesign construct matrix.** For a `redesign` that reimplements a
   pinned parser or serializer subset (for example a bounded `@std/yaml` frontmatter parser),
   require a construct matrix over scalars, quoting/escapes, flow keys and separators, block
   chomping/indentation indicators, timestamps/year range, document markers,
   duplicate/multi-document refusal and empty collections. Each construct names the pinned
   reference result and a planned test; each difference is an explicit divergence row with a
   named test and a [parser_cases.json](../../../port/decisions/parser_cases.json) case before
   `READY_FOR_IMPLEMENTATION`.
   A parity claim without this matrix is an 🟠 Testing gap; a missing recorded divergence
   decision is 🟡 Feasibility; do not accept a divergence recorded only during implementation.
1. **Distinguish the categories.** A TS residual that the Go port deliberately hardens is a
   recorded `redesign`, not a parity gap. A Go-only architecture gap (wiring, type, error
   kind) is handled by the Go grounding and reachability phases, not this one.
1. **Do not require TS structure.** The audit is behavioral parity with recorded
   divergences. The Go layers, RE2, portal-relative paths and hard-link checks are
   deliberate redesigns.

```markdown
## Falsification Matrix

| Required outcome | Category | Adversarial case | Planned test |
| ---------------- | -------- | ---------------- | ------------ |
```

### Phase 3 — Source Verification (exhaustive file-by-file)

Read every referenced Go file and verify symbols and signatures. Trace each data flow
(origin, consumer, undefined risk). Check construction contracts at every call site. Audit
schema compatibility: an optional field decodes as its zero value or a pointer, existing
fixtures still parse, and a migration exists when required. Audit algorithm completeness
(fully specified sort, cap and comparison; named constants). Verify one authoritative
definition per concept, imported rather than copied. Verify value-specification depth
(per-component values, not just the set). Survey package conventions (5–10 examples;
divergence → gap). Trace each prose behavioral claim to a named Planned Test.

Go-specific checks:

- Absent versus null stays distinct through parser and schema.
- Integers above 2^53 and dates keep their reference behavior, or the divergence is a
  recorded D28-pending case.
- Error categories are stable and comparable. A caller compares with `errors.Is` or a
  typed error, not a string.
- Exported identifiers have doc comments; `revive` fails a missing one.
- A loop that can be quadratic names its input bound, or the plan records the accepted cost.
- A cross-target file uses build tags correctly and `tools/layercheck` sees it.
- String encoding: every string entering a schema, encoder, decoder or parser boundary rejects
  invalid UTF-8 and names a rejection test. Do not treat `encoding/json` output or `range` over
  a string as validation: `json.Marshal` replaces invalid bytes with U+FFFD, and ranging a
  string yields U+FFFD for invalid input.

### Phase 4 — Standards Compliance

Every step has Actions / Architecture Notes / Planned Tests / Success Criteria. A missing
subsection is a gap, with severity by which one. No h2 "blank containers" — every h2 has
content at its own level before `###` (🟠 Conceptual, especially Executive Summary, Current
State Analysis, Technical Architecture and Security Constraints; write content, do not
remove sub-sections). Test coverage is specified: named unit and integration cases, edge
cases and error paths. A §3D doc step exists for each interface, schema or command change.
Export paths are named. Missing constants are flagged. Documented sets: when a step updates a
reference table or command list, anchor it to the code declaration for the full set
(constants, union or switch, CLI registration) and compare every member, not only new values.
Production wrapper: a planned test for a production wrapper, decorator or seam drives the
production implementation, not a test-local facsimile, and covers each wrapped success path,
each error-discard path and state retained across a failure.

Check the step-manifest on every step: `step`, `title`, `agent_role`, `skills`, `portal`,
`target_branch`, `depends_on`, `acceptance`. `skills:` lists `.agents/skills` folders only.
`target_branch` is the same `feat/phase-NN` on every step. A parent-only skill name is a
gap: it loads no Go guidance.

Gate evidence must be named per step: the focused `go test ./path/...` and `make check`,
plus each of the cross-repository gates in the [commit skill](../commit/SKILL.md) whose trigger the step meets.
When a step gives a focused `-run` regex (or other test selector), expand every Planned Test
name in that step against the selector; an unmatched planned test is a gap or is added to the
selector.

### Phase 4A — Step Scope & Workload Balance

Compare all steps before implementation. Distribute work reasonably evenly so each step has
a bounded review and validation checkpoint.

1. **Workload inventory** — write a Step Workload Assessment table into the review. Include
   each step's deliverables, affected layers, dependencies, relative effort, testing burden
   and balance verdict with reasons. Assess algorithm complexity, fixture migration,
   compatibility, security, wiring and unresolved decisions. File counts and prose length
   alone do not measure effort. Documentation and final validation steps can be smaller;
   explain justified differences.
1. **Overload detection** — flag a step that carries substantially more implementation or
   validation work than its peers. Check for several independent capabilities, a
   leaf-to-command change in one step, or criteria requiring many unrelated test suites.
   Check Step 1 and the cutover step explicitly. A vertical path can still be small.
1. **Concrete split** — register overload as a non-trivial 🟡 Feasibility gap. Its
   Resolution proposes replacement steps with titles, bounded deliverables, dependencies and
   explicit exclusions. Each replacement gets its own Actions, Architecture Notes, Planned
   Tests and measurable Success Criteria. Map every original action, criterion and test to a
   replacement so nothing is lost or added. Sub-bullets or a promise to split later do not
   resolve the gap.
1. **Independent checkpoints** — each replacement passes its focused tests and applicable
   gates without an unimplemented later dependency. Name the `_test.go` files, cases and the
   criteria they prove. Record a temporary production-dead package in the Reachability
   Ledger with a concrete wiring step. Missing replacement tests are 🟠 Testing gaps.
1. **Reachability and scope** — preserve Phase 8 with the smallest complete production
   path, then add breadth. Do not pack the whole feature into one step to satisfy
   vertical-slice ordering. Do not move all wiring to the final cutover. Keep the original
   phase scope and required end-to-end evidence.
1. **Closure verification** — require the split before `✅ READY TO IMPLEMENT`. Re-read the
   revised steps, dependency references, manifests and Reachability Ledger. Reassess their
   workload and verify criteria and test coverage. Until the concrete split is applied, keep
   `⚠️ GAPS FOUND`.

### Phase 5 — Conformance and Inventory Coverage

For every step affecting the parse → schema → layer → command pipeline:

- Does the change need a new or updated suite under `testdata/conformance`?
- Does it change the reader, the digest, the reference revision or the case set?
- Does a ported area need an inventory row and a class?
- Does a parser or format change need a case in [parser_cases.json](../../../port/decisions/parser_cases.json)?

A behavior change with no conformance or parser case is 🟠 Testing. A published generation
edit is 🔴 Critical. `make inventory` accepts planned evidence; `make inventory-close`
requires verified evidence. A plan that claims closure on planned evidence is 🟡. A `keep`
behavior in the §2K inventory needs a recorded case or a Go test; a `keep` with neither is
🟠 Testing. A new bounded parser/serializer redesign needs its construct matrix and
divergence cases (Phase 2F), not only the shared parser-version cases.
- **Live and scenario coverage:** a scenario excluded by CI tags, or classified
  `requires_driver` or `capability_unported`, does not count as coverage. Require a runnable
  Go scenario or test, or record the owner disposition in the plan.

### Phase 6 — Security Feasibility

Per step touching input, filesystem, auth, secrets, network, subprocess, cgo or shared
state, apply the checklist. Findings are 🔒 and triage above 🟡.

1. Input validation at the parse boundary. Untrusted bytes become a typed value before use.
1. Path containment for every fixture read: reject traversal, absolute paths, symlinks,
   duplicates, missing files and extra files.
1. Permission check before each side effect.
1. Secrets never logged. `slog` fields do not carry a token, key or credential.
1. Subprocesses use an explicit argument vector and no shell string. Allowed only in
   `internal/core/l1` or a command tree.
1. `import "C"` only under `cmd/exaix_native`. No `os`, `net`, `os/exec` or `syscall` in
   `internal/core/l0`.
1. A containment criterion needs a hostile test that tries to escape it.
1. `gosec` runs through `make lint`; a suppression needs a comment with a reason.
1. Error messages returned to a user contain no absolute host path unless the design says so.
1. Every read of a peer- or operator-selected path requires a named byte bound, a timeout or
   context, a regular-file check and an open that cannot block after that check
   (non-blocking flags or a rooted handle); the planned test covers oversized or non-regular
   input and a stat/open swap race.
1. Authentication and authorization identity carries explicit presence: an unset peer identity
   must be distinguishable from a legitimate zero UID or role, and the unset case fails closed
   with a planned test. A zero-value owner UID is not authorization.
1. Configured roots that are independently configurable must refuse overlap at startup (for
   example Requests versus Active/Archive). Name mount-dependent `SameFile`/device-inode
   identity limits, crash windows between archive link and Active removal, and remove-by-name
   same-UID replacement races as accepted residuals or add recovery.

### Phase 7 — Traceability & Configurability

Per new-behavior step:

- **Coverage, not typing**: a state change or cross-component call the Actions describe with
  NO named `log/slog` record is a gap. Do not only type-check records the plan mentions.
- **Record shape**: the name is a package constant; the fields are typed or explicitly named
  key-value pairs. `map[string]any` payload and raw string names are gaps.
- **Correlation**: a request-scoped ID appears on every record of the operation. Without it,
  records cannot be joined.
- **A load-bearing component** (parse → schema → layer → command critical path, or
  security-sensitive) with no record and no explicit "no record needed" decision is 🔵
  Conceptual at minimum. On a security boundary it is 🔒.
- Configurability: a tunable value is a named constant with a default and one read site, or
  a schema field with a documented default. It has an enable/disable path and a validation
  test. An unexplained literal is a gap (`mnd` fails it).
- **Mechanized cross-check on the module the step extends** — `make layercheck` for the
  import boundary and `make lint` for `depguard` and `gosec`. Go has no AST event checker;
  a record claim is verified by reading the code and the planned test.
- **Normative tables** — each row of a table that defines behavior (a State × Trigger
  matrix, an exact-values list, a refusal-reason list) names the planned test that covers
  it, or one table-driven test walks the whole table. A row with no test is a 🟠 Testing gap.

### Phase 8 — Integration Feasibility & Reachability

The most expensive gap: components buildable and testable but never wired into a live path.
Run on every plan. Default 🟡 Feasibility; **🔴 Critical when a step's runtime criteria have
no wiring path anywhere**.

1. **Reachability anchor** — every runtime-claiming step names (a) the call-site
   (`file:Symbol`, for example `cmd/exaix/main.go:main`) and (b) a Go integration test
   driving it. A package-internal caller alone is a gap: the test is the only caller.
1. **Forward-deferral audit** — every "consumed by Step M" must have the concrete wiring in
   M's Actions. Flag dangling pointers, deferral to "follow-ups" or "future phases", and a
   chain whose LAST step still defers.
1. **Dependency-inversion check** — Step N consuming something Step N+k builds needs
   re-sequencing, or a stub that a later step replaces.
1. **Terminal cutover** — a non-deferrable "Integration & cutover" step whose criterion is
   an end-to-end binary run. Absence is a gap. `make build` alone is not a cutover.
1. **Opt-in proof** — every `enabled` field has "with field=true, behavior B" plus a test
   that sets the REAL config struct. A unit test of the gated component does not count.
1. **Vertical-slice ordering** — reject horizontal layers ("all schemas, then all core, then
   wire last"). Require the smallest complete path first, then breadth. Apply Phase 4A so
   this does not force the whole feature into one overloaded step.
1. **Reachability Ledger seeded** — the `## Reachability Ledger` section exists, even
   empty. Absence is 🔵 Conceptual; seed it.

Also check the cross-target claim: a runtime criterion that only holds on one host is not
proven by `make check` alone. `tools/layercheck` evaluates four target contexts; say which
is required.

### Phase 9 — Gap Classification

| Symbol         | Meaning                                                               |
| -------------- | --------------------------------------------------------------------- |
| 🔴 Critical    | Blocks implementation — contradictory plan or missing required symbol |
| 🔒 Security    | Control unspecified or missing (OWASP)                                |
| 🟡 Feasibility | Risky assumption or unspecified algorithm — needs a decision          |
| 🟠 Testing     | Missing or under-specified test                                       |
| 🔵 Conceptual  | Minor ambiguity or style — low risk, clarify                          |

Reachability → 🟡 by default, 🔴 when a runtime criterion has no wiring path. A port parity
gap (a `keep` with no replaying test, or a `redesign`/`omit` with no recorded decision) is
🟡 Feasibility; a kept behavior that crosses a security boundary is 🔒 or 🔴. An open 🔴
blocks `✅ READY TO IMPLEMENT`. A Resolution that defers the decision to implementation time
("choose (a) or (b)", "to be defined") does NOT close a 🔴/🔒 — mark the action
`⏳ DEFERRED-TO-IMPLEMENTATION`, keep `⚠️ GAPS FOUND` until the decision is made in text, or
down-weight the severity with a reason.

**Owner decisions.** List every gap whose Resolution needs an owner decision (scope, a
`keep`/`omit` choice, the cost of a requirement) in one `### Owner Decisions` list in the
review, each with its options and their cost. #remediate-plan-gaps asks them in one batch.

Build the gap summary table before the detailed entries.

### Phase 9A — Readiness Score

Compute the Readiness score `R` on every review, after Phase 9 and before Phase 10. Score
the current plan text. A remediation report that says a gap is closed does not count until
the plan contains the change. #remediate-plan-gaps never computes the score. The rationale
and the calibration are in the planning quality metric note (`exaix-dev-docs/dev/Exaix_Phase_Planning_Quality_Metric.md`, parent checkout).

Severity weights `w`: 🔴 5, 🔒 5, 🟡 3, 🟠 2, 🔵 1.

| Part                  | Max | Sub-metric         | Rule                                                                                                                                                                                                                  |
| --------------------- | --- | ------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| S — Structure         | 8   | Required sections  | Fraction present of: Decision record, Scope, Exact values or Interfaces, Codebase Grounding, Requirement Cost, Implementation Plan, Step Workload, Reachability Ledger, Falsification Matrix, Risks, Success Metrics, Sources. |
|                       | 12  | Step anatomy       | Fraction of steps with Goal, Dependencies, Actions, Planned Tests, Success Criteria and a valid step-manifest. A step that changes user-facing behavior also needs a Reader contract.                                  |
| T — Traceability      | 8   | Criteria to tests  | Fraction of step success criteria that a named planned test covers.                                                                                                                                                   |
|                       | 4   | Sourced decisions  | Fraction of decisions with a Source and the Steps that apply them.                                                                                                                                                    |
|                       | 8   | Reachability       | Fraction of new production symbols with a ledger row that names a wiring step and a call site.                                                                                                                        |
| G — Grounding         | 12  | Codebase grounding | 12, minus 4 for each unresolved `EXISTS-MISMATCH` or `NOT-FOUND-EXTEND` verdict, minus 2 for each cited path that does not resolve. The minimum is 0.                                                                  |
|                       | 8   | Requirement cost   | Fraction of new requirements, tools and dependencies with a Requirement Cost row that includes the configuration-only alternative.                                                                                    |
| F — Falsification     | 15  | Failure modes      | Fraction of required outcome × applicable Phase 2E category cells whose Falsification Matrix row names a planned test whose Planned Tests description states the concrete adversarial input and asserted outcome; a shared or generic test name without the case covers no cell. |
| V — Remediation state | 12  | Open gaps          | `12 − min(12, 3 × Σ w)` over the gaps that are open.                                                                                                                                                                  |
|                       | 8   | Resolution quality | Fraction of resolved gaps whose Resolution names the changed step, decision or test, and whose change you found in the plan text. A deferred decision counts as open. An owner item counts as resolved only when the owner answered or the item names its owning phase. |
|                       | 5   | No new gaps        | 5, minus 2 for each gap that the last remediation edits introduced. The minimum is 0.                                                                                                                                  |

A fraction with an empty denominator gets the full points. On the first review, no gap is
resolved and no remediation edit exists: Resolution quality is 8 and No new gaps is 5.
Write the counts behind each part (for example `9/11` steps) so that a later review can
count again.

**Decision rule.** The verdict is `✅ READY TO IMPLEMENT` only when all three conditions are true:

1. No 🔴, 🔒 or 🟡 gap is open. No score overrides this rule.
1. `R ≥ 80`.
1. Each part reaches 70 % of its maximum: `S ≥ 14`, `T ≥ 14`, `G ≥ 14`, `F ≥ 11`, `V ≥ 18`.

Otherwise the verdict is `⚠️ GAPS FOUND`. Register floor gaps only when rule 1 holds: no 🔴,
🔒 or 🟡 gap is open. While one is open, a part below its floor rises when the gap closes, so
name the part in the Below floor column only. A floor gap is one 🟡 gap per part below its
floor that names the sub-metrics to raise, lowest first. It is not counted in `Σ w`.

**Record.** Keep one `## Planning Quality` section directly after `## Success Metrics`.
Append one row for each review. Do not change earlier rows. The first-round density is
`W₁ / N`: the weighted gap total of the first review divided by the step count. It is an
indicator and is not part of `R`.

```markdown
## Planning Quality

| Review | Version | R | S | T | G | F | V | Open 🔴/🔒/🟡/🟠/🔵 | Below floor | First-round density | Verdict |
| ------ | ------- | - | - | - | - | - | - | ------------------- | ----------- | ------------------- | ------- |
```

A plan whose table predates the F part adds the column and writes `—` in its earlier rows.

#review-phase-code appends the Outcome row to the same section when the phase is complete.

### Phase 10 — Apply In-Place Fixes and Write Gaps

1. Fix trivial gaps and mechanical contract fixes in-place first; list them under
   `### In-Place Fixes`. A mechanical contract fix names the existing producer that you
   traced. A fix that needs a choice (which type, which producer, which default) is a gap.

   ```text
   ### In-Place Fixes
   - Corrected the test path to the package-local `_test.go` convention.
   - Fixed the struct field name on `ReaderOptions`.
   - Added the `Replay` field that Step 5 reads to `ProviderRoundResponse`; producer `<file:Symbol>`.
   - Added a clarifying sentence to Architecture Notes.
   ```

1. Register non-trivial gaps. Required format:

```markdown
---

## Pre-Gap Analysis — <ISO date> — Verdict: ⚠️ GAPS FOUND / ✅ READY TO IMPLEMENT

<!-- READY TO IMPLEMENT requires no open 🔴, 🔒 or 🟡 gap (including 🔴 reachability gaps)
     and a passed Phase 9A decision rule. -->

**Readiness:** R = <n> — S <a>/20 · T <b>/20 · G <c>/20 · F <e>/15 · V <d>/25 — rule <passed | failed: reason>.

### Gap Summary

| # | Step | Severity | Description |
| - | ---- | -------- | ----------- |

### Gap Detail

#### GAP-1 — 🔴 Critical — Step N: <title>

**Finding:** <detailed explanation>
**Impact:** <what breaks if not fixed>
**Resolution:** <what must be added to the plan>

---

### Owner Decisions

1. [GAP-N] <question> — options: (a) <option and cost>; (b) <option and cost>

### Pre-Implementation Actions (ordered by severity)

1. 🔴 [GAP-1] <action> — ✅ [grep: `Symbol` in `internal/schemas/x.go:N`]
2. 🟡 [GAP-2] <action> — ⛔ UNVERIFIED [grep: `Symbol` not found]
3. 🔴 [GAP-3] <action deferring the choice> — ⏳ DEFERRED-TO-IMPLEMENTATION
```

Verification rules: (1) grep every code-change claim — a missing symbol is `⛔ UNVERIFIED`
and the step is ⏳; (2) cross-reference step markers — "implemented" on a CORE step is a
contradiction; (3) no doc-only resolution of a code-change gap; (4) re-verify EVERY
Resolution's text against the document, in every named location. Three names and two edits
is not closed.

### Phase 11 — Finalize

1. Bump the plan frontmatter version.
1. Append the Phase 9A row to `## Planning Quality`. Make sure the verdict agrees with the decision rule.
1. When the verdict is `✅ READY TO IMPLEMENT`, collapse every earlier Pre-Gap section whose
   gaps are all resolved. Keep its heading, its Readiness line and one index table
   (`| # | Severity | Title | Resolved by |`, one line per gap), and delete its Finding,
   Impact and Resolution text. Git history keeps the detail. Keep the latest section whole.
1. No Reachability Ledger? Append an empty one.
1. Grep-verify code-change resolutions; re-read doc-only resolutions one final time.
1. Step markers: every step `⏳ pending` — reset a premature `✅ WIRED`, `✅ CORE` or `[x]`
   (exempt prior-phase shipped steps).
1. Run the parent Markdown lint from the parent checkout in check-only mode. Never run fix
   mode on a committed plan. If you did, re-verify every `# step-manifest` fence keeps its
   `step: N` key with the parent manifest checker.
1. If this repository's docs changed during the review, run `go run ./tools/agentsdoc` and
   `make check` here. Fix the first failing gate; do not bypass it.

## Caller-Witness Verification and Direction 2 Triage

For every Go plan with changed cross-package or persistent boundaries:

1. **Verify author witness evidence.** Confirm Direction 1 scratch replay (`base_sha`,
   `plan_revision`, `plan_digest`, `overlay_digest` computed as sorted `path:sha256(file bytes)`
   lines with a trailing newline, `closure_steps` covering the stated ancestor or full committed
   phase span, `implementation_line_count`, `proof_ratio` or `N/A — <reason>` when no formal
   surface exists, matching `expected_files`/`observed_files`, `negative_control`, and
   `behavioral_example`) or Direction 3 committed `*_planwitness_test.go` (`make witness` with
   nonempty selection per [docs/tooling.md](../../../docs/tooling.md#witness-gate)). Reject
   empty, stale, mixed, or future-declaration evidence as a blocker.
2. **Require independent adjudication (Direction 2) before remediation.** Every blocking finding
   enters one triage table adjudicated by an owner or second engineer (never the remediator) using
   one of six dispositions: `accept`, `correct in place`, `defer with owner`, `reject`,
   `duplicate`, or `split scope`. Missing adjudicator, unsupported rejection, unowned deferral,
   missing duplicate link, or missing scope baseline stays open.
3. **Enforce independent scoring and child intake/review gates.** Remediation never sets
   `READY_FOR_IMPLEMENTATION`; only a fresh independent `#review-phase-plan` may score the revised
   text and award `READY_FOR_IMPLEMENTATION` when `R ≥ 80`, every part meets its 70% floor, and
   zero 🔴/🔒/🟡 blockers remain open. Child-plan remediations require source-backed intake rows,
   `GAP_REMEDIATION_IN_PROGRESS` while open, `RE_REVIEW_REQUIRED` after repair, and preserved
   landing order before updating the phase registry.

## Output format

1. Chat summary: gaps by severity, in-place fixes, TS parity result, implementable verdict.
1. Review scope: the Review Coverage table (first review) or the diff that was reviewed and
   each boundary pass (re-review), and the rule version.
1. Owner Decisions list.
1. Readiness scorecard: `R`, the five parts with their counts, the decision rule result and
   each part below its floor.
1. Gap summary table.
1. Step Workload Assessment table, with concrete split proposals for overloaded steps.
1. Confirmation that the doc was updated — fixes, gap sections and actions list.
1. Version bump confirmation.
1. Blocking issues, each with the exact requirement and location it violates.

## Examples

- `#review-phase-plan a Go phase plan`
- `#review-phase-plan planning/phase-249-go-port-stage-2b-core-layer-1.md, plus
  docs/layout.md, docs/tooling.md and internal/core/l1`
- `#review-phase-plan Continue the Stage 1 pre-gap analysis — write the remaining
  reachability gaps into the plan`

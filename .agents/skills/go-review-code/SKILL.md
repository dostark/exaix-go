---
name: go-review-code
agent: general
tools:
  - read_file
  - run_command
scope: dev
title: "Go Code Review"
description: Review Go changes for correctness, layers, tests, security and conventions.
short_summary: "Review Go changes for correctness, layers, tests and conventions."
version: "1.2.1"
topics: ["go", "review", "security", "layers"]
qwen_skill: go-review-code
---

````text
Key points

- Review against the exaix-go contract, not generic Go style. The layer table, the gate list
  and the frozen reference are the standard.
- Ten phases in order: Ingest → Correctness → Security → Layers/Style → Go quality →
  Defensive → Performance/Deps → Tests → Docs → Report.
- Run Phase 3b on any change that touches external input, a path, a subprocess, the network,
  cgo or a secret.
- Every new code path needs a named test. A green package test is not proof of a runtime
  caller.
- Run a Minimalist Diff Critic pass per [attack-overengineering](../attack-overengineering/SKILL.md):
  inspect `git diff --stat` for out-of-scope touched files and disproportionate LOC; ask
  explicitly *"What in this diff can be deleted or inlined without touching the Never-Cut
  List?"*; flag overengineering (`🟡 Major` / `🔵 Minor`: single-implementation interfaces,
  pass-through adapter bloat, dead exports, re-implemented stdlib/git behavior, custom
  RPC/DDL framing, brittle prose-grep tests) with an actionable refusal naming the exact
  cheaper rung on the 7-Rung Decision Ladder. Never recommend cutting any Never-Cut List
  guard.
- Run a Destructive-Change ("Delete") check: flag unrequested SQL `DELETE`/`DROP`,
  `os.RemoveAll`, or file deletions outside declared scope as `🔴 Critical` or `🔒 Security`.
- Every exported identifier has a doc comment. Every new package sits in its reserved tree
  and passes `make layercheck`.
- Findings are categorised, actionable items — never vague suggestions.
- Plan-level gap analysis (plan versus reality, semantic values, integration surface) uses
  [review-phase-code](../review-phase-code/SKILL.md), not this skill.
- Reviewing more than ~20 files: batches of 5–10. Read a batch, record findings, continue.
- This repository is stealth. A review must not ask for a reference to it in a parent
  public document.

Canonical prompt (short):
"Review <files or diff> for correctness, security, layer imports, test coverage and exaix-go
conventions. Report findings as Critical / Security / Major / Testing / Minor."

Examples
- "#go-review-code internal/schemas/reader.go and reader_test.go"
- "#go-review-code — review all staged changes before a plan-step commit"

Do / Don't
- ✅ Work through all phases 1–10 — not only correctness and security.
- ✅ Read the actual Go files — never review from memory or from the diff alone.
- ✅ Check for a missing test on every new branch and error path.
- ✅ Apply Phase 3b for any input, path, subprocess, network, cgo or secret change.
- ✅ Verify the package sits in its reserved tree and the imports pass `make layercheck`.
- ✅ Verify no `import "C"` outside `cmd/exaix_native` and no Layer 0 I/O import.
- ✅ Check that every error return is handled, wrapped with `%w` or deliberately returned.
- ✅ Check constructor injection and a consumer-side interface.
- ✅ Check Go idiomacy (context first, error last, zero value, goroutine ownership).
- ✅ Check defensive behavior (fail-closed, bounded reads, cleanup, timeout).
- ✅ Categorise every finding: 🔴 Critical / 🔒 Security / 🟡 Major / 🟠 Testing /
  🔵 Minor.
- ✅ Reviewing your own output: prioritise the error paths and boundary values you may have
  under-specified.
- ❌ Require a standing test to pin a phase's historical plan, status or old file path.
- ❌ Report a style nitpick as Critical.
- ❌ Approve a change with no test for new logic.
- ❌ Skip security checks, even for a "small" change.
- ❌ Suggest an out-of-scope refactor unless it blocks correctness.
- ❌ Use this skill for plan-level gap analysis — use review-phase-code.
- ❌ Accept a gate bypass, a raised threshold, a `//nolint:depguard` or `//nolint:forbidigo`
  security-boundary suppression, or any `//nolint` with no rule and reason.
- ❌ Accept decorative comment banners (`// ====`), calendar-dated/phase-history comments in
  durable code, `phase_NNN_*_test.go` filenames, or low-signal test assertions that hide the
  failing value or restate exported constants/sentinels as raw literals.

Related: [fix-bug](../fix-bug/SKILL.md) (implement a Critical fix);
[attack-overengineering](../attack-overengineering/SKILL.md) (remove unnecessary abstractions);
[audit-security](../audit-security/SKILL.md) (3+ security findings);
[commit](../commit/SKILL.md); [review-phase-code](../review-phase-code/SKILL.md) (plan-level).

Workflow chain: next-steps (implement) → **go-review-code** → fix-bug (if needed) → commit
````

## See also

- [go-development](../go-development/SKILL.md) — required patterns, layer rules and prohibited anti-patterns
- [go-test-development](../go-test-development/SKILL.md) — assertion sensitivity and edge case dimensions
- [audit-security](../audit-security/SKILL.md) — Go input, path, subprocess, download and cgo checklist
- [docs/layout.md](../../../docs/layout.md) — reserved trees and the layer checker rules
- [docs/tooling.md](../../../docs/tooling.md) — gate list, linter pin, formatters and commit messages

---

## Instructions for Agent

Review the provided files or diff through the ten phases in order. Findings are categorised
and actionable, never vague.

### Phase 1 — Ingest

1. Read every file in scope. Do not rely on diff context only.
2. Learn the intended behavior from the parent plan step, the `step-manifest`, the PR
   description or the commit message.
3. Identify the reserved tree and the affected packages. The reserved trees are
   `internal/leaf`, `internal/schemas`, `internal/core/l0`, `internal/core/l1` and
   `cmd/exaix_native`. Supporting trees are `internal/platform` and `tools/`.
4. Identify the reference evidence: the frozen conformance suite, the parser decision case,
   the inventory entry or the spec test.

### Phase 2 — Correctness & Logic

For each changed function or method:

- Does the implementation match the stated intent?
- Are all branches handled: empty input, nil, missing field, zero value, error path?
- Is state mutation correct, with no accidental shared mutable state?
- Is every error checked, and is the returned error the right category?
- Are slice aliasing, `append` reuse, map iteration order and integer width correct?
- Are `context` cancellation and deadlines propagated rather than replaced?
- Are goroutines joined, and does each one have a defined exit?
- Is a `defer` inside a loop accumulating resources until function return?
- Does a channel have exactly one owner that closes it?

### Phase 3 — Security (Phase 3b)

For every change touching external input, a file path, a subprocess, the network, cgo or a
secret, verify:

1. **Input validation** — external input is checked at the boundary: size, type, range,
   encoding. Reject, do not coerce silently.
2. **Path traversal** — the path is cleaned and checked for containment. No
   `filepath.Join(base, userInput)` without a containment check. Reject absolute paths,
   `..` and escaping symlinks where the contract requires containment.
3. **Secret handling** — secrets are never logged, written in plain text or included in an
   error string. No whole environment map is logged.
4. **Injection** — no shell string is built from input. `os/exec` receives an argument
   slice. No dynamic SQL, template or path construction from unsanitized input.
5. **Process execution** — the child runs under a `context` timeout, with an explicit
   argument list, and its exit status is checked.
6. **Error leakage** — errors do not expose internal paths, stack traces or secrets.
7. **TOCTOU** — a file existence or containment check is performed atomically with the
   operation, not before a separate open.
8. **Bounded reads** — a network or user-supplied reader is capped before hashing, decoding
   or buffering.
9. **Download trust** — a downloaded artifact is verified against a digest before execution
   or extraction.
10. **cgo boundary** — `import "C"` is only under `cmd/exaix_native`, and the C call does
    not receive unbounded or unvalidated memory.
11. **Security tests** — at least one test exercises the control through the real entry
    point, not only a unit helper.

Classify each failure as 🔒 Security.

### Phase 4 — Architecture, Layers, Style & Conventions

Check every new or modified file against the enforced rules and the dominant convention in
the package:

1. **Doc comments.** Every package has package documentation, in `doc.go` when no file is
   the obvious home. Every exported identifier has a doc comment that starts with its name.
   A comment that only repeats the code is 🔵 Minor.
2. **Reserved tree.** The package sits in `internal/leaf`, `internal/schemas`,
   `internal/core/l0`, `internal/core/l1`, `internal/platform`, `cmd/`, `sdk/`, `runtime/`
   or `tools/`. A new package outside the table is 🔴 Critical until the table and the
   checker are extended.
3. **Layer imports.** `internal/leaf` imports no internal package. `internal/schemas`
   imports only `internal/leaf`. Layer 0 imports no `internal/core/l1` and no `os`, `net`,
   `os/exec` or `syscall`. Layer 1 is the platform boundary.
4. **cgo.** `import "C"` appears only under `cmd/exaix_native`. Any other occurrence is
   🔴 Critical.
5. **DI pattern.** Dependencies arrive through a constructor. There is no `init()` wiring,
   no package-level mutable singleton and no lazy global accessor. The composition root is
   `cmd/` or `runtime/`.
6. **Interface design.** Go does not use an `I` prefix. Name an interface for the behavior
   the consumer needs (`Reader`, `Store`, `Clock`), declare it at the consumer and keep it
   small. A ten-method interface that mirrors a concrete type is 🟡 Major.
7. **Import style.** `gofmt` and `goimports` group standard library, module and third-party
   imports. No dot import. No unused import. No relative import. No `import "C"` outside
   the native tree. A blank import needs a comment that names its registration effect.
8. **Lint and format.** `make fmt` and `make lint` produce zero violations. A `//nolint`
   names the linter and carries a reason: `//nolint:gosec // path is validated above`.
   A broad `//nolint` with no rule is 🟡 Major.
9. **Magic-value discipline.** A meaningful literal is a named constant. `mnd` enforces it
   in production code. An error string is lowercase and carries no trailing punctuation.
   Repeated literals are `dupl` candidates.
10. **Types.** No `map[string]any` or `interface{}` where a struct or a small interface
    expresses the contract. Presence is explicit: a pointer or a typed optional field when
    absent and null differ. Domain values use named types; a timeout is a `time.Duration`.
11. **Errors.** Errors are returned, wrapped with `%w` when the caller must inspect them,
    and checked. `panic` is not used for an expected failure. `log.Fatal` and `os.Exit` do
    not appear in library code. A sentinel or typed error carries the category the
    conformance case compares.
12. **Logging.** `log/slog` is injected, not constructed inside a library. Messages are
    stable and lowercase; values are typed fields. No secret, token or environment map is
    logged.
13. **Exports.** A new exported symbol has a doc comment and either a production caller or
    a Reachability Ledger row in the parent plan. A symbol exported only for a test is
    🟡 Major; inject the behavior instead.
14. **Gate evidence.** A ported area names its conformance suite and verified digest; a
    parser change names its decision case; an inventory change passes `make inventory` and
    `make inventory-close`. Missing evidence is 🟠 Testing.
15. **Proportional diff and ladder check.** Inspect `git diff --stat` against the step's
    declared scope. Flag out-of-scope edits, single-caller sprawl, or speculative wrappers
    with the exact cheaper rung on the 7-Rung Decision Ladder (`attack-overengineering`).
    Never suggest removing any Never-Cut List guard.
16. **Destructive-change ("Delete") check.** Flag unrequested SQL `DELETE`/`DROP`
    statements, `os.RemoveAll` calls, or file deletions outside declared scope as
    🔴 Critical or 🔒 Security.

### Phase 5 — Go Idiomacy & Type Safety

1. **Context first.** A function that performs I/O, blocks or spawns takes `ctx
   context.Context` as its first parameter. A stored context in a struct is 🟡 Major.
2. **Error last.** The error is the last return value. `errors.Is` and `errors.As` are used
   for inspection, not string comparison.
3. **Accept interfaces, return structs.** A constructor returns a concrete type; a consumer
   accepts the narrowest interface it needs.
4. **Zero value.** A type is usable at its zero value, or the constructor validates and
   documents the requirement. A zero value that silently misbehaves is 🟡 Major.
5. **Named results and naked returns.** A naked return in a function longer than a few
   lines is 🔵 Minor unless it hides a shadowed error.
6. **Naming.** No `Get` prefix, no package-name stutter (`reader.Reader` is acceptable),
   initialisms are consistent (`ID`, `URL`, `HTTP`, `JSON`).
7. **Generics.** A type parameter carries a constraint that states the required operations.
   An unbounded `any` type parameter is 🟡 Major unless the contract is truly unconstrained.
8. **Goroutines and channels.** The sender closes the channel. A worker selects on
   `ctx.Done()`. A fire-and-forget goroutine with no error path is 🟡 Major.
9. **Time.** Durations are constants or fields, not bare integers. A comparison uses a
   monotonic clock where the contract needs one. A timestamp is stored in UTC with an
   explicit format.
10. **Strings and bytes.** `strings.Builder` for repeated concatenation. A conversion states
    its encoding. A byte slice is not aliased across a boundary without a copy.
11. **`sync` and `atomic`.** A shared map is guarded or owned. A `sync.Once` replaces an
    `init`-time race. A copy of a struct containing a mutex is 🔴 Critical.

### Phase 6 — Defensive Programming & Error Robustness

1. **Validation at trust boundaries.** Every path, JSON field, archive entry, flag and
   external value is validated before use. A missing check that enables traversal,
   injection or a bypass is 🔒 Security.
2. **Fail-closed versus fail-open.** A security decision (path access, containment, digest,
   revision) denies on error or ambiguity. A check that defaults to allow is 🔴 Critical.
3. **Fallback chains.** A parser or resolver has a preferred path, a degraded path and a
   safe default. One failure does not crash the operation. A missing fallback that
   hard-fails on a recoverable error is 🟡 Major.
4. **Resource cleanup.** Files, HTTP bodies, child processes and goroutines are released in
   `defer` or `t.Cleanup` on success AND failure. A leaked resource in a long-running tool
   is 🔒 Security (resource exhaustion).
5. **Timeout enforcement.** Every external or blocking operation has a finite timeout
   derived from a named duration. A missing or unbounded timeout is 🔒 Security (DoS).
6. **Error context preservation.** A catch-equivalent path does not swallow the cause.
   Wrap with `%w` and name the operation. A discarded error on a path that can fail is
   🟠 Testing.
7. **Numeric and memory bounds.** A conversion checks its range; a decoded length is
   checked before allocation; a recursive walk has a depth limit.
8. **Panic boundary.** A `recover` exists only at a top-level command boundary, logs the
   reason and returns a non-zero status. A library `recover` that hides a defect is
   🟡 Major.
9. **Synchronous hook latency.** A notifier, hook or callback invoked synchronously on the
   caller's path adds up to its deadline to that caller. Flag a synchronous hook with no
   stated worst-case caller delay, or with an unbounded deadline (🔒 per item 5).

### Phase 7 — Performance & Dependency Hygiene

1. **Allocations in a hot loop.** A repeated allocation, `fmt.Sprintf` or interface boxing
   in a measured hot path is 🟡 Major. Profile before changing.
2. **Buffered I/O.** A file or socket read uses a buffered reader when it makes many small
   reads. An unbuffered per-byte read is 🟡 Major.
3. **Repeated work.** A document, schema or fixture is parsed once, not per case. A repeated
   parse in a loop is 🟡 Major.
4. **Preallocation.** A slice with a known size is allocated with capacity. A growing slice
   in a hot path is 🔵 Minor.
5. **Concurrency safety.** A parallel loop shares no mutable state without a guard. A data
   race is 🔴 Critical.
6. **Unused code.** `unused` reports a dead function, field or import. An exported symbol
   with no caller and no ledger row is 🟠 Testing.
7. **Package edges.** The compiler rejects an import cycle. A new cross-package edge still
   needs a layer justification and a `make layercheck` pass.
8. **Dependency justification.** Each new module is recorded in
   [docs/dependencies.md](../../../docs/dependencies.md) with its version, source, licence
   and the rejected alternatives. An undocumented duplicate of an existing capability is
   🟡 Major.
9. **Module hygiene.** `make tidy` passes `go mod tidy -diff` and `go mod verify` for both
   modules. A hand-edited `go.sum`, an unpinned tool or an undocumented `replace` directive
   is 🔴 Critical.
10. **Zero-cost short-circuit.** No work of the target type? Return immediately. Unneeded
    initialization in a gate or command is 🔵 Minor.

### Phase 8 — Test Coverage

For every new code path:

- Named unit test? Named integration test where the layer boundary is crossed?
- Edge cases: empty input, nil, missing field, maximum size, malformed document, error path?
- Correct helpers: `t.TempDir`, `t.Setenv`, `t.Cleanup`, `testdata`, a full interface fake?
- Descriptive names (`TestReaderRejectsTraversal`, not `Test1`)? Table cases carry a name.
- A literal count of repo-defined state (case count, inventory size, layer rules, exports)?
  That is 🟠 Testing: derive it from its source.
- A test that reads a parent planning doc, phase registry or frozen plan inventory, or pins a
  phase status, phase number, historical commit or old caller path? That is 🟠 Testing:
  test current behavior or a committed live baseline. The frozen conformance suite and the
  parser decision cases are contracts, not historical state.
- Would the assertion fail if the named behavior broke? If not, it is 🟠 Testing: canary it.
- Concurrent behavior: does `go test -race` pass? Is `t.Parallel` safe with `t.Setenv` or a
  shared port?
- Does a goroutine call `t.Fatal` or `t.FailNow`? That is 🟠 Testing: use `t.Error` and
  return, or report through a channel.

For changed tests, including test-only rewrites:

- Do assertions preserve equality, identity, negative checks, messages and call count?
- Do failures show useful values where possible without changing those semantics?
- Are stateful calls preserved, and constants tested through consumers or independent value
  contracts?

### Phase 9 — Documentation Compliance

Use the diff to identify changes a reader can observe. For each changed contract, use
[doc](../doc/SKILL.md) to locate the reader's entry point, the owning documentation and
the test that exercises the promise. Check its observed result. Keep the change open
when an affected contract lacks documentation or behavioral evidence.

If the change introduces or modifies:

- A package or an exported contract → package documentation and doc comments in the same
  commit.
- A reserved tree, import rule, gate target or pinned tool → [docs/layout.md](../../../docs/layout.md)
  or [docs/tooling.md](../../../docs/tooling.md) in the same commit.
- A dependency or a parser behavior → [docs/dependencies.md](../../../docs/dependencies.md)
  and regression tests in `internal/schemas/*_test.go`.
- A user-facing command behavior → the owning Go guide or command help.
- A new pattern or convention → [docs/style.md](../../../docs/style.md).
- A phase step → the parent plan records the step evidence and the commit message passes
  `tools/commitmsg`. The subject has the type and scope; the body has `what:`,
  `rationale:`, `tests:`, `who:` and `impact:`; the component in `impact:` appears in
  `what:`; more than three changed files needs at least two `what:` bullets; a plan step
  carries `plan:`. A plan-step commit goes through the parent
  `scripts/commit_plan_step.ts` orchestrator, not this repository first.

A missing layer or tooling update is 🔴 Critical (blocking). A missing dependency or parser
record is 🟡 Major. Adding a reference to this repository in a parent public document is
🔴 Critical (stealth boundary). Adding Deno or TypeScript source is 🔴 Critical.

### Phase 10 — Classify and Report

Findings table:

| # | File                             | Line/Symbol     | Severity    | Finding       |
| - | -------------------------------- | --------------- | ----------- | ------------- |
| 1 | `internal/core/l0/<module>.go`   | `FunctionName`  | 🔴 Critical | <description> |

Severity scale:

| Symbol      | Meaning                                                          |
| ----------- | ---------------------------------------------------------------- |
| 🔴 Critical | Blocks correctness or breaks an invariant — fix before commit    |
| 🔒 Security | A security control is missing or bypassed (OWASP Top 10)         |
| 🟡 Major    | Significant quality or coverage gap — should fix before commit   |
| 🟠 Testing  | Missing or inadequate test — may ship without coverage           |
| 🔵 Minor    | Style, naming or a low-risk omission — fix in a follow-up        |

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, gate, plan and commit rules
- [docs/layout.md](../../../docs/layout.md) — reserved trees and layer checker rules
- [docs/tooling.md](../../../docs/tooling.md) — gate list, pinned linter, formatter and commit validator
- [docs/style.md](../../../docs/style.md) — local Go style additions
- [docs/dependencies.md](../../../docs/dependencies.md) — dependency and parser decisions
- [docs/factory-model.md](../../../docs/factory-model.md) — keep, redesign, omit and move classes

## Output Format

1. **Review verdict** — ✅ Approved / ⚠️ Approved with minor issues / ❌ Changes requested.
2. **Findings table** — all categorised findings.
3. **Detail section** — one paragraph per Critical/Security finding (risk + required fix).
4. **Gate evidence** — the result of `make check` and any focused command (`make layercheck`,
   `make conformance`, `make parsers`, `make inventory`) that the change requires.
5. **Suggested next action** — [fix-bug](../fix-bug/SKILL.md) per Critical/Security finding,
   or [commit](../commit/SKILL.md) if clean.

## Examples

- `#go-review-code` scoped to `internal/schemas/reader.go` and its test
- `#go-review-code internal/core/l0/parser.go` — check the Layer 0 I/O ban
- `#go-review-code — review all staged changes before the plan-step commit`

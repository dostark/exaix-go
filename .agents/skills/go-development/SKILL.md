---
name: go-development
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Go Development"
description: Develop Go packages in exaix-go under the layer, gate and plan conventions.
short_summary: "Develop Go packages in exaix-go under the layer, gate and plan conventions."
version: "1.2.1"
topics: ["go", "development", "layers", "gates"]
qwen_skill: go-development
---

````text
Key points

- TDD-first: a failing Go test exists before a behavior change. No implementation first.
- Before RED, apply [doc](../doc/SKILL.md) when the change affects a contract a reader
  relies on. Identify the owning comment or guide and the result its reader should observe.
- Layer contract first: choose the reserved tree before writing code, then keep every import
  inside [docs/layout.md](../../../docs/layout.md).
- Walking skeleton: build the smallest end-to-end slice (schema → Layer 0 logic → Layer 1
  seam → command) before widening it.
- Errors are values: return them, wrap with `%w` when the caller must inspect them, and
  never `panic` on an expected failure.
- Named constants: an unexplained literal fails `mnd`. Timeouts are typed `time.Duration`
  constants.
- `make check-step` (for `internal/`-only and `internal/` + docs steps) or `make check` (for
  `cmd/`, `tools/`, verified, or cutover steps) is the definition of done. A green focused
  test alone is not done.
- Simplicity first ([attack-overengineering](../attack-overengineering/SKILL.md)): walk the
  7-Rung Decision Ladder in order (write nothing → reuse project → Go stdlib → platform/tool
  → declared dep → inline concrete code → new abstraction last) and stop at the first rung
  that works. Do not invent single-implementation interfaces, logger wrappers, micro-packages
  (<100 LOC with one caller), 3-layer identical struct copies, dynamic string-keyed decoder
  registries, custom Unix-socket RPC framing (use `net/http`), custom SQL DDL lexers (use
  `PRAGMA user_version`), or re-implemented Git/wildmatch/JSON-Schema logic. Obey the
  Never-Cut List: fewer lines, never less care.
- Question→Action Loop: ask questions → investigate the Go source → the owner decides →
  implement.
- Refinement loop: if you cannot state observable success criteria, you are not ready to
  code.
- This repository is stealth. Do not add a reference to it in a parent public document.

Canonical prompt (short):
"Implement step {N} from {plan}. Write the table-driven Go test first, then the minimum
code. Keep imports inside the layer table. Use named constants. Run make check."

Project structure (key trees)

  internal/leaf/         Leaf layer: standard library only, no internal import
  internal/schemas/      Schema layer: imports only internal/leaf
  internal/core/l0/      Layer 0: no os, net, os/exec, syscall; no Layer 1 import
  internal/core/l1/      Layer 1: the boundary that may read platform state
  internal/platform/     Platform seam
  cmd/                   Entry points; cmd/exaix_native is the only cgo tree
  sdk/                   Public contracts
  runtime/               Bootstrap and capability composition
  tools/                 Lint bootstrap, layercheck, conformance, inventory, parsers, commitmsg
  testdata/conformance/  Frozen JSON suites consumed from the parent
  port/                  Inventory, parser decisions and replay evidence
  editionstub/           Nested module proving the edition seam
  docs/                  Layout, tooling, style, dependencies, factory model
  .agents/skills/        This skill chain

Package ownership, layout, and authoring

  PLACEMENT — ask one question: does the behavior belong to a leaf value, a schema, pure
  Layer 0 logic, the Layer 1 platform seam, or an entry point? "The command needs it" is
  not a package justification. The reserved trees and their import rules are in
  [docs/layout.md](../../../docs/layout.md).

  LAYOUT — organise by intent, not history:
  - One responsibility per package. A package that needs "and" in its description is two
    packages.
  - Interface-first only when a second real implementation or test-isolation boundary exists:
    declare the interface at the consumer, keep it minimal, and return concrete types from
    constructors. Do not wrap `*slog.Logger` or single-implementation helpers in synthetic
    observer interfaces.
  - Package documentation goes in `doc.go` when no file is the obvious home. Every exported
    identifier has a doc comment that starts with its name.
  - Split a mixed-responsibility file during extraction instead of copying its ambiguity
    into the new package.
  - Do not create `util`, `common`, `helpers` or `types` dumping grounds. Name the concern.

  NEW PACKAGE:
  1. Choose the reserved tree from [docs/layout.md](../../../docs/layout.md).
  2. Add or extend a `depguard` rule in `.golangci.yml` when the package introduces a new
     layer edge.
  3. Add a rule to `tools/layercheck` when the package introduces a new external boundary.
     `depguard` cannot express a per-layer I/O ban.
  4. Add package documentation and exported doc comments. A package comment has a purpose
     sentence and a `Boundary: <layer>.` paragraph, and `make pkgdoc` checks both.
  5. Run `make check`. A new layer or boundary without both rules does not land.

  REFINING EXISTING PACKAGES — preserve boundaries:
  - Do not move concrete platform or transport wiring down into a pure package. Keep it at
    the composition root (`runtime/` or `cmd/`).
  - Fix a layer violation by injecting the owning interface, not by copying the constant or
    duplicating the call.
  - Re-run `make layercheck` after any move. It parses imports directly, so platform
    suffixes and cgo files are visible even when inactive on the host.

Service pattern — interface-first, constructor injection

  Every injectable dependency arrives through a constructor. Consumers accept a narrow
  interface; constructors return concrete types. No package-level singleton, no `init()`
  wiring, no lazy global accessor.

  // GOOD — consumer-side interface, dependencies injected
  type Clock interface { Now() time.Time }

  type Writer struct {
      clock  Clock
      logger *slog.Logger
  }

  func NewWriter(clock Clock, logger *slog.Logger) *Writer {
      return &Writer{clock: clock, logger: logger}
  }

  // BAD — hidden dependency and global state
  var defaultClock Clock

  func init() { defaultClock = systemClock{} }

  func NewWriter() *Writer { return &Writer{clock: defaultClock} }

  A fake implements the full interface. Do not embed a concrete type to satisfy an
  interface, and do not add an interface solely so a test can replace one method.

System constraints

  - Layer 0 is pure: no `os`, `net`, `os/exec`, `syscall` and no Layer 1 import. Platform
    state is read in Layer 1 only. Enforced by `depguard` and `make layercheck`.
  - `import "C"` is allowed only under `cmd/exaix_native`. Any other cgo file fails the
    `cgo` rule.
  - Every external operation takes a `context.Context` and a finite timeout. There is no
    unbounded network read, subprocess or blocking call.
  - Never build a shell command from input. Pass an argument slice to `os/exec`, never a
    single shell string.
  - Validate every path before opening or creating it. Reject absolute paths, `..` and
    symlinks where the contract requires containment.
  - Writes that must survive a crash go to a temporary file in the target directory, then
    rename. Do not write a live file in place.
  - Concurrency is proven with `go test -race`. A shared map or slice needs an owner,
    a mutex or a channel. Every goroutine has a defined exit.
  - Logging uses `log/slog` from the pinned Go distribution. Log a stable message and typed
    fields. Never log secrets or a whole environment map.
  - Conformance input is frozen JSON. Verify the generation digest, every case digest, the
    reference revision and the complete file set before scoring.
  - The parent owns the exaport prototype and the conformance-case generator. This
    repository contains no Deno or TypeScript source. Do not add either.
  - A production symbol needs a caller or a Reachability Ledger row in the parent plan.

Config constants & magic numbers

  A numeric or string literal that carries meaning is a named constant in the package that
  owns the behavior. There is no central constants package, and there is no config
  framework to invent.

  // GOOD
  const defaultReadTimeout = 30 * time.Second

  // BAD — unexplained literal, fails mnd
  client := &http.Client{Timeout: 30 * time.Second}

  - `mnd` fails the gate on an unexplained literal. The test-file exclusion exists for named
    numeric inputs in table cases, not for production code.
  - `dupl` fails repeated blocks. Extract a helper or a table.
  - `gocyclo` and `gocognit` both stop at 15.
  - A tunable value is a parameter or a field with a documented default, not a new
    environment variable.

Environment variables

  - Do not read environment variables in a library package. Pass configuration in.
  - `os.Getenv` is unavailable in Layer 0 because `os` is banned there.
  - Documented tooling knobs only: `EXAIX_GO_LINT_CACHE` (verified linter cache),
    `VULN_DB` (vulnerability database), `GOWORK` and `GOTOOLCHAIN` set by the gates.
  - A new production environment variable needs a recorded decision in the owning doc or
    the parent plan. It is not a convenience switch.
  - Tests set environment variables with `t.Setenv`, which restores them automatically.
    Never mutate the process environment globally in a test.

Schema-first design, error categories, and log events

  - Define shared types and their validation in `internal/schemas`. A consumer imports the
    schema type; it does not redefine the shape.
  - Use explicit structs, not `map[string]any`. Presence and null are distinct: use a
    pointer or a typed optional field when the contract distinguishes them.
  - Validation returns a typed or sentinel error. A conformance case compares the error
    category, so the category is part of the contract.
  - Wrap with `%w` when the caller must inspect the cause. Return the sentinel unwrapped
    when the caller uses `errors.Is`.
  - Log messages are lowercase, stable and structured (`logger.Info("suite replayed",
    "suite", id, "cases", n)`). Do not log a formatted sentence with hidden fields.

Required patterns

  1. Context and timeout: every external or blocking operation takes `ctx` as its first
     parameter and derives a deadline from a named duration constant.
  2. Error wrapping: `fmt.Errorf("read suite %q: %w", id, err)`. A bare `return err` is
     correct only when no context is added and no layer boundary is crossed.
  3. Secure path validation: validate and clean before use; keep the containment check
     next to the open call to avoid TOCTOU.
  4. Atomic writes: temporary file in the destination directory, write, sync when the
     contract requires it, close, rename.
  5. Resource cleanup: `defer resp.Body.Close()`, `defer f.Close()`, `defer cancel()`.
     Check the error of a close that can lose data.
  6. Bounded reads: `io.LimitReader` or a size check before hashing or decoding untrusted
     input.
  7. Interfaces at the consumer, concrete types at the constructor. Accept interfaces,
     return structs.
  8. Goroutine ownership: the goroutine that creates a channel closes it; a worker stops on
     `ctx.Done()`; a bounded `sync.WaitGroup` or `errgroup` join.
  9. Imports at the top of the file. No `init()` for wiring. No dot imports.
  10. Package and exported doc comments. One doc comment per declaration, starting with the
      identifier name.
  11. Early decomposition: when a file passes ~400 lines, a function passes complexity 15,
      or a constructor passes 7 dependencies, stop and extract. `make lint` detects
      complexity and duplication.

God object prevention

  A god object is a type or package with several unrelated responsibilities. Preventing one
  is cheaper than refactoring it.

  a. **One package per concern.** Before adding a file to a package, ask whether the new
     behavior belongs to a different concern. If yes, create the package in its correct
     layer.

  b. **Constructor dependency limit.** Seven injected dependencies is the design limit. At
     seven, introduce a parameter struct or split the type. Never add an eighth "just this
     once".

  c. **Composition root.** `cmd/` and `runtime/` build the object graph. A library type
     receives its dependencies and delegates; it does not construct its collaborators.

     ```go
     // GOOD — composition root wires, the type delegates
     type Runner struct {
         suites SuiteLoader
         scorer Scorer
         log    *slog.Logger
     }

     func (r *Runner) Run(ctx context.Context, id string) error {
         suite, err := r.suites.Load(ctx, id)
         if err != nil {
             return fmt.Errorf("load suite %q: %w", id, err)
         }
         return r.scorer.Score(ctx, suite)
     }
     ```

  d. **Interface-first.** Define the boundary before the implementation. A three-method
     consumer interface resists growth better than a ten-method one.

  e. **Health checks.** `make lint` reports complexity, duplication and unused code.
     Lower a threshold only with a recorded decision; never raise it to admit a new
     violation.

  f. **Adapters at boundaries.** A type that must satisfy an interface for another
     subsystem gets a small adapter that composes the services it needs, so the interface
     does not pull unrelated dependencies into the core type.

  See the [refactor skill](../refactor/SKILL.md) for a decomposition workflow.

Decision functions fail closed

  A function that allows, approves, admits or dispatches denies on input it cannot judge.
  Write the denial before the success path.

  - A `switch` over a status or outcome type ends in a `default:` that denies. An unknown
    value never reaches the approving branch.
  - Validate numbers before use: reject `NaN`, `Inf` and negative values.
  - Validate identifiers and timestamps with the `leaf.Parse*` functions. Reject an empty
    ID and a zero `time.Time`. An empty value never matches another empty value.
  - An error path returns the zero value of every other result.
  - The step's Planned Tests hold one hostile-input case per decision function. The
    [test skill](../go-test-development/SKILL.md) lists the input dimensions. No linter
    enforces this rule.

Prohibited anti-patterns

  - `import "C"` outside `cmd/exaix_native`.
  - `os`, `net`, `os/exec` or `syscall` in Layer 0.
  - A Layer 0 import of `internal/core/l1`, or a leaf import of any internal package.
  - Shell-string command construction: `exec.Command("sh", "-c", userInput)`.
  - `panic` for an expected error; `log.Fatal` or `os.Exit` in library code.
  - Ignoring an error with `_ =` on a path that can fail.
  - `init()` for dependency wiring; package-level mutable singletons.
  - Unchecked type assertion (`x := v.(T)`) where the comma-ok form is available.
  - `interface{}` or `any` where a concrete type or a small interface expresses the
    contract, and `map[string]any` for structured data.
  - Magic numbers and strings (`mnd`); duplicated blocks (`dupl`).
  - Unbounded `io.ReadAll` on a network or user-supplied reader.
  - Unvalidated path concatenation: `filepath.Join(base, userInput)` without a containment
    check.
  - `time.Sleep` as synchronization in production code or tests.
  - A leaked goroutine, an unclosed response body, an unclosed file.
  - A skipped test (`t.Skip`) left in a committed file.
  - Editing or weakening a test to get a pass.
  - A dependency addition with no recorded decision in
    [docs/dependencies.md](../../../docs/dependencies.md).
  - Deno or TypeScript source, or a Deno command, in this repository.
  - A reference to this repository in a parent public document.

Implementation verification checklist

  [ ] Check the final diff for changed contracts. For each, verify the example or fixture
      through the reader's interface and report the result with the owning documentation.
  [ ] Focused tests pass, including the canary from the test skill. Coverage is manual-only
      under the parent policy and needs an explicit user request.
  [ ] `make check` passes; `go test -race` passes for a package with concurrent code.
  [ ] `make fmt` and `make lint` pass with zero violations.
  [ ] `make layercheck` passes for every supported target context.
  [ ] No `import "C"` outside `cmd/exaix_native`.
  [ ] No Layer 0 `os`, `net`, `os/exec` or `syscall` import.
  [ ] Every external operation has a context and a finite timeout.
  [ ] Every path is validated before use.
  [ ] Every decision function denies on an unknown value, an empty ID, a zero time and a
      `NaN` or negative number.
  [ ] Every returned error is handled, wrapped with `%w` or deliberately returned.
  [ ] Named constants replace meaningful literals.
  [ ] Injected dependencies are interfaces declared at the consumer.
  [ ] Exported identifiers carry doc comments.
  [ ] No goroutine or resource leak.
  [ ] `make conformance` passes when a frozen suite changed.
  [ ] `make parsers` passes when parser behavior changed.
  [ ] `make inventory` and `make inventory-close` pass when a ported area changed.
  [ ] The change is on a `feat/<phase>` branch cut from `go-port`, not on `main`.
  [ ] The worktree has no unstaged tracked change (`make check` refuses one).
  [ ] The commit message passes `tools/commitmsg`.

Targets (the [gate tiers](../../../docs/tooling.md#gate-tiers) table says which tier runs which)

  make lint         # pinned golangci-lint plus the formatter diff
  make layercheck   # leaf, schemas, l0-layer, l0-io, cgo, parse and walk rules
  make conformance  # replay the selected frozen suite
  make inventory    # classify the committed Factory inventory
  make parsers      # replay the recorded YAML and TOML decision cases
  make vuln         # pinned govulncheck against both modules
  make test         # CGO_ENABLED=1 go test ./...; RACE=1 adds -race
  make build        # host build plus linux/amd64
  make build-all    # host build plus linux/amd64, linux/arm64, darwin/arm64, windows/amd64

Plan-driven development workflow

  I want to work on [feature/fix].

  1. READ PLAN: open the parent step in `exaix-dev-docs/planning/phase-XX-*.md` from an
     initialized parent checkout.
  2. UNDERSTAND: read the step's actions, success criteria, planned tests, layer notes and
     `step-manifest`.
  3. IMPLEMENT: failing Go test first, then the minimum code. Update docs only when the
     step changes a contract.
  4. VERIFY: run the step's focused tests and `make check`. Confirm each success criterion
     with an observable result.
  5. MARK COMPLETE: update the parent plan checkboxes and record the evidence and any
     deviation. Commit through the parent orchestrator; do not commit this repository first.

  When no step exists, stop and ask the owner. Do not invent scope or a phase.

Examples
  #go-development Implement Phase 247 Step 2: schema validation in internal/schemas
  #go-development Add a Layer 0 parser with no os import
  #go-development Wire the l1 clock seam into the cmd entry point
  #go-development Refactor the conformance reader into loader, verifier and scorer
````

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, gate, plan and cross-repository commit rules
- [docs/layout.md](../../../docs/layout.md) — reserved trees, import rules and the layer checker
- [docs/tooling.md](../../../docs/tooling.md) — gate list, linter pin, formatters and commit messages
- [docs/style.md](../../../docs/style.md) — local Go style additions
- [docs/dependencies.md](../../../docs/dependencies.md) — dependency and parser decisions
- [docs/factory-model.md](../../../docs/factory-model.md) — keep, redesign, omit and move classes

## Output format

1. Plan step and the success criteria being implemented.
2. Files created or changed, with the reserved tree and layer for each.
3. Test written first and the RED evidence (command, failing case, message).
4. Implementation summary: interfaces, injected dependencies, constants.
5. Gate results: `make fmt`, `make layercheck`, `make lint`, `make test`, `make build`, plus
   `make conformance`, `make parsers` or `make inventory` when touched.
6. Evidence recorded in the parent plan, and the commit payload (use
   [commit](../commit/SKILL.md)).

## See also

- [go-tdd-workflow](../go-tdd-workflow/SKILL.md) — RED → GREEN → REFACTOR and gate cycle
- [go-test-development](../go-test-development/SKILL.md) — placement, fixtures and assertion rules
- [go-review-code](../go-review-code/SKILL.md) — ten-phase review of the result
- [plan](../plan/SKILL.md) — create the phase step first
- [next-steps](../next-steps/SKILL.md) — execute the plan one step at a time

---
name: go-tdd-workflow
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Go TDD Workflow"
description: Run RED, GREEN, REFACTOR and verification for Go changes in exaix-go.
short_summary: "Run RED, GREEN, REFACTOR and verification for Go changes."
version: "1.1.1"
topics: ["go", "tdd", "testing"]
qwen_skill: go-tdd-workflow
---

````text
Key points

- Write the failing Go test BEFORE the implementation. RED comes first.
- A compile error (`undefined: Symbol`) proves only that the test is wired to a missing
  symbol. It does not prove the assertion discriminates. Run the canary after GREEN.
- Keep the test next to the package as `_test.go`. Passive input belongs under `testdata`.
- Use `t.TempDir()` for files, `t.Setenv()` for environment, `t.Cleanup()` for teardown.
- Use a fake that implements the full consumer interface. Never a real network call.
- Coverage is a manual measurement under the parent policy. Run it only on an explicit
  user request.
- TDD is non-negotiable: no behavior change without a prior failing test.
- Existing source: add the case to the existing `_test.go`, failing first.
- Scope above ~20 files: work in batches of 5–10. Read a batch, record findings, continue.
- No GREEN after two attempts: revert to pre-RED, use `explore` or `plan`, then retry.

Canonical prompt (short):
"Apply TDD to [feature/bug/refactor] for [package]. Write the failing table-driven Go test
first, implement the minimum code, refactor, then run the focused tests and make check."

Workflow
────────
CONTEXT
  1. Identify the package, its reserved tree and the owning `_test.go`.
     - Files and tempdirs: `t.TempDir()`
     - Environment: `t.Setenv()` (never `os.Setenv`)
     - Teardown and cleanup: `t.Cleanup()`
     - HTTP boundary: `httptest.NewServer`
     - Child process: `exec.CommandContext` with a context timeout
     - Conformance input: frozen JSON under `testdata/conformance`
  2. Read the existing tests for the package's table shape and helper style.
  3. Choose the test package:
     - Same package (`package foo`) when the test exercises unexported logic.
     - External package (`package foo_test`) when the test asserts the public contract.
  4. Name the file after the source (`reader.go` → `reader_test.go`).

RED
  5. Write the failing test.
     - New symbol: the test fails to compile with `undefined: X`. Record it, but do not
       call it assertion evidence.
     - Existing symbol: the case fails on its assertion.
     - Table-driven with a named case per condition:
         tests := []struct {
             name string
             in   string
             want error
         }{...}
         for _, tt := range tests {
             t.Run(tt.name, func(t *testing.T) {...})
         }
     - Assert behavior, not internal fields. Do not pin a literal count of a registry,
       corpus, inventory or ceiling. Derive the expectation from its source or compare the
       explicit set.
     - Cover success, boundary and error cases. When the contract spans a family of
       inputs, add a bounded property test at the Go entry point before implementation.
       Compare with the pinned reference when compatibility is the contract.
       See [go-test-development](../go-test-development/SKILL.md) for the failure evidence.
  6. Confirm RED with the focused command and capture the output:
         go test ./internal/core/l0/...
         go test -run 'TestReaderRejectsTraversal' ./internal/schemas
     Never skip this step. A test that was only written is not RED evidence.
  7. Canary a test added to already-working code or a named security negative control:
     break the production guard, confirm the assertion fails, restore it. Bound manual
     mutation canaries to the step's named security/invariant guards (typically 3–5) and
     newly added regression tests rather than hand-mutating dozens of lines.

GREEN
  8. Write the minimum implementation in the reserved tree.
     - No speculative abstraction. No extra exported symbol for a future phase.
     - Add package documentation and exported doc comments as you create identifiers.
     - Keep imports inside the layer table from
       [docs/layout.md](../../../docs/layout.md).
  9. Run the focused test again. All cases pass.
  10. Fix the source, never the assertion. Do not add `t.Skip` or suppress a case.

REFACTOR
  11. With tests green:
      - Extract meaningful literals into named constants (`mnd`).
      - Introduce a consumer-side interface for an injected dependency.
      - Remove a duplicated block (`dupl`).
      - Split a function above complexity 15.
      - Keep the package in its layer and the imports inside the contract.
  12. Run the focused test again. Still green.
  12a. **Pre-review self-check (before CI/review):**
       1. Hostile strings: feed `internal/testutil/hostile` corpora (invalid UTF-8, `Cc`/`Cf`
          controls, bidi, non-characters, non-ASCII whitespace, blank values, path traversal)
          through every decoded or rendered field.
       2. Numeric bounds: verify `0`, negative, `NaN`, `±Inf`, `MaxInt64`, `MaxSafeJSInt`,
          and nano-USD overflow on *both* parsed inputs and derived estimates/math.
       3. Failure classification: keep cancellation, pre-send policy refusal, pre-send dial
          failure, and post-write uncertainty distinct.
       4. Config defaults vs. explicit authoring: verify an explicit authored value that
          happens to match a default is not misclassified as omitted/derived.
       5. Distinct timers and limits: keep separate durations (such as retry backoff vs.
          circuit cooldown) in separate fields and tests.
       6. Fuzz smoke run: for any new parser, decoder, cost converter, or terminal formatter,
          add a `Fuzz*` target seeded with `internal/testutil/hostile` and run
          `go test -fuzz=<Target> -fuzztime=5s ./<pkg>` before review.

CI
  13. make fmt            → gofmt and goimports report nothing
  14. go vet ./...        → or `make vet`, both modules
  15. make layercheck     → leaf, schemas, l0, testutil, cgo and walk rules pass
  16. make lint           → pinned golangci-lint and formatter diff
  17. make test           → CGO_ENABLED=1 go test ./...; skip it when step 22 follows,
                            because make check runs the same suite. RACE=1 adds -race
  18. make conformance    → when a frozen suite or its reader changed
  19. make parsers        → when parser behavior or a decision case changed
  20. make inventory      → when a ported area or its classification changed
  21. make build          → host build plus linux/amd64; make build-all adds the other
                            release targets when a platform file or build tag changes
  22. make check-step / make check → `make check-step` for `internal/`-only steps, or
                            `make check` for `cmd/`, cutover, and multi-tree steps (see
                            [gate tiers](../../../docs/tooling.md#gate-tiers)), plus the
                            cross-repository gates of the commit skill whose trigger the
                            change meets

Coverage (only when the user explicitly requests measurement)
  24. Run `go test -cover ./...` for the focused packages and record the delta. Do not add
      coverage to a hook, a workflow or a default local gate.

COMMIT
  25. Use [commit](../commit/SKILL.md). The subject carries the type and scope; the body
      carries `what:`, `rationale:`, `tests:`, `who:` and `impact:`, plus `plan:` for a
      phase step. `tools/commitmsg` validates the message.
  26. A phase step commits through the parent orchestrator from the parent checkout. Do not
      commit this repository first.

Do / Don't
- ✅ Write the test before the source. RED first, always.
- ✅ Use one table with named cases for related behavior.
- ✅ Use `t.TempDir()` for files and `t.Cleanup()` for resources.
- ✅ Use `t.Setenv()` for environment changes; it restores the value automatically.
- ✅ Put passive fixtures under `testdata` and copy them into a disposable tree when the
  test must mutate them.
- ✅ Canary every new assertion: break what it names, confirm red, restore.
- ✅ Cover error paths and boundary values, not just the happy path.
- ✅ Use `go test -race` for any concurrent behavior.
- ✅ Implement the full consumer interface in a fake; keep it in one helper file.
- ✅ Record the exact command and result in the plan step.
- ❌ Write the source before the test. No exceptions.
- ❌ Call a network service, a real clock or a real repository in a unit test.
- ❌ Use `time.Sleep` for synchronization. Wait on a channel, a WaitGroup or a condition.
- ❌ Leave `t.Skip` or a commented-out case in a committed file.
- ❌ Weaken an assertion to get a pass.
- ❌ Pin a literal count of repo-defined state: number of cases, inventory entries, layer
  rules or exports. Derive it from the source of truth.
- ❌ Use `os.Chdir` without `t.Chdir`, or write a tracked repository path from a test.
- ❌ Add Deno, TypeScript or a Deno command to this repository.

Related
- [next-steps](../next-steps/SKILL.md) — runs this cycle per plan step
- [fix-bug](../fix-bug/SKILL.md) — regression test first for a defect
- [refactor](../refactor/SKILL.md) — structure-only change with tests green
- [plan](../plan/SKILL.md) — creates the step this cycle implements
- [review-phase-code](../review-phase-code/SKILL.md) — verifies the result against the plan
- [commit](../commit/SKILL.md) — structured message after the gates pass

Workflow chain:
  plan → review-phase-plan → **go-tdd-workflow** (per step, via next-steps) → review-phase-code
````

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, gate and cross-repository commit rules
- [docs/layout.md](../../../docs/layout.md) — reserved trees and import rules
- [docs/tooling.md](../../../docs/tooling.md) — gate list, formatters, linter and vulnerability scanning
- [docs/style.md](../../../docs/style.md) — local Go style additions

## Output format

1. CONTEXT: package, reserved tree, test file and the helpers selected.
2. RED evidence: exact command, failing case name, compiler or assertion message.
3. GREEN evidence: exact command and the passing case count.
4. REFACTOR summary: constants extracted, interface introduced, duplication removed.
5. Gate results: `make fmt`, `make vet`, `make layercheck`, `make lint`, `make test`, plus
   `make conformance`, `make parsers` or `make inventory` when touched.
6. Coverage delta only when measurement was requested: before and after percentage.
7. Commit payload (use [commit](../commit/SKILL.md)).

## Examples

- `#go-tdd-workflow Add table cases for ValidateSuite then implement the verifier`
- `#go-tdd-workflow Cover the layer checker traversal cases (missing file, escape, symlink)`
- `#go-tdd-workflow Implement the conformance scorer with a frozen two-case suite`
- `#go-tdd-workflow Fix a parser panic on an empty document, regression test first`

## See also

- [go-test-development](../go-test-development/SKILL.md) — placement, fixtures, assertion sensitivity and edge cases
- [go-development](../go-development/SKILL.md) — layers, DI, constants and anti-patterns
- [go-review-code](../go-review-code/SKILL.md) — ten-phase review of the finished change

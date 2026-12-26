---
name: go-test-development
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Go Test Development"
description: Write Go tests and fixtures that match the exaix-go layer and gate conventions.
short_summary: "Write Go tests and fixtures under the exaix-go conventions."
version: "1.1.4"
topics: ["go", "testing", "fixtures"]
qwen_skill: go-test-development
---

````text
Key points

- A test that cannot fail is worse than no test. It certifies the package as covered and
  stops anyone looking again. Canary every test: break what it names, confirm red, restore
  (§Assertion sensitivity).
- Happy-path-only tests miss integration bypasses, partial-failure states and malformed-input
  crashes. Cover the six edge case dimensions (§Edge case coverage).
- A test's wall time is a budget, not an accident. Never `time.Sleep` for an effect that has
  a readiness signal, and never redo work a helper already did (§Execution-time budget).
- A literal count of something the code defines (case count, inventory size, layer rules,
  export count) breaks on every legitimate change and checks nothing. Derive it from its
  source of truth (§Assertion sensitivity, anti-pattern 9).
- Do not pin historical phase state in a standing test. A parent plan, phase number, phase
  status, historical commit or old caller path is evidence, not a live contract
  (§Historical phase state).
- A green focused test is not proof of a runtime caller. Grep for the production call site.

See also
  Layout and layers → [docs/layout.md](../../../docs/layout.md)
  Gates and tools    → [docs/tooling.md](../../../docs/tooling.md)
  Style              → [docs/style.md](../../../docs/style.md)
  Dependencies       → [docs/dependencies.md](../../../docs/dependencies.md)
  Factory model      → [docs/factory-model.md](../../../docs/factory-model.md)

Unified helpers (prefer over bespoke setup):
  - t.TempDir()                   — per-test directory, removed automatically
  - t.Cleanup(func(){...})        — teardown that runs on every exit path
  - t.Setenv("K","V")             — temporary environment, restored automatically
  - t.Chdir(dir)                  — temporary working directory, restored automatically
  - httptest.NewServer(handler)   — real HTTP boundary without a remote service
  - exec.CommandContext(ctx, ...) — child process with a bounded lifetime
  - testing.F                     — fuzz target with a fixed seed corpus; run `-fuzztime=5s`
                                    on any new parser, decoder, cost converter or terminal formatter
  - internal/testutil/hostile     — reusable hostile strings (`Cc`/`Cf`/bidi/UTF-8/blank/paths),
                                    numeric bounds (`NaN`/`±Inf`/nano-USD overflow/`MaxSafeJSInt`),
                                    and reflected-secret corpora (importable by `_test.go` outside `leaf`)
  - fieldSensitivityViolations    — decoder property check in `internal/schemas`: change each authored leaf and
                                    require the decoded field of the same name to change alone. Add a decoder
                                    to `factorySubjects` or `realFileKinds` instead of writing literals.

Mocking: a fake implements the consumer interface in full. A fake of a production seam
also enforces the real component's refusals (mode, scope, size and authorization checks),
or a contract test runs the same cases against the fake and the real component. A fake that
accepts what the real component refuses proves a path that production never takes.
No generated mock dependency without a recorded decision. No real network, real clock or real reference checkout in a
unit test. Conformance input is frozen JSON, never a live parent process.

Live and process-boundary tests

  A behavior that reads the process environment, starts or drives a built binary/daemon,
  crosses a worker or container boundary, calls a real provider or reloads runtime state
  needs an executed test at that boundary in addition to unit tests:
  - gate the live test with explicit environment inputs; a skipped live test is not a pass.
    When a criterion requires the test, CI sets a variable that turns the skip into a failure;
  - keep the production order and the default configuration. A test that holds an event or
    changes a default says so, and a second case runs without that change;
  - use the built binary and the real subprocess/container boundary where the platform
    permits;
  - assert the resulting journal, file or output and run the real verifier;
  - record the command, the final production commit and the result.
  When the live environment is unavailable, record the behavior as pending verification
  instead of claiming it passed.

Canonical prompt (short):
"Write table-driven Go tests for {package}. Put them next to the source as `_test.go`,
use `t.TempDir` and `testdata`, canary each assertion, and run `go test -race`."

Test target map (deterministic source-to-test)

  internal/<layer>/foo.go        → internal/<layer>/foo_test.go
  internal/<layer>/foo.go        → internal/<layer>/foo_internal_test.go (unexported logic)
  cmd/<entry>/main.go            → cmd/<entry>/main_test.go (in-process handler)
  tools/<tool>/main.go           → tools/<tool>/*_test.go
  tools/<tool>/testdata/...      → passive fixture, copied into a disposable tree
  Cross-package behavior         → test in the highest owning package
  Frozen reference behavior      → testdata/conformance/<suite>/suite.json replay

Mandatory placement
  - `_test.go` lives next to the package under test. Go has no separate test tree.
  - `testdata/` holds passive input only. Go tooling ignores it, so a fixture never joins a
    build.
  - Never put a test under `docs/`, `port/` or a generated directory.
  - Search for an existing helper file before creating a second one in the same package.
  - A tool fixture used to prove a violation lives under the tool's own `testdata` and is
    copied to a disposable checkout. Never mutate the committed fixture in place.

Coverage measurement is manual-only. Only an explicit user request authorizes
`go test -cover ./...`. Do not add coverage to a hook, a workflow or a default gate.

Assertion sensitivity — a test that cannot fail is worse than no test

  A tautology's assertion holds whatever the named code does. It is worse than missing
  coverage: absent coverage is visible, a green tautology certifies the package and stops
  anyone looking. THE CANARY RULE — mandatory for every new or edited test: before calling
  it done, break what it names (delete the line, invert the condition, drop the flag),
  re-run, confirm red, restore. Stayed green? It tests nothing the name claims — fix the
  test. First confirm that the break applied (`git diff --stat` shows it) and that the red
  is an assertion failure, not `[build failed]`. Record a subtle canary in the commit body.

  A COMPILE ERROR IS NOT ASSERTION EVIDENCE. A RED of `undefined: Symbol` proves the test
  is wired to a missing symbol; the assertions never ran. Once the symbol exists, break the
  implementation and confirm the ASSERTION fails. The same rule applies to a test added to
  already-working code: there is no natural RED, so the canary is the only evidence.

  ASSERTION CHOICE — prefer useful failure output without changing the test's meaning.
  - Use `t.Fatalf("got %v, want %v", got, want)` or `t.Errorf` with the case name.
  - Never wrap a substring or membership check in a bare boolean failure that hides the
    actual value; always print `got` and `want`.
  - Do not repeat an identical function call across adjacent assertions; capture the result
    once and assert its fields.
  - Reference exported sentinel errors (`errors.Is`) and constants rather than restating
    their string literals in tests.
  - Move multi-line structured fixtures (JSON/YAML/TOML/Markdown > ~15 lines) into
    `testdata/` instead of inlining giant string literals.
  - Name test files after the behavior or source file under test, never after a phase
    number (e.g., never `phase_287_*_test.go`).
  - Use `errors.Is(err, ErrX)` for a sentinel and `errors.As(err, &typed)` for a typed
    error. Do not compare error strings when the category is the contract.
  - Compare a struct field by field when a failure should name the field. A whole-struct
    `reflect.DeepEqual` prints both values but hides which field moved.
  - `reflect.DeepEqual` treats a nil slice and an empty slice as different. State which one
    the contract requires, or compare with an explicit predicate.
  - A named boolean alone does not improve diagnostics. Preserve the true/false
    expectation, the message and the evaluation count.
  - Test a constant through a consumer's behavior. Compare its value only when the value
    is the contract, and derive the expectation independently.
  - Keep large structured fixtures in `testdata`, not in a string literal in the test body.

  ANTI-PATTERN CATALOGUE — all observed in this repository family:
    1. **Restating a constant against itself** — `if CodeNotFound != "NOT_FOUND"`. Passes
       whether a producer ever emits it. Assert the value is PRODUCED and OBSERVED, not
       spelled as it is.
    2. **Deriving the expectation from the input** — a parity gate that builds its expected
       list from the same identifiers it checks can never fail. Read one side from the
       frozen manifest or schema, the other from the artifact under test.
    3. **Asserting the test's own scaffolding** — asserting a `t.Cleanup` you wrote ran, or
       a fixture you just built has the fields you just set. Drive the production entry
       point and assert ITS observable effect.
    4. **Testing the standard library or a third-party module** — a test that imports
       nothing from `github.com/dostark/exaix-go` pins Go or the YAML library, not your
       handler. Untested OUR code hides behind tested THEIR code.
    5. **Assertions true by construction** — `if got == nil` on a non-pointer return, a
       disjunction satisfied by either branch, `if len(x) > -1`. One exact assertion over
       three vague ones.
    6. **A fixture that tests only the convenient layout** — a single-file package, one
       platform, one build tag, one call frame. Same-package cross-file resolution, a
       platform-suffixed file, a cgo file under `cmd/exaix_native` or a three-frame call
       chain then goes unexercised. A fixture must exercise the DOMINANT real-world layout.
       Ask of each fixture: "what real-world shape would this still pass on?" If the answer
       is "a shape users do not have", add the shape they do. Corollary: `layercheck`
       skips `vendor`, VCS directories and `testdata`; a fixture path must not collide with
       that ignore list or discovery silently skips it.
    7. **A name or docstring that outruns the body** — `TestLayerCheckRejectsCgo` in a file
       that never invokes the checker. The name is a claim; honour it or rename it.
    8. **A proxy assertion that passes while the claimed property is violated** — a claim
       about ORDER, BYTE IDENTITY or a STRICT REDUCTION must assert exactly that property,
       not a surrogate (a character multiset survives order changes; a non-zero drop count
       survives non-final drops). Use exact equality or strict `<`. Also: **zero-test files
       and assertion-free bodies** — a `_test.go` with no `TestXxx`, `FuzzXxx`,
       `BenchmarkXxx` or `ExampleXxx`, or a body that is one comment. Delete it.
    9. **Pinning a literal count of repo-defined state** — `if len(cases) != 22`,
       `if len(entries) >= 200`, a ceiling that must equal the measured value. Every
       legitimate add or cleanup breaks it, and the fix is to edit the number, so the test
       records a fact and checks nothing. Derive the expectation from its source of truth
       (the manifest, the frozen suite, the registry or the catalog). Compare the explicit
       set or ordered list, so a change shows as a diff. Write a "the corpus loaded" guard
       as `> 0`, followed by the per-item loop. Fail a ratchet on a RISE only, and report a
       fall without failing. Keep a literal when it is a format (a 40-character SHA) or data
       the test seeds itself. A count in a test name or comment ("all 18 rules") goes stale
       the same way: leave it out.

  HISTORICAL PHASE STATE — evidence, not a contract

  A test must not read the parent `exaix-dev-docs/planning/phase-*.md`, a phase registry,
  phase evidence or a frozen plan table as its source of truth. Do not pin phase statuses,
  phase numbers, historical commit hashes, old caller paths or a plan's frozen inventory. A
  later refactor that moves a caller or renames a file is not a regression. Test current
  behavior, stable symbols or a committed live baseline. If a historical fact is a live
  policy, store it as data (for example a locked digest baseline), not as a parse of the
  plan doc. When a test fails only because a phase doc is stale, delete the historical
  assertion rather than editing the doc to satisfy it.

  The FROZEN CONFORMANCE SUITE and the recorded parser decision cases are different: they
  are committed reference contracts. Pin them by digest exactly as the gates do. They are
  the port's independent oracle, not historical phase state.

  SWEEPING AN EXISTING SUITE — run over a directory before trusting coverage. Every hit is
  a CANDIDATE; verify by reading. A full interface fake, a table-driven helper and a
  legitimate real-process test are noise.

      # files registering no test at all
      for f in $(rg -l "" -g '*_test.go' <dir>); do \
        rg -q '^func (Test|Fuzz|Benchmark|Example)' "$f" || echo "NO TESTS: $f"; done
      # test files importing nothing from this module
      rg -L --files-without-match 'github.com/dostark/exaix-go|"\.\./' -g '*_test.go' <dir>
      # assertion-free bodies
      rg -L --files-without-match 't\.(Error|Errorf|Fatal|Fatalf|Fail|FailNow)' \
        -g '*_test.go' <dir>
      # a constant compared to its own name
      grep -rPn --include='*_test.go' 'if\s+(\w+)\s*!=\s*"\1"' <dir>
      # literal sizes of collections — formats and seeded data are noise
      grep -rPn --include='*_test.go' '(len|cap)\([^)]*\)\s*(,|==|>=|>)\s*[0-9]{2,}' <dir>
      # skipped cases and sleeps
      rg -n 't\.Skip|time\.Sleep' -g '*_test.go' <dir>

  A file with a raw NUL byte classifies as binary and is SKIPPED by rg/grep — it looks like
  a zero-test file while holding many. Write `\0` as an escape, never as a literal byte.
  Run the WHOLE set: each pattern catches a live instance the others miss.

  WHEN YOU FIND ONE — do not delete on sight. A tautology is often the visible end of dead
  production code. In order: (a) find what it CLAIMS to cover; (b) check the path is
  reachable and consumed; (c) if so, write the sensitive test and canary it; (d) if not, fix
  or remove the dead path under [go-tdd-workflow](../go-tdd-workflow/SKILL.md) (failing test
  first); (e) only then delete, saying what replaced it. When deleting a test file, grep for
  it — parent planning docs cite test paths as evidence.

  TEST-RUN EVIDENCE — an exit code is not proof the intended tests ran. Retain output that
  names a non-zero selected case count and the pass/fail counts. In Go:
  - `go test` with no matching `-run` regex still exits 0 and runs zero cases. Treat zero
    selected cases as a failed verification; use `-v` and confirm the case names appear.
  - Use `-count=1` when the cache would hide a rerun.
  - Cite the package and the test name in the plan step.
  Treat `/tmp` as a scratch location, not the sole proof artifact. Copy decisive logs to a
  durable, phase-named output directory and cite that path.

Verification method selection — match the method to the defect

  Use a property test when a rule must hold for varying inputs. Compare with the
  independent reference when porting a contract. A fixed case can use an example.

  | Method               | Use when                                               | Required control                                                |
  | -------------------- | ------------------------------------------------------ | --------------------------------------------------------------- |
  | Example-based        | One behavior, one known input and output               | A canary that breaks the behavior                               |
  | Property-based       | A rule applies to a family of inputs                  | Independent property, bounded generation, reproducible inputs |
  | Differential         | A replacement must match an independent reference      | Expectation from the frozen suite; investigate every difference |
  | Fuzz                 | Malformed input is the defect model                    | `testing.F` seed, bounded `-fuzztime`, minimized failing input  |
  | Mutation (selective) | Assertion sensitivity is uncertain                     | A named mutation set and a bounded run; no new dependency       |

  Build valid values from seeds with a bounded loop or `testing.F`. Vary independent
  inputs and include boundaries. Call the public Go API and assert the relation.
  For a partial config override, check that the supplied value reaches the output
  and compare the rest with the omitted-input result. Report the seed or minimized
  input and show that dropping or misrouting a value makes the test fail.

  For each proposed test, record:
  - The required outcome or Falsification Matrix row the test guards. A test that guards
    neither is not added.
  - Behavior and the production entry point that must show it.
  - The independent oracle or contract that supplies the expected value.
  - Substituted dependencies and what they hide. Each hidden property names the test that
    covers it with the real component, or becomes a residual row in the plan.
  - What the test cannot establish.

  An example-based test remains the right default for a fixed table or a simple formatter.
  Do not add a fuzz or mutation campaign without a named defect it detects.

  Keep RED → GREEN → REFACTOR, canaries, placement, deterministic seeds, shared helpers and
  bounded runtime. Do not assert incidental internal structure. Keep interaction checks when
  retry, ordering or authorization is the contract. Do not ban fakes or delete tests
  automatically.

Edge case coverage — mandatory test dimensions

  Every feature that takes input, crosses a layer boundary or composes operations MUST test
  each applicable dimension. A dimension applies when a required outcome or a Falsification
  Matrix row depends on it. Happy-path-only planned tests are incomplete; a missing
  applicable dimension is a Testing gap.

  1. **Invalid or malformed input** — every flag, config value, JSON field and case field at
     its type boundary: empty string, missing required field, negative or zero where it must
     be positive, overflow, invalid UTF-8, truncated document. Assert a clear error, never a
     silent zero value or a panic.
  2. **Integration paths** — two features together (layercheck walk plus parse; suite
     digest plus case scoring; parser normalization plus null preservation). Isolation tests
     do NOT prove the combined path; that is where bypasses hide.
  3. **Partial or mid-operation failure** — step K of N fails; the preceding steps roll back
     or are reported; no silent partial state. For a multi-file write, prove the temporary
     file is removed and the target is unchanged.
  4. **Round-trip fidelity** — serialization paths (struct → JSON → struct, YAML document →
     typed value → normalized value) survive a full round-trip. Watch absent versus null,
     integer width, date and timezone.
  5. **Idempotency and stability** — repeated identical input yields identical output; also
     test "unchanged when input unchanged". A replay of the same frozen suite must not
     mutate bytes or add files.
  6. **Resource cleanup** — files, child processes, HTTP bodies and goroutines are released
     on success AND failure via `defer` or `t.Cleanup`. A leaked goroutine detected by
     `-race` is a defect, not noise.

Execution-time budget — avoid time bottlenecks

  Slow tests push the suite out of the local loop and hide the next regression behind
  minutes of waiting. The two dominant costs are blind waiting and redoing work a helper
  already did. Find the hotspot before optimizing:
      go test -v ./... 2>&1 | rg '^\s*--- (PASS|FAIL):' | sort -k3 -rn | head
  Then read the slowest test and ask: is it waiting on a signal it could observe, or
  repeating a build, copy or setup that is already done?

  1. **Replace a blind wait with a readiness signal.** Wait on a channel close, a
     `sync.WaitGroup`, a condition or a bounded poll with `t.Deadline()` as the ceiling.
     Never loop forever and never `time.Sleep` for a goroutine to start.
     Never use a fixed time as a pass or fail condition or as a trigger: no `time.After`
     failure branch, no elapsed-time assertion and no `time.AfterFunc` that cancels. End
     the wait on the event or on `t.Context().Done()`, so a regression fails through
     `go test -timeout`. When an event wait replaces a timed bound, disable every other
     path that can fire the event, such as a backstop deadline or a context-bound close.
     Then canary by removing only the behavior under test.
  2. **Do not redo what a helper already did.** A fixture copy, a compiled test binary or a
     parsed schema is built once per package (for example in `TestMain`) and reused. Check
     the helper before adding another setup step. A new `cmd/exaix` test uses the shared
     builds in [built-binary tests](../../../docs/tooling.md#built-binary-tests).
  3. **Run independent I/O concurrently.** When a test makes several independent calls,
     issue them in goroutines with a `sync.WaitGroup` and a buffered error channel. Preserve
     error attribution: name the failing operation in the returned error. Serialize only
     when order is a contract the test asserts.
  4. **Prefer the in-process path when the test does not need the real subprocess.** A
     compiled binary costs startup on every spawn. Where the assertion is about logic, call
     the handler in-process. Keep at least one real-subprocess test per boundary.
  5. **Mark independent cases `t.Parallel()`.** Do not mark a case parallel when it uses
     `t.Setenv`, `t.Chdir`, binds a fixed port, writes a shared path or depends on process
     state. Bind `:0` and read the assigned port when a listener is required.
  6. **Give each test its own `t.TempDir()` with the child binary**, linked to the package
     build. Never write a binary into the repository. Never change the shared build: a test
     adds files beside its link, not to the linked file.

  A time win is not done until the same tests still pass. Re-run the changed files and the
  owning package, confirm identical pass and fail counts, then record before and after in
  the commit body. Deleting a wait is safe only when a real signal replaced it.

Live subprocess teardown — mandatory precautions

  Any test that starts a real child process (a built binary, `go run`, or a tool under
  `tools/`) MUST guarantee the process is dead before the test returns, on every exit path.
  - **Use `exec.CommandContext` with a timeout context.** Cancel in `t.Cleanup` so a failing
    assertion still stops the process.
  - **Always await `cmd.Wait()`.** A kill signal without a waited status can return while
    the process still lives.
  - **Kill the process group when the child spawns descendants.** Set `SysProcAttr` for the
    process group and signal the group, not only the leader.
  - **Capture the exit status and the output.** A test that ignores the exit code proves
    only that the binary was launched.
  - **Verify with a real diagnostic, not "tests passed":** `pgrep -af <binary>` before and
    after, from a clean baseline. A survivor with a deleted working directory is orphaned.

Advanced patterns
  - Duplication: `dupl` reports repeated blocks. Extract a helper or a table; do not raise
    the threshold.
  - Security: put rejection-by-validation cases in `<package>_security_test.go`, named
    `TestSecurity...`, and run `go test -run 'Security' ./...`. Cover traversal, injection,
    exfiltration, a leaked environment and an unbounded read.
  - Performance: a `testing.B` benchmark with `-benchmem`. Measure before changing.
  - Golden files: only when the package already owns an update flag; never add a new golden
    mechanism for one test.
  - Check-then-act races: start two goroutines that request the SAME never-seen key, join
    them, and assert the fake recorded one load, not two. For an eviction-versus-in-flight
    case, hold one call behind a channel the test controls, drive the pressure, assert the
    fake's calls, release, then join. `go test -race` must be clean.
  - Fuzz: a `testing.F` target with a seed corpus from `testdata`; bounded `-fuzztime`;
    minimize and commit a failing input as a regression case.

Organization
  - `_test.go` next to the package; one helper file per package when setup is shared.
  - `testdata/` for passive input; `tools/<tool>/testdata` for a fixture that proves a gate
    violation.
  - `testdata/conformance/<suite>` for a frozen reference suite.

Deduplication: search similar case names, compare tables, merge unique cases into the
canonical table, delete the duplicate.

Env vars
  - `t.Setenv` for a test override; it restores the previous value and forbids `t.Parallel`.
  - `EXAIX_GO_LINT_CACHE` for the verified linter cache; a test must tolerate an empty cache.
  - `VULN_DB`, `GOWORK`, `GOTOOLCHAIN`, `CGO_ENABLED` are gate controls, not test inputs.
  - No `DENO_*` or `EXACTL_*` variable exists in this repository.

CI pitfalls
  - Run both modules: the root and `editionstub`. A change that ignores the nested module
    fails `make vet`, `make tidy` or `make lint`.
  - `GOWORK=off` in a gate. Do not rely on a developer workspace file.
  - `make test RACE=1` uses `CGO_ENABLED=1` for the race detector; `make ci` and the
    phase-closing check set it. A host without a C toolchain cannot run the race suite;
    report it, do not silently drop `RACE=1` where a gate requires it.
  - `GOTOOLCHAIN=local` in CI. Do not download a toolchain during a gate.
  - Platform suffixes (`_linux.go`, `_windows.go`) and build tags are real inputs. A test
    asserts behavior for the host target; a cross-target claim needs the layer check or a
    build.
  - No test reaches the network or the parent checkout. Frozen JSON only.
  - `make check` refuses an unstaged tracked change. Stage or revert before running it.
  - Do not treat a cached `go test` result as fresh evidence; use `-count=1`.

Private state
  - Prefer an external `package foo_test` for the public contract.
  - A same-package test may read an unexported helper, but do not use reflection or `unsafe`
    to reach a private field. A test that needs a private value usually points to a value
    that should be observable behavior.
  - Do not export a symbol only for a test. Inject the behavior instead.

Output format
  1. Test files created or modified, with the package and the test names.
  2. Helpers and fixtures used.
  3. Exact test command and the selected case count.
  4. Canary result per new assertion (broken, red, restored).
  5. Coverage result only when measurement was requested.

Examples
  #go-test-development Add table cases for the suite digest verifier
  #go-test-development Write security cases for path containment in the conformance reader
  #go-test-development Cover partial failure when the second of three files fails to write
  #go-test-development Add a fuzz target for the YAML presence-aware normalizer
````

## Parallel isolation for repo-mutating tests

- A test that changes the working directory must use `t.Chdir` so the change is restored. A
  bare `os.Chdir` leaks into every later test in the package.
- A test that writes a tracked repository path is a defect. Write under `t.TempDir()` and
  copy the fixture in. Whole-tree tools must never observe a half-written committed file.
- A test that uses `t.Setenv` cannot call `t.Parallel`. Environment is process-global even
  when the API restores it.
- A test that binds a listener uses `:0` and reads the assigned address. A fixed port
  collides with a parallel package or an unrelated process.
- A test that downloads or runs the pinned linter must tolerate a cold cache and must not
  write a shared user path outside `EXAIX_GO_LINT_CACHE` or `t.TempDir()`.
- A test that proves a `layercheck` or `depguard` violation copies one fixture from
  `tools/layercheck/testdata` into the matching path of a disposable checkout. It never
  edits the committed fixture and never runs the checker over the live repository with the
  bad file in place.
- A test that pins a tool version or archive digest must change in the same commit as the
  lock file it mirrors.

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, test, gate and commit rules
- [docs/layout.md](../../../docs/layout.md) — reserved trees, import rules and fixture locations
- [docs/tooling.md](../../../docs/tooling.md) — pinned linter, formatters, vulnerability scan and gate list
- [docs/style.md](../../../docs/style.md) — doc comments, error wrapping and complexity limits

## See also

- [go-tdd-workflow](../go-tdd-workflow/SKILL.md) — the RED → GREEN → REFACTOR cycle that consumes these tests
- [go-development](../go-development/SKILL.md) — layers, dependency injection and constants
- [go-review-code](../go-review-code/SKILL.md) — test coverage is reviewed in Phase 8

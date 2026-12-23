---
name: refactor
agent: general
tools:
  - read_file
  - write_file
  - patch_file
  - search_files
  - run_command
scope: dev
title: "Refactor Go Code (#refactor)"
description: Refactor Go code for clarity, testability or maintainability without changing behavior.
short_summary: "Refactor Go with small interfaces, constructor injection, named constants and zero behavior change."
version: "1.1.1"
topics: ["go", "refactoring", "code-quality", "maintenance", "layers"]
qwen_skill: refactor
---

```text
Key points

- No behavior change: tests pass BEFORE and AFTER.
- Small interfaces beat broad ones. Define an interface where it is consumed, not where
  it is implemented.
- Constructor injection: pass dependencies into a struct; do not call a package global
  or a singleton from inside a method.
- Extract numeric and string literals to named constants. Use one constant per concept.
- Keep imports inside the layer table. A refactor must not introduce a forbidden edge.
- Depth and locality first: a wrapper that only forwards calls is not an improvement. Walk
  the 7-Rung Decision Ladder and obey the Never-Cut List ("fewer lines, never less care")
  in [attack-overengineering](../attack-overengineering/SKILL.md) when trimming abstractions,
  dead layers, or ceremony so real security and crash-safety guards stay intact.
- Material interface change? Compare the current design and two feasible alternatives.
- No Deno or TypeScript source in this repository.

Canonical prompt (short):
"Refactor {package or tool} for {goal: clarity | testability | interface extraction |
performance}. No behavior change. Go tests must pass before and after."

Patterns

  1. Small interface extraction
     Before: func Run(service *Service) error
     After:  type Runner interface { Run() error }
             func Run(r Runner) error

  2. Constructor injection
     Before: func (s *Service) Do() { db := globalDB() }
     After:  type Service struct { db Store }
             func NewService(db Store) *Service { return &Service{db: db} }

  3. Constant extraction
     Before: if len(args) != 2 { os.Exit(2) }
     After:  const expectedArgs = 2
             const exitUsage = 2

  4. File path containment
     Before: path := filepath.Join(root, input)
     After:  path := filepath.Join(root, input)
             if !contained(root, path) { return ErrEscape }
             info, err := os.Lstat(path)
             if err != nil || info.Mode()&os.ModeSymlink != 0 { return ErrEscape }

  5. Package decomposition
     A package with mixed concerns or a function above complexity 15 is a candidate.
     Move one cohesive concern at a time. Keep the original package as the composition
     point when callers must stay stable.

  6. Table-driven test extraction
     Replace repeated setup with one table and one helper. Keep each case name explicit.

Depth and locality (before extracting)

  - Depth: does the new interface hide complexity, or only forward calls?
  - Locality: does the change put related decisions in one place?
  - Caller cost: does it reduce what each caller must know?
  - Deletion question: if the module vanished, would complexity spread across callers?
  A pass-through wrapper is not an improvement. Fewer parameters alone do not prove a
  better interface.

  Material interface change: compare the current design and two feasible alternatives.
  For each record one caller, one failure path, invariants, error behavior, hidden
  complexity, dependency strategy and the test boundary. Recommend one with reasons.

Security check (refactor touching paths, downloads, subprocesses, cgo)

  - Keep the containment check before any open, create, remove or execute.
  - Keep the timeout and size bound on a network read.
  - Keep argument arrays; never build a shell string.
  - Keep `import "C"` inside cmd/exaix_native.
  - Keep the Layer 0 I/O ban. A refactor must not move os/net/os-exec/syscall into l0.

Gates

  go test ./path/to/package
  go test -race ./path/to/package   (when the package has concurrent code)
  make lint
  make layercheck
  make conformance       (when a frozen suite is touched)
  make check

Do / Don't

- ✅ Run the tests before and after.
- ✅ Keep one behavior change per commit.
- ✅ Define interfaces at the consumer.
- ✅ Name constants and remove repeated literals.
- ✅ Run `make layercheck` after moving code.
- ✅ Keep the diff reviewable.
- ❌ Change behavior without a test change.
- ❌ Add a wrapper that only forwards calls.
- ❌ Introduce a forbidden layer import.
- ❌ Replace a containment check with a string comparison.
- ❌ Add Deno or TypeScript source to this repository.
- ❌ Use `git commit --no-verify`.

Output format

1. Refactor goal and non-goal.
2. Behavior-preservation evidence: tests before and after.
3. Structural change and why it improves depth or locality.
4. Layer and security check result.
5. Gate results.
6. Commit payload.

Workflow chain: #review-code or #review-phase-code → **#refactor** → #commit

Related

- [Go development](../go-development/SKILL.md)
- [Go test development](../go-test-development/SKILL.md)
- [Go review](../go-review-code/SKILL.md)
- [Security audit](../audit-security/SKILL.md)
- [AGENTS.md](../../../AGENTS.md)
- [Layout](../../../docs/layout.md)
```

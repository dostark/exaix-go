---
name: attack-overengineering
agent: general
tools:
  - read_file
  - write_file
  - patch_file
  - search_files
  - run_command
scope: dev
title: "Attack Overengineering (#attack-overengineering)"
description: Audit and simplify Go plans, specifications, or code to remove unnecessary abstractions, ceremony, and duplicate machinery while preserving real security and product guarantees.
short_summary: "Identify and eliminate overengineering in Go plans and code without weakening real security or product boundaries."
version: "1.1.0"
topics: ["go", "architecture", "simplification", "review", "planning"]
qwen_skill: attack-overengineering
---

```text
Key points

- Proportional code: "Write the least code that does the job completely: fewer lines,
  never less care." Walk the 7-Rung Decision Ladder in order and stop at the first rung
  that works.
- Separate EARNED complexity (real security boundaries and product functionality) from
  ACCIDENTAL overengineering (ceremony, speculative seams, duplicate tooling, and
  re-implemented standard behavior).
- Obey the Never-Cut List below strictly: never weaken security boundaries, crash-safety
  guards, input validation, or explicit acceptance criteria to shrink LOC.
- Attack everything else that adds lines of code, build latency, or indirection without a
  proportional, active product consumer.
- When rejecting bloat in a review or plan audit, issue an actionable refusal that names
  the exact cheaper ladder rung to use instead of vague "too complex" feedback.
- Works in two modes:
  1. Plan mode (before coding): strip overengineering from Specifications and phase plans
     while keeping step manifests, dependencies, and real acceptance criteria intact.
  2. Code mode (existing Go packages): inspect `git diff --stat`, measure LOC and real
     production callers first, catch unrequested destructive changes, remove dead
     abstractions and pass-through glue, and verify zero behavior regression.
- Do not add a new interface, subpackage, custom protocol, custom lexer, formal proof, or
  checker tool unless it passes both the 7-Rung Decision Ladder and the Simplicity Gate.

Canonical prompt (short):
"Run #attack-overengineering on <plan or package>. Separate earned security/product
complexity from unnecessary abstractions, ceremony, and dead code, then simplify cleanly."
```

## 7-Rung Decision Ladder (Stop at the First Rung That Works)

Before writing new Go code or adding a plan step, walk these rungs strictly in order and
**stop at the first rung that completely satisfies the requirement**:

1. **Write nothing:** If the requirement is unstated, speculative, or only for a future
   edition/phase, leave it out.
2. **Reuse existing project code:** Use an existing helper or contract in `internal/core`,
   `internal/platform`, or `internal/schemas` rather than writing a parallel copy.
3. **Use the Go standard library:** Prefer `net/http`, `os.Root`, `log/slog`, `slices`,
   `maps`, `errors`, `io.LimitReader`, and `go test -fuzz`.
4. **Let the platform or external tool do it:** Delegate to SQLite (`UNIQUE`/`CHECK`
   constraints, `PRAGMA user_version`, `BEGIN IMMEDIATE`), hardened host `git` plumbing,
   Podman default seccomp + `--network=none`, or `.golangci.yml` (`depguard`/`forbidigo`).
5. **Use an already-declared dependency:** Reuse a pinned module already in `go.mod`
   before proposing a new one.
6. **Write one inline function or concrete type:** Keep the implementation direct with no
   single-implementation interface, wrapper type, or micro-package.
7. **Write a new abstraction or package last:** Only after a second active production
   consumer or genuine OS/network/trust boundary proves the need.

## Never-Cut List (Fewer Lines, Never Less Care)

Never delete, bypass, or weaken any item on this list while simplifying plans or trimming
code:

- **Security boundaries:** daemon-only credential custody, DNS-pinned SSRF/egress checks
  and CIDR caps, OCI container isolation (`--network=none`, non-root) for untrusted
  code/command execution, `os.Root` path containment, `SO_PEERCRED` peer-UID checks,
  hardened host `git` plumbing (`D47`), and F12 immutable protected-path enforcement.
- **Crash-safety and data-loss guards:** atomic temp-file + rename writes, `flock`
  single-instance locks, SQLite `BEGIN IMMEDIATE` single-use decision transactions,
  compare-and-swap Git ref updates, and Ed25519 signed journal hash chains.
- **Input and resource bounds:** bounded fail-closed decoders, `io.LimitReader` /
  `http.MaxBytesReader` caps, explicit timeouts, and context propagation.
- **Explicit requirements and error handling:** every explicit acceptance criterion, error
  wrapping (`%w`), and negative/security test asserting a real guard.

## Simplicity Gate (Ask Before Adding)

Before introducing a new interface, package, wrapper, tool, build tag, or formal component,
answer four questions with source evidence:

1. **Active caller:** Does a real production caller need this *in the current phase*? If
   the answer is "a later phase or future edition might use it", defer it.
2. **Standard library or existing tool:** Does Go's standard library (`net/http`, `os.Root`,
   `log/slog`, `go test -fuzz`), SQLite (`PRAGMA user_version`), `git`, or `golangci-lint`
   already solve 90% of this? If yes, do not build a bespoke replacement.
3. **Real trust boundary:** Does this abstraction enforce a genuine OS, network, secret, or
   untrusted-input boundary, or does it only copy fields and forward calls inside one process?
4. **Deletion test:** If this layer, struct copy, or custom checker vanished, would the
   resulting code be shorter, clearer, and equally safe?

If any answer fails, do not build it — or delete it.

## The 9 Overengineering Anti-Patterns to Attack

| # | Red Flag | Why It Hurts | Idiomatic Go Replacement |
| --- | --- | --- | --- |
| 1 | **Formal verification (Dafny/SMT) for simple branching logic** or adapters where Go pre-computes predicates/sentinels and re-computes error causes | Massive generated Go, adapter impedance, runtime allocations, and external toolchain tax for ~50 lines of branching rules | Direct pure Go in `internal/core/l0/` backed by exhaustive table tests and `go test -fuzz` |
| 2 | **Custom meta-tooling & migration bookkeeping** duplicating `golangci-lint`, `go test`, or adding `planwitness`/inventory/doc-grep ceremony | Minutes of duplicate gate latency and high maintenance drag with no runtime benefit | Standard `golangci-lint` (`depguard`/`forbidigo`), `go test ./...`, `go build ./...`, `govulncheck`, and ordinary `*_test.go` fixtures |
| 3 | **Echo-chamber containers & redundant inner confinement** (spinning up Podman to echo trusted daemon JSON, inner Landlock inside an already-locked container, 6-container startup qualification) | Heavy container latency, fake-OCI shims, and complex reclaim code without isolating untrusted code | Reserve OCI containers strictly for untrusted code/command execution; run trusted daemon LLM calls directly; use a fast `podman info` check |
| 4 | **Interface, micro-package, and adapter sprawl** (single-implementation interfaces, logger wrappers, <100 LOC single-caller packages, 10+-field config bags, 3-layer identical struct copies, dynamic string-keyed decoder maps) | Forces massive wiring boilerplate and hundreds of lines of fake stores in tests | Accept concrete types until a second real implementation exists; fold tiny one-caller packages; share canonical structs; call typed decoders directly |
| 5 | **Bulk-ported unused code & premature edition/multi-tenant seams** (unused enums/schemas with 0 prod callers, empty `sdk/`/`runtime/`/`editionstub/` modules, Team RBAC before Solo ships) | Dead code still compiles, lints, and slows every refactor; speculative APIs lock in wrong shapes | Port symbols and build extension seams strictly on demand when a real caller ships |
| 6 | **Synthetic multi-tenant capability/lease engines or repeated envelope hashing** inside a single local process (e.g., re-hashing JSON envelopes twice per file read or validating an in-process permit 3×) | Simulates distributed policy theater for one local user while duplicating `os.Root` path walks | One shared `os.Root` safe-file helper and a single-pass direct permission check |
| 7 | **Hand-rolled Unix-socket JSON-lines RPC protocols** (manual line framing, per-op byte caps, custom disconnect goroutines, manual `jsontext.Value` unpacking) | Hundreds of brittle lines re-implementing framing, routing, cancellation, and size limits | Standard `net/http` over `net.UnixListener` with `SO_PEERCRED` (`ConnContext`) and `http.MaxBytesReader` |
| 8 | **Custom SQL lexers for DDL token-pinning & self-referential `_checksum` rows** (including on disposable FTS caches) | Fragile schema checks and custom recovery code with no real tamper defense | `CREATE TABLE IF NOT EXISTS` + `PRAGMA user_version`; delete and rebuild disposable caches on mismatch |
| 9 | **Re-implementing external tools or brittle prose-grep tests** (custom Git tree hashing, `.gitignore` wildmatch compilers, unused JSON Schema validators, exact-version Git shims, Markdown substring-grep tests) | Thousands of lines duplicating mature tools and tests that break on wording edits | Delegate to hardened `git` or stdlib; enforce minimum-capability checks cleanly; test real CLI/runtime behavior instead of Markdown prose |

## Structural & Design-Drag Lens (Combine With Overengineering Audits)

Overengineering ("too much machinery") and poor design ("wrong shape for real code") are
evaluated together in one sweep under the same Never-Cut List. Flag these 5 structural
maintenance-drag smells alongside the 9 overengineering anti-patterns above:

| # | Design-Drag Smell | Signal | Preferred Fix |
| --- | --- | --- | --- |
| 1 | **God file** | `> 600` prod LOC mixing 3+ distinct responsibilities (e.g., wire structs, protocol framing, prompt templates, business rules, audit formatting) | Split along natural domain responsibilities with clear file boundaries |
| 2 | **God dependency struct** | `> 12` injected fields on a `Startup` / `*Config` struct | Group cohesive collaborator clusters into small value structs (e.g., `ExecutionRuntime`) and delete unused fields |
| 3 | **Hand-rolled parser duplicating an existing `go.mod` dependency** | Custom YAML/TOML/JSON parser or serializer duplicating `github.com/goccy/go-yaml`, `pelletier/go-toml/v2`, or `encoding/json` | Delegate to the existing dependency (e.g., `yaml.MapSlice` / AST for ordered YAML) under the package's layer boundary |
| 4 | **Bug-preserving or runtime-alien port cargo-culting** | Pinning known reference bugs (e.g., URL-stripping comment regex), JS UTF-16 code-unit slicing in Go, or hardcoded TypeScript paths (`src/shared/schemas/`) in Go core logic | Fix the defect with a TDD regression test and write idiomatic UTF-8 Go |
| 5 | **High-churn fragile coupling** | Files requiring synchronized multi-file edits across unrelated layers on every feature step | Consolidate shared structs and remove pass-through adapter layers |

**Prioritization rule:** Rank combined findings by `(Change Frequency × Pain) ÷ Blast Radius`.
Refactor a poorly designed module only when it causes real defects, slows active/upcoming
phases, or can be deleted cleanly without regressing behavior; leave untouched stable code
alone. Run `make audit-bloat` (manual-only) to gather the quantitative signals first.

## Mode 1 — Attacking Overengineering in a Plan or Specification

1. Read the full plan or Specification, its Decision Ledger, and the existing Go code it
   touches.
2. Separate load-bearing product and security requirements from accidental machinery:
   - Mark real security invariants and observable user/operator outcomes as **KEEP**.
   - Flag every occurrence of Anti-Patterns 1–9 as **REMOVE**, **SIMPLIFY**, or **DEFER**.
3. Edit the plan surgically:
   - Remove or simplify overengineered steps, decisions, tools, and speculative seams.
   - Replace bespoke protocols, lexers, inner confinement layers, or Dafny additions with
     their idiomatic Go equivalents.
   - Record concise simplification decisions in the plan's Decision Ledger explaining what
     was dropped and what real guarantee was preserved so implementers do not re-add it.
   - Keep step numbering topological, `depends_on` accurate, and every `# step-manifest`
     YAML block valid.
4. Validate in the parent checkout:
   - Run the parent `scripts/check_step_manifests.ts <plan>` check, parent
     `scripts/markdown_lint.ts`, and parent `deno task check:md-path`.

## Mode 2 — Attacking Overengineering in Go Code

1. Inspect diff scope and measure before editing: run `git diff --stat` to check touched
   files against declared scope, count production vs. test LOC, and grep for real
   production callers (excluding `_test.go` and `tools/inventory`).
2. Check for unrequested destructive changes ("Delete check"): flag unexpected SQL
   `DELETE`/`DROP`, `os.RemoveAll`, or file deletions outside declared scope.
3. Identify high-leverage deletions or consolidations (dead exported symbols, single-impl
   interfaces, pass-through adapters, duplicate helpers, redundant checks) and name the
   exact cheaper rung on the 7-Rung Decision Ladder.
4. Apply TDD-safe simplification in small, verifiable batches:
   - Obey the Never-Cut List (never weaken security, crash-safety, or error assertions).
   - Delete dead code and collapse pass-through layers cleanly.
   - Run focused `go test -count=1 ./<packages>`, `make check-step` (or `make check` when
     touching `cmd/`, `tools/`, or `Makefile`), and `go run ./tools/agentsdoc`.

## Do / Don't

- ✅ Preserve every genuine security boundary and observable product capability.
- ✅ Name concrete file paths, symbols, and call sites before proposing a removal.
- ✅ Replace complex ceremony with standard library primitives (`net/http`, `os.Root`,
  `PRAGMA user_version`, `log/slog`, `go test -fuzz`).
- ✅ Record why an abstraction was removed or deferred so future reviews do not re-add it.
- ❌ Strip real SSRF, credential custody, container execution isolation, or atomic I/O
  safeguards in the name of simplicity.
- ❌ Break `# step-manifest` blocks, `depends_on` chains, or Markdown links when trimming a
  plan.
- ❌ Invent a new meta-tool or framework to "simplify" an old one.

## See also

- [plan](../plan/SKILL.md) — apply this skill before locking a phase plan
- [review-phase-plan](../review-phase-plan/SKILL.md) — flag overengineering during plan review
- [go-development](../go-development/SKILL.md) — idiomatic Go design and layer boundaries
- [refactor](../refactor/SKILL.md) — behavior-preserving code cleanup
- [docs/layout.md](../../../docs/layout.md) — reserved trees and boundary rules

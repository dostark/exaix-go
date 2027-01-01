---
name: review-phase-plan
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Review a Go Phase Plan"
description: Focused 4-gate pre-implementation review of a Go phase plan with guaranteed <= 3-round convergence.
short_summary: "Focused 4-gate Go plan review (security, architecture/reachability, owner decisions, anti-overengineering) with binary verdict and guaranteed <= 3-round convergence."
version: "2.1.0"
topics: ["go", "workflow", "plan", "security"]
qwen_skill: review-phase-plan
---

# Review a Go Phase Plan (`v2.1.0` — 4-Gate Convergent Review)

Pre-implementation review makes a Go phase plan **safe and unambiguous to implement** in
**at most 3 rounds** (typically 1–2). Do **not** treat a Markdown plan as a Go compiler:
struct field layouts, unexported helper signatures, prose event tables, and exact test-case
wording belong to Go compilation, TDD, and Stage 2 Step Review — never to plan-review churn.

---

## Core Rules

1. **Read real Go source before filing any blocker.** A claim about unreadable code is
   `⛔ UNVERIFIED`, never a finding. Check `git submodule status` if a dependency is missing.
2. **Binary Verdict Rule (Phase 9A 5-part Readiness Score is permanently retired):**
   - Verdict is **`✅ READY TO IMPLEMENT`** iff:
     - `0` open `🔴 Critical` gaps
     - `0` open `🔒 Security` gaps
     - `0` open `### Owner Decisions`
     - `scripts/check_step_manifests.ts` passes for every step
   - **`🟡 Feasibility`, `🟠 Testing`, and `🔵 Conceptual` findings NEVER block
     `READY_FOR_IMPLEMENTATION`.** Record them under `### Implementation Notes (Non-Blocking)`
     for the Step Implementer and Step Reviewer; never trigger a plan-remediation cycle for them.
3. **Cap Round-1 blockers at ≤ 8 high-signal `🔴`/`🔒` findings.** Fix trivial typos, wrong
   paths, or narrow mechanical wiring in-place under `### In-Place Fixes` instead of opening
   a blocker.
4. **Replace — never append — the prior `## Pre-Gap Analysis` section on re-review.** Keep
   the active plan concise (target ≤ 350 lines) so downstream subagents stay focused.

---

## The 4 Blocking Gates (Strict Review Scope)

Every blocking gap (`🔴` or `🔒`) MUST belong to one of these four gates:

### Gate 1 — Security & Trust Boundaries (`🔒 Security`)
Check only load-bearing security boundaries:
- Container/sandbox isolation (`--network=none`, `--read-only`, cgroups, UID separation,
  no candidate-writable paths trusted for validator verdicts).
- Credential custody (`platform/credential`, no secrets in URLs/logs/env, no auth-file scraping).
- Network / SSRF / egress (`platform/egress` sole outbound `net/http`, DNS re-check, pinned
  hosts, `local_only` taint enforcement, `localapi` `forbidigo` outbound ban).
- Filesystem containment (`os.Root`, `O_NOFOLLOW`, symlink/hardlink/traversal guards).
- Authority / approval boundaries (single-use `RunTx`, SoD, F12 tamper-stop, MCP refusal).
- Persisted security contract: for every persisted security-sensitive artifact or value the
  plan changes, name every runtime reader and require the same digest or binding validation,
  or state why that reader needs none.

### Gate 2 — Architecture & Reachability (`🔴 Critical`)
Check only load-bearing structural viability:
- Real entry-point wiring path (`cmd/exaix` → package) and non-deferrable built-binary
  cutover step (no production-dead packages, no forward-deferral chains).
- Missing load-bearing data flow across a boundary (e.g., an approved artifact/digest never
  passed to its consuming step).
- Existing failure-path trace: for every new outcome or control branch added to an existing
  function, trace the existing failure or refusal path it bypasses.
- Readiness probe semantics: for every health, readiness or status surface, the plan states
  the probe source per dependency (probed live at call time or checked statically at
  construction) and the behaviour when a dependency fails after startup, or records an
  explicit accepted static limitation. A missing statement is an Implementation Note; the
  static choice alone never blocks.
- Synchronous lifecycle hooks: for every notifier, hook or callback invoked synchronously
  from a lifecycle or critical path (park, commit, admission, shutdown), the plan states
  the worst-case delay to its caller (its named deadline), the failure effect on the caller
  outcome, and the synchronous-versus-async justification. A missing statement is an
  Implementation Note.
- Planned-symbol reachability: reconcile every new exported symbol or interface method named
  in Actions, Architecture Notes or Planned Tests against a production caller or a
  Reachability Ledger row.
- Layer / `cgo` / `depguard` boundary violations (`internal/core/l0` zero I/O, no `import "C"`
  outside `cmd/exaix_native`).
- Duplicate infrastructure (plan rebuilds something `internal/` already owns).
- Valid `step-manifest` on every `### Step N` heading (topological `depends_on < step`).

### Gate 3 — Owner Decisions (`🔴 Owner-Gated`)
- Surface unresolved scope, cost, or UX tradeoffs in one `### Owner Decisions` list so the
  owner can answer in a single batch. Do not guess.

### Gate 4 — Anti-Overengineering (`In-Place Cut` or `Implementation Note`)
- Apply [attack-overengineering](../attack-overengineering/SKILL.md): cut speculative
  abstractions, single-implementation wrappers, frozen `configstore` admin keys (`NG-D15`),
  Dafny proofs for simple branching, retired TS-parity (`Phase 2F`) / conformance-corpus
  (`Phase 5`) ceremony, and brittle Markdown substring-grep tests.

---

## Explicitly Out of Scope (NEVER Open Blocking Gaps For These)

Leave these to the Go compiler (`make check`, `make layercheck`, `make lint`), TDD
(`go test -race`), and Stage 2 Step Review:

- Unexported helper names, internal file layout, or exact struct field/method lists.
- Exact `log/slog` record tables or correlation-field prose consistency.
- Falsification Matrix wording verbosity or enumerating every unit test input in prose.
- Legacy TypeScript parity (`§2K` / `Phase 2F`) or `tools/conformance` / `make inventory`
  bookkeeping (retired for Exaix New Gen plans).
- Adding new keys to frozen `internal/platform/configstore` (`NG-D15`).
- Step workload micro-splitting unless a single step genuinely spans >2 independent subsystems.

---

## Strict 3-Round Monotonic Convergence Ratchet

| Round | Allowed Scope | Allowed New Gaps | Exit Behavior |
| --- | --- | --- | --- |
| **Round 1** | Full Gate 1–4 audit of the plan against Go source | `🔴` and `🔒` only (≤ 8 blockers); `🟡`/`🟠`/`🔵` go to Implementation Notes | `READY_FOR_IMPLEMENTATION` if 0 `🔴`/`🔒`/Owner Decisions; else `GAP_REMEDIATION_IN_PROGRESS` |
| **Round 2** | **Closure-only re-review** of the remediation diff and touched security/architecture boundaries | **ONLY** unclosed Round-1 `🔴`/`🔒` or a **new `🔴`/`🔒` regression** introduced by the remediation diff. **Strictly forbidden** from opening `🟡`/`🟠`/`🔵` or re-auditing untouched sections. | `READY_FOR_IMPLEMENTATION` if 0 `🔴`/`🔒`; else narrow Round-2 remediation |
| **Round 3** | **Final Arbiter (Hard Exit)** | Zero new gap hunting. Verify remaining Round-2 `🔴`/`🔒` closures only. | If a narrow contract fix remains with no design ambiguity, **apply it in-place** and mark `READY_FOR_IMPLEMENTATION`. Otherwise escalate the exact unresolved `🔴`/`🔒` to the owner as a binary choice and **stop**. |

---

## Output Format (Written Into the Plan)

Replace any prior `## Pre-Gap Analysis` section with this compact block, bump the plan
version, update frontmatter `status:`, and commit planning changes per [commit](../commit/SKILL.md):

```markdown
## Pre-Gap Analysis — <ISO date> — Round <1|2|3> — Verdict: <✅ READY TO IMPLEMENT | ⚠️ GAPS FOUND>

- **Blocking Gaps:** `<N>` 🔴 Critical, `<M>` 🔒 Security, `<K>` Owner Decisions.
- **Manifest Check:** `scripts/check_step_manifests.ts` passed (`<X>/<X>` steps).

### Blocking Gaps (🔴 / 🔒 only)

| ID | Step(s) | Severity | Gate | Finding & Required Contract Fix |
| --- | --- | --- | --- | --- |

### Owner Decisions
*(Omit if none.)*

### In-Place Fixes
*(Trivial/mechanical fixes applied directly during this review.)*

### Implementation Notes (Non-Blocking — For Step Implementer / Reviewer)
*(Concise bullets for `🟡`/`🟠`/`🔵` hints; never blocks `READY_FOR_IMPLEMENTATION`.)*
```

---

## Related

- [Plan](../plan/SKILL.md) — plan structure and `step-manifest` format
- [Remediate plan gaps](../remediate-plan-gaps/SKILL.md) — closes `🔴`/`🔒` blockers without prose bloat
- [Phase pipeline](../phase-pipeline/SKILL.md) — enforces the 3-round convergence ratchet
- [Attack overengineering](../attack-overengineering/SKILL.md) — anti-bloat guardrail

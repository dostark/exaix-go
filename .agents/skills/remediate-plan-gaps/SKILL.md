---
name: remediate-plan-gaps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Remediate Go Plan Gaps"
description: Close blocking 🔴 Critical and 🔒 Security gaps in a Go phase plan concisely without prose pseudo-code bloat.
short_summary: "Close blocking 🔴 and 🔒 gaps in a Go phase plan by stating contracts/invariants concisely (no prose pseudo-code) and verifying cited Go symbols."
version: "2.0.1"
topics: ["go", "workflow", "plan"]
qwen_skill: remediate-plan-gaps
---

# Remediate Go Plan Gaps (`v2.0.0` — Contract-Only, Anti-Bloat)

Close **only** the open `🔴 Critical` and `🔒 Security` blockers (plus recorded owner
decisions) in the parent plan's `## Pre-Gap Analysis`. Do **not** edit Go source files,
and do **not** bloat the plan with Markdown pseudo-code.

---

## Core Rules

1. **Close blockers only (`🔴`, `🔒`, Owner Decisions).** Do **not** open new scope, touch
   steps with no open blocker, or chase non-blocking `### Implementation Notes`.
2. **State contracts and invariants — NEVER write Go pseudo-code in Markdown.**
   - ✅ Good: *"Validator writes its verdict to a daemon-owned path outside candidate-writable
     `/staging`, parsed on the trusted host."*
   - ❌ Bad: Inventing 8 new Go struct definitions, 20 field lists, unexported helper names
     (`MeasureWorkTree`, `oci.DiscoverTrustedNames`), or 100-line `slog` tables in prose.
   - Keep the active plan lean (**target ≤ 350 lines**). If a plan has grown past ~450 lines,
     tighten verbose prose rather than adding more.
3. **Verify every existing Go path and symbol you cite (`grep`).** If you name an existing
   file or symbol in `exaix-go`, confirm it exists before committing. Never invent paths
   like `daemonhost/client.go` without checking `ls`/`grep`.
4. **Respect Exaix New Gen boundaries:**
   - Never add new keys to frozen `internal/platform/configstore` (`NG-D15`).
   - Never add retired TS-parity (`§2K`), `tools/conformance`, or `make inventory` rows.
   - Keep `step-manifest` YAML fences intact and verify with `scripts/check_step_manifests.ts`
     (check `grep -c '^step: '` equals `### Step N` count; top-level fence count is even).
5. **Replace — never stack — prior remediation logs.** Keep at most one concise 5–10 line
   `## Remediation Record` summarizing each closed `🔴`/`🔒` ID and the contract edit made.
6. **Status & Version:**
   - Bump the plan version.
   - When every `🔴`/`🔒` blocker is closed, set `status: RE_REVIEW_REQUIRED` (only
     `review-phase-plan` sets `READY_FOR_IMPLEMENTATION`).
   - If an owner decision is still needed, ask all owner questions in **one batch** and set
     `status: GAP_REMEDIATION_IN_PROGRESS`.

---

## Workflow

1. **Ingest:** Read the plan, `## Pre-Gap Analysis`, and `exaix-go/AGENTS.md` / `exaix-go/docs/layout.md`.
2. **Batch Owner Questions:** If `### Owner Decisions` is non-empty, pause and ask the owner
   once before editing.
3. **Remediate `🔴` and `🔒` in order:**
   - Edit only the affected step's Actions, Architecture Notes, Planned Tests, or Success
     Criteria with the exact security/architecture contract fix.
   - If a fix changes a boundary contract (e.g., artifact path or digest carrier), update
     the directly consuming step's contract line too — nothing else.
4. **Self-Verify:**
   - Grep every existing `exaix-go` file/symbol referenced in your diff.
   - Run `deno run -A scripts/check_step_manifests.ts <plan>` from the parent checkout.
   - Run `deno run --allow-read --allow-write --allow-env scripts/markdown_lint.ts <plan>`
     (check-only; 0 errors).
5. **Commit:** Commit planning-tree changes and parent pointer per [commit](../commit/SKILL.md).

---

## Related

- [Review phase plan](../review-phase-plan/SKILL.md) — 4-gate convergent plan review
- [Plan](../plan/SKILL.md) — plan structure and `step-manifest` rules
- [Phase pipeline](../phase-pipeline/SKILL.md) — 3-round convergence loop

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
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: review-phase-plan
---

# Review a Go phase plan

Read the parent plan and every Go path it names. Compare the plan to
[AGENTS.md](../../../AGENTS.md), [layout](../../../docs/layout.md) and
[tooling](../../../docs/tooling.md).

## Check

- Every step has actions, notes, planned Go tests, criteria and a step manifest.
- The layer tree and cgo/addon boundary are named before packages land.
- The plan does not require Deno or TypeScript inside this repository.
- A conformance step names the suite, reference revision and digest checks.
- A parser step names the reference versions and the rejection categories.
- Owner-only actions are marked as owner-gated, not agent steps.
- Every step has a production caller or a Reachability Ledger row.

## Output

Write gaps into the parent plan as a Pre-Gap section with numbered findings. Classify
each as Critical, Security, Feasibility, Testing or Conceptual. Do not invent scope.

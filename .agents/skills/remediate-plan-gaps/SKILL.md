---
name: remediate-plan-gaps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Remediate Go Plan Gaps"
description: Close plan-level gaps in the parent Go phase plan.
short_summary: "Close plan-level gaps in the parent Go phase plan."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: remediate-plan-gaps
---

# Remediate Go plan gaps

This skill consumes findings from `review-phase-plan`.

## Procedure

1. Read each finding and the affected parent plan step.
2. Edit the plan actions, notes, tests or criteria. Do not renumber completed steps.
3. Append new remediation steps after the last step.
4. Add a valid `step-manifest` to every new step.
5. Bump the plan version and keep the status in gap remediation.
6. Run `deno run --allow-read scripts/check_step_manifests.ts <plan>` from the parent.

## Rules

- A remediation step must be implementable in Go with `make check`.
- Do not add Deno or TypeScript work inside this repository.
- A plan gap that requires an owner action is marked owner-gated.

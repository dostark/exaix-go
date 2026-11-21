---
name: next-steps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Next Steps"
description: Implement a parent phase plan one Go step at a time with evidence.
short_summary: "Implement a parent phase plan one Go step at a time with evidence."
version: "1.0.0"
topics: ["go", "plan", "workflow", "tdd"]
qwen_skill: next-steps
---

# Next steps

This is the Go variant of the parent step loop. The chain is:

`plan` → `review-phase-plan` → `next-steps` → `review-phase-code` → `remediate-plan-gaps`
or `remediate-code-gaps` → `commit` → `self-improvement`.

The parent owns the private planning tree and the conformance-case generator. This
repository contains no Deno or TypeScript source.

## Per step

1. Read the step's actions, success criteria and planned tests from the parent plan.
2. Verify the previous step's criteria before starting.
3. Write the failing Go test. Confirm RED.
4. Implement the minimum change. Confirm GREEN.
5. Run `make check` and the step's focused tests.
6. Re-read the criteria and annotate each with evidence.
7. Commit through the parent plan-step orchestrator.
8. After the step, run the review or self-improvement skill when the step exposes a gap.

## Stop conditions

- A criterion with no passing test or production call-site is not complete.
- A symbol with no production caller needs a Reachability Ledger row in the parent plan.
- A failing gate is fixed, not bypassed.
- Do not invent scope beyond the step.

## Parent links

Parent plans live under `exaix-dev-docs/planning/`. Verify those links from an initialized
parent checkout, not from this repository alone.

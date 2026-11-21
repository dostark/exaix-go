---
name: review-phase-code
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Review Go Phase Code"
description: Verify a completed Go phase against its parent plan and write gaps into the plan.
short_summary: "Verify a completed Go phase against its parent plan and write gaps into the plan."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: review-phase-code
---

# Review Go phase code

This is the Go variant of the parent post-implementation review.

## Read

Read the parent plan, then every Go file it names. Run the plan's focused Go tests and
`make check`. Do not trust a done marker without the source.

## Verify

- Each done criterion and test maps to real Go code and a passing test.
- Every symbol has a production caller or a Reachability Ledger row.
- Layer imports, cgo and the addon boundary pass `make layercheck`.
- Conformance fixtures are verified by digest, suite ID, reference and case set.
- Parser cases use the reference versions and stable error categories.
- No Deno or TypeScript source was added to this repository.
- An owner-gated deferral has a live ledger row.

## Gap output

Write the gap table, detailed entries and remediation steps into the parent plan.
Classify gaps as Critical, Security, Feasibility, Testing or Conceptual. Append remediation
steps after the last step and include a `step-manifest` for each. Update the plan version
and status.

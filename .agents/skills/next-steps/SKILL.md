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

## Per step

1. Read the step's actions, success criteria and planned tests from the parent plan.
2. Verify the previous step's criteria before starting.
3. Write the failing Go test. Confirm RED.
4. Implement the minimum change. Confirm GREEN.
5. Run `make check` and the step's focused tests.
6. Re-read the criteria and annotate each with evidence.
7. Commit through the parent plan-step orchestrator.

## Stop conditions

- A criterion with no passing test or production call-site is not complete.
- A symbol with no production caller needs a Reachability Ledger row in the parent plan.
- A failing gate is fixed, not bypassed.
- Do not invent scope beyond the step.

## Parent links

Parent plans live under `exaix-dev-docs/planning/`. Verify those links from an initialized
parent checkout, not from this repository alone.

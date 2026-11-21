---
name: refactor
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Refactor Go Code"
description: Refactor Go code without changing behavior.
short_summary: "Refactor Go code without changing behavior."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: refactor
---

# Refactor Go code

## Procedure

1. Capture the current passing tests.
2. Change one structural concern at a time.
3. Keep layer imports inside the contract.
4. Run the focused tests after each change.
5. Run `make check`.

## Rules

- No behavior change without a test change.
- No new dependency without a recorded decision.
- No Deno or TypeScript source in this repository.
- Preserve public contracts unless the plan requires a change.

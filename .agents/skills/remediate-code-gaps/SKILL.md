---
name: remediate-code-gaps
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Remediate Go Code Gaps"
description: Close code-level gaps found by the Go phase review.
short_summary: "Close code-level gaps found by the Go phase review."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: remediate-code-gaps
---

# Remediate Go code gaps

This skill consumes findings from `review-phase-code`.

## Procedure

1. Read the gap and its remediation step.
2. Write the failing Go test first.
3. Implement the minimum fix in the owning package or tool.
4. Run the focused test, then `make check`.
5. Run the affected conformance or inventory replay.
6. Mark the plan criteria and tests done with staged paths.
7. Commit the parent plan and this repository together through the parent orchestrator.

## Rules

- Do not bypass `make check` or the commit hook.
- Do not add Deno or TypeScript source to this repository.
- A gap is not closed because it is tracked. It is closed when the behavior and its test pass.

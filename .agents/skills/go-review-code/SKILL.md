---
name: go-review-code
agent: general
tools:
  - read_file
  - run_command
scope: dev
title: "Go Code Review"
description: Review Go changes for correctness, layers, tests, security and conventions.
short_summary: "Review Go changes for correctness, layers, tests and conventions."
version: "1.0.0"
topics: ["go", "review", "security", "layers"]
qwen_skill: go-review-code
---

# Go code review

## Checklist

- The package sits in its reserved tree and its imports pass `make layercheck`.
- No `import "C"` outside `cmd/exaix_native`.
- Layer 0 has no `os`, `net`, `os/exec` or `syscall` import.
- Every behavior change has a test that fails without the change.
- Error returns are checked. No silent ignore.
- Inputs, paths and subprocess arguments are validated.
- The change has a production caller or a Reachability Ledger row.
- The commit message follows `tools/commitmsg`.

## Evidence

Run `make check` and record the result. For a plan step, run the step's focused tests and
cite the file and test name. A green package test is not proof of a runtime criterion.

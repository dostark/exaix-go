---
name: fix-bug
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Fix a Go Bug"
description: Fix a Go defect with a failing regression test first.
short_summary: "Fix a Go defect with a failing regression test first."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: fix-bug
---

# Fix a Go bug

## RED

1. Reproduce the defect in a `_test.go` case.
2. Run the focused package test and confirm the intended failure.
3. Reduce the case to the smallest input.

## GREEN

1. Fix the source, not the assertion.
2. Run the focused test.
3. Run `go test -race ./...` and `make check`.

## Close

- Add the case to the owning test file.
- Record the root cause and the fix in the commit message.
- Do not weaken a test to get a pass.

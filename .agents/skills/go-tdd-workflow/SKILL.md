---
name: go-tdd-workflow
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Go TDD Workflow"
description: Run RED, GREEN, REFACTOR and verification for Go changes in exaix-go.
short_summary: "Run RED, GREEN, REFACTOR and verification for Go changes."
version: "1.0.0"
topics: ["go", "tdd", "testing"]
qwen_skill: go-tdd-workflow
---

# Go TDD workflow

## RED

1. Restate the step and its success criteria.
2. Add a `_test.go` case next to the package.
3. Run `go test ./path/to/package` and confirm the intended failure.
4. Fix a broken fixture, not the assertion.

## GREEN

1. Write the minimum implementation that passes.
2. Run `go test ./path/to/package`.
3. Do not skip a case to get a pass.

## REFACTOR

1. Remove duplication and keep the layer imports clean.
2. Run `go test -race ./...`.
3. Run `make check`.

## Verify

- A test that was only written or compiled does not satisfy the step.
- A green unit test does not prove a runtime caller. Grep for the production caller.
- Record the exact command and result in the plan step.

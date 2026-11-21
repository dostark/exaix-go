---
name: go-test-development
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Go Test Development"
description: Write Go tests and fixtures that match the exaix-go layer and gate conventions.
short_summary: "Write Go tests and fixtures under the exaix-go conventions."
version: "1.0.0"
topics: ["go", "testing", "fixtures"]
qwen_skill: go-test-development
---

# Go test development

## Placement

- Put `foo_test.go` next to `foo.go` in the same package.
- Put passive inputs under `testdata`. Go tooling ignores that directory.
- Put cross-package fixtures under `testdata` and copy them into a disposable tree.

## Style

- Prefer table-driven cases with a clear name per case.
- Assert behavior, not implementation details.
- Use `t.Fatal` for setup failures and `t.Errorf` for case failures.
- Keep test helpers small and share them through one helper file.

## Gates

- `go test ./...` for the focused package.
- `go test -race ./...` for the host race suite.
- `make check` for the full local list.

## Coverage

Coverage is a manual measurement. Do not add it to hooks or CI without an explicit
request.

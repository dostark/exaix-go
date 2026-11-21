---
name: plan
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Plan a Go Phase"
description: Create a Go phase plan with TDD steps, layers, gates and conformance evidence.
short_summary: "Create a Go phase plan with TDD steps, layers, gates and conformance evidence."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: plan
---

# Plan a Go phase

This is the Go variant of the parent plan skill. The phase document lives in the parent
`exaix-dev-docs` planning tree. The Go repository holds code, gates and fixtures.

## Step shape

Each step records:

- Goal and dependencies.
- Actions with exact Go paths.
- Architecture notes for layers, DI and the Factory classification.
- Planned Go tests and the gate commands.
- Success criteria with observable evidence.
- A `step-manifest` YAML block.

## Go requirements

- Reserve the layer tree before a package lands.
- Add a failing `_test.go` before behavior changes.
- Name the conformance suite or decision record when the step ports a reference area.
- Use `make check` as the local gate.
- Keep Deno and TypeScript out of this repository.

## Parent handoff

A plan-step commit spans the parent, the private planning tree and this repository. Use
the parent orchestrator from the parent checkout. Do not commit this repository first.

---
name: explore
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Explore the Go Codebase"
description: Map Go packages, layers, callers and gate ownership.
short_summary: "Map Go packages, layers, callers and gate ownership."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: explore
---

# Explore the Go codebase

## Read order

1. [AGENTS.md](../../../AGENTS.md)
2. [layout](../../../docs/layout.md)
3. [tooling](../../../docs/tooling.md)
4. The owning package and its `_test.go` files.

## Map

- Layer tree and package imports.
- Production callers and the Reachability Ledger rows.
- Gate target that checks the behavior.
- Conformance suite or parser decision that covers it.
- Owner-only action, if any.

## Output

Report the file, the symbol and the production caller. Do not infer a caller from a test.

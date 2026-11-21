---
name: go-development
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Go Development"
description: Develop Go packages in exaix-go under the layer, gate and plan conventions.
short_summary: "Develop Go packages in exaix-go under the layer, gate and plan conventions."
version: "1.0.0"
topics: ["go", "development", "layers", "gates"]
qwen_skill: go-development
---

# Go development

Read [AGENTS.md](../../../AGENTS.md), [docs/layout.md](../../../docs/layout.md) and
[docs/tooling.md](../../../docs/tooling.md) before editing.

## Procedure

1. Read the phase step and its success criteria in the parent plan.
2. Place the package in its reserved tree. Keep imports inside the layer table.
3. Write the failing Go test first, then the minimum implementation.
4. Run `make check`. Fix the first failing gate, not the test.
5. Record the evidence in the plan step and commit through the parent orchestrator.

## Rules

- No production package before its phase says so.
- No `import "C"` outside `cmd/exaix_native`.
- No `os`, `net`, `os/exec` or `syscall` in Layer 0.
- Use `log/slog` from the pinned Go distribution for logging.
- Do not add a dependency without a recorded decision.

## Factory model

Classification follows [docs/factory-model.md](../../../docs/factory-model.md). Every
ported area is keep, redesign, omit or move before it is ported.

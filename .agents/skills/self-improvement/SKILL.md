---
name: self-improvement
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Improve Go Agent Guidance"
description: Patch Go instructions when a repeated task exposes a guidance gap.
short_summary: "Patch Go instructions when a repeated task exposes a guidance gap."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: self-improvement
---

# Improve Go agent guidance

Use this skill when a task reveals a missing or wrong instruction in the Go guidance.

## Procedure

1. State the gap and the observable failure.
2. Read [AGENTS.md](../../../AGENTS.md) and the owning skill.
3. Patch the smallest instruction that prevents the failure.
4. Add a live example or command, not a narrative.
5. Run `go run ./tools/agentsdoc` and `make check`.
6. Keep parent public documents free of stealth-repository references.

## Rules

- Do not add a second copy of the layer or tooling rules.
- Do not add Deno or TypeScript guidance to this repository.
- A skill change needs a working internal link.
- Record a consequential decision in the parent plan or the owning doc.

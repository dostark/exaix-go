---
name: commit
agent: general
tools:
  - read_file
  - run_command
scope: dev
title: "Commit"
description: Create a structured commit message for exaix-go and the parent plan step.
short_summary: "Create a structured commit message for exaix-go and the parent plan step."
version: "1.0.0"
topics: ["go", "commit", "plan"]
qwen_skill: commit
---

# Commit

The commit-msg hook runs `tools/commitmsg`. CI runs the same tool over the PR range.

## Schema

```text
<type>(<scope>): <summary>

what: <what changed>
rationale: <why>
tests: <commands and result>
who: <identity>
impact: <component>: <detail>
plan: exaix-dev-docs/planning/<phase>.md#<step>
```

The `plan:` field is optional for work outside a phase plan. The component before the
colon in `impact:` must appear in `what:`. A commit that changes more than three files
needs at least two `what:` bullets. Separate multiple impact components with `;`.

## Plan steps

A plan step uses the parent orchestrator:

```bash
deno run -A scripts/commit_plan_step.ts <message-file> --commit
```

Do not commit `exaix-dev-docs` or `exaix-go` first. The orchestrator commits both child
repositories and records their gitlinks in the parent.

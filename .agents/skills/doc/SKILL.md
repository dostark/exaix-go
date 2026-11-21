---
name: doc
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Document Go Work"
description: Write Go documentation that links and validates.
short_summary: "Write Go documentation that links and validates."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: doc
---

# Document Go work

## Rules

- Put the result first.
- Use exact paths and commands.
- Link internal documents with relative Markdown links.
- Keep the parent public documents free of stealth-repository references.
- Do not duplicate the layer or tooling rules.

## Validate

```bash
go run ./tools/agentsdoc
make check
```

`tools/agentsdoc` checks skill frontmatter, aliases and internal links. The parent
documentation gates check the private planning tree.

---
name: audit-security
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Audit Go Security"
description: Audit Go inputs, paths, subprocesses, downloads and cgo.
short_summary: "Audit Go inputs, paths, subprocesses, downloads and cgo."
version: "1.0.0"
topics: ["go", "workflow"]
qwen_skill: audit-security
---

# Audit Go security

## Checklist

- Validate every path before opening or creating it. Reject absolute paths, `..` and
  symlinks where the contract requires containment.
- Bound network reads with a timeout and a maximum size before hashing or writing.
- Verify a downloaded artifact before execution.
- Do not build a shell command from input. Pass arguments, not a shell string.
- Check every error on a security-relevant path.
- Keep `import "C"` inside `cmd/exaix_native`.
- Do not log secrets or whole environment maps.
- A hostile case must fail through the real entry point, not only a unit helper.

## Evidence

Add a rejection-by-validation test for each new input path, download or subprocess.

---
name: audit-security
agent: senior-coder
tools:
  - read_file
  - search_files
  - run_command
  - patch_file
scope: dev
title: "Audit Go Security (#audit-security)"
description: Audit Go tools and packages for path traversal, injection, resource exhaustion, cgo and unsafe downloads.
short_summary: "Go security audit for paths, subprocesses, downloads, conformance inputs and the cgo boundary."
version: "1.1.0"
topics: ["go", "security", "owasp", "paths", "subprocess", "download", "cgo"]
qwen_skill: audit-security
---

```text
Key points

- This is a security audit, not a general code review.
- The threat model is hostile input to the Go tools: suite paths, case names, JSON
  payloads, download URLs, git arguments and file paths.
- Audit the boundary that validates the input before it reaches an open, create, remove,
  execute or network call.
- A check is real only when a hostile case fails through the real entry point with a
  validation error, not a missing-file or runtime crash.
- No Deno or TypeScript source lives in this repository. The parent owns the generator.
- Do not reference this private repository in parent public documents.

Canonical prompt (short):
"Run a Go security audit on <package or tool>. Map the input boundaries, apply the
nine-item checklist, classify findings and write TDD remediation."

Go attack surface map

| # | Surface | Entry point | Canonical control | Regression test |
| - | ------- | ----------- | ----------------- | --------------- |
| G1 | Conformance suite path and case paths | tools/conformance/main.go:readContained | reject absolute, `..`, backslash escape and symlink components; containment under the suite | tools/conformance/main_test.go |
| G2 | Conformance manifest and case JSON | tools/conformance/main.go:LoadSuite | schema, version, suite ID, generation digest, reference and case-set checks | tools/conformance/main_test.go |
| G3 | Linter download | tools/lint/main.go:download | pinned URL, SHA-256, timeout and maximum size before execution | tools/lint tests |
| G4 | Git subprocess | tools/commitmsg/main.go:git | fixed argument arrays; no shell string; range validation | tools/commitmsg tests |
| G5 | Inventory and parser JSON | tools/inventory, tools/parsers | schema, unique identity, class evidence and export coverage | tools/inventory, tools/parsers tests |
| G6 | Agent document links | tools/agentsdoc/main.go:links | containment under the repository or parent; reject escaping links | tools/agentsdoc tests |
| G7 | cgo/addon boundary | tools/layercheck plus .golangci.yml | `import "C"` only under cmd/exaix_native | tools/layercheck tests |
| G8 | Layer 0 I/O | tools/layercheck plus depguard | no os, net, os/exec or syscall in internal/core/l0 | tools/layercheck tests |
| G9 | Generated fixture publication | parent generator | immutable generation, digest, atomic manifest, writer lock | parent conformance tests |

Nine-item checklist

1. Validate every input before use. Reject empty, malformed, oversized and unexpected
   values.
2. Contain every path. Reject absolute paths, `..`, backslash escapes and symlink
   components. Check containment after cleaning.
3. Avoid injection. Pass argument arrays, not a shell string. Quote nothing that a
   subprocess will parse.
4. Keep network access pinned. Verify the artifact digest before execution.
5. Bound resources. Set a timeout and a maximum response/archive size.
6. Check every error on a security path. Do not swallow.
7. Keep secrets out of logs, errors and JSON. Do not print the environment.
8. Keep cgo inside cmd/exaix_native and Layer 0 free of platform I/O.
9. Add a rejection-by-validation test for every new control.

Known audit leads from the Phase 246 review

- The oracle adapter runs with `--allow-read` and no path list. Restrict it to the
  snapshot and adapter directory.
- The linter download uses `http.DefaultClient` and `io.Copy` with no timeout or size
  limit. Add both.
- The publication lock is a permanent `createNew` file. A crashed writer blocks the next
  run. Reclaim a stale lock after a bounded timeout.
- Inventory closure accepts any 64-hex replay digest. Bind it to the selected generation.
- The Go conformance reader does not compare the selected suite ID with the directory or
  generation manifest. Add the cross-check.

Do / Don't

- ✅ Read the source; never trust the plan's description of a control.
- ✅ Check every path, JSON payload, URL and subprocess argument.
- ✅ Require a hostile-case test for every control.
- ✅ Cite the OWASP category and the specific file/symbol.
- ✅ Keep the fix minimal and reuse an existing containment helper.
- ❌ Flag style as security.
- ❌ Accept "will fix later" for a security finding.
- ❌ Treat a missing file or a panic as proof the control fired.
- ❌ Add a bespoke check when a canonical helper exists.
- ❌ Add Deno or TypeScript source to this repository.

Output format

1. Scope and trust boundaries audited.
2. Findings table: ID, severity, surface, control, evidence, remediation.
3. Rejection-by-validation tests required.
4. Residual risk and owner-gated action.
5. TDD remediation steps written into the parent plan.

Workflow chain: #go-review-code or #review-phase-code → **#audit-security** → #fix-bug → #commit

Related

- [Go review](../go-review-code/SKILL.md)
- [Review phase code](../review-phase-code/SKILL.md)
- [Fix a bug](../fix-bug/SKILL.md)
- [Conformance corpus](../conformance-corpus/SKILL.md)
- [AGENTS.md](../../../AGENTS.md)
- [Layout](../../../docs/layout.md)
```

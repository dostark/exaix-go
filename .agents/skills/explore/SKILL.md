---
name: explore
agent: general
tools:
  - read_file
  - search_files
  - list_directory
  - run_command
scope: dev
title: "Explore the Go Codebase (#explore)"
description: Systematically explore a Go package, tool or flow to map dependencies, layers, callers and gate ownership.
short_summary: "Explore exaix-go with the layer map, Go tooling and layer-aware search."
version: "1.1.0"
topics: ["go", "exploration", "architecture", "layers", "discovery"]
qwen_skill: explore
---

```text
Key points

- Start with AGENTS.md and docs/layout.md: they carry the invariants, layer table and gate list.
- Use docs/tooling.md as the authoritative tool and target index.
- Prefer `rg` for exact symbols and `go doc` for exported API surface.
- Read package documentation (`doc.go`) and module headers before a full-file read.
- `make layercheck` is the authoritative import-boundary check.
- The parent owns the conformance generator and the exaport prototype. This repository is pure Go.
- Do not reference this private repository in parent public documents.

Canonical prompt (short):
"Explore {scope: package | tool | flow | layer} to answer: {question}.
Map dependencies, data flow, callers and gate ownership."

Navigation toolkit

  rg "<symbol>" --glob '*.go'                 # find a symbol
  rg "import \"" --glob '*.go'                # find imports
  go doc ./path/to/package                    # exported symbols
  go list -deps ./path/to/package             # transitive dependencies
  go list -f '{{.Dir}}' ./...                 # package roots
  make layercheck                             # layer and addon boundary
  make conformance                            # frozen suite replay
  make inventory                              # Factory classification
  make parsers                                # YAML/TOML decision replay

Layer map (from docs/layout.md)

  internal/leaf        → no internal imports
  internal/schemas     → only internal/leaf internally
  internal/core/l0     → no internal/core/l1, os, net, os/exec, syscall
  internal/core/l1     → lower layers only
  cmd/exaix_native     → only tree allowed to import "C"
  internal/platform    → platform seam
  runtime/             → public bootstrap and composition
  sdk/                 → public contracts
  tools/               → Go gate and replay tools

Architectural invariants

  - The parent TypeScript implementation is the reference; Go replays frozen JSON.
  - A generation is immutable and selected by one manifest.
  - Layers are import-order contracts, not directory conventions.
  - No Deno or TypeScript source lives here.
  - No production Go package lands before its phase plan says so.

Output format

  1. Scope confirmed (packages, tools and files in scope).
  2. Dependency graph (who imports what).
  3. Data flow summary.
  4. Layer ownership and boundary risk.
  5. Gate ownership (which target proves the behavior).
  6. Conformance or parser coverage.
  7. Gaps or inconsistencies found.
  8. Suggested next steps.

Do / Don't

- ✅ Read AGENTS.md, docs/layout.md and docs/tooling.md before an architectural conclusion.
- ✅ Use `go doc` for the public surface instead of reading every file.
- ✅ Run `make layercheck` for an import-boundary question.
- ✅ Check for a production caller, not only a test caller.
- ✅ Check whether a conformance suite or parser decision covers the area.
- ❌ Draw an architectural conclusion from one file.
- ❌ Conflate "file exists" with "actively used".
- ❌ Treat a test-only symbol as production wiring.
- ❌ Add Deno or TypeScript source to this repository.

Examples

- "#explore How does tools/conformance select and verify a suite?"
- "#explore Which packages may import internal/schemas?"
- "#explore What calls ParseAcceptance and how is it covered?"

Related

- [AGENTS.md](../../../AGENTS.md)
- [Layout](../../../docs/layout.md)
- [Tooling](../../../docs/tooling.md)
- [Factory model](../../../docs/factory-model.md)
```

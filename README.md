# exaix-go

Private target repository for the Exaix Go port (strategy D4).

## Status

Created 2026-11-19 as the port's owner prerequisite. GP-0a then added the Go 1.27.4 module,
`go.mod`, the public `sdk/` and `runtime/` packages, the role-dispatch command, the
`internal/platform` seam, the separate `editionstub/` module and `tools/exaport/`.
D24 returned **revise** because the cost pilot is tool-only; Phase 214 remains blocked.
There is no `reference/` submodule yet (GP-11). The TypeScript repository remains the shipping
implementation.

## Parent checkout

The TypeScript parent tracks this repository at `exaix-go/`. Initialize it with
`git submodule update --init exaix-go` from the parent. Its first gitlink uses
`8257d6b690ac6b8b698606948691eac4a6672d27` as the base for plan-step changes.

## Planned layout

The layout follows the port strategy §8.1:

- `cmd/` — edition entry points.
- `sdk/` — public contracts.
- `runtime/` — bootstrap and capability composition.
- `internal/` — implementation packages, including `internal/platform`.
- `tools/exaport/` — the temporary Deno readiness and conversion tool.
- `docs/CODE_STYLE.md` — Go guidance and the review checklist.
- `reference/` — the TypeScript repository pinned at `ts-reference` (read-only; added after
  GP-11).

Nothing writes into `reference/`. Selecting a new immutable `ts-reference-N` tag requires a
reviewed submodule pointer and manifest update.

## Work order

1. GP-0a: **complete with D24 revise.** The baseline manifest, preserved snapshot,
   scenario-verdict baseline, Go toolchain, edition stub, benchmarks, `exaport` prototype and
   two-arm cost pilot are recorded in `exaix-dev-docs/evidence/go-port/`.
2. GP-01: create the persistent `go-port` lines in the TypeScript repositories and record the
   trace baseline from the preserved snapshot. Blocked until the D24 revise is addressed.
3. GP-03 onwards: build `exaport` here and prepare the TypeScript reference on `go-port`.

The TS-side preparation phases are planned in `exaix-dev-docs` and refer to paths in this
repository.

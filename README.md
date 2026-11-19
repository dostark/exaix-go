# exaix-go

Private target repository for the Exaix Go port (strategy D4).

## Status

Created 2026-11-19 as the port's owner prerequisite for GP-0a. The W0a feasibility phase is
not started: there is no Go module, no `reference/` submodule and no `tools/exaport` yet.
The TypeScript repository remains the shipping implementation.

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

1. GP-0a: baseline manifest, preserved snapshot, scenario-verdict baseline, benchmarks and
   the `exaport` prototype; record the D24 proceed/revise/stop decision.
2. GP-01: create the persistent `go-port` lines in the TypeScript repositories and record the
   trace baseline from the preserved snapshot.
3. GP-03 onwards: build `exaport` here and prepare the TypeScript reference on `go-port`.

The TS-side preparation phases are planned in `exaix-dev-docs` and refer to paths in this
repository.

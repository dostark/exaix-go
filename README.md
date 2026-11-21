# exaix-go

Private target repository for the Exaix Go port (strategy D4). The TypeScript repository
remains the shipping implementation. From the first Go phase, preserve the required Exaix behavior and design
the Factory workflow together with its security boundaries. The
[Factory and security contract](docs/factory-model.md#security-and-the-factory-lifecycle)
defines how authorization, isolated attempts, validation and recovery fit together.

## Status

The Go 1.27.4 module, the public `sdk/` and `runtime/` packages, the role-dispatch
command, the `internal/platform` seam and the separate `editionstub/` module exist from
the feasibility work. Phase 246 added the Stage 0 foundation: the parent submodule, the
shared Make gates, the pinned linter, the layer checker, the vulnerability scanner, the
commit-message validator and the Go agent guidance.

No production Go package lands before its phase plan says so. There is no
`reference/` submodule yet (GP-11).

## Parent checkout

The TypeScript parent tracks this repository at `exaix-go/`. Initialize it with
`git submodule update --init exaix-go` from the parent. Its first gitlink used
`8257d6b690ac6b8b698606948691eac4a6672d27` as the base for plan-step changes.

## Layout

- `cmd/` — edition entry points, including the reserved `cmd/exaix_native` addon.
- `sdk/` — public contracts.
- `runtime/` — bootstrap and capability composition.
- `internal/leaf` — leaf layer with no internal imports.
- `internal/schemas` — schema layer that imports only leaf.
- `internal/core/l0` — Layer 0 with no Layer 1 or platform I/O imports.
- `internal/core/l1` — Layer 1 boundary.
- `internal/platform` — the platform seam.
- `tools/` — the linter bootstrap, the layer checker, the conformance replay, the
  inventory checker, the parser decision replay and the commit-message validator.
- `docs/` — [layout](docs/layout.md), [tooling](docs/tooling.md), [style](docs/style.md)
  and the [Factory model](docs/factory-model.md).

Nothing writes into a reference checkout. Selecting a new immutable `ts-reference-N` tag
requires a reviewed submodule pointer and manifest update.

This repository contains no Deno or TypeScript source. The parent owns the exaport
prototype and the conformance-case generator. The Go side consumes frozen JSON.

## Gates

```bash
make check        # local gate list
make ci           # the same list for CI
make hooks        # install the pre-commit and commit-msg hooks
make lint         # pinned golangci-lint and formatters
make layercheck   # package layers and the addon boundary
make vuln         # pinned govulncheck against both modules
make test         # host race suite
```

The gate details are in [docs/tooling.md](docs/tooling.md). Agent procedures are in
[AGENTS.md](AGENTS.md) and [.agents/skills](.agents/skills).

## Work order

1. GP-0a: complete with D24 revise. The baseline manifest, preserved snapshot,
   scenario-verdict baseline, Go toolchain, edition stub, benchmarks, `exaport` prototype
   and two-arm cost pilot are recorded in `exaix-dev-docs/evidence/go-port/`.
1. Phase 246: complete Stage 0 tooling and agent guidance.
1. Later Go phases: classify each area, prove kept behavior by conformance and test redesigned Factory operations against their security controls.

The TypeScript-side preparation phases are planned in `exaix-dev-docs` and refer to paths
in this repository.

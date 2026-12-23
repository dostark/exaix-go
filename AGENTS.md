# exaix-go agent instructions

This repository is the Go side of Exaix. The TypeScript repository remains the shipping
implementation. No production Go package lands before its phase plan says so.

This repository contains no Deno or TypeScript source. The parent owns the exaport
prototype and the conformance-case generator. The Go tools consume frozen JSON.

## Branches and owner actions

Work on a `feat/<phase>` branch cut from `go-port`. `main` stays the released line.
Agents never push, open pull requests, merge, or change branch protection. The owner
publishes branches and supplies the required-check receipt.

## Required context

Use the [Factory and security contract](docs/factory-model.md#security-and-the-factory-lifecycle) from the first phase.
In the initialized parent checkout, the [port strategy](../exaix-dev-docs/dev/go/Exaix_Go_Port_Strategy.md)
owns compatibility, the [Factory design](../exaix-dev-docs/dev/go/Exaix_Software_Factory_Design.md)
owns workflow decisions, the [Go security baseline](../exaix-dev-docs/dev/go/Go_Security_Baseline.md)
owns the Go security rules, and the [security register](../exaix-dev-docs/dev/security/Security_Concept_Doc_13_Security_Roadmap_and_Gap_Register.md)
owns controls and acceptance by deployment profile. The [Go concept index](../exaix-dev-docs/dev/go/README.md)
lists every Go concept document and says which one decides.

Use the terms of the [glossary](docs/glossary.md) in plans, names, comments and commit
messages. The Go meaning wins over the legacy meaning. Record each divergence there.

Read this file and the task skill before editing code. The skill chain mirrors the parent:

- [Specify](.agents/skills/specify/SKILL.md)
- [Plan](.agents/skills/plan/SKILL.md)
- [Phase pipeline](.agents/skills/phase-pipeline/SKILL.md)
- [Review phase plan](.agents/skills/review-phase-plan/SKILL.md)
- [Next steps](.agents/skills/next-steps/SKILL.md)
- [Go development](.agents/skills/go-development/SKILL.md)
- [Go TDD workflow](.agents/skills/go-tdd-workflow/SKILL.md)
- [Go test development](.agents/skills/go-test-development/SKILL.md)
- [Go review](.agents/skills/go-review-code/SKILL.md)
- [Review phase code](.agents/skills/review-phase-code/SKILL.md)
- [Remediate plan gaps](.agents/skills/remediate-plan-gaps/SKILL.md)
- [Remediate code gaps](.agents/skills/remediate-code-gaps/SKILL.md)
- [Fix a bug](.agents/skills/fix-bug/SKILL.md)
- [Refactor](.agents/skills/refactor/SKILL.md)
- [Attack overengineering](.agents/skills/attack-overengineering/SKILL.md)
- [Explore](.agents/skills/explore/SKILL.md)
- [Security audit](.agents/skills/audit-security/SKILL.md)
- [Conformance corpus](.agents/skills/conformance-corpus/SKILL.md)
- [Commit](.agents/skills/commit/SKILL.md)
- [Self improvement](.agents/skills/self-improvement/SKILL.md)
- [Documentation](.agents/skills/doc/SKILL.md)

## Layout and layers

The runtime processes, channels and trust boundaries are in [docs/architecture.md](docs/architecture.md).
The layer contract is in [docs/layout.md](docs/layout.md). The Factory classification is in
[docs/factory-model.md](docs/factory-model.md). The reserved trees are
`internal/leaf`, `internal/schemas`, `internal/core/l0`, `internal/core/l1` and
`cmd/exaix_native`. `import "C"` is allowed only under `cmd/exaix_native`.

## Gates

`make check-step` is the fast step gate for `internal/`-only steps (static gates, affected
`internal/` tests, and `go build ./...`; falls back to `make check` for `cmd/`, `tools/`,
`editionstub/`, `internal/verified/`, or module changes). `make check` is the full step and
cutover gate, `GOFLAGS=-count=1 make check RACE=1` closes a phase, and `make ci` is the CI list.
The [gate tiers](docs/tooling.md#gate-tiers) table in `docs/tooling.md` is the only copy of
what each tier runs. The [commit skill](.agents/skills/commit/SKILL.md) lists the parent gates that read
this repository's files.

Install the hooks once with `make hooks`. The hook uses the Git hook path, so it works
in an ordinary clone and in a submodule checkout.

Run `go version` before any gate. It must print `go1.27.5`. When `go` is missing, follow the
[environment setup](README.md#environment-setup) and stop: do not skip a gate for a missing tool.

## Prose

Write Go comments, skill text, status messages and commit message bodies in ASD-STE100 and
the Exaix STE Extension v1. The limits are in
[docs/style.md](docs/style.md#comments-and-prose). Review enforces them: no gate does yet.

## Tests

Place Go tests next to the package under test as `_test.go`. Use table-driven tests.
Put fixtures under `testdata`. Run `make test` for the host race suite. A behavior change
starts with a failing test. Acceptance scenarios run through `tools/scenariorun`; the
[scenario runner guide](docs/scenario-runner.md) describes the format, the verdicts and how to add a pack.

Keep verification in this repository. A Go test verifies each committed fixture: the manifest,
the exact file set, every digest and the values its author chose. Include tamper cases that
change a file and refresh its digest. The parent holds only the code that records fixtures
from the reference, and tests of that code. A parent test never checks a committed Go fixture.

## Plans and cross-repository commits

Phase plans live in the parent at [exaix-dev-docs/planning](../exaix-dev-docs/planning/).
Repository-qualified links that start with `exaix-dev-docs/` are external to this
checkout. Verify them from an initialized parent checkout.

A plan-step commit spans the parent, `exaix-dev-docs` and `exaix-go`. From the parent
checkout only, run `deno run -A scripts/commit_plan_step.ts <message> --commit`. Do not
commit the docs or Go child first. The parent validates plan provenance and the three
gitlinks. After a hook rejection, follow the retry and the parent `--abort` rollback in the
[commit skill](.agents/skills/commit/SKILL.md). This repository has no Deno runtime; every Deno command in this guidance is a
parent-side action.

## Documentation

At the start of an implementation task, identify what changes for a caller, contributor or
operator. For a multi-step phase plan, user-facing `docs/` and `README.md` updates land in the
plan's final documentation step so intermediate steps stay focused; steps that add a `make`
target, tool flag, linter rule or layer tree still update `docs/tooling.md` or `docs/layout.md`
in the same commit. Outside a multi-step phase plan, apply the
[doc skill](.agents/skills/doc/SKILL.md) before writing the behavior test and include the owning
documentation and observed test result in the same change. A private refactor that preserves the
contract needs only its usual regression checks.

Write `README.md` and `docs/` as production documentation: name no development phase,
decision number, TypeScript implementation or parent repository there. Write the result
first. Keep paths and commands exact. Record consequential decisions in
the phase plan or the owning document. Do not add a second copy of the layer or tooling
rules.

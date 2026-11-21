# exaix-go agent instructions

This repository is the Go side of Exaix. The TypeScript repository remains the shipping
implementation. No production Go package lands before its phase plan says so.

## Branches and owner actions

Work on a `feat/<phase>` branch cut from `go-port`. `main` stays the released line.
Agents never push, open pull requests, merge, or change branch protection. The owner
publishes branches and supplies the required-check receipt.

## Required context

Read this file and the task skill before editing code:

- [Go development](.agents/skills/go-development/SKILL.md)
- [Go TDD workflow](.agents/skills/go-tdd-workflow/SKILL.md)
- [Go test development](.agents/skills/go-test-development/SKILL.md)
- [Go review](.agents/skills/go-review-code/SKILL.md)
- [Conformance corpus](.agents/skills/conformance-corpus/SKILL.md)
- [Commit](.agents/skills/commit/SKILL.md)
- [Next steps](.agents/skills/next-steps/SKILL.md)

## Layout and layers

The layer contract is in [docs/layout.md](docs/layout.md). The reserved trees are
`internal/leaf`, `internal/schemas`, `internal/core/l0`, `internal/core/l1` and
`cmd/exaix_native`. `import "C"` is allowed only under `cmd/exaix_native`.

## Gates

`make check` is the local gate list. `make ci` is the same list for CI. Both run
formatting, the layer checker, vet, tidy, lint, vulnerability scanning, race tests,
target builds, the edition stub and the message validator. The details are in
[docs/tooling.md](docs/tooling.md).

Install the hooks once with `make hooks`. The hook uses the Git hook path, so it works
in an ordinary clone and in a submodule checkout.

## Tests

Place Go tests next to the package under test as `_test.go`. Use table-driven tests.
Put fixtures under `testdata`. Run `make test` for the host race suite. A behavior change
starts with a failing test.

## Plans and cross-repository commits

Phase plans live in the parent at [exaix-dev-docs/planning](../exaix-dev-docs/planning/).
Repository-qualified links that start with `exaix-dev-docs/` are external to this
checkout. Verify them from an initialized parent checkout.

A plan-step commit spans the parent, `exaix-dev-docs` and `exaix-go`. From the parent,
run `deno run -A scripts/commit_plan_step.ts <message> --commit`. Do not commit the docs
or Go child first. The parent validates plan provenance and the three gitlinks.

## Documentation

Write the result first. Keep paths and commands exact. Record consequential decisions in
the phase plan or the owning document. Do not add a second copy of the layer or tooling
rules.

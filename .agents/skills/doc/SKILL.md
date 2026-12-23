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
version: "1.4.0"
topics: ["go", "workflow"]
qwen_skill: doc
---

````text
Key points

- Write for the audience: the human facts live in `docs/`, the agent contract in
  `AGENTS.md`, the procedures in `.agents/skills/` and the overview in `README.md`.
- Put the result first. State the rule, then the exception.
- Use exact paths and commands. A command in a document must exist in the `Makefile`, in
  the Go toolchain or in a pinned tool.
- Link internal documents with relative Markdown links. `tools/agentsdoc` fails on a
  broken, escaping or non-qualified link.
- Keep the parent public documents free of stealth-repository references.
- Do not duplicate the layer or tooling rules. One document owns each fact and the others
  link to it.
- A behavior change with a user-visible command, flag, environment variable or output
  format updates its document in the same commit, except inside a multi-step phase plan
  where user-facing `docs/` and `README.md` updates are consolidated in the final
  documentation step. A step that adds a `make` target, tool flag, linter rule or layer
  tree always updates `docs/tooling.md` or `docs/layout.md` in the same commit.

Canonical prompt (short):
"Identify the reader and the question they need answered about {component/feature}.
Update the source that owns the answer. Exercise an observable promise through the
reader's interface. Report the promise, the command or fixture, and the observed result."

Doc target map

  Package layers, reserved trees       →  [layout](../../../docs/layout.md)
  Gates, hooks, linter, CI             →  [tooling](../../../docs/tooling.md)
  Pinned modules, parser decisions     →  [dependencies](../../../docs/dependencies.md)
  Factory keep/redesign/omit/move      →  [factory model](../../../docs/factory-model.md)
  Go style and local additions         →  [style](../../../docs/style.md)
  Terms, legacy meanings, divergences  →  [glossary](../../../docs/glossary.md)
  Agent branch, gate and work contract →  AGENTS.md
  Agent procedure for one task         →  .agents/skills/<name>/SKILL.md
  Repository overview and status       →  README.md
  Phase plan, design, evidence         →  parent `exaix-dev-docs/` tree (external)
  Package behavior and API contract    →  Go doc comments, or `doc.go` for a package

Doc update gate: before closing any step that adds a `make` target, a command flag, an
environment variable, a pinned module, a diagnostic rule or an output-format change, search
`docs/` and `README.md` for the command or feature. Missing? Update the owning file in the
same commit. "Not documented yet" blocks the step. Covers `make` targets, tool flags,
`EXAIX_GO_LINT_CACHE` and `VULN_DB`, diagnostic rule names, subject and field rules in
`tools/commitmsg`, and the conformance and inventory output shapes.

Sync and validation commands

  # After any AGENTS.md, README.md, docs/ or .agents/ change
  go run ./tools/agentsdoc

  # The tests that read the edited document, before staging it
  grep -l 'docs/<file>.md' cmd/exaix/*_docs_test.go
  go test -run '<TestName>' ./cmd/exaix

  # The step gate, including tools/agentsdoc
  make check

  # Formatting and layer checks alone, when iterating
  make fmt
  make layercheck

`tools/agentsdoc` checks skill frontmatter, the required skill set, the aliases and every
Markdown link. The `cmd/exaix/*_docs_test.go` tests decode the examples of `README.md` and
`docs/`: a JSON block in the mock provider guide must be a fixture or a call site, and a
documented command must run. Run them before staging a document; otherwise the pre-commit
hook finds the failure after a full gate run. There is no manifest, chunk index, prompt wrapper or schema sync in this
repository. The parent owns its documentation gates; a private planning-tree edit is
validated in the parent checkout, not here.

Quality checklist
  [ ] Purpose stated in the first paragraph
  [ ] Each observable promise has evidence from the reader's interface
  [ ] Edge cases and failure behavior covered
  [ ] Related documents linked with a relative path
  [ ] `go run ./tools/agentsdoc` passes
  [ ] `make check` passes
  [ ] No dead links, no escaping links, no bare `exaix-dev-docs/` link
  [ ] Every runtime claim is implemented: search the Go source for each rule name, target,
      env variable and flag before writing it. "Behaves this way" is writable only when the
      code path is real and reachable; otherwise describe the actual behavior or omit the
      claim.
  [ ] No Deno, TypeScript, npm or `.copilot/` guidance is added to this repository

Do / Don't
- ✅ Run `go run ./tools/agentsdoc` after every guidance or documentation edit.
- ✅ Link the owning document instead of copying its rule.
- ✅ Name the plan step a document describes when the parent plan owns the decision.
- ✅ Check every code-facing claim against the Go source before writing it.
- ✅ Keep the README current with shipped capabilities and reader entry points.
- ✅ Write `docs/` facts as facts of this repository. Plans, evidence and design history
  stay in the parent tree.
- ❌ Add a Deno or TypeScript command to a Go document.
- ❌ Name a development phase, a decision number, the TypeScript implementation or the parent
  repository in `README.md` or `docs/`. Write them as production documentation. These
  facts live in the parent `exaix-dev-docs/` tree.
- ❌ Reference this repository from a parent public document.
- ❌ Create a new `docs/` file when an existing file owns the topic.
- ❌ Restate the layer table or the gate list in a skill.
- ❌ Document a `make` target, flag or env variable that does not exist.
- ❌ Edit generated data by hand: `tools/lint/lock.json` digests come from the release
  archive, and conformance suites are frozen input.
````

## Structure and role

- **`docs/`** — Source of truth for humans. The layer table, the gate list, the pinned
  module decisions, the Factory vocabulary and the Go style additions.
- **`AGENTS.md`** — Source of truth for agents. The branch and owner rules, the required
  context and skill chain, the layout summary and the gate entry points.
- **`.agents/skills/`** — Procedures for one task each. `.claude` and `.cursor` are
  symlinks to `.agents`, so one edit updates every mirror.
- **`README.md`** — Repository overview, shipped capabilities, reader entry points and
  gate quick reference.
- **Parent `exaix-dev-docs/`** — Phase plans, design analyses and evidence. It is external
  to this checkout. A repository-qualified reference starts with `exaix-dev-docs/` or
  `../exaix-dev-docs/`; otherwise write the path as plain text.

> Read `docs/` for facts and `.agents/skills/` for procedure. When a document disagrees with
> the Go source or the `Makefile`, verify the source, then fix the document.

## AGENTS.md vs docs/ vs Go doc comments

**AGENTS.md** is the agent contract: what an agent must read, which branch to use, which
gate proves the work, and where the plan lives. It stays short and links out.

The documentation directory holds the durable facts: the layer table in [layout.md](../../../docs/layout.md),
the gate and pin details in [tooling.md](../../../docs/tooling.md), the module decisions in
[dependencies.md](../../../docs/dependencies.md), the classification vocabulary in
[factory-model.md](../../../docs/factory-model.md), the style additions in
[style.md](../../../docs/style.md) and the terms in [glossary.md](../../../docs/glossary.md).

**Go doc comments** hold the package and API contract. An exported identifier has a doc
comment that starts with its name. A package with no obvious home file gets `doc.go`.

Do not restate a fact in all three places. Name the owner and link to it.

## Verify a reader-facing change

- **Go API.** Put caller obligations on the declaration. For a usage example with a
  visible result, write an external-package Go example with expected output and run it.
  See [ExampleBootstrap_Run](../../../runtime/example_test.go).
- **Command or input format.** Test a default by invoking the command with the option
  omitted. Test a format constraint by passing accepted and rejected fixtures to its
  decoder. After an inventory flag change, run `make docs-update`, inspect the table,
  and run `make docs-check`. Run `go run ./tools/agentsdoc` after renaming a heading.
- **Factory or security behavior.** Exercise the rule for a policy decision. For a claim
  about stopping and resuming work, exercise the controller and inspect the operator's
  view. Use synthetic data to check both permitted and denied views.
- **Reserved package or design rationale.** Verify its purpose against the source or
  link to the owning design. A purpose statement alone needs no executable example.

## Style guide

- State the scope and status of the document in its opening lines.
- Use fenced code blocks with a language identifier: `go`, `bash`, `json` or `text`.
- Keep table columns aligned and consistent with the neighbouring tables.
- Use relative paths for internal links and exact repository paths for code references.
- Bind a change to its parent plan step when the plan owns the decision.
- Match command names to the `Makefile` target or the real Go invocation. Check the target
  before documenting it.
- Write comments and prose as sentences. A comment that repeats the code adds nothing.
- Keep terminology consistent with [docs/factory-model.md](../../../docs/factory-model.md)
  and the reserved tree names in [docs/layout.md](../../../docs/layout.md).
- Do not name a package tree, target or flag that does not exist yet. A plan may describe
  future work; a `docs/` fact may not.

## Version synchronization

Documents and files that share a version or digest must update together. When a change
touches one of these, check the others in the same commit:

- the skill frontmatter `version` field and the skill text it describes
- the `golangci-lint` version in [tools/lint/lock.json](../../../tools/lint/lock.json), the
  README gate summary and [docs/tooling.md](../../../docs/tooling.md)
- the pinned module versions in [go.mod](../../../go.mod) and the table in
  [docs/dependencies.md](../../../docs/dependencies.md)
- the Go toolchain version in `go.mod`, the workflow file, the README environment setup
  and [docs/tooling.md](../../../docs/tooling.md)
- the target list in the `Makefile` and the gate list in the README and tooling document
- a term that a document defines, its entry in [docs/glossary.md](../../../docs/glossary.md) and
  the divergence table there
- the enabled linters and limits in `.golangci.yml`, the parity table in
  [docs/tooling.md](../../../docs/tooling.md) and the style rules in
  [docs/style.md](../../../docs/style.md)

## Output format

1. **Target file** — created or updated.
2. **Summary** — what changed and which rule or fact now has an owner.
3. **Validation run** — for each changed promise, report the command or fixture and its
   observed result. Include the documentation and Make gate results.
4. **Quality checklist result** — examples, edge cases, links, formatting, runtime claims.
5. **Commit payload** — use `#commit`.

## Examples

- Document the role accepted by `Bootstrap.Run`. From the module root, run
  `go test -v -run '^ExampleBootstrap_Run$' ./runtime` and check the accepted and rejected cases.
- `#doc` Add the new `make inventory-close` target to [tooling](../../../docs/tooling.md) and the README
  gate list
- `#doc` Record the TOML library divergence in [dependencies](../../../docs/dependencies.md) with its replay case
- `#doc` Document the new layer diagnostic rule name in [layout](../../../docs/layout.md) and update the
  `tools/layercheck` fixtures
- `#doc` Update `AGENTS.md` when a new skill joins the required chain

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, gate and documentation contract
- [docs/layout.md](../../../docs/layout.md) — reserved trees and layer rules
- [docs/tooling.md](../../../docs/tooling.md) — gates, hooks and tool pins
- [docs/dependencies.md](../../../docs/dependencies.md) — module and parser decisions
- [docs/factory-model.md](../../../docs/factory-model.md) — classification vocabulary

## See also

- [go-development](../go-development/SKILL.md) — package placement and gate conventions
- [commit](../commit/SKILL.md) — structured commit payload for a documentation change
- [self-improvement](../self-improvement/SKILL.md) — guidance patching when a doc gap causes
  a failure

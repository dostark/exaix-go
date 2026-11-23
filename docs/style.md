# Go style

The project follows these references:

- [Effective Go](https://go.dev/doc/effective_go)
- [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)
- [Go Doc Comments](https://go.dev/doc/comment)
- [Google Go Style Guide](https://google.github.io/styleguide/go/)

The rules below add to them. A linter enforces a rule when the text says so. Review enforces
the others. The full list of linters and their limits is in
[tooling.md](tooling.md#lint-configuration).

## Local additions

- Every exported identifier has a doc comment that starts with its name.
- Errors are wrapped with `%w` when the caller must inspect them.
- Keep functions below cyclomatic and cognitive complexity 15.
- Keep functions to 100 lines, parameter lists to 7 and result lists to 3.
- Keep lines to 120 columns. `gofumpt` and `goimports` fix the rest of the layout.
- Check every type assertion with the two-value form.
- Write a `//nolint:<linter> // <reason>` directive for each accepted finding. Never leave a bare one.
- Print only from `tools/` and `cmd/`. Library code writes to an injected writer or to `log/slog`.
- Use `gofmt` and `goimports`. `make fmt` checks both.
- Put package documentation in `doc.go` for a package with no obvious home file.
- Prefer the standard library. Add a dependency only with a recorded decision.
- Use `log/slog` from the pinned Go distribution.

## Packages and dependencies

- A library package never creates runtime infrastructure. It does not build a logger, read a
  configuration file, open a database or read the environment. The caller builds these and
  passes them in: a `*slog.Logger`, a typed configuration value or a small interface.
  `tools/layercheck` enforces the Layer 0 part. Review enforces the rest.
- Supply dependencies through constructors or function parameters. Keep no mutable
  package-level state. A package may hold error sentinels, compiled regular expressions and
  constant tables. `gochecknoglobals` and `gochecknoinits` enforce this.
- Define an interface in the package that uses it, and keep it narrow: a consumer that
  needs two methods gets a two-method interface. Name it without an `I` prefix. A test
  double implements the whole interface, and the compiler checks that.
- Import another package through its import path. The `internal/` rule blocks outside
  importers, and [layout.md](layout.md) lists the layer rules. When a layer rule blocks an
  import, inject the owning interface. Do not copy the constant or the type.
- Import a symbol from the package that defines it. A package does not forward another
  package's symbols with a type alias or a variable. Review enforces this.

The procedure for new services is in the
[Go development skill](../.agents/skills/go-development/SKILL.md).

```go
// Store is the narrow view of storage that Planner needs.
type Store interface {
	Save(ctx context.Context, plan Plan) error
}

// NewPlanner returns a Planner that logs to logger and saves to store.
func NewPlanner(logger *slog.Logger, store Store) *Planner {
	return &Planner{logger: logger, store: store}
}
```

## Configuration and environment

- A setting belongs in configuration that the caller passes in. Do not add an environment
  variable for a setting.
- Read the environment only at the edge: `cmd/`, `runtime/` and `tools/`. Layer 0 imports no
  `os`, and `tools/layercheck` enforces that.
- A variable that the runtime reads uses the `EXA_` prefix, such as `EXA_LLM_PROVIDER`. A
  test-only variable starts with `EXA_TEST_`. A variable of a Go tool starts with
  `EXAIX_GO_`, for example `EXAIX_GO_LINT_CACHE`.
- Document every variable in [tooling.md](tooling.md) in the same commit that adds it.

## Paths

- Build and validate every workspace path in one package. No caller joins workspace segments
  by hand, and no caller opens a path from a request without validation.
- The first package that opens a workspace path owns this validation. No Go package owns it
  yet.
- Path authority is a security control. See the
  [Factory and security contract](factory-model.md#security-and-the-factory-lifecycle).

## Constants and magic values

- Name every literal that carries meaning. See the [magic-value checks](tooling.md#magic-values).
- A closed set of strings is a named type with typed constants. Code compares with the
  constant, never with the literal.

  ```go
  type Status string

  const (
  	StatusPending Status = "pending"
  	StatusActive  Status = "active"
  )
  ```

- Place a constant by who uses it:
  - A constant that one file uses lives in the `const` block at the top of that file.
  - A constant that two or more files use lives in `constants.go`. An exported constant stays
    beside the API it bounds, such as the limits in `limits.go`.
  - A constant that only tests use stays in a `_test.go` file.
  - A typed constant belongs to a closed set. It stays in its own block next to its type.
- Group the untyped constants of a block under a one-line comment that names the group, such
  as `// Config keys.` or `// Agents.` Put string constants first, by kind:
  - `// Config keys.`: the `key*` names of fields in the configuration document. Keep keys of
    one section together.
  - `// Defaults.`: the `default*` string and boolean defaults.
  - `// Names.`: other fixed names and identifiers.
  - `// Patterns.`: regular expressions, named `*Pattern`.
  - `// Messages.`: shared issue texts, named `msg*`.
- Put numeric constants after the strings, grouped by domain, such as `// Agents.` or
  `// Dogfood context.` Put each setting's `default*` constant next to its `min*` and `max*`
  bounds. Keep one setting in one group.
- Three or more untyped constants that share a leading word have one role. Make them a named
  type with typed constants, or a struct or layout value. A set of numbers that fills a table
  may stay untyped only when the magic-number lint rejects inline literals. Record that
  exception, with its reason, in `setAllowances` in `internal/schemas`.
- `TestConstantsFollowLayoutRules` and `TestUntypedConstantSetsAreTypes` in `internal/schemas`
  enforce the placement rule and the set rule. Grouping inside a block is a review rule.
- A user-tunable default is a named constant in the package that owns it. Never write it
  inline at the call site. Go has no configuration registry yet, so a tunable default has no
  registration step.

## Complexity and size

- A function above 80 lines is advice, not a failure: split it only when each piece gets a
  name that explains it. A flat sequence up to 100 lines costs no more to read than the
  same lines in helpers. `funlen` fails a function above 100 lines.
- Keep a file below 1,000 lines, with advice at 800. Split a larger file by responsibility.
  Review enforces file size, because no linter checks it.
- Every linter runs at zero findings. The tree has no ceiling file, so a count never rises
  and a new finding fails the gate.

## Comments and prose

Go comments and agent-authored prose follow ASD-STE100 and the Exaix STE Extension v1. The
Exaix project defines both. Agent-authored prose is skill and task text, status
messages, commit message bodies and structured responses.

- State the result or the required action first.
- Use at most 20 words in a sentence, no semicolons, and at most six descriptive sentences
  in a paragraph.
- Leave out self-reflection, repetition and facts that the code already shows.
- Keep directives, identifiers, commands and exact quotations unchanged. A directive is
  `//nolint:<linter> // <reason>` or `// #nosec <rule> -- <reason>`.
- Use bullets when they make steps easier to scan.
- Documentation deliverables are exempt: `docs/` and README files are not bulk-converted.
  Comments in Go source are not exempt.

### Comment discipline

- A comment states what the code cannot show: an invariant, a constraint or the reason for a
  choice. Write comments as sentences.
- Keep a comment to three lines. Put a longer explanation in the README or in `docs/`.
- Name no date, no plan or step number, no gap identifier and no section reference in a
  comment. Do not record what you tried or what did not work.
- Use no decorative separator: no line of repeated punctuation and no dash-wrapped title.
- Give a test file no plan number in its name.

No gate in this repository checks the sentence limits or the discipline rules. Review
enforces them. `godot`, `dupword` and `misspell` check the surface form of Go comments.

## Tests

- Keep fixtures in the `testdata` directory of the package that owns them. The frozen suites
  in the root `testdata/conformance` directory are shared input.
- Put structured text of more than a few lines, such as JSON, YAML, TOML or Markdown, in a
  `testdata` file and load it. Do not embed it in a string literal in a test.
- A failure message shows the got value and the want value.
- Keep the negative case. A test for an accepted input has a matching test for the rejected
  input. Keep a check of error text when the text is part of the contract.
- Test a constant through the code that consumes it. Assert an independent expected value
  only when that value is the contract.
- `thelper`, `tparallel` and `usetesting` enforce the helper rules. The test exemptions are
  in [tooling.md](tooling.md#lint-configuration).

## Events

- An event name is a named constant in the package that owns the event. No call site writes
  the literal.
- A name in the journal contract never changes its value. Compatibility replay proves the
  match. See [factory-model.md](factory-model.md).

## Commands

- A command's package comment starts with `Command <name>` and states what the command does.
- Every package comment has a purpose sentence and a `Boundary: <layer>.` paragraph. The
  format and the layer labels are in [tooling.md](tooling.md#package-comments).
- Document every flag, argument and variable of a command in [tooling.md](tooling.md) in the
  same commit that adds it.

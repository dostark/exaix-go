# Go tooling

`exaix-go` runs one gate list in three tiers: each step, the phase close and CI. The
[gate tiers](#gate-tiers) table is the only copy of the tier rules; skills link to it. The
Go tools consume frozen JSON and Go modules only.

## Toolchain setup

Every gate needs Go 1.27.5, the version in [go.mod](../go.mod) and in the
[workflow](../.github/workflows/go.yml). The [README](../README.md#environment-setup) lists the
quick steps. This section gives the reasons and the failure modes.

**Host tools.** The gates call `git`, `make`, `find`, `curl`, `tar` and `sha256sum`. The
tests in `make test` run with `CGO_ENABLED=1`, and `RACE=1` adds the race detector, so they
also need a C compiler (`gcc` or `clang`). Without one, report the missing compiler. Do not
drop `RACE=1` where a gate requires it.

**Install.** Download the archive for the host from <https://go.dev/dl/>. Compare its
SHA-256 with the digest on that page before you extract it. The user-level layout keeps one
directory per version, for example `~/sdk/go1.27.5`, and needs no `sudo`. A system install
under `/usr/local/go` works too. Do not extract over an older version: remove the old
directory first, because Go files from two releases do not mix.

For Linux x86_64 the verified archive is `go1.27.5.linux-amd64.tar.gz` with SHA-256
`174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91`. The pinned linter
lock covers `linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`. Windows
hosts use WSL2 with the Linux archive.

**PATH.** The `Makefile` finds `gofmt` through `go env GOROOT`, so `go` must be on `PATH`
for every caller. A git hook and an editor task start a non-interactive shell. Bash skips
the rest of `~/.bashrc` in that case, so put the `export PATH=...` line above the
"not running interactively" guard.

**Toolchain selection.** Local runs use the default `GOTOOLCHAIN=auto`. With Go 1.27.5
installed, `go.mod` needs no other toolchain, so nothing downloads. CI sets
`GOTOOLCHAIN=local`. To get the same behavior, run `export GOTOOLCHAIN=local`. Then a
mismatch fails at once instead of fetching another Go version.

**Network.** The first `make check` downloads the modules and the pinned `golangci-lint`
archive (see below). A later run reuses the module cache and the lint cache. `make vuln` and
`make ci` also read the `govulncheck` database from `VULN_DB`, which always needs the network.

**Verify.** In a new shell run `go version`, then `make check`. A clean run takes several
minutes on a warm cache, most of it in the built-binary tests of `cmd/exaix`, and ends with
`edition stub ok`.

| Symptom | Cause | Action |
| --- | --- | --- |
| `make: go: No such file or directory` | `go` is not on `PATH` | Add the `export` line to `~/.bashrc` and open a new shell |
| `gofmt: not found` from `make fmt` | `go env GOROOT` printed nothing, so the same cause | Same as above |
| A hook or editor task fails with `go: not found` | The `export` line is below the interactive guard | Move it above the guard |
| `go: downloading go1.27.5` | A different Go is first on `PATH` and `GOTOOLCHAIN=auto` | Fix `PATH`, or set `GOTOOLCHAIN=local` to see the mismatch |
| `Unstaged tracked changes are present` | `make check-index` found worktree edits | Stage or revert them |
| `C compiler "gcc" not found` during `make test` | No C compiler for `-race` | Install `gcc` or `clang` |
| `govulncheck` cannot reach `https://vuln.go.dev` | No network, or a proxy blocks it | Restore access, or set `VULN_DB` to a reachable mirror |

To change the Go version, update `go.mod`, the workflow file, this section and the README
in one commit, then run `make check` on the new toolchain.

## Pinned linter

[tools/lint/lock.json](../tools/lint/lock.json) pins `golangci-lint` 2.15.0, built with Go 1.27.0.
It records the official release URL and the archive and binary SHA-256 for
`linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`.

`tools/lint` reads that lock, selects the host entry, downloads the pinned archive,
verifies the archive digest, extracts the binary and verifies the binary digest.
It caches the result by digest under the user cache directory, or under
`EXAIX_GO_LINT_CACHE` when that variable is set. A cached binary whose digest does
not match is rejected before execution. Delete the cache entry to reinstall it.

`make lint-version` prints the version of the verified binary and fails when the
version or its build Go version does not match the lock.

## Go formatters

`goimports` is pinned by the `tool` directive in `go.mod` and by `go.sum`.
`make fmt` runs `gofmt` and `goimports` in list mode over every Go file.
Nonempty output or a tool error fails the gate.

## Lint configuration

`.golangci.yml` is the single linter configuration. It turns every linter off, then
enables the list below by name, so a new default in a later `golangci-lint` release never
changes a gate. Every finding is an error. The run reports all findings: there is no
per-linter or per-line cap, because a capped report hides a violation.

Every limit below is enforced at zero findings:

| Concern | Go control | Setting |
| --- | --- | --- |
| Cyclomatic complexity | `gocyclo` | 15 |
| Cognitive complexity | `gocognit` | 15 |
| Function length | `funlen` | 100 lines, comments and blank lines not counted |
| Parameter count | `revive` `argument-limit` | 7 |
| Result count | `revive` `function-result-limit` | 3 |
| Magic literals | `mnd`, `goconst`, `tools/magicvalues` | See [Magic values](#magic-values) |
| Duplicate code | `dupl` | default token threshold |
| Line width | `lll`, `gofumpt` | 120 columns, tab width 4 |
| Package documentation | `godoclint`, `revive` `package-comments` | package comment required |
| Exported documentation | `godoclint`, `revive` `exported` | exported symbols documented, starting with their name |
| Comment prose | `godot`, `dupword`, `misspell`, `revive` `comment-spacings` | sentences end in a period and start with a capital |
| Suppressions | `nolintlint`, `gocritic` `whyNoLint` | a directive names its linter, gives a reason and is never stale |
| Type assertions | `forcetypeassert`, `errcheck` `check-type-assertions` | an assertion is always checked |
| Import boundaries | `depguard`, `tools/layercheck` | see below |
| Import cycles | the Go compiler | not configurable |
| Dead code | `unused`, `unparam`, `unconvert` | unexported and unused parameters only |
| Test quality | `thelper`, `tparallel`, `usetesting` | helpers call `t.Helper()` |
| Logging | `forbidigo`, `sloglint` | no `fmt.Print*`, `print` or `log.Print*` outside `tools/`, `cmd/` and `editionstub/` |
| Security | `gosec`, `noctx`, `bodyclose`, `contextcheck` | defaults |

The set also holds these checks: `errorlint`,
`errname`, `nilerr`, `nilnil`, `exhaustive`, `copyloopvar`, `intrange`, `makezero`,
`prealloc`, `perfsprint`, `predeclared`, `reassign`, `modernize`, `nakedret`, `nestif`,
`whitespace`, `wastedassign`, `durationcheck`, `usestdlibvars`, `gochecknoglobals`,
`gochecknoinits`, `gocheckcompilerdirectives` and `gomoddirectives`. `govet` runs every
analyzer except `fieldalignment`. `staticcheck` runs every check group.

`depguard` allows `leaf` only the standard library, `schemas` the standard library,
`internal/leaf`, `github.com/goccy/go-yaml` and `github.com/pelletier/go-toml/v2`, and `l0`
everything except `internal/core/l1`, as described in [layout.md](layout.md). All other code
may import only the standard library, this module, `github.com/goccy/go-yaml` and
`github.com/pelletier/go-toml/v2`. A new dependency needs
an entry in [dependencies.md](dependencies.md) and in the `default` rule in the same
commit.

The `schemas-test` rule also lets an external schema test import the exact schema package.
The layer checker verifies the test file and package name for that edge.

Test files exclude `dupl`, `funlen`, `goconst`, `godoclint`, `gosec` and `mnd`, because
fixtures repeat intentionally and tests use named numeric inputs. Files under `tools/`,
`cmd/` and `editionstub/` are command-line programs and may print, so they are exempt from
`forbidigo`. The `editionstub` module replaces this module with its parent directory, so
`gomoddirectives` allows a local `replace`.
Generated, example and third-party directories are excluded when they appear.

The formatters are `gofmt`, `gofumpt` with its extra rules, and `goimports`. `goimports`
puts this module's imports in their own group.

To suppress a golangci-lint finding, write `//nolint:<linter> // <reason>`.
`nolintlint` rejects a directive with no reason, no linter name, or no matching finding.
A `gosec` finding uses `// #nosec <rule> -- <reason>` instead.

### Magic values

`make lint` runs `mnd` for unnamed numbers and `goconst` for repeated package literals.
`tools/magicvalues` also checks string uses in expressions throughout the Go tree.
It reports three uses in one package or four uses across multiple packages.
The string must start with a letter and have at least four characters.
Letters, digits, underscores, hyphens and dots are allowed.
The check excludes constant declarations, import paths, struct tags and `filepath.Join` arguments.
It scans production Go files, with tests, fixtures, generated files and vendor directories excluded.
Each finding names the source location and value.

### Not adopted

- `wrapcheck`: forces a wrap at every package boundary. The style rule wraps with `%w`
  only when the caller must inspect the error. `errorlint` covers the inspection rules.
- `paralleltest` and `testpackage`: tests sit next to their package and share fixtures, so
  a blanket `t.Parallel()` and an external test package add churn without a defect class.
- `revive` `deep-exit`: a command's `fail` helper calls `os.Exit` by design.
- The `gocritic` performance tag: `hugeParam` and `rangeValCopy` ask for pointers to small
  value types and add noise.

### Not covered by a linter

These rules need a custom analyzer, so review enforces them:

- The comment sentence limits and the ephemeral-comment rules in the
  [style guide](style.md#comment-discipline).
- Duplicate named constant declarations and repeated numeric values across packages.
- `any` and `map[string]any` in a signature. Nothing blocks them.
- An exported symbol that no package imports.

The root module and the nested `editionstub` and `tools/sqlitequal` modules run the same linter and
formatters. The lint wrapper accepts a leading `-C <dir>` to run the pinned linter in another directory.
`make vet`, `make tidy`, `make vuln` and `make test` also cover `tools/sqlitequal`.

## Vulnerability scanning

The `govulncheck` tool is pinned by the `tool` directive in `go.mod` and by `go.sum`.
The accepted pin is `v1.10.0`. `make vuln` runs the scanner against the three modules and prints the scanner
version, Go version, database URL and database update time. `VULN_DB` can point the
scanner at another database. A scanner error or an unreachable database fails the gate.
`make ci` runs `make vuln`; `make check` does not. Run `make vuln` locally when a step adds or
updates a module.

## Commit messages

`tools/commitmsg` validates the structured message format. The commit-msg hook and the
workflow call the same tool. It checks the subject, `what:`, `rationale:`, `tests:`,
`who:` and `impact:`, the component name inside `what:`, the optional `plan:` shape, and
the two-bullet rule when a commit changes more than three files. Range mode validates
every commit in the supplied Git range, so a valid final message cannot hide an earlier
failure. `make hooks` installs both the pre-commit and commit-msg hooks through the Git
hook path.

## Parser cases

`make parsers` replays the recorded YAML and TOML cases. The library choice, versions,
licences and rejected alternatives are in [dependencies.md](dependencies.md).

## Inventory

`make inventory` validates the committed inventory data. `make inventory-close` also
requires verified evidence for every entry. A kept domain event value or table needs a Go string literal in
non-test code under `internal/` or `cmd/`. A version 2 keep entry binds its decoder to the
frozen identity: the module stem and the exported symbol. A decoder that another identity
owns fails closure. The schemas evidence index names the test or property check for every
entry; closure rejects a missing row, an unknown identity, a test name that no Go test
defines, a non-field row whose positive test does not name its decoder, and an index of the
wrong version or area. The harness manifest in
[harness_schemas.json](../internal/schemas/testdata/sensitivity/harness_schemas.json) lists the
typed and real-file subjects; closure requires the field-sensitivity rows to match it and each
row to name the harness test for its kind. The format and the two modes
are documented in [port/inventory/README.md](../port/inventory/README.md).

Run `make docs-update` after a flag change. It replaces the table between the markers.
`make docs-check` displays the difference if the table is stale and leaves the guide intact.
Both commands read the flag declarations without loading inventory data.

<!-- BEGIN inventory flags -->
| Flag | Default | Purpose |
| --- | --- | --- |
| `-core-l1-assertions` | <code></code> | core-l1 assertion results from go test -json |
| `-core-l1-evidence` | [port/inventory/core_l1_evidence.json](../port/inventory/core_l1_evidence.json) | core-l1 executed evidence |
| `-core-l1-manifest` | <code></code> | core-l1 selector for the published manifest |
| `-evidence` | [port/inventory/schema_evidence.json](../port/inventory/schema_evidence.json) | schemas behavior evidence |
| `-exports` | [port/inventory/reference_exports.json](../port/inventory/reference_exports.json) | frozen export list |
| `-harness` | [internal/schemas/testdata/sensitivity/harness_schemas.json](../internal/schemas/testdata/sensitivity/harness_schemas.json) | schemas property-test subjects |
| `-inventory` | [port/inventory/example.json](../port/inventory/example.json) | inventory JSON |
| `-mode` | `classify` | classify, close, docs-check, or docs-update |
| `-phases` | [port/inventory/phases.json](../port/inventory/phases.json) | known phase list |
| `-replay` | [port/inventory/replay.json](../port/inventory/replay.json) | replay receipt |
| `-replay-receipt` | <code></code> | core-l1 strict replay receipt |
| `-results` | [port/inventory/specs.json](../port/inventory/specs.json) | spec results |
| `-storage-schema` | [internal/platform/journalstore/testdata/reference/storage_schema.json](../internal/platform/journalstore/testdata/reference/storage_schema.json) | recorded storage schema |
| `-suites` | [port/inventory/suites.json](../port/inventory/suites.json) | known suite list |
| `-tests` | [internal/schemas](../internal/schemas) | Go test directory for the evidence names |
<!-- END inventory flags -->

## Package comments

`make pkgdoc` runs `tools/pkgdoc` over both modules. Every package has exactly one package
comment, and that comment has two parts. The first sentence states the purpose. It starts with
`Package <name>`, or `Command <directory>` for a `main` package, and has at least five words.
A later paragraph starts with `Boundary: <layer>.` and adds a sentence of at least four words
that says what the package may import or must not do. The layer label must match the tree of
the directory:

| Directory | Layer label |
| --- | --- |
| `internal/leaf` | `leaf` |
| `internal/schemas` | `schemas` |
| `internal/core/l0` | `layer 0` |
| `internal/core/l1` | `layer 1` |
| `internal/attempt` | `attempt` |
| `internal/broker` | `broker` |
| `internal/daemon` | `daemon` |
| `internal/platform` | `platform` |
| `sdk`, `runtime` | `public` |
| `cmd/...` | `command` |

See the [daemon guide](daemon.md) for foreground daemon startup, authenticated `status`/`stop`, refusal reasons and recovery.

The [pure-service layer rules](layout.md#layer-checker) apply to production and test files.
`tools/layercheck/registry_test.go` checks the package-comment, import and clock registrations.
Use an injected time or `context.WithTimeout` in tests. The linter forbids `time.Sleep` across
`cmd/` and `internal/` unless a `//nolint:forbidigo` directive states a reason.
| `tools/...` | `tool` |
| `editionstub` | `edition stub` |

A directory with no row in this table fails the check. Add the row to the table in
`tools/pkgdoc` and to this guide in the same change that adds the tree. The check proves that
a package states a purpose and the right layer. It cannot prove that the boundary sentence is
true: `make layercheck` and `make lint` enforce the import rules themselves.

## Agent procedures

The agent procedures are in `.agents/skills`. `tools/agentsdoc` validates their frontmatter,
their required set and local inline links. A link to a Markdown section must match an ATX
heading (`#` through `######`), an explicit heading ID, or an HTML anchor. Heading IDs use
lowercase letters, keep numbers, underscores and hyphens, and replace spaces with hyphens.
Repeated headings use suffixes such as `-1`. Fenced examples do not define headings.
Run `go run ./tools/agentsdoc -parent ..` in an initialized parent checkout to check its
private document links too.

## Compatibility replay

`make conformance` replays every published suite under `testdata/conformance`. A directory
with a `suite.json` is published. A generation that no `suite.json` selects is ignored. The
reader verifies the generation digest, every case digest, the lockfile, the case set and the
path rules before it scores a case. The selector, the manifest and the directory must name
the same suite, and the selector and the manifest must name the same version pair. A case
file holds one JSON document. It accepts two suite versions. Version 1 holds text
cases with a list of strings or an error category as the expected result. Version 2 holds
typed cases.

A version 2 case has an input (`toml`, `yaml`, `json` or `text`), the name of the schema it
exercises and a `reference` result. A result is one of a value, an ordered list of issues with
a path and a code, or an error category. A value result names its `value` member, which may be
null. An issues result names its `issues` list, which may be empty. The reader rejects a result
that omits the member its kind needs. It compares values as canonical JSON, issues in order and
error categories by name.

Each suite has exactly one subject in `tools/conformance`, registered under the suite ID. A
published suite without a subject fails the run. A case whose schema is not ported yet is
counted as unported, reported in the summary line and not failed.

A case may also carry a `go` result. It records a deliberate divergence: the Go result must
equal `go`, not `reference`. Approvals live in [d28_approvals.json](../port/decisions/d28_approvals.json), keyed by
suite and case ID, outside the immutable generation. A divergence without an approval record
prints a `pending` line. An approval changes that report and never a generation digest.

`go run ./tools/conformance <suite directory>` replays one suite.

## Configuration check

`exactl config check-file <path>` checks one configuration file. It reads the file once through a
scoped reader, decodes it with the bounded schema decoder and writes nothing. The reader accepts one regular file
under the byte limit of the decoder. It rejects a symlink, a directory and any other file kind. The command opens
no database, activates no policy and starts no process.

The pinned cases `config-explicit-root`, `config-explicit-root-alternate` and `config-invalid-field` under
`internal/core/l1/testdata/reference` fix the expected results. `TestLayerOneReadOnlyCheckpoint` in `cmd/exaix`
builds the command with `CGO_ENABLED=0`. It reaches `l1.LoadConfigFile` and `platform.ConfigFileSource` and compares
each input tree before and after. [Layout](layout.md#configuration-files) records the two boundaries.

| Exit status | Meaning | Output |
| --- | --- | --- |
| 0 | The file is valid. | One JSON line on standard output. |
| 1 | The file is invalid or unreadable. | One JSON line on standard error. |
| 2 | The command line is malformed. | A usage message on standard error. |

A valid file prints the effective log level. The two files below set `log_level` to `debug` and `warn`:

```text
$ exactl config check-file internal/core/l1/testdata/reference/config-explicit-root/exa.config.toml
{"valid":true,"logLevel":"debug"}
$ exactl config check-file internal/core/l1/testdata/reference/config-explicit-root-alternate/exa.config.toml
{"valid":true,"logLevel":"warn"}
```

An invalid file lists each issue with its field path and a stable code. A file that cannot be read has an empty path
and a `read_` code: `read_missing`, `read_symlink`, `read_not_regular`, `read_too_large`, `read_invalid_name` or
`read_unreadable`. Diagnostics hold no authored value, no host path and no error message.

```text
$ exactl config check-file internal/core/l1/testdata/reference/config-invalid-field/exa.config.toml
{"valid":false,"issues":[{"path":"system.log_level","code":"invalid_value"}]}
$ echo $?
1
```

## Configuration get

Read any registered setting. Use `--config` to choose a startup file before
`EXA_CONFIG_PATH` or the default `exa.config.toml`.

```sh
exactl config get guardrail.screen_timeout_ms --config settings/exa.config.toml
exactl config get guardrail.screen_timeout_ms --config ./exa.config.toml -o json
exactl config get planning.max_tool_rounds --config settings/exa.config.toml
```

The command resolves the key in `l1.NewAdminConfigRegistry`, which holds the kept
`configurable()` settings, and reads the latest override from `<root>/.exa/config.db`. A
pattern key uses `*` for one dotted segment: `paths.*` matches `paths.<name>` and
`models.*.model` matches `models.<name>.model`; `config get` resolves a concrete key through
the matching definition. An absent database, an absent key row or an unset row returns the
registered default. The
text output prints a number in decimal form, a boolean as `true` or `false`, text as
written and a string list comma-separated. JSON carries the typed value. An existing
database must have the UTF-8 configuration schema and is opened read-only. A missing startup
file gives `config error: read_missing`. A refused store gives
`config store error: <category>`. A malformed stored value gives
`config value error: <category>`. Each refusal exits 1 with empty stdout. An unknown
setting exits 3. `config set` refuses an unregistered key. Invalid arguments exit 2.

### Configuration history

```bash
exactl config history guardrail.screen_timeout_ms --limit 2
exactl config history guardrail.screen_timeout_ms -n 2 -o json
```

History reads the newest rows first. It defaults to 50 rows and accepts a limit from 1 to
1000. Use `-n` or `--limit`. Both commands accept `--config` and `-o` or `--output` with
a separate value or an equals sign. Each option can appear once.

The table displays ID, Value, Source and Created. An unset or empty value displays as
`-`. Control characters are sanitized so each result occupies one line. JSON preserves
raw text and distinguishes `null`, an empty string and a literal hyphen. With no store or
matching rows, the table has only its header and JSON is `[]`. Both commands require valid
UTF-8 and admit up to 16 MiB of selected text per query.

Example table for two rows. The first stored value contains a tab, a newline and terminal
color controls. The second contains a literal hyphen.

```text
ID  Value               Source  Created
4   first second third  cli     2026-01-01 00:00:04
3   -                   cli     2026-01-01 00:00:03
```


### Configuration set and unset

Write one override to `<root>/.exa/config.db`. The workspace root comes from the selected
startup file. Use `--config` to choose the startup file.

```sh
exactl config set guardrail.screen_timeout_ms 2500 --config settings/exa.config.toml
exactl config set planning.tools_enabled true --config settings/exa.config.toml -o json
exactl config unset guardrail.screen_timeout_ms --config settings/exa.config.toml
```

The value is parsed as JSON first, then with the kept JavaScript Number grammar
(`Infinity`, `0x`, `0b`, `0o`, decimal and exponent forms, and empty text as 0), then
`true` or `false`, and otherwise as text. A JSON string list stores as JSON array text.
Both commands validate the value against `l1.NewAdminConfigRegistry` inside one
transaction and store swap class `hot`, even for a restart-only definition; a rollback
stores the target row's swap class. A stored override takes precedence over the startup
file. The daemon startup and `config reload` read the latest row per key, skip unset rows
and keys without a registry definition, and overlay the remaining values at their dotted
key paths. The daemon applies the override after `config reload`; `config set` and
`config unset` ask a running daemon to reload after the commit. An absent daemon leaves
the write committed.

`--expected-head <id>` refuses a stale write with `config store error: config_head_moved`.
`--dry-run` runs the same validation and writes no row, journal row or reload. A committed
write appends a `config.updated` journal row with the key, source, swap class and history
ID, but no value. JSON output carries the key, action and status.

Only an operator actor may write. An unknown key exits 3 with `config key not found`. An
invalid value exits 1 with `config value error: <category>`. A refused actor gives
`config store error: actor_refused`; a stale head gives
`config store error: config_head_moved`; the debounce and hard limit give
`config store error: rate_limited`. Malformed arguments exit 2.

### Configuration rollback and compact

Append a rollback row or compact the stored override history.

```sh
exactl config history guardrail.screen_timeout_ms --limit 2
exactl config rollback guardrail.screen_timeout_ms 1
exactl config compact
exactl config compact --recover
```

`config rollback <key> <id>` appends a row with the value and swap class of history row
`id`. It refuses an id that does not belong to the key with `config key not found` and
exits 3. `--expected-head <id>` refuses a stale head with
`config store error: config_head_moved`. A committed rollback journals
`config.rolled_back` with the key, target id, source and swap class, but no value, and
asks a running daemon to reload.

`config compact` keeps the newest row of every key and reports the number of removed rows.
It does not append a `_checksum` row; `set`, `unset` and `rollback` append one. On daemon
startup and `config reload`, a missing or unset `_checksum` row is seeded with the current
computed checksum, and the outcome is journaled as `config.integrity_verified` or
`config.integrity_mismatch`. `config compact --recover` rebuilds the override table from
readable history rows in one transaction, drops unreadable rows and regenerates the
checksum. A failed recovery keeps the existing rows. An unreadable database gives
`config store error: recovery_refused` and keeps its bytes. JSON output carries `id`,
`action`, `status` and `removed`.

### Configuration locks and blocks

Lock a key or add a global block pattern.

```sh
exactl config lock add guardrail.screen_timeout_ms --reason managed
exactl config lock list -o json
exactl config lock remove guardrail.screen_timeout_ms
exactl config block add "guardrail.*" --reason fixed
exactl config block list
exactl config block remove "guardrail.*"
```

Only the operator principal may write. A locked key refuses `set`, `unset` and `rollback`
with `config store error: key_locked`. A matching block pattern refuses the same writes
with `config store error: path_blocked`. Both refusals exit 1 and leave the head and
effective value unchanged. A pattern with one `*` matches a key that starts with the
prefix and ends with the suffix and is at least as long as both. Lock changes journal
`config.key_locked` or `config.key_unlocked`; block changes journal
`config.block.changed`. JSON mutation output carries `id`, `action` and `status`. List
JSON carries the stored rows.

### Configuration refusals

The commands write one diagnostic line to stderr and leave stdout empty.

| Condition | Store kind | Diagnostic |
| --- | --- | --- |
| Missing startup file | — | `config error: read_missing` |
| Missing workspace root | — | `config error: root_not_found` |
| Empty or inaccessible workspace root | — | `config error: root_invalid` |
| Canceled during startup | — | `config error: canceled` |
| Timeout during startup | — | `config error: deadline_exceeded` |
| Store is absent where the command requires it | `not_found` | `config store error: not_found` |
| Store path is not a regular file | `not_regular` | `config store error: not_regular` |
| Store path or side file is a symbolic link | `symlink` | `config store error: symlink` |
| Store cannot be opened, or a hot rollback journal needs recovery | `open_failed` | `config store error: open_failed` |
| Database has no configuration tables | `not_config_store` | `config store error: not_config_store` |
| UTF-16 database or incompatible configuration schema | `schema_refused` | `config store error: schema_refused` |
| Row field has an invalid type or encoding | `invalid_row` | `config store error: invalid_row` |
| Selected text exceeds 16 MiB | `result_too_large` | `config store error: result_too_large` |
| Canceled during a store operation | `canceled` | `config store error: canceled` |
| Timeout during a store operation | `deadline_exceeded` | `config store error: deadline_exceeded` |
| SQLite lock with time remaining | `busy` | `config store error: busy` |
| Non-operator actor | `actor_refused` | `config store error: actor_refused` |
| Key is not registered | `unknown_key` | `config key not found` (exit 3) |
| Value fails registry validation | `invalid_value` | `config value error: <category>` |
| Expected head differs | `config_head_moved` | `config store error: config_head_moved` |
| Debounce window or hard limit reached | `rate_limited` | `config store error: rate_limited` |
| Rollback history id is absent or belongs to another key | `history_not_found` | `config key not found` (exit 3) |
| Recovery cannot read the store | `recovery_refused` | `config store error: recovery_refused` |
| Key lock refuses the write | `key_locked` | `config store error: key_locked` |
| Block pattern refuses the write | `path_blocked` | `config store error: path_blocked` |

See [configuration](config.md#durable-overrides) for store behavior and the
[numeric rules](config.md#guardrail-timeout).

## Factory snapshot fold

`exactl factory fold <snapshot.json>` reads one exported snapshot and prints one JSON line. It reads the file once through the scoped reader, decodes it with `schemas.DefaultLimits` and writes nothing. It opens no journal database and makes no authority, verification or integration decision.

The snapshot holds exactly two keys. `events` is an ordered array of typed Factory event payloads. Each run state row must name the snapshot run. A reachability row carries its own `run_id`, and it must match. The command rejects an unknown key, a null value, trailing data, another run reference and an event that no longer decodes.

```json
{"run_id":"run-1","events":[{"version":1,"type":"factory.run.state_changed","record_id":"run-1","content_digest":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","state":"executing"}]}
```

The output lists the folded run state and the recorded symbol keys without wiring evidence, in byte order. An empty array means no open row. This is an observed fold, not verified coverage. A row closes only through `l0.CheckVerificationClosure` with the verified expected plan.

```text
$ exactl factory fold snapshot.json
{"run_id":"run-1","state":"executing","open_reachability":["internal/core/l0/decision.go:ConsumeDecision"]}
```

| Exit status | Meaning | Output |
| --- | --- | --- |
| 0 | The snapshot is valid. | One JSON line on standard output. |
| 1 | The snapshot is invalid or unreadable. | One bounded JSON error line on standard error. |
| 2 | The command line is malformed. | A usage message on standard error. |

An invalid snapshot reports `invalid_snapshot` with field paths and stable codes, or `invalid_transition` for an illegal state move. A read failure reports a `read_` code. Diagnostics hold no authored value, no host path and no error message.

## Journal list

`exactl log list --db <path>` lists up to 50 rows in descending stored timestamp
order. Rows with equal timestamps appear newest rowid first.

```bash
exactl log list --db .exa/journal.db
exactl log list --db=.exa/journal.db --output=json
```

Use an explicit relative or absolute `--db` path. Select `table` or `json` with
`-o` or `--output`. Both options accept a separate value or an equals sign. A separate
value may start with a hyphen unless it is a recognized option. Use the attached spelling
for a value that is also an option, such as `-o`. Each option may appear once, including
across output aliases.

Use `-n` or `--limit` to select 1 through 1,000 rows. Use `--actor` or `--target`
for an exact value. Repeat `--filter` for `trace_id`, `action_type`, `actor` or
`target` in the form `key=value`. A bare value selects that action type.
Filter conditions for different keys must all match. For each key, its last filter
wins, and filters override standalone actor and target options in any argument order.
In `key=value=rest`, the filter uses `value`. Action filters reject `%`.

The default table shows timestamp, action, agent, trace, target and cost. It uses
the actor when the agent role is empty, cleans terminal controls before truncation, and
shows up to 8 trace characters and 30 target characters with a hard cut. It shows
missing cells as `-` and uses six decimal places for costs greater than zero. An
empty result still prints the header.

JSON prints an array with two-space indentation and a final newline. The fields
are `id`, `trace_id`, `actor`, `actor_type`, `agent_role`, `runner_kind`,
`action_type`, `target`, `payload`, `prompt_tokens`, `completion_tokens`,
`cost_usd` and `timestamp`. It keeps the full text, including the payload as a
string, and uses `null` for nullable fields. Legacy NULL token counts appear
as zero. An empty result is `[]`.

The command expects a trusted, stable directory. It accepts a stable ancestor link
and refuses a link at the database file itself. SQLite may create or use `-wal` and
`-shm` side files. The query leaves the main database and its rows unchanged.

The list reads at most 16 MiB of selected text. JSON keeps the full payload within that
budget. The table reads only its displayed fields. A result above the budget gives
`result_too_large` before any output.

| Exit | Result |
| --- | --- |
| 0 | Prints the complete result. |
| 1 | Prints one `journal store error: <kind>` line to standard error on a database failure. |
| 2 | Prints a usage error before opening the database. |

File refusals include `not_found`, `not_regular` and `symlink`. An unrecognized database,
a missing activity table or an invalid selected or hidden field gives `not_journal`. A divergent
table definition, a separate unique index or an activity trigger gives `schema_refused`.
Contention gives `busy`. A hot rollback journal or a directory that cannot supply the
required side files gives `open_failed`. A result above the list byte budget gives
`result_too_large`. To recover a hot rollback journal, run
[`log verify`](#journal-verify), which also appends its verification outcome.

## Journal wait

`exactl log wait` waits for the earliest committed matching action above
a cursor, in rowid order. Use the same explicit `--db` path and trusted
directory as for [Journal list](#journal-list).

```bash
exactl log wait --db .exa/journal.db --event plan.approved --since-rowid 0
exactl log wait --db .exa/journal.db --event plan.approved --since-rowid 0 -o jsonl
```

The first command prints `Journal event present: plan.approved`. The second
prints `{"type":"journal.event","action_type":"plan.approved"}` followed by a
newline.

```bash
exactl log wait --db .exa/journal.db --event example.absent --timeout 1
exactl log wait --db .exa/foreign.db --event plan.approved --timeout 1
```

If no event named `example.absent` arrives, the first command exits 124 with
`Timeout after 1s waiting for journal event: example.absent` on standard error.
If `.exa/foreign.db` contains an unrelated schema, the second exits 1 with
`journal store error: not_journal` on standard error.

Supply one or more exact `--event` values. Any of up to 32 entries can match.
Each name can contain up to 256 UTF-8 bytes and must contain non-whitespace text
and no control characters. Equal names count once in the timeout message. A separate
name may start with a hyphen unless it is a recognized option; use `--event=<name>` for
a name that is also an option.

Use `--since-rowid` with a nonnegative integer or `--since` with an RFC3339
timestamp and timezone. Both cursors exclude equality. When both are supplied,
the rowid cursor takes precedence. The timestamp cursor converts to UTC
milliseconds and compares stored UTC millisecond timestamps and the SQLite
default UTC format `YYYY-MM-DD HH:MM:SS`. Rows with other stored timestamp formats or
invalid dates cannot match the timestamp cursor. A value with extra bytes or an embedded
NUL is not one of the two forms and cannot match. An offset that
moves the cursor past year 9999 in UTC leaves no matching stored timestamp.

With no cursor, the command starts above the latest committed row at the first
successful read of an existing journal. If the file is absent or has an empty
schema when first observed, the command starts from rowid zero and waits for
journal creation. An explicit cursor stays in effect during creation. Check
the path if a missing file is unexpected: the command will wait until the
timeout. An existing foreign database gives a store error.

Use `--timeout` with an integer from 1 to 3,600 seconds. The default is 30 seconds.
That budget includes opening, reading and retrying contention. A synchronous
filesystem call can delay the exit until the call returns.

| Exit | Result |
| --- | --- |
| 0 | Prints `Journal event present: <action>` or, with `-o jsonl`, one object with `type: journal.event` and `action_type`. |
| 1 | Prints one `journal store error: <kind>` line to standard error. |
| 2 | Prints a usage error before opening the database. |
| 124 | Prints `Timeout after <seconds>s waiting for journal event: <actions>` to standard error. |
| 130 | Prints nothing on SIGINT or SIGTERM on Unix, or Control-C or Control-Break on Windows. |

Use `-o text` or `--output=text` for the default output. For more than one
action, the timeout lists the distinct names in argument order. Windows shutdown
and forced termination carry no exit-status guarantee.

## Journal verify

`exactl log verify --db <path>` verifies one journal file and appends the outcome. The path can be
relative or absolute, and `--db=<path>` is accepted.

```text
$ exactl log verify --db .exa/journal.db
OK: true
Rows checked: 8
Unverifiable prefix: 2
First broken row: -
```

The command works in this order:

1. `journalstore.Open` refuses a missing file, a symlink and a non-regular file. It resolves the
   absolute path first, so the path it validates is the path it opens. It checks the journal on a
   connection that cannot write, so a refused file keeps its bytes. A file with no write-ahead log and no
   rollback journal gets no side file. A refused write-ahead file without a `-shm` file can gain one.
   A rollback journal that a crashed writer left is rolled back first, on a connection that sets no journal
   mode. This writes the file, also when the check then refuses it.
2. It then opens the journal and sets write-ahead logging. This setting stays in the file.
3. It reads the chain with `CAST(timestamp AS TEXT)` and verifies it with `l1.VerifyJournalChain`.
4. It appends `journal.integrity.verified` or `journal.integrity.failed` in one `BEGIN IMMEDIATE` transaction
   linked to the head. For an intact chain the command prints the report only after that commit.

An `activity` table is accepted only when its definition equals the pinned one, apart from letter case, spacing
and comments. A unique index other than the primary key, or a trigger on the table in any letter case, is
refused. A row is acknowledged only after the store reads its hash links back.

A report or error line shows the broken row ID as it is, unless the ID holds a character that cannot be printed
or invalid UTF-8. Such an ID is printed as a quoted ASCII string. For a row with a NULL ID the report shows `-`
and the failure line shows `null`.

In the outcome payload each maximal invalid UTF-8 sequence of a stored value becomes one U+FFFD. The chain hash
covers the stored bytes as they are.

| Exit status | Meaning | Output |
| --- | --- | --- |
| 0 | The chain verifies. | The four report lines on standard output. |
| 1 | The store refuses the file, or the append fails for an intact chain. | One `journal store error: <kind>` line on standard error; no report. |
| 2 | The command line is malformed. | A usage message on standard error. |
| 6 | The chain is broken. | The report on standard output and `Journal integrity FAILED at row <id>` on standard error. |

A broken chain is always reported. When its outcome cannot be appended, for example because the last row hash
is not a lowercase SHA-256, the command prints the report, writes the `journal store error: <kind>` line before
the failure line, appends no row and exits 6.

| Store error kind | Meaning |
| --- | --- |
| `not_found`, `not_regular`, `symlink` | The path is missing, is no regular file, or is a symbolic link. |
| `unsafe_mode` | The journal mode is `off`, `memory` or unknown. |
| `open_failed` | The file cannot be opened, or a crashed journal cannot be rolled back, for example because the file or its directory is read-only. |
| `not_journal` | The file is no database, or `activity` is missing or is not a table. |
| `schema_refused` | The definition, an index or a trigger differs from the accepted table. |
| `busy` | Another connection holds the lock, or the operation timed out. |
| `write_failed` | An append or its read-back failed. |

`Error()` returns the kind only: never a driver message or a host path. A canceled context returns the context
error. An acknowledgment means a committed transaction under `synchronous = FULL`.

### Store records

The store writes `log/slog` records to `journalstore.Options.Logger`. A nil logger discards them. The
`log verify` command discards them, so its standard error holds the one line above. No record holds payload
content.

| Record | Level | Written when | Fields |
| --- | --- | --- | --- |
| `journal.append` | Debug | Rows are committed. | `sequence`, `head_hash`, `rows`, `trace_id` |
| `journal.append.refused` | Warn | An append or a transaction read is refused. | `cause`, `trace_id` |
| `journal.tx.rolled_back` | Info | A write transaction commits nothing after its callback, or an append fails to insert or commit. | `cause`, `rows_discarded`, `trace_id` |

The refusal causes are `invalid_record`, `schema_refused`, `run_trace_mismatch` and `row_mismatch`. The
rollback causes are `already_consumed`, `callback_error`, `commit_failed` and `write_failed`.

## Portal broker

`exactl portal activate`, `deactivate`, `grant issue`, `grant revoke` and `read` send
authenticated control requests to the running daemon. The [portal broker guide](portal-broker.md)
documents the commands, grant limits, refusal reasons, journal rows and security residual.

## Attempt qualification

`exactl attempt qualify --image <ref@sha256:...>` attests the host Linux OCI runtime (Podman preferred, Docker accepted) and runs 7 live containment, isolation and cancellation checks against a pre-loaded digest-pinned image. [Attempt isolation](attempt-isolation.md) documents supported profiles, CLI flags, exit codes, failure reasons and quarantine recovery.

## Attempt runs

`exactl attempt run --image <ref@sha256:...>` sends one `attempt.run` request to the running daemon.
The daemon runs the selected worker task in a `Sandboxed` rootless Podman container and journals
each step under one trace ID. [Attempt isolation](attempt-isolation.md#running-an-attempt) gives
the probe and completion flags, result categories, exit codes and kept-directory recovery.

`TestLiveStandaloneWorkerSandboxed` runs a real attempt when `EXA_LIVE_OCI_IMAGE` names a pre-loaded digest-pinned image. On a host without rootless Podman it checks the `unsupported_profile` refusal instead:

```bash
EXA_LIVE_OCI_IMAGE=alpine@sha256:<64 hex> go test -count=1 -run TestLiveStandaloneWorkerSandboxed ./cmd/exaix/
```

The completion task has its own live tests. Each one skips unless `EXA_LIVE_OCI_IMAGE` is set and rootless Podman is available:

- `TestLiveAttemptCompleteLocalTest` runs the built binary against a local fixture provider.
- `TestLiveAttemptCompleteKeepsKeyOutOfWorker` gives the daemon a random sentinel key. It uses an `exaix_liveinspect` build. That build's worker stages what it can see, so the daemon quarantines the attempt, and the host checks the kept files for the key.
- `TestLiveDeniedRouteReceivesNothing` checks that an unregistered destination and a redirect target receive no connection.
- `TestLiveAttemptCompleteDeepSeek` sends one paid request. It also needs `EXA_LIVE_DEEPSEEK=1` and `DEEPSEEK_API_KEY` in the environment of the test. Only the daemon keeps the key.

```bash
EXA_LIVE_OCI_IMAGE=alpine@sha256:<64 hex> go test -count=1 -run 'TestLive(AttemptComplete|DeniedRoute)' ./cmd/exaix/
```

The mock provider and the daily cap have two live tests with the same gate. Neither one reaches a real provider:

- `TestLiveMockStrategiesInAttempt` selects the mock with `EXA_LLM_PROVIDER=mock` and runs one attempt for each strategy: `pattern`, `recorded` with a call site, `scripted`, `failing` and `slow`. It checks that the daemon logs no credential lookup and no egress request. An `exaix_liveinspect` attempt checks that the worker cannot open a connection to the host.
- `TestLiveDailyCapAcrossRestart` journals a priced DeepSeek call from a pinned TLS fake. A new daemon with the OpenAI profile then refuses the next attempt with `budget_exceeded` before any send. `exactl log list --filter provider.admission.refused` shows the refusal. With an empty journal, the same attempt is admitted and fails with `credential_unavailable`, because no key is set.

```bash
EXA_LIVE_OCI_IMAGE=alpine@sha256:<64 hex> go test -count=1 -run 'TestLive(MockStrategiesInAttempt|DailyCapAcrossRestart)' ./cmd/exaix/
```

The two Secret Service tests need `gnome-keyring-daemon`, `secret-tool` and `gdbus`. Each one starts a disposable keyring under a private session bus:

```bash
EXA_LIVE_SECRET_SERVICE=1 dbus-run-session -- go test -count=1 -run TestLiveSecretServiceReadsSecretToolItem ./internal/platform/credential/
EXA_LIVE_SECRET_SERVICE=1 dbus-run-session -- go test -count=1 -run TestLiveDaemonUsesSecretServiceWithoutEnvKey ./cmd/exaix/
```

## Core Layer 1 replay cases

[internal/core/l1/testdata/reference/core_l1_cases.json](../internal/core/l1/testdata/reference/core_l1_cases.json) holds the unpublished
version 2 cases for the kept Layer 1 operations. The conformance tool reads it,
seeds a temporary root and compares the actual Go consumer result with the
recorded reference. It writes nothing in the reference directory.

```json
{
  "schema_version": 2,
  "suite": "core-l1",
  "reference": {"parent": "<pinned commit>", "lockfile": "<pinned lockfile digest>"},
  "cases": [
    {
      "id": "config-explicit-root",
      "schema": "config-load",
      "input": {"kind": "json", "content": "{\"operation\":\"config-load\",\"seed\":[...],\"request\":{...}}"},
      "reference": {"kind": "value", "value": {"result": {}, "before": {}, "after": {}}}
    }
  ]
}
```

The `input.content` member names one operation, a bounded seed tree and the typed
request. Supported operations are `config-load`, `config-writes`, `journal`,
`blueprint-load`, `blueprint-fragments`, `context-load`, `context-card`,
`process-request` and `prompt-budget`. A seed path is relative, contains no `..` segment, and stays
below the replay root. A case holds at most 64 seed files and 1 MiB of seed
content.

`reference.value.result` is the typed consumer result or a stable issue
category. `before` and `after` map every relative file to its SHA-256 digest.
The replay fails on a changed result, a missing file, an unexpected file or a
result from another operation. A mismatch reports the case ID and the first
differing field, such as `value.after["exa.config.toml"]`.

The `blueprint-fragments` case records the pinned nested, missing and cyclic output.
Go adds the tighter host bounds and path policy from [Layout](layout.md#blueprint-fragments).
This D28 security narrowing is intentional: the case keeps the safe pinned marker and
warning behavior but refuses an unbounded read or a hostile path.

The process case uses the pinned raw child observation at the recorder seam.
Stage 4 owns the live launcher. Step 23 publishes the strict `core-l1`
generation and owns the required replay gate. Step 24 closes the inventory
against the executed evidence.

## Strict core-l1 replay

`make conformance` discovers the older suites and then replays the published `core-l1`
generation through the strict path. The path requires every seeded case ID, rejects an
unported subject or an unapproved `go` override, and fails when the selected generation
is absent or its case digests do not match the manifest.

`go run ./tools/conformance --receipt testdata/conformance/core-l1` writes one JSON
receipt after a successful replay. It names the selected generation, the pinned parent
and lockfile, and every executed case with its digest and `observed_keys`. The keys
include the result and any non-empty before or after tree matched in replay. The
command writes a receipt only after all 35 required `core-l1` cases pass.

The parent publishes a generation with `deno run -A scripts/go_port/conformance/publish_core_l1.ts`.
The locked flow writes the generation first and the selector last, so an interrupted
publication leaves the earlier selector and generation intact. A published generation is
never rewritten.

## Run content recovery and host profiles

`make check` runs the run-content publication and recovery tests on the local temporary
filesystem. The final gate records the live host and filesystem profile. A profile is
eligible for trusted publication only after real publication, interruption and recovery
pass on it. An unqualified profile refuses publication before I/O.

## Layer 1 inventory evidence

`make inventory-close` runs the strict `core-l1` replay into a private temporary
file. It also runs the Go assertion tests and passes their results to the close command.
The close command checks the replay receipt against the manifest selected by
`-core-l1-manifest`. It reads
[port/inventory/core_l1_evidence.json](../port/inventory/core_l1_evidence.json) and
checks that each keep row names the classified Go target and a passing assertion test
that exercises the target. Rows with pinned observations also name the exact replay
case and digest. Startup registry rules use named Go spec tests. A redesign row names
its replacement and a passing Go spec test.

The close rejects a stale generation, a partial or substituted receipt, an unrelated
case or assertion, a wrong owner, a missing handoff and a missing row.

## Formal-layer gate

`tools/formalgate` checks the `dafny` folder of one formal component. `make verify DAFNY=<path>`
runs it for every component under `internal/verified/` with the pinned Dafny 4.11.0 binary and
pinned `goimports`. The pre-commit hook runs `make verify` when a staged path is under
`internal/verified/` or is `internal/core/l0/reachability.go` or `internal/core/l0/decision.go`.
The [verify workflow](../.github/workflows/verify.yml) repeats the check in CI.

`make verify` uses these Make variables:

| Variable | Default | Purpose |
| --- | --- | --- |
| `DAFNY` | empty | Path to the pinned Dafny 4.11.0 binary; an empty value fails with `Set DAFNY to the pinned Dafny 4.11.0 binary.` |
| `DOTNET` | `dotnet` | .NET 8 SDK command that builds `FormalGateFacts.dll`. |
| `FORMALGATE_PLUGIN_DIR` | `.build/formalgate-plugin` | Output folder of the fact extractor plugin. |
| `VERIFY_TOOLS_DIR` | `$(CURDIR)/.build/bin` | Folder that holds the pinned `goimports` built from the `go.mod` tool block. |
| `VERIFY_RESOURCE_LIMIT` | `2000000` | Dafny resource limit passed to every component check. |

Before it runs dotnet or Dafny, `make verify` checks the layout of `internal/verified/`. The allowed
entries are a component folder `<comp>/` that holds `dafny/`, and the top-level files
`<comp>.lock.json` and optional `<comp>.approved.json`, each with a matching `<comp>/`; any other
entry fails. With no component it prints `make verify: no components` and exits 0. A component
without its lock file fails before the toolchain starts. Otherwise it builds the plugin and pinned
`goimports`, then runs one
`formalgate check` per component with `-lock internal/verified/<comp>.lock.json`, the optional
`-approved internal/verified/<comp>.approved.json`, `-go-module-name
github.com/dostark/exaix-go/internal/verified/<comp>` and `-resource-limit
$(VERIFY_RESOURCE_LIMIT)`.

The lock and approved list sit outside the component folder because the `generated` rule compares
every file beside `dafny/` with a fresh translation. The pre-commit hook runs `make verify` for any
staged path under `internal/verified/` or for `internal/core/l0/reachability.go` or
`internal/core/l0/decision.go`, including when the `make check` stamp matches. A missing `DAFNY`
fails that hook. The [verify workflow](../.github/workflows/verify.yml) runs the same target on
`push` and `pull_request` for changes to `internal/verified/**`, the two Layer 0 adapters,
`tools/formalgate/**`, `Makefile`, `go.mod`, `go.sum` and the workflow file. It installs .NET 8,
verifies the archive SHA-256 below and uses the unpacked `dafny` binary.

The pinned Dafny 4.11.0 Linux x86_64 archive is `dafny-4.11.0-x64-ubuntu-22.04.zip` with SHA-256
`a46a9ff7cdd720f7955854c78e95df13f4cfe6b80691b05f8654fe19e8267179`. Download and verify it with:

```bash
curl -fsSL -o dafny-4.11.0-x64-ubuntu-22.04.zip \
  https://github.com/dafny-lang/dafny/releases/download/v4.11.0/dafny-4.11.0-x64-ubuntu-22.04.zip
echo "a46a9ff7cdd720f7955854c78e95df13f4cfe6b80691b05f8654fe19e8267179  dafny-4.11.0-x64-ubuntu-22.04.zip" | sha256sum -c -
unzip -q dafny-4.11.0-x64-ubuntu-22.04.zip
```

```bash
go run ./tools/formalgate check -plugin <dll> [-dafny <path>] [-lock <file>] [-approved <file>] \
  [-go-module-name <name>] [-resource-limit <n>] <dafny-folder>
go run ./tools/formalgate digest -plugin <dll> [-dafny <path>] <dafny-folder>
```

The folder is `<component>/dafny`. The model copy `<component>.dfy` holds the model module
`<C>Model`, with no include and no import. The abstract module `<C>Contracts` includes only the
model file and imports only `<C>Model`. A refining module `<C>Impl` is optional. `<C>` is the
component name in any letter case, such as `RunLifecycle` for `runlifecycle`.

The gate does not parse Dafny itself. `-plugin` names the fact extractor, a Dafny plugin built
from `tools/formalgate/plugin` against the Dafny install. The gate runs `dafny resolve` with it.
After Dafny parses every file of the folder and every file they include, the plugin writes the
facts as JSON and Dafny goes on to resolve; once resolution succeeds without errors, the plugin
also attaches canonical resolved parameter types:

- the tokens of each file, from Dafny's own scanner, with comments and white space dropped;
- each include, with the file that Dafny resolved it to;
- each module, with its span, `abstract`, `refines`, imports and declarations: the kind, name,
  non-variant type parameters with their characteristics, parameters with their written and
  resolved types, and requires and ensures clauses read as calls;
- each node of the parse tree: its kind, file, line and the features that the subset forbids.

Every rule below reads these facts, so a rule sees the program as Dafny reads it. When Dafny stops
before the plugin runs, for example at a syntax error or a missing included file, the check fails
the `structure` rule with Dafny's message. The `check` command applies these rules:

- The component folder and its `dafny` folder are plain folders, not symbolic links; the gate
  checks this before it opens either. The folder holds only regular `.dfy` files. A symlink, a
  project file or another file fails.
- Every file of the folder uses only the allowed subset of Dafny. Any other form fails the
  `allow` rule:
  - Node kinds: each node of a folder file has a kind on the gate's allowed list. The list is
    closed, so a kind that a new Dafny version adds fails until the list names it. Classes,
    traits, iterators, newtypes, codatatypes, export sets, `assert ... by`, `calc`, `opaque`
    blocks, labels, `break`, `:-`, `this`, `old`, `fresh`, `is`, bitvectors and the extreme and
    two-state declarations are not on it.
  - Features: a `reads` or `modifies` clause, in a lambda or a loop too, `by method`, `static`,
    `opaque`, a member block of a type or a datatype, a nested module, a module with a dotted
    name, an import with an alias, and any declaration outside every module fail.
  - Keywords: of the words of the Dafny 4.11.0 grammar, only these appear: `include`, `module`,
    `abstract`, `refines`, `import`, `opened`, `ghost`, `method`, `lemma`, `function`,
    `predicate`, `const`, `type`, `datatype`, `returns`, `witness`, `requires`, `ensures`,
    `decreases`, `bool`, `int`, `nat`, `char`, `string`, `real`, `seq`, `set`, `map`,
    `true`, `false`, `if`, `then`, `else`, `match`, `case`, `forall`, `exists`, `in`, `var`,
    `assert`, `assume`, `while`, `invariant`, `return` and `as`. The token rule owns `expect`
    and `print`. The array and bitvector type tokens, such as `array2` or `bv8`, fail; Dafny
    scans `array1` and `bv01` as identifiers, and so does the gate. Some keywords, such as
    `least`, `greatest`, `hide`, `older` and `reveal`, are also names in Dafny; the subset does
    not take them as names.
  - Attributes: `{:axiom}`, `{:trigger ...}` and `{:induction ...}` only. The `@` attribute form
    fails.

  An `allow` problem stops the check: the other rules read only the subset.
- The model module and the abstract module refine no module. `<C>Contracts` is the only
  abstract module of the folder: Dafny reports nothing for a bodyless lemma of any abstract
  module, and an abstract refining module generates no Go. A module named `<C>Impl` refines
  `<C>Contracts`: without the refinement no translation would be compared with the committed Go.
  The model module, the abstract module and the refining module are each the only module of
  their file. A refined module, or one that shares a role module's file, would bring text into
  the contract that the lock does not hash.
- Every include resolves to a file of the folder. The model file includes and imports nothing.
  The file of the abstract module includes only the model file, and the abstract module imports
  only `<C>Model`. Every file of the folder is on the command line, so an import alone reaches a
  module of any of them.
- No file uses the statements `expect` or `print`, or a method named `Main`. The rule reads the
  parse tree, so comments and strings do not count. The attributes that would leave the proof,
  such as `{:extern}`, `{:print}`, `{:main}` or `{:verify false}`, fail the `allow` rule.
- In the abstract module only methods have no body. Every predicate, function, lemma and
  constant has a body or a value, and no type is opaque: Dafny reports nothing for a bodyless
  lemma of an abstract module. The rule does not cover the model or the refining module. There
  Dafny warns on a bodyless lemma and on a bodyless declaration with an ensures clause, and a
  bodyless function with neither is uninterpreted: it adds no axiom.
- Compiled functions and predicates cannot declare preconditions. Use a witnessed method
  for a partial operation. A model cannot define compiled methods. With a refinement,
  compiled methods must belong to the contract or its refinement. Each compiled method,
  function, predicate and constant of the refinement must match a compiled contract member by kind
  and name. Dafny checks the signature. Ghost helpers remain available.
- The requires clause of each method `<M>` is one call of the predicate `<M>Pre`, in any number
  of parentheses, that passes the method's parameters by name, all of them and in order. The
  clause may have a label. The predicate and method must declare the same non-variant, unbounded
  type parameters in order, including matching characteristics such as `(==)`, `(0)`, `(00)` or
  `(!new)`, and forward their names explicitly in that order. Input types are compared by Dafny's
  canonical resolved types when resolution succeeds (expanding non-constraining synonyms while
  keeping subset-type constraints intact), so module-qualified and opened spellings of the same
  type match while subset types remain distinct.
  A non-generic method cannot use a generic predicate with a shadowing type name. A
  non-generic `<M>Witness` proves one admissible input at one instantiation. It has no
  parameters, no requires clause, one ensures clause that is one call of `<M>Pre`, and a body.
  A method with no real precondition has the same form, with an `<M>Pre` whose body is `true`; a
  `requires true` or no requires clause fails.
- Multisets are excluded even in models. Before admitting them, check the generated Go
  result for an empty multiset compared with one containing 2^64 copies of one value.
  They must compare unequal. The pinned runtime can return equal.
- With `-lock`, the canonical digest of the model and contracts files matches the lock. The
  canonical form is the file's token stream from Dafny's scanner, so a comment or layout change
  keeps the digest, and a change of the tokens changes it.
- `dafny --version` reports 4.11.0. `dafny verify` passes with the resource limit and without
  `--allow-warnings`, and its report shows `Passed` for every witness lemma.
- `dafny audit` exits 0. Each of its findings has its own entry in the `-approved` list, keyed
  by file, module-qualified declaration and message. An entry needs a reason, cannot name the
  model or the abstract module, and must match a finding. A finding with no declaration cannot
  be approved.
- With a refining module, `dafny translate go --include-runtime=false` must produce the Go tree
  that is committed beside the `dafny` folder. Every file beside the folder is compared. Pass the
  package path with `-go-module-name`. Without a refining module, the component holds nothing
  beside its `dafny` folder, and any file there fails the `generated` rule.

`digest` prints the lock of a folder as JSON: an object that maps the model file and the abstract
module's file to their digests. A folder, version, `allow` or structure problem, such as a
missing model, a misnamed module or file, or a refined contract module, stops the check before
the other rules.

### Verified components and adapters

`internal/verified/<comp>/` holds the Dafny sources under `dafny/` and the generated Go beside them
(`<Comp>Model/`, `<Comp>Impl/`, `<comp>-go.dtr`). The lock at `internal/verified/<comp>.lock.json`
and optional approved list at `internal/verified/<comp>.approved.json` sit outside the folder. The
only allowed imports of `internal/verified/...` and `github.com/dafny-lang/DafnyRuntimeGo/v4/...`
are `internal/core/l0/reachability.go`, `internal/core/l0/decision.go` and the test
`internal/core/l0/verified_generated_test.go`. Adapters convert strings to Dafny only through one
helper, `dafnyText`, which refuses invalid UTF-8 with `invalidInput("<field>: invalid UTF-8")`
before `UnicodeSeqOfUtf8Bytes`; conversion back uses `VerbatimString(false)` and comma-ok type
assertions. Dafny implementations use the `r := ...` return assignment idiom and total contract
methods with `<M>Pre = true` returning typed result datatypes, so generated Go keeps `govet` clear.

`tools/layercheck` adds `verified-unchecked` for a Go file directly in `internal/verified/` or in a
component without `dafny/` (including excluded build tags), `verified-os` that permits only
`var _ = os.Args` in `internal/verified/`, `verified-host` for host imports, `verified-import` for
any other import outside the standard library, Dafny runtime and same component, and
`verified-adapter` for an unlisted importer of the runtime or verified packages. `tools/magicvalues`
and `tools/pkgdoc` skip `internal/verified/`, and `Makefile` `GO_FILES` excludes it. `.golangci.yml`
keeps `govet`, `staticcheck` `SA*`, `gosec`, `ineffassign`, `depguard` and `http-egress` active on
`internal/verified/` with zero exemptions. Its path-scoped exclusions apply only to `godoclint`,
`revive`, `gocritic`, `modernize`, `lll`, `gochecknoglobals`, `godot`, `goconst`, `mnd`, `gocognit`,
`errcheck` type assertions, `forcetypeassert`, `unused` on the `dummy` field and `staticcheck` `ST*`/`QF*`; the
formatters skip the generated tree. Never add a `// Code generated ... DO NOT EDIT.` header:
`generated: lax` would disable linters and the byte comparison forbids edits.

### Calling generated code

The gate checks source declarations and generated bytes. It does not check adapter calls.
Review each call and function value against the locked operations and a short list of
constructors and conversions. Keep helpers internal. Prefer a total public method with
a named true precondition. Return a typed refusal for an invalid action. Otherwise prove
that a total wrapper checks the domain before calling the partial method and expose only
the wrapper. Test invalid representations at the adapter and replay independent cases
through both layers. Go callers can violate a Dafny precondition after translation.

The small lifecycle fixture tests structure. Its step requires Running. Calling it on
Cancelled in generated Go can return Done. For behavior tests include both completing a
running run and refusing to finish a cancelled run with no state change.

### Dafny commands and reports

The commands run in the `dafny` folder and name its regular `.dfy` files, sorted. The argument
vectors are fixed:

```bash
dafny --version
dafny resolve <files> --plugin <dll>,<scratch>/facts.json
dafny verify <files> --resource-limit <n> --log-format "csv;LogFileName=<scratch>/verify.csv"
dafny audit <files>
dafny translate go <files> --go-module-name <name> --include-runtime=false \
  --resource-limit <n> --output <scratch>/<component>
```

No command passes `--allow-warnings`, `--library`, `--standard-libraries`, `--prelude`,
`--solver-path` or a project file. `<scratch>` is a temporary folder outside the component, so the
reports do not break the folder rule. `--resource-limit` counts Dafny resource units, not seconds;
the default is 2,000,000.

- **Version.** The first line of `dafny --version` is `4.11.0` or starts with `4.11.0+`.
- **Verify.** A non-zero exit fails the `verify` rule; a warning gives one. The csv report has a
  row `<Module>.<Name> (correctness),<Outcome>,...` for each declaration with a proof obligation.
  The row of each witness lemma, such as
  `RunLifecycleContracts.StepWitness`, must read `Passed`.
  A bodyless lemma has no row, so a missing row fails too.
- **Resolve.** Dafny splits the plugin argument at its first comma, so the scratch path holds no
  comma and no space; the gate refuses to run otherwise.
- **Audit.** `dafny audit` exits 0 when it reports a finding, so the gate parses its output. A
  non-zero exit, such as a resolution error, fails the `audit` rule. A
  finding line reads `<file>(<line>,<col>): Warning: <Name>: <message> Possible mitigation: ...`.
  The kind is the message up to ` Possible mitigation:`, with its full stop, for example
  ``Declaration has explicit `{:axiom}` attribute.``. The finding gives the bare name. The
  declaration is the module that contains the finding's position, a dot, and the name, such as
  `RunLifecycleImpl.Fact`: in the allowed subset no module holds a module or a type. The
  position's column counts UTF-16 code units from 0, as Dafny's does, so a character outside
  the Basic Multilingual Plane counts two. The output also repeats the resolver's
  warnings, with no name, and shows a resolution error as an `Error` line. Neither can be
  approved. `dafny audit` reports only the files on its command line: an assumption in a file
  outside the folder gives no finding, and the include rule stops it.
- **Approved list.** A JSON list of objects with `file`, `declaration`, `kind` and `reason`.
  Unknown fields fail. Each entry approves one finding, so two findings with one key need two
  entries. The key has no line, so moved code keeps its approval.
- **Translate.** With a refining module, the gate translates into `<scratch>/<component>-go`. It
  keeps the folder of each module package and the `.dtr` record, and drops the top-level Go file,
  which holds only the empty default module. The kept files must equal every file beside the
  `dafny` folder. A missing, changed or extra file fails, at any depth, and so does a file that
  is not regular. Dafny runs `goimports` from `PATH` on the translation and fails without it. The `.dtr` record and the generated Go hold no machine
  path, so the translation is the same on every run.

The canonical form of the lock writes each token of a file on its own line, as its length in
bytes, a colon and its bytes. It drops comments and keeps every literal byte for byte. The length
keeps two token streams apart even when their texts join to the same bytes. The digest is the
SHA-256 of that text, in hexadecimal.

The plugin source is `tools/formalgate/plugin`: a .NET 8 class library that references
`DafnyCore.dll`, `Boogie.Core.dll` and `Boogie.BaseTypes.dll` from the Dafny install and does not
copy them. Build it against the same install that the gate runs:

```bash
dotnet build tools/formalgate/plugin/FormalGateFacts.csproj -c Release \
  -p:DafnyHome=$HOME/.local/dafny/current -o .build/formalgate-plugin
```

The fixtures in `tools/formalgate/testdata/cases` lay out one escape each over the base
component in `testdata/base/runlifecycle`: the base `dafny` folder, the case's `dafny` files
over it, its `tree` beside the folder, and an optional symlink, approved list and recordings. The
`case.json` file lists the rules the case breaks. Each case records the plugin's facts in
`facts.json`, or `null` when Dafny stopped before the plugin, and the reports in `verify.csv` and
`audit.txt`; the base folder's own `facts.json` holds the facts of the base component, from which
the tests take the lock. `TestFixtureCases` runs in `make test` and checks every rule except the
version, verify and translation rules on the recordings. `TestFixtureCasesLive` runs real Dafny
with the plugin on every case. It skips unless `EXAIX_GO_DAFNY` names the Dafny binary and
`EXAIX_GO_FORMALGATE_PLUGIN` the built plugin, and fails when a recording differs from the live
output. `EXAIX_GO_FORMALGATE_UPDATE=1` rewrites the recordings instead. `make formalgate` builds
the plugin into `.build/formalgate-plugin` and runs every test of the gate with it:

```bash
make formalgate DAFNY=$HOME/.local/dafny/current/dafny
```

## Gate tiers

| Tier | When | Command | Adds to the tier above |
| --- | --- | --- | --- |
| Focused | RED, GREEN and fixes | `go test -run '<Test>' ./<package>` | — |
| Witness | automatic in `make check` and `make ci` when witness files exist; explicit anytime | `make witness` | `layercheck -tags planwitness`, tagged `go build`, host and four-target foreign compile-only test binaries in a temp directory, host `vet`, and host `lint` |
| Step | once per plan step, before its commit; the pre-commit hook runs it as `make check-cached` | `make check` | index, format, agent docs, layers, inventory reference, conformance, vet, tidy, lint, the host tests, the `linux/amd64` build and the edition stub |
| Close | once, to close a phase or before a merge | `GOFLAGS=-count=1 make check RACE=1` | the race detector; `-count=1` makes every test run fresh instead of reusing a cached pass |
| CI | every pull request | `make ci` | the vulnerability scan and every release target (`make build-all`) |

Do not run `go test ./...` or `make test` before `make check`: the step tier already runs the
suite once. A step that adds a module runs `make vuln`; a step that adds a platform file, a
build tag or a cgo file runs `make build-all`. Both stay out of the step tier because they
are slow.

`make check` prints one line per target with its duration, for example `gate lint: ok (41.2s)`,
and a total, so a slow gate shows in every run. A commit that stages only documents runs a
shorter list in the pre-commit hook; the [gate runner](#gate-runner) section describes it.

## Gate runner

`tools/gaterun` runs the gate lists. `make check` calls `go run ./tools/gaterun run -make make <targets>`:
it runs each target in order, prints its duration and stops at the first failure with
`gate <target>: failed (<duration>)`.

The pre-commit hook calls `go run ./tools/gaterun precommit` through `make check-cached` when the
check stamp does not match. It reads the staged paths with `git diff --cached --name-only --no-renames`.
When every staged path is a document, it runs `check-index`, `agentsdoc` and `docs-check`, then
the tests that read a staged document. Otherwise it runs `make check`.

A document here is `README.md`, `AGENTS.md`, or a `.md` file under `docs/` or `.agents/`. A `.md`
file under `testdata/`, a fixture or a package `README.md` is test input, so staging one runs the
full list. A renamed file counts as its deleted and its added path.

A test reads a document when the test, or a function or variable that it refers to, holds a
string literal that is the document's file name, or a relative path that ends with it. The
runner runs those tests with `go test -count=1 -run`. When no test reaches a reading function
or variable, it runs the whole package. A file name that several
documents share, such as `README.md`, selects the readers of all of them.

The documents-only path skips `*_planwitness_test.go` and planwitness-constrained files during
test selection so tagged witnesses never run untagged, and it never writes the check stamp, so
the next commit that stages code runs the full list. When witness files exist in the tree,
`CHECK_TARGETS` includes `witness` automatically for `make check`, `make check-cached` and
`make ci`. CI runs `make ci` on every pull request whatever the hook ran.

## Built-binary tests

The `cmd/exaix` tests run the compiled command, and they take most of the `test` gate.

- `TestMain` builds `exaix` once with `CGO_ENABLED=0` into a temporary directory and removes
  it after the run. `buildBinary` gives each test its own directory with `exaix` and `exactl`
  linked to that build. The program selects its role from its name.
- A test that needs build tags calls `buildTaggedPrograms`. It builds the command once per
  tag set and `CGO_ENABLED` value in the `TestMain` directory, renames the finished file into
  place and links it into the test's own owner-only directory.
- A test adds files beside its links and never changes the linked file. For example, the
  `exaix_fakeoci` build trusts a fake `podman` because it is in the binary's directory.
- Each test starts its own daemon in its own workspace, so no journal or request is shared
  between tests. A start takes about a second; a build takes a few seconds on a warm cache.
- A new built-binary test uses one of the two helpers. A test that needs its own build
  states the cost in a comment.
- Each test calls `t.Parallel()`, because its workspace, daemon and binary directory are its
  own. A test stays serial when it changes process state: `t.Setenv`, a signal handler, or an
  in-process `attempt qualify` run, which sets the host sentinel variable. Go runs the serial
  tests first and the parallel tests after them, so the two never overlap.
- A parallel test keeps its subtests in order and states it with
  `//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.`

## Targets

```bash
make check        # index, format, agent docs, layers, inventory reference, conformance, vet, tidy, lint, tests, linux/amd64 build and stub
make check RACE=1 # the same list with the race detector, before a merge
make ci           # the CI list: the vulnerability scan, then check with RACE=1 and every release target
make build-all    # build every release target: linux/amd64, linux/arm64, darwin/arm64 and windows/amd64
make lint         # pinned golangci-lint plus formatter checks
make lint-version # verified linter version
make conformance  # replay every published compatibility suite
make inventory    # validate the committed inventory data
make inventory-close # require verified inventory evidence
make parsers      # replay the YAML and TOML cases
make hooks        # install the pre-commit and commit-msg hooks through the Git hook path
make pkgdoc       # check the purpose and boundary of every package comment
make witness      # check root-module *_planwitness_test.go files under -tags planwitness
make scenarios    # run the standalone scenario pack end to end
make formalgate DAFNY=<path> # run the formal-layer gate fixtures with real Dafny
make verify DAFNY=<path> # check every internal/verified component with pinned Dafny and goimports
```

### Witness gate

`make witness` validates committed root-module caller witnesses named `*_planwitness_test.go`.
Each witness file must sit in the root module (`editionstub` and `tools/sqlitequal` reject witness
files with `planwitness-module`) and start on line 1 with either `//go:build planwitness` or a
strict conjunction `//go:build planwitness && <target-expr>` using distinct tokens from
`{linux, darwin, windows, unix, amd64, arm64}` that match at least one declared target
(`linux/amd64`, `linux/arm64`, `darwin/arm64`, `windows/amd64`). Non-test or misnamed files fail
`planwitness-form`; missing, line-2+, logical OR, negated, duplicate, non-target, legacy `+build`,
extra, or vacuous constraints fail `planwitness-constraint`; `//layercheck:host-test` fails
`planwitness-exemption`. Witness files are checked under production import policy without test
exemptions.

The target prints `witness gate: <name>` before each step and `witness gate rejected: <name>` on
failure, stopping before later gates and removing its temporary binary directory on exit:

1. `GOWORK=off go run ./tools/layercheck -tags planwitness` (four targets, `CGO_ENABLED=1` file policy)
2. `GOWORK=off CGO_ENABLED=0 go build -tags planwitness ./...`
3. Host compile-only test binaries (`CGO_ENABLED=1 go test -tags planwitness -c`) into a temporary
   directory for every root package with tests, never executing `init` or `TestMain`
4. Per-target foreign compile-only test binaries (`CGO_ENABLED=0 GOOS=<os> GOARCH=<arch>`) for root
   packages whose per-target `go list -tags planwitness` output selects a `*_planwitness_test.go`,
   never executing them
5. `GOWORK=off go vet -tags planwitness ./...` (host target only)
6. `GOWORK=off go run ./tools/lint run --build-tags=planwitness ./...` (host target only)

`go vet` and `tools/lint` evaluate only the host platform context; four-target import policy is
checked by `tools/layercheck` and four-target witness compilation by step 4. When running
`make witness` standalone, pair it with the companion style checks `make fmt`, `make tidy`,
`make lint`, `make pkgdoc`, `make inventory` and `make agentsdoc`.

**Activation and caching.** `WITNESS_FILES` scans non-excluded Go files (excluding `.git`,
`.build`, `vendor` and `testdata`, including nested modules) for `*_planwitness*.go` or any
pre-`package` `//go:build` or `// +build` line referencing `planwitness`. When `WITNESS_FILES`
is empty, `CHECK_TARGETS` omits `witness`, and explicit `make witness` prints
`witness: no planwitness files selected` and exits 0 without running tagged gates. When
`WITNESS_FILES` is nonempty, `make check`, `make check-cached` (on code changes) and `make ci`
run `witness` automatically. Because `CHECK_KEY` hashes the staged index tree, Go version and
untracked files, adding, editing, renaming or deleting a witness invalidates the stamp; a failed
gate or a docs-only precommit run writes no stamp, so retries always rerun until green.

**Release isolation and source scanners.** `make build`, `make build-all` and `make stub` run a
preflight before creating temporary build outputs: they reject any `GOFLAGS` `-tags` or `--tags`
token equal to `planwitness` with `release build refuses GOFLAGS tag planwitness` (preserving
unrelated flags such as `-buildvcs=false`), run `tools/layercheck`, and verify that release file
selection contains no witness files. `tools/magicvalues`, `tools/pkgdoc` and `tools/inventory`
ignore `*_planwitness_test.go` and planwitness-constrained files without any tag flag, so
witness code never supplies repeated-literal findings, duplicate package comments, kept
declarations or ordinary test evidence while production and platform checks stay active.

`make scenarios` builds `exaix` and `exactl` with the test-only `exaix_fakeoci` tag, puts fake `podman` and
`run-plan-agent` programs beside them and runs `tools/scenariorun` on `testdata/scenarios`. `make test`, and
therefore `make check`, runs the same test. The [scenario runner guide](scenario-runner.md) describes the
command.

`TestLiveCutoverBuiltBinariesWithoutDeno` runs the passing pack scenario with real Podman. It builds `exaix`,
`exactl` and `scenariorun` with `CGO_ENABLED=0` and no build tags, puts a `deno` program first on `PATH` and runs
the compiled runner in a copy of the pack. The scenario ends with `exactl log verify` on its own journal. The test
skips unless `EXA_LIVE_OCI_IMAGE` names a digest-pinned image and rootless Podman is available:

```bash
EXA_LIVE_OCI_IMAGE=alpine@sha256:<64 hex> go test -count=1 -run TestLiveCutoverBuiltBinariesWithoutDeno ./tools/scenariorun/
```

`make check` refuses to run with unstaged tracked changes, because a staged snapshot
must not hide a worktree fix. The workflow invokes `make ci`. The local list leaves out the
vulnerability scan, the race detector and the other release targets, because they are slow;
CI runs them on every pull request. The pre-commit hook runs
`make check-cached`, which skips the list when `make check` already passed on the same
index tree, Go version and untracked files. Any other change runs the full list, or the
shorter documents-only list of the [gate runner](#gate-runner). The workflow uses Go 1.27.5, `GOTOOLCHAIN=local`, `contents: read` and full
history. It does not use a separate lint Action.

The layer checker runs before every target that compiles an internal package. A forbidden
import then reports its layer rule and its path, not a compile error such as an import cycle.
A new target that compiles an internal package belongs after `layercheck`.

## Updating the pin

1. Choose the release and confirm a clean runner can build the module with its Go version.
2. Download every supported host archive from the official release URL.
3. Compute the archive and extracted-binary SHA-256 for each host.
4. Update [tools/lint/lock.json](../tools/lint/lock.json) and run `make lint-version` on each supported host.
5. Run `make check`.

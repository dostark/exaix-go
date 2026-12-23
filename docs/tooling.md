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
| `internal/testutil` | `test utility` |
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

## Plan commands

`exactl plan show` and `exactl plan approve` send one request to the running daemon. They open no
journal.

```text
exactl plan show <run-id> [--config <path>] [-o <format>]
exactl plan approve <run-id> --plan-digest <digest> [--request-id <id>] [--config <path>] [-o <format>]
```

```bash
exactl plan show 11111111-1111-4111-8111-111111111111 --output=json
exactl plan approve 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> -o json
```

The run ID comes first. Each option takes a separate value or an equals sign and may appear once.
`-o` and `--output` select `text`, the default, or `json`. An invalid run ID, digest, request ID or
option prints the usage line. Without `--request-id`, `exactl` generates a UUIDv4 and prints
nothing about it; a lost reply uses `plan show`. An approval leaves the run in
`awaiting_plan_approval` and does not start execution.
[Request planning](request-planning.md#show-and-approve-a-plan) lists the output fields and
refusals.

| Exit | Result |
| --- | --- |
| 0 | Prints the plan result |
| 1 | The configuration, the workspace root, the runtime directory, the daemon socket or dial, the request ID generation or the output write failed |
| 2 | Usage error or `bad_request` |
| 3 | `not_found` |
| 4 | Another refusal by the daemon |
| 5 | `not_running` or `unavailable` |

## Plan views

`exactl plan approve` makes the daemon publish the approved view.
The approved plan view store publishes `<request-id>_plan.md` from the Plans directory to the
Active directory and archives a previous Active view as
`<request-id>_plan_archived_<timestamp>.md`, with `_1` to `_99` for a taken name. When the plan and
active paths name one directory, the approved view replaces the source under that name and the
archive keeps a copy. Startup refuses unsafe overlaps among the Requests, Plans, Active and Archive
roots. It publishes the new view atomically, removes the Plans source last and returns a bounded
reason on a refusal. A crash between the archive link and Active removal, or a FUSE or double-mount
directory identity, can leave a stale or duplicated view; the view is never authority. The
[approved plan view](request-planning.md#approved-plan-view) section owns the paths, the order,
the read limits and the refusal reasons.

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
`result_too_large`. A hot rollback journal is refused without recovery by the journal commands.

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

`exactl log verify --db <path> [--checkpoint <file>]` verifies one journal file read-only and
offline. The path can be relative or absolute, and `--db=<path>` and `--checkpoint=<file>` are
accepted. Each option may appear once; an empty value or another argument is a usage error.

```text
$ exactl log verify --db .exa/journal.db
OK: true
Rows checked: 8
Unverifiable prefix: 2
First broken row: -
checkpoints: 0
pin: none
```

The command works in this order:

1. `journalstore.OpenQuery` refuses a missing file, a symlink, a non-regular file, a foreign database
   or a schema mismatch on a read-only connection with `mode=ro`, `query_only(1)` and
   `trusted_schema(0)`. It does not create, convert or recover the journal. A hot rollback journal is
   refused as `open_failed` without changing any file. SQLite may create or use `-wal` and `-shm`
   query side files as documented; the main journal bytes and row count stay unchanged.
2. It reads the chain with `CAST(timestamp AS TEXT)` through `QueryStore.ChainRows` and verifies it
   with `l1.VerifyJournalChain`. It never appends a row and never sets write-ahead logging.
3. It counts `journal.checkpoint` rows and verifies each in rowid order: it decodes the payload
   strictly, calls `l0.VerifyCheckpoint`, finds the earlier covered row with the same
   `covered_row_id`, `covered_head` and SQLite sequence (`seq`), and requires one key ID and public
   key across all checkpoints. A bad signature, key identity inside a checkpoint, covered row or
   covered head fails `checkpoint_signature_invalid`; a second key ID fails `checkpoint_key_changed`.
4. With `--checkpoint <file>`, after the chain and checkpoints verify, it reads the pin JSON
   `{row_id, head, key_id, public_key, seq}` and requires a matching `journal.checkpoint` row with
   the same covered head, key ID, public key and covered sequence. The pin path must name a
   regular file of at most 4096 bytes; an oversized, device, directory or other non-regular pin
   path fails `checkpoint_pin_mismatch` without blocking. A missing row fails
   `checkpoint_pin_missing`; any differing field or an unreadable or malformed pin fails
   `checkpoint_pin_mismatch`. Only a successful pin check reports `pin: verified`; otherwise the
   line is `pin: none`.

The first four report lines describe the hash chain. `OK` is true only when the chain, every
checkpoint and the optional pin verify. `checkpoints` is the number of checkpoint rows in the
journal. A checkpoint or pin failure keeps the chain counts and prints `First broken row: -`, the
row count and the `checkpoints` total.

An `activity` table is accepted only when its definition equals the pinned one, apart from letter case, spacing
and comments. A unique index other than the primary key, or a trigger on the table in any letter case, is
refused. A row is acknowledged only after the store reads its hash links back.

A report or failure line shows a row ID as it is, unless the ID holds a character that cannot be printed
or invalid UTF-8. Such an ID is printed as a quoted ASCII string. For a row with a NULL ID the report shows `-`
and a broken-chain failure line shows `null`.

| Exit status | Meaning | Output |
| --- | --- | --- |
| 0 | The chain, every checkpoint and the optional pin verify. | Six report lines on standard output. |
| 1 | The store refuses the file or a read fails. | One `journal store error: <kind>` line on standard error; no report. |
| 2 | The command line is malformed. | A usage message on standard error. |
| 6 | The chain, a checkpoint or the pin fails. | Six report lines on standard output and one failure line on standard error. |

A broken chain reports `Journal integrity FAILED at row <id>`. A checkpoint failure reports
`Journal integrity FAILED at row <checkpoint-row-id>: <reason>` with `checkpoint_signature_invalid`
or `checkpoint_key_changed`. A pin field mismatch with a matching row reports
`Journal integrity FAILED at row <row-id>: checkpoint_pin_mismatch`; a missing or unreadable pin
reports `Journal integrity FAILED: <reason>` with `checkpoint_pin_missing` or
`checkpoint_pin_mismatch`.

| Store error kind | Meaning |
| --- | --- |
| `not_found`, `not_regular`, `symlink` | The path is missing, is no regular file, or is a symbolic link. |
| `unsafe_mode` | The journal mode is `off`, `memory` or unknown. |
| `open_failed` | The file cannot be opened, cannot be read, or is a hot rollback journal. No recovery is attempted. |
| `not_journal` | The file is no database, or `activity` is missing or is not a table. |
| `schema_refused` | The definition, an index or a trigger differs from the accepted table. |
| `busy` | Another connection holds the lock, or the operation timed out. |
| `write_failed` | An append or its read-back failed on a writable store command. |

`Error()` returns the kind only: never a driver message or a host path. A canceled context returns the context
error. An acknowledgment means a committed transaction under `synchronous = FULL`.

### Store records

The writable store writes `log/slog` records to `journalstore.Options.Logger`. A nil logger
discards them. The read-only `log verify` and `log checkpoint export` commands never write store
records. No record holds payload content.

| Record | Level | Written when | Fields |
| --- | --- | --- | --- |
| `journal.append` | Debug | Rows are committed. | `sequence`, `head_hash`, `rows`, `trace_id` |
| `journal.append.refused` | Warn | An append or a transaction read is refused. | `cause`, `trace_id` |
| `journal.tx.rolled_back` | Info | A write transaction commits nothing after its callback, or an append fails to insert or commit. | `cause`, `rows_discarded`, `trace_id` |

The refusal causes are `invalid_record`, `schema_refused`, `run_trace_mismatch` and `row_mismatch`. The
rollback causes are `already_consumed`, `callback_error`, `commit_failed` and `write_failed`.

## Journal checkpoints and signing

With a signing key, the daemon appends one `journal.checkpoint` row after every 256 acknowledged
non-checkpoint rows and one final checkpoint at a clean stop when rows follow the last checkpoint.
The checkpoint row joins the hash chain. Its payload has the fields `{seq, covered_row_id,
covered_head, key_id, public_key, signature}`:

- `seq` is the SQLite rowid of the covered row.
- `covered_row_id` is the UUID of the covered row.
- `covered_head` is the chain head hash after the covered row.
- `key_id` is the first 16 bytes of the SHA-256 of `public_key`, in lowercase hex.
- `public_key` is the 32-byte Ed25519 public key and `signature` is the 64-byte Ed25519
  signature over `exaix-journal-checkpoint-v1\n<covered_row_id>\n<covered_head>`.

A checkpoint sign or append failure logs `daemon.checkpoint.failed`. It never fails the original
append and keeps the pending rows for the next acknowledged append or stop drain. Observe and write
run under one mutex, and the clean stop drain is bounded by the daemon drain limit.

Prepare the signing key with:

```bash
exactl log key init --config ./exa.config.toml
```

The command selects the startup config exactly as the daemon does: `--config <path>` or
`--config=<path>` (at most once), then `EXA_CONFIG_PATH`, then `exa.config.toml` in the current
directory. It resolves a relative `system.root` against the config directory and follows symlinks
before computing the canonical root digest. Each run writes no file and no Secret Service item.

On success it prints a new base64 32-byte Ed25519 seed on standard output and one store command on
standard error, then exits `0`:

```text
<base64 seed>
secret-tool store --label=exaix-journal-signing application exaix purpose journal-signing workspace <digest>
```

Pass the seed through standard input to `secret-tool store` with the exact attributes printed on
standard error. Never put the seed in command arguments, logs, files, journal rows, or failure
output. The daemon reads the default collection item whose attributes are exactly
`application=exaix`, `purpose=journal-signing` and `workspace=<digest>`, where `<digest>` is
`sha256` of the canonical workspace root bytes. It trims leading and trailing CR/LF from the item
value only; named provider key lookup is unchanged. Non-Linux hosts and hosts without a Secret
Service item cannot read the key.

When the key is missing or the lookup is unavailable, the daemon logs `daemon.checkpoint.unavailable`,
keeps `journal_signing=unavailable` in `daemon status`, and writes no checkpoint row before or after
a clean stop. An unavailable lookup constructs no checkpointer. On failure `log key init` prints
`log key error: <reason>` (`config_invalid`, `root_invalid`, or `internal_error`) on standard error
with no seed on standard output and exits `1`. Malformed arguments print
`usage: exactl log key init [--config <path>]` and exit `2`.

### Export a checkpoint pin

```bash
exactl log checkpoint export --db .exa/journal.db --out journal-pin.json
```

The command accepts `--db <path>` or `--db=<path>` and `--out <file>` or `--out=<file>`, each
exactly once. It reads the journal through `OpenQuery` and `QueryStore.ChainRows` without changing
the main journal bytes or rows, selects the latest `journal.checkpoint` row in rowid order, and
writes the pin JSON `{row_id, head, key_id, public_key, seq}` with mode `0600`. It creates the output
file with `O_CREATE|O_EXCL`, so an existing file is never replaced. A failed write removes the
partial output and accepts no pin. Success prints nothing and exits `0`.

Malformed arguments print `usage: exactl log checkpoint export --db <path> --out <file>` and exit
`2`. A store refusal prints one `journal store error: <kind>` line and exits `1`. A journal with no
checkpoint prints `log checkpoint error: checkpoint_pin_missing`; an existing output path prints
`log checkpoint error: file_exists`; other export failures print `log checkpoint error: write_failed`;
a malformed checkpoint payload prints `log checkpoint error: checkpoint_signature_invalid`. These
failures exit `1`.

Keep the exported pin outside the host or in a separate trusted location. Without `--checkpoint`,
`log verify` checks signatures against the public key embedded in each checkpoint row; a same-user
rewrite can replace that key and re-sign the chain (an unpinned check). With `--checkpoint`, a
matching pin detects a rollback, truncation behind the pinned checkpoint, a rewritten row or a key
change (a pinned check). The guarantee is bounded by trust in the saved pin: replacing both the
journal and the pin still passes.

The daemon signs checkpoints on the supported host profiles in
[Attempt isolation](attempt-isolation.md#supported-profiles), with a signing key in the Linux
Secret Service. On a host or configuration without the key the daemon reports
`journal_signing=unavailable`, writes no checkpoint, and `log verify` reports `checkpoints: 0`.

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

`tools/formalgate` is a digest-verifying wrapper around the pinned third-party `provright`
`v0.3.0` (`v0.3.0`, Apache-2.0) tool. It verifies release assets from
`https://github.com/dostark/provright/releases/download/v0.3.0`, caches them, and forwards
commands to the verified binaries. The repository does not build `FormalGateFacts.dll` from
source and does not require .NET 8. The plugin is the prebuilt DLL archive locked in
[tools/formalgate/lock.json](../tools/formalgate/lock.json).

`make verify DAFNY=<path>` checks every component under `internal/verified/` with the pinned
Dafny 4.11.0 binary and pinned `goimports`. The current components are
`internal/verified/lifecycle`, `internal/verified/reachability`, `internal/verified/decision`,
`internal/verified/policy`, `internal/verified/dispatch`, `internal/verified/tooloffer`, and
`internal/verified/confinement`.
The pre-commit hook runs `make verify` when a staged path is under `internal/verified/` or is
`internal/core/l0/reachability.go`, `internal/core/l0/decision.go`,
`internal/core/l0/run_state.go`, `internal/core/l0/policy.go`,
`internal/core/l0/dispatch.go`, `internal/core/l0/planning_tools.go`, or
`internal/core/l0/tool_confinement.go`. The [verify workflow](../.github/workflows/verify.yml) runs
the same target on `push` and `pull_request`; it verifies the pinned Dafny archive and uses
the unpacked `dafny` binary without a .NET setup step.

`make formalgate-version` runs `go run ./tools/formalgate version`. `make formalgate
DAFNY=<path>` runs `go run ./tools/formalgate corpus -dafny "$(DAFNY)"` against the verified
portable corpus archive. Both commands report failures on standard error and by exit code.

`make verify` uses these Make variables:

| Variable | Default | Purpose |
| --- | --- | --- |
| `DAFNY` | empty | Path to the pinned Dafny 4.11.0 binary; an empty value fails with `Set DAFNY to the pinned Dafny 4.11.0 binary.` |
| `VERIFY_TOOLS_DIR` | `$(CURDIR)/.build/bin` | Folder that holds the pinned `goimports` built from the `go.mod` tool block. |
| `VERIFY_RESOURCE_LIMIT` | `4000000` | Dafny resource limit passed to every component check. Contradictory-assumption warnings need headroom above the profile default on reachability. |
| `VERIFY_COMPONENTS` | empty | Optional space-separated component names to verify after unconditional layout and lock checks. An unknown or malformed name fails closed. |

Before it runs Dafny, `make verify` checks the layout of `internal/verified/`. The allowed
entries are a component folder `<comp>/` that holds `dafny/`, and the top-level files
`<comp>.lock.json` and optional `<comp>.approved.json`, each with a matching `<comp>/`; any other
entry fails. With no component it prints `make verify: no components` and exits 0. A component
without its lock file fails before the toolchain starts. It builds pinned `goimports`, then
runs one wrapper check per component:

```bash
go run ./tools/formalgate check \
  -dafny "$DAFNY" \
  -lock internal/verified/<comp>.lock.json \
  [-approved internal/verified/<comp>.approved.json] \
  -go-module-name github.com/dostark/exaix-go/internal/verified/<comp> \
  -resource-limit "$(VERIFY_RESOURCE_LIMIT)" \
  internal/verified/<comp>/dafny
```

The component's `lock.json` and approved list sit outside the component folder because the
`generated` rule compares every file beside `dafny/` with a fresh translation. The pre-commit
hook runs `make verify` scoped with `VERIFY_COMPONENTS` to only the staged component(s) or
adapter(s) for any staged path under `internal/verified/` or for
`internal/core/l0/reachability.go`, `internal/core/l0/decision.go`,
`internal/core/l0/run_state.go`, `internal/core/l0/policy.go`,
`internal/core/l0/dispatch.go`, `internal/core/l0/planning_tools.go`, or
`internal/core/l0/tool_confinement.go`, including when the
`make check` stamp matches, falling back to all components on ambiguous entries directly under
`internal/verified/`. A missing `DAFNY` fails that hook. The
[verify workflow](../.github/workflows/verify.yml) runs the same target on `push` and
`pull_request` for changes to `internal/verified/**`,
`internal/core/l0/reachability.go`, `internal/core/l0/decision.go`,
`internal/core/l0/run_state.go`, `internal/core/l0/policy.go`,
`internal/core/l0/dispatch.go`, `internal/core/l0/planning_tools.go`,
`internal/core/l0/tool_confinement.go`, `tools/formalgate/**`, `Makefile`, `go.mod`,
`go.sum` and the workflow file.

The pinned Dafny 4.11.0 Linux x86_64 archive is `dafny-4.11.0-x64-ubuntu-22.04.zip` with SHA-256
`a46a9ff7cdd720f7955854c78e95df13f4cfe6b80691b05f8654fe19e8267179`. Download and verify it with:

```bash
curl -fsSL -o dafny-4.11.0-x64-ubuntu-22.04.zip \
  https://github.com/dafny-lang/dafny/releases/download/v4.11.0/dafny-4.11.0-x64-ubuntu-22.04.zip
echo "a46a9ff7cdd720f7955854c78e95df13f4cfe6b80691b05f8654fe19e8267179  dafny-4.11.0-x64-ubuntu-22.04.zip" | sha256sum -c -
unzip -q dafny-4.11.0-x64-ubuntu-22.04.zip
```

### Wrapper subcommands

The wrapper accepts these forms:

```bash
go run ./tools/formalgate version
go run ./tools/formalgate check [-dafny <path>] [-lock <file>] [-approved <file>] \
  [-go-module-name <name>] [-resource-limit <n>] <dafny-folder>
go run ./tools/formalgate digest [-dafny <path>] <dafny-folder>
go run ./tools/formalgate corpus [-dafny <path>] [-parallel <n>] [-json]
```

`version` verifies the cached or downloaded CLI binaries, plugin DLL, and retained corpus
archive, checks that `profile.dafny_version` equals `lock.dafny_version`, runs the verified
`provright version`, confirms its reported versions match the lock, and prints
`provright 0.3.0` and `dafny 4.11.0`. `check` and `digest` require profile/lock Dafny version
equality, verify that `dafny --version` starts with the locked version or
`<locked-version>+`, ensure the verified CLI and plugin assets, and run the verified reference
gate with the absolute repository `profile.json` and cached plugin DLL. `check` forwards
`-lock`, `-approved`, `-go-module-name` and `-resource-limit` when supplied and refuses a
wrapper `-plugin` override. `digest` forwards only `-profile`, `-plugin`, `-dafny` and the
folder. `corpus` verifies Dafny and assets, re-extracts the retained corpus archive into a fresh
temporary directory, runs the verified `provright-corpus` binary with the profile's profiles,
absolute profile/plugin/Dafny paths, placeholders `{lock}`, `{approved}` and `{dafny_dir}`, and
any forwarded `-parallel` or `-json` flag, then removes the temporary corpus tree and returns
the child exit code.

The wrapper uses `EXAIX_GO_FORMALGATE_CACHE` when set; otherwise it uses
`os.UserCacheDir()/exaix-go/formalgate`. Managed entries are keyed by archive digest prefix
under `<base>/<version>/<archive-sha256[:16]>/`:

- CLI entry: retained `archive.tar.gz`, verified `bin/provright` and `bin/provright-corpus`
  (mode `0755`).
- Plugin entry: retained `archive.tar.gz`, verified `plugin/FormalGateFacts.dll`.
- Corpus entry: only retained `corpus.tar.gz`; no extracted corpus tree is persisted.

The wrapper rejects a symlinked cache base, a symlinked managed path, or a cache base whose
canonical path differs from its clean path. Installs use a unique sibling staging directory,
verify the archive and every extracted binary/DLL digest, then rename completed entries into
place and remove failed staging. Reuse re-hashes retained archives, binaries and the DLL.
Extraction rejects absolute paths, empty or `..` segments, duplicate entries, symlinks, hard
links, devices, FIFOs and other non-regular entries. All wrapper errors fail closed with a
non-zero exit code.

### Lock, profile and cache contracts

[tools/formalgate/lock.json](../tools/formalgate/lock.json) pins `version`, `tag`,
`dafny_version`, `source_date_epoch`, `base_url`, host assets (`archive`, `sha256`, `binaries`
with `provright` and `provright-corpus` digests), `plugin` (`archive`, `sha256`, `dll`,
`dll_sha256`)
and `corpus` (`archive`, `sha256`). Supported hosts are exactly `linux/amd64`, `linux/arm64`,
`darwin/amd64` and `darwin/arm64`; a missing host asset fails closed. `checksums.json` is the
release manifest that supplies those fields before `base_url` is added.

[tools/formalgate/profile.json](../tools/formalgate/profile.json) selects the reference gate
policy: `schema_version: 1`, `profiles`, `warn_contradictory: true`, `resource_limit`, target
backend, module suffixes, and the witness/contracted-impl requirements. The wrapper and both
strict decoders reject duplicate JSON keys, unknown fields, trailing data, missing required
fields, invalid enums or hosts, blank or duplicate suffixes, and a profile/lock Dafny version
mismatch. The reference gate runs the four profiles (`core-soundness`,
`lock-canonicalization`, `subset-pure`, `codegen-go`) and the prebuilt plugin under Dafny
4.11.0; the wrapper forwards the profile and verified plugin to that gate.

The reference gate `provright` reads `case.json` manifests, canonical token lock fixtures and
`approved.json` lists in the portable corpus. The model copy `<component>.dfy` holds the model
module `<C>Model`; the abstract module `<C>Contracts` includes only the model and imports only
`<C>Model`; optional `<C>Impl` refines the abstract module. The gate runs `dafny resolve` with
`FormalGateFacts.dll`, then checks the allowed subset, folder, include, import, token, abstract
body, witness, canonical lock, verifier report, audit findings, approvals and refining
translation rules. The plugin attaches canonical resolved parameter types and binder
characteristics after resolution, and the canonical lock is the SHA-256 of each file's
length-prefixed token stream. `provright-corpus` runs selected manifest cases with exact
argv templates, profile subset filtering, `--skip-live`, parallel isolation and the
documented JSON summary; it never invokes a shell.

The reference gate records Dafny-version-specific snapshots outside the portable corpus and
runs live conformance against pinned Dafny 4.11.0. The wrapper keeps `checksums.json`,
`source_date_epoch: 1704067200`, and the release receipt fields consistent when the lock is
updated. The verified release receipt records `version`, `tag`, `tag_commit`, `release_url`,
`dafny_version`, `source_date_epoch`, `checksums_asset`, `checksums_sha256`,
`sha256sums_asset`, `sha256sums_sha256`, `assets`, `plugin` and `corpus` copied from the
verified release.


## Gate tiers

| Tier | When | Command | Adds to the tier above |
| --- | --- | --- | --- |
| Focused | RED, GREEN and fixes | `go test -run '<Test>' ./<package>` | — |
| Witness | automatic in `make check-step`, `make check` and `make ci` when witness files exist; explicit anytime | `make witness` | `layercheck -tags planwitness`, tagged `go build`, host and four-target foreign compile-only test binaries in a temp directory, host `vet`, and host `lint` |
| Step (internal) | once per `internal/`-only (or `internal/` + docs) plan step or repair round, before its commit | `make check-step` | index, parallel static gates (format, agent docs, layers, inventory classify, conformance, parsers, vet, magicvalues, plus `inventory-close` when `leaf`/`schemas`/`l0`/`l1`/`configstore` change), scoped `golangci-lint` and tests on every changed `internal/` package plus its transitive `internal/` importers, doc-reading tests for any changed docs, and `go build ./...`; falls back to `make check` for `cmd/`, `tools/`, `editionstub/`, `internal/verified/`, or module changes |
| Step (full) | `cmd/` steps, cutover steps, or whenever a step changes files outside `internal/` | `make check` | full host test suite including `cmd/exaix` built-binary tests, `linux/amd64` release build, and the edition stub |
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

The pre-commit hook calls `go run ./tools/gaterun precommit` through `make check-cached` when neither
stamp matches. `make check` writes the full check stamp; `make check-step` writes the step stamp,
which `make check-cached` accepts when `gaterun step-eligible` confirms every staged path is
under `internal/` (outside `internal/verified/` and verified adapters) plus optional docs. When
neither stamp matches, `precommit` reads the staged paths with `git diff --cached --name-only --no-renames`:
when every staged path is a document, it runs `check-index`, `agentsdoc`, `docs-check`, and the tests
that read a staged document; when every staged path is under `internal/` (outside verified paths) plus
optional documents, it runs the same fast step path as `make check-step` without triggering unrelated
`cmd/exaix` or `tools/layercheck` test suites; otherwise it runs `make check`.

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

### linter pin

1. Choose the release and confirm a clean runner can build the module with its Go version.
2. Download every supported host archive from the official release URL.
3. Compute the archive and extracted-binary SHA-256 for each host.
4. Update [tools/lint/lock.json](../tools/lint/lock.json) and run `make lint-version` on each supported host.
5. Run `make check`.

### provright pin

1. Confirm the `provright` release CI is green and download all published assets from the
   release URL.
2. Verify `(cd <download-dir> && sha256sum -c SHA256SUMS)` and
   `go run ./cmd/releasebundle -verify <download-dir>` in a `provright` checkout.
3. Copy the release `checksums.json` fields into [tools/formalgate/lock.json](../tools/formalgate/lock.json)
   and add the release `base_url`; keep `source_date_epoch` at `1704067200` for `v0.3.0`.
4. Record the verified release receipt with the tag commit, release URL,
   checksums/SHA256SUMS digests and copied asset, plugin and corpus fields.
5. Run `make formalgate-version`, `make formalgate DAFNY=<path>`,
   `make verify DAFNY=<path>`, and `make check` on every supported host.

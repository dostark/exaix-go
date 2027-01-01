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
drop `RACE=1` where a gate requires it. `make test` stops with a failure when the tests of one
package run for more than 20 minutes (`-timeout 20m`).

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
minutes on a warm cache, most of it in the built-binary tests of `cmd/exaix`.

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

`make fmt` runs `go run ./tools/lint fmt --diff` (pinned `golangci-lint fmt`, covering `gofmt`
and `goimports` formatting) over every Go file. Nonempty output or a tool error fails the gate.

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
| Magic literals | `mnd`, `goconst` | See [Magic values](#magic-values) |
| Duplicate code | `dupl` | default token threshold |
| Line width | `lll`, `gofumpt` | 120 columns, tab width 4 |
| Package documentation | `godoclint`, `revive` `package-comments` | package comment required |
| Exported documentation | `godoclint`, `revive` `exported` | exported symbols documented, starting with their name |
| Comment prose | `godot`, `godox`, `dupword`, `misspell`, `revive` `comment-spacings` | sentences end in a period, start with a capital, no `TODO`/`FIXME`/`BUG` markers |
| Interface & receiver hygiene | `interfacebloat`, `recvcheck` | max 10 methods per interface; no mixed pointer/value receivers on one type |
| Suppressions | `nolintlint`, `gocritic` `whyNoLint` | a directive names its linter, gives a reason and is never stale |
| Type assertions | `forcetypeassert`, `errcheck` `check-type-assertions` | an assertion is always checked |
| Import boundaries | `depguard`, `tools/layercheck` | see below |
| Import cycles | the Go compiler | not configurable |
| Dead code | `unused`, `unparam`, `unconvert` | unexported and unused parameters only |
| Test quality | `thelper`, `tparallel`, `usetesting` | helpers call `t.Helper()` |
| Logging | `forbidigo`, `sloglint` | no `fmt.Print*`, `print` or `log.Print*` outside `tools/` and `cmd/` |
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
fixtures repeat intentionally and tests use named numeric inputs. Files under `tools/`
and `cmd/` are command-line programs and may print, so they are exempt from `forbidigo`.
In `internal/platform/localapi` non-test files only, `forbidigo` bans outbound HTTP
clients (`http.Client`, `http.DefaultClient`, `http.Get`, `http.Post` and
`http.DefaultTransport`), so the inbound-only TLS surface cannot grow an outbound call;
localapi test files stay usable.
Generated, example and third-party directories are excluded when they appear.

The formatters are `gofmt`, `gofumpt` with its extra rules, and `goimports`. `goimports`
puts this module's imports in their own group.

To suppress a golangci-lint finding, write `//nolint:<linter> // <reason>`.
`nolintlint` rejects a directive with no reason, no linter name, or no matching finding.
A `gosec` finding uses `// #nosec <rule> -- <reason>` instead.

### Magic values

`make lint` runs `mnd` for unnamed numbers and `goconst` for repeated package literals.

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

The root module runs the linter and formatters through `make lint`.

## Vulnerability scanning

The `govulncheck` tool is pinned by the `tool` directive in `go.mod` and by `go.sum`.
The accepted pin is `v1.10.0`. `make vuln` runs the scanner against the module and prints the scanner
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
failure. It skips merge commits and the three commits that `isExemptCommit` names by full hash.
`make hooks` installs both the pre-commit and commit-msg hooks through the Git
hook path.

## Parser cases

Retired on 2026-12-23 alongside `tools/parsers` and `port/decisions/`. YAML and TOML parser behavior is tested directly in `internal/schemas/*_test.go`. The library choice, versions, licences and rejected alternatives are in [dependencies.md](dependencies.md).

## Inventory

Retired on 2026-12-23 alongside `tools/inventory` and `port/inventory/`. Standard Go `*_test.go` suites own schema and behavior verification directly.

## Package comments

Package and exported comments are enforced by `godoclint` and `revive` inside `make lint` (`.golangci.yml`). `tools/pkgdoc` and `tools/magicvalues` were retired on 2026-12-23 because `.golangci.yml` already enforces comment, `mnd`, and `goconst` rules.

See the [daemon guide](daemon.md) for foreground daemon startup, authenticated `status`/`stop`, refusal reasons and recovery.

The [pure-service layer rules](layout.md#layer-checker) apply to production and test files.
`tools/layercheck` checks cross-OS build-tag rules, the `cgo` ban, and test-file host/wall-clock rules.
Use an injected time or `context.WithTimeout` in tests. The linter forbids `time.Sleep` across
`cmd/` and `internal/` unless a `//nolint:forbidigo` directive states a reason.

## Agent procedures

The agent procedures are in `.agents/skills`. `tools/agentsdoc` validates their frontmatter,
their required set and local inline links. A link to a Markdown section must match an ATX
heading (`#` through `######`), an explicit heading ID, or an HTML anchor. Heading IDs use
lowercase letters, keep numbers, underscores and hyphens, and replace spaces with hyphens.
Repeated headings use suffixes such as `-1`. Fenced examples do not define headings.
Run `go run ./tools/agentsdoc -parent ..` in an initialized parent checkout to check its
private document links too.

## Compatibility replay

Retired on 2026-12-23 alongside `tools/conformance` and `port/decisions/`. Journal-chain compatibility fixtures under `testdata/conformance/journal-chain/` are verified directly by Go tests in `internal/core/l1/`.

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

The command resolves the key in `l1.NewAdminConfigRegistryWithGoOnly`, which holds the kept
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
Both commands validate the value against `l1.NewAdminConfigRegistryWithGoOnly` inside one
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

`exactl plan show`, `approve`, `reject` and `revise` send one request to the running daemon. They
open no journal.

```text
exactl plan show <run-id> [--config <path>] [-o <format>]
exactl plan approve <run-id> --plan-digest <digest> [--request-id <id>] [--config <path>] [-o <format>]
exactl plan reject <run-id> --plan-digest <digest> [--request-id <id>] [--config <path>] [-o <format>]
exactl plan revise <run-id> --plan-digest <digest> --feedback <text> [--request-id <id>] [--config <path>] [-o <format>]
```

```bash
exactl plan show 11111111-1111-4111-8111-111111111111 --output=json
exactl plan approve 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> -o json
exactl plan reject 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest>
exactl plan revise 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> --feedback "split step two"
```

The run ID comes first. Each option takes a separate value or an equals sign and may appear once.
`-o` and `--output` select `text`, the default, or `json`. An invalid run ID, digest, request ID,
feedback or option prints the usage line. `--feedback` is required for `revise` and is non-empty
printable UTF-8 of at most 2048 bytes. Without `--request-id`, `exactl` generates a UUIDv4 and
prints nothing about it; a lost reply uses `plan show`. All four commands resolve the active plan
revision `plan/plan-v<n>`, with at most three revisions per run. A code-change approval leaves the
run in `awaiting_plan_approval` until the approved-run handoff moves it to `executing` when the
execution image and worker runtime are configured. A non-code approval moves the run to
`completed` with zero Git commits. `reject` moves an awaiting run to `cancelled`. `revise` moves an
awaiting run to `planning` and starts the next stored plan revision; a revision at the limit
refuses with `revision_limit_reached`. A stale digest refuses with `plan_digest_stale` and writes
one `plan.digest_stale` audit row. A repeated `--request-id` with the same action, run, digest and
feedback returns the stored result and writes nothing; other reuse gives `STATE_CONFLICT`.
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

## Run re-verify command

`exactl run reverify` sends one `run.reverify` request to the running daemon and opens no journal.

```text
exactl run reverify <run-id> [--request-id <id>] [--config <path>] [-o <format>]
```

The run ID comes first. Each option takes a separate value or an equals sign and may appear once.
`-o` and `--output` select `text`, the default, or `json`. Without `--request-id`, `exactl`
generates a UUIDv4 and prints nothing about it. The daemon owner must call the command for a run in
`awaiting_integration_approval` whose factory branch tree changed. The daemon appends
`run.tree_reverified` and moves the run to `verifying`; the scheduler reruns Pass-1 validation
without a merge. The result fields are `run_id`, `request_id`, `state`, `base_sha`,
`previous_tree_hash`, `new_tree_hash`, `reverified_by` and `reverified_at`. A refused unchanged
tree prints `tree_unchanged` and exits 4. A repeated request ID for the same run returns the stored
result with the current state. [Request planning](request-planning.md#manual-re-verify) lists the
refusals.

| Exit | Result |
| --- | --- |
| 0 | Prints the re-verify result |
| 1 | The configuration, the workspace root, the runtime directory, the daemon socket or dial, the request ID generation or the output write failed |
| 2 | Usage error or `bad_request` |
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
directory identity, can leave a stale or duplicated view; the view is never authority. Startup
recovery re-renders the Plans view for each `awaiting_plan_approval` run deterministically from the
active revision slot and its committed timestamp; a failure logs bounded `plan.view.write_failed`
and does not change run state. The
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

## Client commands

`exactl client create|list|revoke --db <path>` manages the registered clients whose
bearer tokens authenticate the local API. Each option may appear once and takes a
separate value or an `=` value. The commands open the journal writable and ensure its
schema: a journal that predates the registered-client table gains it additively in
place, and a newer or tampered client-table definition is refused. A client ID must
not begin with `-`: such an ID is invalid, `create` refuses it with the usage line
and exit 2 and stores no client, so every created client ID can be passed to
`revoke` as its positional argument. The same leading-dash rule applies to the
principal and tenant values: a principal or tenant that begins with `-` is
refused at create, and a stored row with such a value fails closed.

```text
exactl client create --db <path> --client-id <id> --principal <subject> --tenant <id> --role <requester|reviewer|admin|client_guest_approver>
exactl client list --db <path>
exactl client revoke --db <path> <client-id>
```

```bash
exactl client create --db .exa/journal.db --client-id webhook-1 --principal principal-1 --tenant tenant-1 --role requester
exactl client list --db .exa/journal.db
exactl client revoke --db .exa/journal.db webhook-1
```

`create` prints five lines on standard output: `client_id:`, `canonical_principal:`,
`tenant_id:`, `role:` and `token:`. The token is a fresh 32-byte random value printed
in plaintext once, at creation only. Only its SHA-256 hash is stored. A duplicate
client ID exits 1 with `client error: client_exists` and prints no token.

`list` prints one line per client in client-ID order, without token material:
`client_id=<id> canonical_principal=<subject> tenant_id=<id> role=<role> revoked_at=<value>`.
The `revoked_at` value is `-` for a live client or an RFC 3339 nano timestamp for a
revoked one. An empty registry prints nothing.

`revoke` sets the revocation timestamp only. The token no longer authenticates, and
earlier journal rows stay unchanged, so `exactl log verify --db <path>` still
verifies the chain after a revoke. The first revoke prints `revoked: <client-id>`;
a repeat prints `already_revoked: <client-id>`. Both exit 0. An unknown client ID
exits 1 with `client error: client_not_found`.

The roles are `requester`, `reviewer`, `admin` and `client_guest_approver`. The
local API admits only `requester` and `admin` on its protected route; a registered
client with another role authenticates but is refused there.

| Exit | Result |
| --- | --- |
| 0 | Prints the create, list or revoke result. |
| 1 | `client error: client_exists`, `client error: client_not_found`, or one `client error: <kind>` line for a refused store. |
| 2 | The command line is malformed: a usage line on standard error, an unknown or duplicate option, or an invalid client ID, principal, tenant or role. |

## Phone bridge and local API

Two opt-in surfaces feed external messages into the `internal/ingress` gateway. The
gateway admits every envelope as untrusted content and resolves the principal and
tenant only from verified facts: the `[phone_bridge]` operator binding for the Solo
phone bridge, and the authenticated registered-client row for the local API. A
`sender_claim` is provenance only and never supplies identity. An unknown mapping
fails closed, and a repeated external event is dropped by the durable ingress key
for its tenant, adapter and external event ID. The layer rules for the ingress
package are in [layout](layout.md#package-layout-and-layers).

### Phone bridge configuration

The phone bridge is off while `[phone_bridge]` is absent or `enabled = false`. It
binds no port: the daemon polls Telegram by outbound calls only. The enabled flag
and the operator binding are frozen at daemon startup; a config change takes effect
only on a daemon restart.

```toml
[system]
allow_net = ["api.telegram.org"]

[phone_bridge]
enabled = true
operator_chat_id = "<operator-chat-id>"
principal_id = "operator-1"
tenant_id = "solo-local"

[[security.egress.destinations]]
id = "telegram-phone-bridge"
origin = "https://api.telegram.org"
purposes = ["phone_bridge"]
max_classification = "internal"
```

Unknown keys in `[phone_bridge]` are refused. When the bridge is enabled, every
startup requirement must hold or the daemon refuses to start with
`daemon error: phone_bridge_misconfigured:<reason>` and exit 1:

- the operator binding is complete: `operator_chat_id`, `principal_id` and
  `tenant_id` are set;
- the bot token resolves at startup from the `EXAIX_TELEGRAM_BOT_TOKEN`
  environment value or the Secret Service credential with that name;
- the `telegram-phone-bridge` destination above is registered, and `allow_net`
  includes `api.telegram.org`.

A production build pins the origin to `https://api.telegram.org` and refuses a
loopback `http://127.0.0.1:<port>` origin. Only a fixture binary build admits a
loopback origin, so a local fixture can serve the Telegram API:

```bash
CGO_ENABLED=0 go build -tags exaix_phonebridgefixture -o exaix ./cmd/exaix
```

Only text updates from the bound operator chat are admitted, as `communication`
runs whose external event ID is the Telegram update ID. Bot, self, foreign-chat and
textless updates are dropped. The poll offset advances after an update is handled
or permanently refused; an infrastructure failure keeps the offset and stops the
batch, so a restart replay is dropped by the durable ingress key instead of
admitting a second run. When a run parks, the bot sends exactly
`Run <run-id> parked — review locally` to the operator chat. The ping carries no
park reason, question, code or diff text, and a failed ping is logged only; it
never fails the park.

Manual live check, with a real bot and chat. Start the daemon with the config
above and the token in place, then check each result before you rely on the bridge:

1. Send a text message to the bot from the operator chat. One `communication` run
   is admitted and the daemon logs `ingress.admitted`.
2. Send a message from another chat, and restart the daemon. Neither creates a
   run: the foreign message is dropped, and a redelivered update is dropped as a
   duplicate.
3. Park a run. The bot receives exactly `Run <run-id> parked — review locally`
   and nothing else about the run.
4. Search the daemon output and logs for the bot token. It appears nowhere.

### Local API configuration

The local API is off while `[localapi]` is absent or `enabled = false`, and an off
surface binds no port. Relative `cert_path` and `key_path` values resolve against
the workspace root. The `[localapi]` settings are read at daemon startup; a
change takes effect only on a daemon restart.

```toml
[localapi]
enabled = true
listen = "127.0.0.1:8443"
cert_path = "tls/cert.pem"
key_path = "tls/key.pem"
requests_per_minute = 60
```

| Key | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Binds the TLS listener only when `true`. |
| `listen` | `127.0.0.1:8443` | Host and port of the TLS listener. |
| `cert_path` | unset | Operator TLS certificate file; required when enabled. |
| `key_path` | unset | Operator TLS key file; required when enabled. |
| `requests_per_minute` | `60` | Per-client and per-source-IP request budget per minute; at least 1. |

Unknown keys and a zero `requests_per_minute` are refused. When the surface is
enabled, a missing or unreadable cert/key pair, a mismatched pair or an unparsable
listen address refuses daemon startup with
`daemon error: localapi_misconfigured:<reason>` and exit 1. There is no plaintext
fallback: the surface serves TLS 1.2 or newer only.

| Route | Authentication | Result |
| --- | --- | --- |
| `GET /healthz` | none | `200 {"status":"ok"}` |
| `GET /readyz` | none | `200 {"status":"ready"}`, or `503 {"status":"unavailable"}` when the surface has no authenticator or gateway |
| `POST /v1/ingress/events` | Bearer registered-client token | `200` with `accepted`, or `duplicate` for a repeated event ID |

The protected route requires an `Authorization: Bearer <token>` header,
`X-Exaix-Timestamp` with Unix seconds inside the ±5 minute window around the
daemon clock, and `X-Exaix-Event-Id` as the external event ID. A missing or
invalid `X-Exaix-Event-Id` gets `400 bad_request` and nothing is admitted. The
JSON body is at most 1 MiB and holds exactly `text` and an optional
`sender_claim`; unknown keys, trailing data and empty text are refused with `400
bad_request`, and a body over 1 MiB gets `413 payload_too_large`. A missing
`Authorization` header, an unknown, revoked or refused token gets one identical
`401 unauthorized` body. A
`reviewer` or `client_guest_approver` token gets `403 forbidden`. A missing,
malformed or out-of-window timestamp gets `403 forbidden` and one
`localapi.replay_rejected` log record. When admission is refused for a
deterministic reason, the route answers `403 forbidden`. When admission has an
infrastructure failure, the route answers `502
{"status":"ingress_unavailable"}`; the sender can retry the same event after
the failure clears. Both a per-source-IP bucket before authentication and a
per-client bucket after it enforce `requests_per_minute`; an exhausted bucket
gets `429 rate_limited` with a `Retry-After` header. The admitted and duplicate
responses are `200 {"status":"accepted","duplicate":false}` and `200
{"status":"duplicate","duplicate":true}`.

Manual live check, with a public certificate for the listen host. Put the
certificate and key at the configured paths, enable `[localapi]`, restart the
daemon, create a `requester` client with [Client commands](#client-commands), then
check each result:

```bash
curl --cacert tls/ca.pem https://127.0.0.1:8443/healthz
curl --cacert tls/ca.pem https://127.0.0.1:8443/readyz
```

```bash
EXAIX_TS=$(date +%s)
curl --cacert tls/ca.pem \
  -H "Authorization: Bearer <token>" \
  -H "X-Exaix-Timestamp: $EXAIX_TS" \
  -H "X-Exaix-Event-Id: <event-id>" \
  -H "Content-Type: application/json" \
  --data '{"text":"<message text>","sender_claim":"<claim>"}' \
  https://127.0.0.1:8443/v1/ingress/events
```

1. The probe calls return the two unauthenticated bodies above over TLS.
2. The event call returns `accepted`. Repeating it with the same event ID returns
   `duplicate`.
3. A timestamp older than five minutes returns `403`; a body over 1 MiB returns
   `413`; a `reviewer` token returns `403`.
4. Revoke the client with `exactl client revoke`. The same token then returns
   `401` on the next event call.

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

`TestLiveApproveExecutesAndCommits` runs the approve-to-commit flow with real containers. It starts the
built daemon, approves a plan, checks the exact commits and checks that an out-of-scope change makes no
commit:

```bash
EXA_LIVE_OCI_IMAGE=<ref@sha256:64 hex> go test -count=1 -v -run TestLiveApproveExecutesAndCommits ./cmd/exaix/
```

It skips with one of these exact reasons:

| Skip reason | Repair |
| --- | --- |
| `live_oci_unavailable: EXA_LIVE_OCI_IMAGE unset` | Set the variable to a digest-pinned image |
| `live_oci_unavailable: rootless_podman_unavailable` | Install rootless Podman and run the test as an ordinary user |
| `live_oci_unavailable: image_unavailable` | Pull the image before the test |

A skipped run proves nothing about real container isolation, and the test logs `this run does not prove
real rootless Podman isolation`. The other tests of step execution use a fake `podman`, so they prove
nothing about it either. A passed run prints one `live execution receipt:` line with the image, the
program digest, the commits and the attempt IDs. Keep this line as the evidence.

The host needs the [user runtime directory and the cgroup delegation](attempt-isolation.md#supported-profiles)
of a worker run. The test does not skip without cgroup delegation. The container does not start, and
the test fails.

`TestScenarioRunCommandOfflineAndTamperStop` runs four built-binary `run_command` subtests over
rootless Podman: an offline `go test ./...` that passes the Pass-1 validator and merges through the
local CAS, a dependency-bearing offline `go test ./...` that resolves a required module from the
retained run `/deps` cache in both the implementer and validator containers, an immutable base-test
edit that parks at the F12 tamper stop, and a missing import that journals
`dependency_unavailable` and parks at `needs_dependency`:

```bash
EXA_LIVE_GO_IMAGE=<ref@sha256:64 hex> go test -count=1 -v -run TestScenarioRunCommandOfflineAndTamperStop ./cmd/exaix/
```

The value of `EXA_LIVE_GO_IMAGE` must be digest-pinned; an unpinned value fails the test. It skips
with one of `live_go_unavailable: EXA_LIVE_GO_IMAGE unset`,
`live_go_unavailable: rootless_podman_unavailable` or `live_go_unavailable: image_unavailable`.
The subtests need the user runtime directory and cgroup delegation of a worker run and run in
parallel. A passed run prints one `live run_command receipt:`, one `live run_command dependency
receipt:`, one `live tamper receipt:` and one `live dependency receipt:` line with the image, run ID
and resulting ref or reason. A skipped run proves nothing about real rootless Podman isolation.

The two Secret Service tests need `gnome-keyring-daemon`, `secret-tool` and `gdbus`. Each one starts a disposable keyring under a private session bus:

```bash
EXA_LIVE_SECRET_SERVICE=1 dbus-run-session -- go test -count=1 -run TestLiveSecretServiceReadsSecretToolItem ./internal/platform/credential/
EXA_LIVE_SECRET_SERVICE=1 dbus-run-session -- go test -count=1 -run TestLiveDaemonUsesSecretServiceWithoutEnvKey ./cmd/exaix/
```

## Strict core-l1 replay

Retired on 2026-12-23 alongside `tools/conformance` and the legacy parent conformance publishers. Layer 1 behavior and journal-chain fixtures are verified directly by Go tests under `internal/core/l1/`.

## Run content recovery and host profiles

`make check` runs the run-content publication and recovery tests on the local temporary
filesystem. The final gate records the live host and filesystem profile. A profile is
eligible for trusted publication only after real publication, interruption and recovery
pass on it. An unqualified profile refuses publication before I/O.

## Layer 1 inventory evidence

Retired on 2026-12-23 alongside `tools/inventory` and `port/inventory/`. Layer 1 behavior is proven directly by Go tests under `internal/core/l1/`.

## Periodic bloat audit (`make audit-bloat`)

`make audit-bloat` is a manual-only, read-only overengineering and design-drag health check (never wired into `make check` or git hooks). It reports Go production vs. test LOC, exported interface counts (`l1`, `daemon`, total), slop signals (legacy JS/TS port-emulation markers, `*phase*_test.go` filenames, and decorative `// ====` banners in production Go), the top 10 largest production `.go` files (excluding generated files), the largest `Config`/`Startup` structs by field count, and unreachable-function counts via `deadcode` when installed. Run it at phase closing or every 3–5 merged phases alongside `#attack-overengineering`.

## Formal-layer gate

Retired on 2026-12-23 (the Dafny `internal/verified/` tree, `tools/formalgate`, and the verify workflow were removed). The seven Layer 0 rule sets (`reachability`, `decision`, `lifecycle`, `policy`, `dispatch`, `tooloffer`, `confinement`) are implemented directly in pure Go under `internal/core/l0/` with table and fuzz tests (`internal/core/l0/invariants_fuzz_test.go`).

## Gate tiers

| Tier | When | Command | Adds to the tier above |
| --- | --- | --- | --- |
| Focused | RED, GREEN and fixes | `go test -run '<Test>' ./<package>` | — |
| Step (internal) | once per `internal/`-only step before commit | `make check-step` | index, format, agent docs, layers, vet, tidy, lint, `go test ./internal/...`, and `go build ./...` |
| Step (full) | `cmd/` steps or before committing outside `internal/` | `make check` | full host test suite including `cmd/exaix` built-binary tests and `linux/amd64` release build |
| Close | once, to close a phase or before a merge | `GOFLAGS=-count=1 make check RACE=1` | the race detector and `make test-memory`; `-count=1` makes every test run fresh instead of reusing a cached pass |
| CI | every pull request | `make ci` | the vulnerability scan and every release target (`make build-all`) |

Do not run `go test ./...` or `make test` before `make check`: the step tier already runs the
suite once. A step that adds a module runs `make vuln`; a step that adds a platform file, a
build tag or a cgo file runs `make build-all`. Both stay out of the step tier because they
are slow.

## Gate runner

`Makefile` runs the gate lists directly. `make check` runs each target in `CHECK_TARGETS` in
order and records the tree key in `.git/exaix-check-pass`. The pre-commit hook calls
`make check-cached`, which skips `make check` when the staged tree, Go version, and untracked
files match the recorded pass stamp.

CI runs the `make ci` list on every push and pull request as two parallel jobs. `make ci-gates`
runs the vulnerability scan, the static gates and every release build. `make ci-test` runs the
tests with the race detector, and then `make test-memory`.

## Built-binary tests

The `cmd/exaix` tests run the compiled command, and they take most of the `test` gate.

- `make test` runs them in two processes at the same time. `CLI_SPLIT` in the `Makefile` is the
  pattern: one process gets it as `-run` and the other as `-skip`, so each test runs exactly once.
  A test that sets the process environment is serial in its own process only.
- `TestMain` builds `exaix` once with `CGO_ENABLED=0` into one temporary directory of the process and
  removes it after the run. `buildBinary` gives each test its own directory with `exaix` and `exactl`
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
- `TestBuiltBinaryDaemonFallbackCutover` runs the daemon against local TLS provider servers with no
  test seam in the program. It runs itself again in private user, network and mount namespaces,
  where the provider names resolve to public addresses on the loopback device. It needs the `ip`
  command of `iproute2`. On a host that refuses unprivileged user namespaces it reports a skip,
  and a skip is not a pass. `go test` prints the skip only with `-v`. With
  `EXAIX_REQUIRE_CUTOVER=1` a skip of the test or of one of its cases is a failure. The
  [workflow](../.github/workflows/go.yml) sets the variable for `make ci-test`. Before that, it sets
  `kernel.apparmor_restrict_unprivileged_userns=0` and `kernel.unprivileged_userns_clone=1` on the
  runner when the keys exist, and it stops when the runner still refuses the namespaces or has no
  `ip` command. The variable cannot detect a test that did not run,
  for example after a rename or with a `-run` filter. To require the test on your host, run:
  `EXAIX_REQUIRE_CUTOVER=1 go test ./cmd/exaix -run '^TestBuiltBinaryDaemonFallbackCutover$' -count=1 -v`.
- A parallel test keeps its subtests in order and states it with
  `//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.`
- All tests and their child processes have the `TestMain` directory as `TMPDIR`. The package fails when an
  attempt directory or a directory of `shortTempDir` is still there after the tests. A test
  process that is killed or reaches its time limit does not remove its `ext-*` directory.
- The helpers that start `exaix daemon` give each daemon a private `TMPDIR` from `shortTempDir`, unless the test
  sets one. Use `shortTempDir` and not `t.TempDir` for a daemon, because a socket path has at most 107 bytes.
- `TestExecutionToolsStayInsideWorkerMemory` compares the peak memory of the worker tools with the 256 MiB limit
  of the container. The race detector multiplies the memory of a process, so the test skips there.
  With `RACE=1`, `make test` therefore ends with `make test-memory`, which runs this one test without the
  detector. The target fails when the test fails, skips or does not exist. Without `RACE=1`, the suite already runs
  the test, so `make check` does not run it again.

## Targets

```bash
make check        # index, format, agent docs, layers, vet, tidy, lint, tests, and linux/amd64 build
make check-step   # fast internal-only static gates, affected tests, and compile check
make check RACE=1 # the same list with the race detector, before a merge
make ci           # the CI list: the vulnerability scan, then check with RACE=1 and every release target
make ci-gates     # the first CI job: the vulnerability scan, the static gates and every release target
make ci-test      # the second CI job: the tests with the race detector, then the worker memory test
make test-memory  # the worker memory test without the race detector; it fails when the test does not pass
make build-all    # build every release target: linux/amd64, linux/arm64, darwin/arm64 and windows/amd64
make lint         # pinned golangci-lint plus formatter checks
make lint-version # verified linter version
make hooks        # install the pre-commit and commit-msg hooks through the Git hook path
make scenarios    # run the standalone scenario pack end to end
make audit-bloat  # manual-only overengineering and design-drag health check
```

`make scenarios` runs `TestE2EScenarios` in `cmd/exaix` against the built `exaix` and `exactl` binaries.
`make test`, and therefore `make check`, runs the same suite.

**Test-only build tag.** The `exaix_fakeoci` tag selects the `*_fakeoci.go` files in `cmd/exaix`. A
program built with it trusts a fake `podman` in its own directory. No build target refuses the tag:
`make build` and `make build-all` accept it in `GOFLAGS`. Never release a program built with this
tag. Before a release build, make sure that `go env GOFLAGS` does not name it.

`TestLiveCutoverBuiltBinariesWithoutDeno` runs the smoke request-to-plan flow with an untagged
`CGO_ENABLED=0` `exaix` binary and no `deno` on `PATH`, ending with `exactl log verify`. The test
skips unless `EXA_LIVE_OCI_IMAGE` names a digest-pinned image and rootless Podman is available:

```bash
EXA_LIVE_OCI_IMAGE=alpine@sha256:<64 hex> go test -count=1 -run TestLiveCutoverBuiltBinariesWithoutDeno ./cmd/exaix/
```

`make check` refuses to run with unstaged tracked changes, because a staged snapshot
must not hide a worktree fix. The workflow invokes `make ci-gates` and `make ci-test`. The local list leaves out the
vulnerability scan, the race detector and the other release targets, because they are slow;
CI runs them on every pull request. The pre-commit hook runs
`make check-cached`, which skips the list when `make check` already passed on the same
index tree, Go version and untracked files. The workflow uses Go 1.27.5, `GOTOOLCHAIN=local`, `contents: read` and full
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

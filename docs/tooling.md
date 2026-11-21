# Go tooling

`exaix-go` uses one gate list for the local hook and CI. No Deno command runs here.

The repository contains no Deno or TypeScript source. The parent owns the exaport prototype
and the conformance-case generator. The Go tools consume frozen JSON and Go modules only.

## Toolchain setup

Every gate needs Go 1.27.4, the version in [go.mod](../go.mod) and in the
[workflow](../.github/workflows/go.yml). The [README](../README.md#environment-setup) lists the
quick steps. This section gives the reasons and the failure modes.

**Host tools.** The gates call `git`, `make`, `find`, `curl`, `tar` and `sha256sum`. The
race suite in `make test` runs with `CGO_ENABLED=1`, so it also needs a C compiler
(`gcc` or `clang`). Without one, report the missing compiler. Do not drop `-race`.

**Install.** Download the archive for the host from <https://go.dev/dl/>. Compare its
SHA-256 with the digest on that page before you extract it. The user-level layout keeps one
directory per version, for example `~/sdk/go1.27.4`, and needs no `sudo`. A system install
under `/usr/local/go` works too. Do not extract over an older version: remove the old
directory first, because Go files from two releases do not mix.

For Linux x86_64 the verified archive is `go1.27.4.linux-amd64.tar.gz` with SHA-256
`7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840`. The pinned linter
lock covers `linux/amd64`, `linux/arm64`, `darwin/amd64` and `darwin/arm64`. Windows
hosts use WSL2 with the Linux archive.

**PATH.** The `Makefile` finds `gofmt` through `go env GOROOT`, so `go` must be on `PATH`
for every caller. A git hook and an editor task start a non-interactive shell. Bash skips
the rest of `~/.bashrc` in that case, so put the `export PATH=...` line above the
"not running interactively" guard.

**Toolchain selection.** Local runs use the default `GOTOOLCHAIN=auto`. With Go 1.27.4
installed, `go.mod` needs no other toolchain, so nothing downloads. CI sets
`GOTOOLCHAIN=local`. To get the same behavior, run `export GOTOOLCHAIN=local`. Then a
mismatch fails at once instead of fetching another Go version.

**Network.** The first `make check` downloads the modules, the pinned `golangci-lint`
archive (see below) and the `govulncheck` database from `VULN_DB`. A later run reuses the
module cache and the lint cache. The vulnerability database still needs the network.

**Verify.** In a new shell run `go version`, then `make check`. A clean run takes under a
minute on a warm cache and ends with `edition stub ok`.

| Symptom | Cause | Action |
| --- | --- | --- |
| `make: go: No such file or directory` | `go` is not on `PATH` | Add the `export` line to `~/.bashrc` and open a new shell |
| `gofmt: not found` from `make fmt` | `go env GOROOT` printed nothing, so the same cause | Same as above |
| A hook or editor task fails with `go: not found` | The `export` line is below the interactive guard | Move it above the guard |
| `go: downloading go1.27.4` | A different Go is first on `PATH` and `GOTOOLCHAIN=auto` | Fix `PATH`, or set `GOTOOLCHAIN=local` to see the mismatch |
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

`.golangci.yml` enables `staticcheck`, `errcheck`, `govet`, `ineffassign`, `unused`,
`revive` exported comments, `gocritic`, `gocyclo`, `gocognit`, `dupl`, `mnd`, `gosec`
and `depguard`. Cyclomatic and cognitive complexity both stop at 15. The formatter
section enables `gofmt` and `goimports`.

`depguard` enforces the leaf, schema and Layer 0 import rules described in
[layout.md](layout.md). Test files exclude `dupl`, `mnd` and `gosec` because fixture
setup repeats intentionally and tests use named numeric inputs. Generated, example and
third-party directories are excluded when they appear.

Both the root module and the nested `editionstub` module run the same linter and
formatters.

## Vulnerability scanning

The `govulncheck` tool is pinned by the `tool` directive in `go.mod` and by `go.sum`.
The accepted pin is `v1.10.0`; the initial `v1.1.4` pin panicked during an SSA build
with Go 1.27.4. `make vuln` runs the scanner against both modules and prints the scanner
version, Go version, database URL and database update time. `VULN_DB` can point the
scanner at another database. A scanner error or an unreachable database fails the gate.

## Commit messages

`tools/commitmsg` validates the structured message format. The commit-msg hook and the
workflow call the same tool. It checks the subject, `what:`, `rationale:`, `tests:`,
`who:` and `impact:`, the component name inside `what:`, the optional `plan:` shape, and
the two-bullet rule when a commit changes more than three files. Range mode validates
every commit in the supplied Git range, so a valid final message cannot hide an earlier
failure. `make hooks` installs both the pre-commit and commit-msg hooks through the Git
hook path.

## Parser decisions

`make parsers` replays the recorded YAML and TOML cases. The library choice, versions,
licences, rejected alternatives and the D28-pending corrections are in
[dependencies.md](dependencies.md).

## Factory inventory

`make inventory` classifies the committed example. `make inventory-close` requires the
verified replay, spec results and phase catalog. The format and the two modes are
documented in [port/inventory/README.md](../port/inventory/README.md).

## Skill chain

The Go skill chain mirrors the parent and is canonical in `.agents/skills`:
`plan`, `review-phase-plan`, `next-steps`, `go-development`, `go-tdd-workflow`,
`go-test-development`, `go-review-code`, `review-phase-code`, `remediate-plan-gaps`,
`remediate-code-gaps`, `fix-bug`, `refactor`, `explore`, `audit-security`,
`conformance-corpus`, `commit`, `self-improvement` and `doc`. `tools/agentsdoc` validates
their frontmatter and links.

## Conformance replay

`make conformance` replays the selected `testdata/conformance/<suite>/suite.json`.
The reader verifies the generation digest, every case digest, the reference parent and
lockfile, the case set and the path rules before scoring. It ignores unpublished
generations. The following command runs only from the parent checkout:

```bash
# Parent checkout only
deno task go-port:conformance
```

## Targets

```bash
make check        # index, format, docs, layers, conformance, vet, tidy, lint, scan, tests, targets and stub
make ci           # the same list used by CI
make lint         # pinned golangci-lint plus formatter checks
make lint-version # verified linter version
make conformance  # replay the selected frozen suite
make inventory    # classify the committed Factory inventory
make inventory-close # require verified inventory evidence
make parsers      # replay the YAML and TOML decision cases
make hooks        # install the pre-commit and commit-msg hooks through the Git hook path
```

`make check` refuses to run with unstaged tracked changes, because a staged snapshot
must not hide a worktree fix. The pre-commit hook and the workflow both invoke this
list. The workflow uses Go 1.27.4, `GOTOOLCHAIN=local`, `contents: read` and full
history. It does not use a separate lint Action.

## Updating the pin

1. Choose the release and confirm a clean runner can build the module with its Go version.
2. Download every supported host archive from the official release URL.
3. Compute the archive and extracted-binary SHA-256 for each host.
4. Update [tools/lint/lock.json](../tools/lint/lock.json) and run `make lint-version` on each supported host.
5. Run `make check` and the lint seed tests in the parent.

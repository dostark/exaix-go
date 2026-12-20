# Dependencies

## Pinned modules

| Layer | Version | Source |
| --- | --- | --- |
| Go YAML | `github.com/goccy/go-yaml v1.19.2` | Go module proxy, MIT |
| Go TOML | `github.com/pelletier/go-toml/v2 v2.4.3` | Go module proxy, MIT |
| Go JSON | `encoding/json/v2` and `encoding/json/jsontext` | pinned Go 1.27.5 distribution |
| Go Unicode | `golang.org/x/text v0.42.0` (`unicode/norm` only) | Go module proxy, BSD-3-Clause |
| Go logging | `log/slog` | pinned Go 1.27.5 distribution |
| Go SQLite | `modernc.org/sqlite v1.63.0` | Go module proxy, BSD-3-Clause |
| Go D-Bus | `github.com/godbus/dbus/v5 v5.2.4` | Go module proxy, BSD-2-Clause |
| Go tokenizer | `github.com/tiktoken-go/tokenizer v0.10.0` | Go module proxy, MIT |
| Go Landlock | `github.com/landlock-lsm/go-landlock v0.11.2` | Go module proxy, MIT |
| Go Dafny runtime | `github.com/dafny-lang/DafnyRuntimeGo/v4 v4.11.0` | Go module proxy, MIT |

`golang.org/x/vuln`, `golang.org/x/tools`, `golang.org/x/mod`, `golang.org/x/sync`,
`golang.org/x/sys` and `golang.org/x/telemetry` are pinned tool or indirect modules under
their BSD-3-Clause licences. `github.com/google/go-cmp` is an indirect BSD-3-Clause test
dependency. `github.com/dlclark/regexp2/v2 v2.5.1` is an indirect MIT dependency of the tokenizer.
`kernel.org/pub/linux/libs/security/libcap/psx v1.2.78` is an indirect BSD-3-Clause dependency
of go-landlock.

Only these modules may be imported directly: the standard library, this module, the two
parser libraries above, `modernc.org/sqlite`, `github.com/godbus/dbus/v5`,
`github.com/tiktoken-go/tokenizer`, `github.com/landlock-lsm/go-landlock` and
`github.com/dafny-lang/DafnyRuntimeGo/v4`. The SQLite
driver is allowed in the journal, configuration and memory stores, `internal/platform/sqlitefile`,
the tests of `cmd/exaix` and the `tools/sqlitequal` module. The D-Bus client is allowed only
in the Linux credential adapter under `internal/platform/credential`. The tokenizer is
allowed only in `internal/platform/tokenizer`, through the `tokenizer` rule. The Landlock
library is allowed only in `internal/platform/workerconfine`, through the `workerconfine` rule.
The `default` rule in `.golangci.yml` enforces the list through `depguard`. Adding a module
means a decision here and a rule change in the same commit.
The `l0` rule replaces the `default` rule for `internal/core/l0`. It also allows
`golang.org/x/text/unicode/norm`. The `verified` rule allows the Dafny runtime only under
`internal/verified/`, and the `verified-adapter` rule allows it only in the allowlisted
layer 0 adapters and the generated-code test.

## Dafny runtime

`github.com/dafny-lang/DafnyRuntimeGo/v4 v4.11.0` (MIT) is the runtime that the generated Go
of `internal/verified/` imports. It ships with the pinned Dafny 4.11.0 verifier, so generated
code keeps the compiler's sequence and datatype representations without a wrapper. The module
reports zero vulnerabilities under `govulncheck`. The `verified` and `verified-adapter` rules
in `.golangci.yml` limit its imports to `internal/verified/` and the allowlisted layer 0
adapters.

Rejected alternatives: copying the runtime into `internal/verified/` would add a large
generated tree outside the formal gate; hand-written adapters for each datatype would
reintroduce a conversion layer and risk drift from generated code; another runtime version
would not match the Go output of the pinned Dafny 4.11.0 compiler.

## Landlock library

`github.com/landlock-lsm/go-landlock v0.11.2` (MIT) applies the worker Landlock ruleset with
the ABI-specific V3 restriction. It pulls the transitive
`kernel.org/pub/linux/libs/security/libcap/psx v1.2.78` module (BSD-3-Clause) for
multi-thread enforcement on kernels below ABI 8. The worker binary builds with
`CGO_ENABLED=0`; psx uses pure Go calls when cgo is off.

Rejected alternatives: raw Landlock syscalls through `golang.org/x/sys/unix` would own the
ruleset, ABI probing and thread synchronization code; Sandlock requires cgo and adds a C
runtime dependency to the static worker binary.

## Third-party formal gate

`provright v0.3.0` (`v0.3.0`, Apache-2.0) is the pinned third-party Dafny gate and escape
corpus from <https://github.com/dostark/provright/releases/tag/v0.3.0>. Release downloads
come from `https://github.com/dostark/provright/releases/download/v0.3.0` and are pinned in
[tools/formalgate/lock.json](../tools/formalgate/lock.json). The lock records
`source_date_epoch: 1704067200`, the four host archives for `linux/amd64`, `linux/arm64`,
`darwin/amd64` and `darwin/arm64`, the extracted `provright` and `provright-corpus` binary
digests, the prebuilt `FormalGateFacts.dll` archive and DLL digest, and the portable corpus
archive digest. `checksums.json` from the release supplies these fields; the wrapper re-hashes
retained archives, binaries and the DLL on reuse. The prebuilt plugin removes the .NET 8 SDK
and inline C# build from the repository gates.

Rejected alternatives: adding a `go.mod` `tool` entry with inline C# source would keep the
.NET build and plugin source inside this repository; keeping the inline prototype gate and
118-case fixture tree would duplicate the upstream corpus and prevent independent versioned
consumption. The verified release receipt records `version`, `tag`, `tag_commit`, the release
URL, and the checksums, assets, plugin and corpus fields used by the lock.

## SQLite driver

The journal, configuration and memory stores use `modernc.org/sqlite v1.63.0` (BSD-3-Clause). It is the only
CGO-free driver that passed every qualification check, including native FTS5 support
that the memory store needs. The module enters `go.mod` and the `depguard`
allow-list with the stores.

`tools/sqlitequal` measured both candidates on linux/amd64 with `CGO_ENABLED=0`,
`synchronous = FULL` and `_txlock = immediate`:

| Check | `modernc.org/sqlite v1.63.0` | `github.com/ncruces/go-sqlite3 v0.38.1` |
| --- | --- | --- |
| Checks passed | 12 of 12 | 11 of 12 |
| FTS5 | native | needs `ext/fts5` registration per connection |
| 1,000 appends | 613 rows/s | 629 rows/s |
| 100,000-row read | 37 ms | 39 ms |
| Binary size, four release targets | 9.59–9.93 MB | 12.52–13.18 MB |
| Two writers, `BEGIN IMMEDIATE` | pass | pass |
| Kill between INSERT and COMMIT | pass, no partial row | pass, no partial row |
| `govulncheck` | no reachable vulnerability | no reachable vulnerability |

Both drivers decode a `DATETIME` column to `time.Time` on a plain read. The journal
reader must select `CAST(timestamp AS TEXT)` to keep the exact stored text that the
row hash covers.

The driver links these modules into `exaix`:

| Module | Licence | Targets |
| --- | --- | --- |
| `modernc.org/libc` (with `LICENSE-3RD-PARTY.md`), `modernc.org/mathutil`, `modernc.org/memory` | BSD-3-Clause | all |
| `github.com/remyoudompheng/bigfft`, `golang.org/x/sys` | BSD-3-Clause | all |
| `github.com/google/uuid` | BSD-3-Clause | linux and darwin |
| `github.com/dustin/go-humanize` | MIT | all |
| `github.com/mattn/go-isatty`, `github.com/ncruces/go-strftime` | MIT | darwin and windows |

A binary distribution carries the licence and third-party notice files of these modules.
`modernc.org/memory` and `modernc.org/libc` ship more than one.

Rejected alternative: `github.com/ncruces/go-sqlite3`. Its default build has no FTS5
module, and its binaries are about 30% larger. Its append rate was within run variance
of the selection. The full report is [sqlite_driver.json](../port/decisions/sqlite_driver.json).

## Decision

- **YAML:** use `goccy/go-yaml`. The schema entry point accepts a single UTF-8 document.
  The lexer checks its document markers and counts anchors and aliases before unmarshaling.
  A syntax diagnostic can report a line and column. It omits document contents.
- **TOML:** use `pelletier/go-toml/v2`. It preserves offset datetimes, local datetimes,
  local dates and local times, and it rejects duplicate keys.
- **Validation:** the schema entry points check input bytes before parsing. The TOML and YAML
  entry points check depth and collection size while constructing the normalized value from
  the parser result. The normalized value keeps absent and null distinct.
- **JSON:** `DecodeJSON` uses `encoding/json/jsontext` for bounded token decoding.
  `DecodeJSONStruct` applies that same check and uses `encoding/json/v2` to decode the
  checked document into a struct. Both packages ship with the pinned toolchain and need
  no external module. Token decoding rejects duplicate names. Typed decoding matches
  fields case-sensitively by default and rejects unknown members in strict mode.
- **Authority digest:** the standard-library canonicalizer follows
  [RFC 8785](https://www.rfc-editor.org/rfc/rfc8785.html). See the
  [envelope digest contract](layout.md#decoding-contract).
- **Unicode normalization:** use `golang.org/x/text/unicode/norm` in Layer 0. The portal
  knowledge functions apply NFKC like the JavaScript `String.prototype.normalize`, and the
  standard library has no NFKC. The package is the only use of the module.
- **Logging:** use standard-library `log/slog` from the pinned distribution. No external
  logging module is added.
- **SQLite:** use `modernc.org/sqlite` for journal, configuration and memory storage. It is the only
  CGO-free driver that passed the qualification checks, including native FTS5.
- **Linux Secret Service:** use `github.com/godbus/dbus/v5 v5.2.4` (BSD-2-Clause) in the
  Linux credential adapter ([keychain setup](provider-egress.md#keychain-setup)). It requires only `golang.org/x/sys` (already pinned under
  BSD-3-Clause), builds cleanly with `CGO_ENABLED=0` across `linux/amd64`, `linux/arm64`,
  `darwin/arm64` and `windows/amd64`, and passes `govulncheck` with zero findings. The
  adapter dials one boot-snapshotted `unix:path=` session-bus socket on a private connection
  under a 5 s total deadline and never calls `Unlock` or `Prompt`.
- **Input tokens:** use the `codec` package of `github.com/tiktoken-go/tokenizer v0.10.0` in
  `internal/platform/tokenizer`. It counts `o200k_base` tokens with an embedded vocabulary and
  opens no file or network. Special-token text counts as plain text. Layer 0 receives the
  counter as `l0.Tokenizer` and never imports the module. A `claude-` or `gemini-` model, or a
  model with another encoding, uses the `l0.EstimateTokens` length estimate. Only the
  `o200k_base` codec is linked: the stripped `linux/amd64` daemon grows from 16,703,648 to
  23,482,528 bytes.

## Rejected alternatives

- `gopkg.in/yaml.v3`: resolves YAML 1.1 booleans such as `yes` and `on` as booleans.
- `sigs.k8s.io/yaml`: routes YAML through JSON and loses typed date and integer values.
- `github.com/BurntSushi/toml`: older API and no typed local date and time preservation in
  the decoded map.
- A handwritten YAML tokenizer: deferred. The measured difference set is small, and the
  wrapper records each correction as a regression case.
- `github.com/zalando/go-keyring v0.2.8` (MIT): its Secret Service reader calls `Prompt` on
  locked items and waits on an unbounded channel without a timeout, blocking daemon lookups
  and triggering interactive unlock prompts.
- `github.com/lexfrei/keychain v1.2.0` (BSD-3-Clause): single-maintainer repository created
  in 2026 on a secret-handling path, and its macOS target links `ebitengine/purego`'s fake
  cgo runtime.
- `github.com/99designs/keyring v1.2.2`: unmaintained upstream since 2022 and requires cgo
  on macOS.
- The `l0.EstimateTokens` length estimate for every model: it does not match the recorded
  `o200k_base` counts that admission and spend limits read.
- Every tokenizer encoding: the `cl100k_base`, `p50k` and `r50k` vocabularies add about 5 MB to
  a binary, and no configured provider route uses them.

## Evidence

`tools/parsers` runs the cases in [parser_cases.json](../port/decisions/parser_cases.json)
through the YAML and TOML schema entry points. The tests reject a
seeded scalar coercion, a different error category and an unapproved difference. They also
prove that missing and null remain distinct.

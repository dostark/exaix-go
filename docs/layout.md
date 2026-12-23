# Package layout and layers

The reserved trees are:

| Tree                   | Rule                                                                                       |
| ---------------------- | ------------------------------------------------------------------------------------------ |
| `internal/leaf`        | Imports no internal package. Standard library only.                                        |
| `internal/schemas`     | Imports only `internal/leaf`, the standard library, `github.com/goccy/go-yaml` and `github.com/pelletier/go-toml/v2`. |
| `internal/core/l0`     | May import lower internal packages except `internal/core/l1` and `internal/platform`, and `golang.org/x/text/unicode/norm`. Imports no `os`, `net`, `os/exec` or `syscall`. |
| `internal/core/l1`     | May use the lower layers. It reads platform state only through interfaces that it declares. It imports no host package and reads no wall clock. |
| `internal/verified/<component>` | Generated Go of one verified component and its `dafny/` folder. Imports only non-I/O standard library packages, `github.com/dafny-lang/DafnyRuntimeGo/v4/...` and sibling packages of the same component; only the allowlisted Layer 0 adapters import it. |
| `internal/attempt`     | Pure attempt qualification policy and validation. Imports only non-host standard library packages, `internal/leaf`, and `internal/core/l1`; no `internal/platform`, host packages, or wall clock. |
| `internal/broker`      | Pure portal and egress authorization. Imports only non-host standard library packages, `internal/leaf`, `internal/schemas`, `internal/core/l0`, `internal/core/l1` and itself. Reads no wall clock. |
| `internal/daemon`      | Foreground daemon lifecycle state machine, provider broker and attempt coordinator. Imports only non-host standard library packages, `internal/leaf`, `internal/schemas`, `internal/core/l0`, `internal/core/l1`, `internal/attempt` and `internal/broker`; no `internal/platform`, host packages, or wall clock. |
| `internal/platform`    | The only tree besides `cmd` that imports host packages and reads the wall clock. It implements the Layer 1 interfaces. |
| `internal/platform/journalstore` | Owns the journal. It imports `internal/core/l1` and may import the SQLite driver. |
| `internal/platform/configstore` | Owns durable configuration reads and may import the SQLite driver. |
| `internal/platform/memorystore` | Owns the canonical Memory tree and the derived memory index. It may import the SQLite driver. |
| `internal/platform/sqlitefile` | Shares SQLite paths, read-only connections and DDL tokenization. It may import the SQLite driver. |
| `internal/platform/egress` | Sends approved provider requests. It is the only runtime package that may import `net/http`. |
| `internal/platform/credential` | Reads provider keys from the startup environment and the Linux Secret Service. It is the only package that may import `github.com/godbus/dbus/v5`. |
| `internal/platform/tokenizer` | Counts `o200k_base` input tokens with an embedded vocabulary. It is the only package that may import `github.com/tiktoken-go/tokenizer`. |
| `internal/platform/workerconfine` | Applies the worker Landlock ruleset. It is the only package that may import `github.com/landlock-lsm/go-landlock`. |
| `internal/testutil`    | Shared test-only helpers and hostile input corpora. Imports non-I/O standard library packages only and may be imported only by `_test.go` files outside `internal/leaf`. |
| `cmd/exaix_native`     | The only package tree that may contain `import "C"`.                                        |

## Why this layout

The module has no `packages/` or `apps/` directory. The layout follows Go's unit of
organization, the module with its import graph, and not a workspace of separate packages.

- **Layers, not products.** The reserved trees split code by dependency layer. A layer rule
  says what a package may import, and `depguard` and `tools/layercheck` enforce it. A split by
  product or component would give no such rule to enforce.
- **`internal/` is the boundary.** Code outside the module cannot import an `internal/`
  package, so the directory does what a package boundary does elsewhere. Only `sdk/` and
  `runtime/` are public, because editions import them.
- **Commands live in `cmd/`.** An application is a `main` package under `cmd/`, for example
  `cmd/exaix` and `cmd/exaix_native`.
- **Few packages, placed with their consumers.** A service lives in the package that it
  depends on and not in a catch-all `core`. An interface sits with its consumer and appears
  when a second implementation exists. These rules keep the package count low and the import
  graph acyclic, which Go requires.
- **No name carried over.** The layout is named for what each tree does. It does not mirror
  the directory names of another implementation, so the module can stand alone.

## The core Layer 0 package

`internal/core/l0` holds the pure rules that other code builds on. It has no sub-package. It is
organized by file, one file per domain.

| File group | Content |
| --- | --- |
| `data_*.go`, `vocabulary.go`, `tool_aliases.go`, `json_extract.go` | The kept plain data types with JSON forms, the enums with parsers, and the tool name helpers. |
| `errors.go` | Error kinds that work with `errors.Is` and `errors.As`. |
| `func_*.go`, `portal_knowledge_*.go`, `parsing.go` | Prompt and skill rendering, flow transforms, JSON repair, redaction, the code response parser, portal knowledge scoring and the request frontmatter parser. |
| `cost.go`, `capabilities.go`, `request.go`, `retry.go`, `observability.go`, `prompt_budget.go` | Cost arithmetic, edition tier eligibility, request types, the retry delay, the milestone projection and the prompt section budgets. |
| `run_state.go`, `decision.go`, `policy.go`, `effect.go`, `evidence.go`, `escalation.go`, `dispatch.go` | The [Factory rules](factory-model.md#factory-rules). |

- **Facts come in as arguments.** A function reads no clock, file, environment variable or random
  source. The caller passes the journal events, the identifiers, the time and the random values.
- **Reference fixtures prove parity.** `internal/core/l0/testdata/reference` holds the expected
  results that the tests compare with the output of the functions. A manifest records the SHA-256
  digest of each fixture file. [internal/core/l1/testdata/reference/core_l1_cases.json](../internal/core/l1/testdata/reference/core_l1_cases.json) holds the
  unpublished replay cases for the kept Layer 1 operations. [Tooling](tooling.md#core-layer-1-replay-cases)
  names the case envelope and the operation tags.
- **One extra module.** The portal knowledge functions normalize text with
  `golang.org/x/text/unicode/norm`. [Dependencies](dependencies.md) records the decision.
- **Service interfaces do not live here.** An interface appears in the package of its first
  consumer. [The Layer 0 inventory](../port/inventory/core-l0.json) lists each moved export with its target stage.

## Verified Layer 0 components

`internal/verified/<component>/` holds the Dafny model, contracts and implementation under `dafny/`
and their generated Go packages beside it (`<Component>Model/`, `<Component>Impl/`) plus the
`<component>-go.dtr` record. The lock `internal/verified/<component>.lock.json` and optional
approved list `internal/verified/<component>.approved.json` sit outside the component folder.
`internal/verified/` holds only component folders with `dafny/` and those lock and approved files.
The current components are `internal/verified/lifecycle`, `internal/verified/reachability`,
`internal/verified/decision`, `internal/verified/policy`, `internal/verified/dispatch`,
`internal/verified/tooloffer`, and `internal/verified/confinement`.

Only `internal/core/l0/reachability.go`, `internal/core/l0/decision.go`,
`internal/core/l0/run_state.go`, `internal/core/l0/policy.go`, `internal/core/l0/dispatch.go`,
`internal/core/l0/planning_tools.go`, `internal/core/l0/tool_confinement.go` and
`internal/core/l0/verified_generated_test.go` may import
`internal/verified/...` or
`github.com/dafny-lang/DafnyRuntimeGo/v4/...`. Those adapters keep the public Layer 0 signatures,
convert strings through a UTF-8-checking helper and use comma-ok type assertions. Generated Go
imports only the standard library, the Dafny runtime and sibling packages of its component; it
never imports host packages and its only `os` reference is `var _ = os.Args`.

## The core Layer 1 package

`internal/core/l1` loads state through interfaces that it declares. The platform implements them, and a fake
implements them in tests. A load reads no environment variable and no clock.

### Configuration files

`l1.LoadConfigFile` reads one file through a `ConfigFileReader` and decodes it with `schemas.DecodeConfig` under
`schemas.DefaultLimits()`. The result holds the effective log level and the authored `system.root`. A relative root
is cleaned and kept in slash form relative to the directory of the file. An absolute root sets `RootAbsolute` and
keeps no host path. The result holds no other authored text.

`platform.ConfigFileSource` opens the directory of the selected file for one command. A read takes one base file
name and returns only a regular file. It rejects a name with a separator, a symlink, another file kind and a file
over `schemas.MaxDocumentBytes`. A read error names only the relative file and a category: `missing`, `symlink`,
`not_regular`, `too_large`, `invalid_name`, `unreadable`, `not_directory` or `closed`. The caller closes the source
when the command ends. The portal broker admits a configured alias only after its eligibility
check. Factory authority is bound separately through trusted startup and run state.

`exactl config check-file <path>` is the command that uses this path. The platform owns the root and the file
checks. Layer 1 owns the decode and the root resolution. [Tooling](tooling.md#configuration-check) lists its output
and exit status. [Configuration](config.md) owns the startup selection, the registered settings, the lifecycle
records and the scoped TOML writes.


The standalone configuration commands use `internal/core/l1` for typed startup
activation, settings and value resolution. They resolve the workspace root with
`internal/platform` and delegate durable reads to `internal/platform/configstore`.
The store uses a reserved `sqlitefile` connection, qualifies reads against the main
database and owns schema, row and byte admission. The command owns the output format,
deadline and redacted stderr.

### Blueprint files

`l1.LoadBlueprint` reads the file `<role>.md` of one trusted role from a `BlueprintSource`. The role must be a
kebab-case name: lower-case letters, digits and hyphens, at most 128 characters. The loader checks it before any read.

| File content | Result |
| --- | --- |
| `---`, a newline, YAML, a newline and `---` | The YAML is the frontmatter and the rest, trimmed, is the system prompt. |
| No leading `---` and a line break other than `\n` | The whole file, trimmed, is the system prompt. A CRLF file has no frontmatter. |
| `---` directly followed by `---` | The whole file is the system prompt, because the delimiter needs a newline between the marks. |
| A leading `+++` line | Rejected as the retired TOML format. |
| YAML that does not parse, or fields that fail validation | Rejected. The error lists field paths and codes and no authored value. |
| A YAML prompt with `{{include:name}}` | Rejected until the caller grants fragments. Plain Markdown keeps the text as it is. |

Every frontmatter field is optional. The loader takes the role from the file name, derives the display name from
it ("code-reviewer" gives "Code Reviewer"), and takes the model from the frontmatter, then from the configured
model, then from the default model. The version defaults to `1.0.0` and the capabilities to an empty list. A key that
the schema does not know is listed in `UnknownKeys` in sorted order and its value is dropped. A file that is not
valid UTF-8 is rejected. Trimming removes the white space that the reference trims, including the byte order mark.

A role without a file returns `ErrBlueprintAbsent`. A rejection is a `BlueprintRejectedError` with a category. An
empty directory lists as an empty list, and a listing skips every file whose name is not a valid role.

`l1.BlueprintLoader` caches the text of each successful load under the scope key of its source and the role. The
platform builds the key from the tenant, the canonical directory and the generation, so another directory,
tenant or generation reads its own files. The cache holds at most `MaxBlueprintCacheEntries` entries and is cleared
when it is full. Absence and rejections are not cached.

### Blueprint fragments

A YAML Blueprint may include a fragment with `{{include:name}}`. Fragments live under
`Blueprints/Fragments` and use a separate read grant, so an Agents grant cannot read a
sibling scope. The platform facet rejects a link, a non-regular file and a path outside
the fragment root at every component.

A fragment name is a relative slash-delimited sequence of portability-safe segments.
The loader trims the reference, rejects absolute paths, dot segments, backslashes,
volume names and other hostile inputs before I/O. It allows 16 nested reads along one
branch, 128 occurrences per load and `schemas.MaxDocumentBytes` for both cumulative
source bytes and the expanded prompt. Repeated occurrences count. A missing fragment
or a cycle keeps its marker and adds a redacted warning. Plain Markdown stays
unexpanded.

### Effective Blueprint access

`l1.ResolveBlueprintAccess` intersects the loaded Blueprint declaration with the trusted
host grant for one role and generation. A missing Blueprint, an omitted declaration or an
explicit empty declaration uses the granted subset of the default read-only tools. A nil
or empty base tool set grants zero tools. A valid declaration may only narrow the base
grant and uses the role and generation selected by the host.

`l1.BlueprintAccessConsumer` applies the effective result to one scoped reader and writer.
A read or write requires the capability's tenant and generation to match the access result.
A denied read or write returns a typed refusal before calling the host capability.
Stage 4 owns role startup and the production tool binding.

### Context files

`l1.LoadContext` reads the requested files through a `ContextFileReader` and assembles them within a token budget.
A path is relative to the granted root, uses forward slashes and has plain components. A path that leaves the root
and a symlink at any component are refused. The estimate of a token is one quarter of the UTF-16 length of the text,
rounded up. A file that is empty is dropped. A file that cannot be read, is not UTF-8 or has an invalid path is listed
in `Failed` with a reason and not loaded.

| Setting | Effect |
| --- | --- |
| `MaxTokens` and `SafetyMargin` | The load may use `MaxTokens` times `SafetyMargin` tokens. |
| `PerFileTokenCap` | Cuts each file to that many tokens before the strategy runs. Zero means no cap. |
| `smallest-first`, `drop-largest` | Takes files from the smallest up and skips a file that does not fit. |
| `drop-oldest` | Takes files from the newest up and skips a file that does not fit. |
| `truncate-each` | Keeps the request order, cuts the first file that does not fit to the room that is left, and stops. It skips that file when 100 tokens or fewer are left, and stops. |
| `IsLocalAgent` | Loads every file without a token budget. |

Two limits hold also for a local agent: a load reads at most `MaxContextFiles` files, and the platform reads at most
`MaxContextFileBytes` from one file. A cut never splits a character that needs two UTF-16 units.

## The journal store

`internal/platform/journalstore` owns the SQLite journal. It is a subpackage of `internal/platform` because Layer 1
already imports the root `internal/platform`; a root-package import of `l1` would be a cycle. The subpackage imports
`l1` for the row types and the chain hash, and `l1` never imports the subpackage.

`depguard` and `tools/layercheck` allow `modernc.org/sqlite` in the journal, configuration and memory stores,
in `internal/platform/sqlitefile`, in the qualification tool and in `cmd/exaix` test setup. They refuse it in the root `internal/platform`,
`internal/core/l1` and command production code. It owns `Open`, `ChainRows`, `CheckSchema`, `EnsureSchema`,
`AppendInputs`, `Append` and `WithWriteTx`. `l1` declares `JournalReader`, `JournalAppender`, `JournalTx`,
`JournalWriter` and `AuditSink`, and the store implements them. A host passes a `*slog.Logger` in the options.

`l1.ReleaseScopedAfterAudit` appends the permit inside the effect lease. It checks the
receipt against the permit and operation reference before it calls the effect. If the
effect fails after the receipt checks, the caller receives the committed receipt with the
error.

`OpenQuery` uses `sqlitefile.OpenReadOnly` to admit the schema and reserve the same SQLite connection until close. It uses
`mode=ro`, `query_only(1)` and `trusted_schema(0)`. `QueryStore.List` returns the bounded
activity projection under a 16 MiB result-text budget and validates the hidden fields; the
table projection returns only its displayed fields. `HeadSequence` reads the last committed
rowid, and `FirstEvent` reads the earliest committed action above a rowid or UTC timestamp
cursor. The command owns output, deadlines and retry timing. It opens again after observing
an absent file or an empty schema. `OpenQuery` and `Open` validate the absolute path they
open. The writer owns journal creation and recovery.

Factory events enter the journal only through `JournalTx.AppendFactoryEvents`, which binds the transaction to
one run and refuses a second consumption of a decision. The store does not guard approval grants.

## Managed roots

`internal/platform.ScopedRoots` binds a directory to a grant. The host passes a validated grant and the directory.
A grant names the tenant, the resource, the root identity, the allowed operations, the generation and the
filesystem profile. A consumer receives a capability for the operation the grant allows.
The capability keeps the host root and path private.

| Capability | Verb | Issued when |
| --- | --- | --- |
| `RootReader` | `Read`, `Hold` | The grant allows `read`. |
| `RootLister` | `List` | The grant allows `list`. |
| `RootPublisher` | `Publish`, `WithWriterLock`, `RemoveTemp` | The grant allows `publish` and the host qualified the filesystem profile. |

A request for a capability names the tenant, the resource and the generation. The platform refuses it with an
`AccessDeniedError` when the resource is unknown, the generation is not the active one, the grant does not allow the
operation or the profile is not qualified. The error carries an `AccessDecision`. Its `Projection` holds the tenant,
the resource, the operation, the generation, the attempt, the policy revision when there is one, the outcome and the
cause. It holds no host path and no file name. The caller that owns the operation records each denial with warning
severity. The platform never falls back to trust when a check fails.

Every call holds the shared lease of its activation from the authority check to the end of its host I/O.
`Revoke` and a replacement with a higher generation hold the lease exclusively. They wait for the calls in flight,
mark the activation, and close the old root. A call that starts later returns a denial and performs no I/O. A
generation that is not higher than the active one cannot replace it.

`RootReader.Hold` keeps the activation lease through a caller's callback. Use its supplied
`LeasedRead` for reads inside the callback. A retained function returns `FileReadClosed`
after `Hold` returns. The read limit is capped at `MaxScopedFileBytes`. Taking the
activation lease again from the callback can deadlock with retirement.

The platform checks every path component for symlinks. An opened file must be regular and
match the identity checked before open. On Unix, opening uses nonblocking mode so a FIFO
cannot stall the open. A list returns the regular files and directories of one directory in
sorted order, skips symlinks, and refuses a directory of more than `MaxListEntries` entries.
`Publish` reads the source through a reader and checks the scope of both endpoints. The destination must
be a plain relative name below existing directories. A symlink at any component, a leaf that is not a regular file and
a name that starts with `.publish-` are refused before any change. The bytes go to a temporary file in the
destination directory and replace the destination in one rename. A refused publication leaves both trees unchanged.

Publication and recovery of one root share the writer lock. Recovery can cancel while it waits for this lock.
After it acquires the lock, it holds the generation lease until its file operations finish. Revocation cancels
the pass and waits for it to exit. The recovery facet then expires. It permits removal only of regular files
with writer-owned temporary names.

## The schemas package

`internal/schemas` holds the data types and bounded decoders for Exaix formats and the
[Factory data model](factory-model.md#factory-data-types). It performs pure transformations,
including validation, envelope hashing, and the projection of criteria into an implementer view.

- **One package, one file per domain.** Organize the package by file, for example
  `config.go`, `request.go` and `plan.go`. Add no sub-package. The file-size rule in
  [style.md](style.md#complexity-and-size) forces a split before a file grows too large.
- **Name a file for its domain.** A file name such as `config_agents.go` or `config_catalog.go`
  names what the file decodes. Do not use a name without a domain, such as `*_extra.go`,
  `*_sections.go` or `*_misc.go`.
- **Keep a section together.** A configuration section's type, its constants, and the
  `default*`, `decode*` and `parse*` functions named after it live in one file. The root
  `config.go` holds only `Config`, the top-level decode flow and the decoder registry.
  `TestSectionDeclarationsLiveTogether` in `internal/schemas` enforces the rule for functions
  and the file-name check. The [constants rules](style.md#constants-and-magic-values) place
  each constant.
- **Interfaces live with their consumers.** A store, a clock or a provider interface belongs
  in the package that uses it, usually in `internal/core`. Do not define it in `schemas`.
- **Why central.** Types of different domains refer to each other. A run holds decisions,
  effects and evidence, and a decision refers back to its run. Go forbids import cycles, so
  per-domain packages would need a carefully acyclic domain graph and would widen the
  import fan-in of every consumer. One package keeps these references free and keeps the
  dependency one-way: leaf, then schemas, then core.
- **Why separate from `core`.** Decoding is the trust boundary for untrusted input. It
  bounds bytes and nesting, rejects duplicate keys, rejects unknown fields in strict schemas, and
  distinguishes an absent value from a zero value. A small package with no I/O and no
  logic is easy to audit. Mixed into `core`, the same code would sit inside larger
  packages.
- **Why `schemas`.** The name describes the job: defined data shapes and their validation.
  The alternatives collide with existing vocabulary: `model` with an LLM model and
  `contract` with the Factory term. `types` and `data_types` say less. A package name
  contains no underscore.
- **Vocabulary.** Shared enums and identifiers stay in `internal/leaf`. `schemas` imports
  them and adds the structs and decoders.
- **External tests.** A `schemas_test` file in `internal/schemas` can import the schema
  package to exercise its exported API.

`depguard` enforces the three import layers. `tools/layercheck` enforces the
`import "C"` boundary and the Layer 0 I/O ban that `depguard` cannot express per layer.

### Decoding contract

`DecodeTOML`, `DecodeYAML` and `DecodeJSON` accept bytes and return a normalized `Value`
or a `ValidationError` with structured issues. All three check `MaxDocumentBytes` before
parsing and enforce `MaxNestingDepth` and `MaxCollectionEntries` before returning a value.
`DecodeYAML` accepts one UTF-8 document and checks the number of anchors and aliases
against `MaxYAMLAliases` before unmarshaling. Each non-positive `Limits` field uses the
corresponding value from `DefaultLimits()`.

Object decoders use `UnknownKeysStrict` to reject unknown keys, `UnknownKeysStrip` to
drop them, or `UnknownKeysPassthrough` to retain them. A field with type `Field[T]`
has state `StateAbsent` when the key is omitted, `StateNull` when the value is
explicitly null, and `StateSet` when the value is present, including zero or false.

A date-time field accepts a UTC time such as `2026-01-01T00:00:00Z` or `2026-01-01T00:00:00.123456Z`. It
rejects numeric offsets, comma fractions, lower-case designators, a missing second and a date that does not
exist. `DecodeTOML` returns an offset date-time as a UTC time that keeps the fractional seconds that the author
wrote. A decoder never reads the clock: a context budget decision without `createdAt` decodes with an absent
`CreatedAt`, and the consumer that records the decision supplies the time.

The nested plan and portal knowledge reports are normalized. A report root, the QA coverage
object and the QA coverage cases keep unknown keys. Every other nested object drops them, and
an open map keeps every key. A decoder reports the issues for the entries of a map in
ascending key order, so identical input always yields the same issue list.

`DecodeConfig` decodes every kept configuration section. These include the operational
settings for the system, security egress, paths, database, watcher, Git, UI, cost tracking, health, OTLP
export and lint verification. They also include the provider and workflow settings: memory,
portals, AI endpoints, retry and timeouts, provider overrides, the mock provider, rate
limiting, routing, the quality gate, plan amendment, request analysis, portal knowledge,
the tokenizer, execution, the agent convergence loop and provider strategy budgets.
A numeric limit accepts a fractional value when its schema declares a number, such as
`agents.timeout_sec`, and rejects one when its schema declares an integer, such as `health.poll_interval_ms`.
Explicit values override their defaults. A partial table retains defaults for its omitted
members. An explicit `cost_tracking.rates` table replaces the default rate table,
including when it is empty. An optional block without a default stays absent when the
file omits it: `budget`, `memory.embedding`, `max_flow_retry_cost_usd` and
`provider_strategy.budgets`. Invalid values return a structured issue at the offending
field.

`EnvelopeDigest` first validates a bounded, version 1 authority envelope. It omits the
top-level members in `DigestSpec.Exclude`, sorts the arrays in `DigestSpec.Sets` by their
canonical bytes, and rejects duplicate set elements. Other arrays keep their order.
`AuthorityBindingsDigestSpec()` excludes `binding_id` and `digest` and treats `skills` and
`portal_roots` as sets. The version always participates in the digest. The result is the
lowercase SHA-256 `leaf.Digest` of the remaining object in RFC 8785 canonical JSON.

## Layer checker

`make layercheck` runs `go run ./tools/layercheck`. The checker walks the root module and
the nested `editionstub` and `tools/sqlitequal` modules. It parses imports directly, so build
tags, platform suffixes and cgo files are visible even when they are not active on the host.
It evaluates the four supported target contexts: `linux/amd64`, `linux/arm64`,
`darwin/arm64` and `windows/amd64`. It skips `.build`, `vendor`, VCS directories and
`testdata`. The optional `-tags` flag accepts comma-separated build tags, such as
`-tags planwitness`, and adds them to all four target contexts.

Each diagnostic names the file, the rule and the offending import. The rules are `leaf`,
`schemas`, `l0-layer`, `l0-io`, `l0-platform`, `l1-host`, `l1-clock`, `l1-exemption`, `cgo`,
`sqlite-driver`, `http-egress`, `dbus-keychain`, `tokenizer-module`, `landlock-module`, `verified-unchecked`,
`verified-os`, `verified-host`, `verified-import`, `verified-adapter`, `planwitness-form`,
`planwitness-constraint`, `planwitness-module`, `planwitness-exemption`, `parse` and `walk`.

Verified-component rules:

- `verified-unchecked` rejects a Go file directly in `internal/verified/` or in a component folder without a `dafny/` folder, including a file excluded by a build constraint.
- `verified-os` allows only the `var _ = os.Args` reference to package `os` in `internal/verified/`; every other selector fails.
- `verified-host` and `verified-import` reject a host or other disallowed import from `internal/verified/`.
- `verified-adapter` rejects an import of `internal/verified/...` or the Dafny runtime outside `internal/core/l0/reachability.go`, `internal/core/l0/decision.go`, `internal/core/l0/run_state.go`, `internal/core/l0/policy.go`, `internal/core/l0/dispatch.go`, `internal/core/l0/planning_tools.go`, `internal/core/l0/tool_confinement.go` and `internal/core/l0/verified_generated_test.go`.

Witness policy rules apply to root or nested Go files named `*_planwitness*.go` or carrying a
pre-`package` `//go:build` or `// +build` constraint that names `planwitness`:

- `planwitness-module` requires witness files to live in the root module.
- `planwitness-form` requires the `*_planwitness_test.go` name.
- `planwitness-constraint` requires exactly one first-line `//go:build planwitness` or strict
  target-conjunction constraint over `{linux, darwin, windows, unix, amd64, arm64}`.
- `planwitness-exemption` rejects a `//layercheck:host-test` directive in a witness file.

Under `-tags planwitness`, witness files receive production import policy without ordinary test
exemptions; stealth and product hygiene stay enforced without special exclusions.

Runtime HTTP, keychain, tokenizer and Landlock boundaries:

- `http-egress` rejects a non-test import of `net/http` or `net/http/*` outside `internal/platform/egress` and `tools/`.
- `dbus-keychain` rejects an import of `github.com/godbus/dbus/v5` outside the Linux `internal/platform/credential`
  adapter.
- `tokenizer-module` rejects an import of `github.com/tiktoken-go/tokenizer` or its packages outside
  `internal/platform/tokenizer`.
- `landlock-module` rejects an import of `github.com/landlock-lsm/go-landlock` or its packages outside
  `internal/platform/workerconfine`.

Layer 1 rules:

- `l1-host` rejects an import of `os`, `os/*`, `net`, `net/*`, `syscall`, `syscall/*`, `io/ioutil` or `plugin`. The pure packages `net/url`,
  `net/netip` and `net/mail` stay allowed.
- `l1-clock` rejects a use of `time.Now`, `Since`, `Until`, `Sleep`, `After`, `AfterFunc`, `Tick`, `NewTimer` and
  `NewTicker`, also through an import alias, and rejects a dot import of `time`. Typed values such as `time.Time` and
  `time.Duration`, parsing and arithmetic stay allowed.
- `l0-platform` rejects an import of `internal/platform` from Layer 0.
- A Layer 1 test file may use host packages and the clock when a comment line states
  `//layercheck:host-test <reason>`. A directive without a reason, and a directive in another file, fails with
  `l1-exemption`.

The pure-service registry applies the host, platform and clock checks to `internal/attempt`,
`internal/broker` and `internal/daemon`, including their test files. Each diagnostic uses the
package label with the suffix `-host`, `-platform` or `-clock`.

`depguard` repeats the import rules and `forbidigo` repeats the clock rule in `.golangci.yml`, so `make lint` reports them
at the line.

## Fixtures

Passive fixtures live under `tools/layercheck/testdata`. Go tools ignore that directory, so
no forbidden package joins a clean build. A fixture copied into the matching production
path of a disposable checkout makes `make check` fail with the expected file and rule. The
allowed fixtures prove that leaf, schema, Layer 0, Layer 1 typed time, the platform and command adapters, and
`cmd/exaix_native` edges pass. `go test ./tools/layercheck` plants the Layer 1 fixtures in a disposable module for
each of the four target contexts.

`testdata/scenarios` is the standalone acceptance pack, and `tools/scenariorun/testdata` holds the recorded
scenario cases and the export manifest. The [scenario runner guide](scenario-runner.md) describes the pack layout
and how to add a scenario.

## Adding a package

Place the package in its reserved tree, keep its imports inside the table above, give it a
package comment with a purpose sentence and a `Boundary:` paragraph (see
[tooling.md](tooling.md#package-comments)), and run `make check`. A new layer or a new external boundary needs a matching rule in
`tools/layercheck` and a depguard rule before the first package lands.

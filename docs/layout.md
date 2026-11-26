# Package layout and layers

The reserved trees are:

| Tree                   | Rule                                                                                       |
| ---------------------- | ------------------------------------------------------------------------------------------ |
| `internal/leaf`        | Imports no internal package. Standard library only.                                        |
| `internal/schemas`     | Imports only `internal/leaf`, the standard library, `github.com/goccy/go-yaml` and `github.com/pelletier/go-toml/v2`. |
| `internal/core/l0`     | May import lower internal packages except `internal/core/l1` and `internal/platform`, and `golang.org/x/text/unicode/norm`. Imports no `os`, `net`, `os/exec` or `syscall`. |
| `internal/core/l1`     | May use the lower layers. It reads platform state only through interfaces that it declares. It imports no host package and reads no wall clock. |
| `internal/platform`    | The only tree besides `cmd` that imports host packages and reads the wall clock. It implements the Layer 1 interfaces. |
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
  results that the tests compare with the output of the functions. A manifest records the SHA-256 digest of each fixture file.
- **One extra module.** The portal knowledge functions normalize text with
  `golang.org/x/text/unicode/norm`. [Dependencies](dependencies.md) records the decision.
- **Service interfaces do not live here.** An interface appears in the package of its first
  consumer. [The Layer 0 inventory](../port/inventory/core-l0.json) lists each moved export with its target stage.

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
settings for the system, paths, database, watcher, Git, UI, cost tracking, health, OTLP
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
the nested `editionstub` module. It parses imports directly, so build tags, platform
suffixes and cgo files are visible even when they are not active on the host. It evaluates
the four supported target contexts: `linux/amd64`, `linux/arm64`, `darwin/arm64` and
`windows/amd64`. It skips `vendor`, VCS directories and `testdata`.

Each diagnostic names the file, the rule and the offending import. The rules are `leaf`,
`schemas`, `l0-layer`, `l0-io`, `l0-platform`, `l1-host`, `l1-clock`, `l1-exemption`, `cgo`, `parse` and `walk`.

Layer 1 rules:

- `l1-host` rejects an import of `os`, `os/*`, `net`, `net/*`, `syscall` or `io/ioutil`. The pure packages `net/url`,
  `net/netip` and `net/mail` stay allowed.
- `l1-clock` rejects a use of `time.Now`, `Since`, `Until`, `Sleep`, `After`, `AfterFunc`, `Tick`, `NewTimer` and
  `NewTicker`, also through an import alias, and rejects a dot import of `time`. Typed values such as `time.Time` and
  `time.Duration`, parsing and arithmetic stay allowed.
- `l0-platform` rejects an import of `internal/platform` from Layer 0.
- A Layer 1 test file may use host packages and the clock when a comment line states
  `//layercheck:host-test <reason>`. A directive without a reason, and a directive in another file, fails with
  `l1-exemption`.

`depguard` repeats the import rules and `forbidigo` repeats the clock rule in `.golangci.yml`, so `make lint` reports them
at the line.

## Fixtures

Passive fixtures live under `tools/layercheck/testdata`. Go tools ignore that directory, so
no forbidden package joins a clean build. A fixture copied into the matching production
path of a disposable checkout makes `make check` fail with the expected file and rule. The
allowed fixtures prove that leaf, schema, Layer 0, Layer 1 typed time, the platform and command adapters, and
`cmd/exaix_native` edges pass. `go test ./tools/layercheck` plants the Layer 1 fixtures in a disposable module for
each of the four target contexts.

## Adding a package

Place the package in its reserved tree, keep its imports inside the table above, give it a
package comment with a purpose sentence and a `Boundary:` paragraph (see
[tooling.md](tooling.md#package-comments)), and run `make check`. A new layer or a new external boundary needs a matching rule in
`tools/layercheck` and a depguard rule before the first package lands.

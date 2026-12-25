# Configuration

This page describes startup configuration selection, the registered settings, the redacted
lifecycle records and the two scoped TOML writes. Tooling shows how to [check one file](tooling.md#configuration-check) and
[read effective values and history](tooling.md#configuration-get). The layer boundary is in
[Layout](layout.md#configuration-files).

## Startup file selection

`l1.StartupConfigSelection.Select` returns the file path and its source category. The first
present source wins:

| Order | Source | Category |
| --- | --- | --- |
| 1 | The operator-supplied path. | `explicit` |
| 2 | `EXA_CONFIG_PATH` from the allowlisted startup environment. | `environment` |
| 3 | `exa.config.toml` in the startup directory. | `default` |

A relative path resolves against the startup directory. An absolute path stays as it is.
The startup directory and the environment are inputs. Layer 1 reads no current directory and
no environment variable.

A relative `system.root` resolves against the directory of the selected file. The command
canonicalizes the root and requires a readable directory. For example, with
`system.root = "work"` in `<settings>/exa.config.toml`, the root is `<settings>/work`.
An absent root gives `root_not_found`. An empty, inaccessible or non-directory root gives
`root_invalid`.

`l1.ActivateStartupConfig` returns the typed configuration, selected source and lowercase
SHA-256 generation. `l1.LoadConfigFile` keeps the redacted projection used by
`config check-file`. Read the command invocation in [Tooling](tooling.md#configuration-get).

## Provider egress settings

The [provider egress guide](provider-egress.md) shows setup examples, limits, refusal reasons and
troubleshooting for the `complete` task.

`config check-file` validates the provider destination registry. An omitted `[security.egress]`
block gives an empty registry and a 4 MiB payload cap. Set `max_payload_bytes` to an integer
from 1,024 to 16,777,216 to change the cap. The broker measures the encoded HTTP request body.

```toml
[security.egress]
max_payload_bytes = 4096

[[security.egress.destinations]]
id = "local-fixture"
origin = "http://127.0.0.1:43210"
purposes = ["generation"]
max_classification = "internal"
```

Each entry requires the four core fields (`id`, `origin`, `purposes` and `max_classification`)
and accepts an optional `max_cost_per_day` in USD. An omitted cap leaves the destination
uncapped; a present value must be finite and greater than 0. Use an origin without path, query, user
information or fragment. HTTP origins require the literal address `127.0.0.1` and an explicit
port. The classification order is `public`, `internal`, `confidential`, then `restricted`.
Configuration validation rejects duplicate IDs, origins and purposes, and unknown security keys.
A destination `max_cost_per_day` caps that destination's local-day paid calls plus historical
paid charges without a destination attribution. A paid call over it is refused before the
egress permit with `destination_budget_exceeded`. It does not raise the shared daily cap.

The broker also requires a matching entry in `system.allow_net`. An empty list grants no
network access. A host without a port grants the scheme's default port. Other ports require
an explicit host and port.

The daemon snapshots a fixed environment variable for each profile at startup. A credential
must contain 1 to 4,096 visible ASCII bytes without whitespace. When `DEEPSEEK_API_KEY` or
`OPENAI_API_KEY` is absent or empty in the startup environment on Linux, the broker queries
the Secret Service default collection over the boot-snapshotted `DBUS_SESSION_BUS_ADDRESS`
(`unix:path=` absolute socket only, 5 s total timeout) for `service=exaix` and
`username=<variable>`. Locked collections, locked items, duplicate items and missing bus
endpoints fail closed as `credential_unavailable` without prompting or unlocking.
`local-test` reads `EXA_COMPAT_TEST_API_KEY` from the startup environment only.

| Profile | Destination | Environment variable |
| --- | --- | --- |
| `local-test` | Explicitly opted-in HTTP at `127.0.0.1` | `EXA_COMPAT_TEST_API_KEY` |
| `deepseek` | `https://api.deepseek.com` | `DEEPSEEK_API_KEY` |
| `openai` | `https://api.openai.com` | `OPENAI_API_KEY` |

A DeepSeek example opts in through the origin registry and the network permission.

```toml
[system]
root = "."
allow_net = ["api.deepseek.com"]

[ai]
provider = "openai-chat"

[ai.compatible]
profile = "deepseek"

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "internal"
```

Both public profiles use the built-in model and endpoint when those fields are absent. The
`deepseek` profile uses `deepseek-flash` and also accepts `deepseek-v4-pro` in `[ai] model` or
`[ai.compatible] model`. The `openai` profile accepts only `gpt-6-luna`. Any other model is
refused with `profile_mismatch`. An
explicit endpoint must use the profile's HTTPS host on port 443 with the root, `/v1` or
`/v1/chat/completions` path. The broker resolves the hostname for each approved send,
checks every address and dials one checked address. TLS verifies the original hostname.
Each connection carries one request. The transport refuses redirects and uses no proxy.

Retries use `[ai_retry]` (`max_attempts`, `backoff_base_ms`, `timeout_per_request_ms` and
`retry_after_max_ms`) with optional `[ai_retry.providers.openai-chat]` overrides. Total
attempts default to 3 with a 1,000 ms backoff base; `max_attempts = 1` disables retries.
Only HTTP `429` and confirmed pre-send connection setup failures retry, and each retry
journals a new `broker.egress.allowed` ordinal before sending. HTTP `5xx` responses and
failures after a request write may have begun stop immediately with `outcome_unknown`. Each
send uses the smallest positive timeout among `ai_retry.timeout_per_request_ms`,
`[ai_timeout]` (`providers.openai-chat` or `default_ms`), `[ai].timeout_ms` (capped at
300,000 ms) and the remaining attempt budget.

### Completion rate limits

`[rate_limiting]` applies to remote and mock completions. Set `enabled = false` to
disable the minute and hour windows. The daily paid cap stays active for paid calls whatever
the setting says. The default is `true`.

| Setting | Default | Scope |
| --- | --- | --- |
| `max_calls_per_minute` | 60 | Logical calls, including a call that retries |
| `max_tokens_per_hour` | 100,000 | Estimated input tokens |
| `max_cost_per_day` | 10 USD | Paid `deepseek` and `openai` calls for the daemon's local calendar day |

The daemon reserves estimated input tokens when it admits a call and keeps that estimate
after a reply. It estimates the cost of a paid call using the uncached input rate and
the configured `[ai] max_tokens` output bound. The default estimate uses 2,000 output tokens.
The daily cap counts the paid calls in the journal for the local day, so it holds across daemon
restarts and across a change between `deepseek` and `openai`. A paid call counts on the day of its
admission, also when it finishes after midnight. The daemon writes the paid ledger rows even when
`enabled = false`, so the shared cap still applies and counts the earlier spend. An optional
destination `max_cost_per_day` in USD adds a lower cap for that destination; see the
[provider egress guide](provider-egress.md#refusal-reasons). Over either cap, the daemon refuses
the call before send with `budget_exceeded` or `destination_budget_exceeded`. For a config that
selects `deepseek` or `openai`, a non-finite `max_cost_per_day` is a configuration error
(`paid_cap_required` at `rate_limiting.max_cost_per_day`). For other profiles, a non-finite
value keeps the schema `invalid_type` error (`expected number`). Mock and `local-test` calls
have no paid exposure. The `cost_per_1k_tokens` setting is accepted for config compatibility
and has no effect on provider admission.

## Request quality gate settings

`[quality_gate]` controls the pre-admission assessment of each new request revision. The default
`mode` is `hybrid`; set `enabled = false` to admit every valid request without an assessment.

| Setting | Default | Effect |
| --- | --- | --- |
| `mode` | `hybrid` | `heuristic`, `llm` or `hybrid` assessment |
| `auto_enrich` | `true` | An `enrichment`-band score may enrich the request |
| `block_unactionable` | `false` | A blocker issue or a score below `minimum` refuses the request |
| `max_clarification_rounds` | `5` | Answered rounds before a held request is exhausted |
| `thresholds.minimum` | `20` | Lower bound of the clarification band |
| `thresholds.enrichment` | `50` | Lower bound of the enrichment band |
| `thresholds.proceed` | `70` | Lower bound of the proceed band |

`heuristic` scores the request text with built-in rules and makes no assessment call. A file
named as a path such as `src/parser.go`, in backticks or as a file name such as `README.md` earns
a score bonus. `hybrid` uses that score as a floor: a score at or above `proceed` or below `minimum` keeps the heuristic result,
and a score in the remaining band is assessed by the provider. `llm` always uses the provider. The
provider call is an admitted completion classified `internal`, so it counts against the provider
spend windows in the same way as a planning call.

The assessor prompt carries the whole request and is bounded by the planning prompt bound of
256 KiB. A prompt past that bound makes no provider call. A provider refusal, a malformed response
or an oversized prompt writes a `request.quality_gate.failed` row with reason
`assessment_unavailable`. In `hybrid` mode the request continues with the heuristic result; in
`llm` mode the request is held for clarification and no run is admitted. A successful assessment
is stored in the run's `request/quality` slot.

The daemon decides one outcome for each assessed revision. The first matching row applies:

| Assessment | Outcome |
| --- | --- |
| A blocker issue, with `block_unactionable = true` | block |
| Score at or above `thresholds.proceed` | proceed |
| Score at or above `thresholds.enrichment` | enrich with `auto_enrich = true`, otherwise proceed |
| Score at or above `thresholds.minimum` | clarify |
| Score below `thresholds.minimum` | block with `block_unactionable = true`, otherwise clarify |

Proceed and enrich admit a run. Clarify holds the request, and block refuses it; neither creates a
run. The [request planning guide](request-planning.md#skipped-gates-and-refusals) lists the
journal rows of each outcome, and `exactl request clarify` answers a held request.

Enrich makes one more provider call in every mode, with the same classification and prompt bound
as the assessment. A non-empty result is stored in the run's `request/enriched` slot, and a
`request.quality.enriched` row records the SHA-256 digests of the original and the enriched text
with their byte and line counts. A refused call or an empty result admits the run without
enrichment. The original text stays authoritative, as
[planning transitions and slots](factory-model.md#planning-transitions-and-slots) describes.

## Provider selection settings

The daemon reads these variables from its startup environment:

| Variable | Effect |
| --- | --- |
| `EXA_LLM_PROVIDER` | A value that is not empty overrides `[ai] provider`. |
| `EXA_LLM_MODEL` | When set, also when empty, it overrides the configured model. |
| `MOCK_STRICT` | When set, it overrides `[ai.mock] strict`: `1` turns on mock strict mode, and any other value turns it off. |
| `EXA_CAPTURE_FIXTURES_DIR` | A value that is not empty stops the start with `capture_unsupported`. |

`[ai.mock]` configures the mock with `strategy`, `fixtures_dir`, `strict`, `delay_ms` and
`error_message`. The [mock provider guide](mock-provider.md#strategies) gives their defaults and
effects.

## Registered settings

`l1.ConfigRegistry` holds the settings that are registered once at startup. `Register` takes
one `ConfigDefinition` and rejects a duplicate key without replacing the first definition.
Each definition names its value kind, its default, its optional bounds or allowed list, its
swap class, its edition list, its approval tier and its permitted sources. A pattern key uses
`*` for one dotted segment: `paths.*` matches `paths.<name>` and `models.*.model` matches
`models.<name>.model`. `Definition` and `Resolve` resolve a concrete key through the matching
pattern definition.

`Resolve` uses the first present source that the definition permits:

1. an explicit startup override;
2. an allowlisted startup environment key;
3. an authored TOML value that the owning contract maps into the registry;
4. the registered default.

A source is consulted only when the definition permits it. An invalid value fails at the
source that supplied it and returns a `ConfigValueError` with the key and a bounded category.
An explicit null is rejected for a non-nullable definition. An unknown key returns a
`ConfigKeyNotFoundError`. `ResolveTier` returns `dangerous` for a restart-only or team-edition
setting, and the registered tier when it sets one.

### Core step execution settings

The core step execution slice reads these existing `[agents]` settings. It registers no new
configuration section or key. The slice is constructed when `[planning] image` names a
digest-pinned worker image and the worker runtime is available.

| Key | Default | Bounds | Effect in core step execution |
| --- | --- | --- | --- |
| `agents.max_iterations` | `10` | `1` to `100` | Maximum text ReAct loop iterations for one step. The value must be a whole number; a fractional value is refused with `execution_config_invalid` before the step runs. |
| `agents.timeout_sec` | `60` | `1` to `300` | Attempt timeout in seconds, rounded to milliseconds. A value whose rounded duration is outside the attempt timeout bounds (`5 s` to `600 s`) parks the run with `attempt_timeout` before an attempt starts. |

The execution task uses fixed core values that are not configurable: `max_tool_calls = 100`,
`max_file_bytes = 8 MiB`, `temperature = 0.1`, `max_tokens = 8192` and
`tool_result_history_max_chars = 4000`. There is no `[react]` section, no configurable
`max_tool_calls`, no `tools.max_file_bytes` setting, no prompt section or history token budget,
no ACI rendering or `[agents].inject_aci_docs` consumption in the core execution loop, and no
native-tools branch. The fixed file byte bound matches the existing read-tool default.

### Guardrail timeout

`l1.RegisterGuardrailScreenTimeout` registers the guardrail evaluation timeout.

| Property | Value |
| --- | --- |
| Key | `guardrail.screen_timeout_ms` |
| Default | 10000 milliseconds |
| Range | 100 to 60000 milliseconds, inclusive |
| Swap class | `restart` |
| Sources | Explicit startup override and the default |
| Environment key | None |
| TOML field | None |

`l1.ResolveGuardrailSettings` converts the resolved value to a `time.Duration`. The
persisted override store is outside Layer 1. The caller supplies explicit overrides from its
trusted startup binding.

Numeric override text accepts surrounding spaces, a leading sign, decimal digits with an
optional fraction, and an optional `e` or `E` exponent with a sign. For example, `+2500`
and `25.00e+2` both resolve to 2500 milliseconds. A decimal point requires digits on each
side. Malformed or non-finite numbers give `not_a_number`. A number below 100 or above
60000 gives `out_of_range`. A fractional result inside the range gives `not_a_number`.
The range and whole-number checks use the runtime's binary64 value. For example,
`100.00000000000000001` rounds to 100 before those checks.

## Durable overrides

Both query commands read `<root>/.exa/config.db`. The workspace root comes from the
selected startup file. The store location is fixed even when `[paths].runtime` names
another directory.

`config get` resolves any key registered in `l1.NewAdminConfigRegistry`, which holds the
kept `configurable()` settings, including a concrete key matched by a pattern definition
such as `paths.*` or `models.*.model`. It reads the last row for the key. An absent store, no
matching row or an unset row gives the registered default. The text output prints a number
in decimal form, a boolean as `true` or `false`, text as written and a string list
comma-separated. JSON carries the typed value: a number, boolean, string or string array.
An unknown key exits 3 with `config key not found`. `config set` refuses an unregistered
key. `config history` shows the raw rows newest first, including unset rows and values that
fail the get command's numeric rules. It defaults to 50 rows and accepts a limit from 1 to
1000.

`config set <key> <value>` and `config unset <key>` write overrides to
`<root>/.exa/config.db`. Both require an operator actor. Each write validates the value
against the registry inside one transaction and appends one `config_overrides` row. The CLI
stores swap class `hot` for `set` and `unset`, even for a restart-only definition. A rollback
stores the swap class of its target row. The CLI parses `<value>` as JSON first, then with the
kept JavaScript Number grammar (`Infinity`, `0x`, `0b`, `0o`, decimal and exponent forms, and
empty text as 0), then `true` or `false`, and otherwise as text. A JSON string list stores as
JSON array text. A stored override takes precedence over the startup file for its key. The
startup loaders and `config reload` read the latest row per key, skip unset rows and keys
without a registry definition, and overlay the remaining values at their dotted key paths. An
invalid registered value fails the load with its registry category. The config generation
covers the TOML bytes and the sorted applied override lines. A missing `config.db` means no
overrides, and no watcher reads the database.

Override command examples:

```sh
exactl config set guardrail.screen_timeout_ms 2500
exactl config history guardrail.screen_timeout_ms
exactl config lock add guardrail.screen_timeout_ms --reason managed
exactl config lock remove guardrail.screen_timeout_ms
exactl config rollback guardrail.screen_timeout_ms 1
exactl config block add "ai.*" --reason managed
exactl config block remove "ai.*"
```

`--expected-head <id>` compares the key's latest history ID inside the write transaction
and refuses a mismatch with `config store error: config_head_moved`. `--dry-run` runs the
same validation and writes no store row, journal row or reload. A committed write appends a
`config.updated` journal row with the key, source, swap class and history ID, but no value.
After the commit the command asks a running daemon to reload through
`daemonhost.Client.ConfigReload`. An absent daemon leaves the write committed.

The writer enforces the kept limits: 10 CLI writes inside 5 seconds give `rate_limited`,
the override table accepts up to 1,000,000 rows and logs a warning at 100,000 rows. An
unset row is exempt from the row limit so an operator can recover a full store. Only
`leaf.ActorTypeUser` may write; every other actor gives `config store error: actor_refused`.
An unknown key gives `config key not found`, an invalid value gives
`config value error: <category>`, and a malformed command line exits 2.

`config history <key>` lists the append-only rows newest first, 50 by default and up to
1,000. `config rollback <key> <id>` appends a new row with the value and swap class of
history row `id`; it never rewrites old rows, and it refuses an id of another key with
`config key not found`. A rollback to a non-null value counts toward the hard limit and
journals `config.rolled_back` with the key, target id, source and swap class, but no value.

Each `config set`, `config unset` and `config rollback` appends a `_checksum` row with
source `integrity`; `config compact` does not append one. The checksum is SHA-256 over the
sorted effective non-null overrides as `key||value` lines, and it excludes `_checksum`
itself. Reads compare the stored checksum with a fresh compute. On daemon startup and
`config reload`, a missing or unset `_checksum` row is seeded with the current computed
checksum, and the outcome is journaled as `config.integrity_verified` or
`config.integrity_mismatch`. A mismatch is reported and never repairs the store.

`config compact` deletes superseded rows and keeps the newest row of every key, so every
effective value and the history row the current value comes from stay intact. It reports
the number of removed rows. `config compact --recover` is the explicit recovery path for
a store with unreadable override rows: it rebuilds `config_overrides` from the readable
history rows in one transaction, drops unreadable rows, keeps the newest readable row per
key, regenerates the checksum and commits only after the rebuilt snapshot verifies. A
failed recovery leaves the existing rows unchanged. An unreadable database reports
`config store error: recovery_refused` and keeps its bytes.

Only `leaf.ActorTypeUser` may run a config write at the writer boundary. Every other
`leaf.ActorType` (`leaf.ActorTypeService`, `leaf.ActorTypeMcpClient`, `leaf.ActorTypeSystem`
and `leaf.ActorTypeAgent`) gives `config store error: actor_refused`.

`config lock add <key> [--reason <text>]` stores or refreshes a key lock in
`config_locked_keys` with `locked_by` `cli`. `config lock remove <key>` deletes the lock,
and `config lock list` shows Key, Locked by and Reason newest lock first. A locked key
refuses `set`, `unset` and `rollback` with `config store error: key_locked`; the refusal
leaves the head and effective value unchanged. A committed lock journals
`config.key_locked` with the key, locked by and reason, and an unlock journals
`config.key_unlocked` with the key and locked by.

`config block add <pattern> [--reason <text>]` stores one global block pattern in
`config_mcp_blocklist`; a duplicate pattern is ignored. `config block remove <pattern>`
deletes the global pattern, and `config block list` shows Pattern, Reason and Created
newest first. Patterns use one `*` wildcard: a prefix before `*` and a suffix after it
must both match, and a pattern without `*` matches only an equal key. A matching block
refuses `set`, `unset` and `rollback` for the operator principal with
`config store error: path_blocked` and leaves the head and effective value unchanged. A
block change journals `config.block.changed` with the action, pattern and optional reason.

The commands open an existing database read-only and require the UTF-8 configuration
schema. They check the filesystem entry types, row field types, and the 16 MiB per-query
text limit before rendering a result. The byte limit includes text after an embedded NUL.
A hot rollback journal is refused. When the database uses WAL, SQLite may create or
update its bookkeeping files. Reads leave the committed rows, main database and
existing WAL frames unchanged.

The error line contains a category. The prefix identifies startup (`config error`),
store access (`config store error`) or numeric resolution (`config value error`). The store
defines these refusal kinds: `not_found`, `not_regular`, `symlink`, `open_failed`,
`not_config_store`, `schema_refused`, `invalid_row`, `result_too_large`, `canceled`,
`deadline_exceeded`, `busy`, `actor_refused`, `unknown_key`, `invalid_value`,
`config_head_moved`, `rate_limited`, `history_not_found`, `recovery_refused`, `key_locked`
and `path_blocked`. The CLI prints `config store error: <kind>` for most kinds, `config key
not found` for `unknown_key` and `history_not_found`, and `config value error: <category>`
for `invalid_value`.

## Startup records

`l1.ActivateStartupConfig` loads one file and reports the outcome through a `ConfigLifecycle`.
`l1.SlogConfigLifecycle` writes the two records. Both records carry the trace ID, the source
category and a generation. A failure also carries a bounded category. A failure generation is
`unavailable`.

| Record | Level | Fields |
| --- | --- | --- |
| `config.loaded` | info | `trace_id`, `source`, `generation` |
| `config.load_failed` | warn | `trace_id`, `source`, `generation`, `category` |

The records hold no authored value, no environment value and no host path. The failure
category is the single schema issue code when there is one, a `read_` prefix plus the read
category, `invalid_config` for several issues, `canceled`, `deadline_exceeded` or `unknown`.

## Cost report

`exactl cost report` prints one table row per `llm.usage` journal row and reads the
trace's `provider.call.settled` rows for the paid outcome. The report resolves the
workspace root from the startup file and reads `<workspace>/<paths.runtime>/journal.db`
through the read-only journal query store. Use `--config <path>` to select the startup
file.

```sh
exactl cost report
exactl cost report --trace trace-1 --portal demo --model mock-1 --since 2026-01-01
exactl cost report --group-by model
```

The options are `--trace <id>`, `--portal <alias>`, `--since <date>`, `--model <model>`
and `--group-by model|portal|service`. The report joins usage rows and settlement rows by
trace and provider service. The portal is the trace's `request.portal.bound` alias. The
service is the provider actor of the rows. `llm.usage.cost_usd` is the authoritative
cost: a nil cost or an `unknown` settled outcome reports `unknown`, a `released` outcome
reports zero, and a missing provider, model or portal reports `unknown`, never zero.

The record table columns are Timestamp, Trace, Portal, Provider/Model, Service,
Tokens (P/C/T), Cache (Read/Create), Cost (USD) and Source. Cost values print with six
decimals, such as `$0.012000`, or `unknown`. Source is `estimate` for a priced usage row,
`released` for a released settlement and `unknown` for an unpriced row. The total lines
show `Total Cost:`, `Total Tokens:` and, when cache tokens exist, `Total Cache Tokens:`.
An unknown total prints `unknown (known subtotal $...)`.

`--group-by model|portal|service` prints Group, Calls, Prompt, Completion, Cache Read,
Cache Create, Cost (USD), Unpriced and Share by source. A group with an unpriced call
reports `unknown` cost and counts that call in Unpriced. Share by source lists each cost
source share in percent with one decimal place.

Example record report:

```text
Timestamp                 Trace    Portal  Provider/Model  Service  Tokens (P/C/T)  Cache (Read/Create)  Cost (USD)  Source
2026-01-01T00:00:00.000Z  trace-1  demo    mock/mock-1     mock     1000/500/1500   -/-                  $0.012000   estimate
Total Cost:    $0.012000
Total Tokens:  1500 (Prompt: 1000, Completion: 500)
```

## Scoped TOML writes

`l1.EnsureConfigFile` writes the bootstrap file only when the file is absent. An existing
file is decoded and never replaced. A second call changes nothing. The bootstrap bytes are
exactly:

```text
[system]
root = "."
version = "1.0.0"
log_level = "info"
```

`l1.UpdatePortalConfig` appends one `[[portals]]` entry and replaces the file atomically.
It decodes the old and the new document before the replacement and preserves every unrelated
field. The `created` value is the caller's UTC time with milliseconds. An invalid document,
an unsafe field or a write fault returns an error and leaves the old file in place.

An alias or path that would break out of a TOML basic string is rejected. That covers a
quote, a backslash and a control character. Both writes take a `ConfigFileStore`, which the
platform implements over a granted root. Layer 1 opens no file and holds no host path.

## Portal context cards

`l1.WriteContextCard` renders one card from the trusted portal lifecycle input: the portal ID,
the alias, the portal path and the technology stack. It does not use prompt context as input.
The host supplies a `ContextCardBinding` with the tenant, the portal ID, an authoritative alias
snapshot and a card access. The access updates one slot under the host lock and an atomic
replace.

The pinned sanitizer replaces every character outside `A-Z`, `a-z`, `0-9`, `_` and `-` with
`_`. The card lives at `<memory>/Projects/<safe-alias>/portal.md`. Before the write, an alias
that normalizes to the same directory as another portal, including a case-fold match, is
refused. A control character in the alias, path or stack is refused.

An existing card keeps the text after `## User Notes`. A new card uses the pinned placeholder.
The rendered bytes are the title, the path line, the stack line, the notes heading and the
notes. A failed read, render or replace leaves the old card in place.

After a successful replace the host observer records `context_card.created` or
`context_card.updated` at info level with the trace ID, the portal ID and the outcome. The
record holds no path, notes, alias or technology-stack value.

## Planning image

`[planning] image` is a digest-pinned OCI reference for the planning worker. It is required for
request planning. Without it the daemon reports `request_planning = "unavailable"` and skips
detected requests with `planning_unavailable`; an unpinned value stops startup with
`plan_image_invalid`. Request content never selects the image. The planning prompt budget comes
from `[budget_enforcement]` and the `[budget]` cost target; see [request planning](request-planning.md).

```toml
[planning]
image = "registry.example/planner@sha256:<digest>"
```

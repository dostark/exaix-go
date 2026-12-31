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

## Workspace paths

`[paths]` holds the workspace-relative directories. `paths.runtime` defaults to `.exa` and holds
the daemon journal, lock, socket and runtime state; see [the daemon guide](daemon.md#runtime-directory-and-files)
for its ownership, mode and symlink rules. `paths.deps` names the directory that holds one retained
dependency cache per run and defaults to `.exa-deps`. The value must be a clean relative path
outside `paths.runtime` and `.exa`. Decode rejects an empty or `.` value, an absolute path, a path
that is not clean, traversal segments, control characters, a backslash, a colon, any `.exa` or
`daemon.sock` segment, and a value equal to, inside or an ancestor of `paths.runtime`. The daemon
creates `<root>/<paths.deps>/<run-id>` with mode `0700`, refuses a symlink or non-directory, and
mounts it read-only as `/deps` in command containers and Pass-1 validation containers. It keeps
the cache for the run and does not remove it at validation release.
[Attempt isolation](attempt-isolation.md#dependency-prefetch-and-retained-cache) owns the
prefetch and cache rules.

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

The daemon snapshots a fixed environment variable for each compatible profile at startup. A
credential must contain 1 to 4,096 visible ASCII bytes without whitespace. When
`DEEPSEEK_API_KEY` or `OPENAI_API_KEY` is absent or empty in the startup environment on Linux,
the broker queries the Secret Service default collection over the boot-snapshotted
`DBUS_SESSION_BUS_ADDRESS` (`unix:path=` absolute socket only, 5 s total timeout) for
`service=exaix` and `username=<variable>`. Locked collections, locked items, duplicate items
and missing bus endpoints fail closed as `credential_unavailable` without prompting or
unlocking. `local-test` reads `EXA_COMPAT_TEST_API_KEY` from the startup environment only.
An `openrouter` route reads the variable named by `[ai_openrouter].api_key_env` (default
`OPENROUTER_API_KEY`). That name must match `^[A-Z][A-Z0-9_]*$`; the daemon snapshots it from
the startup environment and uses it as the Secret Service username with service `exaix`.
A value set after start has no effect.

| Profile | Destination | Environment variable |
| --- | --- | --- |
| `local-test` | Explicitly opted-in HTTP at `127.0.0.1` | `EXA_COMPAT_TEST_API_KEY` |
| `deepseek` | `https://api.deepseek.com` | `DEEPSEEK_API_KEY` |
| `openai` | `https://api.openai.com` | `OPENAI_API_KEY` |
| `openrouter` | `https://openrouter.ai` | `[ai_openrouter].api_key_env`, default `OPENROUTER_API_KEY` |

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
`retry_after_max_ms`) with optional `[ai_retry.providers.openai-chat]` and
`[ai_retry.providers.openrouter]` overrides. Total attempts default to 3 with a 1,000 ms backoff
base; `max_attempts = 1` disables retries. The global `max_attempts` limits all physical sends of
one call; a provider override limits only that provider and never raises the global limit. A
compatible `openai-chat` route retries only HTTP `429` and confirmed pre-send connection setup
failures with reason `provider_error`, and each retry journals a new `broker.egress.allowed` ordinal
before sending. An OpenRouter route also retries HTTP `503` routing refusals; neither route retries
HTTP `408` or another `5xx`. A failure after a request write may have begun with no valid answer
stops with `outcome_unknown`. Each send uses the smallest positive timeout among
`ai_retry.timeout_per_request_ms`, `[ai_timeout]` (`providers.openai-chat` or `default_ms`),
`[ai].timeout_ms` (capped at 300,000 ms) and the remaining attempt budget. A
`[models.<name>].timeout_ms` of the route target takes the place of `[ai].timeout_ms` in this rule,
so it can be larger than `[ai].timeout_ms` but never raises the other limits. A long `Retry-After`
wait or a slow connection setup can end the retries of a route early when a [fallback
hop](provider-egress.md#fallback-rules) can take the call. For an OpenRouter target, timeout
precedence is the route target `timeout_ms`, then `[ai].timeout_ms`, then `[ai_timeout.providers]
openrouter`, then 60,000 ms. The [provider egress
guide](provider-egress.md#retries-and-unknown-outcomes) lists the full status mapping.

### Completion rate limits

`[rate_limiting]` applies to remote and mock completions. Set `enabled = false` to
disable the minute and hour windows. The daily paid cap stays active for paid calls whatever
the setting says. The default is `true`.

| Setting | Default | Scope |
| --- | --- | --- |
| `max_calls_per_minute` | 60 | Logical calls, including a call that retries |
| `max_tokens_per_hour` | 100,000 | Estimated input tokens |
| `max_cost_per_day` | 10 USD | Paid `deepseek`, `openai` and `openrouter` calls for the daemon's local calendar day |

The daemon reserves estimated input tokens when it admits a call and keeps that estimate
after a reply. It estimates the cost of a paid call from the measured input tokens and the
route target `max_tokens` (`[models.<name>] max_tokens` or `[ai] max_tokens`), or 2,000 output
tokens by default. A compatible `deepseek` or `openai` call uses the built-in per-model rates.
An OpenRouter call uses the static capability table price; a model or price absent from the
table refuses the paid call with `pricing_unavailable` before any permit. A Claude 4.7 or later
OpenRouter model multiplies the input token estimate by 1.3, rounded up, before the price
calculation.

The daily cap counts the paid calls in the journal for the local day, so it holds across
daemon restarts and across a change among `deepseek`, `openai` and `openrouter`. A paid call
counts on the day of its admission, also when it finishes after midnight. The daemon writes
the paid ledger rows even when `enabled = false`, so the shared cap still applies and counts
the earlier spend. An optional destination `max_cost_per_day` in USD adds a lower cap for
that destination; see the [provider egress guide](provider-egress.md#refusal-reasons). Over
either cap, the daemon refuses the call before send with `budget_exceeded` or
`destination_budget_exceeded`. For a config that selects `deepseek` or `openai`, a non-finite
`max_cost_per_day` is a configuration error (`paid_cap_required` at
`rate_limiting.max_cost_per_day`). For other profiles, a non-finite value keeps the schema
`invalid_type` error (`expected number`). Mock and `local-test` calls have no paid exposure.
The `cost_per_1k_tokens` setting is accepted for config compatibility and has no effect on
provider admission.

Admission holds one mutex for the daemon. Concurrent calls on any routes, including fallback
hops, check the journaled local-day charged totals, the open estimates of running calls, the
global cap and the optional destination cap under that lock, then reserve their estimate. The
global cap counts the open estimate of each running call. A destination cap counts only the running
calls to that destination, and each running call that has no known destination. An
estimate that reaches the cap exactly is admitted; one above it is refused with
`budget_exceeded` or `destination_budget_exceeded` before any egress permit. A confirmed
pre-send failure frees its reservation at once; a charged or unknown outcome keeps it.

The first paid `broker.egress.allowed` permit of each reservation records `call_id`,
`budget_day`, `destination_id`, `billing = paid`, `profile` and `estimate_nusd`; later or
retry permits of the same reservation carry only `call_id`. The terminal batch writes one
`provider.call.settled` row with `outcome` and `cost_nusd`. A `charged` row adds `reserved_nusd`,
and `cost_source` and `cost_status` when they have a value. A `released` row has none of these
three fields:

- `released` with `cost_nusd: 0` applies only to a confirmed pre-send failure, including
  cancellation before send. An initial permit or audit failure before any send releases the
  in-memory reservation and writes no permit or settlement row.
- `charged` applies to a completed call, a post-send rejection and an `outcome_unknown`
  result. A completed call with an exact cost settles `cost_usd`. A post-send failure, an
  unknown outcome or an own-key (BYOK) receipt settles the reserved upper bound, with
  `cost_status` set to `unknown` or `partial` and `cost_source` set to `unknown` or `partial`.
  On OpenRouter, a paid reply with no reported cost and absent, null or all-zero usage charges
  the reserved upper bound with `cost_source: estimated` and delivers the reply. On a priced
  compatible route, only explicit all-zero token counts take that `estimated` settlement; a
  reply with absent or null usage fails `response_invalid`, is not delivered, and settles
  `charged` at the reserved upper bound with `cost_status: unknown` and `cost_source: unknown`.
- `cost_source` values are `provider_reported`, `partial`, `estimated` and `unknown`. A
  malformed, negative or overflowing settlement row, a duplicate settlement row, or a paid
  permit without a settlement row refuses capped paid calls with `pricing_unavailable` until
  the next local day. A restart folds the journal rows, so a charged or partial reservation
  stays charged and an unresolved one still blocks. An OpenRouter wire reply with an invalid
  `usage.cost`, `cost_details.upstream_inference_cost` or `cache_discount` fails
  `response_invalid`; it is not delivered, does not retry or fall back, and settles charged at
  the reserved bound with `cost_status: unknown` and `cost_source: unknown`. A reported-cost
  record with an invalid value that reaches settlement maps to `cost_source: unknown` and
  fails a capped call with `pricing_unavailable` after the rows are recorded.
- A corrupt permit row can refuse capped paid calls with `pricing_unavailable` on its own local
  day and on the next one. After an upgrade, a charged row from an earlier version can have no
  `reserved_nusd`, and it can refuse them until the next local day.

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

### Models, default_model and fallback

`[agents].default_model` names the active model or chain and defaults to `default`. The value
must be a built-in target, a `[models]` entry or a `[provider_strategy.fallback_chains]` key.
An unknown value fails configuration validation with
`default_model "<name>" not found in models or fallback_chains`.

`[models.<name>]` defines a named route target:

- `provider` (required): a provider type such as `openai-chat`, `openrouter` or `mock`.
- `model`: the model identifier. It is required unless `provider = "openai-chat"`.
- `timeout_ms`, `max_tokens`, `temperature` and `base_url`: optional target overrides.
- `[models.<name>.compatible]`: a compatible profile table, for example `profile = "deepseek"`
  or `profile = "openai"`.

`[provider_strategy]` holds the route and fallback settings:

| Setting | Default | Behavior |
| --- | --- | --- |
| `fallback_enabled` | `true` | When true and `fallback_chains[default_model]` exists, the chain is the active route plan. |
| `fallback_chains` | built-in `balanced`, `fast` and `local_first` names | Map of chain name to ordered target names. Targets are `[models]` entries, other chain names or built-in targets (`openrouter`, `mock`, `default`, `ollama`, `anthropic`, `openai`, `google`, `vertex-ai`). Blank, duplicate, cyclic, unknown or over-16-flattened-hop chains fail configuration validation with `fallback_chain_invalid` or `unknown fallback target`. |
| `health_check_enabled` | `true` | Accepted and validated only. It has no effect on fallback admission: both values run the same local route, destination, capability and price checks before a hop, with no probe request or network health call. |

The daemon resolves one route plan at startup. When `EXA_LLM_PROVIDER` or `EXA_LLM_MODEL` is
set, the selection uses one overridden route and bypasses chains. Otherwise, when
`fallback_enabled = true` and `[provider_strategy.fallback_chains][default_model]` exists, the
chain is active: ported chain targets `openai-chat` and `openrouter` can serve fallback calls;
built-in unported targets (`ollama`, `anthropic`, `openai`, `google`, `vertex-ai`) and a
chain target whose provider is `mock`, including built-in `mock` and built-in `default` when
it resolves to the mock, skip with `fallback_unsupported` and issue zero hop permits; a chain
target that names a `[models]` entry resolves that entry, and a missing target fails
configuration validation. The `mock` provider remains available as the selected primary
route. Without an active chain, the daemon resolves `[models][default_model]`, then
`[models]["default"]`, then `[ai]`, then the mock.

A fallback runs after a fallback-eligible failure: a confirmed pre-send failure without
cancellation, a plain HTTP `429`, or an HTTP `503` routing refusal. A connection setup that fails or
times out is a pre-send failure. The failed route first uses its retries within its share of the
attempt budget. A fallback also runs when the daemon refuses the primary before a send because of a
`429` cooldown, or because counted failures opened its circuit. A circuit that an auth or billing
error opened refuses with `circuit_open` and no fallback. Open-at-once statuses, `408`, other `5xx`,
moderation, cancellation, unknown outcomes, invalid or too-large responses and delivered output
never fall back. Planning tool rounds and portal content never fall back. Each hop applies one
admission order: restriction, target support, OpenRouter privacy pins, destination, `allow_net`,
purpose and ceiling, credential availability, circuit, then token and paid budget. One attempt
budget, the global `ai_retry.max_attempts`, covers retries and hops. The primary route leaves the
last send to the chain when a chain is active, a route follows the primary, the failure can start a
fallback and the call has no route restriction. The default of 3 then gives two primary sends and
one fallback send, and `max_attempts = 1` gives no fallback after a primary send. Otherwise the
primary keeps all sends. When a hop can take the call, the primary also leaves up to half of the
attempt time to it: a long `Retry-After` wait or a slow connection setup then ends the primary's
retries early. A primary that is refused before a send uses no send, so the hops share the full
budget. A skipped hop consumes no permit ordinal or attempt. The [provider egress
guide](provider-egress.md#fallback-rules) lists every skip reason, row and log field.

### OpenRouter options

An `openrouter` route uses the default model `openai/gpt-4o-mini`, the pinned origin
`https://openrouter.ai`, the path `/api/v1/chat/completions`, a 60,000 ms timeout, 3 attempts
with a 1,000 ms backoff base and an 8,388,608 byte response cap. `[ai_retry.providers.openrouter]`
overrides attempts and backoff within the global `ai_retry.max_attempts`. Timeout precedence is the target `timeout_ms`,
`[ai].timeout_ms`, `[ai_timeout.providers] openrouter`, then 60,000 ms. The [provider egress
guide](provider-egress.md#openrouter-route-and-fallback) gives the request headers, privacy
pins, static capability table and refusal rules.

| Key | Default | Rule |
| --- | --- | --- |
| `api_key_env` | `OPENROUTER_API_KEY` | Must match `^[A-Z][A-Z0-9_]*$`; snapshotted at startup and used as the keychain username. |
| `site_name` | `Exaix` | Non-empty UTF-8 without control characters; sent as `X-Title`. |
| `site_url` | `https://exaix.dev` | A valid URL; sent as `HTTP-Referer`. |
| `cache_control` | `true` | Adds an explicit cache breakpoint to the leading prompt for listed models. |
| `routing.zdr` | absent | Boolean; forced `true` at `restricted` and `confidential`. |
| `routing.data_collection` | absent | `allow` or `deny`; forced `deny` at `restricted` and `confidential`. |
| `routing.provider.order`, `only`, `ignore` | absent | Non-blank string lists. A managed fallback hop needs singleton `only` and `order` naming the same provider and an empty `ignore`. |
| `routing.provider.sort` | absent | `throughput`, `latency` or `cost`. |
| `routing.provider.require_parameters` | `true` when routed | Boolean; operator value wins. |
| `routing.provider.allow_fallbacks` | absent | Boolean; forced `false` at `restricted` and `confidential`, and on every managed fallback hop. |
| `routing.provider.quantizations` | absent | `int4`, `int8`, `fp4`, `mxfp4`, `nvfp4`, `fp6`, `fp8`, `mxfp8`, `fp16`, `bf16`, `fp32` or `unknown`. |
| `routing.provider.max_price.prompt`, `completion`, `request`, `image` | absent | Non-negative numbers. |

`routing.models` is refused at configuration decode: the issue is at
`ai_openrouter.routing.models` with message `openrouter_routing_models_unsupported`.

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

Step execution runs when `[planning] image` names a digest-pinned worker image and the worker
runtime is available. It supports the `mock` and `openai-chat` providers. With another primary
provider, such as `openrouter`, the daemon starts and plans, logs `daemon.execution.unavailable`
with the provider and runs no approved step. An execution round carries portal content, so it never
falls back to another route.

A changed value applies to the next step attempt after a [reload](#durable-overrides). `[ai]`,
`[budget]` and `[budget_enforcement]` need a daemon restart.

| Key | Default | Bounds | Effect in step execution |
| --- | --- | --- | --- |
| `agents.max_iterations` | `10` | `1` to `100` | Maximum model turns of one step. A fractional value parks the run with `execution_config_invalid` before the step runs. |
| `agents.timeout_sec` | `60` | `1` to `300` | Attempt timeout in seconds. A value below `5` parks the run with `attempt_timeout` before an attempt starts. |
| `agents.inject_aci_docs` | `false` | boolean | Adds guidance for each offered execution tool, including `run_command` when enabled, to the prompt. |
| `agents.aci_doc_prompt_max_chars` | `12000` | `1000` to `50000` | Maximum characters of that guidance. Guidance for one tool that does not fit is left out whole. |
| `react.temperature` | `0.1` | `0` to `2` | Temperature of each model turn. |
| `react.max_tokens` | `8192` | `100` to `100000`, integer | Maximum response tokens of each model turn. |
| `react.tool_result_history_max_chars` | `4000` | `200` to `100000`, integer | Maximum characters of one tool result in the prompt history of text mode. A longer result keeps its start and ends with `...`. |
| `tools.max_file_bytes` | `4194304` | `1024` to `33554432`, integer | Maximum file size for `read_file`, `write_file`, `patch_file` and `copy_file`. `search_text` skips a larger file. `move_file` has no size limit. |
| `tools.grep_search.max_results` | `50` | `1` to `200` in execution | Maximum matches of one `search_text` call. A value outside the bounds uses `50`. |
| `tools.grep_search.exclude_dirs` | `[".git", "node_modules", "dist", "coverage"]` | list of names | Directories that `search_text` does not search, in planning and in execution. An empty list excludes no other directory. The search never reads `.git`, also when the list does not have it. The [other planning tools](request-planning.md#planning-read-tools) do not use this list, and they also refuse `.git`. |
| `budget.cost_target_tokens_per_request` | none | `5043` or more, integer | Lowers the prompt budget below the context window of 128000 tokens. See [prompt budgets](attempt-isolation.md#prompt-budgets-and-skills). |

The limit of 100 tool calls for one step is fixed.

```toml
[react]
temperature = 0.2
max_tokens = 4096
tool_result_history_max_chars = 8000

[tools]
max_file_bytes = 8388608

[tools.grep_search]
max_results = 100
```

- `[react]` refuses an unknown key.
- Keep `react.max_tokens` and `react.temperature` at or below `[ai].max_tokens` and
  `[ai].temperature`. A higher value stops the first model turn with `scope_denied`.
- The complete history also has a bound from the prompt budget, 23040 characters by default. The
  oldest entries go first. When the newest entry alone is over this bound, it keeps only its end.
- Set the `[agents]` keys in the startup file. The registry has `agent.max_iterations`,
  `agent.inject_aci_docs` and `agent.aci_doc_prompt_max_chars`, but `config set` of these keys does
  not change step execution.
- One reply to the worker has at most 1 MiB. A larger model reply gives the worker
  `response_too_large`, and the run parks with `attempt_failed`. The provider call is already paid.
  Divide the step or decrease `react.max_tokens`. A higher `max_response_bytes` does not help.

#### Native tool settings

By default the model writes its tool calls as text. To use the tool calls of the provider:

```toml
[execution]
native_tools_enabled = true

[tools]
max_calls_per_turn = 4
```

This setting works with the `mock` and `openai-chat` providers. Set it in the startup file, because
`config set` does not know this key. [Native tool turns](attempt-isolation.md#native-tool-turns)
explains the behavior. These settings limit a native turn:

| Key | Default | Bounds | Effect |
| --- | --- | --- | --- |
| `tools.parallel_calls` | `auto` | `auto`, `off` | `off` runs one call for each turn. |
| `tools.max_calls_per_turn` | `4` | `1` to `20`, integer | Calls that run in one turn. The other calls of the reply are skipped, and the model gets an error for each. |
| `tools.max_response_calls` | `64` | `1` to `128`, integer | Calls in one reply. A reply with more is refused. The value must be at least `tools.max_calls_per_turn` and at least `planning.max_tool_calls_per_round` (default `3`). A lower value [stops the next start](#repair-a-refused-override). |
| `tools.max_call_argument_bytes` | `65536` | `1024` to `1048576`, integer | Size of the arguments of one call. The size counts JSON text without HTML escapes, also in planning. |
| `tools.max_round_replay_bytes` | `1048576` | `16384` to `16777216`, integer | Size of one completed round with its results. |
| `tools.max_result_tokens` | `2048` | `128` to `16384`, integer | Tokens of one tool result. A longer result is cut and ends with ` [truncated]`. |

#### Run command settings

The optional `run_command` execution tool runs one allowlisted command in a separate offline
command container. It is execution-time only and is offered only when all of these hold:

- `[tools.run_command] enabled = true`;
- the Blueprint `permitted_tools` names `run_command`;
- `image` is a digest-pinned reference (`<repo>@sha256:<64 lowercase hex>`);
- the daemon has a command runner and a rootless Podman backend.

When the offer is withheld, the daemon logs `run_command.offer_withheld` with the reason
`disabled`, `not_permitted`, `toolchain_unconfigured` or `runtime_unavailable`. Plan approval
and stored plans validate the ten file tools only; `run_command` is never a plan action. Set
these keys in the startup file because `config set` does not register them.

| Key | Default | Bounds | Effect |
| --- | --- | --- | --- |
| `enabled` | `false` | boolean | Offers `run_command` to an execute-step task when the Blueprint permits it. |
| `image` | none | digest-pinned image reference, at most 255 bytes | Toolchain image of the command container. A missing image or a tag-only reference is refused with `tag_only_image_refused` when `enabled = true` or `image` is set. |
| `timeout_ms` | `120000` | `1000` to `1800000`, integer | Command timeout. |
| `stall_timeout_ms` | `30000` | `1000` to `1800000`, integer | Output-stall watchdog. No output for this interval cancels the command process group. |
| `max_output_bytes` | `1048576` | `4096` to `16777216`, integer | Output bound. Command containers keep at most a 48 KiB head-and-tail excerpt of each stream. |
| `memory_limit` | `"2g"` | size from `1m` to `32g` | Container memory and swap limit. |
| `cpu_limit` | `"2.0"` | decimal above `0` to `64` | Container CPU limit. |
| `pids_limit` | `64` | `1` to `1024`, integer | Container process limit. |
| `tmpfs_limit` | `"256m"` | size from `1m` to `4g` | Bounded exec-capable `/tmp` tmpfs. |
| `work_disk_limit` | `"1g"` | size from `1m` to `16g` | Host-side byte cap for `/work` after the command exits. |

A size uses digits and a `k`, `m` or `g` suffix. Values such as `0m`, `1.5g`, `1t` or `01m`
are refused.

```toml
[tools.run_command]
enabled = true
image = "docker.io/library/golang@sha256:<64 lowercase hex>"
timeout_ms = 120000
stall_timeout_ms = 30000
max_output_bytes = 1048576
memory_limit = "2g"
cpu_limit = "2.0"
pids_limit = 64
tmpfs_limit = "256m"
work_disk_limit = "1g"
```

[Attempt isolation](attempt-isolation.md#command-containers) lists the container flags, mounts,
environment and command policy. [Factory model](factory-model.md#run-command-and-dependency-approval)
lists the offer, approval and park rules. The Pass-1 repair loop is fixed at three iterations and
has no configuration key. A fourth failed validation parks the run with `fix_limit`.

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

`config get` resolves any key registered in `l1.NewAdminConfigRegistryWithGoOnly`, which holds the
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
invalid registered value fails the load with its registry category; see
[Repair a refused override](#repair-a-refused-override). The config generation
covers the TOML bytes and the sorted applied override lines. A missing `config.db` means no
overrides, and no watcher reads the database.

Override command examples:

```sh
exactl config get react.max_tokens
exactl config set react.max_tokens 4096
exactl config unset react.max_tokens
exactl config set tools.max_file_bytes 8388608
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

### Repair a refused override

`config set` refuses a value that is not valid, for example `100.5` for `react.max_tokens`. A value
that is already in `config.db` can still be refused at the start, for example after an upgrade. The
daemon then does not start. Its standard error names each refused key, without the value:

```text
daemon error: not_a_number
invalid config value for react.max_tokens: not_a_number
invalid config value for tools.max_file_bytes: out_of_range
```

Remove each named override, then start the daemon again:

```sh
exactl config unset react.max_tokens
exactl config unset tools.max_file_bytes
```

`config set` checks one key only. It accepts some values that the complete configuration refuses. The
start then prints only a category, for example `daemon error: custom`, and names no key:

| Category | Check |
| --- | --- |
| `custom` | A rule between two keys, or a retired value, from the list below |
| `invalid_type` | A fraction in an integer setting, for example `128.5` for `tools.max_result_tokens`, or `models.<name>.model` for a model that the startup file does not define |
| `invalid_config` | More than one of these problems |
| Any other category | One key has a value that its setting does not accept |

The rules that give `custom` for a registered key are:

- `tools.max_response_calls` is at least `tools.max_calls_per_turn` and at least
  `planning.max_tool_calls_per_round`.
- `dogfood.context.output_reserve_tokens` is less than `dogfood.context.max_input_tokens`.
- `dogfood.context.portal_tokens` plus `dogfood.context.memory_tokens` is at most
  `dogfood.context.max_input_tokens`.
- `paths.flows` is not `Flows`.

To find the key:

1. Run `exactl config check-file <path>` on the startup file. It names the path of a problem in that
   file, but it can report only a part of the problems. Run it again after each repair, until the file
   is valid. It does not read the overrides.
1. List the changed keys, newest first. The `target` of each row is the key:

   ```sh
   exactl log list --db ./.exa/journal.db --filter action_type=config.updated -o json
   ```

1. Run `exactl config history <key>` to see the stored values of a key. Remove the wrong value with
   `exactl config unset <key>`, or set a correct one.

When the daemon runs, `config set` of such a value exits 1 with `config_reload_failed`, but the value
stays stored. The daemon keeps its old settings. `exactl daemon status` and `exactl daemon stop` then
refuse with `config error: custom` until you repair the override.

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
cost: a nil cost reports `unknown`, a `released` outcome reports zero, and a missing
provider, model or portal reports `unknown`, never zero.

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

The journal rows carry the cost attribution separately from the report label. `llm.usage`
has optional `cost_source`, `reported_credits_usd`, `upstream_inference_cost_usd`,
`cache_discount_usd`, `estimated_usd` and `delta_usd`; `llm.call.completed` adds optional
`cost_source`, `cost_status` and `reserved_nusd`; a `charged` `provider.call.settled` row can carry
`cost_source` and `cost_status`, and carries `reserved_nusd`, beside `outcome` and `cost_nusd`. A
`released` row carries only `outcome` and `cost_nusd: 0` of these fields. `cost_source`
is `provider_reported`, `partial`, `estimated` or `unknown`, and `cost_status` is `partial` or
`unknown` when not exact. The report still prints its Source column as `estimate`, `released`
or `unknown` because it folds `llm.usage.cost_usd` with the settlement outcome: `estimate`
means a priced usage row, `released` means a zero-cost release and `unknown` means no usable
cost.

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

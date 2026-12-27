# Provider egress

The `complete` attempt task gets one model completion for a prompt from the operator. The worker
runs in a container with no network. It asks the daemon for the completion over its own worker
socket. The daemon authorizes the destination, journals the decision, reads the provider key and
sends the request. The worker never holds the key and never opens a network connection.

This guide shows how to set up the local fixture and a remote provider, which limits apply, and
how to follow and repair a completion. [Configuration](config.md#provider-egress-settings) gives
every setting. [Attempt isolation](attempt-isolation.md#completion) gives the command flags and
result fields.

## Before you start

- Use Linux with rootless Podman. The daemon refuses worker runs on other hosts.
- Build `exaix` and `exactl` with `CGO_ENABLED=0`, as [Attempt isolation](attempt-isolation.md#running-an-attempt) shows.
- Pre-load a digest-pinned image. The worker runs with `--pull=never`.
- Start the daemon from the environment that holds the provider key, or store the key in the
  Secret Service. The daemon reads its environment once, at startup.

`exactl daemon status` shows `provider_egress=brokered` when the worker runtime and a qualified
provider policy are active. Any other value means that no completion can start. See
[Profile and capability posture](daemon.md#profile-and-capability-posture).

## Default posture

Provider egress is closed until you open it.

- The destination registry is empty. A completion without a matching entry fails with
  `destination_unregistered` and sends nothing.
- `system.allow_net` is empty. A destination must also match one entry of this list.
- The only purpose is `generation`. Each destination accepts data up to its
  `max_classification`. A `Sandboxed` attempt sends `internal` data.
- The `self-hosted` profile is refused with `profile_unsupported`.
- The transport uses no proxy and refuses every redirect.
- Public profiles connect only to a public address of the profile's own host, with TLS hostname
  verification.

## Local fixture setup

The `local-test` profile sends to a fixture server at `127.0.0.1`. Use it to check the complete
path without a paid provider. The daemon reads the key only from `EXA_COMPAT_TEST_API_KEY` in its
startup environment.

```toml
[system]
root = "."
allow_net = ["127.0.0.1:43210"]

[ai]
provider = "openai-chat"

[ai.compatible]
profile = "local-test"
endpoint = "http://127.0.0.1:43210/v1/chat/completions"
allow_insecure_loopback = true

[[security.egress.destinations]]
id = "local-fixture"
origin = "http://127.0.0.1:43210"
purposes = ["generation"]
max_classification = "internal"
```

```bash
EXA_COMPAT_TEST_API_KEY=<fixture key> exaix daemon --config exa.config.toml
exactl attempt run --image <ref@sha256:...> --task complete --prompt-file prompt.txt -o json
```

## Provider selection and the mock

The daemon selects the provider once, at startup. `EXA_LLM_PROVIDER` overrides `[ai] provider`.
With the mock selected, the daemon answers each completion itself: it opens no credential and no
network connection, needs no destination entry, and writes no egress row. `provider_egress` in
`exactl daemon status` stays `unavailable`. The [mock provider guide](mock-provider.md) gives the
selection order, the strategies, the fixture format, call sites and the mock refusal reasons.

## Remote setup

The `deepseek` and `openai` profiles use a built-in model and endpoint. DeepSeek uses
`deepseek-flash` unless the config selects `deepseek-v4-pro`. The example opens
DeepSeek. It sets `max_attempts = 1`, so a failed request is not retried.

```toml
[system]
root = "."
allow_net = ["api.deepseek.com"]

[ai]
provider = "openai-chat"

[ai.compatible]
profile = "deepseek"

[ai_retry]
max_attempts = 1

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "internal"
max_cost_per_day = 2.0
```

The optional destination `max_cost_per_day` adds a lower local-day cap for that destination;
a paid call over it is refused before the egress permit with `destination_budget_exceeded`.
The shared daily cap stays active even when `[rate_limiting] enabled = false`.

The daemon reads the key from `DEEPSEEK_API_KEY` or `OPENAI_API_KEY` in its startup environment.
When that variable is absent or empty, it reads the Secret Service default collection on Linux.

A key in the startup environment stays readable in `/proc/<pid>/environ` for the daemon lifetime, for any process of the same user. When `DEEPSEEK_API_KEY` or `OPENAI_API_KEY` is set, a remote-provider daemon logs a `provider.credential.environment` warning that names the variables, never their values. Prefer the Secret Service, and start the daemon without the variable.

### Keychain setup

The keychain lookup needs a D-Bus session bus and a Secret Service provider. On Ubuntu 24.04,
including WSL2, install these packages:

| Package             | Provides                                                    |
| ------------------- | ----------------------------------------------------------- |
| `dbus-user-session` | The per-user session bus at `/run/user/<uid>/bus`           |
| `gnome-keyring`     | `gnome-keyring-daemon`, the Secret Service provider         |
| `libsecret-tools`   | `secret-tool`, which stores and reads items in the keychain |

```bash
sudo apt install dbus-user-session gnome-keyring libsecret-tools
```

Store the key with `secret-tool`. Use the service `exaix` and the variable name as the user name:

```bash
secret-tool store --label="exaix DeepSeek key" service exaix username DEEPSEEK_API_KEY
```

`secret-tool` reads the key from standard input. Then start the daemon without the variable. The
daemon uses the `DBUS_SESSION_BUS_ADDRESS` of its startup environment, and it accepts only a
`unix:path=` address.

The lookup never unlocks a collection and never shows a prompt. A locked collection, a locked
item or two matching items fail with `credential_unavailable`. Unlock the collection in your
desktop session, or keep the key in the environment.

## OpenRouter route and fallback

An `openrouter` route sends to the pinned origin `https://openrouter.ai` on the path
`/api/v1/chat/completions`. The default model is `openai/gpt-4o-mini`, the default request
timeout is 60,000 ms, retries default to 3 attempts with a 1,000 ms backoff base, and the
response cap is 8,388,608 bytes. A request sends `HTTP-Referer` from
`[ai_openrouter].site_url`, `X-Title` from `[ai_openrouter].site_name`, and
`Authorization: Bearer <key>`, with no other configured provider headers.

This example selects `balanced` as the default model and falls back from DeepSeek to OpenRouter:

```toml
[system]
root = "."
allow_net = ["api.deepseek.com", "openrouter.ai"]

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"

[models.deepseek.compatible]
profile = "deepseek"

[models.openrouter]
provider = "openrouter"
model = "openai/gpt-4o-mini"

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"
site_name = "Exaix"
site_url = "https://exaix.dev"
cache_control = true

[ai_openrouter.routing]
zdr = true
data_collection = "deny"

[ai_openrouter.routing.provider]
only = ["openai"]
order = ["openai"]

[provider_strategy]
fallback_enabled = true
health_check_enabled = true

[provider_strategy.fallback_chains]
balanced = ["deepseek", "openrouter"]

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
```

### OpenRouter options and privacy pins

`[ai_openrouter]` holds these settings:

| Key | Default | Rule |
| --- | --- | --- |
| `api_key_env` | `OPENROUTER_API_KEY` | Must match `^[A-Z][A-Z0-9_]*$`. |
| `site_name` | `Exaix` | Non-empty UTF-8 without control characters; sent as `X-Title`. |
| `site_url` | `https://exaix.dev` | A valid URL; sent as `HTTP-Referer`. |
| `cache_control` | `true` | Adds one ephemeral cache breakpoint to the leading user prompt for listed models; other models send plain content. |
| `routing.zdr` | absent | Boolean zero-data-retention flag. |
| `routing.data_collection` | absent | `allow` or `deny`. |
| `routing.provider.order`, `only`, `ignore` | absent | String lists; empty, whitespace-only and non-string entries are config errors. |
| `routing.provider.sort` | absent | `throughput`, `latency` or `cost`. |
| `routing.provider.require_parameters` | `true` when a routed feature is present | Boolean; an operator value wins. |
| `routing.provider.allow_fallbacks` | absent | Boolean. |
| `routing.provider.quantizations` | absent | One of `int4`, `int8`, `fp4`, `mxfp4`, `nvfp4`, `fp6`, `fp8`, `mxfp8`, `fp16`, `bf16`, `fp32`, `unknown`. |
| `routing.provider.max_price.prompt`, `completion`, `request`, `image` | absent | Non-negative numbers. |

`routing.models` is refused at configuration decode: the issue is at
`ai_openrouter.routing.models` with message `openrouter_routing_models_unsupported`.

The daemon snapshots `api_key_env` from its startup environment. A value set after start has
no effect. When the configured variable is set at startup, a remote-provider daemon logs
`provider.credential.environment` with the variable names and never their values. The Linux
keychain lookup uses the `exaix` service and a username equal to the configured variable name,
so `secret-tool store --label="exaix OpenRouter key" service exaix username <api_key_env>`
matches it. A locked or missing collection and duplicate items fail with
`credential_unavailable`.

For a `restricted` or `confidential` classification, the request forces
`provider.zdr = true`, `provider.data_collection = "deny"` and
`provider.allow_fallbacks = false`. Every managed fallback hop also forces
`provider.allow_fallbacks = false`, at every classification including `internal`. An authored
conflicting value is refused `fallback_privacy_unenforceable` before any permit. The daemon
admits `internal` and `restricted` calls; a `confidential` call is refused `scope_denied` before
route resolution.

Only fallback hops and their retries are pinned to one upstream provider. Retries of an
OpenRouter primary call are not pinned, and the operator privacy settings still apply to them.
An OpenRouter fallback hop needs singleton `only` and `order` pins that name the same provider,
also at `internal`. At `restricted`, a direct call accepts `only`, `order` or that same pair.
One `[ai_openrouter]` pin block serves all calls that use it, so one upstream provider must
serve every OpenRouter model in the chain. `provider_strategy.health_check_enabled` has no
behavioral effect on fallback admission: both values run the same local checks.

### Static capability table

Model capabilities and prices come from a recorded static table. The daemon never fetches the
OpenRouter model catalog and makes no catalog egress. The table lists `openai/gpt-4o-mini` and
five recorded entries: `inclusionai/ling-3.0-flash`, `~deepseek/deepseek-flash-latest`,
`upstage/solar-mini4`, `qwen/qwen3.7-flash` and `nvidia/switchyard`.

A capability entry lists its supported parameters and prices per token. An entry with missing
or invalid prices is unpriced. A model absent from the table has no price: a paid call is
refused `pricing_unavailable` before a permit. It has no recorded tool restriction, so a tool
request encodes normally and planning tools default to native replay. A recorded entry that
does not list `tools` (for example `nvidia/switchyard`) refuses a tool-bearing request with
`unsupported_call_option` before any permit, and its planning tool offer is skipped with
`provider_unsupported` before the offer. Sampling hints (`temperature`, `top_p`, `stop`,
`parallel_tool_calls`) are kept only when a recorded entry lists the parameter; an absent
entry keeps the hints. The daemon sets `temperature` when configured and
`parallel_tool_calls: false` when parallel calls are disabled.

The input estimator maps a `GPT` entry to `gpt-4o`, a `Claude` entry to `claude-sonnet-4` and
a `Gemini` entry to `gemini-2.5-flash`; other tokenizer names measure with the configured
model. A Claude 4.7 or later model (`claude-<family>-<major>[-<minor>]`, with an optional
`anthropic/` prefix, major above 4, or major 4 and minor at least 7) multiplies the estimated
input tokens by 1.3, rounded up, before the paid reservation or static cost estimate. A Claude
model absent from the static table stays unpriced and is refused `pricing_unavailable`.

### Request shaping, tools and replay

An OpenRouter request carries `model`, `messages`, `max_tokens` when positive, optional
`temperature`, `tools`, `tool_choice`, `parallel_tool_calls`, `reasoning`, `response_format`,
`provider` and `session_id` fields.

- `tool_choice` maps `none` to `"none"`, `auto` or `any` to `"auto"`, and a forced choice to the
  single named function when one tool is offered; several tools with `any` use `"auto"`.
- `reasoning.effort` is sent when the entry supports the effort; `reasoning.max_tokens` when
  the entry supports it; `thinking = false` disables reasoning when the entry allows it, or
  selects the lowest supported effort for a mandatory reasoning entry.
- `response_format` is omitted when no JSON schema is supplied. A schema request sends
  `{"type":"json_schema","json_schema":{"name":"exaix_structured_output","strict":true,"schema":...}}`.
  A `404` routing refusal on a `json_schema` planning tool round retries once with
  `{"type":"json_object"}` and a prompt instruction, then validates the reply locally; a second
  refusal propagates as `provider_error`, and an invalid structured reply fails with
  `response_invalid`. A `404` routing refusal on a forced tool choice retries once with
  `tool_choice: "auto"`; a second refusal propagates. A `503` routing refusal retries the
  unchanged request body and keeps the schema or forced tool choice. Ordinary planning requests
  carry no schema and omit `response_format`.
- `provider.require_parameters` is `true` for a request with tools, a response format or
  reasoning unless the operator sets it. Operator routing fields merge with the forced privacy
  fields; no `models` routing key is sent.
- `session_id` carries the trace ID up to 256 characters when the provider routing has no
  `order`; otherwise it is omitted.
- Native replay keeps the initial user prompt, replays completed assistant and tool messages
  in order, preserves `reasoning_details` and raw `tool_calls`, and sends no
  `reasoning_content`. An OpenRouter model receives a planning tool offer when its capability
  entry is absent or lists `tools`; a recorded entry without `tools` journals
  `planning.tools.skipped` with `provider_unsupported` before any tool offer.

### Fallback rules

Named-model selection chooses the route chain once at startup and snapshots it for each
logical call. When `EXA_LLM_PROVIDER` or `EXA_LLM_MODEL` is set, the selection uses one
overridden route and bypasses chains. Otherwise, when `fallback_enabled = true` and
`fallback_chains` has an entry for `[agents].default_model`, that chain is active. A disabled
chain or an absent entry resolves `[models][default_model]`, then `[models]["default"]`, then
`[ai]`, then the mock. A chain has at most 16 flattened hops; blank, duplicate, cyclic and
unknown targets fail configuration validation. A chain target whose provider is `mock`,
including built-in `mock` and built-in `default` when it resolves to the mock, remains
config-valid but is primary-only: the mock chain hop skips with `fallback_unsupported` and
issues zero hop permits. The mock remains available as the selected primary route.

A fallback runs after a fallback-eligible failure: a confirmed pre-send failure (not cancellation),
a plain HTTP `429`, or an HTTP `503` routing refusal. A connection setup that fails or times out is
a pre-send failure. The failed route first uses its retries within its share of the attempt budget
and of the attempt time. Hops run in chain order after the failed route. The loop stops without
another hop on delivered or staged output, `outcome_unknown`, `response_invalid`,
`response_too_large`, moderation, cancellation, a route restriction, budget exhaustion or a budget
refusal. An open-at-once response (`401`, `402`, auth or billing `403`), `408`, other `5xx` and
moderation never fall back, even when they open or cool a route circuit.

The daemon can also refuse the primary route before a send, because of its
[circuit](#circuit-breaker). The reason decides if the call uses the chain:

| Refusal of the primary route | Reason | Uses the chain |
| --- | --- | --- |
| A `429` cooldown | `route_cooldown` | yes |
| A circuit that counted failures opened, or its half-open probe is in flight | `circuit_open` | yes |
| A circuit that an auth or billing error opened, or its half-open probe is in flight | `circuit_open` | no |

An auth or billing error needs an operator: correct the credential or the provider account. The
refusal keeps that error visible. A refused primary writes one `broker.egress.denied` row with
ordinal 1. It gets no permit and uses no send of the attempt budget, so the hops share the full
budget and the first hop permit has ordinal 2. `provider.fallback.attempted` carries the refusal
reason. The call returns the refusal reason when no route follows the primary in an active chain,
and for planning tool rounds and portal content.
A refusal whose journal row cannot be written fails with `audit_unavailable` and starts no hop.

A restricted request never enters a hop: planning tool rounds (`planning_tool_round`) and
portal content (`portal_content`) journal `provider.fallback.skipped` with
`content_restricted_to_route` and zero extra permits. The same zero-permit skip uses
`fallback_unsupported`, `fallback_policy_downgrade`, `fallback_destination_unregistered`,
`fallback_privacy_unenforceable`, `fallback_credential_missing`, `fallback_circuit_open` and
`fallback_budget`.

One attempt budget covers the whole logical call. The budget is the global
`ai_retry.max_attempts`. A `[ai_retry.providers.<name>]` override limits the attempts of that
provider within the budget and never raises the budget. Each physical send, including a retry or
a dispatched hop, consumes one attempt and one permit ordinal; a skipped hop consumes neither,
and an exhausted budget stops before the next hop.

The primary route leaves the last send of the budget to the chain. It stops its retries when one
send remains, the failure can start a fallback and the chain has a route after the primary:

| Global `max_attempts` | Primary sends | Sends left for the chain |
| --- | --- | --- |
| 1 | 1 | 0, so no fallback runs after a primary send |
| 2 | 1 | 1 |
| 3 (default) | 2 | 1 |

A primary override below these limits leaves more sends for the chain. The primary does not get
the reserved send back when every hop is skipped. The primary keeps all sends of the budget when
no chain is active, when no route follows it in the chain, when the failure cannot start a
fallback, and for planning tool rounds and portal content.

A route also leaves time of the attempt to the chain. Before its first send, the daemon looks for
the first later route that can take the call now: its target, privacy pins, destination, ceiling
and credential are correct, and its circuit does not refuse. The reserve is the send limit of that
route, but at most half of the attempt time that is left. The rest is the share of the current route:

- A connection setup (DNS lookup, dial and TLS handshake) must end inside the share and inside the
  send limit. The reply to a request keeps the full send limit.
- A retry must start in the first half of the share. If its backoff or `Retry-After` wait ends
  later, the route does not wait and the chain starts at once. A `429` still records its cooldown.

A plan attempt has 60 s. With the default limits, an OpenRouter hop has a send limit of 60 s, so
the reserve and the share are 30 s each and the last retry start is at 15 s:

| Primary | Result |
| --- | --- |
| `429` with `Retry-After: 60` | One primary send. The hop starts at once, and the next call finds the cooldown. |
| `429` without `Retry-After`, or a refused connection | A backoff of about 1 s, a second primary send, then the hop |
| No answer to the dial or the TLS handshake | The setup ends at 30 s and counts as one circuit failure. The hop has the other 30 s. |

When no later route can take the call, the primary keeps its full send limit for the connection
setup and all waits that its sends allow. The same is true for planning tool rounds, for portal
content and when only one send of the budget is left. A later hop follows the same rule for the
routes after it, and the last route can use all the time that is left. The check writes no row and
reserves nothing. Each hop admission repeats it, so a budget or rate-window refusal of the hop is
found only then.

Quality-gate and request-analysis calls have a limit of 600 s, not 60 s. Their share is so large that
a connection setup can use the full send limit and the primary uses both of its sends. If a
compatible primary drops connections or stalls in the setup, one such call with the default limits
waits about one minute before the hop: two setups of 30 s and a backoff of about 1 s.

With the default gates, one request can make up to four of these calls before its plan call:
assessment, enrichment, analysis and analysis review. The first request in such an outage can thus
take several minutes before it completes through the chain. With all four calls, the waits alone are
four to five minutes. This is an order of size, not a limit: the time depends on the calls that the
request needs, on your settings and on the speed of the hop.

Each of these calls counts one failure of the primary. After the fifth failure the
[circuit](#circuit-breaker) is open, and later calls use the chain without the wait. After each open
wait, the call that is the half-open probe can wait for the setup again.

Each hop is admitted in one order: request
restriction, target support and route resolution, OpenRouter privacy pins, request build,
destination registry, `allow_net`, purpose and ceiling, credential availability, circuit, then
token and paid budget. A destination ceiling below the call classification skips with
`fallback_policy_downgrade`; a missing destination, `allow_net` match, purpose or payload
allowance skips with `fallback_destination_unregistered`; a daily cap or rate-window refusal
skips with `fallback_budget`; `pricing_unavailable` and `audit_unavailable` stay terminal. If
every candidate is skipped, the first skip reason is returned; if every candidate is
circuit-open, `fallback_circuit_open` is returned. Each dispatched hop has its own permit,
body digest, destination and reservation, and the prior hop settlement is folded before the
next budget check.

### Circuit breaker

Each route has an in-memory circuit keyed by destination ID, provider ID and model. The
circuit starts closed, including after a daemon restart, with these defaults:

| Setting | Default |
| --- | --- |
| Counted failures to open | 5 |
| Open reset wait | 60 s |
| Half-open successes to close | 2 |
| Open-at-once cooldown | 15 min |
| Plain 429 cooldown when `Retry-After` is absent or invalid | 60 s |
| Half-open probes in flight | 1 |

A request passes while the circuit is closed. A success resets the failure count to zero. A
counted failure increments it, and the fifth counted failure opens the circuit for 60 s. An
open-at-once status (`401`, `402`, auth or billing `403`) opens the circuit for 15 min. A
plain HTTP `429` starts a route cooldown for `min(Retry-After, ai_retry.retry_after_max_ms)`,
capped at 3,600,000 ms, or 60 s when `Retry-After` is absent or invalid. Not-counted failures
leave the circuit closed. `408` counts as a failure but does not retry or fall back.

While open, a request is refused `circuit_open` before any send. At or after the open wait,
the next request becomes the single half-open probe and journals `provider.circuit.half_opened`
once. Other requests are refused `circuit_open` or `route_cooldown` until the probe result
arrives. A probe failure reopens the circuit for 60 s; an open-at-once result reopens it for
15 min; two half-open successes close it with a zero failure count. A probe released by an
admission or audit failure leaves the circuit half-open for the next request. A route cooldown
refuses requests with `route_cooldown` until it expires. A restart starts all circuits closed.

The last failure that opened or reopened the circuit sets its kind, and the half-open state keeps
that kind. A counted failure at the probe changes an open-at-once circuit to a counted one, and an
auth or billing error at the probe changes it back. A call that a cooldown or a counted circuit
refuses goes to the next route of the active chain, as [Fallback rules](#fallback-rules)
describes. A call that an open-at-once circuit refuses fails with `circuit_open`: correct the
credential or the provider account, then wait 15 min or restart the daemon. A fallback hop with a
cooldown or an open circuit of any kind is skipped with `fallback_circuit_open`.

Every state change journals one row and logs one `provider.circuit` record:
`provider.circuit.opened`, `provider.circuit.half_opened`, `provider.circuit.closed` and
`provider.circuit.cooldown`. Rows carry `attempt_id`, `trace_id`, `destination_id`,
`provider_id`, `model`, `from_state`, `to_state`, `cause`, `failure_count` and `open_until`; a
cooldown row adds `retry_after_ms`.

### Costs, BYOK and settlement

A completed OpenRouter call reports a `cost_source`:

| `cost_source` | When | Settlement |
| --- | --- | --- |
| `provider_reported` | The reply has a valid non-negative `usage.cost` credit amount. | `charged` at `cost_usd`; `cost_status` is empty when exact. |
| `partial` | The receipt marks the request as own-key (`is_byok`), even when it reports credits. | `charged` at the reserved upper bound (`reserved_nusd`) with `cost_status: partial`; reported credits, upstream inference cost and cache discount stay separate and no exact charge is recorded. |
| `estimated` | No reported credit and the model has static capability prices. | `charged` at the computed cost; OpenRouter absent, null or all-zero usage and compatible explicit all-zero usage use the reserved upper bound. |
| `unknown` | No usable price, or a settlement-boundary reported-cost record with an invalid value. | `charged` at `reserved_nusd` with `cost_status: unknown`; a capped paid call then fails with `pricing_unavailable` after the row is recorded. |

A model absent from the static table is refused `pricing_unavailable` before send for a paid
call. Reported costs must be finite, non-negative and round to a non-negative int64 nano-USD.
An OpenRouter wire reply with `NaN`, infinity, negative or overflowing `usage.cost`,
`cost_details.upstream_inference_cost` or `cache_discount` fails `response_invalid` at response
decode: the call is not delivered, is not counted on the circuit, does not retry or fall back,
and settles as a post-send failure at the reserved bound with `cost_status: unknown` and
`cost_source: unknown`. A reported-cost record with an invalid value that reaches settlement
maps to `cost_source: unknown`; a capped call then fails `pricing_unavailable` after its rows
are recorded. When no exact cost exists, `cost_usd` is omitted from `llm.usage` and null in
`llm.call.completed`. The reserved upper bound is recorded in `reserved_nusd`; `llm.usage` also
carries `cost_source`, `cost_status`, `reported_credits_usd`, `upstream_inference_cost_usd`,
`cache_discount_usd`, `estimated_usd` and `delta_usd` where they apply. `estimated_usd` is the
reserved bound, and `delta_usd` is the settled cost minus that bound.

On OpenRouter, a paid reply with no reported cost and absent, null or all-zero usage charges
the reserved bound with `cost_source: estimated` and delivers the reply. A compatible
`openai-chat` call leaves `cost_source` empty on an ordinary priced reply; it sets
`cost_source: estimated` only when a paid reply has explicit all-zero token counts and charges
the reserved bound. A compatible reply with absent or null usage fails `response_invalid`, is
not delivered, and settles `charged` at the reserved bound with `cost_status: unknown` and
`cost_source: unknown`.

A confirmed pre-send failure settles `released` with `cost_nusd: 0` and frees the reservation.
A post-send failure, an `outcome_unknown` result or a completed call settles `charged`; when
the cost is not exact, the reserved upper bound stays charged with `cost_status: unknown` or
`partial`. One `provider.call.settled` row exists for each reservation. A duplicate settlement
row, a malformed or negative amount, or a paid permit without a settlement row blocks capped
paid calls with `pricing_unavailable` until the next local day. The [configuration
guide](config.md#completion-rate-limits) gives the reservation, cap and duplicate rules.

## Tool rounds

Planning tool rounds and [native step turns](attempt-isolation.md#native-tool-turns) replay in one of two provider modes. The mock route supports grouped-round
replay (`priorRound`): the next request carries the latest completed round's assistant message
and its tool results. The `openai-chat` and `openrouter` routes support native conversation
(`nativeConversation`): the initial prompt stays immutable, completed turns or rounds replay as
assistant and tool messages, and control text travels in `roundInstruction`.

The `openai-chat` request adds `tools`, `tool_choice` (`auto` or `none`; a step always uses `auto`), and
`parallel_tool_calls: false` when parallel calls are disabled. The `deepseek` profile omits
`parallel_tool_calls`. An `openai` profile with tools, or a reasoning model with tools, sends
`reasoning_effort: "none"`. The assistant message replays its content, reasoning content,
reasoning details and exact raw `tool_calls` array; each tool result is a `tool` message with the
same `tool_call_id`.

The recorded DeepSeek first-round request body:

```json
{
  "model": "deepseek-chat",
  "messages": [
    {
      "role": "user",
      "content": "Plan alpha."
    }
  ],
  "tools": [
    {
      "type": "function",
      "function": {
        "name": "read_file",
        "description": "Return the full text content of a file at the given path. Use when you need to read or analyze file contents; for searching within files use search_text; for finding files by pattern use search_files. Returns file text as a string in data.content.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the file to read"
            }
          },
          "required": [
            "path"
          ]
        }
      }
    },
    {
      "type": "function",
      "function": {
        "name": "list_directory",
        "description": "List files and directories at the given path. Use when you need to explore a directory or verify a file exists; for pattern-matching files use search_files. Returns data.entries as an array of { name, isDirectory } objects.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the directory to list (optional, defaults to the workspace root)"
            }
          },
          "required": []
        }
      }
    }
  ],
  "tool_choice": "auto"
}
```

The recorded OpenAI first-round request body with parallel calls disabled:

```json
{
  "model": "gpt-5.2-pro",
  "messages": [
    {
      "role": "user",
      "content": "Plan alpha."
    }
  ],
  "reasoning_effort": "none",
  "tools": [
    {
      "type": "function",
      "function": {
        "name": "read_file",
        "description": "Return the full text content of a file at the given path. Use when you need to read or analyze file contents; for searching within files use search_text; for finding files by pattern use search_files. Returns file text as a string in data.content.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the file to read"
            }
          },
          "required": [
            "path"
          ]
        }
      }
    },
    {
      "type": "function",
      "function": {
        "name": "list_directory",
        "description": "List files and directories at the given path. Use when you need to explore a directory or verify a file exists; for pattern-matching files use search_files. Returns data.entries as an array of { name, isDirectory } objects.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the directory to list (optional, defaults to the workspace root)"
            }
          },
          "required": []
        }
      }
    }
  ],
  "tool_choice": "auto",
  "parallel_tool_calls": false
}
```

Each round of a native conversation is measured against the run's prompt budget before it is
sent. A round over budget journals `context.budget.exceeded` and `planning.tools.aborted` with
`error: "context_budget_exceeded"`, sends nothing, and fails the run with
`context_budget_exceeded`.

An operator enables remote planning tool rounds with `[planning] tools_enabled = true`,
`max_tool_rounds > 1`, a digest-pinned planning image, and an `openai-chat` or tool-capable
`openrouter` route selected through `[ai]`, `[models]` or the environment. The route destination
entry must include `purposes = ["generation"]`, `system.allow_net` must match its origin, and
`max_classification` must be `restricted`. Engaged rounds carry portal content and are admitted
as `restricted` even when the portal listing is empty. Each round is a separate
`broker.egress.allowed` authorization with its own payload digest and permit ordinal, and each
transport retry gets its own permit ordinal. Every round also applies the same credential
brokerage and paid-budget admission as another provider call. The round response screens every
decoded key and string, including tool-call IDs, refusal, reasoning details, raw tool calls and
nested arguments, for the credential before release.

When the destination ceiling is below `restricted`, no destination matches, `system.allow_net` does
not permit the route, or the selected route does not resolve, the daemon journals
`planning.tools.skipped` with `reason: "classification_exceeds_destination"` and continues on the
single-call planning path. That path applies its own destination and classification checks before
it sends the base prompt. A selected route without a tool-round replay mode, including an `openrouter` model whose
capability entry lacks `tools`, journals `planning.tools.skipped` with
`reason: "provider_unsupported"` and also continues on the single-call path.

## Limits

| Item | Limit |
| --- | --- |
| Prompt file | 1 to 1,024 bytes of valid UTF-8 |
| Completion model | 128 bytes |
| Completion content | 2,048 bytes |
| Staged `completion.json` and worker completion frames | 16 KiB (16,384 bytes) |
| Request body | `security.egress.max_payload_bytes`, default 4,194,304, from 1,024 to 16,777,216 |
| Provider response | `ai.compatible.max_response_bytes`, default 8,388,608 |
| Provider key | 1 to 4,096 visible ASCII bytes with no whitespace |
| Secret Service lookup | 5 s for the connection, the search and the read |
| Logical calls per attempt | One. Retries and fallback hops of that call count against the global `ai_retry.max_attempts`. |

A response with more content than the completion limits fails with `response_invalid`. A larger
body fails with `response_too_large`.

## What the worker gets

- The prompt, read-only, at `/assets/task/prompt.txt`.
- The attempt token in `EXA_ATTEMPT_TOKEN` and the call budget in
  `EXA_ATTEMPT_COMPLETE_TIMEOUT_MS`. No other variable comes from the daemon.
- Its own worker socket, which accepts `ping`, `report_result` and one `provider_complete`.

The worker does not get the provider key, the destination, the journal or a network.

The daemon does not erase key bytes from its memory. The key stays in the `Authorization` header of
the one request until the Go runtime reclaims it. A key read from the environment stays in the
daemon's startup snapshot until the daemon exits. Protect the daemon process and its memory as you
protect the key.

## What the daemon does

For one `provider_complete` request, the daemon:

1. Checks that the attempt runs the `complete` task, that the prompt equals the admitted bytes,
   and that the attempt has not already used its call. Otherwise it answers `scope_denied`.
2. Checks the profile, the destination registry, `system.allow_net`, the purpose, the
   classification and the request size. A refusal journals `broker.egress.denied` and sends
   nothing.
3. Journals `broker.egress.allowed` with the request digest and `llm.call.started` in one
   transaction. When the journal does not acknowledge both rows, the call fails with
   `audit_unavailable` and nothing is sent.
4. Reads the key, resolves and checks the address, and sends one request.
5. Journals `llm.call.completed` and `llm.usage`, or `llm.call.failed` with its reason.
6. Answers the worker with the bounded completion.

## Output verification

The worker writes `completion.json` to `/staging`. After the container is removed, the daemon
checks the staged file against the completion that it gave the worker. The command prints the
completion only when the file matches and the attempt finish is journaled. A missing, changed,
linked or extra staged file quarantines the attempt. See
[Quarantine recovery](attempt-isolation.md#quarantine-recovery).

## Retries and unknown outcomes

A compatible `openai-chat` route retries only HTTP `429` and a connection setup that failed with
`provider_error` before the request was written. Each retry journals a new `broker.egress.allowed`
row with the next `ordinal`. The default is 3 attempts and a 1,000 ms backoff base. `max_attempts =
1` disables retries. `[ai_retry.providers.openrouter]` and `[ai_retry.providers.openai-chat]`
override attempts and backoff per provider. The global `max_attempts` stays the limit for the whole
call, as [Fallback rules](#fallback-rules) describes.

An OpenRouter route also retries a routing refusal on HTTP `503` and retries HTTP `429`. It does
not retry `408`, other `5xx` statuses, other `4xx` statuses or an invalid `200` reply. A `503`
routing refusal retries the unchanged request body through the backoff path; after the retry
limit it propagates and remains fallback-eligible. A `404` routing refusal does not use the
status retry path: a planning tool round with a forced tool choice retries once with
`tool_choice: "auto"`, and a `json_schema` round retries once with `json_object`; a second
refusal propagates. That alternate-body retry consumes an attempt and a permit ordinal, waits no
backoff delay and writes no `provider.retry` log.

| OpenRouter failure | Reason | Circuit class | Retry | Fallback |
| --- | --- | --- | --- | --- |
| `400`, `404` (including routing refusal), `413`, other `4xx` | `provider_error` | not counted | no; a `404` routing refusal in a planning tool round gets one alternate-body retry | no |
| `401` | `provider_auth_failed` | open at once | no | no |
| `402` | `provider_billing_failed` | open at once | no | no |
| `403` moderation or guardrail | `moderation_blocked` | not counted | no | no |
| `403` with `limit_source` | `provider_billing_failed` | open at once | no | no |
| `403` otherwise | `provider_auth_failed` | open at once | no | no |
| `408` | `provider_error` | counted | no | no |
| `429` plain | `provider_error` | cooldown | yes | after the retries of the primary within its share of the budget |
| `500`, `502`, `504`, other `5xx`, non-routing `503` | `outcome_unknown` | counted | no | no |
| `503` routing refusal | `provider_error` | not counted | yes, unchanged request body | after the retries of the primary within its share of the budget |
| `200` error envelope, `finish_reason: "error"`, model mismatch, truncation, invalid UTF-8 | `response_invalid` | not counted | no | no |
| Connection setup failure: failed dial, DNS timeout, TLS timeout or reset | `provider_error` | counted | yes | after the retries of the primary within its share of the budget |
| Connection setup refusal: host name not found, certificate failure, or a private, special or mixed address | `address_not_allowed` | not counted | no | at once, when a send of the budget is left and a hop can take the call |
| Post-write timeout, lost reply or cancellation | `outcome_unknown` | counted | no | no |
| Cancellation before send: the caller or a daemon stop ended the call | `cancelled` | not counted | no | no |

A `native_finish_reason: "refusal"` response remains a successful result with `finish_reason`
`refusal`, not an error. A `429` route cooldown uses `min(Retry-After,
ai_retry.retry_after_max_ms)`, capped at 3,600,000 ms; an absent or invalid `Retry-After` uses the
60 s default cooldown. A retry of the same route waits at least the `Retry-After` delay, or the
1,000 ms backoff without one. When a hop can take the call and that wait is too long for the
[time share](#fallback-rules) of the route, the route does not wait or retry. For an
OpenRouter target, timeout precedence is the route target `TimeoutMs` (`[models.<name>].timeout_ms`),
then `[ai].timeout_ms`, then `[ai_timeout.providers] openrouter`, then 60,000 ms. A compatible
target uses the smallest limit, and its `[models.<name>].timeout_ms` takes the place of
`[ai].timeout_ms`.

The daemon log records each status or pre-send retry as `provider.retry` with `ordinal`, `delay_ms`
and `cause`. The `cause` is `status_429` for an HTTP `429` answer, `status_503` for a `503` routing
retry and `pre_send_dial` for a connection setup that failed or timed out before the request was
written: DNS timeout, dial or TLS handshake. The one-time alternate-body retry after a `404` routing
refusal writes no `provider.retry` record and waits no backoff delay.

After the request is written, a lost reply, a timeout or an HTTP `5xx` answer ends the call with
`outcome_unknown`. The provider may have done the work and charged for it. The daemon does not
send the request again. Check the provider account before you run the attempt again.

This has an effect when a provider answers each request with a counted `5xx` status. A connection
that closes after the request, or a provider that never answers, has the same effect. A call without
an answer ends at the send limit. The first five calls fail with `outcome_unknown`, because the
provider may have done the work. The fifth failure opens the circuit. The next calls then use the
active fallback chain, as [Fallback rules](#fallback-rules) describes. After each open wait, the
half-open probe goes to the primary route and can fail one more call.

## Refusal reasons

A refusal exits 1 and prints the reason in the result.

| Reason | Cause | Action |
| --- | --- | --- |
| `destination_unregistered` | No registry entry matches the endpoint origin. | Add a `[[security.egress.destinations]]` entry. |
| `net_permission_denied` | `system.allow_net` has no matching host. | Add the host, or the host and port. |
| `purpose_not_allowed` | The entry does not list `generation`. | Add `generation` to `purposes`. |
| `classification_exceeds_destination` | The attempt data class is above `max_classification`. | Raise `max_classification` only if the destination may receive that data. |
| `portal_binding_stale` | A planning tool round stopped because the run-bound portal binding was stale or revoked. | Submit the portal request again with a new trace ID. |
| `context_budget_exceeded` | A planning tool round or a native step turn exceeded its prompt budget. | Reduce the prompt or skill content, or raise the budget. For a step, see [native tool turns](attempt-isolation.md#native-tool-turns). |
| `payload_too_large` | The request body is larger than `max_payload_bytes`. | Use a shorter prompt or raise the cap. |
| `profile_unsupported` | The profile is not `local-test`, `deepseek` or `openai`. | Use a supported profile. |
| `profile_mismatch` | The model, endpoint, headers or key variable do not match the profile. | Remove the overrides, or use the profile's own values. |
| `credential_missing` | The key variable is empty and the Secret Service has no item. | Set the variable before you start the daemon, or store the key. |
| `credential_unavailable` | The key is not valid, or the Secret Service is locked, absent or slow. | Check the key format, unlock the collection or set the variable. |
| `address_not_allowed` | The connection setup was refused before the send. The host name was not found or its lookup failed without a timeout, the host resolved to a private, special or mixed address, or the TLS certificate failed verification. | For a name or address problem, check the DNS of the daemon host for the provider host. For a certificate failure, check the system clock, the system CA certificates and any proxy that intercepts TLS. |
| `redirect_refused` | The provider answered with a redirect. | Use the final endpoint in the configuration. |
| `response_too_large` | The response is larger than the response limit. | Lower `ai.max_tokens` or raise `max_response_bytes`. A step reply over 1 MiB has [another action](config.md#core-step-execution-settings). |
| `response_invalid` | The response does not parse, holds an error envelope or the key, has a model mismatch, or exceeds a completion limit. | Check the endpoint and the model output size. For a native step turn, find the [cause in the log](daemon.md#causes-of-a-native-refusal). |
| `provider_error` | The provider answered with an HTTP `4xx` status or a `408`, or every attempt got `429` or no connection. | Check the network, the key, the provider account and its rate limit. |
| `content_restricted_to_route` | The call carries tool-round or portal content and must not change route. | Retry only on the same route. |
| `fallback_policy_downgrade` | A fallback hop would lower the data classification ceiling. | Raise the hop destination ceiling or use a matching route. |
| `fallback_destination_unregistered` | A fallback hop has no registered destination entry. | Register the hop destination and add it to `allow_net`. |
| `fallback_credential_missing` | A fallback hop has no available credential. | Set the hop credential before you start the daemon. |
| `fallback_budget` | A fallback hop is refused by daily budget or rate-window admission. | Reduce the limit or wait for the window or local day to reset. |
| `fallback_circuit_open` | Every fallback hop has an open circuit or a cooldown. | Wait for the reset timeout or check the route health. |
| `fallback_privacy_unenforceable` | A call cannot enforce the forced privacy fields, or a fallback hop lacks one equal `only` and `order` upstream pin. | Remove conflicting routing values or set one matching `only` and `order` pin. |
| `fallback_unsupported` | A fallback hop names a provider that this build does not port. | Use a ported provider target. |
| `circuit_open` | The route circuit is open, or its half-open probe is in flight. After counted failures, the call uses the fallback chain and fails with this reason only when no route follows in an active chain or the call has a route restriction. After an auth or billing error, the call does not use the chain. | After counted failures, wait for the reset timeout. After an auth or billing error, correct the credential or the provider account, then wait 15 min or restart the daemon. |
| `route_cooldown` | The route is in a `429` cooldown or a half-open cooldown. The call uses the fallback chain and fails with this reason only when no route follows in an active chain or the call has a route restriction. | Wait for the cooldown to expire, or configure a chain with a route after the primary. |
| `provider_auth_failed` | The provider rejected the credential. | Check the provider key and its account. |
| `provider_billing_failed` | The provider reported insufficient credits or a spent budget. | Add credits or raise the account limit. |
| `moderation_blocked` | The provider moderation or guardrail policy refused the request. | Change the prompt content. |
| `unsupported_call_option` | The capability entry does not support a requested tool or call option. | Remove the option or choose another model. |
| `calls_per_minute_exceeded` | The call window reached its limit. | Wait for the minute window to expire. |
| `tokens_per_hour_exceeded` | The estimated input exceeds the remaining tokens in the hour window. | Shorten the prompt or wait for the hour window to expire. |
| `budget_exceeded` | The estimate is larger than the day's remaining paid budget. | Reduce the output limit or wait for the next local day. |
| `destination_budget_exceeded` | The estimate is larger than the destination's remaining local-day paid budget. | Reduce the output limit, wait for the next local day, or raise the destination `max_cost_per_day`. |
| `pricing_unavailable` | The daemon cannot price the estimate or determine the cost of a paid call today. | Check the model and the day's provider activity. |
| `audit_unavailable` | The journal did not acknowledge a provider row, or the daemon could not read the day's paid calls. | Run `exactl log verify` and check the disk. |
| `scope_denied` | The worker asked outside its task, with a different prompt or call site, or a second time. In a step, `[react]` can also be over an `[ai]` limit. | Use `--task complete` and one prompt file. For a step, lower `react.max_tokens` and `react.temperature` to the `[ai]` values. |
| `busy` | The worker socket was handling another request. | Send one request at a time. |
| `cancelled` | The attempt ended or the worker disconnected during the call. | Run the attempt again. |
| `outcome_unknown` | The request was written, but no valid reply arrived. | Check the provider account before you run it again. |

## Journal correlation

Every row of one attempt carries its `trace_id`. The result prints it as `Trace`.

```bash
exactl log list --db ./.exa/journal.db --filter trace_id=<trace> -o json
exactl log verify --db ./.exa/journal.db
```

A successful completion journals `attempt.qualified`, `attempt.started`, `broker.egress.allowed`,
`llm.call.started`, `llm.call.completed`, `llm.usage` and `attempt.finished`. The rows hold the
request digest, size, destination, model and a reference to the key variable. They never hold
the key or the prompt text. A fallback writes `provider.fallback.attempted` with `attempt_id`,
`trace_id`, `from`, `to`, `reason`, `hop_index` and `ordinal`, or `provider.fallback.skipped`
with `attempt_id`, `trace_id`, `from`, `to`, `reason`, `hop_index` and the optional
`restriction`. A circuit transition writes `provider.circuit.opened`,
`provider.circuit.half_opened`, `provider.circuit.closed` or `provider.circuit.cooldown` with
the fields in [Circuit breaker](#circuit-breaker).

For a priced completion, both `llm.call.completed` and `llm.usage` record `cost_usd` in USD,
including zero. The completed row also stores the cost in its `cost_usd` column. The daemon
uses the static OpenRouter capability price or the built-in rates for the compatible profile
and exact model in the reply. Examples include `deepseek-flash`, `deepseek-v4-pro`,
`gpt-6-luna` and `openai/gpt-4o-mini`. A `local-test` call, an unlisted model or usage with no
applicable rate carries `cost_status: unknown` and `cost_source: unknown`; the completed row
then has a null cost column. `llm.usage` also carries `cost_source`, `reported_credits_usd`,
`upstream_inference_cost_usd`, `cache_discount_usd`, `estimated_usd` and `delta_usd` where they
apply. `llm.call.completed` carries `cost_source`, `cost_status` and `reserved_nusd` for an
OpenRouter call. The [costs section](#costs-byok-and-settlement) lists the `cost_source` values
and the BYOK partial rule.

A paid `deepseek`, `openai` or `openrouter` call writes a paid ledger in the journal. The first
`broker.egress.allowed` row of the call adds `call_id`, `billing` set to `paid`, `profile`,
`estimate_nusd` (the admitted estimate in nano-USD), `budget_day`, the local date of admission,
and `destination_id`; this is true at any permit ordinal, including a fallback hop that starts
at ordinal 2. A later or retry permit adds only the same `call_id`. The terminal batch adds one
`provider.call.settled` row with `call_id`, `budget_day`, `destination_id`, `outcome` and
`cost_nusd`. A `charged` row adds `reserved_nusd`, and `cost_source` and `cost_status` when they
have a value. A `released` row has `cost_nusd: 0` and has no `cost_source`, `cost_status` or
`reserved_nusd`:

| Outcome | When | Cost |
| --- | --- | --- |
| `charged` | A completed call, a post-send rejection, or an unknown outcome. | `cost_nusd` from the reported or estimated cost, or `reserved_nusd` as the upper bound when the cost is not exact; `cost_status` is `partial` or `unknown` when not exact. |
| `released` | A confirmed pre-send failure. | `cost_nusd` 0; the reservation is freed. |

`unknown` is a `cost_status` and `cost_source` tag, not a new settlement outcome. A paid call
with `cost_source: partial` settles `charged` at `reserved_nusd` with `cost_status: partial`.
An unknown outcome or a post-send failure settles `charged` at `reserved_nusd` with
`cost_status: unknown` and `cost_source: unknown`.

Under a daily cap, the daemon reads these rows for the local day before each paid call. It
admits the call when the charged cost, the open estimates of running calls and the new estimate
fit the cap. The shared workspace cap applies across providers and restarts, also when
`[rate_limiting] enabled = false`. An optional destination `max_cost_per_day` applies a second
cap to that destination plus historical paid rows without a destination attribution. A running
call to another destination does not use that cap. A
malformed or duplicate settlement row, or a paid permit without a settlement row, refuses
capped paid calls with `pricing_unavailable` until the next local day. A daemon that stops
during a paid call leaves such a permit. Mock and `local-test` calls write no paid ledger.

Two cases can refuse capped paid calls with `pricing_unavailable` for a different time:

- A corrupt permit row, for example one that is not valid JSON, can refuse them on its own local
  day and on the next one. The daemon also reads the permits of the day before.
- After an upgrade, a charged row from an earlier version can have no `reserved_nusd`. Its cost is
  then unknown, so it can refuse them until the next local day.

When a limit prevents dispatch, the daemon writes `provider.admission.refused` with the
attempt, provider, model, `destination_id` when resolved and reason. At debug level,
`provider.admission` records the provider, estimated input tokens, estimated cost in USD and
outcome. See [Completion rate limits](config.md#completion-rate-limits) for the settings.

The daemon log uses the same attempt and trace IDs in its `egress.request`, `egress.refused`,
`credential.lookup`, `provider.call`, `provider.retry`, `provider.fallback`, `provider.circuit`,
`provider.measure` and `broker.audit.degraded` records. `provider.fallback` carries `attempt_id`,
`trace_id`, `from`, `to`, `reason`, `hop_index` and `outcome`; `provider.circuit` carries
`attempt_id`, `trace_id`, `destination_id`, `provider_id`, `model`, `from_state`, `to_state`,
`cause`, `failure_count` and `open_until`. Static capability lookup, route resolution and privacy
planning emit no log record; journal rows and refusal reasons carry their outcome.

Before each send, the daemon measures the input tokens of the call and records `provider.measure`
at debug level with `attempt_id`, `provider`, `model`, `encoding` and `input_tokens`. The measure is
the larger of the prompt count and the count of the request messages and tools. An `o200k_base`
model is counted with the `o200k_base` tokenizer. A `claude-` or `gemini-` model, a model with
another encoding and a mock call use a length estimate, and `encoding` is `heuristic`. A tokenizer
error also falls back to the estimate and records `provider.measure` as a warning. The tokenizer
counts a run of more than 1,024 whitespace characters in parts, so the count can then differ by a few
tokens for each part. The text that the daemon sends does not change.

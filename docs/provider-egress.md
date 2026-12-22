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

## Tool rounds

Planning tool rounds replay in one of two provider modes. The mock route supports grouped-round
replay (`priorRound`): the next request carries the latest completed round's assistant message
and its tool results. The `openai-chat` route supports native conversation
(`nativeConversation`): the initial prompt stays immutable, completed turns or rounds replay as
assistant and tool messages, and control text travels in `roundInstruction`.

The `openai-chat` request adds `tools`, `tool_choice` (`auto` or `none`), and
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
`max_tool_rounds > 1`, a digest-pinned planning image, and the `openai-chat` route selected through
`[ai]` or the environment. The route destination entry must include `purposes = ["generation"]`,
`system.allow_net` must match its origin, and `max_classification` must be `restricted`. Engaged
rounds carry portal content and are admitted as `restricted` even when the portal listing is empty.
Each round is a separate `broker.egress.allowed` authorization with its own payload digest and
permit ordinal, and each transport retry gets its own permit ordinal. Every round also applies the
same credential brokerage and paid-budget admission as another provider call. The round response
screens every decoded key and string, including tool-call IDs, refusal, reasoning details, raw
tool calls and nested arguments, for the credential before release.

When the destination ceiling is below `restricted`, no destination matches, `system.allow_net` does
not permit the route, or the selected route does not resolve, the daemon journals
`planning.tools.skipped` with `reason: "classification_exceeds_destination"` and continues on the
single-call planning path. That path applies its own destination and classification checks before
it sends the base prompt. A selected route without a tool-round replay mode journals
`planning.tools.skipped` with `reason: "provider_unsupported"` and also continues on the single-call
path.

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
| Logical calls per attempt | One. Retries of that call count against `ai_retry.max_attempts`. |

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

Only HTTP `429` and a connection that failed before the request was written are retried. Each
retry journals a new `broker.egress.allowed` row with the next `ordinal`. The default is 3
attempts. `max_attempts = 1` disables retries.

The daemon log records each retry as `provider.retry` with `ordinal`, `delay_ms` and `cause`. The
`cause` is `status_429` for an HTTP `429` answer and `pre_send_dial` for a connection that failed
before the request was written.

After the request is written, a lost reply, a timeout or an HTTP `5xx` answer ends the call with
`outcome_unknown`. The provider may have done the work and charged for it. The daemon does not
send the request again. Check the provider account before you run the attempt again.

## Refusal reasons

A refusal exits 1 and prints the reason in the result.

| Reason | Cause | Action |
| --- | --- | --- |
| `destination_unregistered` | No registry entry matches the endpoint origin. | Add a `[[security.egress.destinations]]` entry. |
| `net_permission_denied` | `system.allow_net` has no matching host. | Add the host, or the host and port. |
| `purpose_not_allowed` | The entry does not list `generation`. | Add `generation` to `purposes`. |
| `classification_exceeds_destination` | The attempt data class is above `max_classification`. | Raise `max_classification` only if the destination may receive that data. |
| `portal_binding_stale` | A planning tool round stopped because the run-bound portal binding was stale or revoked. | Submit the portal request again with a new trace ID. |
| `context_budget_exceeded` | A planning tool round exceeded its prompt budget. | Reduce the prompt or skill content, or raise the budget. |
| `payload_too_large` | The request body is larger than `max_payload_bytes`. | Use a shorter prompt or raise the cap. |
| `profile_unsupported` | The profile is not `local-test`, `deepseek` or `openai`. | Use a supported profile. |
| `profile_mismatch` | The model, endpoint, headers or key variable do not match the profile. | Remove the overrides, or use the profile's own values. |
| `credential_missing` | The key variable is empty and the Secret Service has no item. | Set the variable before you start the daemon, or store the key. |
| `credential_unavailable` | The key is not valid, or the Secret Service is locked, absent or slow. | Check the key format, unlock the collection or set the variable. |
| `address_not_allowed` | The host resolved to a private, special or mixed address. | Check DNS for the provider host. |
| `redirect_refused` | The provider answered with a redirect. | Use the final endpoint in the configuration. |
| `response_too_large` | The response is larger than the response limit. | Lower `ai.max_tokens` or raise `max_response_bytes`. |
| `response_invalid` | The response does not parse, holds the key, or exceeds a completion limit. | Check the endpoint and the model output size. |
| `provider_error` | The provider answered with an HTTP `4xx` status, or every attempt got `429`. | Check the key, the provider account and its rate limit. |
| `content_restricted_to_route` | The call carries tool-round or portal content and must not change route. | Retry only on the same route. |
| `fallback_policy_downgrade` | A fallback hop would lower the data classification ceiling. | Raise the hop destination ceiling or use a matching route. |
| `fallback_destination_unregistered` | A fallback hop has no registered destination entry. | Register the hop destination and add it to `allow_net`. |
| `fallback_credential_missing` | A fallback hop has no available credential. | Set the hop credential before you start the daemon. |
| `fallback_budget` | A fallback hop exceeds a remaining daily budget cap. | Reduce the limit or wait for the next local day. |
| `fallback_circuit_open` | Every fallback hop has an open circuit or a cooldown. | Wait for the reset timeout or check the route health. |
| `fallback_privacy_unenforceable` | A hop cannot enforce the required privacy pins or one upstream pin. | Set one matching `only` and `order` provider pin. |
| `fallback_unsupported` | A fallback hop names a provider that this build does not port. | Use a ported provider target. |
| `circuit_open` | The route circuit is open after repeated failures. | Wait for the reset timeout or fix the route. |
| `route_cooldown` | The route is in a cooldown after a rate limit. | Wait for the cooldown to expire. |
| `provider_auth_failed` | The provider rejected the credential. | Check the provider key and its account. |
| `provider_billing_failed` | The provider reported insufficient credits or a spent budget. | Add credits or raise the account limit. |
| `moderation_blocked` | The provider moderation or guardrail policy refused the request. | Change the prompt content. |
| `unsupported_call_option` | The model capability does not support a requested call option. | Remove the option or choose another model. |
| `calls_per_minute_exceeded` | The call window reached its limit. | Wait for the minute window to expire. |
| `tokens_per_hour_exceeded` | The estimated input exceeds the remaining tokens in the hour window. | Shorten the prompt or wait for the hour window to expire. |
| `budget_exceeded` | The estimate is larger than the day's remaining paid budget. | Reduce the output limit or wait for the next local day. |
| `destination_budget_exceeded` | The estimate is larger than the destination's remaining local-day paid budget. | Reduce the output limit, wait for the next local day, or raise the destination `max_cost_per_day`. |
| `pricing_unavailable` | The daemon cannot price the estimate or determine the cost of a paid call today. | Check the model and the day's provider activity. |
| `audit_unavailable` | The journal did not acknowledge a provider row, or the daemon could not read the day's paid calls. | Run `exactl log verify` and check the disk. |
| `scope_denied` | The worker asked outside its task, with a different prompt or call site, or a second time. | Use `--task complete` and one prompt file. |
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
the key or the prompt text.

For a priced completion, both `llm.call.completed` and `llm.usage` record `cost_usd` in USD,
including zero. The completed row also stores the cost in its `cost_usd` column. The daemon
uses the built-in rates for the profile and exact model in the reply. Examples include
`deepseek-flash`, `deepseek-v4-pro` and `gpt-6-luna`. For `local-test`, an unlisted model,
or usage with no applicable rate, both payloads carry `cost_status` set to `unknown`.
The completed row then has a null cost column.

A paid `deepseek` or `openai` call writes a paid ledger in the journal. The first
`broker.egress.allowed` row of the call adds `call_id`, `billing` set to `paid`, `profile`,
`estimate_nusd` (the admitted estimate in nano-USD), `budget_day`, the local date of admission,
and `destination_id`. A retry permit adds only the same `call_id`. The terminal batch adds one
`provider.call.settled` row with `call_id`, `budget_day`, `destination_id` and `outcome`:

| Outcome | When | Cost |
| --- | --- | --- |
| `charged` | A priced reply. | `cost_nusd`, the reply cost in nano-USD |
| `released` | A failure before the request was written, or a definitive answer without a completion. | `cost_nusd` 0 |
| `unknown` | An unpriced reply, or a request that was written without a valid answer. | `cost_status` set to `unknown` |

Under a daily cap, the daemon reads these rows for the local day before each paid call. It admits
the call when the charged cost, the open estimates of running calls and the new estimate fit the
cap. The shared workspace cap applies across providers and restarts, also when
`[rate_limiting] enabled = false`. An optional destination `max_cost_per_day` applies a second
cap to that destination plus historical paid rows without a destination attribution. An
`unknown` outcome, or a paid permit without a settlement row, refuses capped paid calls with
`pricing_unavailable` until the next local day. A daemon that stops during a paid call leaves such
a permit. Mock and `local-test` calls write no paid ledger.

When a limit prevents dispatch, the daemon writes `provider.admission.refused` with the
attempt, provider, model, `destination_id` when resolved and reason. At debug level,
`provider.admission` records the provider, estimated input tokens, estimated cost in USD and
outcome. See [Completion rate limits](config.md#completion-rate-limits) for the settings.

The daemon log uses the same attempt and trace IDs in its `egress.request`, `egress.refused`,
`credential.lookup`, `provider.call`, `provider.retry` and `broker.audit.degraded` records.

Before each send, the daemon measures the input tokens of the call and records `provider.measure`
at debug level with `attempt_id`, `provider`, `model`, `encoding` and `input_tokens`. The measure is
the larger of the prompt count and the count of the request messages and tools. An `o200k_base`
model is counted with the `o200k_base` tokenizer. A `claude-` or `gemini-` model, a model with
another encoding and a mock call use a length estimate, and `encoding` is `heuristic`. A tokenizer
error also falls back to the estimate and records `provider.measure` as a warning.

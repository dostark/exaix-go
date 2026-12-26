# Mock provider

The mock provider answers completions inside the daemon. It reads no provider key, opens no network
connection and needs no destination entry. Use it to run attempts, tests and recorded scenarios
without a paid provider. The worker sees the same `provider_complete` channel as with a remote
provider. The [provider egress guide](provider-egress.md) describes that channel and the remote
routes.

## Select the mock

The daemon selects the provider once, at startup, in this order:

1. `EXA_LLM_PROVIDER`, when it is set and not empty. The daemon trims and lowercases the value.
2. `[ai] provider`.
3. `mock`, when neither names a provider.

The selected name then decides the route:

| Name | Result |
| --- | --- |
| `mock` | The mock route. |
| `openai-chat` | The compatible remote route of the [provider egress guide](provider-egress.md). |
| `openrouter` | The OpenRouter route of the [provider egress guide](provider-egress.md#openrouter-route-and-fallback). |
| `ollama`, `anthropic`, `openai`, `google`, `claude-cli`, `opencode-cli`, `codex-cli` | The start stops with `provider_unsupported`. This build does not implement these providers. |
| Any other name | The mock route. The daemon logs `provider.selection` as a warning, with `fell_back` set to `true`. |

`EXA_LLM_MODEL` overrides `[ai] model`. For the mock, the model only names the route in the
provider ID, for example `mock-pattern-mock-model`. The reply model is always `mock-model`. A mock
selection with an `[ai.compatible]` block stops the start with `profile_mismatch`.
A value of `EXA_CAPTURE_FIXTURES_DIR` that is not empty stops the start with `capture_unsupported`,
because this build cannot capture fixtures.

```bash
EXA_LLM_PROVIDER=mock exaix daemon --config exa.config.toml
exactl attempt run --image <ref@sha256:...> --task complete --prompt-file prompt.txt -o json
```

`exactl daemon status` shows the selection as `Provider: mock (env)` or `Provider: mock (config)`.
The daemon log records `provider.selection` with `provider`, `model`, `source` and `fell_back`.
The record is a warning when an unknown name fell back to the mock, and an info record otherwise.

## Strategies

`[ai.mock] strategy` selects the reply. The default is `recorded`.

| Strategy | Reply |
| --- | --- |
| `recorded` | The recorded fixture of the call site or the prompt. Without fixtures it answers as `pattern`. |
| `pattern` | The built-in pattern table. Its last entry matches every prompt, so it always answers. |
| `scripted` | `Default mock response`. |
| `slow` | `Default mock response`, after `delay_ms`. |
| `failing` | A refusal of each call with `mock_failing`. |

```toml
[system]
root = "."

[ai.mock]
strategy = "slow"
delay_ms = 250
```

| Setting | Default | Meaning |
| --- | --- | --- |
| `strategy` | `recorded` | The strategy of the table above. |
| `fixtures_dir` | none | The fixture directory of `recorded`. |
| `strict` | `false` | Strict mode. `MOCK_STRICT` overrides it. |
| `delay_ms` | 100 | The wait of `slow`, in milliseconds. It must be larger than 0. |
| `error_message` | A built-in text | Accepted for compatibility. The daemon does not return or journal it. |

A mock call is subject to the calls and tokens limits of
[Completion rate limits](config.md#completion-rate-limits). It has no paid exposure, so the daily
cost cap never refuses it.

## Recorded fixtures

With `strategy = "recorded"`, the daemon loads the fixtures of `fixtures_dir` once, at startup.

```toml
[system]
root = "."

[ai]
provider = "mock"

[ai.mock]
strategy = "recorded"
fixtures_dir = "fixtures"
```

- `fixtures_dir` is relative to the workspace root, or an absolute path inside it.
- The daemon reads the top-level `*.json` regular files in byte order of the file name. It skips
  other files and symlinked files, and refuses a symlinked directory or a path outside the root.
- A missing or empty directory gives no fixtures. The mock then answers as `pattern`.
- An invalid fixture stops the start with `mock_fixture_invalid`. The message names the file.
- The directory holds at most 4,096 entries. Each fixture file holds at most 1 MiB, and the
  `*.json` files together at most 64 MiB. A directory over a limit stops the start.

The daemon log records `mock.fixtures.loaded` with `count` and `dir_digest`, the SHA-256 of the
configured directory text.

### Fixture format

One file holds one recorded call:

```json
{
  "promptHash": "666c6cb4bdada25b",
  "promptPreview": "Summarize the release",
  "response": "The release adds the mock provider.",
  "model": "recorded-model",
  "tokens": {"input": 12, "output": 9},
  "cost_usd": 0.0001,
  "recordedAt": "2026-12-01T00:00:00.000Z",
  "callSite": {"scenarioId": "smoke", "stepId": "plan", "callIndex": 0},
  "expectedInput": {"promptIncludes": ["release"]}
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `promptHash` | Yes | The hash of the recorded prompt. |
| `promptPreview` | Yes | The start of the recorded prompt. |
| `response` | Yes | The reply content. |
| `model` | Yes | The recorded model. The reply model stays `mock-model`. |
| `tokens` | Yes | `input` and `output`, as numbers. |
| `recordedAt` | Yes | The recording time, as a string. |
| `callSite` | No | `scenarioId`, `stepId`, `callIndex` and an optional `flowStepId`. |
| `cost_usd` | No | A finite cost of 0 or more. `llm.call.completed` and `llm.usage` record it. |
| `error` | No | A non-empty recorded failure. A call-site hit refuses with `mock_recorded_failure`. |
| `expectedInput` | No | Checks on the prompt. See below. |
| `toolCalls`, `capture` | No | Decoded and checked. A completion does not use them. |

Other top-level members are allowed and ignored.

`promptHash` is two 32-bit values over the UTF-8 bytes of the prompt, as 16 lowercase hex
digits. The first value starts at 0 and becomes `first × 31 + byte` for each byte. The second
starts at 5381 and becomes `(second × 33) XOR byte`. Both wrap at 32 bits. The example hash is the
hash of `Summarize the release notes.`

`expectedInput` accepts `promptIncludes` and `promptExcludes`, which are lists of substrings that
the prompt must hold or must not hold. A completion has no earlier turn and no tool round, so
`priorTurnResultIncludes`, `priorRoundCalls`, `priorRoundArtifactIds` and
`expectedParallelDisabled = true` always fail. A failed check refuses with
`mock_expectation_failed`.

### Lookup

The daemon finds the fixture of a call in this order:

1. When the attempt has a call site, the first fixture with the same call site. An absent and an
   empty `flowStepId` are the same.
2. Otherwise, the first fixture with the hash of the prompt.
3. Otherwise, the first fixture whose `promptPreview` starts the prompt, or that the prompt starts.

A prompt lookup does not check `error`. When no fixture matches, the pattern table answers. In
strict mode, the call is refused with `mock_no_recording`.

## Call sites

A call site selects the fixture of one recorded call. Write it to a file and pass it with
`--call-site`:

```json
{"scenarioId":"smoke","stepId":"plan","callIndex":0}
```

```bash
exactl attempt run --image <ref@sha256:...> --task complete --prompt-file prompt.txt \
  --call-site call_site.json -o json
```

`flowStepId` is optional. The file has at most 4,096 bytes. `callIndex` is a whole number from 0
to 2^53 − 1. The daemon stages the call site read-only as `call_site.json`, next to the prompt. The
worker sends it back with its completion request. The daemon answers `scope_denied` when the
worker's call site differs from the admitted one. The call site selects only a fixture, never a
provider, destination, model or classification. A remote route ignores it.

### Request intake call sites

Request intake calls the mock before any run exists. It sends the assessment call in `llm` mode,
and in `hybrid` mode when the heuristic score is at or above `minimum` and below `proceed`. It
sends the enrichment call for a request in the enrichment band with `auto_enrich = true`, in
every mode. Each call has a call site that no command passes:

| Field | Value |
| --- | --- |
| `scenarioId` | The request ID, the file name without `.md`, for example `request-33333333` |
| `stepId` | `intake` |
| `callIndex` | `0` for the assessment, `1` for the enrichment |

A recorded assessment fixture for the request created with `--trace-id
33333333-3333-4333-8333-333333333333` has this call site:

```json
{"scenarioId":"request-33333333","stepId":"intake","callIndex":0}
```

Its `response` is the assessment JSON, for example
`{"score":80,"level":"good","issues":[],"recommendation":"proceed"}`.

Without a matching fixture, `recorded` answers as `pattern`. That reply is not an assessment, so
the gate journals `request.quality_gate.failed` with the cause `response_invalid`.

## Drift

When the prompt of a call-site hit has another hash than the fixture, the daemon still replays the
fixture. It journals `mock.fixture.drift` with `attempt_id`, `call_site`, `expected_hash` and
`actual_hash` in the terminal batch of the call. Record the fixture again when drift appears.

The daemon also rates the drift of the run: the drifted calls divided by the calls whose call site
found a fixture since the daemon started, including calls that the fixture then refused. A call
site without a fixture does not count. The first time that rate is above 0.2, the
daemon log records one `mock.drift.threshold` warning with `attempt_id`, `trace_id`,
`call_site_lookups`, `drifted_calls`, `drift_rate`, `threshold` and `call_sites`, the call site of
each drifted call. A rate of exactly 0.2 does not warn, and later calls in the run log no second
warning. Record the fixtures of `call_sites` again.

```bash
exactl log list --db ./.exa/journal.db --filter mock.fixture.drift -o json
```

## Strict mode

`MOCK_STRICT=1` or `[ai.mock] strict = true` turns on strict mode. When `MOCK_STRICT` is set, it
wins: any value other than `1` turns strict mode off. In strict mode:

- Two fixtures with the same call site stop the start with `mock_fixture_invalid`.
- A recorded call without a matching fixture is refused with `mock_no_recording`.

Strict mode has no effect when the mock has no fixtures.

## Journal and log records

A mock call journals `llm.call.started`, then `llm.call.completed` and `llm.usage`, or
`llm.call.failed`, under the trace of the attempt. Usage is 100 input and 200 output tokens. No
egress row and no paid ledger row is written. At debug level, the daemon log records `mock.reply`
with `attempt_id`, `trace_id`, `strategy` and `outcome`.

## Refusal reasons

A refused call reaches the worker as `provider_error`. The `error` field of `llm.call.failed`
keeps the mock reason:

| Reason | Cause | Action |
| --- | --- | --- |
| `mock_failing` | The strategy is `failing`. | Select another strategy. |
| `mock_no_recording` | Strict mode found no fixture for the call. | Add the fixture, or turn off strict mode. |
| `mock_recorded_failure` | The call-site fixture records an `error`. | Use another fixture for the call site. |
| `mock_expectation_failed` | The prompt fails the `expectedInput` checks of its fixture. | Correct the prompt or the fixture. |

A `slow` call that the attempt cancels during its wait fails with `cancelled`.

These reasons stop the start:

| Reason | Cause |
| --- | --- |
| `mock_fixture_invalid` | A fixture is not valid, or strict mode found two fixtures for one call site. |
| `provider_unsupported` | The selected provider is known, but this build does not implement it. |
| `capture_unsupported` | `EXA_CAPTURE_FIXTURES_DIR` is set and not empty. |
| `profile_mismatch` | The mock selection has an `[ai.compatible]` block. |

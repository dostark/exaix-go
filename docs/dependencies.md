# Dependency and parser decisions

## Locked references

| Layer | Version | Source |
| --- | --- | --- |
| TypeScript YAML | `@std/yaml@1.2.0` | snapshot `deno.lock`, `jsr:@std/yaml@^1.2.0` |
| TypeScript TOML | `@std/toml@1.0.11` | snapshot `deno.lock`, `jsr:@std/toml@^1.0.11` |
| Go YAML | `github.com/goccy/go-yaml v1.19.2` | Go module proxy, MIT |
| Go TOML | `github.com/pelletier/go-toml/v2 v2.4.3` | Go module proxy, MIT |
| Go logging | `log/slog` | pinned Go 1.27.4 distribution |

`golang.org/x/vuln`, `golang.org/x/tools`, `golang.org/x/mod`, `golang.org/x/sync`,
`golang.org/x/sys` and `golang.org/x/telemetry` are pinned tool or indirect modules under
their BSD-3-Clause licences. `github.com/google/go-cmp` is an indirect BSD-3-Clause test
dependency.

Only these modules may be imported directly: the standard library, this module, the two
libraries above. The `default` rule in `.golangci.yml` enforces the list through
`depguard`. Adding a module means a decision here and a rule change in the same commit.

## Decision

- **YAML:** use `goccy/go-yaml` with the presence-aware normalization in
  `tools/parsers`. It matches the reference on `yes`, `on`, duplicate keys, multiline
  strings, invalid documents, null and absent values. It diverges on `0o12`, `1e3`,
  dates and integers above 2^53. Those are recorded D28-pending corrections.
- **TOML:** use `pelletier/go-toml/v2`. It preserves offset datetimes, local datetimes,
  local dates and local times, and it rejects duplicate keys. The reference accepts
  duplicate TOML keys and converts local values to host-local Dates. Those are recorded
  D28-pending corrections.
- **Validation:** a presence-aware wrapper is required because neither library alone
  keeps absent and null distinct. The wrapper adds no transformation without a case in
  [parser_cases.json](../port/decisions/parser_cases.json).
- **Logging:** use standard-library `log/slog` from the pinned distribution. No external
  logging module is added.

## Rejected alternatives

- `gopkg.in/yaml.v3`: resolves YAML 1.1 booleans such as `yes` and `on` as booleans,
  which fails the reference cases.
- `sigs.k8s.io/yaml`: routes YAML through JSON and loses typed date and integer values.
- `github.com/BurntSushi/toml`: older API and no typed local date/time preservation in the
  decoded map.
- A handwritten YAML tokenizer: deferred. The measured divergence set is small, and the
  wrapper records each correction as a regression case.

## Evidence

`tools/parsers` replays 22 cases from `../port/decisions/parser_cases.json`. The tests reject
a seeded scalar coercion, a different error category and an unapproved difference. They
also prove that missing and null remain distinct. The D28 cases carry their reference
outcome and await the owner decision recorded in the Step 10 cutover.

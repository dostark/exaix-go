# Dependencies

## Pinned modules

| Layer | Version | Source |
| --- | --- | --- |
| Go YAML | `github.com/goccy/go-yaml v1.19.2` | Go module proxy, MIT |
| Go TOML | `github.com/pelletier/go-toml/v2 v2.4.3` | Go module proxy, MIT |
| Go logging | `log/slog` | pinned Go 1.27.4 distribution |

`golang.org/x/vuln`, `golang.org/x/tools`, `golang.org/x/mod`, `golang.org/x/sync`,
`golang.org/x/sys` and `golang.org/x/telemetry` are pinned tool or indirect modules under
their BSD-3-Clause licences. `github.com/google/go-cmp` is an indirect BSD-3-Clause test
dependency.

Only these modules may be imported directly: the standard library, this module and the two
parser libraries above. The `default` rule in `.golangci.yml` enforces the list through
`depguard`. Adding a module means a decision here and a rule change in the same commit.

## Decision

- **YAML:** use `goccy/go-yaml`. The schema entry point accepts a single UTF-8 document.
  The lexer checks its document markers and counts anchors and aliases before unmarshaling.
  A syntax diagnostic can report a line and column. It omits document contents.
- **TOML:** use `pelletier/go-toml/v2`. It preserves offset datetimes, local datetimes,
  local dates and local times, and it rejects duplicate keys.
- **Validation:** the schema entry points check input bytes before parsing. The TOML and YAML
  entry points check depth and collection size while constructing the normalized value from
  the parser result. The normalized value keeps absent and null distinct.
- **JSON:** use `encoding/json/jsontext` to reject duplicate names and enforce depth and
  collection limits during token decoding. Raw objects and maps preserve case-sensitive keys.
  Typed schemas use case-sensitive field matching by default and can reject unknown members.
- **Authority digest:** `EnvelopeDigest` hashes the canonical JSON of a bounded authority envelope.
  It uses [RFC 8785](https://www.rfc-editor.org/rfc/rfc8785.html) via the standard library.
- **Logging:** use standard-library `log/slog` from the pinned distribution. No external
  logging module is added.

## Rejected alternatives

- `gopkg.in/yaml.v3`: resolves YAML 1.1 booleans such as `yes` and `on` as booleans.
- `sigs.k8s.io/yaml`: routes YAML through JSON and loses typed date and integer values.
- `github.com/BurntSushi/toml`: older API and no typed local date and time preservation in
  the decoded map.
- A handwritten YAML tokenizer: deferred. The measured difference set is small, and the
  wrapper records each correction as a regression case.

## Evidence

`tools/parsers` runs the cases in [parser_cases.json](../port/decisions/parser_cases.json)
through the YAML and TOML schema entry points. The tests reject a
seeded scalar coercion, a different error category and an unapproved difference. They also
prove that missing and null remain distinct.

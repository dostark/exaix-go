# Dependencies

## Pinned modules

| Layer | Version | Source |
| --- | --- | --- |
| Go YAML | `github.com/goccy/go-yaml v1.19.2` | Go module proxy, MIT |
| Go TOML | `github.com/pelletier/go-toml/v2 v2.4.3` | Go module proxy, MIT |
| Go JSON | `encoding/json/v2` and `encoding/json/jsontext` | pinned Go 1.27.4 distribution |
| Go Unicode | `golang.org/x/text v0.42.0` (`unicode/norm` only) | Go module proxy, BSD-3-Clause |
| Go logging | `log/slog` | pinned Go 1.27.4 distribution |

`golang.org/x/vuln`, `golang.org/x/tools`, `golang.org/x/mod`, `golang.org/x/sync`,
`golang.org/x/sys` and `golang.org/x/telemetry` are pinned tool or indirect modules under
their BSD-3-Clause licences. `github.com/google/go-cmp` is an indirect BSD-3-Clause test
dependency.

Only these modules may be imported directly: the standard library, this module and the two
parser libraries above. The `default` rule in `.golangci.yml` enforces the list through
`depguard`. Adding a module means a decision here and a rule change in the same commit.
The `l0` rule replaces the `default` rule for `internal/core/l0`. It also allows
`golang.org/x/text/unicode/norm`.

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

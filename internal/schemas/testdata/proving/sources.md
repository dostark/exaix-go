# Proving decoder fixtures

The fixture values come from these sources at reference revision `a956e0c8a`.

| Fixture | Source |
| --- | --- |
| `guardrail_defaults.toml` | The empty object in `guardrail-config-defaults` in `packages/schemas/tests/guardrail_test.ts`, encoded as TOML. |
| `guardrail_config.toml` | The guardrail block in `docs/user_guide/security-and-safety.md`, scoped to the block body. |
| `guardrail_policy.toml` | The documented policy block, with optional fields omitted as in `guardrail-policy-defaults`. |
| `guardrail_explicit.toml` | The input of `guardrail-config-roundtrip` in `packages/schemas/tests/guardrail_test.ts`, encoded as TOML. |
| `guardrail_severity.json` | The first accepted value in `guardrail-severity-schema` in `packages/schemas/tests/guardrail_test.ts`. |
| `opencode_permission.json` | The wildcard edit decision asserted by `packages/session/tests/opencode_permission_generator_test.ts`. |
| `step_manifest.yaml` | The second YAML block in `packages/flow/tests/fixtures/phase_step_manifest_parser/valid_manifest_plan.txt`. |

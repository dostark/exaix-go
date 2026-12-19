# Port inventory

An inventory classifies one TypeScript area before it is ported. Each entry is keyed by
the frozen repository-relative module and the exported symbol.

## Classes

- `keep`: the behavior moves with a planned or frozen suite. A version 2 inventory, used for the
  schemas area, names the Go decoder that reads the schema instead of a suite.
- `redesign`: the behavior moves with a named replacement and a spec test.
- `omit`: the behavior is not ported. Record the caller disposition.
- `move`: the behavior belongs to another phase. Record the target phase.

Every entry records a Factory concept, a reason and the known callers. A deliberately
empty caller set needs `audit.roots` and `audit.lookup`.

## Modes

```bash
make inventory        # classify planned evidence
make inventory-close  # require verified evidence
```

`classify` checks the schema, unique identities, the frozen export list and the
class-specific reference. It accepts planned evidence. `close` additionally requires a
successful replay for a kept suite, a passing spec test for a redesign, a disposition for
an omission and an existing phase for a move.

A version 2 keep entry binds its decoder to the frozen identity. The decoder name is the
module stem and the exported symbol, for example `config.ConfigSchema` for
`packages/schemas/src/config.ts:ConfigSchema`. `close` rejects a registered decoder that
another identity owns.

## Behavior evidence

The schemas area records the named tests that exercise each frozen identity in
[schema_evidence.json](schema_evidence.json). A keep row names its decoder and one oracle:

- `field-sensitivity`: the decoder runs in `TestKeptDecoderFieldSensitivity` or
  `TestRealFileFieldSensitivity`. The test changes each authored field and requires the
  decoded field of the same name to change alone.
- `differential`: an independent reference supplies the expected values.
- `example`: a hand-written test checks the accepted and rejected values. The row records
  why a field property does not apply.

A redesign row names the replacement and the spec test that proves it. `close` requires
every listed test to exist in the Go test tree and every spec test to appear in the results.
A non-field row must also name a positive test whose body contains the decoder name, or a
`mentions` token that the body contains. The token links a grouped test to the decoder.
The index declares `schema_version: 1` and the inventory area; a different version or area
fails closure.

The schemas package records the decoders that its property tests run in
[harness_schemas.json](../../internal/schemas/testdata/sensitivity/harness_schemas.json).
`close` requires the field-sensitivity rows and this manifest to name the same decoders, and
each row to name the harness test for its kind: `TestKeptDecoderFieldSensitivity` for a typed
subject and `TestRealFileFieldSensitivity` for a real-file kind.
`TestKeptHarnessManifestMatchesSubjects` keeps the manifest and the test subjects in step.

The example is [example.json](example.json). It keeps
`packages/core/src/planning/delegate_brief.ts:parseAcceptanceFromContent` through the
`acceptance-bullets` suite. `replay.json` records the verified generation.

## Storage tables

[storage_tables.json](storage_tables.json) classifies every kept SQLite table. `make inventory`
checks the row set, classes and references. `make inventory-close` also requires the recorded
evidence. Each row is listed here with its class and disposition:

| Database | Table | Class | Disposition |
| --- | --- | --- | --- |
| `journal.db` | `activity` | `keep` | Journal event store; written and read by the runtime. |
| `journal.db` | `leases` | `redesign` | Factory state moves to journal events or files. |
| `journal.db` | `reviews` | `redesign` | Factory state moves to journal events or files. |
| `journal.db` | `notifications` | `redesign` | Factory state moves to journal events or files. |
| `journal.db` | `pending_tool_confirmations` | `redesign` | Factory state moves to journal events or files. |
| `journal.db` | `provider_costs` | `omit` | Paid spend is the `provider.call.settled` journal rows. No Go code writes this table, so cost reports that read it do not show Go spend. |
| `journal.db` | `artifacts` | `move` | Catalog table deferred to the storage-sqlite port. |
| `journal.db` | `session_delegate_cycle_claims` | `redesign` | Factory state moves to journal events or files. |
| `journal.db` | `model_catalog` | `move` | Team-owned table deferred to the model-registry port. |
| `journal.db` | `model_pricing` | `move` | Team-owned table deferred to the model-registry port. |
| `journal.db` | `model_latency` | `move` | Team-owned table deferred to the model-registry port. |
| `journal.db` | `provider_rate_limit` | `omit` | The runtime uses the journal; no Solo consumer. |
| `journal.db` | `registry_refresh_audit` | `move` | Team-owned table deferred to the model-registry port. |
| `journal.db` | `model_benchmark` | `move` | Team-owned table deferred to the model-registry port. |
| `journal.db` | `skill_revisions` | `move` | Catalog table deferred to the storage-sqlite port. |
| `journal.db` | `skill_usage` | `move` | Catalog table deferred to the storage-sqlite port. |
| `journal.db` | `skill_revision_scopes` | `move` | Catalog table deferred to the storage-sqlite port. |
| `config.db` | `config_overrides` | `move` | Go reads the latest row and history; the storage-sqlite port owns the schema lifecycle and mutation. |
| `config.db` | `config_mcp_blocklist` | `move` | `config.db` stays with the config store in the storage-sqlite port. |
| `config.db` | `config_locked_keys` | `move` | `config.db` stays with the config store in the storage-sqlite port. |
| `eval-history` | `eval_schema_version` | `move` | `eval-history` is deferred to the scenario runner. |
| `eval-history` | `eval_runs` | `move` | `eval-history` is deferred to the scenario runner. |
| `eval-history` | `eval_run_steps` | `move` | `eval-history` is deferred to the scenario runner. |
| `eval-history` | `eval_criteria_results` | `move` | `eval-history` is deferred to the scenario runner. |
| `memory.db` | `memory_entries` | `redesign` | Go-only derived index; the canonical Memory files stay authoritative. |
| `memory.db` | `memory_fts` | `redesign` | Go-only derived FTS5 index; the canonical Memory files stay authoritative. |

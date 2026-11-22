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

The example is [example.json](example.json). It keeps
`packages/core/src/planning/delegate_brief.ts:parseAcceptanceFromContent` through the
`acceptance-bullets` suite. `replay.json` records the verified generation.

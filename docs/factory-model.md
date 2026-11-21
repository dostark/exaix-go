# Factory model and port classification

The port follows strategy D38. Every TypeScript area is classified before it is ported.

## Classes

| Class    | Meaning                                                        | Required evidence                          |
| -------- | -------------------------------------------------------------- | ------------------------------------------ |
| keep     | The behavior moves to Go with the same contract.               | A planned or frozen conformance suite.     |
| redesign | The behavior moves with a named replacement and new tests.     | A spec test and the replacement name.      |
| omit     | The behavior is not ported.                                    | The caller disposition and the reason.     |
| move     | The behavior belongs to another phase or component.            | An existing target phase.                  |

## Inventory

An inventory entry is keyed by the frozen repository-relative TypeScript module and the
exported symbol. Each entry records its class, Factory concept, reason and known callers.
An empty caller set names the audited roots and the lookup basis.

Classification accepts planned evidence. Closure requires verified evidence: a kept suite
that replays, a redesigned spec test that passes, an omit disposition, or a move target
that exists. A classification that is only planned does not close.

## Factory concepts

- Capability: what the system can do.
- Module: a replaceable implementation of a capability.
- Contract: the boundary between the composer and a module.
- Composition: the selection and wiring of modules for an edition.
- Evidence: tests, conformance results and recorded decisions.

## Port order

Classify first. Then port kept areas, redesign with a spec test, omit with a disposition,
or move with a target phase. Do not port an area whose class is missing.

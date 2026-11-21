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

## Security and the Factory lifecycle

Every Go phase has three design inputs: the Exaix architecture and functionality it
preserves, the Factory operation it serves, and the security control governing that
operation. Record the affected control ID, the component holding authority, and a
permitted and denied case in the phase plan. A pure transformation can identify its
untrusted inputs and decoding limits without acquiring runtime authority. D38 keeps
observed contracts. A permissive reference result that violates a control requires a
documented D28 disposition before it can become an acceptance fixture.

| Factory operation | Security contract for the Go implementation |
| --- | --- |
| Plan and admit work (F3, SEC-01/07) | Verify the immediate and originating principal, tenant, action, resource and policy revision. A valid wire claim alone grants nothing. Security denial ends that request. An eligible action can proceed automatically or wait for a scoped approval. Plan auto-approval requires repository opt-in and critic review. Privileged effects in shared or regulated deployments require an explicit human grant. Integration requires the independent human approval in the Factory design. |
| Execute an attempt (F5/F5a, SEC-04/05/06/08/09) | Give each attempt a dedicated OCI container, including Solo. A broker prepares verified inputs, supplies an isolated staging tree and mediates approved egress. Keep provider credentials, signer keys, validator holdouts and publication credentials outside the worker. Backend loss stops admission. |
| Validate and integrate (F1/F2/F8/F9, SEC-05/07/10) | The validator reads a quiescent candidate and protected checks under separate authority. Candidate code gets neither holdout storage nor the evidence writer. Bind the integration decision to the repository, target, base revision and candidate tree. A changed binding requires fresh checks and approval. Each child run has its own grant. For a remote target, require the forge to enforce the binding before merge and verify the queue outcome before reporting integration. |
| Record and recover effects (F4/F7, SEC-07/11) | Persist intent before dispatch. Bind each effect to its operation ID, approved inputs and current grant. After interruption, use an independent receipt or an attributable reconciliation. An unresolved external outcome stays parked. A retry budget cannot authorize another dispatch. |
| Produce evidence (F6/F6a, SEC-11/13) | Preserve the journal format and hash chain. Record redacted facts and protected references. A signed local checkpoint supports offline verification. Rollback detection requires a trusted prior checkpoint, and regulated retention requires independently enforced storage. |

Phase 247 defines the wire and persisted data, Phase 248 defines pure admission and
recovery rules, and Phase 249 scopes platform access, evidence writers and policy
loading. The mixed native addon shares the host's privileges and carries plain data
under D34. Standalone acceptance must exercise the real broker and deployed worker
before enabling the corresponding operation. These are implementation contracts.
The current Go bootstrap dispatches roles.

The [repository instructions](../AGENTS.md#required-context) link the Factory design,
security control register and port strategy in the initialized parent checkout.

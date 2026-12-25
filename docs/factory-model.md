# Factory model

The Factory is the workflow that Exaix runs for software work: it accepts requests, plans and admits work, executes isolated attempts, validates and integrates results, records effects and produces signed evidence.

This document defines the Factory architecture, state model, Go package contracts and security invariants. See [glossary.md](glossary.md) for term definitions and [layout.md](layout.md) for package import rules.

## At a glance

```mermaid
flowchart LR
  Ingress["Ingress\nCLI · TUI · Chat\nTracker · Peer Agent"]
  Spec["Specification\n(what & why)"]
  Phase["Phase (optional)\n(sequential slice)"]
  Plan["Immutable Plan\n& EARS Criteria"]
  Child["Child Step Requests\n→ Isolated Attempts"]
  Verify["Independent Validator\n& Reachability Closure"]
  Integrate["Human Integration Gate\n→ Serial/Forge Queue"]
  Retro["Async Retrospective\n(on friction)"]

  Ingress --> Spec --> Phase --> Plan --> Child --> Verify --> Integrate
  Spec -. "small / standalone" .-> Plan
  Integrate -. "optional" .-> Retro
```

**How the Go packages divide the work:**

| Package | Role | I/O allowed |
| --- | --- | --- |
| `internal/leaf` | Closed status enums, reference IDs and `ContentTrust` levels. | None |
| `internal/schemas` | Write-once data types, strict versioned decoders and state transition tables. | None |
| `internal/core/l0` | Pure deterministic Factory rules: state folds, policy evaluation, effect planning, evidence verification and dispatch checks. | None |
| `internal/core/l1` | Boundary adapters: journal encoding, content-addressed `RunDirectory`, validator views, policy activation and audited dispatch release. | Platform state only |

## Factory concepts

| Concept | Meaning |
| --- | --- |
| **Capability** | What the system can do. |
| **Module** | A replaceable implementation of a capability. |
| **Contract** | The boundary between the composer and a module. |
| **Composition** | The selection and wiring of modules for an edition. |
| **Evidence** | Tests, compatibility results and recorded decisions that prove a behavior. |

**Planning hierarchy:**

- **Specification** *(what and why)*: write-once contract from requirements elicitation and analysis (scope, decision ledger, EARS criteria, optional ADR candidates). Valid as a standalone deliverable without code.
- **Phase** *(optional sequential slice)*: one ordered delivery unit of a larger Specification (`depends_on`). Standalone Requests (such as chat messages or issues) skip Phase and go straight to a Plan.
- **Plan** *(how to execute one slice)*: write-once `RunSlot` artifact decomposing one Phase or standalone Request into ordered child step Requests and frozen acceptance criteria.

## Security and the Factory lifecycle

Every Factory operation binds three inputs: the Exaix behavior it preserves, the Factory operation it serves and the security control (`SEC-01`–`SEC-13`) that governs it. Each change records the affected control ID, the component that holds authority, and both a permitted and a denied case. A result that violates a security control is never an acceptance fixture.

| Factory operation | Security contract |
| --- | --- |
| **Ingress, plan and admit** (`SEC-01`, `SEC-07`) | Authenticate external ingress (chat, issue trackers, peer agents) at the Broker boundary and treat external payloads as `untrusted` data. Verify the immediate and originating principal, tenant, action, resource and policy revision — a wire claim alone grants nothing. Security denial ends that request. Every Plan undergoes independent critic review before the Plan gate; plan auto-approval requires repository opt-in and never covers privileged actions. |
| **Execute an attempt** (`SEC-04`, `SEC-05`, `SEC-06`, `SEC-08`, `SEC-09`) | Run every attempt in a dedicated OCI container, including Solo. The Broker prepares verified inputs, supplies an isolated staging tree and mediates approved egress. Provider credentials, signer keys, validator holdouts and publication credentials stay outside the worker. Provider calls follow one pinned route plan and the static capability table without catalog egress; each fallback hop rechecks destination ceiling, privacy pins and credential availability before its own permit, and each route has an isolated circuit breaker. Backend loss stops admission. Implementers may add new unit tests (TDD), while pre-existing tests, holdouts and CI/check configs remain tamper-protected. The [provider egress guide](provider-egress.md) shows the brokered model call. |
| **Validate and integrate** (`SEC-05`, `SEC-07`, `SEC-10`) | The validator inspects a quiescent read-only candidate and protected checks under separate authority. Candidate code receives neither holdout storage nor the evidence writer. For a multi-step Phase, child step runs merge to the parent working branch via automated checks using child-scoped policy decisions; an independent human approves the final assembled tree hash once. Each child run holds its own grant. A moved base or changed tree requires fresh checks and a new approval. |
| **Record and recover effects** (`SEC-07`, `SEC-11`) | Persist intent before dispatch and bind each effect to its operation ID, approved inputs and current grant. After interruption, reconcile using an independent receipt or authoritative target state. An unresolved outcome stays parked (`outcome_unknown`); retry budgets never authorize a duplicate dispatch. |
| **Produce evidence** (`SEC-11`, `SEC-13`) | Preserve the activity journal format and SHA-256 hash chain. Record redacted facts and protected references. Anchor signed checkpoints outside SQLite for offline verification. With a signing key in the Linux Secret Service, the daemon appends Ed25519-signed `journal.checkpoint` rows after every 256 acknowledged non-checkpoint rows and at a clean stop. `exactl log verify` checks the chain, each signature, the covered row and head, and one key identity; an exported mode `0600` checkpoint pin detects rollback, truncation behind the pinned checkpoint or a key change. Without the key the daemon reports `journal_signing=unavailable` and writes no checkpoint. A same-UID process that can read the unlocked Secret Service item remains a residual. |
| **Optional async retrospective** (`SEC-01`, `SEC-07`) | When journaled friction crosses configured thresholds, a gate or orchestrator may trigger an asynchronous retrospective run. Its proposals enter standard approval streams as human-gated requests; agents never silently rewrite their own rules. |

The data model records who may assert each field. Admission and recovery rules are pure functions of that data. Platform access, evidence writers and policy loading are scoped separately. The native addon shares the host's privileges and carries plain data only. Acceptance of an operation exercises the real broker and deployed worker before the operation is enabled.

## Where Factory state lives

Factory state uses **two stores** and **zero mutable database tables**:

1. **Write-once content files** — run specifications, acceptance criteria, policies, plans, evidence and escalation payloads are content-addressed files written via temp-file rename (crash leaves either the old state or the complete file).
1. **Append-only journal events** — every state change (run transitions, recorded/consumed decisions, approval grants, effect intents/outcomes, escalations) is an event in `activity_journal`. Each event carries the SHA-256 digest of its content file, so the hash chain covers the files too.

**State invariants:**

- **Fold, never read back views.** Current run state, per-step completion and the Reachability ledger are folds over journal events. Rendered status files are views and are never read back as truth.
- **Single-use fencing.** A consumer enforces single use in one journal write transaction: take the write lock, inspect prior events and append the new event. The journal sequence number is the fencing token that rejects stale writers.
- **Verify before trust.** Every reader verifies the recorded digest before trusting a workspace content file.
- **No side tables.** A database table other than the journal is allowed only for data files cannot keep crash-safe, committed in the same transaction as its journal event. The Factory uses no such table.

### Journal records

`activity_journal` is the logical contract; the physical SQLite table is `activity`. `l1.EncodeJournalRecord` builds one row without reading a clock or database.

- **Column order:** `id`, `trace_id`, `actor`, `actor_type`, `agent_role`, `runner_kind`, `action_type`, `target`, `payload`, `prompt_tokens`, `completion_tokens`, `cost_usd`, `cache_read_tokens`, `cache_creation_tokens`, `timestamp`, `prev_hash`, `row_hash`.
- **Payload & timestamp:** `payload` is exact UTF-8 JSON (`{}` when absent, byte order and whitespace preserved; caller redacts). `timestamp` is UTC with exactly three fractional digits (truncated, never rounded, e.g., `2026-02-03T04:05:06.007Z`).
- **Numeric defaults:** absent token counts are `0`; absent cost is `0` while explicit null cost is `NULL`; absent cache columns are `NULL`.
- **Hash chain:** `row_hash` is lowercase SHA-256 of `prev_hash`, `id`, `trace_id`, `actor`, `action_type`, `timestamp` and `sha256(payload)` joined by `\n` (no trailing newline). The first row has an empty `prev_hash`.
- **Typed events:** `l1.EncodeFactoryJournalEvent` sets `action_type` to the event type; `l1.EncodeSecurityJournalEvent` sets `action_type` to `factory.security.evaluated`. Both place correlation in `trace_id` and scope in `target`.
- **Synchronous store:** `journalstore.Store.AppendInputs` and `Store.Append` read the head and insert inside one `BEGIN IMMEDIATE` transaction. The ack (`l1.JournalAck` or `l1.AuditReceipt`) arrives only after COMMIT.
- **Head-linked sink:** `l1.AuditSink.Append` links the record to the head, recomputes the row hash and returns the committed `PrevHash` and `Digest`. `TrustedDispatch.ReleaseAfterAudit` releases the effect only when the receipt binds the record.
- **Single-use transaction:** `Store.WithWriteTx` runs `RunEvents`, the pure decision rule and `AppendFactoryEvents` in one transaction. The store enforces the rule itself. Factory actions are refused outside `AppendFactoryEvents`. One transaction binds one run. A second `factory.decision.consumed` of one decision anywhere in the journal is refused. A failed call, a panic or an early exit commits nothing. An identity that encoding would change, such as one with invalid UTF-8, is refused before it is stored. The free-text observed result of an effect is not an identity and keeps replacement characters. A security event whose decision reference, effect reference or policy revision would change is refused too. A consumed row that is not JSON refuses every consumption as a row mismatch. The store does not guard the consumption of approval grants.
- **Run events:** `AppendFactoryEvents` sets the trace to the run, and `RunEvents` reads only the closed Factory transition set.

## Factory data types

Write-once data types and strict decoders live in `internal/schemas`. Closed status enums and reference identifiers live in `internal/leaf`. Every decoded form requires `schema_version: 1` and rejects unknown keys. An [approval grant](#approval-grant-version-2) also has version 2.

| Factory concept | Go types (`internal/schemas`, `internal/leaf`) | Transition / view helpers |
| --- | --- | --- |
| Run | `schemas.Run`, `schemas.RunRequesterClaim`, `schemas.RunAgent`, `schemas.RunRepository`, `leaf.DeliverableKind` | |
| Run state | `leaf.RunState`, `schemas.RunTransition` | `schemas.RunStateTransitions`, `schemas.TerminalRunStates` |
| Specification | `schemas.Specification`, `schemas.SpecificationDecision`, `leaf.SpecificationID`, `leaf.PhaseID` | `l0.ResolveSpecificationHead` |
| Factory request | `schemas.FactoryRequest`, `schemas.IngressProvenance`, `leaf.IngressSourceKind` | `l0.DeriveIngressKey` |
| Child decision binding | `schemas.ChildDecisionBinding` | `schemas.ChildDecisionBinding.Validate`, `AllowsPath` |
| Acceptance criterion | `schemas.AcceptanceCriterion`, `schemas.ImplementerView`, `leaf.CriterionVisibility` | `schemas.ProjectImplementerView` |
| Decision | `schemas.Decision`, `schemas.DecisionScope`, `schemas.PlanScope`, `schemas.ActionScope`, `schemas.IntegrationScope`, `schemas.DecisionApprover`, `leaf.DecisionGate`, `leaf.DecisionOutcome` | |
| Approval grant & binding | `schemas.ApprovalGrant`, `schemas.ValidationBindingEntry`, `schemas.AuthorityBindingRecord`, `schemas.ApprovalGrantTransition`, `leaf.ApprovalGrantState` | `schemas.ApprovalGrantStateTransitions` |
| Effect | `schemas.EffectIntent`, `schemas.EffectPrecondition`, `schemas.EffectTransition`, `leaf.EffectKind`, `leaf.EffectStatus` | `schemas.EffectStatusTransitions` |
| Evidence | `schemas.Evidence`, `schemas.EvidenceResult`, `leaf.EvidenceCheckKind` | |
| Escalation | `schemas.Escalation`, `schemas.RequiredDecision`, `leaf.EscalationKind` | |
| Policy | `schemas.Policy`, `schemas.PolicyConfig`, `schemas.PolicyRule`, `schemas.PolicyIntegration`, `leaf.PolicyOutcome` | |
| Journal transition event | `schemas.FactoryEvent`, `schemas.FactoryEventType` | `schemas.FactoryEventTypes` |
| Reachability row | `l0.ReachabilityRow`, `l0.VerifiedWiring`, `l0.ExpectedReachability` | `l0.FoldReachabilityLedger`, `l0.CheckVerificationClosure` |
| Security event | `schemas.SecurityEvent`, `schemas.SecurityOutcome` | |

## Run, criterion and policy data

- **Run (`schemas.Run`):** Write-once content naming the requester as an untrusted claim; admission resolves subject and tenant from trusted bindings. Mutable fields (`state`, worker claim, terminal outcome) derive from journal events and are rejected as unknown keys on the content form.
- **Deliverable (`leaf.DeliverableKind`):** Every persisted Run requires `deliverable` to be one of `code_change`, `specification`, `brief`, `plan` or `investigation`. Only `code_change` permits implementer dispatch.
- **Run state (`leaf.RunState`):** A closed set that includes `completed` for an accepted non-code deliverable. `schemas.RunStateTransitions` owns the list of structurally valid moves. `schemas.TerminalRunStates` derives the terminal states from the absence of an outgoing move. The caller must check the authority for a guarded move before it records the event.
- **Acceptance criterion (`schemas.AcceptanceCriterion`):** EARS behavior statement with mandatory `visibility` (omission is rejected so hidden criteria never leak). `schemas.ProjectImplementerView` exposes hidden criteria to the implementer as references only — omitting text, check kind, digest and fixtures.
- **Policy (`schemas.PolicyConfig`):** Ordered `[policy]` rules and required integration checks. Operators cannot set a default allow outcome; unmatched requests default to `ask`, so an empty policy grants nothing.

## Decision, effect, evidence and escalation data

- **Decision (`schemas.Decision`):** Bound to one gate and scope:
  - *Plan scope:* the plan digest, every frozen criterion digest and the validator-owned holdout digests.
    The plan scope writes `holdout_digests` as a sorted array, including `[]` for an empty set.
    The decoder rejects null, repeated or malformed digests. An older decision that omits the field binds only the empty set.
  - *Action scope:* one operation on one resource.
  - *Integration scope:* repository, target ref, base revision and candidate tree (rejected if any is missing).
  - Consumption is recorded as a journal event, never mutated on the decision file.
- **Approval grant (`schemas.ApprovalGrant`):** Scoped metadata and `content_digest` with no stored state. `AuthorityBindingRecord.MatchesEnvelope` verifies the envelope digest.
- **Effect intent (`schemas.EffectIntent`):** Carries an idempotency key and preconditions; holds no stored status or observed result.
- **Evidence (`schemas.Evidence`):** Names the check kind, criterion ID, candidate tree hash and parent base revision.
- **Escalation (`schemas.Escalation`):** Names the required gate. An `interview_required` or `critic_limit` escalation also names the preallocated decision ID. An escalation ID must fit the run slot form: it starts with a lowercase letter or digit and then uses lowercase letters, digits and hyphens, at most 128 bytes. The journal records the resolution.
- **Factory events (`schemas.FactoryEvent`):** Version 1 transitions under `factory.`:
  `factory.run.state_changed`, `factory.decision.recorded`, `factory.decision.consumed`, `factory.grant.state_changed`, `factory.effect.intended`, `factory.effect.finished`, `factory.effect.outcome_unknown`, `factory.effect.reconciled`, `factory.escalation.resolved`, `factory.reachability.recorded`, `factory.reachability.wired`.
  Each event names `record_id` and `content_digest`. A parked or escalated run row can also carry `escalation_id` and `escalation_digest`. Both must be present together. A reachability row names the symbol key in `record_id` and its run in `run_id`. Earlier rows retain their original bytes. `EffectStatusTransitions` ensures an `outcome_unknown` effect exits only through reconciliation. `schemas.FactoryEventTypes` exports the closed set of the eleven transition types. It excludes `factory.security.evaluated`.
- **Security events (`schemas.SecurityEvent`):** Version 1 record of decision reference, optional effect reference, policy revision, outcome and cause.

The plan gate compares the decision with the exact holdout set from frozen validator inputs.
`ProjectImplementerView` is the allowlisted run and criteria payload. The implementer handoff serializes that payload and permitted attachments. Keep validator holdout contents, source references and digests out of its metadata and attachments.

## Specification, request and ingress data

- **Specification (`schemas.Specification`):** One immutable revision. It carries the specification and request identity, the problem, the reused includes/excludes scope, the decision ledger, the criterion IDs and optional ADR titles. A revision names the digest of the revision it supersedes. `DecodeSpecification` rejects null, unknown, duplicate and repeated keys, statuses and IDs.
- **Specification revision chain (`l0.ResolveSpecificationHead`):** Each revision arrives with its decoded content, its exact bytes and the reader-supplied digest. The rule decodes the bytes under `schemas.DefaultLimits` and requires the decoded value to equal the supplied struct. It recomputes SHA-256 over the bytes and rejects a mismatch. The batch must share one specification and request identity, chain without a gap or fork, have one root and yield one head. An empty batch, a second root, a cycle, a duplicate revision or a fork is rejected.
- **Phase (`schemas.Phase`):** One immutable delivery slice of a Specification. It carries the phase and specification identity, the pinned specification digest, the dependency list, the owner and the parent request. Optional design references name versioned design or ADR text. The active plan digest stays in the plan slot and its journaled decision. A self link and a repeated dependency are rejected.
- **Phase order (`l0.OrderPhases`):** Orders one specification's phase set topologically. Ready phases order by the byte order of the phase ID. The rule rejects an empty batch, an oversized batch or edge count, a mixed specification, a duplicate phase, a duplicate dependency, a missing endpoint, a self link and a cycle.
- **Stale plan (`l0.PhasePlanIsStale`):** Compares the pinned specification digest with the verified head digest. An equal digest is fresh. A different digest requires a new plan decision bound to the updated immutable revision. A head of another specification is rejected.
- **Factory request (`schemas.FactoryRequest`):** The untrusted envelope of one inbound request. It carries optional specification, phase and parent links, dependencies, the deliverable kind, the objective, the scope, provenance and the requester claim. `DecodeFactoryRequest` requires the schema version, request ID, known deliverable, objective, scope, provenance and requester. It rejects an authored trust field and always returns `untrusted`. A duplicate dependency ID is an error.
- **Ingress provenance (`schemas.IngressProvenance`):** The source category, a bounded source reference, an opaque external event ID, the sender claim and optional signature and trace references. The values are claims. The Broker verifies transport and resolves the principal and tenant.
- **Ingress key (`l0.DeriveIngressKey`):** Hashes the verified tenant, source kind, registered adapter identity and canonical event identity, in that order, after the `exaix.ingress.v1` domain tag. Each field carries a 4 byte length prefix. A field shift changes the key. Empty, padded or control-bearing identities and unknown source kinds are rejected. The key never includes the sender claim, display text or receipt reference.

## Reachability coverage

`l0.FoldReachabilityLedger` projects the recorded and wired events of one run in journal order. An equal repeat is idempotent. A conflicting evidence digest and wiring before recording are rejected. `l0.CheckVerificationClosure` compares the observed rows with the verified expected keys and their wiring evidence, step and consumer assertion. The caller verifies the approved plan digest separately; the closure uses that verified expectation for the run. A row closes only on its exact wiring digest. An observed row outside the approved plan is an error. A verified empty expectation may close. An absent expectation never closes.

The journal store reads the closed transition actions by `trace_id = run_id` in row order and excludes `factory.security.evaluated`. The producer and the verifier of these rows are not part of the store.

## Retrieved memory and content trust

Retrieved text is **data**, never an instruction, regardless of trust level.

- Decoders assign `leaf.ContentTrust` (`untrusted`, `reviewed_untrusted`, `operator_authored`) from the review record, never from a self-claimed field (an inline trust field is dropped as unknown).
- `reviewed_untrusted` applies only to a proposal with status `approved`, a human reviewer and a review timestamp. All stored learnings, automation-approved proposals and legacy records without classification decode as `untrusted` (fail closed).
- Only the consuming boundary assigns `operator_authored` from an authenticated operator source. Retrieval authorization stays with the consuming memory boundary.

## Factory rules

`internal/core/l0` implements pure, deterministic rules over Factory data. Each rule takes journal events, verified caller facts and a clock value — performing no file, network or clock I/O — and returns valid journal events, a security event or a typed error.

| Rule | `l0` functions | Contract |
| --- | --- | --- |
| **Run state** | `FoldRunState`, `TransitionRunState` | Folds state from `queued` and emits `factory.run.state_changed` on structurally valid moves. Terminal states (`integrated`, `completed`, `cancelled`, `escalated`, `failed`) have no outgoing moves. |
| **Plan gate** | `CompleteNonCodeRun`, `StartCodeExecution` | A verified human can accept a non-code deliverable from Planning or Awaiting Plan Approval. A code change starts from Awaiting Plan Approval after a scoped decision and current policy evaluation. |
| **Decision** | `ConsumeDecision` | Emits `factory.decision.consumed` for an approved decision matching run, gate and scope. Rejects missing decisions and double consumption. |
| **Approval grant** | `FoldApprovalGrant`, `ConsumeApprovalGrant` | Rejects revoked, expired, consumed or scope-mismatched grants (operation, tenant, resource, policy revision or digest). |
| **Policy** | `EvaluatePolicy`, `MatchResourcePattern` | Returns `denied`, `approval_required` or `approved` plus a security event (three stages below). |
| **Effect** | `DeriveIdempotencyKey`, `FoldEffectState`, `PlanEffectDispatch`, `RecordEffectOutcome`, `ReconcileEffect` | Hashes length-prefixed fields for idempotency. Finished effects return their recorded result; interrupted or `outcome_unknown` effects park until reconciled with a receipt. |
| **Evidence** | `VerifyIntegrationEvidence` | Requires a passing check of the required kind for every criterion on the exact target base and candidate tree. Stale evidence rejects the candidate; judged checks alone never satisfy integration. |
| **Escalation** | `RaiseEscalation`, `ResolveEscalationAndResume`, `EscalateUnresolvable` | A verified human answer to the active interview or critic-limit escalation resumes Planning on approval and cancels on rejection. An amendment keeps the decision open. Execution resume rechecks effect authority, policy and grant. Terminal escalation requires an orchestrator finding bound to the active cause and digest. |
| **Dispatch** | `EvaluateDispatch` | Returns `allowed`, `queued`, `blocked_policy`, `blocked_budget` or `blocked_grant`. A child run never reuses a parent or sibling approval; the broker derives decision reference and approver from the child run's own decision. A child dispatch names its root as a repository child (F9) or a plan step (F11), and an unclassified child is denied. A run without a parent carries no child classification. A plan-step child accepts only its broker binding, compares it with the separately admitted facts, and never accepts a separate approval or privileged authority. |

For a Planning reply, the caller authenticates the sender, verifies their authority for the decision, and supplies the canonical person identity, including its tenant when present. The rule checks it against the persisted decision and checks the park origin, escalation reference, gate, decision ID and scope. Commit the consumption, resolution and new run state in one journal transaction. A legacy park without the reference can resume an execution-origin workflow under its existing rules. A Planning reply or terminal escalation requires the reference.

For non-code acceptance, the plan scope uses the digest of the immutable deliverable and the digests of its accepted criteria. The caller derives this expected scope from verified frozen content, uses an empty holdout set, and supplies the verified owner or approver identity. Successful acceptance and code start both return a decision-consumed event followed by the new run state. The controller appends both in one journal transaction before release.

**Three-stage policy evaluation (`EvaluatePolicy`):**

1. **Authority:** Envelope digest matches raw envelope; principal, tenant, resource and action are registered; resource belongs to tenant; generation and policy revision are current; delegated requests stay inside delegated scope. Failure denies unconditionally (no approval can override).
1. **Policy rules:** Evaluates `security`, `repository` and `integration` namespaces by action and resource pattern (`deny` > `ask` > `allow`; unmatched uses default; malformed pattern denies).
1. **Gates and profile:** Auto-approved plans require repository opt-in and critic review and never cover privileged actions. Privileged actions in shared/regulated profiles require human approval. Integration requires an independent human approver (not the requester).

**Resource patterns (`MatchResourcePattern`):** case-sensitive exact resource, `*`, or whole segments followed by `/*`. Empty text, empty or `..` segments, NUL bytes and mid-segment wildcards are errors.

## Boundary adapters (`internal/core/l1`)

The `internal/core/l1` package wraps `l0` rules and `schemas` decoders with scoped platform-boundary adapters.

### Run content

`l1.RunDirectory` publishes immutable content under one run identity:

- **Namespace:** objects live at `runs/<run>/objects/<digest>`; slot descriptors live at `runs/<run>/slots/<kind>/<item>` (`kind` is closed: `request`, `run`, `plan`, `summary`, `evidence`, `escalation`, `specification` or `grant`) and are written last so readers see either absent or complete verified content. A specification slot uses the full lowercase content digest as its item, so each revision stays readable. A grant slot item is `grant-<uuid>`. Only grant slot descriptors can be listed and removed, and a removal keeps the object.
- `ParkForEscalation` publishes the decoded escalation at its run-scoped escalation ID before returning the park event. A retry with different bytes fails. The park and terminal rows keep the run content digest and carry the escalation content digest separately.
- **Idempotency & integrity:** equal bytes return `unchanged`; differing bytes for an occupied slot return `conflict` (preserving both); missing/mismatched objects return `corrupt`; payloads over `MaxRunContentBytes` fail before write. Slot visibility is not journal release.
- **Recovery (`l1.RecoverRunContent`):** holds the run writer lock and generation lease, removes only `.publish-<16-hex>` temporary files, preserves completed objects/descriptors, and reports unreferenced orphans and `IncompleteJournal` mismatches when a `RunRecoveryJournal` is supplied.

### Candidate and validator view

- `l1.TrustedCandidateBinding` binds tenant, run, attempt, generation, target Git base, candidate Git tree, verifier subject and optional content digest.
- `l1.OpenValidatorView` accepts only the validator role with an exact binding match and distinct, non-overlapping implementer/validator roots. It verifies any content digest and returns a read-only copy.
- `l1.AcceptValidatorEvidence` checks that every evidence record matches the view binding (run, verifier, target base, candidate tree) before passing base, tree and criteria to `l0.VerifyIntegrationEvidence`.

### Policy activation

- `l1.LoadTrustedPolicy` converts one host-verified `TrustedPolicyBinding` (tenant, source category/tenant, generation, expected revision, bytes) into an immutable startup snapshot. It fails closed with no fallback on missing authority, untrusted origin, tenant mismatch, malformed bytes or revision mismatch.
- An omitted `[policy]` section in valid trusted input becomes an empty ask-by-default policy, distinct from malformed input.
- Revision is the SHA-256 of canonical JSON over `schema_version`, `policy_id`, `default_outcome`, ordered rules and integration `required_checks` (excluding `digest`), invariant to key order.
- `ActivatedPolicy.Snapshot` returns a defensive copy; `Revision` feeds `l0.VerifiedAuthority.ExpectedPolicyRevision`. Activation logs `policy.activated` (info) or `policy.activation_rejected` (warn, bounded category, no paths or policy bytes) with `trace_id`, separate from `factory.security.evaluated`.

### Protected release

The host supplies the admitted deliverable and classifies the exact registered operation as `implementer` or `other_work`. Planning and review use `other_work` and still pass the policy and approval checks. Dispatch with an unknown purpose or deliverable is denied.

- `l1.TrustedDispatch` binds one `ActivatedPolicy` to one host-verified dispatch identity (tenant, resource, run, attempt, generation, decision, expected operation). `NewTrustedDispatch` rejects tenant or policy-revision mismatches.
- `ReleaseAfterAudit` builds the `l0` input from that binding (never trusting caller-supplied decisions or flags), overwrites the authority revision with the activated revision, derives child-run approver/decision from the child decision, and proceeds only on `DispatchAllowed`.
- On allow, it encodes `factory.security.evaluated` and obtains an audit sink receipt. The effect callback runs only when record ID, digest, operation reference and a positive sequence all match and the caller remains active, holding its scoped lease until return.
- A plan-step child carries `l1.TrustedDispatchBinding.ChildClass` and `ChildStep`. `ChildStep` separates the broker binding from the admitted facts. The dispatched run request and working branch must match the binding. The release applies the effect only after the exact operation scope and a matching receipt. A denied binding or path never reaches the effect.

## Child decision binding

The binding is the broker-minted scope of one plan-step child run. It names the parent run, the approved parent plan digest, the child request and specification digests, the working branch, the allowed paths and the policy revision. `Validate` requires the branch `factory/<parent-run-id>` and a sorted, unique list of portable slash-relative paths. It rejects absolute paths, dot components, backslashes, volume markers, controls and empty components. `AllowsPath` accepts a listed root or its descendant by whole components. An empty allowlist grants no write.

## Runtime parity and cutover

Stateful runtime capabilities (foreground daemon, local broker, isolated worker channels) have no frozen reference replay suite. Each runtime phase proves parity and safety through four required artifacts:

1. **AST-enforced event and symbol inventory:** every emitted `Event*` constant under `internal/` is verified by `tools/inventory` to have either a `keep` row or an explicit Go-only declaration, while unemitted runtime symbols remain `move`.
1. **Standalone cutover test:** a built `CGO_ENABLED=0` binary test runs the end-to-end lifecycle under an empty `PATH` with no external runtime dependencies and verifies the resulting journal chain.
1. **Negative security controls:** each host boundary (`SO_PEERCRED`, `flock`, `os.Root` containment, state locks, OCI flags) has a named test that fails when the control is removed.
1. **Declared differences:** every intentional behavioral divergence from the kept contract is recorded as an explicit decision (`D-<phase>-N`) with executed test evidence.

### Declared provider differences

| Area | Kept contract | Go behavior | Test evidence |
| --- | --- | --- | --- |
| Provider selection | A known provider type is built. | A known provider type that this build does not implement stops the daemon start with `provider_unsupported`. An unknown name still selects the mock. | `l0.TestResolveProviderSelectionRefusesUnported` |
| Input measurement | Each model uses its own token encoding. | Only `o200k_base` is linked. A model with another encoding, a `claude-` or `gemini-` model and a mock call use the length estimate, recorded as `heuristic`. | `l0.TestMeasureCompatibleInputMatchesReference`, `l0.TestCountModelTokensUsesTheKeptMethod` |
| Spend records | Provider spend goes to the `provider_costs` table. | `provider_costs` is not written. Paid spend is the `provider.call.settled` rows of the journal, and cost reports that read `provider_costs` do not show it. | `TestProviderInventory` in `tools/inventory` |
| Fixture load order | Fixtures load in directory order. | Fixtures load in byte order of the file name. | `platform.TestLoadMockFixturesStaysInRoot` |
| Fixture capture | `EXA_CAPTURE_FIXTURES_DIR` records fixtures. | A value that is not empty stops the daemon start with `capture_unsupported`. | `l0.TestResolveProviderSelectionRefusesUnported` |
| Admission order | Without a global budget, the tokens window is checked before the cost. The daily cap is compared in dollars, and a refused token check keeps its cost estimate open. | Every paid call checks the shared daily cap before the tokens window. The cap is compared in whole nano-USD, so an estimate that reaches the cap exactly is admitted. A token refusal leaves no open estimate. | `l0.TestRateWindowsMatchReference`, `l0.TestDecidePaidBudget` |
| Unsettled paid calls | Unpriced usage today refuses capped paid calls. | An `unknown` settlement, or a paid permit with no settlement row, refuses capped paid calls with `pricing_unavailable` until the next local day. A daemon that stops during a paid call leaves such a permit. | `TestSharedPaidCapAcrossProvidersAndRestart` in `cmd/exaix` |
| DeepSeek model | The `deepseek` profile uses `deepseek-v4-pro`. | The `deepseek` profile uses `deepseek-flash` and also accepts `deepseek-v4-pro`. Another model stops the daemon start with `profile_mismatch`. | `l0.TestResolveProviderSelectionDeepSeekModels` |
| Mock settings | `ai.mock.error_message` and `ai.mock.delay_ms` are not read. | `delay_ms` sets the wait of `slow`. `error_message` is read, but the daemon does not return or journal it. | `l0.TestResolveProviderSelectionMockSettings` |
| Empty scripted list | An empty reply list answers with no content. | An empty reply list refuses with `mock_scripted_empty`. The daemon always supplies the default list, so a daemon call cannot reach it. | `l0.TestMockScriptedFailingSlowMatchReference` |
| Paid cap with disabled windows | `[rate_limiting] enabled = false` disables the call windows and the daily cap. | `enabled = false` disables only the minute and hour windows. The daily paid cap stays active for paid profiles, and an optional destination `max_cost_per_day` refuses an over-budget call before its egress permit with `destination_budget_exceeded`. A non-finite paid-profile cap is `paid_cap_required`. | `TestPaidCapAppliesWhenRateLimitingDisabled`, `TestDestinationCapRefusesBeforePermit`, `TestDestinationCapFromRealConfigFile` |

## Request intake before admission

With `[quality_gate]` enabled, the daemon assesses each new request revision after it parses the
request and before it publishes a run. The [configuration guide](config.md#request-quality-gate-settings)
lists the modes and the outcome bands.

- A held, blocked or exhausted request has no run, no run ID and no run state. Its state is the
  journal rows of its request ID and file digest. The daemon does not rewrite the request file to
  hold it.
- `exactl request clarify` appends the answers to the request file. The changed file is a new
  revision with a new digest, and intake assesses it again. An answer is not a decision on a run.
- Only an admitted revision becomes a run, and `request/ingress` keeps the admitted text. A later
  edit of the request file creates no second run for the same trace.

Request-level clarification is not one of the states of an admitted run:

| State | Applies to | Recorded as | Way forward |
| --- | --- | --- | --- |
| Held for clarification | A request revision before admission | `request.clarification.requested` row | `exactl request clarify` writes a new revision |
| `Parked` | An admitted run | Run state and an immutable escalation | An approved escalation resumes `Planning` |
| `AwaitingPlanApproval` | An admitted run with a stored plan | Run state | `exactl plan approve` records an approval and keeps the state |
| `outcome_unknown` | An interrupted effect of an admitted run | Effect state | Reconciliation with an independent receipt |

## Planning transitions and slots

The planning half uses `Queued → Planning → AwaitingPlanApproval`, with `Planning → Failed` for
unrecoverable errors and `Planning → Parked` for budget, classification, portal-binding or policy
refusals. A park publishes an immutable escalation and resolves back to `Planning` when approved.
The run directory stores `request/ingress`, `run/definition` and `plan/plan-v1` below one
`runs/<run-id>/` prefix; the rendered `Workspace/Plans` view is not a run artifact.

Admission also stores `request/quality` and, when enrichment runs, `request/enriched` before the
admission transaction. `request/ingress` stays the authoritative operator text: enrichment is
model output and never replaces it. The planner prompt keeps the original task first and places
the enrichment after it under a heading that marks the text non-authoritative; the original wins
on conflict. A missing or oversized enrichment leaves the prompt without an enrichment section.

## Plan approval records

`exactl plan approve` records one human approval of one stored plan. The run stays in
`awaiting_plan_approval`, and the approval does not start execution. A run has at most one
approval.

The daemon first publishes the grant as the run slot `grant/grant-<uuid>`. One write transaction
then repeats the checks of the replay ID, the earlier approval, the run state, the run definition,
the plan, the portal submission, the configuration, the grant bytes and the plan tools. It appends
the grant events `approved` and `consumed` and the `plan.approved` row. A failed transaction
appends nothing.

The replay path reads the committed `plan.approved` row by `replay_request_id` before any other
check. The lookup scans `plan.approved` rows newest first and strictly decodes each row until the ID
matches; a malformed row fails the lookup closed, and the scan cost grows with the number of
approval rows. For the same run and plan digest it returns the stored result without reading the
grant slot. Its `state` field is the stored `awaiting_plan_approval`; `plan show` folds the current
state and validates the slot and current configuration.

### Approval grant version 2

`schemas.EncodeApprovalGrant` writes compact JSON with these keys in this order:

| Grant key | Value |
| --- | --- |
| `schema_version` | `2` |
| `grant_id` | `grant-<uuid>` |
| `operation_id` | `plan.approve:<run-id>` |
| `approval_receipt_id` | UUIDv4 |
| `requirement_id` | UUIDv4 |
| `approver_subject_id` | `uid:<uid>` of the daemon owner |
| `tenant_id` | Tenant of the run requester, else `local` |
| `resource_id` | Repository ID of the run |
| `policy_revision` | Configuration generation, else `config-generation-unavailable` |
| `content_digest` | Plan digest |
| `expires_at` | Approval time plus 15 minutes, RFC 3339 |
| `plan_digest` | SHA-256 of the stored plan |
| `validation_digest` | [Validation binding digest](#validation-binding-digest) |
| `repository_id` | Repository ID of the run |
| `portal_generation` | Portal generation of the submission |
| `base_revision` | Base commit in the run definition, at most 128 bytes |

`schemas.DecodeApprovalGrant` accepts version 1, which has the first eleven keys and leaves the last
five empty, and version 2, which requires all sixteen. It refuses another version, an unknown or
missing key, a generation that is not a positive integer and a malformed digest. Every string field
must be valid UTF-8; `EncodeApprovalGrant` and `DecodeApprovalGrant` refuse invalid UTF-8, and the
base-revision error names the 128-byte bound. `l0.ConsumeApprovalGrant` compares each expected scope field. A version 1 grant matches only a scope
without the last five fields, so it never authorizes a version 2 scope.

### Validation binding digest

`schemas.ValidationBindingDigest` is the lowercase SHA-256 of the text `exaix.validation.v1`, one
zero byte and canonical JSON. For a portal `app` without a `verification` block, the JSON is:

```json
{"portal_alias":"app","validation":[],"verification":null,"version":1}
```

Canonical JSON is compact, sorts the keys of each object and keeps array order. The alias must
match exactly one portal permission. The alias follows the portal text rule: non-empty, valid
UTF-8, no leading or trailing whitespace and no control characters. A repository ID `portal/<alias>`
uses the narrower alias rule: lowercase letters, digits and hyphens, starting with a letter or
digit, at most 64 bytes. `verification` is `null` or the block of that portal: `checks` in authored
order, `max_repair_attempts`, `check_timeout_ms` and `output_max_chars`. Each check has `kind` and
either `task`, `path` and `args` (`deno_task`) or `policy`, `include` and `exclude` (`deno_lint`).
A `deno_lint` check requires at least one `include` glob; an empty `include` is refused. Empty
`args` or `exclude` arrays encode as `[]`.

`validation` is a list of entries with `kind`, `digest` and `hidden`, sorted by those three values.
The daemon passes no entry, so the list is empty. Version 1 extends only this list.

### The plan.approved row

The row has actor `system`, the run ID as trace, no target and the approval time as timestamp. The
payload has these keys in this order:

| Payload key | Value |
| --- | --- |
| `run_id` | Run ID |
| `trace_id` | Run ID |
| `replay_request_id` | `request_id` of the control request |
| `request_id` | Request ID of the run |
| `plan_digest` | Plan digest |
| `validation_digest` | Validation binding digest |
| `repository_id` | Repository ID |
| `portal_generation` | Portal generation |
| `base_revision` | Base revision |
| `approval_grant_id` | Grant ID |
| `approved_by` | `uid:<uid>` |
| `approved_at` | UTC as `YYYY-MM-DDTHH:MM:SS.mmmZ` |
| `outcome` | `approved` |
| `via` | `cli` |

The replay request ID and the request ID of the run are different values.

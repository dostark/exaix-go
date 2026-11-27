# Factory model

The Factory is the workflow that Exaix runs for software work: it plans and admits work,
executes isolated attempts, validates and integrates the result, records effects and
produces evidence. This document defines the Factory vocabulary and the security contract
that every Go package must keep. The [glossary](glossary.md) lists all terms.

## Factory concepts

- Capability: what the system can do.
- Module: a replaceable implementation of a capability.
- Contract: the boundary between the composer and a module.
- Composition: the selection and wiring of modules for an edition.
- Evidence: tests, conformance results and recorded decisions.

## Where Factory state lives

Factory state has two stores, and neither is a mutable database table.

- Write-once content is a file. A run specification, acceptance criteria, policy, a plan, evidence
  and an escalation payload are content-addressed files. A writer writes a temporary file and
  renames it into place, so a crash leaves the old state or the complete new file.
- Every state change is a journal event. A run state change, a recorded or consumed decision, an
  approval grant state change, an intended, finished, unknown or reconciled effect, and a resolved
  escalation are events in the kept activity journal. Each event carries the digest of the content
  file it refers to, so the hash chain also covers the file.
- Current state is a fold over the events of a run. A rendered status file is a view and is never
  read back as truth.
- A consumer enforces single use in one journal write transaction: it takes the write lock, checks
  the earlier events and appends the new event. The journal sequence of that event is the fencing
  token, so a stale writer is rejected.
- A reader verifies the recorded digest before it trusts a content file, because an agent can change
  files in the workspace.
- A database table other than the journal is allowed only for data that files cannot keep
  crash-safe, and only when it commits in the same transaction as its journal event. The Factory
  has no such table.

### Journal records

The journal has a logical name and a physical form. `activity_journal` is the logical contract. The physical table
is `activity`. A storage implementation keeps the `activity` columns, the payload text and the hash chain, and
it may store them under another name.

`l1.EncodeJournalRecord` builds one row. The row has these columns in order: `id`, `trace_id`, `actor`,
`actor_type`, `agent_role`, `runner_kind`, `action_type`, `target`, `payload`, `prompt_tokens`,
`completion_tokens`, `cost_usd`, `cache_read_tokens`, `cache_creation_tokens`, `timestamp`, `prev_hash` and
`row_hash`.

- The caller supplies the identity and the time. The encoder reads no clock and no database.
- The payload is the exact UTF-8 text of one JSON object. The encoder keeps its bytes, its order and its
  whitespace. An absent payload is `{}`. Redaction stays with the caller that builds the payload.
- The timestamp is UTC with exactly three fractional digits, for example `2026-02-03T04:05:06.007Z`. A longer
  fraction is cut and not rounded.
- Absent token counts are zero. An absent cost is zero and an explicit null cost is a null column. The two
  cache columns are null when the caller gives no value.
- `row_hash` is the lowercase SHA-256 of the strings `prev_hash`, `id`, `trace_id`, `actor`, `action_type`,
  `timestamp` and the lowercase SHA-256 of the payload, joined with a newline and with no trailing newline. The
  first row of a chain has the empty `prev_hash`. The other columns are not part of the hash.

`l1.EncodeFactoryJournalEvent` and `l1.EncodeSecurityJournalEvent` build a row for a typed event. The
`action_type` is the event type, or `factory.security.evaluated` for a security event. The payload holds the
fields of the event in a fixed order, and a security event without an effect reference omits that field. The
enclosing row carries the correlation in `trace_id` and the scope in `target`.

## Factory data types

The data types live in `internal/schemas`. The status enums and reference identifiers
live in `internal/leaf`.

| Factory concept | Go types | API for transitions or views |
| --- | --- | --- |
| Run | `schemas.Run`, `schemas.RunRequesterClaim`, `schemas.RunAgent`, `schemas.RunRepository` | |
| Run state | `leaf.RunState`, `schemas.RunTransition` | `schemas.RunStateTransitions` |
| Acceptance criterion | `schemas.AcceptanceCriterion`, `schemas.ImplementerView`, `leaf.CriterionVisibility` | `schemas.ProjectImplementerView` |
| Decision | `schemas.Decision`, `schemas.DecisionScope`, `schemas.PlanScope`, `schemas.ActionScope`, `schemas.IntegrationScope`, `schemas.DecisionApprover`, `leaf.DecisionGate`, `leaf.DecisionOutcome` | |
| Approval grant and binding | `schemas.ApprovalGrant`, `schemas.AuthorityBindingRecord`, `schemas.ApprovalGrantTransition`, `leaf.ApprovalGrantState` | `schemas.ApprovalGrantStateTransitions` |
| Effect | `schemas.EffectIntent`, `schemas.EffectPrecondition`, `schemas.EffectTransition`, `leaf.EffectKind`, `leaf.EffectStatus` | `schemas.EffectStatusTransitions` |
| Evidence | `schemas.Evidence`, `schemas.EvidenceResult`, `leaf.EvidenceCheckKind` | |
| Escalation | `schemas.Escalation`, `schemas.RequiredDecision`, `leaf.EscalationKind` | |
| Policy | `schemas.Policy`, `schemas.PolicyConfig`, `schemas.PolicyRule`, `schemas.PolicyIntegration`, `leaf.PolicyOutcome` | |
| Journal transition event | `schemas.FactoryEvent`, `schemas.FactoryEventType` | |
| Security event | `schemas.SecurityEvent`, `schemas.SecurityOutcome` | |

## Run, criterion and policy data

The `internal/schemas` package decodes the write-once content forms of a run, its acceptance
criteria and its policy. Each form carries `schema_version` 1 and rejects unknown keys.

- A run is write-once content that names its requester as a claim. The subject and tenant in a run
  are what the request says. A later admission step resolves them against trusted bindings. Run
  state, worker claim and terminal outcome derive from journal events and are rejected as unknown
  keys on the run content form.
- A run state is one of a closed set. `RunStateTransitions` lists the allowed moves as data.
- An acceptance criterion states its behavior in EARS form and always records its visibility. A
  record without visibility is rejected, so a hidden criterion never becomes visible by omission.
- `ProjectImplementerView` shows the implementer a hidden criterion only as a reference. Its text,
  check kind, digest and fixtures are not part of the view.
- The `[policy]` configuration section lists ordered rules and the checks that integration
  requires. An operator cannot set a default outcome. A request that no rule covers asks, so a
  missing or empty policy grants nothing.

### Run content

`l1.RunDirectory` publishes immutable content under one run identity. A `RunSlot` is a closed
kind (`plan`, `summary` or `evidence`) and a validated item identifier. A duplicate kind or a
bad item is refused before any write.

Content lives in a content-addressed object namespace under `runs/<run>/objects/<digest>`. The
slot descriptor under `runs/<run>/slots/<kind>/<item>` names the digest, the size and the run
binding, and it is the last write. A reader sees either an absent slot or complete checked
content.

An equal repeat returns `unchanged` and rewrites nothing. Different bytes for an occupied slot
return `conflict` and leave both the first object and the descriptor. A descriptor without its
object, or an object whose digest differs, returns `corrupt`. Content over
`MaxRunContentBytes` is refused before a write. One run directory serializes its own
publications; cross-process ownership and the qualified host profile belong to the production
run controller. Slot visibility is not journal release: the journal remains the run-state
source.

`l1.RecoverRunContent` takes the run writer lock and the active generation lease. It removes
only regular files with the writer's `.publish-` name and a 16-digit lowercase hexadecimal
suffix. It keeps every completed object and descriptor and reports unreferenced objects and
incomplete slot bindings. When the caller supplies a `RunRecoveryJournal`, the result also
lists slots with missing or mismatched journal references in `IncompleteJournal`. The run
controller owns the durable journal. A crash before object promotion
leaves a removable temporary. A crash between object and descriptor promotion leaves an orphan
object. A crash after descriptor promotion preserves the binding on reopen. An orphan is never
released in the journal.

### Candidate and validator view

`l1.TrustedCandidateBinding` names the tenant, run, attempt, generation, target Git base,
candidate Git tree and verifier subject. A content digest is optional and belongs to the
checked candidate view, not to the Git tree identity.

`l1.OpenValidatorView` accepts only the validator role and an access record whose tenant,
run, attempt, generation and verifier subject equal the binding. The implementer and validator
roots must be distinct and neither may contain the other. When the binding carries a content
digest, the access bytes must match it. The view returns a copy and exposes no writer.

`l1.AcceptValidatorEvidence` requires the submission scope to equal the view binding. Every
evidence record must bind the same run, verifier, target base and candidate tree before it is
counted. It then passes the base and the tree separately to `l0.VerifyIntegrationEvidence` with
the actual criteria. Stage 4 owns the real Git broker, validator identity and durable promotion.

### Policy activation

`l1.LoadTrustedPolicy` turns one host-verified policy source into an immutable snapshot for one
startup generation. The host supplies a `TrustedPolicyBinding`: the tenant, the source category,
the source tenant, the generation, the expected revision and the source bytes. The loader
rejects an absent authority, a missing source, an untrusted origin, a tenant mismatch, malformed
bytes, a contradictory omission and a wrong revision. It has no fallback.

An installation source applies to its configured scope. A tenant source applies only when its
source tenant equals the startup tenant. An omitted `[policy]` section of valid trusted startup
input becomes an empty policy whose default asks. Malformed or unresolved input stays distinct
from omission.

The revision is the SHA-256 of the canonical JSON for `schema_version`, `policy_id`,
`default_outcome`, the ordered rules and the integration block including `required_checks`. The
`digest` field is excluded. Equivalent input key order preserves the revision, so the verified
revision identifies the bytes that the evaluator uses.

`ActivatedPolicy.Snapshot` returns a copy and `Revision` returns the verified text for
`l0.VerifiedAuthority.ExpectedPolicyRevision`. Activation writes `policy.activated` at info
level on success and `policy.activation_rejected` at warning level on failure. Both records
carry the trace ID; the failure record carries a bounded category. No record carries a source
path, policy bytes or an unverified revision. Activation is separate from
`factory.security.evaluated`.

## Decision, effect, evidence and escalation data

The same package decodes the write-once content forms of a decision, an approval grant, an effect
intent, a piece of evidence and an escalation, together with journal transition events and security
events. Each form rejects unknown keys.

- A decision names its gate and carries the scope of that gate. A plan decision binds the plan
  digest and every criterion digest and holds no candidate. An action decision binds one action on
  one resource. An integration decision binds the repository, the target ref, the base revision and
  the candidate tree, and it is rejected when any of them is missing. Consumption is recorded as a
  journal event, not on the decision content.
- An approval grant holds the scoped approval metadata and `content_digest`, with no stored state.
  An authority binding record keeps the binding ID and its digest, and `MatchesEnvelope` checks the
  digest against an envelope.
- An effect intent always has an idempotency key and holds no stored status or observed result.
- Evidence names the check kind, the criterion and the tree hash and parent revision that the
  check judged.
- An escalation always names the decision it waits for and holds no stored resolution.
- A `FactoryEvent` records version 1 of a journal state transition under `factory.`:
  `factory.run.state_changed`, `factory.decision.recorded`, `factory.decision.consumed`,
  `factory.grant.state_changed`, `factory.effect.intended`, `factory.effect.finished`,
  `factory.effect.outcome_unknown`, `factory.effect.reconciled` and `factory.escalation.resolved`.
  Each event names `record_id` and `content_digest` and copies no other content field.
  `ApprovalGrantStateTransitions` and `EffectStatusTransitions` list the allowed grant and effect
  moves. An effect with an unknown outcome leaves that state only through reconciliation.
- A security event records version 1 of the decision reference, the optional effect reference, the
  policy revision, the outcome and the cause.

## Retrieved memory and content trust

Retrieved text is data. It is never an instruction, whatever its level. The `Trust` field of a
decoded memory learning or update proposal holds a `leaf.ContentTrust` level: `untrusted`,
`reviewed_untrusted` or `operator_authored`. The decoders derive the level from the review record
and never from a claim in the document. They return `reviewed_untrusted` only for a proposal
that has status `approved`, a person as reviewer and a review time. Every other document,
including each stored learning and each proposal that automation approved, is `untrusted`.
A document member that names a trust level is an unknown key and is dropped. Only the consuming
boundary assigns `operator_authored`, from an authenticated operator source. A document written
before the classification existed decodes as `untrusted`, so a missing field fails closed.
Authorization of retrieval stays with the consuming memory boundary.

## Factory rules

The `internal/core/l0` package holds the pure rules over the Factory data. A rule reads the
journal events of a record, the verified facts of the caller and a clock value, and it returns
journal events, a security event or a typed error. It reads no file and no clock. The caller
supplies the digest of each content file, so every returned event passes `schemas.DecodeFactoryEvent`
and every security event passes `schemas.DecodeSecurityEvent`.

| Rule | Function | Result |
| --- | --- | --- |
| Run state | `FoldRunState`, `TransitionRunState` | The state of a run from its events, starting at `queued`, and the `factory.run.state_changed` event of a legal move. A move after `integrated` or `cancelled` fails. `escalated` and `failed` have no move. |
| Decision | `ConsumeDecision` | The `factory.decision.consumed` event of an approved decision that matches the expected run, gate and scope. A second consumption fails. A missing decision never grants consent. |
| Approval grant | `FoldApprovalGrant`, `ConsumeApprovalGrant` | The grant state from its events and the clock. A grant that is revoked, expired or consumed fails, and so does a grant that binds another operation, tenant, resource, policy revision or digest. |
| Policy | `EvaluatePolicy`, `MatchResourcePattern` | `denied`, `approval_required` or `approved` and a security event. See the stages below. |
| Effect | `DeriveIdempotencyKey`, `FoldEffectState`, `PlanEffectDispatch`, `RecordEffectOutcome`, `ReconcileEffect` | A key that hashes length prefixed fields, and the effect events. A finished effect returns its recorded result. An interrupted effect or an effect with an unknown outcome parks, and only a reconciliation receipt settles it. |
| Evidence | `VerifyIntegrationEvidence` | A verdict. Each criterion needs a passing record of its check kind on the exact target base and candidate tree. Evidence of another base or tree is stale and rejects the candidate. Judged checks alone never satisfy integration. |
| Escalation | `RaiseEscalation`, `ResolveEscalationAndResume` | The `parked` event, and the events of a resolution. An approved decision resumes the run after the authority, the policy and the grant are checked again. A rejected decision cancels the run. A blocked resume has no events. |
| Dispatch | `EvaluateDispatch` | `allowed`, `queued`, `blocked_policy`, `blocked_budget` or `blocked_grant`. A child run never uses an approval of its parent or of a sibling. The check covers the decision and the grant that the request supplies. The host broker derives the policy approver and the decision reference from the decision of the child run itself. |

`EvaluatePolicy` works in three stages:

1. **Authority.** The envelope digest of the binding record must match the raw envelope. The
   principal, tenant, resource and action must be present and registered. The resource must
   belong to the tenant, its generation and the policy revision must be current, and a delegated
   request must stay inside the delegated actions and resources. A failure here is a denial that no
   approval can override.
1. **Policy rules.** Rules of the `security`, `repository` and `integration` namespaces apply
   by action and resource pattern. A deny rule beats an ask rule, an ask rule beats an allow rule,
   and the default outcome covers a request that no rule matches. A malformed pattern denies.
1. **Gates and profile.** Plan approval by automation needs the repository opt in and a critic review, and it
   never covers a privileged action. A privileged action in a shared or regulated deployment needs a
   person to approve it. The integration gate needs a person who is not the run requester.

A resource pattern is an exact resource, `*`, or whole segments followed by `/*`. Matching is case
sensitive. An empty text, an empty or `..` segment, a NUL byte and a wildcard anywhere else are errors.

### Protected release

`l1.TrustedDispatch` binds one activated policy to one host-verified dispatch identity. The
binding names the tenant, resource, run, attempt, generation, decision, expected operation and
the remaining policy inputs. `NewTrustedDispatch` rejects a tenant mismatch or a policy revision
that differs from the activated snapshot.

`ReleaseAfterAudit` builds the evaluator input from that binding. It never accepts a ready-made
decision or a caller-asserted verification flag. It overwrites the authority revision with the
activated revision. For a child run it derives the decision reference and the approver from the
child decision and requires the child run identity. Only `DispatchAllowed` proceeds. A queued,
denied, unresolved or budget-blocked dispatch withholds the effect.

On an allow the adapter encodes `factory.security.evaluated` with the exact tenant, resource,
run, attempt, generation, revision and operation identity. The audit sink returns a receipt. The
effect runs only when the record ID, record digest, operation reference and a positive sequence
all match and the caller is still active. The effect holds its scoped lease until the callback
returns. The durable commit, cross-worker fencing and restart acceptance belong to the
production journal and broker.

## Security and the Factory lifecycle

Every change has three design inputs: the Exaix behavior it preserves, the Factory
operation it serves, and the security control that governs that operation. Record the
affected control ID, the component that holds authority, and a permitted and a denied
case. A pure transformation can identify its untrusted inputs and decoding limits without
acquiring runtime authority. A result that violates a security control is never an
acceptance fixture.

| Factory operation | Security contract for the Go implementation |
| --- | --- |
| Plan and admit work (F3, SEC-01/07) | Verify the immediate and originating principal, tenant, action, resource and policy revision. A valid wire claim alone grants nothing. Security denial ends that request. An eligible action can proceed automatically or wait for a scoped approval. Plan auto-approval requires repository opt-in and critic review. Privileged effects in shared or regulated deployments require an explicit human grant. Integration requires the independent human approval in the Factory design. |
| Execute an attempt (F5/F5a, SEC-04/05/06/08/09) | Give each attempt a dedicated OCI container, including Solo. A broker prepares verified inputs, supplies an isolated staging tree and mediates approved egress. Keep provider credentials, signer keys, validator holdouts and publication credentials outside the worker. Backend loss stops admission. |
| Validate and integrate (F1/F2/F8/F9, SEC-05/07/10) | The validator reads a quiescent candidate and protected checks under separate authority. Candidate code gets neither holdout storage nor the evidence writer. Bind the integration decision to the repository, target, base revision and candidate tree. A changed binding requires fresh checks and approval. Each child run has its own grant. For a remote target, require the forge to enforce the binding before merge and verify the queue outcome before reporting integration. |
| Record and recover effects (F4/F7, SEC-07/11) | Persist intent before dispatch. Bind each effect to its operation ID, approved inputs and current grant. After interruption, use an independent receipt or an attributable reconciliation. An unresolved external outcome stays parked. A retry budget cannot authorize another dispatch. |
| Produce evidence (F6/F6a, SEC-11/13) | Preserve the journal format and hash chain. Record redacted facts and protected references. A signed local checkpoint supports offline verification. Rollback detection requires a trusted prior checkpoint, and regulated retention requires independently enforced storage. |

The data model carries who may assert each field. Admission and recovery rules are pure
functions of that data. Platform access, evidence writers and policy loading are scoped
separately. The native addon shares the host's privileges and carries plain data only.
Acceptance of an operation exercises the real broker and the deployed worker before the
operation is enabled. These are implementation contracts. The current Go bootstrap
dispatches roles.

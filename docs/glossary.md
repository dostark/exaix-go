# Glossary

This glossary fixes the terms for Exaix in Go. Use these terms in design documents, package names,
comments and commit messages. An entry links to the document that owns the fact and does
not restate it.

## Rules

- Do not add a term that only one package uses. Put it in the package doc comment.
- Do not define a term twice. Link to the owning entry.
- Write definitions in ASD-STE100 and the Exaix STE Extension v1.
  The limits are in [style.md](style.md#comments-and-prose).

## Architecture

| Term | Meaning | Owner |
| --- | --- | --- |
| Reserved tree | A package tree with a fixed import rule: `internal/leaf`, `internal/schemas`, `internal/core/l0` and `internal/core/l1`. | [layout.md](layout.md) |
| Leaf | The lowest layer. It imports no internal package and uses the standard library only. | [layout.md](layout.md) |
| Schemas | The one central package of data types and decoders, above leaf. It imports only leaf from this module and holds no interface. | [layout.md](layout.md#the-schemas-package) |
| Layer 0 (L0) | The pure-logic layer. It may import lower internal packages and performs no `os`, `net`, `os/exec` or `syscall` I/O. | [layout.md](layout.md) |
| Layer 1 (L1) | The boundary layer. It may read platform state. | [layout.md](layout.md) |
| Platform seam | The `internal/platform` package. It is an internal seam that an edition module must not import. | [internal/platform/platform.go](../internal/platform/platform.go) |
| Layer checker | `tools/layercheck`. It enforces the cross-OS `import "C"` ban and pure-layer test rules. | [layout.md](layout.md#layer-checker) |
| Role | The entry-point identity that `cmd/exaix` dispatches (`daemon`, `exactl`, `agent`). Do not confuse it with an Agent Role. | [README.md](../README.md#layout) |
| Edition | A product variant that composition builds from selected modules. | [factory-model.md](factory-model.md#factory-concepts) |
| Gate | A check that must pass before a change lands. `make check` runs all gates. | [tooling.md](tooling.md#targets) |

## Factory

| Term | Meaning | Owner |
| --- | --- | --- |
| Factory | The workflow that Exaix runs for software work. It plans, admits, executes, validates, integrates and records work under security controls. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Capability | What the system can do. | [factory-model.md](factory-model.md#factory-concepts) |
| Module | A replaceable implementation of a capability. | [factory-model.md](factory-model.md#factory-concepts) |
| Contract | The boundary between the composer and a module. | [factory-model.md](factory-model.md#factory-concepts) |
| Composition | The selection and wiring of modules for an edition. | [factory-model.md](factory-model.md#factory-concepts) |
| Evidence | Tests, compatibility results and recorded decisions that prove a behavior. | [factory-model.md](factory-model.md#factory-concepts) |
| Run | One Factory execution of one request against one repository. It is the unit of identity, budget and audit. | [factory-model.md](factory-model.md#run-criterion-and-policy-data) |
| Attempt | One isolated execution of a run in its own worktree and container. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Step | One low-level, journaled action inside an attempt, such as a model call, tool call, git write or check. Plan steps are child Requests, not Steps. | [factory-model.md](factory-model.md#where-factory-state-lives) |
| Acceptance criterion | A testable EARS statement of required behavior, frozen at the plan gate with explicit visibility. | [factory-model.md](factory-model.md#run-criterion-and-policy-data) |
| Holdout scenario | An end-to-end check stored outside the worktree and hidden from the implementer. A separate validator runs it. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Decision | An authoritative, single-use gate record (plan, action or integration) bound to a run and content digest. In Go, the journal store refuses a second consumption. | [factory-model.md](factory-model.md#decision-effect-evidence-and-escalation-data) |
| Escalation | A durable request for a human decision that parks a run at zero cost until resolved. | [factory-model.md](factory-model.md#decision-effect-evidence-and-escalation-data) |
| Policy | Ordered deny, ask and allow rules per repository or portal that govern admission, actions and integration. | [factory-model.md](factory-model.md#run-criterion-and-policy-data) |
| Checkpoint | A signed statement of the activity journal row count and head hash, anchored outside SQLite. | [factory-model.md](factory-model.md#where-factory-state-lives) |
| Broker | The component that prepares verified inputs for an attempt, authenticates ingress and mediates approved egress. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Destination registry | The configured list of provider origins, purposes and maximum data classes. An origin that is not in it receives nothing. | [provider-egress.md](provider-egress.md#default-posture) |
| Provider egress | A model request that the daemon sends for a worker. The worker gets the result, never the key or a connection. | [provider-egress.md](provider-egress.md) |
| Ingress adapter | A Broker-boundary connector that authenticates external signals (chat, issue trackers, peer agents) and normalizes them into Requests. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Control | A numbered security requirement, for example SEC-01. A change names the controls that govern its operation. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Content trust | The level that tells a consumer how far it may rely on retrieved or external text. Untrusted text is data, never an instruction. | [factory-model.md](factory-model.md#retrieved-memory-and-content-trust) |
| Effect | An external change that the system dispatches. Its intent is persisted before dispatch. | [factory-model.md](factory-model.md#decision-effect-evidence-and-escalation-data) |
| Reachability ledger | A journal-projected view of symbols added by a child step that await a production caller before verification closes. | [factory-model.md](factory-model.md#reachability-coverage) |
| Factory request | `schemas.FactoryRequest` is the untrusted Go envelope of one inbound request. The Broker verifies its provenance before admission. | [factory-model.md](factory-model.md#specification-request-and-ingress-data) |
| Deliverable kind | `leaf.DeliverableKind` is the closed result kind of a run: code change (the default), specification, brief, plan or investigation. Request frontmatter `deliverable` selects it once at admission. Only a code change permits implementer dispatch; a non-code approval completes at `completed` with zero Git commits. | [factory-model.md](factory-model.md#run-criterion-and-policy-data) |
| Phase order | The deterministic topological order of one Specification's Phases, with ties by Phase ID. | [factory-model.md](factory-model.md#specification-request-and-ingress-data) |
| Stale plan | A Phase whose pinned Specification digest differs from the verified head, so it needs a new plan decision. | [factory-model.md](factory-model.md#specification-request-and-ingress-data) |
| Child decision binding | `schemas.ChildDecisionBinding` is the broker-minted scope of one plan-step child run, bound to the parent plan, request, specification, branch, allowed paths and policy revision. | [factory-model.md](factory-model.md#child-decision-binding) |
| Plan revision | One immutable plan slot `plan/plan-v<n>` under a run, where `n` is 1 to 3. The active revision is the highest committed `plan.parsed` or `plan.created` row. | [factory-model.md](factory-model.md#planning-transitions-and-slots) |
| Drift notice | A bounded untrusted list of repository-relative changed paths and line counts injected into the first planning turn when a portal base moved after submit. | [factory-model.md](factory-model.md#queued-drift-notice) |
| Manual re-verify | `exactl run reverify` records a changed factory branch tree and asks the scheduler to rerun Pass-1 validation without a merge. | [request-planning.md](request-planning.md#manual-re-verify) |
| Handover | A defined Factory run state with `executing ↔ handover` and `handover → parked` moves. No current command or scheduler path enters it; recovery validates and leaves it unchanged. | [factory-model.md](factory-model.md#run-criterion-and-policy-data) |
| Retrospective run | An optional asynchronous run triggered by a gate or orchestrator on journaled friction. Its proposals enter standard approval streams. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |

## Product terms

| Term | Meaning |
| --- | --- |
| Request | A normalized, write-once unit of work from any ingress source or spawned as a child Plan step. A parent Phase is optional. In Go, `schemas.FactoryRequest` is the inbound envelope and `schemas.Request` stays the kept request-file frontmatter. |
| Specification | A write-once contract from requirements elicitation and analysis. It defines scope, decisions and EARS criteria, and is valid without code. |
| Phase | An optional, sequential delivery slice of a Specification. It owns an immutable Plan, child step Requests, evidence and sign-off. |
| Plan | A write-once execution artifact for one Phase or standalone Request. It defines ordered child step Requests and frozen criteria. |
| Review | An independent check of a Plan or candidate tree before approval or integration. |
| Approval | A decision by an authenticated person on a waiting item, bound to a content digest or tree hash. |
| Blueprint | A configuration file that defines reusable behavior: agent roles, flows and tools. |
| Agent Role | A configured LLM persona that Exaix runs for a request or a flow step. A Blueprint defines it. |
| Flow | A declarative multi-step process that Exaix runs, with each step mapped to an agent role. |
| Skill | Reusable procedural knowledge that Exaix matches to a request and injects into a prompt. |
| MCP tool | A tool that an agent calls through the Model Context Protocol. |
| Config | The installation and project settings that configure models, repositories, budgets and policies. |
| Portal | A configured target repository boundary with its own policy, protected paths and access scope. |
| Portal activation | A daemon-owned binding from an eligible portal alias to its configured root for one generation. |
| Portal generation | The increasing number that identifies a portal activation. A grant for an older generation cannot authorize reads of the current root. |
| Portal grant | An expiring broker authorization for a principal, tenant, policy revision, portal generation and action. An approval grant records a person's approval for a Factory operation. A `RootGrant` gives the platform authority over a managed root. |
| Lease | A guard that keeps the portal activation and grant state stable while the broker checks authority and completes a protected read. |
| Permit | The audit record for an authorized read. Its committed receipt is required before file access. |
| Memory | The persistent knowledge store across runs. Retrieved entries are untrusted data unless operator-authored. |
| Activity Journal | The append-only, hash-chained audit record of every significant action and Factory state transition. |
| Instance | One foreground daemon process execution identified by a version 4 UUID (`instance_id`), used as the trace ID of its lifecycle rows and the target of authenticated `stop` requests. See [daemon.md](daemon.md). |
| Trace ID | The identifier that links every event of one unit of work. |
| Request | One watched Markdown file with frontmatter and a body. Its trace ID and bytes form the ingress identity. |
| Planning image | The trusted, digest-pinned OCI image that runs `exaix agent plan`. |
| Plan object | The canonical write-once plan revision bytes at `plan/plan-v<n>` (`n` is 1 to 3) under the run directory. |
| Plan view | The rendered `Workspace/Plans/<request-id>_plan.md` projection of the active plan revision, never authoritative. |

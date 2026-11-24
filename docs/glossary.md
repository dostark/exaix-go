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
| Reserved tree | A package tree with a fixed import rule: `internal/leaf`, `internal/schemas`, `internal/core/l0`, `internal/core/l1` and `cmd/exaix_native`. | [layout.md](layout.md) |
| Leaf | The lowest layer. It imports no internal package and uses the standard library only. | [layout.md](layout.md) |
| Schemas | The one central package of data types and decoders, above leaf. It imports only leaf from this module and holds no interface. | [layout.md](layout.md#the-schemas-package) |
| Layer 0 (L0) | The pure-logic layer. It may import lower internal packages and performs no `os`, `net`, `os/exec` or `syscall` I/O. | [layout.md](layout.md) |
| Layer 1 (L1) | The boundary layer. It may read platform state. | [layout.md](layout.md) |
| Platform seam | The `internal/platform` package. It is an internal seam that an edition module must not import. | [internal/platform/platform.go](../internal/platform/platform.go) |
| Layer checker | `tools/layercheck`. It enforces the cgo boundary and the Layer 0 I/O ban. | [layout.md](layout.md#layer-checker) |
| Native addon | The `cmd/exaix_native` tree. It is the only tree that may contain `import "C"`. It shares the host privileges and carries plain data only. | [layout.md](layout.md) |
| SDK | The public `sdk/` package. It holds the contracts that other modules import. | [README.md](../README.md#layout) |
| Runtime | The public `runtime/` package. It holds bootstrap and capability composition. | [README.md](../README.md#layout) |
| Role | The entry-point identity that the bootstrap dispatches, for example `sdk.RoleExactl`. Do not confuse it with an Agent Role. | [README.md](../README.md#layout) |
| Edition | A product variant that composition builds from selected modules. | [factory-model.md](factory-model.md#factory-concepts) |
| Edition stub | The `editionstub/` module. It proves that a separate module can import the public surface and run the bootstrap. | [editionstub/main.go](../editionstub/main.go) |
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
| Attempt | One isolated execution of work. Each attempt has its own container. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Broker | The component that prepares verified inputs for an attempt and mediates approved egress. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Control | A numbered security requirement, for example SEC-01. A change names the controls that govern its operation. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |
| Content trust | The level that tells a consumer how far it may rely on retrieved text. Retrieved text is data, never an instruction. A review records provenance and does not promote the text. | [factory-model.md](factory-model.md#retrieved-memory-and-content-trust) |
| Effect | An external change that the system dispatches. Its intent is persisted before dispatch. | [factory-model.md](factory-model.md#security-and-the-factory-lifecycle) |

## Product terms

| Term | Meaning |
| --- | --- |
| Agent Role | A configured LLM persona that Exaix runs for a request or a flow step. A Blueprint defines it. |
| Blueprint | A configuration file that defines reusable behavior: agent roles, flows and tools. |
| Flow | A declarative multi-step process that Exaix runs, with each step mapped to an agent role. |
| Skill | Reusable procedural knowledge that Exaix matches to a request and injects into a prompt. |
| Config | The configuration that sets Exaix behavior. |
| Request | The top-level unit of work. A markdown file with YAML frontmatter. |
| Plan | An agent proposal for the steps and file changes that satisfy a request. |
| Review | The check of executed work before it merges. |
| Approval | A decision by a person on a waiting item. |
| Activity Journal | The append-only, hash-chained audit record of every significant action. |
| Trace ID | The identifier that links every event of one unit of work. |
| MCP tool | A tool that an agent calls through the Model Context Protocol. |
| Portal | Symlink-based access to an external project repository. |
| Memory | The persistent knowledge store across runs. |

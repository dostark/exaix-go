# Scenario Runner

`tools/scenariorun` runs acceptance scenarios against a built `exaix` binary. A scenario is one YAML file. It
names a request fixture, the steps to run and the criteria each step must meet. This guide describes the scenario
format that the runner accepts and how it decides which scenarios it can run.

## Scenario file

A scenario file holds one YAML mapping of at most 1 MiB. The runner decodes it strictly: an unknown top-level
field, an unknown portal or matrix-cell field, and an unknown criterion field are rejected. An unknown step field is
ignored. These top-level fields are required:

| Field             | Value                                                        |
| ----------------- | ------------------------------------------------------------ |
| `schema_version`  | `MAJOR.MINOR.PATCH`, for example `"1.0.0"`                   |
| `id`              | The scenario ID, unique in the catalog                       |
| `title`, `pack`   | Non-empty text                                               |
| `tags`            | A list of tags; `smoke` puts the scenario in `ci-smoke`      |
| `request_fixture` | The request Markdown file, relative to the scenarios root    |
| `mode_support`    | At least one of `auto`, `step` and `manual-checkpoint`       |
| `portals`         | A list of `{alias, source_path}` entries; aliases are unique |
| `steps`           | At least one step; step IDs are unique                       |

Optional fields include `matrix`, `scoring` (`additive` or `gated`), `edition` (`solo`, `team` or
`enterprise`), `workspace_config` and `requires_driver`. `workspace_config` holds at most 50 dotted TOML keys with
scalar or scalar-list values. `requires_driver` names a driver that the scenario needs, and the runner reports the
scenario as unavailable.

A request's content belongs in the request fixture. A `request_body`, `request_text`, `prompt_body` or
`prompt_text` key anywhere in a scenario is rejected.

This scenario is accepted:

<!-- accepted -->
```yaml
schema_version: "1.0.0"
id: "request-to-plan"
title: "A request becomes a plan"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
matrix:
  cells:
    - tool: "exactl"
      provider: "mock"
      config: "configs/mock.toml"
      requires_bin: "true"
steps:
  - id: "start-daemon"
    type: "exactl"
    command: "daemon"
    args: ["start"]
  - id: "submit"
    type: "exactl"
    command: "request"
    args: ["create", "--file", "$REQUEST_FIXTURE"]
    output_criteria:
      - id: "created"
        kind: "command-output-contains"
        contains: ["request.created"]
  - id: "check-plan"
    type: "file-contains"
    file_pattern: "Workspace/Plans/*_plan.md"
    output_criteria:
      - id: "has-steps"
        kind: "text-matches"
        matches: ["## Execution Steps"]
  - id: "stop-daemon"
    type: "exactl"
    command: "daemon"
    args: ["stop"]
```

This scenario is rejected with `duplicate_step_id`, because two steps share the ID `start-daemon`:

<!-- rejected: duplicate_step_id -->
```yaml
schema_version: "1.0.0"
id: "twice"
title: "Two steps share an ID"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
steps:
  - id: "start-daemon"
    type: "exactl"
    command: "daemon"
    args: ["start"]
  - id: "start-daemon"
    type: "exactl"
    command: "daemon"
    args: ["stop"]
```

A rejected file reports one category: `too_large`, `invalid_yaml`, `unknown_field`, `missing_field`,
`invalid_value`, `unknown_step_type`, `unknown_criterion_kind`, `duplicate_step_id`, `duplicate_portal_alias`,
`exactl_without_command`, `pathless_file_criterion`, `workspace_config_key`, `workspace_config_limit`,
`matrix_shape`, `embedded_request_content`, `judge_without_rubric` or `step_rule`.

## Matrix cells

A matrix cell runs when its `requires_bin` program is on `PATH` and every `requires_optin` and `requires_key`
variable it names is set. A step with a `cells` list runs only in the cells whose `tool` it names.

## Selection

The `ci-smoke` profile selects every scenario that supports `auto` mode, carries the `smoke` tag and has no
`manual-only`, `provider-live`, `live` or `docker` tag. A scenario with an `edition` runs only in that edition. The
`all` profile drops the `smoke` requirement.

## Classification

Before a scenario runs, the runner classifies the steps of its active cell. A scenario that the Go binary cannot
execute is reported as `unavailable` with a reason, and no step runs:

| Reason                | Cause                                                                                  |
| --------------------- | -------------------------------------------------------------------------------------- |
| `requires_driver`     | A `run-script` or `test-run` step, or a `requires_driver` field                        |
| `capability_unported` | A command or event that the binary does not provide yet, such as `exactl skill`, a `skills.*` event, `request create --analyze` or a request fixture that names a `flow` |
| `judge_unsupported`   | A `judge` step or an `llm-judge` criterion in the active cell                          |

An opt-in cell that is not active does not affect the classification of the active cell.

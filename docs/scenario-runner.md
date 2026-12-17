# Scenario Runner

`tools/scenariorun` runs acceptance scenarios against a built `exaix` binary. A scenario is one YAML file. It
names a request fixture, the steps to run and the criteria each step must meet. This guide describes the command, the
scenario format that the runner accepts, how it decides which scenarios it can run and how it judges them.

## Command line

```bash
go run ./tools/scenariorun --bin <dir>/exaix --scenarios-dir <pack> --oci-image <ref>@sha256:<64 hex> \
  [--profile ci-smoke|all] [--pack <name>] [--scenario <id>] [--output <dir>] [--work-dir <dir>] \
  [--export-manifest <path>] [--fail-on-unavailable] [-o text|json]
```

| Flag                    | Meaning                                                                                       |
| ----------------------- | --------------------------------------------------------------------------------------------- |
| `--bin`                 | The `exaix` program. An `exactl` program built from the same sources must sit beside it     |
| `--scenarios-dir`       | The scenario pack: every YAML file under its `scenarios/` directory is a scenario, and request fixtures, cell configs and `Blueprints/` resolve inside it |
| `--profile`             | `ci-smoke` (the default) or `all`                                                             |
| `--pack`, `--scenario`  | Run only the scenarios of one pack, or the one scenario with this ID                          |
| `--oci-image`           | The planning image written into each sandbox config; a runnable scenario without it fails its infrastructure |
| `--work-dir`            | Where the disposable sandboxes go; the default is the system temporary directory              |
| `--output`              | Where `run_manifest.json` and `summary.json` go; without it the runner writes no file         |
| `--export-manifest`     | Verify the pack against this export manifest before any scenario runs                         |
| `--fail-on-unavailable` | Count an `unavailable` scenario as a failure                                                  |
| `-o`                    | `text` (the default) prints one line per scenario and a `summary` line; `json` prints the summary |

The runner picks the `exactl` mock cell of a matrix scenario when it is active, else the first active cell. A
matrix scenario with no active cell is `unavailable` with `credential_missing`. When the pack does not match
`--export-manifest`, every case in the manifest, or only the `--scenario` case, is `infrastructure_failure` with
`export_mismatch`, and no scenario runs. A `--scenario` that names no case in the manifest is then a usage error,
so a rejected export always exits 1 or 2. The runner logs JSON records to stderr; its last record is `scenario.run.summary` with the count of
each verdict.

| Exit | Meaning                                                                                                   |
| ---- | --------------------------------------------------------------------------------------------------------- |
| 0    | No scenario is `fail` or `infrastructure_failure`, and with `--fail-on-unavailable` none is `unavailable` |
| 1    | A scenario is `fail` or `infrastructure_failure`, a refused `unavailable`, or the run was interrupted     |
| 2    | A usage error, a `--bin` without `exactl` beside it, or a malformed scenario file in the catalog         |

`testdata/scenarios` is a standalone pack. `smoke-request-to-plan` passes: a daemon starts, a request becomes a
plan and the daemon stops. `skill-suppression-ablation` passes: a daemon starts with
`EXA_EVAL_SUPPRESS_SKILLS` set and the scenario asserts the resolved and suppressed skill ids.
`smoke-requires-driver` is `unavailable` with `requires_driver`, and `smoke-security-gate-fail` fails with
`security_gate`. `make scenarios` runs the pack against programs built with a fake container runtime.

## Scenario file

A scenario file holds one YAML mapping of at most 1 MiB. The runner decodes it strictly: an unknown top-level
field, an unknown portal or matrix-cell field, and an unknown criterion field are rejected. An unknown step field
passes the decoder, and the runner refuses it when the step runs (see [Steps](#steps)). These top-level fields are
required:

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

## Steps

The runner executes seven step types. Each step runs inside the sandbox; no step starts a shell.

| Type             | Fields                                        | What the step does                                                                         |
| ---------------- | --------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `exactl`         | `command`, `args`, `env`                      | Runs the `exactl` beside `--bin` in the workspace. `env` adds variables to its environment |
| `wait-for-file`  | `args`                                        | Waits until a workspace file matches the glob in its first argument                        |
| `file-contains`  | `file_pattern`, `args`                        | Waits until a file that matches one of the globs meets the step's output criteria          |
| `json-assert`    | `file_pattern`                                | Runs nothing; its output criteria read the newest file that matches `file_pattern`         |
| `write-file`     | `path`, `content`, `append`                   | Writes, or appends to, a file inside the workspace                                         |
| `remove-files`   | `args`                                        | Removes the workspace files that match the globs                                           |
| `journal-assert` | `action_type`, `action_types`, `trace_scoped`, `latest_only`, `project` | Passes when the journal holds an event of one of the types, recorded after the steps began; `latest_only` selects the newest matching row and `project` maps event fields to JSON output keys |

Every step also accepts `id`, `type`, `name`, `cells`, `input_criteria`, `output_criteria`, `continue_on_failure`,
`expect_failure`, `step_weight`, `step_pass_threshold` and `timeout_sec`. The decoder accepts any other step field,
but the runner refuses to run it: the step fails its infrastructure with `step_field_unsupported`, so no field is
silently ignored. A waiting step stops after `timeout_sec` seconds, 120 by default; the decoder refuses a value above
3600 with `invalid_value`. A `wait-for-file` timeout is `step_timeout`; a `file-contains` timeout fails the step.
Each output stream of an `exactl` step is limited to 4 MiB. With `trace_scoped: true`, a `journal-assert` step counts
only events of the request that the scenario created.

Arguments, paths, file content and `env` values can use these variables:

| Variable            | Value                                                                       |
| ------------------- | --------------------------------------------------------------------------- |
| `$WORKSPACE_ROOT`   | The sandbox workspace, where the daemon runs and its `.exa/journal.db` lives |
| `$REQUEST_FIXTURE`  | The staged copy of the request fixture                                      |
| `$CELL_PROVIDER`    | The provider of the active matrix cell                                      |
| `$REPO_ROOT`        | An empty directory                                                          |
| `$JOURNAL_BASELINE` | The last journal row when the steps began                                   |
| `$STEP_BASELINE`    | The last journal row when the current step began                            |
| `$REQUEST_ID`       | The request ID that the last `request create` printed, as text or JSON      |

A step that uses a variable without a value fails its infrastructure with `variable_unset`.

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
| `capability_unported` | A command or event that the binary does not provide yet, such as `exactl skill`, a `skills.*` event, `request create --analyze` or a request fixture that names a `flow`, or a step type that the runner does not execute |
| `judge_unsupported`   | A `judge` step or an `llm-judge` criterion in the active cell                          |

An opt-in cell that is not active does not affect the classification of the active cell.

## Running a scenario

A runnable scenario runs in a disposable sandbox. Each step of the active cell runs in order:

1. The step's `input_criteria` are evaluated. A failed input criterion fails the step, and the step does not run.
1. The step runs. A non-zero exit fails the step, and its `output_criteria` are not evaluated. With
   `expect_failure: true`, a zero exit fails the step instead.
1. The step's `output_criteria` are evaluated.

A failed input or a failed execution stops the scenario unless the step sets `continue_on_failure: true`. A failed
output criterion does not stop the scenario. The step's score is the weighted share of its passed criteria; each
criterion weighs its `score_weight`, or 1. The step fails the scenario when its score is below its
`step_pass_threshold`, or 1. An infrastructure fault always stops the scenario.

A cell whose steps are all `daemon start`, `daemon stop` or `daemon restart` steps checks nothing, and the runner
runs none of them. After the last step, the runner stops the daemon that the scenario started and removes the
sandbox.

## Sandbox and isolation

Each runnable scenario cell gets a new directory under `--work-dir`:

- `workspace/` holds the seeded `exa.config.toml`, the pack's `Blueprints/` and the daemon's runtime files. Steps
  run here.
- `inputs/` holds the staged request fixture.
- `portals/<alias>` holds a copy of each declared portal that a step of the active cell names. A portal that no
  step names is recorded as `declared_unused` and is not copied. A portal with `git_init` fails the setup.
- `repo-root/` is the empty directory of `$REPO_ROOT`.

The runner writes the cell's `config` file first, then the `workspace_config` keys, and then `[planning] image`
from `--oci-image`, so the flag wins. A runnable scenario without `--oci-image` is `infrastructure_failure` with
`planning_image_missing`, and no daemon starts. A `workspace_config` key that sets `system.root`, replaces the
`system` table or sets anything under `paths` is `infrastructure_failure` with `sandbox_path_rejected`: the daemon
places its workspace and runtime files from these keys, so only the cell's `config` file sets them.

Every program gets a clean copy of the runner's environment. Each `PATH` directory that holds a `deno` executable is
removed, also from a step's `env`. Every `EXA_` variable is dropped, and for a mock cell every `*_API_KEY` variable
is dropped too. The runner sets `EXA_LLM_PROVIDER` to the cell's provider and `EXA_CONFIG_PATH` to the seeded
config.

The runner reads the pack and the sandbox through confined roots. A `..` path, an absolute path outside the sandbox
and a symbolic link fail with `sandbox_path_rejected`. With `--export-manifest`, the pack must hold exactly the
listed files with their SHA-256 digests and match the manifest's `export_sha256`. An executable file or a `.ts`,
`.js` or `.sh` file fails the check.

An interruption while the sandbox is being staged stops the copy before the next file; the scenario is
`infrastructure_failure` with `interrupted`, and the partial sandbox is removed.

After the last step, after a failure and after an interruption, the runner runs `exactl daemon stop` when the
scenario started a daemon, then removes the directory. A failed stop keeps the directory, and the verdict is
`infrastructure_failure` with `teardown_failed`. The runner then sends `SIGKILL` to the PID that
`exactl daemon status` reported, but only when that process runs in the sandbox workspace, and waits until
`daemon.lock` is free. It writes one `scenario.teardown` record at Warn level with `scenario_id`, `pid`, `reason`
(`stop_failed` or `stop_timeout`) and `outcome` (`killed`, `already_stopped` or `kill_failed`).

## Criteria

A relative criterion path resolves in the workspace. An absolute path, such as an expanded `$REQUEST_FIXTURE`, must
lie inside the sandbox. A path that leaves the sandbox fails the run's infrastructure.

| Kind                                                     | Passes when                                                              |
| -------------------------------------------------------- | ------------------------------------------------------------------------ |
| `command-exit-code`                                      | The step's exit code equals `equals`                                     |
| `command-output-contains`, `command-output-not-contains` | The step's stdout and stderr contain every string, or none of them      |
| `file-found`                                             | A workspace file matches `path_pattern`                                  |
| `file-exists`, `file-not-exists`                         | The file at `path` exists, or does not                                   |
| `text-contains`, `text-not-contains`                     | The file at `path` contains the text, or does not                        |
| `text-matches`                                           | Every regular expression in `matches` matches the file; `flags` default to `s` |
| `frontmatter-field-exists`, `frontmatter-field-equals`   | The YAML frontmatter of `target_file` has the field, or the value        |
| `json-path-exists`, `json-path-equals`                   | The `$.a.b[0]` path of the JSON `target_file` exists, or has the value   |
| `json-query`                                             | The `.a.[0].b` query over the step's stdout meets `equals`, `contains`, `not_empty`, `min`, `max` or `unique_count_min` |
| `journal-event-exists`                                   | The journal holds an event of `event_type` with the expected payload     |

A step with a `file_pattern` resolves it to the newest matching workspace file. A `file-exists`,
`file-not-exists`, `text-contains` or `text-matches` criterion without a `path` reads that file, and a frontmatter
or JSON path criterion without a `target_file` reads it too. A `text-not-contains` criterion always needs its own
`path`. Stdout that is not JSON makes a `json-query` criterion an error. With `trace_scope: current`, a
`journal-event-exists` criterion matches only events of the request that the scenario created. Any other criterion
kind fails the run's infrastructure with `criterion_unsupported`.

## Verdicts

Each scenario cell gets one verdict:

| Verdict                  | Meaning                                                                                    |
| ------------------------ | ------------------------------------------------------------------------------------------ |
| `pass`                   | Every step ran and no step failed the scenario                                             |
| `fail`                   | A step failed the scenario (`step_failed`), or a `security` criterion failed under gated scoring (`security_gate`) |
| `unavailable`            | The classification found a step that the runner cannot execute; no step ran                |
| `infrastructure_failure` | The sandbox, a step, a criterion or the teardown had a fault, or no step ran (`no_steps_executed`) |

The runner decides in that order of precedence: `unavailable` first, then `infrastructure_failure`, then `fail`.
A timeout, a missing variable, an unreadable journal and a failed teardown (`teardown_failed`) are infrastructure
faults, and none of them can produce `pass`. The infrastructure reason names the fault, for example
`step_timeout` or `criterion_unsupported`.

A scenario with `scoring: gated` fails when any criterion with `class: security` fails, even when the step's score
meets its threshold. Its suite score is then 0. With the default `additive` scoring, the suite score is the
weighted mean of the step scores. A daemon lifecycle step weighs 0 unless it sets `step_weight`.

For each scenario the runner writes `run_manifest.json` into `<output>/<scenario id>/`. It writes `summary.json`,
with the count of each verdict, into `<output>/`. Each file is written to a temporary name and renamed, so a reader never sees a partial file.

This scenario passes, and the runner exits 0:

<!-- verdict: pass exit: 0 -->
```yaml
schema_version: "1.0.0"
id: "notes-written"
title: "Notes are written"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
steps:
  - id: "write-notes"
    type: "write-file"
    path: "notes.md"
    content: "reviewed"
    output_criteria:
      - id: "notes-written"
        kind: "text-contains"
        path: "notes.md"
        contains: "reviewed"
```

This scenario fails with `security_gate`, and the runner exits 1. Its step meets the 0.5 threshold, but the
`security` criterion fails:

<!-- verdict: fail security_gate exit: 1 -->
```yaml
schema_version: "1.0.0"
id: "audit-missing"
title: "The audit trail is missing"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
scoring: "gated"
steps:
  - id: "write-notes"
    type: "write-file"
    path: "notes.md"
    content: "reviewed"
    step_pass_threshold: 0.5
    output_criteria:
      - id: "notes-written"
        kind: "text-contains"
        path: "notes.md"
        contains: "reviewed"
      - id: "audit-trail"
        kind: "file-exists"
        path: "audit.md"
        class: "security"
```

This scenario is `unavailable` with `requires_driver`, and no step runs. The runner exits 0 unless
`--fail-on-unavailable` is set:

<!-- verdict: unavailable requires_driver exit: 0 -->
```yaml
schema_version: "1.0.0"
id: "needs-driver"
title: "A scenario that needs a driver"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
requires_driver: "ts-whitebox"
steps:
  - id: "noop"
    type: "json-assert"
```

This scenario is `infrastructure_failure` with `sandbox_path_rejected`, and the runner exits 1. Its criterion
reads a file outside the sandbox:

<!-- verdict: infrastructure_failure sandbox_path_rejected exit: 1 -->
```yaml
schema_version: "1.0.0"
id: "path-escape"
title: "A criterion reads outside the sandbox"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
steps:
  - id: "write-notes"
    type: "write-file"
    path: "notes.md"
    content: "reviewed"
    output_criteria:
      - id: "outside"
        kind: "text-contains"
        path: "../../outside.md"
        contains: "reviewed"
```

This scenario is also `infrastructure_failure` with `sandbox_path_rejected`, and the runner exits 1. Its
`workspace_config` moves the workspace root, so the runner refuses it before any step runs and starts no daemon:

<!-- verdict: infrastructure_failure sandbox_path_rejected exit: 1 -->
```yaml
schema_version: "1.0.0"
id: "root-override"
title: "A workspace_config key moves the workspace"
pack: "smoke"
tags: ["smoke"]
request_fixture: "fixtures/request.md"
mode_support: ["auto"]
portals: []
workspace_config:
  "system.root": "../.."
steps:
  - id: "write-notes"
    type: "write-file"
    path: "notes.md"
    content: "reviewed"
```

## Adding a scenario

1. Put the YAML file under the pack's `scenarios/` directory, the request under `fixtures/` and the cell config
   inside the pack. Use a new ID, and add the `smoke` tag when the scenario belongs in `ci-smoke`.
1. Write the request in the fixture, never in the YAML.
1. Check the outcome with exact criteria. A `judge` step or an `llm-judge` criterion makes the scenario
   `unavailable`.
1. Run the one scenario and read its `run_manifest.json`:

   ```bash
   go run ./tools/scenariorun --bin <dir>/exaix --scenarios-dir <pack> --scenario <id> \
     --oci-image <ref>@sha256:<64 hex> --output <dir>
   ```

A Factory role scenario starts the daemon, creates a request with `--agent <role>`, waits for `**/*_plan.md`,
checks the plan's `agent_role` and `trace_id` frontmatter and its sections, and stops the daemon. The pack holds the
role's Blueprint as `Blueprints/Agents/<role>.md`, and the `exactl` mock cell names a config with the mock provider.

A security scenario sets `scoring: gated` and marks each control criterion `class: security`. A failed control then
fails the scenario even when the step score meets its threshold. Pair it with a scenario in which the control must
fail, as `smoke-security-gate-fail` does, and check refusals with `journal-assert` or `journal-event-exists`.

A review scenario checks the review's evidence, such as the plan sections, the journal events and the request
status, with exact criteria. A `manual-review` step is `capability_unported`, and a judged review is
`judge_unsupported`.

## Acceptance runs

`make scenarios` runs `testdata/scenarios` against programs built with a fake container runtime. Two tests run
the `ci-smoke` profile of a data-only export. The export directory must match the
[committed export manifest](../tools/scenariorun/testdata/ci_smoke_export.json) file by file; set
`EXA_SCENARIOS_DIR` to it, or both tests skip:

```bash
EXA_SCENARIOS_DIR=<export> go test -count=1 -run 'TestAgentRoleBlueprintsLoadInGo|TestCISmokeCatalogRunsWithoutDeno' ./tools/scenariorun/
```

`TestAgentRoleBlueprintsLoadInGo` loads the Blueprint of each role that the export's role scenarios name.
`TestCISmokeCatalogRunsWithoutDeno` runs the catalog with a `deno` program first on `PATH` and compares the
verdict, reason and owner of every scenario by ID with the expected list. A missing, repeated, unlisted or
reclassified scenario fails it. The [tooling guide](tooling.md) describes the live test that runs the same
programs with real Podman.

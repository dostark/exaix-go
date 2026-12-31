# Request planning

`exactl request create` writes one request into `Workspace/Requests/` and the daemon plans it into `Workspace/Plans/`.

```bash
exactl request create --file request.md --agent default
exactl request create --file request.md --agent default --trace-id 11111111-1111-4111-8111-111111111111
exactl request create --file request.md --agent default --portal docs
exactl request create --file request.md --agent default --analyze
exactl request create --file request.md --agent default --portal docs --analyze --engine llm
```

With `--analyze`, the request file records `analyze: heuristic` by default, or `analyze: llm` with `--engine llm`. Any other `--engine` value maps to `heuristic`, and `--engine` alone writes no key. The key sits after `target_branch` and before `skills`. The daemon analyzes the request when it admits the run, even when `[request_analysis] enabled = false`; a hand-written `analyze` key has the same effect. When both the real config and the request key select analysis, the key mode replaces the configured mode and one analysis runs. The CLI prints no analysis; inspect the `request.analyzed` row in the journal. The choice travels inside the request file bytes on both the non-portal and portal create paths, with no new control member.

The optional request frontmatter key `deliverable` chooses `code_change` (the default),
`specification`, `brief`, `plan` or `investigation`. A non-string or unknown value refuses the
request with `deliverable_invalid`. The choice is write-once at admission and is copied into the
Factory request and run. `exactl request create` preserves `deliverable` from the input
frontmatter and has no CLI flag for it. Only `code_change` runs implementer steps and Git commits.
A non-code run completes at `completed` after plan approval with zero Git commits.

A new invocation mints a UUIDv4 trace. Reusing `--trace-id` makes the call idempotent: identical bytes return `unchanged`, different bytes return `request_conflict`, and an occupied name from another trace returns `request_filename_collision`. A new file is published without replacing an existing name.

Without `--subject` or a frontmatter `subject`, the subject is the first non-empty line of the input, cut to 60 UTF-16 code units at a word boundary. A value that YAML would read as another type, such as one with a quote, `#` or `true`, is written as a double-quoted string. The JSON receipt reports the subject and agent role of the stored file.

A portal set by `--portal` or by input frontmatter requires a running daemon. The daemon records the binding before it publishes the file. If publication fails after that record, retry the same input with the same trace ID to publish the original request.

```markdown
---
trace_id: "11111111-1111-4111-8111-111111111111"
created: "2026-12-09T10:00:00.000Z"
status: pending
priority: normal
agent_role: default
source: file
created_by: operator
subject: Implement the login page
portal: docs
---

Implement the login page with tests.
```

The plan view is a projection, never authoritative state. Its `subject` is always the request subject; the
heading is the plan's own title:

```markdown
---
trace_id: 11111111-1111-4111-8111-111111111111
request_id: request-11111111
status: review
created_at: '2026-12-09T10:00:00.000Z'
agent_role: default
subject: Implement the login page
---

# Implementation Plan

## Execution Steps

## Step 1: Analyze Requirements

Review the request.
```

```json
{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}
```

## Runtime state

A request admits one run through `Queued → Planning → AwaitingPlanApproval`. Validation retries may transition to `Failed`; budget, classification or policy refusals transition to `Parked` with an immutable escalation. A plan can be rejected to `Cancelled` or revised back to `Planning`; a code-change approval moves to `Executing`, while a non-code approval moves to `Completed`. A restart reconciles existing non-terminal runs and journals `request.skipped` for a committed ingress. A restart also verifies the journal hash chain before it appends a row; a broken chain stops startup with `journal_failed` and no new row. See [crash recovery](#plan-revisions-and-crash-recovery).

After a successful run, review the plan in `Workspace/Plans/`. The request-to-plan workflow
ends at `AwaitingPlanApproval`. Moving the Markdown file cannot approve the run or start execution.
To record an approval, [show, approve, reject or revise the plan](#show-and-approve-a-plan).
After a code-change approval commits, the daemon runs the approved-run handoff. With an execution
image and worker runtime, the handoff moves the run from `awaiting_plan_approval` to `executing`.
A non-code approval completes the run at `completed`.

A watched file must carry a UUID `trace_id`. The daemon uses its lowercase form as the run ID and refuses any other value with `frontmatter_invalid`. A `flow` key of any type is refused with `flow_unsupported`.

The daemon reads the request once, hashes it, and publishes write-once `request/source` (the raw
request bytes, at most 1 MiB), `request/ingress` and `run/definition` objects under
`<root>/<paths.runtime>/runs/<run-id>/`. Nothing creates `runs/runs`. Plan revisions are
`plan/plan-v1` through `plan/plan-v3`; the active revision is the highest revision in committed
`plan.parsed` and `plan.created` rows. The rendered `Workspace/Plans/<request-id>_plan.md` is
derived from the active plan slot.

### Surface A planning reply

A planning reply is one raw JSON object with a required `envelope` object and an optional `plan`
object. Do not wrap it in prose, a markdown fence, an XML tag or a `<thought>/<content>` wrapper.
Unknown members are refused.

- For a code-change or non-code plan, set `envelope` to a `PlanEnvelope` with
  `schema_version: 1`, `outcome` `code_delivery` or `non_code_deliverable`, bounded `summary`,
  `criteria` and `subtasks` (`id`, `tier`, `owned_globs`, `goal`). Include `plan` with the
  executable plan body. `outcome` must match the run `deliverable`: `code_change` requires
  `code_delivery`; every non-code deliverable requires `non_code_deliverable`. A `non_code_deliverable`
  plan body has no steps. The daemon stores the converted `schemas.Plan` body unchanged.
- To ask for a human decision instead, omit `plan` and set `envelope` to an
  `EscalationEnvelope`: `schema_version: 1`, `reason` `ambiguity`, `drift` or `policy`, and up to
  20 `questions` with `id`, `prompt`, `kind` (`single_select`, `multi_select` or `free_text`) and
  `options`. It parks the run with escalation kind `interview_required`, `blocked` or
  `approval_required`.

The envelopes are strict and bounded: 32 KiB document maximum, 2000-character summary, 50
criteria and subtasks, 50 globs per subtask and 512-character list items. Validation retries the
task with bounded feedback; after two retries the run fails with `plan_validation_failed`.
`schemas.Plan` stays the persisted executable plan, not the envelope. The
[Factory model](factory-model.md#surface-a-control-envelopes) lists every limit and conversion.

### Queued drift notice

A portal submission records `submitted_base_sha` at submit time. When the base branch moves while
the request waits in the queue, the daemon compares the submitted commit with the current base at
the first planning turn through the hardened Git diff summary. A non-empty diff appends the strict
`t_claim.drift` row and logs `t_claim.drift_injected` with `run_id`, `submitted_base_sha`,
`current_base_sha`, `entries`, `additions` and `deletions`.

The planner receives a clearly marked untrusted data block that lists repository-relative paths
and line counts only. It has no raw diff, host path or credential. The notice is capped at 64 paths
and 4096 encoded bytes. A notice over a cap or a failed diff check fails the run with
`drift_check_failed`; a missing portal Git binding or unresolvable base fails with
`portal_binding_missing`; a prompt that no longer fits fails with `prompt_budget_exceeded`. The
check runs only on the initial planning turn, not on a revised plan, and is skipped for workspace
runs.

## Show and approve a plan

`exactl plan show` prints the active plan digest and binding of one run. `exactl plan approve`
records the approval of that exact plan and publishes the [approved view](#approved-plan-view).
A `code_change` approval starts the approved-run handoff independently of view publication. When
the execution image and worker runtime are configured, the handoff consumes the plan decision,
moves the run from `awaiting_plan_approval` to `executing` once and notifies the serial step
scheduler. The handoff checks the tools and the write actions of the plan again. Without an
execution image or worker runtime, the code-change run stays in `awaiting_plan_approval`. A
non-code approval consumes the decision and moves the run to `completed` in the approval
transaction with zero Git commits and logs `run.completed_non_code`. A non-code workspace run can
be approved without a portal.

The run ID is the `trace_id` of the request file in lowercase. The commands need a running daemon
and the same user as the daemon.

```bash
exactl plan show 11111111-1111-4111-8111-111111111111
exactl plan show 11111111-1111-4111-8111-111111111111 -o json
exactl plan approve 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> --request-id approve-1 -o json
exactl plan approve 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> --request-id approve-1
exactl plan reject 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> --request-id reject-1
exactl plan revise 11111111-1111-4111-8111-111111111111 --plan-digest <plan-digest> --feedback "split step two" --request-id revise-1
```

1. Read the plan in `Workspace/Plans/`. `plan show` prints no plan text.
1. Pass the `plan_digest` that `plan show` prints as `--plan-digest`. The daemon approves only when
   it matches the active plan revision `plan/plan-v<n>`.

The approval binds the stored plan, not the Markdown view. An edit of the view in `Workspace/Plans/`
changes the approved view and does not change the approved plan.

### Reject or revise a plan

`exactl plan reject` cancels a run that waits in `awaiting_plan_approval`. `exactl plan revise`
returns it to `planning` with operator feedback and schedules the next stored plan revision. Both
require `--plan-digest` and accept an optional `--request-id`; `revise` also requires `--feedback`.
Feedback is non-empty printable UTF-8 of at most 2048 bytes with no control, format or line
separator characters.

Both commands share one atomic journal transaction with `plan approve`. They accept only the
active plan revision digest and an awaiting state whose latest state change names that digest. A
digest from an older revision returns `plan_digest_stale`, writes a `plan.digest_stale` audit row,
and changes no state. Competing decisions produce one committed decision and `STATE_CONFLICT` for
the loser. A successful `reject` writes a `plan.rejected` row and returns `outcome: rejected`,
`state: cancelled`. A successful `revise` writes a `plan.revised` row with the feedback and returns
`outcome: revised`, `state: planning`; the next revision is rendered in `Workspace/Plans/` when it
is planned. A run stores at most three revisions (`plan-v1` to `plan-v3`). A revise at revision 3
returns `revision_limit_reached` without writing and without creating `plan-v4`.

### Request IDs and retries

`--request-id` names one plan decision for `approve`, `reject` or `revise`. Without it, `exactl`
makes a UUIDv4 and does not print it, so a lost reply cannot reuse that generated ID.

- The same request ID, action, run and digest return the stored first result. For `revise` the
  feedback must also match. The daemon writes no new row, slot, view or revision, and it does not
  repeat the revision continuation. Approval replay runs the same idempotent handoff; reject and
  revise replay returns the stored result with the current folded state.
- The approval replay returns the stored approval fields without reading or validating the grant
  slot. Its `state` is the current folded run state after the handoff call, so a replay after the
  transition answers `executing`. A non-code approval replay answers `completed`. `plan show`
  reports the current state.
- The replay lookup reads the committed `plan.approved`, `plan.rejected` and `plan.revised` rows
  from newest to oldest and strictly decodes each row until `replay_request_id` matches. A
  malformed row fails the lookup closed, and the lookup cost grows with the number of decision
  rows.
- Another request ID for an approved run, or the same request ID with another action, run, digest
  or revise feedback, gives `STATE_CONFLICT`.
- When the reply is lost, for example with `unavailable`, run `plan show`. The approval fields
  show that the daemon recorded the decision. A generated request ID cannot be sent again.
- The plan handler does not watch for a client disconnect. It stops at its 10-second deadline, so a
  decision can still commit after the client stops waiting. Retry with the same request ID or run
  `plan show` to read the stored result.

After an approval, `plan show` for a portal run compares the stored approval with the current
configuration generation, policy revision and portal verification settings. When any of those
values change, it gives `approval_binding_missing`. For a workspace run, `plan show` returns the
state, plan digest and repository ID without the portal approval fields.

### Result fields

Text output, the default, prints one `name: value` line for each non-empty field, in the order of
this table. `-o json` prints the same fields as one compact JSON line. Text output and refusal
messages escape a literal backslash as `\\`, newline as `\n`, carriage return as `\r` and tab as
`\t`, a control, format, line-separator or paragraph-separator character at or below U+FFFF as
`\u%04x`, and one above U+FFFF as `\U%08x`; other characters stay unchanged. JSON output uses JSON
escapes, including short `\n`, `\r` and `\t`, writes each remaining terminal character as a UTF-16
`\u%04x` escape and decodes to the original value.

| Field | Present | Value |
| --- | --- | --- |
| `run_id` | always | Run ID |
| `request_id` | always | Request ID of the run |
| `state` | always | Run state |
| `plan_digest` | always | SHA-256 of the active stored plan revision |
| `validation_digest` | portal `plan show` and any approval | [Validation binding digest](factory-model.md#validation-binding-digest) of the portal settings; a workspace approval has a workspace digest |
| `repository_id` | always | `portal/<alias>` or `workspace` |
| `portal_generation` | portal `plan show` and any approval | Portal generation of the recorded submission; a workspace approval uses `1` |
| `base_revision` | portal `plan show` and any approval | Base commit in the run definition; the submitted base commit for a portal run. A workspace approval uses the 40-zero placeholder |
| `approval_grant_id` | after approval | [Approval grant](factory-model.md#approval-grant-version-2) ID |
| `approved_by` | after approval | `uid:<uid>` of the daemon owner |
| `approved_at` | after approval | Approval time in UTC |
| `outcome` | approval result or portal `plan show` after approval | `approved`; a `reject` or `revise` result has `rejected` or `revised` instead |
| `via` | approval result or portal `plan show` after approval | `cli` |

`exactl plan reject` and `exactl plan revise` return `run_id`, `request_id`, `state`, `plan_digest`,
`repository_id`, `outcome` (`rejected` or `revised`) and `via`. A `plan show` after approval returns
the stored approval only for a portal run; after a reject or revise it returns no decision fields.
A workspace `plan show` returns `run_id`, `request_id`, `state`, `plan_digest` and `repository_id`
only.

### What approval accepts

- The run is in `awaiting_plan_approval`, and its latest state change names the stored plan digest.
- The daemon resolves the active plan revision `plan/plan-v<n>` and compares it with
  `--plan-digest`. The state and digest checks also apply to `reject` and `revise`.
- A `code_change` run was submitted to a portal, with `--portal` or the `portal` frontmatter key,
  and the daemon configuration has that portal with a matching submission row. A non-code run can
  be approved on a workspace repository without a portal; a portal non-code run still checks the
  matching submission.
- A `code_change` plan has at least one step. Each action tool, after its aliases, is one of these
  names:

```text
read_file
write_file
list_directory
search_files
create_directory
search_text
move_file
copy_file
delete_file
patch_file
```

Execution always offers the same ten file tools, and the planning prompt offers only these. An
action with another tool is refused with `unsupported_execution_tool`. `run_command` is execution-time
only and is never a plan action; when enabled, it is offered separately to the step task. See
[Run command settings](config.md#run-command-settings).

- Each write action has literal, safe paths. The write tools are `write_file`, `create_directory`,
  `move_file`, `copy_file`, `delete_file` and `patch_file`. A path is relative to the portal root and
  has no `.`, `..` or `.git` component. A missing path, two aliases for one parameter, a write to `.`
  or an `overwrite` that is not a boolean is refused with `invalid_write_action`.
- A non-code deliverable (`specification`, `brief`, `plan` or `investigation`) skips the step, tool
  and write-action checks. Approval consumes the one plan decision with empty holdout scope, writes
  `completed`, makes zero Git commits and logs `run.completed_non_code`.

### What an approval permits

An approval permits changes of paths. It does not fix the content.

- The tool, the paths and the `overwrite` value of a write must equal an approved action. The content
  of `write_file` and the `search` and `replace` texts of `patch_file` can differ from the text in the
  plan view.
- After a step, the daemon checks only which paths changed. On an approved path it accepts each
  change: new content, a deletion, a changed executable bit, or a symbolic link that stays inside the
  repository.
- A step can also create new files in the parent directory of a written, created, deleted or patched
  path, and in all directories below that parent. This does not apply when the parent is the portal
  root, or to a [sensitive path](factory-model.md#scope-ignored-output-sensitive-paths-and-hitl).
- A move permits its two paths, and a copy permits only its destination. A read action permits no
  write.

Review the commits on `refs/heads/factory/<run-id>` before you merge, build or run them. Each step
makes one commit. In the portal repository, run:

```bash
git log -p --text --no-textconv --no-color '<base-branch>..refs/heads/factory/<run-id>' | cat -v
git log --numstat --format=%h '<base-branch>..refs/heads/factory/<run-id>'
```

Committed text can contain terminal control codes that hide other text. `cat -v` shows a control code
as `^[` or `^M`, and a character that is not ASCII as codes such as `M-CM-)`. `--text` also shows a file
that Git treats as binary, because of one NUL byte or a `.gitattributes` rule. The second command shows
`-` in place of the line counts for a binary file. Inspect each binary file separately.

Before you approve a plan that copies a file and deletes its source, check that Git does not ignore
the destination. An ignored copy is not committed, so the commit has only the deletion. A move to an
ignored destination makes no commit and parks the run with `move_destination_ignored`.

### Identifier and alias rules

Identifiers are non-empty, valid UTF-8 and have no leading or trailing whitespace and no control
characters. This applies to the run ID, request ID, subject and the portal text alias used by the
validation binding and the bound portal submission. A repository ID `portal/<alias>` uses the
narrower alias rule: lowercase letters, digits and hyphens, starting with a letter or digit, at
most 64 bytes. An invalid value is refused with exit `2`, `bad_request`, `invalid_request` or
`approval_binding_missing` at the input that checks it.

### Plan refusals

A refusal prints one line on standard error and nothing on standard output. A refused decision
appends no decision row and leaves the run state unchanged; a stale digest case appends only its
audit row. The line is the reason. A wrong run state prints
`Only plans with status='review' can be approved. Current status: <status>` instead, where the
status is `pending`, `approved`, `completed` or `failed`, and exits `4`.

| Reason | Exit | Meaning |
| --- | --- | --- |
| `bad_request` | 2 | The daemon refused the request frame or feedback |
| `not_found` | 3 | No run definition or stored plan revision for the run ID |
| `unauthorized` | 4 | The caller is not the daemon owner |
| `STATE_CONFLICT` | 4 | Wrong run state, another decision under a different request ID, a reused request ID with another action, run, digest or feedback, or a competing decision or binding change during the decision |
| `plan_digest_stale` | 4 | `--plan-digest` differs from the active plan revision; the daemon appends a `plan.digest_stale` audit row |
| `revision_limit_reached` | 4 | `revise` attempted at plan revision 3; no revision is written |
| `journal_busy` | 4 | Retryable journal write contention |
| `unsupported_repository` | 4 | Approval of a code-change `workspace` run or a malformed repository ID |
| `approval_binding_missing` | 4 | The run, plan, submission, portal permission, grant or approval record is missing, malformed or different |
| `unsupported_execution_plan` | 4 | A code-change plan has no step |
| `unsupported_execution_tool` | 4 | A code-change action names a tool outside the list above |
| `invalid_write_action` | 4 | A code-change write action has a missing, unsafe or ambiguous path, or an `overwrite` that is not a boolean. Submit the request again to get a new plan |
| `store_error` | 4 | The journal or the run directory failed |
| `not_ready` | 4 | The daemon is not ready, or startup recovery has not completed |
| `stopping` | 4 | The daemon is stopping |
| `busy` | 4 | All control connections are in use |
| `not_running` | 5 | No daemon is running |
| `unavailable` | 5 | The daemon did not answer, or sent an invalid reply |

A command line that `exactl` refuses prints the usage line and exits `2`.

## Approved plan view

`exactl plan approve` publishes the approved view after the journal commit. A revised plan writes
its rendering to `Workspace/Plans/` when the new revision commits, and startup recovery re-renders
that view deterministically from the active slot and committed revision timestamp. The view is a
projection. It is never authority.

| View | Path |
| --- | --- |
| Plans source | `<workspace>/<paths.plans>/<request-id>_plan.md` |
| Active view | `<workspace>/<paths.active>/<request-id>_plan.md` |
| Archived Active view | `<workspace>/<paths.archive>/<request-id>_plan_archived_<timestamp>.md` |

At start the daemon creates the Requests, Plans, Active and Archive directories and the run
directory below `<paths.runtime>`, with or without a planning image. A symbolic link or a
non-directory on one of these paths stops the start. Startup also refuses unsafe overlaps among
the four view roots: Requests may not share or contain Plans, Active or Archive, and Archive may
not share or contain Plans or Active. Plans and Active may name one directory.

One publication does these steps in order:

1. Read the Plans source and render the approved frontmatter and the unchanged body. Rendering
   stops with `render_failed` when the output exceeds 1 MiB, and nothing changes.
2. Copy an existing Active view to the archive, then remove it from Active. The timestamp is the
   approval time in UTC as `2006-01-02T15:04:05.000Z`, with `:` and `.` replaced by `-`. A taken
   name gets the suffix `_1` to `_99`.
3. Write the approved view to Active through a `.plan-<16 lowercase hex>` temporary file of mode
   `0600`, synced and linked without replacing an entry.
4. Remove the Plans source.

When `paths.plans` and `paths.active` name one directory, the Plans source is also the Active
entry. Step 2 copies it to the archive and does not remove it. Step 3 renames the temporary file
over it, so the name always holds the source or the approved view. Step 4 does nothing.

A view root is identified by cleaned configured path and by device and inode (`Stat` and
`os.SameFile`). A FUSE mount or a double mount can present one directory as two identities; a
failure to compare the Plans and Active root identities maps to `archive_failed`. The view is not
authority: a crash between the archive link and the Active removal can leave both entries, and
removing the old Active entry by name can lose a same-UID replacement.

A read takes one regular file of at most 1 MiB and does not block. It refuses a symbolic link, a
directory, a FIFO, a device, a file with a second hard link and an entry that changed between the
check and the open.

A refusal returns one bounded reason as its whole error text, with no host path and no authored
content: `invalid_request`, `source_unreadable`, `render_failed`, `archive_failed`,
`active_failed`, `source_remove_failed`, `canceled`, `deadline_exceeded` or `write_failed`.
A refusal never leaves a partial view and never loses the previous Active view. With two
directories for Plans and Active:

| Stop point | What remains |
| --- | --- |
| Before the previous view leaves Active | All three directories are unchanged |
| After the archive step, before the new view is linked | The archive holds the previous view, Active has none, the source remains |
| After the new view is linked | Active holds the approved view, the source remains |

With one directory for Plans and Active, a refusal always leaves the source under its name. After
the archive step the archive also holds a copy of it.

A refused publication keeps the approval, and `plan approve` still succeeds. The daemon appends a
`plan.view.write_failed` row with `run_id`, `request_id` and `reason` and writes a log record of
the same name. No command publishes the view again. A daemon that stops between the commit and the
publication leaves the source in Plans and writes no row for the view.

### Approved frontmatter

The source must start with a `---` line. The frontmatter ends at the next line `---`. Every byte
after that line is the body.

The daemon reads a bounded subset of YAML. The top level is a mapping with at least one key, so an
empty `{}` flow map is refused. Maps and sequences nest in block or flow form. A block sequence
must be indented below its key. Block scalars use `|` or `>`, with `-`, `+` or no chomping mark and
an optional indentation indicator from `1` to `9`.

A plain value, a quoted value and a flow collection must each end on the line where it starts. Only
a block scalar continues on more lines. A plain integer has at most `1024` digits; a longer token
is refused. Below the top-level mapping, maps and sequences have at most `64` nesting levels. Each
map and each sequence has at most `10000` entries.

The daemon refuses these inputs with `render_failed`:

- a value that continues on a second line, or a value over one of these limits;
- an anchor, an alias, a tag, an explicit key, a merge key or a duplicate key;
- a second document, a tab in indentation, a CRLF line end in the frontmatter or malformed YAML.

The approval stays and `plan approve` succeeds, but the view is not published. No command publishes
it later. Comments are not kept.

A quoted value is a string. A plain value reads as follows:

| Plain value | Reads as |
| --- | --- |
| `null`, `Null`, `NULL`, `~` or nothing | null |
| `true`, `True`, `TRUE`, `false`, `False`, `FALSE` | boolean |
| Signed decimal, leading-zero octal, `0x` hex or `0b` binary integer, with optional `_` | integer, written in decimal |
| Decimal, fraction or exponent number, with optional `_` | number, written in decimal from 1e-6 to below 1e21 |
| Date or date and time | time, written in UTC as `YYYY-MM-DDTHH:MM:SS.mmmZ` |
| Any other text, such as `yes` or `On` | string |

The daemon writes the frontmatter as follows:

- `status` becomes `approved`, and `approved_by` and `approved_at` are set. An existing key keeps
  its place. A missing key is added at the end in that order. Every other key keeps its order and
  value.
- The output uses block style with two-space indentation. An empty map is `{}` and an empty
  sequence is `[]`.
- A string has single quotes when its plain form reads as another value or is not safe. A string
  with characters that need an escape has double quotes, with `\n`, `\t` or `\uXXXX`.
- A string with line breaks and no other such character is a `|` block: `|-` without a final line break, `|` with one, and `|+`
  with two or more or with only line breaks. The header has the indicator `2`, as in `|2-`, when the
  first non-empty line starts with a space.

The output is the frontmatter, one empty line and the body. The body bytes do not change, so an
empty line at its start stays. The view of a planned request therefore has two empty lines after the
frontmatter. For example, this source:

```yaml
---
# review note
status: review
request_id: request-11111111
created_at: '2026-12-09T10:00:00.000Z'
reviewed_on: 2026-12-09
retries: 0x10
budget: 1e3
answer: yes
flags: {dry_run: True, note: ~}
checks:
  - [lint, 'unit tests']
  - name: "docs"
    files: []
summary: |2-
   An indented first line.
  A second line.
owner: platform team
---

# Implementation Plan
```

becomes this view after an approval by the user `1000`:

```yaml
---
status: approved
request_id: request-11111111
created_at: '2026-12-09T10:00:00.000Z'
reviewed_on: 2026-12-09T00:00:00.000Z
retries: 16
budget: 1000
answer: 'yes'
flags:
  dry_run: true
  note: null
checks:
  - - lint
    - unit tests
  - name: docs
    files: []
summary: |2-
   An indented first line.
  A second line.
owner: platform team
approved_by: 'uid:1000'
approved_at: 2026-12-09T10:05:00.000Z
---


# Implementation Plan
```

## Manual re-verify

When you commit a manual edit on `refs/heads/factory/<run-id>`, ask the daemon to validate the new
tree before integration approval:

```bash
exactl run reverify 11111111-1111-4111-8111-111111111111 --request-id reverify-1
exactl run reverify 11111111-1111-4111-8111-111111111111 --request-id reverify-1 -o json
```

The run must be in `awaiting_integration_approval`. The daemon reads the run definition and portal
binding, reads the factory branch head and tree hash through the portal Git port, and checks the
tree against the committed `run.tree_reverified` chain. The new tree must differ from the latest
bound tree. In one journal transaction it appends `run.tree_reverified` with `run_id`,
`request_id`, `base_sha`, `previous_tree_hash`, `new_tree_hash`, `reverified_by` and
`reverified_at`, and transitions the run from `awaiting_integration_approval` to `verifying`. The
scheduler reruns Pass-1 validation against the new tree without a merge. Success returns the run
to `awaiting_integration_approval`; a validation failure or tamper parks the run. The daemon logs
`run.tree_reverified` with `run_id`, `request_id`, `previous_tree_hash`, `new_tree_hash` and
`reverified_by`.

Without `--request-id`, the command generates a UUIDv4 and does not print it. A repeated request ID
for the same run returns the stored row with the current folded state and writes nothing. A
repeated ID for another run returns `STATE_CONFLICT`. The text output prints `run_id`,
`request_id`, `state`, `base_sha`, `previous_tree_hash`, `new_tree_hash`, `reverified_by` and
`reverified_at`; `-o json` prints the same fields as one JSON line. Refusals are `bad_request`,
`unauthorized`, `STATE_CONFLICT`, `factory_branch_missing`, `tree_invalid`, `tree_unchanged`,
`approval_binding_missing`, `unsupported_repository`, `store_error`, `not_ready`, `stopping`,
`busy`, `not_running` and `unavailable`. A refused re-verify writes no row and changes no state.

## Plan revisions and crash recovery

A run stores at most three plan revisions in the write-once slots `plan/plan-v1`,
`plan/plan-v2` and `plan/plan-v3` below `<root>/<paths.runtime>/runs/<run-id>/`. A revision becomes
active only through its committed `plan.parsed` and `plan.created` rows. Every reader resolves the
highest committed revision and verifies the slot bytes against its digest. A missing, corrupt or
mismatched slot refuses the operation.

The daemon verifies the journal hash chain before it appends any row. A broken chain stops startup
with `daemon error: journal_failed` and adds no row. After `daemon.ready`, startup recovery scans
every non-terminal run once in run-ID order. A `planning` run resumes initial planning or the
pending revision from the stored `request/source`, `request/ingress`, `run/definition` and the
latest revision feedback. A revision slot with matching orphan bytes is accepted; differing bytes
park the run with `run_content_unrecoverable`. An `awaiting_plan_approval` run validates its active
plan and re-renders the plan view with the committed revision timestamp. A view write failure logs
bounded `plan.view.write_failed` and keeps the state. `executing`, `verifying`, integration and
`handover` runs recover as described in the [daemon guide](daemon.md#recovery-after-interruption).

A missing or corrupt required slot parks the run with `run_content_unrecoverable`. Plan control
and `run reverify` return `not_ready` until recovery completes. Request admission starts after
recovery, while portal activation remains available during recovery.

## Planning image and classification

Set a digest-pinned `[planning] image`. Without it `request_planning` is `unavailable` and detected files are skipped with `planning_unavailable`; an unpinned image stops the daemon with `plan_image_invalid`.

```toml
[planning]
image = "registry.example/planner@sha256:1111111111111111111111111111111111111111111111111111111111111111"
```

A local request is planned with `internal` classification. A bound portal request lists names through the broker and is planned as `restricted`; an `internal`-only destination refuses it with `classification_exceeds_destination`.

The daemon parks a request with a missing or stale portal binding before it starts a planning attempt, and before each validation retry. A grant lives five minutes from submit and does not survive a daemon restart, so a portal request that waits in a backlog or across a restart parks with `portal_binding_stale`. A parked run is not resumed automatically: submit the request again with a new `--trace-id`. Startup recovery resumes non-terminal `planning` runs and pending revisions; see [plan revisions and crash recovery](#plan-revisions-and-crash-recovery). The planning flow ends at `awaiting_plan_approval`; `exactl plan approve`, `reject` or `revise` records the decision through the plan control protocol. A code-change approval hands off to `executing` when the execution image and worker runtime are configured; a non-code approval completes at `completed`.

A request pins skills with `skills:` as a YAML list, one name, a comma-separated string or a JSON-array string. Pins come before the Blueprint `default_skills`, and each name appears once. A skill is critical when its optional `exaix.yaml` sidecar sets `critical: true`. Critical skills are rendered first, in full, and the budget never drops them. A sidecar that does not decode fails the load.

When a request pins no skill, the daemon runs the trigger matcher over the active skill catalog. It scores request keywords extracted from the body (lowercase ASCII words of at least 3 characters with common stop words removed), the request body text at half keyword weight, frontmatter `tags`, the task type and referenced files from the request analysis, and the skill's `keywords`, `task_types`, `file_patterns` and `tags` triggers from its `exaix.yaml` sidecar. Keyword triggers saturate at `keyword_match_saturation` matches (default 2), and `match_threshold` (default 0.3) is the minimum confidence. Matches sort by descending confidence; ties keep catalog order, `max_per_request` (default 5) caps the result, and a match whose rendered block exceeds `context_budget_chars` is skipped. A skill whose sidecar authors no triggers gets description-fallback keywords from its name and description words of at least `fallback_min_word_chars` (default 4) characters, with stop words and repeats removed, up to `fallback_max_keywords` (default 32); the source is `description`. An explicit empty `triggers: {}` authors no triggers and never matches. A pinned skill disables the matcher for that request. Each matcher run journals `skills.match_completed` with the matched ids, confidence and trigger source by name, totals, the cap and whether the budget skipped a match. For example, a skill named `changelog-writer` described as "Compose changelog entries from merged commits" with no triggers gets fallback keywords `changelog`, `merged` and `commits` and matches a body that asks to draft the changelog for the merged commits with confidence 1.0 and source `description`; the same skill with an authored empty `triggers: {}` matches nothing for the same request.

After prompt assembly, each admitted run journals one `skills.resolved` row with `agent_role`, `skill_ids`, `skill_count`, `pinned_skill_ids`, `matched_skill_ids`, `default_skill_ids` and `suppressed_skill_ids`. The default list begins with the Blueprint `output_contract` skill (`response-contract` for `plan`, `response-contract-code-analysis` for `analysis`, `response-contract-security-analysis` for `security`, `response-contract-qa` for `qa`, `response-contract-performance` for `performance`, `response-contract-judge` for `verdict`) followed by `default_skills`; duplicate ids are removed. `skill_ids` merges pinned, matched and default ids in that order without duplicates. The loader skips a pinned skill whose skill file is missing; an invalid name, an undecodable skill file or an undecodable sidecar still fails the run. `EXA_EVAL_SUPPRESS_SKILLS` is a comma-separated list of skill ids read once at daemon start; each entry is trimmed and empty entries are dropped. The daemon removes those ids from the final pinned, matched and default set, including pinned and default ids, before prompt assembly, and journals the ids that were present in merge order as `suppressed_skill_ids`. An id that is not in the merged set is not listed. When the variable is unset, `suppressed_skill_ids` stays empty and the resolved set is unchanged. `TestLivePlanningToolsSkillSuppression` exercises this daemon-start input in a real OCI attempt, and the `skill-suppression-ablation` Go scenario asserts the resulting `skills.resolved` ids.

Planning stores the skills of the plan in the run slot `skills/resolved`: the name, the SHA-256 of `SKILL.md` and the critical flag of each one. The slot holds at most 256 skills, and a skill name has at most 128 bytes. A plan over a limit fails with `skill_load_failed`. Each execution step uses the same skills and compares them with the slot. When you change or delete a skill after planning, the run parks with `skill_load_failed`. Review the skill and submit the request again. The [causes of a skill refusal](daemon.md#causes-of-a-skill-refusal) list the other cases.

The planning prompt is sized with the resolved `[budget_enforcement]` policy, or the `[budget]` cost target, and the o200k tokenizer. Enforcement is on by default. When the prompt exceeds the budget, ordinary skills are dropped first, and the daemon logs `run.prompt_budget` with the included and dropped counts. A prompt that cannot fit fails the run with `prompt_budget_exceeded`. A portal listing is framed by the `Portal Context (SYSTEM CONTROLLED)` block, which names the portal as `portal/<alias>` and never by its host path. A validation retry repeats the task with the rejected reply. When budget enforcement is on, a retry prompt must fit the same token total as the first prompt, and every retry prompt must fit 256 KiB. A rejected reply that would exceed either limit is cut and marked `[rejected reply truncated]`.

## Reload the planning configuration

The daemon reads its planning configuration from the selected startup config file. Apply a change
without a restart by editing that file and then running either:

```bash
exactl config reload --config exaix.toml
kill -HUP <daemon-pid>
```

`exactl config reload` sends the authenticated `config.reload` control op, and `SIGHUP` triggers
the same reload in the daemon process. A successful reload journals `config.reload.applied` with
`previous_generation` and `generation`; `exactl daemon status` reports the active generation.

The application scope depends on the setting:

- A `[tools]` policy change, for example `parallel_calls = "off"`, applies from the next planning
  round. An in-flight round keeps its snapshot and its current policy.
- A `[planning]` or `[request_analysis]` change, for example `tools_enabled = true`, applies from
  the next run. An in-flight run keeps the snapshot captured when it started.
- `[security.egress]`, `[system] allow_net` and `[ai]` apply after a daemon restart. A reload keeps
  the startup values for these settings, so gate check 7 and provider egress authorization use the
  same startup snapshot; the `config_generation` on `broker.egress.allowed` and
  `broker.egress.denied` matches the active generation that `exactl daemon status` reports.

```toml
[tools]
parallel_calls = "off"

[planning]
tools_enabled = true
```

An invalid reload journals `config.reload.failed` with a bounded `reason` and the last good
`generation`. The daemon keeps the last good configuration in force and continues to plan new runs.

## Request analysis

The daemon analyzes a request before it loads skills or assembles the planning prompt. The kept
default configuration is on:

```toml
[request_analysis]
enabled = true
mode = "hybrid"
actionability_threshold = 60
persist_analysis = true
```

`mode = "heuristic"` is pure and calls no provider. It scores complexity, task type, action verbs
and domains, file references, tags and ambiguities from the request body. `mode = "llm"` sends the
kept analysis prompt to the provider; a valid reply is followed by one reviewer call whose valid
reply replaces the first result, and a failed or invalid reviewer reply keeps the first result.
`mode = "hybrid"` runs the heuristic first and calls the provider only when the heuristic
actionability score is below `actionability_threshold`. A provider error, an invalid first reply,
or a prompt over the planning prompt byte bound gives the empty LLM fallback: mode `llm`, score
`0`, task type `unknown`, the default complexity, and heuristic file references merged. Each
heuristic file reference is merged into every LLM result and duplicate paths are removed.

Both analysis prompts include the request-file context when present: the `agent_role` (or `flow`)
and `priority`, in a `CONTEXT/MEMORIES:` section. Session memory text is deferred in this release.
The provider calls use task `request_analysis` with `internal` classification, `max_tokens` 1500
and temperature 0 (the OpenAI profile omits temperature), and no JSON schema or thinking field.
The mock call site is the request ID with step `request_analysis`: call index `0` is the analysis
call and call index `1` is the reviewer. A `recorded` miss goes to the pattern table unless strict
mode is set, and a `pattern` reply is not analysis JSON so it gives the empty LLM fallback. With
`strategy = "scripted"` the analysis call takes the first scripted response; a valid analysis
reply consumes the second for the reviewer, and the plan call takes the next response. For
example, `Fix the login bug.` in heuristic mode is `simple`, scores `90`, and has task type
`bugfix`. `Phase 1: maybe fix the thing? It should work? Could add tests?` scores `20`; with the
default hybrid threshold `60`, it calls the provider, and a provider failure gives the empty LLM
fallback with mode `llm`.

Each run journals one `request.analyzed` row with `mode`, `complexity`, `taskType`,
`actionabilityScore`, `durationMs` and `requestLength`. A validation retry reuses the same
analysis and writes no second row. When `persist_analysis = true`, the analysis JSON is written
to the run slot `request/analysis`; the kept `_analysis.json` sibling is not written. The
analysis task type, union of frontmatter and analysis tags, and referenced files feed the skill
trigger matcher. The CLI prints no analysis; inspect it with:

```bash
exactl log list --db .exa/journal.db --filter request.analyzed -o json
```

## Planning tools and Blueprint grants

Planning tool rounds offer only read-only tools from the planning catalog: `read_file`, `list_directory`, `search_files`, `search_text`, `git_info`, `query_relationships`, `find_dependents`, `query_symbols`, `get_module_dependencies`, and `search_memory`.

The effective offer for one run is the intersection of:

1. The planning catalog above. Write and Git-mutation tools (`write_file`, `patch_file`, `run_command`, `git_commit`, `git_create_branch`, `git_worktree`) are always dropped.
2. The Blueprint's `permitted_tools` declaration (or the default read-only tool set when a Blueprint declares no `permitted_tools`).
3. The union of `tools` declared by matched skills, when any matched skill declares tools. Skills can only narrow the role's grant; they never widen it.
4. The tools implemented for brokered planning reads (`read_file`, `list_directory`, `search_files`, `search_text`). Granted catalog tools outside that set are withheld and reported as unported.

For example, a Blueprint with `permitted_tools: [read_file, search_text, git_info, git_commit]` and no narrowing skill declarations drops `git_commit`, offers `read_file` and `search_text` in catalog order, and withholds `git_info` as unported.

### Enable planning tools and find the first tool round

The built-daemon planning scenario enables tool rounds with an activated `docs` portal, a
digest-pinned planner image, and `tools_enabled = true` in the real daemon config:

```toml
[planning]
image = "registry.example/planner@sha256:1111111111111111111111111111111111111111111111111111111111111111"
tools_enabled = true
max_tool_rounds = 2
```

Use a route that supports tool rounds. The mock route replays a recorded grouped-round fixture
with `toolCalls`; the `openai-chat` route uses native-conversation tool rounds. To enable remote
rounds over `openai-chat`, select that route through `[ai]` or the environment and register its
origin in `[[security.egress.destinations]]` with `purposes = ["generation"]`, a matching
`system.allow_net` entry, and `max_classification = "restricted"`. Engaged rounds carry portal
content and are admitted as `restricted` even when the portal listing is empty. Each round is a
separate egress authorization and paid-budget check, and each retry gets its own permit ordinal.

A destination ceiling below `restricted`, a missing destination or network entry, or an unresolved
route journals `planning.tools.skipped` with `reason: "classification_exceeds_destination"` and
continues on the single-call planning path, which applies its own destination and classification
checks before sending the base prompt. A route with no tool-round replay mode skips with
`reason: "provider_unsupported"`. Start the daemon, activate the portal, then submit a portal request:

```bash
exactl portal activate docs --config exaix.toml
exactl request create --file request.md --agent default --portal docs
```

The first successful tool round is the first `broker.portal.tools.completed` row for the run.
Before that row, the broker acknowledges `broker.portal.tools.allowed`; each executed call then
writes a `dynamic_tool_call` row with `phase: "planning"` and a bounded `resultSummary`. The next
provider round starts in the same acknowledged batch after the tool rows. Wait for or list the
rows to identify the round:

```bash
exactl log wait --db .exa/journal.db --event broker.portal.tools.completed --timeout 30
exactl log list --db .exa/journal.db --filter dynamic_tool_call -o json
```

The planner trace also records `planning.tools.unported` with the granted catalog tools that were
withheld, and `planning.tools.completed` with the final `rounds`, `toolCalls`, `stopReason`,
`promptTokens` and `completionTokens` when the loop ends. Calls that change a tool alias journal
`tool.alias.rewritten`; calls refused by daemon confinement or by the broker journal
`security.path_access_denied` with `tool`, `params` and `error`. When the loop ends with
`empty_final`, the session makes one single call with the base prompt and returns that
reply instead. The fallback carries no tool results, and a revoked binding, paid-cap refusal or
access-policy refusal parks the run instead of falling back.

### Planning tool skip reasons

A skipped gate journals `planning.tools.skipped` with one of these reasons. Checks 1–4 run
before `planContext`; checks 5–7 run after `buildPrompt`. `tools_enabled = false` or
`max_tool_rounds <= 1` skips without a row. Every skip continues on the single-call
path, which applies its own binding and destination checks to the base prompt.

`planning.tools.skipped`, `planning.tools.unported`, `skills.match_completed` and
`request.analyzed` are required audit rows. If the journal does not acknowledge any of them, the
run fails with `request.failed` reason `audit_unavailable` and starts no planning attempt; other
planning rows remain best-effort.

| Reason | Gate check | Setting or action that changes it |
| --- | --- | --- |
| `provider_unsupported` | 2: route replay capability | Select the `mock` grouped-round route, the `openai-chat` native-conversation route or a tool-capable `openrouter` route. |
| `no_portal` | 3: request portal | Add `portal: <alias>` to the request and configure a matching `[[portals]]` entry. |
| `portal_read_denied` | 4: run binding and portal read authority | Activate the portal and obtain a live binding; allow the agent role in portal `agents_allowed` (or `"*"`) and include `read` in `operations`. A missing or revoked binding still parks the run in `planContext`. |
| `guardrail_unported` | 5: guardrail | Remove `[guardrail]` or set `enabled = false`. An enabled guardrail keeps tool results away from the model until a guardrail port exists. |
| `no_granted_tools` | 6: effective offer | Declare at least one ported read-only tool (`read_file`, `list_directory`, `search_files`, `search_text`) in Blueprint `permitted_tools`, or remove a matched skill's narrowing `tools` list. |
| `classification_exceeds_destination` | 7: remote destination ceiling | Register the route origin in `[[security.egress.destinations]]` with `purposes = ["generation"]`, a matching `system.allow_net` entry, and `max_classification = "restricted"`; or use a local or mock route. |

A stale or revoked portal binding is an access failure, not a context failure: the round aborts
with `planning.tools.aborted` (`portal_binding_stale`) and the run parks with an access-denied
escalation. A native round whose measured input exceeds the prompt budget records
`context.budget.exceeded` and `planning.tools.aborted` (`context_budget_exceeded`), fails the run,
and does not park or fall back. A gate skip with `no_granted_tools` continues on the single-call
base-prompt path; a context-budget refusal is terminal.

### Unported planning tools and guardrail screening

Only `read_file`, `list_directory`, `search_files` and `search_text` are ported planning read
tools in this release. The other read-only catalog tools remain in the catalog but are withheld
and reported in `planning.tools.unported` when a grant names them. Each unavailable capability
below names its kept caller, its release owner and the kept scenario that would demonstrate it:

| Capability | Kept caller | Owner or disposition | Demonstrating scenario |
| --- | --- | --- | --- |
| `query_relationships` | `ToolRegistry.queryRelationshipsTool` | Unported | `tools-relationship-query`, `portal-knowledge-strategies` |
| `find_dependents` | `ToolRegistry.whoDependsOnTool` | Unported | `tools-relationship-query` |
| `query_symbols` | `ToolRegistry.querySymbolsTool` | Unported | `portal-knowledge-adaptive-tools`, `tools-portal-symbols` |
| `get_module_dependencies` | `ToolRegistry.getModuleDependenciesTool` | Unported | No kept planning scenario; a cached-graph scenario is needed |
| `guardrail_unported` skip | `PlanningToolLoop` guardrail runner | Unported; an enabled guardrail skips before any tool result reaches the model | `guardrail-block-violation` (provider-live and Team; not passing) |

`git_info` is reserved for broker Git reads, and `search_memory` is ported for read-only
planning memory lookups. The text ReAct execution loop is a separate execution path, not a planning-tool path.
Its core surface is in [Factory model](factory-model.md#core-step-execution).

### Provider capabilities for tool rounds

Planning tool rounds replay in one of two provider modes:

- **Grouped rounds** (the mock route): the next request carries `priorRound` with the whole
  latest completed round, its assistant message and every tool result entry.
- **Native conversation** (the `openai-chat` route): the next request carries `nativeConversation`
  with the immutable `initialPrompt`, the completed rounds or turns as assistant and tool message
  pairs, and a `roundInstruction` for the explore, continue or final round. The prompt itself
  stays frozen across rounds. A mismatched initial prompt, a blank or repeated replayed call id,
  and a snapshot that carries both rounds and legacy turns are refused before any send.

The `openai-chat` projection sends the offered tool definitions, `tool_choice` (`auto` or `none`),
`parallel_tool_calls: false` when parallel calls are disabled, and the replay messages. The
`deepseek` profile omits `parallel_tool_calls`. An `openai` profile with tools, or a reasoning
model with tools, sends `reasoning_effort: "none"`.

The gate, the native-round preflight and the sending broker use the provider route selected for
the daemon at boot: `EXA_LLM_PROVIDER` overrides `[ai] provider` and `EXA_LLM_MODEL` overrides
the selected model. Gate check 2, gate check 7 and `preflightNativeRound` resolve that selected
route, so an `openai-chat` selection over a config whose `[ai] provider` is `mock` runs native
rounds, and a model override is the model named in `context.budget.exceeded`.

The recorded DeepSeek first-round request body:

```json
{
  "model": "deepseek-chat",
  "messages": [
    {
      "role": "user",
      "content": "Plan alpha."
    }
  ],
  "tools": [
    {
      "type": "function",
      "function": {
        "name": "read_file",
        "description": "Return the full text content of a file at the given path. Use when you need to read or analyze file contents; for searching within files use search_text; for finding files by pattern use search_files. Returns file text as a string in data.content.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the file to read"
            }
          },
          "required": [
            "path"
          ]
        }
      }
    },
    {
      "type": "function",
      "function": {
        "name": "list_directory",
        "description": "List files and directories at the given path. Use when you need to explore a directory or verify a file exists; for pattern-matching files use search_files. Returns data.entries as an array of { name, isDirectory } objects.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the directory to list (optional, defaults to the workspace root)"
            }
          },
          "required": []
        }
      }
    }
  ],
  "tool_choice": "auto"
}
```

The recorded OpenAI first-round request body with parallel calls disabled:

```json
{
  "model": "gpt-5.2-pro",
  "messages": [
    {
      "role": "user",
      "content": "Plan alpha."
    }
  ],
  "reasoning_effort": "none",
  "tools": [
    {
      "type": "function",
      "function": {
        "name": "read_file",
        "description": "Return the full text content of a file at the given path. Use when you need to read or analyze file contents; for searching within files use search_text; for finding files by pattern use search_files. Returns file text as a string in data.content.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the file to read"
            }
          },
          "required": [
            "path"
          ]
        }
      }
    },
    {
      "type": "function",
      "function": {
        "name": "list_directory",
        "description": "List files and directories at the given path. Use when you need to explore a directory or verify a file exists; for pattern-matching files use search_files. Returns data.entries as an array of { name, isDirectory } objects.",
        "parameters": {
          "type": "object",
          "properties": {
            "path": {
              "type": "string",
              "description": "Path to the directory to list (optional, defaults to the workspace root)"
            }
          },
          "required": []
        }
      }
    }
  ],
  "tool_choice": "auto",
  "parallel_tool_calls": false
}
```

Before a native-conversation round is sent, the daemon measures its input with the compatible
input measurement and the run's prompt budget. A round over budget is refused before any send.
The trace records `context.budget.exceeded` and `planning.tools.aborted` with
`error: "context_budget_exceeded"`, and the run fails with `context_budget_exceeded` without a
paid-budget escalation.

## Planning read tools

Planning rounds offer four read-only tools over the request portal: `read_file`,
`list_directory`, `search_files` and `search_text`.

- `read_file` takes `path` and returns `data.content` as text. Invalid UTF-8 bytes become U+FFFD.
- `list_directory` takes an optional `path` (the portal root by default) and returns `data.entries` sorted by name as `{ "name", "isDirectory" }` objects.
- `search_files` takes `pattern` and an optional `path` (the portal root by default). It returns
  `data.files` with the matching regular files as portal-relative paths in sorted order. The glob
  dialect supports `*`, `?`, `[...]`, `**` and one level of `{a,b}` alternatives. A name can have any
  character, also a line break, except `\`. `?` and a class match one character. A class that starts with `!` or `^`
  matches each character that is not in it, but not `/`. `./a.txt` and `dir//a.txt` find the same files as
  `a.txt` and `dir/a.txt`. A pattern that ends with `/` finds no file. To find a name with `[`, use the
  class `[[]`. Extended globs (`@(`, `!(`, `+(`, `*(`, `?(`), nested braces, a `\` outside a class and a
  POSIX class such as `[[:alpha:]]` are refused with `unsupported glob syntax`. An absolute pattern, a
  `..` component and a `\` at the start are refused with `Access denied: path is outside allowed roots`.
  One walk visits at most 20,000 entries and descends at most 32 directories. A result that exceeds
  `tools.max_round_replay_bytes` or the broker result cap is truncated to fit.
- `search_text` takes `pattern` and `path`, plus an optional `case_sensitive` flag (default
  `true`). The pattern is Go RE2.
  Directories in [`tools.grep_search.exclude_dirs`](config.md#core-step-execution-settings) are skipped, a file that contains a NUL byte is
  skipped, and each file scan reads at most 8 MiB. The result is a JSON array of
  `{ "file", "line", "content" }` objects in sorted file and line order, up to
  `tools.grep_search.max_results` matches and the broker result cap. The `file` is portal-relative
  and the content is trimmed.

A call of either search tool has the five second call deadline, also inside one large directory or
one long line. It returns `deadline_exceeded` when the deadline expires, and no partial result.

The pattern of both search tools has at most 512 bytes. A longer or invalid pattern is refused with
`invalid search pattern`. The same limit applies in step execution.

These tools read the live portal directory, but not its Git data. A path with a `.git` component is
refused with `Access denied: path is outside allowed roots`, at any depth, in any letter case and also as
`git~1`. The list and both searches leave out such an entry without a note in the result. This is also
true for the `.git` file of a worktree or a submodule. `.gitignore` and `.github` are not Git data.

Only `search_text` uses the exclude list. The other tools read each other file of the portal, and the
text goes to the provider. Keep no credentials in the files of a portal.

Paths are relative to the portal root. A path may start with `@<alias>/` for the request portal; the prefix is removed before the broker runs the call. Another alias, an absolute path and a `..` segment are refused before any broker read with `Access denied: path is outside the request portal`. An absolute search pattern or a `..` path segment is refused with `Access denied: path is outside allowed roots`.

A search result uses portal-relative paths so the next round can pass a returned path back to
`read_file`:

```json
{"files":["node_modules/pkg/ignored.ts","src/alpha.ts","src/nested/gamma.ts"]}
```

```json
[{"file":"docs/readme.md","line":2,"content":"alpha beta"}]
```

A search refusal returns `{ "success": false, "error": "..." }`:

```json
{"success":false,"error":"invalid search pattern"}
```

The broker runs each call under the run-bound grant and one activation lease. It refuses symlinks, special files, hard links, mount crossings and invalid paths with `Access denied: path is outside allowed roots`. A missing entry returns `File: <path> not found` or `Directory: <path> not found`. Each result is capped to the configured result byte limit, and a call over its five second deadline returns `deadline_exceeded`.

A mock round can request a file and a directory:

```json
{"id":"read_alpha","tool":"read_file","params":{"path":"src/alpha.ts"},"result":{"success":true,"data":{"content":"export const alpha = 1;\nexport const beta = 2;\n"}}}
{"id":"list_src","tool":"list_directory","params":{"path":"src"},"result":{"success":true,"data":{"entries":[{"name":"alpha.ts","isDirectory":false},{"name":"nested","isDirectory":true}]}}}
```

A refused call returns `{ "success": false, "error": "..." }`:

```json
{"id":"bad_path","tool":"read_file","params":{"path":"../outside.txt"},"result":{"success":false,"error":"Access denied: path is outside the request portal"}}
```

## Skipped gates and refusals

With `[quality_gate] enabled = true`, the daemon assesses each new request before it creates a run. A request in the proceed or enrichment band enters planning with its assessment in the immutable `request/quality` slot. A vague request stays in the requests directory. Its trace has a `request.clarification.requested` row with the request ID, file digest, round and questions. A blocked request has a `request.quality.rejected` row. Neither outcome creates a run.

To find held requests, run this command from the workspace root:

```bash
exactl log list --db .exa/journal.db --filter request.clarification.requested -o json
```

Answer a held request with `exactl request clarify <request-id> --answer <question-id>=<text>`, as the [README](../README.md#request-planning) shows, or edit the request file. Either way the file gets a new digest, and intake assesses the new revision again. The gate writes these journal rows:

| Row | Written when |
| --- | --- |
| `request.quality_assessed` | A revision is assessed. It records the score, recommendation, issue count and mode. |
| `request.quality.enriched` | An admitted run stores an enrichment. |
| `request.quality_gate.failed` | The assessment call failed. The reason is `assessment_unavailable`, and the cause is `prompt_too_large`, `prompt_invalid`, `response_invalid`, `provider_error` or the provider refusal reason. |
| `request.clarification.requested` | A revision is held. It records the request ID, file digest, round and questions. |
| `request.clarification.answered` | `exactl request clarify` appended the answers of a round. |
| `request.clarification.refused` | `exactl request clarify` refused an answer. |
| `request.clarification.exhausted` | A revision still needs clarification after `max_clarification_rounds` answered rounds. No run is created. |
| `request.quality.rejected` | A revision is blocked. |
| `request.skipped` | A held, blocked or exhausted revision is seen again with the same digest. The reason is `clarification_pending`, `quality_rejected` or `clarification_exhausted`. |

Clarification rounds belong to one request trace, the `trace_id` of the request file. A new
request with another `trace_id`, written under a file name that an earlier request used, starts
at round 1 with its own questions. The rounds, held digest and outcome of the earlier request
do not apply to it.

The daemon stores `request/quality` and `request/enriched` before the admission transaction.
When that transaction fails, the next detection of the same revision reuses the stored
assessment and enrichment. It makes no second provider call and writes no second
`request.quality_assessed` or `request.quality.enriched` row. A stored assessment that does not
decode refuses the detection, and the daemon logs `run.refused` with `run_publish_failed`.

With the gate disabled, intake writes no quality-gate rows. The planning-tool skip row is `planning.tools.skipped`; request analysis runs before planning and journals `request.analyzed` unless `[request_analysis] enabled = false`.

`exactl log list` prints a table row for each journal entry and replaces every control character
(Unicode category Cc) and format character (category Cf) in a rendered value with a space. For
example, a target value `a\u202eb\u2066c` with U+202E RIGHT-TO-LEFT OVERRIDE and U+2066
LEFT-TO-RIGHT ISOLATE prints as `a b c`. The table omits the payload; `-o json` preserves the
original valid strings for both the target and payload.

Common refusal reasons: `flow_unsupported`, `request_empty`, `request_too_large`, `frontmatter_invalid`, `deliverable_invalid`, `missing_trace_id`, `portal_binding_missing`, `symlink_refused`, `duplicate_ingress`, `planning_unavailable`, `plan_image_invalid`, `plan_validation_failed`, `drift_check_failed`, `run_content_unrecoverable`, `revision_limit_reached`, `journal_busy`, `prompt_budget_exceeded`, `skill_load_failed`, `portal_binding_stale`, `backend_unqualified`, `budget_exceeded`, `classification_exceeds_destination`.

A plan reply is invalid when it is not one raw JSON object with a strict `envelope` and optional
`plan` member, or when the envelope, conversion, body, deliverable classification or retry prompt
fails its bound. The daemon asks again with bounded rejection feedback, records
`plan.validation.retry`, and after two retries records `plan.validation.failed` and fails the run
with `plan_validation_failed`.

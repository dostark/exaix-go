---
name: commit
agent: general
tools:
  - read_file
  - run_command
scope: dev
title: "Commit"
description: Create a structured commit message for exaix-go and the parent plan step.
short_summary: "Create a structured commit message for exaix-go and the parent plan step."
version: "1.1.0"
topics: ["go", "commit", "plan"]
qwen_skill: commit
---

````text
Key points

- Review `git status`, `git diff --cached` and `git diff` before committing.
- Include all current changes unless the prompt excludes them. The default scope is every
  staged and unstaged change on the branch.
- Split logically distinct changes into separate commits. Every batch keeps the full schema.
- Stage a batch completely. `make check` refuses to run while an unstaged tracked change
  exists, so a partly staged worktree blocks the pre-commit hook.
- Run the Go gates for the touched code before proposing the command.
- Preflight every message: each `impact:` component word appears in `what:`, and a batch
  over three staged files has two `what:` bullets.
- Subject line: `<type>(<scope>): <summary>`. Body: the structured fields.
- The commit-msg hook runs `tools/commitmsg -files <count> <message-file>`. CI runs the
  same tool with `-range`.

Default scope and batching

- Start with `git status`, `git diff --cached` and `git diff`.
- No narrower scope named? Treat every current change as in scope and bundle it logically.
- Stage one batch at a time with explicit paths, commit it, then stage the next batch.
- The bullet rule counts staged files. A batch over three staged files needs two `what:`
  bullets.
- Keep a change out of a commit only when the prompt or the user excludes it.
- Every batch must satisfy the full structured schema on its own.

⚠️ Branch safety

- Work on a `feat/<phase>` branch cut from `go-port`. `main` is the released line.
- Agents never push, open a pull request, merge a branch or change branch protection. The
  owner publishes the branch and supplies the required-check receipt.
- Do not switch branches, rebase or amend during a commit step. Commit on the branch that
  holds the work.
- Never use `git commit --no-verify`. Fix the message or the failing gate and retry.

Plan-step commits (phase-plan implementation)

- A plan-step commit carries `plan: exaix-dev-docs/planning/<phase>.md#<step>`. The path
  contains no `#` before `.md#<step>`, and the step is a decimal number.
- A plan-step commit spans three repositories: the parent, `exaix-dev-docs` and `exaix-go`.
- Do not commit `exaix-dev-docs` or `exaix-go` first, and do not run a bare `git commit` in
  the parent for a plan step.
- Stage the plan-document change in the parent submodule and the Go code and tests in
  `exaix-go`. Then run from the parent checkout:
  `deno run -A scripts/commit_plan_step.ts <message-file> --commit`
- The orchestrator preflights provenance. It requires an added staged line in the plan
  document, a clean worktree in each child, and an unchanged parent index. It commits the
  children, updates their gitlinks and commits the parent.
- When the Go hooks are installed, the child `git commit` runs the Go commit-msg hook. The
  parent commit runs the parent validator. The same message must pass both. Preflight the
  message file first with `go run ./tools/commitmsg <message-file>` inside `exaix-go` so a
  format or `impact:`/`what:` mismatch fails immediately instead of after a child commit and
  `make check`.
- For a direct commit inside `exaix-go` with no plan step, omit `plan:` and let the Go
  commit-msg hook validate the message.
- The orchestrator stores a receipt at `$(git rev-parse --git-path plan-step-receipt.json)`
  in the parent (works in linked worktrees as well as `.git/`) and compares the message
  byte-for-byte. A different message fails with
  "A different plan-step commit is pending".
- Keep the message file after a failed commit. When a hook rejects in `exaix-go`, fix the
  files, re-stage them and rerun with the same bytes: the rerun reads the new staged files
  of a repository that is not yet committed.
- To change the message, or the files of a repository that already committed, run
  `deno run -A scripts/commit_plan_step.ts --abort` from the parent checkout first. It
  soft-resets each committed child, restores the parent gitlinks and removes the receipt.
  Do not reset by hand or edit the receipt.
- The orchestrator runs the parent Markdown path check on `.md` files staged in
  `exaix-go` before it commits anything. Run the gates before the commit so the first run
  succeeds.

Required validation before commit

- `make check-step` is the step gate for `internal/`-only (and `internal/` + docs) steps;
  `make check` is the step gate for `cmd/`, `tools/`, verified, cutover, or multi-tree steps.
  The [gate tiers](../../../docs/tooling.md#gate-tiers) table lists what each tier runs.
- Cross-repository gates: parent gates also read this repository's files. Run each one
  whose trigger applies from the parent checkout before the commit, not at the merge:

  | Gate | Trigger | Command |
  | --- | --- | --- |
  | Parent Markdown path check | any staged `.md` file, including `testdata/` and fixtures | `deno task check:md-path` |
  | Parent step-manifest check | a plan-step commit or a plan edit | `deno run -A scripts/check_step_manifests.ts <plan>` |
  | Parent commit-message check | the parent commit that bumps the `exaix-go` pointer | the parent commit-msg hook |

- `make check` fails when an unstaged tracked change exists. Stage or revert it first.
- `make check` does not read the commit message. `tools/commitmsg` checks the message
  through the commit-msg hook, and CI checks it with `-range`.
- Install the hooks once per checkout with `make hooks`. It writes the pre-commit hook and
  the commit-msg hook through the Git hook path, so a clone and a submodule checkout behave
  the same.
- Use focused tests for the touched package, for example `go test -run 'TestName' ./internal/daemon`.
  `make check` runs the host suite over `./...`. Do not run `go test ./...` or
  `make test` before it: that repeats the slowest gate.
- Run the gates in this order, once each:
  1. Focused tests for the touched packages.
  2. `go run ./tools/lint run <touched packages>`.
  3. Stage every change in all three trees.
  4. `make check-step` (for `internal/`-only or `internal/` + docs steps) or `make check` (for `cmd/`, `tools/`, verified, or cutover steps), once.
  5. `commit_plan_step.ts`, or `git commit` for a direct commit.
- The pre-commit hook runs `make check-cached`. It skips the rerun when `make check` passed
  on the same index tree, Go version and untracked files. An edit after step 4 makes the hook
  run the full list inside the commit. If it fails there, `exaix-dev-docs` is already
  committed and needs the rollback above.
- Redirect a long gate run to a temp file and keep its exit status. A background run must
  exit with that status, so its completion notice reports a failure. Do not rerun the
  command to read the result:

  ```bash
  make check > /tmp/exaix-go-check.txt 2>&1; rc=$?
  echo "exit=$rc" >> /tmp/exaix-go-check.txt
  grep -E "FAIL|failed|needs to|broken link|Error [0-9]|Unstaged" /tmp/exaix-go-check.txt
  exit $rc
  ```

- Trust `exit=0` only. A pass line from one target does not mean the whole list passed.

- The Go gates have no coverage or LCOV target. Run coverage only when the user asks.
- If `#next-steps` already ran `make check` successfully on the same tree, reuse that
  result and cite it in `tests:`. The pre-commit hook reuses it through the stamp. Rerun
  only when a later edit invalidates it or the result is unverified.
- A required check that did not run is blocking. Name it in `tests:` and do not present the
  commit as ready.

Mandatory schema

```text
<type>(<scope>): <summary>

what: <what this commit is about>
rationale: <why>
tests: <commands and result>
who: <real identity>
impact: <component>: <detail>
plan: exaix-dev-docs/planning/<phase>.md#<step>
```

- Only `what`, `rationale`, `tests`, `who` and `impact` are required.
- `plan:` is required for a plan step and omitted otherwise.
- Optional fields are `conversation_id`, `links`, `prompt`, `tool_audit` and `model`.
- `impact:` holds one or more `component: detail` entries separated by `;`.
- A commit that changes more than three files needs at least two `- ` bullets in `what:`.

⚠️ Identity accuracy

- State your real agent and model name. Never invent a model version or an agent name.
- A wrong identity fails review even when `tools/commitmsg` accepts the message.

⚠️ Validator traps (tools/commitmsg)

- Subject shape: the type is one of `feat`, `fix`, `chore`, `docs`, `test`, `refactor`,
  `perf`, `build` and `ci`. The optional scope is lowercase `[a-z0-9-]+` inside
  parentheses. A colon and one space follow. A `Merge ...` subject is exempt.
- Field parser: a new field starts only on a physical line that begins at column 0 with a
  known field name followed by `:`. Keep every field name at column 0, and never begin a
  wrapped line with a known field name such as `tests:` or `plan:`.
- Blank lines do not end a field. Prose after a blank line still appends to the previous
  field. Put no trailing block after `impact:`.
- A required trailer such as `Co-Authored-By:` also appends to the last field. After
  `plan:` it breaks the `plan:` shape. End the fields with a free-text field such as
  `model:`, then put the blank line and the trailer.
- Bullet rule: the hook passes the staged file count. Over three files, `what:` needs at
  least two lines whose trimmed form starts with `- `. One paragraph fails.
- Component traceability: the text before `:` in each `impact:` entry must appear,
  case-insensitively, inside the whole `what:` field. Write `what:` first and mirror its
  real component names in `impact:`.
- Multi-word wrap trap: the check joins the physical lines of `what:` with a newline and
  runs a plain substring test. A component split across a line wrap does not match, for
  example `commit\nvalidator` is not `commit validator`. Keep a multi-word component on
  one physical line.
- Semicolons split `impact:` entries. Every part must read `component: detail`. A plain
  clause after `;`, such as `; no runtime change`, fails with "needs <component>: <detail>".
  Put the note inside the detail of an existing entry.
- `impact:` needs at least one entry, and every entry needs both a component and a detail.
- `plan:` shape: `^[^#]+\.md#\d+$`. A `#` inside the path, a missing `.md` or a non-numeric
  step fails the check.
- Range mode: `-range <rev>..<rev>` validates every commit in the range. A clean top commit
  cannot hide an earlier failure. Check a finished branch with
  `go run ./tools/commitmsg -range go-port..HEAD`.
- Fast check: validate the message before the commit with
  `go run ./tools/commitmsg -files <count> <message-file>`. Do not let the hook be the first
  check. Take the count from the index, not by hand:
  `go run ./tools/commitmsg -files "$(git diff --cached --name-only | wc -l)" <message-file>`.
- For a plan step, the parent validator owns provenance and the arrow-path rules. Run
  `commit_plan_step.ts` once without `--commit` to get the preflight verdict before the
  real commit. A plan-step bullet that names a path after `→` must point at a staged file
  in the owning repository.

Canonical prompt (short):
"You've completed [work]. Create a MANDATORY structured commit message.
Review all staged and unstaged changes first, split them into logical commit batches
unless the prompt says otherwise, commit the full current scope in those batches, run the
Go gates, then follow the schema: subject line, then what:, rationale:, tests:, who:, and
impact:. Add plan: only for a plan step. Identify yourself accurately."

Examples

- "feat(tooling): validate Factory port classifications

  what: Add the versioned inventory format and the classify and close checker.
  - Add the inventory schema, export list and phase catalog.
  - Add tools/inventory with classify and close modes.

  rationale: Later phases need one inventory whose planned evidence can become verified
  closure evidence.
  tests: 12/12 inventory tests passed. make check passed.
  who: <real agent and model>
  impact: tooling: validate Factory inventory classification and closure
  plan: exaix-dev-docs/planning/phase-246-go-port-stage-0-go-engineering-foundation.md#8"

- "fix(layercheck): allow lower internal packages in Layer 0

  what: Accept the lower internal imports that Layer 0 may use.
  - Drop the blanket internal-import ban for Layer 0.
  - Keep the Layer 1 and platform I/O bans.

  rationale: The l0-layer rule rejected legal edges and made the layer table unusable.
  tests: 8/8 layercheck tests passed. make check passed.
  who: <real agent and model>
  impact: tools/layercheck: accept lower internal imports in Layer 0"

Do / Don't

- ✅ Use a blank line after the subject line.
- ✅ Treat staged and unstaged task changes as in scope by default.
- ✅ Split unrelated changes into separate structured commits.
- ✅ Stage a full batch before running the hook. `make check` rejects unstaged tracked
  changes.
- ✅ Run the Go gates before proposing the command.
- ✅ On hook failure, fix the message or the gate and retry `git commit`. Never
  `--no-verify`.
- ✅ Ground `impact:` in a real component: a package, `tools/<name>`, `docs/<file>` or a
  build target.
- ✅ Use semicolons in `impact:` only between `component: detail` entries.
- ✅ Validate the message locally before the commit runs.
- ❌ Commit `exaix-dev-docs` or `exaix-go` before `commit_plan_step.ts`.
- ❌ Name a component in `impact:` that the `what:` bullets do not mention.
- ❌ Use a single paragraph for everything.
- ❌ Ignore unstaged task changes unless the prompt narrows scope.
- ❌ Bundle unrelated changes into one commit when they are separable.
- ❌ Present a commit as ready while a check fails or was skipped without a stated reason.
- ❌ Skip mandatory fields: rationale, tests, who, impact.
- ❌ Add a `plan:` field to work that is not a plan step.
- ❌ Hallucinate a model version or agent name.

Related skills: #next-steps, #review-phase-code, #refactor, #go-development

Workflow chain: #plan → #review-phase-plan → #next-steps → #review-phase-code →
**#commit** → #self-improvement

Expected response pattern:

1. Review and summarize staged and unstaged changes; decide the commit count and batches.
2. Run and summarize the Go gates, or state exactly what still must run.
3. Show the `git add` commands for the full intended scope of the batch.
4. Show the structured `git commit -F <message-file>` command per batch. A message file
   keeps the multi-line fields intact for `tools/commitmsg`.
5. Verify every mandatory field; list any blocking validation issue.
````

## Related

- [AGENTS.md](../../../AGENTS.md) — branch, gate and cross-repository commit rules
- [docs/tooling.md](../../../docs/tooling.md) — commit-message validator and hook targets
- [docs/layout.md](../../../docs/layout.md) — the component names that `impact:` may use

## See also

- [next-steps](../next-steps/SKILL.md) — step-based workflow that commits per step
- [go-development](../go-development/SKILL.md) — layer rules and gate expectations
- [self-improvement](../self-improvement/SKILL.md) — terminal retrospective after the commit

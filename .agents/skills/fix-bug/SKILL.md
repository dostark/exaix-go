---
name: fix-bug
agent: general
tools:
  - read_file
  - write_file
  - patch_file
  - search_files
  - run_command
  - git_status
  - git_commit
scope: dev
title: "Fix a Go Bug (#fix-bug)"
description: Fix a Go bug or failing test with a regression test first, a minimal root-cause fix, Go gates and a structured commit.
short_summary: "Go bug-fix workflow: reproduce → regress → fix → make check → commit. Never skip the regression test."
version: "1.1.0"
topics: ["go", "bug-fix", "tdd", "regression", "root-cause", "ci"]
qwen_skill: fix-bug
---

```text
Key points

- NEVER fix before a failing regression test. RED must come first.
- Fix only the root cause, not the symptom. Diff the fix to confirm scope.
- Hard or intermittent bug? Record one symptom-specific reproduction and rank
  falsifiable causes. Probe one variable at a time.
- A successful command is not reproduction evidence unless it asserts the
  reported symptom.
- For performance defects, compare the same workload in the same environment.
- File-scoped tests by default; `make check` only after the focused test passes.
- Multiple failing packages? Identify the single root cause first — one fault,
  one regression test.
- All Go gates pass before committing.
- No GREEN after two attempts: revert, use #explore or #review-phase-code, retry.
- Tracing more than ~20 files? Read in batches of 5–10, record findings, continue.

Canonical prompt (short):
"Fix <Go bug or failing test>. Reproduce it in a regression test first, then implement
the minimal fix to make it pass. Run make check and commit with #commit."

Examples
- "#fix-bug tools/layercheck misses a cgo import in a windows-tagged file"
- "#fix-bug go test ./tools/conformance — tampered case-set test fails"

Workflow
────────
REPRODUCE
  1. Read the bug report or failing test output in full.
  2. Locate the Go source file(s) and the owning `_test.go` file(s).
  3. Confirm reproducibility:
       go test ./path/to/package            (existing failing tests)
       go vet ./path/to/package             (compile and vet errors)
  4. Find the root cause by reading source — not just the stack trace.

HARD-BUG DIAGNOSIS (optional)
  4a. Use this branch when the cause is unclear or the failure is intermittent.
      - Record the expected result and the exact reported symptom.
      - Run one bounded command that asserts that symptom. Keep the observed failure.
        Record input, fixture, seed, time, network and execution limits. Redact secrets.
      - Reduce the reproduction while the same failure remains.
      - Rank the plausible causes. Give each cause a testable prediction.
      - Test one prediction at a time. Record the observation and reject disproved causes.
      - For intermittent failures, record attempts and failures before and after the fix.
        A sample with no failures does not prove the failure is impossible.
      - For performance defects, read the metric and threshold from the requirement.
        Compare identical workloads in a controlled environment. Record uncertainty
        instead of asserting causality from an unmatched comparison.
  4b. If the symptom cannot be reproduced, record the commands, results and missing
      evidence. Do not apply a speculative fix. Remove temporary instrumentation.

REGRESSION TEST (RED)
  5. In the owning `_test.go` file, write a named test that:
     - reproduces the minimized symptom at the real failing boundary
     - is named "TestFix<Component><WhatItShouldDo>"
     - uses the package's existing helpers and `testdata` fixtures
  6. Confirm RED: the new test fails before the fix.
       go test ./path/to/package            → must fail

FIX (GREEN)
  7. Minimum change to pass the regression test.
     - No unrelated refactors in the same change.
     - No public contract changes unless strictly necessary.
     - Keep imports inside the layer table.
  8. Run the regression test again — it must pass.
       go test ./path/to/package            → must pass

GO GATES
  9.  go test -race ./path/to/package
  10. make lint
  11. make layercheck
  12. make conformance      (when the bug touches a frozen suite)
  13. make check            (full local gate list)
  14. No regressions in adjacent packages touched by the change.

COMMIT
  15. Use #commit. Type: `fix(<scope>): <description>`. Fields: what:, rationale:,
      tests:, who:, impact:. The component before the colon in impact: must appear
      in what:, and every commit message passes `tools/commitmsg`.

Do / Don't
- ✅ Write the regression test BEFORE the fix. RED first.
- ✅ Name the regression test after the failure scenario.
- ✅ Confirm RED before implementing.
- ✅ Fix only the root cause — keep the diff minimal.
- ✅ Use the package's existing Go test helpers and `testdata`.
- ✅ Run `make check` before committing.
- ✅ Use #commit for the final message.
- ✅ Assert the reported symptom; an exit code alone is not evidence.
- ✅ Rank causes and test one falsifiable prediction at a time.
- ✅ Record attempts and failures for intermittent bugs.
- ✅ Compare performance on identical workloads and environments.
- ❌ Fix without a regression test.
- ❌ Refactor unrelated code in the same change.
- ❌ Skip Go gates.
- ❌ Suppress a test to make it "pass".
- ❌ Use `git commit --no-verify`.
- ❌ Treat a nearby exception or a successful command as the reported symptom.
- ❌ Patch from a hypothesis when reproduction is unavailable.
- ❌ Claim a speedup from different workloads or environments.
- ❌ Add Deno or TypeScript source to this repository.

Related: #next-steps (return after the fix); #commit (structured commit);
#audit-security (security-related bugs first); #refactor (new literals or duplication).

## Output Format

1. **Reproduction** — command, observed symptom, controls and bounds.
1. **Rejected causes** — ranked hypotheses and the observation that rejected each.
1. **Root cause** — why the remaining cause is confirmed.
1. **Regression test** — file path and test name.
1. **Fix summary** — what changed and why it resolves the root cause.
1. **Original-scenario verification** — the original reproduction result after the fix.
1. **Residual uncertainty** — intermittent frequency or unmatched measurements.
1. **Go gate results** — focused test, race, lint, layercheck, `make check`.
1. **Commit payload** — use #commit.

## Workflow Chain

#next-steps (bug discovered) → **#fix-bug** → #commit

## Related

- [AGENTS.md](../../../AGENTS.md)
- [Go test development](../go-test-development/SKILL.md)
- [Go development](../go-development/SKILL.md)
- [Go review](../go-review-code/SKILL.md)
- [Security audit](../audit-security/SKILL.md)
```

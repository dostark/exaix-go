---
name: conformance-corpus
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Conformance Corpus (#conformance-corpus)"
description: Consume, verify and replay frozen TypeScript reference suites in the Go repository.
short_summary: "Verify frozen reference suites and replay them with the independent Go implementation."
version: "1.1.0"
topics: ["go", "conformance", "fixtures", "port", "digests"]
qwen_skill: conformance-corpus
---

```text
Key points

- The TypeScript parent is the reference. This repository replays frozen JSON only.
- The parent generator owns snapshot cloning, the TS oracle and publication.
- The Go reader owns verification and replay. It never trusts a path or digest.
- A suite is immutable. The selected generation is one manifest.
- Reject unknown IDs, traversal, absolute paths, symlinks, duplicates, missing files,
  extra files, a wrong revision, a wrong version or a wrong digest.
- A failed regeneration keeps the previous suite replayable.
- No Deno or TypeScript source lives in this repository.

Canonical prompt (short):
"Add or verify a frozen conformance suite. Verify the manifest, generation, reference,
case set and digests, then replay every case with the Go implementation."

Suite layout

  testdata/conformance/<suite>/suite.json
  testdata/conformance/<suite>/generations/<digest>/manifest.json
  testdata/conformance/<suite>/generations/<digest>/cases/<case-id>.json

  suite.json selects one generation:
    schema_version, suite, generation, generator_version

  manifest.json records:
    schema_version, suite, generator_version,
    reference { parent, lockfile },
    cases [{ id, file, sha256 }]

  case file records:
    id, content, expected { kind, value | error }

Verification order

  1. Read `suite.json` once. Reject an unknown suite ID or an unsupported version.
  2. Require a 64-hex generation digest and containment under `generations/`.
  3. Read `manifest.json`. Hash its exact bytes and compare with the generation digest.
  4. Validate the manifest schema, suite ID, generator version and reference.
  5. Compare the selected suite with the directory and the manifest suite.
  6. For every case: validate the ID and file name, reject absolute paths, `..`,
     backslashes and symlink components, read the exact bytes and verify SHA-256.
  7. Compare the `cases/` directory set with the manifest. Reject extra and missing files.
  8. Replay only after the complete selected generation verifies.

Replay rules

- Compare tagged values recursively.
- Keep absent distinct from null.
- Compare mapping keys independent of order.
- Compare integer digits and float semantics explicitly.
- Compare dates, local times and offset instants.
- Record stable error categories: syntax, duplicate, out-of-range.
- A value mismatch names the case ID, expected and actual.
- An expected error case must observe the recorded category. A skipped error case is a gap.

Publication rules (parent generator)

- Generate in a temporary directory on the same filesystem.
- Verify the complete generation before renaming it under its digest.
- Publish by atomic replacement of `suite.json`.
- Refuse a live writer. Reclaim a stale writer after a bounded timeout.
- An interrupted run preserves the previous selection.

Command loop

  make conformance                 # replay the selected suite
  go test ./tools/conformance      # reader and tamper tests
  make check                       # full local gate list

Do / Don't

- ✅ Verify the reference parent and lockfile before reading cases.
- ✅ Verify every case digest over exact bytes.
- ✅ Reject a case set that differs from the manifest.
- ✅ Test a tampered byte, wrong revision, duplicate, missing case, unexpected file,
     escaping path and symlink.
- ✅ Keep the previous suite replayable after an interrupted regeneration.
- ✅ Record the suite ID, generation digest and reference revision in the plan step.
- ❌ Add a case by hand without a generator revision.
- ❌ Trust a file path from the manifest before containment checks.
- ❌ Skip an expected error case.
- ❌ Rewrite the selected manifest before the generation verifies.
- ❌ Add Deno or TypeScript source to this repository.

Output format

1. Suite ID, generation digest and reference revision.
2. Verification result per layer: manifest, generation, reference, case set, digests.
3. Replay result: case count, mismatches, error categories.
4. Tamper controls exercised.
5. Residual risk or owner-gated action.

Related

- [AGENTS.md](../../../AGENTS.md)
- [Tooling](../../../docs/tooling.md)
- [Dependencies](../../../docs/dependencies.md)
- [Next steps](../next-steps/SKILL.md)
- [Review phase code](../review-phase-code/SKILL.md)
```

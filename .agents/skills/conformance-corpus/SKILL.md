---
name: conformance-corpus
agent: general
tools:
  - read_file
  - patch_file
  - run_command
scope: dev
title: "Conformance Corpus"
description: Replay frozen TypeScript reference fixtures from the Go test suite.
short_summary: "Replay frozen TypeScript reference fixtures from Go tests."
version: "1.0.0"
topics: ["go", "conformance", "fixtures", "port"]
qwen_skill: conformance-corpus
---

# Conformance corpus

The TypeScript implementation is the reference. The Go side replays frozen suites.

## Rules

- Fixtures live under `testdata/conformance`.
- A suite names its reference revision, generator version and file digests.
- The reader pins the suite manifest once and verifies every digest before scoring.
- Reject unknown suite IDs, path traversal, absolute paths, symlinks, duplicates, missing
  files, extra files and an unexpected revision or version.
- A generation is immutable. Publish it by atomic rename of the selected manifest.
- A failed regeneration keeps the previous suite replayable.

## Procedure

1. Verify the reference revision and lockfile before reading fixtures.
2. Load the suite manifest and verify the complete file set.
3. Replay each case with the independent Go implementation.
4. Compare typed values, absent versus null, and stable error categories.
5. Record the suite ID, digest and result in the plan step.

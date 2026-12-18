# Memory

The Memory files under `<workspace>/Memory` are canonical. `memory.db` is a derived SQLite
index at `<workspace>/.exa/memory.db`. Hand edits to the files become searchable after
`exactl memory rebuild-index`.

## Files

| Path | Content |
| --- | --- |
| `Memory/Projects/<portal>/overview.md` | Portal overview |
| `Memory/Projects/<portal>/patterns.md` | Pattern sections with optional id marker, examples and tags |
| `Memory/Projects/<portal>/decisions.md` | Decision sections with date, rationale, alternatives and tags |
| `Memory/Projects/<portal>/references.md` | Reference links |
| `Memory/Execution/<trace_id>/context.json` | Execution record with summary and changes |
| `<workspace>/Memory/Global/learnings.json` | Global learnings, patterns, anti-patterns and statistics |

Pattern sections start with `## <name>` and decision sections start with
`## <YYYY-MM-DD>: <decision>`. An optional `<!-- id: <uuid> -->` line keeps a stable id.
`**Examples:**`, `**Alternatives considered:**` and `**Tags:**` lines carry the remaining
fields.

## Search

```sh
exactl memory search config
exactl memory search config --portal demo --tag storage --limit 10
exactl memory search config -o json
```

`memory search <query>` searches the derived index with SQLite FTS5. The query is split
into words and each word is quoted, so a quote, `NEAR(`, `*` or `-` stays literal text and
cannot change the query. `--portal <name>` filters to one portal. Repeat `--tag <tag>` to
require every tag. `--limit <n>` bounds the result count; the default is 20. Use
`--config` to choose the startup file before `EXA_CONFIG_PATH` or `exa.config.toml`.

Ranking uses the BM25 weights 5.0 for title, 1.0 for body and 3.0 for tags. The FTS5
tokenizer is `porter unicode61 remove_diacritics 2 tokenchars '_'`. A result carries a
`snippet()` excerpt of at most 64 tokens, never the full body.

The table columns are Type, Portal, Title and Score. JSON carries `id`, `kind`, `portal`,
`title`, `snippet`, `tags`, `trust`, `provenance` and `score`. Provenance holds `trace_id`,
`run_id` when present, `principal`, `source` (`run`, `operator` or `import`), `created_at`
and `expires_at` when present. Trust is one of `operator`, `operator-verified`,
`run-derived`, `imported` or `untrusted`.

## Rebuild

```sh
exactl memory rebuild-index
exactl memory rebuild-index -o json
```

`memory rebuild-index` reads the canonical Memory tree through an admitted root, refuses
symlink components, non-regular files and files over 4 MiB, and replaces `memory_entries`
and `memory_fts` in one transaction. A failed rebuild leaves the last valid index in
place. The command journals `memory.indices.rebuilt` with the indexed entry count.

Entries with a deleted status or tombstone are not indexed. Entries with trust
`run-derived` or `imported` expire after 90 days from `created_at` unless they carry an
explicit `expires_at` or a verified trust label; expired entries are excluded from ranking
and snippets. Legacy entries without a trust label index as `untrusted`. Embedding search
is not ported; JSON output carries `"embeddings": null`.

## Refusals

The command writes one line to stderr and leaves stdout empty. Startup failures use the
`config error:` prefix. Memory failures use `memory error:` with one of these categories:
`path_refused`, `file_too_large`, `invalid_entry`, `store_failed` or `journal_failed`.
Malformed arguments exit 2.

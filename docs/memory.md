# Memory

The Memory files under `<workspace>/Memory` are canonical. `memory.db` is a derived SQLite
index at `<workspace>/.exa/memory.db`. Hand edits to the files become searchable after
`exactl memory rebuild-index`.

## Files

| Path | Content |
| --- | --- |
| `<workspace>/Memory/Projects/<portal>/overview.md` | Portal overview |
| `<workspace>/Memory/Projects/<portal>/patterns.md` | Pattern sections with optional id marker, examples and tags |
| `<workspace>/Memory/Projects/<portal>/decisions.md` | Decision sections with date, rationale, alternatives and tags |
| `<workspace>/Memory/Projects/<portal>/references.md` | Reference links |
| `<workspace>/Memory/Execution/<trace_id>/context.json` | Execution record with summary and changes |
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
tokenizer is `porter unicode61 remove_diacritics 2 tokenchars '_'`. A text query result
carries a `snippet()` excerpt of at most 64 tokens. A tag-only query builds an excerpt of
at most 64 whitespace fields. Every snippet is capped at 1,024 UTF-8 bytes and ends with
`...` when cut; no result returns the full body.

The table columns are Type, Portal, Title and Score. JSON carries `id`, `kind`, `portal`,
`title`, `snippet`, `tags`, `trust`, `provenance` and `score`.

## Views

```sh
exactl memory project list
exactl memory project show demo -o json
exactl memory execution list --portal demo --limit 10
exactl memory execution show 00000000-0000-4000-8000-000000000001 -o json
exactl memory global show -o json
exactl memory global learnings -o json
exactl memory global stats -o json
```

Project list prints Name, Patterns and Decisions. Project show prints the portal overview,
patterns, decisions and references. Execution list prints Trace, Status, Portal, Agent and
Started, newest `started_at` first; execution show prints one execution record. Global show
prints the global memory document, global learnings prints the learnings, and global stats
prints the statistics object. Each command accepts `--config` and `-o` or `--output` with a
separate value or an equals sign.

A missing portal, trace id or global memory document exits 3 with
`memory entry not found`.

## Provenance

Every indexed entry records `trace_id`, `run_id` when present, `principal`, `source`,
`created_at` and `trust`; `expires_at` is present when the entry expires. `source` is `run`,
`operator` or `import`. `trust` is one of `operator`, `operator-verified`, `run-derived`,
`imported` or `untrusted`.

Execution records index as `run-derived` with `source` `run`, `trace_id` from the record,
`principal` from `agent_role` and `created_at` from `started_at`. Project memory indexes
with `source` `operator`, `principal` `operator` and trust `untrusted`. Global learnings
map `source` `execution`, `agent`, `learned` or `llm` to `run` and `user` to `operator`;
other sources map to `import`. A legacy entry without trace metadata records
`memory:<entry-id>` as its trace. Execution records without a trust label index as
`run-derived`. A missing or unknown trust label on any other entry stores as `untrusted`.

The trust labels are:

| Trust | Meaning |
| --- | --- |
| `operator` | The entry comes from an operator source. |
| `operator-verified` | An operator reviewed or verified the entry. |
| `run-derived` | The entry comes from execution memory and is excluded from planning search. |
| `imported` | The entry comes from an import. |
| `untrusted` | The entry has no trust metadata or an unknown trust label; global and project entries default here. |

Entries with trust `run-derived` or `imported` expire after 90 days from `created_at`
unless they carry an explicit `expires_at` or a verified trust label. Expired entries are
excluded from ranking and snippets.

## Rebuild

```sh
exactl memory rebuild-index
exactl memory rebuild-index -o json
```

`memory rebuild-index` reads the canonical Memory tree through an admitted root, refuses
symlink components, non-regular files and files over 4 MiB, and replaces `memory_entries`
and `memory_fts` in one transaction. A failed rebuild leaves the last valid index in
place. The command journals `memory.indices.rebuilt` with the indexed entry count.

Entries with a deleted status or tombstone are not indexed. Embedding search is not
ported; JSON output carries `"embeddings": null`.

## Delete

```sh
exactl memory delete 00000000-0000-4000-8000-000000000002 --reason operator_requested
exactl memory delete 00000000-0000-4000-8000-000000000002 -o json
```

`memory delete <id>` finds the global learning by id and writes a durable tombstone into
`<workspace>/Memory/Global/learnings.json` through a temporary file, rename and fsync. The
learning keeps `status: deleted` and gains `deleted_at` and `delete_reason`; its
`description` and references are cleared. The default reason is `soft_delete_requested`.

After the tombstone commits, the command removes the FTS row and marks the index row
deleted, so the entry is not searchable before the command reports success. The command
journals `memory.learning.deleted` with the id and reason, never the content. A restart
reconciles any tombstone still present in the canonical file by removing its search
eligibility, and a later rebuild never returns the deleted entry. A missing id exits 3 with
`memory entry not found`.

## Planning search tool

`search_memory` joins the planning tool offer when the blueprint permitted tools and the
blueprint grant both allow it. The tool searches the current portal and global memory
through the derived index without portal content and without a broker lease. Results are
classified `restricted` and carry `content_trust: untrusted`.

The result data lists `id`, `kind`, `portal`, `title`, `snippet`, `tags`, `trust`,
`provenance` and `score` per hit. Memory text stays JSON string data and is never treated
as an instruction. `run-derived` entries are excluded from planning results, and a hit
whose cited `run_id` has no run directory under `<workspace>/<paths.runtime>/runs` (default
`<workspace>/.exa/runs`) is dropped. The default limit is 5 and the maximum is 20. A role or blueprint without the
memory tool grant receives no offered tool, and a call to the unoffered tool is refused
with no search and no snippet.

## Refusals

The command writes one line to stderr and leaves stdout empty. Startup failures use the
`config error:` prefix. Memory failures use `memory error:` with one of these categories:
`path_refused`, `file_too_large`, `invalid_entry`, `store_failed`, `journal_failed`,
`canceled` or `deadline_exceeded`. Malformed arguments exit 2.

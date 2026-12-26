package memorystore

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

const fixtureMemoryRoot = "testdata/memory"

func openFixtureStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.Context(), fixtureMemoryRoot, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func rebuildFixture(t *testing.T) *Store {
	t.Helper()
	store := openFixtureStore(t)
	count, err := store.RebuildIndex(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if count != 5 {
		t.Fatalf("rebuilt %d entries, want 5", count)
	}
	return store
}

func searchFixture(t *testing.T, store *Store, query l0.MemoryQuery) []schemas.MemoryHit {
	t.Helper()
	hits, err := store.Search(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func TestRebuildIndexFromFiles(t *testing.T) {
	store := rebuildFixture(t)
	var entries, fts int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM memory_entries").Scan(&entries); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM memory_fts").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if entries != 5 || fts != 5 {
		t.Fatalf("rows entries=%d fts=%d, want 5 and 5", entries, fts)
	}
	first := searchFixture(t, store, l0.MemoryQuery{Text: "config", Limit: 10})
	if len(first) == 0 {
		t.Fatal("fixture search returned no hits")
	}
	count, err := store.RebuildIndex(t.Context())
	if err != nil || count != 5 {
		t.Fatalf("second rebuild = %d, %v", count, err)
	}
	second := searchFixture(t, store, l0.MemoryQuery{Text: "config", Limit: 10})
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("rebuild changed ranked hits:\nfirst=%+v\nsecond=%+v", first, second)
	}
}

func writeGlobalLearnings(t *testing.T, root string, learnings []map[string]any) {
	t.Helper()
	globalDir := filepath.Join(root, "Global")
	if err := os.MkdirAll(globalDir, 0o750); err != nil {
		t.Fatal(err)
	}
	document := map[string]any{
		"version": "1.0.0", "updated_at": "2026-01-01T00:00:00.000Z",
		"learnings": learnings, "patterns": []any{}, "anti_patterns": []any{},
		"statistics": map[string]any{
			"total_learnings": len(learnings), "by_category": map[string]any{},
			"by_project": map[string]any{}, "last_activity": "2026-01-01T00:00:00.000Z",
		},
	}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(globalDir, "learnings.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func learningDocument(id, title, description string, tags []string) map[string]any {
	if tags == nil {
		tags = []string{}
	}
	return map[string]any{
		"id": id, "created_at": "2026-01-01T00:00:00.000Z", "source": "user", "scope": "global",
		"title": title, "description": description, "category": "pattern", "tags": tags,
		"confidence": "high", "status": "approved",
	}
}

func TestSearchRanksWithBM25(t *testing.T) {
	root := t.TempDir()
	writeGlobalLearnings(t, root, []map[string]any{
		learningDocument("00000000-0000-4000-8000-000000000001", "quasar title match",
			"unrelated words here", []string{"other"}),
		learningDocument("00000000-0000-4000-8000-000000000002", "body target",
			"quasar appears in the body only", []string{"other"}),
		learningDocument("00000000-0000-4000-8000-000000000003", "tag target",
			"unrelated words here", []string{"quasar"}),
	})
	store, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	hits := searchFixture(t, store, l0.MemoryQuery{Text: "quasar", Limit: 10})
	if len(hits) != 3 {
		t.Fatalf("hits = %+v, want 3", hits)
	}
	if !strings.Contains(hits[0].Title, "title match") {
		t.Fatalf("first hit = %+v, want title match", hits[0])
	}
	if hits[0].Score <= hits[1].Score || hits[1].Score <= hits[2].Score {
		t.Fatalf("scores not descending: %+v", hits)
	}
	if !strings.Contains(hits[0].Snippet, "quasar") {
		t.Fatalf("snippet = %q, want match excerpt", hits[0].Snippet)
	}
}

func TestDriverHasFTS5(t *testing.T) {
	store := openFixtureStore(t)
	rows, err := store.db.QueryContext(t.Context(), "PRAGMA compile_options")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	found := false
	for rows.Next() {
		var option string
		if err = rows.Scan(&option); err != nil {
			t.Fatal(err)
		}
		if option == "ENABLE_FTS5" {
			found = true
		}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("SQLite driver compile options lack ENABLE_FTS5")
	}
}

func TestSearchFiltersByTagsAndPortal(t *testing.T) {
	store := rebuildFixture(t)
	portalHits := searchFixture(t, store, l0.MemoryQuery{
		Text: "config", Tags: []string{"config"}, Portal: "demo", Limit: 10,
	})
	if len(portalHits) != 1 || portalHits[0].Title != "Config shape" || portalHits[0].Portal != "demo" {
		t.Fatalf("portal tag hits = %+v", portalHits)
	}
	tagOnly := searchFixture(t, store, l0.MemoryQuery{Tags: []string{"memory", "storage"}, Limit: 10})
	if len(tagOnly) != 1 || !strings.HasPrefix(tagOnly[0].Title, "Decision:") {
		t.Fatalf("tag-only hits = %+v", tagOnly)
	}
	empty := searchFixture(t, store, l0.MemoryQuery{
		Text: "config", Tags: []string{"config", "memory"}, Limit: 10,
	})
	if len(empty) != 0 {
		t.Fatalf("AND tag hits = %+v, want none", empty)
	}
	other := searchFixture(t, store, l0.MemoryQuery{Text: "config", Portal: "other", Limit: 10})
	if len(other) != 0 {
		t.Fatalf("other portal hits = %+v, want none", other)
	}
}

func TestSearchEscapesFTSOperators(t *testing.T) {
	store := rebuildFixture(t)
	hostile := []string{
		`config" OR "1`, "NEAR(config storage)", "config*", "-config", `"`, "*",
		"NEAR(", "config OR storage", "'); DROP TABLE memory_entries; --",
	}
	for _, query := range hostile {
		if _, err := store.Search(t.Context(), l0.MemoryQuery{Text: query, Limit: 10}); err != nil {
			t.Fatalf("hostile query %q failed: %v", query, err)
		}
	}
	hits := searchFixture(t, store, l0.MemoryQuery{Text: "config* storage", Limit: 10})
	if len(hits) == 0 {
		t.Fatal("operator-like query returned no hits")
	}
	if hits = searchFixture(t, store, l0.MemoryQuery{Text: `"`, Limit: 10}); len(hits) != 0 {
		t.Fatalf("quote-only query hits = %+v", hits)
	}
}

func TestMemoryStoreRefusesSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "overview.md"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(root, "Projects")
	if err := os.MkdirAll(projects, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(projects, "evil")); err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err = store.RebuildIndex(t.Context()); !errors.Is(err, ErrPathRefused) {
		t.Fatalf("symlink rebuild error = %v, want path refused", err)
	}
	linkRoot := filepath.Join(t.TempDir(), "memory-link")
	if err = os.Symlink(root, linkRoot); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(t.Context(), linkRoot, filepath.Join(t.TempDir(), "memory.db")); !errors.Is(err, ErrPathRefused) {
		t.Fatalf("symlink root open error = %v, want path refused", err)
	}
}

func copyTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(source, path)
		if relErr != nil {
			return relErr
		}
		dest := filepath.Join(target, rel)
		if entry.IsDir() {
			return os.MkdirAll(dest, 0o750)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(dest, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRebuildKeepsLastGoodIndex(t *testing.T) {
	root := t.TempDir()
	copyTree(t, fixtureMemoryRoot, root)
	store, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := searchFixture(t, store, l0.MemoryQuery{Text: "config", Limit: 10})
	contextPath := filepath.Join(root, "Execution", "00000000-0000-4000-8000-000000000001", "context.json")
	if err = os.WriteFile(contextPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = store.RebuildIndex(t.Context()); err == nil {
		t.Fatal("rebuild with invalid execution accepted")
	}
	after := searchFixture(t, store, l0.MemoryQuery{Text: "config", Limit: 10})
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("failed rebuild changed index:\nbefore=%+v\nafter=%+v", before, after)
	}
}

func openStoreRoot(t *testing.T, root string) *Store {
	t.Helper()
	store, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func readRawLearning(t *testing.T, root, id string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "Global", "learnings.json"))
	if err != nil {
		t.Fatal(err)
	}
	document, err := decodeRawGlobal(data)
	if err != nil {
		t.Fatal(err)
	}
	learning := findRawLearning(document, id)
	if learning == nil {
		t.Fatalf("learning %s missing from canonical file", id)
	}
	return learning
}

func TestDeletedEntryStaysDeletedAfterRebuild(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000041"
	root := t.TempDir()
	writeGlobalLearnings(t, root, []map[string]any{
		learningDocument(id, "Quasar deleted", "quasar body", []string{"q"}),
	})
	store := openStoreRoot(t, root)
	if _, err := store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hits := searchFixture(t, store, l0.MemoryQuery{Text: "quasar", Limit: 10}); len(hits) != 1 {
		t.Fatalf("hits before delete = %+v", hits)
	}
	if err := store.Delete(t.Context(), id, "operator_requested"); err != nil {
		t.Fatal(err)
	}
	if hits := searchFixture(t, store, l0.MemoryQuery{Text: "quasar", Limit: 10}); len(hits) != 0 {
		t.Fatalf("hits after delete = %+v", hits)
	}
	if _, err := store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hits := searchFixture(t, store, l0.MemoryQuery{Text: "quasar", Limit: 10}); len(hits) != 0 {
		t.Fatalf("hits after rebuild = %+v", hits)
	}
}

func assertRawTombstone(t *testing.T, root, id string) {
	t.Helper()
	raw := readRawLearning(t, root, id)
	if raw["status"] != "deleted" || raw["delete_reason"] != "operator_requested" ||
		raw["description"] != "" {
		t.Fatalf("tombstone fields = %+v", raw)
	}
	if deletedAt, _ := raw["deleted_at"].(string); deletedAt == "" {
		t.Fatalf("deleted_at missing: %+v", raw)
	}
}

func assertDecodedTombstone(t *testing.T, root string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "Global", "learnings.json"))
	if err != nil {
		t.Fatal(err)
	}
	global, err := schemas.DecodeGlobalMemory(data, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(global.Learnings) != 1 || !global.Learnings[0].DeletedAt.IsSet() ||
		global.Learnings[0].DeleteReason.Value != "operator_requested" {
		t.Fatalf("decoded tombstone = %+v", global.Learnings)
	}
}

func assertDeletedIndexRow(t *testing.T, store *Store, id string) {
	t.Helper()
	var status, body string
	if err := store.db.QueryRowContext(t.Context(),
		"SELECT status, body FROM memory_entries WHERE id = ?", id).Scan(&status, &body); err != nil {
		t.Fatal(err)
	}
	if status != "deleted" || body != "" {
		t.Fatalf("index row status=%q body=%q", status, body)
	}
	var fts int
	if err := store.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM memory_fts").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if fts != 0 {
		t.Fatalf("fts rows after delete = %d", fts)
	}
}

func TestDeleteKeepsStatusDeleted(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000042"
	root := t.TempDir()
	writeGlobalLearnings(t, root, []map[string]any{
		learningDocument(id, "Quasar deleted", "quasar body", []string{"q"}),
	})
	store := openStoreRoot(t, root)
	if _, err := store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), id, "operator_requested"); err != nil {
		t.Fatal(err)
	}
	assertRawTombstone(t, root, id)
	assertDecodedTombstone(t, root)
	assertDeletedIndexRow(t, store, id)
	if err := store.Delete(t.Context(), "missing", "reason"); !errors.Is(err, ErrEntryNotFound) {
		t.Fatalf("missing delete error = %v, want not found", err)
	}
}

func deleteAndRestart(t *testing.T, root, id string) {
	t.Helper()
	store, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = store.Delete(t.Context(), id, "operator_requested"); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	if raw := readRawLearning(t, root, id); raw["status"] != "deleted" {
		t.Fatalf("canonical tombstone missing: %+v", raw)
	}
	restarted := openStoreRoot(t, root)
	if _, err = restarted.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hits := searchFixture(t, restarted, l0.MemoryQuery{Text: "quasar", Limit: 10}); len(hits) != 0 {
		t.Fatalf("hits after restart and rebuild = %+v", hits)
	}
}

func simulateInterruptedCleanup(t *testing.T, root, id string) {
	t.Helper()
	store, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	path := filepath.Join(root, "Global", "learnings.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	document, err := decodeRawGlobal(data)
	if err != nil {
		t.Fatal(err)
	}
	target := findRawLearning(document, id)
	target["status"] = "deleted"
	target["deleted_at"] = "2026-12-18T00:00:00.000000000Z"
	target["delete_reason"] = "operator_requested"
	target["description"] = ""
	updated, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	reconciled := openStoreRoot(t, root)
	if hits := searchFixture(t, reconciled, l0.MemoryQuery{Text: "quasar", Limit: 10}); len(hits) != 0 {
		t.Fatalf("reconciled hits before rebuild = %+v", hits)
	}
	if _, err = reconciled.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if hits := searchFixture(t, reconciled, l0.MemoryQuery{Text: "quasar", Limit: 10}); len(hits) != 0 {
		t.Fatalf("reconciled hits after rebuild = %+v", hits)
	}
}

func TestMemoryDeleteSurvivesInterruptedFileCleanup(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000043"
	root := t.TempDir()
	writeGlobalLearnings(t, root, []map[string]any{
		learningDocument(id, "Quasar deleted", "quasar body", []string{"q"}),
	})
	deleteAndRestart(t, root, id)
	interruptedRoot := t.TempDir()
	writeGlobalLearnings(t, interruptedRoot, []map[string]any{
		learningDocument(id, "Quasar deleted", "quasar body", []string{"q"}),
	})
	simulateInterruptedCleanup(t, interruptedRoot, id)
}

func TestRunDerivedEntriesExpire(t *testing.T) {
	const oldRunID = "00000000-0000-4000-8000-000000000051"
	const verifiedID = "00000000-0000-4000-8000-000000000052"
	const freshID = "00000000-0000-4000-8000-000000000053"
	oldRun := learningDocument(oldRunID, "Old run quasar", "quasar body", nil)
	oldRun["created_at"] = "2026-01-01T00:00:00.000Z"
	oldRun["trust"] = "run-derived"
	oldRun["source"] = "execution"
	verified := learningDocument(verifiedID, "Verified quasar", "quasar body", nil)
	verified["created_at"] = "2026-01-01T00:00:00.000Z"
	verified["trust"] = "operator-verified"
	fresh := learningDocument(freshID, "Fresh quasar", "quasar body", nil)
	fresh["created_at"] = "2026-12-01T00:00:00.000Z"
	fresh["trust"] = "run-derived"
	fresh["source"] = "execution"
	root := t.TempDir()
	writeGlobalLearnings(t, root, []map[string]any{oldRun, verified, fresh})
	store := openStoreRoot(t, root)
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	count, err := store.RebuildIndex(t.Context())
	if err != nil || count != 2 {
		t.Fatalf("rebuild = %d, %v, want 2", count, err)
	}
	hits := searchFixture(t, store, l0.MemoryQuery{Text: "quasar", Limit: 10})
	if len(hits) != 2 {
		t.Fatalf("hits = %+v, want 2", hits)
	}
	for _, hit := range hits {
		if hit.ID == oldRunID {
			t.Fatalf("expired run-derived hit returned: %+v", hit)
		}
	}
}

func readProvenanceRows(t *testing.T, store *Store) map[string][6]string {
	t.Helper()
	rows, err := store.db.QueryContext(t.Context(),
		"SELECT id, kind, trace_id, run_id, principal, source, created_at, trust FROM memory_entries")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[string][6]string{}
	for rows.Next() {
		var id, kind, traceID, runID, principal, source, createdAt, trust string
		if err = rows.Scan(&id, &kind, &traceID, &runID, &principal, &source, &createdAt, &trust); err != nil {
			t.Fatal(err)
		}
		if traceID == "" || principal == "" || source == "" || createdAt == "" || trust == "" {
			t.Fatalf("entry %s (%s) lacks provenance: trace=%q principal=%q source=%q created=%q trust=%q",
				id, kind, traceID, principal, source, createdAt, trust)
		}
		seen[id] = [6]string{traceID, runID, principal, source, createdAt, trust}
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return seen
}

func assertProvenanceRow(t *testing.T, seen map[string][6]string, id string, want [6]string) {
	t.Helper()
	if got := seen[id]; got != want {
		t.Fatalf("entry %s provenance = %+v, want %+v", id, got, want)
	}
}

func TestMemoryEntryProvenanceRecorded(t *testing.T) {
	const provenanceID = "00000000-0000-4000-8000-000000000061"
	const legacyID = "00000000-0000-4000-8000-000000000062"
	const spoofedID = "00000000-0000-4000-8000-000000000063"
	root := t.TempDir()
	copyTree(t, fixtureMemoryRoot, root)
	provenance := learningDocument(provenanceID, "Provenance quasar", "body quasar", []string{"t"})
	provenance["trace_id"] = "trace-1"
	provenance["run_id"] = "run-1"
	provenance["principal"] = "agent-x"
	provenance["trust"] = "operator-verified"
	provenance["source"] = "execution"
	provenance["created_at"] = "2026-12-01T00:00:00.000Z"
	legacy := learningDocument(legacyID, "Legacy quasar", "body quasar", nil)
	spoofed := learningDocument(spoofedID, "Spoof quasar", "body quasar", nil)
	spoofed["trust"] = "operator_authored"
	writeGlobalLearnings(t, root, []map[string]any{provenance, legacy, spoofed})
	store := openStoreRoot(t, root)
	count, err := store.RebuildIndex(t.Context())
	if err != nil || count != 7 {
		t.Fatalf("rebuild = %d, %v, want 7", count, err)
	}
	seen := readProvenanceRows(t, store)
	assertProvenanceRow(t, seen, provenanceID, [6]string{
		"trace-1", "run-1", "agent-x", "run", "2026-12-01T00:00:00.000Z", "operator-verified",
	})
	if seen[legacyID][5] != "untrusted" || seen[spoofedID][5] != "untrusted" {
		t.Fatalf("trust defaults: legacy=%q spoofed=%q", seen[legacyID][5], seen[spoofedID][5])
	}
	assertProvenanceRow(t, seen, "00000000-0000-4000-8000-000000000001", [6]string{
		"00000000-0000-4000-8000-000000000001", "", "senior-coder", "run",
		"2030-01-01T00:00:00.000Z", "run-derived",
	})
}

func TestSearchMemoryFiltersRunDerived(t *testing.T) {
	const liveID = "00000000-0000-4000-8000-000000000071"
	const staleID = "00000000-0000-4000-8000-000000000072"
	const runDerivedID = "00000000-0000-4000-8000-000000000073"
	const noRunID = "00000000-0000-4000-8000-000000000074"
	base := t.TempDir()
	root := filepath.Join(base, "Memory")
	live := learningDocument(liveID, "Live quasar", "quasar body", nil)
	live["trust"] = "operator-verified"
	live["run_id"] = "live-run"
	live["created_at"] = "2030-01-01T00:00:00.000Z"
	stale := learningDocument(staleID, "Stale quasar", "quasar body", nil)
	stale["trust"] = "operator-verified"
	stale["run_id"] = "stale-run"
	stale["created_at"] = "2030-01-01T00:00:00.000Z"
	runDerived := learningDocument(runDerivedID, "Run derived quasar", "quasar body", nil)
	runDerived["trust"] = "run-derived"
	runDerived["run_id"] = "live-run"
	runDerived["source"] = "execution"
	runDerived["created_at"] = "2030-01-01T00:00:00.000Z"
	noRun := learningDocument(noRunID, "No run quasar", "quasar body", nil)
	noRun["trust"] = "operator-verified"
	noRun["created_at"] = "2030-01-01T00:00:00.000Z"
	writeGlobalLearnings(t, root, []map[string]any{live, stale, runDerived, noRun})
	dbDir := filepath.Join(base, ".exa")
	if err := os.MkdirAll(filepath.Join(dbDir, "runs", "live-run"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), root, filepath.Join(dbDir, "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	hits, err := store.SearchMemory(t.Context(), l0.MemoryQuery{Text: "quasar", Portal: "demo", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, hit := range hits {
		ids[hit.ID] = true
	}
	if len(hits) != 2 || !ids[liveID] || !ids[noRunID] || ids[staleID] || ids[runDerivedID] {
		t.Fatalf("planning hits = %+v, want live and no-run only", hits)
	}
}

func TestReconcileDeletedRejectsUnsafeTree(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		assertReconcileRejects(t, setupSymlinkLearnings, ErrPathRefused)
	})
	t.Run("oversized", func(t *testing.T) {
		assertReconcileRejects(t, setupOversizedLearnings, ErrFileTooLarge)
	})
	t.Run("malformed", func(t *testing.T) {
		assertReconcileRejects(t, setupMalformedLearnings, nil)
	})
	t.Run("trailing data", func(t *testing.T) {
		assertReconcileRejects(t, setupTrailingLearnings, nil)
	})
}

func assertReconcileRejects(t *testing.T, setup func(*testing.T, string), want error) {
	t.Helper()
	root := t.TempDir()
	setup(t, root)
	_, err := Open(t.Context(), root, filepath.Join(t.TempDir(), "memory.db"))
	if want != nil {
		if !errors.Is(err, want) {
			t.Fatalf("open error = %v, want %v", err, want)
		}
		return
	}
	if err == nil {
		t.Fatal("malformed learnings open succeeded")
	}
}

func ensureGlobalDir(t *testing.T, root string) string {
	t.Helper()
	global := filepath.Join(root, "Global")
	if err := os.MkdirAll(global, 0o750); err != nil {
		t.Fatal(err)
	}
	return global
}

func setupSymlinkLearnings(t *testing.T, root string) {
	t.Helper()
	global := ensureGlobalDir(t, root)
	outside := filepath.Join(t.TempDir(), "learnings.json")
	if err := os.WriteFile(outside, []byte(`{"learnings":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(global, "learnings.json")); err != nil {
		t.Fatal(err)
	}
}

func setupOversizedLearnings(t *testing.T, root string) {
	t.Helper()
	global := ensureGlobalDir(t, root)
	data := bytes.Repeat([]byte(" "), maxMemoryFileBytes+1)
	if err := os.WriteFile(filepath.Join(global, "learnings.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func setupMalformedLearnings(t *testing.T, root string) {
	t.Helper()
	global := ensureGlobalDir(t, root)
	if err := os.WriteFile(filepath.Join(global, "learnings.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setupTrailingLearnings(t *testing.T, root string) {
	t.Helper()
	global := ensureGlobalDir(t, root)
	data := []byte(`{"learnings":[]} trailing`)
	if err := os.WriteFile(filepath.Join(global, "learnings.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTagSearchSnippetIsBounded(t *testing.T) {
	root := t.TempDir()
	body := strings.Repeat("a", maxMemoryFileBytes-1024)
	dir := filepath.Join(root, "Projects", "demo")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	content := "## Huge tag\n\n" + body + "\n\n**Tags:** huge\n"
	if err := os.WriteFile(filepath.Join(dir, "patterns.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	store := openStoreRoot(t, root)
	if _, err := store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	hits := searchFixture(t, store, l0.MemoryQuery{Tags: []string{"huge"}, Limit: 10})
	if len(hits) != 1 || hits[0].Title != "Huge tag" {
		t.Fatalf("tag hits = %+v, want one huge pattern", hits)
	}
	if len(hits[0].Snippet) > snippetMaxBytes {
		t.Fatalf("tag snippet bytes = %d, want <= %d", len(hits[0].Snippet), snippetMaxBytes)
	}
	if len(hits[0].Snippet) >= len(body) {
		t.Fatalf("tag snippet returned the full body: %d bytes", len(hits[0].Snippet))
	}
}

func TestSearchMemoryUsesConfiguredRuntimePath(t *testing.T) {
	const liveID = "00000000-0000-4000-8000-000000000091"
	base := t.TempDir()
	root := filepath.Join(base, "Memory")
	learning := learningDocument(liveID, "Runtime quasar", "quasar body", nil)
	learning["trust"] = "operator-verified"
	learning["run_id"] = "live-run"
	learning["created_at"] = "2030-01-01T00:00:00.000Z"
	writeGlobalLearnings(t, root, []map[string]any{learning})
	runtimeDir := filepath.Join(base, "custom-runtime")
	if err := os.MkdirAll(filepath.Join(runtimeDir, "runs", "live-run"), 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(base, ".exa", "memory.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := OpenWithRuns(t.Context(), root, dbPath, filepath.Join(runtimeDir, "runs"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	hits, err := store.SearchMemory(t.Context(), l0.MemoryQuery{Text: "quasar", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != liveID {
		t.Fatalf("planning hits = %+v, want cited run hit", hits)
	}
}

func TestMemoryStoreRefusesForeignSchema(t *testing.T) {
	t.Run("table", func(t *testing.T) {
		root := t.TempDir()
		dbPath := filepath.Join(t.TempDir(), "memory.db")
		db, err := sql.Open(driverName, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(t.Context(), "CREATE TABLE memory_entries (id TEXT)"); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		_ = db.Close()
		_, err = Open(t.Context(), root, dbPath)
		if !errors.Is(err, ErrSchemaRefused) {
			t.Fatalf("foreign table error = %v, want schema refused", err)
		}
	})
	t.Run("trigger", func(t *testing.T) {
		root := t.TempDir()
		dbPath := filepath.Join(t.TempDir(), "memory.db")
		store, err := Open(t.Context(), root, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = store.Close()
		db, err := sql.Open(driverName, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(t.Context(),
			"CREATE TRIGGER memory_entries_trigger AFTER INSERT ON memory_entries BEGIN SELECT 1; END"); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		_ = db.Close()
		_, err = Open(t.Context(), root, dbPath)
		if !errors.Is(err, ErrSchemaRefused) {
			t.Fatalf("foreign trigger error = %v, want schema refused", err)
		}
	})
}

func TestMemoryStoreRefusesUppercaseTrigger(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "memory.db")
	db, err := sql.Open(driverName, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	entries := strings.Replace(createEntriesSQL, "CREATE TABLE IF NOT EXISTS memory_entries",
		"CREATE TABLE MEMORY_ENTRIES", 1)
	fts := strings.Replace(createFTSSQL, "CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts",
		"CREATE VIRTUAL TABLE MEMORY_FTS", 1)
	trigger := "CREATE TRIGGER uppercase_trigger AFTER INSERT ON MEMORY_ENTRIES BEGIN SELECT 1; END"
	for _, statement := range []string{entries, fts, trigger} {
		if _, err = db.ExecContext(t.Context(), statement); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if triggerErr := refuseMemoryTriggers(t.Context(), db); !errors.Is(triggerErr, ErrSchemaRefused) {
		_ = db.Close()
		t.Fatalf("uppercase trigger admission = %v, want schema refused", triggerErr)
	}
	_ = db.Close()
	if _, err = Open(t.Context(), root, dbPath); !errors.Is(err, ErrSchemaRefused) {
		t.Fatalf("uppercase foreign trigger error = %v, want schema refused", err)
	}
}

func TestMemoryStoreRebuildsOnUserVersionMismatch(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "memory.db")
	store, err := Open(t.Context(), root, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err = store.db.QueryRowContext(t.Context(), "PRAGMA main.user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != memorySchemaVersion {
		t.Fatalf("user_version = %d, want %d", version, memorySchemaVersion)
	}
	_ = store.Close()

	db, err := sql.Open(driverName, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), "PRAGMA main.user_version = 99"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	reopened, err := Open(t.Context(), root, dbPath)
	if err != nil {
		t.Fatalf("reopen on user_version mismatch: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if err = reopened.db.QueryRowContext(t.Context(), "PRAGMA main.user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != memorySchemaVersion {
		t.Fatalf("rebuilt user_version = %d, want %d", version, memorySchemaVersion)
	}
}

func TestMemoryStoreSecureDeleteConfigured(t *testing.T) {
	store := openFixtureStore(t)
	var secureDelete int
	if err := store.db.QueryRowContext(t.Context(), "PRAGMA secure_delete").Scan(&secureDelete); err != nil {
		t.Fatal(err)
	}
	if secureDelete != 1 {
		t.Fatalf("PRAGMA secure_delete = %d, want 1", secureDelete)
	}
	var ftsSecureDelete string
	if err := store.db.QueryRowContext(t.Context(),
		"SELECT v FROM memory_fts_config WHERE k = 'secure-delete'").Scan(&ftsSecureDelete); err != nil {
		t.Fatal(err)
	}
	if ftsSecureDelete != "1" {
		t.Fatalf("FTS5 secure-delete = %q, want 1", ftsSecureDelete)
	}
}

func TestMemoryDeletePreservesUnrelatedLearningValues(t *testing.T) {
	const targetID = "00000000-0000-4000-8000-0000000000a1"
	const otherID = "00000000-0000-4000-8000-0000000000a2"
	root := t.TempDir()
	global := filepath.Join(root, "Global")
	if err := os.MkdirAll(global, 0o750); err != nil {
		t.Fatal(err)
	}
	raw := `{"version":"1.0.0","updated_at":"2030-01-01T00:00:00.000Z","learnings":[` +
		`{"id":"` + targetID + `","created_at":"2030-01-01T00:00:00.000Z","source":"user",` +
		`"scope":"global","title":"Target","description":"delete me","category":"pattern",` +
		`"tags":[],"confidence":"high","status":"approved","quality_score":0.5},` +
		`{"id":"` + otherID + `","created_at":"2030-01-01T00:00:00.000Z","source":"user",` +
		`"scope":"global","title":"Other","description":"Keep <tag> & value","category":"pattern",` +
		`"tags":["a"],"confidence":"high","status":"approved","quality_score":0.123456789012345678}],` +
		`"patterns":[],"anti_patterns":[],"statistics":{"total_learnings":2,"by_category":{"pattern":2},` +
		`"by_project":{},"last_activity":"2030-01-01T00:00:00.000Z"}}`
	path := filepath.Join(global, "learnings.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store := openStoreRoot(t, root)
	if _, err := store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), targetID, "operator_requested"); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), "Keep <tag> & value") {
		t.Fatalf("unrelated description changed: %s", updated)
	}
	decoder := json.NewDecoder(bytes.NewReader(updated))
	decoder.UseNumber()
	var document map[string]any
	if err = decoder.Decode(&document); err != nil {
		t.Fatal(err)
	}
	other := findRawLearning(document, otherID)
	if other == nil {
		t.Fatal("unrelated learning missing")
	}
	if value, ok := other["quality_score"].(json.Number); !ok || value.String() != "0.123456789012345678" {
		t.Fatalf("unrelated quality_score = %#v, want exact 0.123456789012345678", other["quality_score"])
	}
}

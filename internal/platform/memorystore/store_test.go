package memorystore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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

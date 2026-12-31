package memorystore

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

func writeOKFFile(t *testing.T, memoryRoot, filename string, entry l1.OKFEntry) {
	t.Helper()
	dir := filepath.Join(memoryRoot, "OKF", entry.Portal)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	encoded, err := l1.FormatOKFEntry(entry)
	if err != nil {
		t.Fatalf("FormatOKFEntry(%s): %v", entry.ID, err)
	}
	if err := os.WriteFile(filepath.Join(dir, filename), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedOKFTree(t *testing.T, memoryRoot string) {
	t.Helper()
	writeOKFFile(t, memoryRoot, "01-old.md", l1.OKFEntry{
		ID:         "okf-old",
		TraceID:    "trace-1",
		Portal:     "demo",
		CodeHash:   "hash-v1",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Source:     "operator",
		Status:     l1.OKFStatusActive,
		Title:      "Nebula v1 rule",
		Tags:       []string{"nebula"},
		CreatedAt:  "2030-01-01T00:00:00Z",
		Body:       "nebula obsolete guidance from v1",
	})
	writeOKFFile(t, memoryRoot, "02-current.md", l1.OKFEntry{
		ID:         "okf-current",
		TraceID:    "trace-2",
		Portal:     "demo",
		CodeHash:   "hash-v2",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Source:     "operator",
		Status:     l1.OKFStatusActive,
		Supersedes: "okf-old",
		Title:      "Nebula v2 rule",
		Tags:       []string{"nebula"},
		CreatedAt:  "2030-01-02T00:00:00Z",
		Body:       "nebula active guidance from v2",
	})
	writeOKFFile(t, memoryRoot, "03-stale.md", l1.OKFEntry{
		ID:         "okf-stale",
		TraceID:    "trace-3",
		Portal:     "demo",
		CodeHash:   "hash-stale",
		TrustLevel: schemas.MemoryTrustOperator,
		Source:     "operator",
		Status:     l1.OKFStatusStale,
		Title:      "Nebula stale rule",
		Tags:       []string{"nebula"},
		CreatedAt:  "2030-01-03T00:00:00Z",
		Body:       "nebula stale guidance still searchable",
	})
	writeOKFFile(t, memoryRoot, "04-pending.md", l1.OKFEntry{
		ID:         "okf-pending",
		TraceID:    "trace-4",
		Portal:     "demo",
		CodeHash:   "hash-pending",
		TrustLevel: schemas.MemoryTrustUntrusted,
		Source:     "import",
		Status:     l1.OKFStatusPending,
		Supersedes: "okf-current",
		Title:      "Nebula pending candidate",
		Tags:       []string{"nebula"},
		CreatedAt:  "2030-01-04T00:00:00Z",
		Body:       "nebula pending candidate must never surface",
	})
	writeOKFFile(t, memoryRoot, "05-deleted.md", l1.OKFEntry{
		ID:         "okf-deleted",
		TraceID:    "trace-5",
		Portal:     "demo",
		TrustLevel: schemas.MemoryTrustOperatorVerified,
		Source:     "operator",
		Status:     l1.OKFStatusDeleted,
		Title:      "Nebula deleted rule",
		Tags:       []string{"nebula"},
		CreatedAt:  "2030-01-05T00:00:00Z",
		Body:       "nebula deleted must never surface",
	})
	writeOKFFile(t, memoryRoot, "06-untrusted.md", l1.OKFEntry{
		ID:         "okf-untrusted",
		TraceID:    "trace-6",
		Portal:     "demo",
		TrustLevel: schemas.MemoryTrustUntrusted,
		Source:     "import",
		Status:     l1.OKFStatusActive,
		Title:      "Nebula untrusted active",
		Tags:       []string{"nebula"},
		CreatedAt:  "2030-01-06T00:00:00Z",
		Body:       "nebula untrusted must stay out of SearchMemory",
	})
}

func TestRebuildIndexCollectsOKFAndFiltersStatusAndTrust(t *testing.T) {
	memoryRoot := t.TempDir()
	seedOKFTree(t, memoryRoot)
	dbPath := filepath.Join(t.TempDir(), "memory.db")

	store, err := Open(t.Context(), memoryRoot, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	var logBuf bytes.Buffer
	store.SetLogger(slog.New(slog.NewJSONHandler(&logBuf, nil)))

	count, err := store.RebuildIndex(t.Context())
	if err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	if count != 6 {
		t.Fatalf("RebuildIndex count = %d, want 6", count)
	}

	assertRebuiltLogEvent(t, logBuf.Bytes())
	assertPersistedOKFColumns(t, store)

	// Default Search excludes pending, superseded, and deleted (both text and tag queries).
	textHits, err := store.Search(t.Context(), l0.MemoryQuery{Text: "nebula", Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatalf("Search text: %v", err)
	}
	assertHitIDs(t, "Search(text)", textHits, map[string]bool{
		"okf-current":   true,
		"okf-stale":     true,
		"okf-untrusted": true,
	})

	tagHits, err := store.Search(t.Context(), l0.MemoryQuery{Tags: []string{"nebula"}, Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatalf("Search tags: %v", err)
	}
	assertHitIDs(t, "Search(tags)", tagHits, map[string]bool{
		"okf-current":   true,
		"okf-stale":     true,
		"okf-untrusted": true,
	})

	// SearchMemory also excludes untrusted entries.
	memHits, err := store.SearchMemory(t.Context(), l0.MemoryQuery{Text: "nebula", Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatalf("SearchMemory: %v", err)
	}
	assertHitIDs(t, "SearchMemory", memHits, map[string]bool{
		"okf-current": true,
		"okf-stale":   true,
	})
}

func assertRebuiltLogEvent(t *testing.T, raw []byte) {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(raw), &record); err != nil {
		t.Fatalf("unmarshal slog record %q: %v", string(raw), err)
	}
	if record["msg"] != EventMemoryFTSRebuilt {
		t.Fatalf("slog msg = %v, want %q", record["msg"], EventMemoryFTSRebuilt)
	}
	if record["okf_entries"] != float64(6) {
		t.Fatalf("slog okf_entries = %v, want 6", record["okf_entries"])
	}
}

func assertPersistedOKFColumns(t *testing.T, store *Store) {
	t.Helper()
	rows, err := store.db.QueryContext(
		t.Context(),
		"SELECT id, status, trust, code_hash, supersedes FROM memory_entries",
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	type rowData struct{ status, trust, codeHash, supersedes string }
	got := make(map[string]rowData)
	for rows.Next() {
		var id string
		var r rowData
		if err := rows.Scan(&id, &r.status, &r.trust, &r.codeHash, &r.supersedes); err != nil {
			t.Fatal(err)
		}
		got[id] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	if got["okf-old"].status != "superseded" || got["okf-old"].codeHash != "hash-v1" {
		t.Fatalf("okf-old row = %+v, want superseded + hash-v1", got["okf-old"])
	}
	if got["okf-current"].status != "active" ||
		got["okf-current"].supersedes != "okf-old" ||
		got["okf-current"].codeHash != "hash-v2" {
		t.Fatalf("okf-current row = %+v, want active + supersedes=okf-old + hash-v2", got["okf-current"])
	}
	if got["okf-pending"].status != "pending" || got["okf-pending"].trust != "untrusted" {
		t.Fatalf("okf-pending row = %+v, want pending + untrusted", got["okf-pending"])
	}
	if got["okf-deleted"].status != "deleted" {
		t.Fatalf("okf-deleted row = %+v, want deleted", got["okf-deleted"])
	}
	if got["okf-stale"].status != "stale" || got["okf-stale"].codeHash != "hash-stale" {
		t.Fatalf("okf-stale row = %+v, want stale + hash-stale", got["okf-stale"])
	}
}

func assertHitIDs(t *testing.T, label string, hits []schemas.MemoryHit, want map[string]bool) {
	t.Helper()
	got := make(map[string]bool, len(hits))
	for _, hit := range hits {
		got[hit.ID] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s hit IDs = %v, want %v", label, got, want)
	}
}

func TestRebuildIndexWipeAndCorruptDBRecovery(t *testing.T) {
	memoryRoot := t.TempDir()
	seedOKFTree(t, memoryRoot)
	dbPath := filepath.Join(t.TempDir(), ".exa", "memory.db")

	baselineSearch, baselineMemory := buildBaselineHits(t, memoryRoot, dbPath)

	t.Run("deleted db rebuilds identically", func(t *testing.T) {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if err := os.Remove(dbPath + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		}
		assertRebuiltMatchesBaseline(t, memoryRoot, dbPath, baselineSearch, baselineMemory)
	})

	t.Run("corrupt db wipes and rebuilds identically", func(t *testing.T) {
		if err := os.WriteFile(dbPath, []byte("definitely not a valid sqlite database header!!!"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertRebuiltMatchesBaseline(t, memoryRoot, dbPath, baselineSearch, baselineMemory)
	})

	t.Run("corrupt db symlink refused without unlinking target", func(t *testing.T) {
		assertCorruptSymlinkRefused(t, memoryRoot)
	})
}

func buildBaselineHits(t *testing.T, memoryRoot, dbPath string) (searchHits, memoryHits []schemas.MemoryHit) {
	t.Helper()
	store, err := Open(t.Context(), memoryRoot, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.RebuildIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	searchHits, err = store.Search(t.Context(), l0.MemoryQuery{Text: "nebula", Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	memoryHits, err = store.SearchMemory(t.Context(), l0.MemoryQuery{Text: "nebula", Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	return searchHits, memoryHits
}

func assertRebuiltMatchesBaseline(
	t *testing.T, memoryRoot, dbPath string, baselineSearch, baselineMemory []schemas.MemoryHit,
) {
	t.Helper()
	reopened, err := Open(t.Context(), memoryRoot, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if _, err = reopened.RebuildIndex(t.Context()); err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	gotSearch, err := reopened.Search(t.Context(), l0.MemoryQuery{Text: "nebula", Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	gotMemory, err := reopened.SearchMemory(t.Context(), l0.MemoryQuery{Text: "nebula", Portal: "demo", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotSearch, baselineSearch) {
		t.Fatalf("Search mismatch:\ngot  = %+v\nwant = %+v", gotSearch, baselineSearch)
	}
	if !reflect.DeepEqual(gotMemory, baselineMemory) {
		t.Fatalf("SearchMemory mismatch:\ngot  = %+v\nwant = %+v", gotMemory, baselineMemory)
	}
}

func assertCorruptSymlinkRefused(t *testing.T, memoryRoot string) {
	t.Helper()
	outsideTarget := filepath.Join(t.TempDir(), "victim.db")
	if err := os.WriteFile(outsideTarget, []byte("corrupt outside target"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkDB := filepath.Join(t.TempDir(), "memory.db")
	if err := os.Symlink(outsideTarget, symlinkDB); err != nil {
		t.Fatal(err)
	}
	_, err := Open(t.Context(), memoryRoot, symlinkDB)
	if !errors.Is(err, ErrPathRefused) {
		t.Fatalf("Open symlink db err = %v, want ErrPathRefused", err)
	}
	data, readErr := os.ReadFile(outsideTarget)
	if readErr != nil || !strings.Contains(string(data), "corrupt outside target") {
		t.Fatalf("outside target modified or removed: data=%q err=%v", string(data), readErr)
	}
}

func TestRebuildIndexRefusesOKFSymlinkEscape(t *testing.T) {
	memoryRoot := t.TempDir()
	outside := filepath.Join(t.TempDir(), "escape.md")
	if err := os.WriteFile(outside, []byte("---\nid: esc\n---\nsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	okfDir := filepath.Join(memoryRoot, "OKF", "demo")
	if err := os.MkdirAll(okfDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(okfDir, "evil.md")); err != nil {
		t.Fatal(err)
	}
	store, err := Open(t.Context(), memoryRoot, filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.RebuildIndex(t.Context()); !errors.Is(err, ErrPathRefused) {
		t.Fatalf("OKF symlink rebuild err = %v, want ErrPathRefused", err)
	}
}

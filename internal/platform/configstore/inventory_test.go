package configstore

import "testing"

func requirePinnedReader(t *testing.T, caseID string) *Store {
	t.Helper()
	if _, err := verifyConfigReference(oracleDir()); err != nil {
		t.Fatal(err)
	}
	root, _ := copyStoreFixture(t, caseID)
	return requireStore(t, root)
}

func TestConfigLatestInventory(t *testing.T) {
	store := requirePinnedReader(t, "set-second")
	latest, found, err := store.Latest(t.Context(), configKey)
	if err != nil || !found || latest.ID != 270 || latest.Value == nil || *latest.Value != "2500" {
		t.Fatalf("latest pinned override = %+v, %v, %v", latest, found, err)
	}
}

func TestConfigHistoryInventory(t *testing.T) {
	store := requirePinnedReader(t, "unset")
	rows, err := store.History(t.Context(), configKey, 2)
	if err != nil || len(rows) != 2 {
		t.Fatalf("history = %+v, %v", rows, err)
	}
	if rows[0].ID != 272 || rows[0].Value != nil || rows[1].ID != 270 ||
		rows[1].Value == nil || *rows[1].Value != "2500" {
		t.Fatalf("history did not keep pinned order and tombstone: %+v", rows)
	}
}

func TestConfigRowInventory(t *testing.T) {
	store := requirePinnedReader(t, "set-first")
	var row OverrideRow
	row, found, err := store.Latest(t.Context(), configKey)
	if err != nil || !found || row.ID != 268 || row.Value == nil || *row.Value != "1500" ||
		row.Source != "cli" || row.SwapClass != "hot" || row.CreatedAt != "2026-01-01 00:04:28" {
		t.Fatalf("pinned raw row = %+v, %v, %v", row, found, err)
	}
}

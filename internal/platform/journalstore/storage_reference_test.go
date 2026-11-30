package journalstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const (
	referenceRevision = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	referenceLock     = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
)

type storageManifest struct {
	SchemaVersion     int    `json:"schema_version"`
	ReferenceRevision string `json:"reference_revision"`
	LockfileSHA256    string `json:"lockfile_sha256"`
	DBDigest          string `json:"db_sha256"`
	Expected          struct {
		OK             bool    `json:"ok"`
		RowsChecked    int64   `json:"rows_checked"`
		UnhashedPrefix int64   `json:"unhashed_prefix"`
		FirstBrokenID  *string `json:"first_broken_id"`
		ExpectedHash   *string `json:"expected_hash"`
		ActualHash     *string `json:"actual_hash"`
	} `json:"expected"`
}

func fixtureDir() string { return filepath.Join("testdata", "reference") }

func readManifest(t *testing.T) storageManifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureDir(), "ts_journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest storageManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestStorageSchemaFixtureDigests(t *testing.T) {
	t.Parallel()

	manifest := readManifest(t)
	assertManifest(t, manifest)
	journal := readJournal(t)
	assertJournalDigest(t, journal, manifest.DBDigest)
	assertSchema(t)
}

func assertManifest(t *testing.T, manifest storageManifest) {
	t.Helper()
	if manifest.SchemaVersion != 1 || manifest.ReferenceRevision != referenceRevision ||
		manifest.LockfileSHA256 != referenceLock {
		t.Errorf("manifest header = %+v", manifest)
	}
	if !manifest.Expected.OK || manifest.Expected.RowsChecked != 8 ||
		manifest.Expected.UnhashedPrefix != 2 || manifest.Expected.FirstBrokenID != nil {
		t.Errorf("expected result = %+v", manifest.Expected)
	}
}

func readJournal(t *testing.T) []byte {
	t.Helper()
	journal, err := os.ReadFile(filepath.Join(fixtureDir(), "ts_journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	return journal
}

func assertJournalDigest(t *testing.T, journal []byte, want string) {
	t.Helper()
	if got := digest(journal); got != want {
		t.Errorf("journal digest = %s, want %s", got, want)
	}
	if len(journal) == 0 {
		return
	}
	tampered := append([]byte(nil), journal...)
	tampered[len(tampered)/2] ^= 0xff
	if digest(tampered) == want {
		t.Error("a changed journal kept its recorded digest")
	}
}

func assertSchema(t *testing.T) {
	t.Helper()
	schema, err := os.ReadFile(filepath.Join(fixtureDir(), "storage_schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct {
		Tables []struct {
			Name string `json:"name"`
		} `json:"tables"`
	}
	if unmarshalErr := json.Unmarshal(schema, &recorded); unmarshalErr != nil || len(recorded.Tables) != 17 {
		t.Fatalf("schema tables = %d, %v, want 17", len(recorded.Tables), unmarshalErr)
	}
	names := make(map[string]bool, len(recorded.Tables))
	for _, table := range recorded.Tables {
		names[table.Name] = true
	}
	for _, required := range []string{"activity", "leases", "model_benchmark", "skill_revisions"} {
		if !names[required] {
			t.Errorf("schema lacks %s", required)
		}
	}
	entries, err := os.ReadDir(fixtureDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Errorf("fixture set has %d files, want 4", len(entries))
	}
	assertVerifyOutcomes(t)
}

func assertVerifyOutcomes(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureDir(), "verify_outcome_rows.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		ReferenceRevision string `json:"reference_revision"`
		Cases             []struct {
			Name string                     `json:"name"`
			Row  map[string]json.RawMessage `json:"row"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	wantNames := []string{"verified", "failed", "escaped"}
	if manifest.ReferenceRevision != referenceRevision || len(manifest.Cases) != len(wantNames) {
		t.Fatalf("outcome manifest = %+v", manifest)
	}
	for index, want := range wantNames {
		if manifest.Cases[index].Name != want || len(manifest.Cases[index].Row) != 17 {
			t.Fatalf("case %d = %+v, want %s with 17 columns", index, manifest.Cases[index], want)
		}
	}
}

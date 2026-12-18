package main

import (
	"bytes"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func logVerifyTestTimestamp() time.Time {
	return time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
}

type logVerifyTestSigner struct {
	private ed25519.PrivateKey
	public  ed25519.PublicKey
}

func newLogVerifyTestSigner(seed byte) *logVerifyTestSigner {
	raw := bytes.Repeat([]byte{seed}, ed25519.SeedSize)
	private := ed25519.NewKeyFromSeed(raw)
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		panic("ed25519 private key returned another public type")
	}
	return &logVerifyTestSigner{private: private, public: public}
}

func (s *logVerifyTestSigner) KeyID() string { return l0.CheckpointKeyID(s.public) }

func (s *logVerifyTestSigner) PublicKey() []byte { return append([]byte(nil), s.public...) }

func (s *logVerifyTestSigner) Sign(message []byte) ([]byte, error) {
	return ed25519.Sign(s.private, message), nil
}

func openLogVerifyJournal(t *testing.T, path string) *journalstore.Store {
	t.Helper()
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureSchema(t.Context()); err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func closeLogVerifyJournal(t *testing.T, store *journalstore.Store) {
	t.Helper()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func clearLogVerifySideFiles(path string) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
}

func logVerifyTestInput(id string) l1.JournalInput {
	return l1.JournalInput{
		ID: id, TraceID: "trace-" + id, Actor: "system", ActionType: "log.verify.test",
		Payload: []byte(`{"row":"` + id + `"}`), Timestamp: logVerifyTestTimestamp(),
	}
}

func appendLogVerifyRows(t *testing.T, store *journalstore.Store, ids ...string) l1.JournalAck {
	t.Helper()
	inputs := make([]l1.JournalInput, 0, len(ids))
	for _, id := range ids {
		inputs = append(inputs, logVerifyTestInput(id))
	}
	ack, err := store.AppendInputs(t.Context(), inputs)
	if err != nil {
		t.Fatal(err)
	}
	return ack
}

func appendLogVerifyCheckpoint(
	t *testing.T, store *journalstore.Store, signer l1.CheckpointSigner, covered l1.JournalAck,
) (string, l0.Checkpoint) {
	t.Helper()
	checkpoint := l0.Checkpoint{
		Seq: covered.LastSequence, CoveredRowID: covered.LastRowID,
		CoveredHead: leaf.Digest(covered.HeadHash), KeyID: signer.KeyID(),
		PublicKey: signer.PublicKey(),
	}
	signature, err := signer.Sign(l0.CheckpointMessage(checkpoint.CoveredRowID, checkpoint.CoveredHead))
	if err != nil {
		t.Fatal(err)
	}
	checkpoint.Signature = signature
	if err = l0.VerifyCheckpoint(checkpoint); err != nil {
		t.Fatal(err)
	}
	payload, err := l1.MarshalJournalPayload(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	rowID, err := newUUID()
	if err != nil {
		t.Fatal(err)
	}
	traceID, err := newUUID()
	if err != nil {
		t.Fatal(err)
	}
	ack, err := store.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: rowID, TraceID: traceID, Actor: "system", ActionType: checkpointActionType,
		Payload: payload, Timestamp: logVerifyTestTimestamp(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if ack.Rows != 1 || ack.LastRowID != rowID {
		t.Fatalf("checkpoint ack = %+v, want row %s", ack, rowID)
	}
	return rowID, checkpoint
}

func rehashLogVerifyJournal(t *testing.T, path, firstPayload string) {
	t.Helper()
	reader, err := journalstore.OpenQuery(t.Context(), path, journalstore.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := reader.ChainRows(t.Context())
	if err != nil {
		_ = reader.Close()
		t.Fatal(err)
	}
	if err = reader.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	previous := l1.JournalChainGenesis
	for index, row := range rows {
		payload := row.Payload
		if index == 0 {
			payload = firstPayload
		}
		activity := l1.JournalActivity{
			ID: row.ID, TraceID: row.TraceID, Actor: row.Actor, ActionType: row.ActionType,
			Timestamp: row.Timestamp, Payload: payload,
		}
		hash := l1.HashJournalRecord(previous, activity)
		if _, err = db.ExecContext(t.Context(),
			"UPDATE activity SET payload = ?, prev_hash = ?, row_hash = ? WHERE rowid = ?",
			payload, previous, hash, row.Sequence); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		previous = hash
	}
	if _, err = db.ExecContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	clearLogVerifySideFiles(path)
}

func readLogVerifyTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeTwoCheckpointExportJournal(
	t *testing.T, signer *logVerifyTestSigner,
) (path, latestID string, latestCheckpoint l0.Checkpoint) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "journal.db")
	store := openLogVerifyJournal(t, path)
	firstCovered := appendLogVerifyRows(t, store, "row-1", "row-2")
	firstID, _ := appendLogVerifyCheckpoint(t, store, signer, firstCovered)
	secondCovered := appendLogVerifyRows(t, store, "row-3", "row-4")
	latestID, latestCheckpoint = appendLogVerifyCheckpoint(t, store, signer, secondCovered)
	if firstID == latestID {
		t.Fatal("checkpoint row IDs collided")
	}
	closeLogVerifyJournal(t, store)
	clearLogVerifySideFiles(path)
	return path, latestID, latestCheckpoint
}

func TestCheckpointExportModeAndNoReplace(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	signer := newLogVerifyTestSigner(11)
	path, latestID, latestCheckpoint := writeTwoCheckpointExportJournal(t, signer)
	beforeBytes := readLogVerifyTestFile(t, path)
	rowsBefore := journalRowCount(t, path)

	pinPath := filepath.Join(t.TempDir(), "pin.json")
	if err := exportLatestCheckpoint(t.Context(), path, pinPath); err != nil {
		t.Fatal(err)
	}
	pinBytes := assertExportedPin(t, pinPath, latestID, latestCheckpoint, signer, latestCheckpoint.Seq)
	assertExportDoesNotReplace(t, path, pinPath, pinBytes)
	assertExportReadOnly(t, path, beforeBytes, rowsBefore)
	assertCheckpointExportCLI(t, binary, path, pinBytes)
	assertCheckpointExportUsageErrors(t, binary, path)
}

func assertExportedPin(
	t *testing.T, pinPath, latestID string, checkpoint l0.Checkpoint,
	signer *logVerifyTestSigner, seq int64,
) []byte {
	t.Helper()
	info, err := os.Stat(pinPath)
	if err != nil || info.Mode().Perm() != checkpointPinMode {
		t.Fatalf("pin mode = %v, %v; want %v", info, err, checkpointPinMode)
	}
	pinBytes := readLogVerifyTestFile(t, pinPath)
	var pin l0.CheckpointPin
	if err = json.Unmarshal(pinBytes, &pin); err != nil {
		t.Fatal(err)
	}
	if pin.RowID != latestID || pin.Head != checkpoint.CoveredHead || pin.KeyID != signer.KeyID() ||
		!bytes.Equal(pin.PublicKey, signer.PublicKey()) || pin.Seq != seq {
		t.Fatalf("pin = %+v, want latest checkpoint %s", pin, latestID)
	}
	return pinBytes
}

func assertExportDoesNotReplace(t *testing.T, path, pinPath string, pinBytes []byte) {
	t.Helper()
	if err := exportLatestCheckpoint(t.Context(), path, pinPath); err == nil {
		t.Fatal("export replaced an existing pin file")
	}
	if after := readLogVerifyTestFile(t, pinPath); !bytes.Equal(after, pinBytes) {
		t.Fatal("existing pin file changed")
	}
}

func assertExportReadOnly(t *testing.T, path string, beforeBytes []byte, rowsBefore int) {
	t.Helper()
	if after := readLogVerifyTestFile(t, path); !bytes.Equal(after, beforeBytes) {
		t.Fatal("export changed the journal bytes")
	}
	if rowsAfter := journalRowCount(t, path); rowsAfter != rowsBefore {
		t.Fatalf("export changed row count: %d to %d", rowsBefore, rowsAfter)
	}
}

func assertCheckpointExportCLI(t *testing.T, binary, path string, pinBytes []byte) {
	t.Helper()
	cliPin := filepath.Join(t.TempDir(), "cli-pin.json")
	got := runExactl(t, binary, "log", "checkpoint", "export", "--db", path, "--out", cliPin)
	if got.code != wantOK || got.stdout != "" || got.stderr != "" {
		t.Fatalf("cli export = %+v, want silent success", got)
	}
	cliBytes := readLogVerifyTestFile(t, cliPin)
	if !bytes.Equal(cliBytes, pinBytes) {
		t.Fatalf("cli pin = %q, want %q", cliBytes, pinBytes)
	}
	info, err := os.Stat(cliPin)
	if err != nil || info.Mode().Perm() != checkpointPinMode {
		t.Fatalf("cli pin mode = %v, %v; want %v", info, err, checkpointPinMode)
	}
	existing := runExactl(t, binary, "log", "checkpoint", "export", "--db", path, "--out", cliPin)
	if existing.code != wantInvalid || existing.stdout != "" ||
		existing.stderr != logCheckpointErrorPrefix+logCheckpointFileExists+"\n" {
		t.Fatalf("cli export to existing file = %+v", existing)
	}
	if current := readLogVerifyTestFile(t, cliPin); !bytes.Equal(current, cliBytes) {
		t.Fatal("existing cli pin changed")
	}
}

func assertCheckpointExportUsageErrors(t *testing.T, binary, path string) {
	t.Helper()
	cliPin := filepath.Join(t.TempDir(), "cli-pin.json")
	for _, args := range [][]string{
		{"log", "checkpoint", "export"},
		{"log", "checkpoint", "export", "--db", path},
		{"log", "checkpoint", "export", "--out", cliPin},
		{"log", "checkpoint", "export", "--db", path, "--out", cliPin, "--out", cliPin},
		{"log", "checkpoint", "export", "--db", path, "--out", cliPin, "extra"},
	} {
		bad := runExactl(t, binary, args...)
		if bad.code != wantUsage || bad.stdout != "" || !strings.Contains(bad.stderr, logCheckpointUsageText) {
			t.Fatalf("%v = %+v, want usage", args, bad)
		}
	}
}

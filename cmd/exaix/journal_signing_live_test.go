//go:build linux

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const (
	liveSigningRequestCount = 130
	liveSigningRequestText  = "Licensed checkpoint fixture request.\n"
	liveSigningPinMode      = 0o600
)

// TestLiveDaemonSignsAndVerifiesCheckpoints runs the daemon against a disposable keyring under
// dbus-run-session, writes more than 256 rows, stops it, and verifies/export the signed checkpoints.
func TestLiveDaemonSignsAndVerifiesCheckpoints(t *testing.T) {
	secretToolBin, stopKeyring := requireLiveDaemonSigningKeyring(t)
	defer stopKeyring()

	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	root := shortTempDir(t)
	const configBody = "[system]\nroot = \".\"\n"
	cfgPath := writeDaemonConfig(t, root, configBody)
	seed := setupLiveSigningKey(t, binary, cfgPath, secretToolBin)
	d := startAttemptDaemonConfig(t, binary, root, configBody)
	defer d.stop()
	assertLiveSigningStatus(t, binary, cfgPath)
	createLiveSigningRequests(t, binary, cfgPath)
	waitLiveSigningCheckpoint(t, binary, d)
	waitLiveSigningRequestsProcessed(t, binary, d)
	d.stop()

	rows := readDaemonActivityRows(t, d.journal)
	checkpointIDs := liveCheckpointRowIDs(t, rows)
	if len(checkpointIDs) < 2 {
		t.Fatalf("checkpoint rows = %d, want at least 2 (interval and stop)", len(checkpointIDs))
	}
	verifyRows, pin, outputs := verifyLiveSignedJournal(t, binary, d.journal, rows, checkpointIDs)
	assertLiveSigningSeedAbsent(t, seed, outputs...)
	binaryBytes, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	binaryDigest := sha256.Sum256(binaryBytes)
	t.Logf("receipt: binary_sha256=%x host=%s/%s go=%s journal_rows=%d first_row_id=%s last_row_id=%s "+
		"checkpoint_row_ids=%s rows_checked=%d verify=ok checkpoint_pin_row_id=%s checkpoint_pin_seq=%d "+
		"checkpoint_pin_key_id=%s checkpoint_pin_head=%s pin=verified seed_in_journal=false",
		binaryDigest, runtime.GOOS, runtime.GOARCH, runtime.Version(), len(rows), rows[0].ID, rows[len(rows)-1].ID,
		strings.Join(checkpointIDs, ","), verifyRows, pin.RowID, pin.Seq, pin.KeyID, pin.Head)
}

func requireLiveDaemonSigningKeyring(t *testing.T) (secretToolBin string, stop func()) {
	t.Helper()
	if os.Getenv(liveDaemonKeychainEnv) != "1" {
		t.Skip("set EXA_LIVE_SECRET_SERVICE=1 under dbus-run-session to run live journal signing test")
	}
	keyringBin := requireLiveBinary(t, "gnome-keyring-daemon")
	secretToolBin = requireLiveBinary(t, "secret-tool")
	gdbusBin := requireLiveBinary(t, "gdbus")
	if os.Getenv(credential.EnvDBusSessionBusAddress) == "" {
		t.Fatal("DBUS_SESSION_BUS_ADDRESS must be set by dbus-run-session")
	}
	return secretToolBin, startLiveKeyringProcess(t, keyringBin, gdbusBin)
}

func setupLiveSigningKey(t *testing.T, binary, cfgPath, secretToolBin string) string {
	t.Helper()
	expectedDigest := expectedConfigDigest(t, cfgPath)
	keyInit := runExactl(t, binary, "log", "key", "init", "--config", cfgPath)
	assertLiveKeyInit(t, keyInit, expectedDigest)
	seed := strings.TrimSuffix(keyInit.stdout, "\n")
	storeSeedInKeyring(t, secretToolBin, seed, keyInit.stderr)
	return seed
}

func assertLiveSigningStatus(t *testing.T, binary, cfgPath string) {
	t.Helper()
	status := runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json")
	if status.code != wantOK {
		t.Fatalf("daemon status = %+v, want ok", status)
	}
	parsed := decodeStatusJSON(t, status.stdout)
	if parsed.Capabilities == nil || parsed.Capabilities.JournalSigning != daemon.ControlEnabled {
		t.Fatalf("daemon status capabilities = %+v, want journal_signing=%s",
			parsed.Capabilities, daemon.ControlEnabled)
	}
}

func verifyLiveSignedJournal(
	t *testing.T, binary, journal string, rows []daemonActivityRow, checkpointIDs []string,
) (verifyRows int, pin l0.CheckpointPin, outputs [][]byte) {
	t.Helper()
	verify := runExactl(t, binary, "log", "verify", "--db", journal)
	verifyRows, checkpoints := assertLiveVerifyReport(t, verify, len(checkpointIDs), checkpointPinNone)
	if verifyRows <= daemon.CheckpointInterval {
		t.Fatalf("verified rows = %d, want more than %d", verifyRows, daemon.CheckpointInterval)
	}
	pinPath := filepath.Join(t.TempDir(), "journal-pin.json")
	export := runExactl(t, binary, "log", "checkpoint", "export", "--db", journal, "--out", pinPath)
	if export.code != wantOK || export.stdout != "" || export.stderr != "" {
		t.Fatalf("checkpoint export = %+v, want silent success", export)
	}
	pinBytes := assertLivePinFile(t, pinPath)
	pin = readLiveCheckpointPin(t, pinPath)
	assertLiveCheckpointPin(t, rows, checkpointIDs, pin)
	pinned := runExactl(t, binary, "log", "verify", "--db", journal, "--checkpoint", pinPath)
	assertLiveVerifyReport(t, pinned, checkpoints, checkpointPinVerified)
	journalBytes, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	return verifyRows, pin, [][]byte{journalBytes, pinBytes, []byte(verify.stdout), []byte(pinned.stdout)}
}

func assertLivePinFile(t *testing.T, pinPath string) []byte {
	t.Helper()
	info, err := os.Stat(pinPath)
	if err != nil || info.Mode().Perm() != liveSigningPinMode {
		t.Fatalf("pin mode = %v, %v; want %v", info, err, os.FileMode(liveSigningPinMode))
	}
	pinBytes, err := os.ReadFile(pinPath)
	if err != nil {
		t.Fatal(err)
	}
	return pinBytes
}

func readLiveCheckpointPin(t *testing.T, pinPath string) l0.CheckpointPin {
	t.Helper()
	pin, err := readCheckpointPin(pinPath)
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

func assertLiveSigningSeedAbsent(t *testing.T, seed string, outputs ...[]byte) {
	t.Helper()
	for _, content := range outputs {
		if bytes.Contains(content, []byte(seed)) {
			t.Fatal("the signing seed entered the journal, pin or verification output")
		}
	}
}

func assertLiveKeyInit(t *testing.T, got result, expectedDigest string) {
	t.Helper()
	if got.code != wantOK ||
		got.stderr != logKeyStorePrefix+expectedDigest+"\n" ||
		!strings.HasSuffix(got.stdout, "\n") || strings.Count(got.stdout, "\n") != 1 {
		t.Fatalf("log key init = code %d, stderr %q, stdout length %d; want one base64 seed and the store command",
			got.code, got.stderr, len(got.stdout))
	}
	encoded := strings.TrimSuffix(got.stdout, "\n")
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(seed) != credential.JournalSigningSeedBytes {
		t.Fatalf("log key init seed decoded length = %d, err = %v; want %d bytes",
			len(seed), err, credential.JournalSigningSeedBytes)
	}
	clear(seed)
	if strings.Contains(got.stderr, encoded) {
		t.Fatal("log key init leaked the seed in stderr")
	}
}

func storeSeedInKeyring(t *testing.T, secretToolBin, seed, storeCommand string) {
	t.Helper()
	fields := strings.Fields(strings.TrimSuffix(storeCommand, "\n"))
	if len(fields) != 9 || fields[0] != "secret-tool" || fields[1] != "store" ||
		fields[2] != "--label=exaix-journal-signing" || fields[3] != "application" ||
		fields[4] != credential.JournalSigningApplication || fields[5] != "purpose" ||
		fields[6] != credential.JournalSigningPurpose || fields[7] != "workspace" {
		t.Fatalf("log key init store command = %q, want the documented secret-tool arguments", storeCommand)
	}
	cmd := exec.CommandContext(t.Context(), secretToolBin, fields[1:]...)
	cmd.Stdin = strings.NewReader(seed)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("secret-tool store journal signing seed: %v (%s)", err, string(out))
	}
}

func createLiveSigningRequests(t *testing.T, binary, cfgPath string) {
	t.Helper()
	input := filepath.Join(t.TempDir(), "request.md")
	if err := os.WriteFile(input, []byte(liveSigningRequestText), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range liveSigningRequestCount {
		got := runExactl(t, binary, "request", "create", "--config", cfgPath,
			"--file", input, "--agent", "coder", "-o", "json")
		if got.code != wantOK {
			t.Fatalf("request create %d = %+v", i, got)
		}
		var created requestCreateOutput
		if err := json.Unmarshal([]byte(got.stdout), &created); err != nil || created.Outcome != requestCreated {
			t.Fatalf("request create %d output = %q, err = %v", i, got.stdout, err)
		}
	}
}

func waitLiveSigningCheckpoint(t *testing.T, binary string, d attemptDaemon) {
	t.Helper()
	wait := runExactl(t, binary, "log", "wait", "--db", d.journal,
		"--event", daemon.EventJournalCheckpoint, "--since-rowid", "0", "--timeout", "30")
	if wait.code != wantOK {
		t.Fatalf("journal checkpoint wait = %+v, want ok", wait)
	}
}

func waitLiveSigningRequestsProcessed(t *testing.T, binary string, d attemptDaemon) {
	t.Helper()
	for {
		rows := readDaemonActivityRows(t, d.journal)
		skipped := 0
		for _, row := range rows {
			if row.ActionType == daemon.EventRequestSkipped {
				skipped++
			}
		}
		if skipped >= liveSigningRequestCount {
			return
		}
		wait := runExactl(t, binary, "log", "wait", "--db", d.journal,
			"--event", daemon.EventRequestSkipped, "--since-rowid", strconv.FormatInt(rows[len(rows)-1].RowID, 10),
			"--timeout", "30")
		if wait.code != wantOK {
			t.Fatalf("request.skipped wait = %+v, skipped = %d, want %d", wait, skipped, liveSigningRequestCount)
		}
	}
}

func liveCheckpointRowIDs(t *testing.T, rows []daemonActivityRow) []string {
	t.Helper()
	var ids []string
	for _, row := range rows {
		if row.ActionType == daemon.EventJournalCheckpoint {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

func assertLiveVerifyReport(
	t *testing.T, got result, wantCheckpoints int, pinMode string,
) (rows, checkpoints int) {
	t.Helper()
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("log verify = %+v, want exit 0 and no stderr", got)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	want := []string{
		"OK: true",
		"Rows checked: ",
		"Unverifiable prefix: 0",
		"First broken row: -",
		fmt.Sprintf("checkpoints: %d", wantCheckpoints),
		"pin: " + pinMode,
	}
	if len(lines) != len(want) {
		t.Fatalf("log verify stdout = %q, want %d report lines", got.stdout, len(want))
	}
	for i, prefix := range want {
		if i == 1 {
			if !strings.HasPrefix(lines[i], prefix) {
				t.Fatalf("log verify line %d = %q, want prefix %q", i, lines[i], prefix)
			}
			continue
		}
		if lines[i] != prefix {
			t.Fatalf("log verify line %d = %q, want %q", i, lines[i], prefix)
		}
	}
	rows, err := strconv.Atoi(strings.TrimPrefix(lines[1], want[1]))
	if err != nil || rows <= 0 {
		t.Fatalf("log verify rows = %q, err = %v", lines[1], err)
	}
	return rows, wantCheckpoints
}

func assertLiveCheckpointPin(
	t *testing.T, rows []daemonActivityRow, checkpointIDs []string, pin l0.CheckpointPin,
) {
	t.Helper()
	if checkpointIDs[len(checkpointIDs)-1] != pin.RowID {
		t.Fatalf("pin row id = %s, want latest checkpoint %s", pin.RowID, checkpointIDs[len(checkpointIDs)-1])
	}
	for _, row := range rows {
		if row.ActionType != daemon.EventJournalCheckpoint || row.ID != pin.RowID {
			continue
		}
		checkpoint, ok := decodeCheckpointPayload(row.Payload)
		if !ok || checkpoint.CoveredHead != pin.Head || checkpoint.KeyID != pin.KeyID ||
			!bytes.Equal(checkpoint.PublicKey, pin.PublicKey) || checkpoint.Seq != pin.Seq ||
			len(checkpoint.Signature) != ed25519.SignatureSize {
			t.Fatalf("pin = %+v, checkpoint = %+v, decode = %v", pin, checkpoint, ok)
		}
		return
	}
	t.Fatalf("pin row %s is not a checkpoint row", pin.RowID)
}

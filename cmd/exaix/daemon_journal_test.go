//go:build linux

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

type daemonActivityRow struct {
	RowID      int64
	ID         string
	TraceID    string
	Actor      string
	ActorType  *string
	ActionType string
	Target     *string
	Payload    string
}

func readDaemonActivityRows(t *testing.T, journalPath string) []daemonActivityRow {
	t.Helper()
	db, err := sql.Open("sqlite", journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	rows, err := db.QueryContext(
		context.Background(),
		`SELECT rowid, id, trace_id, actor, actor_type, action_type, target, payload FROM activity ORDER BY rowid`,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	var out []daemonActivityRow
	for rows.Next() {
		var row daemonActivityRow
		var actorType, target sql.NullString
		if err := rows.Scan(
			&row.RowID, &row.ID, &row.TraceID, &row.Actor, &actorType, &row.ActionType, &target, &row.Payload,
		); err != nil {
			t.Fatal(err)
		}
		row.ActorType = optionalString(actorType)
		row.Target = optionalString(target)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func readJournalMode(t *testing.T, journalPath string) string {
	t.Helper()
	db, err := sql.Open("sqlite", journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var mode string
	if err := db.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return strings.ToLower(mode)
}

func readStderrUntilStarted(t *testing.T, pipe interface{ Read([]byte) (int, error) }, allRaw *strings.Builder) {
	t.Helper()
	buf := make([]byte, 4096)
	for {
		n, readErr := pipe.Read(buf)
		if n > 0 {
			allRaw.Write(buf[:n])
			for _, rec := range parseDaemonLogLines(allRaw.String()) {
				if rec.Msg == "daemon.state" && rec.State == "ready" {
					return
				}
			}
		}
		if readErr != nil {
			t.Fatalf("daemon exited before ready; stderr=%q", allRaw.String())
		}
	}
}

func drainStderr(pipe interface{ Read([]byte) (int, error) }, allRaw *strings.Builder) {
	buf := make([]byte, 4096)
	for {
		n, readErr := pipe.Read(buf)
		if n > 0 {
			allRaw.Write(buf[:n])
		}
		if readErr != nil {
			return
		}
	}
}

func runDaemonLifecycleOnce(t *testing.T, binary, configPath string, extraEnv ...string) (string, []daemonLogLine) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), binary, "daemon", "--config", configPath)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil && cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	var allRaw strings.Builder
	readStderrUntilStarted(t, stderrPipe, &allRaw)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatalf("signal daemon: %v", err)
	}
	drainStderr(stderrPipe, &allRaw)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("daemon exit: %v; stderr=%q", err, allRaw.String())
	}
	raw := allRaw.String()
	return raw, parseDaemonLogLines(raw)
}

func assertLifecycleRow(t *testing.T, row daemonActivityRow, wantAction, wantTrace string) map[string]any {
	t.Helper()
	if row.Actor != "system" || row.ActorType != nil {
		t.Fatalf("%s: actor=%q actor_type=%v, want system/nil", wantAction, row.Actor, row.ActorType)
	}
	if row.ActionType != wantAction {
		t.Fatalf("action_type=%q, want %q", row.ActionType, wantAction)
	}
	if row.Target == nil || *row.Target != "exaix" {
		t.Fatalf("%s: target=%v, want exaix", wantAction, row.Target)
	}
	if wantTrace != "" && row.TraceID != wantTrace {
		t.Fatalf("%s: trace_id=%q, want %q", wantAction, row.TraceID, wantTrace)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatalf("%s: unmarshal payload %q: %v", wantAction, row.Payload, err)
	}
	return payload
}

func TestDaemonCreatesStartupJournal(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	journalPath := filepath.Join(root, ".exa", "journal.db")

	runDaemonLifecycleOnce(t, binary, cfgPath)

	verify := runExactl(t, binary, "log", "verify", "--db", journalPath)
	if verify.code != wantOK || !strings.Contains(verify.stdout, "OK: true") {
		t.Fatalf("first verify: code=%d stdout=%q stderr=%q", verify.code, verify.stdout, verify.stderr)
	}
	rows := readDaemonActivityRows(t, journalPath)
	assertInitialLifecycleRows(t, rows)

	runDaemonLifecycleOnce(t, binary, cfgPath)
	verify2 := runExactl(t, binary, "log", "verify", "--db", journalPath)
	if verify2.code != wantOK || !strings.Contains(verify2.stdout, "OK: true") {
		t.Fatalf("second verify: code=%d stdout=%q stderr=%q", verify2.code, verify2.stdout, verify2.stderr)
	}
	rows2 := readDaemonActivityRows(t, journalPath)
	if len(rows2) <= len(rows) {
		t.Fatalf("restart did not append to chain: before=%d after=%d", len(rows), len(rows2))
	}
}

func assertInitialLifecycleRows(t *testing.T, rows []daemonActivityRow) {
	t.Helper()
	if len(rows) < 4 {
		t.Fatalf("got %d rows, want at least 4 lifecycle rows", len(rows))
	}
	trace1 := rows[0].TraceID
	pStart := assertLifecycleRow(t, rows[0], "daemon.starting", trace1)
	if pStart["instance_id"] != trace1 || pStart["config_generation"] == "" || pStart["config_source"] != "explicit" {
		t.Fatalf("daemon.starting payload=%v", pStart)
	}
	pReady := assertLifecycleRow(t, rows[1], "daemon.ready", trace1)
	if pReady["instance_id"] != trace1 || pReady["config_generation"] == "" {
		t.Fatalf("daemon.ready payload=%v", pReady)
	}
	pStopping := assertLifecycleRow(t, rows[2], "daemon.stopping", trace1)
	if pStopping["instance_id"] != trace1 || pStopping["reason"] != "signal" {
		t.Fatalf("daemon.stopping payload=%v", pStopping)
	}
	pStopped := assertLifecycleRow(t, rows[3], "daemon.stopped", trace1)
	if pStopped["instance_id"] != trace1 || pStopped["reason"] != "signal" {
		t.Fatalf("daemon.stopped payload=%v", pStopped)
	}
}

func TestDaemonPassesLoggerToStore(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)

	debugRoot := t.TempDir()
	debugCfg := writeDaemonConfig(t, debugRoot, "[system]\nroot = \".\"\nlog_level = \"debug\"\n")
	_, debugRecords := runDaemonLifecycleOnce(t, binary, debugCfg)
	if !hasDaemonRecord(debugRecords, "journal.append", false) {
		t.Fatalf("debug run missing journal.append record: %+v", debugRecords)
	}

	infoRoot := t.TempDir()
	infoCfg := writeDaemonConfig(t, infoRoot, "[system]\nroot = \".\"\nlog_level = \"info\"\n")
	_, infoRecords := runDaemonLifecycleOnce(t, binary, infoCfg)
	if hasDaemonRecord(infoRecords, "journal.append", false) {
		t.Fatalf("info run unexpectedly emitted journal.append: %+v", infoRecords)
	}
}

func TestDaemonUsesConfiguredJournalMode(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)

	defaultRoot := t.TempDir()
	defaultCfg := writeDaemonConfig(t, defaultRoot, "[system]\nroot = \".\"\n")
	runDaemonLifecycleOnce(t, binary, defaultCfg)
	if mode := readJournalMode(t, filepath.Join(defaultRoot, ".exa", "journal.db")); mode != "wal" {
		t.Fatalf("default journal_mode=%q, want wal", mode)
	}

	truncRoot := t.TempDir()
	truncCfg := writeDaemonConfig(
		t, truncRoot, "[system]\nroot = \".\"\n[database.sqlite]\njournal_mode = \"truncate\"\n",
	)
	runDaemonLifecycleOnce(t, binary, truncCfg)
	journalPath := filepath.Join(truncRoot, ".exa", "journal.db")
	if mode := readJournalMode(t, journalPath); mode == "wal" {
		t.Fatalf("truncate journal_mode=%q, want non-wal rollback mode", mode)
	}
	info, err := os.Stat(journalPath + "-journal")
	if err != nil || info.Size() != 0 {
		t.Fatalf("truncate rollback file %s-journal: info=%v err=%v, want 0-byte file", journalPath, info, err)
	}

	memRoot := t.TempDir()
	memCfg := writeDaemonConfig(
		t, memRoot, "[system]\nroot = \".\"\n[database.sqlite]\njournal_mode = \"memory\"\n",
	)
	got := runExaix(t, binary, "daemon", "--config", memCfg)
	if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: journal_unsafe_mode") {
		t.Fatalf("memory mode: code=%d stderr=%q, want exit 1 and journal_unsafe_mode", got.code, got.stderr)
	}
}

func TestDaemonRowsHoldNoPath(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\nlog_level = \"debug\"\n")
	secret := "sk-ant-test-secret-do-not-leak-987654"
	rawStderr, _ := runDaemonLifecycleOnce(t, binary, cfgPath, "ANTHROPIC_API_KEY="+secret)

	if strings.Contains(rawStderr, root) || strings.Contains(rawStderr, secret) {
		t.Fatalf("stderr leaked path or secret: %q", rawStderr)
	}
	rows := readDaemonActivityRows(t, filepath.Join(root, ".exa", "journal.db"))
	for _, row := range rows {
		if strings.Contains(row.Payload, root) || strings.Contains(row.Payload, secret) {
			t.Fatalf("row %s payload leaked path or secret: %q", row.ActionType, row.Payload)
		}
		if row.Target != nil && (strings.Contains(*row.Target, root) || strings.Contains(*row.Target, secret)) {
			t.Fatalf("row %s target leaked path or secret: %q", row.ActionType, *row.Target)
		}
	}
}

func TestDaemonReportsProfileCapabilities(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	rawStderr, records := runDaemonLifecycleOnce(t, binary, cfgPath)

	if !hasDaemonRecord(records, "daemon.profile", false) {
		t.Fatalf("missing daemon.profile slog record in %q", rawStderr)
	}
	workerIsolation := hostWorkerIsolation(t)
	for _, want := range []string{
		`"profile":"solo-local-linux"`,
		`"edition":"solo"`,
		`"control_auth":"so_peercred_uid"`,
		`"journal":"sqlite_acknowledged"`,
		`"worker_isolation":"` + workerIsolation + `"`,
		`"portal_broker":"enabled"`,
		`"network_ingress":"disabled"`,
		`"grant_alerts":0`,
		`"journal_signing":"unavailable"`,
	} {
		if !strings.Contains(rawStderr, want) {
			t.Fatalf("stderr missing %s in %q", want, rawStderr)
		}
	}

	rows := readDaemonActivityRows(t, filepath.Join(root, ".exa", "journal.db"))
	if len(rows) == 0 {
		t.Fatal("expected daemon.starting row")
	}
	pStart := assertLifecycleRow(t, rows[0], "daemon.starting", "")
	if pStart["profile"] != "solo-local-linux" {
		t.Fatalf("daemon.starting profile=%v, want solo-local-linux", pStart["profile"])
	}
	caps, ok := pStart["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("daemon.starting capabilities=%T, want object", pStart["capabilities"])
	}
	wantCaps := map[string]string{
		"edition":          "solo",
		"control_auth":     "so_peercred_uid",
		"journal":          "sqlite_acknowledged",
		"worker_isolation": workerIsolation,
		"portal_broker":    "enabled",
		"network_ingress":  "disabled",
	}
	for k, want := range wantCaps {
		if caps[k] != want {
			t.Fatalf("capabilities[%q]=%v, want %q", k, caps[k], want)
		}
	}
}

func TestDaemonStartupWithoutSigningKey(t *testing.T) {
	t.Setenv(credential.EnvDBusSessionBusAddress, "")
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")

	if checkpointer, err := openDaemonCheckpointer(
		root, uint32(os.Geteuid()), nil, slog.New(slog.DiscardHandler),
	); err == nil || checkpointer != nil {
		t.Fatalf("openDaemonCheckpointer without a bus = %v, %v; want nil and an error", checkpointer, err)
	}

	proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
	records := waitForDaemonStarting(t, scanner)
	if !hasDaemonRecord(records, daemon.RecordCheckpointUnavailable, false) {
		t.Fatalf("startup records = %+v, want %s", records, daemon.RecordCheckpointUnavailable)
	}
	liveText := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if liveText.code != wantOK ||
		!strings.Contains(liveText.stdout, "journal_signing="+daemon.ControlUnavailable) {
		t.Fatalf("live status text: code=%d stdout=%q stderr=%q",
			liveText.code, liveText.stdout, liveText.stderr)
	}
	liveJSON := runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json")
	if liveJSON.code != wantOK {
		t.Fatalf("live status json: code=%d stderr=%q", liveJSON.code, liveJSON.stderr)
	}
	parsed := decodeStatusJSON(t, liveJSON.stdout)
	if parsed.Capabilities == nil || parsed.Capabilities.JournalSigning != daemon.ControlUnavailable {
		t.Fatalf("live status capabilities = %+v, want journal_signing unavailable", parsed.Capabilities)
	}

	journalPath := filepath.Join(root, ".exa", "journal.db")
	assertNoCheckpointRows := func(phase string) {
		t.Helper()
		rows := readDaemonActivityRows(t, journalPath)
		for _, row := range rows {
			if row.ActionType == daemon.EventJournalCheckpoint {
				t.Fatalf("%s: unexpected checkpoint row: %+v", phase, row)
			}
		}
	}
	assertNoCheckpointRows("before stop")
	stopDaemonProcess(t, proc, scanner)
	assertNoCheckpointRows("after clean stop")
}

type failingJournalTestSigner struct {
	*logVerifyTestSigner
	fail error
}

func (s *failingJournalTestSigner) Sign(message []byte) ([]byte, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	return s.logVerifyTestSigner.Sign(message)
}

func checkpointJournalTestInput(id string, value int) l1.JournalInput {
	return l1.JournalInput{
		ID: id, TraceID: "trace-" + id, Actor: "system", ActionType: "log.verify.test",
		Payload: []byte(fmt.Sprintf(`{"n":%d}`, value)), Timestamp: logVerifyTestTimestamp(),
	}
}

type decoratorCheckpointWant struct {
	count int
	rowID string
	head  string
	seq   int64
}

func assertDecoratorCheckpoint(
	t *testing.T, store *journalstore.Store, signer l1.CheckpointSigner, want decoratorCheckpointWant,
) {
	t.Helper()
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	var last l0.Checkpoint
	for _, row := range rows {
		if row.ActionType != daemon.EventJournalCheckpoint {
			continue
		}
		checkpoint, ok := decodeCheckpointPayload(row.Payload)
		if !ok {
			t.Fatalf("invalid checkpoint payload in row %+v", row)
		}
		if err = l0.VerifyCheckpoint(checkpoint); err != nil {
			t.Fatalf("checkpoint verify: %v", err)
		}
		last = checkpoint
		count++
	}
	if count != want.count {
		t.Fatalf("checkpoint count = %d, want %d", count, want.count)
	}
	if want.count == 0 {
		return
	}
	if last.CoveredRowID != want.rowID || string(last.CoveredHead) != want.head ||
		last.Seq != want.seq || last.KeyID != signer.KeyID() ||
		!bytes.Equal(last.PublicKey, signer.PublicKey()) {
		t.Fatalf("last checkpoint = %+v, want row %q head %q seq %d key %q",
			last, want.rowID, want.head, want.seq, signer.KeyID())
	}
}

type checkpointedJournalFixture struct {
	store   *journalstore.Store
	signer  *failingJournalTestSigner
	journal *checkpointedJournal
	logs    *bytes.Buffer
}

func newCheckpointedJournalTestFixture(t *testing.T, interval int) *checkpointedJournalFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.db")
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	signer := &failingJournalTestSigner{logVerifyTestSigner: newLogVerifyTestSigner(31)}
	logs := new(bytes.Buffer)
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	nextID := 0
	checkpointer, err := daemon.NewCheckpointer(
		signer, interval, store, logVerifyTestTimestamp,
		func() (string, error) {
			nextID++
			return fmt.Sprintf("checkpoint-id-%d", nextID), nil
		},
		logger,
	)
	if err != nil {
		t.Fatal(err)
	}
	return &checkpointedJournalFixture{
		store: store, signer: signer, journal: newCheckpointedJournal(store, checkpointer), logs: logs,
	}
}

func checkpointJournalAuditRecord(id string, value int) l1.JournalActivity {
	return l1.JournalActivity{
		ID: id, TraceID: "trace-" + id, Actor: "system", ActionType: "log.verify.test",
		Payload: fmt.Sprintf(`{"n":%d}`, value), Timestamp: logVerifyTestTimestamp().Format("2006-01-02T15:04:05.000Z"),
	}
}

func chainRowCount(t *testing.T, store *journalstore.Store) int {
	t.Helper()
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

func assertDecoratorBatchAppend(
	t *testing.T, store *journalstore.Store, signer l1.CheckpointSigner, journal *checkpointedJournal,
) {
	t.Helper()
	ack, err := journal.AppendInputs(t.Context(), []l1.JournalInput{checkpointJournalTestInput("batch-row", 1)})
	if err != nil || ack.Rows != 1 || ack.LastRowID != "batch-row" {
		t.Fatalf("AppendInputs ack = %+v, %v; want original batch ack", ack, err)
	}
	assertDecoratorCheckpoint(t, store, signer, decoratorCheckpointWant{
		count: 1, rowID: "batch-row", head: ack.HeadHash, seq: ack.LastSequence,
	})
}

func assertDecoratorWriteTx(
	t *testing.T, store *journalstore.Store, signer l1.CheckpointSigner, journal *checkpointedJournal,
) {
	t.Helper()
	ack, err := journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendInputs([]l1.JournalInput{checkpointJournalTestInput("tx-row", 2)})
	})
	if err != nil || ack.Rows != 1 || ack.LastRowID != "tx-row" {
		t.Fatalf("WithWriteTx ack = %+v, %v; want original transaction ack", ack, err)
	}
	assertDecoratorCheckpoint(t, store, signer, decoratorCheckpointWant{
		count: 2, rowID: "tx-row", head: ack.HeadHash, seq: ack.LastSequence,
	})
}

func assertDecoratorAuditAppend(
	t *testing.T, store *journalstore.Store, signer l1.CheckpointSigner, journal *checkpointedJournal,
) l1.AuditReceipt {
	t.Helper()
	record := checkpointJournalAuditRecord("audit-row", 3)
	receipt, err := journal.Append(t.Context(), record, "operation-3")
	if err != nil || receipt.RecordID != "audit-row" || receipt.OperationRef != "operation-3" ||
		receipt.Sequence == 0 || receipt.Digest == "" {
		t.Fatalf("Append receipt = %+v, %v; want original audit receipt", receipt, err)
	}
	assertDecoratorCheckpoint(t, store, signer, decoratorCheckpointWant{
		count: 3, rowID: "audit-row", head: receipt.Digest, seq: receipt.Sequence,
	})
	return receipt
}

func assertDecoratorSignerFailures(
	t *testing.T, f *checkpointedJournalFixture, receipt l1.AuditReceipt,
) {
	t.Helper()
	f.signer.fail = errors.New("signing refused")
	assertDecoratorBatchSignerFailure(t, f, receipt)
	assertDecoratorTxSignerFailure(t, f, receipt)
	assertDecoratorAuditSignerFailure(t, f, receipt)
	if got := strings.Count(f.logs.String(), daemon.RecordCheckpointFailed); got != 3 {
		t.Fatalf("checkpoint failure log count = %d, want 3 in %q", got, f.logs.String())
	}
}

func assertDecoratorBatchSignerFailure(
	t *testing.T, f *checkpointedJournalFixture, receipt l1.AuditReceipt,
) {
	t.Helper()
	ack, err := f.journal.AppendInputs(t.Context(), []l1.JournalInput{checkpointJournalTestInput("retry-row", 4)})
	if err != nil || ack.Rows != 1 || ack.LastRowID != "retry-row" {
		t.Fatalf("append after signer failure = %+v, %v; want original ack", ack, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 3, rowID: "audit-row", head: receipt.Digest, seq: receipt.Sequence,
	})
}

func assertDecoratorTxSignerFailure(
	t *testing.T, f *checkpointedJournalFixture, receipt l1.AuditReceipt,
) {
	t.Helper()
	ack, err := f.journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendInputs([]l1.JournalInput{checkpointJournalTestInput("retry-tx", 5)})
	})
	if err != nil || ack.Rows != 1 || ack.LastRowID != "retry-tx" {
		t.Fatalf("transaction after signer failure = %+v, %v; want original ack", ack, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 3, rowID: "audit-row", head: receipt.Digest, seq: receipt.Sequence,
	})
}

func assertDecoratorAuditSignerFailure(
	t *testing.T, f *checkpointedJournalFixture, receipt l1.AuditReceipt,
) {
	t.Helper()
	next, err := f.journal.Append(
		t.Context(), checkpointJournalAuditRecord("retry-audit", 6), "operation-retry",
	)
	if err != nil || next.RecordID != "retry-audit" || next.OperationRef != "operation-retry" ||
		next.Sequence == 0 || next.Digest == "" {
		t.Fatalf("audit append after signer failure = %+v, %v; want original receipt", next, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 3, rowID: "audit-row", head: receipt.Digest, seq: receipt.Sequence,
	})
}

func assertDecoratorRetry(
	t *testing.T, store *journalstore.Store, signer *failingJournalTestSigner, journal *checkpointedJournal,
) {
	t.Helper()
	signer.fail = nil
	ack, err := journal.AppendInputs(t.Context(), []l1.JournalInput{checkpointJournalTestInput("retry-row-2", 7)})
	if err != nil || ack.Rows != 1 || ack.LastRowID != "retry-row-2" {
		t.Fatalf("retry append = %+v, %v; want original ack", ack, err)
	}
	assertDecoratorCheckpoint(t, store, signer, decoratorCheckpointWant{
		count: 4, rowID: "retry-row-2", head: ack.HeadHash, seq: ack.LastSequence,
	})
}

func assertDecoratorFailedAppendSideEffects(
	t *testing.T, f *checkpointedJournalFixture, beforeRows int,
) {
	t.Helper()
	if strings.Contains(f.logs.String(), daemon.RecordCheckpointFailed) {
		t.Fatalf("failed append logged %q in %q", daemon.RecordCheckpointFailed, f.logs.String())
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{count: 0})
	if after := chainRowCount(t, f.store); after != beforeRows {
		t.Fatalf("failed append changed row count from %d to %d", beforeRows, after)
	}
}

func assertDecoratorFailedBatchAppend(t *testing.T) {
	t.Helper()
	f := newCheckpointedJournalTestFixture(t, 1)
	seed := []l1.JournalInput{checkpointJournalTestInput("dup-batch", 1)}
	if _, err := f.store.AppendInputs(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	before := chainRowCount(t, f.store)
	ack, err := f.journal.AppendInputs(t.Context(), seed)
	if journalstore.KindOf(err) != journalstore.StoreWriteFailed || ack.Rows != 0 {
		t.Fatalf("failed AppendInputs = %+v, %v; want original store write failure", ack, err)
	}
	assertDecoratorFailedAppendSideEffects(t, f, before)
	valid, err := f.journal.AppendInputs(
		t.Context(), []l1.JournalInput{checkpointJournalTestInput("after-batch", 2)},
	)
	if err != nil || valid.Rows != 1 || valid.LastRowID != "after-batch" {
		t.Fatalf("valid AppendInputs = %+v, %v; want original ack", valid, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 1, rowID: "after-batch", head: valid.HeadHash, seq: valid.LastSequence,
	})
}

func assertDecoratorFailedTxAppend(t *testing.T) {
	t.Helper()
	f := newCheckpointedJournalTestFixture(t, 1)
	if _, err := f.store.AppendInputs(
		t.Context(), []l1.JournalInput{checkpointJournalTestInput("dup-tx", 1)},
	); err != nil {
		t.Fatal(err)
	}
	before := chainRowCount(t, f.store)
	ack, err := f.journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendInputs([]l1.JournalInput{checkpointJournalTestInput("dup-tx", 2)})
	})
	if journalstore.KindOf(err) != journalstore.StoreWriteFailed || ack.Rows != 0 {
		t.Fatalf("failed WithWriteTx = %+v, %v; want original store write failure", ack, err)
	}
	assertDecoratorFailedAppendSideEffects(t, f, before)
	valid, err := f.journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendInputs([]l1.JournalInput{checkpointJournalTestInput("after-tx", 2)})
	})
	if err != nil || valid.Rows != 1 || valid.LastRowID != "after-tx" {
		t.Fatalf("valid WithWriteTx = %+v, %v; want original ack", valid, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 1, rowID: "after-tx", head: valid.HeadHash, seq: valid.LastSequence,
	})
}

func assertDecoratorFailedAuditAppend(t *testing.T) {
	t.Helper()
	f := newCheckpointedJournalTestFixture(t, 1)
	record := checkpointJournalAuditRecord("dup-audit", 1)
	if _, err := f.store.Append(t.Context(), record, "seed-operation"); err != nil {
		t.Fatal(err)
	}
	before := chainRowCount(t, f.store)
	receipt, err := f.journal.Append(t.Context(), record, "duplicate-operation")
	if journalstore.KindOf(err) != journalstore.StoreWriteFailed || receipt != (l1.AuditReceipt{}) {
		t.Fatalf("failed Append = %+v, %v; want original store write failure", receipt, err)
	}
	assertDecoratorFailedAppendSideEffects(t, f, before)
	validRecord := checkpointJournalAuditRecord("after-audit", 2)
	receipt, err = f.journal.Append(t.Context(), validRecord, "operation-after")
	if err != nil || receipt.RecordID != "after-audit" || receipt.OperationRef != "operation-after" ||
		receipt.Sequence == 0 || receipt.Digest == "" {
		t.Fatalf("valid Append = %+v, %v; want original receipt", receipt, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 1, rowID: "after-audit", head: receipt.Digest, seq: receipt.Sequence,
	})
}

func TestCheckpointedJournalObservesEveryAppendPath(t *testing.T) {
	t.Parallel()
	f := newCheckpointedJournalTestFixture(t, 1)
	assertDecoratorBatchAppend(t, f.store, f.signer, f.journal)
	assertDecoratorWriteTx(t, f.store, f.signer, f.journal)
	receipt := assertDecoratorAuditAppend(t, f.store, f.signer, f.journal)
	assertDecoratorSignerFailures(t, f, receipt)
	assertDecoratorRetry(t, f.store, f.signer, f.journal)
}

func TestCheckpointedJournalIgnoresFailedAppends(t *testing.T) {
	t.Parallel()
	assertDecoratorFailedBatchAppend(t)
	assertDecoratorFailedTxAppend(t)
	assertDecoratorFailedAuditAppend(t)
}

func TestCheckpointedJournalPreservesPendingRowsOnSignerFailure(t *testing.T) {
	t.Parallel()
	f := newCheckpointedJournalTestFixture(t, 2)
	first, err := f.journal.AppendInputs(
		t.Context(), []l1.JournalInput{checkpointJournalTestInput("pending-row-1", 1)},
	)
	if err != nil || first.Rows != 1 || first.LastRowID != "pending-row-1" {
		t.Fatalf("first append = %+v, %v; want original ack", first, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{count: 0})
	f.signer.fail = errors.New("signing refused")
	second, err := f.journal.AppendInputs(
		t.Context(), []l1.JournalInput{checkpointJournalTestInput("pending-row-2", 2)},
	)
	if err != nil || second.Rows != 1 || second.LastRowID != "pending-row-2" {
		t.Fatalf("second append after signer failure = %+v, %v; want original ack", second, err)
	}
	if !strings.Contains(f.logs.String(), daemon.RecordCheckpointFailed) {
		t.Fatalf("logs = %q, want %q", f.logs.String(), daemon.RecordCheckpointFailed)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{count: 0})
	f.signer.fail = nil
	third, err := f.journal.AppendInputs(
		t.Context(), []l1.JournalInput{checkpointJournalTestInput("pending-row-3", 3)},
	)
	if err != nil || third.Rows != 1 || third.LastRowID != "pending-row-3" {
		t.Fatalf("third append = %+v, %v; want original ack", third, err)
	}
	assertDecoratorCheckpoint(t, f.store, f.signer, decoratorCheckpointWant{
		count: 1, rowID: "pending-row-3", head: third.HeadHash, seq: third.LastSequence,
	})
}

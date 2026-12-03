//go:build linux

package main

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func journalHeadRowID(t *testing.T, journalPath string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", journalPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var head int64
	const headSQL = "SELECT COALESCE(MAX(rowid), 0) FROM activity"
	if err := db.QueryRowContext(context.Background(), headSQL).Scan(&head); err != nil {
		t.Fatal(err)
	}
	return head
}

func TestDaemonDetectsRequestFile(t *testing.T) {
	binary := buildBinary(t)
	root := shortTempDir(t)
	runtimeRel := "custom-runtime"
	cfgPath := writeDaemonConfig(t, root,
		"[system]\nroot = \".\"\n"+
			"[paths]\nruntime = \""+runtimeRel+"\"\nworkspace = \"Workspace\"\nrequests = \"Requests\"\n"+
			"[watcher]\ndebounce_ms = 50\nstability_check = true\n",
	)
	journalPath := filepath.Join(root, runtimeRel, "journal.db")
	defaultJournal := filepath.Join(root, ".exa", "journal.db")

	proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
	waitForDaemonReadyLog(t, scanner)

	// Capture cursor before writing the request file.
	cursor := journalHeadRowID(t, journalPath)
	reqPath := filepath.Join(root, "Workspace", "Requests", "task-001.md")
	secretBody := "do-not-read-this-request-body-xyz"
	if err := os.WriteFile(reqPath, []byte(secretBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Wait with explicit --db and prior cursor (works whether row commits before or after wait launches).
	waitRes := runExaix(
		t, binary, "exactl", "log", "wait",
		"--db", journalPath,
		"--event", "file.detected",
		"--since-rowid", strconv.FormatInt(cursor, 10),
		"--timeout", "10",
	)
	if waitRes.code != wantOK || !strings.Contains(waitRes.stdout, "file.detected") {
		t.Fatalf("log wait: code=%d stdout=%q stderr=%q", waitRes.code, waitRes.stdout, waitRes.stderr)
	}

	// Verify a second wait with the same cursor succeeds immediately even after prior commit.
	waitAfter := runExaix(
		t, binary, "exactl", "log", "wait",
		"--db", journalPath,
		"--event", "file.detected",
		"--since-rowid", strconv.FormatInt(cursor, 10),
		"--timeout", "5",
	)
	if waitAfter.code != wantOK || !strings.Contains(waitAfter.stdout, "file.detected") {
		t.Fatalf("log wait after commit: code=%d stdout=%q stderr=%q",
			waitAfter.code, waitAfter.stdout, waitAfter.stderr)
	}

	stopDaemonProcess(t, proc, scanner)

	if _, err := os.Stat(defaultJournal); !os.IsNotExist(err) {
		t.Fatalf("default journal path should stay absent: err=%v", err)
	}
	assertSingleFileDetected(t, journalPath, "Workspace/Requests/task-001.md", secretBody)
}

func assertSingleFileDetected(t *testing.T, journalPath, wantTarget, secretBody string) {
	t.Helper()
	rows := readDaemonActivityRows(t, journalPath)
	detected := 0
	for _, row := range rows {
		if row.ActionType != "file.detected" {
			continue
		}
		detected++
		if row.Target == nil || *row.Target != wantTarget {
			t.Fatalf("file.detected target=%v, want %s", row.Target, wantTarget)
		}
		if strings.Contains(row.Payload, secretBody) {
			t.Fatalf("file.detected payload leaked file content: %s", row.Payload)
		}
		if !strings.Contains(row.Payload, `"size":`+strconv.Itoa(len(secretBody))) {
			t.Fatalf("file.detected payload missing size: %s", row.Payload)
		}
	}
	if detected != 1 {
		t.Fatalf("detected=%d, want 1", detected)
	}
}

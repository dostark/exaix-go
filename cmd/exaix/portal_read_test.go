//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
)

const (
	portalReadAlias   = "docs"
	portalReadFile    = "guide.md"
	absentPortalGrant = "grant-12345678-1234-4234-8234-123456789abc"
)

type livePortalDaemon struct {
	binary, config, socket, journal string
	stop                            func()
}

func startPortalDaemon(t *testing.T) livePortalDaemon {
	t.Helper()
	binary, root := buildBinary(t), shortTempDir(t)
	target := filepath.Join(root, "docs")
	mkdirChmod(t, target, 0o700)
	if err := os.WriteFile(filepath.Join(target, portalReadFile), []byte("private file bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := writeDaemonConfig(t, root, fmt.Sprintf(
		"[system]\nroot = \".\"\n[[portals]]\nalias = %q\ntarget_path = %q\n", portalReadAlias, target,
	))
	proc, scanner := startDaemonProcess(t, binary, "--config", cfg)
	ready := waitForDaemonStarting(t, scanner)
	if len(ready) == 0 {
		t.Fatal("daemon did not log its startup")
	}
	journal := filepath.Join(root, ".exa", "journal.db")
	result := runExaix(t, binary, "exactl", "log", "wait", "--db", journal, "--event", "daemon.ready",
		"--since-rowid", "0", "--timeout", "10")
	if result.code != wantOK {
		t.Fatalf("daemon readiness wait: %+v", result)
	}
	return livePortalDaemon{
		binary: binary, config: cfg, socket: filepath.Join(root, ".exa", "daemon.sock"), journal: journal,
		stop: func() { stopDaemonProcess(t, proc, scanner) },
	}
}

func TestPortalReadDeniedWithoutGrant(t *testing.T) {
	d := startPortalDaemon(t)
	defer d.stop()
	r := runExaix(t, d.binary, "exactl", "portal", "read", portalReadAlias, portalReadFile,
		"--grant", absentPortalGrant, "--config", d.config, "-o", "json")
	if r.code != wantInvalid || r.stdout != "" || r.stderr != "broker error: grant_not_found\n" {
		t.Fatalf("read got %+v, want exit 1, empty stdout and grant_not_found", r)
	}
	row, payload := assertOnlyPortalDenial(t, d, "broker.portal.read.denied", "grant_not_found")
	pathDigest := sha256.Sum256([]byte(portalReadFile))
	if row.Target == nil || *row.Target != "portal/docs" ||
		payload["path_digest"] != hex.EncodeToString(pathDigest[:]) {
		t.Fatalf("denial target or path digest mismatch: %+v payload=%+v", row, payload)
	}
	if strings.Contains(row.Payload, portalReadFile) || strings.Contains(row.Payload, absentPortalGrant) {
		t.Fatalf("denial echoed an unverified grant or raw path: %s", row.Payload)
	}
}

func TestPortalRequestWithIdentityFieldRefusedAndJournaled(t *testing.T) {
	d := startPortalDaemon(t)
	defer d.stop()
	const line = `{"v":1,"op":"portal.file.read","portal":"claim-alias","grant_id":"claim-grant",` +
		`"path":"claim-path","principal":"claim-uid"}`
	resp := sendPortalLine(t, d, line)
	row, payload := assertOnlyPortalDenial(t, d, "broker.portal.request.denied", "bad_request")
	if resp.OK || resp.Reason != "bad_request" || resp.TraceID != row.TraceID {
		t.Fatalf("wire reply %+v does not identify denial row %+v", resp, row)
	}
	if row.Target != nil || payload["op"] != "portal.file.read" || strings.Contains(row.Payload, "claim-") {
		t.Fatalf("malformed request echoed data: %+v", row)
	}
}

func TestPortalUnregisteredOperationRefusedAndJournaled(t *testing.T) {
	d := startPortalDaemon(t)
	defer d.stop()
	resp := sendPortalLine(t, d, `{"v":1,"op":"portal.file.write","path":"claim-path"}`)
	row, payload := assertOnlyPortalDenial(t, d, "broker.portal.request.denied", "unregistered_action")
	if resp.OK || resp.Reason != "unregistered_action" || resp.TraceID != row.TraceID {
		t.Fatalf("wire reply %+v does not identify denial row %+v", resp, row)
	}
	if row.Target != nil || payload["op"] != "unknown" || strings.Contains(row.Payload, "portal.file.write") {
		t.Fatalf("unknown operation echoed data: %+v", row)
	}
}

func sendPortalLine(t *testing.T, d livePortalDaemon, body string) daemon.ControlResponse {
	t.Helper()
	conn := dialUnixContext(t, d.socket)
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(conn, body); err != nil {
		t.Fatal(err)
	}
	var resp daemon.ControlResponse
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func assertOnlyPortalDenial(
	t *testing.T, d livePortalDaemon, action, reason string,
) (row daemonActivityRow, payload map[string]string) {
	t.Helper()
	var portalRows []daemonActivityRow
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if strings.HasPrefix(row.ActionType, "broker.") {
			portalRows = append(portalRows, row)
		}
	}
	if len(portalRows) != 1 || portalRows[0].ActionType != action {
		t.Fatalf("got %+v, want exactly one %s row", portalRows, action)
	}
	row = portalRows[0]
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	wantPrincipal := fmt.Sprintf("uid:%d", os.Geteuid())
	if row.TraceID == "" || row.TraceID == row.ID || row.Actor != wantPrincipal ||
		payload["instance_id"] == "" || payload["principal_id"] != wantPrincipal ||
		payload["reason"] != reason || payload["outcome"] != "denied" {
		t.Fatalf("unexpected denial row %+v payload=%+v", row, payload)
	}
	return row, payload
}

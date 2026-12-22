//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	portalReadAlias   = "docs"
	portalReadFile    = "guide.md"
	portalTestContent = "private file bytes"
	absentPortalGrant = "grant-12345678-1234-4234-8234-123456789abc"
)

type livePortalDaemon struct {
	binary, config, socket, journal, target string
	stop                                    func()
	wait                                    func()
}

func startPortalDaemon(t *testing.T) livePortalDaemon {
	t.Helper()
	return startPortalDaemonWithConfig(t, func(target string) string {
		return fmt.Sprintf(
			"[system]\nroot = \".\"\n[[portals]]\nalias = %q\ntarget_path = %q\n"+
				"[[portals]]\nalias = \"other\"\ntarget_path = %q\n"+
				"[[portals]]\nalias = \"write-only\"\ntarget_path = %q\noperations = [\"write\"]\n",
			portalReadAlias, target, target, target,
		)
	})
}

func startPortalDaemonWithConfig(t *testing.T, configBody func(target string) string) livePortalDaemon {
	t.Helper()
	binary, root := buildFakeOCIBinary(t), shortTempDir(t)
	target := filepath.Join(root, "docs")
	mkdirChmod(t, target, 0o700)
	if err := os.WriteFile(filepath.Join(target, portalReadFile), []byte(portalTestContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := writeDaemonConfig(t, root, configBody(target))
	proc, scanner := startDaemonProcess(t, binary, "--config", cfg)
	ready := waitForDaemonStarting(t, scanner)
	if len(ready) == 0 {
		t.Fatal("daemon did not log its startup")
	}
	journal := filepath.Join(root, ".exa", "journal.db")
	readyResult := runExactl(t, binary, "log", "wait", "--db", journal, "--event", "daemon.ready",
		"--since-rowid", "0", "--timeout", "10")
	if readyResult.code != wantOK {
		t.Fatalf("daemon readiness wait: %+v", readyResult)
	}
	return livePortalDaemon{
		binary: binary, config: cfg, socket: filepath.Join(root, ".exa", "daemon.sock"), journal: journal,
		target: target,
		stop:   func() { stopDaemonProcess(t, proc, scanner) },
		wait: func() {
			t.Helper()
			for scanner.Scan() {
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("daemon exit: %v", err)
			}
		},
	}
}

func TestPortalReadDeniedWithoutGrant(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	r := runExactl(t, d.binary, "portal", "read", portalReadAlias, portalReadFile,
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
	t.Parallel()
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
	t.Parallel()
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
	portalRows := portalActivityRows(t, d)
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

func (d livePortalDaemon) run(t *testing.T, args ...string) result {
	t.Helper()
	words := append([]string{"portal"}, args...)
	return runExactl(t, d.binary, append(words, "--config", d.config)...)
}

type testPortalResult struct {
	Portal     string `json:"portal"`
	Generation uint64 `json:"generation"`
	GrantID    string `json:"grant_id"`
	ExpiresAt  string `json:"expires_at"`
	Size       int    `json:"size"`
	Content    []byte `json:"content_base64"`
}

func mustPortalResult(t *testing.T, got result) testPortalResult {
	t.Helper()
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("portal command: code=%d stderr=%q", got.code, got.stderr)
	}
	var out testPortalResult
	if err := json.Unmarshal([]byte(got.stdout), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (d livePortalDaemon) grant(t *testing.T) testPortalResult {
	t.Helper()
	active := mustPortalResult(t, d.run(t, "activate", portalReadAlias, "-o", "json"))
	grant := mustPortalResult(t, d.run(t, "grant", "issue", portalReadAlias, "-o", "json"))
	if active.Portal != portalReadAlias || grant.Portal != active.Portal ||
		active.Generation != 1 || grant.Generation != active.Generation ||
		!strings.HasPrefix(grant.GrantID, "grant-") {
		t.Fatalf("activation and grant: %+v %+v", active, grant)
	}
	if _, err := time.Parse(time.RFC3339, grant.ExpiresAt); err != nil {
		t.Fatalf("parse expiry %q: %v", grant.ExpiresAt, err)
	}
	return grant
}

func TestPortalReadEndToEnd(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	out := d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID)
	if out.code != wantOK || out.stderr != "" || out.stdout != portalTestContent {
		t.Fatalf("text read: %+v", out)
	}
	rows := portalActivityRows(t, d)
	if len(rows) != 4 || rows[0].ActionType != "broker.portal.activated" ||
		rows[1].ActionType != "broker.grant.issued" {
		t.Fatalf("want activation, grant, permit and completion: %+v", rows)
	}
	assertPortalReadRows(t, rows[2:], "broker.portal.read.completed", "", grant.GrantID)
	jsonRead := mustPortalResult(t, d.run(
		t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID, "-o", "json",
	))
	if jsonRead.Portal != portalReadAlias || jsonRead.Generation != grant.Generation ||
		jsonRead.GrantID != grant.GrantID || jsonRead.Size != len(portalTestContent) ||
		string(jsonRead.Content) != portalTestContent {
		t.Fatalf("JSON read: %+v", jsonRead)
	}
}

func TestPortalJournalRowsCarryBoundValues(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	if got := d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID); got.code != wantOK {
		t.Fatalf("read: %+v", got)
	}
	rows := portalActivityRows(t, d)
	wantActions := []string{
		"broker.portal.activated", "broker.grant.issued",
		"broker.portal.read.allowed", "broker.portal.read.completed",
	}
	if len(rows) != len(wantActions) {
		t.Fatalf("got %d broker rows, want %v: %+v", len(rows), wantActions, rows)
	}
	targetSum := sha256.Sum256([]byte(d.target))
	wantRevision := string(broker.SoloPortalPolicy().ExpectedRevision)
	for i, row := range rows {
		var payload struct {
			Generation     uint64 `json:"portal_generation"`
			PolicyRevision string `json:"policy_revision"`
			TargetDigest   string `json:"target_digest"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if row.ActionType != wantActions[i] || payload.Generation != grant.Generation ||
			payload.PolicyRevision != wantRevision {
			t.Errorf("row %d %s: generation %d revision %q, want %s with generation %d revision %q",
				i, row.ActionType, payload.Generation, payload.PolicyRevision,
				wantActions[i], grant.Generation, wantRevision)
		}
		wantTarget := ""
		if i == 0 {
			wantTarget = hex.EncodeToString(targetSum[:])
		}
		if payload.TargetDigest != wantTarget {
			t.Errorf("row %d %s: target_digest %q, want %q", i, row.ActionType, payload.TargetDigest, wantTarget)
		}
	}
}

func portalActivityRows(t *testing.T, d livePortalDaemon) []daemonActivityRow {
	t.Helper()
	var rows []daemonActivityRow
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if strings.HasPrefix(row.ActionType, "broker.") {
			rows = append(rows, row)
		}
	}
	return rows
}

func assertPortalReadRows(t *testing.T, rows []daemonActivityRow, outcome, reason, grantID string) {
	t.Helper()
	if len(rows) != 2 || rows[0].ActionType != "broker.portal.read.allowed" || rows[1].ActionType != outcome ||
		rows[0].TraceID == "" || rows[0].TraceID != rows[1].TraceID || rows[0].ID == rows[1].ID {
		t.Fatalf("wrong permit and outcome pair: %+v", rows)
	}
	assertPortalReadPayload(t, rows[0], "", grantID)
	assertPortalReadPayload(t, rows[1], reason, grantID)
}

func assertPortalReadPayload(t *testing.T, row daemonActivityRow, reason, grantID string) {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if row.Target == nil || *row.Target != "portal/docs" || payload["grant_id"] != grantID ||
		strings.Contains(row.Payload, portalTestContent) || strings.Contains(row.Payload, portalReadFile) {
		t.Errorf("incorrect scope or raw data in row: %+v", row)
	}
	if payload["reason"] != reason {
		t.Errorf("row reason = %v, want %q", payload["reason"], reason)
	}
}

func assertBrokerRefusal(t *testing.T, got result, reason string) {
	t.Helper()
	if got.code != wantInvalid || got.stdout != "" || got.stderr != "broker error: "+reason+"\n" {
		t.Fatalf("got %+v, want empty stdout and %s", got, reason)
	}
}

func TestPortalActivateRefusesUnconfiguredOrWriteOnlyPortal(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	assertBrokerRefusal(t, d.run(t, "activate", "unknown"), "unknown_portal")
	assertBrokerRefusal(t, d.run(t, "activate", "write-only"), "portal_ineligible")
	rows := portalActivityRows(t, d)
	if len(rows) != 2 || rows[0].ActionType != "broker.portal.request.denied" ||
		rows[1].ActionType != "broker.portal.request.denied" {
		t.Fatalf("expected two denied activation rows: %+v", rows)
	}
}

func TestPortalReadRefusesGrantForAnotherPortal(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	mustPortalResult(t, d.run(t, "activate", "other", "-o", "json"))
	assertBrokerRefusal(t, d.run(t, "read", "other", portalReadFile, "--grant", grant.GrantID), "grant_portal_mismatch")
	rows := portalActivityRows(t, d)
	if len(rows) != 4 || rows[3].ActionType != "broker.portal.read.denied" {
		t.Fatalf("expected denial without permit: %+v", rows)
	}
}

func TestPortalReadRefusesSymlinkAndTraversal(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	if err := os.Symlink(portalReadFile, filepath.Join(d.target, "link")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, reason string }{
		{"link", "symlink_refused"},
		{"../guide.md", "path_traversal"},
	} {
		start := len(portalActivityRows(t, d))
		assertBrokerRefusal(t, d.run(t, "read", portalReadAlias, tc.path, "--grant", grant.GrantID), tc.reason)
		assertPortalReadRows(t, portalActivityRows(t, d)[start:], "broker.portal.read.failed", tc.reason, grant.GrantID)
	}
}

func TestPortalReadSizeBoundary(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	path := filepath.Join(d.target, "limit")
	want := strings.Repeat("x", leaf.MaxPortalReadBytes)
	if err := os.WriteFile(path, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	ok := d.run(t, "read", portalReadAlias, "limit", "--grant", grant.GrantID)
	if ok.code != wantOK || ok.stdout != want || ok.stderr != "" {
		t.Fatalf("limit read: code=%d body=%d stderr=%q", ok.code, len(ok.stdout), ok.stderr)
	}
	if err := os.Truncate(path, leaf.MaxPortalReadBytes+1); err != nil {
		t.Fatal(err)
	}
	assertBrokerRefusal(t, d.run(t, "read", portalReadAlias, "limit", "--grant", grant.GrantID), "file_too_large")
}

func TestPortalReadDeniedAfterExpiry(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, portalReadFile), []byte(portalTestContent), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "journal.db")
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if schemaErr := store.EnsureSchema(t.Context()); schemaErr != nil {
		t.Fatal(schemaErr)
	}
	now := time.Unix(100, 0).UTC()
	startup := l1.StartupConfig{Config: schemas.Config{
		Portals: []schemas.PortalPermissions{{Alias: portalReadAlias, TargetPath: root}},
	}}
	portal, err := openDaemonPortalWithGitTrustedDirs(startup, "instance", store, nil,
		func() time.Time { return now }, testGitTrustedDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = portal.Close() }()
	ttl := int64(1)
	req := daemon.ControlRequest{Portal: portalReadAlias, Op: "portal.activate"}
	if reply := portal.HandlePortal(t.Context(), req); !reply.OK {
		t.Fatalf("activate: %+v", reply)
	}
	req.Op, req.TTLSeconds = "portal.grant.issue", &ttl
	issued := portal.HandlePortal(t.Context(), req)
	if !issued.OK || issued.Result == nil {
		t.Fatalf("issue: %+v", issued)
	}
	req.Op, req.GrantID, req.Path, req.TTLSeconds = "portal.file.read", issued.Result.GrantID, portalReadFile, nil
	now = now.Add(time.Second)
	reply := portal.HandlePortal(t.Context(), req)
	if reply.OK || reply.Reason != "grant_expired" || reply.Result != nil {
		t.Fatalf("at expiry: %+v", reply)
	}
	rows := readDaemonActivityRows(t, path)
	if len(rows) != 3 || rows[2].ActionType != "broker.portal.read.denied" {
		t.Fatalf("expected denial without permit: %+v", rows)
	}
}

func TestPortalReadWithheldWhenJournalFails(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	holder, err := sql.Open("sqlite", d.journal)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	conn, err := holder.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	got := d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID)
	if _, err := conn.ExecContext(t.Context(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	assertBrokerRefusal(t, got, "audit_unavailable")
	if rows := portalActivityRows(t, d); len(rows) != 2 {
		t.Fatalf("permit failure wrote unexpected rows: %+v", rows)
	}
}

func TestPortalGrantIssueRejectsOutOfRangeTTL(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"0", "3601", "1.5", "9223372036854775808"} {
		var stdout, stderr strings.Builder
		args := []string{"portal", "grant", "issue", portalReadAlias, "--ttl", raw}
		if code := runController(args, &stdout, &stderr); code != wantUsage || stdout.Len() != 0 ||
			!strings.HasPrefix(stderr.String(), "usage: exactl portal grant issue ") {
			t.Errorf("TTL %q: code=%d stdout=%q stderr=%q", raw, code, stdout.String(), stderr.String())
		}
	}
}

func TestPortalReadEndToEndAndRevocation(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	grant := d.grant(t)
	ok := d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID)
	if ok.code != wantOK || ok.stdout != portalTestContent || ok.stderr != "" {
		t.Fatalf("initial read: %+v", ok)
	}
	revoked := d.run(t, "grant", "revoke", grant.GrantID)
	wantText := "Grant: " + grant.GrantID + "\nStatus: revoked\n"
	if revoked.code != wantOK || revoked.stdout != wantText || revoked.stderr != "" {
		t.Fatalf("revoke text: %+v, want %q", revoked, wantText)
	}
	assertBrokerRefusal(t, d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID), "grant_revoked")
	assertRevokeJSONResult(t, d.run(t, "grant", "revoke", grant.GrantID, "-o", "json"), grant.GrantID)

	rows := portalActivityRows(t, d)
	if len(rows) != 7 || rows[4].ActionType != "broker.grant.revoked" ||
		rows[5].ActionType != "broker.portal.read.denied" || rows[6].ActionType != "broker.grant.revoked" {
		t.Fatalf("unexpected revoke row sequence: %+v", rows)
	}
	assertPortalRowOutcome(t, rows[4], "ok", "")
	assertPortalRowOutcome(t, rows[5], "denied", "grant_revoked")
	assertPortalRowOutcome(t, rows[6], "unchanged", "")
}

func assertRevokeJSONResult(t *testing.T, got result, wantGrantID string) {
	t.Helper()
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("revoke JSON command: %+v", got)
	}
	var out struct {
		GrantID string `json:"grant_id"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &out); err != nil ||
		out.GrantID != wantGrantID || out.Status != "revoked" {
		t.Fatalf("revoke JSON %q: %v (%+v)", got.stdout, err, out)
	}
}

func assertPortalRowOutcome(t *testing.T, row daemonActivityRow, wantOutcome, wantReason string) {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["outcome"] != wantOutcome || payload["reason"] != wantReason {
		t.Fatalf("row %s got outcome=%v reason=%v, want %q / %q",
			row.ActionType, payload["outcome"], payload["reason"], wantOutcome, wantReason)
	}
}

func TestPortalReadDeniedAfterGenerationAdvance(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer d.stop()
	firstGrant := d.grant(t)

	next := mustPortalResult(t, d.run(t, "activate", portalReadAlias, "-o", "json"))
	if next.Generation != 2 {
		t.Fatalf("re-activate generation = %d, want 2", next.Generation)
	}
	assertBrokerRefusal(
		t, d.run(t, "read", portalReadAlias, portalReadFile, "--grant", firstGrant.GrantID), "stale_generation",
	)

	secondGrant := mustPortalResult(t, d.run(t, "grant", "issue", portalReadAlias, "-o", "json"))
	if ok := d.run(t, "read", portalReadAlias, portalReadFile, "--grant", secondGrant.GrantID); ok.code != wantOK ||
		ok.stdout != portalTestContent {
		t.Fatalf("generation 2 read: %+v", ok)
	}

	deactivated := d.run(t, "deactivate", portalReadAlias)
	if deactivated.code != wantOK || deactivated.stdout != "Portal: docs\nGeneration: 2\n" || deactivated.stderr != "" {
		t.Fatalf("deactivate text: %+v", deactivated)
	}
	assertBrokerRefusal(
		t, d.run(t, "read", portalReadAlias, portalReadFile, "--grant", secondGrant.GrantID), "portal_inactive",
	)

	repeat := mustPortalResult(t, d.run(t, "deactivate", portalReadAlias, "-o", "json"))
	if repeat.Portal != portalReadAlias || repeat.Generation != 0 {
		t.Fatalf("repeat deactivate: %+v", repeat)
	}
	rows := portalActivityRows(t, d)
	assertPortalRowOutcome(t, rows[3], "denied", "stale_generation")
	assertPortalRowOutcome(t, rows[7], "ok", "")
	assertPortalRowOutcome(t, rows[8], "denied", "portal_inactive")
	assertPortalRowOutcome(t, rows[9], "unchanged", "")
}

func TestPortalGrantsDoNotSurviveRestart(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	stopped := false
	defer func() {
		if !stopped {
			d.stop()
		}
	}()
	grant := d.grant(t)
	if ok := d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID); ok.code != wantOK {
		t.Fatalf("read before restart: %+v", ok)
	}
	stopOut := runExactl(t, d.binary, "daemon", "stop", "--config", d.config)
	if stopOut.code != wantOK {
		t.Fatalf("daemon stop: %+v", stopOut)
	}
	stopped = true
	d.wait()

	beforeRows := len(readDaemonActivityRows(t, d.journal))
	proc, scanner := startDaemonProcess(t, d.binary, "--config", d.config)
	defer stopDaemonProcess(t, proc, scanner)
	if len(waitForDaemonStarting(t, scanner)) == 0 {
		t.Fatal("restarted daemon did not log startup")
	}
	ready := runExactl(t, d.binary, "log", "wait", "--db", d.journal, "--event", "daemon.ready",
		"--since-rowid", strconv.Itoa(beforeRows), "--timeout", "10")
	if ready.code != wantOK {
		t.Fatalf("restarted daemon readiness: %+v", ready)
	}
	assertBrokerRefusal(
		t, d.run(t, "read", portalReadAlias, portalReadFile, "--grant", grant.GrantID), "grant_not_found",
	)
	assertBrokerRefusal(t, d.run(t, "grant", "revoke", grant.GrantID), "grant_not_found")
}

func TestPortalRevokeAndDeactivateRejectMalformedArgs(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"portal", "deactivate"},
		{"portal", "deactivate", "docs", "extra"},
		{"portal", "deactivate", "docs", "--ttl", "10"},
		{"portal", "grant", "revoke"},
		{"portal", "grant", "revoke", "--grant", "grant-1"},
		{"portal", "grant", "revoke", "grant-1", "--ttl", "10"},
	} {
		var stdout, stderr strings.Builder
		if code := runController(args, &stdout, &stderr); code != wantUsage || stdout.Len() != 0 ||
			!strings.HasPrefix(stderr.String(), "usage: exactl portal ") {
			t.Errorf("args %v: code=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestMilestone4StandaloneSecurityAcceptance(t *testing.T) {
	t.Parallel()
	binary := buildFakeOCIBinary(t)
	assertStandaloneBuild(t, binary)

	root := shortTempDir(t)
	target := filepath.Join(root, "docs")
	mkdirChmod(t, target, 0o700)
	if err := os.WriteFile(filepath.Join(target, portalReadFile), []byte(portalTestContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(portalReadFile, filepath.Join(target, "link")); err != nil {
		t.Fatal(err)
	}
	cfg := writeDaemonConfig(t, root, fmt.Sprintf(
		"[system]\nroot = \".\"\n[[portals]]\nalias = %q\ntarget_path = %q\n"+
			"[[portals]]\nalias = \"other\"\ntarget_path = %q\n",
		portalReadAlias, target, target,
	))
	journal := filepath.Join(root, ".exa", "journal.db")
	readyWait, readyOut := startLogWaitEmptyPath(t, binary, journal, "daemon.ready", "0")
	proc, procErr := startDaemonEmptyPath(t, binary, "--config", cfg)
	if err := readyWait.Wait(); err != nil || !strings.Contains(readyOut.String(), "daemon.ready") {
		t.Fatalf("daemon.ready wait: err=%v out=%q stderr=%q", err, readyOut.String(), procErr.String())
	}

	exerciseMilestone4Controls(t, binary, cfg)

	actWait, actOut := startLogWaitEmptyPath(t, binary, journal, "broker.portal.activated", "0")
	if err := actWait.Wait(); err != nil || !strings.Contains(actOut.String(), "broker.portal.activated") {
		t.Fatalf("broker.portal.activated wait: err=%v out=%q", err, actOut.String())
	}

	stopOut := runExactlEmptyPath(t, binary, "daemon", "stop", "--config", cfg)
	if stopOut.code != wantOK {
		t.Fatalf("daemon stop: %+v", stopOut)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("daemon exit: %v stderr=%q", err, procErr.String())
	}

	assertMilestone4JournalIntact(t, binary, journal, root)
}

func exerciseMilestone4Controls(t *testing.T, binary, cfg string) {
	t.Helper()
	portalCmd := func(args ...string) result {
		words := append([]string{"portal"}, args...)
		return runExactlEmptyPath(t, binary, append(words, "--config", cfg)...)
	}
	active := mustPortalResult(t, portalCmd("activate", portalReadAlias, "-o", "json"))
	grant1 := mustPortalResult(t, portalCmd("grant", "issue", portalReadAlias, "-o", "json"))
	if active.Generation != 1 || grant1.Generation != 1 {
		t.Fatalf("initial generation = %d / %d, want 1", active.Generation, grant1.Generation)
	}
	if ok := portalCmd("read", portalReadAlias, portalReadFile, "--grant", grant1.GrantID); ok.code != wantOK ||
		ok.stdout != portalTestContent || ok.stderr != "" {
		t.Fatalf("regular read: %+v", ok)
	}
	assertBrokerRefusal(t, portalCmd("read", portalReadAlias, "link", "--grant", grant1.GrantID), "symlink_refused")

	mustPortalResult(t, portalCmd("activate", "other", "-o", "json"))
	assertBrokerRefusal(
		t, portalCmd("read", "other", portalReadFile, "--grant", grant1.GrantID), "grant_portal_mismatch",
	)

	grant2 := mustPortalResult(t, portalCmd("grant", "issue", portalReadAlias, "-o", "json"))
	if rev := portalCmd("grant", "revoke", grant2.GrantID); rev.code != wantOK {
		t.Fatalf("revoke grant2: %+v", rev)
	}
	assertBrokerRefusal(
		t, portalCmd("read", portalReadAlias, portalReadFile, "--grant", grant2.GrantID), "grant_revoked",
	)

	reactivated := mustPortalResult(t, portalCmd("activate", portalReadAlias, "-o", "json"))
	if reactivated.Generation <= grant1.Generation {
		t.Fatalf("reactivated generation %d <= %d", reactivated.Generation, grant1.Generation)
	}
	assertBrokerRefusal(
		t, portalCmd("read", portalReadAlias, portalReadFile, "--grant", grant1.GrantID), "stale_generation",
	)
}

func assertMilestone4JournalIntact(t *testing.T, binary, journal, root string) {
	t.Helper()
	beforeVerify := readDaemonActivityRows(t, journal)
	for _, row := range beforeVerify {
		if strings.Contains(row.Payload, root) || strings.Contains(row.Payload, portalReadFile) ||
			strings.Contains(row.Payload, portalTestContent) {
			t.Fatalf("journal row leaked host path, filename or content: %+v", row)
		}
	}
	beforeBytes, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	verified := runExactlEmptyPath(t, binary, "log", "verify", "--db", journal)
	want := fmt.Sprintf(
		"OK: true\nRows checked: %d\nUnverifiable prefix: 0\nFirst broken row: -\ncheckpoints: 0\npin: none\n",
		len(beforeVerify),
	)
	if verified.code != wantOK || verified.stdout != want || verified.stderr != "" {
		t.Fatalf("log verify got %+v, want %q", verified, want)
	}
	afterBytes, err := os.ReadFile(journal)
	if err != nil || !bytes.Equal(afterBytes, beforeBytes) {
		t.Fatalf("log verify changed the journal bytes: %v", err)
	}
	if afterVerify := readDaemonActivityRows(t, journal); len(afterVerify) != len(beforeVerify) {
		t.Fatalf("log verify changed row count: %d to %d", len(beforeVerify), len(afterVerify))
	}
}

const portalGuidePath = "../../docs/portal-broker.md"

func TestPortalBrokerDocumentedCommands(t *testing.T) {
	t.Parallel()
	guide := readDoc(t, portalGuidePath)
	assertPortalGuideVocabulary(t, guide)
	assertPortalGuideLinked(t)
	replayPortalGuideCommands(t, guide)
}

func readDoc(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func assertPortalGuideVocabulary(t *testing.T, guide string) {
	t.Helper()
	reasons := []broker.Reason{
		broker.ReasonUnknownPortal, broker.ReasonPortalIneligible, broker.ReasonGrantNotFound,
		broker.ReasonPrincipalMismatch, broker.ReasonGrantRevoked, broker.ReasonGrantExpired,
		broker.ReasonGrantPortalMismatch, broker.ReasonUnregisteredAction, broker.ReasonPortalInactive,
		broker.ReasonStaleGeneration, broker.ReasonPolicyDenied, broker.ReasonLimitReached,
		broker.ReasonActivationFailed, broker.ReasonAuditUnavailable, broker.ReasonCanceled,
		broker.ReasonPathTraversal, broker.ReasonSymlinkRefused, broker.ReasonNotRegular,
		broker.ReasonFileMissing, broker.ReasonFileTooLarge, broker.ReasonFileUnreadable,
		broker.ReasonUnsupported,
	}
	for _, reason := range reasons {
		if !strings.Contains(guide, "`"+string(reason)+"`") {
			t.Errorf("portal guide missing refusal reason %q", reason)
		}
	}
	events := []string{
		broker.EventReadDenied, broker.EventRequestDenied, broker.EventPortalActivated,
		broker.EventPortalDeactivated, broker.EventGrantIssued, broker.EventGrantRevoked,
		broker.EventGrantAlertAcknowledged, broker.EventReadAllowed, broker.EventReadCompleted,
		broker.EventReadFailed, broker.EventBrokerPortalToolsAllowed, broker.EventBrokerPortalToolsCompleted,
		broker.EventBrokerPortalToolsFailed,
	}
	for _, event := range events {
		if !strings.Contains(guide, "`"+event+"`") {
			t.Errorf("portal guide missing journal action %q", event)
		}
	}
	for _, required := range []string{"## Refusal reasons", "## Security residual", "broker error: <reason>"} {
		if !strings.Contains(guide, required) {
			t.Errorf("portal guide missing %q", required)
		}
	}
	assertPortalGuideResiduals(t, guide)
	for _, forbidden := range []string{"Phase 258", "D-258-", "TypeScript"} {
		if strings.Contains(guide, forbidden) {
			t.Errorf("portal guide must not mention %q", forbidden)
		}
	}
}

func assertPortalGuideResiduals(t *testing.T, guide string) {
	t.Helper()
	const heading = "## Security residual"
	_, section, found := strings.Cut(guide, heading)
	if !found {
		return
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, residual := range []string{"hard link", "mount point", "in flight"} {
		if !strings.Contains(section, residual) {
			t.Errorf("portal guide %q section missing residual %q", heading, residual)
		}
	}
}

func assertPortalGuideLinked(t *testing.T) {
	t.Helper()
	links := map[string][]string{
		"../../README.md":       {"exactl portal", "docs/portal-broker.md"},
		"../../docs/tooling.md": {"## Portal broker", "(portal-broker.md)"},
		"../../docs/daemon.md":  {"(portal-broker.md)", "issue portal grants"},
	}
	for path, wants := range links {
		doc := readDoc(t, path)
		for _, want := range wants {
			if !strings.Contains(doc, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
	}
}

func replayPortalGuideCommands(t *testing.T, guide string) {
	t.Helper()
	tomlBlocks, commands := fencedBlocks(guide, "toml"), guidePortalCommands(fencedBlocks(guide, "bash"))
	if len(tomlBlocks) != 1 || len(commands) == 0 {
		t.Fatalf("portal guide: %d toml blocks, %d portal commands", len(tomlBlocks), len(commands))
	}
	targetLine := regexp.MustCompile(`(?m)^target_path = ".*"$`)
	d := startPortalDaemonWithConfig(t, func(target string) string {
		return "[system]\nroot = \".\"\n" +
			targetLine.ReplaceAllString(tomlBlocks[0], fmt.Sprintf("target_path = %q", target))
	})
	defer d.stop()

	var grantID string
	replayed := make([]string, 0, len(commands))
	for _, words := range commands {
		got := runExactl(t, d.binary, guideArgs(words[1:], d.config, grantID)...)
		if got.code != wantOK || got.stderr != "" {
			t.Fatalf("documented %q: %+v", strings.Join(words, " "), got)
		}
		replayed = append(replayed, words[2])
		grantID = checkGuideCommand(t, words, got, grantID)
	}
	want := []string{"activate", "grant", "grant", "read", "grant", "deactivate"}
	if strings.Join(replayed, " ") != strings.Join(want, " ") {
		t.Fatalf("replayed %v, want %v", replayed, want)
	}
}

func guidePortalCommands(blocks []string) [][]string {
	var commands [][]string
	for _, block := range blocks {
		for line := range strings.SplitSeq(block, "\n") {
			words := strings.Fields(line)
			if len(words) > 3 && words[0] == controllerProgram && words[1] == "portal" {
				commands = append(commands, words)
			}
		}
	}
	return commands
}

func checkGuideCommand(t *testing.T, words []string, got result, grantID string) string {
	t.Helper()
	switch {
	case words[2] == "grant" && words[3] == "issue":
		return mustPortalResult(t, got).GrantID
	case words[2] == "read" && got.stdout != portalTestContent:
		t.Fatalf("documented read printed %q", got.stdout)
	}
	return grantID
}

func guideArgs(words []string, config, grantID string) []string {
	args := make([]string, 0, len(words))
	for _, word := range words {
		switch word {
		case "./exa.config.toml":
			word = config
		case `"$grant_id"`:
			word = grantID
		}
		args = append(args, word)
	}
	return args
}

func fencedBlocks(doc, language string) []string {
	var blocks []string
	open := "```" + language + "\n"
	for rest := doc; ; {
		start := strings.Index(rest, open)
		if start < 0 {
			return blocks
		}
		rest = rest[start+len(open):]
		end := strings.Index(rest, "```")
		if end < 0 {
			return blocks
		}
		blocks = append(blocks, rest[:end])
		rest = rest[end:]
	}
}

func restartPortalDaemon(t *testing.T, d livePortalDaemon) livePortalDaemon {
	t.Helper()
	stop := runExactl(t, d.binary, "daemon", "stop", "--config", d.config)
	if stop.code != wantOK {
		t.Fatalf("daemon stop: %+v", stop)
	}
	d.wait()
	beforeRows := len(readDaemonActivityRows(t, d.journal))
	proc, scanner := startDaemonProcess(t, d.binary, "--config", d.config)
	if len(waitForDaemonStarting(t, scanner)) == 0 {
		t.Fatal("restarted daemon did not log startup")
	}
	ready := runExactl(t, d.binary, "log", "wait", "--db", d.journal, "--event", "daemon.ready",
		"--since-rowid", strconv.Itoa(beforeRows), "--timeout", "10")
	if ready.code != wantOK {
		t.Fatalf("restarted daemon readiness: %+v", ready)
	}
	return livePortalDaemon{
		binary: d.binary, config: d.config, socket: d.socket, journal: d.journal, target: d.target,
		stop: func() { stopDaemonProcess(t, proc, scanner) },
		wait: func() {
			t.Helper()
			for scanner.Scan() {
			}
			if err := proc.Wait(); err != nil {
				t.Fatalf("restarted daemon exit: %v", err)
			}
		},
	}
}

func assertPortalGrantAlerts(t *testing.T, d livePortalDaemon, want int) {
	t.Helper()
	text := runExactl(t, d.binary, "daemon", "status", "--config", d.config)
	if text.code != wantOK || !strings.Contains(text.stdout, fmt.Sprintf("grant_alerts=%d", want)) ||
		!strings.Contains(text.stdout, "journal_signing="+daemon.ControlUnavailable) {
		t.Fatalf("status text = %+v, want grant_alerts=%d and journal_signing=unavailable", text, want)
	}
	jsonStatus := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	if jsonStatus.code != wantOK {
		t.Fatalf("status JSON = %+v", jsonStatus)
	}
	snap := decodeStatusJSON(t, jsonStatus.stdout)
	if snap.Capabilities == nil || snap.Capabilities.GrantAlerts != want ||
		snap.Capabilities.JournalSigning != daemon.ControlUnavailable {
		t.Fatalf("status capabilities = %+v, want grant_alerts=%d and journal_signing unavailable",
			snap.Capabilities, want)
	}
}

func lastPortalAckRow(t *testing.T, journalPath string) map[string]any {
	t.Helper()
	var ack map[string]any
	for _, row := range readDaemonActivityRows(t, journalPath) {
		if row.ActionType != broker.EventGrantAlertAcknowledged {
			continue
		}
		ack = nil
		if err := json.Unmarshal([]byte(row.Payload), &ack); err != nil {
			t.Fatal(err)
		}
	}
	if ack == nil {
		t.Fatalf("journal has no %s row", broker.EventGrantAlertAcknowledged)
	}
	return ack
}

func TestGrantAlertsRebuiltFromJournal(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer func() { d.stop() }()
	assertPortalGrantAlerts(t, d, 0)
	assertZeroCountGrantAck(t, d)
	mustPortalResult(t, d.run(t, "activate", portalReadAlias, "-o", "json"))
	first := mustPortalResult(t, d.run(t, "grant", "issue", portalReadAlias, "-o", "json"))
	second := mustPortalResult(t, d.run(t, "grant", "issue", portalReadAlias, "-o", "json"))
	if first.GrantID == "" || second.GrantID == "" || first.GrantID == second.GrantID {
		t.Fatalf("grant IDs = %q / %q, want two distinct grants", first.GrantID, second.GrantID)
	}
	assertPortalGrantAlerts(t, d, 2)
	d = restartPortalDaemon(t, d)
	assertPortalGrantAlerts(t, d, 2)
	ack := d.run(t, "grant", "ack")
	if ack.code != wantOK || ack.stderr != "" || ack.stdout != "Grant alerts acknowledged\n" {
		t.Fatalf("grant ack = %+v", ack)
	}
	payload := lastPortalAckRow(t, d.journal)
	if payload["count"] != float64(2) || payload["actor"] != fmt.Sprintf("uid:%d", os.Geteuid()) ||
		payload["covered_head"] == "" {
		t.Fatalf("ack payload = %v, want count 2 actor uid:%d and covered_head", payload, os.Geteuid())
	}
	assertPortalGrantAlerts(t, d, 0)
	d = restartPortalDaemon(t, d)
	assertPortalGrantAlerts(t, d, 0)
}

func assertZeroCountGrantAck(t *testing.T, d livePortalDaemon) {
	t.Helper()
	zeroAck := d.run(t, "grant", "ack")
	if zeroAck.code != wantOK || zeroAck.stderr != "" || zeroAck.stdout != "Grant alerts acknowledged\n" {
		t.Fatalf("zero-count grant ack = %+v", zeroAck)
	}
	zeroPayload := lastPortalAckRow(t, d.journal)
	if zeroPayload["count"] != float64(0) || zeroPayload["actor"] != fmt.Sprintf("uid:%d", os.Geteuid()) {
		t.Fatalf("zero-count ack payload = %v, want count 0 and actor uid:%d", zeroPayload, os.Geteuid())
	}
	if _, present := zeroPayload["covered_head"]; present {
		t.Fatalf("zero-count ack payload = %v, want no covered_head before any grant", zeroPayload)
	}
	assertPortalGrantAlerts(t, d, 0)
}

func TestPortalGrantAckThroughBuiltDaemon(t *testing.T) {
	t.Parallel()
	d := startPortalDaemon(t)
	defer func() { d.stop() }()
	mustPortalResult(t, d.run(t, "activate", portalReadAlias, "-o", "json"))
	first := mustPortalResult(t, d.run(t, "grant", "issue", portalReadAlias, "-o", "json"))
	if first.GrantID == "" {
		t.Fatal("grant issue returned no grant ID")
	}
	assertPortalGrantAlerts(t, d, 1)
	jsonAck := d.run(t, "grant", "ack", "-o", "json")
	if jsonAck.code != wantOK || jsonAck.stderr != "" {
		t.Fatalf("JSON ack = %+v", jsonAck)
	}
	var out struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal([]byte(jsonAck.stdout), &out); err != nil || out.Outcome != "acknowledged" {
		t.Fatalf("JSON ack stdout = %q, err = %v, want acknowledged outcome", jsonAck.stdout, err)
	}
	assertPortalGrantAlerts(t, d, 0)
	second := mustPortalResult(t, d.run(t, "grant", "issue", portalReadAlias, "-o", "json"))
	if second.GrantID == "" {
		t.Fatal("second grant issue returned no grant ID")
	}
	resp := sendPortalLine(t, d, `{"v":1,"op":"portal.grant.ack","portal":"docs"}`)
	if resp.OK || resp.Reason != daemon.ControlReasonBadRequest {
		t.Fatalf("malformed grant ack response = %+v, want bad_request", resp)
	}
	assertPortalGrantAlerts(t, d, 1)
	textAck := d.run(t, "grant", "ack")
	if textAck.code != wantOK || textAck.stderr != "" || textAck.stdout != "Grant alerts acknowledged\n" {
		t.Fatalf("text ack = %+v", textAck)
	}
	assertPortalGrantAlerts(t, d, 0)
	for _, args := range [][]string{
		{"portal", "grant", "ack", "extra"},
		{"portal", "grant", "ack", "--portal", "docs"},
		{"portal", "grant", "ack", "--ttl", "10"},
	} {
		assertPortalGrantAckUsage(t, args)
	}
}

func assertPortalGrantAckUsage(t *testing.T, args []string) {
	t.Helper()
	var stdout, stderr strings.Builder
	if code := runController(args, &stdout, &stderr); code != exitUsage || stdout.Len() != 0 ||
		!strings.HasPrefix(stderr.String(), "usage: exactl portal grant ack ") {
		t.Errorf("args %v: code=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
	}
}

type failingChainJournal struct {
	*journalstore.Store
	err error
}

func (j failingChainJournal) ChainRows(ctx context.Context) ([]l1.JournalChainRow, error) {
	if _, err := j.Store.ChainRows(ctx); err != nil {
		return nil, err
	}
	return nil, j.err
}

func TestGrantAlertRebuildFailureRefusesStartup(t *testing.T) {
	t.Parallel()
	t.Run("replay chain error", func(t *testing.T) {
		t.Parallel()
		assertGrantAlertChainFailure(t)
	})
	t.Run("corrupt journal refuses startup", func(t *testing.T) {
		t.Parallel()
		assertCorruptJournalRefusesStartup(t)
	})
}

func assertGrantAlertChainFailure(t *testing.T) {
	t.Helper()
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	var stderr bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&stderr, nil))
	startup, configDir, configPath, err := loadDaemonStartupConfigPaths(
		t.Context(), cfgPath, "chain-error", logger,
	)
	if err != nil {
		t.Fatal(err)
	}
	resolvedRoot, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		t.Fatal(err)
	}
	seam := daemonStartupSeam{
		portalJournal: func(store *journalstore.Store, _ daemonJournalLayer) broker.Journal {
			return failingChainJournal{Store: store, err: errors.New("chain failed")}
		},
		gitTrustedDirs: testGitTrustedDirs(t),
	}
	code := runDaemonOwned(resolvedRoot, "instance", startup, configPath, logger, &stderr, seam)
	if code != exitFailure {
		t.Fatalf("daemon code = %d, want exit %d; stderr=%s", code, exitFailure, stderr.String())
	}
	output := stderr.String()
	if !strings.Contains(output, `"msg":"daemon.failed"`) ||
		!strings.Contains(output, `"reason":"journal_open_failed"`) ||
		!strings.Contains(output, daemonErrorPrefix+"journal_open_failed") {
		t.Fatalf("daemon stderr = %s, want daemon.failed with journal_open_failed", output)
	}
	sock := filepath.Join(resolvedRoot, ".exa", "daemon.sock")
	dialer := net.Dialer{Timeout: 200 * time.Millisecond}
	if conn, dialErr := dialer.DialContext(t.Context(), "unix", sock); dialErr == nil {
		_ = conn.Close()
		t.Fatal("failed daemon served a control connection")
	}
}

func assertCorruptJournalRefusesStartup(t *testing.T) {
	t.Helper()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	mkdirChmod(t, filepath.Join(root, ".exa"), 0o700)
	journalPath := filepath.Join(root, ".exa", "journal.db")
	store, err := journalstore.Open(journalPath, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), "DROP TABLE activity; CREATE TABLE activity (x TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "daemon", "--config", cfgPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != exitFailure {
		t.Fatalf("daemon error = %v, stderr=%s, want exit %d", err, stderr.String(), exitFailure)
	}
	output := stderr.String()
	if !strings.Contains(output, `"msg":"daemon.failed"`) ||
		!strings.Contains(output, `"reason":"journal_schema_refused"`) {
		t.Fatalf("daemon stderr = %s, want daemon.failed with journal_schema_refused", output)
	}
	sock := filepath.Join(root, ".exa", "daemon.sock")
	dialer := net.Dialer{Timeout: 200 * time.Millisecond}
	if conn, dialErr := dialer.DialContext(t.Context(), "unix", sock); dialErr == nil {
		_ = conn.Close()
		t.Fatal("failed daemon served a control connection")
	}
}

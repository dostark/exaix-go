package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	seedInstanceA = "aaaaaaaa-0000-4000-8000-000000000001"
	seedInstanceB = "bbbbbbbb-0000-4000-8000-000000000002"
)

func portalTargetDigest(target string) string {
	sum := sha256.Sum256([]byte(target))
	return hex.EncodeToString(sum[:])
}

// portalActivatedInput returns the row that the broker writes for one activation of the alias app.
func portalActivatedInput(t *testing.T, instance, target string, generation int) l1.JournalInput {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"instance_id": instance, "principal_id": "uid:1000", "reason": "", "outcome": "ok", "portal": "app",
		"portal_generation": generation, "policy_revision": broker.SoloPortalPolicy().ExpectedRevision,
		"target_digest": portalTargetDigest(target), "op": "portal.activate",
	})
	if err != nil {
		t.Fatal(err)
	}
	resource := "portal/app"
	return l1.JournalInput{
		ID: "portal-activated-" + instance, TraceID: instance, Actor: "uid:1000",
		ActionType: broker.EventPortalActivated, Target: &resource,
		Payload: payload, Timestamp: time.Now().UTC(),
	}
}

func portalReboundInput(t *testing.T, runID leaf.RunID, alias, target string, generation uint64) l1.JournalInput {
	t.Helper()
	payload, err := json.Marshal(daemon.PortalReboundState{
		RunID: runID, Portal: alias, RepositoryID: leaf.ResourceID("portal/" + alias),
		PreviousGeneration: 1, PreviousInstanceID: seedInstanceA,
		PortalGeneration: generation, InstanceID: seedInstanceB,
		TargetDigest:   leaf.Digest(portalTargetDigest(target)),
		PolicyRevision: broker.SoloPortalPolicy().ExpectedRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	return l1.JournalInput{
		ID: "portal-rebound", TraceID: string(runID), Actor: "system",
		ActionType: daemon.EventExecutionPortalRebound, Payload: payload, Timestamp: time.Now().UTC(),
	}
}

func readRunPortal(t *testing.T, journal string) l1.RunPortalBinding {
	t.Helper()
	store, err := journalstore.Open(journal, journalstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	binding, found, err := store.RunPortalBinding(t.Context(), execScenarioRunID)
	if err != nil || !found {
		t.Fatalf("RunPortalBinding = %+v, found %t, %v", binding, found, err)
	}
	return binding
}

// journalWithout copies a stopped journal and deletes the given rows from the copy.
func journalWithout(t *testing.T, journal string, rowIDs []int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.db")
	db, err := sql.Open("sqlite", journal)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(), "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	edited, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = edited.Close() }()
	for _, rowID := range rowIDs {
		if _, err = edited.ExecContext(t.Context(), "DELETE FROM activity WHERE rowid = ?", rowID); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *execScenarioFixture) portalCommand(t *testing.T, verb string, wantOK bool) {
	t.Helper()
	got := runExactl(t, f.binary, "portal", verb, execScenarioAlias, "--config", f.config, "-o", "json")
	if (got.code == exitOK) != wantOK {
		t.Fatalf("portal %s = %+v, want success %t", verb, got, wantOK)
	}
}

// retireInDaemon makes the running daemon write each row that can end the activation of the run.
func (f *execScenarioFixture) retireInDaemon(t *testing.T) {
	t.Helper()
	moved := f.repo + "-moved"
	if err := os.Rename(f.repo, moved); err != nil {
		t.Fatal(err)
	}
	f.portalCommand(t, "activate", false)
	if err := os.Rename(moved, f.repo); err != nil {
		t.Fatal(err)
	}
	f.portalCommand(t, "activate", true)
	f.portalCommand(t, "deactivate", true)
	f.portalCommand(t, "deactivate", true)
}

// The built daemon writes every row that the binding of a run needs.
func TestRunPortalBindingOfDaemonJournal(t *testing.T) {
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: execScenarioTwoStepPlanJSON(t),
		turns: []string{
			scenarioWriteTurn("src/a.txt", "step one"), scenarioCompleteTurn(),
			scenarioWriteTurn("src/b.txt", "step two"), scenarioCompleteTurn(),
		},
	})
	d := f.start(t)
	defer d.stop()
	f.activatePortal(t)
	f.createRequest(t, "Update two scoped files.")
	f.waitEvent(t, daemon.EventRequestPlanned, 0)
	f.digest = f.showPlan(t).PlanDigest
	f.approveWith(t, "approve-run-portal-1", f.digest)
	f.waitCommittedAndParked(t)

	rows := readDaemonActivityRows(t, f.journal)
	activated := scenarioRowsOfAction(rows, broker.EventPortalActivated)
	bound := scenarioRowsOfAction(rows, daemon.EventRequestPortalBound)
	ready := scenarioRowsOfAction(rows, daemon.EventDaemonReady)
	if len(activated) != 1 || len(bound) != 1 || len(ready) != 1 || activated[0].RowID >= bound[0].RowID {
		t.Fatalf("rows = %+v, %+v, %+v, want one activation before one submission", activated, bound, ready)
	}
	var instance struct {
		ID string `json:"instance_id"`
	}
	if err := json.Unmarshal([]byte(ready[0].Payload), &instance); err != nil || instance.ID == "" {
		t.Fatalf("ready row = %s, %v", ready[0].Payload, err)
	}
	if activated[0].Target == nil || *activated[0].Target != "portal/"+execScenarioAlias {
		t.Fatalf("activation target = %v", activated[0].Target)
	}
	t.Logf("activation row %d: %s", activated[0].RowID, activated[0].Payload)
	t.Logf("submission row %d: %s", bound[0].RowID, bound[0].Payload)
	want := l1.RunPortalBinding{
		Alias: execScenarioAlias, RepositoryID: "portal/" + execScenarioAlias, Generation: 1,
		InstanceID: instance.ID, TargetDigest: leaf.Digest(portalTargetDigest(f.repo)),
		PolicyRevision: broker.SoloPortalPolicy().ExpectedRevision,
	}
	if got := readRunPortal(t, f.journal); got != want {
		t.Fatalf("binding = %+v, want %+v", got, want)
	}

	f.retireInDaemon(t)
	d.stop()
	second := f.startSince(t, f.maxRowID(t))
	defer second.stop()
	f.portalCommand(t, "activate", true)
	f.portalCommand(t, "deactivate", true)
	second.stop()
	assertRetiringRows(t, f, activated[0].RowID, want)
}

// assertRetiringRows keeps one retiring row of the first daemon at a time, and then none. The rows of a
// normal stop, an unchanged deactivation and the second daemon remain in each copy.
func assertRetiringRows(t *testing.T, f *execScenarioFixture, after int64, want l1.RunPortalBinding) {
	t.Helper()
	var retiring []daemonActivityRow
	for _, row := range scenarioRowsAfter(readDaemonActivityRows(t, f.journal), after) {
		actions := broker.ActivationEndActions()
		if slices.Contains(actions[:], row.ActionType) && strings.Contains(row.Payload, want.InstanceID) &&
			!strings.Contains(row.Payload, `"outcome":"unchanged"`) {
			t.Logf("retiring row %d %s: %s", row.RowID, row.ActionType, row.Payload)
			retiring = append(retiring, row)
		}
	}
	if len(retiring) != 3 {
		t.Fatalf("retiring rows = %+v, want a failed activation, an activation and a deactivation", retiring)
	}
	without := func(keep int64) []int64 {
		var rowIDs []int64
		for _, row := range retiring {
			if row.RowID != keep {
				rowIDs = append(rowIDs, row.RowID)
			}
		}
		return rowIDs
	}
	if got := readRunPortal(t, journalWithout(t, f.journal, without(0))); got != want {
		t.Errorf("binding without a retiring row = %+v, want %+v", got, want)
	}
	want.Retired = true
	for _, row := range retiring {
		if got := readRunPortal(t, journalWithout(t, f.journal, without(row.RowID))); got != want {
			t.Errorf("binding with %s only = %+v, want %+v", row.ActionType, got, want)
		}
	}
}

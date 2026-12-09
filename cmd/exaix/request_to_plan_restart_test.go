//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestRestartedDaemonDoesNotReprocessRequest(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	created := d.createRequest(t, "Implement the login page with tests.", leaf.DefaultAgentRole)
	d.waitPlanned(t)
	viewBefore := d.planView(t, created.RequestID)
	attemptsBefore := countPlanAttempts(t, d)

	d.stop()

	restarted := startPlanDaemonAt(t, d.root)
	defer restarted.stop()
	if attempts := countPlanAttempts(t, restarted); attempts != attemptsBefore {
		t.Fatalf("restart started %d new attempts, want %d", attempts-attemptsBefore, attemptsBefore)
	}
	requestPath := filepath.Join(d.root, "Workspace", "Requests", created.RequestID+".md")
	touchRequestFile(t, requestPath)
	wait := runExactl(t, restarted.binary, "log", "wait", "--db", restarted.journal,
		"--event", daemon.EventRequestSkipped, "--since-rowid", "0", "--timeout", "15")
	if wait.code != wantOK {
		t.Fatalf("request.skipped wait = %+v", wait)
	}
	if attempts := countPlanAttempts(t, restarted); attempts != attemptsBefore {
		t.Fatalf("restart reprocessed the request: attempts = %d, want %d", attempts, attemptsBefore)
	}
	if viewAfter := restarted.planView(t, created.RequestID); viewAfter != viewBefore {
		t.Fatal("the plan view changed after the restart")
	}
}

func touchRequestFile(t *testing.T, path string) {
	t.Helper()
	now := time.Now().Add(time.Second)
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
}

func countPlanAttempts(t *testing.T, d planDaemon) int {
	t.Helper()
	count := 0
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType != daemon.EventAttemptStarted {
			continue
		}
		var payload struct {
			Task string `json:"task"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Task == daemon.AttemptTaskPlan {
			count++
		}
	}
	return count
}

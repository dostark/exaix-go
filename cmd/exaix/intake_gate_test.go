//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

func TestBuiltBinaryRealConfigHeuristicMode(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	const enabled = "[quality_gate]\nenabled = true\nmode = \"heuristic\""
	config := strings.Replace(planDaemonConfig(planTestImage), "[quality_gate]\nenabled = false", enabled, 1)
	d := startPlanDaemonConfig(t, shortTempDir(t), config)
	defer d.stop()
	held := d.createRequest(t, "Why?", leaf.DefaultAgentRole)
	wait := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", "request.clarification.requested", "--since-rowid", "0", "--timeout", "10")
	if wait.code != wantOK {
		t.Fatal(wait)
	}
	list := runExactl(t, d.binary, "log", "list", "--db", d.journal,
		"--filter", "request.clarification.requested", "-o", "json")
	if list.code != wantOK || !strings.Contains(list.stdout, "request.clarification.requested") ||
		!strings.Contains(list.stdout, held.RequestID) {
		t.Fatal(list)
	}
	if _, err := os.Stat(filepath.Join(d.root, ".exa", "runs", held.TraceID)); !os.IsNotExist(err) {
		t.Fatalf("held run exists: %v", err)
	}
	admitted := d.createRequest(t,
		"Update src/parser.go to parse JSON and verify that the API returns the expected result.",
		leaf.DefaultAgentRole)
	d.waitPlanned(t)
	assertStoredHeuristicAssessment(t, d, admitted.TraceID)
	var admissions int
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == "request.quality_gate.skipped" {
			t.Fatal(row)
		}
		if row.ActionType == daemon.EventFactoryIngressAdmitted {
			if row.TraceID != admitted.TraceID {
				t.Fatal(row)
			}
			admissions++
		}
	}
	if admissions != 1 {
		t.Fatalf("got %d admissions", admissions)
	}
}

func assertStoredHeuristicAssessment(t *testing.T, d planDaemon, traceID string) {
	t.Helper()
	var descriptor struct{ Digest string }
	path := filepath.Join(d.root, ".exa", "runs", traceID, "slots", "request", "quality")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	var quality struct {
		Score    int
		Metadata struct{ Mode, AssessedAt string }
	}
	body := readPlanObject(t, d, traceID, descriptor.Digest)
	if err = json.Unmarshal(body, &quality); err != nil || quality.Score < 70 ||
		quality.Metadata.Mode != "heuristic" || quality.Metadata.AssessedAt == "" {
		t.Fatalf("quality %+v: %v", quality, err)
	}
}

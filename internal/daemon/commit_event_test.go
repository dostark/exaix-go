package daemon_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
)

func TestGitCommitCreatedPayloadExact(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	treeOID, err := l0.TreeObjectOID(candidate)
	if err != nil {
		t.Fatal(err)
	}
	commit := l0.GitOID(strings.Repeat("c", hexLengthForFormat(format)))
	f.broker.commitFn = completedCommitBroker(t, commit, treeOID)
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	if _, err := f.exec.CommitAcceptedStep(
		t.Context(), planRunIDValue, 1, f.grant, outcome,
	); err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	rows := f.f.journal.rowsOf(daemon.EventGitCommitCreated)
	if len(rows) != 1 {
		t.Fatalf("git.commit.created rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.ActionType != "git.commit.created" || row.TraceID != planRunIDValue ||
		row.Actor != "system" || row.ID == "" || row.Target != nil {
		t.Fatalf("commit row envelope = %+v", row)
	}
	var body map[string]any
	if err := json.Unmarshal(row.Payload, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"run_id": planRunIDValue, "step": float64(1), "round": float64(1),
		"commit": string(commit), "tree": string(treeOID),
	}
	if len(body) != len(want) {
		t.Fatalf("payload fields = %v, want %v", body, want)
	}
	for key, value := range want {
		if body[key] != value {
			t.Fatalf("payload[%q] = %v, want %v", key, body[key], value)
		}
	}
	if strings.Contains(string(row.Payload), "/home/") || strings.Contains(string(row.Payload), "kept") {
		t.Fatalf("commit payload leaked host path or content: %s", row.Payload)
	}
}

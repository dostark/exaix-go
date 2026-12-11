package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const documentedJournal = ".exa/journal.db"

func TestLogQueryDocumentedCommands(t *testing.T) {
	t.Parallel()
	guide := string(queryFixtureBytes(t, "../../docs/tooling.md"))
	binary := buildBinary(t)
	dir := t.TempDir()
	path := filepath.Join(dir, filepath.FromSlash(documentedJournal))
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, queryFixtureBytes(t, copyJournal(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	const foreign = ".exa/foreign.db"
	mutateJournal(t, filepath.Join(dir, filepath.FromSlash(foreign)), "CREATE TABLE foreign_log (col TEXT)")
	checkDocumentedList(t, guide, binary, dir)
	checkDocumentedWait(t, guide, binary, dir, foreign)
}

func checkDocumentedList(t *testing.T, guide, binary, dir string) {
	t.Helper()
	table := runDocumentedJournalCommand(t, guide, binary, dir, "log list --db "+documentedJournal)
	assertListSuccess(t, table)
	if !strings.HasPrefix(table.stdout, "Timestamp") || !strings.Contains(table.stdout, "plan.approved") {
		t.Fatalf("documented table missed its fields: %q", table.stdout)
	}

	got := runDocumentedJournalCommand(t, guide, binary, dir, "log list --db="+documentedJournal+" --output=json")
	assertListSuccess(t, got)
	type row struct {
		Action string `json:"action_type"`
	}
	var rows []row
	if err := json.Unmarshal([]byte(got.stdout), &rows); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rows, func(item row) bool { return item.Action == "plan.approved" }) {
		t.Fatalf("documented JSON missed the approved action: %s", got.stdout)
	}
}

func checkDocumentedWait(t *testing.T, guide, binary, dir, foreign string) {
	t.Helper()
	tests := []struct {
		command string
		want    result
	}{
		{
			"log wait --db " + documentedJournal + " --event plan.approved --since-rowid 0",
			result{stdout: "Journal event present: plan.approved\n"},
		},
		{
			"log wait --db " + documentedJournal + " --event plan.approved --since-rowid 0 -o jsonl",
			result{stdout: "{\"type\":\"journal.event\",\"action_type\":\"plan.approved\"}\n"},
		},
		{
			"log wait --db " + documentedJournal + " --event example.absent --timeout 1",
			result{code: 124, stderr: "Timeout after 1s waiting for journal event: example.absent\n"},
		},
		{
			"log wait --db " + foreign + " --event plan.approved --timeout 1",
			result{code: 1, stderr: "journal store error: not_journal\n"},
		},
	}
	for _, tc := range tests {
		got := runDocumentedJournalCommand(t, guide, binary, dir, tc.command)
		assertWaitResult(t, got, tc.want)
	}
}

func runDocumentedJournalCommand(t *testing.T, guide, binary, dir, invocation string) result {
	t.Helper()
	line := "exactl " + invocation
	if !strings.Contains(guide, "\n"+line+"\n") {
		t.Fatalf("tooling guide is missing command %q", line)
	}
	cmd := exec.CommandContext(t.Context(), controllerBinary(binary), strings.Fields(line)[1:]...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	code := 0
	if err := cmd.Run(); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

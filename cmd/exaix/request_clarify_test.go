//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	clarifyAnswer   = "q1-1=Update src/parser.go to parse JSON and verify that the API returns the expected result."
	readmeRequestID = "request-1a2b3c4d"
)

func startHeuristicGateDaemon(t *testing.T) planDaemon {
	t.Helper()
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	const enabled = "[quality_gate]\nenabled = true\nmode = \"heuristic\""
	config := strings.Replace(planDaemonConfig(planTestImage), "[quality_gate]\nenabled = false", enabled, 1)
	return startPlanDaemonConfig(t, shortTempDir(t), config)
}

// holdRequest creates a vague request and waits for its hold.
func (d planDaemon) holdRequest(t *testing.T) requestCreateOutput {
	t.Helper()
	held := d.createRequest(t, "Why?", leaf.DefaultAgentRole)
	wait := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", l1.ActionRequestClarificationRequested, "--since-rowid", "0", "--timeout", "10")
	if wait.code != wantOK {
		t.Fatal(wait)
	}
	return held
}

// readmeClarifyArgs returns the arguments of the README listing and answer commands for one request ID.
func readmeClarifyArgs(t *testing.T, requestID string) (list, answer []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	const command = "exactl request clarify " + readmeRequestID
	for line := range strings.Lines(string(raw)) {
		rest, found := strings.CutPrefix(strings.TrimSpace(line), command)
		switch {
		case !found:
		case rest == "":
			list = []string{"request", "clarify", requestID}
		case strings.HasPrefix(rest, ` --answer "`) && strings.HasSuffix(rest, `"`):
			value := strings.TrimSuffix(strings.TrimPrefix(rest, ` --answer "`), `"`)
			answer = []string{"request", "clarify", requestID, "--answer", value}
		}
	}
	if list == nil || answer == nil {
		t.Fatal("README omits the request clarify examples")
	}
	return list, answer
}

func countRows(t *testing.T, d planDaemon, action string) int {
	t.Helper()
	count := 0
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == action {
			count++
		}
	}
	return count
}

func TestClarifyAdmitsAfterAnswer(t *testing.T) {
	d := startHeuristicGateDaemon(t)
	defer d.stop()
	held := d.holdRequest(t)
	requestPath := filepath.Join(d.root, "Workspace", "Requests", held.RequestID+".md")
	original, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	listArgs, answerArgs := readmeClarifyArgs(t, held.RequestID)
	assertListingWritesNothing(t, d, listArgs, requestPath, original)
	assertHostileIDsRefused(t, d)
	answer := runExactl(t, d.binary, append(answerArgs, "--config", d.config)...)
	if answer.code != wantOK || answer.stdout != "request "+held.RequestID+" answered round 1\n" {
		t.Fatal(answer)
	}
	d.waitPlanned(t)
	answered, err := os.ReadFile(requestPath)
	if err != nil || !bytes.HasPrefix(answered, original) ||
		!strings.Contains(string(answered), "\n## Clarification round 1\n\n- q1-1: Update src/parser.go") {
		t.Fatalf("answered file %q: %v", answered, err)
	}
	if countRows(t, d, daemon.EventFactoryIngressAdmitted) != 1 ||
		countRows(t, d, l1.ActionRequestClarificationAnswered) != 1 {
		t.Fatal("answered request was not admitted exactly once")
	}
	stale := runExactl(t, d.binary, "request", "clarify", held.RequestID, "--answer", clarifyAnswer,
		"--config", d.config)
	if stale.code != exitFailure || stale.stderr != "request error: stale_round\n" {
		t.Fatal(stale)
	}
}

func assertListingWritesNothing(t *testing.T, d planDaemon, listArgs []string, requestPath string, original []byte) {
	t.Helper()
	rows := len(readDaemonActivityRows(t, d.journal))
	list := runExactl(t, d.binary, append(listArgs, "--config", d.config)...)
	if list.code != wantOK || !strings.HasPrefix(list.stdout, "q1-1: ") {
		t.Fatal(list)
	}
	if after, err := os.ReadFile(requestPath); err != nil || !bytes.Equal(after, original) ||
		len(readDaemonActivityRows(t, d.journal)) != rows {
		t.Fatal("listing wrote the request file or a row")
	}
}

func assertHostileIDsRefused(t *testing.T, d planDaemon) {
	t.Helper()
	for _, hostile := range []string{"../x", "/tmp/x", `a\b`} {
		got := runExactl(t, d.binary, "request", "clarify", hostile, "--answer", clarifyAnswer, "--config", d.config)
		if got.code != exitFailure || got.stderr != "request error: request_id_invalid\n" ||
			strings.Contains(got.stdout+got.stderr, d.root) {
			t.Fatalf("hostile id %q: %+v", hostile, got)
		}
	}
}

func TestRequestFilesReplaceMapsChanged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	held := []byte("held\n")
	path := filepath.Join(dir, "request-12345678.md")
	if err = os.WriteFile(path, held, 0o600); err != nil {
		t.Fatal(err)
	}
	var files daemon.RequestFileReplacer = daemonRequestFiles{requestsRoot: root}
	sum := sha256.Sum256(held)
	digest := leaf.Digest(hex.EncodeToString(sum[:]))
	if err = files.ReplaceRequestFile(t.Context(), "request-12345678.md", []byte("new\n"),
		leaf.Digest(strings.Repeat("0", len(digest)))); !errors.Is(err, daemon.ErrRequestFileChanged) {
		t.Fatalf("changed digest error = %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, held) {
		t.Fatalf("refused replace wrote %q", got)
	}
	if err = files.ReplaceRequestFile(t.Context(), "request-12345678.md", []byte("new\n"), digest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "new\n" {
		t.Fatalf("replaced content %q", got)
	}
	if os.Geteuid() == 0 {
		return
	}
	if err = os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	sum = sha256.Sum256([]byte("new\n"))
	if err = files.ReplaceRequestFile(t.Context(), "request-12345678.md", []byte("newer\n"),
		leaf.Digest(hex.EncodeToString(sum[:]))); !errors.Is(err, daemon.ErrRequestWriteFailed) {
		t.Fatalf("write failure error = %v", err)
	}
}

func TestClarifyRaceDoesNotAdvanceRoundTwice(t *testing.T) {
	d := startHeuristicGateDaemon(t)
	defer d.stop()
	held := d.holdRequest(t)
	const racers = 2
	outputs := make([]result, racers)
	var group sync.WaitGroup
	for index := range racers {
		group.Go(func() {
			var stdout, stderr bytes.Buffer
			cmd := exec.CommandContext(t.Context(), controllerBinary(d.binary), "request", "clarify", held.RequestID,
				"--answer", clarifyAnswer, "--config", d.config)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			code := wantOK
			if exitErr, ok := errors.AsType[*exec.ExitError](cmd.Run()); ok {
				code = exitErr.ExitCode()
			}
			outputs[index] = result{code: code, stdout: stdout.String(), stderr: stderr.String()}
		})
	}
	group.Wait()
	var answered, stale int
	for _, out := range outputs {
		switch {
		case out.code == wantOK && out.stdout == "request "+held.RequestID+" answered round 1\n":
			answered++
		case out.code == exitFailure && out.stderr == "request error: stale_round\n":
			stale++
		default:
			t.Fatalf("racer output %+v", out)
		}
	}
	if answered != 1 || stale != 1 {
		t.Fatalf("answered %d, stale %d", answered, stale)
	}
	d.waitPlanned(t)
	for action, want := range map[string]int{
		l1.ActionRequestClarificationRequested: 1, l1.ActionRequestClarificationAnswered: 1,
		daemon.EventRequestClarificationRefused: 1, daemon.EventFactoryIngressAdmitted: 1,
		daemon.EventRequestPlanned: 1,
	} {
		if got := countRows(t, d, action); got != want {
			t.Fatalf("%s rows = %d, want %d", action, got, want)
		}
	}
}

//go:build linux

package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	parityConfig = "[react]\ntool_result_history_max_chars = 600\ntemperature = 0.3\nmax_tokens = 2048\n" +
		"[tools]\nmax_file_bytes = 2048\n"
	parityHistoryChars = 600
	paritySkill        = "Keep each old document."
	parityApproval     = "approve-cutover-1"
	parityRefusedRun   = restartRunB
	parityOutsideFile  = "outside/extra.txt"
	// The first run has the plan call and five turns. The refused run has the plan call and two turns.
	parityRunCalls  = 6
	parityCalls     = 9
	parityAttempts  = 3
	parityHeldCall  = parityCalls - 1
	parityLargeSize = 2049
	// This provider call is the first turn of the second step.
	parityChangesCall = 4
	parityMovedFile   = `docs/2026 "März"/moved.txt`
)

// parityReceipt is the evidence of one run of the cutover scenario.
type parityReceipt struct {
	Image                     string   `json:"image"`
	ExaixSHA256               string   `json:"exaix_sha256"`
	RunID                     string   `json:"run_id"`
	PlanDigest                string   `json:"plan_digest"`
	StepCommits               []string `json:"step_commits"`
	StepTrees                 []string `json:"step_trees"`
	AttemptIDs                []string `json:"attempt_ids"`
	State                     string   `json:"state"`
	JournalVerify             bool     `json:"journal_verify"`
	ScopeRefusalHeadUnchanged bool     `json:"scope_refusal_head_unchanged"`
}

// parityTurn is one model reply with its tool calls and the result line of each call in the next prompt.
type parityTurn struct {
	actions []scenarioPlanAction
	results []string
}

func parityAction(tool string, params ...string) scenarioPlanAction {
	action := scenarioPlanAction{Tool: tool, Params: map[string]string{}}
	for index := 0; index < len(params); index += 2 {
		action.Params[params[index]] = params[index+1]
	}
	return action
}

func parityOldDocument() string {
	return "the needle line\n" + strings.Repeat("0123456789", 100)
}

func parityBaseFiles() map[string]string {
	return map[string]string{
		"docs/old.txt": parityOldDocument(), "docs/drop.txt": "drop",
		"large.txt": strings.Repeat("x", parityLargeSize),
	}
}

// parityTurns returns the tool turns of the two steps. Together they use each of the ten tools.
func parityTurns() (reads, writes, changes parityTurn) {
	reads = parityTurn{
		actions: []scenarioPlanAction{
			parityAction("read_file", "path", "docs/old.txt"),
			parityAction("list_directory", "path", "docs"),
			parityAction("search_files", "path", "docs", "pattern", "*.txt"),
			parityAction("search_text", "path", "docs", "pattern", "needle"),
			// The file is one byte over tools.max_file_bytes.
			parityAction("read_file", "path", "large.txt"),
		},
		results: []string{
			// react.tool_result_history_max_chars cuts this line.
			("read_file result: " + `{"content":"the needle line\n` +
				strings.Repeat("0123456789", 100))[:parityHistoryChars-len("Tool ")] + "...",
			`list_directory result: {"entries":[{"name":"drop.txt","isDirectory":false},` +
				`{"name":"old.txt","isDirectory":false}]}`,
			`search_files result: {"files":["docs/drop.txt","docs/old.txt"]}`,
			`search_text result: [{"file":"docs/old.txt","line":1,"content":"the needle line"}]`,
			`read_file result: File: large.txt too large`,
		},
	}
	writes = parityTurn{
		actions: []scenarioPlanAction{
			parityAction("write_file", "path", "src/a.txt", "content", "step one"),
			parityAction("create_directory", "path", "src/made"),
			parityAction("copy_file", "source", "src/a.txt", "destination", "copy/a.txt"),
			// Git does not keep an empty directory, so this list shows the result of create_directory.
			parityAction("list_directory", "path", "src"),
		},
		results: []string{
			`write_file result: {"path":"src/a.txt"}`,
			`create_directory result: {"path":"src/made"}`,
			`copy_file result: {"source":"src/a.txt","destination":"copy/a.txt"}`,
			`list_directory result: {"entries":[{"name":"a.txt","isDirectory":false},` +
				`{"name":"made","isDirectory":true}]}`,
		},
	}
	changes = parityTurn{
		actions: []scenarioPlanAction{
			parityAction("patch_file", "path", "src/a.txt", "search", "one", "replace", "two"),
			parityAction("move_file", "from", "docs/old.txt", "to", parityMovedFile),
			parityAction("delete_file", "path", "docs/drop.txt"),
		},
		results: []string{
			`patch_file result: {"path":"src/a.txt"}`,
			`move_file result: {"from":"docs/old.txt","to":"docs/2026 \"März\"/moved.txt"}`,
			`delete_file result: {"path":"docs/drop.txt"}`,
		},
	}
	return reads, writes, changes
}

// parityCommitLogs returns the exact files of the two step commits.
func parityCommitLogs() []scenarioCommitLog {
	one := parityBaseFiles()
	one["src/a.txt"], one["copy/a.txt"] = "step one", "step one"
	two := maps.Clone(one)
	two["src/a.txt"], two[parityMovedFile] = "step two", two["docs/old.txt"]
	delete(two, "docs/old.txt")
	delete(two, "docs/drop.txt")
	return []scenarioCommitLog{
		{Step: 1, Title: execScenarioStep1Name, Files: one},
		{Step: 2, Title: execScenarioStep2Name, Files: two},
	}
}

func parityPlanJSON(t *testing.T) string {
	t.Helper()
	reads, writes, changes := parityTurns()
	return scenarioPlanJSON(t, scenarioPlanSpec{
		Title: execScenarioPlanTitle, Description: "Use each tool.",
		Steps: []scenarioStepSpec{
			{
				Step: 1, Title: execScenarioStep1Name, Description: "Read, write and copy",
				Actions: slices.Concat(reads.actions, writes.actions),
			},
			{Step: 2, Title: execScenarioStep2Name, Description: "Patch, move and delete", Actions: changes.actions},
		},
	})
}

// scenarioActionsTurn returns one model reply that calls the actions in order.
func scenarioActionsTurn(actions []scenarioPlanAction) string {
	var text strings.Builder
	text.WriteString("THOUGHT: do the approved actions\n```toml\n")
	for _, action := range actions {
		fmt.Fprintf(&text, "[[actions]]\ntool = %q\n[actions.params]\n", action.Tool)
		for _, name := range slices.Sorted(maps.Keys(action.Params)) {
			fmt.Fprintf(&text, "%s = %s\n", name, strconv.Quote(action.Params[name]))
		}
	}
	text.WriteString("```")
	return text.String()
}

// approvedActionsOf reads the approved actions of an execution prompt. Its result has only what the prompt shows.
func approvedActionsOf(prompt string) []scenarioPlanAction {
	_, section, _ := strings.Cut(prompt, "\nApproved Actions: ")
	section, _, _ = strings.Cut(section, "\n\n")
	var actions []scenarioPlanAction
	for _, line := range strings.Split(section, "\n")[1:] {
		name, raw, _ := strings.Cut(line, ": ")
		var value string
		if json.Unmarshal([]byte(raw), &value) != nil {
			continue // overwrite is not a string, and these actions do not set it.
		}
		if strings.HasSuffix(name, ". tool") {
			actions = append(actions, parityAction(value))
			continue
		}
		actions[len(actions)-1].Params[strings.TrimSpace(name)] = value
	}
	return actions
}

// changesFromPrompt answers the first turn of the second step only from the prompt of that turn. The step
// text does not name a path.
func changesFromPrompt(index int, body string) string {
	if index != parityChangesCall {
		return ""
	}
	var request struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(body), &request) != nil || len(request.Messages) == 0 {
		return ""
	}
	return scenarioChatReply(scenarioActionsTurn(approvedActionsOf(request.Messages[len(request.Messages)-1].Content)))
}

// holdProviderCall holds the reply of one provider call until release runs or the client is gone.
func holdProviderCall(index int) (before func(int, *http.Request) bool, entered, release chan struct{}) {
	entered, release = make(chan struct{}), make(chan struct{})
	return func(call int, r *http.Request) bool {
		if call != index {
			return false
		}
		close(entered)
		select {
		case <-release:
			return false
		case <-r.Context().Done():
			return true
		}
	}, entered, release
}

// TestExecutionFullParityCutoverScenario runs the cutover scenario with the fake Podman. The live test runs the
// same scenario with the Podman of the host.
func TestExecutionFullParityCutoverScenario(t *testing.T) {
	t.Parallel()
	_, receipt := runParityScenario(t, "", func(t *testing.T, f *execScenarioFixture) {
		t.Helper()
		// The fake worker writes the file after its agent ends.
		inject := filepath.Join(f.binDir, "inject-outside")
		if err := os.WriteFile(inject, []byte(parityOutsideFile), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("fake OCI scenario receipt: %s", receipt)
}

// runParityScenario approves a two-step plan that uses the ten tools, and approves it again after its two
// commits. Then it runs a second plan. The function plant adds a file outside the scope of that plan while its
// worker runs.
func runParityScenario(
	t *testing.T, image string, plant func(t *testing.T, f *execScenarioFixture),
) (f *execScenarioFixture, receipt string) {
	t.Helper()
	reads, writes, _ := parityTurns()
	before, entered, release := holdProviderCall(parityHeldCall)
	f = newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: parityPlanJSON(t), config: parityConfig, image: image,
		before: before, respond: changesFromPrompt,
		turns: []string{
			scenarioActionsTurn(reads.actions), scenarioActionsTurn(writes.actions), scenarioCompleteTurn(),
			"The reply comes from the prompt.", scenarioCompleteTurn(),
		},
		replies: []string{
			scenarioChatReply(surfaceAPlanReplyFromJSON(t, scenarioOneStepPlanJSON(t))),
			scenarioChatReply(scenarioWriteTurn("src/a.txt", "refused")), scenarioChatReply(scenarioCompleteTurn()),
		},
	})
	// The attempt directories go to a directory of this test, so a kept one does not stay on the host.
	f.attemptRoot = shortTempDir(t)
	f.env = append(f.env, "TMPDIR="+f.attemptRoot)
	if image != "" {
		t.Cleanup(func() { removeAttemptContainers(t, attemptDaemon{journal: f.journal}) })
	}
	f.commitBaseFiles(t, parityBaseFiles())
	f.addDefaultSkill(t, paritySkill)
	d := f.start(t)
	defer d.stop()
	f.activatePortal(t)
	approved := f.approveTwoSteps(t, parityApproval)
	assertParityRequests(t, f.server.recorded())
	f.assertSecondApproval(t, approved)

	f.approveRun(t, parityRefusedRun, "approve-refused-1", f.planRun(t, parityRefusedRun, execScenarioAlias))
	scenarioWaitSignal(t, entered, "the last turn of the refused run")
	started := scenarioStartedRows(t, f.rowsOf(t, parityRefusedRun))
	if len(started) != 1 {
		t.Fatalf("started rows of the refused run = %+v, want one", started)
	}
	plant(t, f)
	close(release)
	f.waitRunParked(t, parityRefusedRun, started[0].RowID)
	d.stop()

	rows := f.runRows(t)
	// The refused run comes after the second approval, so this also shows that the approval started no work.
	if last := rows[len(rows)-1]; last.ActionType != string(schemas.FactoryEventRunStateChanged) {
		t.Fatalf("last row of the parked run = %+v, want its park", last)
	}
	assertScenarioTwoStepRows(t, f, rows, approved, parityCommitLogs())
	f.assertParityScopeRefusal(t)
	if calls := len(f.server.recorded()); calls != parityCalls {
		t.Fatalf("provider calls = %d, want %d", calls, parityCalls)
	}
	receipt = f.parityReceipt(t, image)
	return f, receipt
}

// assertParityRequests checks the [react] values, the skill and each tool result in the provider requests.
func assertParityRequests(t *testing.T, bodies []string) {
	t.Helper()
	if len(bodies) != parityRunCalls {
		t.Fatalf("provider calls = %d, want the plan and five turns", len(bodies))
	}
	assertCriticalSkill(t, bodies, paritySkill)
	prompts := make([]string, len(bodies))
	for index, body := range bodies {
		var options scenarioRequestOptions
		options, prompts[index] = scenarioRequest(t, body)
		if want := (scenarioRequestOptions{Temperature: 0.3, MaxTokens: 2048}); index > 0 && options != want {
			t.Fatalf("options of request %d = %+v, want %+v", index, options, want)
		}
	}
	reads, writes, changes := parityTurns()
	used := map[string]bool{}
	for prompt, turn := range map[string]parityTurn{prompts[2]: reads, prompts[3]: writes, prompts[5]: changes} {
		for index, result := range turn.results {
			used[turn.actions[index].Tool] = true
			if !strings.Contains(prompt, "RESULT: Tool "+result+"\n\n") {
				t.Errorf("the next request has no result %q:\n%s", result, prompt)
			}
		}
	}
	assertApprovedActionsShown(t, prompts[1:parityChangesCall], slices.Concat(reads.actions, writes.actions))
	assertApprovedActionsShown(t, prompts[parityChangesCall:], changes.actions)
	for _, tool := range l0.CoreExecutionToolNames() {
		if !used[tool] {
			t.Errorf("no turn uses %s", tool)
		}
	}
}

// assertApprovedActionsShown requires each approved action with all its parameters in each prompt of a step.
func assertApprovedActionsShown(t *testing.T, prompts []string, approved []scenarioPlanAction) {
	t.Helper()
	for index, prompt := range prompts {
		if shown := approvedActionsOf(prompt); !reflect.DeepEqual(shown, approved) {
			t.Errorf("prompt %d of the step shows the actions %+v, want %+v", index+1, shown, approved)
		}
	}
}

// assertSecondApproval approves the parked run again. A repeat of the request gets the stored approval, and a
// new request refuses.
func (f *execScenarioFixture) assertSecondApproval(t *testing.T, first daemon.PlanResult) {
	t.Helper()
	repeat := f.approveWith(t, parityApproval, f.digest)
	want := first
	want.State, want.PortalGeneration = leaf.RunStateParked, repeat.PortalGeneration
	if repeat != want {
		t.Fatalf("repeated approval = %+v, want %+v", repeat, want)
	}
	again := runExactl(t, f.binary, "plan", "approve", string(execScenarioRunID), "--plan-digest", string(f.digest),
		"--request-id", "approve-cutover-2", "--config", f.config, "-o", "json")
	if again.code != exitPlanRefused || again.stdout != "" ||
		strings.TrimSpace(again.stderr) != daemon.PlanReasonStateConflict {
		t.Fatalf("new approval of the parked run = %+v, want %s", again, daemon.PlanReasonStateConflict)
	}
}

// assertParityScopeRefusal checks that the planted file quarantined the attempt and that Git did not change.
func (f *execScenarioFixture) assertParityScopeRefusal(t *testing.T) {
	t.Helper()
	rows := f.rowsOf(t, parityRefusedRun)
	held := scenarioRowsOfAction(rows, daemon.EventExecutionStepQuarantined)
	if len(held) != 1 || len(scenarioCommitRows(t, rows)) != 0 {
		t.Fatalf("rows of the refused run = %+v, want one quarantine and no commit", rows)
	}
	var payload struct {
		Reason string   `json:"reason"`
		Paths  []string `json:"paths"`
	}
	if err := json.Unmarshal([]byte(held[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Reason != "out_of_scope_change" || !slices.Equal(payload.Paths, []string{parityOutsideFile}) {
		t.Fatalf("quarantine payload = %+v", payload)
	}
	assertRunStateParkedOnce(t, rows)
	if head := testGitOutput(t, f.repo, "rev-parse", "HEAD"); head != f.head {
		t.Fatalf("HEAD = %s, want %s", head, f.head)
	}
	ref := "refs/heads/factory/" + string(parityRefusedRun)
	if refs := testGitOutput(t, f.repo, "for-each-ref", ref); refs != "" {
		t.Fatalf("the refused run has the ref %s", refs)
	}
}

// parityReceipt returns the receipt. Its caller already checked the commits, the journal and the refusal.
func (f *execScenarioFixture) parityReceipt(t *testing.T, image string) string {
	t.Helper()
	binary, err := os.ReadFile(f.binary)
	if err != nil {
		t.Fatal(err)
	}
	receipt := parityReceipt{
		Image: cmp.Or(image, execScenarioImage), ExaixSHA256: sha256Hex(binary), RunID: string(execScenarioRunID),
		PlanDigest: string(f.digest), State: string(leaf.RunStateParked), JournalVerify: true,
		ScopeRefusalHeadUnchanged: true,
	}
	for _, commit := range scenarioCommitRows(t, f.runRows(t)) {
		receipt.StepCommits = append(receipt.StepCommits, commit.Commit)
		receipt.StepTrees = append(receipt.StepTrees, commit.Tree)
	}
	for _, row := range scenarioStartedRows(t, readDaemonActivityRows(t, f.journal)) {
		receipt.AttemptIDs = append(receipt.AttemptIDs, row.AttemptID)
	}
	if len(receipt.AttemptIDs) != parityAttempts {
		t.Fatalf("attempts = %v, want one for each step and the refused one", receipt.AttemptIDs)
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

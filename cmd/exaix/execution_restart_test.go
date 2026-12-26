//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	restartRunB       = leaf.RunID("33333333-4444-4555-8666-777777777777")
	restartRunC       = leaf.RunID("44444444-5555-4666-8777-888888888888")
	restartOtherAlias = "lib"

	restartReasonInactive   = "portal_inactive"
	restartReasonRepository = "portal_repository_mismatch"

	gitRefMovedTimeout = 30 * time.Second
)

// blockProviderCall holds the provider call with the index until its client is gone. The returned channel
// closes when the call arrives.
func blockProviderCall(index int) (before func(int, *http.Request) bool, entered chan struct{}) {
	entered = make(chan struct{})
	return func(call int, r *http.Request) bool {
		if call != index {
			return false
		}
		close(entered)
		<-r.Context().Done()
		return true
	}, entered
}

// The provider calls that a two-step run can block in. The plan is call 0, and each step has two calls.
const (
	providerCallStepOne = 1
	providerCallStepTwo = 3
)

// newInterruptedScenario returns a two-step run that blocks in the provider call. The run repeats the turn of
// that call after a restart.
func newInterruptedScenario(t *testing.T, call int) (f *execScenarioFixture, entered <-chan struct{}) {
	t.Helper()
	before, entered := blockProviderCall(call)
	turns := scenarioTwoStepTurns()
	return newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: execScenarioTwoStepPlanJSON(t),
		turns: slices.Insert(turns, call-1, turns[call-1]), before: before,
	}), entered
}

// killInterrupted starts the daemon, approves the run and kills the daemon in the blocked provider call.
func (f *execScenarioFixture) killInterrupted(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	d := f.start(t)
	defer d.stop()
	f.activatePortal(t)
	f.approveRun(t, execScenarioRunID, "approve-interrupted", f.planRun(t, execScenarioRunID, execScenarioAlias))
	scenarioWaitSignal(t, entered, "the interrupted provider call")
	d.kill(t)
}

func scenarioTwoStepTurns() []string {
	return []string{
		scenarioWriteTurn("src/a.txt", "step one"), scenarioCompleteTurn(),
		scenarioWriteTurn("src/b.txt", "step two"), scenarioCompleteTurn(),
	}
}

// planRun plans one more request and returns the digest of its plan.
func (f *execScenarioFixture) planRun(t *testing.T, runID leaf.RunID, alias string) leaf.Digest {
	t.Helper()
	f.createRequestFor(t, runID, alias, "Update two scoped files.")
	f.waitRun(t, runID, daemon.EventRequestPlanned, 0)
	return f.showPlanOf(t, runID).PlanDigest
}

// waitRun waits for the first row of the action that the run writes after the row ID.
func (f *execScenarioFixture) waitRun(
	t *testing.T, runID leaf.RunID, action string, sinceRowID int64,
) daemonActivityRow {
	t.Helper()
	for deadline := time.Now().Add(execScenarioTimeout); time.Now().Before(deadline); {
		f.waitEvent(t, action, sinceRowID)
		for _, row := range scenarioRowsOfAction(
			scenarioRowsAfter(readDaemonActivityRows(t, f.journal), sinceRowID), action) {
			if row.TraceID == string(runID) {
				return row
			}
			sinceRowID = row.RowID
		}
	}
	t.Fatalf("run %s wrote no %s row", runID, action)
	return daemonActivityRow{}
}

func (f *execScenarioFixture) clearFakeOCILogs(t *testing.T) {
	t.Helper()
	for _, name := range []string{fakeWorkerRuns, "rm-runs"} {
		if err := os.Remove(filepath.Join(f.binDir, name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// waitPortalWait waits for the next waiting row of the run and requires that the run only waits.
func (f *execScenarioFixture) waitPortalWait(
	t *testing.T, runID leaf.RunID, sinceRowID int64, reason string,
) daemonActivityRow {
	t.Helper()
	row := f.waitRun(t, runID, daemon.EventExecutionPortalWaiting, sinceRowID)
	var payload struct {
		RunID  string `json:"run_id"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.RunID != string(runID) || payload.Reason != reason {
		t.Fatalf("waiting payload = %s, want run %s and %s", row.Payload, runID, reason)
	}
	if shown := f.showPlanOf(t, runID); shown.State != leaf.RunStateExecuting {
		t.Fatalf("state of the waiting run = %q, want executing", shown.State)
	}
	for _, after := range scenarioRowsAfter(f.rowsOf(t, runID), sinceRowID) {
		work := strings.HasPrefix(after.ActionType, "execution.") || strings.HasPrefix(after.ActionType, "git.") ||
			strings.HasPrefix(after.ActionType, "factory.")
		if work && after.ActionType != daemon.EventExecutionPortalWaiting {
			t.Fatalf("the waiting run wrote %s: %s", after.ActionType, after.Payload)
		}
	}
	return row
}

// waitRunParked waits for the next state change of an executing run, which is its park.
func (f *execScenarioFixture) waitRunParked(t *testing.T, runID leaf.RunID, sinceRowID int64) {
	t.Helper()
	f.waitRun(t, runID, string(schemas.FactoryEventRunStateChanged), sinceRowID)
}

// restartWaiting starts the daemon again and waits until it is ready and each run waits for its portal. It
// returns the last row ID before the start.
func (f *execScenarioFixture) restartWaiting(
	t *testing.T, runIDs ...leaf.RunID,
) (d attemptDaemon, prevRowID int64) {
	t.Helper()
	prevRowID = f.maxRowID(t)
	d = f.startSince(t, prevRowID)
	t.Cleanup(d.stop)
	for _, runID := range runIDs {
		f.waitPortalWait(t, runID, prevRowID, restartReasonInactive)
	}
	return d, prevRowID
}

func assertRunStateParkedOnce(t *testing.T, rows []daemonActivityRow) {
	t.Helper()
	states, _ := scenarioRunStateRows(t, rows)
	if !slices.Equal(states, []leaf.RunState{
		leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval,
		leaf.RunStateExecuting, leaf.RunStateParked,
	}) {
		t.Fatalf("run states = %v, want one park", states)
	}
}

// assertRunFinished requires that the run resumed once under the generation and made its two commits in repo.
func (f *execScenarioFixture) assertRunFinished(
	t *testing.T, runID leaf.RunID, repo, head string, waits int, generation uint64,
) []scenarioCommitRow {
	t.Helper()
	rows := f.rowsOf(t, runID)
	assertRunStateParkedOnce(t, rows)
	commits := scenarioCommitRows(t, rows)
	if len(commits) != 2 || commits[0].Step != 1 || commits[1].Step != 2 {
		t.Fatalf("commit rows of %s = %+v, want steps 1 and 2", runID, commits)
	}
	ref := "refs/heads/factory/" + string(runID)
	want := commits[1].Commit + "\n" + commits[0].Commit
	if got := testGitOutput(t, repo, "rev-list", head+".."+ref); got != want {
		t.Fatalf("commits on %s = %q, want %q", ref, got, want)
	}
	for file, content := range map[string]string{"src/a.txt": "step one", "src/b.txt": "step two"} {
		if got := testGitOutput(t, repo, "show", ref+":"+file); got != content {
			t.Fatalf("%s = %q, want %q", file, got, content)
		}
	}
	for action, count := range map[string]int{
		daemon.EventExecutionPortalWaiting:         waits,
		daemon.EventExecutionPortalRebound:         1,
		daemon.EventExecutionSchedulerResume:       1,
		string(schemas.FactoryEventEffectIntended): 2,
	} {
		if found := scenarioRowsOfAction(rows, action); len(found) != count {
			t.Fatalf("%s rows of %s = %+v, want %d", action, runID, found, count)
		}
	}
	rebound := scenarioReboundState(t, rows)
	if rebound.RunID != runID || rebound.PortalGeneration != generation ||
		rebound.InstanceID == "" || rebound.InstanceID == rebound.PreviousInstanceID {
		t.Fatalf("rebound state = %+v, want generation %d of a new instance", rebound, generation)
	}
	return commits
}

func scenarioReboundState(t *testing.T, rows []daemonActivityRow) daemon.PortalReboundState {
	t.Helper()
	rebounds := scenarioRowsOfAction(rows, daemon.EventExecutionPortalRebound)
	if len(rebounds) != 1 {
		t.Fatalf("rebound rows = %+v, want one", rebounds)
	}
	state, err := daemon.DecodePortalReboundState([]byte(rebounds[0].Payload), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("rebound row: %v", err)
	}
	return state
}

func (f *execScenarioFixture) assertIntentGeneration(
	t *testing.T, runID leaf.RunID, step int, generation uint64,
) {
	t.Helper()
	effectID, err := l1.EffectID(runID, step, 1)
	if err != nil {
		t.Fatal(err)
	}
	intent, err := schemas.DecodeEffectIntent(f.readEffectSlot(t, runID, effectID), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	want := schemas.EffectPrecondition{
		Name: "portal_generation", Value: strconv.FormatUint(generation, 10),
	}
	if !slices.Contains(intent.Preconditions, want) {
		t.Fatalf("step %d preconditions = %+v, want generation %d", step, intent.Preconditions, generation)
	}
}

// The owner activates the portal only after the restarted daemon is ready and the run waits.
func TestExecutionRestartWaitsForActivation(t *testing.T) {
	t.Parallel()
	t.Run("graceful stop", func(t *testing.T) {
		t.Parallel()
		runRestartWaitsForActivation(t, false)
	})
	t.Run("kill", func(t *testing.T) {
		t.Parallel()
		runRestartWaitsForActivation(t, true)
	})
}

func runRestartWaitsForActivation(t *testing.T, kill bool) {
	t.Helper()
	f, entered := newInterruptedScenario(t, providerCallStepTwo)
	first := f.start(t)
	defer first.stop()
	setup := prepareRestartScenario(t, f, entered)
	resumeReason := "executing_run" // an ordered stop ends the attempt, so no container is stale
	if kill {
		first.kill(t)
		resumeReason = "stale_attempt_reclaimed"
	} else {
		first.stop()
	}
	f.clearFakeOCILogs(t)

	restarted, prevRowID := f.restartWaiting(t, execScenarioRunID)
	listed := runExactl(t, f.binary, "log", "list", "--db", f.journal,
		"--filter", daemon.EventExecutionPortalWaiting)
	if listed.code != exitOK || strings.Count(listed.stdout, daemon.EventExecutionPortalWaiting) != 1 {
		t.Fatalf("log list of waiting rows = %+v, want one", listed)
	}
	f.activatePortal(t)
	assertRestartResumeRow(t, f, prevRowID, resumeReason)
	finalCommits := waitRestartCompletion(t, f, setup.firstCommit)
	restarted.stop()

	assertRestartOutcome(t, f, setup, finalCommits, prevRowID)
	if kill {
		assertRestartReclaimFiles(t, f, setup.staleAttemptID)
	}
	f.assertRunFinished(t, execScenarioRunID, f.repo, f.head, 1, 1)
	assertPortalWaitDocs(t, f.runRows(t))
	records := scenarioLogRecords(restarted.logs.String(), daemon.RecordExecutionPortalWaiting)
	if len(records) != 1 || records[0]["level"] != "WARN" || records[0]["reason"] != restartReasonInactive ||
		records[0]["portal"] != execScenarioAlias || records[0]["run_id"] != string(execScenarioRunID) {
		t.Fatalf("waiting log records = %v, want one warning", records)
	}
}

// assertPortalWaitDocs compares the documented payload keys with the rows of a restarted run.
func assertPortalWaitDocs(t *testing.T, rows []daemonActivityRow) {
	t.Helper()
	section := docSection(t, "docs/factory-model.md", "### Execution journal rows")
	for _, action := range []string{
		daemon.EventExecutionPortalWaiting, daemon.EventExecutionPortalRebound, daemon.EventExecutionSchedulerResume,
	} {
		assertPlanDocNames(t, action, jsonMemberNames(t, scenarioRowsOfAction(rows, action)[0].Payload),
			strings.Split(strings.ReplaceAll(planDocCell(t, section, "Action", action, 1), "`", ""), ", "))
	}
}

// installRefMovedGit puts a Git beside the test binary that stops after a successful update-ref. It returns
// the FIFO that reports the moved ref and the function that lets later updates pass.
func installRefMovedGit(t *testing.T, binDir string) (signal *os.File, release func()) {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up host git: %v", err)
	}
	if gitPath, err = filepath.EvalSymlinks(gitPath); err != nil {
		t.Fatal(err)
	}
	fifo, block := filepath.Join(binDir, "ref-moved"), filepath.Join(binDir, "block-ref-moved")
	if err = syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if signal, err = os.OpenFile(fifo, os.O_RDWR, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signal.Close() })
	if err = os.WriteFile(block, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\ncase \" $* \" in\n*\" update-ref \"*)\n"+
		"\t%[1]q \"$@\" || exit $?\n"+
		"\tif [ -f %[2]q ]; then printf 'moved\\n' > %[3]q; exec sleep 60; fi\n"+
		"\texit 0 ;;\nesac\nexec %[1]q \"$@\"\n", gitPath, block, fifo)
	if err = os.WriteFile(filepath.Join(binDir, "git"), []byte(script), fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	return signal, func() {
		if removeErr := os.Remove(block); removeErr != nil {
			t.Fatal(removeErr)
		}
	}
}

// The daemon dies after Git moved the ref and before it journaled the outcome of the effect.
func TestExecutionRestartSettlesMovedRef(t *testing.T) {
	t.Parallel()
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: execScenarioTwoStepPlanJSON(t), turns: scenarioTwoStepTurns(),
	})
	signal, release := installRefMovedGit(t, f.binDir)
	first := f.start(t)
	defer first.stop()
	f.activatePortal(t)
	f.approveRun(t, execScenarioRunID, "approve-moved-1", f.planRun(t, execScenarioRunID, execScenarioAlias))
	if line, err := readReclaimSignal(signal, gitRefMovedTimeout); err != nil || line != "moved\n" {
		t.Fatalf("moved ref signal = %q, %v", line, err)
	}
	first.kill(t)
	release()
	ref := "refs/heads/factory/" + string(execScenarioRunID)
	moved := testGitOutput(t, f.repo, "rev-parse", ref)
	before := f.runRows(t)
	if intents := scenarioRowsOfAction(before, string(schemas.FactoryEventEffectIntended)); len(intents) != 1 ||
		len(scenarioRowsOfAction(before, string(schemas.FactoryEventEffectFinished))) != 0 ||
		len(scenarioCommitRows(t, before)) != 0 {
		t.Fatalf("rows before the restart = %+v, want one open effect", before)
	}

	restarted, prevRowID := f.restartWaiting(t, execScenarioRunID)
	f.activatePortal(t)
	f.waitRunParked(t, execScenarioRunID, prevRowID)
	restarted.stop()

	commits := f.assertRunFinished(t, execScenarioRunID, f.repo, f.head, 1, 1)
	if commits[0].Commit != moved {
		t.Fatalf("recorded commit = %s, want the moved ref %s", commits[0].Commit, moved)
	}
	rows := f.runRows(t)
	started := scenarioStartedRows(t, rows)
	if len(started) != 2 || started[0].Step != 1 || started[1].Step != 2 || started[1].BaseCommit != moved {
		t.Fatalf("started rows = %+v, want one attempt for each step and step 2 on %s", started, moved)
	}
	scenarioAssertParked(t, f, rows)
	scenarioLogVerifyOK(t, f)
}

// After the restart the owner activates the two portals in the reverse order, so each run gets the number
// that the other run had.
func TestExecutionRestartWithTwoPortals(t *testing.T) {
	t.Parallel()
	otherRepo := initExecScenarioGitRepo(t)
	runTestGit(t, otherRepo, "commit", "--allow-empty", "-m", "other project")
	otherHead := testGitOutput(t, otherRepo, "rev-parse", "HEAD")
	before, entered := blockProviderCall(4)
	turns := scenarioTwoStepTurns()
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: execScenarioTwoStepPlanJSON(t), plans: 2, before: before,
		otherRepo: otherRepo,
		// The first run stops in step 2. The other run then does both steps before the first run repeats step 2.
		turns: slices.Concat(turns[:3], turns, turns[2:]),
	})
	first := f.start(t)
	defer first.stop()
	f.activateAlias(t, execScenarioAlias)
	f.activateAlias(t, restartOtherAlias)
	digest := f.planRun(t, execScenarioRunID, execScenarioAlias)
	otherDigest := f.planRun(t, restartRunB, restartOtherAlias)
	f.approveRun(t, execScenarioRunID, "approve-two-1", digest)
	scenarioWaitSignal(t, entered, "step 2 of the first run")
	if shown := f.approveRun(t, restartRunB, "approve-two-2", otherDigest); shown.State != leaf.RunStateExecuting {
		t.Fatalf("other run = %+v, want executing", shown)
	}
	first.kill(t)

	restarted, prevRowID := f.restartWaiting(t, execScenarioRunID, restartRunB)
	f.activateAlias(t, restartOtherAlias)
	f.waitRunParked(t, restartRunB, prevRowID)
	if shown := f.showPlan(t); shown.State != leaf.RunStateExecuting {
		t.Fatalf("first run = %q while its portal is inactive, want executing", shown.State)
	}
	f.activateAlias(t, execScenarioAlias)
	f.waitRunParked(t, execScenarioRunID, prevRowID)
	restarted.stop()

	f.assertRunFinished(t, execScenarioRunID, f.repo, f.head, 1, 2)
	f.assertRunFinished(t, restartRunB, otherRepo, otherHead, 1, 1)
	f.assertIntentGeneration(t, execScenarioRunID, 1, 1)
	f.assertIntentGeneration(t, execScenarioRunID, 2, 2)
	f.assertIntentGeneration(t, restartRunB, 1, 1)
	for repo, runID := range map[string]leaf.RunID{f.repo: execScenarioRunID, otherRepo: restartRunB} {
		refs := testGitOutput(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/factory/")
		if refs != "refs/heads/factory/"+string(runID) {
			t.Fatalf("factory refs of %s = %q, want only its run", repo, refs)
		}
	}
	scenarioLogVerifyOK(t, f)
}

// The owner activates the portal while another repository is at the path of the portal.
func TestExecutionRestartRefusesOtherRepository(t *testing.T) {
	t.Parallel()
	t.Run("unrelated repository", func(t *testing.T) {
		t.Parallel()
		// Step 1 has no commit yet, so only the exported base identifies the repository.
		runRestartRefusesOtherRepository(t, providerCallStepOne, func(t *testing.T, _ string) string {
			t.Helper()
			other := initExecScenarioGitRepo(t)
			runTestGit(t, other, "commit", "--amend", "-m", "unrelated history")
			return other
		})
	})
	t.Run("clone without the factory branch", func(t *testing.T) {
		t.Parallel()
		runRestartRefusesOtherRepository(t, providerCallStepTwo, func(t *testing.T, original string) string {
			t.Helper()
			other := filepath.Join(t.TempDir(), "clone")
			runTestGit(t, original, "clone", "--quiet", "--single-branch", "--branch", "main", original, other)
			return other
		})
	})
}

func runRestartRefusesOtherRepository(
	t *testing.T, call int, newOther func(t *testing.T, original string) string,
) {
	t.Helper()
	f, entered := newInterruptedScenario(t, call)
	f.killInterrupted(t, entered)
	swap := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	original := f.repo + ".original"
	swap(f.repo, original)
	swap(newOther(t, original), f.repo)
	content := treeDigest(t, f.repo)

	restarted, prevRowID := f.restartWaiting(t, execScenarioRunID)
	prevRowID = f.waitRun(t, execScenarioRunID, daemon.EventExecutionPortalWaiting, prevRowID).RowID
	f.activatePortal(t)
	prevRowID = f.waitPortalWait(t, execScenarioRunID, prevRowID, restartReasonRepository).RowID
	if after := treeDigest(t, f.repo); !maps.Equal(after, content) {
		t.Fatalf("the other repository changed: %v, want %v", after, content)
	}
	swap(f.repo, f.repo+".other")
	swap(original, f.repo)
	f.activatePortal(t)
	f.waitRunParked(t, execScenarioRunID, prevRowID)
	restarted.stop()

	if after := treeDigest(t, f.repo+".other"); !maps.Equal(after, content) {
		t.Fatalf("the other repository changed after the resume: %v, want %v", after, content)
	}
	f.assertRunFinished(t, execScenarioRunID, f.repo, f.head, 2, 2)
	f.assertIntentGeneration(t, execScenarioRunID, 2, 2)
	scenarioAssertParked(t, f, f.runRows(t))
	scenarioLogVerifyOK(t, f)
}

func TestExecutionRestartTwiceWhileWaiting(t *testing.T) {
	t.Parallel()
	f, entered := newInterruptedScenario(t, providerCallStepTwo)
	f.killInterrupted(t, entered)

	second, _ := f.restartWaiting(t, execScenarioRunID)
	second.stop()
	last, prevRowID := f.restartWaiting(t, execScenarioRunID)
	f.assertPlanShowRefusesChangedConfig(t, last, prevRowID)
	f.activatePortal(t)
	f.waitRunParked(t, execScenarioRunID, prevRowID)
	last.stop()

	f.assertRunFinished(t, execScenarioRunID, f.repo, f.head, 2, 1)
	scenarioAssertParked(t, f, f.runRows(t))
	scenarioLogVerifyOK(t, f)
}

// assertPlanShowRefusesChangedConfig reloads a configuration with one more comment. The run still waits, but
// plan show no longer accepts its approval.
func (f *execScenarioFixture) assertPlanShowRefusesChangedConfig(
	t *testing.T, d attemptDaemon, sinceRowID int64,
) {
	t.Helper()
	raw, err := os.ReadFile(f.config)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(f.config, append(raw, "\n# edited while the run waits\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = d.proc.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	f.waitEvent(t, daemon.EventConfigReloadApplied, sinceRowID)
	got := runExactl(t, f.binary, "plan", "show", string(execScenarioRunID), "--config", f.config)
	if got.code != 4 || !strings.Contains(got.stderr, daemon.PlanReasonApprovalBindingMissing) {
		t.Fatalf("plan show after a configuration edit = %+v, want exit 4 and %s",
			got, daemon.PlanReasonApprovalBindingMissing)
	}
}

// removePlanSlot deletes the stored plan of a run, as damage to the run directory does.
func (f *execScenarioFixture) removePlanSlot(t *testing.T, runID leaf.RunID) {
	t.Helper()
	slot := filepath.Join(f.root, planTestRuntime, "runs", string(runID), "slots", l1.RunSlotPlan, daemon.PlanSlotItem)
	if err := os.Remove(slot); err != nil {
		t.Fatal(err)
	}
}

// One run has no plan, and one has an effect slot that does not decode. The third run is healthy.
func TestDaemonStartsWithDamagedRun(t *testing.T) {
	t.Parallel()
	before, entered := blockProviderCall(3)
	turns := scenarioTwoStepTurns()
	f := newExecFullScenarioFixture(t, execFullScenarioOptions{
		format: l0.GitObjectFormatSHA1, planJSON: execScenarioTwoStepPlanJSON(t), plans: 3,
		turns: slices.Concat(turns[:1], turns), before: before,
	})
	first := f.start(t)
	defer first.stop()
	f.activatePortal(t)
	runIDs := []leaf.RunID{execScenarioRunID, restartRunB, restartRunC}
	digests := make([]leaf.Digest, len(runIDs))
	for index, runID := range runIDs {
		digests[index] = f.planRun(t, runID, execScenarioAlias)
	}
	for index, runID := range runIDs {
		approved := f.approveRun(t, runID, "approve-damaged-"+strconv.Itoa(index), digests[index])
		if approved.State != leaf.RunStateExecuting {
			t.Fatalf("approval of %s = %+v, want executing", runID, approved)
		}
		if index == 0 {
			scenarioWaitSignal(t, entered, "step 1 of the first run")
		}
	}
	first.kill(t)
	f.removePlanSlot(t, execScenarioRunID)
	effectID, err := l1.EffectID(restartRunB, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		publishRunSlot(t, runs, restartRunB, l1.RunSlotEffect, string(effectID), []byte("{"))
	})

	parks := map[string]string{}
	for start := range 2 {
		d, prevRowID := f.restartWaiting(t, restartRunC)
		if start == 1 {
			f.activatePortal(t)
			f.waitRunParked(t, restartRunC, prevRowID)
		}
		status := runExactl(t, f.binary, "daemon", "status", "--config", f.config, "-o", "json")
		if snap := decodeStatusJSON(t, status.stdout); snap.Status != "running" {
			t.Fatalf("status after start %d = %+v, want running", start+1, status)
		}
		d.stop()
		for _, record := range scenarioLogRecords(d.logs.String(), daemon.RecordRunParked) {
			parks[fmt.Sprintf("start %d, %v", start+1, record["run_id"])] = fmt.Sprint(record["reason"])
		}
	}
	want := map[string]string{
		"start 1, " + string(execScenarioRunID): "approval_binding_missing",
		"start 1, " + string(restartRunB):       "effect_reconciliation_required",
		"start 2, " + string(restartRunC):       "verification_unported",
	}
	if !maps.Equal(parks, want) {
		t.Fatalf("parks = %v, want %v", parks, want)
	}
	assertRunStateParkedOnce(t, f.rowsOf(t, execScenarioRunID))
	assertRunStateParkedOnce(t, f.rowsOf(t, restartRunB))
	f.assertRunFinished(t, restartRunC, f.repo, f.head, 2, 1)
	scenarioLogVerifyOK(t, f)
}

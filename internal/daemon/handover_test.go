package daemon_test

import (
	"context"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type scriptedHarnessDriver struct {
	calls    []harnesspkg.ExecuteRequest
	workDirs []string
	fn       func(call int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error)
}

func (d *scriptedHarnessDriver) Execute(
	_ context.Context, req harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	idx := len(d.calls)
	d.calls = append(d.calls, req)
	d.workDirs = append(d.workDirs, req.WorkDir)
	return d.fn(idx, req)
}

func testQuotaHarnessManifest(id string) schemas.HarnessManifest {
	return schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             id,
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportACP,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         id + "-bin",
		PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
		QuotaSignals: schemas.HarnessQuotaSignals{
			JSONErrorTypes:    []string{"quota_exceeded"},
			StderrFooterRegex: []string{`(?i)5-hour quota exceeded`},
		},
		MemoryBridge: schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:  schemas.HarnessBillingModeSubscription,
	}
}

func runStateSequence(f *executorFixture) []leaf.RunState {
	events := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	out := make([]leaf.RunState, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.RunState.Value)
	}
	return out
}

func TestStepExecutorHarnessHandoverAToBPreservesWorktree(t *testing.T) {
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			cfg.Delegates.Enabled = true
		}
	})
	setValidHarnessBaseExport(f)

	manifestA := testQuotaHarnessManifest("harness-a")
	manifestB := testQuotaHarnessManifest("harness-b")

	const partialFile = "partial.txt"
	const partialContent = "work-from-harness-a\n"

	worktreeFiles := map[string]map[string]string{}
	var harnessBSawPartial bool
	driver := &scriptedHarnessDriver{
		fn: func(call int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			if worktreeFiles[req.WorkDir] == nil {
				worktreeFiles[req.WorkDir] = map[string]string{}
			}
			switch call {
			case 0:
				// Harness A writes a partial edit into the worktree then hits a structured ACP quota wall.
				worktreeFiles[req.WorkDir][partialFile] = partialContent
				return harnesspkg.ExecuteResult{
					AttemptID:       req.AttemptID,
					HarnessID:       req.Manifest.ID,
					Transport:       req.Manifest.Transport,
					ACPErrorCode:    -32000,
					ACPErrorMessage: "quota_exceeded: 5-hour window exhausted",
					Changes:         []l0.TreeChange{{Path: partialFile, Op: l0.TreeChangeCreate}},
					Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
				}, nil
			case 1:
				// Harness B runs on the exact same worktree and must see Harness A's partial edit.
				if worktreeFiles[req.WorkDir][partialFile] == partialContent {
					harnessBSawPartial = true
				}
				return harnesspkg.ExecuteResult{
					AttemptID: req.AttemptID,
					HarnessID: req.Manifest.ID,
					Transport: req.Manifest.Transport,
					ExitCode:  0,
					Changes:   []l0.TreeChange{{Path: partialFile, Op: l0.TreeChangeCreate}},
					Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
				}, nil
			default:
				t.Fatalf("unexpected harness call %d", call)
				return harnesspkg.ExecuteResult{}, nil
			}
		},
	}

	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	f.cfg.HarnessFallbacks = []schemas.HarnessManifest{manifestB}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	statesBefore := len(runStateSequence(f))
	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if outcome.Quarantined {
		t.Fatalf("expected clean completion after handover, got %+v", outcome)
	}
	assertHandoverAToBOutcome(t, f, driver, statesBefore, harnessBSawPartial, partialFile)
}

func assertHandoverAToBOutcome(
	t *testing.T,
	f *executorFixture,
	driver *scriptedHarnessDriver,
	statesBefore int,
	harnessBSawPartial bool,
	partialFile string,
) {
	t.Helper()
	if len(driver.calls) != 2 {
		t.Fatalf("driver calls = %d, want 2 (A -> B)", len(driver.calls))
	}
	if driver.calls[0].Manifest.ID != "harness-a" || driver.calls[1].Manifest.ID != "harness-b" {
		t.Fatalf("harnesses = [%s, %s], want [harness-a, harness-b]",
			driver.calls[0].Manifest.ID, driver.calls[1].Manifest.ID)
	}
	if driver.workDirs[0] != driver.workDirs[1] {
		t.Fatalf("workDirs differ across handover: %q vs %q", driver.workDirs[0], driver.workDirs[1])
	}
	if !harnessBSawPartial {
		t.Fatalf("expected Harness B to observe Harness A's partial worktree edit")
	}

	statesAfter := runStateSequence(f)[statesBefore:]
	wantStates := []leaf.RunState{leaf.RunStateHandover, leaf.RunStateExecuting}
	if !slices.Equal(statesAfter, wantStates) {
		t.Fatalf("run state transitions = %v, want %v", statesAfter, wantStates)
	}

	dir, err := f.cfg.Runs(planRunIDValue)
	if err != nil {
		t.Fatalf("Runs: %v", err)
	}
	pkt, err := dir.ReadHandoverPacket(t.Context(), 1)
	if err != nil {
		t.Fatalf("ReadHandoverPacket(1): %v", err)
	}
	if pkt.FromHarness != "harness-a" || pkt.ToHarness != "harness-b" || pkt.FailoverCount != 1 {
		t.Fatalf("persisted packet = %+v", pkt)
	}
	if !slices.Equal(pkt.WorkspaceSnapshot.DirtyFiles, []string{partialFile}) {
		t.Fatalf("DirtyFiles = %v, want [%s]", pkt.WorkspaceSnapshot.DirtyFiles, partialFile)
	}
	assertHandoverAuditRecords(t, f)
}

func assertHandoverAuditRecords(t *testing.T, f *executorFixture) {
	t.Helper()
	for _, ev := range []string{
		daemon.EventHarnessQuotaDetected,
		daemon.EventHandoverPacketWritten,
		daemon.EventHandoverEntered,
	} {
		if recs := f.f.records(ev); len(recs) != 1 {
			t.Fatalf("%s records = %d, want 1", ev, len(recs))
		}
	}
}

func TestStepExecutorHarnessHandoverExhaustedHopsParks(t *testing.T) {
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			cfg.Delegates.Enabled = true
		}
	})
	setValidHarnessBaseExport(f)

	manifestA := testQuotaHarnessManifest("harness-a")
	manifestB := testQuotaHarnessManifest("harness-b")
	manifestC := testQuotaHarnessManifest("harness-c")
	manifestD := testQuotaHarnessManifest("harness-d")

	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID:       req.AttemptID,
				HarnessID:       req.Manifest.ID,
				Transport:       req.Manifest.Transport,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded",
				Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		},
	}

	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	f.cfg.HarnessFallbacks = []schemas.HarnessManifest{manifestB, manifestC, manifestD}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	statesBefore := len(runStateSequence(f))
	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	// Primary (A) + 2 failover hops (B, C) = 3 total executions; D must never run.
	if len(driver.calls) != 3 {
		t.Fatalf("driver calls = %d, want 3 (A, B, C)", len(driver.calls))
	}
	if outcome.RefusalReason != harnesspkg.FailoverReasonHopsExhausted {
		t.Fatalf("RefusalReason = %q, want %q", outcome.RefusalReason, harnesspkg.FailoverReasonHopsExhausted)
	}

	statesAfter := runStateSequence(f)[statesBefore:]
	wantStates := []leaf.RunState{
		leaf.RunStateHandover, leaf.RunStateExecuting,
		leaf.RunStateHandover, leaf.RunStateExecuting,
		leaf.RunStateHandover, leaf.RunStateParked,
	}
	if !slices.Equal(statesAfter, wantStates) {
		t.Fatalf("run state transitions = %v, want %v", statesAfter, wantStates)
	}
	records := f.f.records(daemon.RecordRunParked)
	if len(records) != 1 || records[0]["reason"] != harnesspkg.FailoverReasonHopsExhausted {
		t.Fatalf("park records = %v, want one %q", records, harnesspkg.FailoverReasonHopsExhausted)
	}
}

func TestStepExecutorHarnessSSELeakNeverTriggersHandover(t *testing.T) {
	f := newExecutorFixture(t)
	setValidHarnessBaseExport(f)

	manifestA := testQuotaHarnessManifest("harness-a")
	manifestB := testQuotaHarnessManifest("harness-b")

	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID:       req.AttemptID,
				HarnessID:       req.Manifest.ID,
				Transport:       req.Manifest.Transport,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded",
				LeakAborted:     true,
				LeakReason:      "delta_split_secret",
			}, nil
		},
	}

	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	f.cfg.HarnessFallbacks = []schemas.HarnessManifest{manifestB}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	statesBefore := len(runStateSequence(f))
	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if len(driver.calls) != 1 {
		t.Fatalf("driver calls = %d, want 1 (no handover on SSE leak)", len(driver.calls))
	}
	if outcome.RefusalReason != "sse_secret_aborted" {
		t.Fatalf("RefusalReason = %q, want sse_secret_aborted", outcome.RefusalReason)
	}
	statesAfter := runStateSequence(f)[statesBefore:]
	wantStates := []leaf.RunState{leaf.RunStateParked}
	if !slices.Equal(statesAfter, wantStates) {
		t.Fatalf("run state transitions = %v, want %v", statesAfter, wantStates)
	}
	if recs := f.f.records(daemon.EventHandoverEntered); len(recs) != 0 {
		t.Fatalf("EventHandoverEntered must not fire on SSE leak abort, got %d", len(recs))
	}
}

func TestStepExecutorHarnessStdoutHTTP429DoesNotHandover(t *testing.T) {
	f := newExecutorFixture(t)
	setValidHarnessBaseExport(f)

	manifestA := testQuotaHarnessManifest("harness-a")
	manifestB := testQuotaHarnessManifest("harness-b")

	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID: req.AttemptID,
				HarnessID: req.Manifest.ID,
				Transport: req.Manifest.Transport,
				ExitCode:  1,
				Stdout:    "FAIL TestRateLimit: HTTP 429 rate limit exceeded\nquota_exceeded\n",
				Stderr:    "exit status 1",
				Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		},
	}

	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	f.cfg.HarnessFallbacks = []schemas.HarnessManifest{manifestB}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	statesBefore := len(runStateSequence(f))
	_, err = exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if len(driver.calls) != 1 {
		t.Fatalf("driver calls = %d, want 1 (stdout HTTP 429 must not trigger handover)", len(driver.calls))
	}
	statesAfter := runStateSequence(f)[statesBefore:]
	if slices.Contains(statesAfter, leaf.RunStateHandover) {
		t.Fatalf("stdout HTTP 429 must not enter Handover state: %v", statesAfter)
	}
}

func TestStepExecutorHarnessHandoverNoFallbackParks(t *testing.T) {
	f := newExecutorFixture(t)
	setValidHarnessBaseExport(f)

	manifestA := testQuotaHarnessManifest("harness-a")
	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID: req.AttemptID,
				HarnessID: req.Manifest.ID,
				Transport: req.Manifest.Transport,
				ExitCode:  1,
				Stderr:    "fatal: 5-hour quota exceeded",
				Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		},
	}

	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	statesBefore := len(runStateSequence(f))
	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if len(driver.calls) != 1 {
		t.Fatalf("driver calls = %d, want 1", len(driver.calls))
	}
	if outcome.RefusalReason != harnesspkg.FailoverReasonNoFallback {
		t.Fatalf("RefusalReason = %q, want %q", outcome.RefusalReason, harnesspkg.FailoverReasonNoFallback)
	}
	statesAfter := runStateSequence(f)[statesBefore:]
	wantStates := []leaf.RunState{leaf.RunStateHandover, leaf.RunStateParked}
	if !slices.Equal(statesAfter, wantStates) {
		t.Fatalf("run state transitions = %v, want %v", statesAfter, wantStates)
	}
}

func newQuotaHandoverFixture(
	t *testing.T, driver daemon.HarnessDriver,
) (*executorFixture, daemon.StepExecutor) {
	t.Helper()
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			cfg.Delegates.Enabled = true
		}
	})
	setValidHarnessBaseExport(f)
	manifestA := testQuotaHarnessManifest("harness-a")
	manifestB := testQuotaHarnessManifest("harness-b")
	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	f.cfg.HarnessFallbacks = []schemas.HarnessManifest{manifestB}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	return f, exec
}

func TestFixStepExecutorHarnessOutOfScopeAndMarkerNeverHandover(t *testing.T) {
	t.Run("out-of-scope edit plus quota signal quarantines without handover", testOutOfScopeQuotaQuarantines)
	t.Run("candidate marker plus quota signal fails closed without handover", testCandidateMarkerQuotaFailsClosed)
}

func testOutOfScopeQuotaQuarantines(t *testing.T) {
	outsideChange := l0.TreeChange{Path: "secret/outside.txt", Op: l0.TreeChangeCreate}
	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID:       req.AttemptID,
				HarnessID:       req.Manifest.ID,
				Transport:       req.Manifest.Transport,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded",
				Quarantined:     true,
				RefusalReason:   "out_of_scope_change",
				Source:          "delegate",
				Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
				Changes:         []l0.TreeChange{outsideChange},
				ScopeDecision:   l0.ScopeDecision{Outside: []l0.TreeChange{outsideChange}},
			}, nil
		},
	}

	f, exec := newQuotaHandoverFixture(t, driver)
	statesBefore := len(runStateSequence(f))
	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if len(driver.calls) != 1 {
		t.Fatalf("driver calls = %d, want 1 (must not hand over out-of-scope worktree)", len(driver.calls))
	}
	if !outcome.Quarantined || outcome.RefusalReason != "out_of_scope_change" {
		t.Fatalf("outcome = %+v, want quarantined out_of_scope_change", outcome)
	}
	if slices.Contains(runStateSequence(f)[statesBefore:], leaf.RunStateHandover) {
		t.Fatalf("out-of-scope worktree must never enter Handover state")
	}
	if recs := f.f.records(daemon.EventHandoverEntered); len(recs) != 0 {
		t.Fatalf("EventHandoverEntered = %d, want 0", len(recs))
	}
}

func testCandidateMarkerQuotaFailsClosed(t *testing.T) {
	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID:       req.AttemptID,
				HarnessID:       req.Manifest.ID,
				Transport:       req.Manifest.Transport,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded",
				Candidate: l0.TreeManifest{
					ObjectFormat: l0.GitObjectFormatSHA1,
					Entries: []l0.TreeEntry{{
						Path:   "HEAD",
						Kind:   l0.TreeEntryKindFile,
						Mode:   0o100644,
						GitOID: "1111111111111111111111111111111111111111",
					}},
				},
			}, nil
		},
	}

	f, exec := newQuotaHandoverFixture(t, driver)
	statesBefore := len(runStateSequence(f))
	if _, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if len(driver.calls) != 1 {
		t.Fatalf("driver calls = %d, want 1 (must not hand over candidate marker)", len(driver.calls))
	}
	if slices.Contains(runStateSequence(f)[statesBefore:], leaf.RunStateHandover) {
		t.Fatalf("candidate marker must never enter Handover state")
	}
	records := f.f.records(daemon.RecordRunParked)
	if len(records) != 1 || records[0]["reason"] != "unsupported_tree_entry" {
		t.Fatalf("park records = %v, want unsupported_tree_entry", records)
	}
}

func TestFixStepExecutorMultiStepHandoverSeqAndErrorWorkspaceRelease(t *testing.T) {
	t.Run("second handover in new ExecuteStep writes handover-v2.json", testMultiStepHandoverSeqV2)
	t.Run("handover persistence error releases workspace", testHandoverErrorReleasesWorkspace)
}

func testMultiStepHandoverSeqV2(t *testing.T) {
	driver := &scriptedHarnessDriver{
		fn: func(call int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			if call == 0 {
				return harnesspkg.ExecuteResult{
					AttemptID:       req.AttemptID,
					HarnessID:       req.Manifest.ID,
					Transport:       req.Manifest.Transport,
					ACPErrorCode:    -32000,
					ACPErrorMessage: "quota_exceeded",
					Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
				}, nil
			}
			return harnesspkg.ExecuteResult{
				AttemptID: req.AttemptID,
				HarnessID: req.Manifest.ID,
				Transport: req.Manifest.Transport,
				ExitCode:  0,
				Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		},
	}

	f, exec := newQuotaHandoverFixture(t, driver)
	dir, err := f.cfg.Runs(planRunIDValue)
	if err != nil {
		t.Fatalf("Runs: %v", err)
	}
	priorRaw, err := schemas.EncodeHandoverPacket(schemas.HandoverPacket{
		SchemaVersion:    schemas.HandoverPacketSchemaVersion,
		RunID:            string(planRunIDValue),
		HandoverSeq:      1,
		FailoverCount:    1,
		TriedHarnesses:   []string{"harness-a"},
		Trigger:          schemas.HandoverTriggerQuotaExceeded,
		FromHarness:      "harness-a",
		ToHarness:        "harness-b",
		Tier:             "coder",
		SensitivityTaint: schemas.HandoverTaintNone,
		Goal:             "prior step handover",
	})
	if err != nil {
		t.Fatalf("EncodeHandoverPacket: %v", err)
	}
	if _, writeErr := dir.WriteHandoverPacket(t.Context(), 1, priorRaw); writeErr != nil {
		t.Fatalf("WriteHandoverPacket(1): %v", writeErr)
	}

	if _, execErr := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); execErr != nil {
		t.Fatalf("ExecuteStep: %v", execErr)
	}
	pkt2, err := dir.ReadHandoverPacket(t.Context(), 2)
	if err != nil {
		t.Fatalf("ReadHandoverPacket(2): %v", err)
	}
	if pkt2.HandoverSeq != 2 || pkt2.FromHarness != "harness-a" || pkt2.ToHarness != "harness-b" {
		t.Fatalf("handover-v2.json = %+v", pkt2)
	}
}

func testHandoverErrorReleasesWorkspace(t *testing.T) {
	driver := &scriptedHarnessDriver{
		fn: func(_ int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			return harnesspkg.ExecuteResult{
				AttemptID:       req.AttemptID,
				HarnessID:       req.Manifest.ID,
				Transport:       req.Manifest.Transport,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded",
				Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		},
	}

	f, exec := newQuotaHandoverFixture(t, driver)
	f.f.store.failWrite = func(name string) error {
		const suffix = "handover-v1.json"
		if len(name) >= len(suffix) && name[len(name)-len(suffix):] == suffix {
			return context.DeadlineExceeded
		}
		return nil
	}

	if _, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err == nil {
		t.Fatalf("expected error when handover packet write fails")
	}
	ws := f.h.workspaces.last(t)
	if !slices.Equal(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want [false]", ws.released)
	}
}

func TestFixStepExecutorHandoverHeterogeneousStripPrunesBaseManifest(t *testing.T) {
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			cfg.Delegates.Enabled = true
		}
	})
	f.broker.exportFn = func(
		_ context.Context, _ broker.PortalRef, base l0.GitOID, _ broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		return l0.BaseExport{
			Commit:       base,
			TreeOID:      executorBaseTree,
			ObjectFormat: l0.GitObjectFormatSHA1,
			Manifest: l0.TreeManifest{
				ObjectFormat: l0.GitObjectFormatSHA1,
				Entries: []l0.TreeEntry{
					{
						Path:   ".custom-a/config.json",
						Kind:   l0.TreeEntryKindFile,
						Mode:   0o100644,
						GitOID: "1111111111111111111111111111111111111111",
					},
					{
						Path:   "README.md",
						Kind:   l0.TreeEntryKindFile,
						Mode:   0o100644,
						GitOID: "2222222222222222222222222222222222222222",
					},
				},
			},
		}, nil
	}

	manifestA := testQuotaHarnessManifest("harness-a")
	manifestA.StripRepoPaths = []string{".custom-a"}
	manifestB := testQuotaHarnessManifest("harness-b")

	driver := &scriptedHarnessDriver{
		fn: func(call int, req harnesspkg.ExecuteRequest) (harnesspkg.ExecuteResult, error) {
			if call == 0 {
				return harnesspkg.ExecuteResult{
					AttemptID:       req.AttemptID,
					HarnessID:       req.Manifest.ID,
					Transport:       req.Manifest.Transport,
					ACPErrorCode:    -32000,
					ACPErrorMessage: "quota_exceeded",
					StrippedPaths:   []string{".custom-a"},
					Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
				}, nil
			}
			return harnesspkg.ExecuteResult{
				AttemptID: req.AttemptID,
				HarnessID: req.Manifest.ID,
				Transport: req.Manifest.Transport,
				ExitCode:  0,
				Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			}, nil
		},
	}

	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = &manifestA
	f.cfg.HarnessFallbacks = []schemas.HarnessManifest{manifestB}
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if outcome.Quarantined {
		t.Fatalf("expected clean completion after heterogeneous handover, got %+v", outcome)
	}
	if len(driver.calls) != 2 {
		t.Fatalf("driver calls = %d, want 2", len(driver.calls))
	}
	hop2Entries := driver.calls[1].BaseManifest.Entries
	if len(hop2Entries) != 1 || hop2Entries[0].Path != "README.md" {
		t.Fatalf("hop 2 BaseManifest entries = %+v, want only [README.md] after pruning .custom-a", hop2Entries)
	}
}

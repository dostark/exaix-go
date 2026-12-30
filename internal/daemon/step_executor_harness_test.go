package daemon_test

import (
	"context"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fakeStepHarnessDriver struct {
	calls  int
	last   harnesspkg.ExecuteRequest
	result harnesspkg.ExecuteResult
	err    error
}

func (f *fakeStepHarnessDriver) Execute(
	_ context.Context, req harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	f.calls++
	f.last = req
	return f.result, f.err
}

func testDaemonHarnessManifest() *schemas.HarnessManifest {
	return &schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "fake-daemon-harness",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportACP,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         "fake-cli",
		PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}
}

func TestStepExecutorHarnessDispatchCompleted(t *testing.T) {
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			cfg.Delegates.Enabled = true
		}
	})
	manifest := testDaemonHarnessManifest()
	driver := &fakeStepHarnessDriver{
		result: harnesspkg.ExecuteResult{
			AttemptID: "attempt-1",
			HarnessID: manifest.ID,
			Transport: manifest.Transport,
			ExitCode:  0,
			Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
		},
	}
	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = manifest
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if driver.calls != 1 {
		t.Fatalf("driver calls = %d, want 1", driver.calls)
	}
	if !driver.last.Delegates.Enabled {
		t.Fatalf("expected Delegates.Enabled=true propagated to harness driver")
	}
	if outcome.Quarantined {
		t.Fatalf("expected non-quarantined outcome, got %+v", outcome)
	}
}

func TestStepExecutorHarnessOutOfScopeQuarantine(t *testing.T) {
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			cfg.Delegates.Enabled = true
		}
	})
	manifest := testDaemonHarnessManifest()
	outsideChange := l0.TreeChange{Path: "secret/outside.txt", Op: l0.TreeChangeCreate}
	driver := &fakeStepHarnessDriver{
		result: harnesspkg.ExecuteResult{
			AttemptID:     "attempt-2",
			HarnessID:     manifest.ID,
			Transport:     manifest.Transport,
			ExitCode:      0,
			Quarantined:   true,
			RefusalReason: "out_of_scope_change",
			Source:        "delegate",
			Candidate:     l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			Changes:       []l0.TreeChange{outsideChange},
			ScopeDecision: l0.ScopeDecision{Outside: []l0.TreeChange{outsideChange}},
		},
	}
	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = manifest
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if !outcome.Quarantined || outcome.RefusalReason != "out_of_scope_change" {
		t.Fatalf("outcome = %+v, want quarantined out_of_scope_change", outcome)
	}
}

func TestStepExecutorHarnessSSELeakParkNoRetry(t *testing.T) {
	f := newExecutorFixture(t)
	manifest := testDaemonHarnessManifest()
	driver := &fakeStepHarnessDriver{
		result: harnesspkg.ExecuteResult{
			AttemptID:   "attempt-3",
			HarnessID:   manifest.ID,
			Transport:   manifest.Transport,
			LeakAborted: true,
			LeakReason:  "delta_split_secret",
		},
	}
	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = manifest
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if driver.calls != 1 {
		t.Fatalf("driver calls = %d, want 1 (no retry or handover on SSE leak)", driver.calls)
	}
	if !outcome.Quarantined || outcome.RefusalReason != "sse_secret_aborted" {
		t.Fatalf("outcome = %+v, want quarantined sse_secret_aborted", outcome)
	}
	events := f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) == 0 || events[len(events)-1].RunState.Value != leaf.RunStateParked {
		t.Fatalf("expected run parked state event after SSE secret abort, got %d events", len(events))
	}
	records := f.f.records(daemon.RecordRunParked)
	if len(records) != 1 || records[0]["reason"] != "sse_secret_aborted" {
		t.Fatalf("park records = %v, want one sse_secret_aborted", records)
	}
}

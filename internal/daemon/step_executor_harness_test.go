package daemon_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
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

func TestFixStepExecutorHarnessSSELeakReleasesWorkspace(t *testing.T) {
	f := newExecutorFixture(t)
	manifest := testDaemonHarnessManifest()
	driver := &fakeStepHarnessDriver{
		result: harnesspkg.ExecuteResult{
			AttemptID:   "attempt-leak-release",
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
	if outcome.Held {
		t.Fatalf("expected Held=false after SSE leak abort workspace release")
	}
	ws := f.h.workspaces.last(t)
	if !reflect.DeepEqual(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want [false]", ws.released)
	}
}

func setValidHarnessBaseExport(f *executorFixture) {
	f.broker.exportFn = func(
		_ context.Context, _ broker.PortalRef, base l0.GitOID, _ broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		return l0.BaseExport{
			Commit:       base,
			TreeOID:      executorBaseTree,
			ObjectFormat: l0.GitObjectFormatSHA1,
			Manifest:     l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
		}, nil
	}
}

func assertHarnessStepParked(t *testing.T, res harnesspkg.ExecuteResult, wantReason string) {
	t.Helper()
	f := newExecutorFixture(t)
	setValidHarnessBaseExport(f)
	f.cfg.HarnessDriver = &fakeStepHarnessDriver{result: res}
	f.cfg.HarnessManifest = testDaemonHarnessManifest()
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	outcome, err := exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if outcome.Workspace != nil {
		t.Fatalf("expected failed outcome with nil workspace, got %+v", outcome)
	}
	ws := f.h.workspaces.last(t)
	if !reflect.DeepEqual(ws.released, []bool{false}) {
		t.Fatalf("workspace releases = %v, want [false]", ws.released)
	}
	records := f.f.records(daemon.RecordRunParked)
	if len(records) != 1 || records[0]["reason"] != wantReason {
		t.Fatalf("park records = %v, want %q", records, wantReason)
	}
}

func TestFixStepExecutorHarnessRejectsNonZeroExitAndACPError(t *testing.T) {
	cases := []struct {
		name string
		res  harnesspkg.ExecuteResult
	}{
		{
			name: "non-zero exit code",
			res: harnesspkg.ExecuteResult{
				AttemptID: "attempt-exit-1",
				ExitCode:  1,
				Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			},
		},
		{
			name: "non-zero ACP error code",
			res: harnesspkg.ExecuteResult{
				AttemptID:       "attempt-acp-err",
				ExitCode:        0,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "internal error",
				Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			},
		},
		{
			name: "zero ACP error code with message",
			res: harnesspkg.ExecuteResult{
				AttemptID:       "attempt-acp-zero-code-err",
				ExitCode:        0,
				ACPErrorCode:    0,
				ACPErrorMessage: "zero-code error",
				Candidate:       l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertHarnessStepParked(t, tc.res, daemon.AttemptReasonAttemptFailed)
		})
	}
}

func TestFixStepExecutorHarnessTypedErrDelegatesDisabled(t *testing.T) {
	f := newExecutorFixture(t)
	f.cfg.HarnessDriver = &fakeStepHarnessDriver{
		err: fmt.Errorf("mode B refused: %w", harnesspkg.ErrDelegatesDisabled),
	}
	f.cfg.HarnessManifest = testDaemonHarnessManifest()
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	_, err = exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	records := f.f.records(daemon.RecordRunParked)
	if len(records) != 1 || records[0]["reason"] != "delegates_disabled" {
		t.Fatalf("park records = %v, want delegates_disabled", records)
	}
}

func TestFixStepExecutorHarnessEnforcesMarkersIgnoredMovesAndTreeOID(t *testing.T) {
	t.Run("rejects bare repo candidate marker", func(t *testing.T) {
		assertHarnessStepParked(t, harnesspkg.ExecuteResult{
			AttemptID: "attempt-git-marker",
			ExitCode:  0,
			Candidate: l0.TreeManifest{
				ObjectFormat: l0.GitObjectFormatSHA1,
				Entries: []l0.TreeEntry{
					{
						Path:   "HEAD",
						Kind:   l0.TreeEntryKindFile,
						Mode:   0o100644,
						GitOID: "1111111111111111111111111111111111111111",
					},
				},
			},
		}, "unsupported_tree_entry")
	})

	t.Run("rejects IgnoredMoves", func(t *testing.T) {
		assertHarnessStepParked(t, harnesspkg.ExecuteResult{
			AttemptID: "attempt-ignored-move",
			ExitCode:  0,
			Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
			ScopeDecision: l0.ScopeDecision{
				IgnoredMoves: []string{"build/moved.txt"},
			},
		}, "move_destination_ignored")
	})

	t.Run("rejects invalid TreeObjectOID", func(t *testing.T) {
		// With ignored link a/link1 -> b/c/d present, c/link2 stays inside the tree;
		// once WithoutIgnored drops a/link1, c/link2 escapes the tree and TreeObjectOID fails.
		assertHarnessStepParked(t, harnesspkg.ExecuteResult{
			AttemptID: "attempt-bad-tree",
			ExitCode:  0,
			Candidate: l0.TreeManifest{
				ObjectFormat: l0.GitObjectFormatSHA1,
				Entries: []l0.TreeEntry{
					{
						Path:   "a/link1",
						Kind:   l0.TreeEntryKindSymlink,
						Mode:   0o120000,
						GitOID: "1111111111111111111111111111111111111111",
						SHA256: leaf.Digest(strings.Repeat("a", 64)),
						Target: "b/c/d",
					},
					{
						Path:   "c/link2",
						Kind:   l0.TreeEntryKindSymlink,
						Mode:   0o120000,
						GitOID: "2222222222222222222222222222222222222222",
						SHA256: leaf.Digest(strings.Repeat("b", 64)),
						Target: "../a/link1/../../../escape",
					},
				},
			},
			ScopeDecision: l0.ScopeDecision{
				IgnoredDropped: []string{"a/link1"},
			},
		}, "unsupported_tree_entry")
	})
}

func TestFixStepExecutorHarnessPropagatesSensitivityTaint(t *testing.T) {
	f := newExecutorFixture(t, func(opts *executorOptions) {
		opts.config = func(cfg *schemas.Config) {
			if len(cfg.Portals) > 0 {
				cfg.Portals[0].Security = schemas.Set(schemas.PortalSecurityConfig{
					Mode: leaf.SecurityModeHybrid,
				})
			}
		}
	})
	setValidHarnessBaseExport(f)
	driver := &fakeStepHarnessDriver{
		result: harnesspkg.ExecuteResult{
			AttemptID: "attempt-taint",
			ExitCode:  0,
			Candidate: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1},
		},
	}
	f.cfg.HarnessDriver = driver
	f.cfg.HarnessManifest = testDaemonHarnessManifest()
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	_, err = exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if driver.last.SensitivityTaint != schemas.HandoverTaintLocalOnly {
		t.Fatalf("SensitivityTaint = %q, want %q", driver.last.SensitivityTaint, schemas.HandoverTaintLocalOnly)
	}
}

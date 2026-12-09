package daemon_test

import (
	"context"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const portalPlanningRequest = "---\ntrace_id: run-1\nagent_role: coder\nportal: docs\n---\n\nReview the docs.\n"

type refusalPortal struct {
	found   bool
	live    bool
	readErr error
	listErr error
}

func (p refusalPortal) PortalBinding(
	context.Context, leaf.Digest, string,
) (daemon.PortalBinding, bool, error) {
	return daemon.PortalBinding{}, p.found, p.readErr
}

func (p refusalPortal) BindingLive(context.Context, daemon.PortalBinding) bool {
	return p.live
}

func (p refusalPortal) BuildListing(context.Context, daemon.PortalBinding) ([]string, error) {
	return nil, p.listErr
}

func TestPortalRefusalCannotContinueAfterCommit(t *testing.T) {
	cases := []struct {
		name   string
		source *refusalPortal
		state  leaf.RunState
	}{
		{name: "unavailable", state: leaf.RunStateParked},
		{name: "missing", source: &refusalPortal{}, state: leaf.RunStateParked},
		{name: "stale", source: &refusalPortal{found: true}, state: leaf.RunStateParked},
		{
			name: "unreadable", source: &refusalPortal{readErr: errors.New("unavailable")},
			state: leaf.RunStateFailed,
		},
		{
			name: "listing denied", source: &refusalPortal{found: true, live: true, listErr: errors.New("denied")},
			state: leaf.RunStateFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				cfg.Files = requestFiles{raw: portalPlanningRequest}
				if tc.source != nil {
					cfg.Bindings = tc.source
					cfg.BindingChecker = tc.source
					cfg.PortalContext = tc.source
				}
			}, completedReply(validPlanReply))
			err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest))
			if got := h.attempts.count(); got != 0 {
				t.Fatalf("planning calls after refusal = %d, want 0", got)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := lastRunState(t, h.journal); got != tc.state || len(h.journal.events) != 2 {
				t.Fatalf("run state = %s with %d events, want %s with 2", got, len(h.journal.events), tc.state)
			}
		})
	}
}

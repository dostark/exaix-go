package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const portalPlanningRequest = "---\ntrace_id: " + planningTraceID +
	"\nagent_role: coder\nportal: docs\n---\n\nReview the docs.\n"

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

func (p refusalPortal) BindingRefusal(context.Context, daemon.PortalBinding) string {
	if p.live {
		return ""
	}
	return "grant_not_found"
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
				if tc.source != nil {
					cfg.Bindings = tc.source.PortalBinding
					cfg.BindingChecker = tc.source
					cfg.PortalContext = tc.source.BuildListing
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

// flippingPortal stays live until refuse is called and then reports one broker reason.
type flippingPortal struct {
	mu      sync.Mutex
	refusal string
	checks  int
}

func (p *flippingPortal) PortalBinding(
	context.Context, leaf.Digest, string,
) (daemon.PortalBinding, bool, error) {
	return daemon.PortalBinding{Alias: "docs", Generation: 1, GrantID: "grant-1"}, true, nil
}

func (p *flippingPortal) BindingRefusal(context.Context, daemon.PortalBinding) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.checks++
	return p.refusal
}

func (p *flippingPortal) BuildListing(context.Context, daemon.PortalBinding) ([]string, error) {
	return []string{"README.md"}, nil
}

func (p *flippingPortal) refuse(reason string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refusal = reason
}

// refusingAfterAttempt makes the binding stale after each planning reply is returned.
type refusingAfterAttempt struct {
	inner  daemon.PlanAttemptRunner
	portal *flippingPortal
}

func (r refusingAfterAttempt) RunPlanAttempt(
	ctx context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	result, err := r.inner.RunPlanAttempt(ctx, spec)
	r.portal.refuse("grant_expired")
	return result, err
}

// TestBoundPortalStopsBeforeValidationRetry parks a portal run whose binding expires between two replies.
func TestBoundPortalStopsBeforeValidationRetry(t *testing.T) {
	portal := &flippingPortal{}
	var logs bytes.Buffer
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Bindings, cfg.BindingChecker, cfg.PortalContext = portal.PortalBinding, portal, portal.BuildListing
		cfg.Attempts = refusingAfterAttempt{inner: cfg.Attempts, portal: portal}
		cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	}, completedReply("not a plan"), completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	if got := h.attempts.count(); got != 1 {
		t.Fatalf("planning attempts = %d, want 1", got)
	}
	if got := lastRunState(t, h.journal); got != leaf.RunStateParked {
		t.Fatalf("run state = %s, want parked", got)
	}
	if got := countAction(h.journal.actions(), daemon.EventPlanValidationRetry); got != 0 {
		t.Fatalf("retry rows = %d, want 0", got)
	}
	assertParkedRecord(t, logs.Bytes(), "portal_binding_stale", "grant_expired")
}

func assertParkedRecord(t *testing.T, logs []byte, reason, refusal string) {
	t.Helper()
	for line := range bytes.SplitSeq(bytes.TrimSpace(logs), []byte("\n")) {
		var record struct {
			Msg            string `json:"msg"`
			RunID          string `json:"run_id"`
			Reason         string `json:"reason"`
			BindingRefusal string `json:"binding_refusal"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.Msg != daemon.RecordRunParked {
			continue
		}
		if record.Reason != reason || record.BindingRefusal != refusal || record.RunID == "" {
			t.Fatalf("run.parked record = %+v", record)
		}
		return
	}
	t.Fatalf("no run.parked record in %s", logs)
}

// TestPortalPromptUsesContextBlock frames the broker listing with the kept portal context block. The block names
// the logical portal root and no host path.
func TestPortalPromptUsesContextBlock(t *testing.T) {
	portal := &flippingPortal{}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Bindings, cfg.BindingChecker, cfg.PortalContext = portal.PortalBinding, portal, portal.BuildListing
	}, completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, portalPlanningRequest)); err != nil {
		t.Fatal(err)
	}
	if h.attempts.count() != 1 {
		t.Fatalf("attempts = %d, want 1", h.attempts.count())
	}
	prompt := h.attempts.prompts[0]
	for _, want := range []string{
		"## Portal Context (SYSTEM CONTROLLED)", "Portal Alias: docs", "Portal Root: portal/docs",
		"### File List:\nREADME.md", "Required Actions:",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
}

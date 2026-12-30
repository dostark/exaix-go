package l0

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestLifecycleStateTriggerMatrix(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		from leaf.RunState
		to   leaf.RunState
	}{
		{"queued claim and drift check", leaf.RunStateQueued, leaf.RunStatePlanning},
		{"planning ready for gate", leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval},
		{"planning non-code completed", leaf.RunStatePlanning, leaf.RunStateCompleted},
		{"planning retry cap parked", leaf.RunStatePlanning, leaf.RunStateParked},
		{"planning unrecoverable failed", leaf.RunStatePlanning, leaf.RunStateFailed},
		{"plan gate code approval", leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting},
		{"plan gate non-code completion", leaf.RunStateAwaitingPlanApproval, leaf.RunStateCompleted},
		{"plan gate reject", leaf.RunStateAwaitingPlanApproval, leaf.RunStateCancelled},
		{"plan gate revise", leaf.RunStateAwaitingPlanApproval, leaf.RunStatePlanning},
		{"executing diff to verifying", leaf.RunStateExecuting, leaf.RunStateVerifying},
		{"executing interrupt parked", leaf.RunStateExecuting, leaf.RunStateParked},
		{"executing f7 failure parked", leaf.RunStateExecuting, leaf.RunStateParked},
		{"executing quota handover", leaf.RunStateExecuting, leaf.RunStateHandover},
		{"handover fallback harness", leaf.RunStateHandover, leaf.RunStateExecuting},
		{"handover no fallback", leaf.RunStateHandover, leaf.RunStateParked},
		{"verifying pass one", leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval},
		{"verifying interrupt parked", leaf.RunStateVerifying, leaf.RunStateParked},
		{"verifying tamper parked", leaf.RunStateVerifying, leaf.RunStateParked},
		{"verifying retry executing", leaf.RunStateVerifying, leaf.RunStateExecuting},
		{"integration approval approved", leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating},
		{"integration approval manual reverify", leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateVerifying},
		{"integration approval cas ejection", leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateExecuting},
		{"integrating merged", leaf.RunStateIntegrating, leaf.RunStateIntegrated},
		{"integrating cas ejection", leaf.RunStateIntegrating, leaf.RunStateExecuting},
		{"parked resumed executing", leaf.RunStateParked, leaf.RunStateExecuting},
		{"parked resumed planning", leaf.RunStateParked, leaf.RunStatePlanning},
		{"parked declined", leaf.RunStateParked, leaf.RunStateCancelled},
		{"parked escalated", leaf.RunStateParked, leaf.RunStateEscalated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path, ok := legalPathTo(tc.from)
			if !ok {
				t.Fatalf("%s is not reachable from queued", tc.from)
			}
			events := eventsFor(testRunID, path...)
			event, err := TransitionRunState(testRunID, testDigest, events, tc.to)
			if err != nil {
				t.Fatalf("%s -> %s: %v", tc.from, tc.to, err)
			}
			checkTransitionEvent(t, event, tc.to)
			checkFoldState(t, append(events, event), tc.to)
		})
	}
}

func TestLifecycleRefusesOutOfMatrixMoves(t *testing.T) {
	t.Parallel()
	for _, move := range []runStateTransition{
		{leaf.RunStateQueued, leaf.RunStateExecuting},
		{leaf.RunStateExecuting, leaf.RunStateAwaitingPlanApproval},
		{leaf.RunStateHandover, leaf.RunStateVerifying},
		{leaf.RunStateVerifying, leaf.RunStateCompleted},
		{leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrated},
		{leaf.RunStateCompleted, leaf.RunStateExecuting},
	} {
		from, to := move.From, move.To
		t.Run(string(from)+"_"+string(to), func(t *testing.T) {
			t.Parallel()
			path, ok := legalPathTo(from)
			if !ok {
				t.Fatalf("%s is not reachable from queued", from)
			}
			events := eventsFor(testRunID, path...)
			_, err := TransitionRunState(testRunID, testDigest, events, to)
			if !errors.Is(err, ErrIllegalRunTransition) {
				t.Fatalf("%s -> %s: got %v, want illegal transition", from, to, err)
			}
		})
	}
}

func TestFixIterationCapAndCount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		completed int
		allowed   bool
	}{
		{-1, false},
		{0, true},
		{1, true},
		{2, true},
		{3, false},
		{4, false},
	} {
		if got := FixIterationAllowed(tc.completed); got != tc.allowed {
			t.Errorf("FixIterationAllowed(%d) = %t, want %t", tc.completed, got, tc.allowed)
		}
	}
}

func TestEvaluateDriftNoticeValid(t *testing.T) {
	t.Parallel()
	notice, err := EvaluateDriftNotice([]DriftNoticeEntry{
		{Path: "src/b.go", Additions: 2, Deletions: 3},
		{Path: "src/a.go", Additions: 1, Deletions: 0},
	})
	if err != nil {
		t.Fatalf("EvaluateDriftNotice: %v", err)
	}
	if len(notice.Entries) != 2 || notice.Entries[0].Path != "src/a.go" || notice.Entries[1].Path != "src/b.go" {
		t.Fatalf("entries = %+v, want sorted paths", notice.Entries)
	}
	if notice.Additions != 3 || notice.Deletions != 3 {
		t.Fatalf("totals = (%d, %d), want (3, 3)", notice.Additions, notice.Deletions)
	}
	empty, err := EvaluateDriftNotice(nil)
	if err != nil || len(empty.Entries) != 0 || empty.Additions != 0 || empty.Deletions != 0 {
		t.Fatalf("empty notice = %+v, %v", empty, err)
	}
	raw, err := json.Marshal(notice)
	if err != nil || len(raw) > MaxDriftNoticeBytes {
		t.Fatalf("encoded notice bytes = %d, error %v, want at most %d", len(raw), err, MaxDriftNoticeBytes)
	}
}

func TestEvaluateDriftNoticeAcceptsLineCountCap(t *testing.T) {
	t.Parallel()
	atCap, err := EvaluateDriftNotice([]DriftNoticeEntry{
		{Path: "src/bounded.go", Additions: maxDriftLineCount, Deletions: maxDriftLineCount},
	})
	if err != nil || atCap.Additions != maxDriftLineCount || atCap.Deletions != maxDriftLineCount {
		t.Fatalf("at-cap notice = %+v, %v, want cap %d", atCap, err, maxDriftLineCount)
	}
}

func TestEvaluateDriftNoticeRefusesInvalidEntries(t *testing.T) {
	t.Parallel()
	hostile := map[string][]DriftNoticeEntry{
		"empty path":          {{Path: ""}},
		"absolute path":       {{Path: "/etc/passwd"}},
		"parent segment":      {{Path: "src/../secret.go"}},
		"backslash path":      {{Path: "src\\main.go"}},
		"control path":        {{Path: "src/main.go\n"}},
		"invalid utf8":        {{Path: "src/\xff.go"}},
		"drive path":          {{Path: "C:/Users/alice/secret.go"}},
		"drive relative path": {{Path: "C:secret.go"}},
		"colon path":          {{Path: "src/a:b.go"}},
		"negative add":        {{Path: "src/main.go", Additions: -1}},
		"negative delete":     {{Path: "src/main.go", Deletions: -1}},
		"additions above cap": {{Path: "src/main.go", Additions: maxDriftLineCount + 1}},
		"deletions above cap": {{Path: "src/main.go", Deletions: maxDriftLineCount + 1}},
		"duplicate path":      {{Path: "src/a.go"}, {Path: "src/a.go"}},
	}
	for name, entries := range hostile {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := EvaluateDriftNotice(entries); !errors.Is(err, ErrInvalidDriftNotice) {
				t.Fatalf("%s error = %v, want ErrInvalidDriftNotice", name, err)
			}
		})
	}
}

func TestEvaluateDriftNoticeErrorsRedactHostPath(t *testing.T) {
	t.Parallel()
	const secretPath = "secret/private/token.go"
	cases := map[string][]DriftNoticeEntry{
		"duplicate":  {{Path: secretPath}, {Path: secretPath}},
		"line count": {{Path: secretPath, Additions: -1}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := EvaluateDriftNotice(entries)
			if !errors.Is(err, ErrInvalidDriftNotice) {
				t.Fatalf("%s error = %v, want ErrInvalidDriftNotice", name, err)
			}
			if strings.Contains(err.Error(), secretPath) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("%s error leaks raw path: %v", name, err)
			}
		})
	}
}

func TestEvaluateDriftNoticeBoundsEntriesAndBytes(t *testing.T) {
	t.Parallel()
	tooMany := make([]DriftNoticeEntry, MaxDriftNoticeEntries+1)
	for index := range tooMany {
		tooMany[index] = DriftNoticeEntry{Path: fmt.Sprintf("src/file%d.go", index)}
	}
	if _, err := EvaluateDriftNotice(tooMany); !errors.Is(err, ErrInvalidDriftNotice) {
		t.Fatalf("oversized entry list error = %v, want ErrInvalidDriftNotice", err)
	}
	tooLong := make([]DriftNoticeEntry, 16)
	for index := range tooLong {
		tooLong[index] = DriftNoticeEntry{
			Path: strings.Repeat("a", 900) + fmt.Sprintf("%d.go", index),
		}
	}
	if _, err := EvaluateDriftNotice(tooLong); !errors.Is(err, ErrInvalidDriftNotice) {
		t.Fatalf("oversized byte notice error = %v, want ErrInvalidDriftNotice", err)
	}
}

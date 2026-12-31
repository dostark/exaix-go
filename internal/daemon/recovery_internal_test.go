package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestReverifiedFailurePropagatesCancellation(t *testing.T) {
	causeErr := errors.New("tree check failed")
	cases := []struct {
		name  string
		cause error
		want  error
	}{
		{"zero cause", nil, context.Canceled},
		{"named cause", causeErr, causeErr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scheduler := &StepScheduler{}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			candidate, err := scheduler.reverifiedFailure(
				ctx, leaf.RunID("11111111-2222-4333-8444-555555555555"),
				schemas.ApprovalGrant{}, tc.cause, parkReasonTamperRule,
			)
			if !errors.Is(err, tc.want) {
				t.Fatalf("reverifiedFailure error = %v, want %v", err, tc.want)
			}
			if candidate.parked || candidate.candidate != l0.GitOID("") {
				t.Errorf("reverifiedFailure candidate = %+v, want zero", candidate)
			}
		})
	}
}

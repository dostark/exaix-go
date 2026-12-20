package main

import (
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
)

// A blocked open never returns, so this test fails through the go test timeout when a FIFO is opened.
func TestPlanViewStoreRefusesFIFOSourceWithoutBlocking(t *testing.T) {
	t.Parallel()
	t.Run("source", func(t *testing.T) {
		t.Parallel()
		f := newPlanViewFixture(t)
		requireFIFO(t, f.path(viewTestPlans+"/"+viewTestFile))
		before := f.snapshot(t)
		requireViewReason(t, f.publish(t.Context()), daemon.PlanViewReasonSourceUnreadable)
		f.requireUnchanged(t, before)
	})
	t.Run("active", func(t *testing.T) {
		t.Parallel()
		f := newPlanViewFixture(t)
		f.write(t, viewTestPlans+"/"+viewTestFile, viewTestSource)
		requireFIFO(t, f.path(viewTestActive+"/"+viewTestFile))
		before := f.snapshot(t)
		requireViewReason(t, f.publish(t.Context()), daemon.PlanViewReasonArchiveFailed)
		f.requireUnchanged(t, before)
	})
}

package workeripc

import (
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
)

func TestFixRunCommandResponseDeadlineMatchesConfiguredMax(t *testing.T) {
	before := time.Now()
	deadline, limitBytes := responseLimit(attempt.IPCOpRunCommand, before.Add(time.Second))
	want := 30 * time.Minute
	if deadline.Before(before.Add(want)) {
		t.Fatalf("run_command response deadline in %v, want at least %v", deadline.Sub(before), want)
	}
	if limitBytes != MaxRunCommandResponseBytes {
		t.Fatalf("run_command response limit = %d, want %d", limitBytes, MaxRunCommandResponseBytes)
	}
}

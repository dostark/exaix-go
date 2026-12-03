package daemon

import (
	"context"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

// State names one lifecycle phase of the foreground daemon.
type State string

// The closed daemon lifecycle states.
const (
	StateStarting State = "starting"
	StateReady    State = "ready"
	StateStopping State = "stopping"
)

// StopReason names why the daemon ended.
type StopReason string

// The closed daemon stop reasons.
const (
	StopReasonSignal        StopReason = "signal"
	StopReasonOperator      StopReason = "operator"
	StopReasonWatchFailed   StopReason = "watch_failed"
	StopReasonJournalFailed StopReason = "journal_failed"
	StopReasonControlFailed StopReason = "control_failed"
)

const (
	recordDaemonState = "daemon.state"
	fieldInstanceID   = "instance_id"
	fieldState        = "state"
)

// Startup configures one foreground daemon lifecycle run.
type Startup struct {
	InstanceID       string
	ConfigGeneration string
	ConfigSource     l1.ConfigSourceCategory
	Logger           *slog.Logger
	Clock            func() time.Time
	NewID            func() (string, error)
	DrainLimit       time.Duration
}

// Run executes the foreground daemon lifecycle until ctx is canceled.
func Run(ctx context.Context, startup Startup) (StopReason, error) {
	logger := startup.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	logger.Info(recordDaemonState, fieldInstanceID, startup.InstanceID, fieldState, string(StateStarting))
	<-ctx.Done()
	logger.Info(recordDaemonState, fieldInstanceID, startup.InstanceID, fieldState, string(StateStopping))
	return StopReasonSignal, nil
}

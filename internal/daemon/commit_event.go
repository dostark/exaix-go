package daemon

import "github.com/dostark/exaix-go/internal/leaf"

// Commit and effect authority journal actions and log records.
const (
	// EventGitCommitCreated records one exact factory commit.
	EventGitCommitCreated = "git.commit.created"
	// EventExecutionStepFinished records one finished executed step.
	EventExecutionStepFinished = "execution.step.finished"
	// RecordExecutionEffectSlotCleanupFailed is the warn log record of a failed effect slot cleanup.
	RecordExecutionEffectSlotCleanupFailed = "execution.effect_slot_cleanup_failed"
)

type gitCommitCreatedPayload struct {
	RunID  leaf.RunID `json:"run_id"`
	Step   int        `json:"step"`
	Round  int        `json:"round"`
	Commit string     `json:"commit"`
	Tree   string     `json:"tree"`
}

// executionStepFinishedPayload counts the ignored new paths that the commit omits. It never lists them.
type executionStepFinishedPayload struct {
	RunID          leaf.RunID `json:"run_id"`
	Step           int        `json:"step"`
	Round          int        `json:"round"`
	Commit         string     `json:"commit"`
	Tree           string     `json:"tree"`
	IgnoredDropped int        `json:"ignored_dropped"`
}

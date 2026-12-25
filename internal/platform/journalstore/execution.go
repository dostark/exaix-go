package journalstore

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	gitCommitCreatedAction     = "git.commit.created"
	executionStartedAction     = "execution.step.started"
	executionQuarantinedAction = "execution.step.quarantined"
	attemptFinishedAction      = "attempt.finished"
	attemptQuarantinedAct      = "attempt.quarantined"

	executionRunsQuery = "SELECT trace_id, payload FROM activity WHERE action_type = ? ORDER BY rowid"
	executionTraceRows = "SELECT payload FROM activity WHERE trace_id = ? AND action_type = ? ORDER BY rowid"
	executionTermQuery = "SELECT rowid, action_type, payload FROM activity WHERE trace_id = ? " +
		"AND action_type IN (?, ?) ORDER BY rowid"
	progressReasonMaxBytes   = 128
	maxQuarantinePayloadPath = 20
)

type commitCreatedPayload struct {
	RunID  string `json:"run_id"`
	Step   int    `json:"step"`
	Round  int    `json:"round"`
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
}

type executionStartedPayload struct {
	RunID      string `json:"run_id"`
	Step       int    `json:"step"`
	Round      int    `json:"round"`
	AttemptID  string `json:"attempt_id"`
	BaseCommit string `json:"base_commit"`
}

type attemptFinishedPayload struct {
	AttemptID            string `json:"attempt_id"`
	Category             string `json:"category"`
	ExitCode             int    `json:"exit_code"`
	StagedFiles          int    `json:"staged_files"`
	StagedBytes          int64  `json:"staged_bytes"`
	IPCDenied            int    `json:"ipc_denied"`
	SeccompProfileSHA256 string `json:"seccomp_profile_sha256"`
}

type attemptQuarantinedPayload struct {
	AttemptID  string   `json:"attempt_id"`
	Reason     string   `json:"reason"`
	Violations []string `json:"violations"`
	IPCDenied  int      `json:"ipc_denied"`
}

type executionQuarantinedPayload struct {
	RunID     string   `json:"run_id"`
	Step      int      `json:"step"`
	Round     int      `json:"round"`
	AttemptID string   `json:"attempt_id"`
	Reason    string   `json:"reason"`
	Paths     []string `json:"paths"`
}

// ExecutingRuns returns the runs whose latest factory run state is Executing, sorted by run ID.
func (s *Store) ExecutingRuns(ctx context.Context) ([]leaf.RunID, error) {
	return s.runsWithState(ctx, string(schemas.FactoryEventRunStateChanged), leaf.RunStateExecuting)
}

// ApprovedUnexecutedRuns returns runs with a committed plan approval whose latest run state is
// awaiting_plan_approval, sorted by run ID.
func (s *Store) ApprovedUnexecutedRuns(ctx context.Context) ([]leaf.RunID, error) {
	runIDs, err := s.approvedRunIDs(ctx)
	if err != nil {
		return nil, err
	}
	runs := make([]leaf.RunID, 0, len(runIDs))
	for _, runID := range runIDs {
		events, eventsErr := s.RunEvents(ctx, runID)
		if eventsErr != nil {
			return nil, eventsErr
		}
		state, foldErr := l0.FoldRunState(runID, events)
		if foldErr != nil {
			return nil, failure(ctx, foldErr, StoreNotJournal)
		}
		if state == leaf.RunStateAwaitingPlanApproval {
			runs = append(runs, runID)
		}
	}
	return runs, nil
}

func (s *Store) runsWithState(
	ctx context.Context, action string, target leaf.RunState,
) ([]leaf.RunID, error) {
	grouped, err := s.groupRunEvents(ctx, action)
	if err != nil {
		return nil, err
	}
	runs := make([]leaf.RunID, 0, len(grouped))
	for runID, events := range grouped {
		state, foldErr := l0.FoldRunState(runID, events)
		if foldErr != nil {
			return nil, failure(ctx, foldErr, StoreNotJournal)
		}
		if state == target {
			runs = append(runs, runID)
		}
	}
	sort.Slice(runs, func(i, j int) bool { return string(runs[i]) < string(runs[j]) })
	return runs, nil
}

func (s *Store) groupRunEvents(
	ctx context.Context, action string,
) (map[leaf.RunID][]schemas.FactoryEvent, error) {
	rows, err := s.db.QueryContext(ctx, executionRunsQuery, action)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	grouped := map[leaf.RunID][]schemas.FactoryEvent{}
	for rows.Next() {
		var traceID, raw string
		if err = rows.Scan(&traceID, &raw); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		runID, event, rowErr := decodeRunStateRow(ctx, traceID, raw)
		if rowErr != nil {
			return nil, rowErr
		}
		grouped[runID] = append(grouped[runID], event)
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	return grouped, nil
}

func decodeRunStateRow(
	ctx context.Context, traceID, raw string,
) (leaf.RunID, schemas.FactoryEvent, error) {
	runID, parseErr := leaf.ParseRunID(traceID)
	if parseErr != nil {
		return "", schemas.FactoryEvent{}, failure(ctx, parseErr, StoreNotJournal)
	}
	event, decodeErr := schemas.DecodeFactoryEvent([]byte(raw), schemas.DefaultLimits())
	if decodeErr != nil {
		return "", schemas.FactoryEvent{}, failure(ctx, decodeErr, StoreNotJournal)
	}
	if event.Type != schemas.FactoryEventRunStateChanged {
		return "", schemas.FactoryEvent{}, l1.ErrJournalRowMismatch
	}
	if event.RecordID != traceID {
		return "", schemas.FactoryEvent{}, failure(
			ctx, errors.New("run state event trace mismatch"), StoreNotJournal,
		)
	}
	return runID, event, nil
}

func (s *Store) approvedRunIDs(ctx context.Context) ([]leaf.RunID, error) {
	rows, err := s.db.QueryContext(ctx, executionRunsQuery, daemon.EventPlanApproved)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	candidates := map[leaf.RunID]struct{}{}
	for rows.Next() {
		var traceID, raw string
		if err = rows.Scan(&traceID, &raw); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		runID, parseErr := leaf.ParseRunID(traceID)
		if parseErr != nil {
			return nil, failure(ctx, parseErr, StoreNotJournal)
		}
		state, decodeErr := l1.DecodePlanApprovalState([]byte(raw), schemas.DefaultLimits())
		if decodeErr != nil {
			return nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		if state.RunID != runID {
			return nil, failure(ctx, errors.New("approval run ID mismatch"), StoreNotJournal)
		}
		candidates[runID] = struct{}{}
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	runIDs := make([]leaf.RunID, 0, len(candidates))
	for runID := range candidates {
		runIDs = append(runIDs, runID)
	}
	sort.Slice(runIDs, func(i, j int) bool { return string(runIDs[i]) < string(runIDs[j]) })
	return runIDs, nil
}

// RunStepProgress reads the durable step progress of one run: committed steps, pending attempt
// and terminal attempt state, and the selected pending step and round.
func (s *Store) RunStepProgress(ctx context.Context, runID leaf.RunID) (l1.StepProgress, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.StepProgress{}, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	var progress l1.StepProgress
	if err := s.readCommitProgress(ctx, runID, &progress); err != nil {
		return l1.StepProgress{}, err
	}
	if err := s.readAttemptProgress(ctx, runID, &progress); err != nil {
		return l1.StepProgress{}, err
	}
	if err := s.readHeldProgress(ctx, runID, &progress); err != nil {
		return l1.StepProgress{}, err
	}
	if progress.AttemptID != "" {
		progress.PendingStep, progress.PendingRound = progress.AttemptStep, progress.AttemptRound
	} else {
		progress.PendingStep, progress.PendingRound = progress.Committed+1, 1
	}
	return progress, nil
}

func (s *Store) readCommitProgress(ctx context.Context, runID leaf.RunID, progress *l1.StepProgress) error {
	rows, err := s.db.QueryContext(ctx, executionTraceRows, string(runID), gitCommitCreatedAction)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return failure(ctx, err, StoreNotJournal)
		}
		var payload commitCreatedPayload
		if decodeErr := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); decodeErr != nil {
			return failure(ctx, decodeErr, StoreNotJournal)
		}
		if validateErr := validateCommitPayload(payload, runID); validateErr != nil {
			return failure(ctx, validateErr, StoreNotJournal)
		}
		if orderErr := applyCommitPayload(progress, payload); orderErr != nil {
			return failure(ctx, orderErr, StoreNotJournal)
		}
	}
	if err = rows.Err(); err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	return nil
}

func validateCommitPayload(payload commitCreatedPayload, runID leaf.RunID) error {
	if payload.RunID != string(runID) || payload.Step < 1 || payload.Round < 1 ||
		!validGitOIDText(payload.Commit) || !validGitOIDText(payload.Tree) {
		return errors.New("invalid git.commit.created payload")
	}
	return nil
}

func applyCommitPayload(progress *l1.StepProgress, payload commitCreatedPayload) error {
	switch {
	case progress.Committed == 0:
		if payload.Step != 1 {
			return errors.New("first commit is not step 1")
		}
	case payload.Step == progress.Committed:
		if payload.Round <= progress.Round {
			return errors.New("commit round does not increase")
		}
	case payload.Step != progress.Committed+1:
		return errors.New("commit step is out of order")
	}
	progress.Committed = payload.Step
	progress.Round = payload.Round
	progress.Head = payload.Commit
	progress.Tree = payload.Tree
	return nil
}

type startedAttempt struct {
	rowID   int64
	payload executionStartedPayload
}

type terminalAttempt struct {
	rowID     int64
	action    string
	attemptID string
	reason    string
}

func (s *Store) readAttemptProgress(ctx context.Context, runID leaf.RunID, progress *l1.StepProgress) error {
	terminals, err := s.readTerminalAttempts(ctx, runID)
	if err != nil {
		return err
	}
	started, err := s.latestStartedAttempt(ctx, runID)
	if err != nil || started == nil {
		return err
	}
	var found *terminalAttempt
	for index := range terminals {
		terminal := &terminals[index]
		if terminal.rowID > started.rowID && terminal.attemptID == started.payload.AttemptID {
			found = terminal
		}
	}
	if found == nil {
		progress.AttemptID = started.payload.AttemptID
		progress.AttemptStep = started.payload.Step
		progress.AttemptRound = started.payload.Round
		return nil
	}
	progress.TerminalAttemptID = started.payload.AttemptID
	progress.TerminalAttemptAction = found.action
	if found.action == attemptQuarantinedAct {
		progress.TerminalAttemptReason = found.reason
	}
	return nil
}

func (s *Store) latestStartedAttempt(ctx context.Context, runID leaf.RunID) (*startedAttempt, error) {
	rows, err := s.db.QueryContext(ctx, executionTraceQueryRowID, string(runID), executionStartedAction)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	var latest *startedAttempt
	for rows.Next() {
		var rowID int64
		var raw string
		if err = rows.Scan(&rowID, &raw); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		var payload executionStartedPayload
		if decodeErr := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); decodeErr != nil {
			return nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		if validateErr := validateExecutionStarted(payload, runID); validateErr != nil {
			return nil, failure(ctx, validateErr, StoreNotJournal)
		}
		latest = &startedAttempt{rowID: rowID, payload: payload}
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	return latest, nil
}

const executionTraceQueryRowID = "SELECT rowid, payload FROM activity WHERE trace_id = ? " +
	"AND action_type = ? ORDER BY rowid"

func validateExecutionStarted(payload executionStartedPayload, runID leaf.RunID) error {
	if payload.RunID != string(runID) || payload.Step < 1 || payload.Round < 1 ||
		attempt.ValidateUUIDv4(payload.AttemptID) != nil || !validGitOIDText(payload.BaseCommit) {
		return errors.New("invalid execution.step.started payload")
	}
	return nil
}

func (s *Store) readTerminalAttempts(ctx context.Context, runID leaf.RunID) ([]terminalAttempt, error) {
	rows, err := s.db.QueryContext(ctx, executionTermQuery, string(runID),
		attemptFinishedAction, attemptQuarantinedAct)
	if err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	terminals := make([]terminalAttempt, 0)
	for rows.Next() {
		var rowID int64
		var action, raw string
		if err = rows.Scan(&rowID, &action, &raw); err != nil {
			return nil, failure(ctx, err, StoreNotJournal)
		}
		terminal, decodeErr := decodeTerminalAttempt(rowID, action, raw)
		if decodeErr != nil {
			return nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		terminals = append(terminals, terminal)
	}
	if err = rows.Err(); err != nil {
		return nil, failure(ctx, err, StoreNotJournal)
	}
	return terminals, nil
}

func decodeTerminalAttempt(rowID int64, action, raw string) (terminalAttempt, error) {
	switch action {
	case attemptFinishedAction:
		var payload attemptFinishedPayload
		if err := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); err != nil {
			return terminalAttempt{}, err
		}
		if attempt.ValidateUUIDv4(payload.AttemptID) != nil {
			return terminalAttempt{}, errors.New("invalid attempt.finished payload")
		}
		return terminalAttempt{rowID: rowID, action: action, attemptID: payload.AttemptID}, nil
	case attemptQuarantinedAct:
		var payload attemptQuarantinedPayload
		if err := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); err != nil {
			return terminalAttempt{}, err
		}
		if attempt.ValidateUUIDv4(payload.AttemptID) != nil || !validProgressReason(payload.Reason) {
			return terminalAttempt{}, errors.New("invalid attempt.quarantined payload")
		}
		return terminalAttempt{
			rowID: rowID, action: action, attemptID: payload.AttemptID, reason: payload.Reason,
		}, nil
	default:
		return terminalAttempt{}, errors.New("unknown terminal action")
	}
}

func (s *Store) readHeldProgress(ctx context.Context, runID leaf.RunID, progress *l1.StepProgress) error {
	rows, err := s.db.QueryContext(ctx, executionTraceRows, string(runID), executionQuarantinedAction)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return failure(ctx, err, StoreNotJournal)
		}
		var payload executionQuarantinedPayload
		if decodeErr := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); decodeErr != nil {
			return failure(ctx, decodeErr, StoreNotJournal)
		}
		if validateErr := validateExecutionQuarantined(payload, runID); validateErr != nil {
			return failure(ctx, validateErr, StoreNotJournal)
		}
		progress.HeldAttemptID = payload.AttemptID
		progress.HeldAttemptReason = payload.Reason
		progress.HeldAttemptStep = payload.Step
		progress.HeldAttemptRound = payload.Round
	}
	if err = rows.Err(); err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	return nil
}

func validateExecutionQuarantined(payload executionQuarantinedPayload, runID leaf.RunID) error {
	if payload.RunID != string(runID) || payload.Step < 1 || payload.Round < 1 ||
		attempt.ValidateUUIDv4(payload.AttemptID) != nil || !validProgressReason(payload.Reason) ||
		payload.Paths == nil || len(payload.Paths) > maxQuarantinePayloadPath {
		return errors.New("invalid execution.step.quarantined payload")
	}
	for _, path := range payload.Paths {
		if _, ok := l0.CanonicalWorkPath(path); !ok {
			return errors.New("invalid execution.step.quarantined path")
		}
	}
	return nil
}

func validProgressReason(reason string) bool {
	if reason == "" || len(reason) > progressReasonMaxBytes || !utf8.ValidString(reason) {
		return false
	}
	for _, r := range reason {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

func validGitOIDText(raw string) bool {
	if _, err := l0.ParseGitOID(l0.GitObjectFormatSHA1, raw); err == nil {
		return true
	}
	_, err := l0.ParseGitOID(l0.GitObjectFormatSHA256, raw)
	return err == nil
}

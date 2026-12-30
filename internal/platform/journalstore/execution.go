package journalstore

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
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
	executionExportedAction    = "execution.base.exported"
	executionQuarantinedAction = "execution.step.quarantined"
	executionStepFailedAction  = "execution.step.failed"
	attemptFinishedAction      = "attempt.finished"
	attemptQuarantinedAct      = "attempt.quarantined"

	executionRunsQuery = "SELECT trace_id, payload FROM activity WHERE action_type = ? ORDER BY rowid"
	executionTraceRows = "SELECT payload FROM activity WHERE trace_id = ? AND action_type = ? ORDER BY rowid"
	executionTermQuery = "SELECT rowid, action_type, payload FROM activity WHERE trace_id = ? " +
		"AND action_type IN (?, ?) ORDER BY rowid"
	executionEffectQuery = "SELECT action_type, payload FROM activity WHERE trace_id = ? " +
		"AND action_type IN (?, ?, ?, ?) ORDER BY rowid"
	progressReasonMaxBytes   = 128
	maxQuarantinePayloadPath = 20
	maxFixIterationRows      = 64
)

type executionStepFailedPayload struct {
	RunID  leaf.RunID `json:"run_id"`
	Step   int        `json:"step"`
	Round  int        `json:"round"`
	Reason string     `json:"reason"`
}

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

type baseExportedPayload struct {
	RunID        string `json:"run_id"`
	Step         int    `json:"step"`
	Round        int    `json:"round"`
	Commit       string `json:"commit"`
	ObjectFormat string `json:"object_format"`
	Entries      int    `json:"entries"`
	Bytes        int64  `json:"bytes"`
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

// NonTerminalRuns returns the runs whose latest folded Factory state is not terminal, sorted by run ID.
func (s *Store) NonTerminalRuns(ctx context.Context) ([]leaf.RunID, error) {
	grouped, err := s.groupRunEvents(ctx, string(schemas.FactoryEventRunStateChanged))
	if err != nil {
		return nil, err
	}
	runs := make([]leaf.RunID, 0, len(grouped))
	for runID, events := range grouped {
		state, foldErr := l0.FoldRunState(runID, events)
		if foldErr != nil {
			return nil, failure(ctx, foldErr, StoreNotJournal)
		}
		if !terminalRunState(state) {
			runs = append(runs, runID)
		}
	}
	sort.Slice(runs, func(i, j int) bool { return string(runs[i]) < string(runs[j]) })
	return runs, nil
}

func terminalRunState(state leaf.RunState) bool {
	switch state {
	case leaf.RunStateIntegrated, leaf.RunStateCompleted, leaf.RunStateCancelled,
		leaf.RunStateEscalated, leaf.RunStateFailed:
		return true
	default:
		return false
	}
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
// and terminal attempt state, effect intent/status and the selected pending step and round.
func (s *Store) RunStepProgress(ctx context.Context, runID leaf.RunID) (l1.StepProgress, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return l1.StepProgress{}, fmt.Errorf("%w: %w", l1.ErrInvalidJournalInput, err)
	}
	var progress l1.StepProgress
	commitRounds := map[[2]int]bool{}
	if err := s.readCommitProgress(ctx, runID, &progress, commitRounds); err != nil {
		return l1.StepProgress{}, err
	}
	if err := s.readExportedBase(ctx, runID, &progress); err != nil {
		return l1.StepProgress{}, err
	}
	startedRounds, err := s.readAttemptProgress(ctx, runID, &progress)
	if err != nil {
		return l1.StepProgress{}, err
	}
	if heldErr := s.readHeldProgress(ctx, runID, &progress); heldErr != nil {
		return l1.StepProgress{}, heldErr
	}
	if fixErr := s.readFixIterations(ctx, runID, &progress); fixErr != nil {
		return l1.StepProgress{}, fixErr
	}
	groups, states, err := s.readEffectProgress(ctx, runID)
	if err != nil {
		return l1.StepProgress{}, err
	}
	extendCommittedRound(&progress, runID, groups)
	selectPendingStep(&progress, runID, groups, states, startedRounds, commitRounds)
	if err := s.readSelectedEffect(ctx, runID, &progress, groups, states); err != nil {
		return l1.StepProgress{}, err
	}
	return progress, nil
}

func (s *Store) readCommitProgress(
	ctx context.Context, runID leaf.RunID, progress *l1.StepProgress, commitRounds map[[2]int]bool,
) error {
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
		commitRounds[[2]int{payload.Step, payload.Round}] = true
	}
	if err = rows.Err(); err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	return nil
}

func (s *Store) readExportedBase(ctx context.Context, runID leaf.RunID, progress *l1.StepProgress) error {
	rows, err := s.db.QueryContext(ctx, executionTraceRows, string(runID), executionExportedAction)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return failure(ctx, err, StoreNotJournal)
		}
		var payload baseExportedPayload
		if decodeErr := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); decodeErr != nil {
			return failure(ctx, decodeErr, StoreNotJournal)
		}
		if _, oidErr := l0.ParseGitOID(
			l0.GitObjectFormat(payload.ObjectFormat), payload.Commit,
		); oidErr != nil || payload.RunID != string(runID) ||
			payload.Step < 1 || payload.Round < 1 {
			return failure(ctx, errors.New("invalid execution.base.exported payload"), StoreNotJournal)
		}
		if progress.RunBase == "" {
			progress.RunBase = payload.Commit
		}
		progress.ExportedBase = payload.Commit
	}
	if err = rows.Err(); err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	return nil
}

//nolint:gocritic // Progress scan returns groups, states and error.
func (s *Store) readEffectProgress(
	ctx context.Context, runID leaf.RunID,
) (map[leaf.EffectID][]schemas.FactoryEvent, map[leaf.EffectID]l0.EffectState, error) {
	rows, err := s.db.QueryContext(ctx, executionEffectQuery, string(runID),
		string(schemas.FactoryEventEffectIntended), string(schemas.FactoryEventEffectFinished),
		string(schemas.FactoryEventEffectOutcomeUnknown), string(schemas.FactoryEventEffectReconciled))
	if err != nil {
		return nil, nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	groups := map[leaf.EffectID][]schemas.FactoryEvent{}
	for rows.Next() {
		var action, raw string
		if err = rows.Scan(&action, &raw); err != nil {
			return nil, nil, failure(ctx, err, StoreNotJournal)
		}
		event, decodeErr := schemas.DecodeFactoryEvent([]byte(raw), schemas.DefaultLimits())
		if decodeErr != nil || string(event.Type) != action ||
			!strings.HasPrefix(action, "factory.effect.") {
			return nil, nil, fmt.Errorf("%w: malformed effect row", l0.ErrIllegalEffectTransition)
		}
		effectID := leaf.EffectID(event.RecordID)
		parsedRun, _, _, parseErr := l1.ParseEffectID(effectID)
		if parseErr != nil || parsedRun != runID {
			return nil, nil, fmt.Errorf("%w: effect record id", l0.ErrIllegalEffectTransition)
		}
		groups[effectID] = append(groups[effectID], event)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, failure(ctx, err, StoreNotJournal)
	}
	states := make(map[leaf.EffectID]l0.EffectState, len(groups))
	for effectID, events := range groups {
		state, foldErr := l0.FoldEffectState(effectID, events)
		if foldErr != nil {
			return nil, nil, fmt.Errorf("%w: %w", l0.ErrIllegalEffectTransition, foldErr)
		}
		states[effectID] = state
	}
	return groups, states, nil
}

func extendCommittedRound(
	progress *l1.StepProgress, runID leaf.RunID, groups map[leaf.EffectID][]schemas.FactoryEvent,
) {
	if progress.Committed <= 0 {
		return
	}
	for effectID := range groups {
		parsedRun, step, round, err := l1.ParseEffectID(effectID)
		if err != nil || parsedRun != runID || step != progress.Committed {
			continue
		}
		if round > progress.Round {
			progress.Round = round
		}
	}
}

func selectPendingStep(
	progress *l1.StepProgress, runID leaf.RunID,
	groups map[leaf.EffectID][]schemas.FactoryEvent, states map[leaf.EffectID]l0.EffectState,
	startedRounds, commitRounds map[[2]int]bool,
) {
	if progress.AttemptID != "" {
		progress.PendingStep, progress.PendingRound = progress.AttemptStep, progress.AttemptRound
		return
	}
	if progress.Committed > 0 {
		if round := greatestNonTerminalRound(progress, runID, groups, states); round > 0 {
			progress.PendingStep, progress.PendingRound = progress.Committed, round
			return
		}
		if repairRound := startedRepairRound(progress, runID, groups, startedRounds, commitRounds); repairRound > 0 {
			progress.PendingStep, progress.PendingRound = progress.Committed, repairRound
			return
		}
	}
	progress.PendingStep, progress.PendingRound = progress.Committed+1, 1
}

func greatestNonTerminalRound(
	progress *l1.StepProgress, runID leaf.RunID,
	groups map[leaf.EffectID][]schemas.FactoryEvent, states map[leaf.EffectID]l0.EffectState,
) int {
	best := 0
	for effectID := range groups {
		parsedRun, step, round, err := l1.ParseEffectID(effectID)
		if err != nil || parsedRun != runID || step != progress.Committed {
			continue
		}
		state, ok := states[effectID]
		if !ok {
			continue
		}
		if (state.Status == leaf.EffectStatusIntended || state.Status == leaf.EffectStatusOutcomeUnknown) &&
			round > best {
			best = round
		}
	}
	return best
}

func startedRepairRound(
	progress *l1.StepProgress, runID leaf.RunID,
	groups map[leaf.EffectID][]schemas.FactoryEvent,
	startedRounds, commitRounds map[[2]int]bool,
) int {
	nextRound := progress.Round + 1
	if !startedRounds[[2]int{progress.Committed, nextRound}] ||
		commitRounds[[2]int{progress.Committed, nextRound}] {
		return 0
	}
	effectID, err := l1.EffectID(runID, progress.Committed, nextRound)
	if err != nil {
		return 0
	}
	if _, hasEvents := groups[effectID]; hasEvents {
		return 0
	}
	return nextRound
}

func (s *Store) readSelectedEffect(
	ctx context.Context, runID leaf.RunID, progress *l1.StepProgress,
	groups map[leaf.EffectID][]schemas.FactoryEvent,
	states map[leaf.EffectID]l0.EffectState,
) error {
	if s.runSlots == nil {
		return ErrRunSlotReaderMissing
	}
	effectID, err := l1.EffectID(runID, progress.PendingStep, progress.PendingRound)
	if err != nil {
		return err
	}
	raw, present, slotErr := s.runSlots.EffectSlot(ctx, runID, progress.PendingStep, progress.PendingRound)
	if slotErr != nil {
		return slotErr
	}
	events := groups[effectID]
	if present {
		intent, decodeErr := schemas.DecodeEffectIntent(raw, schemas.DefaultLimits())
		if decodeErr != nil {
			return fmt.Errorf("%w: effect slot content", l0.ErrEffectSlotInvalid)
		}
		if intent.RunID != runID || intent.EffectID != effectID {
			return fmt.Errorf("%w: effect slot identity", l0.ErrEffectSlotInvalid)
		}
		if len(events) > 0 && !effectSlotMatchesIntended(events, raw) {
			return fmt.Errorf("%w: effect slot digest", l0.ErrEffectSlotInvalid)
		}
		progress.EffectIntent = &intent
	} else if len(events) > 0 {
		return fmt.Errorf("%w: effect slot absent", l0.ErrEffectSlotInvalid)
	}
	progress.EffectStatus = ""
	if state, ok := states[effectID]; ok {
		progress.EffectStatus = state.Status
	}
	return nil
}

func effectSlotMatchesIntended(events []schemas.FactoryEvent, raw []byte) bool {
	digest := daemon.PlanReplyDigest(raw)
	intended := false
	for _, event := range events {
		if event.Type != schemas.FactoryEventEffectIntended {
			continue
		}
		intended = true
		if event.ContentDigest != digest {
			return false
		}
	}
	return intended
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
	progress.CommittedRound = payload.Round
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

func (s *Store) readAttemptProgress(
	ctx context.Context, runID leaf.RunID, progress *l1.StepProgress,
) (map[[2]int]bool, error) {
	terminals, err := s.readTerminalAttempts(ctx, runID)
	if err != nil {
		return nil, err
	}
	started, startedRounds, err := s.latestStartedAttempt(ctx, runID)
	if err != nil || started == nil {
		return startedRounds, err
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
		return startedRounds, nil
	}
	progress.TerminalAttemptID = started.payload.AttemptID
	progress.TerminalAttemptAction = found.action
	if found.action == attemptQuarantinedAct {
		progress.TerminalAttemptReason = found.reason
	}
	return startedRounds, nil
}

func (s *Store) latestStartedAttempt(
	ctx context.Context, runID leaf.RunID,
) (*startedAttempt, map[[2]int]bool, error) {
	rows, err := s.db.QueryContext(ctx, executionTraceQueryRowID, string(runID), executionStartedAction)
	if err != nil {
		return nil, nil, failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	var latest *startedAttempt
	startedRounds := map[[2]int]bool{}
	for rows.Next() {
		var rowID int64
		var raw string
		if err = rows.Scan(&rowID, &raw); err != nil {
			return nil, nil, failure(ctx, err, StoreNotJournal)
		}
		var payload executionStartedPayload
		if decodeErr := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); decodeErr != nil {
			return nil, nil, failure(ctx, decodeErr, StoreNotJournal)
		}
		if validateErr := validateExecutionStarted(payload, runID); validateErr != nil {
			return nil, nil, failure(ctx, validateErr, StoreNotJournal)
		}
		startedRounds[[2]int{payload.Step, payload.Round}] = true
		latest = &startedAttempt{rowID: rowID, payload: payload}
	}
	if err = rows.Err(); err != nil {
		return nil, nil, failure(ctx, err, StoreNotJournal)
	}
	return latest, startedRounds, nil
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

func (s *Store) readFixIterations(ctx context.Context, runID leaf.RunID, progress *l1.StepProgress) error {
	rows, err := s.db.QueryContext(ctx, executionTraceRows, string(runID), executionStepFailedAction)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if progress.FixIterations >= maxFixIterationRows {
			return failure(ctx, errors.New("too many execution.step.failed rows"), StoreNotJournal)
		}
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return failure(ctx, err, StoreNotJournal)
		}
		var payload executionStepFailedPayload
		if decodeErr := schemas.DecodeJSONStruct(
			[]byte(raw), &payload, schemas.DefaultLimits(), true,
		); decodeErr != nil {
			return failure(ctx, decodeErr, StoreNotJournal)
		}
		if payload.RunID != runID || payload.Step < 1 || payload.Round < 1 ||
			!validProgressReason(payload.Reason) {
			return failure(ctx, errors.New("invalid execution.step.failed payload"), StoreNotJournal)
		}
		progress.FixIterations++
	}
	if err = rows.Err(); err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	return nil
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

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// RecordPhoneBridgePingFailed is the log record of one failed park ping.
const RecordPhoneBridgePingFailed = "phone_bridge.ping_failed"

const (
	parkReasonApprovalBindingMissing = PlanReasonApprovalBindingMissing
	parkReasonEffectReconciliation   = "effect_reconciliation_required"
	parkReasonExportFailed           = "export_failed"
	parkReasonMaxBytes               = 128
	parkEscalationIDPrefix           = "esc-"
	parkReasonEffectFailed           = "effect_failed"
	parkReasonUnsupportedTreeEntry   = "unsupported_tree_entry"
	parkReasonMoveIgnored            = "move_destination_ignored"
	parkReasonTaskTooLarge           = "execution_task_too_large"
	parkReasonFixLimit               = "fix_limit"
)

// ParkWriterConfig carries the shared durable park writer dependencies.
type ParkWriterConfig struct {
	ExecutionRuntime
	Config func() PlanningConfigSnapshot
}

// ParkNotifier receives one notification for a run that parked just now.
// A notification failure is logged by the caller and never fails the park.
type ParkNotifier interface {
	NotifyParked(ctx context.Context, runID leaf.RunID) error
}

// ParkWriter writes one durable Parked transition with its escalation and selected security row.
type ParkWriter struct {
	cfg ParkWriterConfig

	mu       sync.Mutex
	notifier ParkNotifier
}

// NewParkWriter requires every dependency and returns ErrInvalidStartup without one.
func NewParkWriter(cfg ParkWriterConfig) (*ParkWriter, error) {
	if !cfg.valid(true) || cfg.Config == nil {
		return nil, ErrInvalidStartup
	}
	return &ParkWriter{cfg: cfg}, nil
}

// parkWriteError marks a park that was not written. A caller must not replace it with another park,
// because the second reason would hide the first.
type parkWriteError struct{ err error }

func (e *parkWriteError) Error() string { return e.err.Error() }
func (e *parkWriteError) Unwrap() error { return e.err }

// ParkStepRun parks an executing run once with a deterministic escalation and selected security row.
func (w *ParkWriter) ParkStepRun(
	ctx context.Context, runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
	security *schemas.SecurityEvent, extraEvents ...schemas.FactoryEvent,
) error {
	if err := w.parkStepRun(ctx, runID, reason, grant, security, extraEvents...); err != nil {
		return &parkWriteError{err: err}
	}
	return nil
}

func (w *ParkWriter) parkStepRun(
	ctx context.Context, runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
	security *schemas.SecurityEvent, extraEvents ...schemas.FactoryEvent,
) error {
	if w == nil {
		return ErrInvalidStartup
	}
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return err
	}
	if !validParkReason(reason) {
		return errors.New("invalid park reason")
	}
	target, err := w.loadParkTarget(ctx, runID)
	if err != nil {
		return err
	}
	if target.state == leaf.RunStateParked {
		return nil
	}
	escalation, err := w.buildParkEscalation(runID, reason, grant)
	if err != nil {
		return err
	}
	digest := target.digest
	if digest == "" {
		digest = PlanReplyDigest(escalation.raw)
	}
	result, err := target.directory.ParkForEscalation(
		ctx, digest, target.events, escalation.raw,
		leaf.DecisionID(escalation.decisionID), escalation.policyRevision,
	)
	if err != nil {
		return err
	}
	parkedNow, err := w.writeParkTx(ctx, runID, security, result, extraEvents...)
	if err != nil {
		return err
	}
	if parkedNow {
		w.cfg.Logger.Warn(RecordRunParked,
			fieldRunID, string(runID), fieldEscalationID, escalation.id,
			fieldEscalationKind, string(escalation.kind), fieldReasonCode, reason)
		w.notifyParked(ctx, runID)
	}
	return nil
}

// SetParkNotifier installs the optional park notifier. Production wiring
// calls it once before the daemon loop starts; a nil notifier disables the
// hook.
func (w *ParkWriter) SetParkNotifier(notifier ParkNotifier) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.notifier = notifier
}

// notifyParked invokes the installed notifier after a fresh park. A failure
// logs one bounded record and never replaces the durable park outcome.
func (w *ParkWriter) notifyParked(ctx context.Context, runID leaf.RunID) {
	w.mu.Lock()
	notifier := w.notifier
	w.mu.Unlock()
	if notifier == nil {
		return
	}
	if err := notifier.NotifyParked(ctx, runID); err != nil {
		w.cfg.Logger.Warn(RecordPhoneBridgePingFailed,
			fieldRunID, string(runID), fieldReasonCode, "notifier_failed")
	}
}

type parkTarget struct {
	directory *l1.RunDirectory
	digest    leaf.Digest
	events    []schemas.FactoryEvent
	state     leaf.RunState
}

func (w *ParkWriter) loadParkTarget(ctx context.Context, runID leaf.RunID) (parkTarget, error) {
	directory, err := w.cfg.Runs(runID)
	if err != nil {
		return parkTarget{}, err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return parkTarget{}, err
	}
	definition, err := directory.ReadRunContent(ctx, slot)
	var digest leaf.Digest
	if err != nil {
		if !slotListRefusal(err) {
			return parkTarget{}, err
		}
	} else {
		digest = PlanReplyDigest(definition)
	}
	events, err := w.readRunEvents(ctx, runID)
	if err != nil {
		return parkTarget{}, err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return parkTarget{}, err
	}
	return parkTarget{
		directory: directory, digest: digest, events: events, state: state,
	}, nil
}

type parkEscalation struct {
	id             string
	kind           leaf.EscalationKind
	raw            []byte
	decisionID     string
	policyRevision string
}

func (w *ParkWriter) buildParkEscalation(
	runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
) (parkEscalation, error) {
	id := deterministicEscalationID(runID, reason)
	decisionID, err := w.cfg.NewID()
	if err != nil {
		return parkEscalation{}, err
	}
	kind := parkEscalationKind(reason)
	raw, err := encodeEscalationRecord(schemas.Escalation{
		EscalationID: leaf.EscalationID(id), RunID: runID, Kind: kind,
		RequiredDecision: schemas.RequiredDecision{Gate: leaf.DecisionGatePlan},
		Context:          reason, Options: []string{}, NotDone: []string{},
	})
	if err != nil {
		return parkEscalation{}, err
	}
	return parkEscalation{
		id: id, kind: kind, raw: raw,
		decisionID:     decisionID,
		policyRevision: parkPolicyRevision(w.cfg.Config().Generation, grant),
	}, nil
}

func (w *ParkWriter) writeParkTx(
	ctx context.Context, runID leaf.RunID, security *schemas.SecurityEvent,
	result l0.EscalationRaiseResult, extraEvents ...schemas.FactoryEvent,
) (bool, error) {
	parkedNow := false
	_, err := w.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		alreadyParked, stateErr := w.alreadyParked(tx, runID)
		if stateErr != nil || alreadyParked {
			return stateErr
		}
		entries, entryErr := w.parkEntries(runID, result.RunEvent, extraEvents)
		if entryErr != nil {
			return entryErr
		}
		if appendErr := tx.AppendFactoryEvents(runID, entries); appendErr != nil {
			return appendErr
		}
		if appendErr := w.appendParkSecurity(tx, runID, security, result.Security); appendErr != nil {
			return appendErr
		}
		parkedNow = true
		return nil
	})
	return parkedNow, err
}

func (w *ParkWriter) alreadyParked(tx l1.JournalTx, runID leaf.RunID) (bool, error) {
	current, err := tx.RunEvents(runID)
	if err != nil {
		return false, err
	}
	state, err := l0.FoldRunState(runID, current)
	if err != nil {
		return false, err
	}
	return state == leaf.RunStateParked, nil
}

func (w *ParkWriter) parkEntries(
	runID leaf.RunID, parkEvent schemas.FactoryEvent, extraEvents []schemas.FactoryEvent,
) ([]l1.FactoryJournalEntry, error) {
	events := append(append([]schemas.FactoryEvent(nil), extraEvents...), parkEvent)
	entries := make([]l1.FactoryJournalEntry, 0, len(events))
	for _, event := range events {
		id, err := w.cfg.NewID()
		if err != nil {
			return nil, err
		}
		entries = append(entries, l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: w.cfg.Clock(),
			},
			Event: event,
		})
	}
	return entries, nil
}

func (w *ParkWriter) appendParkSecurity(
	tx l1.JournalTx, runID leaf.RunID, caller, result *schemas.SecurityEvent,
) error {
	selected := selectParkSecurity(caller, result)
	if selected == nil {
		return nil
	}
	input, err := l1.SecurityJournalInput(*selected)
	if err != nil {
		return err
	}
	id, err := w.cfg.NewID()
	if err != nil {
		return err
	}
	input.ID, input.TraceID = id, string(runID)
	input.Actor, input.Timestamp = handoffActor, w.cfg.Clock()
	input.Target = nil
	return tx.AppendInputs([]l1.JournalInput{input})
}

func (w *ParkWriter) readRunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	var events []schemas.FactoryEvent
	_, err := w.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		found, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		events = found
		return nil
	})
	return events, err
}

func selectParkSecurity(caller, result *schemas.SecurityEvent) *schemas.SecurityEvent {
	if caller != nil {
		return caller
	}
	return result
}

func deterministicEscalationID(runID leaf.RunID, reason string) string {
	sum := sha256.Sum256([]byte(string(runID) + "\x00" + reason))
	return parkEscalationIDPrefix + hex.EncodeToString(sum[:])
}

func parkEscalationKind(reason string) leaf.EscalationKind {
	switch reason {
	case parkReasonApprovalBindingMissing:
		return leaf.EscalationKindApprovalRequired
	case parkReasonEffectReconciliation:
		return leaf.EscalationKindOutcomeUnknown
	case parkReasonTamperRule:
		return leaf.EscalationKindTamperDetected
	case parkReasonFixLimit:
		return leaf.EscalationKindFixLimit
	default:
		return leaf.EscalationKindBlocked
	}
}

func parkPolicyRevision(generation string, grant schemas.ApprovalGrant) string {
	if grant.PolicyRevision != "" {
		return grant.PolicyRevision
	}
	return policyRevisionOf(generation)
}

func validParkReason(reason string) bool {
	return reason != "" && len(reason) <= parkReasonMaxBytes && validExecutionReportText(reason)
}

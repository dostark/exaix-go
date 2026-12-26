package l0

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Errors of the effect bookkeeping.
var (
	ErrEffectNotIntended       = errors.New("effect is not in the intended state")
	ErrEffectNotUnknown        = errors.New("effect is not in the outcome unknown state")
	ErrIllegalEffectTransition = errors.New("illegal effect transition")
	// ErrEffectSlotInvalid reports a missing, unreadable or tampered round effect slot, or one of another effect.
	ErrEffectSlotInvalid = errors.New("effect_slot_invalid")
)

// idempotencyDomain separates effect keys from every other digest of the system.
const idempotencyDomain = "exaix.effect.v1\x00"

// DeriveIdempotencyKey returns the lowercase hex SHA-256 key of an effect. It hashes a domain tag and then the run id,
// the operation id, the effect kind and the approved input digest. Each field has a 4 byte big endian length
// in front of it, so a shift of the boundary between two fields changes the key.
func DeriveIdempotencyKey(
	runID leaf.RunID, operationID leaf.OperationID, kind leaf.EffectKind, approvedInputDigest leaf.Digest,
) (string, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return "", invalidInput("%v", err)
	}
	if _, err := leaf.ParseOperationID(string(operationID)); err != nil {
		return "", invalidInput("%v", err)
	}
	if _, err := leaf.ParseEffectKind(string(kind)); err != nil {
		return "", invalidInput("%v", err)
	}
	if _, err := leaf.ParseDigest(string(approvedInputDigest)); err != nil {
		return "", invalidInput("approved input digest: %v", err)
	}
	hash := sha256.New()
	hash.Write([]byte(idempotencyDomain))
	for _, field := range []string{string(runID), string(operationID), string(kind), string(approvedInputDigest)} {
		var length [4]byte
		binary.BigEndian.PutUint32(length[:], uint32(len(field))) //nolint:gosec // The fields are short identifiers.
		hash.Write(length[:])
		hash.Write([]byte(field))
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// EffectState is the folded state of an effect. Known is false when the journal has no intent for it.
type EffectState struct {
	Known          bool
	Status         leaf.EffectStatus
	ObservedResult string
}

func isEffectEvent(event schemas.FactoryEvent) bool {
	return strings.HasPrefix(string(event.Type), "factory.effect.")
}

func effectTarget(event schemas.FactoryEvent) (leaf.EffectStatus, error) {
	switch event.Type {
	case schemas.FactoryEventEffectIntended:
		return leaf.EffectStatusIntended, nil
	case schemas.FactoryEventEffectOutcomeUnknown:
		return leaf.EffectStatusOutcomeUnknown, nil
	default:
	}
	if !event.EffectStatus.IsSet() || !event.ObservedResult.IsSet() {
		return "", invalidInput("effect event %q has no status or no observed result", event.Type)
	}
	return event.EffectStatus.Value, nil
}

// FoldEffectState returns the state of an effect after its journal events. The first event must be the intent,
// and every later move must be one that schemas.EffectStatusTransitions lists for that event type.
// An effect with an unknown outcome leaves that state only through the reconciled event.
func FoldEffectState(effectID leaf.EffectID, events []schemas.FactoryEvent) (EffectState, error) {
	var state EffectState
	for _, event := range events {
		if !isEffectEvent(event) || event.RecordID != string(effectID) {
			continue
		}
		target, err := effectTarget(event)
		if err != nil {
			return EffectState{}, err
		}
		if !state.Known {
			if event.Type != schemas.FactoryEventEffectIntended {
				return EffectState{}, fmt.Errorf("%w: %q before the intent", ErrIllegalEffectTransition, event.Type)
			}
			state = EffectState{Known: true, Status: target}
			continue
		}
		legal := slices.Contains(schemas.EffectStatusTransitions(), schemas.EffectTransition{
			From: state.Status, To: target, Event: event.Type,
		})
		if !legal {
			return EffectState{}, fmt.Errorf(
				"%w: %q to %q by %q", ErrIllegalEffectTransition, state.Status, target, event.Type)
		}
		state = EffectState{Known: true, Status: target, ObservedResult: event.ObservedResult.Value}
	}
	return state, nil
}

// EffectAction tells the caller what to do with an effect that it wants to dispatch.
type EffectAction string

// EffectAction values are the closed set of dispatch actions.
const (
	EffectActionExecute            EffectAction = "execute"
	EffectActionReturnRecorded     EffectAction = "return_recorded"
	EffectActionParkReconciliation EffectAction = "park_reconciliation"
)

// RecordedEffect is the result that the journal holds for a finished effect.
type RecordedEffect struct {
	Status         leaf.EffectStatus
	ObservedResult string
}

// EffectDispatchPlan is the decision on a dispatch. Event is the intent event for a first dispatch. Security is set
// when the effect parks. Recorded is set when the effect already finished.
type EffectDispatchPlan struct {
	Action   EffectAction
	Event    *schemas.FactoryEvent
	Security *schemas.SecurityEvent
	Recorded *RecordedEffect
}

// effectSecurityEvent builds the security event of an effect. The caller supplies the decision and the policy revision.
func effectSecurityEvent(
	outcome schemas.SecurityOutcome, cause string, effectID leaf.EffectID,
	decisionRef leaf.DecisionID, policyRevision string,
) (schemas.SecurityEvent, error) {
	return buildSecurityEvent(outcome, cause, schemas.Set(effectID), decisionRef, policyRevision)
}

// buildSecurityEvent builds a security event after it checks the decision reference and the policy revision.
func buildSecurityEvent(
	outcome schemas.SecurityOutcome, cause string, effectRef schemas.Field[leaf.EffectID],
	decisionRef leaf.DecisionID, policyRevision string,
) (schemas.SecurityEvent, error) {
	if _, err := leaf.ParseDecisionID(string(decisionRef)); err != nil {
		return schemas.SecurityEvent{}, invalidInput("%v", err)
	}
	if policyRevision == "" {
		return schemas.SecurityEvent{}, invalidInput("policy revision is empty")
	}
	return schemas.SecurityEvent{
		Version: 1, DecisionRef: decisionRef, EffectRef: effectRef, PolicyRevision: policyRevision,
		Outcome: outcome, Cause: cause,
	}, nil
}

func validateIntent(intent schemas.EffectIntent, contentDigest leaf.Digest) error {
	if _, err := leaf.ParseEffectID(string(intent.EffectID)); err != nil {
		return invalidInput("%v", err)
	}
	if intent.IdempotencyKey == "" {
		return invalidInput("effect idempotency key is empty")
	}
	if _, err := leaf.ParseDigest(string(contentDigest)); err != nil {
		return invalidInput("content digest: %v", err)
	}
	return nil
}

// PlanEffectDispatch decides what a dispatch of an effect does. A new effect executes and records its intent.
// A finished effect returns its recorded result and never executes again. An effect with an intent and no result,
// or with an unknown outcome, parks for reconciliation. A new grant or a new decision never erases an earlier intent.
func PlanEffectDispatch(
	intent schemas.EffectIntent, contentDigest leaf.Digest, priorEvents []schemas.FactoryEvent,
	decisionRef leaf.DecisionID, policyRevision string,
) (EffectDispatchPlan, error) {
	if err := validateIntent(intent, contentDigest); err != nil {
		return EffectDispatchPlan{}, err
	}
	state, err := FoldEffectState(intent.EffectID, priorEvents)
	if err != nil {
		return EffectDispatchPlan{}, err
	}
	switch {
	case !state.Known:
		event := schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectIntended, RecordID: string(intent.EffectID),
			ContentDigest: contentDigest,
		}
		return EffectDispatchPlan{Action: EffectActionExecute, Event: &event}, nil
	case state.Status == leaf.EffectStatusSucceeded || state.Status == leaf.EffectStatusFailed:
		return EffectDispatchPlan{
			Action: EffectActionReturnRecorded, Recorded: &RecordedEffect{state.Status, state.ObservedResult},
		}, nil
	}
	security, err := effectSecurityEvent(
		schemas.SecurityOutcomeUnknown, "effect outcome is unknown and needs reconciliation",
		intent.EffectID, decisionRef, policyRevision,
	)
	if err != nil {
		return EffectDispatchPlan{}, err
	}
	return EffectDispatchPlan{Action: EffectActionParkReconciliation, Security: &security}, nil
}

// EffectReport is what the caller observed about an effect. The observed result is a reference or a short text.
type EffectReport struct {
	Status         leaf.EffectStatus
	ObservedResult string
}

// RecordEffectOutcome records the observed outcome of an effect with an intent. A succeeded or failed report
// gives the finished event. An unknown report gives the outcome unknown event and a security event.
func RecordEffectOutcome(
	intent schemas.EffectIntent, contentDigest leaf.Digest, priorEvents []schemas.FactoryEvent, report EffectReport,
	decisionRef leaf.DecisionID, policyRevision string,
) (schemas.FactoryEvent, *schemas.SecurityEvent, error) {
	if err := validateIntent(intent, contentDigest); err != nil {
		return schemas.FactoryEvent{}, nil, err
	}
	state, err := FoldEffectState(intent.EffectID, priorEvents)
	if err != nil {
		return schemas.FactoryEvent{}, nil, err
	}
	if !state.Known || state.Status != leaf.EffectStatusIntended {
		return schemas.FactoryEvent{}, nil, ErrEffectNotIntended
	}
	base := schemas.FactoryEvent{Version: 1, RecordID: string(intent.EffectID), ContentDigest: contentDigest}
	switch report.Status {
	case leaf.EffectStatusSucceeded, leaf.EffectStatusFailed:
		if report.ObservedResult == "" {
			return schemas.FactoryEvent{}, nil, invalidInput("observed result is empty")
		}
		base.Type = schemas.FactoryEventEffectFinished
		base.EffectStatus = schemas.Set(report.Status)
		base.ObservedResult = schemas.Set(report.ObservedResult)
		return base, nil, nil
	case leaf.EffectStatusOutcomeUnknown:
		security, err := effectSecurityEvent(
			schemas.SecurityOutcomeUnknown, "effect outcome is unknown", intent.EffectID, decisionRef, policyRevision,
		)
		if err != nil {
			return schemas.FactoryEvent{}, nil, err
		}
		base.Type = schemas.FactoryEventEffectOutcomeUnknown
		return base, &security, nil
	case leaf.EffectStatusIntended:
	}
	return schemas.FactoryEvent{}, nil, invalidInput("effect status %q is not an outcome", report.Status)
}

// ReconcileEffect records the receipt that settles an effect with an unknown outcome. It is the only way out of
// that state. A succeeded receipt gives an approved security event and a failed receipt gives a denied one.
func ReconcileEffect(
	intent schemas.EffectIntent, contentDigest leaf.Digest, priorEvents []schemas.FactoryEvent, receipt EffectReport,
	decisionRef leaf.DecisionID, policyRevision string,
) (schemas.FactoryEvent, schemas.SecurityEvent, error) {
	if err := validateIntent(intent, contentDigest); err != nil {
		return schemas.FactoryEvent{}, schemas.SecurityEvent{}, err
	}
	state, err := FoldEffectState(intent.EffectID, priorEvents)
	if err != nil {
		return schemas.FactoryEvent{}, schemas.SecurityEvent{}, err
	}
	if !state.Known || state.Status != leaf.EffectStatusOutcomeUnknown {
		return schemas.FactoryEvent{}, schemas.SecurityEvent{}, ErrEffectNotUnknown
	}
	outcome := schemas.SecurityOutcomeApproved
	switch receipt.Status {
	case leaf.EffectStatusSucceeded:
	case leaf.EffectStatusFailed:
		outcome = schemas.SecurityOutcomeDenied
	case leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown:
		return schemas.FactoryEvent{}, schemas.SecurityEvent{},
			invalidInput("receipt status %q does not settle", receipt.Status)
	default:
		return schemas.FactoryEvent{}, schemas.SecurityEvent{},
			invalidInput("receipt status %q does not settle", receipt.Status)
	}
	if receipt.ObservedResult == "" {
		return schemas.FactoryEvent{}, schemas.SecurityEvent{}, invalidInput("observed result is empty")
	}
	security, err := effectSecurityEvent(
		outcome, "reconciliation receipt settled the effect", intent.EffectID, decisionRef, policyRevision)
	if err != nil {
		return schemas.FactoryEvent{}, schemas.SecurityEvent{}, err
	}
	event := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectReconciled, RecordID: string(intent.EffectID),
		ContentDigest: contentDigest, EffectStatus: schemas.Set(receipt.Status),
		ObservedResult: schemas.Set(receipt.ObservedResult),
	}
	return event, security, nil
}

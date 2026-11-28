package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyState            = "state"
	keyEscalationDigest = "escalation_digest"
	keyObservedResult   = "observed_result"
	keyResolvedBy       = "resolved_by"
)

// FactoryEventType names the dotted journal action type for a Factory state change.
type FactoryEventType string

// FactoryEventType values define the closed set of Factory journal transition events.
const (
	FactoryEventRunStateChanged      FactoryEventType = "factory.run.state_changed"
	FactoryEventDecisionRecorded     FactoryEventType = "factory.decision.recorded"
	FactoryEventDecisionConsumed     FactoryEventType = "factory.decision.consumed"
	FactoryEventGrantStateChanged    FactoryEventType = "factory.grant.state_changed"
	FactoryEventEffectIntended       FactoryEventType = "factory.effect.intended"
	FactoryEventEffectFinished       FactoryEventType = "factory.effect.finished"
	FactoryEventEffectOutcomeUnknown FactoryEventType = "factory.effect.outcome_unknown"
	FactoryEventEffectReconciled     FactoryEventType = "factory.effect.reconciled"
	FactoryEventEscalationResolved   FactoryEventType = "factory.escalation.resolved"
	FactoryEventReachabilityRecorded FactoryEventType = "factory.reachability.recorded"
	FactoryEventReachabilityWired    FactoryEventType = "factory.reachability.wired"
)

// FactoryEventTypes returns the closed set of Factory transition event types.
func FactoryEventTypes() []FactoryEventType {
	return []FactoryEventType{
		FactoryEventRunStateChanged, FactoryEventDecisionRecorded, FactoryEventDecisionConsumed,
		FactoryEventGrantStateChanged, FactoryEventEffectIntended, FactoryEventEffectFinished,
		FactoryEventEffectOutcomeUnknown, FactoryEventEffectReconciled, FactoryEventEscalationResolved,
		FactoryEventReachabilityRecorded, FactoryEventReachabilityWired,
	}
}

// ParseFactoryEventType validates a FactoryEventType string.
func ParseFactoryEventType(raw string) (FactoryEventType, error) {
	return parseLocalEnum("factory event type", raw,
		FactoryEventRunStateChanged, FactoryEventDecisionRecorded, FactoryEventDecisionConsumed,
		FactoryEventGrantStateChanged, FactoryEventEffectIntended, FactoryEventEffectFinished,
		FactoryEventEffectOutcomeUnknown, FactoryEventEffectReconciled, FactoryEventEscalationResolved,
		FactoryEventReachabilityRecorded, FactoryEventReachabilityWired,
	)
}

// FactoryEvent is version 1 of a Factory journal transition event. Each event names the record it
// changes and carries the digest of the content file it refers to. It copies no other content field.
type FactoryEvent struct {
	Version          int
	Type             FactoryEventType
	RecordID         string
	ContentDigest    leaf.Digest
	EscalationID     Field[leaf.EscalationID]
	EscalationDigest Field[leaf.Digest]
	RunState         Field[leaf.RunState]
	GrantState       Field[leaf.ApprovalGrantState]
	EffectStatus     Field[leaf.EffectStatus]
	ObservedResult   Field[string]
	Outcome          Field[leaf.DecisionOutcome]
	ResolvedBy       Field[leaf.SubjectID]
	RunID            Field[leaf.RunID]
}

// DecodeFactoryEvent decodes a Factory journal transition event under limits.
func DecodeFactoryEvent(raw []byte, limits Limits) (FactoryEvent, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return FactoryEvent{}, err
	}
	return decodeFactoryEventValue(val, nil)
}

func factoryEventKeys(eventType FactoryEventType) []string {
	base := []string{keyEventVersion, keyType, keyRecordID, keyContentDigest}
	switch eventType {
	case FactoryEventRunStateChanged:
		return append(base, keyState, keyEscalationID, keyEscalationDigest)
	case FactoryEventGrantStateChanged:
		return append(base, keyState)
	case FactoryEventEffectFinished, FactoryEventEffectReconciled:
		return append(base, keyStatus, keyObservedResult)
	case FactoryEventEscalationResolved:
		return append(base, keyOutcomeRecord, keyResolvedBy)
	case FactoryEventReachabilityRecorded, FactoryEventReachabilityWired:
		return append(base, keyRunID)
	default:
		return base
	}
}

func decodeFactoryEventValue(val Value, base Path) (FactoryEvent, error) {
	if val.Kind != KindMap {
		return FactoryEvent{}, &ValidationError{
			Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}},
		}
	}
	eventType, issues := requireEnum(val.Fields, keyType, ParseFactoryEventType, base, nil)
	if len(issues) > 0 {
		return FactoryEvent{}, &ValidationError{Issues: issues}
	}
	kept, issues := decodeObjectKeys(val, factoryEventKeys(eventType), UnknownKeysStrict, base)
	out := FactoryEvent{Type: eventType}
	out.Version, issues = requireSchemaVersion(kept, keyEventVersion, base, issues)
	out.RecordID, issues = requireEventRecordID(kept, eventType, base, issues)
	out.ContentDigest, issues = requireDigest(kept, keyContentDigest, base, issues)
	out, issues = decodeFactoryEventPayload(kept, out, base, issues)
	if len(issues) > 0 {
		return FactoryEvent{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requireEventRecordID(
	kept map[string]Value,
	eventType FactoryEventType,
	base Path,
	issues []Issue,
) (string, []Issue) {
	switch eventType {
	case FactoryEventRunStateChanged:
		id, next := requireEnum(kept, keyRecordID, leaf.ParseRunID, base, issues)
		return string(id), next
	case FactoryEventDecisionRecorded, FactoryEventDecisionConsumed:
		id, next := requireEnum(kept, keyRecordID, leaf.ParseDecisionID, base, issues)
		return string(id), next
	case FactoryEventGrantStateChanged:
		id, next := requireEnum(kept, keyRecordID, leaf.ParseGrantID, base, issues)
		return string(id), next
	case FactoryEventEffectIntended, FactoryEventEffectFinished,
		FactoryEventEffectOutcomeUnknown, FactoryEventEffectReconciled:
		id, next := requireEnum(kept, keyRecordID, leaf.ParseEffectID, base, issues)
		return string(id), next
	case FactoryEventEscalationResolved:
		id, next := requireEnum(kept, keyRecordID, leaf.ParseEscalationID, base, issues)
		return string(id), next
	case FactoryEventReachabilityRecorded, FactoryEventReachabilityWired:
		id, next := requirePatternString(kept, keyRecordID, reachabilityKeyPattern, base, issues)
		return id, next
	default:
		return "", issues
	}
}

func decodeFactoryEventPayload(
	kept map[string]Value,
	out FactoryEvent,
	base Path,
	issues []Issue,
) (FactoryEvent, []Issue) {
	switch out.Type {
	case FactoryEventRunStateChanged:
		return decodeRunStatePayload(kept, out, base, issues)
	case FactoryEventGrantStateChanged:
		state, next := requireEnum(kept, keyState, leaf.ParseApprovalGrantState, base, issues)
		if len(next) == len(issues) {
			out.GrantState = Set(state)
		}
		return out, next
	case FactoryEventEffectFinished, FactoryEventEffectReconciled:
		return decodeEffectResultPayload(kept, out, base, issues)
	case FactoryEventEscalationResolved:
		return decodeEscalationResolvedPayload(kept, out, base, issues)
	case FactoryEventReachabilityRecorded, FactoryEventReachabilityWired:
		runID, next := requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
		if len(next) == len(issues) {
			out.RunID = Set(runID)
		}
		return out, next
	default:
		return out, issues
	}
}

func decodeEffectResultPayload(
	kept map[string]Value,
	out FactoryEvent,
	base Path,
	issues []Issue,
) (FactoryEvent, []Issue) {
	status, next := requireEnum(kept, keyStatus, parseFinishedEffectStatus, base, issues)
	if len(next) == len(issues) {
		out.EffectStatus = Set(status)
	}
	issues = next
	result, next := requireBounded(kept, keyObservedResult, 1, 0, base, issues)
	if len(next) == len(issues) {
		out.ObservedResult = Set(result)
	}
	return out, next
}

func decodeEscalationResolvedPayload(
	kept map[string]Value,
	out FactoryEvent,
	base Path,
	issues []Issue,
) (FactoryEvent, []Issue) {
	outcome, next := requireEnum(kept, keyOutcomeRecord, leaf.ParseDecisionOutcome, base, issues)
	if len(next) == len(issues) {
		out.Outcome = Set(outcome)
	}
	issues = next
	actor, next := requireEnum(kept, keyResolvedBy, leaf.ParseSubjectID, base, issues)
	if len(next) == len(issues) {
		out.ResolvedBy = Set(actor)
	}
	return out, next
}

// parseFinishedEffectStatus accepts only known terminal effect outcomes.
func parseFinishedEffectStatus(raw string) (leaf.EffectStatus, error) {
	return parseLocalEnum("finished effect status", raw, leaf.EffectStatusSucceeded, leaf.EffectStatusFailed)
}

func decodeRunStatePayload(kept map[string]Value, out FactoryEvent, base Path, issues []Issue) (FactoryEvent, []Issue) {
	state, issues := requireEnum(kept, keyState, leaf.ParseRunState, base, issues)
	out.RunState = Set(state)
	_, hasID := kept[keyEscalationID]
	_, hasDigest := kept[keyEscalationDigest]
	if !hasID && !hasDigest {
		return out, issues
	}
	if state != leaf.RunStateParked && state != leaf.RunStateEscalated {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyState)), Code: IssueInvalidValue,
			Message: "only a parked or escalated run can reference an escalation",
		})
	}
	id, issues := requireEnum(kept, keyEscalationID, leaf.ParseEscalationID, base, issues)
	digest, issues := requireDigest(kept, keyEscalationDigest, base, issues)
	out.EscalationID, out.EscalationDigest = Set(id), Set(digest)
	return out, issues
}

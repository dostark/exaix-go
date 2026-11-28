package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyRequiredDecision = "required_decision"
	keyContextRecord    = "context"
	keyOptions          = "options"
	keyNotDone          = "not_done"
)

// RequiredDecision names the decision that an escalation waits for.
type RequiredDecision struct {
	Gate       leaf.DecisionGate
	DecisionID Field[leaf.DecisionID]
}

// Escalation is a durable, write-once request for a decision. It always names the decision it
// needs. Its resolution is recorded as a journal event.
type Escalation struct {
	EscalationID     leaf.EscalationID
	RunID            leaf.RunID
	Kind             leaf.EscalationKind
	RequiredDecision RequiredDecision
	Context          string
	Options          []string
	NotDone          []string
}

// DecodeEscalation decodes a persisted escalation under limits.
func DecodeEscalation(raw []byte, limits Limits) (Escalation, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Escalation{}, err
	}
	return decodeEscalationValue(val, nil)
}

func decodeRequiredDecisionValue(val Value, base Path) (RequiredDecision, error) {
	kept, issues := decodeObjectKeys(val, []string{keyGate, keyDecisionID}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RequiredDecision{}, &ValidationError{Issues: issues}
	}
	var out RequiredDecision
	out.Gate, issues = requireEnum(kept, keyGate, leaf.ParseDecisionGate, base, issues)
	out.DecisionID, issues = optionalEnumField(kept, keyDecisionID, leaf.ParseDecisionID, base, issues)
	if len(issues) > 0 {
		return RequiredDecision{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func escalationKeys() []string {
	return []string{
		keySchemaVersion, keyEscalationID, keyRunID, keyKindRecord, keyRequiredDecision, keyContextRecord, keyOptions,
		keyNotDone,
	}
}

func decodeEscalationValue(val Value, base Path) (Escalation, error) {
	kept, issues := decodeObjectKeys(val, escalationKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Escalation{}, &ValidationError{Issues: issues}
	}
	var out Escalation
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.EscalationID, issues = requireEnum(kept, keyEscalationID, leaf.ParseEscalationID, base, issues)
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	out.Kind, issues = requireEnum(kept, keyKindRecord, leaf.ParseEscalationKind, base, issues)
	out.RequiredDecision, issues = decodeRequiredObject(
		kept, keyRequiredDecision, base, decodeRequiredDecisionValue, issues,
	)
	if out.Kind.RequiresPlanning() && !out.RequiredDecision.DecisionID.IsSet() {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyRequiredDecision)).Append(KeySeg(keyDecisionID)),
			Code: IssueInvalidValue, Message: "a planning escalation requires a decision ID",
		})
	}
	out.Context, issues = requireBounded(kept, keyContextRecord, 1, 0, base, issues)
	out.Options, issues = optionalStringSliceDefault(kept, keyOptions, []string{}, base, issues)
	out.NotDone, issues = optionalStringSliceDefault(kept, keyNotDone, []string{}, base, issues)
	if len(issues) > 0 {
		return Escalation{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

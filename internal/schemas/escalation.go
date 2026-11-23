package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEscalationID     = "escalation_id"
	keyRequiredDecision = "required_decision"
	keyContextRecord    = "context"
	keyOptions          = "options"
	keyNotDone          = "not_done"
	keyResolution       = "resolution"
	keyResolvedBy       = "resolved_by"
	keyResolvedAt       = "resolved_at"
)

// RequiredDecision names the decision that an escalation waits for.
type RequiredDecision struct {
	Gate       leaf.DecisionGate
	DecisionID Field[leaf.DecisionID]
}

// EscalationResolution records how an escalation ended.
type EscalationResolution struct {
	Outcome    leaf.DecisionOutcome
	ResolvedBy leaf.SubjectID
	ResolvedAt string
}

// Escalation is a durable request for a decision. It always names the decision it needs.
type Escalation struct {
	EscalationID     leaf.EscalationID
	RunID            leaf.RunID
	Kind             leaf.EscalationKind
	RequiredDecision RequiredDecision
	Context          string
	Options          []string
	NotDone          []string
	Resolution       Field[EscalationResolution]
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

func decodeResolutionValue(val Value, base Path) (EscalationResolution, error) {
	known := []string{keyOutcomeRecord, keyResolvedBy, keyResolvedAt}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return EscalationResolution{}, &ValidationError{Issues: issues}
	}
	var out EscalationResolution
	out.Outcome, issues = requireEnum(kept, keyOutcomeRecord, leaf.ParseDecisionOutcome, base, issues)
	out.ResolvedBy, issues = requireEnum(kept, keyResolvedBy, leaf.ParseSubjectID, base, issues)
	out.ResolvedAt, issues = requireDateTime(kept, keyResolvedAt, base, issues)
	if len(issues) > 0 {
		return EscalationResolution{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func escalationKeys() []string {
	return []string{
		keySchemaVersion, keyEscalationID, keyRunID, keyKindRecord, keyRequiredDecision, keyContextRecord, keyOptions,
		keyNotDone, keyResolution,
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
	out.Context, issues = requireBounded(kept, keyContextRecord, 1, 0, base, issues)
	out.Options, issues = optionalStringSliceDefault(kept, keyOptions, []string{}, base, issues)
	out.NotDone, issues = optionalStringSliceDefault(kept, keyNotDone, []string{}, base, issues)
	out.Resolution, issues = optionalDecoded(kept, keyResolution, base, decodeResolutionValue, issues)
	if len(issues) > 0 {
		return Escalation{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

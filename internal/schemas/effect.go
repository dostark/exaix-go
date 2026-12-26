package schemas

import (
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEffectID         = "effect_id"
	keyIdempotencyKey   = "idempotency_key"
	keyPreconditions    = "preconditions"
	keyPinnedCommitDate = "pinned_commit_date"
	keyValueRecord      = "value"
)

// EffectPrecondition is a condition that must hold when an effect runs, such as the expected old ref.
type EffectPrecondition struct {
	Name  string
	Value string
}

// EffectIntent is a write-once side effect recorded before dispatch. EffectID is the logical
// identity of the effect, and IdempotencyKey makes a retry observable once. Status and observed
// results derive from journal events.
type EffectIntent struct {
	EffectID         leaf.EffectID
	RunID            leaf.RunID
	OperationID      leaf.OperationID
	IdempotencyKey   string
	Kind             leaf.EffectKind
	Preconditions    []EffectPrecondition
	PinnedCommitDate Field[string]
}

// DecodeEffectIntent decodes a persisted effect intent under limits.
func DecodeEffectIntent(raw []byte, limits Limits) (EffectIntent, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return EffectIntent{}, err
	}
	return decodeEffectIntentValue(val, nil)
}

func decodeEffectPreconditionValue(val Value, base Path) (EffectPrecondition, error) {
	kept, issues := decodeObjectKeys(val, []string{keyName, keyValueRecord}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return EffectPrecondition{}, &ValidationError{Issues: issues}
	}
	var out EffectPrecondition
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Value, issues = requireString(kept, keyValueRecord, base, issues)
	if len(issues) > 0 {
		return EffectPrecondition{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func effectIntentKeys() []string {
	return []string{
		keySchemaVersion, keyEffectID, keyRunID, keyOperationID, keyIdempotencyKey, keyKindRecord,
		keyPreconditions, keyPinnedCommitDate,
	}
}

func decodeEffectIntentValue(val Value, base Path) (EffectIntent, error) {
	kept, issues := decodeObjectKeys(val, effectIntentKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return EffectIntent{}, &ValidationError{Issues: issues}
	}
	var out EffectIntent
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.EffectID, issues = requireEnum(kept, keyEffectID, leaf.ParseEffectID, base, issues)
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	out.OperationID, issues = requireEnum(kept, keyOperationID, leaf.ParseOperationID, base, issues)
	out.IdempotencyKey, issues = requireBounded(kept, keyIdempotencyKey, 1, 0, base, issues)
	out.Kind, issues = requireEnum(kept, keyKindRecord, leaf.ParseEffectKind, base, issues)
	out.Preconditions = []EffectPrecondition{}
	if pv, ok := kept[keyPreconditions]; ok {
		out.Preconditions, issues = decodeList(
			pv, base.Append(KeySeg(keyPreconditions)), decodeEffectPreconditionValue, issues,
		)
	}
	out.PinnedCommitDate, issues = optionalDateTime(kept, keyPinnedCommitDate, base, issues)
	if len(issues) > 0 {
		return EffectIntent{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

type effectPreconditionRecord struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func validateEffectIntentText(intent EffectIntent) error {
	values := []string{
		string(intent.EffectID), string(intent.RunID), string(intent.OperationID),
		intent.IdempotencyKey, string(intent.Kind),
	}
	for _, precondition := range intent.Preconditions {
		values = append(values, precondition.Name, precondition.Value)
	}
	if intent.PinnedCommitDate.IsSet() {
		values = append(values, intent.PinnedCommitDate.Value)
	}
	for _, value := range values {
		if !utf8.ValidString(value) {
			return invalidSchemaValue("effect intent text")
		}
	}
	return nil
}

// EncodeEffectIntent emits the canonical bytes of one effect intent.
func EncodeEffectIntent(intent EffectIntent) ([]byte, error) {
	if err := validateEffectIntentText(intent); err != nil {
		return nil, err
	}
	preconditions := make([]effectPreconditionRecord, len(intent.Preconditions))
	for index, precondition := range intent.Preconditions {
		preconditions[index] = effectPreconditionRecord(precondition)
	}
	fields := []encodeField{
		fieldValue(keySchemaVersion, supportedSchemaVersion),
		fieldValue(keyEffectID, string(intent.EffectID)),
		fieldValue(keyRunID, string(intent.RunID)),
		fieldValue(keyOperationID, string(intent.OperationID)),
		fieldValue(keyIdempotencyKey, intent.IdempotencyKey),
		fieldValue(keyKindRecord, string(intent.Kind)),
		fieldValue(keyPreconditions, preconditions),
		fieldOf(keyPinnedCommitDate, intent.PinnedCommitDate),
	}
	return encodeValidated(fields, func(raw []byte) error {
		_, err := DecodeEffectIntent(raw, DefaultLimits())
		return err
	})
}

// EffectTransition is one allowed move of the effect status state machine, tagged with its event.
type EffectTransition struct {
	From  leaf.EffectStatus
	To    leaf.EffectStatus
	Event FactoryEventType
}

// EffectStatusTransitions lists the allowed moves for an effect as data. An effect with an unknown
// outcome leaves that state only through reconciliation.
func EffectStatusTransitions() []EffectTransition {
	return []EffectTransition{
		{leaf.EffectStatusIntended, leaf.EffectStatusSucceeded, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusFailed, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown, FactoryEventEffectOutcomeUnknown},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusSucceeded, FactoryEventEffectReconciled},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusFailed, FactoryEventEffectReconciled},
	}
}

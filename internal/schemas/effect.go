package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEffectID         = "effect_id"
	keyIdempotencyKey   = "idempotency_key"
	keyPreconditions    = "preconditions"
	keyPinnedCommitDate = "pinned_commit_date"
	keyObservedResult   = "observed_result"
	keyValueRecord      = "value"
)

// EffectPrecondition is a condition that must hold when an effect runs, such as the expected old ref.
type EffectPrecondition struct {
	Name  string
	Value string
}

// EffectIntent is a side effect that is recorded before it runs. EffectID is the logical identity of the
// effect, and IdempotencyKey is what makes a retry observable once.
type EffectIntent struct {
	EffectID         leaf.EffectID
	RunID            leaf.RunID
	OperationID      leaf.OperationID
	IdempotencyKey   string
	Kind             leaf.EffectKind
	Status           leaf.EffectStatus
	Preconditions    []EffectPrecondition
	PinnedCommitDate Field[string]
	ObservedResult   Field[string]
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
		keySchemaVersion, keyEffectID, keyRunID, keyOperationID, keyIdempotencyKey, keyKindRecord, keyStatus,
		keyPreconditions, keyPinnedCommitDate, keyObservedResult,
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
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParseEffectStatus, base, issues)
	out.Preconditions = []EffectPrecondition{}
	if pv, ok := kept[keyPreconditions]; ok {
		out.Preconditions, issues = decodeList(
			pv, base.Append(KeySeg(keyPreconditions)), decodeEffectPreconditionValue, issues,
		)
	}
	out.PinnedCommitDate, issues = optionalDateTime(kept, keyPinnedCommitDate, base, issues)
	out.ObservedResult, issues = optionalStringField(kept, keyObservedResult, base, issues)
	if len(issues) == 0 {
		issues = validateEffectResult(out, base)
	}
	if len(issues) > 0 {
		return EffectIntent{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// validateEffectResult requires an observed result exactly when the effect ended with a known outcome.
func validateEffectResult(effect EffectIntent, base Path) []Issue {
	path := base.Append(KeySeg(keyObservedResult))
	known := effect.Status == leaf.EffectStatusSucceeded || effect.Status == leaf.EffectStatusFailed
	switch {
	case known && !effect.ObservedResult.IsSet():
		return []Issue{{Path: path, Code: IssueCustom, Message: "a finished effect must record its observed result"}}
	case !known && effect.ObservedResult.IsSet():
		return []Issue{{Path: path, Code: IssueCustom, Message: "an effect without a known outcome records no result"}}
	}
	return nil
}

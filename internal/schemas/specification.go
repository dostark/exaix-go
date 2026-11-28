package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keySupersedesDigest = "supersedes_digest"
	keyProblem          = "problem"
	keyDecisionKey      = "key"
	keyCriterionIDs     = "criterion_ids"
	keyADRCandidates    = "adr_candidates"
)

// SpecificationDecisionStatus is the state of one entry in a Specification decision ledger.
type SpecificationDecisionStatus string

// SpecificationDecisionStatus values are the closed set of ledger states.
const (
	SpecificationDecisionFact       SpecificationDecisionStatus = "fact"
	SpecificationDecisionDecision   SpecificationDecisionStatus = "decision"
	SpecificationDecisionAssumption SpecificationDecisionStatus = "assumption"
	SpecificationDecisionPending    SpecificationDecisionStatus = "pending"
)

// ParseSpecificationDecisionStatus validates a SpecificationDecisionStatus string.
func ParseSpecificationDecisionStatus(raw string) (SpecificationDecisionStatus, error) {
	return parseLocalEnum(
		"specification decision status", raw,
		SpecificationDecisionFact, SpecificationDecisionDecision,
		SpecificationDecisionAssumption, SpecificationDecisionPending,
	)
}

// SpecificationDecision is one immutable entry of a Specification decision ledger.
type SpecificationDecision struct {
	Key    string
	Status SpecificationDecisionStatus
	Text   string
}

// Specification is one immutable Factory Specification revision. A revision that supersedes
// another carries the digest of that earlier revision. The active head is the review result.
type Specification struct {
	SpecificationID  leaf.SpecificationID
	RequestID        leaf.RequestID
	SupersedesDigest Field[leaf.Digest]
	Problem          string
	Scope            RequestScope
	Decisions        []SpecificationDecision
	CriterionIDs     []leaf.CriterionID
	ADRCandidates    Field[[]string]
}

func registerFactoryDecoders(registry map[string]Decoder) {
	registry["factory.Specification"] = structuredDecoder(decodeSpecificationValue)
	registerFactoryRequestDecoders(registry)
	registerChildDecisionDecoders(registry)
	registerPhaseDecoders(registry)
}

// DecodeSpecification decodes one persisted Specification revision under limits.
func DecodeSpecification(raw []byte, limits Limits) (Specification, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Specification{}, err
	}
	return decodeSpecificationValue(val, nil)
}

func specificationKeys() []string {
	return []string{
		keySchemaVersion, keySpecificationID, keyRequestIDMem, keySupersedesDigest, keyProblem,
		keyScope, keyDecisions, keyCriterionIDs, keyADRCandidates,
	}
}

func decodeSpecificationValue(val Value, base Path) (Specification, error) {
	kept, issues := decodeObjectKeys(val, specificationKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Specification{}, &ValidationError{Issues: issues}
	}
	var out Specification
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.SpecificationID, issues = requireEnum(kept, keySpecificationID, leaf.ParseSpecificationID, base, issues)
	out.RequestID, issues = requireEnum(kept, keyRequestIDMem, leaf.ParseRequestID, base, issues)
	out.SupersedesDigest, issues = optionalDigest(kept, keySupersedesDigest, base, issues)
	out.Problem, issues = requireBounded(kept, keyProblem, 1, 0, base, issues)
	out.Scope, issues = decodeRequiredObject(kept, keyScope, base, decodeSpecificationScope, issues)
	out.Decisions, issues = decodeDecisionLedger(kept, base, issues)
	out.CriterionIDs, issues = decodeCriterionIDs(kept, base, issues)
	out.ADRCandidates, issues = optionalStringList(kept, keyADRCandidates, base, issues)
	if len(issues) > 0 {
		return Specification{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// optionalDigest reads an optional digest field and keeps the presence state.
func optionalDigest(
	fields map[string]Value, key string, base Path, issues []Issue,
) (Field[leaf.Digest], []Issue) {
	return optionalDecoded(fields, key, base, func(v Value, p Path) (leaf.Digest, error) {
		digest, errs := parseDigestValue(v, p)
		if len(errs) > 0 {
			return "", &ValidationError{Issues: errs}
		}
		return digest, nil
	}, issues)
}

func decodeSpecificationScope(val Value, base Path) (RequestScope, error) {
	kept, issues := decodeObjectKeys(val, []string{keyIncludes, keyExcludes}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RequestScope{}, &ValidationError{Issues: issues}
	}
	var out RequestScope
	out.Includes, issues = requireStringSlice(kept, keyIncludes, base, issues)
	out.Excludes, issues = requireStringSlice(kept, keyExcludes, base, issues)
	if len(issues) > 0 {
		return RequestScope{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSpecificationDecision(val Value, base Path) (SpecificationDecision, error) {
	kept, issues := decodeObjectKeys(val, []string{keyDecisionKey, keyStatus, keyText}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return SpecificationDecision{}, &ValidationError{Issues: issues}
	}
	var out SpecificationDecision
	out.Key, issues = requireBounded(kept, keyDecisionKey, 1, 0, base, issues)
	out.Status, issues = requireEnum(kept, keyStatus, ParseSpecificationDecisionStatus, base, issues)
	out.Text, issues = requireBounded(kept, keyText, 1, 0, base, issues)
	if len(issues) > 0 {
		return SpecificationDecision{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeDecisionLedger(kept map[string]Value, base Path, issues []Issue) ([]SpecificationDecision, []Issue) {
	path := base.Append(KeySeg(keyDecisions))
	decisions, next := decodeRequiredList(kept, keyDecisions, base, decodeSpecificationDecision, issues)
	if len(next) > len(issues) {
		return nil, next
	}
	seen := make(map[string]struct{}, len(decisions))
	for _, decision := range decisions {
		if _, exists := seen[decision.Key]; exists {
			return nil, append(next, Issue{Path: path, Code: IssueInvalidValue, Message: "repeated decision key"})
		}
		seen[decision.Key] = struct{}{}
	}
	return decisions, next
}

func decodeCriterionIDItem(item Value, path Path) (leaf.CriterionID, error) {
	return parseEnumField(item, path, leaf.ParseCriterionID)
}

func decodeCriterionIDs(kept map[string]Value, base Path, issues []Issue) ([]leaf.CriterionID, []Issue) {
	path := base.Append(KeySeg(keyCriterionIDs))
	ids, next := decodeRequiredList(kept, keyCriterionIDs, base, decodeCriterionIDItem, issues)
	if len(next) > len(issues) {
		return nil, next
	}
	if len(ids) == 0 {
		return nil, append(next, Issue{Path: path, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
	}
	seen := make(map[leaf.CriterionID]struct{}, len(ids))
	for _, id := range ids {
		if _, exists := seen[id]; exists {
			return nil, append(next, Issue{Path: path, Code: IssueInvalidValue, Message: "repeated criterion ID"})
		}
		seen[id] = struct{}{}
	}
	return ids, next
}

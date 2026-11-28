package schemas

import (
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keySpecificationDigest = "specification_digest"
	keyOwner               = "owner"
	keyParentRequest       = "parent_request_id"
	keyDesignRefs          = "design_refs"
)

// Phase is one optional sequential delivery slice of a Specification. It is immutable content.
// The active plan digest stays in the plan slot and its journaled decision, outside this type.
type Phase struct {
	PhaseID             leaf.PhaseID
	SpecificationID     leaf.SpecificationID
	SpecificationDigest leaf.Digest
	DependsOn           []leaf.PhaseID
	Owner               leaf.SubjectID
	ParentRequestID     leaf.RequestID
	DesignRefs          Field[[]string]
}

func registerPhaseDecoders(registry map[string]Decoder) {
	registry["factory.Phase"] = structuredDecoder(decodePhaseValue)
}

// DecodePhase decodes one persisted Phase under limits.
func DecodePhase(raw []byte, limits Limits) (Phase, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Phase{}, err
	}
	return decodePhaseValue(val, nil)
}

func phaseKeys() []string {
	return []string{
		keySchemaVersion, keyPhaseID, keySpecificationID, keySpecificationDigest, keyRequestDependsOn,
		keyOwner, keyParentRequest, keyDesignRefs,
	}
}

func decodePhaseValue(val Value, base Path) (Phase, error) {
	kept, issues := decodeObjectKeys(val, phaseKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Phase{}, &ValidationError{Issues: issues}
	}
	var out Phase
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.PhaseID, issues = requireEnum(kept, keyPhaseID, leaf.ParsePhaseID, base, issues)
	out.SpecificationID, issues = requireEnum(kept, keySpecificationID, leaf.ParseSpecificationID, base, issues)
	out.SpecificationDigest, issues = requireDigest(kept, keySpecificationDigest, base, issues)
	out.DependsOn, issues = decodePhaseDependencies(kept, base, issues)
	out.Owner, issues = requireEnum(kept, keyOwner, leaf.ParseSubjectID, base, issues)
	out.ParentRequestID, issues = requireEnum(kept, keyParentRequest, leaf.ParseRequestID, base, issues)
	out.DesignRefs, issues = optionalStringList(kept, keyDesignRefs, base, issues)
	if len(issues) > 0 {
		return Phase{}, &ValidationError{Issues: issues}
	}
	if slices.Contains(out.DependsOn, out.PhaseID) {
		return Phase{}, &ValidationError{Issues: []Issue{{
			Path: base.Append(KeySeg(keyRequestDependsOn)), Code: IssueInvalidValue, Message: "phase depends on itself",
		}}}
	}
	return out, nil
}

func decodePhaseDependencies(kept map[string]Value, base Path, issues []Issue) ([]leaf.PhaseID, []Issue) {
	path := base.Append(KeySeg(keyRequestDependsOn))
	dependencies, next := decodeRequiredList(kept, keyRequestDependsOn, base, decodePhaseDependency, issues)
	if len(next) > len(issues) {
		return nil, next
	}
	seen := make(map[leaf.PhaseID]struct{}, len(dependencies))
	for _, dependency := range dependencies {
		if _, duplicate := seen[dependency]; duplicate {
			return nil, append(next, Issue{
				Path: path, Code: IssueInvalidValue, Message: "repeated phase dependency",
			})
		}
		seen[dependency] = struct{}{}
	}
	return dependencies, next
}

func decodePhaseDependency(item Value, path Path) (leaf.PhaseID, error) {
	return parseEnumField(item, path, leaf.ParsePhaseID)
}

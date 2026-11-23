package schemas

const (
	// Config keys.
	keySummary         = "summary"
	keySuccessCriteria = "successCriteria"
	keyIncludes        = "includes"
	keyExcludes        = "excludes"
	keyOriginalBody    = "originalBody"
)

// RequestScope states what a specification includes and excludes.
type RequestScope struct {
	Includes []string
	Excludes []string
}

// RequestSpecification is the structured contract compiled from a clarification session.
type RequestSpecification struct {
	Summary         string
	Goals           []string
	SuccessCriteria []string
	Scope           RequestScope
	Constraints     []string
	Context         []string
	OriginalBody    string
}

func registerRequestSpecificationDecoders(registry map[string]Decoder) {
	registry["request_specification.RequestSpecificationSchema"] = structuredDecoder(decodeRequestSpecificationValue)
}

func decodeRequestScopeValue(val Value, base Path) (RequestScope, error) {
	kept, issues := decodeObjectKeys(val, []string{keyIncludes, keyExcludes}, UnknownKeysStrip, base)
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

func decodeRequestSpecificationValue(val Value, base Path) (RequestSpecification, error) {
	known := []string{
		keySummary, keyGoals, keySuccessCriteria, keyScope, keyConstraints, keyContext, keyOriginalBody,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestSpecification{}, &ValidationError{Issues: issues}
	}
	var out RequestSpecification
	out.Summary, issues = requireBounded(kept, keySummary, 1, 0, base, issues)
	out.Goals, issues = requireStringSlice(kept, keyGoals, base, issues)
	out.SuccessCriteria, issues = requireStringSlice(kept, keySuccessCriteria, base, issues)
	if sv, ok := kept[keyScope]; ok {
		scope, err := decodeRequestScopeValue(sv, base.Append(KeySeg(keyScope)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		}
		out.Scope = scope
	} else {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyScope)), Code: IssueInvalidType, Message: msgExpectedObject,
		})
	}
	out.Constraints, issues = requireStringSlice(kept, keyConstraints, base, issues)
	out.Context, issues = requireStringSlice(kept, keyContext, base, issues)
	out.OriginalBody, issues = requireString(kept, keyOriginalBody, base, issues)
	if len(issues) > 0 {
		return RequestSpecification{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

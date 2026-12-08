package l0

import (
	"encoding/json"
	"math"
	"slices"
)

const (
	judgeFieldScores      = "criteriaScores"
	judgeFieldFeedback    = "feedback"
	judgeFieldSuggestions = "suggestions"
	judgeFieldScore       = "score"
	judgeScoreMax         = 1

	judgeViolationRawJSON = "judge response must contain raw JSON"
	judgeViolationShape   = "judge JSON requires bounded criterion scores, feedback and suggestions"
	judgeViolationMissing = "judge JSON is missing a requested criterion"
)

// ResponseContract is the kept judge-json response contract: the criteria that the judge must score.
type ResponseContract struct {
	Criteria []string
}

// objectPrototypeNames returns the names that every parsed JavaScript object inherits.
// The kept criterion check uses the in operator, so these names always count as present.
func objectPrototypeNames() []string {
	return []string{
		"constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty", "__lookupGetter__",
		"__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable", "toString", "valueOf", "__proto__",
		"toLocaleString",
	}
}

// AssertResponseContract refuses a recording that a judge caller cannot read. A nil contract checks nothing.
func AssertResponseContract(fixture MockFixture, contract *ResponseContract, site CallSite) error {
	if contract == nil {
		return nil
	}
	violation := judgeResponseViolation(fixture.Response, contract.Criteria)
	if violation == "" {
		return nil
	}
	return &MockRefusalError{
		Reason: MockReasonContractFailed,
		Message: "Recording at call site " + DescribeCallSite(site) + " violates the judge contract: " +
			violation,
	}
}

func judgeResponseViolation(response string, criteria []string) string {
	value, err := parseJSValue([]byte(response))
	if err != nil {
		return judgeViolationRawJSON
	}
	if jsKindOf(value) != jsKindObject {
		return judgeViolationShape
	}
	fields := jsFieldsOf(value)
	scores, ok := judgeScores(fields[judgeFieldScores], fields[judgeFieldScores] != nil)
	_, hasFeedback := jsStringOf(fields[judgeFieldFeedback], fields[judgeFieldFeedback] != nil)
	suggestions, hasSuggestions := fields[judgeFieldSuggestions]
	if hasSuggestions {
		_, hasSuggestions = jsStringsOf(suggestions)
	}
	if !ok || !hasFeedback || !hasSuggestions {
		return judgeViolationShape
	}
	for _, name := range criteria {
		if _, own := scores[name]; !own && !slices.Contains(objectPrototypeNames(), name) {
			return judgeViolationMissing
		}
	}
	return ""
}

// judgeScores checks the score record: every member is an object with a finite score from 0 to 1.
func judgeScores(value json.RawMessage, present bool) (map[string]json.RawMessage, bool) {
	if !present || jsKindOf(value) != jsKindObject {
		return nil, false
	}
	scores := jsFieldsOf(value)
	for _, entry := range scores {
		if jsKindOf(entry) != jsKindObject {
			return nil, false
		}
		member := jsFieldsOf(entry)
		score, ok := jsNumberOf(member[judgeFieldScore], member[judgeFieldScore] != nil)
		if !ok || math.IsInf(score, 0) || score < 0 || score > judgeScoreMax {
			return nil, false
		}
	}
	return scores, true
}

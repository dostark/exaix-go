package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyAssessedAt = "assessedAt"
	keySuggestion = "suggestion"

	// Other.
	// Request quality.
)

// RequestQualityIssueType names the category of a quality issue.
type RequestQualityIssueType string

// RequestQualityIssueType values are the closed set of issue categories.
const (
	RequestQualityIssueVague                RequestQualityIssueType = "vague"
	RequestQualityIssueAmbiguous            RequestQualityIssueType = "ambiguous"
	RequestQualityIssueMissingContext       RequestQualityIssueType = "missing_context"
	RequestQualityIssueConflicting          RequestQualityIssueType = "conflicting"
	RequestQualityIssueTooBroad             RequestQualityIssueType = "too_broad"
	RequestQualityIssueNoAcceptanceCriteria RequestQualityIssueType = "no_acceptance_criteria"
)

// ParseRequestQualityIssueType validates a RequestQualityIssueType string.
func ParseRequestQualityIssueType(raw string) (RequestQualityIssueType, error) {
	return parseLocalEnum("request quality issue type", raw,
		RequestQualityIssueVague, RequestQualityIssueAmbiguous, RequestQualityIssueMissingContext,
		RequestQualityIssueConflicting, RequestQualityIssueTooBroad, RequestQualityIssueNoAcceptanceCriteria,
	)
}

// RequestQualityIssueSeverity tells how much an issue blocks execution.
type RequestQualityIssueSeverity string

// RequestQualityIssueSeverity values are the closed set of severities.
const (
	RequestQualitySeverityBlocker RequestQualityIssueSeverity = "blocker"
	RequestQualitySeverityMajor   RequestQualityIssueSeverity = "major"
	RequestQualitySeverityMinor   RequestQualityIssueSeverity = "minor"
)

// ParseRequestQualityIssueSeverity validates a RequestQualityIssueSeverity string.
func ParseRequestQualityIssueSeverity(raw string) (RequestQualityIssueSeverity, error) {
	return parseLocalEnum("request quality issue severity", raw,
		RequestQualitySeverityBlocker, RequestQualitySeverityMajor, RequestQualitySeverityMinor,
	)
}

// RequestQualityLevel is the overall quality level derived from the score.
type RequestQualityLevel string

// RequestQualityLevel values are the closed set of levels.
const (
	RequestQualityLevelExcellent    RequestQualityLevel = "excellent"
	RequestQualityLevelGood         RequestQualityLevel = "good"
	RequestQualityLevelAcceptable   RequestQualityLevel = "acceptable"
	RequestQualityLevelPoor         RequestQualityLevel = "poor"
	RequestQualityLevelUnactionable RequestQualityLevel = "unactionable"
)

// ParseRequestQualityLevel validates a RequestQualityLevel string.
func ParseRequestQualityLevel(raw string) (RequestQualityLevel, error) {
	return parseLocalEnum("request quality level", raw,
		RequestQualityLevelExcellent, RequestQualityLevelGood, RequestQualityLevelAcceptable,
		RequestQualityLevelPoor, RequestQualityLevelUnactionable,
	)
}

// RequestQualityRecommendation is the action that the quality gate recommends.
type RequestQualityRecommendation string

// RequestQualityRecommendation values are the closed set of recommendations.
const (
	RequestQualityRecommendationProceed            RequestQualityRecommendation = "proceed"
	RequestQualityRecommendationAutoEnrich         RequestQualityRecommendation = "auto-enrich"
	RequestQualityRecommendationNeedsClarification RequestQualityRecommendation = "needs-clarification"
	RequestQualityRecommendationReject             RequestQualityRecommendation = "reject"
)

// ParseRequestQualityRecommendation validates a RequestQualityRecommendation string.
func ParseRequestQualityRecommendation(raw string) (RequestQualityRecommendation, error) {
	return parseLocalEnum("request quality recommendation", raw,
		RequestQualityRecommendationProceed, RequestQualityRecommendationAutoEnrich,
		RequestQualityRecommendationNeedsClarification, RequestQualityRecommendationReject,
	)
}

// RequestQualityIssue is one quality problem found in a request.
type RequestQualityIssue struct {
	Type        RequestQualityIssueType
	Description string
	Severity    RequestQualityIssueSeverity
	Suggestion  string
}

// RequestQualityMetadata records when and how an assessment ran.
type RequestQualityMetadata struct {
	AssessedAt string
	Mode       leaf.QualityGateMode
	DurationMs float64
}

// RequestQualityAssessment is the structured result of the request quality gate.
type RequestQualityAssessment struct {
	Score          int
	Level          RequestQualityLevel
	Issues         []RequestQualityIssue
	Recommendation RequestQualityRecommendation
	EnrichedBody   Field[string]
	Metadata       RequestQualityMetadata
}

func registerRequestQualityDecoders(registry map[string]Decoder) {
	registry["request_quality_assessment.RequestQualityIssueSchema"] = structuredDecoder(decodeRequestQualityIssueValue)
	registry["request_quality_assessment.RequestQualityAssessmentSchema"] = structuredDecoder(
		decodeRequestQualityAssessmentValue,
	)
}

func decodeRequestQualityIssueValue(val Value, base Path) (RequestQualityIssue, error) {
	known := []string{keyType, keyDescription, keySeverity, keySuggestion}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestQualityIssue{}, &ValidationError{Issues: issues}
	}
	var out RequestQualityIssue
	out.Type, issues = requireEnum(kept, keyType, ParseRequestQualityIssueType, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Severity, issues = requireEnum(kept, keySeverity, ParseRequestQualityIssueSeverity, base, issues)
	out.Suggestion, issues = requireBounded(kept, keySuggestion, 1, 0, base, issues)
	if len(issues) > 0 {
		return RequestQualityIssue{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequestQualityMetadataValue(val Value, base Path) (RequestQualityMetadata, error) {
	known := []string{keyAssessedAt, keyMode, keyDurationMs}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestQualityMetadata{}, &ValidationError{Issues: issues}
	}
	var out RequestQualityMetadata
	out.AssessedAt, issues = requireString(kept, keyAssessedAt, base, issues)
	out.Mode, issues = requireEnum(kept, keyMode, leaf.ParseQualityGateMode, base, issues)
	out.DurationMs, issues = requireFloatBounded(kept, keyDurationMs, minFloat(0), base, issues)
	if len(issues) > 0 {
		return RequestQualityMetadata{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// DecodeRequestQualityAssessment decodes the stored bytes of one assessment, as
// EncodeRequestQualityAssessment emits them.
func DecodeRequestQualityAssessment(raw []byte) (RequestQualityAssessment, error) {
	val, err := DecodeJSON(raw, DefaultLimits())
	if err != nil {
		return RequestQualityAssessment{}, err
	}
	return decodeRequestQualityAssessmentValue(val, nil)
}

func decodeRequestQualityAssessmentValue(val Value, base Path) (RequestQualityAssessment, error) {
	known := []string{keyScore, keyLevel, keyIssues, keyRecommendation, keyEnrichedBody, keyMetadata}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return RequestQualityAssessment{}, &ValidationError{Issues: issues}
	}
	var out RequestQualityAssessment
	out.Score, issues = requireIntBounded(kept, keyScore, rangeInt(0, maxQualityScore), base, issues)
	out.Level, issues = requireEnum(kept, keyLevel, ParseRequestQualityLevel, base, issues)
	out.Issues, issues = decodeRequiredList(kept, keyIssues, base, decodeRequestQualityIssueValue, issues)
	out.Recommendation, issues = requireEnum(kept, keyRecommendation, ParseRequestQualityRecommendation, base, issues)
	out.EnrichedBody, issues = optionalStringField(kept, keyEnrichedBody, base, issues)
	out.Metadata, issues = decodeRequiredObject(kept, keyMetadata, base, decodeRequestQualityMetadataValue, issues)
	if len(issues) > 0 {
		return RequestQualityAssessment{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// EncodeRequestQualityAssessment emits the canonical wire bytes of one assessment.
func EncodeRequestQualityAssessment(in RequestQualityAssessment) ([]byte, error) {
	issues := make([]map[string]any, 0, len(in.Issues))
	for _, issue := range in.Issues {
		issues = append(issues, map[string]any{
			keyType: string(issue.Type), keyDescription: issue.Description,
			keySeverity: string(issue.Severity), keySuggestion: issue.Suggestion,
		})
	}
	fields := []encodeField{
		fieldValue(keyScore, in.Score),
		fieldValue(keyLevel, string(in.Level)),
		fieldValue(keyIssues, issues),
		fieldValue(keyRecommendation, string(in.Recommendation)),
		fieldOf(keyEnrichedBody, in.EnrichedBody),
		fieldValue(keyMetadata, map[string]any{
			keyAssessedAt: in.Metadata.AssessedAt, keyMode: string(in.Metadata.Mode),
			keyDurationMs: in.Metadata.DurationMs,
		}),
	}
	return encodeValidated(fields, func(raw []byte) error {
		val, err := decodeStructuredBytes(raw, DefaultLimits())
		if err != nil {
			return err
		}
		_, err = decodeRequestQualityAssessmentValue(val, nil)
		return err
	})
}

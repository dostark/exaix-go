package schemas

// DecodeRequestQualityAssessmentResponse decodes the assessor response shape: the published assessment without
// metadata. Unknown members are stripped as the kept Zod schema does. The caller stamps the metadata.
func DecodeRequestQualityAssessmentResponse(raw []byte) (RequestQualityAssessment, error) {
	val, err := DecodeJSON(raw, DefaultLimits())
	if err != nil {
		return RequestQualityAssessment{}, err
	}
	return decodeRequestQualityAssessmentResponseValue(val, nil)
}

func decodeRequestQualityAssessmentResponseValue(val Value, base Path) (RequestQualityAssessment, error) {
	known := []string{keyScore, keyLevel, keyIssues, keyRecommendation, keyEnrichedBody}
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
	if len(issues) > 0 {
		return RequestQualityAssessment{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

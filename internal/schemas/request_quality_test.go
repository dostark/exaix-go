package schemas

import (
	"bytes"
	"reflect"
	"testing"
)

func TestEncodeRequestQualityAssessmentRoundTrip(t *testing.T) {
	want := RequestQualityAssessment{
		Score: 70, Level: RequestQualityLevelGood, Recommendation: RequestQualityRecommendationAutoEnrich,
		Issues: []RequestQualityIssue{{
			Type: RequestQualityIssueVague, Description: "d", Severity: RequestQualitySeverityMinor, Suggestion: "s",
		}},
		EnrichedBody: Field[string]{State: StateSet, Value: "b"},
		Metadata:     RequestQualityMetadata{AssessedAt: "2026-12-11T10:00:00Z", Mode: "hybrid"},
	}
	raw, err := EncodeRequestQualityAssessment(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeRequestQualityAssessment(raw)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	if _, err = DecodeRequestQualityAssessment([]byte(`{"score":70}`)); err == nil {
		t.Fatal("an assessment without level, issues, recommendation and metadata was decoded")
	}
	again, err := EncodeRequestQualityAssessment(got)
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("encoding is not canonical: %s vs %s (%v)", again, raw, err)
	}
	empty := want
	empty.Issues, empty.EnrichedBody = nil, Field[string]{}
	if raw, err = EncodeRequestQualityAssessment(empty); err != nil || !bytes.Contains(raw, []byte(`"issues":[]`)) ||
		bytes.Contains(raw, []byte("enrichedBody")) {
		t.Fatalf("no issues and no enriched body = %s, %v", raw, err)
	}
	invalid := want
	invalid.Score = 101
	if _, err = EncodeRequestQualityAssessment(invalid); err == nil {
		t.Fatal("a score above 100 was encoded")
	}
}

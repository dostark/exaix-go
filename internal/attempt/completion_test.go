package attempt

import (
	"strings"
	"testing"
)

func TestCompletionBoundsAndValidation(t *testing.T) {
	valid := ProviderCompletion{Model: "fixture", Content: "answer <&>\n", FinishReason: "stop"}
	if !valid.Valid() || !valid.ValidPlan() {
		t.Fatalf("expected valid completion: %+v", valid)
	}
	atLimit := ProviderCompletion{
		Model:        strings.Repeat("m", MaxCompletionModelBytes),
		Content:      strings.Repeat("c", MaxCompletionContentBytes),
		FinishReason: "stop",
	}
	if !atLimit.Valid() {
		t.Fatal("expected completion at limit to be valid")
	}
	overContent := atLimit
	overContent.Content += "x"
	if overContent.Valid() {
		t.Fatal("accepted oversized completion content")
	}
	if !overContent.ValidPlan() {
		t.Fatal("expected planning reply above completion limit to stay valid within plan limit")
	}
	overModel := atLimit
	overModel.Model += "x"
	if overModel.Valid() || overModel.ValidPlan() {
		t.Fatal("accepted oversized model")
	}
	for name, bad := range map[string]ProviderCompletion{
		"blank model":   {Model: " \t", Content: "answer", FinishReason: "stop"},
		"blank content": {Model: "fixture", Content: " \t", FinishReason: "stop"},
		"wrong finish":  {Model: "fixture", Content: "answer", FinishReason: "length"},
		"invalid UTF-8": {Model: "fixture", Content: "\xff", FinishReason: "stop"},
	} {
		t.Run(name, func(t *testing.T) {
			if bad.Valid() || bad.ValidPlan() {
				t.Fatalf("accepted invalid completion %+v", bad)
			}
		})
	}
	testCompletionReason(t)
}

func testCompletionReason(t *testing.T) {
	t.Helper()
	err, ok := NewProviderError("credential_missing")
	if !ok || err.Reason() != "credential_missing" || err.Error() != "credential_missing" {
		t.Fatalf("expected typed reason, got %v", err)
	}
	if err, ok := NewProviderError("https://user:secret@example.invalid"); ok || err != nil {
		t.Fatalf("accepted an unrecognized provider reason: %v", err)
	}
}

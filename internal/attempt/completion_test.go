package attempt

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCompletionBoundsAndEncoding(t *testing.T) {
	valid := ProviderCompletion{Model: "fixture", Content: "answer <&>\n", FinishReason: "stop"}
	wire, err := EncodeCompletion(valid)
	const expected = `{"model":"fixture","content":"answer <&>\n","finish_reason":"stop"}` + "\n"
	if err != nil || string(wire) != expected {
		t.Fatalf("canonical completion = %q, %v", wire, err)
	}
	if result, decodeErr := DecodeCompletion(wire); decodeErr != nil || result != valid {
		t.Fatalf("decoded = %+v, %v", result, decodeErr)
	}
	assertCompletionFrameBudget(t)
	testInvalidCompletion(t, string(wire))
	testCompletionReason(t)
}

func assertCompletionFrameBudget(t *testing.T) {
	t.Helper()
	atLimit := ProviderCompletion{
		Model:        strings.Repeat("\x00", MaxCompletionModelBytes),
		Content:      strings.Repeat("\x00", MaxCompletionContentBytes),
		FinishReason: "stop",
	}
	if data, err := EncodeCompletion(atLimit); err != nil || len(data) > MaxCompletionFrameBytes {
		t.Fatalf("escaped completion length = %d, %v", len(data), err)
	}
	reply := struct {
		Version    int                `json:"v"`
		OK         bool               `json:"ok"`
		Completion ProviderCompletion `json:"completion"`
	}{Version: 1, OK: true, Completion: atLimit}
	got, err := json.Marshal(reply)
	if err != nil || len(got)+1 > MaxCompletionFrameBytes {
		t.Fatalf("escaped success reply length = %d, %v", len(got)+1, err)
	}
	atLimit.Content += "x"
	if _, err := EncodeCompletion(atLimit); !errors.Is(err, ErrInvalidCompletion) {
		t.Fatalf("oversized content: %v", err)
	}
	atLimit.Content = "ok"
	atLimit.Model += "x"
	if _, err := EncodeCompletion(atLimit); !errors.Is(err, ErrInvalidCompletion) {
		t.Fatalf("oversized model: %v", err)
	}
}

func testInvalidCompletion(t *testing.T, sample string) {
	t.Helper()
	tests := map[string]string{
		"missing":        `{"model":"fixture","finish_reason":"stop"}`,
		"null":           `{"model":"fixture","content":null,"finish_reason":"stop"}`,
		"duplicate":      `{"model":"fixture","model":"second","content":"answer","finish_reason":"stop"}`,
		"unknown":        strings.Replace(sample, "{", `{"extra":true,`, 1),
		"case alias":     strings.Replace(sample, `"model"`, `"Model"`, 1),
		"blank":          `{"model":"fixture","content":" \t","finish_reason":"stop"}`,
		"wrong finish":   strings.Replace(sample, "stop", "length", 1),
		"invalid UTF-8":  strings.Replace(sample, "answer", "\xff", 1),
		"invalid escape": strings.Replace(sample, "answer", `\uD800`, 1),
		"trailing value": sample + "{}",
		"incomplete":     sample[:len(sample)-2],
		"oversized":      strings.Repeat(" ", MaxCompletionFrameBytes) + sample,
	}
	for name, wire := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := DecodeCompletion([]byte(wire))
			if !errors.Is(err, ErrInvalidCompletion) || got != (ProviderCompletion{}) {
				t.Fatalf("accepted invalid completion: %+v, %v", got, err)
			}
		})
	}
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

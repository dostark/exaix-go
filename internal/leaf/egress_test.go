package leaf

import "testing"

func TestDataClassificationOrder(t *testing.T) {
	t.Parallel()

	ordered := []DataClassification{
		DataClassificationPublic,
		DataClassificationInternal,
		DataClassificationConfidential,
		DataClassificationRestricted,
	}
	for i, left := range ordered {
		parsed, err := ParseDataClassification(string(left))
		if err != nil || parsed != left || !left.Valid() {
			t.Fatalf("ParseDataClassification(%q) = %q, %v", left, parsed, err)
		}
		for j, right := range ordered {
			wantExceeds := i > j
			if got := left.Exceeds(right); got != wantExceeds {
				t.Errorf("%q.Exceeds(%q) = %v, want %v", left, right, got, wantExceeds)
			}
		}
	}

	testUnknownClassificationFailsClosed(t, ordered)
	testEgressPurposeAndModeMapping(t)
	testParseEgressOrigin(t)
}

func testUnknownClassificationFailsClosed(t *testing.T, known []DataClassification) {
	t.Helper()

	for _, invalid := range []DataClassification{"", "secret", "PUBLIC"} {
		if _, err := ParseDataClassification(string(invalid)); err == nil {
			t.Errorf("ParseDataClassification(%q) unexpectedly succeeded", invalid)
		}
		if invalid.Valid() {
			t.Errorf("%q.Valid() = true, want false", invalid)
		}
		for _, ceiling := range known {
			if !invalid.Exceeds(ceiling) {
				t.Errorf("invalid %q.Exceeds(%q) = false, want fail-closed true", invalid, ceiling)
			}
			if !ceiling.Exceeds(invalid) {
				t.Errorf("%q.Exceeds(invalid %q) = false, want fail-closed true", ceiling, invalid)
			}
		}
		if !invalid.Exceeds(invalid) {
			t.Errorf("invalid %q.Exceeds(%q) = false, want fail-closed true", invalid, invalid)
		}
	}
}

func testPhoneBridgeEgressPurpose(t *testing.T) {
	t.Helper()
	phonePurpose, err := ParseEgressPurpose("phone_bridge")
	if err != nil || phonePurpose != EgressPurposePhoneBridge || !phonePurpose.Valid() {
		t.Fatalf("ParseEgressPurpose(phone_bridge) = %q, %v", phonePurpose, err)
	}
}

func testEgressPurposeAndModeMapping(t *testing.T) {
	t.Helper()

	purpose, err := ParseEgressPurpose("generation")
	if err != nil || purpose != EgressPurposeGeneration || !purpose.Valid() {
		t.Fatalf("ParseEgressPurpose(generation) = %q, %v", purpose, err)
	}
	testPhoneBridgeEgressPurpose(t)
	for _, raw := range []string{"", "stream", "embedding", "mcp", "GENERATION"} {
		if _, err := ParseEgressPurpose(raw); err == nil {
			t.Errorf("ParseEgressPurpose(%q) unexpectedly succeeded", raw)
		}
		if EgressPurpose(raw).Valid() {
			t.Errorf("EgressPurpose(%q).Valid() = true, want false", raw)
		}
	}

	if got, ok := ClassificationForSecurityMode(SecurityModeSandboxed); !ok || got != DataClassificationInternal {
		t.Errorf("ClassificationForSecurityMode(sandboxed) = %q, %v, want internal", got, ok)
	}
	if got, ok := ClassificationForSecurityMode(SecurityModeHybrid); !ok || got != DataClassificationRestricted {
		t.Errorf("ClassificationForSecurityMode(hybrid) = %q, %v, want restricted", got, ok)
	}
	if got, ok := ClassificationForSecurityMode("unknown"); ok || got != "" {
		t.Errorf("ClassificationForSecurityMode(unknown) = %q, %v, want false", got, ok)
	}
}

func testParseEgressOrigin(t *testing.T) {
	t.Helper()

	validCases := []struct {
		raw        string
		wantOrigin string
		wantScheme string
		wantHost   string
		wantPort   uint16
	}{
		{"https://API.OpenAI.com", "https://api.openai.com", "https", "api.openai.com", 443},
		{"https://api.openai.com:443", "https://api.openai.com", "https", "api.openai.com", 443},
		{"https://api.deepseek.com:8443", "https://api.deepseek.com:8443", "https", "api.deepseek.com", 8443},
		{"http://127.0.0.1:43210", "http://127.0.0.1:43210", "http", "127.0.0.1", 43210},
		{"http://127.0.0.1:00080", "http://127.0.0.1", "http", "127.0.0.1", 80},
		{"https://[2001:0db8::1]:443", "https://[2001:db8::1]", "https", "2001:db8::1", 443},
	}
	for _, tc := range validCases {
		got, err := ParseEgressOrigin(tc.raw)
		if err != nil {
			t.Fatalf("ParseEgressOrigin(%q) error = %v", tc.raw, err)
		}
		if got.Origin != tc.wantOrigin || got.Scheme != tc.wantScheme ||
			got.Host != tc.wantHost || got.Port != tc.wantPort {
			t.Errorf("ParseEgressOrigin(%q) = %+v, want %+v", tc.raw, got, tc)
		}
	}

	rejected := []string{
		"",
		"http://127.0.0.1",
		"http://localhost:8080",
		"http://127.0.0.2:8080",
		"http://[::1]:8080",
		"https://api.openai.com/",
		"https://api.openai.com/v1",
		"https://api.openai.com?",
		"https://api.openai.com?x=1",
		"https://api.openai.com#",
		"https://user@api.openai.com",
		"https://api.openai.com.",
		"https://exämple.com",
		"https://api.openai.com%2f",
		"https://[fe80::1%25eth0]",
		"https://127.0.0.999",
		"ftp://api.openai.com",
		"https://api.openai.com:0",
		"https://api.openai.com:65536",
	}
	for _, raw := range rejected {
		if got, err := ParseEgressOrigin(raw); err == nil {
			t.Errorf("ParseEgressOrigin(%q) = %+v, want error", raw, got)
		}
	}
}

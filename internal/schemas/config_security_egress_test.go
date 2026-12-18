package schemas

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestDecodeSecurityEgress(t *testing.T) {
	t.Parallel()

	t.Run("absent section uses four MiB cap and empty registry", func(t *testing.T) {
		t.Parallel()
		cfg, err := DecodeConfig([]byte("[system]\n"), DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig error = %v", err)
		}
		if cfg.Security.Egress.MaxPayloadBytes != DefaultEgressMaxPayloadBytes {
			t.Errorf("MaxPayloadBytes = %d, want %d", cfg.Security.Egress.MaxPayloadBytes, DefaultEgressMaxPayloadBytes)
		}
		if cfg.Security.Egress.Destinations == nil || len(cfg.Security.Egress.Destinations) != 0 {
			t.Errorf("Destinations = %#v, want non-nil empty slice", cfg.Security.Egress.Destinations)
		}
	})

	t.Run("explicit nondefault cap and canonical destinations", func(t *testing.T) {
		t.Parallel()
		doc := "[system]\n" +
			"[security.egress]\n" +
			"max_payload_bytes = 2048\n" +
			"[[security.egress.destinations]]\n" +
			"id = \"local-fixture\"\n" +
			"origin = \"http://127.0.0.1:043210\"\n" +
			"purposes = [\"generation\"]\n" +
			"max_classification = \"internal\"\n" +
			"[[security.egress.destinations]]\n" +
			"id = \"openai-prod\"\n" +
			"origin = \"https://API.OPENAI.COM:443\"\n" +
			"purposes = [\"generation\"]\n" +
			"max_classification = \"confidential\"\n"
		cfg, err := DecodeConfig([]byte(doc), DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig error = %v", err)
		}
		want := SecurityEgressConfig{
			MaxPayloadBytes: 2048,
			Destinations: []EgressDestination{
				{
					ID:                "local-fixture",
					Origin:            "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationInternal,
				},
				{
					ID:                "openai-prod",
					Origin:            "https://api.openai.com",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationConfidential,
				},
			},
		}
		if !reflect.DeepEqual(cfg.Security.Egress, want) {
			t.Fatalf("Security.Egress = %+v, want %+v", cfg.Security.Egress, want)
		}
	})

	testDecodeSecurityEgressRejections(t)
	t.Run("field sensitivity", testSecurityEgressFieldSensitivity)
}

func assertDestinationCapAbsent(t *testing.T) {
	t.Helper()
	cfg, err := DecodeConfig([]byte("[system]\nroot = \".\"\n"+destinationCapBase), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig error = %v", err)
	}
	if dest := cfg.Security.Egress.Destinations[0]; dest.MaxCostPerDay != nil {
		t.Fatalf("MaxCostPerDay = %v, want nil", *dest.MaxCostPerDay)
	}
}

func assertDestinationCapDecodes(t *testing.T, line string, want float64) {
	t.Helper()
	cfg, err := DecodeConfig([]byte("[system]\nroot = \".\"\n"+destinationCapBase+line), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig error = %v", err)
	}
	dest := cfg.Security.Egress.Destinations[0]
	if dest.MaxCostPerDay == nil || *dest.MaxCostPerDay != want {
		t.Fatalf("MaxCostPerDay = %v, want %v", dest.MaxCostPerDay, want)
	}
}

func assertDestinationCapRejects(t *testing.T, line string, wantCode IssueCode, wantMsg string) {
	t.Helper()
	const capPath = "security.egress.destinations[0].max_cost_per_day"
	_, err := DecodeConfig([]byte("[system]\nroot = \".\"\n"+destinationCapBase+line), DefaultLimits())
	if err == nil {
		t.Fatalf("expected validation error at %s", capPath)
	}
	var found bool
	for _, issue := range extractIssues(err) {
		if issue.Path.String() == capPath && issue.Code == wantCode && issue.Message == wantMsg {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want %s %q at %s", extractIssues(err), wantCode, wantMsg, capPath)
	}
}

const destinationCapBase = "[[security.egress.destinations]]\n" +
	"id = \"dest-1\"\n" +
	"origin = \"https://api.openai.com\"\n" +
	"purposes = [\"generation\"]\n" +
	"max_classification = \"internal\"\n"

func TestDestinationMaxCostPerDayDecode(t *testing.T) {
	t.Parallel()

	t.Run("absent leaves no destination cap", func(t *testing.T) {
		t.Parallel()
		assertDestinationCapAbsent(t)
	})
	for _, tc := range []struct {
		name string
		line string
		want float64
	}{
		{name: "fractional usd", line: "max_cost_per_day = 0.25\n", want: 0.25},
		{name: "integer usd", line: "max_cost_per_day = 2\n", want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertDestinationCapDecodes(t, tc.line, tc.want)
		})
	}
	for _, tc := range []struct {
		name     string
		line     string
		wantCode IssueCode
		wantMsg  string
	}{
		{
			name: "zero", line: "max_cost_per_day = 0\n",
			wantCode: IssueTooSmall, wantMsg: "must be positive",
		},
		{
			name: "negative", line: "max_cost_per_day = -0.5\n",
			wantCode: IssueTooSmall, wantMsg: "must be positive",
		},
		{
			name: "nan", line: "max_cost_per_day = nan\n",
			wantCode: IssueInvalidType, wantMsg: "expected number",
		},
		{
			name: "positive infinity", line: "max_cost_per_day = inf\n",
			wantCode: IssueInvalidType, wantMsg: "expected number",
		},
		{
			name: "negative infinity", line: "max_cost_per_day = -inf\n",
			wantCode: IssueInvalidType, wantMsg: "expected number",
		},
		{
			name: "wrong type", line: "max_cost_per_day = \"0.25\"\n",
			wantCode: IssueInvalidType, wantMsg: "expected number",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertDestinationCapRejects(t, tc.line, tc.wantCode, tc.wantMsg)
		})
	}
}

func testSecurityEgressFieldSensitivity(t *testing.T) {
	t.Parallel()
	sample := mustSample(t, `{
		"egress": {
			"max_payload_bytes": 4096,
			"destinations": [{
				"id": "dest-a",
				"origin": "https://api.openai.com",
				"purposes": ["generation"],
				"max_classification": "internal"
			}]
		}
	}`)
	decode := func(raw []byte) (any, error) {
		val, err := DecodeJSON(raw, DefaultLimits())
		if err != nil {
			return nil, err
		}
		out, issues := decodeSecurityConfig(val, defaultSecurityConfig(), nil, nil)
		if len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		return out, nil
	}
	opt := sensitivity{
		Fixed: map[string]string{"egress.destinations.*.purposes.*": "generation is the only purpose"},
		Alternatives: map[string][]any{
			"egress.destinations.*.origin": {"https://api.deepseek.com", "http://127.0.0.1:8080"},
			"egress.destinations.*.max_classification": texts(
				leaf.DataClassificationPublic,
				leaf.DataClassificationConfidential,
				leaf.DataClassificationRestricted,
			),
		},
	}
	for _, violation := range fieldSensitivityViolations(decode, sample, opt) {
		t.Error(violation)
	}
}

func testDecodeSecurityEgressRejections(t *testing.T) {
	t.Helper()

	baseDest := "[[security.egress.destinations]]\n" +
		"id = \"dest-1\"\n" +
		"origin = \"https://api.openai.com\"\n" +
		"purposes = [\"generation\"]\n" +
		"max_classification = \"internal\"\n"

	cases := []struct {
		name     string
		body     string
		wantPath string
		wantKey  string
	}{
		{
			name:     "unknown key in security",
			body:     "[security]\nextra = true\n",
			wantPath: "security",
			wantKey:  "extra",
		},
		{
			name:     "unknown key in egress",
			body:     "[security.egress]\ndefault = \"allow\"\n",
			wantPath: "security.egress",
			wantKey:  "default",
		},
		{
			name:     "unknown key in destination",
			body:     baseDest + "extra = 1\n",
			wantPath: "security.egress.destinations[0]",
			wantKey:  "extra",
		},
		{
			name:     "payload cap below minimum",
			body:     "[security.egress]\nmax_payload_bytes = 1023\n",
			wantPath: "security.egress.max_payload_bytes",
		},
		{
			name:     "payload cap above maximum",
			body:     "[security.egress]\nmax_payload_bytes = 16777217\n",
			wantPath: "security.egress.max_payload_bytes",
		},
		{
			name:     "invalid destination id",
			body:     strings.Replace(baseDest, "\"dest-1\"", "\"_Bad\"", 1),
			wantPath: "security.egress.destinations[0].id",
		},
		{
			name:     "duplicate destination id",
			body:     baseDest + strings.Replace(baseDest, "https://api.openai.com", "https://api.deepseek.com", 1),
			wantPath: "security.egress.destinations[1].id",
		},
		{
			name: "canonical duplicate origin",
			body: baseDest + "[[security.egress.destinations]]\n" +
				"id = \"dest-2\"\norigin = \"https://API.OPENAI.COM:443\"\n" +
				"purposes = [\"generation\"]\nmax_classification = \"internal\"\n",
			wantPath: "security.egress.destinations[1].origin",
		},
		{
			name:     "origin with path",
			body:     strings.Replace(baseDest, "https://api.openai.com", "https://api.openai.com/v1", 1),
			wantPath: "security.egress.destinations[0].origin",
		},
		{
			name:     "http origin without explicit port",
			body:     strings.Replace(baseDest, "https://api.openai.com", "http://127.0.0.1", 1),
			wantPath: "security.egress.destinations[0].origin",
		},
		{
			name:     "http origin on non-loopback host",
			body:     strings.Replace(baseDest, "https://api.openai.com", "http://example.com:8080", 1),
			wantPath: "security.egress.destinations[0].origin",
		},
		{
			name:     "empty purposes",
			body:     strings.Replace(baseDest, "[\"generation\"]", "[]", 1),
			wantPath: "security.egress.destinations[0].purposes",
		},
		{
			name:     "duplicate purposes",
			body:     strings.Replace(baseDest, "[\"generation\"]", "[\"generation\", \"generation\"]", 1),
			wantPath: "security.egress.destinations[0].purposes[1]",
		},
		{
			name:     "unsupported purpose",
			body:     strings.Replace(baseDest, "\"generation\"", "\"mcp\"", 1),
			wantPath: "security.egress.destinations[0].purposes[0]",
		},
		{
			name:     "invalid classification",
			body:     strings.Replace(baseDest, "\"internal\"", "\"top_secret\"", 1),
			wantPath: "security.egress.destinations[0].max_classification",
		},
		{
			name: "missing required origin",
			body: "[[security.egress.destinations]]\nid = \"dest-1\"\n" +
				"purposes = [\"generation\"]\nmax_classification = \"internal\"\n",
			wantPath: "security.egress.destinations[0].origin",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeConfig([]byte("[system]\n"+tc.body), DefaultLimits())
			if err == nil {
				t.Fatalf("expected validation error at %s", tc.wantPath)
			}
			issues := extractIssues(err)
			if !hasMatchingEgressIssue(issues, tc.wantPath, tc.wantKey) {
				t.Errorf("issues = %+v, want path %q key %q", issues, tc.wantPath, tc.wantKey)
			}
		})
	}
}

func hasMatchingEgressIssue(issues []Issue, wantPath, wantKey string) bool {
	for _, issue := range issues {
		if issue.Path.String() != wantPath {
			continue
		}
		if wantKey == "" {
			return true
		}
		if issue.Code == IssueUnrecognizedKeys && len(issue.Keys) == 1 && issue.Keys[0] == wantKey {
			return true
		}
	}
	return false
}

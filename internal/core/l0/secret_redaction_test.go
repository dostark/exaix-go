package l0

import (
	"strings"
	"testing"
)

type redactSecretCase struct {
	name           string
	input          string
	mustNotContain []string
	mustContain    []string
	wantMinCount   int
}

func TestRedactSecrets(t *testing.T) {
	t.Parallel()

	tests := []redactSecretCase{
		{
			name:         "benign note unchanged",
			input:        "# Architecture\nUse os.Root for all workspace writes.\n",
			mustContain:  []string{"# Architecture", "Use os.Root for all workspace writes."},
			wantMinCount: 0,
		},
		{
			name: "anthropic and openai api keys",
			input: "Anthropic: sk-ant-api03-secretvalue1234567890abcd\n" +
				"OpenAI: sk-proj-secretvalue1234567890abcdef",
			mustNotContain: []string{
				"sk-ant-api03-secretvalue1234567890abcd",
				"sk-proj-secretvalue1234567890abcdef",
			},
			mustContain:  []string{RedactedSecretPlaceholder},
			wantMinCount: 2,
		},
		{
			name: "github tokens",
			input: "classic ghp_1234567890abcdefghij1234567890 " +
				"and fine github_pat_1234567890abcdefghij_12345",
			mustNotContain: []string{
				"ghp_1234567890abcdefghij1234567890",
				"github_pat_1234567890abcdefghij_12345",
			},
			mustContain:  []string{RedactedSecretPlaceholder},
			wantMinCount: 2,
		},
		{
			name: "google and aws and slack keys",
			input: "gcp=AIzaSyD-1234567890abcdefghijklmnopqr " +
				"aws=AKIAIOSFODNN7EXAMPLE slack=xoxb-1234567890-abcdef12345",
			mustNotContain: []string{
				"AIzaSyD-1234567890abcdefghijklmnopqr",
				"AKIAIOSFODNN7EXAMPLE",
				"xoxb-1234567890-abcdef12345",
			},
			mustContain:  []string{RedactedSecretPlaceholder},
			wantMinCount: 3,
		},
		{
			name: "pem private key block",
			input: "before\n-----BEGIN RSA PRIVATE KEY-----\n" +
				"MIIEowIBAAKCAQEAnotarealkeybody1234567890\n" +
				"-----END RSA PRIVATE KEY-----\nafter",
			mustNotContain: []string{"MIIEowIBAAKCAQEAnotarealkeybody1234567890", "BEGIN RSA PRIVATE KEY"},
			mustContain:    []string{"before", RedactedSecretPlaceholder, "after"},
			wantMinCount:   1,
		},
		{
			name:           "authorization bearer header",
			input:          "Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
			mustContain:    []string{"Authorization: Bearer " + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "json quoted authorization bearer header",
			input:          `{"Authorization": "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig"}`,
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
			mustContain:    []string{`"Authorization": "Bearer ` + RedactedSecretPlaceholder + `"`},
			wantMinCount:   1,
		},
		{
			name:           "bare bearer token without authorization prefix",
			input:          "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
			mustContain:    []string{"Bearer " + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "uppercase bare bearer token",
			input:          "BEARER eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
			mustContain:    []string{"BEARER " + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "lowercase bare bearer token",
			input:          "bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
			mustContain:    []string{"bearer " + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "mixed case bare bearer token",
			input:          "BeArEr eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
			mustNotContain: []string{"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
			mustContain:    []string{"BeArEr " + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "telegram bot token shape",
			input:          "bot token 123456789:" + strings.Repeat("A", 35) + " leaked",
			mustNotContain: []string{"123456789:" + strings.Repeat("A", 35)},
			mustContain:    []string{RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "glued telegram bot token shape",
			input:          "bot123456789:" + strings.Repeat("A", 35) + " leaked",
			mustNotContain: []string{"123456789:" + strings.Repeat("A", 35)},
			mustContain:    []string{"bot" + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "aws secret access key assignment",
			input:          "AWS_SECRET_ACCESS_KEY=wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			mustNotContain: []string{"wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"},
			mustContain:    []string{"AWS_SECRET_ACCESS_KEY=" + RedactedSecretPlaceholder},
			wantMinCount:   1,
		},
		{
			name:           "generic secret assignments",
			input:          "api_key=\"supersecretvalue99\"\nclient_secret: anothersecret12345",
			mustNotContain: []string{"supersecretvalue99", "anothersecret12345"},
			mustContain:    []string{RedactedSecretPlaceholder},
			wantMinCount:   2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertRedactionCase(t, tt)
		})
	}
}

func assertRedactionCase(t *testing.T, tt redactSecretCase) {
	t.Helper()
	got, count := RedactSecrets(tt.input)
	if tt.wantMinCount == 0 && count != 0 {
		t.Fatalf("RedactSecrets count = %d, want 0", count)
	}
	if tt.wantMinCount > 0 && count < tt.wantMinCount {
		t.Fatalf("RedactSecrets count = %d, want >= %d (got=%q)", count, tt.wantMinCount, got)
	}
	for _, forbidden := range tt.mustNotContain {
		if strings.Contains(got, forbidden) {
			t.Errorf("RedactSecrets output still contains %q: %q", forbidden, got)
		}
	}
	for _, required := range tt.mustContain {
		if !strings.Contains(got, required) {
			t.Errorf("RedactSecrets output missing %q: %q", required, got)
		}
	}
	again, secondCount := RedactSecrets(got)
	if again != got || secondCount != 0 {
		t.Errorf("second RedactSecrets pass not idempotent: count=%d got=%q want=%q", secondCount, again, got)
	}
}

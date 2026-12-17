package l0

import (
	"encoding/json"
	"strings"
	"testing"
)

type confinementFixture struct {
	Confinement []struct {
		ID          string          `json:"id"`
		Tool        string          `json:"tool"`
		PortalAlias string          `json:"portal_alias"`
		Params      json.RawMessage `json:"params"`
		Denied      *string         `json:"denied"`
	} `json:"confinement"`
	TokenCap []struct {
		ID        string `json:"id"`
		Model     string `json:"model"`
		MaxTokens int    `json:"max_tokens"`
		Text      string `json:"text"`
		Capped    string `json:"capped"`
	} `json:"token_cap"`
}

func loadConfinementFixture(t *testing.T) confinementFixture {
	t.Helper()
	raw, err := referenceTree.ReadFile(planningToolsFixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", planningToolsFixturePath, err)
	}
	var fixture confinementFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode %s: %v", planningToolsFixturePath, err)
	}
	if len(fixture.Confinement) == 0 || len(fixture.TokenCap) == 0 {
		t.Fatal("planning-tools fixture lacks confinement or token-cap cases")
	}
	return fixture
}

func assertConfinementFixtureCases(t *testing.T, fixture confinementFixture) {
	t.Helper()
	for _, tc := range fixture.Confinement {
		t.Run(tc.ID, func(t *testing.T) {
			var params ToolParams
			if err := json.Unmarshal(tc.Params, &params); err != nil {
				t.Fatalf("decode params: %v", err)
			}
			_, denied := CheckToolConfinement(tc.Tool, params, tc.PortalAlias)
			want := ""
			if tc.Denied != nil {
				want = *tc.Denied
			}
			if denied != want {
				t.Fatalf("CheckToolConfinement(%q, %s) denied = %q, want %q",
					tc.Tool, tc.Params, denied, want)
			}
		})
	}
}

func TestCheckToolConfinementMatchesReference(t *testing.T) {
	fixture := loadConfinementFixture(t)
	assertConfinementFixtureCases(t, fixture)
	t.Run("alias stripping returns portal-relative parameters", checkAliasStripping)
	t.Run("search_files pattern rule", checkSearchPatternRule)
}

func checkAliasStripping(t *testing.T) {
	t.Helper()
	params := ToolParams{{Key: "path", Value: json.RawMessage(`"@docs/src/alpha.ts"`)}}
	relative, denied := CheckToolConfinement("read_file", params, "docs")
	if denied != "" {
		t.Fatalf("unexpected denial: %q", denied)
	}
	path, ok := paramString(relative, "path")
	if !ok || path != "src/alpha.ts" {
		t.Fatalf("relative path = %q (found=%t), want src/alpha.ts", path, ok)
	}
}

type patternConfinementCase struct {
	name    string
	tool    string
	pattern string
	denied  bool
}

func assertPatternConfinementCase(t *testing.T, tc patternConfinementCase) {
	t.Helper()
	raw, err := json.Marshal(tc.pattern)
	if err != nil {
		t.Fatal(err)
	}
	params := ToolParams{
		{Key: "pattern", Value: raw},
		{Key: "path", Value: json.RawMessage(`"src"`)},
	}
	_, denied := CheckToolConfinement(tc.tool, params, "docs")
	if tc.denied && denied == "" {
		t.Fatal("expected the pattern to be refused")
	}
	if !tc.denied && denied != "" {
		t.Fatalf("unexpected denial: %q", denied)
	}
}

func checkSearchPatternRule(t *testing.T) {
	t.Helper()
	cases := []patternConfinementCase{
		{name: "absolute pattern", tool: "search_files", pattern: "/etc/passwd", denied: true},
		{name: "traversal pattern", tool: "search_files", pattern: "../escape.ts", denied: true},
		{name: "nested traversal pattern", tool: "search_files", pattern: "src/../escape.ts", denied: true},
		{name: "relative pattern", tool: "search_files", pattern: "**/*.ts", denied: false},
		{name: "search_text pattern is not confined", tool: "search_text", pattern: "../escape", denied: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertPatternConfinementCase(t, tc)
		})
	}
}

// referenceWordTokenizer models the o200k counts around the recorded word boundary.
// The fixture records a model-specific o200k tokenizer that Layer 0 cannot import.
type referenceWordTokenizer struct{}

func (referenceWordTokenizer) CountTokens(text, _ string) (int, error) {
	if text == "" {
		return 0, nil
	}
	segments := strings.Split(text, " ")
	count := 0
	for index, segment := range segments {
		switch {
		case segment == "" && index == len(segments)-1:
			count++
		case strings.HasPrefix(segment, "word") && len(segment) > len("word"):
			count += 2
		default:
			count++
		}
	}
	return count, nil
}

func TestCapToolResultTokensMatchesReference(t *testing.T) {
	fixture := loadConfinementFixture(t)
	for _, tc := range fixture.TokenCap {
		t.Run(tc.ID, func(t *testing.T) {
			var tok Tokenizer = referenceWordTokenizer{}
			if tc.Model == "unknown-model-id" {
				tok = &failingTokenizer{}
			}
			got := CapToolResultTokens(tc.Text, tc.MaxTokens, tok)
			if got != tc.Capped {
				t.Fatalf("CapToolResultTokens(%q, %d) = %q, want %q", tc.Text, tc.MaxTokens, got, tc.Capped)
			}
		})
	}
}

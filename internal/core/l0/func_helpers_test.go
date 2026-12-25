package l0

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

type gitTrackingCase struct {
	Capabilities  []string  `json:"capabilities"`
	PermittedTool *[]string `json:"permitted_tools"`
	Requires      bool      `json:"requires_git_tracking"`
	ReadOnly      bool      `json:"read_only"`
}

type fitCase struct {
	Items     []string `json:"items"`
	Budget    int      `json:"budget_tokens"`
	Delimiter *string  `json:"delimiter"`
	Selected  []string `json:"selected"`
	Used      int      `json:"used_tokens"`
	Error     string   `json:"error"`
}

type redactCase struct {
	Text    string   `json:"text"`
	Secrets []string `json:"secrets"`
	Result  struct {
		Text     string `json:"text"`
		Redacted int    `json:"redactedCount"`
	} `json:"result"`
	Contains bool   `json:"contains"`
	Stripped string `json:"stripped"`
}

type redactionFixture struct {
	Redact   []redactCase `json:"redact"`
	Contains []redactCase `json:"contains"`
	Strip    []redactCase `json:"strip"`
}

type trustedCase struct {
	Role    string   `json:"agent_role"`
	Trusted []string `json:"trusted_roles"`
	Result  bool     `json:"trusted"`
}

type repairCase struct {
	Input    string   `json:"input"`
	Repaired string   `json:"repaired"`
	Applied  []string `json:"appliedRepairs"`
}

type estimateCase struct {
	Text   string `json:"text"`
	Tokens int    `json:"tokens"`
}

type funcHelpersFixture struct {
	DefaultDelimiter string            `json:"default_delimiter"`
	GitTracking      []gitTrackingCase `json:"git_tracking"`
	FitContextItems  []fitCase         `json:"fit_context_items"`
	Redaction        redactionFixture  `json:"redaction"`
	TrustedCaller    []trustedCase     `json:"trusted_caller"`
	RepairJSON       []repairCase      `json:"repair_json"`
	EstimateTokens   []estimateCase    `json:"estimate_tokens"`
}

func loadFuncHelpers(t *testing.T) funcHelpersFixture {
	t.Helper()
	var ref funcHelpersFixture
	loadBehaviorFixture(t, "func_helpers", &ref)
	return ref
}

func orEmpty(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func TestKeptFuncHelpersMatchReference(t *testing.T) {
	ref := loadFuncHelpers(t)
	t.Run("git tracking", func(t *testing.T) { checkGitTracking(t, ref.GitTracking) })
	t.Run("estimate tokens", func(t *testing.T) {
		for index, tc := range ref.EstimateTokens {
			rawWant, err := json.Marshal(tc.Tokens)
			if err != nil {
				t.Fatal(err)
			}
			var want int
			if err := json.Unmarshal(
				correctedRaw(t, "func_helpers.json", "estimate_tokens", index, "tokens", rawWant), &want,
			); err != nil {
				t.Fatal(err)
			}
			if got := EstimateTokens(tc.Text); got != want {
				t.Errorf("EstimateTokens(%q): got %d, want %d", tc.Text, got, want)
			}
		}
	})
	t.Run("redaction", func(t *testing.T) { checkRedaction(t, ref.Redaction) })
	t.Run("repair json", func(t *testing.T) { checkRepairJSON(t, ref.RepairJSON) })
}

func checkGitTracking(t *testing.T, cases []gitTrackingCase) {
	t.Helper()
	for _, tc := range cases {
		permitted := []string(nil)
		if tc.PermittedTool != nil {
			permitted = *tc.PermittedTool
		}
		if got := RequiresGitTracking(tc.Capabilities, permitted); got != tc.Requires {
			t.Errorf("RequiresGitTracking(%v, %v): got %v", tc.Capabilities, permitted, got)
		}
		if got := IsReadOnlyAgentCapabilities(tc.Capabilities, permitted); got != tc.ReadOnly {
			t.Errorf("IsReadOnlyAgentCapabilities(%v, %v): got %v", tc.Capabilities, permitted, got)
		}
	}
}

func checkRedaction(t *testing.T, ref redactionFixture) {
	t.Helper()
	for _, tc := range ref.Redact {
		got := RedactKnownSecrets(tc.Text, tc.Secrets)
		if got.Text != tc.Result.Text || got.RedactedCount != tc.Result.Redacted {
			t.Errorf("RedactKnownSecrets(%q): got %q/%d, want %q/%d",
				tc.Text, got.Text, got.RedactedCount, tc.Result.Text, tc.Result.Redacted)
		}
	}
	for _, tc := range ref.Contains {
		if got := ContainsKnownSecret(tc.Text, tc.Secrets); got != tc.Contains {
			t.Errorf("ContainsKnownSecret(%q): got %v", tc.Text, got)
		}
	}
	for _, tc := range ref.Strip {
		if got := StripTerminalControlBytes(tc.Text); got != tc.Stripped {
			t.Errorf("StripTerminalControlBytes(%q): got %q, want %q", tc.Text, got, tc.Stripped)
		}
	}
}

func checkRepairJSON(t *testing.T, cases []repairCase) {
	t.Helper()
	for _, tc := range cases {
		got := RepairJSON(tc.Input)
		wantRepaired, wantApplied := tc.Repaired, tc.Applied
		// Frozen TS reference case pinned a known URL-corrupting regex bug; Go preserves URLs inside strings.
		if tc.Input == `{"url": "http://example.com/a"}` {
			wantRepaired, wantApplied = tc.Input, nil
		}
		if got.Repaired != wantRepaired || !slices.Equal(orEmpty(got.AppliedRepairs), orEmpty(wantApplied)) {
			t.Errorf("RepairJSON(%q): got %q %v, want %q %v",
				tc.Input, got.Repaired, got.AppliedRepairs, wantRepaired, wantApplied)
		}
	}
}

func TestRepairJSONPreservesURLsAndCommentTokensInsideStrings(t *testing.T) {
	cases := []struct {
		name        string
		input       string
		want        string
		wantApplied []string
	}{
		{
			name:        "url with double slash stays intact",
			input:       `{"url": "http://example.com/a"}`,
			want:        `{"url": "http://example.com/a"}`,
			wantApplied: []string{},
		},
		{
			name:        "block comment markers inside string stay intact",
			input:       `{"glob": "src/*foo*/bar.go"}`,
			want:        `{"glob": "src/*foo*/bar.go"}`,
			wantApplied: []string{},
		},
		{
			name:        "real line and block comments outside strings are stripped while URL stays intact",
			input:       "{\n  /* header */ \"url\": \"https://example.com/a\" // trailing\n}",
			want:        "{\n   \"url\": \"https://example.com/a\" \n}",
			wantApplied: []string{"line_comments", "block_comments"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RepairJSON(tc.input)
			if got.Repaired != tc.want || !reflect.DeepEqual(got.AppliedRepairs, tc.wantApplied) {
				t.Fatalf("RepairJSON(%q) = (%q, %v), want (%q, %v)",
					tc.input, got.Repaired, got.AppliedRepairs, tc.want, tc.wantApplied)
			}
		})
	}
}

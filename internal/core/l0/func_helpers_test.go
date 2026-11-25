package l0

import (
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
	t.Run("default delimiter", func(t *testing.T) {
		if DefaultContextItemDelimiter != ref.DefaultDelimiter {
			t.Fatalf("got %q, want %q", DefaultContextItemDelimiter, ref.DefaultDelimiter)
		}
	})
	t.Run("git tracking", func(t *testing.T) { checkGitTracking(t, ref.GitTracking) })
	t.Run("trusted caller", func(t *testing.T) {
		for _, tc := range ref.TrustedCaller {
			trusted := map[string]struct{}{}
			for _, role := range tc.Trusted {
				trusted[role] = struct{}{}
			}
			if got := IsTrustedDogfoodCaller(tc.Role, trusted); got != tc.Result {
				t.Errorf("role %q: got %v, want %v", tc.Role, got, tc.Result)
			}
		}
	})
	t.Run("estimate tokens", func(t *testing.T) {
		for _, tc := range ref.EstimateTokens {
			if got := EstimateTokens(tc.Text); got != tc.Tokens {
				t.Errorf("EstimateTokens(%q): got %d, want %d", tc.Text, got, tc.Tokens)
			}
		}
	})
	t.Run("fit context items", func(t *testing.T) { checkFitContextItems(t, ref.FitContextItems) })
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

func checkFitContextItems(t *testing.T, cases []fitCase) {
	t.Helper()
	for _, tc := range cases {
		delimiter := DefaultContextItemDelimiter
		if tc.Delimiter != nil {
			delimiter = *tc.Delimiter
		}
		got, err := FitContextItems(fixtureTokenizer{}, "sample-model", tc.Items, tc.Budget, delimiter)
		if tc.Error != "" {
			if err == nil || err.Error() != tc.Error {
				t.Errorf("budget %d: got error %v, want %q", tc.Budget, err, tc.Error)
			}
			continue
		}
		if err != nil {
			t.Errorf("budget %d: %v", tc.Budget, err)
			continue
		}
		if !slices.Equal(orEmpty(got.Selected), orEmpty(tc.Selected)) || got.UsedTokens != tc.Used {
			t.Errorf("budget %d delimiter %v: got %v/%d, want %v/%d",
				tc.Budget, tc.Delimiter, got.Selected, got.UsedTokens, tc.Selected, tc.Used)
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
		if got.Repaired != tc.Repaired || !slices.Equal(orEmpty(got.AppliedRepairs), orEmpty(tc.Applied)) {
			t.Errorf("RepairJSON(%q): got %q %v, want %q %v",
				tc.Input, got.Repaired, got.AppliedRepairs, tc.Repaired, tc.Applied)
		}
	}
}

func TestRepairJSONKeepsTheLineCommentBugOfTheReference(t *testing.T) {
	got := RepairJSON(`{"url": "http://example.com/a"}`)
	if got.Repaired != `{"url": "http:` || !reflect.DeepEqual(got.AppliedRepairs, []string{"line_comments"}) {
		t.Fatalf("the line comment rule must strip from the double slash: %+v", got)
	}
}

func TestFitContextItemsRejectsABadBudget(t *testing.T) {
	_, err := FitContextItems(fixtureTokenizer{}, "m", []string{"a"}, -3, DefaultContextItemDelimiter)
	if err == nil {
		t.Fatal("a negative budget must fail")
	}
}

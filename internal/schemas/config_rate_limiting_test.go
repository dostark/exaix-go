package schemas

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func paidProfileConfig(profile, rateLimit string) []byte {
	return []byte(fmt.Sprintf(`[system]
root = "."
[ai]
provider = "openai-chat"
[ai.compatible]
profile = %q
[rate_limiting]
%s`, profile, rateLimit))
}

func decodeConfigIssuesAt(t *testing.T, raw []byte, path string) []Issue {
	t.Helper()
	_, err := DecodeConfig(raw, DefaultLimits())
	verr, ok := errors.AsType[*ValidationError](err)
	if !ok {
		t.Fatalf("DecodeConfig error = %v, want *ValidationError", err)
	}
	var atPath []Issue
	for _, issue := range verr.Issues {
		if issue.Path.String() == path {
			atPath = append(atPath, issue)
		}
	}
	return atPath
}

type paidCapIssueCase struct {
	name, profile, token string
}

func paidCapIssueCases() []paidCapIssueCase {
	tokens := []string{"nan", "inf", "+inf", "-inf"}
	cases := make([]paidCapIssueCase, 0, len(tokens)*2)
	for _, profile := range []string{"openai", "deepseek"} {
		for _, token := range tokens {
			cases = append(cases, paidCapIssueCase{
				name: profile + "/" + token, profile: profile, token: token,
			})
		}
	}
	return cases
}

func assertPaidProfileNonFiniteCap(t *testing.T, profile, token string) {
	t.Helper()
	const capPath = "rate_limiting.max_cost_per_day"
	raw := paidProfileConfig(profile, "max_cost_per_day = "+token+"\n")
	issues := decodeConfigIssuesAt(t, raw, capPath)
	if len(issues) != 1 {
		t.Fatalf("issues at %s = %+v, want one paid_cap_required", capPath, issues)
	}
	issue := issues[0]
	if issue.Code != IssueCustom || issue.Message != "paid_cap_required" {
		t.Fatalf("issue = %+v, want IssueCustom paid_cap_required", issue)
	}
	_, err := DecodeConfig(raw, DefaultLimits())
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("error = %v, want paid_cap_required without raw value %q", err, token)
	}
}

func assertPaidProfileDefaultCap(t *testing.T, profile string) {
	t.Helper()
	cfg, err := DecodeConfig(paidProfileConfig(profile, ""), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig error = %v", err)
	}
	if cfg.RateLimiting.MaxCostPerDay != 10.0 {
		t.Fatalf("MaxCostPerDay = %v, want 10", cfg.RateLimiting.MaxCostPerDay)
	}
}

func assertPaidProfileFiniteCap(t *testing.T, profile string) {
	t.Helper()
	const capPath = "rate_limiting.max_cost_per_day"
	cfg, err := DecodeConfig(paidProfileConfig(profile, "max_cost_per_day = 2.5\n"), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig error = %v", err)
	}
	if cfg.RateLimiting.MaxCostPerDay != 2.5 {
		t.Fatalf("MaxCostPerDay = %v, want 2.5", cfg.RateLimiting.MaxCostPerDay)
	}
	issues := decodeConfigIssuesAt(t, paidProfileConfig(profile, "max_cost_per_day = 0.001\n"), capPath)
	if len(issues) != 1 || issues[0].Code != IssueTooSmall {
		t.Fatalf("low finite cap issues = %+v, want one IssueTooSmall", issues)
	}
}

func TestPaidProfileRequiresFiniteCap(t *testing.T) {
	t.Parallel()

	for _, tc := range paidCapIssueCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertPaidProfileNonFiniteCap(t, tc.profile, tc.token)
		})
	}
	for _, profile := range []string{"openai", "deepseek"} {
		t.Run(profile+"/absent uses default 10 USD", func(t *testing.T) {
			t.Parallel()
			assertPaidProfileDefaultCap(t, profile)
		})
		t.Run(profile+"/finite cap keeps bounds", func(t *testing.T) {
			t.Parallel()
			assertPaidProfileFiniteCap(t, profile)
		})
	}
}

type nonPaidCapCase struct {
	name, config, token string
}

func nonPaidCapProfiles() []nonPaidCapCase {
	return []nonPaidCapCase{
		{name: "local-test", config: "[ai]\nprovider = \"openai-chat\"\n[ai.compatible]\nprofile = \"local-test\"\n"},
		{
			name: "self-hosted",
			config: "[ai]\nprovider = \"openai-chat\"\n[ai.compatible]\nprofile = \"self-hosted\"\n" +
				"endpoint = \"https://example.com/v1/chat/completions\"\nmodel = \"qwen\"\n",
		},
		{name: "mock", config: "[ai]\nprovider = \"mock\"\n"},
		{name: "absent ai", config: ""},
	}
}

func nonPaidCapIssueCases() []nonPaidCapCase {
	profiles := nonPaidCapProfiles()
	cases := make([]nonPaidCapCase, 0, len(profiles)*4)
	for _, profile := range profiles {
		for _, token := range []string{"nan", "inf", "+inf", "-inf"} {
			cases = append(cases, nonPaidCapCase{
				name: profile.name + "/" + token, config: profile.config, token: token,
			})
		}
	}
	return cases
}

func assertNonPaidNonFiniteCapIssue(t *testing.T, profileConfig, token string) {
	t.Helper()
	const capPath = "rate_limiting.max_cost_per_day"
	raw := []byte("[system]\nroot = \".\"\n" + profileConfig +
		"[rate_limiting]\nmax_cost_per_day = " + token + "\n")
	issues := decodeConfigIssuesAt(t, raw, capPath)
	if len(issues) != 1 {
		t.Fatalf("issues at %s = %+v, want one IssueInvalidType", capPath, issues)
	}
	issue := issues[0]
	if issue.Code != IssueInvalidType || issue.Message != "expected number" {
		t.Fatalf("issue = %+v, want IssueInvalidType expected number", issue)
	}
	if strings.Contains(issue.Message, "paid_cap_required") {
		t.Fatalf("non-paid issue = %+v, must not require a paid cap", issue)
	}
}

func TestNonPaidNonFiniteCapKeepsInvalidType(t *testing.T) {
	t.Parallel()

	for _, tc := range nonPaidCapIssueCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertNonPaidNonFiniteCapIssue(t, tc.config, tc.token)
		})
	}
}

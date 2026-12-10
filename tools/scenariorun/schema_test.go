package main

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

type schemaCase struct {
	ID       string `json:"id"`
	Accepted bool   `json:"accepted"`
	Category string `json:"category"`
	YAML     string `json:"yaml"`
}

type schemaFixture struct {
	Cases []schemaCase `json:"cases"`
}

func decodeCategory(t *testing.T, raw string) string {
	t.Helper()
	_, err := DecodeScenario([]byte(raw))
	if err == nil {
		return ""
	}
	decodeErr, ok := errors.AsType[*DecodeError](err)
	if !ok {
		t.Fatalf("error %v is not a *DecodeError", err)
	}
	return decodeErr.Category
}

func TestDecodeScenarioMatchesReference(t *testing.T) {
	fixture := readReference[schemaFixture](t, "schema_cases.json")
	if len(fixture.Cases) == 0 {
		t.Fatal("no recorded schema case")
	}
	for _, recorded := range fixture.Cases {
		t.Run(recorded.ID, func(t *testing.T) {
			got := decodeCategory(t, recorded.YAML)
			if recorded.Accepted && got != "" {
				t.Fatalf("the reference accepts it, Go rejects it as %s", got)
			}
			if got != recorded.Category {
				t.Fatalf("category = %q, want %q", got, recorded.Category)
			}
		})
	}
	cases := readReference[smokeFixture](t, "ci_smoke_cases.json")
	for _, recorded := range cases.Cases {
		if got := decodeCategory(t, recorded.YAML); got != "" {
			t.Errorf("%s: the reference accepts it, Go rejects it as %s", recorded.ID, got)
		}
	}
}

// TestDecodeScenarioGoBounds covers the Go-only rules: the requires_driver field and the hostile-input bounds.
func TestDecodeScenarioGoBounds(t *testing.T) {
	fixture := readReference[schemaFixture](t, "schema_cases.json")
	minimal := fixture.Cases[0].YAML
	withDriver := strings.Replace(minimal, "portals: []", "requires_driver: ts-whitebox\nportals: []", 1)
	scenario, err := DecodeScenario([]byte(withDriver))
	if err != nil || scenario.RequiresDriver != "ts-whitebox" {
		t.Fatalf("requires_driver = %+v, %v", scenario.RequiresDriver, err)
	}
	withTimeout := func(seconds int) string {
		return strings.Replace(minimal, "    args: [\"start\"]\n",
			"    args: [\"start\"]\n    timeout_sec: "+strconv.Itoa(seconds)+"\n", 1)
	}
	if _, err := DecodeScenario([]byte(withTimeout(MaxStepTimeoutSec))); err != nil {
		t.Errorf("timeout_sec at the limit: %v", err)
	}
	if got := decodeCategory(t, withTimeout(MaxStepTimeoutSec+1)); got != CategoryInvalidValue {
		t.Errorf("timeout_sec above the limit: category = %q, want %q", got, CategoryInvalidValue)
	}
	cases := map[string]struct {
		raw  string
		want string
	}{
		"oversized":      {raw: minimal + "# " + strings.Repeat("x", MaxScenarioYAMLBytes), want: CategoryTooLarge},
		"two documents":  {raw: minimal + "---\n" + minimal, want: CategoryInvalidYAML},
		"not a mapping":  {raw: "- a\n- b\n", want: CategoryInvalidYAML},
		"broken syntax":  {raw: "id: [unclosed\n", want: CategoryInvalidYAML},
		"empty document": {raw: "", want: CategoryInvalidYAML},
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			if got := decodeCategory(t, entry.raw); got != entry.want {
				t.Fatalf("category = %q, want %q", got, entry.want)
			}
		})
	}
}

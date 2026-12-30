package schemas

import (
	"strings"
	"testing"
)

const (
	childParentPlan = "1111111111111111111111111111111111111111111111111111111111111111"
	childSpec       = "2222222222222222222222222222222222222222222222222222222222222222"
	childPolicy     = "3333333333333333333333333333333333333333333333333333333333333333"
)

func childDecisionJSON(paths string) string {
	return `{"schema_version":1,"parent_run_id":"run-9","parent_plan_digest":"` + childParentPlan + `",` +
		`"child_request_id":"req-9","child_spec_digest":"` + childSpec + `",` +
		`"working_branch_ref":"factory/run-9","allowed_paths":` + paths + `,` +
		`"policy_revision":"` + childPolicy + `"}`
}

func mustDecodeChildDecision(t *testing.T, doc string) ChildDecisionBinding {
	t.Helper()
	binding, err := DecodeChildDecisionBinding([]byte(doc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode child decision: %v", err)
	}
	return binding
}

func TestAllowedPathsAreCanonical(t *testing.T) {
	t.Parallel()

	binding := mustDecodeChildDecision(t, childDecisionJSON(`["src/a","src/a/b.go"]`))
	if len(binding.AllowedPaths) != 2 || binding.WorkingBranchRef != "factory/run-9" {
		t.Errorf("binding = %+v", binding)
	}
	assertChildPathRejections(t)
	assertChildBindingRejections(t)
	if !binding.AllowsPath("src/a") || !binding.AllowsPath("src/a/b.go") {
		t.Error("a listed root or descendant was denied")
	}
	for _, denied := range []string{"src", "src/ab", "src/a/../b", "/src/a", "other/a"} {
		if binding.AllowsPath(denied) {
			t.Errorf("allowed path %q", denied)
		}
	}
	empty := mustDecodeChildDecision(t, childDecisionJSON(`[]`))
	if empty.AllowsPath("src/a") {
		t.Error("an empty allowlist granted a write")
	}
}

func assertChildPathRejections(t *testing.T) {
	t.Helper()
	for _, test := range []struct {
		name  string
		paths string
	}{
		{"unsorted", `["src/b","src/a"]`},
		{"duplicate", `["src/a","src/a"]`},
		{"absolute", `["/src/a"]`},
		{"parent", `["../src/a"]`},
		{"dot", `["./src/a"]`},
		{"inner parent", `["src/../a"]`},
		{"empty component", `["src//a"]`},
		{"empty", `[""]`},
		{"backslash", `["src\\a"]`},
		{"volume", `["C:/src/a"]`},
		{"control", `["src/\u0007a"]`},
		{"C1 control", `["src/\u0080a"]`},
		{"format rune", `["src/\u200b.go"]`},
		{"line separator", `["src/\u2028.go"]`},
		{"git component", `[".git/config"]`},
		{"trailing slash", `["src/a/"]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			rejected := DecodeChildDecisionBinding
			if _, err := rejected([]byte(childDecisionJSON(test.paths)), DefaultLimits()); err == nil {
				t.Errorf("decoded invalid paths %s", test.paths)
			}
		})
	}
}

func assertChildBindingRejections(t *testing.T) {
	t.Helper()
	for _, branch := range []string{"main", "factory/run-8", "factory/run-9/extra", "factory/run 9"} {
		doc := strings.Replace(childDecisionJSON(`["src/a"]`), `"factory/run-9"`, `"`+branch+`"`, 1)
		if _, err := DecodeChildDecisionBinding([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("decoded branch %q", branch)
		}
	}
	for name, change := range map[string]struct{ old, fresh string }{
		"no version":    {`"schema_version":1,`, ``},
		"no parent run": {`"parent_run_id":"run-9",`, ``},
		"null plan":     {`"parent_plan_digest":"` + childParentPlan + `"`, `"parent_plan_digest":null`},
		"short spec":    {`"child_spec_digest":"` + childSpec + `"`, `"child_spec_digest":"short"`},
		"no request":    {`"child_request_id":"req-9",`, ``},
		"null paths":    {`"allowed_paths":["src/a"]`, `"allowed_paths":null`},
		"no paths":      {`,"allowed_paths":["src/a"]`, ``},
		"bad policy":    {`"policy_revision":"` + childPolicy + `"`, `"policy_revision":"short"`},
		"unknown key":   {`"policy_revision":`, `"scope":[],"policy_revision":`},
		"null branch":   {`"working_branch_ref":"factory/run-9"`, `"working_branch_ref":null`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			doc := strings.Replace(childDecisionJSON(`["src/a"]`), change.old, change.fresh, 1)
			if _, err := DecodeChildDecisionBinding([]byte(doc), DefaultLimits()); err == nil {
				t.Errorf("decoded %s", name)
			}
		})
	}
}

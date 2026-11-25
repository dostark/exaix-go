package l0

import (
	"encoding/json"
	"slices"
	"testing"
)

type mergeCase struct {
	Inputs []string `json:"inputs"`
	Merged string   `json:"merged"`
}

type extractCase struct {
	Input   string  `json:"input"`
	Section string  `json:"section"`
	Value   *string `json:"value"`
	Error   string  `json:"error"`
}

type appendCase struct {
	Request    string `json:"request"`
	StepOutput string `json:"step_output"`
	Value      string `json:"value"`
}

type templateCase struct {
	Template string                     `json:"template"`
	Context  map[string]json.RawMessage `json:"context"`
	Value    *string                    `json:"value"`
	Error    string                     `json:"error"`
}

type transformsFixture struct {
	Passthrough string         `json:"passthrough"`
	Merge       []mergeCase    `json:"merge"`
	Extract     []extractCase  `json:"extract"`
	Append      []appendCase   `json:"append"`
	Template    []templateCase `json:"template"`
}

type portalContextCase struct {
	Args struct {
		PortalAlias    string  `json:"portalAlias"`
		PortalRoot     string  `json:"portalRoot"`
		RepositoryRoot *string `json:"repositoryRoot"`
		FileList       *string `json:"fileList"`
	} `json:"args"`
	Block string `json:"block"`
}

func loadTransforms(t *testing.T) (transformsFixture, []portalContextCase) {
	t.Helper()
	var ref struct {
		Transforms    transformsFixture   `json:"transforms"`
		PortalContext []portalContextCase `json:"portal_context"`
	}
	loadBehaviorFixture(t, "func_helpers", &ref)
	return ref.Transforms, ref.PortalContext
}

func TestFlowTransformsMatchReference(t *testing.T) {
	ref, _ := loadTransforms(t)
	if got := Passthrough("same"); got != ref.Passthrough {
		t.Errorf("Passthrough: got %q", got)
	}
	for _, tc := range ref.Merge {
		if got := MergeAsContext(tc.Inputs); got != tc.Merged {
			t.Errorf("MergeAsContext(%q)\n got: %q\nwant: %q", tc.Inputs, got, tc.Merged)
		}
	}
	for _, tc := range ref.Append {
		if got := AppendToRequest(tc.Request, tc.StepOutput); got != tc.Value {
			t.Errorf("AppendToRequest(%q, %q): got %q", tc.Request, tc.StepOutput, got)
		}
	}
	for _, tc := range ref.Extract {
		got, err := ExtractSection(tc.Input, tc.Section)
		checkTransformResult(t, "ExtractSection("+tc.Section+")", got, err, tc.Value, tc.Error)
	}
	for _, tc := range ref.Template {
		got, err := TemplateFill(tc.Template, tc.Context)
		checkTransformResult(t, "TemplateFill("+tc.Template+")", got, err, tc.Value, tc.Error)
	}
}

// checkTransformResult compares a value or an error message with the reference.
func checkTransformResult(t *testing.T, name, got string, err error, want *string, wantError string) {
	t.Helper()
	switch {
	case wantError != "":
		if err == nil || err.Error() != wantError {
			t.Errorf("%s: got error %v, want %q", name, err, wantError)
		}
	case err != nil || got != *want:
		t.Errorf("%s: got %q %v, want %q", name, got, err, *want)
	}
}

func TestPromptContextBlockMatchesReference(t *testing.T) {
	_, cases := loadTransforms(t)
	for _, tc := range cases {
		args := PortalContextArgs{PortalAlias: tc.Args.PortalAlias, PortalRoot: tc.Args.PortalRoot}
		if tc.Args.RepositoryRoot != nil {
			args.RepositoryRoot = *tc.Args.RepositoryRoot
		}
		if tc.Args.FileList != nil {
			args.FileList = *tc.Args.FileList
		}
		if got := BuildPortalContextBlock(args); got != tc.Block {
			t.Errorf("BuildPortalContextBlock(%+v)\n got: %q\nwant: %q", tc.Args, got, tc.Block)
		}
	}
}

func TestTemplateFillTreatsValuesLiterally(t *testing.T) {
	got, err := TemplateFill("{{a}}{{a}} {{b}}", map[string]json.RawMessage{
		"a": json.RawMessage(`"$&"`), "b": json.RawMessage(`"{{a}}"`),
	})
	if err != nil || got != "$&$& {{a}}" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestMergeAsContextDoesNotChangeItsInput(t *testing.T) {
	inputs := []string{"# Title\nfirst", "second"}
	before := slices.Clone(inputs)
	MergeAsContext(inputs)
	if !slices.Equal(inputs, before) {
		t.Fatalf("input changed: %q", inputs)
	}
}

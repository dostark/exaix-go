package l0

import (
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

type parsedChange struct {
	Path       string             `json:"path"`
	Operation  leaf.FileOperation `json:"operation"`
	Content    *string            `json:"content"`
	OldContent *string            `json:"oldContent"`
}

type parseCase struct {
	Response string `json:"response"`
	Result   struct {
		Changes      []parsedChange `json:"changes"`
		InvalidPaths []string       `json:"invalidPaths"`
		Errors       []string       `json:"errors"`
	} `json:"result"`
}

type validateCase struct {
	Root   string `json:"root"`
	Path   string `json:"path"`
	Result struct {
		Valid bool    `json:"valid"`
		Error *string `json:"error"`
	} `json:"result"`
}

type codeParserFixture struct {
	PortalRoot string         `json:"portal_root"`
	Parse      []parseCase    `json:"parse"`
	Validate   []validateCase `json:"validate"`
}

func TestCodeParserMatchesReference(t *testing.T) {
	var ref struct {
		CodeParser codeParserFixture `json:"code_parser"`
	}
	loadBehaviorFixture(t, "func_helpers", &ref)
	for _, tc := range ref.CodeParser.Parse {
		checkParseCase(t, tc, ref.CodeParser.PortalRoot)
	}
	for _, tc := range ref.CodeParser.Validate {
		got := ValidateFilePath(tc.Path, tc.Root)
		if got.Valid != tc.Result.Valid || !equalOptional(got.Error, tc.Result.Error) {
			t.Errorf("ValidateFilePath(%q, %q): got %+v, want %+v", tc.Path, tc.Root, got, tc.Result)
		}
	}
}

func checkParseCase(t *testing.T, tc parseCase, root string) {
	t.Helper()
	got := ParseCodeGeneration(tc.Response, root)
	if len(got.Changes) != len(tc.Result.Changes) {
		t.Errorf("%q: got %d changes, want %d", tc.Response, len(got.Changes), len(tc.Result.Changes))
		return
	}
	for i, want := range tc.Result.Changes {
		change := got.Changes[i]
		if change.Path != want.Path || change.Operation != want.Operation ||
			!equalOptional(change.Content, want.Content) || !equalOptional(change.OldContent, want.OldContent) {
			t.Errorf("%q change %d: got %+v, want %+v", tc.Response, i, change, want)
		}
	}
	if !slices.Equal(orEmpty(got.InvalidPaths), orEmpty(tc.Result.InvalidPaths)) ||
		!slices.Equal(orEmpty(got.Errors), orEmpty(tc.Result.Errors)) {
		t.Errorf("%q: got %v %v, want %v %v", tc.Response, got.InvalidPaths, got.Errors,
			tc.Result.InvalidPaths, tc.Result.Errors)
	}
}

func equalOptional(got, want *string) bool {
	if got == nil || want == nil {
		return got == want
	}
	return *got == *want
}

package l0

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const yamlFailurePrefix = "Failed to parse YAML frontmatter:"

type frontmatterCase struct {
	Input     string   `json:"input"`
	Body      string   `json:"body"`
	TraceID   string   `json:"trace_id"`
	AgentRole string   `json:"agent_role"`
	Status    string   `json:"status"`
	Priority  int      `json:"priority"`
	Tags      []string `json:"tags"`
	Runner    *string  `json:"runner_kind"`
	Error     string   `json:"error"`
}

type parsingFixture struct {
	Valid struct {
		Input     string `json:"input"`
		Body      string `json:"body"`
		TraceID   string `json:"trace_id"`
		AgentRole string `json:"agent_role"`
		Status    string `json:"status"`
	} `json:"valid"`
	Invalid []frontmatterCase `json:"invalid"`
	Extra   []frontmatterCase `json:"extra"`
}

func TestMarkdownParsingMatchesReference(t *testing.T) {
	var ref parsingFixture
	loadBehaviorFixture(t, "parsing", &ref)
	valid, err := ParseFrontmatter(ref.Valid.Input)
	if err != nil {
		t.Fatalf("valid input: %v", err)
	}
	if valid.Body != ref.Valid.Body || valid.Request.TraceID != ref.Valid.TraceID ||
		valid.Request.AgentRole != ref.Valid.AgentRole || string(valid.Request.Status) != ref.Valid.Status {
		t.Fatalf("valid input: got %+v", valid)
	}
	for _, tc := range slices.Concat(ref.Invalid, ref.Extra) {
		got, err := ParseFrontmatter(tc.Input)
		switch {
		case tc.Error != "":
			checkFrontmatterError(t, tc, err)
		case err != nil:
			t.Errorf("%q: %v", tc.Input, err)
		default:
			checkParsedRequest(t, tc, got)
		}
	}
}

func checkParsedRequest(t *testing.T, tc frontmatterCase, got ParsedRequest) {
	t.Helper()
	request := got.Request
	runner := ""
	if request.RunnerKind.IsSet() {
		runner = request.RunnerKind.Value
	}
	wantRunner := ""
	if tc.Runner != nil {
		wantRunner = *tc.Runner
	}
	if got.Body != tc.Body || request.TraceID != tc.TraceID || request.AgentRole != tc.AgentRole ||
		request.Status != leaf.RequestStatus(tc.Status) || request.Priority != tc.Priority ||
		len(request.Tags) != len(tc.Tags) || runner != wantRunner {
		t.Errorf("%q: got %+v, want %+v", tc.Input, got, tc)
	}
}

func checkFrontmatterError(t *testing.T, tc frontmatterCase, err error) {
	t.Helper()
	switch {
	case err == nil:
		t.Errorf("%q: expected the error %q", tc.Input, tc.Error)
	case strings.HasPrefix(tc.Error, yamlFailurePrefix):
		if _, ok := errors.AsType[*FrontmatterYAMLError](err); !ok {
			t.Errorf("%q: got %T, want a YAML error", tc.Input, err)
		}
		if strings.HasSuffix(tc.Error, ErrFrontmatterNotObject.Error()) && !errors.Is(err, ErrFrontmatterNotObject) {
			t.Errorf("%q: got %v, want the not an object error", tc.Input, err)
		}
	case strings.HasPrefix(tc.Error, "Request validation failed:"):
		validation, ok := errors.AsType[*RequestValidationError](err)
		if !ok {
			t.Errorf("%q: got %T, want a validation error", tc.Input, err)
			return
		}
		if got, want := issuePaths(validation), referencePaths(tc.Error); !slices.Equal(got, want) {
			t.Errorf("%q: got the issue paths %q, want %q", tc.Input, got, want)
		}
	case !errors.Is(err, ErrNoFrontmatter) || err.Error() != tc.Error:
		t.Errorf("%q\n got: %q\nwant: %q", tc.Input, err.Error(), tc.Error)
	}
}

func issuePaths(err *RequestValidationError) []string {
	paths := make([]string, len(err.Issues))
	for i, issue := range err.Issues {
		paths[i] = formatIssuePath(issue.Path)
	}
	return paths
}

// referencePaths reads the path of each "  - path: message" line of a reference validation error.
func referencePaths(message string) []string {
	lines := strings.Split(message, "\n")[1:]
	paths := make([]string, len(lines))
	for i, line := range lines {
		paths[i], _, _ = strings.Cut(strings.TrimPrefix(line, "  - "), ": ")
	}
	return paths
}

func TestFrontmatterRegexAndActionTypes(t *testing.T) {
	if got := ParserActivityActionRequestValidated; got != "request.validated" {
		t.Errorf("validated: %q", got)
	}
	if got := ParserActivityActionRequestValidationFailed; got != "request.validation_failed" {
		t.Errorf("validation failed: %q", got)
	}
	match := FrontmatterRegex().FindStringSubmatch("---\na: 1\n---\nbody")
	if len(match) != 3 || match[1] != "a: 1" || match[2] != "body" {
		t.Fatalf("regex match: %q", match)
	}
}

func FuzzParseMarkdownFrontmatter(f *testing.F) {
	for _, seed := range []string{"", "---\n---\n", "---\na: 1\n---\nbody", "---\r\na\r\n---", "x---\n---"} {
		f.Add(seed)
	}
	f.Fuzz(func(_ *testing.T, input string) {
		_, _ = ParseFrontmatter(input)
	})
}

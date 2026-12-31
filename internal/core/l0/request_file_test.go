package l0

import (
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

type requestSubjectCase struct {
	Explicit    string `json:"explicit"`
	Description string `json:"description"`
	Expected    string `json:"expected"`
}

type requestSplitCase struct {
	Input       string          `json:"input"`
	Frontmatter json.RawMessage `json:"frontmatter"`
	Body        string          `json:"body"`
}

type requestFormatInput struct {
	Description  string   `json:"description"`
	AgentRole    string   `json:"agent_role"`
	Portal       string   `json:"portal"`
	TargetBranch string   `json:"target_branch"`
	Priority     string   `json:"priority"`
	Subject      string   `json:"subject"`
	Skills       []string `json:"skills"`
	Tags         []string `json:"tags"`
	Source       string   `json:"source"`
	CreatedBy    string   `json:"created_by"`
	TraceID      string   `json:"trace_id"`
	Created      string   `json:"created"`
}

type requestFormatCase struct {
	Input    requestFormatInput `json:"input"`
	Filename string             `json:"filename"`
	Content  string             `json:"content"`
}

type requestParseEvent struct {
	Level  string `json:"level"`
	Action string `json:"action"`
}

type requestParseCase struct {
	Input       string              `json:"input"`
	OK          bool                `json:"ok"`
	Frontmatter json.RawMessage     `json:"frontmatter"`
	Body        string              `json:"body"`
	Rejected    *string             `json:"rejected"`
	Events      []requestParseEvent `json:"events"`
}

type requestFileReference struct {
	SchemaVersion int                  `json:"schema_version"`
	Reference     string               `json:"reference"`
	Lockfile      string               `json:"lockfile"`
	Subjects      []requestSubjectCase `json:"subjects"`
	Split         []requestSplitCase   `json:"split"`
	Format        []requestFormatCase  `json:"format"`
	Parse         []requestParseCase   `json:"parse"`
}

func loadRequestFileReference(t *testing.T) requestFileReference {
	t.Helper()
	raw, err := fs.ReadFile(referenceTree, "testdata/reference/request_file.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference requestFileReference
	if decodeErr := json.Unmarshal(raw, &reference); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if reference.Reference != pinnedParent {
		t.Fatalf("reference = %q, want %q", reference.Reference, pinnedParent)
	}
	return reference
}

func TestRequestFileFormatMatchesReference(t *testing.T) {
	reference := loadRequestFileReference(t)
	assertSubjectCases(t, reference.Subjects)
	t.Run("split", func(t *testing.T) { assertSplitCases(t, reference.Split) })
	t.Run("format", func(t *testing.T) { assertFormatCases(t, reference.Format) })
}

func assertSubjectCases(t *testing.T, cases []requestSubjectCase) {
	t.Helper()
	for _, test := range cases {
		got := ResolveSubject(test.Explicit, test.Description)
		if got != test.Expected {
			t.Errorf("ResolveSubject(%q, %q) = %q, want %q",
				test.Explicit, test.Description, got, test.Expected)
		}
	}
}

func assertSplitCases(t *testing.T, cases []requestSplitCase) {
	t.Helper()
	for _, test := range cases {
		frontmatter, body := SplitInputFrontmatter(test.Input)
		if body != test.Body {
			t.Errorf("body = %q, want %q", body, test.Body)
		}
		if string(test.Frontmatter) == "null" || len(test.Frontmatter) == 0 {
			if frontmatter != nil {
				t.Errorf("frontmatter = %+v, want nil", frontmatter)
			}
			continue
		}
		if frontmatter == nil {
			t.Fatalf("frontmatter = nil, want %s", test.Frontmatter)
		}
		assertRequestJSON(t, frontmatter, test.Frontmatter)
	}
}

func assertFormatCases(t *testing.T, cases []requestFormatCase) {
	t.Helper()
	for index, test := range cases {
		test.Content = correctedString(t, "request_file.json", "format", index, "content", test.Content)
		created, err := time.Parse(time.RFC3339Nano, test.Input.Created)
		if err != nil {
			t.Fatal(err)
		}
		filename, content, formatErr := FormatRequestFile(RequestCreateInput{
			Description:  test.Input.Description,
			AgentRole:    test.Input.AgentRole,
			Portal:       test.Input.Portal,
			TargetBranch: test.Input.TargetBranch,
			Priority:     test.Input.Priority,
			Subject:      test.Input.Subject,
			Skills:       test.Input.Skills,
			Tags:         test.Input.Tags,
			Source:       test.Input.Source,
			CreatedBy:    test.Input.CreatedBy,
			TraceID:      test.Input.TraceID,
			CreatedAt:    created,
		})
		if formatErr != nil {
			t.Fatalf("FormatRequestFile: %v", formatErr)
		}
		if filename != test.Filename {
			t.Errorf("filename = %q, want %q", filename, test.Filename)
		}
		if content != test.Content {
			t.Errorf("content =\n%s\nwant\n%s", content, test.Content)
		}
	}
}

func TestParseRequestFileMatchesReference(t *testing.T) {
	reference := loadRequestFileReference(t)
	for index, test := range reference.Parse {
		test.Frontmatter = correctedRaw(t, "request_file.json", "parse", index, "frontmatter", test.Frontmatter)
		if err := assertParseCase(t, test); err != nil {
			t.Errorf("case %d: %v", index, err)
		}
	}
}

func assertParseCase(t *testing.T, test requestParseCase) error {
	t.Helper()
	parsed, err := ParseRequestFile(test.Input)
	if !test.OK {
		return assertParseRefusal(test, err)
	}
	if err != nil {
		return err
	}
	if parsed.Body != test.Body {
		t.Errorf("body = %q, want %q", parsed.Body, test.Body)
	}
	assertRequestJSON(t, parsed.Frontmatter, test.Frontmatter)
	wants := warningEvents(test.Events)
	if !reflect.DeepEqual(append([]string{}, parsed.Warnings...), wants) {
		t.Errorf("warnings = %v, want %v", parsed.Warnings, wants)
	}
	return nil
}

func assertParseRefusal(test requestParseCase, err error) error {
	if err == nil {
		return errors.New("parse succeeded, want refusal")
	}
	var fileErr *RequestFileError
	if !errors.As(err, &fileErr) {
		return errors.New("refusal is not a RequestFileError")
	}
	if want := refusalCategory(test); fileErr.Category != want {
		return errors.New("category = " + fileErr.Category + ", want " + want)
	}
	if test.Rejected != nil && fileErr.Field != *test.Rejected {
		return errors.New("field = " + fileErr.Field + ", want " + *test.Rejected)
	}
	return nil
}

func warningEvents(events []requestParseEvent) []string {
	wants := make([]string, 0, len(events))
	for _, event := range events {
		if event.Level == "warn" {
			wants = append(wants, event.Action)
		}
	}
	return wants
}

func refusalCategory(test requestParseCase) string {
	if test.Rejected != nil {
		switch *test.Rejected {
		case "effort":
			return RequestFileErrorEffortInvalid
		case "thinking":
			return RequestFileErrorThinkingInvalid
		}
	}
	if len(test.Events) > 0 {
		switch test.Events[0].Action {
		case "frontmatter.missing_trace_id":
			return RequestFileErrorMissingTraceID
		case "frontmatter.invalid":
			return RequestFileErrorFrontmatterInvalid
		case "file.parse_failed":
			return RequestFileErrorParseFailed
		}
	}
	return RequestFileErrorFrontmatterInvalid
}

func assertRequestJSON(t *testing.T, value any, want json.RawMessage) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var gotAny, wantAny any
	if decodeErr := json.Unmarshal(encoded, &gotAny); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if decodeErr := json.Unmarshal(want, &wantAny); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if !reflect.DeepEqual(gotAny, wantAny) {
		t.Errorf("value = %s, want %s", encoded, want)
	}
}

// TestResolveSubjectTruncatesCleanly checks fallback subjects with Unicode rune truncation and
// leader stripping, ensuring multi-byte runes are never split.
func TestResolveSubjectTruncatesCleanly(t *testing.T) {
	cases := []struct{ description, want string }{
		{
			"Überprüfe die Anmeldung für München und Köln, danach prüfe alle Fälle sorgfältig",
			"Überprüfe die Anmeldung für München und Köln, danach prüfe…",
		},
		{
			"東京の請求書システムを更新して、すべてのテストを確認し、結果を報告してください。それから次の段階へ進みます",
			"東京の請求書システムを更新して、すべてのテストを確認し、結果を報告してください。それから次の段階へ進みます",
		},
		{
			"Add the login flow  with   extra words that run past the sixty character limit here",
			"Add the login flow  with   extra words that run past the…",
		},
		{"\r\n\u00a0#  1. Fix the parser\tbefore release", "Fix the parser\tbefore release"},
		{
			"Deploy 🚀 rockets and check the telemetry from every launch site before tonight 🚀🚀",
			"Deploy 🚀 rockets and check the telemetry from every launch…",
		},
		{
			"Deploy the new release candidate to staging and verify ab🚀 more",
			"Deploy the new release candidate to staging and verify ab🚀…",
		},
		{strings.Repeat("a", 59) + "🚀tail", strings.Repeat("a", 59) + "🚀…"},
		{strings.Repeat("a", 60) + "🚀tail", strings.Repeat("a", 60) + "…"},
		{"\ufeffFix the bug", "Fix the bug"},
		{"\u0085Fix the bug", "\u0085Fix the bug"},
		{"Fix the bug\ufeff", "Fix the bug"},
	}
	for _, test := range cases {
		got := ResolveSubject("", test.description)
		if got != test.want || !utf8.ValidString(got) {
			t.Errorf("ResolveSubject(%q) = %q, want %q", test.description, got, test.want)
		}
	}
	explicit := []struct{ subject, want string }{
		{"\ufeffSubject\ufeff", "Subject"},
		{" \u0085Subject", "\u0085Subject"},
	}
	for _, test := range explicit {
		if got := ResolveSubject(test.subject, "ignored"); got != test.want {
			t.Errorf("ResolveSubject(%q, ...) = %q, want %q", test.subject, got, test.want)
		}
	}
}

// TestFormatRequestFileRoundTripsScalars formats values that need YAML quoting and parses them back unchanged.
func TestFormatRequestFileRoundTripsScalars(t *testing.T) {
	values := []string{
		`Fix "login": #1`, "true", "123", "- item", "it's fine", "a # b", "{x}", "[x]", "@owner",
		"日本語の件名", "null", "~", "*alias", "!tag", "%directive", "> folded", "| literal", "ends with:",
	}
	for _, value := range values {
		_, content, err := FormatRequestFile(RequestCreateInput{
			Description: "Do the work.", Subject: value, TargetBranch: value, Source: RequestSourceFile,
			CreatedBy: "user", TraceID: "12345678-1234-4123-8123-1234567890ab",
			CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
		})
		if err != nil {
			t.Fatalf("format %q: %v", value, err)
		}
		parsed, err := ParseRequestFile(content)
		if err != nil {
			t.Fatalf("parse %q: %v\n%s", value, err, content)
		}
		fm := parsed.Frontmatter
		if fm.Subject == nil || *fm.Subject != value || fm.TargetBranch == nil || *fm.TargetBranch != value {
			t.Errorf("value %q round trip: subject %v, target_branch %v\n%s",
				value, fm.Subject, fm.TargetBranch, content)
		}
	}
}

func TestRequestFrontmatterDeliverableRoundTrip(t *testing.T) {
	const traceID = "12345678-1234-4123-8123-1234567890ab"
	raw := "---\ntrace_id: \"" + traceID + "\"\ndeliverable: investigation\n---\n\nDo it.\n"
	frontmatter, body := SplitInputFrontmatter(raw)
	if frontmatter == nil || frontmatter.Deliverable == nil ||
		*frontmatter.Deliverable != leaf.DeliverableInvestigation || body != "Do it.\n" {
		t.Fatalf("split deliverable = %+v, body = %q", frontmatter, body)
	}
	kind := leaf.DeliverableInvestigation
	_, content, err := FormatRequestFile(RequestCreateInput{
		Description: "Do it.", Deliverable: &kind, Source: RequestSourceFile,
		CreatedBy: "operator", TraceID: traceID,
		CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "\ndeliverable: investigation\n") {
		t.Fatalf("formatted request lacks deliverable:\n%s", content)
	}
	parsed, err := ParseRequestFile(content)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Frontmatter.Deliverable == nil || *parsed.Frontmatter.Deliverable != leaf.DeliverableInvestigation {
		t.Fatalf("round-trip deliverable = %v", parsed.Frontmatter.Deliverable)
	}
	bad := leaf.DeliverableKind("invalid")
	if _, _, err = FormatRequestFile(RequestCreateInput{
		Description: "Do it.", Deliverable: &bad, Source: RequestSourceFile,
		CreatedBy: "operator", TraceID: traceID,
		CreatedAt: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC),
	}); err == nil {
		t.Fatal("FormatRequestFile accepted an invalid deliverable")
	}
}

//nolint:gocognit,gocyclo // The key test checks decode, warning and format cases together.
func TestRequestFrontmatterAnalyzeKey(t *testing.T) {
	const traceID = "12345678-1234-4123-8123-1234567890ab"
	request := func(frontmatter string) string {
		return "---\ntrace_id: \"" + traceID + "\"\n" + frontmatter + "---\n\nDo it.\n"
	}
	t.Run("absent key decodes as nil", func(t *testing.T) {
		parsed, err := ParseRequestFile(request(""))
		if err != nil {
			t.Fatal(err)
		}
		if parsed.Frontmatter.Analyze != nil || len(parsed.Warnings) != 0 {
			t.Fatalf("absent analyze = %v, warnings = %v", parsed.Frontmatter.Analyze, parsed.Warnings)
		}
		if fm, _ := SplitInputFrontmatter(request("")); fm == nil || fm.Analyze != nil {
			t.Fatalf("split absent analyze = %+v", fm)
		}
	})
	for _, mode := range []leaf.AnalysisMode{
		leaf.AnalysisModeHeuristic, leaf.AnalysisModeLLM, leaf.AnalysisModeHybrid,
	} {
		t.Run("decodes "+string(mode), func(t *testing.T) {
			raw := request("analyze: " + string(mode) + "\n")
			parsed, err := ParseRequestFile(raw)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Frontmatter.Analyze == nil || *parsed.Frontmatter.Analyze != mode {
				t.Fatalf("analyze = %v, want %s", parsed.Frontmatter.Analyze, mode)
			}
			if len(parsed.Warnings) != 0 {
				t.Fatalf("warnings = %v", parsed.Warnings)
			}
			frontmatter, _ := SplitInputFrontmatter(raw)
			if frontmatter == nil || frontmatter.Analyze == nil || *frontmatter.Analyze != mode {
				t.Fatalf("split analyze = %+v, want %s", frontmatter, mode)
			}
		})
	}
	for _, malformed := range []string{
		"analyze: full\n", "analyze: [llm]\n", "analyze: 3\n", "analyze: null\n",
	} {
		t.Run("malformed "+strings.TrimSpace(malformed), func(t *testing.T) {
			raw := request(malformed)
			parsed, err := ParseRequestFile(raw)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Frontmatter.Analyze != nil {
				t.Fatalf("malformed analyze = %v, want nil", parsed.Frontmatter.Analyze)
			}
			if !reflect.DeepEqual(parsed.Warnings, []string{WarningFrontmatterAnalyzeMalformed}) {
				t.Fatalf("warnings = %v, want %s", parsed.Warnings, WarningFrontmatterAnalyzeMalformed)
			}
			if frontmatter, _ := SplitInputFrontmatter(raw); frontmatter == nil || frontmatter.Analyze != nil {
				t.Fatalf("split malformed analyze = %+v, want nil", frontmatter)
			}
		})
	}
	t.Run("format writes key after target_branch and before skills only when set", func(t *testing.T) {
		created := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
		base := RequestCreateInput{
			Description: "Do it.", Portal: "docs", TargetBranch: "main",
			Skills: []string{"a"}, Tags: []string{"b"}, Source: RequestSourceFile,
			CreatedBy: "operator", TraceID: traceID, CreatedAt: created,
		}
		_, unsetContent, err := FormatRequestFile(base)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(unsetContent, "analyze:") {
			t.Fatalf("unset analyze wrote key:\n%s", unsetContent)
		}
		for _, mode := range []leaf.AnalysisMode{
			leaf.AnalysisModeHeuristic, leaf.AnalysisModeLLM, leaf.AnalysisModeHybrid,
		} {
			input := base
			input.Analyze = mode
			_, content, err := FormatRequestFile(input)
			if err != nil {
				t.Fatal(err)
			}
			want := "target_branch: main\nanalyze: " + string(mode) + "\nskills: [\"a\"]\n"
			if !strings.Contains(content, want) {
				t.Fatalf("formatted analyze %s missing %q:\n%s", mode, want, content)
			}
			parsed, err := ParseRequestFile(content)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Frontmatter.Analyze == nil || *parsed.Frontmatter.Analyze != mode {
				t.Fatalf("round-trip analyze = %v, want %s", parsed.Frontmatter.Analyze, mode)
			}
		}
	})
}

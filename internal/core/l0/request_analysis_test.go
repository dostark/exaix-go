package l0

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const requestAnalysisFixturePath = "testdata/reference/request_analysis.json"

type fixtureAmbiguity struct {
	Description           string   `json:"description"`
	Impact                string   `json:"impact"`
	Interpretations       []string `json:"interpretations"`
	ClarificationQuestion *string  `json:"clarificationQuestion"`
}

type fixtureHeuristicExpected struct {
	Complexity         string             `json:"complexity"`
	TaskType           string             `json:"task_type"`
	ReferencedFiles    []string           `json:"referenced_files"`
	Ambiguities        []fixtureAmbiguity `json:"ambiguities"`
	Tags               []string           `json:"tags"`
	Constraints        []string           `json:"constraints"`
	ActionabilityScore int                `json:"actionability_score"`
}

type fixturePromptPair struct {
	AnalysisPrompt string `json:"analysis_prompt"`
	ReviewPrompt   string `json:"review_prompt"`
}

type fixtureRequestAnalysis struct {
	FixedNow  string `json:"fixed_now"`
	Heuristic []struct {
		ID       string                   `json:"id"`
		Text     string                   `json:"text"`
		Expected fixtureHeuristicExpected `json:"expected"`
	} `json:"heuristic"`
	FileReferences []struct {
		ID       string   `json:"id"`
		Text     string   `json:"text"`
		Expected []string `json:"expected"`
	} `json:"file_references"`
	ParseAnalysis []struct {
		ID           string `json:"id"`
		Content      string `json:"content"`
		OK           bool   `json:"ok"`
		ExpectedJSON string `json:"expected_json"`
	} `json:"parse_analysis"`
	Prompts []struct {
		ID             string            `json:"id"`
		Text           string            `json:"text"`
		Context        fixtureContext    `json:"context"`
		MemoryText     string            `json:"memory_text"`
		FirstReply     string            `json:"first_reply"`
		Expected       fixturePromptPair `json:"expected"`
		KeptWithMemory fixturePromptPair `json:"kept_with_memory"`
		Divergence     string            `json:"divergence"`
	} `json:"prompts"`
	Fallback []struct {
		ID           string `json:"id"`
		Text         string `json:"text"`
		ExpectedJSON string `json:"expected_json"`
	} `json:"fallback"`
	Complete []struct {
		ID           string `json:"id"`
		Text         string `json:"text"`
		ExpectedJSON string `json:"expected_json"`
	} `json:"complete"`
	MergeFileRefs []struct {
		ID                      string   `json:"id"`
		Text                    string   `json:"text"`
		LLMReferencedFiles      []string `json:"llm_referenced_files"`
		HeuristicReferenced     []string `json:"heuristic_referenced_files"`
		ExpectedReferencedFiles []string `json:"expected_referenced_files"`
	} `json:"merge_file_refs"`
	SaveAnalysis struct {
		Analysis     json.RawMessage `json:"analysis"`
		ExpectedJSON string          `json:"expected_json"`
	} `json:"save_analysis"`
	ApplyAnalysis []struct {
		ID      string `json:"id"`
		Request struct {
			Text      string   `json:"text"`
			Tags      []string `json:"tags"`
			TaskType  string   `json:"task_type"`
			FilePaths []string `json:"file_paths"`
		} `json:"request"`
		AnalysisJSON string `json:"analysis_json"`
		Expected     struct {
			Tags      []string `json:"tags"`
			TaskType  string   `json:"task_type"`
			FilePaths []string `json:"file_paths"`
		} `json:"expected"`
	} `json:"apply_analysis"`
	Modes []struct {
		ID                     string          `json:"id"`
		Mode                   string          `json:"mode"`
		ActionabilityThreshold int             `json:"actionability_threshold"`
		Text                   string          `json:"text"`
		TextRepeat             *fixtureRepeat  `json:"text_repeat"`
		Context                fixtureContext  `json:"context"`
		Responses              json.RawMessage `json:"responses"`
		ExpectedJSON           string          `json:"expected_json"`
		Divergence             string          `json:"divergence"`
	} `json:"modes"`
}

type fixtureContext struct {
	AgentRole string `json:"agent_role"`
	Priority  string `json:"priority"`
}

type fixtureRepeat struct {
	Char   string `json:"char"`
	Count  int    `json:"count"`
	Suffix string `json:"suffix"`
}

func loadRequestAnalysisReference(t *testing.T) fixtureRequestAnalysis {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, requestAnalysisFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture fixtureRequestAnalysis
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.FixedNow == "" || len(fixture.Heuristic) == 0 || len(fixture.Modes) == 0 {
		t.Fatal("incomplete request analysis fixture")
	}
	return fixture
}

func fixtureFixedNow(t *testing.T, fixture fixtureRequestAnalysis) time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339Nano, fixture.FixedNow)
	if err != nil {
		t.Fatal(err)
	}
	return now
}

func fixtureAnalysisFromJSON(t *testing.T, raw string) schemas.RequestAnalysis {
	t.Helper()
	analysis, err := schemas.DecodeRequestAnalysis([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode fixture analysis: %v", err)
	}
	return analysis
}

func ambiguityFixtures(ambiguities []schemas.Ambiguity) []fixtureAmbiguity {
	out := make([]fixtureAmbiguity, 0, len(ambiguities))
	for _, ambiguity := range ambiguities {
		entry := fixtureAmbiguity{
			Description: ambiguity.Description, Impact: string(ambiguity.Impact),
			Interpretations: cloneOrEmpty(ambiguity.Interpretations),
		}
		if ambiguity.ClarificationQuestion.IsSet() {
			value := ambiguity.ClarificationQuestion.Value
			entry.ClarificationQuestion = &value
		}
		out = append(out, entry)
	}
	return out
}

func TestAnalyzeHeuristicMatchesReference(t *testing.T) {
	for index, tc := range loadRequestAnalysisReference(t).Heuristic {
		t.Run(tc.ID, func(t *testing.T) {
			want := tc.Expected
			rawWant, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(
				correctedRaw(t, "request_analysis.json", "heuristic", index, "expected", rawWant), &want,
			); err != nil {
				t.Fatal(err)
			}
			got := AnalyzeHeuristic(tc.Text, AnalysisContext{})
			if string(got.Complexity) != want.Complexity ||
				string(got.TaskType) != want.TaskType ||
				got.ActionabilityScore != want.ActionabilityScore {
				t.Fatalf("heuristic = %+v, want %+v", got, want)
			}
			if !slices.Equal(got.ReferencedFiles, want.ReferencedFiles) ||
				!slices.Equal(got.Tags, want.Tags) ||
				!slices.Equal(got.Constraints, want.Constraints) ||
				!reflect.DeepEqual(ambiguityFixtures(got.Ambiguities), want.Ambiguities) {
				t.Fatalf("heuristic slices = %+v, want %+v", got, want)
			}
		})
	}
}

func TestAnalysisVerbTiesKeepKeptOrder(t *testing.T) {
	if got := classifyHeuristicTaskType("New fix for the parser."); got != leaf.TaskTypeBugfix {
		t.Fatalf("verb tie task type = %q, want bugfix", got)
	}
	if got := classifyHeuristicTaskType("Add tests for the parser."); got != leaf.TaskTypeTest {
		t.Fatalf("longer verb task type = %q, want test", got)
	}
}

func TestFileReferenceScanMatchesReference(t *testing.T) {
	for index, tc := range loadRequestAnalysisReference(t).FileReferences {
		t.Run(tc.ID, func(t *testing.T) {
			rawWant, err := json.Marshal(tc.Expected)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			if err := json.Unmarshal(
				correctedRaw(t, "request_analysis.json", "file_references", index, "expected", rawWant), &want,
			); err != nil {
				t.Fatal(err)
			}
			if got := scanFileReferences(tc.Text); !slices.Equal(got, want) {
				t.Fatalf("scanFileReferences(%q) = %v, want %v", tc.Text, got, want)
			}
		})
	}
}

//nolint:gocognit // The prompt test checks both recorded prompt pairs and the memory divergence.
func TestAnalysisContextPromptMatchesReference(t *testing.T) {
	fixture := loadRequestAnalysisReference(t)
	for _, tc := range fixture.Prompts {
		t.Run(tc.ID, func(t *testing.T) {
			ctx := AnalysisContext{AgentRole: tc.Context.AgentRole, Priority: tc.Context.Priority}
			cfg := schemas.RequestAnalysisConfig{}
			if got := BuildAnalysisPrompt(tc.Text, ctx, cfg); got != tc.Expected.AnalysisPrompt {
				t.Fatalf("analysis prompt mismatch:\n%s", got)
			}
			core, err := ParseAnalysisResponse(tc.FirstReply)
			if err != nil {
				t.Fatal(err)
			}
			if got := BuildAnalysisReviewPrompt(tc.Text, core, ctx, cfg); got != tc.Expected.ReviewPrompt {
				t.Fatalf("review prompt mismatch:\n%s", got)
			}
			if tc.Divergence != "" {
				if tc.KeptWithMemory == tc.Expected ||
					!strings.Contains(tc.KeptWithMemory.AnalysisPrompt, "Known project files") ||
					strings.Contains(tc.Expected.AnalysisPrompt, "Known project files") {
					t.Fatal("memory divergence fixture does not record the kept memory prompt")
				}
			}
		})
	}
}

//nolint:gocognit // The parser test checks valid, stripping and invalid recorded responses.
func TestParseAnalysisResponseMatchesReference(t *testing.T) {
	for _, tc := range loadRequestAnalysisReference(t).ParseAnalysis {
		t.Run(tc.ID, func(t *testing.T) {
			got, err := ParseAnalysisResponse(tc.Content)
			if !tc.OK {
				if err == nil {
					t.Fatal("ParseAnalysisResponse accepted an invalid response")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := marshalAnalysisCorePretty(got)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tc.ExpectedJSON {
				t.Fatalf("parsed core = %s, want %s", encoded, tc.ExpectedJSON)
			}
		})
	}
}

func TestAnalysisLLMFallbackMatchesReference(t *testing.T) {
	fixture := loadRequestAnalysisReference(t)
	now := fixtureFixedNow(t, fixture)
	for _, tc := range fixture.Fallback {
		t.Run(tc.ID, func(t *testing.T) {
			got, err := MarshalRequestAnalysis(AnalysisLLMFallback(tc.Text, now))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.ExpectedJSON {
				t.Fatalf("fallback = %s, want %s", got, tc.ExpectedJSON)
			}
		})
	}
}

func TestCompleteAnalysisMatchesReference(t *testing.T) {
	fixture := loadRequestAnalysisReference(t)
	now := fixtureFixedNow(t, fixture)
	for _, tc := range fixture.Complete {
		t.Run(tc.ID, func(t *testing.T) {
			partial := AnalyzeHeuristic(tc.Text, AnalysisContext{})
			got, err := MarshalRequestAnalysis(CompleteAnalysis(partial, tc.Text, leaf.AnalysisModeHeuristic, 0, now))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.ExpectedJSON {
				t.Fatalf("complete analysis = %s, want %s", got, tc.ExpectedJSON)
			}
		})
	}
	partial := AnalyzeHeuristic("Implement the login page with tests.", AnalysisContext{})
	timed := CompleteAnalysis(partial, "Implement the login page with tests.", leaf.AnalysisModeHybrid,
		12*time.Millisecond, now)
	if timed.Metadata.DurationMs != 12 || timed.Metadata.Mode != leaf.AnalysisModeHybrid {
		t.Fatalf("timed metadata = %+v", timed.Metadata)
	}
}

func TestApplyAnalysisMatchesReference(t *testing.T) {
	for _, tc := range loadRequestAnalysisReference(t).ApplyAnalysis {
		t.Run(tc.ID, func(t *testing.T) {
			analysis := fixtureAnalysisFromJSON(t, tc.AnalysisJSON)
			request := SkillMatchRequest{
				Text: tc.Request.Text, Tags: slices.Clone(tc.Request.Tags),
				TaskType: tc.Request.TaskType, FilePaths: slices.Clone(tc.Request.FilePaths),
			}
			got := ApplyAnalysis(request, analysis)
			if got.Text != tc.Request.Text || got.TaskType != tc.Expected.TaskType ||
				!slices.Equal(got.Tags, tc.Expected.Tags) ||
				!slices.Equal(got.FilePaths, tc.Expected.FilePaths) {
				t.Fatalf("applied request = %+v, want %+v", got, tc.Expected)
			}
		})
	}
}

func TestMergeAnalysisFileRefsMatchesReference(t *testing.T) {
	fixture := loadRequestAnalysisReference(t)
	now := fixtureFixedNow(t, fixture)
	for _, tc := range fixture.MergeFileRefs {
		t.Run(tc.ID, func(t *testing.T) {
			base := AnalysisLLMFallback(tc.Text, now)
			base.ReferencedFiles = slices.Clone(tc.LLMReferencedFiles)
			heuristic := HeuristicAnalysis{ReferencedFiles: slices.Clone(tc.HeuristicReferenced)}
			got := MergeAnalysisFileRefs(base, heuristic)
			if !slices.Equal(got.ReferencedFiles, tc.ExpectedReferencedFiles) {
				t.Fatalf("merged refs = %v, want %v", got.ReferencedFiles, tc.ExpectedReferencedFiles)
			}
		})
	}
}

func TestMarshalRequestAnalysisMatchesSaveAnalysis(t *testing.T) {
	fixture := loadRequestAnalysisReference(t)
	analysis := fixtureAnalysisFromJSON(t, string(fixture.SaveAnalysis.Analysis))
	got, err := MarshalRequestAnalysis(analysis)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != fixture.SaveAnalysis.ExpectedJSON {
		t.Fatalf("marshaled analysis = %s, want %s", got, fixture.SaveAnalysis.ExpectedJSON)
	}
}

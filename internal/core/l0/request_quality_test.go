package l0

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type recordedQualityIssue struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Severity    string `json:"severity"`
	Suggestion  string `json:"suggestion"`
}

type recordedQualityResult struct {
	Score          int                    `json:"score"`
	Level          string                 `json:"level"`
	Issues         []recordedQualityIssue `json:"issues"`
	Recommendation string                 `json:"recommendation"`
	Mode           string                 `json:"mode"`
}

type recordedQualityThresholds struct {
	Minimum    *int `json:"minimum"`
	Enrichment *int `json:"enrichment"`
	Proceed    *int `json:"proceed"`
}

// recordedGateConfig is the kept [quality_gate] table in TOML key form; an absent key keeps the kept default.
type recordedGateConfig struct {
	Enabled           *bool                     `json:"enabled"`
	Mode              *string                   `json:"mode"`
	AutoEnrich        *bool                     `json:"auto_enrich"`
	BlockUnactionable *bool                     `json:"block_unactionable"`
	Thresholds        recordedQualityThresholds `json:"thresholds"`
}

type heuristicCase struct {
	ID     string                `json:"id"`
	Body   string                `json:"body"`
	Result recordedQualityResult `json:"result"`
}

type gateCase struct {
	ID     string                `json:"id"`
	Config recordedGateConfig    `json:"config"`
	Body   string                `json:"body"`
	Result recordedQualityResult `json:"result"`
}

type assessorPromptCase struct {
	ID     string `json:"id"`
	Body   string `json:"body"`
	Prompt string `json:"prompt"`
}

type recordedAssessorResult struct {
	Score          int                    `json:"score"`
	Level          string                 `json:"level"`
	Issues         []recordedQualityIssue `json:"issues"`
	Recommendation string                 `json:"recommendation"`
	EnrichedBody   *string                `json:"enrichedBody"`
}

type assessorParseCase struct {
	ID       string                  `json:"id"`
	Response string                  `json:"response"`
	Valid    bool                    `json:"valid"`
	Result   *recordedAssessorResult `json:"result"`
}

type assessorReference struct {
	Prompts []assessorPromptCase `json:"prompts"`
	Parse   []assessorParseCase  `json:"parse"`
}

type enricherPromptCase struct {
	ID     string                 `json:"id"`
	Body   string                 `json:"body"`
	Issues []recordedQualityIssue `json:"issues"`
	Prompt string                 `json:"prompt"`
}

type enricherReference struct {
	Prompts []enricherPromptCase `json:"prompts"`
}

type requestQualityReference struct {
	SchemaVersion int               `json:"schema_version"`
	Suite         string            `json:"suite"`
	Reference     string            `json:"reference"`
	Lockfile      string            `json:"lockfile"`
	Heuristic     []heuristicCase   `json:"heuristic"`
	Gate          []gateCase        `json:"gate"`
	Assessor      assessorReference `json:"assessor"`
	Enricher      enricherReference `json:"enricher"`
}

const (
	requestQualitySuite    = "request-quality-v1"
	requestQualityLockfile = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
)

func loadRequestQualityReference(t *testing.T) requestQualityReference {
	t.Helper()
	raw, err := fs.ReadFile(referenceTree, "testdata/reference/request_quality.json")
	if err != nil {
		t.Fatal(err)
	}
	var reference requestQualityReference
	if decodeErr := json.Unmarshal(raw, &reference); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if reference.SchemaVersion != 1 || reference.Suite != requestQualitySuite ||
		reference.Reference != pinnedParent || reference.Lockfile != requestQualityLockfile {
		t.Fatalf("provenance = %d %q %q %q", reference.SchemaVersion, reference.Suite, reference.Reference,
			reference.Lockfile)
	}
	if len(reference.Heuristic) == 0 || len(reference.Gate) == 0 {
		t.Fatal("the reference has no heuristic or no gate cases")
	}
	if len(reference.Assessor.Prompts) == 0 || len(reference.Assessor.Parse) == 0 {
		t.Fatal("the reference has no assessor prompt or parser cases")
	}
	if len(reference.Enricher.Prompts) == 0 {
		t.Fatal("the reference has no enricher prompt cases")
	}
	return reference
}

func defaultQualityThresholds() schemas.QualityGateThresholds {
	return schemas.QualityGateThresholds{
		Minimum: leaf.DefaultQgMinimumThreshold, Enrichment: leaf.DefaultQgEnrichmentThreshold,
		Proceed: leaf.DefaultQgProceedThreshold,
	}
}

// gateConfig applies a recorded TOML table over the kept defaults of buildQualityGateConfig.
func (c recordedGateConfig) gateConfig() schemas.QualityGateConfig {
	cfg := schemas.QualityGateConfig{
		Enabled: true, Mode: leaf.QualityGateMode(leaf.DefaultQgMode), AutoEnrich: true,
		Thresholds: defaultQualityThresholds(),
	}
	setIf(&cfg.Enabled, c.Enabled)
	if c.Mode != nil {
		cfg.Mode = leaf.QualityGateMode(*c.Mode)
	}
	setIf(&cfg.AutoEnrich, c.AutoEnrich)
	setIf(&cfg.BlockUnactionable, c.BlockUnactionable)
	setIf(&cfg.Thresholds.Minimum, c.Thresholds.Minimum)
	setIf(&cfg.Thresholds.Enrichment, c.Thresholds.Enrichment)
	setIf(&cfg.Thresholds.Proceed, c.Thresholds.Proceed)
	return cfg
}

func setIf[T any](target, value *T) {
	if value != nil {
		*target = *value
	}
}

func recordedIssues(issues []schemas.RequestQualityIssue) []recordedQualityIssue {
	out := make([]recordedQualityIssue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, recordedQualityIssue{
			Type: string(issue.Type), Description: issue.Description, Severity: string(issue.Severity),
			Suggestion: issue.Suggestion,
		})
	}
	return out
}

func TestHeuristicMatchesKeptCases(t *testing.T) {
	reference := loadRequestQualityReference(t)
	for index, test := range reference.Heuristic {
		t.Run(test.ID, func(t *testing.T) {
			want := test.Result
			rawWant, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(
				correctedRaw(t, "request_quality.json", "heuristic", index, "result", rawWant), &want,
			); err != nil {
				t.Fatal(err)
			}
			assertKeptAssessment(t, AssessHeuristic(test.Body, defaultQualityThresholds()), want)
		})
	}
	// Without a provider every kept mode assesses with the heuristic, so score and issues agree under any thresholds.
	for _, test := range reference.Gate {
		cfg := test.Config.gateConfig()
		if !cfg.Enabled {
			continue
		}
		got := AssessHeuristic(test.Body, cfg.Thresholds)
		if got.Score != test.Result.Score || !slices.Equal(recordedIssues(got.Issues), test.Result.Issues) {
			t.Errorf("%s: score %d issues %d, want %d %d", test.ID, got.Score, len(got.Issues),
				test.Result.Score, len(test.Result.Issues))
		}
	}
}

func assertKeptAssessment(t *testing.T, got schemas.RequestQualityAssessment, want recordedQualityResult) {
	t.Helper()
	if got.Score != want.Score || string(got.Level) != want.Level ||
		string(got.Recommendation) != want.Recommendation || string(got.Metadata.Mode) != want.Mode {
		t.Fatalf("got %d %s %s %s, want %d %s %s %s", got.Score, got.Level, got.Recommendation,
			got.Metadata.Mode, want.Score, want.Level, want.Recommendation, want.Mode)
	}
	if gotIssues := recordedIssues(got.Issues); !slices.Equal(gotIssues, want.Issues) {
		t.Fatalf("issues = %+v, want %+v", gotIssues, want.Issues)
	}
	if got.Metadata.AssessedAt != "" || got.Metadata.DurationMs != 0 {
		t.Fatalf("metadata times = %q %v; the caller stamps them", got.Metadata.AssessedAt, got.Metadata.DurationMs)
	}
}

// keptGateOutcome is the kept ClarificationGateway action for a recommendation: reject fails the request,
// needs-clarification starts a clarification, auto-enrich enriches only with auto_enrich, and proceed proceeds.
func keptGateOutcome(recommendation string, autoEnrich bool) GateOutcome {
	switch schemas.RequestQualityRecommendation(recommendation) {
	case schemas.RequestQualityRecommendationReject:
		return GateBlock
	case schemas.RequestQualityRecommendationNeedsClarification:
		return GateClarify
	case schemas.RequestQualityRecommendationAutoEnrich:
		if autoEnrich {
			return GateEnrich
		}
		return GateProceed
	default:
		return GateProceed
	}
}

// gateClass names why a Go outcome differs from the kept gate action.
type gateClass struct {
	outcome  GateOutcome
	decision string
}

const (
	belowMinimum       = "D-275-8"
	configuredBands    = "D-275-7"
	unsupportedRefusal = "refused: unsupported mode"
)

// gateRedesigns lists every recorded gate case whose Go outcome differs from the kept action. Every other recorded
// case is keep: the Go outcome equals the kept action, including each kept hold and refusal.
func gateRedesigns() map[string]gateClass {
	classes := map[string]gateClass{}
	for _, config := range []string{"defaults", "heuristic", "llm-without-provider", "no-auto-enrich"} {
		for _, body := range []string{"question-word", "short-verb"} {
			classes[config+"/"+body] = gateClass{GateClarify, belowMinimum}
		}
	}
	for _, body := range []string{"question-word", "short-verb"} {
		classes["low-thresholds/"+body] = gateClass{GateClarify, belowMinimum}
		classes["high-thresholds/"+body] = gateClass{GateClarify, belowMinimum}
	}
	classes["low-thresholds/no-specific-nouns"] = gateClass{GateProceed, configuredBands}
	classes["low-thresholds/technical-terms"] = gateClass{GateProceed, configuredBands}
	classes["high-thresholds/file-reference-path"] = gateClass{GateEnrich, configuredBands}
	for _, body := range []string{
		"question-word", "short-verb", "no-specific-nouns", "file-reference-path", "technical-terms", "full-marks",
	} {
		classes["unknown-mode/"+body] = gateClass{"", unsupportedRefusal}
	}
	return classes
}

func TestGateDecisionThresholds(t *testing.T) {
	t.Run("threshold edges", testGateThresholdEdges)
	t.Run("kept gate cases", testKeptGateCases)
}

func testGateThresholdEdges(t *testing.T) {
	blocker := []schemas.RequestQualityIssue{{Severity: schemas.RequestQualitySeverityBlocker}}
	ordered := schemas.QualityGateThresholds{Minimum: 20, Enrichment: 50, Proceed: 70}
	unordered := schemas.QualityGateThresholds{Minimum: 60, Enrichment: 40, Proceed: 30}
	tests := []struct {
		name       string
		score      int
		issues     []schemas.RequestQualityIssue
		thresholds schemas.QualityGateThresholds
		autoEnrich bool
		block      bool
		enabled    bool
		want       GateOutcome
	}{
		{"at proceed", 70, nil, ordered, true, false, true, GateProceed},
		{"below proceed enriches", 69, nil, ordered, true, false, true, GateEnrich},
		{"at enrichment enriches", 50, nil, ordered, true, false, true, GateEnrich},
		{"enrichment band without auto_enrich proceeds", 50, nil, ordered, false, false, true, GateProceed},
		{"below enrichment clarifies", 49, nil, ordered, true, false, true, GateClarify},
		{"at minimum clarifies", 20, nil, ordered, true, false, true, GateClarify},
		{"below minimum clarifies", 19, nil, ordered, true, false, true, GateClarify},
		{"below minimum blocks with block_unactionable", 19, nil, ordered, true, true, true, GateBlock},
		{"at minimum with block_unactionable clarifies", 20, nil, ordered, true, true, true, GateClarify},
		{"blocker issue blocks with block_unactionable", 90, blocker, ordered, true, true, true, GateBlock},
		{
			"blocker issue without block_unactionable follows the score", 90, blocker, ordered, true, false, true,
			GateProceed,
		},
		{"disabled proceeds", 0, blocker, ordered, true, true, false, GateProceed},
		{"unordered: proceed is checked first", 35, nil, unordered, true, false, true, GateProceed},
		{
			"unordered: below proceed and enrichment clarifies below minimum", 25, nil, unordered, true, false, true,
			GateClarify,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := schemas.QualityGateConfig{
				Enabled: test.enabled, Mode: leaf.QualityGateHeuristic, AutoEnrich: test.autoEnrich,
				BlockUnactionable: test.block, Thresholds: test.thresholds,
			}
			got, err := GateDecision(schemas.RequestQualityAssessment{Score: test.score, Issues: test.issues}, cfg)
			if err != nil || got != test.want {
				t.Fatalf("GateDecision = %q, %v; want %q", got, err, test.want)
			}
		})
	}
}

func testKeptGateCases(t *testing.T) {
	reference := loadRequestQualityReference(t)
	redesigns := gateRedesigns()
	for _, test := range reference.Gate {
		class, redesigned := redesigns[test.ID]
		t.Run(test.ID, func(t *testing.T) { assertGateCase(t, test, class, redesigned) })
	}
	for id := range redesigns {
		if !slices.ContainsFunc(reference.Gate, func(test gateCase) bool { return test.ID == id }) {
			t.Errorf("redesign class %s names no recorded case", id)
		}
	}
}

func assertGateCase(t *testing.T, test gateCase, class gateClass, redesigned bool) {
	t.Helper()
	cfg := test.Config.gateConfig()
	kept := keptGateOutcome(test.Result.Recommendation, cfg.AutoEnrich)
	got, err := GateDecision(AssessHeuristic(test.Body, cfg.Thresholds), cfg)
	switch {
	case redesigned && class.decision == unsupportedRefusal:
		if !errors.Is(err, ErrGateModeUnsupported) {
			t.Fatalf("GateDecision = %q, %v; want ErrGateModeUnsupported (kept: %q)", got, err, kept)
		}
	case err != nil:
		t.Fatalf("GateDecision error: %v", err)
	case redesigned:
		if got != class.outcome || got == kept {
			t.Fatalf("GateDecision = %q, want %q by %s (kept: %q)", got, class.outcome, class.decision, kept)
		}
	case got != kept:
		t.Fatalf("GateDecision = %q, kept %q: a difference must name D-275-7 or D-275-8", got, kept)
	}
}

func TestGateDecisionRefusesUnsupportedMode(t *testing.T) {
	thresholds := defaultQualityThresholds()
	unsupported := schemas.QualityGateConfig{Enabled: true, Mode: "bogus", Thresholds: thresholds}
	if _, err := GateDecision(AssessHeuristic("Fix the API", thresholds), unsupported); !errors.Is(
		err, ErrGateModeUnsupported) {
		t.Fatalf("unsupported mode: err = %v", err)
	}
	unsupported.Enabled = false
	if got, err := GateDecision(AssessHeuristic("", thresholds), unsupported); err != nil || got != GateProceed {
		t.Fatalf("disabled gate with an unsupported mode = %q, %v; want proceed", got, err)
	}
	modes := []leaf.QualityGateMode{leaf.QualityGateHeuristic, leaf.QualityGateLLM, leaf.QualityGateHybrid}
	for _, mode := range modes {
		cfg := schemas.QualityGateConfig{Enabled: true, Mode: mode, Thresholds: thresholds}
		empty := AssessHeuristic(" \t\n", thresholds)
		got, err := GateDecision(empty, cfg)
		if err != nil || got != GateClarify {
			t.Fatalf("%s: empty body = %q, %v; want clarify", mode, got, err)
		}
		cfg.BlockUnactionable = true
		if got, err = GateDecision(empty, cfg); err != nil || got != GateBlock {
			t.Fatalf("%s: empty body with block_unactionable = %q, %v; want block", mode, got, err)
		}
	}
}

func qualityIssue(severity schemas.RequestQualityIssueSeverity, suggestion string) schemas.RequestQualityIssue {
	return schemas.RequestQualityIssue{
		Type: schemas.RequestQualityIssueVague, Description: "described " + suggestion, Severity: severity,
		Suggestion: suggestion,
	}
}

func TestClarificationQuestionsOrderAndCap(t *testing.T) {
	minor := schemas.RequestQualitySeverityMinor
	major := schemas.RequestQualitySeverityMajor
	blocker := schemas.RequestQualitySeverityBlocker
	issues := []schemas.RequestQualityIssue{
		qualityIssue(minor, "m1"), qualityIssue(major, "a1"), qualityIssue(blocker, "b1"), qualityIssue(minor, "m2"),
		qualityIssue(major, "a2"), qualityIssue(minor, "m3"), qualityIssue(blocker, "b2"),
	}
	got := ClarificationQuestions(schemas.RequestQualityAssessment{Issues: issues}, 3)
	want := []ClarificationQuestion{
		{ID: "q3-1", Text: "b1", Severity: blocker},
		{ID: "q3-2", Text: "b2", Severity: blocker},
		{ID: "q3-3", Text: "a1", Severity: major},
		{ID: "q3-4", Text: "a2", Severity: major},
		{ID: "q3-5", Text: "m1", Severity: minor},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("questions = %+v, want %+v", got, want)
	}

	described := qualityIssue(major, "")
	described.Description = "Request lacks a target"
	blank := qualityIssue(minor, " \t")
	blank.Description = "\n"
	got = ClarificationQuestions(schemas.RequestQualityAssessment{
		Issues: []schemas.RequestQualityIssue{blank, described},
	}, 1)
	want = []ClarificationQuestion{{ID: "q1-1", Text: "Request lacks a target", Severity: major}}
	if !slices.Equal(got, want) {
		t.Fatalf("empty suggestion: questions = %+v, want %+v", got, want)
	}

	fallback := []ClarificationQuestion{{ID: "q2-1", Text: clarificationFallbackQuestion, Severity: major}}
	for name, issues := range map[string][]schemas.RequestQualityIssue{
		"no issue":         nil,
		"only empty texts": {blank},
	} {
		if got = ClarificationQuestions(schemas.RequestQualityAssessment{Issues: issues}, 2); !slices.Equal(
			got, fallback) {
			t.Fatalf("%s: questions = %+v, want %+v", name, got, fallback)
		}
	}
}

func TestAssessorPromptMatchesKeptCases(t *testing.T) {
	reference := loadRequestQualityReference(t)
	keptReplacementCases := map[string]bool{
		"dollar-ampersand": true,
		"dollar-dollar":    true,
		"dollar-backtick":  true,
		"dollar-quote":     true,
		"replacement-mix":  true,
	}
	seen := map[string]bool{}
	for _, test := range reference.Assessor.Prompts {
		t.Run(test.ID, func(t *testing.T) {
			assertAssessorPromptCase(t, test, keptReplacementCases[test.ID])
			if keptReplacementCases[test.ID] {
				seen[test.ID] = true
			}
		})
	}
	for id := range keptReplacementCases {
		if !seen[id] {
			t.Errorf("replacement case %s is not recorded", id)
		}
	}
}

func assertAssessorPromptCase(t *testing.T, test assessorPromptCase, keptExpansion bool) {
	t.Helper()
	got := AssessorPrompt(test.Body)
	literal := strings.Replace(assessorPromptTemplate, assessorPromptPlaceholder, test.Body, 1)
	if got != literal {
		t.Fatalf("prompt is not the literal substitution")
	}
	if keptExpansion {
		if got == test.Prompt {
			t.Fatalf("D-275-16 body kept the JavaScript replacement expansion")
		}
		return
	}
	if got != test.Prompt {
		t.Fatalf("prompt differs from the kept prompt for an ordinary body")
	}
}

func TestAssessorParserMatchesKeptCases(t *testing.T) {
	reference := loadRequestQualityReference(t)
	for _, test := range reference.Assessor.Parse {
		t.Run(test.ID, func(t *testing.T) {
			got, err := ParseAssessorResponse(test.Response)
			if !test.Valid {
				if err == nil {
					t.Fatalf("ParseAssessorResponse accepted an invalid response")
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseAssessorResponse: %v", err)
			}
			assertRecordedAssessorResult(t, got, *test.Result)
			if got.Metadata != (schemas.RequestQualityMetadata{}) {
				t.Fatalf("metadata = %+v; the gate stamps it", got.Metadata)
			}
		})
	}
}

func assertRecordedAssessorResult(
	t *testing.T, got schemas.RequestQualityAssessment, want recordedAssessorResult,
) {
	t.Helper()
	if got.Score != want.Score || string(got.Level) != want.Level ||
		string(got.Recommendation) != want.Recommendation {
		t.Fatalf("got %d %s %s, want %d %s %s", got.Score, got.Level, got.Recommendation,
			want.Score, want.Level, want.Recommendation)
	}
	if issues := recordedIssues(got.Issues); !slices.Equal(issues, want.Issues) {
		t.Fatalf("issues = %+v, want %+v", issues, want.Issues)
	}
	switch {
	case want.EnrichedBody == nil && got.EnrichedBody.IsSet():
		t.Fatalf("enriched body = %q, want absent", got.EnrichedBody.Value)
	case want.EnrichedBody != nil && (!got.EnrichedBody.IsSet() || got.EnrichedBody.Value != *want.EnrichedBody):
		t.Fatalf("enriched body = %+v, want %q", got.EnrichedBody, *want.EnrichedBody)
	}
}

func TestEnricherPromptMatchesKeptCases(t *testing.T) {
	reference := loadRequestQualityReference(t)
	keptReplacementCases := map[string]bool{
		"enricher-prompt-dollar-ampersand":   true,
		"enricher-prompt-issues-placeholder": true,
	}
	seen := map[string]bool{}
	for _, test := range reference.Enricher.Prompts {
		t.Run(test.ID, func(t *testing.T) {
			assertEnricherPromptCase(t, test, keptReplacementCases[test.ID])
			if keptReplacementCases[test.ID] {
				seen[test.ID] = true
			}
		})
	}
	for id := range keptReplacementCases {
		if !seen[id] {
			t.Errorf("replacement case %s is not recorded", id)
		}
	}
}

func assertEnricherPromptCase(t *testing.T, test enricherPromptCase, keptExpansion bool) {
	t.Helper()
	got := EnricherPrompt(test.Body, qualityIssuesFromRecorded(test.Issues))
	if keptExpansion {
		if got == test.Prompt {
			t.Fatalf("D-275-16 body kept the JavaScript replacement expansion")
		}
		if !strings.Contains(got, test.Body) {
			t.Fatalf("literal body is not in the prompt")
		}
		return
	}
	if got != test.Prompt {
		t.Fatalf("prompt differs from the kept prompt for an ordinary body")
	}
}

func qualityIssuesFromRecorded(recorded []recordedQualityIssue) []schemas.RequestQualityIssue {
	issues := make([]schemas.RequestQualityIssue, 0, len(recorded))
	for _, issue := range recorded {
		issues = append(issues, schemas.RequestQualityIssue{
			Type: schemas.RequestQualityIssueType(issue.Type), Description: issue.Description,
			Severity: schemas.RequestQualityIssueSeverity(issue.Severity), Suggestion: issue.Suggestion,
		})
	}
	return issues
}

func TestClarificationQuestionTextBounded(t *testing.T) {
	long := strings.Repeat("a", MaxClarificationQuestionBytes-1) + "\U0001F600"
	tests := []struct {
		name       string
		suggestion string
		want       string
	}{
		{"escape sequence", "\x1b[31mred\x1b[0m", "�[31mred�[0m"},
		{"nul and newline", "a\x00b\r\nc", "a�b��c"},
		{"supplementary plane", "fix \U0001F600 now", "fix \U0001F600 now"},
		{"invalid utf-8", "bad \xff byte", "bad � byte"},
		{"cut on a rune boundary", long, strings.Repeat("a", MaxClarificationQuestionBytes-1)},
		{
			"bound plus one byte", strings.Repeat("b", MaxClarificationQuestionBytes+1),
			strings.Repeat("b", MaxClarificationQuestionBytes),
		},
		{
			"replacement before the cut", strings.Repeat("c", MaxClarificationQuestionBytes-2) + "\x07d",
			strings.Repeat("c", MaxClarificationQuestionBytes-2),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			issue := qualityIssue(schemas.RequestQualitySeverityMajor, test.suggestion)
			got := ClarificationQuestions(schemas.RequestQualityAssessment{
				Issues: []schemas.RequestQualityIssue{issue},
			}, 1)
			if len(got) != 1 {
				t.Fatalf("questions = %+v", got)
			}
			text := got[0].Text
			if text != test.want {
				t.Fatalf("text = %q, want %q", text, test.want)
			}
			if !utf8.ValidString(text) || len(text) > MaxClarificationQuestionBytes ||
				strings.IndexFunc(text, unsafeQuestionRune) >= 0 {
				t.Fatalf("text %q is not bounded, valid UTF-8 without control characters", text)
			}
		})
	}
	t.Run("every bidirectional control", checkBidiControlsReplaced)
}

func unsafeQuestionRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
}

// checkBidiControlsReplaced takes every rune of the Unicode Bidi_Control property from the unicode package and
// requires that a question replaces it with U+FFFD.
func checkBidiControlsReplaced(t *testing.T) {
	var checked []rune
	for _, span := range unicode.Bidi_Control.R16 {
		for r := rune(span.Lo); r <= rune(span.Hi); r += rune(span.Stride) {
			checked = append(checked, r)
		}
	}
	for _, span := range unicode.Bidi_Control.R32 {
		for r := rune(span.Lo); r <= rune(span.Hi); r += rune(span.Stride) {
			checked = append(checked, r)
		}
	}
	if len(checked) == 0 {
		t.Fatal("the Bidi_Control table is empty")
	}
	for _, r := range checked {
		issue := qualityIssue(schemas.RequestQualitySeverityMajor, "a"+string(r)+"b")
		got := ClarificationQuestions(schemas.RequestQualityAssessment{
			Issues: []schemas.RequestQualityIssue{issue},
		}, 1)
		if want := "a\uFFFDb"; len(got) != 1 || got[0].Text != want {
			t.Fatalf("U+%04X: questions %+v, want text %q", r, got, want)
		}
	}
}

//go:embed testdata/gate_controls
var gateControls embed.FS

// TestGateControlsAreNotHeld counts false holds over the clear control requests at the kept defaults (D-275-6).
// A control at or above proceed is admitted in hybrid mode with no provider call; one below it reaches the model.
func TestGateControlsAreNotHeld(t *testing.T) {
	cfg, err := schemas.DecodeConfig([]byte("[system]\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	gate := cfg.QualityGate
	if gate.Mode != leaf.QualityGateHybrid {
		t.Fatalf("default mode %q", gate.Mode)
	}
	controls, err := fs.Glob(gateControls, "testdata/gate_controls/*.md")
	if err != nil || len(controls) == 0 {
		t.Fatalf("no control requests: %v", err)
	}
	falseHolds := 0
	for _, name := range controls {
		raw, readErr := fs.ReadFile(gateControls, name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		assessment := AssessHeuristic(string(raw), gate.Thresholds)
		outcome, decideErr := GateDecision(assessment, gate)
		if decideErr != nil {
			t.Fatal(decideErr)
		}
		id := strings.TrimSuffix(path.Base(name), ".md")
		t.Logf("gate-control %s score=%d outcome=%s", id, assessment.Score, outcome)
		if outcome == GateClarify || outcome == GateBlock {
			falseHolds++
			t.Errorf("control %s is held: score %d, outcome %s", id, assessment.Score, outcome)
		}
	}
	t.Logf("false-holds %d/%d", falseHolds, len(controls))
}

// TestHeuristicCountsRootFileNames gives the file-reference bonus to a bare file name, which the kept patterns miss
// without a "/" or backticks (D-275-17). Abbreviations and version numbers stay without it.
func TestHeuristicCountsRootFileNames(t *testing.T) {
	for _, test := range []struct {
		text string
		want bool
	}{
		{"Update README.md to describe the command.", true},
		{"Bump the module in go.mod and config.toml.", true},
		{"Check (Makefile.am) first", true},
		{"Describe it, e.g. in prose.", false},
		{"Describe it, i.e. briefly.", false},
		{"Release v1.2 now.", false},
		{"Read the readme.markdown file.", false},
	} {
		if got := hasFileReference(test.text); got != test.want {
			t.Errorf("hasFileReference(%q) = %v, want %v", test.text, got, test.want)
		}
	}
}

package l0

import (
	"encoding/json"
	"io/fs"
	"math"
	"reflect"
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const skillMatchFixturePath = "testdata/reference/skill_match.json"

type skillMatchFixture struct {
	SchemaVersion int    `json:"schema_version"`
	Suite         string `json:"suite"`
	Reference     string `json:"reference"`
	Lockfile      string `json:"lockfile"`
	Extract       []struct {
		ID        string   `json:"id"`
		Text      string   `json:"text"`
		MinLength int      `json:"min_length"`
		Expected  []string `json:"expected"`
	} `json:"extract_keywords"`
	Fallback []struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Description  string   `json:"description"`
		MinWordChars int      `json:"min_word_chars"`
		MaxKeywords  int      `json:"max_keywords"`
		Expected     []string `json:"expected"`
	} `json:"fallback_keywords"`
	Match []struct {
		ID       string             `json:"id"`
		Skills   []fixtureSkillSeed `json:"skills"`
		Settings fixtureSettings    `json:"settings"`
		Request  struct {
			Text      string   `json:"text"`
			Tags      []string `json:"tags"`
			TaskType  string   `json:"task_type"`
			FilePaths []string `json:"file_paths"`
		} `json:"request"`
		Expected struct {
			Matches []struct {
				SkillID         string          `json:"skill_id"`
				Confidence      float64         `json:"confidence"`
				TriggersSource  string          `json:"triggers_source"`
				MatchedTriggers MatchedTriggers `json:"matched_triggers"`
			} `json:"matches"`
			TotalAvailable  int  `json:"total_available"`
			BudgetTruncated bool `json:"budget_truncated"`
			Event           struct {
				MatchedSkillIDs      []string           `json:"matched_skill_ids"`
				MatchedCount         int                `json:"matched_count"`
				ConfidenceByName     map[string]float64 `json:"confidence_by_name"`
				TriggersSourceByName map[string]string  `json:"triggers_source_by_name"`
				TotalAvailable       int                `json:"total_available"`
				MaxPerRequest        int                `json:"max_per_request"`
				BudgetTruncated      bool               `json:"budget_truncated"`
			} `json:"event"`
		} `json:"expected"`
	} `json:"match"`
}

type fixtureSkillSeed struct {
	Name         string           `json:"name"`
	Title        string           `json:"title"`
	Description  string           `json:"description"`
	Instructions string           `json:"instructions"`
	BlockLength  int              `json:"block_length"`
	Triggers     *fixtureTriggers `json:"triggers"`
}

type fixtureTriggers struct {
	Keywords     *[]string `json:"keywords"`
	TaskTypes    *[]string `json:"task_types"`
	FilePatterns *[]string `json:"file_patterns"`
	Tags         *[]string `json:"tags"`
}

type fixtureSettings struct {
	MaxPerRequest          int     `json:"max_per_request"`
	MatchThreshold         float64 `json:"match_threshold"`
	KeywordMatchSaturation float64 `json:"keyword_match_saturation"`
	ContextBudgetChars     int     `json:"context_budget_chars"`
	FallbackMinWordChars   int     `json:"fallback_min_word_chars"`
	FallbackMaxKeywords    int     `json:"fallback_max_keywords"`
}

func loadSkillMatchReference(t *testing.T) skillMatchFixture {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, skillMatchFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture skillMatchFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || fixture.Reference != pinnedParent ||
		len(fixture.Extract) == 0 || len(fixture.Fallback) == 0 || len(fixture.Match) == 0 {
		t.Fatal("incomplete skill match fixture")
	}
	return fixture
}

func TestExtractKeywordsMatchesReference(t *testing.T) {
	for _, tc := range loadSkillMatchReference(t).Extract {
		t.Run(tc.ID, func(t *testing.T) {
			got := ExtractKeywords(tc.Text, tc.MinLength)
			if !slices.Equal(got, tc.Expected) {
				t.Fatalf("ExtractKeywords(%q, %d) = %v, want %v", tc.Text, tc.MinLength, got, tc.Expected)
			}
		})
	}
}

func TestFallbackSkillKeywordsMatchesReference(t *testing.T) {
	for _, tc := range loadSkillMatchReference(t).Fallback {
		t.Run(tc.ID, func(t *testing.T) {
			settings := schemas.SkillsConfig{
				FallbackMinWordChars: float64(tc.MinWordChars),
				FallbackMaxKeywords:  float64(tc.MaxKeywords),
			}
			got := FallbackSkillKeywords(tc.Name, tc.Description, settings)
			if !slices.Equal(got, tc.Expected) {
				t.Fatalf("FallbackSkillKeywords(%q, %q) = %v, want %v",
					tc.Name, tc.Description, got, tc.Expected)
			}
		})
	}
}

func TestMatchSkillsMatchesReference(t *testing.T) {
	for _, tc := range loadSkillMatchReference(t).Match {
		t.Run(tc.ID, func(t *testing.T) {
			settings := schemas.SkillsConfig{
				MaxPerRequest:          tc.Settings.MaxPerRequest,
				MatchThreshold:         tc.Settings.MatchThreshold,
				ContextBudgetChars:     tc.Settings.ContextBudgetChars,
				KeywordMatchSaturation: tc.Settings.KeywordMatchSaturation,
				FallbackMinWordChars:   float64(tc.Settings.FallbackMinWordChars),
				FallbackMaxKeywords:    float64(tc.Settings.FallbackMaxKeywords),
			}
			catalog := make([]SkillTriggerEntry, 0, len(tc.Skills))
			for _, seed := range tc.Skills {
				catalog = append(catalog, skillTriggerEntryFromFixture(t, seed, settings))
			}
			request := SkillMatchRequest{
				Text: tc.Request.Text, Tags: tc.Request.Tags,
				TaskType: tc.Request.TaskType, FilePaths: tc.Request.FilePaths,
			}
			result := MatchSkills(catalog, request, settings)
			assertSkillMatchResult(t, result, tc)
		})
	}
}

func skillTriggerEntryFromFixture(
	t *testing.T, seed fixtureSkillSeed, settings schemas.SkillsConfig,
) SkillTriggerEntry {
	t.Helper()
	var triggers schemas.SkillTriggers
	source := schemas.SkillTriggersSourceDescription
	if seed.Triggers != nil {
		source = schemas.SkillTriggersSourceAuthored
		triggers = schemas.SkillTriggers{
			Keywords:     fixtureTriggerField(seed.Triggers.Keywords),
			TaskTypes:    fixtureTriggerField(seed.Triggers.TaskTypes),
			FilePatterns: fixtureTriggerField(seed.Triggers.FilePatterns),
			Tags:         fixtureTriggerField(seed.Triggers.Tags),
		}
	} else {
		triggers.Keywords = schemas.Set(FallbackSkillKeywords(seed.Name, seed.Description, settings))
	}
	entry := SkillTriggerEntry{
		Name: seed.Name, Triggers: triggers, Source: source,
	}
	title := seed.Title
	if title == "" {
		title = seed.Name
	}
	var tags []string
	if triggers.Tags.IsSet() {
		tags = slices.Clone(triggers.Tags.Value)
	}
	entry.Skill = SkillMatch{
		SkillID: seed.Name, Name: title, Description: seed.Description,
		Content: seed.Instructions, Tags: tags,
	}
	if got := utf8.RuneCountInString(RenderSkillEntry(entry.Skill, true)); got != seed.BlockLength {
		t.Fatalf("%s block length = %d, want %d", seed.Name, got, seed.BlockLength)
	}
	return entry
}

func fixtureTriggerField(values *[]string) schemas.Field[[]string] {
	if values == nil {
		return schemas.Absent[[]string]()
	}
	return schemas.Set(slices.Clone(*values))
}

//nolint:gocyclo,gocognit // The assertion compares every recorded result and event field.
func assertSkillMatchResult(
	t *testing.T,
	result SkillMatchResult,
	tc struct {
		ID       string             `json:"id"`
		Skills   []fixtureSkillSeed `json:"skills"`
		Settings fixtureSettings    `json:"settings"`
		Request  struct {
			Text      string   `json:"text"`
			Tags      []string `json:"tags"`
			TaskType  string   `json:"task_type"`
			FilePaths []string `json:"file_paths"`
		} `json:"request"`
		Expected struct {
			Matches []struct {
				SkillID         string          `json:"skill_id"`
				Confidence      float64         `json:"confidence"`
				TriggersSource  string          `json:"triggers_source"`
				MatchedTriggers MatchedTriggers `json:"matched_triggers"`
			} `json:"matches"`
			TotalAvailable  int  `json:"total_available"`
			BudgetTruncated bool `json:"budget_truncated"`
			Event           struct {
				MatchedSkillIDs      []string           `json:"matched_skill_ids"`
				MatchedCount         int                `json:"matched_count"`
				ConfidenceByName     map[string]float64 `json:"confidence_by_name"`
				TriggersSourceByName map[string]string  `json:"triggers_source_by_name"`
				TotalAvailable       int                `json:"total_available"`
				MaxPerRequest        int                `json:"max_per_request"`
				BudgetTruncated      bool               `json:"budget_truncated"`
			} `json:"event"`
		} `json:"expected"`
	},
) {
	t.Helper()
	expected := tc.Expected
	if len(result.Matched) != len(expected.Matches) {
		t.Fatalf("matches = %d, want %d: %+v", len(result.Matched), len(expected.Matches), result.Matched)
	}
	matchedIDs := make([]string, 0, len(result.Matched))
	confidenceByName := map[string]float64{}
	for index, want := range expected.Matches {
		got := result.Matched[index]
		if got.SkillID != want.SkillID || got.Source != leaf.SkillMatchMatched {
			t.Fatalf("match %d = %+v, want skill %q matched", index, got, want.SkillID)
		}
		if math.Abs(got.Confidence-want.Confidence) > 1e-12 {
			t.Fatalf("%s confidence = %v, want %v", got.SkillID, got.Confidence, want.Confidence)
		}
		if !reflect.DeepEqual(got.MatchedTriggers, want.MatchedTriggers) {
			t.Fatalf("%s matched triggers = %+v, want %+v", got.SkillID, got.MatchedTriggers, want.MatchedTriggers)
		}
		if result.TriggersSourceByName[got.SkillID] != want.TriggersSource {
			t.Fatalf("%s trigger source = %q, want %q",
				got.SkillID, result.TriggersSourceByName[got.SkillID], want.TriggersSource)
		}
		matchedIDs = append(matchedIDs, got.SkillID)
		confidenceByName[got.SkillID] = got.Confidence
	}
	if result.TotalAvailable != expected.TotalAvailable ||
		result.MaxPerRequest != expected.Event.MaxPerRequest ||
		result.BudgetTruncated != expected.BudgetTruncated {
		t.Fatalf("result fields = %+v, want total=%d max=%d truncated=%t",
			result, expected.TotalAvailable, expected.Event.MaxPerRequest, expected.BudgetTruncated)
	}
	if !slices.Equal(matchedIDs, expected.Event.MatchedSkillIDs) ||
		expected.Event.MatchedCount != len(matchedIDs) ||
		expected.Event.TotalAvailable != expected.TotalAvailable ||
		expected.Event.BudgetTruncated != expected.BudgetTruncated {
		t.Fatalf("event ids/count = %v/%d, want %v/%d", matchedIDs, len(matchedIDs),
			expected.Event.MatchedSkillIDs, expected.Event.MatchedCount)
	}
	if len(confidenceByName) != len(expected.Event.ConfidenceByName) {
		t.Fatalf("confidence_by_name = %v, want %v", confidenceByName, expected.Event.ConfidenceByName)
	}
	for name, want := range expected.Event.ConfidenceByName {
		if math.Abs(confidenceByName[name]-want) > 1e-12 {
			t.Fatalf("confidence_by_name[%s] = %v, want %v", name, confidenceByName[name], want)
		}
	}
	if !reflect.DeepEqual(result.TriggersSourceByName, expected.Event.TriggersSourceByName) {
		t.Fatalf("triggers_source_by_name = %v, want %v",
			result.TriggersSourceByName, expected.Event.TriggersSourceByName)
	}
}

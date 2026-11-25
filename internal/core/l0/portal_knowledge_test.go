package l0

import (
	"encoding/json"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

const portalKnowledgeDecoder = "portal_knowledge.PortalKnowledgeSchema"

type portalSignalsFixture struct {
	TaskType   string   `json:"taskType"`
	Tags       []string `json:"tags"`
	FilePaths  []string `json:"filePaths"`
	UserPrompt string   `json:"userPrompt"`
}

type portalEntryFixture struct {
	Kind      string  `json:"kind"`
	ID        string  `json:"id"`
	Label     string  `json:"label"`
	Detail    string  `json:"detail"`
	Reference string  `json:"reference"`
	Score     float64 `json:"score"`
}

type portalFixture struct {
	Model         string          `json:"model"`
	Knowledge     json.RawMessage `json:"knowledge"`
	NormalizePath []struct {
		Path       string  `json:"path"`
		Normalized *string `json:"normalized"`
	} `json:"normalize_path"`
	Sanitize []struct {
		Value     string `json:"value"`
		Sanitized string `json:"sanitized"`
	} `json:"sanitize"`
	Score []struct {
		Signals portalSignalsFixture `json:"signals"`
		Entries []portalEntryFixture `json:"entries"`
	} `json:"score"`
	Adaptive []struct {
		Signals   portalSignalsFixture `json:"signals"`
		Available int                  `json:"available_tokens"`
		Core      int                  `json:"core_max_tokens"`
		Entries   int                  `json:"relevant_max_entries"`
		Result    struct {
			Core      string               `json:"core"`
			Relevant  []portalEntryFixture `json:"relevant"`
			Content   string               `json:"content"`
			Used      int                  `json:"budgetUsedTokens"`
			Inclusion string               `json:"inclusion"`
		} `json:"result"`
	} `json:"adaptive"`
}

func loadPortalFixture(t *testing.T) (portalFixture, schemas.PortalKnowledge) {
	t.Helper()
	var ref portalFixture
	loadBehaviorFixture(t, "portal_knowledge", &ref)
	decoded, err := schemas.Decoders()[portalKnowledgeDecoder](ref.Knowledge, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode the sample portal knowledge: %v", err)
	}
	knowledge, ok := decoded.(schemas.PortalKnowledge)
	if !ok {
		t.Fatalf("decoder returned %T", decoded)
	}
	return ref, knowledge
}

func (s portalSignalsFixture) signals() PortalKnowledgeRequestSignals {
	return PortalKnowledgeRequestSignals(s)
}

func entryMatches(got schemasEntry, want portalEntryFixture) bool {
	return got.Kind == want.Kind && got.ID == want.ID && got.Label == want.Label &&
		got.Detail == want.Detail && got.Reference == want.Reference && got.Score == want.Score
}

type schemasEntry = schemas.PortalKnowledgeRelevanceEntry

func TestPortalTextHelpersMatchReference(t *testing.T) {
	ref, _ := loadPortalFixture(t)
	for _, tc := range ref.NormalizePath {
		got, ok := NormalizePortalPath(tc.Path)
		switch {
		case tc.Normalized == nil && ok:
			t.Errorf("NormalizePortalPath(%q): got %q, want a rejection", tc.Path, got)
		case tc.Normalized != nil && (!ok || got != *tc.Normalized):
			t.Errorf("NormalizePortalPath(%q): got %q %v, want %q", tc.Path, got, ok, *tc.Normalized)
		}
	}
	for _, tc := range ref.Sanitize {
		if got := SanitizePortalKnowledgeText(tc.Value); got != tc.Sanitized {
			t.Errorf("SanitizePortalKnowledgeText(%q): got %q, want %q", tc.Value, got, tc.Sanitized)
		}
	}
}

func TestPortalKnowledgeScoringMatchesReference(t *testing.T) {
	ref, knowledge := loadPortalFixture(t)
	for _, tc := range ref.Score {
		got := ScorePortalKnowledge(knowledge, tc.Signals.signals())
		if len(got) != len(tc.Entries) {
			t.Errorf("%+v: got %d entries, want %d", tc.Signals, len(got), len(tc.Entries))
			continue
		}
		for i, want := range tc.Entries {
			if !entryMatches(got[i], want) {
				t.Errorf("%+v entry %d: got %+v, want %+v", tc.Signals, i, got[i], want)
			}
		}
	}
}

func TestAdaptivePortalKnowledgeMatchesReference(t *testing.T) {
	ref, knowledge := loadPortalFixture(t)
	for _, tc := range ref.Adaptive {
		opts := AdaptivePortalKnowledgeOptions{
			Tokenizer: fixtureTokenizer{}, ModelID: ref.Model, AvailableTokens: tc.Available,
			CoreMaxTokens: tc.Core, RelevantMaxEntries: tc.Entries,
		}
		got, err := BuildAdaptivePortalKnowledge(knowledge, tc.Signals.signals(), opts)
		if err != nil {
			t.Errorf("%+v: %v", tc, err)
			continue
		}
		want := tc.Result
		if got.Core != want.Core || got.Content != want.Content || got.BudgetUsedTokens != want.Used ||
			got.Inclusion != want.Inclusion || len(got.Relevant) != len(want.Relevant) {
			t.Errorf("%+v\n got: %+v\nwant: %+v", tc.Signals, got, want)
			continue
		}
		for i, entry := range want.Relevant {
			if !entryMatches(got.Relevant[i], entry) {
				t.Errorf("relevant %d: got %+v, want %+v", i, got.Relevant[i], entry)
			}
		}
	}
}

func TestAdaptivePortalKnowledgeRejectsANegativeLimit(t *testing.T) {
	_, knowledge := loadPortalFixture(t)
	for _, opts := range []AdaptivePortalKnowledgeOptions{
		{Tokenizer: fixtureTokenizer{}, AvailableTokens: -1, CoreMaxTokens: 1, RelevantMaxEntries: 1},
		{Tokenizer: fixtureTokenizer{}, AvailableTokens: 1, CoreMaxTokens: -1, RelevantMaxEntries: 1},
		{Tokenizer: fixtureTokenizer{}, AvailableTokens: 1, CoreMaxTokens: 1, RelevantMaxEntries: -1},
	} {
		if _, err := BuildAdaptivePortalKnowledge(knowledge, PortalKnowledgeRequestSignals{}, opts); err == nil {
			t.Errorf("%+v: expected an error", opts)
		}
	}
}

func TestPortalTextHelpersFoldCompatibilityCharacters(t *testing.T) {
	if got, ok := NormalizePortalPath("ｆｕｌｌ/ｗｉｄｔｈ.ts"); !ok || got != "full/width.ts" {
		t.Fatalf("got %q %v", got, ok)
	}
	if got := SanitizePortalKnowledgeText("ﬁne ① x²"); got != "fine 1 x2" {
		t.Fatalf("got %q", got)
	}
}

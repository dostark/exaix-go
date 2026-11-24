package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	trustProposalSchema = "memory_bank.MemoryUpdateProposalSchema"
	trustLearningSchema = "memory_bank.LearningSchema"
	trustGlobalSchema   = "memory_bank.GlobalMemorySchema"
	trustProposalLearn  = `{"id":"` + learningID + `","created_at":"2026-01-01T00:00:00Z","source":"agent",` +
		`"scope":"global","title":"t","description":"d","category":"insight","confidence":"low"}`
	reviewTime       = `"reviewed_at":"2026-01-02T00:00:00Z"`
	personReview     = `,` + reviewTime + `,"reviewed_by":"user"`
	automationReview = `,` + reviewTime + `,"reviewed_by":"auto"`
	reviewWithoutLog = `,"reviewed_by":"user"`
)

func proposalDoc(status, review string) string {
	return `{"id":"` + learningID + `","created_at":"2026-01-01T00:00:00Z","operation":"add",` +
		`"target_scope":"global","learning":` + trustProposalLearn + `,"reason":"r","agent_role":"coder",` +
		`"status":"` + status + `"` + review + `}`
}

// TestMemoryTrustClassificationIsFailClosed checks the trust level that a decoded proposal carries. A document that
// lacks review evidence, and a document that claims a level for itself, decode as untrusted. Only an approved proposal
// that a person reviewed decodes as reviewed_untrusted, and review never promotes the text further.
func TestMemoryTrustClassificationIsFailClosed(t *testing.T) {
	t.Parallel()

	claim := `,"trust":"operator_authored"`
	cases := map[string]struct {
		doc  string
		want leaf.ContentTrust
	}{
		"approved after a person reviewed it": {
			proposalDoc("approved", personReview), leaf.ContentTrustReviewedUntrusted,
		},
		"approved with an automatic review": {
			proposalDoc("approved", automationReview), leaf.ContentTrustUntrusted,
		},
		"approved without a review time": {
			proposalDoc("approved", reviewWithoutLog), leaf.ContentTrustUntrusted,
		},
		"approved without any review": {
			proposalDoc("approved", ""), leaf.ContentTrustUntrusted,
		},
		"pending although a person reviewed": {
			proposalDoc("pending", personReview), leaf.ContentTrustUntrusted,
		},
		"rejected after a person reviewed": {
			proposalDoc("rejected", personReview), leaf.ContentTrustUntrusted,
		},
		"claims operator authorship": {
			proposalDoc("approved", personReview+claim), leaf.ContentTrustReviewedUntrusted,
		},
		"claims operator authorship alone": {
			proposalDoc("pending", claim), leaf.ContentTrustUntrusted,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := decodeAs[MemoryUpdateProposal](t, trustProposalSchema, tc.doc)
			if err != nil {
				t.Fatal(err)
			}
			if got.Trust != tc.want || got.Learning.Trust != tc.want {
				t.Errorf("proposal trust %q, learning trust %q, want %q for both",
					got.Trust, got.Learning.Trust, tc.want)
			}
		})
	}
}

// TestLegacyMemoryDocumentsDecodeAsUntrusted checks documents from before the classification existed. They carry no
// classification member, and they decode as untrusted whatever their status or source says.
func TestLegacyMemoryDocumentsDecodeAsUntrusted(t *testing.T) {
	t.Parallel()

	approved := learningJSON(`,"approved_at":"2026-01-02T00:00:00Z"`)
	learning, err := decodeAs[Learning](t, trustLearningSchema, approved)
	if err != nil {
		t.Fatal(err)
	}
	if learning.Status != leaf.MemoryStatusApproved || learning.Trust != leaf.ContentTrustUntrusted {
		t.Errorf("an approved learning has status %q and trust %q, want approved and untrusted",
			learning.Status, learning.Trust)
	}
	for _, source := range []string{"user", "core", "project", "file", "llm"} {
		doc := strings.Replace(learningJSON(""), `"source":"file"`, `"source":"`+source+`"`, 1)
		got, decodeErr := decodeAs[Learning](t, trustLearningSchema, doc)
		if decodeErr != nil || got.Trust != leaf.ContentTrustUntrusted {
			t.Errorf("source %s has trust %q, error %v, want untrusted", source, got.Trust, decodeErr)
		}
	}
	global := `{"version":"1","updated_at":"2026-01-01T00:00:00Z","learnings":[` + learningJSON("") + `],` +
		`"patterns":[],"anti_patterns":[],"statistics":{"total_learnings":1,"by_category":{},"by_project":{},` +
		`"last_activity":"2026-01-01T00:00:00Z"}}`
	memory, err := decodeAs[GlobalMemory](t, trustGlobalSchema, global)
	if err != nil || len(memory.Learnings) != 1 || memory.Learnings[0].Trust != leaf.ContentTrustUntrusted {
		t.Errorf("a stored learning decoded as %+v, error %v, want untrusted", memory.Learnings, err)
	}
}

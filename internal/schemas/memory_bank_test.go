package schemas

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const learningID = "123e4567-e89b-42d3-a456-426614174000"

func learningJSON(extra string) string {
	return `{"id":"` + learningID + `","created_at":"2026-01-01T00:00:00Z","source":"file","source_id":` +
		`"docs/review.md",` +
		`"scope":"project","project":"portal-a","title":"t","description":"d","category":"pattern","tags":["a"],` +
		`"confidence":"high","status":"approved"` + extra + `}`
}

func TestLearningPreservesProvenance(t *testing.T) {
	t.Parallel()
	const schema = "memory_bank.LearningSchema"

	got, err := decodeAs[Learning](t, schema, learningJSON(`,"quality_score":0.5,"references":[{"type":"doc","path":`+
		`"p"}],`+
		`"links":[{"target_id":"x","type":"topical"}],"supersedes":"`+learningID+`"`))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Source != leaf.MemorySourceFile || got.SourceID.Value != "docs/review.md" ||
		got.Scope != leaf.MemoryScopeProject || got.Project.Value != "portal-a" ||
		got.Status != leaf.MemoryStatusApproved {
		t.Errorf("provenance must survive decoding: %+v", got)
	}
	for field, doc := range map[string]string{
		"source":     strings.Replace(learningJSON(""), `"source":"file"`, `"source":"rumor"`, 1),
		"scope":      strings.Replace(learningJSON(""), `"scope":"project"`, `"scope":"galaxy"`, 1),
		"status":     strings.Replace(learningJSON(""), `"status":"approved"`, `"status":"maybe"`, 1),
		"category":   strings.Replace(learningJSON(""), `"category":"pattern"`, `"category":"gossip"`, 1),
		"confidence": strings.Replace(learningJSON(""), `"confidence":"high"`, `"confidence":"sure"`, 1),
		"created_at": strings.Replace(learningJSON(""), `2026-01-01T00:00:00Z`, `soon`, 1),
		"id":         strings.Replace(learningJSON(""), learningID, `nope`, 1),
		"title":      strings.Replace(learningJSON(""), `"title":"t"`, `"title":"`+strings.Repeat("t", 101)+`"`, 1),
		"description": strings.Replace(
			learningJSON(""), `"description":"d"`, `"description":"`+strings.Repeat("d", 2001)+`"`, 1,
		),
		"tags": strings.Replace(
			learningJSON(""), `"tags":["a"]`, `"tags":["1","2","3","4","5","6","7","8","9","10","11"]`, 1,
		),
	} {
		assertRejected(t, schema, doc, field)
	}
	assertRejected(t, schema, learningJSON(`,"quality_score":1.5`), "quality_score")
	assertRejected(t, schema, learningJSON(`,"supersedes":"nope"`), "supersedes")
}

func TestExecutionMemoryRules(t *testing.T) {
	t.Parallel()

	exec := `{"trace_id":"` + learningID + `","request_id":"r","started_at":"s","status":"completed","portal":"p",` +
		`"agent_role":"a",` +
		`"summary":"s","context_files":[],"context_portals":[],` +
		`"changes":{"files_created":[],"files_modified":["a"],"files_deleted":[]},` +
		`"amendments":[{"id":"` + learningID + `","trigger":"t","summary":"s","decision":"approved"}]}`
	history, err := decodeAs[ExecutionMemory](t, "memory_bank.ExecutionMemorySchema", exec)
	wantHistory := ExecutionMemory{
		TraceID: learningID, RequestID: "r", StartedAt: "s", Status: "completed", Portal: "p", AgentRole: "a",
		Summary:      "s",
		ContextFiles: []string{}, ContextPortals: []string{},
		Changes:    ExecutionChanges{FilesCreated: []string{}, FilesModified: []string{"a"}, FilesDeleted: []string{}},
		Amendments: Set([]AmendmentSummary{{ID: learningID, Trigger: "t", Summary: "s", Decision: "approved"}}),
	}
	if err != nil || !reflect.DeepEqual(history, wantHistory) {
		t.Fatalf("execution = %+v, want %+v, error %v", history, wantHistory, err)
	}
	assertRejected(
		t,
		"memory_bank.ExecutionMemorySchema",
		strings.Replace(exec, `"status":"completed"`, `"status":"vanished"`, 1),
		"status",
	)
	assertRejected(t, "memory_bank.ExecutionMemorySchema", strings.Replace(exec, learningID, `nope`, 1), "trace_id")
	assertRejected(
		t,
		"memory_bank.ExecutionMemorySchema",
		strings.Replace(exec, `"files_deleted":[]`, `"files_deleted":"none"`, 1),
		"changes.files_deleted",
	)
}

func TestGlobalMemoryRules(t *testing.T) {
	t.Parallel()
	const schema = "memory_bank.GlobalMemorySchema"

	doc := `{"version":"1","updated_at":"2026-01-01T00:00:00Z","learnings":[` + learningJSON("") + `],` +
		`"patterns":[{"name":"n","description":"d","applies_to":["all"],"examples":[],"tags":[]}],` +
		`"anti_patterns":[{"name":"n","description":"d","reason":"r","alternative":"a","tags":[]}],` +
		`"statistics":{"total_learnings":1,"by_category":{"pattern":1},"by_project":{"portal-a":1},"last_activity":` +
		`"2026-01-01T00:00:00Z"}}`
	got, err := decodeAs[GlobalMemory](t, schema, doc)
	if err != nil || got.Learnings[0].Source != leaf.MemorySourceFile {
		t.Fatalf("global memory: %v %+v", err, got)
	}
	assertRejected(
		t,
		schema,
		strings.Replace(doc, `"by_category":{"pattern":1}`, `"by_category":{"pattern":"one"}`, 1),
		"statistics.by_category.pattern",
	)
	assertRejected(
		t, schema, strings.Replace(doc, `"learnings":[`+learningJSON("")+`]`, `"learnings":[{}]`, 1), "learnings[0]",
	)
	assertRejected(
		t,
		schema,
		strings.Replace(doc, `"last_activity":"2026-01-01T00:00:00Z"`, `"last_activity":"x"`, 1),
		"statistics.last_activity",
	)
}

func TestSkillPartDecoders(t *testing.T) {
	t.Parallel()

	if got, err := decodeAs[SkillTriggers](
		t, "memory_bank.SkillTriggersSchema", `{"keywords":["a"],"unknown":1}`,
	); err != nil || !got.Keywords.IsSet() {
		t.Errorf("triggers: %v %+v", err, got)
	}
	assertRejected(t, "memory_bank.SkillTriggersSchema", `{"tags":"x"}`, "tags")
	got, err := decodeAs[SkillQualityCriterion](t, "memory_bank.SkillQualityCriterionSchema", `{"name":"n"}`)
	if err != nil || got.Weight != 50 {
		t.Errorf("criterion default weight: %v %+v", err, got)
	}
	assertRejected(t, "memory_bank.SkillQualityCriterionSchema", `{"name":"n","weight":101}`, "weight")
	assertRejected(t, "memory_bank.SkillQualityCriterionSchema", `{"weight":5}`, "name")
	compat, err := decodeAs[SkillCompatibility](t, "memory_bank.SkillCompatibilitySchema", `{}`)
	if err != nil || len(compat.Agents) != 1 || compat.Agents[0] != "*" {
		t.Errorf("compatibility default agents: %v %+v", err, compat)
	}
	assertRejected(t, "memory_bank.SkillCompatibilitySchema", `{"agents":[1]}`, "agents[0]")
}

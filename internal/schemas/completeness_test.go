package schemas

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAciDocSchemaRules(t *testing.T) {
	t.Parallel()
	const schema = "aci_doc.AciDocSchema"

	valid := `{"summary":"Read a single file safely.",` +
		`"when_to_use":"Use when inspecting a known source file.",` +
		`"when_not_to_use":"Do not use for directory listings.",` +
		`"example":{"input":{"path":"README.md"},"output":"file body",` +
		`"rationale":"Shows a minimal valid read call."},` +
		`"anti_example":{"input":{"path":"/etc/passwd"},` +
		`"why_wrong":"Outside the workspace root."},"extra":"stripped"}`
	got, err := decodeAs[AciDoc](t, schema, valid)
	want := AciDoc{
		Summary: "Read a single file safely.", WhenToUse: "Use when inspecting a known source file.",
		WhenNotUse: "Do not use for directory listings.",
		Example: AciDocExample{
			Input:  map[string]Value{"path": {Kind: KindString, Text: "README.md"}},
			Output: "file body", Rationale: "Shows a minimal valid read call.",
		},
		AntiExample: AciDocAntiExample{
			Input:    map[string]Value{"path": {Kind: KindString, Text: "/etc/passwd"}},
			WhyWrong: "Outside the workspace root.",
		},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ACI doc = %+v, want %+v, error %v", got, want, err)
	}
	assertRejected(t, schema, strings.Replace(valid, `"Read a single file safely."`, `"short"`, 1), "summary")
	assertRejected(t, schema, strings.Replace(valid, `"file body"`, `""`, 1), "example.output")

	tooMany := make([]string, 0, 17)
	for i := range 17 {
		tooMany = append(tooMany, `"k`+itoa(i)+`":1`)
	}
	manyDoc := strings.Replace(valid, `{"path":"README.md"}`, `{`+strings.Join(tooMany, ",")+`}`, 1)
	assertRejected(t, schema, manyDoc, "example.input")

	oversized := `{"payload":"` + strings.Repeat("a", 1001) + `"}`
	bigDoc := strings.Replace(valid, `{"path":"/etc/passwd"}`, oversized, 1)
	assertRejected(t, schema, bigDoc, "anti_example.input")
}

func TestDogfoodContextSchemas(t *testing.T) {
	t.Parallel()
	const (
		recSchema = "dogfood_context.ContextRecordSchema"
		sumSchema = "dogfood_context.ContextRecordSummarySchema"
		u1        = "123e4567-e89b-42d3-a456-426614174000"
		u2        = "123e4567-e89b-42d3-a456-426614174001"
		u3        = "123e4567-e89b-42d3-a456-426614174002"
	)

	summary := `{"recordId":"` + u1 + `","executionTraceId":"` + u2 + `","parentTraceId":"` + u3 + `",` +
		`"stepId":"step_1","sequence":1,"turn":0,"attempt":1,"surface":"cli_delegate",` +
		`"model":"claude-sonnet","timestamp":"2026-01-01T00:00:00Z"}`
	gotSum, err := decodeAs[ContextRecordSummary](t, sumSchema, summary)
	wantSummary := ContextRecordSummary{
		RecordID: u1, ExecutionTraceID: u2, ParentTraceID: u3, StepID: "step_1",
		Sequence: 1, Turn: 0, Attempt: 1, Surface: "cli_delegate",
		Model: "claude-sonnet", Timestamp: "2026-01-01T00:00:00Z",
	}
	if err != nil || gotSum != wantSummary {
		t.Fatalf("summary = %+v, want %+v, error %v", gotSum, wantSummary, err)
	}
	assertRejected(t, sumSchema, strings.Replace(summary, `"step_1"`, `"bad step"`, 1), "stepId")
	assertRejected(t, sumSchema, strings.Replace(summary, `"sequence":1`, `"sequence":0`, 1), "sequence")
	assertRejected(t, sumSchema, strings.Replace(summary, `"model"`, `"extra":1,"model"`, 1), "unrecognized")

	rec := `{"schemaVersion":1,"recordId":"` + u1 + `","executionTraceId":"` + u2 + `","parentTraceId":"` + u3 + `",` +
		`"stepId":"step-1","sequence":1,"turn":0,"attempt":1,"surface":"session_delegate_cycle",` +
		`"model":"claude-sonnet","timestamp":"2026-01-01T00:00:00Z",` +
		`"originalInputSha256":"` + specDigest + `","promptText":"hello","promptSha256":"` + specDigest + `",` +
		`"originalTokenCount":10,"finalTokenCount":8,"tokenSource":"counted",` +
		`"effectiveInputLimit":1000,"effectiveReserveLimit":100,` +
		`"sections":[{"label":"sys","allocatorSection":"system","allocatedTokens":100,"actualTokens":8,` +
		`"selectedSourceIds":["s1"],"selectedScores":[1.0],"omittedIds":[],"truncated":false}],` +
		`"tools":[{"name":"read_file","description":"reads","inputSchema":{"type":"object"},` +
		`"outputSchema":{"type":"object"},"schemaDigest":"abc"}],` +
		`"visibility":"exaix_submission_only","nativePrompt":"unknown","nativeTools":"unknown",` +
		`"nativeHistory":"unknown"}`
	gotRec, err := decodeAs[ContextRecord](t, recSchema, rec)
	if err != nil {
		t.Fatal(err)
	}
	wantSection := ContextRecordSection{
		Label: "sys", AllocatorSection: "system", AllocatedTokens: 100, ActualTokens: 8,
		SelectedSourceIDs: []string{"s1"}, SelectedScores: []float64{1}, OmittedIDs: []string{},
	}
	schemaFields := map[string]Value{"type": {Kind: KindString, Text: "object"}}
	wantTool := ContextRecordTool{
		Name: "read_file", Description: "reads", InputSchema: schemaFields, OutputSchema: schemaFields,
		SchemaDigest: "abc",
	}
	if !reflect.DeepEqual(gotRec.Sections, []ContextRecordSection{wantSection}) ||
		!reflect.DeepEqual(gotRec.Tools, []ContextRecordTool{wantTool}) ||
		gotRec.OriginalTokenCount != 10 || gotRec.FinalTokenCount != 8 || gotRec.PromptText != "hello" {
		t.Errorf("record with section and tool payload = %+v", gotRec)
	}
	assertRejected(t, recSchema, strings.Replace(rec, `"exaix_submission_only"`, `"full"`, 1), "visibility")
	assertRejected(t, recSchema, strings.Replace(rec, `"nativePrompt":"unknown"`, `"nativePrompt":"seen"`, 1),
		"nativePrompt")
	assertRejected(t, recSchema, strings.Replace(rec, `"truncated":false`, `"truncated":false,"x":1`, 1),
		"unrecognized")
}

const (
	budgetKindSchema     = "context_budget.ContextSegmentKindSchema"
	budgetDecisionSchema = "context_budget.ContextBudgetDecisionSchema"
	budgetSnapshotSchema = "context_budget.ContextBudgetSnapshotSchema"
	budgetDecisionDoc    = `{"segmentId":"seg-1","kind":"system","action":"keep",` +
		`"originalTokens":50,"resultingTokens":50,"reason":"required","extra":true}`
	authoredBudgetTime = "2026-01-02T03:04:05.123456789Z"
)

func wantBudgetDecision(createdAt string) ContextBudgetDecision {
	return ContextBudgetDecision{
		SegmentID: "seg-1", Kind: ContextSegmentKindSystem, Action: ContextBudgetActionKeep,
		OriginalTokens: 50, ResultingTokens: 50, Reason: "required", CreatedAt: createdAt,
	}
}

func authoredBudgetDecisionDoc() string {
	return strings.TrimSuffix(budgetDecisionDoc, "}") + `,"createdAt":"` + authoredBudgetTime + `"}`
}

func TestContextBudgetDecisionSchema(t *testing.T) {
	t.Parallel()

	kind, err := decodeAs[ContextSegmentKind](t, budgetKindSchema, `"portal_knowledge"`)
	if err != nil || kind != ContextSegmentKindPortalKnowledge {
		t.Fatalf("kind: %v %q", err, kind)
	}
	assertRejected(t, budgetKindSchema, `"unknown_segment"`, "invalid")

	before := time.Now()
	got, err := decodeAs[ContextBudgetDecision](t, budgetDecisionSchema, budgetDecisionDoc)
	if err != nil {
		t.Fatal(err)
	}
	produced, parseErr := time.Parse(time.RFC3339Nano, got.CreatedAt)
	if parseErr != nil || produced.Before(before) || produced.After(time.Now()) ||
		!strings.HasSuffix(got.CreatedAt, "Z") {
		t.Errorf("omitted createdAt: got %q, want a UTC timestamp from this decode", got.CreatedAt)
	}
	if want := wantBudgetDecision(got.CreatedAt); got != want {
		t.Errorf("decision = %+v, want %+v", got, want)
	}
	got, err = decodeAs[ContextBudgetDecision](t, budgetDecisionSchema, authoredBudgetDecisionDoc())
	if want := wantBudgetDecision(authoredBudgetTime); err != nil || got != want {
		t.Fatalf("authored decision: got %+v, want %+v, error %v", got, want, err)
	}
	assertRejected(t, budgetDecisionSchema, strings.Replace(budgetDecisionDoc, `"keep"`, `"delete"`, 1), "action")
}

func TestContextBudgetSnapshotSchema(t *testing.T) {
	t.Parallel()

	snap := `{"traceId":"tr-1","stepId":"st-1","model":"m-1","maxContextTokens":4096,"usedInputTokens":500}`
	gotSnap, err := decodeAs[ContextBudgetSnapshot](t, budgetSnapshotSchema, snap)
	if err != nil || gotSnap.Decisions == nil || len(gotSnap.Decisions) != 0 || gotSnap.OverflowRecovered {
		t.Fatalf("snapshot defaults: %v %+v", err, gotSnap)
	}
	withDecision := strings.TrimSuffix(snap, "}") + `,"decisions":[` + authoredBudgetDecisionDoc() + `],"durationMs":0}`
	for range 2 {
		got, decodeErr := decodeAs[ContextBudgetSnapshot](t, budgetSnapshotSchema, withDecision)
		if decodeErr != nil || len(got.Decisions) != 1 || got.Decisions[0] != wantBudgetDecision(authoredBudgetTime) ||
			got.DurationMs != Set(0) || got.TraceID != "tr-1" || got.StepID != "st-1" || got.Model != "m-1" ||
			got.MaxContextTokens != 4096 || got.UsedInputTokens != 500 {
			t.Errorf("snapshot with explicit decision: %+v, error %v", got, decodeErr)
		}
	}
	zeroLimit := strings.Replace(snap, `4096`, `0`, 1)
	assertValidationIssueAt(t, budgetSnapshotSchema, zeroLimit, "maxContextTokens", IssueTooSmall)
}

func TestMilestoneEventSchema(t *testing.T) {
	t.Parallel()
	const schema = "milestone_event.ExecutionMilestoneSchema"

	valid := `{"milestoneId":"123e4567-e89b-42d3-a456-426614174000","traceId":"tr-1",` +
		`"milestoneType":"flow.step.completed","occurredAt":"2026-01-01T00:00:00Z",` +
		`"summary":"Step finished cleanly","progressHint":{"stepsCompleted":2,"stepsTotal":5},` +
		`"extra":"ignored"}`
	got, err := decodeAs[ExecutionMilestone](t, schema, valid)
	wantHint := MilestoneProgressHint{StepsCompleted: Set(2), StepsTotal: Set(5)}
	if err != nil || got.MilestoneType != MilestoneFlowStepCompleted || got.RequiresAttention ||
		got.ProgressHint != Set(wantHint) || !got.AttentionReason.IsAbsent() || got.TraceID != "tr-1" ||
		got.OccurredAt != "2026-01-01T00:00:00Z" || got.Summary != "Step finished cleanly" {
		t.Fatalf("milestone: %v %+v", err, got)
	}
	assertRejected(t, schema, strings.Replace(valid, `"flow.step.completed"`, `"flow.magic"`, 1), "milestoneType")
	assertRejected(t, schema, strings.Replace(valid, `"Step finished cleanly"`, `"bad\nline"`, 1), "summary")
	assertRejected(t, schema, strings.Replace(valid, `"stepsTotal":5`, `"stepsTotal":0`, 1), "stepsTotal")
}

func TestOtelExportPayloadSchemas(t *testing.T) {
	t.Parallel()
	const (
		startedSchema   = "otel_export.OtelExportStartedPayloadSchema"
		completedSchema = "otel_export.OtelExportCompletedPayloadSchema"
		failedSchema    = "otel_export.OtelExportFailedPayloadSchema"
	)

	base := `{"destination_scheme":"https","destination_host":"otel.example.com",` +
		`"destination_port":4318,"record_count":12}`
	gotStart, err := decodeAs[OtelExportStartedPayload](t, startedSchema, base)
	if err != nil || gotStart != (OtelExportStartedPayload{"https", "otel.example.com", 4318, 12}) {
		t.Fatalf("started: %v %+v", err, gotStart)
	}
	assertRejected(t, startedSchema, strings.Replace(base, `4318`, `70000`, 1), "destination_port")
	assertRejected(t, startedSchema, strings.Replace(base, `"https"`, `"ftp"`, 1), "destination_scheme")
	assertRejected(t, startedSchema, strings.Replace(base, `12}`, `12,"extra":1}`, 1), "unrecognized")

	comp := `{"destination_scheme":"http","destination_host":"localhost","destination_port":4318,` +
		`"record_count":5,"span_count":9,"duration_ms":12.5,"retry_count":0}`
	gotComp, err := decodeAs[OtelExportCompletedPayload](t, completedSchema, comp)
	if err != nil || gotComp != (OtelExportCompletedPayload{
		OtelExportStartedPayload: OtelExportStartedPayload{"http", "localhost", 4318, 5},
		SpanCount:                9, DurationMs: 12.5,
	}) {
		t.Fatalf("completed: %v %+v", err, gotComp)
	}
	assertRejected(t, completedSchema, strings.Replace(comp, `12.5`, `-1`, 1), "duration_ms")

	failDoc := `{"destination_scheme":"https","destination_host":"otel.example.com","destination_port":443,` +
		`"record_count":5,"duration_ms":30,"error_code":"E_TIMEOUT","retry_count":2}`
	gotFail, err := decodeAs[OtelExportFailedPayload](t, failedSchema, failDoc)
	if err != nil || gotFail != (OtelExportFailedPayload{
		OtelExportStartedPayload: OtelExportStartedPayload{"https", "otel.example.com", 443, 5},
		DurationMs:               30, ErrorCode: "E_TIMEOUT", RetryCount: 2,
	}) {
		t.Fatalf("failed: %v %+v", err, gotFail)
	}
	assertRejected(t, failedSchema, strings.Replace(failDoc, `"E_TIMEOUT"`, `""`, 1), "error_code")
}

func TestPromptBudgetAndStreamingEventSchemas(t *testing.T) {
	t.Parallel()
	const (
		budgetSchema = "prompt_budget.ZPromptBudget"
		streamSchema = "streaming_event.ZStreamingEvent"
	)

	budget := `{"model":"claude-sonnet","totalBudgetTokens":8000,"safetyBufferTokens":500,` +
		`"sections":{"system":1000,"plan":1500,"portalKnowledge":1000,"memory":500,"skills":500,"loopHistory":500},` +
		`"extra":"stripped"}`
	gotBudget, err := decodeAs[PromptBudget](t, budgetSchema, budget)
	if err != nil || gotBudget != (PromptBudget{
		Model: "claude-sonnet", TotalBudgetTokens: 8000, SafetyBufferTokens: 500,
		Sections: PromptBudgetSections{
			System: 1000, Plan: 1500, PortalKnowledge: 1000, Memory: 500, Skills: 500, LoopHistory: 500,
		},
	}) {
		t.Fatalf("prompt budget: %v %+v", err, gotBudget)
	}
	assertRejected(t, budgetSchema, strings.Replace(budget, `8000`, `0`, 1), "totalBudgetTokens")
	assertRejected(t, budgetSchema, strings.Replace(budget, `"loopHistory":500`, `"loopHistory":-1`, 1), "loopHistory")

	stream := `{"eventId":"123e4567-e89b-42d3-a456-426614174000","traceId":"tr-1",` +
		`"timestamp":"2026-01-01T00:00:00Z","type":"agent.heartbeat","payload":{"ok":true},"extra":"stripped"}`
	gotStream, err := decodeAs[StreamingEvent](t, streamSchema, stream)
	if err != nil || gotStream.Type != StreamingEventHeartbeat || gotStream.TraceID != "tr-1" ||
		gotStream.Timestamp != "2026-01-01T00:00:00Z" || len(gotStream.Payload) != 1 ||
		gotStream.Payload["ok"].Kind != KindBool || !gotStream.Payload["ok"].Bool {
		t.Fatalf("streaming event: %v %+v", err, gotStream)
	}
	assertRejected(t, streamSchema, strings.Replace(stream, `"agent.heartbeat"`, `"unknown.event"`, 1), "type")
	assertRejected(t, streamSchema, strings.Replace(stream, `{"ok":true}`, `[]`, 1), "payload")
}

package l0

import (
	"bytes"
	"embed"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"
)

const (
	dataTypesFixture = "testdata/reference/data_types.json"
	millisLayout     = "2006-01-02T15:04:05.000Z"
)

//go:embed testdata/reference/data_types.json
var referenceFixtures embed.FS

type toolNameCase struct {
	Name      string  `json:"name"`
	Canonical string  `json:"canonical"`
	Rejected  bool    `json:"rejected"`
	Hint      *string `json:"hint"`
}

type toolMessageCase struct {
	Names   []string `json:"names"`
	Suffix  string   `json:"suffix"`
	Message string   `json:"message"`
}

type toolCallCase struct {
	Name     string                `json:"name"`
	Params   ToolParams            `json:"params"`
	Accepted *[]string             `json:"accepted"`
	Expected CanonicalizedToolCall `json:"expected"`
}

type jsonExtractCase struct {
	Input string  `json:"input"`
	Path  string  `json:"path"`
	Found bool    `json:"found"`
	Value *string `json:"value"`
}

type dataTypesReference struct {
	Samples         map[string][]json.RawMessage `json:"samples"`
	ToolNames       []toolNameCase               `json:"tool_names"`
	ToolNameMessage []toolMessageCase            `json:"tool_name_messages"`
	ToolCalls       []toolCallCase               `json:"tool_calls"`
	JSONExtract     []jsonExtractCase            `json:"json_extract"`
}

func loadDataTypesReference(t *testing.T) dataTypesReference {
	t.Helper()
	data, err := referenceFixtures.ReadFile(dataTypesFixture)
	if err != nil {
		t.Fatalf("read data type fixture: %v", err)
	}
	var ref dataTypesReference
	if err := json.Unmarshal(data, &ref); err != nil {
		t.Fatalf("decode data type fixture: %v", err)
	}
	return ref
}

// canonicalJSON decodes JSON and rewrites every timestamp string to one millisecond layout.
func canonicalJSON(t *testing.T, raw []byte) any {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return normalizeTimestamps(value)
}

func normalizeTimestamps(value any) any {
	switch typed := value.(type) {
	case string:
		if parsed, err := time.Parse(time.RFC3339Nano, typed); err == nil {
			return parsed.UTC().Format(millisLayout)
		}
		return typed
	case []any:
		for i, member := range typed {
			typed[i] = normalizeTimestamps(member)
		}
	case map[string]any:
		for key, member := range typed {
			typed[key] = normalizeTimestamps(member)
		}
	}
	return value
}

func assertRoundTrip[T any](t *testing.T, sample json.RawMessage) {
	t.Helper()
	var decoded T
	decoder := json.NewDecoder(bytes.NewReader(sample))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode %s: %v", sample, err)
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if got, want := canonicalJSON(t, encoded), canonicalJSON(t, sample); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the sample\n got: %s\nwant: %s", encoded, sample)
	}
}

func roundTrips() map[string]func(*testing.T, json.RawMessage) {
	return map[string]func(*testing.T, json.RawMessage){
		"ActivityRecord":         assertRoundTrip[ActivityRecord],
		"GroupedCostRecord":      assertRoundTrip[GroupedCostRecord],
		"ProviderCostRecord":     assertRoundTrip[ProviderCostRecord],
		"JournalIntegrityResult": assertRoundTrip[JournalIntegrityResult],
		"AgentHealthData":        assertRoundTrip[AgentHealthData],
		"AgentLogEntry":          assertRoundTrip[AgentLogEntry],
		"AgentStatusItem":        assertRoundTrip[AgentStatusItem],
		"DaemonStatus":           assertRoundTrip[DaemonStatus],
		"ArchiveEntry":           assertRoundTrip[ArchiveEntry],
		"RecordedCallSite":       assertRoundTrip[RecordedCallSite],
		"CapabilityProfile":      assertRoundTrip[CapabilityProfile],
		"LatencyStats":           assertRoundTrip[LatencyStats],
		"ModelEntry":             assertRoundTrip[ModelEntry],
		"ModelPricing":           assertRoundTrip[ModelPricing],
		"RateLimitStatus":        assertRoundTrip[RateLimitStatus],
		"ProviderDefaults":       assertRoundTrip[ProviderDefaults],
		"ToolParameterSchema":    assertRoundTrip[ToolParameterSchema],
		"ToolSchema":             assertRoundTrip[ToolSchema],
		"Tool":                   assertRoundTrip[Tool],
		"ToolResult":             assertRoundTrip[ToolResult],
		"SharedToolOperation":    assertRoundTrip[SharedToolOperation],
		"StructuredLogEntry":     assertRoundTrip[StructuredLogEntry],
		"EmbeddingSearchResult":  assertRoundTrip[EmbeddingSearchResult],
		"TieredMemoryEntry":      assertRoundTrip[TieredMemoryEntry],
		"MemoryNotification":     assertRoundTrip[MemoryNotification],
		"PortalConfigEntry":      assertRoundTrip[PortalConfigEntry],
		"ContextCardPortalInfo":  assertRoundTrip[ContextCardPortalInfo],
		"PortalInfo":             assertRoundTrip[PortalInfo],
		"PortalDetails":          assertRoundTrip[PortalDetails],
		"VerificationResult":     assertRoundTrip[VerificationResult],
		"PlanMetadata":           assertRoundTrip[PlanMetadata],
		"PlanDetails":            assertRoundTrip[PlanDetails],
		"SkillsContext":          assertRoundTrip[SkillsContext],
		"ValidationResult":       assertRoundTrip[ValidationResult[string]],
	}
}

func TestKeptDataTypesRoundTripReferenceJSON(t *testing.T) {
	t.Parallel()

	ref := loadDataTypesReference(t)
	registry := roundTrips()
	fixtureTypes := slices.Sorted(maps.Keys(ref.Samples))
	registered := slices.Sorted(maps.Keys(registry))
	if !slices.Equal(fixtureTypes, registered) {
		t.Fatalf("fixture types %v differ from registered types %v", fixtureTypes, registered)
	}
	for name, samples := range ref.Samples {
		for _, sample := range samples {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				registry[name](t, sample)
			})
		}
	}
}

func TestKeptDataTypesPreserveAbsentVsZero(t *testing.T) {
	t.Parallel()

	var record ActivityRecord
	input := `{"id":"a","trace_id":"t","actor":null,"actor_type":null,"agent_role":null,"action_type":"x",` +
		`"target":null,"payload":"{}","timestamp":"2026-03-01T10:00:00Z","completion_tokens":0,` +
		`"cost_usd":null,"cache_read_tokens":0}`
	if err := json.Unmarshal([]byte(input), &record); err != nil {
		t.Fatal(err)
	}
	if record.PromptTokens != nil {
		t.Errorf("an absent count must stay nil, got %d", *record.PromptTokens)
	}
	if record.CompletionTokens == nil || *record.CompletionTokens != 0 {
		t.Errorf("an explicit zero must stay present, got %v", record.CompletionTokens)
	}
	if !record.RunnerKind.IsAbsent() || !record.CostUSD.IsNull() || !record.CacheReadTokens.IsSet() {
		t.Errorf("field states are absent=%v null=%v set=%v", record.RunnerKind, record.CostUSD, record.CacheReadTokens)
	}
	if record.Actor != nil {
		t.Error("a required nullable string must decode null as nil")
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &keys); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"prompt_tokens", "runner_kind", "count"} {
		if _, present := keys[key]; present {
			t.Errorf("absent key %q must not be written", key)
		}
	}
	for _, key := range []string{"completion_tokens", "cost_usd", "cache_read_tokens", "actor", "target"} {
		if _, present := keys[key]; !present {
			t.Errorf("present key %q must be written", key)
		}
	}
}

func TestKeptDataTypesRejectAWrongValueType(t *testing.T) {
	t.Parallel()

	var status DaemonStatus
	wrong := `{"running":"yes","version":"1","workspace_schema_version":"2"}`
	if err := json.Unmarshal([]byte(wrong), &status); err == nil {
		t.Error("a string must not decode into a boolean field")
	}
	var params ToolParams
	if err := json.Unmarshal([]byte(`[1,2]`), &params); err == nil {
		t.Error("a JSON array must not decode into tool parameters")
	}
	var context LogContext
	if err := json.Unmarshal([]byte(`{"region":{"nested":1}}`), &context); err == nil {
		t.Error("a non-scalar extra log context key must be rejected")
	}
}

func TestKeptToolAliasHelpersMatchReference(t *testing.T) {
	t.Parallel()

	ref := loadDataTypesReference(t)
	for _, tc := range ref.ToolNames {
		if got := CanonicalizeToolName(tc.Name); got != tc.Canonical {
			t.Errorf("CanonicalizeToolName(%q) = %q, want %q", tc.Name, got, tc.Canonical)
		}
		if got := IsRejectedNativeToolName(tc.Name); got != tc.Rejected {
			t.Errorf("IsRejectedNativeToolName(%q) = %v, want %v", tc.Name, got, tc.Rejected)
		}
		hint, ok := RetiredToolRenameHint(tc.Name)
		if ok != (tc.Hint != nil) || (ok && hint != *tc.Hint) {
			t.Errorf("RetiredToolRenameHint(%q) = (%q, %v), want %v", tc.Name, hint, ok, tc.Hint)
		}
	}
	for _, tc := range ref.ToolNameMessage {
		if got := RetiredToolRenameSuffix(tc.Names); got != tc.Suffix {
			t.Errorf("RetiredToolRenameSuffix(%q) = %q, want %q", tc.Names, got, tc.Suffix)
		}
		if got := InvalidNativeToolNamesMessage(tc.Names); got != tc.Message {
			t.Errorf("InvalidNativeToolNamesMessage(%q) = %q, want %q", tc.Names, got, tc.Message)
		}
	}
}

func acceptedSet(keys *[]string) map[string]struct{} {
	if keys == nil {
		return nil
	}
	set := map[string]struct{}{}
	for _, key := range *keys {
		set[key] = struct{}{}
	}
	return set
}

func assertSameParams(t *testing.T, name string, got, want ToolParams) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("CanonicalizeToolCall(%q): params %v, want %v", name, got, want)
		return
	}
	for i := range got {
		if got[i].Key != want[i].Key || !bytes.Equal(compactJSON(t, got[i].Value), compactJSON(t, want[i].Value)) {
			t.Errorf("CanonicalizeToolCall(%q): param %d is %v, want %v", name, i, got[i], want[i])
		}
	}
}

func TestKeptToolCallCanonicalizationMatchesReference(t *testing.T) {
	t.Parallel()

	for _, tc := range loadDataTypesReference(t).ToolCalls {
		got := CanonicalizeToolCall(tc.Name, tc.Params, acceptedSet(tc.Accepted))
		if got.Name != tc.Expected.Name ||
			got.Rewritten != tc.Expected.Rewritten ||
			got.RequestedName != tc.Expected.RequestedName ||
			!reflect.DeepEqual(got.RenamedParams, tc.Expected.RenamedParams) ||
			!reflect.DeepEqual(got.DroppedParams, tc.Expected.DroppedParams) {
			t.Errorf("CanonicalizeToolCall(%q): got %+v, want %+v", tc.Name, got, tc.Expected)
		}
		assertSameParams(t, tc.Name, got.Params, tc.Expected.Params)
	}
}

func compactJSON(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		t.Fatalf("compact %s: %v", raw, err)
	}
	return out.Bytes()
}

func TestKeptJSONExtractMatchesReference(t *testing.T) {
	t.Parallel()

	for _, tc := range loadDataTypesReference(t).JSONExtract {
		got, err := JSONExtract(tc.Input, tc.Path)
		if (err == nil) != tc.Found {
			t.Errorf("JSONExtract(%q, %q) error = %v, want found=%v", tc.Input, tc.Path, err, tc.Found)
			continue
		}
		if tc.Found && !bytes.Equal(compactJSON(t, got), []byte(*tc.Value)) {
			t.Errorf("JSONExtract(%q, %q) = %s, want %s", tc.Input, tc.Path, got, *tc.Value)
		}
	}
}

func TestKeptDataVocabularyParsers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		parse   func(string) (string, error)
		valid   []string
		invalid []string
	}{
		{
			"ChatFormat",
			func(raw string) (string, error) { v, err := ParseChatFormat(raw); return string(v), err },
			[]string{"anthropic", "openai", "native"},
			[]string{"", "Anthropic", "gemini"},
		},
		{
			"CostSource",
			func(raw string) (string, error) { v, err := ParseCostSource(raw); return string(v), err },
			[]string{"provider_reported", "registry_computed", "estimated"},
			[]string{"", "manual"},
		},
		{
			"PricingProvenance",
			func(raw string) (string, error) { v, err := ParsePricingProvenance(raw); return string(v), err },
			[]string{"endpoint", "static", "remote_static", "unknown"},
			[]string{"", "remote"},
		},
		{
			"MemoryNotificationType",
			func(raw string) (string, error) { v, err := ParseMemoryNotificationType(raw); return string(v), err },
			notificationTypeValues(),
			[]string{"", "fatal"},
		},
		{
			"Actor",
			func(raw string) (string, error) { v, err := ParseActor(raw); return string(v), err },
			[]string{"user", "agent", "system", "service", "mcp-client", "agent:coder", "user:", "service:a:b"},
			[]string{"", "robot", "robot:x", ":x", "User"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertEnumParser(t, tc.name, tc.parse, tc.valid)
			for _, bad := range tc.invalid {
				if _, err := tc.parse(bad); err == nil {
					t.Errorf("Parse%s(%q) must be rejected", tc.name, bad)
				}
			}
		})
	}
}

func assertEnumParser(t *testing.T, name string, parse func(string) (string, error), valid []string) {
	t.Helper()
	for _, value := range valid {
		if got, err := parse(value); err != nil || got != value {
			t.Errorf("Parse%s(%q) = (%q, %v)", name, value, got, err)
		}
	}
}

func notificationTypeValues() []string {
	return []string{
		"memory_update_pending", "memory_update_pending_digest", "memory_approved", "memory_rejected",
		"amendment_pending", "amendment_approved", "amendment_rejected", "amendment_expired",
		"info", "success", "warning", "error",
	}
}

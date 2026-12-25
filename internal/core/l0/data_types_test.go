package l0

import (
	"bytes"
	"embed"
	"encoding/json"
	"reflect"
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
		"JournalIntegrityResult": assertRoundTrip[JournalIntegrityResult],
		"ModelPricing":           assertRoundTrip[ModelPricing],
		"ToolParameterSchema":    assertRoundTrip[ToolParameterSchema],
		"ToolSchema":             assertRoundTrip[ToolSchema],
		"Tool":                   assertRoundTrip[Tool],
		"ToolResult":             assertRoundTrip[ToolResult],
		"SharedToolOperation":    assertRoundTrip[SharedToolOperation],
		"SkillsContext":          assertRoundTrip[SkillsContext],
	}
}

func TestKeptDataTypesRoundTripReferenceJSON(t *testing.T) {
	t.Parallel()

	ref := loadDataTypesReference(t)
	registry := roundTrips()
	for name, check := range registry {
		samples, ok := ref.Samples[name]
		if !ok {
			t.Fatalf("registered type %q missing from fixture", name)
		}
		for _, sample := range samples {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				check(t, sample)
			})
		}
	}
}

func TestKeptDataTypesRejectAWrongValueType(t *testing.T) {
	t.Parallel()

	var params ToolParams
	if err := json.Unmarshal([]byte(`[1,2]`), &params); err == nil {
		t.Error("a JSON array must not decode into tool parameters")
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

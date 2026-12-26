package l1_test

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

//go:embed testdata/wire
var wireFiles embed.FS

const (
	pinnedDir     = "testdata/reference/journal-chained-rows/"
	wireDir       = "testdata/wire/"
	genesisHash   = ""
	costModeNull  = "null"
	costModeValue = "value"
)

const releaseOperation = "publish:plan"

func releaseTime() time.Time {
	return time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
}

func TestValidateAuditReceiptChecksEveryLink(t *testing.T) {
	record := scopedReleaseRecord(t)
	prevHash := strings.Repeat("a", 64)
	valid := l1.AuditReceipt{
		RecordID: record.ID, PrevHash: prevHash, Digest: l1.HashJournalRecord(prevHash, record),
		OperationRef: releaseOperation, Sequence: 7,
	}
	if err := l1.ValidateAuditReceipt(valid, record, releaseOperation); err != nil {
		t.Fatalf("valid receipt refused: %v", err)
	}
	// withPrevHash keeps the digest consistent, so only the hash format check can refuse the receipt.
	withPrevHash := func(hash string) func(*l1.AuditReceipt) {
		return func(r *l1.AuditReceipt) {
			r.PrevHash = hash
			r.Digest = l1.HashJournalRecord(hash, record)
		}
	}
	cases := map[string]func(*l1.AuditReceipt){
		"record ID":               func(r *l1.AuditReceipt) { r.RecordID = "other" },
		"operation ref":           func(r *l1.AuditReceipt) { r.OperationRef = "publish:other" },
		"zero sequence":           func(r *l1.AuditReceipt) { r.Sequence = 0 },
		"negative sequence":       func(r *l1.AuditReceipt) { r.Sequence = -1 },
		"short previous hash":     withPrevHash(prevHash[1:]),
		"uppercase previous hash": withPrevHash(strings.Repeat("A", 64)),
		"changed previous hash":   func(r *l1.AuditReceipt) { r.PrevHash = strings.Repeat("b", 64) },
		"empty previous hash":     func(r *l1.AuditReceipt) { r.PrevHash = "" },
		"changed digest":          func(r *l1.AuditReceipt) { r.Digest = strings.Repeat("0", 64) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			receipt := valid
			change(&receipt)
			if err := l1.ValidateAuditReceipt(receipt, record, releaseOperation); err == nil {
				t.Errorf("ValidateAuditReceipt accepted %+v", receipt)
			}
		})
	}
}

// pinnedEntry is what the journal caller supplied for one row. The recorder wrote it before the pinned service ran.
type pinnedEntry struct {
	ID               string  `json:"id"`
	TraceID          string  `json:"trace_id"`
	Actor            string  `json:"actor"`
	ActorType        *string `json:"actor_type"`
	AgentRole        *string `json:"agent_role"`
	RunnerKind       *string `json:"runner_kind"`
	ActionType       string  `json:"action_type"`
	Target           *string `json:"target"`
	Payload          string  `json:"payload"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Cost             struct {
		Mode  string  `json:"mode"`
		Value float64 `json:"value"`
	} `json:"cost"`
	CacheReadTokens     *int64 `json:"cache_read_tokens"`
	CacheCreationTokens *int64 `json:"cache_creation_tokens"`
	Timestamp           string `json:"timestamp"`
	TraceFromGenerator  bool   `json:"trace_from_generator"`
}

func (e pinnedEntry) input(t *testing.T) l1.JournalInput {
	t.Helper()
	stamp, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		t.Fatal(err)
	}
	cost := schemas.Absent[float64]()
	switch e.Cost.Mode {
	case costModeNull:
		cost = schemas.Null[float64]()
	case costModeValue:
		cost = schemas.Set(e.Cost.Value)
	}
	return l1.JournalInput{
		ID: e.ID, TraceID: e.TraceID, Actor: e.Actor, ActorType: e.ActorType, AgentRole: e.AgentRole,
		RunnerKind: e.RunnerKind, ActionType: e.ActionType, Target: e.Target, Payload: []byte(e.Payload),
		PromptTokens: e.PromptTokens, CompletionTokens: e.CompletionTokens, CostUSD: cost,
		CacheReadTokens: e.CacheReadTokens, CacheCreationTokens: e.CacheCreationTokens, Timestamp: stamp,
	}
}

func loadPinned(t *testing.T) ([]pinnedEntry, []l1.JournalActivity) {
	t.Helper()
	var inputs struct {
		Entries []pinnedEntry `json:"entries"`
	}
	var observed struct {
		Rows []l1.JournalActivity `json:"rows"`
	}
	for name, target := range map[string]any{"input.json": &inputs, "observation.json": &observed} {
		raw, err := referenceFiles.ReadFile(referencePath + "journal-chained-rows/" + name)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(target); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if len(inputs.Entries) < 2 || len(inputs.Entries) != len(observed.Rows) {
		t.Fatalf("pinned fixture has %d inputs and %d rows", len(inputs.Entries), len(observed.Rows))
	}
	return inputs.Entries, observed.Rows
}

// chainVerifies recomputes every link from genesis the way a verifier would.
func chainVerifies(rows []l1.JournalActivity) bool {
	prev := genesisHash
	for _, row := range rows {
		if row.PrevHash != prev || row.RowHash != l1.HashJournalRecord(row.PrevHash, row) {
			return false
		}
		prev = row.RowHash
	}
	return true
}

func TestJournalRecordsMatchPinnedBytes(t *testing.T) {
	entries, observed := loadPinned(t)
	prev := genesisHash
	for index, entry := range entries {
		got, err := l1.EncodeJournalRecord(entry.input(t), prev)
		if err != nil {
			t.Fatalf("row %d: %v", index, err)
		}
		if !reflect.DeepEqual(got, observed[index]) {
			t.Errorf("row %d differs from the pinned row\n got  %+v\n want %+v", index, got, observed[index])
		}
		if hash := l1.HashJournalRecord(prev, observed[index]); hash != observed[index].RowHash {
			t.Errorf("row %d: hash of the pinned row = %s, pinned row_hash = %s", index, hash, observed[index].RowHash)
		}
		prev = got.RowHash
	}
	if !chainVerifies(observed) {
		t.Error("the pinned chain does not verify")
	}
}

type rowMutation func(first, second *l1.JournalActivity)

// checkHashedMutation expects a changed hash and a chain that no longer verifies.
func checkHashedMutation(t *testing.T, observed []l1.JournalActivity, change rowMutation, target int) {
	t.Helper()
	rows := slicesCloneRows(observed)
	change(&rows[0], &rows[1])
	original, changed := observed[target], rows[target]
	if l1.HashJournalRecord(changed.PrevHash, changed) == l1.HashJournalRecord(original.PrevHash, original) {
		t.Error("the hash did not change")
	}
	if chainVerifies(rows) {
		t.Error("the mutated chain verifies")
	}
}

func TestJournalChainRejectsMutation(t *testing.T) {
	_, observed := loadPinned(t)
	hashed := map[string]struct {
		change rowMutation
		target int
	}{
		"id":          {func(first, _ *l1.JournalActivity) { first.ID += "x" }, 0},
		"trace id":    {func(first, _ *l1.JournalActivity) { first.TraceID += "x" }, 0},
		"actor":       {func(first, _ *l1.JournalActivity) { first.Actor += "x" }, 0},
		"action type": {func(first, _ *l1.JournalActivity) { first.ActionType += "x" }, 0},
		"timestamp":   {func(first, _ *l1.JournalActivity) { first.Timestamp = "2030-01-01T00:00:00.000Z" }, 0},
		"payload": {func(first, _ *l1.JournalActivity) {
			first.Payload = strings.Replace(first.Payload, "{", "{ ", 1)
		}, 0},
		"previous hash": {func(_, second *l1.JournalActivity) {
			second.PrevHash = strings.Repeat("0", len(second.PrevHash))
		}, 1},
	}
	for name, tt := range hashed {
		t.Run("hashed "+name, func(t *testing.T) { checkHashedMutation(t, observed, tt.change, tt.target) })
	}
	unhashed := map[string]rowMutation{
		"actor type": func(first, _ *l1.JournalActivity) { first.ActorType = new("other") },
		"target":     func(first, _ *l1.JournalActivity) { first.Target = new("other") },
		"tokens":     func(first, _ *l1.JournalActivity) { first.PromptTokens++ },
		"cost":       func(first, _ *l1.JournalActivity) { first.CostUSD = new(99.5) },
	}
	for name, change := range unhashed {
		t.Run("unhashed "+name, func(t *testing.T) {
			rows := slicesCloneRows(observed)
			change(&rows[0], &rows[1])
			if !chainVerifies(rows) {
				t.Error("a field outside the pinned hash preimage changed the chain")
			}
		})
	}
}

func slicesCloneRows(rows []l1.JournalActivity) []l1.JournalActivity {
	return append([]l1.JournalActivity(nil), rows...)
}

func validInput() l1.JournalInput {
	return l1.JournalInput{
		ID: "id-1", TraceID: "trace-1", Actor: "system", ActionType: "request.created",
		Timestamp: time.Date(2026, 1, 2, 3, 4, 5, 678_000_000, time.UTC),
	}
}

func TestEncodeJournalRecordDefaultsAndNormalization(t *testing.T) {
	t.Run("absent payload yields an empty object and absent cost yields zero", func(t *testing.T) {
		got, err := l1.EncodeJournalRecord(validInput(), genesisHash)
		if err != nil {
			t.Fatal(err)
		}
		if got.Payload != "{}" || got.CostUSD == nil || *got.CostUSD != 0 || got.CacheReadTokens != nil {
			t.Errorf("got %+v, want payload {} cost 0 and null cache columns", got)
		}
	})
	t.Run("explicit null cost stays null", func(t *testing.T) {
		input := validInput()
		input.CostUSD = schemas.Null[float64]()
		got, err := l1.EncodeJournalRecord(input, genesisHash)
		if err != nil || got.CostUSD != nil {
			t.Fatalf("got %+v, %v, want a null cost", got, err)
		}
	})
	t.Run("a zone offset is converted to UTC and fractions are truncated", func(t *testing.T) {
		input := validInput()
		zone := time.FixedZone("plus2", 2*60*60)
		input.Timestamp = time.Date(2026, 1, 2, 5, 4, 5, 999_999_999, zone)
		got, err := l1.EncodeJournalRecord(input, genesisHash)
		if err != nil || got.Timestamp != "2026-01-02T03:04:05.999Z" {
			t.Fatalf("timestamp = %q, %v, want 2026-01-02T03:04:05.999Z", got.Timestamp, err)
		}
	})
	t.Run("payload bytes are kept exactly", func(t *testing.T) {
		input := validInput()
		input.Payload = []byte("{ \"b\" : 1,\n \"a\":\"é\\u00e9\" }")
		got, err := l1.EncodeJournalRecord(input, genesisHash)
		if err != nil || got.Payload != string(input.Payload) {
			t.Fatalf("payload = %q, %v, want the exact input bytes", got.Payload, err)
		}
	})
}

func TestEncodeJournalRecordRejectsInvalidInput(t *testing.T) {
	big := append([]byte(`{"k":"`), bytes.Repeat([]byte("a"), schemas.MaxDocumentBytes)...)
	big = append(big, `"}`...)
	tests := map[string]func(input *l1.JournalInput){
		"empty id":            func(i *l1.JournalInput) { i.ID = "" },
		"empty trace":         func(i *l1.JournalInput) { i.TraceID = "" },
		"empty actor":         func(i *l1.JournalInput) { i.Actor = "" },
		"empty action":        func(i *l1.JournalInput) { i.ActionType = "" },
		"zero time":           func(i *l1.JournalInput) { i.Timestamp = time.Time{} },
		"year beyond 9999":    func(i *l1.JournalInput) { i.Timestamp = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
		"array payload":       func(i *l1.JournalInput) { i.Payload = []byte(`[]`) },
		"scalar payload":      func(i *l1.JournalInput) { i.Payload = []byte(`"text"`) },
		"null payload":        func(i *l1.JournalInput) { i.Payload = []byte(`null`) },
		"malformed payload":   func(i *l1.JournalInput) { i.Payload = []byte(`{"a":`) },
		"trailing payload":    func(i *l1.JournalInput) { i.Payload = []byte(`{} {}`) },
		"duplicate key":       func(i *l1.JournalInput) { i.Payload = []byte(`{"a":1,"a":2}`) },
		"invalid utf8":        func(i *l1.JournalInput) { i.Payload = []byte("{\"a\":\"\xff\"}") },
		"oversized payload":   func(i *l1.JournalInput) { i.Payload = big },
		"negative prompt":     func(i *l1.JournalInput) { i.PromptTokens = -1 },
		"negative completion": func(i *l1.JournalInput) { i.CompletionTokens = -1 },
		"negative cost":       func(i *l1.JournalInput) { i.CostUSD = schemas.Set(-0.5) },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			input := validInput()
			change(&input)
			if _, err := l1.EncodeJournalRecord(input, genesisHash); err == nil {
				t.Fatal("invalid input was accepted")
			}
		})
	}
	for _, prev := range []string{"abc", strings.Repeat("A", 64), strings.Repeat("g", 64), strings.Repeat("a", 63)} {
		if _, err := l1.EncodeJournalRecord(validInput(), prev); err == nil {
			t.Errorf("previous hash %q was accepted", prev)
		}
	}
}

func factoryEnvelope() l1.JournalEnvelope {
	scope := "tenant-1/run-1"
	return l1.JournalEnvelope{
		ID: "rec-1", TraceID: "trace-9", Actor: "factory", Target: &scope,
		Timestamp: time.Date(2026, 3, 4, 5, 6, 7, 8_000_000, time.UTC),
	}
}

func wireFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := wireFiles.ReadFile(wireDir + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func checkFactoryRecord(t *testing.T, eventType schemas.FactoryEventType) {
	t.Helper()
	wire := wireFixture(t, string(eventType))
	event, err := schemas.DecodeFactoryEvent([]byte(wire), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("the authored fixture is not a valid event: %v", err)
	}
	envelope := factoryEnvelope()
	wantTrace := "trace-9"
	if event.Type == schemas.FactoryEventReachabilityRecorded || event.Type == schemas.FactoryEventReachabilityWired {
		envelope.TraceID, wantTrace = "", string(event.RunID.Value)
	}
	got, err := l1.EncodeFactoryJournalEvent(event, envelope, genesisHash)
	if err != nil {
		t.Fatal(err)
	}
	if got.Payload != wire {
		t.Errorf("payload\n got  %s\n want %s", got.Payload, wire)
	}
	if got.ActionType != string(eventType) || got.TraceID != wantTrace {
		t.Errorf("action %q trace %q, want the event name and the correlation", got.ActionType, got.TraceID)
	}
	if got.Target == nil || *got.Target != "tenant-1/run-1" {
		t.Errorf("target = %v, want the scope", got.Target)
	}
	if _, err := schemas.DecodeFactoryEvent([]byte(got.Payload), schemas.DefaultLimits()); err != nil {
		t.Errorf("the encoded payload fails its schema: %v", err)
	}
	if got.RowHash != l1.HashJournalRecord(genesisHash, got) {
		t.Error("the record hash does not match its fields")
	}
}

func TestEveryFactoryEventHasJournalRecord(t *testing.T) {
	types := schemas.FactoryEventTypes()
	for _, eventType := range types {
		t.Run(string(eventType), func(t *testing.T) { checkFactoryRecord(t, eventType) })
	}
}

func encodeSecurityEventForTest(
	event schemas.SecurityEvent, envelope l1.JournalEnvelope,
) (l1.JournalActivity, error) {
	input, err := l1.SecurityJournalInput(event)
	if err != nil {
		return l1.JournalActivity{}, err
	}
	input.ID = envelope.ID
	input.TraceID = envelope.TraceID
	input.Actor = envelope.Actor
	input.Timestamp = envelope.Timestamp
	return l1.EncodeJournalRecord(input, genesisHash)
}

func TestSecurityEventHasJournalRecord(t *testing.T) {
	for _, name := range []string{"factory.security.evaluated", "factory.security.evaluated.no_effect"} {
		t.Run(name, func(t *testing.T) {
			wire := wireFixture(t, name)
			event, err := schemas.DecodeSecurityEvent([]byte(wire), schemas.DefaultLimits())
			if err != nil {
				t.Fatalf("the authored fixture is not a valid event: %v", err)
			}
			got, err := encodeSecurityEventForTest(event, factoryEnvelope())
			if err != nil {
				t.Fatal(err)
			}
			if got.Payload != wire || got.ActionType != l1.JournalActionSecurityEvaluated {
				t.Errorf("payload %q action %q, want the fixture and the security action", got.Payload, got.ActionType)
			}
			if _, err := schemas.DecodeSecurityEvent([]byte(got.Payload), schemas.DefaultLimits()); err != nil {
				t.Errorf("the encoded payload fails its schema: %v", err)
			}
		})
	}
	if l1.JournalActionSecurityEvaluated != "factory.security.evaluated" {
		t.Errorf("action name = %q", l1.JournalActionSecurityEvaluated)
	}
}

func TestFactoryEventEncodingRejectsIncompleteEvents(t *testing.T) {
	if _, err := l1.EncodeFactoryJournalEvent(schemas.FactoryEvent{}, factoryEnvelope(), genesisHash); err == nil {
		t.Error("an empty factory event was accepted")
	}
	run, err := schemas.DecodeFactoryEvent([]byte(wireFixture(t, "factory.run.state_changed")), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	run.RunState = schemas.Absent[leaf.RunState]()
	if _, err := l1.EncodeFactoryJournalEvent(run, factoryEnvelope(), genesisHash); err == nil {
		t.Error("a run event without its state was accepted")
	}
	if _, err := encodeSecurityEventForTest(schemas.SecurityEvent{}, factoryEnvelope()); err == nil {
		t.Error("an empty security event was accepted")
	}
}

func TestJournalProjectionRedactsKnownSecrets(t *testing.T) {
	const secret = "sk-synthetic-0123456789abcdef"
	payload := `{"message":"call failed with key ` + secret + `","count":2}`
	redacted := strings.ReplaceAll(payload, secret, "[REDACTED]")
	input := validInput()
	input.Payload = []byte(redacted)
	got, err := l1.EncodeJournalRecord(input, genesisHash)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), secret) || got.Payload != redacted {
		t.Errorf("record %s carries the secret or rewrote the redacted payload", encoded)
	}
	unredacted := validInput()
	unredacted.Payload = []byte(payload)
	leaky, err := l1.EncodeJournalRecord(unredacted, genesisHash)
	if err != nil || !strings.Contains(leaky.Payload, secret) {
		t.Fatalf("the encoder must keep bytes exactly, so redaction stays with its caller: %v", err)
	}
	if leaky.RowHash == got.RowHash {
		t.Error("redaction did not change the payload digest")
	}
}

func TestEncodeJournalRecordRejectsNegativeCacheTokens(t *testing.T) {
	neg := int64(-1)
	cases := []struct {
		name   string
		mutate func(*l1.JournalInput)
	}{
		{"negative cache read tokens", func(i *l1.JournalInput) { i.CacheReadTokens = &neg }},
		{"negative cache creation tokens", func(i *l1.JournalInput) { i.CacheCreationTokens = &neg }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			input := validInput()
			tt.mutate(&input)
			if _, err := l1.EncodeJournalRecord(input, genesisHash); err == nil {
				t.Fatalf("EncodeJournalRecord() accepted %s", tt.name)
			}
		})
	}
}

func TestEscalationReferenceWire(t *testing.T) {
	legacy := wireFixture(t, string(schemas.FactoryEventRunStateChanged))
	for _, state := range []string{"parked", "escalated"} {
		base := strings.Replace(legacy, "executing", state, 1)
		pair := `,"escalation_id":"esc-1","escalation_digest":"` + strings.Repeat("a", 64) + `"}`
		for _, raw := range []string{base, strings.TrimSuffix(base, "}") + pair} {
			event, err := schemas.DecodeFactoryEvent([]byte(raw), schemas.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			row, err := l1.EncodeFactoryJournalEvent(event, factoryEnvelope(), genesisHash)
			if err != nil || row.Payload != raw {
				t.Fatalf("got %s, %v; want %s", row.Payload, err, raw)
			}
		}
	}
}

func TestReachabilityEventCorrelation(t *testing.T) {
	types := []schemas.FactoryEventType{
		schemas.FactoryEventReachabilityRecorded, schemas.FactoryEventReachabilityWired,
	}
	for _, eventType := range types {
		t.Run(string(eventType), func(t *testing.T) { checkReachabilityCorrelation(t, eventType) })
	}
	if slices.Contains(schemas.FactoryEventTypes(), schemas.FactoryEventType(l1.JournalActionSecurityEvaluated)) {
		t.Error("the transition type set contains the security action")
	}
}

func checkReachabilityCorrelation(t *testing.T, eventType schemas.FactoryEventType) {
	t.Helper()
	wire := wireFixture(t, string(eventType))
	event, err := schemas.DecodeFactoryEvent([]byte(wire), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	envelope := factoryEnvelope()
	envelope.TraceID = ""
	got, err := l1.EncodeFactoryJournalEvent(event, envelope, genesisHash)
	if err != nil {
		t.Fatal(err)
	}
	if got.TraceID != "run-1" || got.ActionType != string(eventType) || got.Payload != wire {
		t.Errorf("record = %+v, want the run trace, exact action and fixture bytes", got)
	}
	envelope.TraceID = "run-1"
	if _, err := l1.EncodeFactoryJournalEvent(event, envelope, genesisHash); err != nil {
		t.Errorf("matching trace: %v", err)
	}
	envelope.TraceID = "trace-9"
	if _, err := l1.EncodeFactoryJournalEvent(event, envelope, genesisHash); err == nil {
		t.Error("accepted a mismatched reachability trace")
	}
}

func TestMarshalJournalPayloadMatchesJSONStringify(t *testing.T) {
	tests := map[string]struct{ in, want string }{
		"html characters":   {in: "a&b<c>", want: `{"v":"a&b<c>"}`},
		"line separators":   {in: "a\u2028b\u2029c", want: "{\"v\":\"a\u2028b\u2029c\"}"},
		"literal backslash": {in: `a\u2028`, want: `{"v":"a\\u2028"}`},
		"control":           {in: "a\n\x1b", want: `{"v":"a\n\u001b"}`},
		"invalid utf-8":     {in: "a\xffb", want: "{\"v\":\"a�b\"}"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := l1.MarshalJournalPayload(struct {
				V string `json:"v"`
			}{V: strings.ToValidUTF8(test.in, "�")})
			if err != nil || string(got) != test.want {
				t.Fatalf("got %q, %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestEncodeRefusesAnIdentityThatEncodingChanges(t *testing.T) {
	digest := leaf.Digest(strings.Repeat("a", 64))
	consumed := func(record string) schemas.FactoryEvent {
		return schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventDecisionConsumed, RecordID: record, ContentDigest: digest,
		}
	}
	reached := func(run leaf.RunID) schemas.FactoryEvent {
		return schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventReachabilityRecorded, RecordID: "a.go:F",
			ContentDigest: digest, RunID: schemas.Set(run),
		}
	}
	cases := map[string]schemas.FactoryEvent{
		"invalid utf-8 record": consumed("dec-\xff"),
		"surrogate record":     consumed("dec-\xed\xa0\x80"),
		"invalid utf-8 run":    reached("run-\xff"),
	}
	envelope := l1.JournalEnvelope{ID: "row-1", Actor: "system", TraceID: "", Timestamp: releaseTime()}
	for name, event := range cases {
		t.Run(name, func(t *testing.T) {
			if event.Type == schemas.FactoryEventDecisionConsumed {
				envelope.TraceID = "run-1"
			} else {
				envelope.TraceID = ""
			}
			if _, err := l1.EncodeFactoryJournalEvent(event, envelope, ""); !errors.Is(err, l1.ErrInvalidJournalInput) {
				t.Fatalf("returned %v", err)
			}
		})
	}
	envelope.TraceID = "run-1"
	if _, err := l1.EncodeFactoryJournalEvent(consumed("dec- <&>\\"), envelope, ""); err != nil {
		t.Fatalf("an identity that survives encoding was refused: %v", err)
	}
}

func TestEncodeKeepsAnObservedResultThatEncodingChanges(t *testing.T) {
	event := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectFinished, RecordID: "op-1",
		ContentDigest:  leaf.Digest(strings.Repeat("a", 64)),
		EffectStatus:   schemas.Set(leaf.EffectStatusSucceeded),
		ObservedResult: schemas.Set("tool output \xff\xfe"),
	}
	envelope := l1.JournalEnvelope{ID: "row-1", TraceID: "run-1", Actor: "system", Timestamp: releaseTime()}
	record, err := l1.EncodeFactoryJournalEvent(event, envelope, "")
	if err != nil || !strings.Contains(record.Payload, "tool output ") {
		t.Fatalf("returned %v with %q", err, record.Payload)
	}
}

func TestEncodeSecurityRefusesARewrittenIdentity(t *testing.T) {
	valid := schemas.SecurityEvent{
		Version: 1, DecisionRef: "dec-1", EffectRef: schemas.Set(leaf.EffectID("effect-1")), PolicyRevision: "rev-1",
		Outcome: schemas.SecurityOutcomeApproved, Cause: "allowed",
	}
	envelope := l1.JournalEnvelope{ID: "row-1", TraceID: "run-1", Actor: "system", Timestamp: releaseTime()}
	if _, err := encodeSecurityEventForTest(valid, envelope); err != nil {
		t.Fatal(err)
	}
	cause := valid
	cause.Cause = "cause \xff"
	if _, err := encodeSecurityEventForTest(cause, envelope); err != nil {
		t.Fatalf("a free-text cause was refused: %v", err)
	}
	rewritten := schemas.Set(leaf.EffectID("e-\xff"))
	cases := map[string]func(*schemas.SecurityEvent){
		"decision reference": func(event *schemas.SecurityEvent) { event.DecisionRef = "dec-\xff" },
		"effect reference":   func(event *schemas.SecurityEvent) { event.EffectRef = rewritten },
		"policy revision":    func(event *schemas.SecurityEvent) { event.PolicyRevision = "rev-\xff" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			event := valid
			change(&event)
			_, err := encodeSecurityEventForTest(event, envelope)
			if !errors.Is(err, l1.ErrInvalidJournalInput) {
				t.Fatalf("returned %v", err)
			}
		})
	}
}

func TestSecurityJournalInputMatchesEncodedEvent(t *testing.T) {
	wire := wireFixture(t, "factory.security.evaluated")
	event, err := schemas.DecodeSecurityEvent([]byte(wire), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	activity, err := encodeSecurityEventForTest(event, factoryEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	input, err := l1.SecurityJournalInput(event)
	if err != nil {
		t.Fatal(err)
	}
	if input.ActionType != activity.ActionType || string(input.Payload) != activity.Payload {
		t.Errorf("input = %q/%q, want %q/%q", input.ActionType, input.Payload, activity.ActionType, activity.Payload)
	}
	empty := event
	empty.PolicyRevision = ""
	if _, err := l1.SecurityJournalInput(empty); err == nil {
		t.Fatal("an empty policy revision was accepted")
	}
}

func scopedReleaseRecord(t *testing.T) l1.JournalActivity {
	t.Helper()
	record, err := l1.EncodeJournalRecord(l1.JournalInput{
		ID: "permit", TraceID: "trace", Actor: "uid:1", ActionType: "broker.portal.read.allowed",
		Timestamp: releaseTime(),
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	return record
}

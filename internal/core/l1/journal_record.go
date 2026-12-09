package l1

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

// JournalActionSecurityEvaluated is the journal action name of a security event.
const JournalActionSecurityEvaluated = "factory.security.evaluated"

const (
	emptyJournalPayload = "{}"
	journalTimeLayout   = "2006-01-02T15:04:05.000Z"
	maxJournalYear      = 9999
	journalHashHexLen   = 64
	journalHashJoiner   = "\n"
	journalFieldActor   = "actor"
)

// ErrInvalidJournalInput marks input that no journal record can be built from.
var ErrInvalidJournalInput = errors.New("invalid journal input")

// JournalInput is what a journal caller supplies for one activity row.
// The caller owns identity and time. Payload holds the exact UTF-8 bytes of one JSON object, or nil for none.
type JournalInput struct {
	ID         string
	TraceID    string
	Actor      string
	ActorType  *string
	AgentRole  *string
	RunnerKind *string
	ActionType string
	Target     *string
	Payload    []byte
	// PromptTokens and CompletionTokens are zero when the caller reports no usage.
	PromptTokens     int64
	CompletionTokens int64
	// CostUSD stores zero when absent and a null column when explicitly null.
	CostUSD             schemas.Field[float64]
	CacheReadTokens     *int64
	CacheCreationTokens *int64
	Timestamp           time.Time
}

// JournalActivity is one activity row with its columns in table order and its two hash links.
type JournalActivity struct {
	ID                  string   `json:"id"`
	TraceID             string   `json:"trace_id"`
	Actor               string   `json:"actor"`
	ActorType           *string  `json:"actor_type"`
	AgentRole           *string  `json:"agent_role"`
	RunnerKind          *string  `json:"runner_kind"`
	ActionType          string   `json:"action_type"`
	Target              *string  `json:"target"`
	Payload             string   `json:"payload"`
	PromptTokens        int64    `json:"prompt_tokens"`
	CompletionTokens    int64    `json:"completion_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
	CacheReadTokens     *int64   `json:"cache_read_tokens"`
	CacheCreationTokens *int64   `json:"cache_creation_tokens"`
	Timestamp           string   `json:"timestamp"`
	PrevHash            string   `json:"prev_hash"`
	RowHash             string   `json:"row_hash"`
}

// JournalEnvelope is the enclosing record of a typed event. TraceID is the correlation and Target is the scope.
type JournalEnvelope struct {
	ID        string
	TraceID   string
	Actor     string
	Target    *string
	Timestamp time.Time
}

// EncodeJournalRecord builds the activity row for the input, linked to prevHash.
// An empty prevHash starts a chain. The payload bytes are kept exactly, so redaction stays with the caller.
func EncodeJournalRecord(input JournalInput, prevHash string) (JournalActivity, error) {
	if err := validateJournalInput(input, prevHash); err != nil {
		return JournalActivity{}, err
	}
	payload := emptyJournalPayload
	if input.Payload != nil {
		payload = string(input.Payload)
	}
	record := JournalActivity{
		ID: input.ID, TraceID: input.TraceID, Actor: input.Actor,
		ActorType: input.ActorType, AgentRole: input.AgentRole, RunnerKind: input.RunnerKind,
		ActionType: input.ActionType, Target: input.Target, Payload: payload,
		PromptTokens: input.PromptTokens, CompletionTokens: input.CompletionTokens,
		CostUSD:         journalCost(input.CostUSD),
		CacheReadTokens: input.CacheReadTokens, CacheCreationTokens: input.CacheCreationTokens,
		Timestamp: input.Timestamp.UTC().Format(journalTimeLayout), PrevHash: prevHash,
	}
	record.RowHash = HashJournalRecord(prevHash, record)
	return record, nil
}

// HashJournalRecord returns the lowercase SHA-256 row hash. The preimage joins, with a newline and no trailing newline,
// the previous hash, the id, the trace id, the actor, the action type, the timestamp and the payload digest.
func HashJournalRecord(prevHash string, record JournalActivity) string {
	preimage := strings.Join([]string{
		prevHash, record.ID, record.TraceID, record.Actor, record.ActionType, record.Timestamp,
		sha256Hex([]byte(record.Payload)),
	}, journalHashJoiner)
	return sha256Hex([]byte(preimage))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func journalCost(cost schemas.Field[float64]) *float64 {
	switch cost.State {
	case schemas.StateNull:
		return nil
	case schemas.StateSet:
		return &cost.Value
	default:
		zero := 0.0
		return &zero
	}
}

func invalidJournal(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidJournalInput, fmt.Sprintf(format, args...))
}

func validateJournalInput(input JournalInput, prevHash string) error {
	for name, value := range map[string]string{
		"id": input.ID, "trace id": input.TraceID, journalFieldActor: input.Actor, "action type": input.ActionType,
	} {
		if value == "" {
			return invalidJournal("%s is empty", name)
		}
	}
	if err := validateJournalNumbers(input); err != nil {
		return err
	}
	if year := input.Timestamp.UTC().Year(); input.Timestamp.IsZero() || year < 0 || year > maxJournalYear {
		return invalidJournal("timestamp is zero or outside years 0 to %d", maxJournalYear)
	}
	if !validJournalHash(prevHash) {
		return invalidJournal("previous hash is not empty or a lowercase SHA-256")
	}
	if input.Payload == nil {
		return nil
	}
	return validateJournalPayload(input.Payload)
}

func validateJournalNumbers(input JournalInput) error {
	if input.PromptTokens < 0 || input.CompletionTokens < 0 ||
		(input.CacheReadTokens != nil && *input.CacheReadTokens < 0) ||
		(input.CacheCreationTokens != nil && *input.CacheCreationTokens < 0) {
		return invalidJournal("token counts must not be negative")
	}
	if input.CostUSD.State == schemas.StateSet {
		if cost := input.CostUSD.Value; cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
			return invalidJournal("cost must be a finite number that is not negative")
		}
	}
	return nil
}

func validJournalHash(hash string) bool {
	if hash == "" {
		return true
	}
	if len(hash) != journalHashHexLen {
		return false
	}
	for _, char := range hash {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// validateJournalPayload accepts one JSON object within the decoder limits. The decoder rejects invalid UTF-8.
func validateJournalPayload(payload []byte) error {
	value, err := schemas.DecodeJSON(payload, schemas.DefaultLimits())
	if err != nil {
		return invalidJournal("payload is not one bounded JSON document")
	}
	if value.Kind != schemas.KindMap {
		return invalidJournal("payload is not a JSON object")
	}
	return nil
}

// factoryWire lists the wire fields of every Factory event in their fixed order.
type factoryWire struct {
	Version          int     `json:"version"`
	Type             string  `json:"type"`
	RecordID         string  `json:"record_id"`
	ContentDigest    string  `json:"content_digest"`
	State            *string `json:"state,omitempty"`
	Status           *string `json:"status,omitempty"`
	ObservedResult   *string `json:"observed_result,omitempty"`
	Outcome          *string `json:"outcome,omitempty"`
	ResolvedBy       *string `json:"resolved_by,omitempty"`
	EscalationID     *string `json:"escalation_id,omitempty"`
	EscalationDigest *string `json:"escalation_digest,omitempty"`
	RunID            *string `json:"run_id,omitempty"`
}

// securityWire lists the wire fields of a security event in their fixed order.
type securityWire struct {
	Version        int     `json:"version"`
	DecisionRef    string  `json:"decision_ref"`
	EffectRef      *string `json:"effect_ref,omitempty"`
	PolicyRevision string  `json:"policy_revision"`
	Outcome        string  `json:"outcome"`
	Cause          string  `json:"cause"`
}

// EncodeFactoryJournalEvent builds the activity row for a Factory event. The action type is the event type.
// The payload holds only the typed event, and the envelope carries the correlation and the scope.
func EncodeFactoryJournalEvent(
	event schemas.FactoryEvent,
	envelope JournalEnvelope,
	prevHash string,
) (JournalActivity, error) {
	wire, err := factoryWireOf(event)
	if err != nil {
		return JournalActivity{}, err
	}
	payload, err := marshalWire(wire)
	if err != nil {
		return JournalActivity{}, err
	}
	if err := checkStoredEvent(payload, wire); err != nil {
		return JournalActivity{}, err
	}
	if isReachabilityEvent(event.Type) {
		if envelope.TraceID != "" && envelope.TraceID != string(event.RunID.Value) {
			return JournalActivity{}, invalidJournal("reachability trace does not match the run")
		}
		envelope.TraceID = string(event.RunID.Value)
	}
	return EncodeJournalRecord(envelopeInput(envelope, string(event.Type), payload), prevHash)
}

// checkStoredEvent decodes the payload and requires the stored identities to equal the encoded ones. Encoding
// replaces invalid UTF-8, so a changed identity would never match the one that single use compares.
func checkStoredEvent(payload []byte, wire factoryWire) error {
	stored, err := schemas.DecodeFactoryEvent(payload, schemas.DefaultLimits())
	if err != nil {
		return invalidJournal("factory event fails its schema")
	}
	storedWire, err := factoryWireOf(stored)
	// The observed result is free text that no rule compares, so replacement characters are kept there.
	storedWire.ObservedResult, wire.ObservedResult = nil, nil
	if err != nil || !reflect.DeepEqual(storedWire, wire) {
		return invalidJournal("factory event changes when it is stored")
	}
	return nil
}

// EncodeSecurityJournalEvent builds the activity row for a security event under JournalActionSecurityEvaluated.
// An absent effect reference stays out of the payload.
func EncodeSecurityJournalEvent(
	event schemas.SecurityEvent,
	envelope JournalEnvelope,
	prevHash string,
) (JournalActivity, error) {
	payload, err := securityPayload(event)
	if err != nil {
		return JournalActivity{}, err
	}
	return EncodeJournalRecord(envelopeInput(envelope, JournalActionSecurityEvaluated, payload), prevHash)
}

// SecurityJournalInput builds the journal input for one security event. The caller supplies identity and time.
func SecurityJournalInput(event schemas.SecurityEvent) (JournalInput, error) {
	payload, err := securityPayload(event)
	if err != nil {
		return JournalInput{}, err
	}
	return JournalInput{ActionType: JournalActionSecurityEvaluated, Payload: payload}, nil
}

func securityPayload(event schemas.SecurityEvent) ([]byte, error) {
	wire := securityWire{
		Version: event.Version, DecisionRef: string(event.DecisionRef), PolicyRevision: event.PolicyRevision,
		Outcome: string(event.Outcome), Cause: event.Cause,
	}
	if event.EffectRef.IsSet() {
		wire.EffectRef = new(string(event.EffectRef.Value))
	}
	payload, err := marshalWire(wire)
	if err != nil {
		return nil, err
	}
	stored, err := schemas.DecodeSecurityEvent(payload, schemas.DefaultLimits())
	if err != nil {
		return nil, invalidJournal("security event fails its schema")
	}
	// The cause is free text. The references must be the ones that the release used.
	if stored.DecisionRef != event.DecisionRef || stored.PolicyRevision != event.PolicyRevision ||
		(event.EffectRef.IsSet() && stored.EffectRef.Value != event.EffectRef.Value) {
		return nil, invalidJournal("security identity changes when it is stored")
	}
	return payload, nil
}

func envelopeInput(envelope JournalEnvelope, action string, payload []byte) JournalInput {
	return JournalInput{
		ID: envelope.ID, TraceID: envelope.TraceID, Actor: envelope.Actor, ActionType: action,
		Target: envelope.Target, Payload: payload, Timestamp: envelope.Timestamp,
	}
}

func marshalWire(wire any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(wire); err != nil {
		return nil, invalidJournal("event cannot be encoded")
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// MarshalJournalPayload encodes a payload as JSON.stringify does: HTML characters and the Unicode line
// separators stay raw. The caller replaces invalid UTF-8 first.
func MarshalJournalPayload(value any) ([]byte, error) {
	encoded, err := marshalWire(value)
	if err != nil {
		return nil, err
	}
	// encoding/json always escapes U+2028 and U+2029. A literal backslash is a pair, so it is consumed first.
	unescape := strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")
	return []byte(unescape.Replace(string(encoded))), nil
}

// factoryWireOf maps an event to its wire form. A payload field that the type requires must be set.
func factoryWireOf(event schemas.FactoryEvent) (factoryWire, error) {
	wire := factoryWire{
		Version: event.Version, Type: string(event.Type), RecordID: event.RecordID,
		ContentDigest: string(event.ContentDigest),
	}
	if event.EscalationID.IsNull() || event.EscalationDigest.IsNull() {
		return factoryWire{}, invalidJournal("null escalation reference")
	}
	wire.EscalationID = optionalWire(event.EscalationID.IsSet(), string(event.EscalationID.Value))
	wire.EscalationDigest = optionalWire(event.EscalationDigest.IsSet(), string(event.EscalationDigest.Value))
	switch event.Type {
	case schemas.FactoryEventRunStateChanged:
		wire.State = optionalWire(event.RunState.IsSet(), string(event.RunState.Value))
		return requireWire(wire, wire.State != nil)
	case schemas.FactoryEventGrantStateChanged:
		wire.State = optionalWire(event.GrantState.IsSet(), string(event.GrantState.Value))
		return requireWire(wire, wire.State != nil)
	case schemas.FactoryEventEffectFinished, schemas.FactoryEventEffectReconciled:
		wire.Status = optionalWire(event.EffectStatus.IsSet(), string(event.EffectStatus.Value))
		wire.ObservedResult = optionalWire(event.ObservedResult.IsSet(), event.ObservedResult.Value)
		return requireWire(wire, wire.Status != nil && wire.ObservedResult != nil)
	case schemas.FactoryEventEscalationResolved:
		wire.Outcome = optionalWire(event.Outcome.IsSet(), string(event.Outcome.Value))
		wire.ResolvedBy = optionalWire(event.ResolvedBy.IsSet(), string(event.ResolvedBy.Value))
		return requireWire(wire, wire.Outcome != nil && wire.ResolvedBy != nil)
	case schemas.FactoryEventReachabilityRecorded, schemas.FactoryEventReachabilityWired:
		wire.RunID = optionalWire(event.RunID.IsSet(), string(event.RunID.Value))
		return requireWire(wire, wire.RunID != nil)
	case schemas.FactoryEventDecisionRecorded, schemas.FactoryEventDecisionConsumed,
		schemas.FactoryEventEffectIntended, schemas.FactoryEventEffectOutcomeUnknown:
		return wire, nil
	default:
		return factoryWire{}, invalidJournal("unknown factory event type")
	}
}

func optionalWire(present bool, value string) *string {
	if !present {
		return nil
	}
	return &value
}

func requireWire(wire factoryWire, complete bool) (factoryWire, error) {
	if !complete {
		return factoryWire{}, invalidJournal("factory event lacks a field its type requires")
	}
	return wire, nil
}

func isReachabilityEvent(eventType schemas.FactoryEventType) bool {
	return eventType == schemas.FactoryEventReachabilityRecorded ||
		eventType == schemas.FactoryEventReachabilityWired
}

// ValidateJournalActivity checks a row that a sink will link to the chain head.
// The timestamp must use the stored journal layout, and the payload must be one bounded JSON object.
func ValidateJournalActivity(record JournalActivity) error {
	for name, value := range map[string]string{
		"id": record.ID, "trace id": record.TraceID, journalFieldActor: record.Actor, "action type": record.ActionType,
	} {
		if value == "" {
			return invalidJournal("%s is empty", name)
		}
	}
	input := JournalInput{
		PromptTokens: record.PromptTokens, CompletionTokens: record.CompletionTokens,
		CacheReadTokens: record.CacheReadTokens, CacheCreationTokens: record.CacheCreationTokens,
	}
	if err := validateJournalNumbers(input); err != nil {
		return err
	}
	if record.CostUSD != nil {
		cost := *record.CostUSD
		if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
			return invalidJournal("cost must be a finite number that is not negative")
		}
	}
	if _, err := time.Parse(journalTimeLayout, record.Timestamp); err != nil {
		return invalidJournal("timestamp is not the stored journal layout")
	}
	return validateJournalPayload([]byte(record.Payload))
}

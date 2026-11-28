package l0

import (
	"errors"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Errors of the Reachability Ledger rule.
var (
	ErrReachabilityConflict            = errors.New("reachability event conflicts with the folded row")
	ErrReachabilityWiredBeforeRecorded = errors.New("reachability wiring precedes its recorded event")
	ErrReachabilityExpectedAbsent      = errors.New("reachability expectations are not verified")
	ErrReachabilityUnexpectedKey       = errors.New("reachability row is not in the approved plan")
	ErrReachabilityRunMismatch         = errors.New("reachability row belongs to another run")
)

// ReachabilityRow is one folded symbol row of one run.
type ReachabilityRow struct {
	RunID         leaf.RunID
	Key           string
	AddedEvidence leaf.Digest
	WiredEvidence schemas.Field[leaf.Digest]
}

// Open reports whether the symbol has no wiring evidence.
func (r ReachabilityRow) Open() bool { return r.WiredEvidence.IsAbsent() }

// RecordReachability builds the recorded event for one symbol.
func RecordReachability(runID leaf.RunID, key string, evidence leaf.Digest) (schemas.FactoryEvent, error) {
	return reachabilityEvent(schemas.FactoryEventReachabilityRecorded, runID, key, evidence)
}

// WireReachability builds the wired event for one symbol.
func WireReachability(runID leaf.RunID, key string, evidence leaf.Digest) (schemas.FactoryEvent, error) {
	return reachabilityEvent(schemas.FactoryEventReachabilityWired, runID, key, evidence)
}

func reachabilityEvent(
	eventType schemas.FactoryEventType, runID leaf.RunID, key string, evidence leaf.Digest,
) (schemas.FactoryEvent, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return schemas.FactoryEvent{}, invalidInput("%v", err)
	}
	if err := schemas.ValidateReachabilityKey(key); err != nil {
		return schemas.FactoryEvent{}, invalidInput("invalid reachability key")
	}
	if _, err := leaf.ParseDigest(string(evidence)); err != nil {
		return schemas.FactoryEvent{}, invalidInput("invalid reachability evidence: %v", err)
	}
	return schemas.FactoryEvent{
		Version: 1, Type: eventType, RecordID: key, ContentDigest: evidence,
		RunID: schemas.Set(runID),
	}, nil
}

// FoldReachabilityLedger returns the observed symbol rows of one run in key order.
// A repeat of an equal event is idempotent, and a conflicting digest is an error.
func FoldReachabilityLedger(runID leaf.RunID, events []schemas.FactoryEvent) ([]ReachabilityRow, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return nil, invalidInput("%v", err)
	}
	rows, err := foldReachabilityEvents(runID, events)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]ReachabilityRow, 0, len(keys))
	for _, key := range keys {
		out = append(out, *rows[key])
	}
	return out, nil
}

func foldReachabilityEvents(
	runID leaf.RunID, events []schemas.FactoryEvent,
) (map[string]*ReachabilityRow, error) {
	rows := map[string]*ReachabilityRow{}
	for _, event := range events {
		if !isReachabilityEventType(event.Type) {
			continue
		}
		if !event.RunID.IsSet() {
			return nil, invalidInput("reachability event has no run ID")
		}
		if event.RunID.Value != runID {
			continue
		}
		if err := validateReachabilityEvent(event); err != nil {
			return nil, err
		}
		if err := foldReachabilityEvent(rows, event); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

func isReachabilityEventType(eventType schemas.FactoryEventType) bool {
	return eventType == schemas.FactoryEventReachabilityRecorded ||
		eventType == schemas.FactoryEventReachabilityWired
}

func validateReachabilityEvent(event schemas.FactoryEvent) error {
	if err := schemas.ValidateReachabilityKey(event.RecordID); err != nil {
		return invalidInput("invalid reachability key")
	}
	if _, err := leaf.ParseDigest(string(event.ContentDigest)); err != nil {
		return invalidInput("invalid reachability evidence: %v", err)
	}
	return nil
}

func foldReachabilityEvent(rows map[string]*ReachabilityRow, event schemas.FactoryEvent) error {
	row, known := rows[event.RecordID]
	if event.Type == schemas.FactoryEventReachabilityRecorded {
		if !known {
			rows[event.RecordID] = &ReachabilityRow{
				RunID: event.RunID.Value, Key: event.RecordID, AddedEvidence: event.ContentDigest,
			}
			return nil
		}
		if row.AddedEvidence != event.ContentDigest {
			return ErrReachabilityConflict
		}
		return nil
	}
	if !known {
		return ErrReachabilityWiredBeforeRecorded
	}
	if row.WiredEvidence.IsSet() {
		if row.WiredEvidence.Value != event.ContentDigest {
			return ErrReachabilityConflict
		}
		return nil
	}
	row.WiredEvidence = schemas.Set(event.ContentDigest)
	return nil
}

// VerifiedWiring is one expected symbol with its verified wiring facts.
type VerifiedWiring struct {
	Key               string
	WiringStep        string
	EvidenceDigest    leaf.Digest
	ConsumerAssertion string
}

// ExpectedReachability is the verified expected symbol set of the approved plan.
// Verified must be true for a closure decision. An absent expectation never closes.
type ExpectedReachability struct {
	Verified   bool
	RunID      leaf.RunID
	PlanDigest leaf.Digest
	Wiring     []VerifiedWiring
}

// CheckVerificationClosure returns the sorted unresolved keys, or a typed error.
// A row closes only on its exact wiring evidence. An unexpected observed row is an error.
func CheckVerificationClosure(rows []ReachabilityRow, expected ExpectedReachability) ([]string, error) {
	if !expected.Verified {
		return nil, ErrReachabilityExpectedAbsent
	}
	if _, err := leaf.ParseRunID(string(expected.RunID)); err != nil {
		return nil, invalidInput("invalid expected run: %v", err)
	}
	if _, err := leaf.ParseDigest(string(expected.PlanDigest)); err != nil {
		return nil, invalidInput("invalid expected plan digest: %v", err)
	}
	expectedByKey, err := verifiedWiringByKey(expected.Wiring)
	if err != nil {
		return nil, err
	}
	observed := make(map[string]ReachabilityRow, len(rows))
	for _, row := range rows {
		if row.RunID != expected.RunID {
			return nil, ErrReachabilityRunMismatch
		}
		if _, planned := expectedByKey[row.Key]; !planned {
			return nil, ErrReachabilityUnexpectedKey
		}
		observed[row.Key] = row
	}
	unresolved := make([]string, 0, len(expectedByKey))
	for key, wiring := range expectedByKey {
		row, found := observed[key]
		if !found || row.Open() || row.WiredEvidence.Value != wiring.EvidenceDigest {
			unresolved = append(unresolved, key)
		}
	}
	slices.Sort(unresolved)
	return unresolved, nil
}

func verifiedWiringByKey(wiring []VerifiedWiring) (map[string]VerifiedWiring, error) {
	out := make(map[string]VerifiedWiring, len(wiring))
	for _, expected := range wiring {
		if err := schemas.ValidateReachabilityKey(expected.Key); err != nil {
			return nil, invalidInput("invalid expected reachability key")
		}
		if _, err := leaf.ParseDigest(string(expected.EvidenceDigest)); err != nil {
			return nil, invalidInput("invalid expected evidence: %v", err)
		}
		if strings.TrimSpace(expected.WiringStep) == "" ||
			strings.TrimSpace(expected.ConsumerAssertion) == "" {
			return nil, invalidInput("expected wiring lacks a step or a consumer assertion")
		}
		if _, duplicate := out[expected.Key]; duplicate {
			return nil, invalidInput("duplicate expected reachability key")
		}
		out[expected.Key] = expected
	}
	return out, nil
}

package l0

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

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
	ErrReachabilityDuplicateRow        = errors.New("reachability closure has duplicate observed rows")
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

func checkUTF8(field, value string) error {
	if !utf8.ValidString(value) {
		return invalidInput("%s: invalid UTF-8", field)
	}
	return nil
}

func reachabilityEvent(
	eventType schemas.FactoryEventType, runID leaf.RunID, key string, evidence leaf.Digest,
) (schemas.FactoryEvent, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return schemas.FactoryEvent{}, invalidInput("%v", err)
	}
	if err := checkUTF8("run ID", string(runID)); err != nil {
		return schemas.FactoryEvent{}, err
	}
	if err := checkUTF8("key", key); err != nil {
		return schemas.FactoryEvent{}, err
	}
	if err := schemas.ValidateReachabilityKey(key); err != nil {
		return schemas.FactoryEvent{}, invalidInput("invalid reachability key")
	}
	if err := checkUTF8("digest", string(evidence)); err != nil {
		return schemas.FactoryEvent{}, err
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
	if err := checkUTF8("run ID", string(runID)); err != nil {
		return nil, err
	}
	rows := make(map[string]ReachabilityRow)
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
		if err := applyReachabilityEvent(runID, rows, event); err != nil {
			return nil, err
		}
	}
	out := make([]ReachabilityRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b ReachabilityRow) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

func applyReachabilityEvent(runID leaf.RunID, rows map[string]ReachabilityRow, event schemas.FactoryEvent) error {
	if err := checkUTF8("key", event.RecordID); err != nil {
		return err
	}
	if err := schemas.ValidateReachabilityKey(event.RecordID); err != nil {
		return invalidInput("invalid reachability key")
	}
	if err := checkUTF8("digest", string(event.ContentDigest)); err != nil {
		return err
	}
	if _, err := leaf.ParseDigest(string(event.ContentDigest)); err != nil {
		return invalidInput("invalid reachability evidence: %v", err)
	}
	existing, found := rows[event.RecordID]
	if event.Type == schemas.FactoryEventReachabilityRecorded {
		if !found {
			rows[event.RecordID] = ReachabilityRow{
				RunID: runID, Key: event.RecordID, AddedEvidence: event.ContentDigest,
			}
			return nil
		}
		if existing.AddedEvidence != event.ContentDigest {
			return ErrReachabilityConflict
		}
		return nil
	}
	if !found {
		return ErrReachabilityWiredBeforeRecorded
	}
	if existing.WiredEvidence.IsAbsent() {
		existing.WiredEvidence = schemas.Set(event.ContentDigest)
		rows[event.RecordID] = existing
		return nil
	}
	if existing.WiredEvidence.Value != event.ContentDigest {
		return ErrReachabilityConflict
	}
	return nil
}

func isReachabilityEventType(eventType schemas.FactoryEventType) bool {
	return eventType == schemas.FactoryEventReachabilityRecorded ||
		eventType == schemas.FactoryEventReachabilityWired
}

// VerifiedWiring is one expected symbol with its verified wiring facts.
type VerifiedWiring struct {
	Key               string
	WiringStep        string
	EvidenceDigest    leaf.Digest
	ConsumerAssertion string
}

// ExpectedReachability is the verified expected symbol set of the approved plan.
// The caller verifies the approved plan digest separately. Verified must be true for a
// closure decision. An absent expectation never closes.
type ExpectedReachability struct {
	Verified bool
	RunID    leaf.RunID
	Wiring   []VerifiedWiring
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
	if err := checkUTF8("expected run ID", string(expected.RunID)); err != nil {
		return nil, err
	}
	expMap, err := buildExpectedReachabilityMap(expected.Wiring)
	if err != nil {
		return nil, err
	}
	obs, err := buildObservedReachabilityMap(expected.RunID, expMap, rows)
	if err != nil {
		return nil, err
	}
	var unresolved []string
	for key, wantDigest := range expMap {
		row, ok := obs[key]
		if !ok || !row.WiredEvidence.IsSet() || row.WiredEvidence.Value != wantDigest {
			unresolved = append(unresolved, key)
		}
	}
	slices.Sort(unresolved)
	return unresolved, nil
}

func buildExpectedReachabilityMap(wiring []VerifiedWiring) (map[string]leaf.Digest, error) {
	expMap := make(map[string]leaf.Digest, len(wiring))
	for _, item := range wiring {
		if err := checkUTF8("expected key", item.Key); err != nil {
			return nil, err
		}
		if err := schemas.ValidateReachabilityKey(item.Key); err != nil {
			return nil, invalidInput("invalid expected reachability key")
		}
		if err := checkUTF8("expected digest", string(item.EvidenceDigest)); err != nil {
			return nil, err
		}
		if _, err := leaf.ParseDigest(string(item.EvidenceDigest)); err != nil {
			return nil, invalidInput("invalid expected evidence: %v", err)
		}
		if strings.TrimSpace(item.WiringStep) == "" ||
			strings.TrimSpace(item.ConsumerAssertion) == "" {
			return nil, invalidInput("expected wiring lacks a step or a consumer assertion")
		}
		if _, dup := expMap[item.Key]; dup {
			return nil, invalidInput("duplicate expected reachability key")
		}
		expMap[item.Key] = item.EvidenceDigest
	}
	return expMap, nil
}

func checkReachabilityRowUTF8(row ReachabilityRow) error {
	if err := checkUTF8("row run ID", string(row.RunID)); err != nil {
		return err
	}
	if err := checkUTF8("row key", row.Key); err != nil {
		return err
	}
	if row.WiredEvidence.IsSet() {
		return checkUTF8("row digest", string(row.WiredEvidence.Value))
	}
	return nil
}

func buildObservedReachabilityMap(
	expectedRun leaf.RunID, expMap map[string]leaf.Digest, rows []ReachabilityRow,
) (map[string]ReachabilityRow, error) {
	obs := make(map[string]ReachabilityRow, len(rows))
	for _, row := range rows {
		if err := checkReachabilityRowUTF8(row); err != nil {
			return nil, err
		}
		if row.RunID != expectedRun {
			return nil, ErrReachabilityRunMismatch
		}
		if _, ok := expMap[row.Key]; !ok {
			return nil, ErrReachabilityUnexpectedKey
		}
		if _, dup := obs[row.Key]; dup {
			return nil, ErrReachabilityDuplicateRow
		}
		obs[row.Key] = row
	}
	return obs, nil
}

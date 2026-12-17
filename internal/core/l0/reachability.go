package l0

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityImpl"
	"github.com/dostark/exaix-go/internal/verified/reachability/ReachabilityModel"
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

func reachabilityEvent(
	eventType schemas.FactoryEventType, runID leaf.RunID, key string, evidence leaf.Digest,
) (schemas.FactoryEvent, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return schemas.FactoryEvent{}, invalidInput("%v", err)
	}
	if _, err := dafnyText("run ID", string(runID)); err != nil {
		return schemas.FactoryEvent{}, err
	}
	if _, err := dafnyText("key", key); err != nil {
		return schemas.FactoryEvent{}, err
	}
	if err := schemas.ValidateReachabilityKey(key); err != nil {
		return schemas.FactoryEvent{}, invalidInput("invalid reachability key")
	}
	if _, err := dafnyText("digest", string(evidence)); err != nil {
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

func dafnyText(field, value string) (_dafny.Sequence, error) {
	if !utf8.ValidString(value) {
		return nil, invalidInput("%s: invalid UTF-8", field)
	}
	return _dafny.UnicodeSeqOfUtf8Bytes(value), nil
}

// FoldReachabilityLedger returns the observed symbol rows of one run in key order.
// A repeat of an equal event is idempotent, and a conflicting digest is an error.
func FoldReachabilityLedger(runID leaf.RunID, events []schemas.FactoryEvent) ([]ReachabilityRow, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return nil, invalidInput("%v", err)
	}
	if _, err := dafnyText("run ID", string(runID)); err != nil {
		return nil, err
	}
	dafnyEvents, err := encodeReachabilityEvents(runID, events)
	if err != nil {
		return nil, err
	}
	res := ReachabilityImpl.Companion_Default___.FoldLedger(dafnyEvents)
	if res.Is_FoldErrResult() {
		return nil, decodeFoldErr(res.Dtor_err())
	}
	return decodeFoldRows(runID, res.Dtor_rows())
}

func encodeReachabilityEvents(runID leaf.RunID, events []schemas.FactoryEvent) (_dafny.Sequence, error) {
	converted := make([]any, 0, len(events))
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
		encoded, err := encodeReachabilityEvent(event)
		if err != nil {
			return nil, err
		}
		converted = append(converted, encoded)
	}
	return _dafny.SeqOf(converted...), nil
}

func encodeReachabilityEvent(event schemas.FactoryEvent) (any, error) {
	key, err := dafnyText("key", event.RecordID)
	if err != nil {
		return nil, err
	}
	if err = schemas.ValidateReachabilityKey(event.RecordID); err != nil {
		return nil, invalidInput("invalid reachability key")
	}
	digest, err := dafnyText("digest", string(event.ContentDigest))
	if err != nil {
		return nil, err
	}
	if _, err := leaf.ParseDigest(string(event.ContentDigest)); err != nil {
		return nil, invalidInput("invalid reachability evidence: %v", err)
	}
	if event.Type == schemas.FactoryEventReachabilityRecorded {
		return ReachabilityModel.Companion_Event_.Create_Recorded_(key, digest), nil
	}
	return ReachabilityModel.Companion_Event_.Create_Wired_(key, digest), nil
}

func decodeFoldErr(err ReachabilityModel.FoldErr) error {
	if err.Is_WiredBeforeRecorded() {
		return ErrReachabilityWiredBeforeRecorded
	}
	return ErrReachabilityConflict
}

func decodeFoldRows(runID leaf.RunID, rows _dafny.Map) ([]ReachabilityRow, error) {
	out := make([]ReachabilityRow, 0, int(rows.Cardinality().Uint32()))
	for iter := _dafny.Iterate(rows.Keys()); ; {
		val, ok := iter()
		if !ok {
			break
		}
		keySeq, ok := val.(_dafny.Sequence)
		if !ok {
			return nil, invalidInput("unexpected reachability key representation")
		}
		rowVal, ok := rows.Get(keySeq).(ReachabilityModel.Row)
		if !ok {
			return nil, invalidInput("unexpected reachability row representation")
		}
		row := ReachabilityRow{
			RunID:         runID,
			Key:           keySeq.VerbatimString(false),
			AddedEvidence: leaf.Digest(rowVal.Dtor_added().VerbatimString(false)),
		}
		if rowVal.Dtor_wired().Is_Present() {
			row.WiredEvidence = schemas.Set(leaf.Digest(rowVal.Dtor_wired().Dtor_digest().VerbatimString(false)))
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b ReachabilityRow) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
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
	expectedRun, err := dafnyText("expected run ID", string(expected.RunID))
	if err != nil {
		return nil, err
	}
	dafnyExpected, err := encodeExpectedWiring(expected.Wiring)
	if err != nil {
		return nil, err
	}
	dafnyRows, err := encodeObservedRows(rows)
	if err != nil {
		return nil, err
	}
	res := ReachabilityImpl.Companion_Default___.CheckClosure(
		expected.Verified,
		expectedRun,
		dafnyRows,
		dafnyExpected,
	)
	if res.Is_ClosureErrResult() {
		return nil, decodeClosureErr(res.Dtor_err())
	}
	return decodeUnresolvedSet(res.Dtor_unresolved())
}

func encodeExpectedWiring(wiring []VerifiedWiring) (_dafny.Sequence, error) {
	converted := make([]any, 0, len(wiring))
	for _, item := range wiring {
		key, err := dafnyText("expected key", item.Key)
		if err != nil {
			return nil, err
		}
		if err = schemas.ValidateReachabilityKey(item.Key); err != nil {
			return nil, invalidInput("invalid expected reachability key")
		}
		digest, err := dafnyText("expected digest", string(item.EvidenceDigest))
		if err != nil {
			return nil, err
		}
		if _, err := leaf.ParseDigest(string(item.EvidenceDigest)); err != nil {
			return nil, invalidInput("invalid expected evidence: %v", err)
		}
		if strings.TrimSpace(item.WiringStep) == "" ||
			strings.TrimSpace(item.ConsumerAssertion) == "" {
			return nil, invalidInput("expected wiring lacks a step or a consumer assertion")
		}
		converted = append(converted, ReachabilityModel.Companion_ExpectedEntry_.Create_ExpectedEntry_(
			key, digest,
		))
	}
	return _dafny.SeqOf(converted...), nil
}

func encodeObservedRows(rows []ReachabilityRow) (_dafny.Sequence, error) {
	converted := make([]any, 0, len(rows))
	for _, row := range rows {
		runID, err := dafnyText("row run ID", string(row.RunID))
		if err != nil {
			return nil, err
		}
		key, err := dafnyText("row key", row.Key)
		if err != nil {
			return nil, err
		}
		wired := ReachabilityModel.Companion_OptDigest_.Create_Absent_()
		if row.WiredEvidence.IsSet() {
			digest, err := dafnyText("row digest", string(row.WiredEvidence.Value))
			if err != nil {
				return nil, err
			}
			wired = ReachabilityModel.Companion_OptDigest_.Create_Present_(digest)
		}
		converted = append(converted, ReachabilityModel.Companion_ObservedRow_.Create_ObservedRow_(
			runID, key, wired,
		))
	}
	return _dafny.SeqOf(converted...), nil
}

func decodeClosureErr(err ReachabilityModel.ClosureErr) error {
	switch {
	case err.Is_ExpectedAbsent():
		return ErrReachabilityExpectedAbsent
	case err.Is_DuplicateExpected():
		return invalidInput("duplicate expected reachability key")
	case err.Is_RunMismatch():
		return ErrReachabilityRunMismatch
	case err.Is_DuplicateRow():
		return ErrReachabilityDuplicateRow
	default:
		return ErrReachabilityUnexpectedKey
	}
}

func decodeUnresolvedSet(unresolved _dafny.Set) ([]string, error) {
	out := make([]string, 0, int(unresolved.Cardinality().Uint32()))
	for iter := _dafny.Iterate(unresolved.Elements()); ; {
		val, ok := iter()
		if !ok {
			break
		}
		keySeq, ok := val.(_dafny.Sequence)
		if !ok {
			return nil, invalidInput("unexpected unresolved key representation")
		}
		out = append(out, keySeq.VerbatimString(false))
	}
	slices.Sort(out)
	return out, nil
}

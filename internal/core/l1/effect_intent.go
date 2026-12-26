package l1

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	effectIntentEventVersion = 1
	receiptHashHexLength     = 64
)

// ErrInvalidEffectIntentReceipt reports a receipt or its intent event that fails validation.
var ErrInvalidEffectIntentReceipt = errors.New("invalid_effect_intent_receipt")

// EffectIntentReceipt projects the committed effect-intent journal row into an audit receipt.
type EffectIntentReceipt struct {
	RowID        string
	Sequence     int64
	HeadHash     string
	RunID        leaf.RunID
	EffectID     leaf.EffectID
	OperationID  string
	IntentDigest leaf.Digest
}

// NewEffectIntentReceipt validates the intent event and single-row acknowledgment and builds its receipt.
func NewEffectIntentReceipt(
	runID leaf.RunID, effectID leaf.EffectID, operationID string,
	event schemas.FactoryEvent, intentDigest leaf.Digest, ack JournalAck,
) (EffectIntentReceipt, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return EffectIntentReceipt{}, receiptRefusal(err)
	}
	if _, err := leaf.ParseEffectID(string(effectID)); err != nil {
		return EffectIntentReceipt{}, receiptRefusal(err)
	}
	if operationID == "" {
		return EffectIntentReceipt{}, receiptRefusal(errors.New("operation id is empty"))
	}
	if _, err := leaf.ParseOperationID(operationID); err != nil {
		return EffectIntentReceipt{}, receiptRefusal(err)
	}
	if _, err := leaf.ParseDigest(string(intentDigest)); err != nil {
		return EffectIntentReceipt{}, receiptRefusal(err)
	}
	if err := validateIntentEvent(event, effectID, runID, intentDigest); err != nil {
		return EffectIntentReceipt{}, err
	}
	if err := validateIntentAck(ack); err != nil {
		return EffectIntentReceipt{}, err
	}
	receipt := EffectIntentReceipt{
		RowID: ack.LastRowID, Sequence: ack.LastSequence, HeadHash: ack.HeadHash,
		RunID: runID, EffectID: effectID, OperationID: operationID, IntentDigest: intentDigest,
	}
	if err := validateReceiptShape(receipt); err != nil {
		return EffectIntentReceipt{}, err
	}
	return receipt, nil
}

func validateIntentEvent(
	event schemas.FactoryEvent, effectID leaf.EffectID, runID leaf.RunID, intentDigest leaf.Digest,
) error {
	if event.Version != effectIntentEventVersion {
		return receiptRefusal(errors.New("effect intent event version"))
	}
	if event.Type != schemas.FactoryEventEffectIntended {
		return receiptRefusal(errors.New("effect intent event type"))
	}
	recordID, err := leaf.ParseEffectID(event.RecordID)
	if err != nil || recordID != effectID {
		return receiptRefusal(errors.New("effect intent record id"))
	}
	if event.ContentDigest != intentDigest {
		return receiptRefusal(errors.New("effect intent content digest"))
	}
	if event.RunID.IsSet() && event.RunID.Value != runID {
		return receiptRefusal(errors.New("effect intent run id"))
	}
	return nil
}

func validateIntentAck(ack JournalAck) error {
	if ack.Rows != 1 || ack.FirstSequence <= 0 || ack.LastSequence != ack.FirstSequence {
		return receiptRefusal(errors.New("effect intent acknowledgment"))
	}
	if !validReceiptRowID(ack.LastRowID) {
		return receiptRefusal(errors.New("effect intent row id"))
	}
	if len(ack.HeadHash) != receiptHashHexLength {
		return receiptRefusal(errors.New("effect intent head hash"))
	}
	if _, err := leaf.ParseDigest(ack.HeadHash); err != nil {
		return receiptRefusal(err)
	}
	return nil
}

func validReceiptRowID(rowID string) bool {
	if rowID == "" || !utf8.ValidString(rowID) || strings.TrimSpace(rowID) != rowID {
		return false
	}
	for _, r := range rowID {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

func validateReceiptShape(receipt EffectIntentReceipt) error {
	if _, err := leaf.ParseRunID(string(receipt.RunID)); err != nil {
		return receiptRefusal(err)
	}
	if _, err := leaf.ParseEffectID(string(receipt.EffectID)); err != nil {
		return receiptRefusal(err)
	}
	if receipt.OperationID == "" {
		return receiptRefusal(errors.New("operation id is empty"))
	}
	if _, err := leaf.ParseDigest(string(receipt.IntentDigest)); err != nil {
		return receiptRefusal(err)
	}
	if !validReceiptRowID(receipt.RowID) || receipt.Sequence <= 0 {
		return receiptRefusal(errors.New("receipt row"))
	}
	if _, err := leaf.ParseDigest(receipt.HeadHash); err != nil {
		return receiptRefusal(err)
	}
	return nil
}

func receiptRefusal(err error) error {
	return fmt.Errorf("%w: %w", ErrInvalidEffectIntentReceipt, err)
}

// AuditReceipt is the acknowledgment of one committed record.
type AuditReceipt struct {
	RecordID     string
	PrevHash     string // head that the sink linked the record to
	Digest       string // committed row hash
	OperationRef string
	Sequence     int64 // SQLite rowid
}

// EffectLease holds the active scoped operation for the effect callback.
type EffectLease interface {
	Hold(ctx context.Context, fn func() error) error
}

// ValidateAuditReceipt checks that one audit receipt matches its committed journal record and operation.
func ValidateAuditReceipt(receipt AuditReceipt, record JournalActivity, operationRef string) error {
	if receipt.RecordID != record.ID || receipt.OperationRef != operationRef || receipt.Sequence <= 0 {
		return errors.New("audit receipt does not match its row")
	}
	if !validJournalHash(receipt.PrevHash) {
		return errors.New("audit receipt previous hash is invalid")
	}
	if receipt.Digest != HashJournalRecord(receipt.PrevHash, record) {
		return errors.New("audit receipt digest does not match its record")
	}
	return nil
}

package l1

import (
	"context"
	"errors"
	"fmt"
)

const (
	// ReleaseRejectedSink reports a failed audit sink.
	ReleaseRejectedSink = "sink_failed"
	// ReleaseRejectedReceipt reports a receipt that does not bind the record.
	ReleaseRejectedReceipt = "receipt_mismatch"
	// ReleaseRejectedEffect reports an invalid effect or lease.
	ReleaseRejectedEffect = "invalid_effect"
	// ReleaseRejectedCanceled reports a canceled caller before the effect.
	ReleaseRejectedCanceled = "canceled"
)

// ReleaseError reports a withheld effect with a bounded category.
type ReleaseError struct {
	Category string
}

// Error returns the category and no record content.
func (e *ReleaseError) Error() string {
	return "release withheld: " + e.Category
}

// AuditReceipt is the acknowledgment of one committed record.
type AuditReceipt struct {
	RecordID     string
	PrevHash     string // head that the sink linked the record to
	Digest       string // committed row hash
	OperationRef string
	Sequence     int64 // SQLite rowid
}

// AuditSink links the record to the current head, commits it durably and returns its receipt.
type AuditSink interface {
	Append(ctx context.Context, record JournalActivity, operationRef string) (AuditReceipt, error)
}

// EffectLease holds the active scoped operation for the effect callback.
type EffectLease interface {
	Hold(ctx context.Context, fn func() error) error
}

// ScopedRelease binds an already-authorized effect to its permit and lease.
// Record is encoded with an empty previous hash. Lease checks the current authority.
type ScopedRelease struct {
	Record       JournalActivity
	OperationRef string
	Lease        EffectLease
	Apply        func(ctx context.Context) error
}

// ReleaseScopedAfterAudit checks the committed receipt before it applies the effect.
// The lease covers the append and the effect. An error after receipt validation returns that receipt.
func ReleaseScopedAfterAudit(ctx context.Context, release ScopedRelease, sink AuditSink) (AuditReceipt, error) {
	if release.Lease == nil || release.Apply == nil || release.OperationRef == "" ||
		release.Record.PrevHash != JournalChainGenesis || ValidateJournalActivity(release.Record) != nil {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedEffect}
	}
	if sink == nil {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedSink}
	}
	if ctx.Err() != nil {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedCanceled}
	}
	var committed AuditReceipt
	err := release.Lease.Hold(ctx, func() error {
		if ctx.Err() != nil {
			return &ReleaseError{Category: ReleaseRejectedCanceled}
		}
		receipt, err := sink.Append(ctx, release.Record, release.OperationRef)
		if err != nil {
			return &ReleaseError{Category: ReleaseRejectedSink}
		}
		if !receiptMatches(receipt, release.Record, release.OperationRef) {
			return &ReleaseError{Category: ReleaseRejectedReceipt}
		}
		committed = receipt
		if ctx.Err() != nil {
			return &ReleaseError{Category: ReleaseRejectedCanceled}
		}
		return release.Apply(ctx)
	})
	if err != nil {
		return committed, fmt.Errorf("release scoped effect: %w", err)
	}
	if committed.Sequence == 0 {
		return AuditReceipt{}, &ReleaseError{Category: ReleaseRejectedEffect}
	}
	return committed, nil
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

func receiptMatches(receipt AuditReceipt, record JournalActivity, operationRef string) bool {
	return ValidateAuditReceipt(receipt, record, operationRef) == nil
}

// IsReleaseError reports a withheld effect and returns its category.
func IsReleaseError(err error) (string, bool) {
	rejected, ok := errors.AsType[*ReleaseError](err)
	if !ok {
		return "", false
	}
	return rejected.Category, true
}

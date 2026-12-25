package l1_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const releaseOperation = "publish:plan"

type recordingAuditSink struct {
	order      *[]string
	record     l1.JournalActivity
	receipt    l1.AuditReceipt
	err        error
	calls      int
	cancel     context.CancelFunc
	badReceipt bool
}

func (s *recordingAuditSink) Append(
	_ context.Context, record l1.JournalActivity, operationRef string,
) (l1.AuditReceipt, error) {
	s.calls++
	s.record = record
	if s.order != nil {
		*s.order = append(*s.order, "sink")
	}
	if s.cancel != nil {
		s.cancel()
	}
	if s.err != nil {
		return l1.AuditReceipt{}, s.err
	}
	receipt := l1.AuditReceipt{
		RecordID: record.ID, PrevHash: "", Digest: l1.HashJournalRecord("", record),
		OperationRef: operationRef, Sequence: 1,
	}
	if s.badReceipt {
		receipt.Digest = strings.Repeat("0", 64)
	}
	s.receipt = receipt
	return receipt, nil
}

type recordingLease struct {
	order *[]string
	err   error
}

func (l *recordingLease) Hold(_ context.Context, fn func() error) error {
	if l.order != nil {
		*l.order = append(*l.order, "lease")
	}
	if l.err != nil {
		return l.err
	}
	return fn()
}

type recordingEffect struct {
	order   *[]string
	applied bool
}

func (e *recordingEffect) Apply(context.Context) error {
	e.applied = true
	if e.order != nil {
		*e.order = append(*e.order, "effect")
	}
	return nil
}

func releaseTime() time.Time { return time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC) }

type scopedReleaseLeaseFunc func(context.Context, func() error) error

func (fn scopedReleaseLeaseFunc) Hold(ctx context.Context, apply func() error) error {
	return fn(ctx, apply)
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

func TestReleaseScopedAfterAuditWithholdsOnReceiptMismatch(t *testing.T) {
	record := scopedReleaseRecord(t)
	cases := []struct {
		name, category string
		sink           recordingAuditSink
		cancelOnAppend bool
	}{
		{"sink failure", l1.ReleaseRejectedSink, recordingAuditSink{err: errors.New("db unavailable")}, false},
		{"digest mismatch", l1.ReleaseRejectedReceipt, recordingAuditSink{badReceipt: true}, false},
		{"canceled after append", l1.ReleaseRejectedCanceled, recordingAuditSink{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelOnAppend {
				tc.sink.cancel = cancel
			}
			receipt, err := l1.ReleaseScopedAfterAudit(ctx, l1.ScopedRelease{
				Record: record, OperationRef: releaseOperation, Lease: &recordingLease{},
				Apply: func(context.Context) error {
					t.Error("a withheld release reached Apply")
					return nil
				},
			}, &tc.sink)
			if category, ok := l1.IsReleaseError(err); !ok || category != tc.category {
				t.Fatalf("got %v, want %q", err, tc.category)
			}
			want := l1.AuditReceipt{}
			if tc.cancelOnAppend {
				want = tc.sink.receipt
			}
			if receipt != want || tc.sink.calls != 1 {
				t.Errorf("got receipt %+v after %d appends, want %+v after one append", receipt, tc.sink.calls, want)
			}
		})
	}
}

func TestScopedReleaseHoldsLeaseAcrossAppendAndApply(t *testing.T) {
	applyErr := errors.New("read failed")
	for _, tc := range []struct {
		name     string
		applyErr error
	}{
		{"success", nil},
		{"apply returns an error", applyErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order []string
			sink := &recordingAuditSink{order: &order}
			receipt, err := l1.ReleaseScopedAfterAudit(t.Context(), l1.ScopedRelease{
				Record: scopedReleaseRecord(t), OperationRef: releaseOperation,
				Lease: scopedReleaseLeaseFunc(func(_ context.Context, apply func() error) error {
					order = append(order, "hold")
					defer func() { order = append(order, "release") }()
					return apply()
				}),
				Apply: func(context.Context) error {
					order = append(order, "apply")
					return tc.applyErr
				},
			}, sink)
			if !errors.Is(err, tc.applyErr) || receipt != sink.receipt || receipt.Sequence == 0 {
				t.Fatalf("got receipt %+v and %v, want committed receipt and %v", receipt, err, tc.applyErr)
			}
			if !slices.Equal(order, []string{"hold", "sink", "apply", "release"}) {
				t.Errorf("wrong release order: %v", order)
			}
		})
	}
}

func TestScopedReleasePreservesLeaseRefusal(t *testing.T) {
	refusal := errors.New("stale generation")
	sink := &recordingAuditSink{}
	got, err := l1.ReleaseScopedAfterAudit(t.Context(), l1.ScopedRelease{
		Record: scopedReleaseRecord(t), OperationRef: releaseOperation, Lease: &recordingLease{err: refusal},
		Apply: func(context.Context) error {
			t.Error("a revoked lease reached Apply")
			return nil
		},
	}, sink)
	if !errors.Is(err, refusal) || got != (l1.AuditReceipt{}) || sink.calls != 0 {
		t.Errorf("got %+v and %v with %d appends, want lease refusal without a receipt", got, err, sink.calls)
	}
}

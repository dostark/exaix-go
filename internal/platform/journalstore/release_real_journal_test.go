package journalstore

import (
	"context"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

type permitLease struct{}

func (permitLease) Hold(_ context.Context, fn func() error) error { return fn() }

func TestReleaseScopedAfterAuditReleasesOnRealJournal(t *testing.T) {
	store := createdJournal(t)
	seed, err := store.AppendInputs(t.Context(), []l1.JournalInput{appendInput("seed", "seed-trace")})
	if err != nil || seed.Rows != 1 || seed.HeadHash == "" {
		t.Fatalf("seed acknowledged %+v, %v", seed, err)
	}
	input := appendInput("permit", "portal-trace")
	input.ActionType = "broker.portal.read.allowed"
	record, err := l1.EncodeJournalRecord(input, l1.JournalChainGenesis)
	if err != nil {
		t.Fatal(err)
	}
	const op = "solo-local|portal/docs|portal-trace|portal.file.read"
	calls := 0
	receipt, err := l1.ReleaseScopedAfterAudit(t.Context(), l1.ScopedRelease{
		Record: record, OperationRef: op, Lease: permitLease{},
		Apply: func(ctx context.Context) error {
			calls++
			rows, readErr := store.ChainRows(ctx)
			if readErr != nil {
				return readErr
			}
			if len(rows) != 2 || rows[1].ID != record.ID || rows[1].Payload != record.Payload {
				t.Errorf("permit was unavailable before effect: %+v", rows)
			}
			if result := l1.VerifyJournalChain(rows); !result.OK {
				t.Errorf("chain did not verify during effect: %+v", result)
			}
			return nil
		},
	}, store)
	if err != nil || calls != 1 {
		t.Fatalf("effect calls = %d, release error = %v", calls, err)
	}
	want := l1.AuditReceipt{
		RecordID: record.ID, PrevHash: seed.HeadHash, OperationRef: op, Sequence: seed.LastSequence + 1,
		Digest: l1.HashJournalRecord(seed.HeadHash, record),
	}
	if receipt != want {
		t.Errorf("receipt %+v, want %+v", receipt, want)
	}
}

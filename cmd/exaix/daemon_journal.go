package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const recordCheckpointUnavailable = daemon.RecordCheckpointUnavailable

// checkpointedJournal decorates the concrete store on all acknowledged append paths and keeps the
// store's read methods available for planning, provider and broker consumers.
type checkpointedJournal struct {
	*journalstore.Store
	checkpointer *daemon.Checkpointer
}

func newCheckpointedJournal(store *journalstore.Store, checkpointer *daemon.Checkpointer) *checkpointedJournal {
	return &checkpointedJournal{Store: store, checkpointer: checkpointer}
}

// AppendInputs observes one acknowledged batch append and returns its original ack.
func (j *checkpointedJournal) AppendInputs(
	ctx context.Context, inputs []l1.JournalInput,
) (l1.JournalAck, error) {
	ack, err := j.Store.AppendInputs(ctx, inputs)
	if err == nil && j.checkpointer != nil {
		_ = j.checkpointer.Observe(ctx, ack)
	}
	return ack, err
}

// WithWriteTx observes one acknowledged write transaction and returns its original ack.
func (j *checkpointedJournal) WithWriteTx(
	ctx context.Context, fn func(l1.JournalTx) error,
) (l1.JournalAck, error) {
	ack, err := j.Store.WithWriteTx(ctx, fn)
	if err == nil && j.checkpointer != nil {
		_ = j.checkpointer.Observe(ctx, ack)
	}
	return ack, err
}

// Append observes one acknowledged audit append and returns its original receipt.
func (j *checkpointedJournal) Append(
	ctx context.Context, record l1.JournalActivity, operationRef string,
) (l1.AuditReceipt, error) {
	receipt, err := j.Store.Append(ctx, record, operationRef)
	if err == nil && j.checkpointer != nil {
		ack := l1.JournalAck{
			Rows: 1, FirstSequence: receipt.Sequence, LastSequence: receipt.Sequence,
			LastRowID: receipt.RecordID, HeadHash: receipt.Digest,
		}
		_ = j.checkpointer.Observe(ctx, ack)
	}
	return receipt, err
}

type daemonJournalLayer struct {
	portal    broker.Journal
	provider  providerJournal
	planning  daemonPlanningJournal
	service   daemon.Journal
	stopDrain func(context.Context) error
	signing   string
}

func openDaemonJournalLayer(
	root string, ownerUID uint32, store *journalstore.Store, logger *slog.Logger,
) daemonJournalLayer {
	layer := daemonJournalLayer{
		portal: store, provider: store, planning: store, service: store,
		signing: daemon.ControlUnavailable,
	}
	checkpointer, err := openDaemonCheckpointer(root, ownerUID, store, logger)
	if err != nil {
		logger.Warn(recordCheckpointUnavailable, daemonFieldReason, err.Error())
		return layer
	}
	decorated := newCheckpointedJournal(store, checkpointer)
	layer.portal, layer.provider, layer.planning, layer.service = decorated, decorated, decorated, decorated
	layer.stopDrain = checkpointer.Close
	layer.signing = daemon.ControlEnabled
	return layer
}

func openDaemonCheckpointer(
	root string, ownerUID uint32, store *journalstore.Store, logger *slog.Logger,
) (*daemon.Checkpointer, error) {
	digest, err := platform.WorkspaceRootDigest(root)
	if err != nil {
		return nil, err
	}
	boot := platform.SnapshotBootEnvironment(credential.EnvDBusSessionBusAddress)
	source := credential.NewKeychainSource(boot, ownerUID)
	lookupCtx, cancel := context.WithTimeout(context.Background(), credential.DefaultCredentialLookupTimeout)
	defer cancel()
	signer, err := credential.NewJournalSigner(lookupCtx, source, string(digest))
	if err != nil {
		return nil, err
	}
	return daemon.NewCheckpointer(signer, daemon.CheckpointInterval, store, time.Now, newUUIDv4, logger)
}

// Command consume_child consumes one decision inside a journal write transaction.
//
// Boundary: tool. It waits on a pipe barrier, then consumes the decision under test.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	exitOK              = 0
	exitFailed          = 1
	exitAlreadyConsumed = 2
	digestLength        = 64
)

func main() {
	database := flag.String("db", "", "journal path")
	run := flag.String("run", "", "run id")
	digest := flag.String("digest", "", "content digest")
	flag.Parse()
	if *database == "" || *run == "" || *digest == "" || len(*digest) != digestLength {
		fmt.Fprintln(os.Stderr, "usage: consume_child -db <path> -run <id> -digest <sha256>")
		os.Exit(exitFailed)
	}
	store, err := journalstore.Open(*database, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailed)
	}
	defer func() { _ = store.Close() }()
	fmt.Println("ready")
	buffer := make([]byte, 1)
	if _, err = io.ReadFull(os.Stdin, buffer); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailed)
	}
	err = consume(store, leaf.RunID(*run), leaf.Digest(*digest))
	if errors.Is(err, l0.ErrDecisionAlreadyConsumed) {
		fmt.Println(causeAlreadyConsumed)
		os.Exit(exitAlreadyConsumed)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailed)
	}
	os.Exit(exitOK)
}

const causeAlreadyConsumed = "already_consumed"

func consume(store *journalstore.Store, run leaf.RunID, digest leaf.Digest) error {
	scope := schemas.ActionScope{
		Action: "git_write", ResourceID: "res-1", OperationID: "op-1", ArgumentsDigest: digest,
	}
	decision := schemas.Decision{
		DecisionID: leaf.DecisionID("dec-" + string(run)), RunID: run, Gate: leaf.DecisionGateAction,
		Scope:   schemas.DecisionScope{Action: schemas.Set(scope)},
		Outcome: leaf.DecisionOutcomeApproved,
		Approver: schemas.DecisionApprover{
			Kind: schemas.ApproverKindPerson, SubjectID: "user-1",
		},
		DecidedAt: "2026-11-29T00:00:00Z",
	}
	expected := l0.ExpectedDecisionScope{RunID: run, Gate: leaf.DecisionGateAction, Action: &scope}
	_, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		events, err := tx.RunEvents(run)
		if err != nil {
			return err
		}
		event, err := l0.ConsumeDecision(decision, digest, expected, events)
		if err != nil {
			return err
		}
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: "factory:" + string(event.RecordID), Actor: "system", Timestamp: time.Now(),
			},
			Event: event,
		}
		return tx.AppendFactoryEvents(run, []l1.FactoryJournalEntry{entry})
	})
	return err
}

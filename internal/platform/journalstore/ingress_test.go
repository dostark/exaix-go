package journalstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func ingressInput(id, key string) l1.JournalInput {
	return l1.JournalInput{
		ID: id, TraceID: "trace-1", Actor: "system", ActionType: "factory.ingress.admitted",
		Payload: []byte(`{"ingress_key":"` + key + `"}`), Timestamp: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
	}
}

func TestIngressAdmittedDetectsPriorAdmissions(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := assertFreshAndSameTx(store); err != nil {
		t.Fatal(err)
	}
	if err := assertPriorAndOther(store); err != nil {
		t.Fatal(err)
	}
}

func assertFreshAndSameTx(store *Store) error {
	_, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		seen, lookupErr := tx.IngressAdmitted("key-1")
		if lookupErr != nil || seen {
			return errors.New("a fresh ingress key was reported admitted")
		}
		if appendErr := tx.AppendInputs([]l1.JournalInput{ingressInput("row-1", "key-1")}); appendErr != nil {
			return appendErr
		}
		seen, lookupErr = tx.IngressAdmitted("key-1")
		if lookupErr != nil || !seen {
			return errors.New("a same-transaction ingress row was not visible")
		}
		return nil
	})
	return err
}

func assertPriorAndOther(store *Store) error {
	_, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		found, lookupErr := tx.IngressAdmitted("key-1")
		if lookupErr != nil || !found {
			return errors.New("a prior ingress row was not visible")
		}
		other, lookupErr := tx.IngressAdmitted("key-2")
		if lookupErr != nil || other {
			return errors.New("an unrelated ingress key was reported admitted")
		}
		return nil
	})
	return err
}

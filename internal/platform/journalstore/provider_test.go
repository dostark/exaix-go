package journalstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestProviderPermitBatchRollback(t *testing.T) {
	store := createdJournal(t)
	seed := appendInput("seed-1", "seed-trace")
	seedAck, err := store.AppendInputs(t.Context(), []l1.JournalInput{seed})
	if err != nil || seedAck.Rows != 1 {
		t.Fatalf("seed append = %+v, %v", seedAck, err)
	}

	first := appendInput("permit-1", "attempt-trace")
	first.ActionType = daemon.EventEgressAllowed
	second := appendInput("started-1", "attempt-trace")
	second.ActionType = l0.CompatibleCallStarted
	second.Payload = []byte("not-json")

	ack, err := store.AppendInputs(t.Context(), []l1.JournalInput{first, second})
	if err == nil {
		t.Fatalf("expected batch failure on invalid second row, got %+v", ack)
	}
	if ack != (l1.JournalAck{}) {
		t.Fatalf("failed batch returned non-zero ack %+v", ack)
	}

	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatalf("ChainRows: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != "seed-1" {
		t.Fatalf("first row was not rolled back: %+v", rows)
	}
	if verified := l1.VerifyJournalChain(rows); !verified.OK {
		t.Fatalf("chain broken after rollback: %+v", verified)
	}
}

type realStoreSender struct {
	store *Store
	t     *testing.T
	calls int
}

func (s *realStoreSender) Send(
	ctx context.Context, permit broker.EgressPermit, _ time.Duration,
) (daemon.ProviderHTTPResult, error) {
	s.calls++
	rows, err := s.store.ChainRows(ctx)
	if err != nil {
		s.t.Fatalf("ChainRows inside Send: %v", err)
	}
	if len(rows) != 2 || rows[0].ActionType != daemon.EventEgressAllowed ||
		rows[1].ActionType != l0.CompatibleCallStarted {
		s.t.Fatalf("permit batch not durable before Send: %+v", rows)
	}
	if verified := l1.VerifyJournalChain(rows); !verified.OK {
		s.t.Fatalf("journal chain invalid during Send: %+v", verified)
	}
	if !permit.Valid() {
		s.t.Fatal("invalid permit observed by sender")
	}
	assertCommittedProviderPermit(s.t, rows, permit)
	return daemon.ProviderHTTPResult{
		StatusCode: http.StatusOK,
		Result: l0.CompatibleChatResult{
			Model:        "compat-fixture-v1",
			Content:      "real store ok",
			FinishReason: leaf.ProviderFinishStop,
			Usage:        l0.CompatibleChatUsage{PromptTokens: 4, CompletionTokens: 3, TotalTokens: 7},
		},
	}, nil
}

func (s *realStoreSender) CredentialAvailable(context.Context, string) bool { return true }

func (s *realStoreSender) SendRound(
	context.Context, broker.EgressPermit,
) (daemon.ProviderRoundHTTPResult, error) {
	return daemon.ProviderRoundHTTPResult{}, errors.New("unexpected direct round send")
}

func assertCommittedProviderPermit(t *testing.T, rows []l1.JournalChainRow, permit broker.EgressPermit) {
	t.Helper()
	var payload struct {
		AttemptID     string `json:"attempt_id"`
		Generation    string `json:"config_generation"`
		DestinationID string `json:"destination_id"`
		PayloadDigest string `json:"payload_digest"`
		PayloadBytes  int    `json:"payload_bytes"`
		Ordinal       int    `json:"ordinal"`
	}
	if err := json.Unmarshal([]byte(rows[0].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if rows[0].TraceID != permit.TraceID() || rows[1].TraceID != permit.TraceID() ||
		payload.AttemptID != permit.AttemptID() || payload.Generation != permit.ConfigGeneration() ||
		payload.DestinationID != permit.DestinationID() || payload.PayloadDigest != string(permit.BodySHA256()) ||
		payload.PayloadBytes != permit.BodyLen() || payload.Ordinal != permit.Ordinal() {
		t.Fatalf("committed permit does not match the send: %+v", payload)
	}
}

func TestProviderCompleteAcknowledgesConcreteStoreBeforeSend(t *testing.T) {
	store := createdJournal(t)
	sender := &realStoreSender{store: store, t: t}
	nextID := 0
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)

	cfg := schemas.Config{
		System: schemas.SystemConfig{
			AllowNet:    []string{"127.0.0.1:43210"},
			HasAllowNet: true,
		},
		AI: &schemas.AiConfig{
			Provider: string(leaf.ProviderOpenAIChat),
			Compatible: &schemas.CompatibleChatOverride{
				Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
				Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
				AllowInsecureLoopback: schemas.Set(true),
			},
		},
		Security: schemas.SecurityConfig{
			Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID:                "local-fixture",
					Origin:            "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationInternal,
				}},
			},
		},
	}
	pb, err := daemon.NewProviderBroker(daemon.ProviderConfig{
		Config:           cfg,
		ConfigGeneration: "gen-real",
		Sender:           sender,
		Journal:          store,
		Clock: func() time.Time {
			now = now.Add(10 * time.Millisecond)
			return now
		},
		NewID: func() (string, error) {
			nextID++
			return fmt.Sprintf("real-row-%d", nextID), nil
		},
	})
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}

	got, err := pb.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-real",
		TraceID:   "trace-real",
		Mode:      attempt.WorkerModeSandboxed,
		Prompt:    "check concrete store",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if sender.calls != 1 || got.Content != "real store ok" {
		t.Fatalf("calls = %d, completion = %+v", sender.calls, got)
	}
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows = %+v, want 4 rows", rows)
	}
	var costUSD *float64
	err = store.db.QueryRowContext(
		t.Context(),
		"SELECT cost_usd FROM activity WHERE action_type = ?",
		l0.CompatibleCallCompleted,
	).Scan(&costUSD)
	if err != nil || costUSD != nil {
		t.Fatalf("cost_usd on completed row = %v (err %v), want SQL NULL", costUSD, err)
	}
	if verified := l1.VerifyJournalChain(rows); !verified.OK {
		t.Fatalf("final chain broken: %+v", verified)
	}
}

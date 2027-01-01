//go:build linux

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/ingress"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func newPhoneAdmissionPort(
	t *testing.T, gate *daemon.IntakeGate, newID func() (string, error),
) ingress.AdmissionPort {
	t.Helper()
	store := &offlineRunStore{files: map[string][]byte{}}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: offlineFiles{}, Journal: newOfflineJournal(),
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		Gate: gate, TenantID: "solo-local", PrincipalID: "operator-1",
		AdapterID: "telegram-phone-bridge", Model: "mock/model", Blueprint: "coder",
		WorkflowVer: "1.0.0",
		NewID:       newID,
		Clock:       func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	admission, err := phoneBridgeAdmission(controller)
	if err != nil {
		t.Fatal(err)
	}
	return admission
}

func phoneAdmissionRequest(text string) ingress.AdmissionRequest {
	return ingress.AdmissionRequest{
		TenantID: "solo-local", PrincipalID: "operator-1",
		AdapterID: "telegram-phone-bridge", ExternalEventID: "1001", Text: text,
	}
}

func TestFixPhoneAdmissionAdapterClassifiesPermanentAndInfraErrors(t *testing.T) {
	nextID := 0
	failMint := false
	mint := func() (string, error) {
		if failMint {
			return "", errors.New("entropy unavailable")
		}
		nextID++
		return fmt.Sprintf("00000000-0000-4000-8000-%012d", nextID), nil
	}
	blockAll := schemas.QualityGateConfig{
		Enabled: true, Mode: leaf.QualityGateHeuristic, BlockUnactionable: true,
		MaxClarificationRounds: 2,
		Thresholds:             schemas.QualityGateThresholds{Minimum: 101, Enrichment: 102, Proceed: 103},
	}

	t.Run("intake gate stop is permanent", func(t *testing.T) {
		admission := newPhoneAdmissionPort(t, daemon.NewIntakeGate(blockAll, nil), mint)
		_, err := admission.AdmitIngress(t.Context(), phoneAdmissionRequest("Fix the parser."))
		if !errors.Is(err, ingress.ErrAdmissionPermanentRefusal) {
			t.Fatalf("gate-blocked admission error = %v, want a permanent refusal classification", err)
		}
	})

	t.Run("empty text refusal is permanent", func(t *testing.T) {
		admission := newPhoneAdmissionPort(t, nil, mint)
		_, err := admission.AdmitIngress(t.Context(), phoneAdmissionRequest("   "))
		if !errors.Is(err, ingress.ErrAdmissionPermanentRefusal) {
			t.Fatalf("empty-text admission error = %v, want a permanent refusal classification", err)
		}
	})

	t.Run("trace id mint failure is infra", func(t *testing.T) {
		failMint = true
		defer func() { failMint = false }()
		admission := newPhoneAdmissionPort(t, nil, mint)
		_, err := admission.AdmitIngress(t.Context(), phoneAdmissionRequest("Fix the parser."))
		if err == nil {
			t.Fatal("trace-id mint failure returned nil error")
		}
		if errors.Is(err, ingress.ErrAdmissionPermanentRefusal) {
			t.Fatalf("trace-id mint failure = %v, want no permanent classification", err)
		}
	})
}

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// errExternalIntakeRefused reports an external request the intake gate did not admit.
var errExternalIntakeRefused = errors.New("external_intake_refused")

// IsPermanentExternalAdmissionError reports whether err is a deterministic external
// admission refusal. A retry of the same request refuses identically for an intake gate
// stop, a request validation refusal and a synthesized source parse failure. Every other
// error reports an infrastructure failure that a retry may pass.
func IsPermanentExternalAdmissionError(err error) bool {
	if errors.Is(err, errExternalIntakeRefused) {
		return true
	}
	if _, ok := errors.AsType[*l0.AdmitError](err); ok {
		return true
	}
	_, ok := errors.AsType[*l0.RequestFileError](err)
	return ok
}

// ExternalIngressRequest carries one verified external event to the admission entry.
// Tenant and principal are verified facts from the ingress resolver, never claims.
type ExternalIngressRequest struct {
	TenantID        leaf.TenantID
	PrincipalID     leaf.SubjectID
	AdapterID       string
	ExternalEventID string
	SenderClaim     string
	Text            string
}

// ExternalIngressResult reports the durable outcome of one external admission.
type ExternalIngressResult struct {
	Admitted  AdmittedIngress
	Duplicate bool
}

// AdmitExternalIngress mints a run identity, publishes the canonical synthesized
// request source and commits through the same durable admission transaction as local
// files. A duplicate ingress key returns Duplicate without a continuation.
func (c *RunController) AdmitExternalIngress(
	ctx context.Context, req ExternalIngressRequest,
) (ExternalIngressResult, error) {
	if strings.TrimSpace(req.Text) == "" {
		return ExternalIngressResult{}, &l0.AdmitError{Reason: l0.AdmitReasonRequestEmpty}
	}
	if len(req.Text) > schemas.MaxDocumentBytes {
		return ExternalIngressResult{}, &l0.AdmitError{Reason: l0.AdmitReasonInvalidRequest}
	}
	traceID, err := c.cfg.NewID()
	if err != nil {
		return ExternalIngressResult{}, fmt.Errorf("mint external trace id: %w", err)
	}
	if _, err = l0.AdmittedRunID(traceID); err != nil {
		return ExternalIngressResult{}, err
	}
	raw := synthesizeCommunicationSource(traceID, req.Text)
	parsed, err := l0.ParseRequestFile(string(raw))
	if err != nil {
		return ExternalIngressResult{}, fmt.Errorf("parse synthesized request: %w", err)
	}
	sum := sha256.Sum256(raw)
	admitted, err := l0.BuildAdmittedCommunicationRun(parsed, l0.CommunicationIngressFacts{
		TenantID: req.TenantID, PrincipalID: req.PrincipalID, AdapterID: req.AdapterID,
		ExternalEventID: req.ExternalEventID, SenderClaim: req.SenderClaim,
		ContentSHA256: leaf.Digest(hex.EncodeToString(sum[:])),
		Model:         c.cfg.Model, Blueprint: c.cfg.Blueprint, WorkflowVer: c.cfg.WorkflowVer,
	})
	if err != nil {
		return ExternalIngressResult{}, err
	}
	seen, err := c.ingressAlreadyAdmitted(ctx, admitted.IngressKey)
	if err != nil {
		return ExternalIngressResult{}, fmt.Errorf("check external ingress key: %w", err)
	}
	if seen {
		return ExternalIngressResult{Admitted: admissionFrom(admitted, parsed), Duplicate: true}, nil
	}
	var screened *screenedIntake
	if c.cfg.Gate != nil {
		var proceed bool
		var screenErr error
		// An unavailable external screen propagates as a non-permanent error.
		// Only a deterministic proceed=false stop carries the permanent sentinel.
		screened, proceed, screenErr = c.reuseOrScreen(ctx, admitted, parsed, req.AdapterID, true)
		if screenErr != nil {
			return ExternalIngressResult{}, fmt.Errorf("screen external intake: %w", screenErr)
		} else if !proceed {
			return ExternalIngressResult{}, errExternalIntakeRefused
		}
	}
	return c.admitExternalScreened(ctx, admitted, parsed, req.AdapterID, raw, screened)
}

// ingressAlreadyAdmitted pre-checks the durable dedup key before screening or publishing.
// The admission transaction check stays authoritative for a concurrent first admission.
func (c *RunController) ingressAlreadyAdmitted(ctx context.Context, ingressKey string) (bool, error) {
	var seen bool
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		var readErr error
		seen, readErr = tx.IngressAdmitted(ingressKey)
		return readErr
	})
	return seen, err
}

func (c *RunController) admitExternalScreened(
	ctx context.Context, admitted l0.AdmittedRun, parsed l0.ParsedRequestFile,
	name string, raw []byte, screened *screenedIntake,
) (ExternalIngressResult, error) {
	run, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		c.logRefused(admitted.RunID, "run_store_unavailable")
		return ExternalIngressResult{}, fmt.Errorf("open external run store: %w", err)
	}
	if err = c.publish(ctx, run, admitted, raw, screened); err != nil {
		c.logRefused(admitted.RunID, "run_publish_failed")
		return ExternalIngressResult{}, fmt.Errorf("publish external run: %w", err)
	}
	result := ExternalIngressResult{Admitted: admissionFrom(admitted, parsed)}
	if err = c.admit(ctx, admitted, name, admitted.FileSHA256); err != nil {
		if errors.Is(err, errDuplicateIngress) {
			result.Duplicate = true
			return result, nil
		}
		c.logRefused(admitted.RunID, "admission_failed")
		return ExternalIngressResult{}, fmt.Errorf("admit external run: %w", err)
	}
	c.cfg.Logger.Info(recordRunAdmitted, fieldRunID, string(admitted.RunID),
		fieldRequestID, string(admitted.FactoryRequest.RequestID), fieldIngressKey, admitted.IngressKey)
	if c.cfg.Continue != nil {
		if err := c.cfg.Continue(ctx, result.Admitted); err != nil {
			c.logRefused(admitted.RunID, "continuation_failed")
		}
	}
	return result, nil
}

func synthesizeCommunicationSource(traceID, text string) []byte {
	body := strings.TrimRight(text, "\n")
	return []byte("---\ntrace_id: " + traceID + "\n---\n\n" + body + "\n")
}

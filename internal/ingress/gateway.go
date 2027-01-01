package ingress

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EventIngressAdmitted is the log record of one admitted external event.
const EventIngressAdmitted = "ingress.admitted"

// EventIngressDuplicateDropped is the log record of one duplicate external event.
const EventIngressDuplicateDropped = "ingress.duplicate_dropped"

// EventIngressRefused is the log record of one refused external event.
const EventIngressRefused = "ingress.refused"

// EventIngressDropped is the log record of one anti-loop dropped sender.
const EventIngressDropped = "ingress.dropped"

const (
	fieldAdapterID       = "adapter_id"
	fieldExternalEventID = "external_event_id"
	fieldIngressKey      = "ingress_key"
	fieldReason          = "reason"
	fieldRequestID       = "request_id"
	fieldRunID           = "run_id"
	reasonBotSender      = "bot_sender"
	reasonDuplicate      = "duplicate"
	reasonSelfSender     = "self_sender"
	reasonForeignThread  = "foreign_thread"
	reasonInvalid        = "invalid_envelope"
	reasonUnknown        = "unknown_principal"
	maxIdentityLength    = 512
	// The phone-bridge adapter ID is the only adapter the Solo operator binding serves.
	phoneBridgeAdapterID = "telegram-phone-bridge"
	// The placeholder bounds log records for non-canonical identity fields.
	invalidIdentityPlaceholder = "[invalid-identity]"
)

var (
	// ErrInvalidEnvelope reports an envelope the gateway refuses before resolution.
	ErrInvalidEnvelope = errors.New("invalid_ingress_envelope")
	// ErrUnknownPrincipal reports a verified-facts mapping that does not resolve.
	ErrUnknownPrincipal = errors.New("unknown_principal")
	// ErrForeignThread reports a reply outside the resolved principal thread.
	ErrForeignThread = errors.New("foreign_thread")
	// ErrAdmissionRefused reports a generic admission failure at the gateway boundary.
	ErrAdmissionRefused = errors.New("ingress_admission_refused")
	// ErrAdmissionPermanentRefusal reports a deterministic admission refusal. An identical
	// retry refuses identically. Gateway.Handle preserves the classification for the phone
	// bridge poll consumer. The gateway boundary error stays generic: it carries this
	// sentinel and ErrAdmissionRefused only, never the admission error text.
	ErrAdmissionPermanentRefusal = errors.New("ingress_admission_permanent_refusal")
)

// VerifiedPrincipal holds identity resolved only from verified transport facts.
type VerifiedPrincipal struct {
	PrincipalID leaf.SubjectID
	TenantID    leaf.TenantID
	ThreadID    string
}

// PrincipalResolver resolves one transport-verified route to its principal.
type PrincipalResolver interface {
	ResolvePrincipal(ctx context.Context, adapterID, routeID string) (VerifiedPrincipal, error)
}

// AdmissionRequest carries one verified envelope to the admission port.
type AdmissionRequest struct {
	TenantID        leaf.TenantID
	PrincipalID     leaf.SubjectID
	AdapterID       string
	ExternalEventID string
	SenderClaim     string
	Text            string
}

// AdmissionResult reports the durable admission outcome of one verified envelope.
type AdmissionResult struct {
	RunID      leaf.RunID
	RequestID  leaf.RequestID
	IngressKey string
	Duplicate  bool
}

// AdmissionPort commits one verified envelope through durable admission. An implementation
// that refuses deterministically wraps ErrAdmissionPermanentRefusal in its error. Every
// other error reports an infrastructure failure that a retry may pass.
type AdmissionPort interface {
	AdmitIngress(ctx context.Context, req AdmissionRequest) (AdmissionResult, error)
}

// HandleResult reports the gateway outcome of one envelope.
type HandleResult struct {
	RunID      leaf.RunID
	RequestID  leaf.RequestID
	IngressKey string
	Duplicate  bool
	Dropped    bool
	Reason     string
}

// Gateway admits external envelopes under untrusted content rules.
type Gateway struct {
	resolver  PrincipalResolver
	admission AdmissionPort
	logger    *slog.Logger
}

// NewGateway builds a gateway from its resolver, admission port and logger.
func NewGateway(
	resolver PrincipalResolver, admission AdmissionPort, logger *slog.Logger,
) (*Gateway, error) {
	if resolver == nil || admission == nil || logger == nil {
		return nil, errors.New("ingress gateway dependencies are required")
	}
	return &Gateway{resolver: resolver, admission: admission, logger: logger}, nil
}

// Handle resolves, screens and admits one external envelope. Bot and self senders
// drop before any resolution. Every admitted run keeps untrusted content: the
// envelope carries no trusted claim the gateway honors.
func (g *Gateway) Handle(ctx context.Context, env schemas.IngressEnvelope) (HandleResult, error) {
	if env.SenderIsBot || env.SenderIsSelf {
		reason := reasonBotSender
		if env.SenderIsSelf {
			reason = reasonSelfSender
		}
		g.logger.Info(EventIngressDropped, fieldAdapterID, logIdentity(env.AdapterID), fieldReason, reason)
		return HandleResult{Dropped: true, Reason: reason}, nil
	}
	if err := validateEnvelope(env); err != nil {
		g.refuse(env, reasonInvalid)
		return HandleResult{}, err
	}
	principal, err := g.resolve(ctx, env)
	if err != nil {
		g.refuse(env, reasonUnknown)
		return HandleResult{}, err
	}
	if principal.ThreadID != "" && env.ThreadID != principal.ThreadID {
		g.refuse(env, reasonForeignThread)
		return HandleResult{}, fmt.Errorf("%w: thread mismatch", ErrForeignThread)
	}
	result, err := g.admission.AdmitIngress(ctx, AdmissionRequest{
		TenantID: principal.TenantID, PrincipalID: principal.PrincipalID,
		AdapterID: env.AdapterID, ExternalEventID: env.ExternalEventID,
		SenderClaim: env.SenderClaim, Text: env.Text,
	})
	if err != nil {
		g.refuse(env, reasonInvalid)
		if errors.Is(err, ErrAdmissionPermanentRefusal) {
			return HandleResult{}, fmt.Errorf("%w: %w", ErrAdmissionRefused, ErrAdmissionPermanentRefusal)
		}
		return HandleResult{}, ErrAdmissionRefused
	}
	if result.Duplicate {
		g.logger.Info(EventIngressDuplicateDropped, fieldAdapterID, logIdentity(env.AdapterID),
			fieldExternalEventID, logIdentity(env.ExternalEventID), fieldIngressKey, result.IngressKey)
		return HandleResult{Duplicate: true, IngressKey: result.IngressKey, Reason: reasonDuplicate}, nil
	}
	g.logger.Info(EventIngressAdmitted, fieldAdapterID, logIdentity(env.AdapterID),
		fieldExternalEventID, logIdentity(env.ExternalEventID), fieldIngressKey, result.IngressKey,
		fieldRunID, string(result.RunID), fieldRequestID, string(result.RequestID))
	return HandleResult{
		RunID: result.RunID, RequestID: result.RequestID, IngressKey: result.IngressKey,
	}, nil
}

func (g *Gateway) resolve(ctx context.Context, env schemas.IngressEnvelope) (VerifiedPrincipal, error) {
	principal, err := g.resolver.ResolvePrincipal(ctx, env.AdapterID, env.RouteID)
	if err != nil {
		return VerifiedPrincipal{}, ErrUnknownPrincipal
	}
	if _, parseErr := leaf.ParseSubjectID(string(principal.PrincipalID)); parseErr != nil {
		return VerifiedPrincipal{}, fmt.Errorf("%w: invalid principal", ErrUnknownPrincipal)
	}
	if _, parseErr := leaf.ParseTenantID(string(principal.TenantID)); parseErr != nil {
		return VerifiedPrincipal{}, fmt.Errorf("%w: invalid tenant", ErrUnknownPrincipal)
	}
	if principal.ThreadID != "" && !canonicalIdentity(principal.ThreadID) {
		return VerifiedPrincipal{}, fmt.Errorf("%w: invalid thread", ErrUnknownPrincipal)
	}
	return principal, nil
}

func (g *Gateway) refuse(env schemas.IngressEnvelope, reason string) {
	g.logger.Warn(EventIngressRefused, fieldAdapterID, logIdentity(env.AdapterID),
		fieldExternalEventID, logIdentity(env.ExternalEventID), fieldReason, reason)
}

// logIdentity returns a canonical identity for a log record, or a bounded placeholder.
func logIdentity(raw string) string {
	if canonicalIdentity(raw) {
		return raw
	}
	return invalidIdentityPlaceholder
}

func validateEnvelope(env schemas.IngressEnvelope) error {
	if env.Trust != leaf.ContentTrustUntrusted {
		return fmt.Errorf("%w: claimed trust is not untrusted", ErrInvalidEnvelope)
	}
	for _, field := range []string{env.AdapterID, env.ExternalEventID, env.RouteID} {
		if !canonicalIdentity(field) {
			return fmt.Errorf("%w: invalid identity field", ErrInvalidEnvelope)
		}
	}
	if env.ThreadID != "" && !canonicalIdentity(env.ThreadID) {
		return fmt.Errorf("%w: invalid thread", ErrInvalidEnvelope)
	}
	if env.SenderClaim != "" && !canonicalIdentity(env.SenderClaim) {
		return fmt.Errorf("%w: invalid sender claim", ErrInvalidEnvelope)
	}
	if !utf8.ValidString(env.Text) || strings.TrimSpace(env.Text) == "" ||
		len(env.Text) > schemas.MaxDocumentBytes {
		return fmt.Errorf("%w: invalid text", ErrInvalidEnvelope)
	}
	return nil
}

func canonicalIdentity(raw string) bool {
	if raw == "" || len(raw) > maxIdentityLength || strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// OperatorResolver resolves the Solo phone-bridge operator binding. A disabled or
// incomplete binding, or a route other than the configured operator chat, fails closed.
type OperatorResolver struct {
	cfg schemas.PhoneBridgeConfig
}

// NewOperatorResolver builds the resolver for one phone-bridge operator binding.
func NewOperatorResolver(cfg schemas.PhoneBridgeConfig) *OperatorResolver {
	return &OperatorResolver{cfg: cfg}
}

// ResolvePrincipal returns the bound operator identity for the operator chat route.
// The Solo binding is chat-route only: it binds no thread and serves no other adapter.
func (r *OperatorResolver) ResolvePrincipal(
	_ context.Context, adapterID, routeID string,
) (VerifiedPrincipal, error) {
	if adapterID != phoneBridgeAdapterID || !r.cfg.Enabled || r.cfg.OperatorChatID == "" ||
		routeID != r.cfg.OperatorChatID {
		return VerifiedPrincipal{}, ErrUnknownPrincipal
	}
	principal, err := leaf.ParseSubjectID(r.cfg.PrincipalID)
	if err != nil {
		return VerifiedPrincipal{}, fmt.Errorf("%w: invalid bound principal", ErrUnknownPrincipal)
	}
	tenant, err := leaf.ParseTenantID(r.cfg.TenantID)
	if err != nil {
		return VerifiedPrincipal{}, fmt.Errorf("%w: invalid bound tenant", ErrUnknownPrincipal)
	}
	return VerifiedPrincipal{PrincipalID: principal, TenantID: tenant}, nil
}

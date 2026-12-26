package egress

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync/atomic"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// MaxResponseHeaderBytes bounds HTTP response headers read on an outbound connection.
	MaxResponseHeaderBytes = 64 << 10

	loopbackScheme         = "http"
	publicScheme           = "https"
	loopbackHost           = "127.0.0.1"
	compatibleEndpointPath = "/v1/chat/completions"
	contentEncodingHeader  = "Content-Encoding"
	identityEncoding       = "identity"
	jsonMediaType          = "application/json"
	bearerPrefix           = "Bearer "
	retryAfterHeader       = "Retry-After"

	recordCredentialLookup = "credential.lookup" //nolint:gosec // Structured slog record name.
	recordEgressRequest    = "egress.request"
	recordEgressRefused    = "egress.refused"
	fieldAttemptID         = "attempt_id"
	fieldTraceID           = "trace_id"
	fieldOrdinal           = "ordinal"
	fieldDestinationID     = "destination_id"
	fieldOrigin            = "origin"
	fieldProviderID        = "provider_id"
	fieldModel             = "model"
	fieldName              = "name"
	fieldSource            = "source"
	fieldOutcome           = "outcome"
	fieldReason            = "reason"

	lookupOutcomeOK          = "ok"
	lookupOutcomeMissing     = "missing"
	lookupOutcomeUnavailable = "unavailable"
	lookupOutcomeCancelled   = "cancelled"
)

// ErrInvalidSenderOptions reports missing dependencies in SenderOptions.
var ErrInvalidSenderOptions = errors.New("invalid_egress_sender_options")

// errUnexpectedDialTarget rejects any dial attempt outside the single approved authority.
var errUnexpectedDialTarget = errors.New("unexpected_dial_target")

// SenderOptions configures a platform HTTP sender.
type SenderOptions struct {
	Credentials credential.Source
	Logger      *slog.Logger
	LookupNetIP func(ctx context.Context, network, host string) ([]netip.Addr, error)
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
	RootCAs     *x509.CertPool
}

// Sender executes broker-authorized HTTP requests with single-use connections.
type Sender struct {
	credentials credential.Source
	logger      *slog.Logger
	lookupNetIP func(ctx context.Context, network, host string) ([]netip.Addr, error)
	dialContext func(ctx context.Context, network, address string) (net.Conn, error)
	rootCAs     *x509.CertPool
}

// NewSender constructs a Sender bound to a credential source.
func NewSender(opts SenderOptions) (*Sender, error) {
	if opts.Credentials == nil {
		return nil, ErrInvalidSenderOptions
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	lookupNetIP := opts.LookupNetIP
	if lookupNetIP == nil {
		lookupNetIP = new(net.Resolver).LookupNetIP
	}
	dialContext := opts.DialContext
	if dialContext == nil {
		dialContext = new(net.Dialer).DialContext
	}
	var rootCAs *x509.CertPool
	if opts.RootCAs != nil {
		rootCAs = opts.RootCAs.Clone()
	}
	return &Sender{
		credentials: opts.Credentials, logger: logger, lookupNetIP: lookupNetIP,
		dialContext: dialContext, rootCAs: rootCAs,
	}, nil
}

// Send validates permit, resolves the credential, and performs one single-use HTTP request.
func (s *Sender) Send(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
	return sendWithCredential(ctx, s, permit,
		func(origin leaf.EgressOrigin, body, secretBytes []byte) (daemon.ProviderHTTPResult, error) {
			return sendOnce(ctx, s, permit, origin, body, secretBytes,
				func(route l0.CompatibleRoute, resp *http.Response) (daemon.ProviderHTTPResult, error) {
					return s.handleHTTPResponse(permit, route, resp, secretBytes)
				})
		})
}

// SendRound validates a tool-round permit, resolves the credential, and sends one HTTP request.
func (s *Sender) SendRound(
	ctx context.Context, permit broker.EgressPermit,
) (daemon.ProviderRoundHTTPResult, error) {
	return sendWithCredential(ctx, s, permit,
		func(origin leaf.EgressOrigin, body, secretBytes []byte) (daemon.ProviderRoundHTTPResult, error) {
			return sendOnce(ctx, s, permit, origin, body, secretBytes,
				func(route l0.CompatibleRoute, resp *http.Response) (daemon.ProviderRoundHTTPResult, error) {
					return s.handleRoundHTTPResponse(permit, route, resp, secretBytes)
				})
		})
}

func sendWithCredential[T any](
	ctx context.Context, s *Sender, permit broker.EgressPermit,
	send func(origin leaf.EgressOrigin, body, secretBytes []byte) (T, error),
) (T, error) {
	var zero T
	origin, body, preErr := validateHTTPPermit(permit)
	if preErr != nil {
		s.logRefused(permit, preErr.Reason)
		return zero, preErr
	}
	if ctx.Err() != nil {
		return zero, preSendPolicyError(leaf.ProviderCancelled)
	}
	if !permit.ClaimSend() {
		s.logRefused(permit, leaf.ProviderScopeDenied)
		return zero, preSendPolicyError(leaf.ProviderScopeDenied)
	}
	lookupRes, credErr := s.lookupCredential(ctx, permit)
	if credErr != nil {
		s.logRefused(permit, credErr.Reason)
		return zero, credErr
	}
	if ctx.Err() != nil {
		return zero, preSendPolicyError(leaf.ProviderCancelled)
	}
	var out T
	var sendErr error
	withErr := lookupRes.Secret.WithBytes(func(secretBytes []byte) error {
		out, sendErr = send(origin, body, secretBytes)
		return nil
	})
	if withErr != nil {
		err := preSendPolicyError(leaf.ProviderCredentialUnavailable)
		s.logRefused(permit, err.Reason)
		return zero, err
	}
	return out, sendErr
}

func validateHTTPPermit(
	permit broker.EgressPermit,
) (leaf.EgressOrigin, []byte, *daemon.ProviderSendError) {
	if !permit.Valid() {
		return leaf.EgressOrigin{}, nil, preSendPolicyError(leaf.ProviderScopeDenied)
	}
	route := permit.Route()
	parsedOrigin, err := leaf.ParseCanonicalEgressOrigin(route.Origin)
	if err != nil || !transportOriginAllowed(route.Profile, parsedOrigin) {
		return leaf.EgressOrigin{}, nil, preSendPolicyError(leaf.ProviderAddressNotAllowed)
	}
	if route.Endpoint != parsedOrigin.Origin+compatibleEndpointPath ||
		permit.Origin() != parsedOrigin.Origin ||
		permit.CredentialRef() != l0.CompatibleCredentialEnv(route.Profile) || !matchesPinnedTransportRoute(route) {
		return leaf.EgressOrigin{}, nil, preSendPolicyError(leaf.ProviderProfileMismatch)
	}
	return parsedOrigin, permit.Body(), nil
}

func transportOriginAllowed(profile schemas.CompatibleChatProfile, origin leaf.EgressOrigin) bool {
	if profile == schemas.CompatibleProfileLocalTest {
		return origin.Scheme == loopbackScheme && origin.Host == loopbackHost
	}
	return origin.Scheme == publicScheme && origin.Port == origin.DefaultPort()
}

func matchesPinnedTransportRoute(route l0.CompatibleRoute) bool {
	if route.Profile == schemas.CompatibleProfileLocalTest {
		return true
	}
	pinned, err := l0.ResolveCompatibleRoute(&schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat),
		Compatible: &schemas.CompatibleChatOverride{
			Profile: schemas.Set(route.Profile),
			Model:   schemas.Set(route.Model),
		},
	})
	return err == nil && pinned.Endpoint == route.Endpoint && pinned.Model == route.Model &&
		pinned.ProviderID == route.ProviderID
}

func (s *Sender) lookupCredential(
	ctx context.Context, permit broker.EgressPermit,
) (credential.LookupResult, *daemon.ProviderSendError) {
	res, err := s.credentials.Lookup(ctx, permit.CredentialRef())
	if err == nil {
		s.logCredentialLookup(ctx, permit, res.Source, lookupOutcomeOK, slog.LevelInfo)
		return res, nil
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		s.logCredentialLookup(ctx, permit, res.Source, lookupOutcomeCancelled, slog.LevelWarn)
		return credential.LookupResult{}, preSendPolicyError(leaf.ProviderCancelled)
	}
	if errors.Is(err, credential.ErrNotFound) {
		s.logCredentialLookup(ctx, permit, res.Source, lookupOutcomeMissing, slog.LevelWarn)
		return credential.LookupResult{}, preSendPolicyError(leaf.ProviderCredentialMissing)
	}
	s.logCredentialLookup(ctx, permit, res.Source, lookupOutcomeUnavailable, slog.LevelWarn)
	return credential.LookupResult{}, preSendPolicyError(leaf.ProviderCredentialUnavailable)
}

func preSendPolicyError(reason leaf.ProviderReason) *daemon.ProviderSendError {
	return &daemon.ProviderSendError{Reason: reason, Stage: daemon.ProviderSendStagePolicy}
}

func postWriteError(reason leaf.ProviderReason, code int) *daemon.ProviderSendError {
	return &daemon.ProviderSendError{
		Reason:            reason,
		StatusCode:        code,
		Stage:             daemon.ProviderSendStagePostWrite,
		WriteMayHaveBegun: true,
	}
}

func sendOnce[T any](
	ctx context.Context,
	s *Sender,
	permit broker.EgressPermit,
	origin leaf.EgressOrigin,
	body, secretBytes []byte,
	handle func(l0.CompatibleRoute, *http.Response) (T, error),
) (T, error) {
	var zero T
	dialAddr, ok := s.checkedDialAddress(ctx, origin)
	if !ok {
		return zero, s.refuseConnection(
			ctx, permit, leaf.ProviderAddressNotAllowed, daemon.ProviderSendStagePolicy,
		)
	}
	var dialFailed atomic.Bool
	transport := s.newPinnedHTTP1Transport(origin, dialAddr, &dialFailed)
	cc, err := transport.NewClientConn(ctx, origin.Scheme, origin.HostPort())
	if err != nil {
		if dialFailed.Load() {
			return zero, s.refuseDial(ctx, permit)
		}
		reason := leaf.ProviderErrorReason
		if _, certFailure := errors.AsType[*tls.CertificateVerificationError](err); certFailure ||
			errors.Is(err, errUnexpectedDialTarget) {
			reason = leaf.ProviderAddressNotAllowed
		}
		return zero, s.refuseConnection(ctx, permit, reason, daemon.ProviderSendStagePolicy)
	}
	defer func() { _ = cc.Close() }()
	if ctx.Err() != nil {
		return zero, preSendPolicyError(leaf.ProviderCancelled)
	}
	route := permit.Route()
	req, err := buildAuthorizedPOST(ctx, route.Endpoint, origin, body, secretBytes)
	if err != nil {
		s.logRefused(permit, leaf.ProviderProfileMismatch)
		return zero, preSendPolicyError(leaf.ProviderProfileMismatch)
	}
	s.logger.Info(
		recordEgressRequest,
		fieldAttemptID, permit.AttemptID(),
		fieldTraceID, permit.TraceID(),
		fieldOrdinal, permit.Ordinal(),
		fieldDestinationID, permit.DestinationID(),
		fieldOrigin, permit.Origin(),
		fieldProviderID, route.ProviderID,
		fieldModel, route.Model,
	)
	resp, err := cc.RoundTrip(req)
	if err != nil {
		s.logRefused(permit, leaf.ProviderOutcomeUnknown)
		return zero, postWriteError(leaf.ProviderOutcomeUnknown, 0)
	}
	defer func() { _ = resp.Body.Close() }()
	return handle(route, resp)
}

func (s *Sender) checkedDialAddress(ctx context.Context, origin leaf.EgressOrigin) (string, bool) {
	if origin.Scheme == loopbackScheme {
		return origin.HostPort(), true
	}
	answers, err := s.lookupNetIP(ctx, "ip", origin.Host)
	if err != nil {
		return "", false
	}
	ip, ok := selectPublicAddress(answers)
	if !ok {
		return "", false
	}
	return net.JoinHostPort(ip.String(), strconv.FormatUint(uint64(origin.Port), 10)), true
}

func (s *Sender) refuseConnection(
	ctx context.Context, permit broker.EgressPermit, reason leaf.ProviderReason, stage daemon.ProviderSendStage,
) *daemon.ProviderSendError {
	if ctx.Err() != nil {
		reason = leaf.ProviderCancelled
	}
	s.logRefused(permit, reason)
	return &daemon.ProviderSendError{Reason: reason, Stage: stage}
}

func (s *Sender) refuseDial(
	ctx context.Context, permit broker.EgressPermit,
) *daemon.ProviderSendError {
	reason := leaf.ProviderErrorReason
	if errors.Is(ctx.Err(), context.Canceled) {
		reason = leaf.ProviderCancelled
	}
	s.logRefused(permit, reason)
	return &daemon.ProviderSendError{
		Reason: reason,
		Stage:  daemon.ProviderSendStageDial,
	}
}

func (s *Sender) newPinnedHTTP1Transport(
	origin leaf.EgressOrigin, dialAddr string, dialFailed *atomic.Bool,
) *http.Transport {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	authority := origin.HostPort()
	var dialed atomic.Bool
	return &http.Transport{
		Proxy:                  nil,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		ForceAttemptHTTP2:      false,
		Protocols:              &protocols,
		MaxResponseHeaderBytes: MaxResponseHeaderBytes,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: origin.Host,
			RootCAs:    s.rootCAs,
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != authority || !dialed.CompareAndSwap(false, true) {
				return nil, errUnexpectedDialTarget
			}
			conn, err := s.dialContext(ctx, network, dialAddr)
			if err != nil {
				dialFailed.Store(true)
				return nil, err
			}
			return conn, nil
		},
	}
}

func buildAuthorizedPOST(
	ctx context.Context, endpoint string, origin leaf.EgressOrigin, body, secretBytes []byte,
) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(body))
	req.GetBody = nil
	req.Close = true
	req.Host = origin.AuthorityHost()
	if origin.Port != origin.DefaultPort() {
		req.Host = origin.HostPort()
	}
	req.Header.Set("Content-Type", jsonMediaType)
	req.Header.Set("Accept", jsonMediaType)
	req.Header.Set("Accept-Encoding", identityEncoding)
	req.Header.Set("Authorization", bearerPrefix+string(secretBytes))
	return req, nil
}

func (s *Sender) logCredentialLookup(
	ctx context.Context, permit broker.EgressPermit, source credential.SourceKind, outcome string, level slog.Level,
) {
	s.logger.Log(
		ctx,
		level,
		recordCredentialLookup,
		fieldAttemptID, permit.AttemptID(),
		fieldTraceID, permit.TraceID(),
		fieldName, permit.CredentialRef(),
		fieldSource, string(source),
		fieldOutcome, outcome,
	)
}

func (s *Sender) logRefused(permit broker.EgressPermit, reason leaf.ProviderReason) {
	s.logger.Warn(
		recordEgressRefused,
		fieldAttemptID, permit.AttemptID(),
		fieldTraceID, permit.TraceID(),
		fieldOrdinal, permit.Ordinal(),
		fieldDestinationID, permit.DestinationID(),
		fieldReason, string(reason),
	)
}

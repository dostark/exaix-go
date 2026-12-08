package egress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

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

// AddressResolver resolves the IP answers for one approved provider hostname.
type AddressResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// SenderOptions configures a platform HTTP sender.
type SenderOptions struct {
	Credentials credential.Source
	Logger      *slog.Logger
	Resolver    AddressResolver
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
	RootCAs     *x509.CertPool
}

// Sender executes broker-authorized HTTP requests with single-use connections.
type Sender struct {
	credentials credential.Source
	logger      *slog.Logger
	resolver    AddressResolver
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
	if opts.Resolver == nil {
		opts.Resolver = new(net.Resolver)
	}
	if opts.DialContext == nil {
		opts.DialContext = new(net.Dialer).DialContext
	}
	if opts.RootCAs != nil {
		opts.RootCAs = opts.RootCAs.Clone()
	}
	return &Sender{
		credentials: opts.Credentials, logger: logger, resolver: opts.Resolver,
		dialContext: opts.DialContext, rootCAs: opts.RootCAs,
	}, nil
}

// Send validates permit, resolves the credential, and performs one single-use HTTP request.
func (s *Sender) Send(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
	origin, body, preErr := validateHTTPPermit(permit)
	if preErr != nil {
		s.logRefused(permit, preErr.Reason)
		return daemon.ProviderHTTPResult{}, preErr
	}
	if ctx.Err() != nil {
		return daemon.ProviderHTTPResult{}, preSendPolicyError(leaf.ProviderCancelled)
	}
	if !permit.ClaimSend() {
		s.logRefused(permit, leaf.ProviderScopeDenied)
		return daemon.ProviderHTTPResult{}, preSendPolicyError(leaf.ProviderScopeDenied)
	}
	lookupRes, credErr := s.lookupCredential(ctx, permit)
	if credErr != nil {
		s.logRefused(permit, credErr.Reason)
		return daemon.ProviderHTTPResult{}, credErr
	}
	if ctx.Err() != nil {
		return daemon.ProviderHTTPResult{}, preSendPolicyError(leaf.ProviderCancelled)
	}

	var out daemon.ProviderHTTPResult
	var sendErr error
	withErr := lookupRes.Secret.WithBytes(func(secretBytes []byte) error {
		out, sendErr = s.sendOnceWithSecret(ctx, permit, origin, body, secretBytes)
		return nil
	})
	if withErr != nil {
		err := preSendPolicyError(leaf.ProviderCredentialUnavailable)
		s.logRefused(permit, err.Reason)
		return daemon.ProviderHTTPResult{}, err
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
	body := permit.Body()
	sum := sha256.Sum256(body)
	if leaf.Digest(hex.EncodeToString(sum[:])) != permit.BodySHA256() {
		return leaf.EgressOrigin{}, nil, preSendPolicyError(leaf.ProviderScopeDenied)
	}
	return parsedOrigin, body, nil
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

func (s *Sender) sendOnceWithSecret(
	ctx context.Context,
	permit broker.EgressPermit,
	origin leaf.EgressOrigin,
	body, secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	dialAddr, ok := s.checkedDialAddress(ctx, origin)
	if !ok {
		return s.refuseConnection(ctx, permit, leaf.ProviderAddressNotAllowed, daemon.ProviderSendStagePolicy)
	}
	var dialFailed atomic.Bool
	transport := s.newPinnedHTTP1Transport(origin, dialAddr, &dialFailed)
	cc, err := transport.NewClientConn(ctx, origin.Scheme, origin.HostPort())
	if err != nil {
		if dialFailed.Load() {
			return s.refuseDial(ctx, permit)
		}
		reason := leaf.ProviderErrorReason
		if _, certFailure := errors.AsType[*tls.CertificateVerificationError](err); certFailure ||
			errors.Is(err, errUnexpectedDialTarget) {
			reason = leaf.ProviderAddressNotAllowed
		}
		return s.refuseConnection(ctx, permit, reason, daemon.ProviderSendStagePolicy)
	}
	defer func() { _ = cc.Close() }()

	if ctx.Err() != nil {
		return daemon.ProviderHTTPResult{}, preSendPolicyError(leaf.ProviderCancelled)
	}
	route := permit.Route()
	req, err := buildAuthorizedPOST(ctx, route.Endpoint, origin, body, secretBytes)
	if err != nil {
		s.logRefused(permit, leaf.ProviderProfileMismatch)
		return daemon.ProviderHTTPResult{}, preSendPolicyError(leaf.ProviderProfileMismatch)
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
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderOutcomeUnknown, 0)
	}
	defer func() { _ = resp.Body.Close() }()

	return s.handleHTTPResponse(permit, route, resp, secretBytes)
}

func (s *Sender) checkedDialAddress(ctx context.Context, origin leaf.EgressOrigin) (string, bool) {
	if origin.Scheme == loopbackScheme {
		return origin.HostPort(), true
	}
	answers, err := s.resolver.LookupNetIP(ctx, "ip", origin.Host)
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
) (daemon.ProviderHTTPResult, error) {
	if ctx.Err() != nil {
		reason = leaf.ProviderCancelled
	}
	s.logRefused(permit, reason)
	return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: reason, Stage: stage}
}

func (s *Sender) refuseDial(
	ctx context.Context, permit broker.EgressPermit,
) (daemon.ProviderHTTPResult, error) {
	reason := leaf.ProviderErrorReason
	if errors.Is(ctx.Err(), context.Canceled) {
		reason = leaf.ProviderCancelled
	}
	s.logRefused(permit, reason)
	return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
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

func (s *Sender) handleHTTPResponse(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	code := resp.StatusCode
	if code >= http.StatusMultipleChoices && code < http.StatusBadRequest {
		s.logRefused(permit, leaf.ProviderRedirectRefused)
		return daemon.ProviderHTTPResult{
			StatusCode: code,
			Stage:      daemon.ProviderSendStagePostWrite,
		}, postWriteError(leaf.ProviderRedirectRefused, code)
	}
	if code < http.StatusOK || code >= http.StatusMultipleChoices {
		retryAfter := parseRetryAfterDelta(resp.Header.Values(retryAfterHeader))
		return daemon.ProviderHTTPResult{
			StatusCode: code,
			RetryAfter: retryAfter,
			Stage:      daemon.ProviderSendStagePostWrite,
		}, nil
	}
	if !hasIdentityEncoding(resp.Header.Values(contentEncodingHeader)) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(route.MaxResponseBytes)+1))
	if err != nil {
		s.logRefused(permit, leaf.ProviderOutcomeUnknown)
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderOutcomeUnknown, code)
	}
	return s.parseAndScreenSuccess(permit, route, code, rawBody, secretBytes)
}

func (s *Sender) parseAndScreenSuccess(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	code int,
	rawBody, secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	if bytes.Contains(rawBody, secretBytes) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
	}
	if len(rawBody) > route.MaxResponseBytes {
		s.logRefused(permit, leaf.ProviderResponseTooLarge)
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderResponseTooLarge, code)
	}
	parsed, err := l0.ParseCompatibleChatResponse(rawBody, route)
	if err != nil {
		reason := leaf.ProviderResponseInvalid
		if errors.Is(err, l0.ErrCompatibleResponseTooLarge) {
			reason = leaf.ProviderResponseTooLarge
		}
		s.logRefused(permit, reason)
		return daemon.ProviderHTTPResult{}, postWriteError(reason, code)
	}
	if containsReflectedSecret(secretBytes, parsed.Model, parsed.Content, parsed.FinishReason) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
	}
	return daemon.ProviderHTTPResult{
		StatusCode: code,
		Result:     parsed,
		Stage:      daemon.ProviderSendStagePostWrite,
	}, nil
}

func containsReflectedSecret(secretBytes []byte, values ...string) bool {
	if len(secretBytes) == 0 {
		return false
	}
	for _, v := range values {
		if bytes.Contains([]byte(v), secretBytes) {
			return true
		}
	}
	return false
}

func hasIdentityEncoding(values []string) bool {
	return len(values) == 0 || (len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), identityEncoding))
}

func parseRetryAfterDelta(values []string) time.Duration {
	if len(values) != 1 {
		return 0
	}
	trimmed := strings.TrimSpace(values[0])
	if trimmed == "" {
		return 0
	}
	for i := range len(trimmed) {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0
		}
	}
	const maxSafeSeconds = int64(time.Hour / time.Second)
	seconds, err := strconv.ParseInt(trimmed, 10, 64)
	if errors.Is(err, strconv.ErrRange) {
		return time.Duration(maxSafeSeconds) * time.Second
	}
	if err != nil || seconds < 0 {
		return 0
	}
	if seconds > maxSafeSeconds {
		seconds = maxSafeSeconds
	}
	return time.Duration(seconds) * time.Second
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

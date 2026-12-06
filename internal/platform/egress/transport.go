package egress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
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
	loopbackHost           = "127.0.0.1"
	compatibleEndpointPath = "/v1/chat/completions"
	contentEncodingHeader  = "Content-Encoding"
	identityEncoding       = "identity"
	jsonMediaType          = "application/json"
	bearerPrefix           = "Bearer "
	retryAfterHeader       = "Retry-After"
	discardBodyLimit       = 4096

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
}

// Sender executes broker-authorized HTTP requests with single-use connections.
type Sender struct {
	credentials credential.Source
	logger      *slog.Logger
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
	return &Sender{credentials: opts.Credentials, logger: logger}, nil
}

// Send validates permit, resolves the credential, and performs one single-use HTTP request.
func (s *Sender) Send(ctx context.Context, permit broker.EgressPermit) (daemon.ProviderHTTPResult, error) {
	origin, body, preErr := s.validateLocalPermit(permit)
	if preErr != nil {
		s.logRefused(permit, preErr.Reason)
		return daemon.ProviderHTTPResult{}, preErr
	}
	if ctx.Err() != nil {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCancelled}
	}
	if !permit.ClaimSend() {
		s.logRefused(permit, leaf.ProviderScopeDenied)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderScopeDenied}
	}
	lookupRes, credErr := s.lookupCredential(ctx, permit)
	if credErr != nil {
		s.logRefused(permit, credErr.Reason)
		return daemon.ProviderHTTPResult{}, credErr
	}
	if ctx.Err() != nil {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCancelled}
	}

	var out daemon.ProviderHTTPResult
	var sendErr error
	withErr := lookupRes.Secret.WithBytes(func(secretBytes []byte) error {
		out, sendErr = s.sendOnceWithSecret(ctx, permit, origin, body, secretBytes)
		return nil
	})
	if withErr != nil {
		err := &daemon.ProviderSendError{Reason: leaf.ProviderCredentialUnavailable}
		s.logRefused(permit, err.Reason)
		return daemon.ProviderHTTPResult{}, err
	}
	return out, sendErr
}

func (s *Sender) validateLocalPermit(
	permit broker.EgressPermit,
) (leaf.EgressOrigin, []byte, *daemon.ProviderSendError) {
	if !permit.Valid() {
		return leaf.EgressOrigin{}, nil, &daemon.ProviderSendError{Reason: leaf.ProviderScopeDenied}
	}
	route := permit.Route()
	if route.Profile == schemas.CompatibleProfileSelfHosted {
		return leaf.EgressOrigin{}, nil, &daemon.ProviderSendError{Reason: leaf.ProviderProfileUnsupported}
	}
	if route.Profile != schemas.CompatibleProfileLocalTest {
		return leaf.EgressOrigin{}, nil, &daemon.ProviderSendError{Reason: leaf.ProviderAddressNotAllowed}
	}
	parsedOrigin, err := leaf.ParseCanonicalEgressOrigin(route.Origin)
	if err != nil || parsedOrigin.Scheme != loopbackScheme || parsedOrigin.IPv6 ||
		parsedOrigin.Host != loopbackHost {
		return leaf.EgressOrigin{}, nil, &daemon.ProviderSendError{Reason: leaf.ProviderAddressNotAllowed}
	}
	if route.Endpoint != parsedOrigin.Origin+compatibleEndpointPath ||
		permit.Origin() != parsedOrigin.Origin ||
		permit.CredentialRef() != credential.EnvCompatTestAPIKey {
		return leaf.EgressOrigin{}, nil, &daemon.ProviderSendError{Reason: leaf.ProviderProfileMismatch}
	}
	body := permit.Body()
	sum := sha256.Sum256(body)
	if leaf.Digest(hex.EncodeToString(sum[:])) != permit.BodySHA256() {
		return leaf.EgressOrigin{}, nil, &daemon.ProviderSendError{Reason: leaf.ProviderScopeDenied}
	}
	return parsedOrigin, body, nil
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
		return credential.LookupResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCancelled}
	}
	if errors.Is(err, credential.ErrNotFound) {
		s.logCredentialLookup(ctx, permit, res.Source, lookupOutcomeMissing, slog.LevelWarn)
		return credential.LookupResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCredentialMissing}
	}
	s.logCredentialLookup(ctx, permit, res.Source, lookupOutcomeUnavailable, slog.LevelWarn)
	return credential.LookupResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCredentialUnavailable}
}

func (s *Sender) sendOnceWithSecret(
	ctx context.Context,
	permit broker.EgressPermit,
	origin leaf.EgressOrigin,
	body, secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	dialAddr := net.JoinHostPort(loopbackHost, strconv.FormatUint(uint64(origin.Port), 10))
	transport := newPinnedHTTP1Transport(dialAddr)
	cc, err := transport.NewClientConn(ctx, loopbackScheme, dialAddr)
	if err != nil {
		reason := leaf.ProviderErrorReason
		if ctx.Err() != nil {
			reason = leaf.ProviderCancelled
		}
		s.logRefused(permit, reason)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: reason}
	}
	defer func() { _ = cc.Close() }()

	if ctx.Err() != nil {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderCancelled}
	}
	route := permit.Route()
	req, err := buildAuthorizedPOST(ctx, route.Endpoint, origin, body, secretBytes)
	if err != nil {
		s.logRefused(permit, leaf.ProviderProfileMismatch)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{Reason: leaf.ProviderProfileMismatch}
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
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderOutcomeUnknown,
			WriteMayHaveBegun: true,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	return s.handleHTTPResponse(permit, route, resp, secretBytes)
}

func newPinnedHTTP1Transport(approvedAddr string) *http.Transport {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	dialed := false
	return &http.Transport{
		Proxy:                  nil,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		ForceAttemptHTTP2:      false,
		Protocols:              &protocols,
		MaxResponseHeaderBytes: MaxResponseHeaderBytes,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if dialed || network != "tcp" || addr != approvedAddr {
				return nil, errUnexpectedDialTarget
			}
			dialed = true
			var dialer net.Dialer
			return dialer.DialContext(ctx, "tcp", approvedAddr)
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
		discardBounded(resp.Body)
		s.logRefused(permit, leaf.ProviderRedirectRefused)
		return daemon.ProviderHTTPResult{StatusCode: code}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderRedirectRefused,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
	}
	if code < http.StatusOK || code >= http.StatusMultipleChoices {
		discardBounded(resp.Body)
		retryAfter := parseRetryAfterDelta(resp.Header.Values(retryAfterHeader))
		return daemon.ProviderHTTPResult{StatusCode: code, RetryAfter: retryAfter}, nil
	}
	if enc := strings.TrimSpace(resp.Header.Get(contentEncodingHeader)); enc != "" &&
		!strings.EqualFold(enc, identityEncoding) {
		discardBounded(resp.Body)
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderResponseInvalid,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(route.MaxResponseBytes)+1))
	if err != nil {
		s.logRefused(permit, leaf.ProviderOutcomeUnknown)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderOutcomeUnknown,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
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
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderResponseInvalid,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
	}
	if len(rawBody) > route.MaxResponseBytes {
		s.logRefused(permit, leaf.ProviderResponseTooLarge)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderResponseTooLarge,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
	}
	parsed, err := l0.ParseCompatibleChatResponse(rawBody, route)
	if err != nil {
		reason := leaf.ProviderResponseInvalid
		if errors.Is(err, l0.ErrCompatibleResponseTooLarge) {
			reason = leaf.ProviderResponseTooLarge
		}
		s.logRefused(permit, reason)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            reason,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
	}
	if containsReflectedSecret(secretBytes, parsed.Model, parsed.Content, parsed.FinishReason) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason:            leaf.ProviderResponseInvalid,
			StatusCode:        code,
			WriteMayHaveBegun: true,
		}
	}
	return daemon.ProviderHTTPResult{StatusCode: code, Result: parsed}, nil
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

func discardBounded(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, discardBodyLimit))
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
	seconds, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || seconds < 0 {
		return 0
	}
	const maxSafeSeconds = int64(time.Hour / time.Second)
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

package egress

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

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

// errAddressRefused reports a failed lookup or an answer that is not a public address.
var errAddressRefused = errors.New("address_refused")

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

// CredentialAvailable reports whether the named credential resolves. It discards the secret.
func (s *Sender) CredentialAvailable(ctx context.Context, keyEnv string) bool {
	if ctx.Err() != nil {
		return false
	}
	res, err := s.credentials.Lookup(ctx, keyEnv)
	return err == nil && !res.Secret.IsZero()
}

// Send validates permit, resolves the credential, and performs one single-use HTTP request. The
// credential lookup is outside setupLimit.
func (s *Sender) Send(
	ctx context.Context, permit broker.EgressPermit, setupLimit time.Duration,
) (daemon.ProviderHTTPResult, error) {
	return sendWithCredential(ctx, s, permit,
		func(origin leaf.EgressOrigin, secretBytes []byte) (daemon.ProviderHTTPResult, error) {
			setupCtx, cancelSetup := context.WithTimeout(ctx, setupLimit)
			defer cancelSetup()
			return sendOnce(ctx, setupCtx, s, permit, origin, secretBytes,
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
		func(origin leaf.EgressOrigin, secretBytes []byte) (daemon.ProviderRoundHTTPResult, error) {
			return sendOnce(ctx, ctx, s, permit, origin, secretBytes,
				func(route l0.CompatibleRoute, resp *http.Response) (daemon.ProviderRoundHTTPResult, error) {
					return s.handleRoundHTTPResponse(permit, route, resp, secretBytes)
				})
		})
}

func sendWithCredential[T any](
	ctx context.Context, s *Sender, permit broker.EgressPermit,
	send func(origin leaf.EgressOrigin, secretBytes []byte) (T, error),
) (T, error) {
	var zero T
	origin, preErr := validateHTTPPermit(permit)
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
		out, sendErr = send(origin, secretBytes)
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
) (leaf.EgressOrigin, *daemon.ProviderSendError) {
	if !permit.Valid() {
		return leaf.EgressOrigin{}, preSendPolicyError(leaf.ProviderScopeDenied)
	}
	route := permit.Route()
	parsedOrigin, err := leaf.ParseCanonicalEgressOrigin(route.Origin)
	if err != nil {
		return leaf.EgressOrigin{}, preSendPolicyError(leaf.ProviderAddressNotAllowed)
	}
	if refusal := validatePermitRoute(route, parsedOrigin, permit.CredentialRef()); refusal != nil {
		return leaf.EgressOrigin{}, refusal
	}
	if permit.Origin() != parsedOrigin.Origin {
		return leaf.EgressOrigin{}, preSendPolicyError(leaf.ProviderProfileMismatch)
	}
	return parsedOrigin, nil
}

func validatePermitRoute(
	route l0.CompatibleRoute, parsedOrigin leaf.EgressOrigin, credentialRef string,
) *daemon.ProviderSendError {
	switch route.Kind {
	case l0.RouteKindCompatibleChat:
		if !transportOriginAllowed(route, parsedOrigin) {
			return preSendPolicyError(leaf.ProviderAddressNotAllowed)
		}
		if route.Endpoint != parsedOrigin.Origin+compatibleEndpointPath ||
			credentialRef != l0.CompatibleCredentialEnv(route.Profile) ||
			!matchesPinnedTransportRoute(route) {
			return preSendPolicyError(leaf.ProviderProfileMismatch)
		}
		return nil
	case l0.RouteKindOpenRouter:
		if !transportOriginAllowed(route, parsedOrigin) {
			return preSendPolicyError(leaf.ProviderAddressNotAllowed)
		}
		if credentialRef != route.KeyEnv || route.Origin != parsedOrigin.Origin ||
			route.Endpoint != parsedOrigin.Origin+l0.OpenRouterChatPath ||
			!matchesPinnedOpenRouterRoute(route) {
			return preSendPolicyError(leaf.ProviderProfileMismatch)
		}
		return nil
	default:
		return preSendPolicyError(leaf.ProviderProfileMismatch)
	}
}

func transportOriginAllowed(route l0.CompatibleRoute, origin leaf.EgressOrigin) bool {
	switch route.Kind {
	case l0.RouteKindOpenRouter:
		return origin.Scheme == publicScheme && origin.Port == origin.DefaultPort() &&
			origin.Origin == l0.OpenRouterOrigin
	case l0.RouteKindCompatibleChat:
		if route.Profile == schemas.CompatibleProfileLocalTest {
			return origin.Scheme == loopbackScheme && origin.Host == loopbackHost
		}
		return origin.Scheme == publicScheme && origin.Port == origin.DefaultPort()
	default:
		return false
	}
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

func matchesPinnedOpenRouterRoute(route l0.CompatibleRoute) bool {
	return route.Kind == l0.RouteKindOpenRouter &&
		route.Profile == schemas.CompatibleProfileOpenRouter &&
		route.Model != "" && route.ProviderID == "openrouter-"+route.Model &&
		route.Origin == l0.OpenRouterOrigin &&
		route.Endpoint == l0.OpenRouterOrigin+l0.OpenRouterChatPath &&
		validOpenRouterKeyEnv(route.KeyEnv) &&
		validOpenRouterSiteField(route.OpenRouterSiteName) &&
		validOpenRouterSiteField(route.OpenRouterSiteURL)
}

func validOpenRouterKeyEnv(value string) bool {
	if value == "" || value[0] < 'A' || value[0] > 'Z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		ch := value[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

func validOpenRouterSiteField(value string) bool {
	if value == "" || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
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

// sendOnce opens one connection under setupCtx and writes one request under ctx. No request byte is
// written before RoundTrip, and each failure of RoundTrip has an unknown outcome.
func sendOnce[T any](
	ctx, setupCtx context.Context,
	s *Sender,
	permit broker.EgressPermit,
	origin leaf.EgressOrigin,
	secretBytes []byte,
	handle func(l0.CompatibleRoute, *http.Response) (T, error),
) (T, error) {
	var zero T
	cc, err := s.connect(setupCtx, origin)
	if err != nil {
		return zero, s.refuseSetup(ctx, permit, err)
	}
	defer func() { _ = cc.Close() }()
	if ctx.Err() != nil {
		return zero, s.refuseSetup(ctx, permit, ctx.Err())
	}
	route := permit.Route()
	req, err := buildAuthorizedPOST(ctx, route, origin, permit.Body(), secretBytes)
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

type screenedHTTPResponse struct {
	code       int
	retryAfter time.Duration
	rawBody    []byte
	errorBody  []byte
	bodyRead   bool
	refusal    leaf.ProviderReason
}

func (s *Sender) readHTTPResponse(
	permit broker.EgressPermit, route l0.CompatibleRoute, resp *http.Response,
) screenedHTTPResponse {
	code := resp.StatusCode
	if code >= http.StatusMultipleChoices && code < http.StatusBadRequest {
		s.logRefused(permit, leaf.ProviderRedirectRefused)
		return screenedHTTPResponse{code: code, refusal: leaf.ProviderRedirectRefused}
	}
	if code < http.StatusOK || code >= http.StatusMultipleChoices {
		response := screenedHTTPResponse{
			code: code, retryAfter: parseRetryAfterDelta(resp.Header.Values(retryAfterHeader)),
		}
		if route.Kind == l0.RouteKindOpenRouter {
			body, err := io.ReadAll(io.LimitReader(resp.Body, int64(l0.OpenRouterErrorBodyMaxBytes)))
			if err == nil {
				response.errorBody = body
			}
		}
		return response
	}
	if !hasIdentityEncoding(resp.Header.Values(contentEncodingHeader)) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return screenedHTTPResponse{code: code, refusal: leaf.ProviderResponseInvalid}
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(route.MaxResponseBytes)+1))
	if err != nil {
		s.logRefused(permit, leaf.ProviderOutcomeUnknown)
		return screenedHTTPResponse{code: code, refusal: leaf.ProviderOutcomeUnknown}
	}
	return screenedHTTPResponse{code: code, rawBody: rawBody, bodyRead: true}
}

func (s *Sender) handleRoundHTTPResponse(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
) (daemon.ProviderRoundHTTPResult, error) {
	response := s.readHTTPResponse(permit, route, resp)
	if response.refusal != "" {
		return daemon.ProviderRoundHTTPResult{}, postWriteError(response.refusal, response.code)
	}
	if !response.bodyRead {
		return daemon.ProviderRoundHTTPResult{
			StatusCode: response.code, RetryAfter: response.retryAfter,
			RawErrorBody: response.errorBody, Stage: daemon.ProviderSendStagePostWrite,
		}, nil
	}
	return s.parseAndScreenRoundSuccess(permit, route, response.code, response.rawBody, secretBytes)
}

func (s *Sender) parseAndScreenRoundSuccess(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	code int,
	rawBody, secretBytes []byte,
) (daemon.ProviderRoundHTTPResult, error) {
	if reason, failed := s.screenRawResponse(permit, rawBody, secretBytes, route.MaxResponseBytes); failed {
		return daemon.ProviderRoundHTTPResult{}, postWriteError(reason, code)
	}
	if route.Kind == l0.RouteKindOpenRouter {
		return s.parseAndScreenOpenRouterRound(permit, route, code, rawBody, secretBytes)
	}
	parsed, err := l0.ParseCompatibleChatToolRoundResponse(rawBody, route)
	if err != nil {
		reason := compatibleResponseReason(err)
		s.logRefused(permit, reason)
		return daemon.ProviderRoundHTTPResult{}, postWriteError(reason, code)
	}
	if containsReflectedSecretRound(secretBytes, parsed) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderRoundHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
	}
	return daemon.ProviderRoundHTTPResult{
		StatusCode: code, Result: parsed, Stage: daemon.ProviderSendStagePostWrite,
	}, nil
}

func (s *Sender) parseAndScreenOpenRouterRound(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	code int,
	rawBody, secretBytes []byte,
) (daemon.ProviderRoundHTTPResult, error) {
	decoded, reported, err := l0.DecodeOpenRouterResponse(rawBody, route.MaxResponseBytes, route.Model)
	if err != nil {
		reason := compatibleResponseReason(err)
		s.logRefused(permit, reason)
		return daemon.ProviderRoundHTTPResult{}, postWriteError(reason, code)
	}
	if containsReflectedSecretOpenRouter(secretBytes, decoded) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderRoundHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
	}
	var content *string
	if decoded.Content != "" {
		content = &decoded.Content
	}
	result := l0.CompatibleChatToolRoundResult{
		Model: decoded.Model, Content: content, FinishReason: decoded.FinishReason,
		ReasoningContent: decoded.ReasoningContent,
		ReasoningDetails: slices.Clone(decoded.ReasoningDetails),
		RawToolCalls:     slices.Clone(decoded.RawToolCalls),
		ToolCalls:        slices.Clone(decoded.ToolCalls),
		Usage:            decoded.Usage,
	}
	return daemon.ProviderRoundHTTPResult{
		StatusCode: code, Result: result, ReportedCost: reported, Stage: daemon.ProviderSendStagePostWrite,
	}, nil
}

func (s *Sender) screenRawResponse(
	permit broker.EgressPermit, rawBody, secretBytes []byte, maxBytes int,
) (leaf.ProviderReason, bool) {
	if bytes.Contains(rawBody, secretBytes) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return leaf.ProviderResponseInvalid, true
	}
	if len(rawBody) > maxBytes {
		s.logRefused(permit, leaf.ProviderResponseTooLarge)
		return leaf.ProviderResponseTooLarge, true
	}
	return "", false
}

func compatibleResponseReason(err error) leaf.ProviderReason {
	if errors.Is(err, l0.ErrCompatibleResponseTooLarge) {
		return leaf.ProviderResponseTooLarge
	}
	return leaf.ProviderResponseInvalid
}

func containsReflectedSecretRound(
	secretBytes []byte, result l0.CompatibleChatToolRoundResult,
) bool {
	if len(secretBytes) == 0 {
		return false
	}
	return roundScalarsContainSecret(secretBytes, result) ||
		roundJSONFieldsContainSecret(secretBytes, result) ||
		roundToolCallsContainSecret(secretBytes, result.ToolCalls)
}

func roundScalarsContainSecret(
	secretBytes []byte, result l0.CompatibleChatToolRoundResult,
) bool {
	if containsReflectedSecret(secretBytes, result.Model, result.FinishReason, result.Refusal) {
		return true
	}
	if result.Content != nil && containsReflectedSecret(secretBytes, *result.Content) {
		return true
	}
	return result.ReasoningContent != nil && containsReflectedSecret(secretBytes, *result.ReasoningContent)
}

func roundJSONFieldsContainSecret(
	secretBytes []byte, result l0.CompatibleChatToolRoundResult,
) bool {
	for _, detail := range result.ReasoningDetails {
		if containsReflectedSecretJSON(secretBytes, detail) {
			return true
		}
	}
	return containsReflectedSecretJSON(secretBytes, result.RawToolCalls)
}

func roundToolCallsContainSecret(secretBytes []byte, calls []l0.ProviderToolCall) bool {
	for _, call := range calls {
		if containsReflectedSecret(secretBytes, call.ID, call.Name) {
			return true
		}
		if containsReflectedSecretJSON(secretBytes, []byte(call.RawArguments)) {
			return true
		}
		encoded, err := json.Marshal(call.Input)
		if err == nil && containsReflectedSecretJSON(secretBytes, encoded) {
			return true
		}
	}
	return false
}

func containsReflectedSecretJSON(secretBytes, raw []byte) bool {
	if len(secretBytes) == 0 || len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return false
	}
	return decodedValueContainsSecret(secretBytes, value)
}

func decodedValueContainsSecret(secretBytes []byte, value any) bool {
	switch typed := value.(type) {
	case string:
		return bytes.Contains([]byte(typed), secretBytes)
	case []any:
		for _, item := range typed {
			if decodedValueContainsSecret(secretBytes, item) {
				return true
			}
		}
	case map[string]any:
		for key, item := range typed {
			if bytes.Contains([]byte(key), secretBytes) || decodedValueContainsSecret(secretBytes, item) {
				return true
			}
		}
	}
	return false
}

// connect resolves, dials and completes the TLS handshake of one connection. A later end of ctx does
// not close the connection.
func (s *Sender) connect(ctx context.Context, origin leaf.EgressOrigin) (*http.ClientConn, error) {
	dialAddr, err := s.checkedDialAddress(ctx, origin)
	if err != nil {
		return nil, err
	}
	return s.newPinnedHTTP1Transport(origin, dialAddr).NewClientConn(ctx, origin.Scheme, origin.HostPort())
}

func (s *Sender) checkedDialAddress(ctx context.Context, origin leaf.EgressOrigin) (string, error) {
	if origin.Scheme == loopbackScheme {
		return origin.HostPort(), nil
	}
	answers, err := s.resolver.LookupNetIP(ctx, "ip", origin.Host)
	if err != nil {
		if isTimeout(err) {
			return "", err
		}
		return "", errAddressRefused
	}
	ip, ok := selectPublicAddress(answers)
	if !ok {
		return "", errAddressRefused
	}
	return net.JoinHostPort(ip.String(), strconv.FormatUint(uint64(origin.Port), 10)), nil
}

// isTimeout reports a timeout of the context or of the resolver, which can end before the context.
func isTimeout(err error) bool {
	netErr, ok := errors.AsType[net.Error](err)
	return errors.Is(err, context.DeadlineExceeded) || (ok && netErr.Timeout())
}

// refuseSetup classifies a failure before the request write. The ctx parameter is the context of the
// send, so an expired setup limit is not a cancellation.
func (s *Sender) refuseSetup(
	ctx context.Context, permit broker.EgressPermit, setupErr error,
) *daemon.ProviderSendError {
	refusal := &daemon.ProviderSendError{
		Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
	}
	_, certFailure := errors.AsType[*tls.CertificateVerificationError](setupErr)
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		refusal = preSendPolicyError(leaf.ProviderCancelled)
	case certFailure, errors.Is(setupErr, errUnexpectedDialTarget), errors.Is(setupErr, errAddressRefused):
		refusal = preSendPolicyError(leaf.ProviderAddressNotAllowed)
	}
	s.logRefused(permit, refusal.Reason)
	return refusal
}

func (s *Sender) newPinnedHTTP1Transport(
	origin leaf.EgressOrigin, dialAddr string,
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
			return s.dialContext(ctx, network, dialAddr)
		},
	}
}

func buildAuthorizedPOST(
	ctx context.Context, route l0.CompatibleRoute, origin leaf.EgressOrigin, body, secretBytes []byte,
) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, route.Endpoint, bytes.NewReader(body))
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
	if route.Kind == l0.RouteKindOpenRouter {
		req.Header.Set("User-Agent", "")
		req.Header.Set(l0.OpenRouterHeaderReferer, route.OpenRouterSiteURL)
		req.Header.Set(l0.OpenRouterHeaderTitle, route.OpenRouterSiteName)
	}
	return req, nil
}

func (s *Sender) handleHTTPResponse(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	response := s.readHTTPResponse(permit, route, resp)
	if response.refusal != "" {
		return daemon.ProviderHTTPResult{}, postWriteError(response.refusal, response.code)
	}
	if !response.bodyRead {
		return daemon.ProviderHTTPResult{
			StatusCode:   response.code,
			RawErrorBody: response.errorBody,
			RetryAfter:   response.retryAfter,
			Stage:        daemon.ProviderSendStagePostWrite,
		}, nil
	}
	return s.parseAndScreenSuccess(permit, route, response.code, response.rawBody, secretBytes)
}

func (s *Sender) parseAndScreenSuccess(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	code int,
	rawBody, secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	if reason, failed := s.screenRawResponse(permit, rawBody, secretBytes, route.MaxResponseBytes); failed {
		return daemon.ProviderHTTPResult{}, postWriteError(reason, code)
	}
	if route.Kind == l0.RouteKindOpenRouter {
		return s.parseAndScreenOpenRouterSuccess(permit, route, code, rawBody, secretBytes)
	}
	parsed, err := l0.ParseCompatibleChatResponse(rawBody, route)
	if err != nil {
		reason := compatibleResponseReason(err)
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

func (s *Sender) parseAndScreenOpenRouterSuccess(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	code int,
	rawBody, secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	decoded, reported, err := l0.DecodeOpenRouterResponse(rawBody, route.MaxResponseBytes, route.Model)
	if err != nil {
		reason := compatibleResponseReason(err)
		s.logRefused(permit, reason)
		return daemon.ProviderHTTPResult{}, postWriteError(reason, code)
	}
	if containsReflectedSecretOpenRouter(secretBytes, decoded) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return daemon.ProviderHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
	}
	return daemon.ProviderHTTPResult{
		StatusCode: code,
		Result: l0.CompatibleChatResult{
			Model: decoded.Model, Content: decoded.Content, FinishReason: decoded.FinishReason,
			Usage: decoded.Usage,
		},
		ReportedCost: reported,
		Stage:        daemon.ProviderSendStagePostWrite,
	}, nil
}

func containsReflectedSecretOpenRouter(secretBytes []byte, result l0.OpenRouterResult) bool {
	if containsReflectedSecret(secretBytes, result.Model, result.Content, result.FinishReason,
		result.NativeFinishReason) {
		return true
	}
	if result.ReasoningContent != nil && containsReflectedSecret(secretBytes, *result.ReasoningContent) {
		return true
	}
	for _, detail := range result.ReasoningDetails {
		if containsReflectedSecretJSON(secretBytes, detail) {
			return true
		}
	}
	if containsReflectedSecretJSON(secretBytes, result.RawToolCalls) {
		return true
	}
	for _, call := range result.ToolCalls {
		if containsReflectedSecret(secretBytes, call.ID, call.Name) ||
			containsReflectedSecretJSON(secretBytes, []byte(call.RawArguments)) {
			return true
		}
		encoded, err := json.Marshal(call.Input)
		if err == nil && containsReflectedSecretJSON(secretBytes, encoded) {
			return true
		}
	}
	return false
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

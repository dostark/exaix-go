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

// SenderOptions configures a platform HTTP sender.
type SenderOptions struct {
	Credentials credential.Source
	Logger      *slog.Logger
	LookupNetIP func(ctx context.Context, network, host string) ([]netip.Addr, error)
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
	RootCAs     *x509.CertPool
	// AllowTelegramLoopbackTest admits a loopback Telegram fixture origin for
	// destination calls. It is an explicit test seam: production daemon wiring
	// leaves it false, so only the pinned production origin is admitted.
	AllowTelegramLoopbackTest bool
}

// Sender executes broker-authorized HTTP requests with single-use connections.
type Sender struct {
	credentials               credential.Source
	logger                    *slog.Logger
	lookupNetIP               func(ctx context.Context, network, host string) ([]netip.Addr, error)
	dialContext               func(ctx context.Context, network, address string) (net.Conn, error)
	rootCAs                   *x509.CertPool
	allowTelegramLoopbackTest bool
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
		allowTelegramLoopbackTest: opts.AllowTelegramLoopbackTest,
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

func (s *Sender) checkedDialAddress(ctx context.Context, origin leaf.EgressOrigin) (string, error) {
	if origin.Scheme == loopbackScheme {
		return origin.HostPort(), nil
	}
	answers, err := s.lookupNetIP(ctx, "ip", origin.Host)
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

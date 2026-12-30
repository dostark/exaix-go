package egress

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// ProxySocketName is the per-attempt Unix socket file name inside the 0711 IPC directory.
	ProxySocketName = "proxy.sock"

	// ProxyAttemptTokenHeader names the optional dedicated header carrying the per-attempt token.
	ProxyAttemptTokenHeader = "X-Exaix-Attempt-Token" //nolint:gosec // Header name, not a credential.

	defaultProxyMaxRequestBytes  int64 = 8 << 20
	defaultProxyMaxResponseBytes int64 = 16 << 20
	defaultProxyMaxInFlight            = 64
	defaultProxySetupTimeout           = 15 * time.Second
	proxyReadHeaderTimeout             = 10 * time.Second
	proxyShutdownTimeout               = 5 * time.Second

	headerAuthorization      = "Authorization"
	headerAPIKey             = "X-Api-Key" //nolint:gosec // HTTP header name, not a credential.
	headerProxyAuthorization = "Proxy-Authorization"
	headerAcceptEncoding     = "Accept-Encoding"
	headerContentType        = "Content-Type"
	sseMediaType             = "text/event-stream"

	proxyReasonUnauthorized    = "proxy_unauthorized"
	proxyReasonLocalOnlyTaint  = "local_only_taint"
	proxyReasonSSRFDenied      = "ssrf_host_denied"
	proxyReasonDNSRefused      = "dns_address_refused"
	proxyReasonCredFailed      = "credential_unavailable" //nolint:gosec // Structured refusal reason code.
	proxyReasonRedirectDenied  = "redirect_refused"
	proxyReasonEncodingDenied  = "content_encoding_refused"
	proxyReasonBodyLeak        = "outbound_body_secret"
	proxyReasonRespLeak        = "response_body_secret"
	proxyReasonRespHeaderLeak  = "response_header_secret"
	proxyReasonLeakParked      = "attempt_leak_parked"
	proxyReasonSSEStreamFailed = "sse_stream_failed"
	proxyReasonBusy            = "proxy_concurrency_limit"
)

// ErrInvalidProxyConfig reports invalid or missing ProxyServerConfig fields.
var ErrInvalidProxyConfig = errors.New("invalid_proxy_server_config")

// ErrProxySocketUnsafe reports an unsafe IPC directory or pre-existing socket path.
var ErrProxySocketUnsafe = errors.New("proxy_socket_unsafe")

// ErrProxyUnsupportedPlatform reports that the UDS proxy server is only supported on Linux.
var ErrProxyUnsupportedPlatform = errors.New("proxy_unsupported_platform")

// ProxyServerConfig configures a per-attempt host-side HTTP/SSE proxy server bound to a Unix socket.
type ProxyServerConfig struct {
	AttemptID            string
	SocketDir            string
	UpstreamOrigin       string
	AllowLoopbackTest    bool
	CredentialRef        string
	CredentialHeader     string
	CredentialPrefix     string
	AttemptToken         string
	AllowedPeerUIDs      []uint32
	SensitivityTaint     schemas.HandoverTaint
	Logger               *slog.Logger
	OnLeakAbort          func(*SSESecretAbortError)
	MaxRequestBodyBytes  int64
	MaxResponseBodyBytes int64
	SetupTimeout         time.Duration
}

// ProxyServer terminates per-attempt container HTTP/SSE traffic on a Unix domain socket, pins
// upstream requests to the manifest origin, injects daemon-held credentials, and screens streaming
// responses for split-token secret leaks.
type ProxyServer struct {
	sender    *Sender
	cfg       ProxyServerConfig
	origin    leaf.EgressOrigin
	logger    *slog.Logger
	root      *os.Root
	path      string
	listener  net.Listener
	rawUnix   *net.UnixListener
	server    *http.Server
	inFlight  chan struct{}
	closeOnce sync.Once
	closeErr  error
	leakMu    sync.Mutex
	leakErr   *SSESecretAbortError
}

// NewProxyServer binds a per-attempt HTTP/SSE proxy server to proxy.sock inside cfg.SocketDir.
func NewProxyServer(sender *Sender, cfg ProxyServerConfig) (*ProxyServer, error) {
	origin, normalized, err := validateProxyConfig(sender, cfg)
	if err != nil {
		return nil, err
	}
	root, err := openProxySocketDir(normalized.SocketDir)
	if err != nil {
		return nil, err
	}
	sockPath := filepath.Join(normalized.SocketDir, ProxySocketName)
	unixLn, err := listenProxySocket(root, sockPath)
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	ps := &ProxyServer{
		sender:   sender,
		cfg:      normalized,
		origin:   origin,
		logger:   normalized.Logger,
		root:     root,
		path:     sockPath,
		rawUnix:  unixLn,
		listener: wrapPeerCredListener(unixLn, normalized.AllowedPeerUIDs),
		inFlight: make(chan struct{}, defaultProxyMaxInFlight),
	}
	ps.server = &http.Server{
		Handler:           http.HandlerFunc(ps.serveHTTP),
		ReadHeaderTimeout: proxyReadHeaderTimeout,
		MaxHeaderBytes:    MaxResponseHeaderBytes,
	}
	return ps, nil
}

// SocketPath returns the host path of the per-attempt Unix proxy socket.
func (p *ProxyServer) SocketPath() string {
	return p.path
}

// LeakAbortErr returns the recorded SSE or response secret-leak abort error, if any.
func (p *ProxyServer) LeakAbortErr() error {
	p.leakMu.Lock()
	defer p.leakMu.Unlock()
	if p.leakErr == nil {
		return nil
	}
	return p.leakErr
}

// Serve accepts proxy requests until ctx is canceled or Close is called.
func (p *ProxyServer) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), proxyShutdownTimeout)
		defer cancel()
		_ = p.server.Shutdown(shutdownCtx)
	})
	defer stop()
	err := p.server.Serve(p.listener)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
		return nil
	}
	return err
}

// Close shuts down the HTTP server and removes proxy.sock through the verified directory handle.
func (p *ProxyServer) Close() error {
	p.closeOnce.Do(func() {
		if err := p.server.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			p.closeErr = err
		}
		if err := p.root.Remove(ProxySocketName); err != nil && !errors.Is(err, fs.ErrNotExist) && p.closeErr == nil {
			p.closeErr = err
		}
		_ = p.root.Close()
	})
	return p.closeErr
}

func validateProxyConfig(sender *Sender, cfg ProxyServerConfig) (leaf.EgressOrigin, ProxyServerConfig, error) {
	if sender == nil || cfg.AttemptID == "" || cfg.SocketDir == "" || cfg.CredentialRef == "" ||
		strings.TrimSpace(cfg.AttemptToken) == "" {
		return leaf.EgressOrigin{}, ProxyServerConfig{}, ErrInvalidProxyConfig
	}
	origin, err := leaf.ParseCanonicalEgressOrigin(cfg.UpstreamOrigin)
	if err != nil {
		return leaf.EgressOrigin{}, ProxyServerConfig{}, ErrInvalidProxyConfig
	}
	if !proxyOriginAllowed(origin, cfg.AllowLoopbackTest) {
		return leaf.EgressOrigin{}, ProxyServerConfig{}, ErrInvalidProxyConfig
	}
	out := cfg
	if out.Logger == nil {
		out.Logger = sender.logger
	}
	if out.CredentialHeader == "" {
		out.CredentialHeader = headerAuthorization
		if out.CredentialPrefix == "" {
			out.CredentialPrefix = bearerPrefix
		}
	}
	if out.MaxRequestBodyBytes <= 0 {
		out.MaxRequestBodyBytes = defaultProxyMaxRequestBytes
	}
	if out.MaxResponseBodyBytes <= 0 {
		out.MaxResponseBodyBytes = defaultProxyMaxResponseBytes
	}
	if out.SetupTimeout <= 0 {
		out.SetupTimeout = defaultProxySetupTimeout
	}
	return origin, out, nil
}

func proxyOriginAllowed(origin leaf.EgressOrigin, allowLoopback bool) bool {
	if allowLoopback && origin.Scheme == loopbackScheme && origin.Host == loopbackHost {
		return true
	}
	return origin.Scheme == publicScheme && origin.Port == origin.DefaultPort()
}

func (p *ProxyServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if p.LeakAbortErr() != nil {
		p.refuseHTTP(w, http.StatusForbidden, proxyReasonLeakParked)
		return
	}
	select {
	case p.inFlight <- struct{}{}:
		defer func() { <-p.inFlight }()
	default:
		p.refuseHTTP(w, http.StatusServiceUnavailable, proxyReasonBusy)
		return
	}
	if r.Method == http.MethodConnect {
		p.refuseHTTP(w, http.StatusMethodNotAllowed, proxyReasonSSRFDenied)
		return
	}
	if !p.authorizedToken(r) {
		p.refuseHTTP(w, http.StatusUnauthorized, proxyReasonUnauthorized)
		return
	}
	if !p.taintAllowsEgress() {
		p.refuseHTTP(w, http.StatusForbidden, proxyReasonLocalOnlyTaint)
		return
	}
	if !p.requestHostAllowed(r) {
		p.refuseHTTP(w, http.StatusForbidden, proxyReasonSSRFDenied)
		return
	}
	reqBody, ok := p.readRequestBody(w, r)
	if !ok {
		return
	}
	p.forwardWithCredential(w, r, reqBody)
}

func (p *ProxyServer) authorizedToken(r *http.Request) bool {
	if p.cfg.AttemptToken == "" {
		return false
	}
	expected := []byte(p.cfg.AttemptToken)
	candidates := []string{
		r.Header.Get(ProxyAttemptTokenHeader),
		r.Header.Get(headerAPIKey),
		strings.TrimPrefix(r.Header.Get(headerAuthorization), bearerPrefix),
	}
	for _, candidate := range candidates {
		if candidate != "" && subtle.ConstantTimeCompare([]byte(candidate), expected) == 1 {
			return true
		}
	}
	return false
}

func (p *ProxyServer) taintAllowsEgress() bool {
	return p.cfg.SensitivityTaint == "" || p.cfg.SensitivityTaint == schemas.HandoverTaintNone
}

func (p *ProxyServer) requestHostAllowed(r *http.Request) bool {
	if r.URL.IsAbs() && !isAllowedProxyHost(r.URL.Host, p.origin) {
		return false
	}
	if r.Host != "" && !isAllowedProxyHost(r.Host, p.origin) {
		return false
	}
	return true
}

func isAllowedProxyHost(hostport string, origin leaf.EgressOrigin) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == loopbackHost || host == "localhost" || host == "::1" {
		return true
	}
	return host == strings.ToLower(origin.Host)
}

func (p *ProxyServer) readRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, p.cfg.MaxRequestBodyBytes+1))
	if err != nil {
		p.refuseHTTP(w, http.StatusBadRequest, proxyReasonSSRFDenied)
		return nil, false
	}
	if int64(len(body)) > p.cfg.MaxRequestBodyBytes {
		p.refuseHTTP(w, http.StatusRequestEntityTooLarge, proxyReasonSSRFDenied)
		return nil, false
	}
	return body, true
}

func (p *ProxyServer) forwardWithCredential(w http.ResponseWriter, r *http.Request, reqBody []byte) {
	ctx := r.Context()
	lookupRes, err := p.sender.credentials.Lookup(ctx, p.cfg.CredentialRef)
	if err != nil {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonCredFailed)
		return
	}
	withErr := lookupRes.Secret.WithBytes(func(secretBytes []byte) error {
		p.executePinnedUpstream(ctx, w, r, reqBody, secretBytes)
		return nil
	})
	if withErr != nil {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonCredFailed)
	}
}

func (p *ProxyServer) executePinnedUpstream(
	ctx context.Context, w http.ResponseWriter, r *http.Request, reqBody, secretBytes []byte,
) {
	if containsSecretInPayload(secretBytes, reqBody) {
		p.recordLeakAbort(proxyReasonBodyLeak)
		p.refuseHTTP(w, http.StatusForbidden, proxyReasonBodyLeak)
		return
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, p.cfg.SetupTimeout)
	defer cancelSetup()
	dialAddr, err := p.sender.checkedDialAddress(setupCtx, p.origin)
	if err != nil {
		p.refuseHTTP(w, http.StatusForbidden, proxyReasonDNSRefused)
		return
	}
	outReq, err := p.buildPinnedRequest(ctx, r, reqBody, secretBytes)
	if err != nil {
		p.refuseHTTP(w, http.StatusBadRequest, proxyReasonSSRFDenied)
		return
	}
	transport := p.sender.newPinnedHTTP1Transport(p.origin, dialAddr)
	cc, err := transport.NewClientConn(setupCtx, p.origin.Scheme, p.origin.HostPort())
	cancelSetup()
	if err != nil {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonDNSRefused)
		return
	}
	defer func() { _ = cc.Close() }()
	resp, err := cc.RoundTrip(outReq)
	if err != nil {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonDNSRefused)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	p.writeScreenedResponse(ctx, w, resp, secretBytes)
}

func (p *ProxyServer) buildPinnedRequest(
	ctx context.Context, in *http.Request, body, secretBytes []byte,
) (*http.Request, error) {
	target := &url.URL{
		Scheme:   p.origin.Scheme,
		Host:     p.origin.HostPort(),
		Path:     in.URL.Path,
		RawPath:  in.URL.RawPath,
		RawQuery: in.URL.RawQuery,
	}
	outReq, err := http.NewRequestWithContext(ctx, in.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	outReq.ContentLength = int64(len(body))
	outReq.GetBody = nil
	outReq.Close = true
	outReq.Host = p.origin.AuthorityHost()
	if p.origin.Port != p.origin.DefaultPort() {
		outReq.Host = p.origin.HostPort()
	}
	copySafeRequestHeaders(outReq.Header, in.Header)
	outReq.Header.Set(headerAcceptEncoding, identityEncoding)
	outReq.Header.Set(p.cfg.CredentialHeader, p.cfg.CredentialPrefix+string(secretBytes))
	return outReq, nil
}

func (p *ProxyServer) writeScreenedResponse(
	ctx context.Context, w http.ResponseWriter, resp *http.Response, secretBytes []byte,
) {
	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonRedirectDenied)
		return
	}
	if !hasIdentityEncoding(resp.Header.Values(contentEncodingHeader)) {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonEncodingDenied)
		return
	}
	if responseHeadersContainSecret(resp.Header, secretBytes) {
		p.recordLeakAbort(proxyReasonRespHeaderLeak)
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonRespHeaderLeak)
		return
	}
	if isSSEContentType(resp.Header.Get(headerContentType)) {
		copySafeResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		err := ScreenSSEStream(ctx, w, resp.Body, SSEScreenOptions{
			AttemptID: p.cfg.AttemptID,
			Secrets:   [][]byte{secretBytes},
			Logger:    p.logger,
		})
		if abortErr, ok := errors.AsType[*SSESecretAbortError](err); ok {
			p.storeLeakAbort(abortErr)
			panic(http.ErrAbortHandler)
		}
		if err != nil && ctx.Err() == nil {
			p.logger.Warn(
				recordEgressRefused,
				fieldAttemptID, p.cfg.AttemptID,
				fieldOrigin, p.origin.Origin,
				fieldReason, proxyReasonSSEStreamFailed,
			)
			panic(http.ErrAbortHandler)
		}
		return
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, p.cfg.MaxResponseBodyBytes+1))
	if err != nil || int64(len(raw)) > p.cfg.MaxResponseBodyBytes {
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonEncodingDenied)
		return
	}
	if containsSecretInPayload(secretBytes, raw) {
		p.recordLeakAbort(proxyReasonRespLeak)
		p.refuseHTTP(w, http.StatusBadGateway, proxyReasonRespLeak)
		return
	}
	copySafeResponseHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func (p *ProxyServer) recordLeakAbort(reason string) {
	p.logger.Error(
		EventSSESecretAborted,
		fieldAttemptID, p.cfg.AttemptID,
		fieldReason, reason,
	)
	p.storeLeakAbort(&SSESecretAbortError{AttemptID: p.cfg.AttemptID, Reason: reason})
}

func (p *ProxyServer) storeLeakAbort(abortErr *SSESecretAbortError) {
	p.leakMu.Lock()
	if p.leakErr == nil {
		p.leakErr = abortErr
	}
	p.leakMu.Unlock()
	if p.cfg.OnLeakAbort != nil {
		p.cfg.OnLeakAbort(abortErr)
	}
}

func (p *ProxyServer) refuseHTTP(w http.ResponseWriter, status int, reason string) {
	p.logger.Warn(
		recordEgressRefused,
		fieldAttemptID, p.cfg.AttemptID,
		fieldOrigin, p.origin.Origin,
		fieldReason, reason,
	)
	http.Error(w, reason, status)
}

func containsSecretInPayload(secretBytes, payload []byte) bool {
	if len(secretBytes) == 0 || len(payload) == 0 {
		return false
	}
	return bytes.Contains(payload, secretBytes) || containsReflectedSecretJSON(secretBytes, payload)
}

func responseHeadersContainSecret(headers http.Header, secretBytes []byte) bool {
	if len(secretBytes) == 0 {
		return false
	}
	for _, vals := range headers {
		for _, v := range vals {
			if containsSecretInPayload(secretBytes, []byte(v)) {
				return true
			}
		}
	}
	return false
}

func isSSEContentType(contentType string) bool {
	media, _, _ := strings.Cut(contentType, ";")
	return strings.EqualFold(strings.TrimSpace(media), sseMediaType)
}

func copySafeRequestHeaders(dst, src http.Header) {
	for k, vals := range src {
		if isStrippedRequestHeader(k) {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func copySafeResponseHeaders(dst, src http.Header) {
	for k, vals := range src {
		if isHopByHopHeader(k) || strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}

func isStrippedRequestHeader(name string) bool {
	if isHopByHopHeader(name) {
		return true
	}
	switch http.CanonicalHeaderKey(name) {
	case headerAuthorization, headerAPIKey, headerProxyAuthorization,
		ProxyAttemptTokenHeader, headerAcceptEncoding, "Host",
		"X-Forwarded-Host", "X-Forwarded-For", "Forwarded", "X-Original-Url":
		return true
	default:
		return false
	}
}

func isHopByHopHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Connection",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	default:
		return false
	}
}

package localapi

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrLocalAPIMisconfigured reports a server built from an incomplete config
// or a missing injected dependency.
var ErrLocalAPIMisconfigured = errors.New("localapi_misconfigured")

const (
	readHeaderTimeout    = 10 * time.Second
	shutdownTimeout      = 10 * time.Second
	fieldServeReason     = "reason"
	recordServeFailed    = "localapi.serve_failed"
	reasonServeFailed    = "serve_failed"
	reasonAlreadyStarted = "already_started"
)

// Server is the inbound-only Team TLS HTTP surface. It serves only when the
// operator enables it with a readable cert/key pair, and it shuts down with
// the daemon signal context.
type Server struct {
	cfg        schemas.LocalAPIConfig
	auth       Authenticator
	gateway    Gateway
	logger     *slog.Logger
	clock      Clock
	limiter    *rateLimiter
	handler    http.Handler
	httpServer *http.Server

	mu        sync.Mutex
	listener  net.Listener
	boundAddr string
	started   bool
	serveDone chan struct{}
}

// NewServer builds an enabled server, or returns nil with no error when the
// config stays disabled. A missing cert/key pair, an unparsable listen
// address, or a missing dependency refuses the build.
func NewServer(
	cfg schemas.LocalAPIConfig, auth Authenticator, gateway Gateway,
	logger *slog.Logger, clock Clock,
) (*Server, error) {
	if !cfg.Enabled {
		return nil, nil //nolint:nilnil // A disabled surface is a valid absent result.
	}
	if auth == nil || gateway == nil || logger == nil || clock == nil {
		return nil, fmt.Errorf("%w:missing_dependency", ErrLocalAPIMisconfigured)
	}
	if cfg.RequestsPerMinute < 1 {
		return nil, fmt.Errorf("%w:requests_per_minute", ErrLocalAPIMisconfigured)
	}
	if err := validateListen(cfg.Listen); err != nil {
		return nil, err
	}
	if cfg.CertPath == "" || cfg.KeyPath == "" {
		return nil, fmt.Errorf("%w:tls_pair_missing", ErrLocalAPIMisconfigured)
	}
	pair, err := tls.LoadX509KeyPair(cfg.CertPath, cfg.KeyPath)
	if err != nil {
		return nil, fmt.Errorf("%w:tls_pair_unreadable", ErrLocalAPIMisconfigured)
	}
	server := &Server{
		cfg: cfg, auth: auth, gateway: gateway, logger: logger, clock: clock,
		limiter: newRateLimiter(cfg.RequestsPerMinute, clock),
	}
	server.handler = server.routes()
	server.httpServer = &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.handler,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: readHeaderTimeout,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}
	return server, nil
}

func validateListen(listen string) error {
	_, portText, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("%w:listen_unparsable", ErrLocalAPIMisconfigured)
	}
	port, parseErr := strconv.Atoi(portText)
	if parseErr != nil || port < portMin || port > portMax {
		return fmt.Errorf("%w:listen_unparsable", ErrLocalAPIMisconfigured)
	}
	return nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+pathHealthz, s.handleHealthz)
	mux.HandleFunc("GET "+pathReadyz, s.handleReadyz)
	mux.HandleFunc("POST "+pathIngressEvents, s.handleIngressEvent)
	return mux
}

// Handler returns the routed handler. Production serves it only over TLS.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Addr returns the bound address after Start, or the configured listen value.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.boundAddr != "" {
		return s.boundAddr
	}
	return s.cfg.Listen
}

// Start binds the configured address over TLS and serves in the background.
// It returns the listen error at once, so an occupied port fails startup.
func (s *Server) Start(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w:missing_context", ErrLocalAPIMisconfigured)
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.cfg.Listen)
	if err != nil {
		return fmt.Errorf("%w:listen_failed", ErrLocalAPIMisconfigured)
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		_ = listener.Close()
		return fmt.Errorf("%w:%s", ErrLocalAPIMisconfigured, reasonAlreadyStarted)
	}
	s.started = true
	s.listener = listener
	s.boundAddr = listener.Addr().String()
	s.serveDone = make(chan struct{})
	serveDone := s.serveDone
	s.mu.Unlock()
	go s.serve(listener, serveDone)
	go func() {
		<-ctx.Done()
		parent := context.WithoutCancel(ctx)
		shutdownCtx, cancel := context.WithTimeout(parent, shutdownTimeout)
		defer cancel()
		_ = s.Shutdown(shutdownCtx)
	}()
	return nil
}

func (s *Server) serve(listener net.Listener, serveDone chan struct{}) {
	defer close(serveDone)
	err := s.httpServer.ServeTLS(listener, "", "")
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.logger.Error(recordServeFailed, fieldServeReason, reasonServeFailed)
	}
}

// Shutdown closes the TLS listener and drains in-flight handlers.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	started := s.started
	serveDone := s.serveDone
	s.mu.Unlock()
	if !started {
		return nil
	}
	err := s.httpServer.Shutdown(ctx)
	if err == nil && serveDone != nil {
		<-serveDone
	}
	return err
}

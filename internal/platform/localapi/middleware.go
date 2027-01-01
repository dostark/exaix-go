package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/ingress"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EventLocalAPIReplayRejected is the log record of one rejected replay timestamp.
const EventLocalAPIReplayRejected = "localapi.replay_rejected"

// LocalAPIAdapterID is the ingress adapter identity of this surface.
const LocalAPIAdapterID = "localapi"

const (
	pathHealthz       = "/healthz"
	pathReadyz        = "/readyz"
	pathIngressEvents = "/v1/ingress/events"
	headerTimestamp   = "X-Exaix-Timestamp"
	headerEventID     = "X-Exaix-Event-Id"
	headerRetryAfter  = "Retry-After"
	fieldClientID     = "client_id"
	fieldEventID      = "event_id"
	fieldReason       = "reason"
	reasonMissingTS   = "missing_timestamp"
	reasonMalformedTS = "malformed_timestamp"
	reasonOutsideTS   = "timestamp_outside_window"
	invalidEventID    = "[invalid-event-id]"
	maxBodyBytes      = 1 << 20
	maxEventIDBytes   = 512
	replayWindowSecs  = 300
	rateWindowSecs    = 60
	portMin           = 0
	portMax           = 65535
)

// Authenticator resolves one bearer token to its registered client row.
type Authenticator interface {
	AuthenticateRegisteredClient(
		ctx context.Context, token string,
	) (journalstore.RegisteredClient, bool, error)
}

// Gateway admits one verified ingress envelope.
type Gateway interface {
	Handle(ctx context.Context, env schemas.IngressEnvelope) (ingress.HandleResult, error)
}

// Clock supplies the current time to the replay and rate guards.
type Clock func() time.Time

type clientContextKey struct{}

// ClientResolver resolves the localapi adapter route from the authenticated
// client the bearer middleware placed on the request context. Body claims
// never reach this resolver, so identity comes only from the client row.
type ClientResolver struct{}

// NewClientResolver builds the verified-facts resolver for this surface.
func NewClientResolver() *ClientResolver {
	return &ClientResolver{}
}

// ResolvePrincipal returns the authenticated client identity for its own route.
func (ClientResolver) ResolvePrincipal(
	ctx context.Context, adapterID, routeID string,
) (ingress.VerifiedPrincipal, error) {
	if adapterID != LocalAPIAdapterID || routeID == "" {
		return ingress.VerifiedPrincipal{}, ingress.ErrUnknownPrincipal
	}
	client, ok := ctx.Value(clientContextKey{}).(journalstore.RegisteredClient)
	if !ok || client.ClientID != routeID || client.RevokedAt != nil {
		return ingress.VerifiedPrincipal{}, ingress.ErrUnknownPrincipal
	}
	return ingress.VerifiedPrincipal{
		PrincipalID: client.CanonicalPrincipal,
		TenantID:    client.TenantID,
	}, nil
}

type rateLimiter struct {
	mu     sync.Mutex
	limit  int
	window int64
	counts map[string]int
	clock  Clock
}

func newRateLimiter(limit int, clock Clock) *rateLimiter {
	return &rateLimiter{limit: limit, counts: map[string]int{}, clock: clock}
}

func (l *rateLimiter) allow(key string) (allowed bool, retryAfter int) {
	now := l.clock()
	window := now.Unix() / rateWindowSecs
	l.mu.Lock()
	defer l.mu.Unlock()
	if window != l.window {
		l.window = window
		l.counts = map[string]int{}
	}
	if l.counts[key] >= l.limit {
		return false, retryAfterSeconds(now)
	}
	l.counts[key]++
	return true, 0
}

func retryAfterSeconds(now time.Time) int {
	remaining := rateWindowSecs - int(now.Unix()%rateWindowSecs)
	if remaining < 1 {
		remaining = rateWindowSecs
	}
	return remaining
}

func sourceIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

func parseBearer(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	return parts[1], true
}

func (s *Server) handleIngressEvent(w http.ResponseWriter, r *http.Request) {
	if allowed, retry := s.limiter.allow("ip\x00" + sourceIP(r.RemoteAddr)); !allowed {
		writeRateLimited(w, retry)
		return
	}
	token, present := parseBearer(r.Header.Get("Authorization"))
	if !present {
		writeStatus(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	client, ok, err := s.auth.AuthenticateRegisteredClient(r.Context(), token)
	// An unknown or revoked token and a store failure share one 401 body:
	// no oracle distinguishes them to an unauthenticated caller.
	if err != nil || !ok {
		writeStatus(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if client.Role != journalstore.ClientRoleRequester &&
		client.Role != journalstore.ClientRoleAdmin {
		writeStatus(w, http.StatusForbidden, "forbidden")
		return
	}
	if allowed, retry := s.limiter.allow("client\x00" + client.ClientID); !allowed {
		writeRateLimited(w, retry)
		return
	}
	if !s.checkTimestamp(w, r, client) {
		return
	}
	eventID := r.Header.Get(headerEventID)
	if !validEventID(eventID) {
		writeStatus(w, http.StatusBadRequest, "bad_request")
		return
	}
	payload, status := decodeEventBody(r)
	if status != 0 {
		writeStatus(w, status, statusName(status))
		return
	}
	s.admit(w, r, client, eventID, payload)
}

func statusName(status int) string {
	switch status {
	case http.StatusRequestEntityTooLarge:
		return "payload_too_large"
	default:
		return "bad_request"
	}
}

func (s *Server) admit(
	w http.ResponseWriter, r *http.Request, client journalstore.RegisteredClient,
	eventID string, payload eventPayload,
) {
	envelope := schemas.IngressEnvelope{
		AdapterID:       LocalAPIAdapterID,
		ExternalEventID: eventID,
		Text:            payload.Text,
		SenderClaim:     payload.SenderClaim,
		RouteID:         client.ClientID,
		Trust:           leaf.ContentTrustUntrusted,
	}
	ctx := context.WithValue(r.Context(), clientContextKey{}, client)
	result, err := s.gateway.Handle(ctx, envelope)
	if err != nil {
		writeGatewayError(w, err)
		return
	}
	if result.Duplicate {
		writeJSON(w, http.StatusOK, eventResponse{Status: "duplicate", Duplicate: true})
		return
	}
	writeJSON(w, http.StatusOK, eventResponse{Status: "accepted", Duplicate: false})
}

func writeGatewayError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ingress.ErrInvalidEnvelope):
		writeStatus(w, http.StatusBadRequest, "bad_request")
	case errors.Is(err, ingress.ErrAdmissionPermanentRefusal):
		writeStatus(w, http.StatusForbidden, "forbidden")
	case errors.Is(err, ingress.ErrUnknownPrincipal):
		writeStatus(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, ingress.ErrForeignThread):
		writeStatus(w, http.StatusForbidden, "forbidden")
	default:
		writeStatus(w, http.StatusBadGateway, "ingress_unavailable")
	}
}

// checkTimestamp reports whether the timestamp header is inside the replay
// window. A refusal writes the 403 response and the replay record.
func (s *Server) checkTimestamp(
	w http.ResponseWriter, r *http.Request, client journalstore.RegisteredClient,
) bool {
	reason := s.timestampRefusal(r)
	if reason == "" {
		return true
	}
	eventID := r.Header.Get(headerEventID)
	if !validEventID(eventID) {
		eventID = invalidEventID
	}
	s.logger.Warn(EventLocalAPIReplayRejected,
		fieldClientID, client.ClientID, fieldEventID, eventID, fieldReason, reason)
	writeStatus(w, http.StatusForbidden, "forbidden")
	return false
}

func (s *Server) timestampRefusal(r *http.Request) string {
	raw := r.Header.Get(headerTimestamp)
	if raw == "" {
		return reasonMissingTS
	}
	stamp, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return reasonMalformedTS
	}
	now := s.clock().Unix()
	if stamp < now-replayWindowSecs || stamp > now+replayWindowSecs {
		return reasonOutsideTS
	}
	return ""
}

func validEventID(raw string) bool {
	if raw == "" || len(raw) > maxEventIDBytes || !utf8.ValidString(raw) ||
		strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

type eventPayload struct {
	Text        string `json:"text"`
	SenderClaim string `json:"sender_claim"`
}

// decodeEventBody reads one strict JSON body. The returned status is zero on
// success, 413 over the byte cap, and 400 for every other defect.
func decodeEventBody(r *http.Request) (payload eventPayload, status int) {
	if r.Body == nil {
		return eventPayload{}, http.StatusBadRequest
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return eventPayload{}, http.StatusBadRequest
	}
	if len(raw) > maxBodyBytes {
		return eventPayload{}, http.StatusRequestEntityTooLarge
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var decoded eventPayload
	if err := decoder.Decode(&decoded); err != nil {
		return eventPayload{}, http.StatusBadRequest
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return eventPayload{}, http.StatusBadRequest
	}
	if strings.TrimSpace(decoded.Text) == "" {
		return eventPayload{}, http.StatusBadRequest
	}
	return decoded, 0
}

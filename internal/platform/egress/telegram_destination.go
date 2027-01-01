package egress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const (
	telegramDestinationID      = "telegram-phone-bridge"
	telegramPinnedHost         = "api.telegram.org"
	telegramGetUpdatesSuffix   = "getUpdates"
	telegramSendMessageSuffix  = "sendMessage"
	telegramGetUpdatesDeadline = 40 * time.Second
	telegramSendDeadline       = 15 * time.Second
	maxTelegramResponseBytes   = 1 << 20

	recordEgressDestinationRequest = "egress.destination_request"
	recordEgressDestinationRefused = "egress.destination_refused"
)

// ErrDestinationRefused reports a destination call the sender refused before
// or without completing the authorized send. The wrapped detail is a bounded
// reason token, never a URL or credential value.
var ErrDestinationRefused = errors.New("destination_refused")

// DestinationCall carries one broker-bound Telegram destination send. Suffix
// is the Telegram API method name, never a full path: the bot token enters
// the request path inside this package only.
type DestinationCall struct {
	Binding broker.EgressDestinationBinding
	Method  string
	Suffix  string
	Query   string
	Body    []byte
}

// SendDestinationCall validates the binding against the pinned Telegram
// contract, recomputes its digest, and performs one single-use request. The
// bot token resolves here and appears only in the request path.
func (s *Sender) SendDestinationCall(ctx context.Context, call DestinationCall) ([]byte, error) {
	validated, refusal := s.validateDestinationCall(call)
	if refusal != "" {
		s.logDestinationRefused(call.Binding, refusal)
		return nil, fmt.Errorf("%w: %s", ErrDestinationRefused, refusal)
	}
	if ctx.Err() != nil {
		s.logDestinationRefused(call.Binding, "cancelled")
		return nil, fmt.Errorf("%w: cancelled", ErrDestinationRefused)
	}
	if !call.Binding.ClaimSend() {
		s.logDestinationRefused(call.Binding, "already_claimed")
		return nil, fmt.Errorf("%w: already_claimed", ErrDestinationRefused)
	}
	res, credErr := s.credentials.Lookup(ctx, credential.EnvTelegramBotToken)
	if credErr != nil {
		reason := "credential_unavailable"
		if errors.Is(credErr, credential.ErrNotFound) {
			reason = "credential_missing"
		}
		s.logDestinationRefused(call.Binding, reason)
		return nil, fmt.Errorf("%w: %s", ErrDestinationRefused, reason)
	}
	callCtx, cancel := context.WithTimeout(ctx, validated.deadline)
	defer cancel()
	var (
		out     []byte
		sendErr error
	)
	withErr := res.Secret.WithBytes(func(secretBytes []byte) error {
		out, sendErr = s.sendDestinationOnce(callCtx, call, validated, secretBytes)
		return nil
	})
	if withErr != nil {
		s.logDestinationRefused(call.Binding, "credential_unavailable")
		return nil, fmt.Errorf("%w: credential_unavailable", ErrDestinationRefused)
	}
	return out, sendErr
}

type validatedDestinationCall struct {
	origin         leaf.EgressOrigin
	canonicalQuery string
	deadline       time.Duration
}

// validateDestinationCall refuses every call outside the pinned Telegram
// contract before any credential lookup or dial.
func (s *Sender) validateDestinationCall(
	call DestinationCall,
) (validated validatedDestinationCall, reason string) {
	binding := call.Binding
	if !binding.Valid() {
		return validatedDestinationCall{}, "invalid_binding"
	}
	if binding.DestinationID() != telegramDestinationID {
		return validatedDestinationCall{}, "unknown_destination"
	}
	if binding.Purpose() != leaf.EgressPurposePhoneBridge {
		return validatedDestinationCall{}, "purpose_not_allowed"
	}
	if !binding.Classification().Valid() ||
		binding.Classification().Exceeds(leaf.DataClassificationInternal) {
		return validatedDestinationCall{}, "classification_denied"
	}
	origin, err := leaf.ParseCanonicalEgressOrigin(binding.Origin())
	if err != nil || !pinnedTelegramOrigin(origin, s.allowTelegramLoopbackTest) {
		return validatedDestinationCall{}, "origin_not_pinned"
	}
	validated = validatedDestinationCall{origin: origin}
	digestInput, refusal := destinationCallDigest(call, &validated)
	if refusal != "" {
		return validatedDestinationCall{}, refusal
	}
	sum := sha256.Sum256(digestInput)
	digest := hex.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(digest), []byte(binding.BodySHA256())) != 1 {
		return validatedDestinationCall{}, "digest_mismatch"
	}
	return validated, ""
}

// destinationCallDigest resolves the digest input and call deadline of the
// two permitted method and suffix pairs.
func destinationCallDigest(
	call DestinationCall, validated *validatedDestinationCall,
) (digestInput []byte, reason string) {
	switch {
	case call.Method == http.MethodGet && call.Suffix == telegramGetUpdatesSuffix &&
		call.Query != "" && len(call.Body) == 0:
		canonical, parseErr := canonicalTelegramQuery(call.Query)
		if parseErr != nil {
			return nil, "invalid_query"
		}
		validated.canonicalQuery = canonical
		validated.deadline = telegramGetUpdatesDeadline
		return []byte(canonical), ""
	case call.Method == http.MethodPost && call.Suffix == telegramSendMessageSuffix &&
		call.Query == "" && len(call.Body) > 0:
		validated.deadline = telegramSendDeadline
		return call.Body, ""
	default:
		return nil, "method_not_allowed"
	}
}

// pinnedTelegramOrigin admits the production Telegram origin only, unless the
// explicit loopback test seam is enabled. The production origin keeps its
// default port.
func pinnedTelegramOrigin(origin leaf.EgressOrigin, allowLoopbackTest bool) bool {
	if origin.Scheme == publicScheme && origin.Host == telegramPinnedHost &&
		origin.Port == origin.DefaultPort() {
		return true
	}
	return allowLoopbackTest && origin.Scheme == loopbackScheme && origin.Host == loopbackHost
}

func canonicalTelegramQuery(query string) (string, error) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", err
	}
	return values.Encode(), nil
}

func (s *Sender) sendDestinationOnce(
	ctx context.Context, call DestinationCall, validated validatedDestinationCall, secretBytes []byte,
) ([]byte, error) {
	binding := call.Binding
	cc, err := s.connect(ctx, validated.origin)
	if err != nil {
		s.logDestinationRefused(binding, "dial_failed")
		return nil, fmt.Errorf("%w: dial_failed", ErrDestinationRefused)
	}
	defer func() { _ = cc.Close() }()
	req, err := buildTelegramRequest(ctx, call, validated, secretBytes)
	if err != nil {
		s.logDestinationRefused(binding, "invalid_request")
		return nil, fmt.Errorf("%w: invalid_request", ErrDestinationRefused)
	}
	s.logger.Info(
		recordEgressDestinationRequest,
		fieldAttemptID, binding.AttemptID(),
		fieldTraceID, binding.TraceID(),
		fieldOrdinal, binding.Ordinal(),
		fieldDestinationID, binding.DestinationID(),
		fieldOrigin, binding.Origin(),
	)
	resp, err := cc.RoundTrip(req)
	if err != nil {
		s.logDestinationRefused(binding, "outcome_unknown")
		return nil, fmt.Errorf("%w: outcome_unknown", ErrDestinationRefused)
	}
	defer func() { _ = resp.Body.Close() }()
	return s.readTelegramResponse(binding, resp, secretBytes)
}

func buildTelegramRequest(
	ctx context.Context, call DestinationCall, validated validatedDestinationCall, secretBytes []byte,
) (*http.Request, error) {
	// The token joins the path here and nowhere else. Request-build errors are
	// discarded by the caller so a URL-bearing error never escapes.
	urlText := validated.origin.Origin + "/bot" + string(secretBytes) + "/" + call.Suffix
	bodyReader := io.Reader(nil)
	if call.Method == http.MethodPost {
		bodyReader = bytes.NewReader(call.Body)
	}
	if validated.canonicalQuery != "" {
		urlText += "?" + validated.canonicalQuery
	}
	req, err := http.NewRequestWithContext(ctx, call.Method, urlText, bodyReader)
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	req.Close = true
	req.Host = validated.origin.AuthorityHost()
	if validated.origin.Port != validated.origin.DefaultPort() {
		req.Host = validated.origin.HostPort()
	}
	req.Header.Set("Accept", jsonMediaType)
	req.Header.Set("Accept-Encoding", identityEncoding)
	if call.Method == http.MethodPost {
		req.ContentLength = int64(len(call.Body))
		req.Header.Set("Content-Type", jsonMediaType)
	}
	return req, nil
}

func (s *Sender) readTelegramResponse(
	binding broker.EgressDestinationBinding, resp *http.Response, secretBytes []byte,
) ([]byte, error) {
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		s.logDestinationRefused(binding, "http_status")
		return nil, fmt.Errorf("%w: http_status_%d", ErrDestinationRefused, resp.StatusCode)
	}
	if !hasIdentityEncoding(resp.Header.Values(contentEncodingHeader)) {
		s.logDestinationRefused(binding, "response_invalid")
		return nil, fmt.Errorf("%w: response_invalid", ErrDestinationRefused)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramResponseBytes+1))
	if err != nil {
		s.logDestinationRefused(binding, "outcome_unknown")
		return nil, fmt.Errorf("%w: outcome_unknown", ErrDestinationRefused)
	}
	if len(raw) > maxTelegramResponseBytes {
		s.logDestinationRefused(binding, "response_too_large")
		return nil, fmt.Errorf("%w: response_too_large", ErrDestinationRefused)
	}
	if bytes.Contains(raw, secretBytes) {
		s.logDestinationRefused(binding, "response_invalid")
		return nil, fmt.Errorf("%w: response_invalid", ErrDestinationRefused)
	}
	return raw, nil
}

func (s *Sender) logDestinationRefused(binding broker.EgressDestinationBinding, reason string) {
	s.logger.Warn(
		recordEgressDestinationRefused,
		fieldAttemptID, binding.AttemptID(),
		fieldTraceID, binding.TraceID(),
		fieldOrdinal, binding.Ordinal(),
		fieldDestinationID, binding.DestinationID(),
		fieldOrigin, binding.Origin(),
		fieldReason, reason,
	)
}

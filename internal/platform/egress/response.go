package egress

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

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

func handleResponse[T any](
	s *Sender,
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
	onNon2xx func(response screenedHTTPResponse) T,
	onSuccess func(code int, rawBody []byte) (T, error),
) (T, error) {
	var zero T
	response := s.readHTTPResponse(permit, route, resp)
	if response.refusal != "" {
		return zero, postWriteError(response.refusal, response.code)
	}
	if !response.bodyRead {
		return onNon2xx(response), nil
	}
	if reason, failed := s.screenRawResponse(permit, response.rawBody, secretBytes, route.MaxResponseBytes); failed {
		return zero, postWriteError(reason, response.code)
	}
	if containsReflectedSecretJSON(secretBytes, response.rawBody) {
		s.logRefused(permit, leaf.ProviderResponseInvalid)
		return zero, postWriteError(leaf.ProviderResponseInvalid, response.code)
	}
	return onSuccess(response.code, response.rawBody)
}

func (s *Sender) handleHTTPResponse(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
) (daemon.ProviderHTTPResult, error) {
	return handleResponse(s, permit, route, resp, secretBytes,
		func(response screenedHTTPResponse) daemon.ProviderHTTPResult {
			return daemon.ProviderHTTPResult{
				StatusCode: response.code, RetryAfter: response.retryAfter,
				RawErrorBody: response.errorBody, Stage: daemon.ProviderSendStagePostWrite,
			}
		},
		func(code int, rawBody []byte) (daemon.ProviderHTTPResult, error) {
			if route.Kind == l0.RouteKindOpenRouter {
				return s.parseAndScreenOpenRouterSuccess(permit, route, code, rawBody, secretBytes)
			}
			parsed, err := l0.ParseCompatibleChatResponse(rawBody, route)
			if err != nil {
				reason := compatibleResponseReason(err)
				s.logRefused(permit, reason)
				return daemon.ProviderHTTPResult{}, postWriteError(reason, code)
			}
			return daemon.ProviderHTTPResult{
				StatusCode: code, Result: parsed, Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		},
	)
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

func (s *Sender) handleRoundHTTPResponse(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
) (daemon.ProviderRoundHTTPResult, error) {
	return handleResponse(s, permit, route, resp, secretBytes,
		func(response screenedHTTPResponse) daemon.ProviderRoundHTTPResult {
			return daemon.ProviderRoundHTTPResult{
				StatusCode: response.code, RetryAfter: response.retryAfter,
				RawErrorBody: response.errorBody, Stage: daemon.ProviderSendStagePostWrite,
			}
		},
		func(code int, rawBody []byte) (daemon.ProviderRoundHTTPResult, error) {
			if route.Kind == l0.RouteKindOpenRouter {
				return s.parseAndScreenOpenRouterRound(permit, route, code, rawBody, secretBytes)
			}
			parsed, err := l0.ParseCompatibleChatToolRoundResponse(rawBody, route)
			if err != nil {
				reason := compatibleResponseReason(err)
				s.logRefused(permit, reason)
				return daemon.ProviderRoundHTTPResult{}, postWriteError(reason, code)
			}
			for _, call := range parsed.ToolCalls {
				if containsReflectedSecretJSON(secretBytes, []byte(call.RawArguments)) {
					s.logRefused(permit, leaf.ProviderResponseInvalid)
					return daemon.ProviderRoundHTTPResult{}, postWriteError(leaf.ProviderResponseInvalid, code)
				}
			}
			return daemon.ProviderRoundHTTPResult{
				StatusCode: code, Result: parsed, Stage: daemon.ProviderSendStagePostWrite,
			}, nil
		},
	)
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

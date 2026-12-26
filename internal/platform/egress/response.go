package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
		return screenedHTTPResponse{
			code: code, retryAfter: parseRetryAfterDelta(resp.Header.Values(retryAfterHeader)),
		}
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
	onNon2xx func(code int, retryAfter time.Duration) T,
	onSuccess func(code int, rawBody []byte) (T, error),
) (T, error) {
	var zero T
	response := s.readHTTPResponse(permit, route, resp)
	if response.refusal != "" {
		return zero, postWriteError(response.refusal, response.code)
	}
	if !response.bodyRead {
		return onNon2xx(response.code, response.retryAfter), nil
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
		func(code int, retryAfter time.Duration) daemon.ProviderHTTPResult {
			return daemon.ProviderHTTPResult{
				StatusCode: code, RetryAfter: retryAfter, Stage: daemon.ProviderSendStagePostWrite,
			}
		},
		func(code int, rawBody []byte) (daemon.ProviderHTTPResult, error) {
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

func (s *Sender) handleRoundHTTPResponse(
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	resp *http.Response,
	secretBytes []byte,
) (daemon.ProviderRoundHTTPResult, error) {
	return handleResponse(s, permit, route, resp, secretBytes,
		func(code int, retryAfter time.Duration) daemon.ProviderRoundHTTPResult {
			return daemon.ProviderRoundHTTPResult{
				StatusCode: code, RetryAfter: retryAfter, Stage: daemon.ProviderSendStagePostWrite,
			}
		},
		func(code int, rawBody []byte) (daemon.ProviderRoundHTTPResult, error) {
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

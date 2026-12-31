package harness

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// MaxAutoFailoverHops caps automatic quota failover hops per step (D-270-NG4).
	MaxAutoFailoverHops = schemas.MaxHandoverFailoverHops

	// FailoverReasonHopsExhausted is the bounded refusal reason when auto-failover hops are exhausted.
	FailoverReasonHopsExhausted = "failover_hops_exhausted"
	// FailoverReasonNoFallback is the bounded refusal reason when no untried fallback harness exists.
	FailoverReasonNoFallback = "no_fallback_harness"

	maxQuotaStderrFooterBytes = 4096
	maxQuotaStderrFooterLines = 32
)

// QuotaMatchSource names which structured signal matched a quota wall.
type QuotaMatchSource string

// QuotaMatchSource values identify the structured signal that triggered quota detection.
const (
	QuotaMatchNone         QuotaMatchSource = ""
	QuotaMatchACPJSONError QuotaMatchSource = "acp_json_error"
	QuotaMatchStderrFooter QuotaMatchSource = "stderr_footer"
	QuotaMatchExitCode     QuotaMatchSource = "exit_code"
)

// QuotaDetectionResult describes whether a harness attempt hit a quota wall.
type QuotaDetectionResult struct {
	Matched bool
	Source  QuotaMatchSource
	Signal  string
}

// FailoverDecision reports whether automatic quota failover can proceed to a fallback harness.
type FailoverDecision struct {
	Allowed        bool
	NextHarness    *schemas.HarnessManifest
	NextCount      int
	TriedHarnesses []string
	Exhausted      bool
	Reason         string
}

// DetectQuotaWall matches configured quota_signals strictly on structured ACP/JSON error codes
// or bounded stderr footers + non-zero exit codes. It never inspects stdout and never matches
// an SSE secret-leak abort.
func DetectQuotaWall(signals schemas.HarnessQuotaSignals, res ExecuteResult) QuotaDetectionResult {
	if res.LeakAborted {
		return QuotaDetectionResult{}
	}
	if got := matchACPErrorSignals(signals.JSONErrorTypes, res.ACPErrorCode, res.ACPErrorMessage); got.Matched {
		return got
	}
	if res.ExitCode == 0 {
		return QuotaDetectionResult{}
	}
	if slices.Contains(signals.ExitCodes, res.ExitCode) {
		return QuotaDetectionResult{
			Matched: true,
			Source:  QuotaMatchExitCode,
			Signal:  strconv.Itoa(res.ExitCode),
		}
	}
	footer := boundedStderrFooter(res.Stderr)
	if footer == "" {
		return QuotaDetectionResult{}
	}
	if got := matchStderrJSONError(signals.JSONErrorTypes, footer); got.Matched {
		return got
	}
	return matchStderrFooterRegex(signals.StderrFooterRegex, footer)
}

// DecideFailover determines whether a quota-exhausted harness attempt may automatically fail over
// to an untried fallback harness within MaxAutoFailoverHops.
func DecideFailover(
	currentID string,
	failoverCount int,
	tried []string,
	fallbacks []schemas.HarnessManifest,
) FailoverDecision {
	if strings.TrimSpace(currentID) == "" || failoverCount < 0 {
		return FailoverDecision{
			Exhausted: true,
			Reason:    FailoverReasonNoFallback,
		}
	}
	updatedTried := appendUniqueHarness(tried, currentID)
	if failoverCount >= MaxAutoFailoverHops {
		return FailoverDecision{
			NextCount:      failoverCount,
			TriedHarnesses: updatedTried,
			Exhausted:      true,
			Reason:         FailoverReasonHopsExhausted,
		}
	}
	for i := range fallbacks {
		candidate := fallbacks[i]
		if strings.TrimSpace(candidate.ID) == "" || slices.Contains(updatedTried, candidate.ID) {
			continue
		}
		return FailoverDecision{
			Allowed:        true,
			NextHarness:    &candidate,
			NextCount:      failoverCount + 1,
			TriedHarnesses: updatedTried,
		}
	}
	return FailoverDecision{
		NextCount:      failoverCount,
		TriedHarnesses: updatedTried,
		Exhausted:      true,
		Reason:         FailoverReasonNoFallback,
	}
}

func appendUniqueHarness(tried []string, id string) []string {
	out := slices.Clone(tried)
	if !slices.Contains(out, id) {
		out = append(out, id)
	}
	return out
}

func matchACPErrorSignals(errorTypes []string, code int, message string) QuotaDetectionResult {
	if len(errorTypes) == 0 || (code == 0 && strings.TrimSpace(message) == "") {
		return QuotaDetectionResult{}
	}
	codeText := strconv.Itoa(code)
	lowerMsg := strings.ToLower(message)
	jsonTokens := extractJSONErrorTokens(message)
	for _, rawType := range errorTypes {
		want := strings.ToLower(strings.TrimSpace(rawType))
		if want == "" {
			continue
		}
		if code != 0 && codeText == want {
			return QuotaDetectionResult{Matched: true, Source: QuotaMatchACPJSONError, Signal: rawType}
		}
		if slices.Contains(jsonTokens, want) || strings.Contains(lowerMsg, want) {
			return QuotaDetectionResult{Matched: true, Source: QuotaMatchACPJSONError, Signal: rawType}
		}
	}
	return QuotaDetectionResult{}
}

func matchStderrJSONError(errorTypes []string, footer string) QuotaDetectionResult {
	if len(errorTypes) == 0 {
		return QuotaDetectionResult{}
	}
	for line := range strings.SplitSeq(footer, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "{") {
			continue
		}
		tokens := extractJSONErrorTokens(trimmed)
		if len(tokens) == 0 {
			continue
		}
		for _, rawType := range errorTypes {
			want := strings.ToLower(strings.TrimSpace(rawType))
			if want != "" && slices.Contains(tokens, want) {
				return QuotaDetectionResult{Matched: true, Source: QuotaMatchACPJSONError, Signal: rawType}
			}
		}
	}
	return QuotaDetectionResult{}
}

func matchStderrFooterRegex(patterns []string, footer string) QuotaDetectionResult {
	for _, pattern := range patterns {
		if strings.TrimSpace(pattern) == "" {
			continue
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		if re.MatchString(footer) {
			return QuotaDetectionResult{Matched: true, Source: QuotaMatchStderrFooter, Signal: pattern}
		}
	}
	return QuotaDetectionResult{}
}

func boundedStderrFooter(stderr string) string {
	if stderr == "" {
		return ""
	}
	tail := stderr
	if len(tail) > maxQuotaStderrFooterBytes {
		tail = tail[len(tail)-maxQuotaStderrFooterBytes:]
	}
	lines := strings.Split(tail, "\n")
	if len(lines) > maxQuotaStderrFooterLines {
		lines = lines[len(lines)-maxQuotaStderrFooterLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

type structuredErrorEnvelope struct {
	Type  string `json:"type"`
	Code  string `json:"code"`
	Error *struct {
		Type string `json:"type"`
		Code string `json:"code"`
	} `json:"error"`
}

func extractJSONErrorTokens(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return nil
	}
	var env structuredErrorEnvelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil
	}
	var tokens []string
	appendLower := func(s string) {
		if v := strings.ToLower(strings.TrimSpace(s)); v != "" {
			tokens = append(tokens, v)
		}
	}
	appendLower(env.Type)
	appendLower(env.Code)
	if env.Error != nil {
		appendLower(env.Error.Type)
		appendLower(env.Error.Code)
	}
	return tokens
}

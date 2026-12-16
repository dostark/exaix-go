package l0

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// DefaultMockErrorMessage is the kept failing message when the config sets none.
	DefaultMockErrorMessage = "MockLLMProvider error (failing strategy)"

	defaultMockResponse = "Default mock response"

	// A strict miss quotes the first strictPreviewUnits UTF-16 units of the prompt.
	strictPreviewUnits = 120
	lookupPromptHash   = "prompt hash "
	lookupCallSite     = "call site "
)

// MockReason is a stable refusal code of the mock provider.
type MockReason string

// Mock refusal reasons.
const (
	MockReasonNoRecording     MockReason = "mock_no_recording"
	MockReasonRecordedFailure MockReason = "mock_recorded_failure"
	MockReasonFailing         MockReason = "mock_failing"
	MockReasonScriptedEmpty   MockReason = "mock_scripted_empty"
)

// ErrUnknownMockStrategy reports a strategy outside the kept set.
var ErrUnknownMockStrategy = errors.New("unknown mock strategy")

// MockRefusalError is a mock reply refusal. Message carries the kept message.
// Drift is set when a call-site lookup found drift before it refused.
type MockRefusalError struct {
	Reason  MockReason
	Message string
	Drift   *MockDrift
}

// Error returns the refusal reason.
func (r *MockRefusalError) Error() string { return string(r.Reason) }

// DefaultMockResponses returns the kept reply list for the scripted and slow strategies.
func DefaultMockResponses() []string { return []string{defaultMockResponse} }

// MockRequest is one completion request to the mock. CallSite and Contract are optional.
type MockRequest struct {
	Prompt   string
	CallSite *CallSite
	Contract *ResponseContract
	Tools    []Tool
}

// MockDrift reports a call-site hit whose prompt hash differs from the recorded hash.
type MockDrift struct {
	CallSite     CallSite
	ExpectedHash string
	ActualHash   string
}

// MockReply is the kept mock reply. Wait is the delay that the caller applies for the slow strategy.
// CostUSD is set when the replayed fixture records a cost.
type MockReply struct {
	Model     string
	Content   string
	Usage     CompatibleChatUsage
	Wait      time.Duration
	CostUSD   schemas.Field[float64]
	Drift     *MockDrift
	ToolCalls []MockToolCall
}

// MockDriftSummary rates the drifted call-site hits against the recapture threshold.
type MockDriftSummary struct {
	TotalCallSiteLookups int
	DriftedCalls         int
	DriftRate            float64
	OverThreshold        bool
	Fixtures             []string
}

// MockProvider answers prompts with the kept strategies. It is safe for concurrent use.
type MockProvider struct {
	settings  MockSettings
	patterns  []MockPattern
	fixtures  []MockFixture
	mu        sync.Mutex
	responses []string
	next      int
	siteHits  int
	drifts    []MockDrift
}

// NewMockProvider builds a mock. Fixtures are the recorded replies in load order.
// Scripted is the scripted and slow reply list. An empty list refuses each reply.
// Strict mode refuses two fixtures for one call site.
func NewMockProvider(settings MockSettings, fixtures []MockFixture, scripted []string) (*MockProvider, error) {
	switch settings.Strategy {
	case leaf.MockStrategyRecorded, leaf.MockStrategyScripted, leaf.MockStrategyPattern,
		leaf.MockStrategyFailing, leaf.MockStrategySlow:
	default:
		return nil, ErrUnknownMockStrategy
	}
	if settings.Strict {
		if err := AssertUniqueCallSites(fixtures); err != nil {
			return nil, err
		}
	}
	return &MockProvider{
		settings: settings, patterns: DefaultMockPatterns(), fixtures: slices.Clone(fixtures),
		responses: slices.Clone(scripted),
	}, nil
}

// Reply returns the kept reply. A recorded miss outside strict mode answers from the pattern table.
func (m *MockProvider) Reply(req MockRequest) (MockReply, error) {
	switch m.settings.Strategy {
	case leaf.MockStrategyRecorded:
		if req.CallSite != nil {
			return m.replayCallSite(req, *req.CallSite)
		}
		return m.replayPrompt(req.Prompt, req.Tools != nil)
	case leaf.MockStrategyFailing:
		return MockReply{}, &MockRefusalError{Reason: MockReasonFailing, Message: m.settings.ErrorMessage}
	case leaf.MockStrategyScripted, leaf.MockStrategySlow:
		content, ok := m.nextResponse()
		if !ok {
			return MockReply{}, &MockRefusalError{Reason: MockReasonScriptedEmpty}
		}
		reply := mockReply(content)
		if m.settings.Strategy == leaf.MockStrategySlow {
			reply.Wait = m.settings.Delay
		}
		return reply, nil
	default:
		return m.replyPattern(req.Prompt)
	}
}

// DriftSummary returns the drift rate of the call-site hits so far and compares it with the recapture threshold.
func (m *MockProvider) DriftSummary() MockDriftSummary {
	m.mu.Lock()
	defer m.mu.Unlock()
	summary := MockDriftSummary{TotalCallSiteLookups: m.siteHits, DriftedCalls: len(m.drifts), Fixtures: []string{}}
	if m.siteHits > 0 {
		summary.DriftRate = float64(len(m.drifts)) / float64(m.siteHits)
	}
	summary.OverThreshold = summary.DriftRate > MockDriftRecaptureThreshold
	for _, drift := range m.drifts {
		summary.Fixtures = append(summary.Fixtures, DescribeCallSite(drift.CallSite))
	}
	return summary
}

func (m *MockProvider) replyPattern(prompt string) (MockReply, error) {
	content, ok := matchMockPattern(m.patterns, prompt)
	if !ok {
		return MockReply{}, &MockRefusalError{Reason: MockReasonNoRecording}
	}
	return mockReply(content), nil
}

// replayPrompt looks up the prompt hash, then the preview. The kept lookup checks no recorded failure or contract.
func (m *MockProvider) replayPrompt(prompt string, withTools bool) (MockReply, error) {
	hash := HashMockPrompt(prompt)
	where := lookupPromptHash + hash
	index := slices.IndexFunc(m.fixtures, func(fixture MockFixture) bool { return fixture.PromptHash == hash })
	if index < 0 {
		index = slices.IndexFunc(m.fixtures, func(fixture MockFixture) bool {
			return strings.HasPrefix(prompt, fixture.PromptPreview) || strings.HasPrefix(fixture.PromptPreview, prompt)
		})
		if index < 0 {
			return m.replayMiss(prompt, where)
		}
		where = "prompt preview \"" + m.fixtures[index].PromptPreview + "\""
	}
	fixture := m.fixtures[index]
	if err := AssertExpectedInput(fixture, prompt, where); err != nil {
		return MockReply{}, err
	}
	return recordedReply(fixture, withTools), nil
}

// replayCallSite replays the first fixture keyed by the call site.
// A changed prompt hash still replays and reports drift.
func (m *MockProvider) replayCallSite(req MockRequest, site CallSite) (MockReply, error) {
	key := CallSiteKey(site)
	where := lookupCallSite + DescribeCallSite(site)
	index := slices.IndexFunc(m.fixtures, func(fixture MockFixture) bool {
		return fixture.CallSite != nil && CallSiteKey(*fixture.CallSite) == key
	})
	if index < 0 {
		return m.replayMiss(req.Prompt, where)
	}
	fixture := m.fixtures[index]
	drift := m.recordHit(fixture, req.Prompt, site)
	err := AssertExpectedInput(fixture, req.Prompt, where)
	if err == nil && fixture.Error != "" {
		err = &MockRefusalError{
			Reason: MockReasonRecordedFailure, Message: "Recorded provider failure at " + where + ": " + fixture.Error,
		}
	}
	if err == nil {
		err = AssertResponseContract(fixture, req.Contract, site)
	}
	if refusal, ok := errors.AsType[*MockRefusalError](err); ok {
		refusal.Drift = drift
		return MockReply{}, refusal
	}
	reply := recordedReply(fixture, req.Tools != nil)
	reply.Drift = drift
	return reply, nil
}

// recordHit counts a call-site hit and records drift when the prompt hash changed.
func (m *MockProvider) recordHit(fixture MockFixture, prompt string, site CallSite) *MockDrift {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.siteHits++
	actual := HashMockPrompt(prompt)
	if actual == fixture.PromptHash {
		return nil
	}
	drift := MockDrift{CallSite: site, ExpectedHash: fixture.PromptHash, ActualHash: actual}
	m.drifts = append(m.drifts, drift)
	return &drift
}

// replayMiss refuses a miss in strict mode with the kept message. Otherwise the pattern table answers.
func (m *MockProvider) replayMiss(prompt, where string) (MockReply, error) {
	if !m.settings.Strict {
		return m.replyPattern(prompt)
	}
	return MockReply{}, &MockRefusalError{
		Reason: MockReasonNoRecording,
		Message: "No recording for " + where + " and strict recordings are enabled.\nPreview: \"" +
			utf16Prefix(prompt, strictPreviewUnits) + "...\"\n" +
			"Capture this response or run without strict mode to fall back to patterns.",
	}
}

func recordedReply(fixture MockFixture, withTools bool) MockReply {
	reply := mockReply(fixture.Response)
	if fixture.CostUSD != nil {
		reply.CostUSD = schemas.Set(*fixture.CostUSD)
	}
	if withTools && len(fixture.ToolCalls) > 0 {
		reply.ToolCalls = make([]MockToolCall, len(fixture.ToolCalls))
		for index, call := range fixture.ToolCalls {
			call.Input = slices.Clone(call.Input)
			reply.ToolCalls[index] = call
		}
	}
	return reply
}

func (m *MockProvider) nextResponse() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.responses) == 0 {
		return "", false
	}
	content := m.responses[m.next]
	m.next = (m.next + 1) % len(m.responses)
	return content, true
}

func mockReply(content string) MockReply {
	return MockReply{
		Model:   leaf.DefaultMockModel,
		Content: content,
		Usage: CompatibleChatUsage{
			PromptTokens: leaf.MockInputTokens, CompletionTokens: leaf.MockOutputTokens,
			TotalTokens: leaf.MockInputTokens + leaf.MockOutputTokens,
		},
	}
}

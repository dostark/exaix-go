package l0

import (
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// DefaultMockErrorMessage is the kept failing message when the config sets none.
	DefaultMockErrorMessage = "MockLLMProvider error (failing strategy)"

	defaultMockResponse = "Default mock response"
)

// MockReason is a stable refusal code of the mock provider.
type MockReason string

// Mock refusal reasons.
const (
	MockReasonNoRecording   MockReason = "mock_no_recording"
	MockReasonFailing       MockReason = "mock_failing"
	MockReasonScriptedEmpty MockReason = "mock_scripted_empty"
)

// ErrUnknownMockStrategy reports a strategy outside the kept set.
var ErrUnknownMockStrategy = errors.New("unknown mock strategy")

// MockRefusalError is a mock reply refusal. Message carries the configured failing message.
type MockRefusalError struct {
	Reason  MockReason
	Message string
}

// Error returns the refusal reason.
func (r *MockRefusalError) Error() string { return string(r.Reason) }

// DefaultMockResponses returns the kept reply list for the scripted and slow strategies.
func DefaultMockResponses() []string { return []string{defaultMockResponse} }

// MockRequest is one completion request to the mock.
type MockRequest struct {
	Prompt string
}

// MockReply is the kept mock reply. Wait is the delay that the caller applies for the slow strategy.
type MockReply struct {
	Model   string
	Content string
	Usage   CompatibleChatUsage
	Wait    time.Duration
}

// MockProvider answers prompts with the kept strategies. It is safe for concurrent use.
type MockProvider struct {
	settings  MockSettings
	patterns  []MockPattern
	mu        sync.Mutex
	responses []string
	next      int
}

// NewMockProvider builds a mock. Responses is the scripted and slow reply list; an empty list refuses each reply.
func NewMockProvider(settings MockSettings, responses []string) (*MockProvider, error) {
	switch settings.Strategy {
	case leaf.MockStrategyRecorded, leaf.MockStrategyScripted, leaf.MockStrategyPattern,
		leaf.MockStrategyFailing, leaf.MockStrategySlow:
	default:
		return nil, ErrUnknownMockStrategy
	}
	return &MockProvider{settings: settings, patterns: DefaultMockPatterns(), responses: slices.Clone(responses)}, nil
}

// Reply returns the kept reply. The recorded strategy without fixtures answers from the pattern table.
func (m *MockProvider) Reply(req MockRequest) (MockReply, error) {
	switch m.settings.Strategy {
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
		content, ok := matchMockPattern(m.patterns, req.Prompt)
		if !ok {
			return MockReply{}, &MockRefusalError{Reason: MockReasonNoRecording}
		}
		return mockReply(content), nil
	}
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

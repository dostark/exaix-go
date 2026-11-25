package l0

import (
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ActivityRecord is one row of the activity journal.
type ActivityRecord struct {
	ID                  string                 `json:"id"`
	TraceID             string                 `json:"trace_id"`
	Actor               *string                `json:"actor"`
	ActorType           *string                `json:"actor_type"`
	AgentRole           *string                `json:"agent_role"`
	RunnerKind          schemas.Field[string]  `json:"runner_kind,omitzero"`
	ActionType          string                 `json:"action_type"`
	Target              *string                `json:"target"`
	Payload             string                 `json:"payload"`
	PromptTokens        *int64                 `json:"prompt_tokens,omitzero"`
	CompletionTokens    *int64                 `json:"completion_tokens,omitzero"`
	CostUSD             schemas.Field[float64] `json:"cost_usd,omitzero"`
	CacheReadTokens     schemas.Field[int64]   `json:"cache_read_tokens,omitzero"`
	CacheCreationTokens schemas.Field[int64]   `json:"cache_creation_tokens,omitzero"`
	Timestamp           string                 `json:"timestamp"`
	Count               *int64                 `json:"count,omitzero"`
}

// GroupedCostRecord aggregates generation costs for one group.
type GroupedCostRecord struct {
	Group               string                 `json:"group"`
	Calls               int64                  `json:"calls"`
	PromptTokens        int64                  `json:"promptTokens"`
	CompletionTokens    int64                  `json:"completionTokens"`
	CacheReadTokens     int64                  `json:"cacheReadTokens"`
	CacheCreationTokens int64                  `json:"cacheCreationTokens"`
	EstimatedCostUSD    *float64               `json:"estimatedCostUsd"`
	CostBySource        map[CostSource]float64 `json:"costBySource"`
	UnpricedCalls       int64                  `json:"unpricedCalls"`
}

// ProviderCostRecord is one recorded generation cost.
type ProviderCostRecord struct {
	ID                  string      `json:"id"`
	Provider            string      `json:"provider"`
	Model               string      `json:"model"`
	Tokens              int64       `json:"tokens"`
	PromptTokens        int64       `json:"promptTokens"`
	CompletionTokens    int64       `json:"completionTokens"`
	EstimatedCostUSD    *float64    `json:"estimatedCostUsd"`
	Requests            *int64      `json:"requests,omitzero"`
	TraceID             *string     `json:"traceId,omitzero"`
	Portal              *string     `json:"portal,omitzero"`
	AgentRole           *string     `json:"agentRole,omitzero"`
	Timestamp           time.Time   `json:"timestamp"`
	CacheReadTokens     *int64      `json:"cacheReadTokens,omitzero"`
	CacheCreationTokens *int64      `json:"cacheCreationTokens,omitzero"`
	ReasoningTokens     *int64      `json:"reasoningTokens,omitzero"`
	CostSource          *CostSource `json:"costSource,omitzero"`
	Service             *string     `json:"service,omitzero"`
	Transport           *string     `json:"transport,omitzero"`
}

// JournalIntegrityResult reports the outcome of a journal hash-chain check.
type JournalIntegrityResult struct {
	OK             bool    `json:"ok"`
	RowsChecked    int64   `json:"rows_checked"`
	UnhashedPrefix int64   `json:"unhashed_prefix"`
	FirstBrokenID  *string `json:"first_broken_id"`
	ExpectedHash   *string `json:"expected_hash"`
	ActualHash     *string `json:"actual_hash"`
}

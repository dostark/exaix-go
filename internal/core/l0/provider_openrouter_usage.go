package l0

import (
	"bytes"
	"encoding/json"
	"strconv"
)

type openRouterUsageWire struct {
	PromptTokens      json.RawMessage `json:"prompt_tokens"`
	CompletionTokens  json.RawMessage `json:"completion_tokens"`
	TotalTokens       json.RawMessage `json:"total_tokens"`
	Cost              json.RawMessage `json:"cost"`
	IsBYOK            json.RawMessage `json:"is_byok"`
	PromptDetails     json.RawMessage `json:"prompt_tokens_details"`
	CompletionDetails json.RawMessage `json:"completion_tokens_details"`
	CostDetails       json.RawMessage `json:"cost_details"`
	CacheDiscount     json.RawMessage `json:"cache_discount"`
}

func decodeOpenRouterUsage(raw json.RawMessage) (CompatibleChatUsage, *ReportedCost, error) {
	if !openRouterRawPresent(raw) {
		return CompatibleChatUsage{}, nil, nil
	}
	var wire openRouterUsageWire
	if json.Unmarshal(raw, &wire) != nil {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	usage, cost, err := parseOpenRouterUsageWire(wire)
	if err != nil {
		return CompatibleChatUsage{}, nil, err
	}
	return usage, cost, nil
}

func parseOpenRouterUsageWire(wire openRouterUsageWire) (CompatibleChatUsage, *ReportedCost, error) {
	prompt, ok := parseOpenRouterTokenCount(wire.PromptTokens, true)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	completion, ok := parseOpenRouterTokenCount(wire.CompletionTokens, true)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	total, ok := parseOpenRouterTotalTokens(wire.TotalTokens, prompt, completion)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	cacheRead, cacheWrite, ok := parseOpenRouterPromptDetails(wire.PromptDetails, prompt)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	reasoning, ok := parseOpenRouterCompletionDetails(wire.CompletionDetails, completion)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	cost, ok := parseOpenRouterCostFields(wire)
	if !ok {
		return CompatibleChatUsage{}, nil, ErrCompatibleResponseInvalid
	}
	usage := CompatibleChatUsage{
		PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total,
		CacheReadTokens: cacheRead, CacheCreationTokens: cacheWrite, ReasoningTokens: reasoning,
	}
	cost.CacheWriteTokens = cacheWrite
	cost.ReasoningTokens = reasoning
	return usage, cost, nil
}

func parseOpenRouterTokenCount(raw json.RawMessage, required bool) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return 0, !required
	}
	value, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || value < 0 || value > maxCompatibleSafeInteger {
		return 0, false
	}
	return value, true
}

func parseOpenRouterTotalTokens(raw json.RawMessage, prompt, completion int64) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		total := prompt + completion
		return total, total <= maxCompatibleSafeInteger
	}
	total, ok := parseOpenRouterTokenCount(raw, true)
	if !ok || total != prompt+completion {
		return 0, false
	}
	return total, true
}

func parseOpenRouterDetailsMap(raw json.RawMessage) (map[string]json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(trimmed, &details) != nil {
		return nil, false
	}
	return details, true
}

func parseOpenRouterTokenDetail(details map[string]json.RawMessage, key string, parent int64) (*int64, bool) {
	raw, ok := details[key]
	if !ok {
		return nil, true
	}
	value, parsed := parseOpenRouterTokenCount(raw, false)
	if !parsed || value > parent {
		return nil, false
	}
	if !openRouterRawPresent(raw) {
		return nil, true
	}
	return &value, true
}

func parseOpenRouterPromptDetails(
	raw json.RawMessage, prompt int64,
) (cacheRead, cacheWrite *int64, ok bool) {
	details, ok := parseOpenRouterDetailsMap(raw)
	if !ok {
		return nil, nil, false
	}
	if details == nil {
		return nil, nil, true
	}
	read, ok := parseOpenRouterTokenDetail(details, "cached_tokens", prompt)
	if !ok {
		return nil, nil, false
	}
	write, ok := parseOpenRouterTokenDetail(details, "cache_write_tokens", prompt)
	if !ok || (read != nil && write != nil && *read+*write > prompt) {
		return nil, nil, false
	}
	return read, write, true
}

func parseOpenRouterCompletionDetails(raw json.RawMessage, completion int64) (*int64, bool) {
	details, ok := parseOpenRouterDetailsMap(raw)
	if !ok {
		return nil, false
	}
	if details == nil {
		return nil, true
	}
	return parseOpenRouterTokenDetail(details, compatibleReasoningCount, completion)
}

func parseOpenRouterCostFields(wire openRouterUsageWire) (*ReportedCost, bool) {
	cost := &ReportedCost{}
	var ok bool
	if cost.CreditsUSD, ok = parseOpenRouterOptionalFloat(wire.Cost); !ok {
		return nil, false
	}
	if cost.IsBYOK, ok = parseOpenRouterOptionalBool(wire.IsBYOK); !ok {
		return nil, false
	}
	if cost.CacheDiscountUSD, ok = parseOpenRouterOptionalFloat(wire.CacheDiscount); !ok {
		return nil, false
	}
	if cost.UpstreamInferenceCostUSD, ok = parseOpenRouterUpstreamCost(wire.CostDetails); !ok {
		return nil, false
	}
	return cost, true
}

func parseOpenRouterOptionalFloat(raw json.RawMessage) (*float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var value float64
	if json.Unmarshal(trimmed, &value) != nil || !validReportedCostValue(&value) {
		return nil, false
	}
	return &value, true
}

func parseOpenRouterOptionalBool(raw json.RawMessage) (value, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return false, true
	}
	var parsed bool
	if json.Unmarshal(trimmed, &parsed) != nil {
		return false, false
	}
	return parsed, true
}

func parseOpenRouterUpstreamCost(raw json.RawMessage) (*float64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == openRouterJSONNull {
		return nil, true
	}
	var details map[string]json.RawMessage
	if json.Unmarshal(trimmed, &details) != nil {
		return nil, false
	}
	var upstream *float64
	for key, rawValue := range details {
		value, ok := parseOpenRouterOptionalFloat(rawValue)
		if !ok {
			return nil, false
		}
		if key == "upstream_inference_cost" {
			upstream = value
		}
	}
	return upstream, true
}

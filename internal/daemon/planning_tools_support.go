package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func (s *PlanningToolSession) executeMemoryTool(ctx context.Context, call l0.ProviderToolCall) l0.ToolCallResult {
	if s.cfg.MemorySearch == nil {
		return memoryToolError(call.ID, planningMemoryToolUnavailable)
	}
	query, err := parseMemoryToolQuery(call.Input)
	if err != nil {
		return memoryToolError(call.ID, err.Error())
	}
	query.Portal = s.cfg.Binding.Alias
	hits, err := s.cfg.MemorySearch(ctx, query)
	if err != nil {
		return memoryToolError(call.ID, planningMemoryToolUnavailable)
	}
	results := make([]memoryToolHit, 0, min(len(hits), query.Limit))
	for _, hit := range hits {
		if hit.Trust == schemas.MemoryTrustRunDerived {
			continue
		}
		if len(results) >= query.Limit {
			break
		}
		tags := hit.Tags
		if tags == nil {
			tags = []string{}
		}
		results = append(results, memoryToolHit{
			ID: hit.ID, Kind: hit.Kind, Portal: hit.Portal, Title: hit.Title,
			Snippet: boundPlanningMemorySnippet(hit.Snippet),
			Tags:    tags, Trust: hit.Trust, Provenance: hit.Provenance, Score: hit.Score,
		})
	}
	data, err := json.Marshal(memoryToolResult{
		ContentTrust: string(leaf.ContentTrustUntrusted), Results: results,
	})
	if err != nil {
		return memoryToolError(call.ID, planningMemoryToolUnavailable)
	}
	return l0.ToolCallResult{ID: call.ID, Success: true, Data: data}
}

func boundPlanningMemorySnippet(text string) string {
	fields := strings.Fields(text)
	if len(fields) > planningMemorySnippetTokens {
		text = strings.Join(fields[:planningMemorySnippetTokens], " ") + planningMemorySnippetEllipsis
	}
	if len(text) <= planningMemorySnippetBytes {
		return text
	}
	limit := max(planningMemorySnippetBytes-len(planningMemorySnippetEllipsis), 0)
	truncated := text[:limit]
	for truncated != "" && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + planningMemorySnippetEllipsis
}

func memoryToolError(id, message string) l0.ToolCallResult {
	return l0.ToolCallResult{ID: id, Success: false, Error: &message}
}

func parseMemoryToolQuery(params l0.ToolParams) (l0.MemoryQuery, error) {
	text := ""
	limit := 0
	for _, param := range params {
		switch param.Key {
		case planningParamQuery:
			if err := json.Unmarshal(param.Value, &text); err != nil {
				return l0.MemoryQuery{}, errors.New(planningMemoryToolQueryNeeded)
			}
		case planningParamLimit:
			var number float64
			if err := json.Unmarshal(param.Value, &number); err == nil && number > 0 {
				limit = int(number)
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return l0.MemoryQuery{}, errors.New(planningMemoryToolQueryNeeded)
	}
	if limit <= 0 {
		limit = planningMemoryDefaultLimit
	}
	if limit > planningMemoryMaxLimit {
		limit = planningMemoryMaxLimit
	}
	return l0.MemoryQuery{Text: text, Limit: limit}, nil
}

func brokerPathDenialEvents(
	dispatch []l0.ProviderToolCall, results []l0.ToolCallResult,
) ([]l0.PlanningLoopEvent, error) {
	events := make([]l0.PlanningLoopEvent, 0)
	for index, result := range results {
		if index >= len(dispatch) || result.Success || result.Error == nil ||
			*result.Error != l0.PathAccessDeniedMessage {
			continue
		}
		call := dispatch[index]
		event, err := l0.PathAccessDeniedEvent(call.Name, call.Input, *result.Error)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func (s *PlanningToolSession) complete(
	ctx context.Context, loop *l0.PlanningToolLoop, pending []l1.JournalInput,
	stopReason leaf.PlanningToolLoopStopReason,
) *planningSessionError {
	rounds, calls, promptTokens, completionTokens := loop.Progress()
	input, err := s.newInput(EventPlanningToolLoopCompleted, planningEventTarget,
		planningToolsCompletedPayload{
			Rounds: rounds, ToolCalls: calls, StopReason: string(stopReason),
			PromptTokens: promptTokens, CompletionTokens: completionTokens,
		})
	if err != nil {
		return &planningSessionError{
			text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
		}
	}
	inputs := append(slices.Clone(pending), input)
	if err := s.appendBatch(ctx, inputs); err != nil {
		return &planningSessionError{
			text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
		}
	}
	return nil
}

func (s *PlanningToolSession) abort(
	ctx context.Context, loop *l0.PlanningToolLoop, pending []l1.JournalInput,
	failure *planningSessionError,
) {
	if ctx.Err() != nil {
		failure = &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	rounds, calls, promptTokens, completionTokens := 0, 0, 0, 0
	if loop != nil {
		rounds, calls, promptTokens, completionTokens = loop.Progress()
	}
	input, err := s.newInput(EventPlanningToolLoopAborted, planningEventTarget,
		planningToolsAbortedPayload{
			Rounds: rounds, ToolCalls: calls, PromptTokens: promptTokens,
			CompletionTokens: completionTokens, Error: failure.text,
		})
	if err != nil {
		s.cfg.Logger.Warn(EventPlanningToolLoopAborted, fieldRunID, s.cfg.TraceID,
			fieldReasonCode, string(leaf.ProviderAuditUnavailable))
		return
	}
	inputs := append(slices.Clone(pending), input)
	if err := s.appendBatch(context.WithoutCancel(ctx), inputs); err != nil {
		s.cfg.Logger.Warn(EventPlanningToolLoopAborted, fieldRunID, s.cfg.TraceID,
			fieldReasonCode, string(leaf.ProviderAuditUnavailable))
	}
}

func (s *PlanningToolSession) eventInputs(
	pending []l1.JournalInput, events []l0.PlanningLoopEvent,
) ([]l1.JournalInput, *planningSessionError) {
	for _, event := range events {
		input, err := s.newRawInput(event.Type, event.Target, event.Payload)
		if err != nil {
			return pending, &planningSessionError{
				text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
			}
		}
		pending = append(pending, input)
	}
	return pending, nil
}

func (s *PlanningToolSession) newInput(action, target string, body any) (l1.JournalInput, error) {
	payload, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return l1.JournalInput{}, err
	}
	return s.newRawInput(action, target, payload)
}

func (s *PlanningToolSession) newRawInput(action, target string, payload []byte) (l1.JournalInput, error) {
	rowID, err := s.cfg.NewID()
	if err != nil || rowID == "" {
		return l1.JournalInput{}, errors.New("planning_tool_row_id_unavailable")
	}
	var targetPtr *string
	if target != "" {
		copied := target
		targetPtr = &copied
	}
	return l1.JournalInput{
		ID: rowID, TraceID: s.cfg.TraceID, Actor: daemonActor, ActionType: action,
		Target: targetPtr, Payload: payload, Timestamp: s.cfg.Clock().UTC(),
	}, nil
}

func (s *PlanningToolSession) appendBatch(ctx context.Context, inputs []l1.JournalInput) error {
	if len(inputs) == 0 {
		return nil
	}
	ack, err := s.cfg.Journal.AppendInputs(ctx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return errors.New("planning_tool_journal_ack_invalid")
	}
	return nil
}

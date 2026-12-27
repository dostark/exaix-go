package main

import (
	"fmt"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

// handleNativeResponse runs the permitted tool calls of a native reply and keeps one result for each call. A
// reply without tool calls completes the step.
func (l *reactLoop) handleNativeResponse(round l0.ProviderRoundResponse) (attempt.StepResult, bool) {
	parsed := l0.ParseNativeToolResponse(round)
	if parsed.IsComplete {
		return l.finish(execOutcomeCompleted, round.Content), true
	}
	permitted := min(len(parsed.Actions), l.task.MaxCallsPerTurn)
	if l.toolCalls+permitted > l.task.MaxToolCalls {
		return l.finish(execOutcomeFailed, fmt.Sprintf(agentExecuteToolBudgetFmt, l.task.MaxToolCalls)), true
	}
	results := make([]attempt.ToolResultEntry, len(parsed.Actions))
	for index, action := range parsed.Actions {
		result := coreToolFailure(l0.ToolCallLimitText)
		if index < permitted {
			result = l.runNativeCall(round.ToolCalls[index].ID, action)
		}
		if l.ctx.Err() != nil {
			return l.finish(execOutcomeFailed, coreContextErrorText(l.ctx.Err())), true
		}
		results[index] = attempt.ToolResultEntry{
			ID: round.ToolCalls[index].ID, Content: cutToolResult(executionToolResultContent(result)),
			IsError: !result.Success,
		}
	}
	l.results = results
	return attempt.StepResult{}, false
}

// runNativeCall runs one call. A call that cannot run gives an error result, so that the model can correct it.
func (l *reactLoop) runNativeCall(id string, action l0.ReactAction) l0.ToolResult {
	l.toolCalls++
	result := coreToolFailure(l0.ToolCallInvalidArgumentsText)
	if action.Params != nil {
		call := l0.ProviderToolCall{ID: id, Name: action.Tool, Input: action.Params}
		result = executeCoreTool(l.ctx, l.executor, call)
	}
	canonical, err := l0.CanonicalizeCoreExecutionCall(action.Tool, action.Params)
	if err != nil {
		canonical = l0.CanonicalizedToolCall{Name: action.Tool, Params: action.Params}
	}
	l.recordAction(action, canonical, result)
	return result
}

// cutToolResult keeps the start of a long result, marks the cut for the model and releases the rest.
func cutToolResult(text string) string {
	if len(text) <= attempt.MaxToolResultBytes {
		return text
	}
	end := attempt.MaxToolResultBytes - len(leaf.PlanningToolResultTruncatedSuffix)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + leaf.PlanningToolResultTruncatedSuffix
}

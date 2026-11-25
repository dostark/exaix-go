package l0

import (
	"strconv"

	"github.com/dostark/exaix-go/internal/schemas"
)

func textValue(text string) schemas.Value { return schemas.Value{Kind: schemas.KindString, Text: text} }

func intValue(number int) schemas.Value {
	return schemas.Value{Kind: schemas.KindInt, Number: strconv.Itoa(number)}
}

func progressHintValue(hint schemas.MilestoneProgressHint) schemas.Value {
	fields := map[string]schemas.Value{}
	if hint.StepsCompleted.IsSet() {
		fields["stepsCompleted"] = intValue(hint.StepsCompleted.Value)
	}
	if hint.StepsTotal.IsSet() {
		fields["stepsTotal"] = intValue(hint.StepsTotal.Value)
	}
	if hint.CurrentStepLabel.IsSet() {
		fields["currentStepLabel"] = textValue(hint.CurrentStepLabel.Value)
	}
	return schemas.Value{Kind: schemas.KindMap, Fields: fields}
}

// MilestoneStreamingEvent projects an execution milestone to a streaming event for the event bus.
// The caller supplies the event id and the timestamp, so the projection is a pure function.
func MilestoneStreamingEvent(
	milestone schemas.ExecutionMilestone, eventID, timestamp string,
) schemas.StreamingEvent {
	payload := map[string]schemas.Value{
		"milestoneId":       textValue(milestone.MilestoneID),
		"traceId":           textValue(milestone.TraceID),
		"milestoneType":     textValue(string(milestone.MilestoneType)),
		"requiresAttention": {Kind: schemas.KindBool, Bool: milestone.RequiresAttention},
		"occurredAt":        textValue(milestone.OccurredAt),
		"summary":           textValue(milestone.Summary),
	}
	if milestone.AttentionReason.IsSet() {
		payload["attentionReason"] = textValue(milestone.AttentionReason.Value)
	}
	if milestone.ProgressHint.IsSet() {
		payload["progressHint"] = progressHintValue(milestone.ProgressHint.Value)
	}
	return schemas.StreamingEvent{
		EventID: eventID, TraceID: milestone.TraceID, Timestamp: timestamp,
		Type: schemas.StreamingEventMilestone, Payload: payload,
	}
}

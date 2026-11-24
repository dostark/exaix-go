package schemas

const (
	// Config keys.
	keyEventID = "eventId"
	keyPayload = "payload"
)

// StreamingEventType names the event category of a live execution streaming event.
type StreamingEventType string

// StreamingEventType values are the closed set of streaming event types.
const (
	StreamingEventHeartbeat  StreamingEventType = "agent.heartbeat"
	StreamingEventMilestone  StreamingEventType = "milestone"
	StreamingEventToolStart  StreamingEventType = "tool.start"
	StreamingEventToolEnd    StreamingEventType = "tool.end"
	StreamingEventLLMStream  StreamingEventType = "llm.stream"
	StreamingEventFlowStatus StreamingEventType = "flow.status"
)

// ParseStreamingEventType validates a StreamingEventType string.
func ParseStreamingEventType(raw string) (StreamingEventType, error) {
	return parseLocalEnum("streaming event type", raw,
		StreamingEventHeartbeat, StreamingEventMilestone, StreamingEventToolStart,
		StreamingEventToolEnd, StreamingEventLLMStream, StreamingEventFlowStatus,
	)
}

// StreamingEvent is one live execution streaming event emitted over the event bus or SSE.
type StreamingEvent struct {
	EventID   string
	TraceID   string
	Timestamp string
	Type      StreamingEventType
	Payload   map[string]Value
}

func registerStreamingEventDecoders(registry map[string]Decoder) {
	registry["streaming_event.ZStreamingEvent"] = structuredDecoder(decodeStreamingEventValue)
}

func decodeStreamingEventValue(val Value, base Path) (StreamingEvent, error) {
	known := []string{keyEventID, keyTraceIDCamel, keyTimestampCamel, keyType, keyPayload}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return StreamingEvent{}, &ValidationError{Issues: issues}
	}
	var out StreamingEvent
	out.EventID, issues = requireUUID(kept, keyEventID, base, issues)
	out.TraceID, issues = requireString(kept, keyTraceIDCamel, base, issues)
	out.Timestamp, issues = requireDateTime(kept, keyTimestampCamel, base, issues)
	out.Type, issues = requireEnum(kept, keyType, ParseStreamingEventType, base, issues)
	out.Payload, issues = requireObjectMap(kept, keyPayload, base, issues)
	if len(issues) > 0 {
		return StreamingEvent{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

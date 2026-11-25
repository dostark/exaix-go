package l0

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/dostark/exaix-go/internal/leaf"
)

// LogContext carries the correlation fields of a log entry. Extra holds any further scalar keys.
type LogContext struct {
	TraceID       *string
	RequestID     *string
	UserID        *string
	AgentRole     *string
	Portal        *string
	SessionID     *string
	CorrelationID *string
	Operation     *string
	Step          *int64
	Extra         map[string]json.RawMessage
}

type logContextFields struct {
	TraceID       *string `json:"trace_id,omitzero"`
	RequestID     *string `json:"request_id,omitzero"`
	UserID        *string `json:"user_id,omitzero"`
	AgentRole     *string `json:"agent_role,omitzero"`
	Portal        *string `json:"portal,omitzero"`
	SessionID     *string `json:"session_id,omitzero"`
	CorrelationID *string `json:"correlation_id,omitzero"`
	Operation     *string `json:"operation,omitzero"`
	Step          *int64  `json:"step,omitzero"`
}

// MarshalJSON writes the known fields and then the extra keys.
func (c LogContext) MarshalJSON() ([]byte, error) {
	known, err := json.Marshal(logContextFields{
		TraceID: c.TraceID, RequestID: c.RequestID, UserID: c.UserID, AgentRole: c.AgentRole,
		Portal: c.Portal, SessionID: c.SessionID, CorrelationID: c.CorrelationID,
		Operation: c.Operation, Step: c.Step,
	})
	if err != nil {
		return nil, err
	}
	merged := map[string]json.RawMessage{}
	if err := json.Unmarshal(known, &merged); err != nil {
		return nil, err
	}
	maps.Copy(merged, c.Extra)
	return json.Marshal(merged)
}

// UnmarshalJSON reads the known fields and keeps every other scalar key in Extra.
func (c *LogContext) UnmarshalJSON(data []byte) error {
	var fields logContextFields
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	var known map[string]json.RawMessage
	if err := json.Unmarshal(mustMarshal(fields), &known); err != nil {
		return err
	}
	extra := map[string]json.RawMessage{}
	for key, raw := range all {
		if _, isKnown := known[key]; isKnown {
			continue
		}
		if !isScalarJSON(raw) {
			return fmt.Errorf("log context key %q is not a scalar", key)
		}
		extra[key] = raw
	}
	*c = LogContext{
		TraceID: fields.TraceID, RequestID: fields.RequestID, UserID: fields.UserID, AgentRole: fields.AgentRole,
		Portal: fields.Portal, SessionID: fields.SessionID, CorrelationID: fields.CorrelationID,
		Operation: fields.Operation, Step: fields.Step,
	}
	if len(extra) > 0 {
		c.Extra = extra
	}
	return nil
}

func mustMarshal(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		return []byte("{}")
	}
	return data
}

func isScalarJSON(raw json.RawMessage) bool {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	switch value.(type) {
	case string, float64, bool:
		return true
	default:
		return false
	}
}

// LogPerformance holds the performance measures of one log entry.
type LogPerformance struct {
	DurationMs *float64 `json:"duration_ms,omitzero"`
	MemoryMB   *float64 `json:"memory_mb,omitzero"`
	CPUPercent *float64 `json:"cpu_percent,omitzero"`
}

// LogError holds the error information of one log entry.
type LogError struct {
	Name    string  `json:"name"`
	Message string  `json:"message"`
	Stack   *string `json:"stack,omitzero"`
	Code    *string `json:"code,omitzero"`
}

// StructuredLogEntry is one structured log line.
type StructuredLogEntry struct {
	Timestamp   string                     `json:"timestamp"`
	Level       leaf.LogLevel              `json:"level"`
	Message     string                     `json:"message"`
	Context     LogContext                 `json:"context"`
	Metadata    map[string]json.RawMessage `json:"metadata,omitzero"`
	Error       *LogError                  `json:"error,omitzero"`
	Performance *LogPerformance            `json:"performance,omitzero"`
}

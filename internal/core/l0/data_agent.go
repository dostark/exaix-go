package l0

import "github.com/dostark/exaix-go/internal/leaf"

// AgentHealthData reports the health of one agent.
type AgentHealthData struct {
	Status leaf.AgentHealth `json:"status"`
	Issues []string         `json:"issues"`
	Uptime float64          `json:"uptime"`
}

// AgentLogEntry is one log line of an agent.
type AgentLogEntry struct {
	Timestamp string        `json:"timestamp"`
	Level     leaf.LogLevel `json:"level"`
	Message   string        `json:"message"`
	TraceID   *string       `json:"traceId,omitzero"`
}

// AgentStatusItem is one agent row of the status view.
type AgentStatusItem struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Model         string   `json:"model"`
	Status        string   `json:"status"`
	LastActivity  string   `json:"lastActivity"`
	Capabilities  []string `json:"capabilities"`
	DefaultSkills []string `json:"defaultSkills"`
}

// DaemonStatus reports the state of the daemon process.
type DaemonStatus struct {
	Running                bool    `json:"running"`
	PID                    *int64  `json:"pid,omitzero"`
	Uptime                 *string `json:"uptime,omitzero"`
	Version                string  `json:"version"`
	WorkspaceSchemaVersion string  `json:"workspace_schema_version"`
}

// ArchiveEntry is one archived trace.
type ArchiveEntry struct {
	TraceID    string `json:"trace_id"`
	AgentRole  string `json:"agent_role"`
	Status     string `json:"status"`
	ArchivedAt string `json:"archived_at"`
}

// RecordedCallSite locates one recorded model call inside a scenario.
type RecordedCallSite struct {
	ScenarioID string  `json:"scenarioId"`
	StepID     string  `json:"stepId"`
	FlowStepID *string `json:"flowStepId,omitzero"`
	CallIndex  int64   `json:"callIndex"`
}

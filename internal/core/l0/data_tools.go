package l0

import (
	"encoding/json"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ToolParameterSchema describes one tool parameter.
type ToolParameterSchema struct {
	Type        string                         `json:"type"`
	Description *string                        `json:"description,omitzero"`
	Enum        []string                       `json:"enum,omitzero"`
	Items       *ToolParameterSchema           `json:"items,omitzero"`
	Properties  map[string]ToolParameterSchema `json:"properties,omitzero"`
	Required    []string                       `json:"required,omitzero"`
}

// ToolSchema describes the parameter object of a tool.
type ToolSchema struct {
	Type       string                         `json:"type"`
	Properties map[string]ToolParameterSchema `json:"properties"`
	Required   []string                       `json:"required,omitzero"`
}

// Tool is the definition of one tool that an agent can call.
// AciDoc holds the guidance block, which the schemas AciDoc decoder validates.
type Tool struct {
	Name              string                    `json:"name"`
	Description       string                    `json:"description"`
	Parameters        ToolSchema                `json:"parameters"`
	NativeDescription *string                   `json:"nativeDescription,omitzero"`
	AciDoc            json.RawMessage           `json:"aciDoc,omitzero"`
	SideEffectScope   *leaf.ToolSideEffectScope `json:"sideEffectScope,omitzero"`
}

// ToolResult is the outcome of one tool call.
type ToolResult struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitzero"`
	Error   *string         `json:"error,omitzero"`
}

// SharedToolOperation names one operation that the tool registry and the MCP export share.
type SharedToolOperation struct {
	Canonical         string `json:"canonical"`
	ToolNameMember    string `json:"toolNameMember"`
	McpToolNameMember string `json:"mcpToolNameMember"`
}

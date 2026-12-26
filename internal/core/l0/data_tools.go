package l0

import "github.com/dostark/exaix-go/internal/leaf"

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
type Tool struct {
	Name              string                    `json:"name"`
	Description       string                    `json:"description"`
	Parameters        ToolSchema                `json:"parameters"`
	NativeDescription *string                   `json:"nativeDescription,omitzero"`
	SideEffectScope   *leaf.ToolSideEffectScope `json:"sideEffectScope,omitzero"`
	// AciDoc is prompt guidance only. The provider form of the tool does not have it.
	AciDoc *AciDoc `json:"-"`
}

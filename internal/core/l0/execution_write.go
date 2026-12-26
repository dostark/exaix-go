package l0

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/leaf"
)

var (
	errAmbiguousToolParam = errors.New("ambiguous parameter aliases in one call")
	errToolOverwriteType  = errors.New("overwrite must be a boolean")
)

// ExecutionWriteCall identifies one write of an execution tool. Scope and confirmation both use it.
type ExecutionWriteCall struct {
	Tool string
	// Source is set only for move_file and copy_file.
	Source string
	Target string
	// Overwrite is set only for move_file and copy_file.
	Overwrite bool
}

// IsExecutionWriteTool reports whether a canonical name is an execution tool that changes the work tree.
func IsExecutionWriteTool(name string) bool {
	for _, tool := range CoreExecutionTools() {
		if tool.Name == name {
			return tool.SideEffectScope != nil && *tool.SideEffectScope == leaf.ToolSideEffectPortal
		}
	}
	return false
}

// ExecutionWriteCallOf returns the write of one tool call. The result ok is false for a read-only tool.
// The paths are the raw values. The caller validates them. Give the call before canonicalization:
// canonicalization drops the second alias of one parameter, and this function must refuse that call.
func ExecutionWriteCallOf(tool string, params ToolParams) (call ExecutionWriteCall, ok bool, err error) {
	definition, found := coreExecutionToolByName(tool)
	if !found {
		return ExecutionWriteCall{}, false, ErrUnsupportedExecutionTool
	}
	if !IsExecutionWriteTool(definition.Name) {
		return ExecutionWriteCall{}, false, nil
	}
	canonical, err := CanonicalizeCoreExecutionCall(tool, params)
	if err != nil {
		return ExecutionWriteCall{}, false, err
	}
	if ambiguousToolParams(definition, params, canonical.Params) {
		return ExecutionWriteCall{}, false, errAmbiguousToolParam
	}
	call = ExecutionWriteCall{Tool: definition.Name}
	sourceKey, targetKey := "", toolParamPath
	switch definition.Name {
	case string(leaf.ToolMoveFile):
		sourceKey, targetKey = toolParamFrom, toolParamTo
	case string(leaf.ToolCopyFile):
		sourceKey, targetKey = toolParamSource, toolParamDestination
	}
	if call.Target, err = requiredToolString(canonical.Params, targetKey); err != nil {
		return ExecutionWriteCall{}, false, err
	}
	if sourceKey == "" {
		return call, true, nil
	}
	if call.Source, err = requiredToolString(canonical.Params, sourceKey); err != nil {
		return ExecutionWriteCall{}, false, err
	}
	if call.Overwrite, err = toolOverwrite(canonical.Params); err != nil {
		return ExecutionWriteCall{}, false, err
	}
	return call, true, nil
}

// ambiguousToolParams reports whether a call gives one accepted parameter twice. An alias beside its
// canonical key is not ambiguous, because the canonical key wins.
func ambiguousToolParams(tool Tool, params, canonical ToolParams) bool {
	accepted := toolParamNames(tool)
	perTool := leaf.ToolParamAliases()[tool.Name]
	seen := make(map[string]struct{}, len(params))
	for _, param := range params {
		target, alias := paramTarget(param.Key, perTool, accepted)
		if !alias {
			continue
		}
		if params.has(target) {
			continue
		}
		if _, duplicate := seen[target]; duplicate {
			return true
		}
		seen[target] = struct{}{}
	}
	clear(seen)
	for _, param := range canonical {
		if _, duplicate := seen[param.Key]; duplicate {
			return true
		}
		seen[param.Key] = struct{}{}
	}
	return false
}

func toolParamNames(tool Tool) map[string]struct{} {
	names := make(map[string]struct{}, len(tool.Parameters.Properties))
	for key := range tool.Parameters.Properties {
		names[key] = struct{}{}
	}
	return names
}

func requiredToolString(params ToolParams, key string) (string, error) {
	for _, param := range params {
		if param.Key != key {
			continue
		}
		var value *string
		if json.Unmarshal(param.Value, &value) == nil && value != nil {
			return *value, nil
		}
		break
	}
	return "", fmt.Errorf("parameter %q must be a string", key)
}

func toolOverwrite(params ToolParams) (bool, error) {
	for _, param := range params {
		if param.Key != toolParamOverwrite {
			continue
		}
		var value *bool
		if json.Unmarshal(param.Value, &value) != nil {
			return false, errToolOverwriteType
		}
		return value != nil && *value, nil
	}
	return false, nil
}

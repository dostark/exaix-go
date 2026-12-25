package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/dostark/exaix-go/internal/leaf"
)

// Code points that decide the JavaScript trim set. U+FEFF is removed and U+0085 is kept.
const (
	byteOrderMark = 0xFEFF
	nextLine      = 0x85
)

// isJSWhitespace reports whether JavaScript String.prototype.trim removes the rune.
func isJSWhitespace(r rune) bool {
	if r == byteOrderMark {
		return true
	}
	if r == nextLine {
		return false
	}
	return unicode.IsSpace(r) || unicode.Is(unicode.Zs, r)
}

func jsTrim(value string) string {
	return strings.TrimFunc(value, isJSWhitespace)
}

// retiredNativeNames lists retired native tool names that have no rename.
func retiredNativeNames() []string {
	return []string{"dependents", "list_symbols", "who_depends_on", "deno_task", "exaix_portal_symbols"}
}

// excludedNativeNames lists retired native tool names and aliases that are rejected.
func excludedNativeNames() []string {
	retired := leaf.RetiredToolRenames()
	names := append(make([]string, 0, len(retired)+len(retiredNativeNames())), retiredNativeNames()...)
	for name := range retired {
		names = append(names, name)
	}
	return names
}

func isCanonicalToolName(name string) bool {
	if _, err := leaf.ParseToolName(name); err == nil {
		return true
	}
	_, err := leaf.ParseMCPToolName(name)
	return err == nil
}

// IsRejectedNativeToolName reports whether name is a rejected native tool spelling.
// A case or whitespace variant of a native name counts, and so does a retired native name or alias.
func IsRejectedNativeToolName(name string) bool {
	native := leaf.NativeToolNames()
	if slices.Contains(native, name) {
		return false
	}
	normalized := strings.ToLower(jsTrim(name))
	if slices.Contains(excludedNativeNames(), normalized) {
		return true
	}
	for _, candidate := range native {
		if strings.ToLower(candidate) == normalized {
			return true
		}
	}
	return false
}

// RetiredToolRenameHint returns the replacement hint of a renamed control-plane tool.
// Case and whitespace variants of the old name count. The second result is false when no rename applies.
func RetiredToolRenameHint(name string) (string, bool) {
	normalized := strings.ToLower(jsTrim(name))
	replacement, ok := leaf.RetiredToolRenames()[normalized]
	if !ok {
		return "", false
	}
	return fmt.Sprintf("Use '%s' instead of '%s'.", replacement, normalized), true
}

// RetiredToolRenameSuffix returns the first rename hint among names, with a leading space, or an empty string.
func RetiredToolRenameSuffix(names []string) string {
	for _, name := range names {
		if hint, ok := RetiredToolRenameHint(name); ok {
			return " " + hint
		}
	}
	return ""
}

// InvalidNativeToolNamesMessage returns the validation message for a tool list with a rejected native tool.
func InvalidNativeToolNamesMessage(names []string) string {
	return leaf.InvalidNativeToolNameMessage + "." + RetiredToolRenameSuffix(names)
}

// CanonicalizeToolName maps a tool name or alias to its canonical name. An unknown name is returned unchanged.
// A case or whitespace variant of a native name does not normalize.
func CanonicalizeToolName(name string) string {
	if isCanonicalToolName(name) {
		return name
	}
	key := strings.ToLower(jsTrim(name))
	if slices.Contains(leaf.NativeToolNames(), key) {
		return name
	}
	if isCanonicalToolName(key) {
		return key
	}
	if alias, ok := leaf.ToolAliases()[key]; ok {
		return alias["canonical"]
	}
	return name
}

// ToolParam is one named parameter of a tool call. A list keeps the order of the keys.
type ToolParam struct {
	Key   string
	Value json.RawMessage
}

// ToolParams is an ordered JSON object of tool call parameters.
type ToolParams []ToolParam

// MarshalJSON writes the parameters as a JSON object in key order.
func (p ToolParams) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, param := range p {
		if i > 0 {
			out.WriteByte(',')
		}
		key, err := json.Marshal(param.Key)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(param.Value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// UnmarshalJSON reads a JSON object and keeps the order of its keys.
func (p *ToolParams) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	first, err := decoder.Token()
	if err != nil {
		return err
	}
	if delim, ok := first.(json.Delim); !ok || delim != '{' {
		return errors.New("tool parameters must be a JSON object")
	}
	params := ToolParams{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return err
		}
		key, _ := keyToken.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		params = append(params, ToolParam{Key: key, Value: value})
	}
	*p = params
	return nil
}

func (p ToolParams) has(key string) bool {
	return slices.ContainsFunc(p, func(param ToolParam) bool { return param.Key == key })
}

// RenamedParam records one parameter key that canonicalization renamed.
type RenamedParam struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// CanonicalizedToolCall is a tool call after alias translation.
type CanonicalizedToolCall struct {
	Name          string         `json:"name"`
	Params        ToolParams     `json:"params"`
	Rewritten     bool           `json:"rewritten"`
	RequestedName string         `json:"requestedName"`
	RenamedParams []RenamedParam `json:"renamedParams"`
	DroppedParams []string       `json:"droppedParams"`
}

// paramTarget resolves the canonical key that an alias parameter renames to, or false to keep it.
// A nil accepted set means that the tool declares no parameters, so only per-tool aliases apply.
func paramTarget(key string, perTool map[string]string, accepted map[string]struct{}) (string, bool) {
	if _, ok := accepted[key]; ok {
		return "", false
	}
	if target, ok := perTool[key]; ok {
		if _, accepts := accepted[target]; accepted == nil || accepts {
			return target, true
		}
		return "", false
	}
	if target, ok := leaf.CommonParamAliases()[key]; ok && accepted != nil {
		if _, accepts := accepted[target]; accepts {
			return target, true
		}
	}
	return "", false
}

// CanonicalizeToolCall canonicalizes a tool name and renames alias parameter keys without changing values.
// When a canonical key and its alias are both present, the canonical value wins and the alias key is dropped.
func CanonicalizeToolCall(name string, params ToolParams, accepted map[string]struct{}) CanonicalizedToolCall {
	canonicalName := CanonicalizeToolName(name)
	perTool := leaf.ToolParamAliases()[canonicalName]
	out := ToolParams{}
	renamed := []RenamedParam{}
	dropped := []string{}
	for _, param := range params {
		target, rename := paramTarget(param.Key, perTool, accepted)
		switch {
		case !rename:
			out = append(out, param)
		case params.has(target) || out.has(target):
			dropped = append(dropped, param.Key)
		default:
			out = append(out, ToolParam{Key: target, Value: param.Value})
			renamed = append(renamed, RenamedParam{From: param.Key, To: target})
		}
	}
	return CanonicalizedToolCall{
		Name:          canonicalName,
		Params:        out,
		Rewritten:     canonicalName != name || len(renamed) > 0 || len(dropped) > 0,
		RequestedName: name,
		RenamedParams: renamed,
		DroppedParams: dropped,
	}
}

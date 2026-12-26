package schemas

import (
	"fmt"
)

const (
	keyService             = "service"
	keyServiceModelID      = "service_model_id"
	serviceModelIDPattern  = `^[A-Za-z0-9._:/@-]+$`
	bindingSelectorPattern = `^(default|judge|judge:[A-Za-z0-9._-]+|role:[a-z0-9-]+|` +
		`flow:[A-Za-z0-9._*-]+(/step:[A-Za-z0-9._*-]+)?)$`
)

// BindingTransport classifies whether a model service is cloud or local.
type BindingTransport string

// BindingTransport values match the kept reference strings.
const (
	BindingTransportCloud BindingTransport = "cloud"
	BindingTransportLocal BindingTransport = "local"
)

// ParseBindingTransport validates a BindingTransport string.
func ParseBindingTransport(raw string) (BindingTransport, error) {
	switch BindingTransport(raw) {
	case BindingTransportCloud, BindingTransportLocal:
		return BindingTransport(raw), nil
	default:
		return "", fmt.Errorf("invalid binding transport %q", raw)
	}
}

// BindingInterface classifies whether a model service uses an API or CLI interface.
type BindingInterface string

// BindingInterface values match the kept reference strings.
const (
	BindingInterfaceAPI BindingInterface = "api"
	BindingInterfaceCLI BindingInterface = "cli"
)

// ParseBindingInterface validates a BindingInterface string.
func ParseBindingInterface(raw string) (BindingInterface, error) {
	switch BindingInterface(raw) {
	case BindingInterfaceAPI, BindingInterfaceCLI:
		return BindingInterface(raw), nil
	default:
		return "", fmt.Errorf("invalid binding interface %q", raw)
	}
}

// BindingSpec holds partial model-binding constraints for a selector.
type BindingSpec struct {
	Service        Field[string]
	ModelProvider  Field[string]
	Model          Field[string]
	ServiceModelID Field[string]
	Transport      Field[BindingTransport]
	Interface      Field[BindingInterface]
	Effort         Field[EffortDeclaration]
	Thinking       Field[ThinkingDeclaration]
}

func decodeBindingSpecValue(val Value, base Path) (BindingSpec, error) {
	known := []string{
		keyService, keyModelProvider, keyModel, keyServiceModelID,
		keyTransport, keyInterface, keyEffort, keyThinking,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return BindingSpec{}, &ValidationError{Issues: issues}
	}
	var out BindingSpec
	out.Service, issues = optionalPatternField(kept, keyService, bindingIDPattern, base, issues)
	out.ModelProvider, issues = optionalPatternField(kept, keyModelProvider, bindingIDPattern, base, issues)
	out.Model, issues = optionalPatternField(kept, keyModel, canonicalModelPattern, base, issues)
	out.ServiceModelID, issues = optionalPatternField(kept, keyServiceModelID, serviceModelIDPattern, base, issues)
	out.Transport, issues = optionalEnumField(kept, keyTransport, ParseBindingTransport, base, issues)
	out.Interface, issues = optionalEnumField(kept, keyInterface, ParseBindingInterface, base, issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortDeclaration, base, issues)
	if tv, ok := kept[keyThinking]; ok {
		td, tIssues := decodeThinkingDeclarationValue(tv, base.Append(KeySeg(keyThinking)))
		if len(tIssues) > 0 {
			issues = append(issues, tIssues...)
		} else {
			out.Thinking = Set(td)
		}
	}
	if len(issues) > 0 {
		return BindingSpec{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBindingsTableValue(val Value, base Path) (map[string]BindingSpec, error) {
	if val.Kind != KindMap {
		return nil, &ValidationError{Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}}}
	}
	out := make(map[string]BindingSpec, len(val.Fields))
	var issues []Issue
	for _, k := range sortedKeys(val.Fields) {
		v := val.Fields[k]
		kp := base.Append(KeySeg(k))
		if !matchesPattern(bindingSelectorPattern, k) {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidString, Message: msgInvalidPattern})
			continue
		}
		spec, err := decodeBindingSpecValue(v, kp)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out[k] = spec
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return out, nil
}

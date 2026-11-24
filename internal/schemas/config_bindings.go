package schemas

import (
	"fmt"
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

// BindingField names one assignable field of a model binding.
type BindingField string

// BindingField values match the kept reference strings.
const (
	BindingFieldService        BindingField = keyService
	BindingFieldModelProvider  BindingField = keyModelProvider
	BindingFieldModel          BindingField = keyModel
	BindingFieldServiceModelID BindingField = keyServiceModelID
	BindingFieldTransport      BindingField = keyTransport
	BindingFieldInterface      BindingField = keyInterface
	BindingFieldEffort         BindingField = keyEffort
	BindingFieldThinking       BindingField = keyThinking
)

// ParseBindingField validates a BindingField string.
func ParseBindingField(raw string) (BindingField, error) {
	switch BindingField(raw) {
	case BindingFieldService, BindingFieldModelProvider, BindingFieldModel, BindingFieldServiceModelID,
		BindingFieldTransport, BindingFieldInterface, BindingFieldEffort, BindingFieldThinking:
		return BindingField(raw), nil
	default:
		return "", fmt.Errorf("invalid binding field %q", raw)
	}
}

// ParsePinnableBindingField validates a BindingField allowed in StepPin.
func ParsePinnableBindingField(raw string) (BindingField, error) {
	f, err := ParseBindingField(raw)
	if err != nil {
		return "", err
	}
	if f == BindingFieldEffort || f == BindingFieldThinking {
		return "", fmt.Errorf("binding field %q cannot be pinned", raw)
	}
	return f, nil
}

// PinReason names why a flow step pins binding fields.
type PinReason string

// PinReason values match the kept reference strings.
const (
	PinReasonProviderQualification PinReason = "provider-qualification"
	PinReasonWireCompatRegression  PinReason = "wire-compat-regression"
	PinReasonPricingTable          PinReason = "pricing-table"
	PinReasonCapabilityGate        PinReason = "capability-gate"
	PinReasonCompliance            PinReason = "compliance"
)

// ParsePinReason validates a PinReason string.
func ParsePinReason(raw string) (PinReason, error) {
	switch PinReason(raw) {
	case PinReasonProviderQualification, PinReasonWireCompatRegression,
		PinReasonPricingTable, PinReasonCapabilityGate, PinReasonCompliance:
		return PinReason(raw), nil
	default:
		return "", fmt.Errorf("invalid pin reason %q", raw)
	}
}

// BindingLayer identifies the precedence layer that supplied a binding field.
type BindingLayer string

// BindingLayer values match the kept reference strings.
const (
	BindingLayerFlow    BindingLayer = "flow"
	BindingLayerConfig  BindingLayer = "config"
	BindingLayerOverlay BindingLayer = keyOverlay
	BindingLayerRun     BindingLayer = "run"
	BindingLayerCLI     BindingLayer = "cli"
)

// ParseBindingLayer validates a BindingLayer string.
func ParseBindingLayer(raw string) (BindingLayer, error) {
	switch BindingLayer(raw) {
	case BindingLayerFlow, BindingLayerConfig, BindingLayerOverlay, BindingLayerRun, BindingLayerCLI:
		return BindingLayer(raw), nil
	default:
		return "", fmt.Errorf("invalid binding layer %q", raw)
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

// Has reports whether the spec sets field.
func (b BindingSpec) Has(field BindingField) bool {
	switch field {
	case BindingFieldService:
		return b.Service.IsSet()
	case BindingFieldModelProvider:
		return b.ModelProvider.IsSet()
	case BindingFieldModel:
		return b.Model.IsSet()
	case BindingFieldServiceModelID:
		return b.ServiceModelID.IsSet()
	case BindingFieldTransport:
		return b.Transport.IsSet()
	case BindingFieldInterface:
		return b.Interface.IsSet()
	case BindingFieldEffort:
		return b.Effort.IsSet()
	case BindingFieldThinking:
		return b.Thinking.IsSet()
	}
	return false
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

func registerBindingDecoders(registry map[string]Decoder) {
	registry["model_binding.BindingTransportSchema"] = stringEnumDecoder(ParseBindingTransport)
	registry["model_binding.ModelCapabilitySchema"] = stringEnumDecoder(ParseModelCapability)
	registry["model_binding.PinReasonSchema"] = stringEnumDecoder(ParsePinReason)
	registry["model_binding.BindingFieldSchema"] = stringEnumDecoder(ParseBindingField)
	registry["model_binding.ServiceHeadersSchema"] = structuredDecoder(decodeServiceHeadersValue)
	registry["model_binding.BindingSpecSchema"] = structuredDecoder(decodeBindingSpecValue)
	registry["model_binding.BindingsTableSchema"] = structuredDecoder(decodeBindingsTableValue)
	registry["model_binding.CatalogServiceSchema"] = structuredDecoder(decodeCatalogServiceValue)
	registry["model_binding.BindingCatalogSchema"] = structuredDecoder(decodeBindingCatalogValue)
	registry["model_binding.BindingOverlaySchema"] = structuredDecoder(decodeBindingOverlayValue)
	registry["model_binding.StepPinSchema"] = structuredDecoder(decodeStepPinValue)
	registry["model_binding.BindOneOffSchema"] = structuredDecoder(decodeBindOneOffValue)
	registry["model_binding.BindingLockSchema"] = structuredDecoder(decodeBindingLockValue)
	registry["model_binding.RunBindingsFileSchema"] = structuredDecoder(decodeRunBindingsFileValue)
}

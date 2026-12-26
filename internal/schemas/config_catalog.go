package schemas

import "fmt"

const (
	keyAdapter = "adapter"
)

const (
	// Config keys.
	keyContextWindow   = "context_window"
	keyCapabilities    = "capabilities"
	keyRequiresOptin   = "requires_optin"
	keyServes          = "serves"
	keyDailyCostCapUSD = "daily_cost_cap_usd"
	keyServices        = "services"
	keyPreferences     = "preferences"

	// Patterns.
	serviceHeaderNamePattern       = `^(?:x-[a-z0-9-]{1,64}|user-agent)$`
	serviceHeaderCredentialPattern = `key|token|auth|secret|password|cookie|credential`
	serviceHeaderValuePattern      = `^[\x20-\x7e]{1,256}$`

	// Service headers.
	serviceHeaderMaxCount = 8
)

// ModelCapability names a capability declared on a catalog model.
type ModelCapability string

// ModelCapability values match the kept reference strings.
const (
	ModelCapabilityNativeTools ModelCapability = "native_tools"
	ModelCapabilityThinking    ModelCapability = keyThinking
	ModelCapabilityEffort      ModelCapability = keyEffort
)

// ParseModelCapability validates a ModelCapability string.
func ParseModelCapability(raw string) (ModelCapability, error) {
	switch ModelCapability(raw) {
	case ModelCapabilityNativeTools, ModelCapabilityThinking, ModelCapabilityEffort:
		return ModelCapability(raw), nil
	default:
		return "", fmt.Errorf("invalid model capability %q", raw)
	}
}

// CatalogModel describes a canonical model entry in a binding catalog.
type CatalogModel struct {
	ModelProvider string
	ContextWindow Field[int]
	Capabilities  []ModelCapability
}

// CatalogService describes a model-serving provider in a binding catalog.
type CatalogService struct {
	Adapter               string
	Profile               Field[string]
	Endpoint              Field[string]
	AllowInsecureLoopback Field[bool]
	SupportsToolChoice    Field[bool]
	Headers               map[string]string
	HasHeaders            bool
	Transport             BindingTransport
	Interface             BindingInterface
	KeyEnv                Field[string]
	RequiresOptin         Field[string]
	Tool                  Field[SessionTool]
	Serves                map[string]string
	DailyCostCapUSD       Field[float64]
}

// BindingCatalog holds models, services, and provider preferences.
type BindingCatalog struct {
	Models      map[string]CatalogModel
	Services    map[string]CatalogService
	Preferences map[string][]string
}

func decodeServiceHeadersValue(val Value, base Path) (map[string]string, error) {
	if val.Kind != KindMap {
		return nil, &ValidationError{Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}}}
	}
	out := make(map[string]string, len(val.Fields))
	var issues []Issue
	for _, k := range sortedKeys(val.Fields) {
		v := val.Fields[k]
		kp := base.Append(KeySeg(k))
		if !matchesPattern(serviceHeaderNamePattern, k) {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidString, Message: msgInvalidPattern})
			continue
		}
		if matchesPattern(serviceHeaderCredentialPattern, k) {
			issues = append(issues, Issue{
				Path: kp, Code: IssueCustom, Message: "a header name must not carry a credential",
			})
			continue
		}
		s, errs := validatePatternString(v, serviceHeaderValuePattern, kp)
		if len(errs) > 0 {
			issues = append(issues, errs...)
			continue
		}
		out[k] = s
	}
	if len(val.Fields) > serviceHeaderMaxCount {
		issues = append(issues, Issue{
			Path: base, Code: IssueCustom, Message: fmt.Sprintf("at most %d headers", serviceHeaderMaxCount),
		})
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeCatalogModelValue(val Value, base Path) (CatalogModel, []Issue) {
	known := []string{keyModelProvider, keyContextWindow, keyCapabilities}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return CatalogModel{}, issues
	}
	var out CatalogModel
	out.ModelProvider, issues = requirePatternString(kept, keyModelProvider, bindingIDPattern, base, issues)
	out.ContextWindow, issues = optionalIntField(kept, keyContextWindow, minInt(1), base, issues)
	if cv, ok := kept[keyCapabilities]; ok {
		p := base.Append(KeySeg(keyCapabilities))
		if cv.Kind != KindList {
			issues = append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
		} else {
			caps := make([]ModelCapability, 0, len(cv.Items))
			for i, item := range cv.Items {
				c, err := parseEnumField(item, p.Append(IndexSeg(i)), ParseModelCapability)
				if err != nil {
					issues = append(issues, extractIssues(err)...)
					continue
				}
				caps = append(caps, c)
			}
			out.Capabilities = caps
		}
	}
	return out, issues
}

func decodeCatalogServiceValue(val Value, base Path) (CatalogService, error) {
	known := []string{
		keyAdapter, keyProfile, keyEndpoint, keyAllowInsecureLoopback, keySupportsToolChoice,
		keyHeaders, keyTransport, keyInterface, keyKeyEnv, keyRequiresOptin,
		keyTool, keyServes, keyDailyCostCapUSD,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return CatalogService{}, &ValidationError{Issues: issues}
	}
	var out CatalogService
	out.Adapter, issues = requireNonEmptyString(kept, keyAdapter, base, issues)
	out.Profile, issues = optionalNonEmptyStringField(kept, keyProfile, base, issues)
	out.Endpoint, issues = optionalURLField(kept, keyEndpoint, base, issues)
	out.AllowInsecureLoopback, issues = optionalBoolField(kept, keyAllowInsecureLoopback, base, issues)
	out.SupportsToolChoice, issues = optionalBoolField(kept, keySupportsToolChoice, base, issues)
	if hv, ok := kept[keyHeaders]; ok {
		hdrs, hErr := decodeServiceHeadersValue(hv, base.Append(KeySeg(keyHeaders)))
		if hErr != nil {
			issues = append(issues, extractIssues(hErr)...)
		} else {
			out.Headers = hdrs
			out.HasHeaders = true
		}
	}
	out.Transport, issues = requireEnum(kept, keyTransport, ParseBindingTransport, base, issues)
	out.Interface, issues = requireEnum(kept, keyInterface, ParseBindingInterface, base, issues)
	out.KeyEnv, issues = optionalPatternField(kept, keyKeyEnv, envVarNamePattern, base, issues)
	out.RequiresOptin, issues = optionalPatternField(kept, keyRequiresOptin, envVarNamePattern, base, issues)
	out.Tool, issues = optionalEnumField(kept, keyTool, ParseSessionTool, base, issues)
	out.Serves, issues = requireNonEmptyStringMap(kept, keyServes, base, issues)
	out.DailyCostCapUSD, issues = optionalFloatField(kept, keyDailyCostCapUSD, posFloat(), base, issues)
	if len(issues) > 0 {
		return CatalogService{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBindingCatalogValue(val Value, base Path) (BindingCatalog, error) {
	known := []string{keyModels, keyServices, keyPreferences}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return BindingCatalog{}, &ValidationError{Issues: issues}
	}
	var out BindingCatalog
	out.Models, issues = decodeCatalogModelsMap(kept, base, issues)
	out.Services, issues = decodeCatalogServicesMap(kept, base, issues)
	out.Preferences, issues = decodeCatalogPreferencesMap(kept, base, issues)
	if len(issues) > 0 {
		return BindingCatalog{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeCatalogModelsMap(
	fields map[string]Value,
	base Path,
	issues []Issue,
) (map[string]CatalogModel, []Issue) {
	mv, ok := fields[keyModels]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(keyModels))
	if mv.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]CatalogModel, len(mv.Fields))
	for _, k := range sortedKeys(mv.Fields) {
		v := mv.Fields[k]
		kp := p.Append(KeySeg(k))
		if !matchesPattern(canonicalModelPattern, k) {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidString, Message: msgInvalidPattern})
			continue
		}
		m, mIssues := decodeCatalogModelValue(v, kp)
		issues = append(issues, mIssues...)
		out[k] = m
	}
	return out, issues
}

func decodeCatalogServicesMap(
	fields map[string]Value,
	base Path,
	issues []Issue,
) (map[string]CatalogService, []Issue) {
	sv, ok := fields[keyServices]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(keyServices))
	if sv.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]CatalogService, len(sv.Fields))
	for _, k := range sortedKeys(sv.Fields) {
		v := sv.Fields[k]
		kp := p.Append(KeySeg(k))
		if !matchesPattern(bindingIDPattern, k) {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidString, Message: msgInvalidPattern})
			continue
		}
		svc, err := decodeCatalogServiceValue(v, kp)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out[k] = svc
	}
	return out, issues
}

func decodeCatalogPreferencesMap(
	fields map[string]Value,
	base Path,
	issues []Issue,
) (map[string][]string, []Issue) {
	pv, ok := fields[keyPreferences]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(keyPreferences))
	if pv.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string][]string, len(pv.Fields))
	for _, k := range sortedKeys(pv.Fields) {
		v := pv.Fields[k]
		kp := p.Append(KeySeg(k))
		if !matchesPattern(bindingIDPattern, k) {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidString, Message: msgInvalidPattern})
			continue
		}
		if v.Kind != KindList {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidType, Message: msgExpectedArray})
			continue
		}
		if len(v.Items) == 0 {
			issues = append(issues, Issue{Path: kp, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
			continue
		}
		list := make([]string, 0, len(v.Items))
		for i, item := range v.Items {
			s, errs := validatePatternString(item, bindingIDPattern, kp.Append(IndexSeg(i)))
			if len(errs) > 0 {
				issues = append(issues, errs...)
				continue
			}
			list = append(list, s)
		}
		out[k] = list
	}
	return out, issues
}

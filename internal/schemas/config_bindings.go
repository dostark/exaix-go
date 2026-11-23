package schemas

import (
	"fmt"
	"unicode/utf16"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	bindingIDPattern       = `^[a-z0-9][a-z0-9-]*$`
	canonicalModelPattern  = `^[a-z0-9][a-z0-9-]*/[A-Za-z0-9._:-]+$`
	serviceModelIDPattern  = `^[A-Za-z0-9._:/@-]+$`
	bindingSelectorPattern = `^(default|judge|judge:[A-Za-z0-9._-]+|role:[a-z0-9-]+|` +
		`flow:[A-Za-z0-9._*-]+(/step:[A-Za-z0-9._*-]+)?)$`
	serviceHeaderNamePattern       = `^(?:x-[a-z0-9-]{1,64}|user-agent)$`
	serviceHeaderCredentialPattern = `key|token|auth|secret|password|cookie|credential`
	serviceHeaderValuePattern      = `^[\x20-\x7e]{1,256}$`
	serviceHeaderMaxCount          = 8
	bindingOverlaySchemaVersion    = 1
	maxStepPinNoteLength           = 200
	outcomeKindBound               = "bound"
	outcomeKindUnbound             = "unbound"
	keyService                     = "service"
	keyModelProvider               = "model_provider"
	keyServiceModelID              = "service_model_id"
	keyTransport                   = "transport"
	keyInterface                   = "interface"
	keyThinking                    = "thinking"
	keyContextWindow               = "context_window"
	keyCapabilities                = "capabilities"
	keyAdapter                     = "adapter"
	keyRequiresOptin               = "requires_optin"
	keyServes                      = "serves"
	keyDailyCostCapUSD             = "daily_cost_cap_usd"
	keyModels                      = "models"
	keyServices                    = "services"
	keyPreferences                 = "preferences"
	keySchema                      = "schema"
	keyCatalog                     = "catalog"
	keyBindings                    = "bindings"
	keyFields                      = "fields"
	keyReason                      = "reason"
	keyNote                        = "note"
	keySelector                    = "selector"
	keySpec                        = "spec"
	keyLayer                       = "layer"
	keyPinKept                     = "pin_kept"
	keySkippedSelector             = "skipped_selector"
	keySkippedLayer                = "skipped_layer"
	keySources                     = "sources"
	keyFingerprint                 = "fingerprint"
	keyKind                        = "kind"
	keyBinding                     = "binding"
	keyTraceID                     = "trace_id"
	keyFlowID                      = "flow_id"
	keyCreatedAt                   = "created_at"
	keyFlowContentSHA256           = "flow_content_sha256"
	keyPinSHA256                   = "pin_sha256"
	keyCatalogSHA256               = "catalog_sha256"
	keyStepIDs                     = "step_ids"
	keyConfigChecksum              = "config_checksum"
	keyOverlaySHA256               = "overlay_sha256"
	keyRunOverlays                 = "run_overlays"
	keyEnvIgnored                  = "env_ignored"
	keyHosts                       = "hosts"
	keyEntries                     = "entries"
	keyStepID                      = "step_id"
	keyRequestPath                 = "request_path"
	keyRequestSHA256               = "request_sha256"
	keyOverlays                    = "overlays"
	keySourcePath                  = "source_path"
	keySHA256                      = "sha256"
	keyOverlay                     = "overlay"
	keyBinds                       = "binds"
	keyLocked                      = "locked"
	keyLockedSHA256                = "locked_sha256"
	keyOutcome                     = "outcome"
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

// BindingOverlay holds a versioned binding overlay document.
type BindingOverlay struct {
	Schema   int
	Catalog  *BindingCatalog
	Bindings map[string]BindingSpec
}

// StepPin holds a flow step's pinned binding fields and reason.
type StepPin struct {
	Fields []BindingField
	Reason PinReason
	Note   Field[string]
}

// BindOneOffEntry pairs one selector with one binding spec.
type BindOneOffEntry struct {
	Selector string
	Spec     BindingSpec
}

// PinKeptRecord records a skipped override when a step pin prevailed.
type PinKeptRecord struct {
	SkippedSelector string
	SkippedLayer    BindingLayer
}

// BindingFieldSource tracks which layer and selector supplied a resolved field.
type BindingFieldSource struct {
	Layer    BindingLayer
	Selector string
	PinKept  *PinKeptRecord
}

// ResolvedBinding holds the concrete resolved binding recorded in a lock file.
type ResolvedBinding struct {
	Service               string
	ModelProvider         string
	Model                 string
	ServiceModelID        string
	Transport             BindingTransport
	Interface             BindingInterface
	Adapter               string
	Profile               Field[string]
	Endpoint              Field[string]
	AllowInsecureLoopback Field[bool]
	SupportsToolChoice    Field[bool]
	Headers               map[string]string
	HasHeaders            bool
	KeyEnv                Field[string]
	Tool                  Field[SessionTool]
	Effort                Field[EffortDeclaration]
	Thinking              Field[ThinkingDeclaration]
	Sources               map[BindingField]BindingFieldSource
	Fingerprint           leaf.Digest
}

// BindingOutcome holds either a bound resolved binding or an unbound marker.
type BindingOutcome struct {
	Kind    string
	Binding *ResolvedBinding
}

// BindingLockEntry records the resolved outcome for one step in a binding lock.
type BindingLockEntry struct {
	StepID    string
	AgentRole string
	Outcome   BindingOutcome
}

// BindingLock holds a versioned flow-binding lock file.
type BindingLock struct {
	Schema            int
	TraceID           string
	FlowID            string
	CreatedAt         string
	FlowContentSHA256 leaf.Digest
	PinSHA256         leaf.Digest
	CatalogSHA256     leaf.Digest
	StepIDs           []string
	ConfigChecksum    string
	OverlaySHA256     []string
	RunOverlays       int
	EnvIgnored        bool
	Hosts             []string
	Entries           []BindingLockEntry
}

// RunOverlayRecord pairs an overlay path and digest with its decoded overlay.
type RunOverlayRecord struct {
	SourcePath string
	SHA256     string
	Overlay    BindingOverlay
}

// RunBindingsFile holds the per-run binding snapshot file.
type RunBindingsFile struct {
	Schema        int
	TraceID       string
	RequestPath   string
	RequestSHA256 leaf.Digest
	CreatedAt     string
	Overlays      []RunOverlayRecord
	Binds         []BindOneOffEntry
	Locked        *BindingLock
	LockedSHA256  Field[leaf.Digest]
}

func decodeServiceHeadersValue(val Value, base Path) (map[string]string, error) {
	if val.Kind != KindMap {
		return nil, &ValidationError{Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}}}
	}
	out := make(map[string]string, len(val.Fields))
	var issues []Issue
	for k, v := range val.Fields {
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
	for k, v := range val.Fields {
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
	for k, v := range mv.Fields {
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
	for k, v := range sv.Fields {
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
	for k, v := range pv.Fields {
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

func decodeBindingOverlayValue(val Value, base Path) (BindingOverlay, error) {
	known := []string{keySchema, keyCatalog, keyBindings}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return BindingOverlay{}, &ValidationError{Issues: issues}
	}
	var out BindingOverlay
	out.Schema, issues = requireLiteralInt(kept, keySchema, bindingOverlaySchemaVersion, base, issues)
	out.Catalog, issues = decodeOptionalPtr(kept, keyCatalog, base, decodeBindingCatalogValue, issues)
	if bv, ok := kept[keyBindings]; ok {
		tbl, err := decodeBindingsTableValue(bv, base.Append(KeySeg(keyBindings)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Bindings = tbl
		}
	}
	if len(issues) > 0 {
		return BindingOverlay{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeStepPinValue(val Value, base Path) (StepPin, error) {
	known := []string{keyFields, keyReason, keyNote}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return StepPin{}, &ValidationError{Issues: issues}
	}
	var out StepPin
	fv, ok := kept[keyFields]
	fp := base.Append(KeySeg(keyFields))
	switch {
	case !ok || fv.Kind != KindList:
		issues = append(issues, Issue{Path: fp, Code: IssueInvalidType, Message: msgExpectedArray})
	case len(fv.Items) == 0:
		issues = append(issues, Issue{Path: fp, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
	default:
		out.Fields = make([]BindingField, 0, len(fv.Items))
		for i, item := range fv.Items {
			f, err := parseEnumField(item, fp.Append(IndexSeg(i)), ParsePinnableBindingField)
			if err != nil {
				issues = append(issues, extractIssues(err)...)
				continue
			}
			out.Fields = append(out.Fields, f)
		}
	}
	out.Reason, issues = requireEnum(kept, keyReason, ParsePinReason, base, issues)
	out.Note, issues = optionalStringField(kept, keyNote, base, issues)
	if out.Note.IsSet() && utf16Length(out.Note.Value) > maxStepPinNoteLength {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyNote)), Code: IssueTooBig,
			Message: fmt.Sprintf("exceeds %d chars", maxStepPinNoteLength),
		})
	}
	if len(issues) > 0 {
		return StepPin{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBindOneOffValue(val Value, base Path) ([]BindOneOffEntry, error) {
	if val.Kind != KindList {
		return nil, &ValidationError{Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedArray}}}
	}
	out := make([]BindOneOffEntry, 0, len(val.Items))
	var issues []Issue
	for i, item := range val.Items {
		ip := base.Append(IndexSeg(i))
		kept, kIssues := decodeObjectKeys(item, []string{keySelector, keySpec}, UnknownKeysStrict, ip)
		if item.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		issues = append(issues, kIssues...)
		var entry BindOneOffEntry
		entry.Selector, issues = requirePatternString(kept, keySelector, bindingSelectorPattern, ip, issues)
		sv, ok := kept[keySpec]
		if !ok {
			issues = append(issues, Issue{
				Path: ip.Append(KeySeg(keySpec)), Code: IssueInvalidType, Message: msgExpectedObject,
			})
			continue
		}
		spec, err := decodeBindingSpecValue(sv, ip.Append(KeySeg(keySpec)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		entry.Spec = spec
		out = append(out, entry)
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBindingLockValue(val Value, base Path) (BindingLock, error) {
	known := []string{
		keySchema, keyTraceID, keyFlowID, keyCreatedAt, keyFlowContentSHA256,
		keyPinSHA256, keyCatalogSHA256, keyStepIDs, keyConfigChecksum, keyOverlaySHA256,
		keyRunOverlays, keyEnvIgnored, keyHosts, keyEntries,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return BindingLock{}, &ValidationError{Issues: issues}
	}
	var out BindingLock
	out.Schema, issues = requireLiteralInt(kept, keySchema, bindingOverlaySchemaVersion, base, issues)
	out.TraceID, issues = requireUUID(kept, keyTraceID, base, issues)
	out.FlowID, issues = requireString(kept, keyFlowID, base, issues)
	out.CreatedAt, issues = requireDateTime(kept, keyCreatedAt, base, issues)
	out.FlowContentSHA256, issues = requireDigest(kept, keyFlowContentSHA256, base, issues)
	out.PinSHA256, issues = requireDigest(kept, keyPinSHA256, base, issues)
	out.CatalogSHA256, issues = requireDigest(kept, keyCatalogSHA256, base, issues)
	out.StepIDs, issues = requireStringSlice(kept, keyStepIDs, base, issues)
	out.ConfigChecksum, issues = requireString(kept, keyConfigChecksum, base, issues)
	out.OverlaySHA256, issues = requireStringSlice(kept, keyOverlaySHA256, base, issues)
	out.RunOverlays, issues = requireIntBounded(kept, keyRunOverlays, minInt(0), base, issues)
	out.EnvIgnored, issues = requireBool(kept, keyEnvIgnored, base, issues)
	out.Hosts, issues = requireStringSlice(kept, keyHosts, base, issues)
	out.Entries, issues = decodeBindingLockEntries(kept, base, issues)
	if len(issues) > 0 {
		return BindingLock{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBindingLockEntries(
	fields map[string]Value,
	base Path,
	issues []Issue,
) ([]BindingLockEntry, []Issue) {
	ev, ok := fields[keyEntries]
	p := base.Append(KeySeg(keyEntries))
	if !ok || ev.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]BindingLockEntry, 0, len(ev.Items))
	for i, item := range ev.Items {
		ip := p.Append(IndexSeg(i))
		kept, kIssues := decodeObjectKeys(
			item, []string{keyStepID, manifestAgentRoleKey, keyOutcome}, UnknownKeysStrict, ip,
		)
		if item.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		issues = append(issues, kIssues...)
		var entry BindingLockEntry
		entry.StepID, issues = requireString(kept, keyStepID, ip, issues)
		entry.AgentRole, issues = requireString(kept, manifestAgentRoleKey, ip, issues)
		ov, hasOutcome := kept[keyOutcome]
		if !hasOutcome {
			issues = append(issues, Issue{
				Path: ip.Append(KeySeg(keyOutcome)), Code: IssueInvalidType, Message: msgExpectedObject,
			})
			continue
		}
		outcome, oIssues := decodeBindingOutcomeValue(ov, ip.Append(KeySeg(keyOutcome)))
		issues = append(issues, oIssues...)
		entry.Outcome = outcome
		out = append(out, entry)
	}
	return out, issues
}

func decodeBindingOutcomeValue(val Value, base Path) (BindingOutcome, []Issue) {
	if val.Kind != KindMap {
		return BindingOutcome{}, []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}}
	}
	kv, ok := val.Fields[keyKind]
	if !ok || kv.Kind != KindString {
		return BindingOutcome{}, []Issue{{
			Path: base.Append(KeySeg(keyKind)), Code: IssueInvalidValue, Message: msgExpectedString,
		}}
	}
	switch kv.Text {
	case outcomeKindUnbound:
		_, issues := ValidateObjectKeys(val.Fields, []string{keyKind}, UnknownKeysStrict, base)
		return BindingOutcome{Kind: outcomeKindUnbound}, issues
	case outcomeKindBound:
		kept, issues := ValidateObjectKeys(val.Fields, []string{keyKind, keyBinding}, UnknownKeysStrict, base)
		bv, hasB := kept[keyBinding]
		if !hasB {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyBinding)), Code: IssueInvalidType, Message: msgExpectedObject,
			})
			return BindingOutcome{Kind: outcomeKindBound}, issues
		}
		rb, rbIssues := decodeResolvedBindingValue(bv, base.Append(KeySeg(keyBinding)))
		issues = append(issues, rbIssues...)
		return BindingOutcome{Kind: outcomeKindBound, Binding: &rb}, issues
	default:
		return BindingOutcome{}, []Issue{{
			Path: base.Append(KeySeg(keyKind)), Code: IssueInvalidValue, Message: "expected bound or unbound",
		}}
	}
}

func decodeResolvedBindingValue(val Value, base Path) (ResolvedBinding, []Issue) {
	known := []string{
		keyService, keyModelProvider, keyModel, keyServiceModelID, keyTransport,
		keyInterface, keyAdapter, keyProfile, keyEndpoint, keyAllowInsecureLoopback,
		keySupportsToolChoice, keyHeaders, keyKeyEnv, keyTool, keyEffort,
		keyThinking, keySources, keyFingerprint,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return ResolvedBinding{}, issues
	}
	var out ResolvedBinding
	out.Service, issues = requirePatternString(kept, keyService, bindingIDPattern, base, issues)
	out.ModelProvider, issues = requirePatternString(kept, keyModelProvider, bindingIDPattern, base, issues)
	out.Model, issues = requireNonEmptyString(kept, keyModel, base, issues)
	out.ServiceModelID, issues = requirePatternString(kept, keyServiceModelID, serviceModelIDPattern, base, issues)
	out.Transport, issues = requireEnum(kept, keyTransport, ParseBindingTransport, base, issues)
	out.Interface, issues = requireEnum(kept, keyInterface, ParseBindingInterface, base, issues)
	out.Adapter, issues = requireNonEmptyString(kept, keyAdapter, base, issues)
	out.Profile, issues = optionalStringField(kept, keyProfile, base, issues)
	out.Endpoint, issues = optionalURLField(kept, keyEndpoint, base, issues)
	out.AllowInsecureLoopback, issues = optionalBoolField(kept, keyAllowInsecureLoopback, base, issues)
	out.SupportsToolChoice, issues = optionalBoolField(kept, keySupportsToolChoice, base, issues)
	if hv, ok := kept[keyHeaders]; ok {
		hdrs, err := decodeServiceHeadersValue(hv, base.Append(KeySeg(keyHeaders)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Headers = hdrs
			out.HasHeaders = true
		}
	}
	out.KeyEnv, issues = optionalPatternField(kept, keyKeyEnv, envVarNamePattern, base, issues)
	out.Tool, issues = optionalEnumField(kept, keyTool, ParseSessionTool, base, issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortDeclaration, base, issues)
	if tv, ok := kept[keyThinking]; ok {
		td, tIssues := decodeThinkingDeclarationValue(tv, base.Append(KeySeg(keyThinking)))
		if len(tIssues) > 0 {
			issues = append(issues, tIssues...)
		} else {
			out.Thinking = Set(td)
		}
	}
	out.Sources, issues = decodeBindingSources(kept, base, issues)
	out.Fingerprint, issues = requireDigest(kept, keyFingerprint, base, issues)
	return out, issues
}

func decodeBindingSources(
	fields map[string]Value,
	base Path,
	issues []Issue,
) (map[BindingField]BindingFieldSource, []Issue) {
	sv, ok := fields[keySources]
	p := base.Append(KeySeg(keySources))
	if !ok || sv.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[BindingField]BindingFieldSource, len(sv.Fields))
	for k, v := range sv.Fields {
		kp := p.Append(KeySeg(k))
		field, err := ParseBindingField(k)
		if err != nil {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidValue, Message: err.Error()})
			continue
		}
		src, sIssues := decodeBindingFieldSourceValue(v, kp)
		issues = append(issues, sIssues...)
		out[field] = src
	}
	return out, issues
}

func decodeBindingFieldSourceValue(val Value, base Path) (BindingFieldSource, []Issue) {
	kept, issues := decodeObjectKeys(val, []string{keyLayer, keySelector, keyPinKept}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return BindingFieldSource{}, issues
	}
	var out BindingFieldSource
	out.Layer, issues = requireEnum(kept, keyLayer, ParseBindingLayer, base, issues)
	out.Selector, issues = requirePatternString(kept, keySelector, bindingSelectorPattern, base, issues)
	if pk, ok := kept[keyPinKept]; ok {
		pkp := base.Append(KeySeg(keyPinKept))
		pkKept, pkIssues := decodeObjectKeys(pk, []string{keySkippedSelector, keySkippedLayer}, UnknownKeysStrict, pkp)
		issues = append(issues, pkIssues...)
		if pk.Kind == KindMap {
			var rec PinKeptRecord
			rec.SkippedSelector, issues = requireString(pkKept, keySkippedSelector, pkp, issues)
			rec.SkippedLayer, issues = requireEnum(pkKept, keySkippedLayer, ParseBindingLayer, pkp, issues)
			out.PinKept = &rec
		}
	}
	return out, issues
}

func decodeRunBindingsFileValue(val Value, base Path) (RunBindingsFile, error) {
	known := []string{
		keySchema, keyTraceID, keyRequestPath, keyRequestSHA256,
		keyCreatedAt, keyOverlays, keyBinds, keyLocked, keyLockedSHA256,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RunBindingsFile{}, &ValidationError{Issues: issues}
	}
	var out RunBindingsFile
	out.Schema, issues = requireLiteralInt(kept, keySchema, bindingOverlaySchemaVersion, base, issues)
	out.TraceID, issues = requireUUID(kept, keyTraceID, base, issues)
	out.RequestPath, issues = requireNonEmptyString(kept, keyRequestPath, base, issues)
	out.RequestSHA256, issues = requireDigest(kept, keyRequestSHA256, base, issues)
	out.CreatedAt, issues = requireDateTime(kept, keyCreatedAt, base, issues)
	out.Overlays, issues = decodeRunOverlayRecords(kept, base, issues)
	if bv, ok := kept[keyBinds]; !ok {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyBinds)), Code: IssueInvalidType, Message: msgExpectedArray,
		})
	} else if binds, err := decodeBindOneOffValue(bv, base.Append(KeySeg(keyBinds))); err != nil {
		issues = append(issues, extractIssues(err)...)
	} else {
		out.Binds = binds
	}
	if lv, ok := kept[keyLocked]; ok {
		lock, err := decodeBindingLockValue(lv, base.Append(KeySeg(keyLocked)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
		} else {
			out.Locked = &lock
		}
	}
	if lsv, ok := kept[keyLockedSHA256]; ok {
		d, dIssues := parseDigestValue(lsv, base.Append(KeySeg(keyLockedSHA256)))
		if len(dIssues) > 0 {
			issues = append(issues, dIssues...)
		} else {
			out.LockedSHA256 = Set(d)
		}
	}
	if len(issues) > 0 {
		return RunBindingsFile{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRunOverlayRecords(
	fields map[string]Value,
	base Path,
	issues []Issue,
) ([]RunOverlayRecord, []Issue) {
	ov, ok := fields[keyOverlays]
	p := base.Append(KeySeg(keyOverlays))
	if !ok || ov.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]RunOverlayRecord, 0, len(ov.Items))
	for i, item := range ov.Items {
		ip := p.Append(IndexSeg(i))
		kept, kIssues := decodeObjectKeys(item, []string{keySourcePath, keySHA256, keyOverlay}, UnknownKeysStrict, ip)
		if item.Kind != KindMap {
			issues = append(issues, kIssues...)
			continue
		}
		issues = append(issues, kIssues...)
		var rec RunOverlayRecord
		rec.SourcePath, issues = requireString(kept, keySourcePath, ip, issues)
		rec.SHA256, issues = requireString(kept, keySHA256, ip, issues)
		ovVal, hasOv := kept[keyOverlay]
		if !hasOv {
			issues = append(issues, Issue{
				Path: ip.Append(KeySeg(keyOverlay)), Code: IssueInvalidType, Message: msgExpectedObject,
			})
			continue
		}
		parsed, err := decodeBindingOverlayValue(ovVal, ip.Append(KeySeg(keyOverlay)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		rec.Overlay = parsed
		out = append(out, rec)
	}
	return out, issues
}

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func optionalPatternField(
	fields map[string]Value,
	key, pattern string,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	s, errs := validatePatternString(v, pattern, base.Append(KeySeg(key)))
	if len(errs) > 0 {
		return Absent[string](), append(issues, errs...)
	}
	return Set(s), issues
}

func requirePatternString(
	fields map[string]Value,
	key, pattern string,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	s, errs := validatePatternString(v, pattern, p)
	return s, append(issues, errs...)
}

func optionalURLField(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindString {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if !isValidURL(v.Text) {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidString, Message: msgInvalidURL})
	}
	return Set(v.Text), issues
}

func requireNonEmptyStringMap(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string]string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]string, len(v.Fields))
	for k, item := range v.Fields {
		s, errs := nonEmptyString(item, p.Append(KeySeg(k)), nil)
		if len(errs) > 0 {
			issues = append(issues, errs...)
			continue
		}
		out[k] = s
	}
	return out, issues
}

func requireLiteralInt(
	fields map[string]Value,
	key string,
	expected int,
	base Path,
	issues []Issue,
) (int, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidValue, Message: fmt.Sprintf("expected %d", expected)})
	}
	n, err := parseSafeInt(v, p)
	if err != nil {
		return 0, append(issues, extractIssues(err)...)
	}
	if n != expected {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidValue, Message: fmt.Sprintf("expected %d", expected)})
	}
	return n, issues
}

func requireString(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindString {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	return v.Text, issues
}

func requireBool(fields map[string]Value, key string, base Path, issues []Issue) (bool, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindBool {
		return false, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedBool})
	}
	return v.Bool, issues
}

func requireStringSlice(fields map[string]Value, key string, base Path, issues []Issue) ([]string, []Issue) {
	if _, ok := fields[key]; !ok {
		return nil, append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedArray,
		})
	}
	return optionalStringSlice(fields, key, base, issues)
}

func requireIntBounded(
	fields map[string]Value,
	key string,
	b intBounds,
	base Path,
	issues []Issue,
) (int, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedInteger})
	}
	n, errs := parseIntBounded(v, p, b)
	return n, append(issues, errs...)
}

func requireUUID(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	s, next := requireString(fields, key, base, issues)
	if len(next) > len(issues) {
		return "", next
	}
	if !isValidUUID(s) {
		return "", append(next, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidString, Message: msgInvalidUUID,
		})
	}
	return s, next
}

func requireDateTime(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	s, next := requireString(fields, key, base, issues)
	if len(next) > len(issues) {
		return "", next
	}
	if !isValidDateTime(s) {
		return "", append(next, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidString, Message: msgInvalidDateTime,
		})
	}
	return s, next
}

func parseDigestValue(val Value, path Path) (leaf.Digest, []Issue) {
	if val.Kind != KindString {
		return "", []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedString}}
	}
	d, err := leaf.ParseDigest(val.Text)
	if err != nil {
		return "", []Issue{{Path: path, Code: IssueInvalidString, Message: err.Error()}}
	}
	return d, nil
}

func requireDigest(fields map[string]Value, key string, base Path, issues []Issue) (leaf.Digest, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	d, errs := parseDigestValue(v, p)
	return d, append(issues, errs...)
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

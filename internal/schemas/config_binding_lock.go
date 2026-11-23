package schemas

import (
	"fmt"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keySchema            = "schema"
	keyFields            = "fields"
	keyNote              = "note"
	keySelector          = "selector"
	keySpec              = "spec"
	keyLayer             = "layer"
	keyPinKept           = "pin_kept"
	keySkippedSelector   = "skipped_selector"
	keySkippedLayer      = "skipped_layer"
	keySources           = "sources"
	keyFingerprint       = "fingerprint"
	keyBinding           = "binding"
	keyTraceID           = "trace_id"
	keyFlowID            = "flow_id"
	keyCreatedAt         = "created_at"
	keyFlowContentSHA256 = "flow_content_sha256"
	keyPinSHA256         = "pin_sha256"
	keyCatalogSHA256     = "catalog_sha256"
	keyStepIDs           = "step_ids"
	keyConfigChecksum    = "config_checksum"
	keyOverlaySHA256     = "overlay_sha256"
	keyRunOverlays       = "run_overlays"
	keyEnvIgnored        = "env_ignored"
	keyHosts             = "hosts"
	keyEntries           = "entries"
	keyStepID            = "step_id"
	keyRequestPath       = "request_path"
	keyRequestSHA256     = "request_sha256"
	keyOverlays          = "overlays"
	keySourcePath        = "source_path"
	keySHA256            = "sha256"
	keyBinds             = "binds"
	keyLocked            = "locked"
	keyLockedSHA256      = "locked_sha256"
	keyOutcome           = "outcome"

	// Bindings.
	maxStepPinNoteLength        = 200
	bindingOverlaySchemaVersion = 1
)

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

// BindingOutcomeKind tells whether a step binding is bound or deliberately unbound.
type BindingOutcomeKind string

// BindingOutcomeKind values are the closed set of binding outcomes.
const (
	BindingOutcomeBound   BindingOutcomeKind = "bound"
	BindingOutcomeUnbound BindingOutcomeKind = "unbound"
)

// BindingOutcome holds either a bound resolved binding or an unbound marker.
type BindingOutcome struct {
	Kind    BindingOutcomeKind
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
	switch BindingOutcomeKind(kv.Text) {
	case BindingOutcomeUnbound:
		_, issues := ValidateObjectKeys(val.Fields, []string{keyKind}, UnknownKeysStrict, base)
		return BindingOutcome{Kind: BindingOutcomeUnbound}, issues
	case BindingOutcomeBound:
		kept, issues := ValidateObjectKeys(val.Fields, []string{keyKind, keyBinding}, UnknownKeysStrict, base)
		bv, hasB := kept[keyBinding]
		if !hasB {
			issues = append(issues, Issue{
				Path: base.Append(KeySeg(keyBinding)), Code: IssueInvalidType, Message: msgExpectedObject,
			})
			return BindingOutcome{Kind: BindingOutcomeBound}, issues
		}
		rb, rbIssues := decodeResolvedBindingValue(bv, base.Append(KeySeg(keyBinding)))
		issues = append(issues, rbIssues...)
		return BindingOutcome{Kind: BindingOutcomeBound, Binding: &rb}, issues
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

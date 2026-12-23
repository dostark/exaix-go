package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyParentRequestID  = "parent_request_id"
	keyRequestDependsOn = "depends_on"
)

const (
	// Config keys.
	keyObjective       = "objective"
	keyIngress         = "ingress"
	keySourceRef       = "source_ref"
	keyExternalEventID = "external_event_id"
	keySenderClaim     = "sender_claim"
	keySignatureRef    = "signature_ref"
	keyParentTraceIDs  = "parent_trace_ids"
)

// IngressProvenance records where a Factory request arrived and what the source claimed.
// The values are claims. The ingress adapter verifies transport facts before admission.
type IngressProvenance struct {
	Source          leaf.IngressSourceKind
	SourceRef       string
	ExternalEventID string
	SenderClaim     string
	SignatureRef    Field[string]
	ParentTraceIDs  []string
}

// FactoryRequest is the untrusted content of one inbound Factory request. Trust is always
// untrusted on decode. The broker resolves the principal and the tenant from verified facts.
type FactoryRequest struct {
	RequestID       leaf.RequestID
	SpecificationID Field[leaf.SpecificationID]
	PhaseID         Field[leaf.PhaseID]
	ParentRequestID Field[leaf.RequestID]
	DependsOn       []leaf.RequestID
	Deliverable     leaf.DeliverableKind
	Objective       string
	Scope           RequestScope
	Ingress         IngressProvenance
	Trust           leaf.ContentTrust
	Requester       RunRequesterClaim
}

func registerFactoryRequestDecoders(registry map[string]Decoder) {
	registry["factory.FactoryRequest"] = structuredDecoder(decodeFactoryRequestValue)
}

// DecodeFactoryRequest decodes one inbound Factory request under limits.
func DecodeFactoryRequest(raw []byte, limits Limits) (FactoryRequest, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return FactoryRequest{}, err
	}
	return decodeFactoryRequestValue(val, nil)
}

func factoryRequestKeys() []string {
	return []string{
		keySchemaVersion, keyRequestIDMem, keySpecificationID, keyPhaseID, keyParentRequestID,
		keyRequestDependsOn, keyDeliverable, keyObjective, keyScope, keyIngress, keyRequester,
	}
}

func decodeFactoryRequestValue(val Value, base Path) (FactoryRequest, error) {
	kept, issues := decodeObjectKeys(val, factoryRequestKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return FactoryRequest{}, &ValidationError{Issues: issues}
	}
	var out FactoryRequest
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.RequestID, issues = requireEnum(kept, keyRequestIDMem, leaf.ParseRequestID, base, issues)
	out.SpecificationID, issues = optionalEnumField(kept, keySpecificationID, leaf.ParseSpecificationID, base, issues)
	out.PhaseID, issues = optionalEnumField(kept, keyPhaseID, leaf.ParsePhaseID, base, issues)
	out.ParentRequestID, issues = optionalEnumField(kept, keyParentRequestID, leaf.ParseRequestID, base, issues)
	out.DependsOn, issues = decodeRequestDependencies(kept, base, issues)
	out.Deliverable, issues = requireEnum(kept, keyDeliverable, leaf.ParseDeliverableKind, base, issues)
	out.Objective, issues = requireBounded(kept, keyObjective, 1, 0, base, issues)
	out.Scope, issues = decodeRequiredObject(kept, keyScope, base, decodeSpecificationScope, issues)
	out.Ingress, issues = decodeRequiredObject(kept, keyIngress, base, decodeIngressProvenance, issues)
	out.Requester, issues = decodeRequiredObject(kept, keyRequester, base, decodeRunRequesterValue, issues)
	out.Trust = leaf.ContentTrustUntrusted
	if len(issues) > 0 {
		return FactoryRequest{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSpecificationScope(val Value, base Path) (RequestScope, error) {
	kept, issues := decodeObjectKeys(val, []string{keyIncludes, keyExcludes}, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return RequestScope{}, &ValidationError{Issues: issues}
	}
	var out RequestScope
	out.Includes, issues = requireStringSlice(kept, keyIncludes, base, issues)
	out.Excludes, issues = requireStringSlice(kept, keyExcludes, base, issues)
	if len(issues) > 0 {
		return RequestScope{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeIngressProvenance(val Value, base Path) (IngressProvenance, error) {
	known := []string{
		keySource, keySourceRef, keyExternalEventID, keySenderClaim, keySignatureRef, keyParentTraceIDs,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return IngressProvenance{}, &ValidationError{Issues: issues}
	}
	var out IngressProvenance
	out.Source, issues = requireEnum(kept, keySource, leaf.ParseIngressSourceKind, base, issues)
	out.SourceRef, issues = requireBounded(kept, keySourceRef, 1, 0, base, issues)
	out.ExternalEventID, issues = requireBounded(kept, keyExternalEventID, 1, 0, base, issues)
	out.SenderClaim, issues = requireBounded(kept, keySenderClaim, 1, 0, base, issues)
	out.SignatureRef, issues = optionalBounded(kept, keySignatureRef, 1, 0, base, issues)
	out.ParentTraceIDs, issues = optionalStringSlice(kept, keyParentTraceIDs, base, issues)
	if len(issues) > 0 {
		return IngressProvenance{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequestDependencies(kept map[string]Value, base Path, issues []Issue) ([]leaf.RequestID, []Issue) {
	value, present := kept[keyRequestDependsOn]
	if !present {
		return nil, issues
	}
	path := base.Append(KeySeg(keyRequestDependsOn))
	dependencies, next := decodeList(value, path, decodeRequestDependency, issues)
	if len(next) > len(issues) {
		return nil, next
	}
	seen := make(map[leaf.RequestID]struct{}, len(dependencies))
	for _, dependency := range dependencies {
		if _, duplicate := seen[dependency]; duplicate {
			return nil, append(next, Issue{Path: path, Code: IssueInvalidValue, Message: "repeated dependency ID"})
		}
		seen[dependency] = struct{}{}
	}
	return dependencies, next
}

func decodeRequestDependency(item Value, path Path) (leaf.RequestID, error) {
	return parseEnumField(item, path, leaf.ParseRequestID)
}

// EncodeFactoryRequest emits the canonical wire bytes of one Factory request.
func EncodeFactoryRequest(in FactoryRequest) ([]byte, error) {
	fields := []encodeField{
		fieldValue(keySchemaVersion, supportedSchemaVersion),
		fieldValue(keyRequestIDMem, string(in.RequestID)),
		fieldOf(keySpecificationID, in.SpecificationID),
		fieldOf(keyPhaseID, in.PhaseID),
		fieldOf(keyParentRequestID, in.ParentRequestID),
	}
	if in.DependsOn != nil {
		fields = append(fields, fieldValue(keyRequestDependsOn, stringIDs(in.DependsOn)))
	}
	fields = append(fields,
		fieldValue(keyDeliverable, string(in.Deliverable)),
		fieldValue(keyObjective, in.Objective),
		fieldValue(keyScope, encodeRequestScope(in.Scope)),
		fieldValue(keyIngress, encodeIngress(in.Ingress)),
		fieldValue(keyRequester, encodeRequester(in.Requester)),
	)
	return encodeValidated(fields, func(raw []byte) error {
		_, err := DecodeFactoryRequest(raw, DefaultLimits())
		return err
	})
}

func encodeRequestScope(scope RequestScope) map[string]any {
	return map[string]any{
		keyIncludes: nonNilStrings(scope.Includes),
		keyExcludes: nonNilStrings(scope.Excludes),
	}
}

func encodeIngress(in IngressProvenance) map[string]any {
	fields := map[string]any{
		keySource:          string(in.Source),
		keySourceRef:       in.SourceRef,
		keyExternalEventID: in.ExternalEventID,
		keySenderClaim:     in.SenderClaim,
	}
	if in.SignatureRef.IsSet() {
		fields[keySignatureRef] = in.SignatureRef.Value
	}
	if in.ParentTraceIDs != nil {
		fields[keyParentTraceIDs] = in.ParentTraceIDs
	}
	return fields
}

func encodeRequester(in RunRequesterClaim) map[string]any {
	fields := map[string]any{keySubject: string(in.Subject)}
	if in.Tenant.IsSet() {
		fields[keyTenant] = string(in.Tenant.Value)
	}
	return fields
}

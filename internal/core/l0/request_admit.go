package l0

import (
	"regexp"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// AdmitReasonFlowUnsupported refuses a request that declares a flow.
	AdmitReasonFlowUnsupported = "flow_unsupported"
	// AdmitReasonFlowConflict refuses a request that declares both a flow and an agent role.
	AdmitReasonFlowConflict = "conflicting_flow_and_agent"
	// AdmitReasonMissingTraceID refuses a request without a trace id.
	AdmitReasonMissingTraceID = "missing_trace_id"
	// AdmitReasonInvalidRequest refuses malformed identities or declarations.
	AdmitReasonInvalidRequest = "frontmatter_invalid"
	// AdmitReasonPortalBindingMissing refuses a portal run without a verified submitted base commit.
	AdmitReasonPortalBindingMissing = "portal_binding_missing"
	// AdmitReasonRequestEmpty refuses a request without a body.
	AdmitReasonRequestEmpty = "request_empty"

	defaultWorkflowVersion = "1.0.0"
	workspaceRepositoryID  = "workspace"
	noBaseRef              = "none"
	portalRepositoryPrefix = "portal/"
	nullOID                = "0000000000000000000000000000000000000000"
	agentRoleMax           = 128
	portalAliasMax         = 64
	sha1HexLength          = 40
	sha256HexLength        = 64
	requestIDKeyPrefixLen  = 16
)

var agentRolePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// AdmitError reports a request-file refusal with its bounded reason.
type AdmitError struct {
	Reason string
}

// Error returns the refusal reason.
func (e *AdmitError) Error() string { return e.Reason }

// PortalTarget is the trusted portal binding of one admitted request.
type PortalTarget struct {
	Alias         string
	DefaultBranch string
	Generation    uint64
	// BaseSHA is the verified submitted base commit of the portal repository.
	BaseSHA string
}

// LocalIngressFacts holds the verified local facts of one watched request file.
type LocalIngressFacts struct {
	TenantID    leaf.TenantID
	PrincipalID leaf.SubjectID
	AdapterID   string
	Filename    string
	FileSHA256  leaf.Digest
	Portal      *PortalTarget
	Model       string
	Blueprint   string
	WorkflowVer string
}

// CommunicationIngressFacts holds the verified facts of one external communication event.
// SenderClaim is claim-only provenance. ContentSHA256 digests the canonical synthesized
// request-file bytes the caller publishes as the run source slot.
type CommunicationIngressFacts struct {
	TenantID        leaf.TenantID
	PrincipalID     leaf.SubjectID
	AdapterID       string
	ExternalEventID string
	SenderClaim     string
	ContentSHA256   leaf.Digest
	Model           string
	Blueprint       string
	WorkflowVer     string
}

// AdmittedRun is the normalized request and run of one admitted file.
type AdmittedRun struct {
	IngressKey     string
	RunID          leaf.RunID
	FactoryRequest schemas.FactoryRequest
	Run            schemas.Run
	RequestJSON    []byte
	RunJSON        []byte
	FileSHA256     leaf.Digest
}

// BuildAdmittedRun normalizes one parsed request file into a FactoryRequest and a Run.
func BuildAdmittedRun(parsed ParsedRequestFile, facts LocalIngressFacts) (AdmittedRun, error) {
	if err := checkFlowUnsupported(parsed); err != nil {
		return AdmittedRun{}, err
	}
	runID, traceErr := AdmittedRunID(parsed.Frontmatter.TraceID)
	if traceErr != nil {
		return AdmittedRun{}, traceErr
	}
	role, roleErr := admittedRole(parsed.Frontmatter, facts)
	if roleErr != nil {
		return AdmittedRun{}, roleErr
	}
	if err := validateIngressFacts(facts); err != nil {
		return AdmittedRun{}, err
	}
	if strings.TrimSpace(parsed.Body) == "" {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonRequestEmpty}
	}
	requestID := leaf.RequestID(strings.TrimSuffix(facts.Filename, ".md"))
	if _, err := leaf.ParseRequestID(string(requestID)); err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	ingressKey, err := DeriveIngressKey(IngressIdentity{
		TenantID: facts.TenantID, Source: leaf.IngressLocal, AdapterID: facts.AdapterID,
		EventID: facts.Filename + ":" + string(facts.FileSHA256),
	})
	if err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return assembleAdmittedRun(admittedAssembly{
		parsed: parsed, tenant: facts.TenantID, principal: facts.PrincipalID, role: role,
		model: facts.Model, workflowVer: facts.WorkflowVer, portal: facts.Portal,
		runID: runID, requestID: requestID, source: leaf.IngressLocal,
		sourceRef: facts.Filename, externalEventID: facts.Filename,
		senderClaim: string(facts.PrincipalID), fileSHA256: facts.FileSHA256, ingressKey: ingressKey,
	})
}

// BuildAdmittedCommunicationRun normalizes one parsed synthesized request file from a
// verified external event. The request ID derives from the ingress key, so a redelivery
// names the same request before the durable admission transaction drops it.
func BuildAdmittedCommunicationRun(
	parsed ParsedRequestFile, facts CommunicationIngressFacts,
) (AdmittedRun, error) {
	if err := checkFlowUnsupported(parsed); err != nil {
		return AdmittedRun{}, err
	}
	runID, traceErr := AdmittedRunID(parsed.Frontmatter.TraceID)
	if traceErr != nil {
		return AdmittedRun{}, traceErr
	}
	role, roleErr := roleForBlueprint(parsed.Frontmatter, facts.Blueprint)
	if roleErr != nil {
		return AdmittedRun{}, roleErr
	}
	if err := validateCommunicationFacts(facts); err != nil {
		return AdmittedRun{}, err
	}
	ingressKey, err := DeriveIngressKey(IngressIdentity{
		TenantID: facts.TenantID, Source: leaf.IngressCommunication, AdapterID: facts.AdapterID,
		EventID: facts.ExternalEventID,
	})
	if err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	requestID := leaf.RequestID("ingress-" + ingressKey[:requestIDKeyPrefixLen])
	senderClaim := facts.SenderClaim
	if senderClaim == "" {
		senderClaim = string(facts.PrincipalID)
	}
	return assembleAdmittedRun(admittedAssembly{
		parsed: parsed, tenant: facts.TenantID, principal: facts.PrincipalID, role: role,
		model: facts.Model, workflowVer: facts.WorkflowVer,
		runID: runID, requestID: requestID, source: leaf.IngressCommunication,
		sourceRef: facts.AdapterID, externalEventID: facts.ExternalEventID,
		senderClaim: senderClaim, fileSHA256: facts.ContentSHA256, ingressKey: ingressKey,
	})
}

func checkFlowUnsupported(parsed ParsedRequestFile) error {
	if parsed.Frontmatter.Flow != nil || parsed.FlowDeclared {
		if parsed.Frontmatter.AgentRole != nil && *parsed.Frontmatter.AgentRole != "" {
			return &AdmitError{Reason: AdmitReasonFlowConflict}
		}
		return &AdmitError{Reason: AdmitReasonFlowUnsupported}
	}
	return nil
}

type admittedAssembly struct {
	parsed          ParsedRequestFile
	tenant          leaf.TenantID
	principal       leaf.SubjectID
	role            string
	model           string
	workflowVer     string
	portal          *PortalTarget
	runID           leaf.RunID
	requestID       leaf.RequestID
	source          leaf.IngressSourceKind
	sourceRef       string
	externalEventID string
	senderClaim     string
	fileSHA256      leaf.Digest
	ingressKey      string
}

func assembleAdmittedRun(a admittedAssembly) (AdmittedRun, error) {
	objective := strings.TrimSpace(a.parsed.Body)
	if objective == "" {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonRequestEmpty}
	}
	deliverable, deliverableErr := admittedDeliverable(a.parsed.Frontmatter)
	if deliverableErr != nil {
		return AdmittedRun{}, deliverableErr
	}
	requester := schemas.RunRequesterClaim{Subject: a.principal, Tenant: schemas.Set(a.tenant)}
	factoryRequest := schemas.FactoryRequest{
		RequestID: a.requestID, Deliverable: deliverable, Objective: objective,
		Scope: admittedScope(a.parsed.Frontmatter.Scope),
		Ingress: schemas.IngressProvenance{
			Source: a.source, SourceRef: a.sourceRef, ExternalEventID: a.externalEventID,
			SenderClaim: a.senderClaim,
		},
		Trust: leaf.ContentTrustUntrusted, Requester: requester,
	}
	run := schemas.Run{
		RunID: a.runID, RequestID: a.requestID, Deliverable: deliverable,
		Requester:     requester,
		Agent:         schemas.RunAgent{Blueprint: a.role, Model: a.model, Version: defaultWorkflowVersion},
		Repository:    admittedRepository(a.portal),
		WorkingBranch: "factory/" + string(a.runID), WorkflowVersion: workflowVersion(a.workflowVer),
	}
	requestJSON, err := schemas.EncodeFactoryRequest(factoryRequest)
	if err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	runJSON, err := schemas.EncodeRun(run)
	if err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return AdmittedRun{
		IngressKey: a.ingressKey, RunID: a.runID, FactoryRequest: factoryRequest, Run: run,
		RequestJSON: requestJSON, RunJSON: runJSON, FileSHA256: a.fileSHA256,
	}, nil
}

func admittedDeliverable(frontmatter RequestFrontmatter) (leaf.DeliverableKind, error) {
	if frontmatter.Deliverable == nil {
		return leaf.DeliverableCodeChange, nil
	}
	kind, err := leaf.ParseDeliverableKind(string(*frontmatter.Deliverable))
	if err != nil {
		return "", &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return kind, nil
}

func admittedRole(frontmatter RequestFrontmatter, facts LocalIngressFacts) (string, error) {
	return roleForBlueprint(frontmatter, facts.Blueprint)
}

func roleForBlueprint(frontmatter RequestFrontmatter, blueprint string) (string, error) {
	role := blueprint
	if frontmatter.AgentRole != nil && *frontmatter.AgentRole != "" {
		role = *frontmatter.AgentRole
	}
	if !agentRolePattern.MatchString(role) || len(role) > agentRoleMax {
		return "", &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return role, nil
}

func validateCommunicationFacts(facts CommunicationIngressFacts) error {
	if _, err := leaf.ParseTenantID(string(facts.TenantID)); err != nil {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if _, err := leaf.ParseSubjectID(string(facts.PrincipalID)); err != nil {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if _, err := leaf.ParseDigest(string(facts.ContentSHA256)); err != nil {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if !canonicalIngressIdentity(facts.AdapterID) || !canonicalIngressIdentity(facts.ExternalEventID) {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if facts.SenderClaim != "" && !canonicalIngressIdentity(facts.SenderClaim) {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if facts.Model == "" {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return nil
}

func validateIngressFacts(facts LocalIngressFacts) error {
	if _, err := leaf.ParseTenantID(string(facts.TenantID)); err != nil {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if _, err := leaf.ParseSubjectID(string(facts.PrincipalID)); err != nil {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if _, err := leaf.ParseDigest(string(facts.FileSHA256)); err != nil {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if !canonicalIngressIdentity(facts.AdapterID) || !canonicalIngressIdentity(facts.Filename) {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if facts.Model == "" {
		return &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if facts.Portal != nil {
		if !validPortalAlias(facts.Portal.Alias) {
			return &AdmitError{Reason: AdmitReasonInvalidRequest}
		}
		if !validPortalBaseSHA(facts.Portal.BaseSHA) {
			return &AdmitError{Reason: AdmitReasonPortalBindingMissing}
		}
	}
	return nil
}

func validPortalBaseSHA(raw string) bool {
	if len(raw) != sha1HexLength && len(raw) != sha256HexLength {
		return false
	}
	format := GitObjectFormatSHA1
	if len(raw) == sha256HexLength {
		format = GitObjectFormatSHA256
	}
	oid, err := ParseGitOID(format, raw)
	return err == nil && oid != ZeroGitOID(format)
}

func validPortalAlias(alias string) bool {
	return alias != "" && len(alias) <= portalAliasMax && agentRolePattern.MatchString(alias)
}

func admittedScope(scope *RequestScope) schemas.RequestScope {
	if scope == nil {
		return schemas.RequestScope{Includes: []string{}, Excludes: []string{}}
	}
	return schemas.RequestScope{Includes: scope.Include, Excludes: scope.Exclude}
}

func admittedRepository(portal *PortalTarget) schemas.RunRepository {
	if portal == nil {
		return schemas.RunRepository{ID: workspaceRepositoryID, BaseRef: noBaseRef, BaseSHA: nullOID}
	}
	baseRef := portal.DefaultBranch
	if baseRef == "" {
		baseRef = "main"
	}
	repositoryID := leaf.ResourceID(portalRepositoryPrefix + portal.Alias)
	return schemas.RunRepository{ID: repositoryID, BaseRef: baseRef, BaseSHA: portal.BaseSHA}
}

// AdmittedRunID returns the lowercase UUID run ID of a watched request trace.
// A trace with surrounding space or that is not a UUID is refused before any run object is built.
func AdmittedRunID(traceID string) (leaf.RunID, error) {
	trimmed := strings.TrimSpace(traceID)
	if trimmed == "" {
		return "", &AdmitError{Reason: AdmitReasonMissingTraceID}
	}
	runID := leaf.RunID(strings.ToLower(trimmed))
	if trimmed != traceID || !requestUUIDPattern.MatchString(string(runID)) {
		return "", &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return "", &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return runID, nil
}

func workflowVersion(configured string) string {
	if configured == "" {
		return defaultWorkflowVersion
	}
	return configured
}

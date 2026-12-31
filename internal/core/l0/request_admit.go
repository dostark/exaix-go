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
	if parsed.Frontmatter.Flow != nil || parsed.FlowDeclared {
		if parsed.Frontmatter.AgentRole != nil && *parsed.Frontmatter.AgentRole != "" {
			return AdmittedRun{}, &AdmitError{Reason: AdmitReasonFlowConflict}
		}
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonFlowUnsupported}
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
	objective := strings.TrimSpace(parsed.Body)
	if objective == "" {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonRequestEmpty}
	}
	requestID := leaf.RequestID(strings.TrimSuffix(facts.Filename, ".md"))
	if _, err := leaf.ParseRequestID(string(requestID)); err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	deliverable, deliverableErr := admittedDeliverable(parsed.Frontmatter)
	if deliverableErr != nil {
		return AdmittedRun{}, deliverableErr
	}
	tenant := facts.TenantID
	requester := schemas.RunRequesterClaim{Subject: facts.PrincipalID, Tenant: schemas.Set(tenant)}
	factoryRequest := schemas.FactoryRequest{
		RequestID: requestID, Deliverable: deliverable, Objective: objective,
		Scope: admittedScope(parsed.Frontmatter.Scope),
		Ingress: schemas.IngressProvenance{
			Source: leaf.IngressLocal, SourceRef: facts.Filename, ExternalEventID: facts.Filename,
			SenderClaim: string(facts.PrincipalID),
		},
		Trust: leaf.ContentTrustUntrusted, Requester: requester,
	}
	run := schemas.Run{
		RunID: runID, RequestID: requestID, Deliverable: deliverable,
		Requester:     requester,
		Agent:         schemas.RunAgent{Blueprint: role, Model: facts.Model, Version: defaultWorkflowVersion},
		Repository:    admittedRepository(facts.Portal),
		WorkingBranch: "factory/" + string(runID), WorkflowVersion: workflowVersion(facts.WorkflowVer),
	}
	ingressKey, err := DeriveIngressKey(IngressIdentity{
		TenantID: facts.TenantID, Source: leaf.IngressLocal, AdapterID: facts.AdapterID,
		EventID: facts.Filename + ":" + string(facts.FileSHA256),
	})
	if err != nil {
		return AdmittedRun{}, &AdmitError{Reason: AdmitReasonInvalidRequest}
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
		IngressKey: ingressKey, RunID: runID, FactoryRequest: factoryRequest, Run: run,
		RequestJSON: requestJSON, RunJSON: runJSON, FileSHA256: facts.FileSHA256,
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
	role := facts.Blueprint
	if frontmatter.AgentRole != nil && *frontmatter.AgentRole != "" {
		role = *frontmatter.AgentRole
	}
	if !agentRolePattern.MatchString(role) || len(role) > agentRoleMax {
		return "", &AdmitError{Reason: AdmitReasonInvalidRequest}
	}
	return role, nil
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

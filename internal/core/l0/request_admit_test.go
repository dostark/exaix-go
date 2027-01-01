package l0

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// admittedTraceID is the lowercase UUID trace of the admitted test request.
const admittedTraceID = "11111111-1111-4111-8111-111111111111"

func admittedParsed() ParsedRequestFile {
	return ParsedRequestFile{
		Frontmatter: RequestFrontmatter{TraceID: admittedTraceID, AgentRole: new("coder")},
		Body:        "Do the task.\n",
	}
}

func admittedFacts() LocalIngressFacts {
	return LocalIngressFacts{
		TenantID: leaf.TenantID("solo-local"), PrincipalID: leaf.SubjectID("user-1"),
		AdapterID: "workspace-request-watcher", Filename: "request-12345678.md",
		FileSHA256: leaf.Digest(strings.Repeat("a", 64)),
		Model:      "mock/model", Blueprint: "coder", WorkflowVer: "1.0.0",
	}
}

func TestBuildAdmittedRunValidatesAndRejectsHostileInputs(t *testing.T) {
	assertAdmittedRun(t)
	assertPortalAdmission(t)
	assertAdmissionRefusals(t)
	assertTraceNormalized(t)
	assertNonStringFlowRefused(t)
}

// assertTraceNormalized admits an uppercase UUID trace under its lowercase run ID.
func assertTraceNormalized(t *testing.T) {
	t.Helper()
	parsed := admittedParsed()
	parsed.Frontmatter.TraceID = strings.ToUpper(admittedTraceID)
	got, err := BuildAdmittedRun(parsed, admittedFacts())
	if err != nil || got.RunID != admittedTraceID {
		t.Fatalf("uppercase trace admitted as %q, %v", got.RunID, err)
	}
}

// assertNonStringFlowRefused refuses a parsed file that declares flow with a value that is not a string.
func assertNonStringFlowRefused(t *testing.T) {
	t.Helper()
	for _, value := range []string{"42", "true", "[ship]", "{name: ship}"} {
		parsed, err := ParseRequestFile("---\ntrace_id: " + admittedTraceID + "\nflow: " + value + "\n---\n\nDo it.\n")
		if err != nil {
			t.Fatalf("flow %s: %v", value, err)
		}
		_, err = BuildAdmittedRun(parsed, admittedFacts())
		var admitErr *AdmitError
		if !errors.As(err, &admitErr) || admitErr.Reason != AdmitReasonFlowUnsupported {
			t.Errorf("flow %s: got %v, want %s", value, err, AdmitReasonFlowUnsupported)
		}
	}
}

func assertAdmittedRun(t *testing.T) {
	t.Helper()
	got, err := BuildAdmittedRun(admittedParsed(), admittedFacts())
	if err != nil {
		t.Fatal(err)
	}
	if got.RunID != admittedTraceID || got.FactoryRequest.RequestID != "request-12345678" ||
		got.FactoryRequest.Trust != leaf.ContentTrustUntrusted || len(got.IngressKey) != 64 {
		t.Fatalf("admitted = %+v", got)
	}
	if _, decodeErr := schemas.DecodeFactoryRequest(got.RequestJSON, schemas.DefaultLimits()); decodeErr != nil {
		t.Fatalf("request bytes: %v", decodeErr)
	}
	if _, decodeErr := schemas.DecodeRun(got.RunJSON, schemas.DefaultLimits()); decodeErr != nil {
		t.Fatalf("run bytes: %v", decodeErr)
	}
	if bytes.Contains(got.RequestJSON, []byte(`"trust"`)) {
		t.Fatalf("request bytes carry derived trust: %s", got.RequestJSON)
	}
	again, err := BuildAdmittedRun(admittedParsed(), admittedFacts())
	if err != nil || again.IngressKey != got.IngressKey || !bytes.Equal(again.RequestJSON, got.RequestJSON) ||
		!bytes.Equal(again.RunJSON, got.RunJSON) {
		t.Fatalf("second admission differs: %+v %v", again, err)
	}
}

const admittedBaseSHA = "0123456789abcdef0123456789abcdef01234567"

func assertPortalAdmission(t *testing.T) {
	t.Helper()
	portal := admittedFacts()
	portal.Portal = &PortalTarget{Alias: "docs", DefaultBranch: "main", BaseSHA: admittedBaseSHA}
	bound, err := BuildAdmittedRun(admittedParsed(), portal)
	if err != nil || bound.Run.Repository.ID != "portal/docs" || bound.Run.Repository.BaseRef != "main" ||
		bound.Run.Repository.BaseSHA != admittedBaseSHA {
		t.Fatalf("portal admission = %+v %v", bound, err)
	}
	missing := admittedFacts()
	missing.Portal = &PortalTarget{Alias: "docs", DefaultBranch: "main"}
	if _, err = BuildAdmittedRun(admittedParsed(), missing); err == nil {
		t.Fatal("portal admission accepted a missing submitted base SHA")
	}
	for _, base := range []string{"", "abc", strings.Repeat("0", 40), strings.Repeat("A", 40)} {
		facts := admittedFacts()
		facts.Portal = &PortalTarget{Alias: "docs", DefaultBranch: "main", BaseSHA: base}
		_, err = BuildAdmittedRun(admittedParsed(), facts)
		var admitErr *AdmitError
		if !errors.As(err, &admitErr) || admitErr.Reason != AdmitReasonPortalBindingMissing {
			t.Errorf("portal base %q: got %v, want %s", base, err, AdmitReasonPortalBindingMissing)
		}
	}
}

func TestBuildAdmittedRunDeliverableDefaultsAndChoices(t *testing.T) {
	t.Parallel()
	got, err := BuildAdmittedRun(admittedParsed(), admittedFacts())
	if err != nil {
		t.Fatal(err)
	}
	if got.FactoryRequest.Deliverable != leaf.DeliverableCodeChange ||
		got.Run.Deliverable != leaf.DeliverableCodeChange {
		t.Fatalf("default deliverable = %q/%q, want code_change",
			got.FactoryRequest.Deliverable, got.Run.Deliverable)
	}
	for _, kind := range []leaf.DeliverableKind{
		leaf.DeliverablePlan, leaf.DeliverableSpecification, leaf.DeliverableBrief, leaf.DeliverableInvestigation,
	} {
		parsed, parseErr := ParseRequestFile("---\ntrace_id: " + admittedTraceID +
			"\ndeliverable: " + string(kind) + "\nagent_role: coder\n---\n\nDo it.\n")
		if parseErr != nil {
			t.Fatalf("parse %s: %v", kind, parseErr)
		}
		admitted, admitErr := BuildAdmittedRun(parsed, admittedFacts())
		if admitErr != nil || admitted.FactoryRequest.Deliverable != kind ||
			admitted.Run.Deliverable != kind {
			t.Fatalf("deliverable %s = %+v, %v", kind, admitted, admitErr)
		}
	}
	_, parseErr := ParseRequestFile("---\ntrace_id: " + admittedTraceID +
		"\ndeliverable: unknown\n---\n\nDo it.\n")
	var fileErr *RequestFileError
	if !errors.As(parseErr, &fileErr) || fileErr.Category != RequestFileErrorDeliverableInvalid {
		t.Fatalf("invalid deliverable: got %v, want %s", parseErr, RequestFileErrorDeliverableInvalid)
	}
}

func assertAdmissionRefusals(t *testing.T) {
	t.Helper()
	cases := map[string]struct {
		parsed ParsedRequestFile
		facts  LocalIngressFacts
		reason string
	}{
		"flow": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				flow := "ship"
				p.Frontmatter.Flow = &flow
				p.Frontmatter.AgentRole = nil
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonFlowUnsupported,
		},
		"flow and agent": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				flow := "ship"
				p.Frontmatter.Flow = &flow
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonFlowConflict,
		},
		"bad role": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				p.Frontmatter.AgentRole = new("../secret")
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonInvalidRequest,
		},
		"padded trace id": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				p.Frontmatter.TraceID = " " + admittedTraceID
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonInvalidRequest,
		},
		"generic trace id": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				p.Frontmatter.TraceID = "run-1"
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonInvalidRequest,
		},
		"missing trace id": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				p.Frontmatter.TraceID = ""
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonMissingTraceID,
		},
		"empty body": {
			parsed: func() ParsedRequestFile {
				p := admittedParsed()
				p.Body = "  "
				return p
			}(),
			facts: admittedFacts(), reason: AdmitReasonRequestEmpty,
		},
		"bad digest": {
			parsed: admittedParsed(),
			facts: func() LocalIngressFacts {
				f := admittedFacts()
				f.FileSHA256 = "abc"
				return f
			}(), reason: AdmitReasonInvalidRequest,
		},
		"empty model": {
			parsed: admittedParsed(),
			facts: func() LocalIngressFacts {
				f := admittedFacts()
				f.Model = ""
				return f
			}(), reason: AdmitReasonInvalidRequest,
		},
		"bad portal alias": {
			parsed: admittedParsed(),
			facts: func() LocalIngressFacts {
				f := admittedFacts()
				f.Portal = &PortalTarget{Alias: "../docs"}
				return f
			}(), reason: AdmitReasonInvalidRequest,
		},
	}
	for name, test := range cases {
		_, err := BuildAdmittedRun(test.parsed, test.facts)
		var admitErr *AdmitError
		if !errors.As(err, &admitErr) || admitErr.Reason != test.reason {
			t.Errorf("%s: got %v, want %s", name, err, test.reason)
		}
	}
}

func communicationFacts() CommunicationIngressFacts {
	return CommunicationIngressFacts{
		TenantID: "solo-local", PrincipalID: leaf.SubjectID("operator-1"),
		AdapterID: "telegram-phone-bridge", ExternalEventID: "update-7",
		SenderClaim:   "mallory-claim",
		ContentSHA256: leaf.Digest(strings.Repeat("b", 64)),
		Model:         "mock/model", Blueprint: "coder", WorkflowVer: "1.0.0",
	}
}

func TestBuildAdmittedCommunicationRunUsesVerifiedFacts(t *testing.T) {
	t.Parallel()
	parsed := ParsedRequestFile{
		Frontmatter: RequestFrontmatter{TraceID: admittedTraceID},
		Body:        "Fix the parser.\n",
	}
	got, err := BuildAdmittedCommunicationRun(parsed, communicationFacts())
	if err != nil {
		t.Fatal(err)
	}
	wantKey, keyErr := DeriveIngressKey(IngressIdentity{
		TenantID: "solo-local", Source: leaf.IngressCommunication,
		AdapterID: "telegram-phone-bridge", EventID: "update-7",
	})
	if keyErr != nil {
		t.Fatal(keyErr)
	}
	if got.IngressKey != wantKey {
		t.Fatalf("ingress key = %q, want communication key %q", got.IngressKey, wantKey)
	}
	req := got.FactoryRequest
	if req.Ingress.Source != leaf.IngressCommunication ||
		req.Ingress.SourceRef != "telegram-phone-bridge" ||
		req.Ingress.ExternalEventID != "update-7" || req.Ingress.SenderClaim != "mallory-claim" {
		t.Fatalf("provenance = %+v", req.Ingress)
	}
	if req.Requester.Subject != "operator-1" || req.Requester.Tenant.Value != "solo-local" ||
		req.Trust != leaf.ContentTrustUntrusted {
		t.Fatalf("requester/trust = %+v %q", req.Requester, req.Trust)
	}
	if !strings.HasPrefix(string(req.RequestID), "ingress-") {
		t.Fatalf("request id = %q, want ingress-derived id", req.RequestID)
	}
	again, err := BuildAdmittedCommunicationRun(parsed, communicationFacts())
	if err != nil || again.IngressKey != got.IngressKey || again.FactoryRequest.RequestID != req.RequestID {
		t.Fatalf("redelivery differs: %+v %v", again, err)
	}
}

func TestBuildAdmittedCommunicationRunRejectsInvalidFacts(t *testing.T) {
	t.Parallel()
	parsed := ParsedRequestFile{
		Frontmatter: RequestFrontmatter{TraceID: admittedTraceID},
		Body:        "Fix it.\n",
	}
	for name, edit := range map[string]func(*CommunicationIngressFacts){
		"blank event":   func(f *CommunicationIngressFacts) { f.ExternalEventID = " " },
		"empty adapter": func(f *CommunicationIngressFacts) { f.AdapterID = "" },
		"bad digest":    func(f *CommunicationIngressFacts) { f.ContentSHA256 = "abc" },
		"empty model":   func(f *CommunicationIngressFacts) { f.Model = "" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			facts := communicationFacts()
			edit(&facts)
			_, err := BuildAdmittedCommunicationRun(parsed, facts)
			var admitErr *AdmitError
			if !errors.As(err, &admitErr) || admitErr.Reason != AdmitReasonInvalidRequest {
				t.Fatalf("error = %v, want %s", err, AdmitReasonInvalidRequest)
			}
		})
	}
}

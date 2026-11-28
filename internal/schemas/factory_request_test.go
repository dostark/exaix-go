package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const factoryRequestIngress = `"ingress":{"source":"tracker","source_ref":"issue-1",` +
	`"external_event_id":"evt-1","sender_claim":"someone"},`

func factoryRequestJSON(extra string) string {
	return `{"schema_version":1,"request_id":"req-1","deliverable":"code_change",` +
		`"objective":"deliver the change",` +
		`"scope":{"includes":["a"],"excludes":[]},` + factoryRequestIngress +
		`"requester":{"subject":"user-1"}` + extra + `}`
}

func factoryRequestFullJSON() string {
	return `{"schema_version":1,"request_id":"req-1","specification_id":"spec-1","phase_id":"phase-1",` +
		`"parent_request_id":"req-0","depends_on":["req-2","req-3"],"deliverable":"code_change",` +
		`"objective":"deliver the change","scope":{"includes":["a"],"excludes":[]},` +
		`"ingress":{"source":"agent_protocol","source_ref":"peer-1","external_event_id":"evt-2",` +
		`"sender_claim":"agent","signature_ref":"receipt-1","parent_trace_ids":["trace-1"]},` +
		`"requester":{"subject":"user-1","tenant":"tenant-1"}}`
}

func mustDecodeFactoryRequest(t *testing.T, doc string) FactoryRequest {
	t.Helper()
	request, err := DecodeFactoryRequest([]byte(doc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode Factory request: %v", err)
	}
	return request
}

func TestFactoryRequestStrictDecode(t *testing.T) {
	t.Parallel()

	decoder, ok := Decoders()["factory.FactoryRequest"]
	if !ok {
		t.Fatal("the registry has no factory.FactoryRequest decoder")
	}
	decoded, err := decoder([]byte(factoryRequestJSON("")), DefaultLimits())
	if err != nil {
		t.Fatalf("registry decode: %v", err)
	}
	if _, ok := decoded.(FactoryRequest); !ok {
		t.Fatalf("registry returned %T, want schemas.FactoryRequest", decoded)
	}
	assertMinimalFactoryRequest(t, mustDecodeFactoryRequest(t, factoryRequestJSON("")))
	assertFullFactoryRequest(t, mustDecodeFactoryRequest(t, factoryRequestFullJSON()))
}

func assertMinimalFactoryRequest(t *testing.T, request FactoryRequest) {
	t.Helper()
	if request.RequestID != "req-1" || request.Deliverable != leaf.DeliverableCodeChange ||
		request.Objective != "deliver the change" {
		t.Errorf("identity fields = %+v", request)
	}
	if request.Trust != leaf.ContentTrustUntrusted {
		t.Errorf("trust = %q, want untrusted", request.Trust)
	}
	if !request.SpecificationID.IsAbsent() || !request.PhaseID.IsAbsent() ||
		!request.ParentRequestID.IsAbsent() || !request.Ingress.SignatureRef.IsAbsent() {
		t.Errorf("optional fields are present: %+v", request)
	}
	if request.Ingress.Source != leaf.IngressTracker || request.Ingress.SourceRef != "issue-1" ||
		request.Ingress.ExternalEventID != "evt-1" || request.Ingress.SenderClaim != "someone" {
		t.Errorf("ingress = %+v", request.Ingress)
	}
	if request.Requester.Subject != "user-1" || !request.Requester.Tenant.IsAbsent() {
		t.Errorf("requester = %+v", request.Requester)
	}
}

func assertFullFactoryRequest(t *testing.T, request FactoryRequest) {
	t.Helper()
	if request.SpecificationID.Value != "spec-1" || request.PhaseID.Value != "phase-1" ||
		request.ParentRequestID.Value != "req-0" {
		t.Errorf("optional ids = %+v", request)
	}
	if !slices.Equal(request.DependsOn, []leaf.RequestID{"req-2", "req-3"}) {
		t.Errorf("depends on = %v", request.DependsOn)
	}
	if request.Ingress.SignatureRef.Value != "receipt-1" ||
		!slices.Equal(request.Ingress.ParentTraceIDs, []string{"trace-1"}) {
		t.Errorf("ingress extras = %+v", request.Ingress)
	}
	if request.Requester.Tenant.Value != "tenant-1" {
		t.Errorf("requester tenant = %+v", request.Requester)
	}
}

func TestFactoryRequestStrictDecodeRejects(t *testing.T) {
	t.Parallel()

	scope := `"scope":{"includes":["a"],"excludes":[]},`
	replaced := func(name, old, fresh, path string) factoryRequestRejection {
		return factoryRequestRejection{
			name: name, doc: strings.Replace(factoryRequestJSON(""), old, fresh, 1), path: path,
		}
	}
	for _, test := range []factoryRequestRejection{
		replaced("no version", `"schema_version":1,`, ``, "schema_version"),
		replaced("no request", `"request_id":"req-1",`, ``, "request_id"),
		replaced("null request", `"request_id":"req-1"`, `"request_id":null`, "request_id"),
		replaced("no deliverable", `"deliverable":"code_change",`, ``, "deliverable"),
		replaced("unknown deliverable", `"deliverable":"code_change"`, `"deliverable":"email"`, "deliverable"),
		replaced("no objective", `"objective":"deliver the change",`, ``, "objective"),
		replaced("empty objective", `"objective":"deliver the change"`, `"objective":""`, "objective"),
		replaced("no scope", scope, ``, "scope"),
		replaced("null scope", strings.TrimSuffix(scope, ","), `"scope":null`, "scope"),
		replaced("no ingress", factoryRequestIngress, ``, "ingress"),
		replaced("null ingress", strings.TrimSuffix(factoryRequestIngress, ","), `"ingress":null`, "ingress"),
		replaced("unknown source", `"source":"tracker"`, `"source":"email"`, "source"),
		replaced("no source ref", `"source_ref":"issue-1",`, ``, "source_ref"),
		replaced("no event id", `"external_event_id":"evt-1",`, ``, "external_event_id"),
		replaced("no sender claim", `"sender_claim":"someone"`, `"sender_claim":""`, "sender_claim"),
		replaced("null signature", `"sender_claim":"someone"`,
			`"sender_claim":"someone","signature_ref":null`, "signature_ref"),
		replaced("null traces", `"sender_claim":"someone"`,
			`"sender_claim":"someone","parent_trace_ids":null`, "parent_trace_ids"),
		replaced("no requester", `,"requester":{"subject":"user-1"}`+`}`, `}`, "requester"),
		replaced("null requester", `"requester":{"subject":"user-1"}`, `"requester":null`, "requester"),
		replaced("unknown requester key", `"subject":"user-1"`, `"subject":"user-1","kind":"person"`, "requester"),
		replaced("duplicate depends on", `"requester":`, `"depends_on":["req-2","req-2"],"requester":`, "depends_on"),
		replaced("null specification", `"requester":`, `"specification_id":null,"requester":`, "specification_id"),
		replaced("bad specification", `"requester":`, `"specification_id":"","requester":`, "specification_id"),
		replaced("spoofed trust", `"requester":`, `"trust":"operator_authored","requester":`, "trust"),
		replaced("unknown key", `"requester":`, `"admin":true,"requester":`, "admin"),
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeFactoryRequest([]byte(test.doc), DefaultLimits())
			if err == nil {
				t.Fatalf("decoded an invalid Factory request: %s", test.doc)
			}
			if !strings.Contains(err.Error(), test.path) {
				t.Errorf("error %q does not name %q", err, test.path)
			}
		})
	}
}

type factoryRequestRejection struct {
	name string
	doc  string
	path string
}

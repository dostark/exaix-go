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

func TestEncodeFactoryRequestAndRunRoundTrip(t *testing.T) {
	assertFactoryRequestBytes(t)
	assertFactoryRequestNulls(t)
	assertRunBytes(t)
}

func TestEncodeRunRoundTrip(t *testing.T) {
	assertRunBytes(t)
}

func sampleFactoryRequest() FactoryRequest {
	return FactoryRequest{
		RequestID: "req-1", SpecificationID: Set(leaf.SpecificationID("spec-1")),
		PhaseID: Set(leaf.PhaseID("phase-1")), DependsOn: []leaf.RequestID{"req-0"},
		Deliverable: leaf.DeliverablePlan, Objective: "Do it.",
		Scope: RequestScope{Includes: []string{"src/"}},
		Ingress: IngressProvenance{
			Source: leaf.IngressLocal, SourceRef: "request-1.md", ExternalEventID: "request-1.md",
			SenderClaim: "user-1",
		},
		Requester: RunRequesterClaim{Subject: "user-1", Tenant: Set(leaf.TenantID("tenant-1"))},
	}
}

func assertFactoryRequestBytes(t *testing.T) {
	t.Helper()
	request := sampleFactoryRequest()
	got, err := EncodeFactoryRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":1,"request_id":"req-1","specification_id":"spec-1","phase_id":"phase-1",` +
		`"depends_on":["req-0"],"deliverable":"plan","objective":"Do it.",` +
		`"scope":{"excludes":[],"includes":["src/"]},` +
		`"ingress":{"external_event_id":"request-1.md","sender_claim":"user-1","source":"local",` +
		`"source_ref":"request-1.md"},"requester":{"subject":"user-1","tenant":"tenant-1"}}`
	if string(got) != want {
		t.Fatalf("bytes\n got  %s\n want %s", got, want)
	}
	decoded, err := DecodeFactoryRequest(got, DefaultLimits())
	if err != nil || decoded.RequestID != request.RequestID || decoded.Trust != leaf.ContentTrustUntrusted {
		t.Fatalf("decode = %+v, %v", decoded, err)
	}
	again, err := EncodeFactoryRequest(decoded)
	if err != nil || string(again) != string(got) {
		t.Fatalf("second encode = %s, %v", again, err)
	}
}

func assertFactoryRequestNulls(t *testing.T) {
	t.Helper()
	request := sampleFactoryRequest()
	request.SpecificationID = Null[leaf.SpecificationID]()
	request.PhaseID = Absent[leaf.PhaseID]()
	request.ParentRequestID = Absent[leaf.RequestID]()
	request.DependsOn = nil
	request.Requester = RunRequesterClaim{Subject: "user-1"}
	null, err := EncodeFactoryRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(null), `"specification_id"`) || strings.Contains(string(null), `"parent_request_id"`) ||
		strings.Contains(string(null), `"depends_on"`) || strings.Contains(string(null), `"trust"`) ||
		strings.Contains(string(null), `"tenant"`) {
		t.Fatalf("null/absent bytes = %s", null)
	}
}

func assertRunBytes(t *testing.T) {
	t.Helper()
	run := Run{
		RunID: "run-1", RequestID: "req-1", Deliverable: leaf.DeliverablePlan,
		Requester:     RunRequesterClaim{Subject: "user-1", Tenant: Set(leaf.TenantID("tenant-1"))},
		Agent:         RunAgent{Blueprint: "coder", Model: "mock/model", Version: "1.0.0"},
		Repository:    RunRepository{ID: "repo-1", BaseRef: "main", BaseSHA: nullOID()},
		WorkingBranch: "factory/run-1", WorkflowVersion: "1.0.0",
	}
	runBytes, err := EncodeRun(run)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema_version":1,"run_id":"run-1","request_id":"req-1",` +
		`"requester":{"subject":"user-1","tenant":"tenant-1"},` +
		`"agent":{"blueprint":"coder","model":"mock/model","version":"1.0.0"},` +
		`"repository":{"base_ref":"main","base_sha":"` + nullOID() + `","id":"repo-1"},` +
		`"working_branch":"factory/run-1","workflow_version":"1.0.0","deliverable":"plan"}`
	if string(runBytes) != want {
		t.Fatalf("run bytes\n got  %s\n want %s", runBytes, want)
	}
	decoded, err := DecodeRun(runBytes, DefaultLimits())
	if err != nil || decoded.RunID != run.RunID {
		t.Fatalf("run decode = %+v, %v", decoded, err)
	}
	again, err := EncodeRun(decoded)
	if err != nil || string(again) != string(runBytes) {
		t.Fatalf("second run encode = %s, %v", again, err)
	}
}

func nullOID() string { return strings.Repeat("0", 40) }

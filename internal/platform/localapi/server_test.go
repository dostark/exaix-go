package localapi

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/ingress"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testTokenRequester = "requester-token-for-tests"
	testTokenAdmin     = "admin-token-for-tests"
	testTokenReviewer  = "reviewer-token-for-tests"
	testTokenRevoked   = "revoked-token-for-tests"
	testTokenError     = "error-token-for-tests"
	testEventPath      = "/v1/ingress/events"
	testSourceIP       = "192.0.2.10:40000"
	testValidBody      = `{"text":"please review this","sender_claim":"claimed-caller"}`
)

func testNow() time.Time {
	return time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
}

type fakeAuthResult struct {
	client journalstore.RegisteredClient
	ok     bool
	err    error
}

type fakeAuthenticator struct {
	byToken map[string]fakeAuthResult
	calls   int
}

func (f *fakeAuthenticator) AuthenticateRegisteredClient(
	_ context.Context, token string,
) (journalstore.RegisteredClient, bool, error) {
	f.calls++
	result, found := f.byToken[token]
	if !found {
		return journalstore.RegisteredClient{}, false, nil
	}
	return result.client, result.ok, result.err
}

type fakeAdmission struct {
	seen  map[string]bool
	calls []ingress.AdmissionRequest
	err   error
}

func (f *fakeAdmission) AdmitIngress(
	_ context.Context, req ingress.AdmissionRequest,
) (ingress.AdmissionResult, error) {
	f.calls = append(f.calls, req)
	if f.err != nil {
		return ingress.AdmissionResult{}, f.err
	}
	key := string(req.TenantID) + "|" + req.AdapterID + "|" + req.ExternalEventID
	if f.seen[key] {
		return ingress.AdmissionResult{Duplicate: true, IngressKey: "fixture-key"}, nil
	}
	f.seen[key] = true
	return ingress.AdmissionResult{
		RunID:      leaf.RunID("11111111-1111-4111-8111-111111111111"),
		IngressKey: "fixture-key", Duplicate: false,
	}, nil
}

func testClient(id string, role journalstore.ClientRole) journalstore.RegisteredClient {
	return journalstore.RegisteredClient{
		ClientID:           id,
		CanonicalPrincipal: leaf.SubjectID("principal-" + id),
		TenantID:           leaf.TenantID("tenant-local"),
		Role:               role,
	}
}

func defaultFakeAuth() *fakeAuthenticator {
	return &fakeAuthenticator{byToken: map[string]fakeAuthResult{
		testTokenRequester: {client: testClient("client-requester", journalstore.ClientRoleRequester), ok: true},
		testTokenAdmin:     {client: testClient("client-admin", journalstore.ClientRoleAdmin), ok: true},
		testTokenReviewer:  {client: testClient("client-reviewer", journalstore.ClientRoleReviewer), ok: true},
		testTokenRevoked:   {client: testClient("client-revoked", journalstore.ClientRoleRequester), ok: false},
		testTokenError:     {ok: false, err: errors.New("fixture store failure")},
	}}
}

func writeTestCertPair(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	certDER, err := x509.CreateCertificate(
		rand.Reader, testCertTemplate(), testCertTemplate(), &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(
		&pem.Block{Type: "CERTIFICATE", Bytes: certDER}), 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(
		&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certPath, keyPath
}

func testCertTemplate() *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    testNow().Add(-time.Hour),
		NotAfter:     testNow().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}
}

type testServer struct {
	server    *Server
	auth      *fakeAuthenticator
	admission *fakeAdmission
	logs      *bytes.Buffer
	now       time.Time
}

func newTestServer(t *testing.T, mutate func(*schemas.LocalAPIConfig)) *testServer {
	t.Helper()
	dir := t.TempDir()
	certPath, keyPath := writeTestCertPair(t, dir)
	ts := &testServer{
		auth:      defaultFakeAuth(),
		admission: &fakeAdmission{seen: map[string]bool{}},
		logs:      &bytes.Buffer{},
		now:       testNow(),
	}
	logger := slog.New(slog.NewJSONHandler(ts.logs, nil))
	gateway, err := ingress.NewGateway(NewClientResolver(), ts.admission, logger)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	cfg := schemas.LocalAPIConfig{
		Enabled: true, Listen: "127.0.0.1:0", CertPath: certPath, KeyPath: keyPath,
		RequestsPerMinute: 60,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	server, err := NewServer(cfg, ts.auth, gateway, logger, func() time.Time { return ts.now })
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if server == nil {
		t.Fatal("NewServer returned nil server for enabled config")
	}
	ts.server = server
	return ts
}

type requestSpec struct {
	method, path, token, timestamp, eventID, body, remoteAddr string
}

func (ts *testServer) doRequest(t *testing.T, spec requestSpec) *httptest.ResponseRecorder {
	t.Helper()
	body := strings.NewReader(spec.body)
	req := httptest.NewRequestWithContext(t.Context(), spec.method, spec.path, body)
	if spec.token != "" {
		req.Header.Set("Authorization", "Bearer "+spec.token)
	}
	if spec.timestamp != "" {
		req.Header.Set("X-Exaix-Timestamp", spec.timestamp)
	}
	if spec.eventID != "" {
		req.Header.Set("X-Exaix-Event-Id", spec.eventID)
	}
	req.RemoteAddr = spec.remoteAddr
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	return rec
}

func (ts *testServer) postEvent(
	t *testing.T, token, eventID, body, remoteAddr string,
) *httptest.ResponseRecorder {
	t.Helper()
	stamp := strconv.FormatInt(ts.now.Unix(), 10)
	spec := requestSpec{
		method: http.MethodPost, path: testEventPath, token: token,
		timestamp: stamp, eventID: eventID, body: body, remoteAddr: remoteAddr,
	}
	return ts.doRequest(t, spec)
}

func requireStatusBody(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) map[string]any {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("response body is not one JSON object: %v (%s)", err, rec.Body.String())
	}
	return decoded
}

func TestLocalAPIHealthAndReadyUnauthenticated(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, nil)
	for _, tc := range []struct{ path, want string }{
		{"/healthz", "ok"},
		{"/readyz", "ready"},
	} {
		spec := requestSpec{method: http.MethodGet, path: tc.path, remoteAddr: testSourceIP}
		rec := ts.doRequest(t, spec)
		body := requireStatusBody(t, rec, http.StatusOK)
		if body["status"] != tc.want {
			t.Fatalf("%s status field = %v, want %q", tc.path, body["status"], tc.want)
		}
		for _, leak := range []string{"client-", "principal-", testTokenRequester} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Fatalf("%s body leaks client data: %s", tc.path, rec.Body.String())
			}
		}
	}
	postHealth := requestSpec{method: http.MethodPost, path: "/healthz", remoteAddr: testSourceIP}
	rec := ts.doRequest(t, postHealth)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz = %d, want 405", rec.Code)
	}
}

func TestLocalAPIAdmitsWebhookWithVerifiedPrincipal(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, nil)
	rec := ts.postEvent(t, testTokenRequester, "evt-1", testValidBody, testSourceIP)
	body := requireStatusBody(t, rec, http.StatusOK)
	if duplicate, _ := body["duplicate"].(bool); duplicate {
		t.Fatalf("duplicate = %v, want false; body=%s", body["duplicate"], rec.Body.String())
	}
	if len(ts.admission.calls) != 1 {
		t.Fatalf("admission calls = %d, want 1", len(ts.admission.calls))
	}
	call := ts.admission.calls[0]
	wantPrincipal := leaf.SubjectID("principal-client-requester")
	if call.PrincipalID != wantPrincipal || call.TenantID != leaf.TenantID("tenant-local") {
		t.Fatalf("principal/tenant = %s/%s, want verified client row", call.PrincipalID, call.TenantID)
	}
	if call.SenderClaim != "claimed-caller" {
		t.Fatalf("sender claim = %q, want the claim-only body value", call.SenderClaim)
	}
	if call.AdapterID != "localapi" || call.ExternalEventID != "evt-1" {
		t.Fatalf("adapter/event = %q/%q, want localapi/evt-1", call.AdapterID, call.ExternalEventID)
	}
	adminRec := ts.postEvent(t, testTokenAdmin, "evt-admin", testValidBody, testSourceIP)
	requireStatusBody(t, adminRec, http.StatusOK)
	if len(ts.admission.calls) != 2 {
		t.Fatalf("admission calls after admin = %d, want 2", len(ts.admission.calls))
	}
}

func TestLocalAPIRejectsReplayTimestamps(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		when time.Time
		set  bool
	}{
		{name: "missing", set: false},
		{name: "six minutes old", when: testNow().Add(-6 * time.Minute), set: true},
		{name: "six minutes ahead", when: testNow().Add(6 * time.Minute), set: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := newTestServer(t, nil)
			stamp := ""
			if tc.set {
				stamp = strconv.FormatInt(tc.when.Unix(), 10)
			}
			spec := requestSpec{
				method: http.MethodPost, path: testEventPath, token: testTokenRequester,
				timestamp: stamp, eventID: "evt-replay", body: testValidBody, remoteAddr: testSourceIP,
			}
			rec := ts.doRequest(t, spec)
			requireStatusBody(t, rec, http.StatusForbidden)
			if len(ts.admission.calls) != 0 {
				t.Fatalf("admission calls = %d, want 0 for replay", len(ts.admission.calls))
			}
			if !strings.Contains(ts.logs.String(), EventLocalAPIReplayRejected) {
				t.Fatalf("logs lack %s: %s", EventLocalAPIReplayRejected, ts.logs.String())
			}
			if strings.Contains(ts.logs.String(), testTokenRequester) {
				t.Fatalf("logs carry the bearer token: %s", ts.logs.String())
			}
		})
	}
	malformed := newTestServer(t, nil)
	malformedSpec := requestSpec{
		method: http.MethodPost, path: testEventPath, token: testTokenRequester,
		timestamp: "not-a-number", eventID: "evt-malformed", body: testValidBody, remoteAddr: testSourceIP,
	}
	rec := malformed.doRequest(t, malformedSpec)
	requireStatusBody(t, rec, http.StatusForbidden)
	if !strings.Contains(malformed.logs.String(), EventLocalAPIReplayRejected) {
		t.Fatalf("malformed timestamp logs lack replay record: %s", malformed.logs.String())
	}
	boundary := newTestServer(t, nil)
	for _, offset := range []time.Duration{-5 * time.Minute, 5 * time.Minute} {
		stamp := strconv.FormatInt(testNow().Add(offset).Unix(), 10)
		spec := requestSpec{
			method: http.MethodPost, path: testEventPath, token: testTokenRequester,
			timestamp: stamp, remoteAddr: testSourceIP, body: testValidBody,
			eventID: "evt-boundary-" + strconv.FormatInt(int64(offset/time.Minute), 10),
		}
		rec := boundary.doRequest(t, spec)
		requireStatusBody(t, rec, http.StatusOK)
	}
}

func TestLocalAPIRejectsOversizedBody(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, nil)
	oversized := `{"text":"` + strings.Repeat("a", (1<<20)+1) + `"}`
	rec := ts.postEvent(t, testTokenRequester, "evt-big", oversized, testSourceIP)
	requireStatusBody(t, rec, http.StatusRequestEntityTooLarge)
	if len(ts.admission.calls) != 0 {
		t.Fatalf("admission calls = %d, want 0 for oversized body", len(ts.admission.calls))
	}
}

func TestLocalAPIRejectsMalformedAndSmuggledBodies(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, body string }{
		{name: "malformed json", body: `{"text":`},
		{name: "unknown tenant key", body: `{"text":"hi","tenant_id":"evil"}`},
		{name: "unknown principal key", body: `{"text":"hi","principal_id":"evil"}`},
		{name: "trailing data", body: `{"text":"hi"} {"text":"again"}`},
		{name: "empty text", body: `{"text":""}`},
		{name: "missing text type", body: `{"text":42}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := newTestServer(t, nil)
			rec := ts.postEvent(t, testTokenRequester, "evt-bad", tc.body, testSourceIP)
			requireStatusBody(t, rec, http.StatusBadRequest)
			if len(ts.admission.calls) != 0 {
				t.Fatalf("admission calls = %d, want 0 for bad body %q", len(ts.admission.calls), tc.name)
			}
		})
	}
}

func TestLocalAPIRejectsReviewerAndGuestRoles(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, nil)
	rec := ts.postEvent(t, testTokenReviewer, "evt-reviewer", testValidBody, testSourceIP)
	requireStatusBody(t, rec, http.StatusForbidden)
	if len(ts.admission.calls) != 0 {
		t.Fatalf("admission calls = %d, want 0 for reviewer role", len(ts.admission.calls))
	}
}

func TestLocalAPIRevokedUnknownAndErrorTokensShare401(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, nil)
	bodies := map[string]string{}
	for name, token := range map[string]string{
		"revoked": testTokenRevoked, "unknown": "unknown-token-value", "store error": testTokenError,
	} {
		rec := ts.postEvent(t, token, "evt-"+strings.ReplaceAll(name, " ", "-"), testValidBody, testSourceIP)
		requireStatusBody(t, rec, http.StatusUnauthorized)
		bodies[name] = rec.Body.String()
	}
	if bodies["revoked"] != bodies["unknown"] || bodies["revoked"] != bodies["store error"] {
		t.Fatalf("401 bodies differ (oracle): %v", bodies)
	}
	noAuthSpec := requestSpec{
		method: http.MethodPost, path: testEventPath, timestamp: "1",
		eventID: "evt-noauth", body: testValidBody, remoteAddr: testSourceIP,
	}
	noAuth := ts.doRequest(t, noAuthSpec)
	requireStatusBody(t, noAuth, http.StatusUnauthorized)
	if len(ts.admission.calls) != 0 {
		t.Fatalf("admission calls = %d, want 0 for denied tokens", len(ts.admission.calls))
	}
}

func TestLocalAPIGatewayErrorsMapToStatuses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		arrange    func(ts *testServer)
		body       string
		wantStatus int
		wantField  string
		wantCalls  int
	}{
		{
			name: "infra admission failure is 502",
			arrange: func(ts *testServer) {
				ts.admission.err = errors.New("fixture admission down")
			},
			body: testValidBody, wantStatus: http.StatusBadGateway,
			wantField: "ingress_unavailable", wantCalls: 1,
		},
		{
			name: "permanent refusal is 403",
			arrange: func(ts *testServer) {
				ts.admission.err = fmt.Errorf("fixture refusal: %w", ingress.ErrAdmissionPermanentRefusal)
			},
			body: testValidBody, wantStatus: http.StatusForbidden,
			wantField: "forbidden", wantCalls: 1,
		},
		{
			name:       "invalid envelope is 400",
			body:       `{"text":"please review this","sender_claim":"bad\u0001claim"}`,
			wantStatus: http.StatusBadRequest, wantField: "bad_request", wantCalls: 0,
		},
		{
			name: "unknown principal is 401",
			arrange: func(ts *testServer) {
				revoked := testClient("client-requester", journalstore.ClientRoleRequester)
				revokedAt := testNow()
				revoked.RevokedAt = &revokedAt
				ts.auth.byToken[testTokenRequester] = fakeAuthResult{client: revoked, ok: true}
			},
			body: testValidBody, wantStatus: http.StatusUnauthorized,
			wantField: "unauthorized", wantCalls: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := newTestServer(t, nil)
			if tc.arrange != nil {
				tc.arrange(ts)
			}
			rec := ts.postEvent(t, testTokenRequester, "evt-gateway-error", tc.body, testSourceIP)
			body := requireStatusBody(t, rec, tc.wantStatus)
			if body["status"] != tc.wantField {
				t.Fatalf("status field = %v, want %q; body=%s", body["status"], tc.wantField, rec.Body.String())
			}
			if len(ts.admission.calls) != tc.wantCalls {
				t.Fatalf("admission calls = %d, want %d", len(ts.admission.calls), tc.wantCalls)
			}
			if len(ts.admission.seen) != 0 {
				t.Fatalf("admitted keys = %v, want none", ts.admission.seen)
			}
		})
	}
}

func TestLocalAPIRejectsMissingAndInvalidEventID(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		eventID string
	}{
		{name: "missing", eventID: ""},
		{name: "oversize", eventID: strings.Repeat("e", maxEventIDBytes+1)},
		{name: "control character", eventID: "evt-\x01bad"},
		{name: "surrounding space", eventID: " evt-space"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ts := newTestServer(t, nil)
			rec := ts.postEvent(t, testTokenRequester, tc.eventID, testValidBody, testSourceIP)
			body := requireStatusBody(t, rec, http.StatusBadRequest)
			if body["status"] != "bad_request" {
				t.Fatalf("status field = %v, want bad_request; body=%s", body["status"], rec.Body.String())
			}
			if len(ts.admission.calls) != 0 {
				t.Fatalf("admission calls = %d, want 0 for invalid event ID", len(ts.admission.calls))
			}
		})
	}
}

func TestLocalAPIDuplicateEventIsIdempotent200(t *testing.T) {
	t.Parallel()
	ts := newTestServer(t, nil)
	first := ts.postEvent(t, testTokenRequester, "evt-dup", testValidBody, testSourceIP)
	firstBody := requireStatusBody(t, first, http.StatusOK)
	if duplicate, _ := firstBody["duplicate"].(bool); duplicate {
		t.Fatalf("first duplicate = %v, want false", firstBody["duplicate"])
	}
	second := ts.postEvent(t, testTokenRequester, "evt-dup", testValidBody, testSourceIP)
	secondBody := requireStatusBody(t, second, http.StatusOK)
	if duplicate, _ := secondBody["duplicate"].(bool); !duplicate || secondBody["status"] != "duplicate" {
		t.Fatalf("second body = %s, want duplicate marker", second.Body.String())
	}
}

func TestLocalAPIRateLimitPerClientAndPerIP(t *testing.T) {
	t.Parallel()
	limitTwo := func(cfg *schemas.LocalAPIConfig) { cfg.RequestsPerMinute = 2 }
	perClient := newTestServer(t, limitTwo)
	ips := []string{"192.0.2.1:1", "192.0.2.2:1", "192.0.2.3:1"}
	for i, ip := range ips {
		rec := perClient.postEvent(t, testTokenRequester, "evt-client-"+strconv.Itoa(i), testValidBody, ip)
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		requireStatusBody(t, rec, want)
		if i == 2 && rec.Header().Get("Retry-After") == "" {
			t.Fatal("429 response lacks Retry-After")
		}
	}
	perIP := newTestServer(t, limitTwo)
	tokens := []string{testTokenRequester, testTokenAdmin, testTokenAdmin}
	for i, token := range tokens {
		rec := perIP.postEvent(t, token, "evt-ip-"+strconv.Itoa(i), testValidBody, "203.0.113.9:9")
		want := http.StatusOK
		if i == 2 {
			want = http.StatusTooManyRequests
		}
		requireStatusBody(t, rec, want)
		if i == 2 && rec.Header().Get("Retry-After") == "" {
			t.Fatal("per-IP 429 response lacks Retry-After")
		}
	}
}

type startupCase struct {
	name   string
	cfg    schemas.LocalAPIConfig
	enable bool
}

func enabledLocalAPIConfig(certPath, keyPath string) schemas.LocalAPIConfig {
	return schemas.LocalAPIConfig{
		Enabled: true, Listen: "127.0.0.1:0",
		CertPath: certPath, KeyPath: keyPath, RequestsPerMinute: 60,
	}
}

func startupRefusalCases(dir, certPath, keyPath, otherKeyPath string) []startupCase {
	missing := enabledLocalAPIConfig(filepath.Join(dir, "nope.pem"), keyPath)
	emptyCert := enabledLocalAPIConfig("", keyPath)
	mismatched := enabledLocalAPIConfig(certPath, otherKeyPath)
	badListen := enabledLocalAPIConfig(certPath, keyPath)
	badListen.Listen = "no-port-here"
	badPort := enabledLocalAPIConfig(certPath, keyPath)
	badPort.Listen = "127.0.0.1:99999"
	zeroRate := enabledLocalAPIConfig(certPath, keyPath)
	zeroRate.RequestsPerMinute = 0
	return []startupCase{
		{name: "missing cert files", cfg: missing, enable: true},
		{name: "empty cert path", cfg: emptyCert, enable: true},
		{name: "mismatched pair", cfg: mismatched, enable: true},
		{name: "unparsable listen", cfg: badListen, enable: true},
		{name: "listen port out of range", cfg: badPort, enable: true},
		{name: "zero rate limit", cfg: zeroRate, enable: true},
		{
			name:   "disabled stays off with bad paths",
			cfg:    schemas.LocalAPIConfig{Listen: "garbage"},
			enable: false,
		},
	}
}

func runStartupRefusalCase(t *testing.T, tc startupCase, logger *slog.Logger) {
	t.Helper()
	gateway, err := ingress.NewGateway(
		NewClientResolver(), &fakeAdmission{seen: map[string]bool{}}, logger)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	server, err := NewServer(tc.cfg, defaultFakeAuth(), gateway, logger, testNow)
	if tc.enable {
		if err == nil || server != nil {
			t.Fatalf("NewServer = %v, %v, want fail-closed refusal", server, err)
		}
		return
	}
	if err != nil || server != nil {
		t.Fatalf("disabled NewServer = %v, %v, want nil server and nil error", server, err)
	}
}

func TestLocalAPIEnabledWithoutCertRefusesStartup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	certPath, keyPath := writeTestCertPair(t, dir)
	_, otherKeyPath := writeTestCertPair(t, t.TempDir())
	logger := slog.New(slog.DiscardHandler)
	for _, tc := range startupRefusalCases(dir, certPath, keyPath, otherKeyPath) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runStartupRefusalCase(t, tc, logger)
		})
	}
}

func TestLocalAPIServesOnlyOverTLS(t *testing.T) {
	ts := newTestServer(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := ts.server.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = ts.server.Shutdown(t.Context()) }()
	addr := ts.server.Addr()
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	resp, err := client.Get("https://" + addr + "/healthz") //nolint:noctx // Fixture loopback client in test.
	if err != nil {
		t.Fatalf("TLS GET healthz: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("TLS healthz status = %d, want 200", resp.StatusCode)
	}
	plain := &http.Client{}
	plainResp, plainErr := plain.Get("http://" + addr + "/healthz") //nolint:noctx // Fixture loopback probe in test.
	if plainErr == nil {
		status := plainResp.StatusCode
		_ = plainResp.Body.Close()
		if status == http.StatusOK {
			t.Fatal("plaintext GET returned 200 on the TLS listener")
		}
	}
}

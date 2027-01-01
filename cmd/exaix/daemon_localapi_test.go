package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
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

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fakeLocalAPIAuthenticator struct {
	client journalstore.RegisteredClient
}

func (f fakeLocalAPIAuthenticator) AuthenticateRegisteredClient(
	_ context.Context, _ string,
) (journalstore.RegisteredClient, bool, error) {
	return f.client, true, nil
}

func writeDaemonLocalAPITestCert(t *testing.T, dir string) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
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

func TestOpenLocalAPIDisabledStaysOffAndEnabledWithoutCertFailsClosed(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	server, err := openDaemonLocalAPI(schemas.LocalAPIConfig{}, t.TempDir(), nil, nil, logger)
	if err != nil || server != nil {
		t.Fatalf("disabled openDaemonLocalAPI = %v, %v, want nil server and nil error", server, err)
	}
	missing := schemas.LocalAPIConfig{
		Enabled: true, Listen: "127.0.0.1:0",
		CertPath:          filepath.Join(t.TempDir(), "cert.pem"),
		KeyPath:           filepath.Join(t.TempDir(), "key.pem"),
		RequestsPerMinute: 60,
	}
	server, err = openDaemonLocalAPI(missing, t.TempDir(), nil, nil, logger)
	if err == nil || server != nil {
		t.Fatalf("enabled without cert = %v, %v, want fail-closed startup refusal", server, err)
	}
}

func TestOpenDaemonLocalAPIEnabledValidBuildsWiredServer(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeDaemonLocalAPITestCert(t, dir)
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	cfg := schemas.LocalAPIConfig{
		Enabled: true, Listen: "127.0.0.1:0", CertPath: certPath, KeyPath: keyPath,
		RequestsPerMinute: 60,
	}
	fakeClient := journalstore.RegisteredClient{
		ClientID:           "client-wired",
		CanonicalPrincipal: leaf.SubjectID("principal-wired"),
		TenantID:           leaf.TenantID("tenant-wired"),
		Role:               journalstore.ClientRoleRequester,
	}
	server, err := openDaemonLocalAPI(cfg, dir, fakeLocalAPIAuthenticator{client: fakeClient},
		&fakePhoneAdmission{}, logger)
	if err != nil || server == nil {
		t.Fatalf("enabled openDaemonLocalAPI = %v, %v, want a built server", server, err)
	}
	body := strings.NewReader(`{"text":"wired webhook"}`)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/ingress/events", body)
	req.Header.Set("Authorization", "Bearer fixture-token")
	req.Header.Set("X-Exaix-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set("X-Exaix-Event-Id", "evt-wired")
	req.RemoteAddr = "192.0.2.5:40000"
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("wired handler status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	raw, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(raw), `"duplicate":false`) {
		t.Fatalf("wired handler body = %s, want admitted marker", raw)
	}
}

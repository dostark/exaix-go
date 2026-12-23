//go:build linux

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
	"github.com/dostark/exaix-go/internal/schemas"
)

const liveDaemonKeychainEnv = "EXA_LIVE_SECRET_SERVICE"

type staticIPResolver []netip.Addr

func (r staticIPResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r, nil
}

type liveAttemptCompletionHandler struct {
	broker daemon.ProviderBroker
}

func (h liveAttemptCompletionHandler) Ping(context.Context) error { return nil }

func (h liveAttemptCompletionHandler) ReportResult(context.Context, attempt.WorkerReport) error {
	return nil
}

func (h liveAttemptCompletionHandler) Plan(context.Context, string) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (h liveAttemptCompletionHandler) ExecutionTurn(
	context.Context, l0.ProviderRoundRequest, []attempt.ParseErrorEntry,
) (l0.ProviderRoundResponse, error) {
	return l0.ProviderRoundResponse{}, attempt.ErrInvalidCompletion
}

func (h liveAttemptCompletionHandler) Complete(
	ctx context.Context, prompt string, _ *attempt.CallSite,
) (attempt.ProviderCompletion, error) {
	return h.broker.Complete(ctx, daemon.AdmittedCompletion{
		AttemptID: "attempt-live-keychain",
		TraceID:   "trace-live-keychain",
		Mode:      attempt.WorkerModeSandboxed,
		Prompt:    prompt,
	})
}

func (liveAttemptCompletionHandler) Refused(context.Context, attempt.IPCRefusal) {}

func TestLiveDaemonUsesSecretServiceWithoutEnvKey(t *testing.T) {
	if os.Getenv(liveDaemonKeychainEnv) != "1" {
		t.Skip("set EXA_LIVE_SECRET_SERVICE=1 under dbus-run-session to run live daemon keychain test")
	}
	keyringBin := requireLiveBinary(t, "gnome-keyring-daemon")
	secretToolBin := requireLiveBinary(t, "secret-tool")
	gdbusBin := requireLiveBinary(t, "gdbus")
	if os.Getenv(credential.EnvDBusSessionBusAddress) == "" {
		t.Fatal("DBUS_SESSION_BUS_ADDRESS must be set by dbus-run-session")
	}

	stopKeyring := startLiveKeyringProcess(t, keyringBin, gdbusBin)
	defer stopKeyring()

	const keychainSecret = "sk-live-daemon-keychain-8899"
	storeLiveKeyringSecret(t, secretToolBin, credential.EnvOpenAIAPIKey, keychainSecret)
	t.Setenv(credential.EnvOpenAIAPIKey, "")

	var hits atomic.Int32
	tlsSrv, roots := startLiveOpenAITLSFixture(t, keychainSecret, &hits)
	sockPath, token, cleanup := startLiveKeychainWorkerChannel(t, tlsSrv, roots)
	defer cleanup()

	prompt := "keychain prompt"
	resp, err := workeripc.Send(t.Context(), sockPath, workeripc.Request{
		Op: attempt.IPCOpProviderComplete, Token: token, Prompt: &prompt,
	})
	if err != nil || !resp.OK || resp.Completion == nil ||
		resp.Completion.Content != "keychain completion" || hits.Load() != 1 {
		t.Fatalf("unlocked keychain completion = %+v, err=%v, hits=%d", resp, err, hits.Load())
	}

	lockLiveKeyringCollection(t, gdbusBin)
	lockedResp, err := workeripc.Send(t.Context(), sockPath, workeripc.Request{
		Op: attempt.IPCOpProviderComplete, Token: token, Prompt: &prompt,
	})
	if err != nil || lockedResp.OK || lockedResp.Error != string(leaf.ProviderCredentialUnavailable) ||
		hits.Load() != 1 {
		t.Fatalf("locked keychain resp=%+v, err=%v, hits=%d", lockedResp, err, hits.Load())
	}
}

func requireLiveBinary(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("%s required for live daemon keychain receipt: %v", name, err)
	}
	return path
}

func startLiveKeyringProcess(t *testing.T, keyringBin, gdbusBin string) func() {
	t.Helper()
	base := t.TempDir()
	for _, sub := range []string{"data", "run", "ctrl"} {
		if err := os.MkdirAll(filepath.Join(base, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(base, "run"))

	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(
		ctx, keyringBin, "--foreground", "--components=secrets", "--unlock",
		"--control-directory="+filepath.Join(base, "ctrl"),
	)
	cmd.Stdin = strings.NewReader("synthetic-daemon-pass\n")
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start gnome-keyring-daemon: %v", err)
	}
	keyring := &keyringExit{done: make(chan struct{})}
	go func() {
		keyring.err = cmd.Wait()
		close(keyring.done)
	}()
	stop := func() {
		cancel()
		<-keyring.done
	}
	if err := awaitLiveSecretService(ctx, gdbusBin, keyring); err != nil {
		stop()
		t.Fatalf("gnome-keyring-daemon did not own the Secret Service name: %v", err)
	}
	return stop
}

// keyringExit records the exit of the disposable keyring. Done closes after err is set.
type keyringExit struct {
	done chan struct{}
	err  error
}

// awaitLiveSecretService waits until the disposable keyring owns the Secret Service name or exits.
// The gdbus wait command does not activate the service, so no second keyring starts on the bus.
func awaitLiveSecretService(ctx context.Context, gdbusBin string, keyring *keyringExit) error {
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	appeared := make(chan error, 1)
	go func() {
		appeared <- exec.CommandContext(waitCtx, gdbusBin, "wait", "--session", "org.freedesktop.secrets").Run()
	}()
	select {
	case err := <-appeared:
		return err
	case <-keyring.done:
		return fmt.Errorf("keyring exited: %w", keyring.err)
	}
}

func storeLiveKeyringSecret(t *testing.T, secretToolBin, username, secret string) {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(), secretToolBin, "store", "--label=exaix-daemon-live",
		"service", credential.KeychainServiceName, "username", username,
	)
	cmd.Stdin = strings.NewReader(secret)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("secret-tool store: %v (%s)", err, string(out))
	}
}

func lockLiveKeyringCollection(t *testing.T, gdbusBin string) {
	t.Helper()
	ctx := t.Context()
	aliasOut, err := exec.CommandContext(
		ctx, gdbusBin, "call", "--session", "--dest", "org.freedesktop.secrets",
		"--object-path", "/org/freedesktop/secrets",
		"--method", "org.freedesktop.Secret.Service.ReadAlias", "default",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("ReadAlias via gdbus: %v (%s)", err, string(aliasOut))
	}
	const prefix = "(objectpath '"
	_, rest, ok := strings.Cut(string(aliasOut), prefix)
	path, _, ok2 := strings.Cut(rest, "'")
	if !ok || !ok2 || path == "" || path == "/" {
		t.Fatalf("unexpected ReadAlias output: %s", string(aliasOut))
	}
	lockArg := fmt.Sprintf("[objectpath '%s']", path)
	if out, err := exec.CommandContext(
		ctx, gdbusBin, "call", "--session", "--dest", "org.freedesktop.secrets",
		"--object-path", "/org/freedesktop/secrets",
		"--method", "org.freedesktop.Secret.Service.Lock", lockArg,
	).CombinedOutput(); err != nil {
		t.Fatalf("Service.Lock via gdbus: %v (%s)", err, string(out))
	}
}

func startLiveOpenAITLSFixture(
	t *testing.T, wantKey string, hits *atomic.Int32,
) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		DNSNames:     []string{"api.openai.com"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	leafCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leafCert)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+wantKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"model":"gpt-5.4-mini","choices":[{"message":{"role":"assistant",`+
			`"content":"keychain completion"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leafCert}},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, roots
}

func startLiveKeychainWorkerChannel(
	t *testing.T, srv *httptest.Server, roots *x509.CertPool,
) (socketPath, token string, cleanup func()) {
	t.Helper()
	uid, ok := daemonhost.EffectiveUID()
	if !ok {
		t.Fatal("EffectiveUID unavailable")
	}
	boot := platform.SnapshotBootEnvironment(
		credential.EnvOpenAIAPIKey, credential.EnvDBusSessionBusAddress,
	)
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(
			credential.NewEnvSource(boot), credential.NewKeychainSource(boot, uid),
		),
		RootCAs:  roots,
		Resolver: staticIPResolver{netip.MustParseAddr("8.8.8.8")},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != "8.8.8.8:443" {
				return nil, fmt.Errorf("unexpected dial %s %s", network, addr)
			}
			var d net.Dialer
			return d.DialContext(ctx, network, srv.Listener.Addr().String())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := journalstore.Open(filepath.Join(shortTempDir(t), "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	cfg, err := schemas.DecodeConfig([]byte(`[system]
root = "."
allow_net = ["api.openai.com"]
[ai]
provider = "openai-chat"
[ai.compatible]
profile = "openai"
[[security.egress.destinations]]
id = "openai"
origin = "https://api.openai.com"
purposes = ["generation"]
max_classification = "internal"
`), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	pb, err := daemon.NewProviderBroker(daemon.ProviderConfig{
		Config: cfg, ConfigGeneration: "live-keychain-gen", Sender: sender,
		Journal: store, Clock: time.Now, Wait: waitProviderBackoff, Jitter: sampleProviderJitter, NewID: newUUIDv4,
	})
	if err != nil {
		t.Fatal(err)
	}
	const workerToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	dir := shortTempDirSocket(t)
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: dir, AttemptID: "attempt-live-keychain", Token: workerToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = ch.Serve(ctx, liveAttemptCompletionHandler{broker: pb})
	}()
	return ch.SocketPath(), workerToken, func() {
		cancel()
		_ = ch.Close()
		<-done
		_ = store.Close()
	}
}

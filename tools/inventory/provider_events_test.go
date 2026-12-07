package main

import (
	stdcontext "context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	providerFixtureKey   = "inventory-fixture-key"
	providerStageRuntime = "stage-4-runtime"
	providerFixtureBody  = `{"model":"compat-fixture-v1","choices":[{"message":{"role":"assistant",` +
		`"content":"inventory completion"},"finish_reason":"stop"}],` +
		`"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`
	providerUUIDBytes     = 16
	legacyCredentialStore = "SecureCredentialStore"
)

type keptProviderEvent struct {
	value string
	step  int
}

// TestProviderEventInventory checks the provider rows against the constants and the rows of the real local path.
func TestProviderEventInventory(t *testing.T) {
	inv, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]keptProviderEvent{
		"LlmCallStarted":   {value: l0.CompatibleCallStarted, step: 3},
		"LlmCallCompleted": {value: l0.CompatibleCallCompleted, step: 3},
		"LlmCallFailed":    {value: l0.CompatibleCallFailed, step: 4},
		"LlmUsageRecorded": {value: l0.CompatibleUsageRecorded, step: 4},
	}
	moved := []string{
		"LlmProviderInitialized", "LlmStreamCancelled", "LlmStreamCompleted", "LlmStreamFailed",
		"ProviderRetryScheduled",
	}
	keptValues := assertProviderRows(t, inv.Entries, kept, moved)
	assertCredentialStoreOmitted(t)

	success := providerPathActions(t, http.StatusOK)
	failure := providerPathActions(t, http.StatusServiceUnavailable)
	wantSuccess := []string{
		daemon.EventEgressAllowed, l0.CompatibleCallStarted, l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded,
	}
	wantFailure := []string{daemon.EventEgressAllowed, l0.CompatibleCallStarted, l0.CompatibleCallFailed}
	if !slices.Equal(success, wantSuccess) || !slices.Equal(failure, wantFailure) {
		t.Fatalf("emitted rows: success = %v, failure = %v; want %v and %v", success, failure, wantSuccess, wantFailure)
	}
	for _, action := range slices.Concat(success, failure) {
		if action != daemon.EventEgressAllowed && !keptValues[action] {
			t.Errorf("emitted provider action %s has no keep row", action)
		}
	}
}

// assertProviderRows checks the kept and moved provider rows and returns the kept values.
func assertProviderRows(
	t *testing.T, entries []domainEventEntry, kept map[string]keptProviderEvent, moved []string,
) map[string]bool {
	t.Helper()
	keptValues := map[string]bool{}
	seen := map[string]bool{}
	for _, entry := range entries {
		if want, ok := kept[entry.Key]; ok {
			seen[entry.Key] = true
			if entry.Class != classKeep || entry.Value != want.value || entry.Step != want.step {
				t.Errorf("%s: got class=%q value=%q step=%d, want keep/%q/%d",
					entry.Key, entry.Class, entry.Value, entry.Step, want.value, want.step)
			}
			keptValues[entry.Value] = true
		}
		if slices.Contains(moved, entry.Key) {
			seen[entry.Key] = true
			if entry.Class != storageClassMove || entry.TargetPhase != providerStageRuntime {
				t.Errorf("%s: got class=%q target=%q, want move/%s",
					entry.Key, entry.Class, entry.TargetPhase, providerStageRuntime)
			}
		}
	}
	if len(seen) != len(kept)+len(moved) {
		t.Fatalf("matched %d provider keys, want %d", len(seen), len(kept)+len(moved))
	}
	return keptValues
}

// assertCredentialStoreOmitted requires the legacy obfuscating credential store to stay unported.
func assertCredentialStoreOmitted(t *testing.T) {
	t.Helper()
	coreL1, err := loadInventory("../../port/inventory/core-l1.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range coreL1.Entries {
		if entry.Symbol == legacyCredentialStore {
			if entry.Class != storageClassOmit {
				t.Errorf("core-l1 %s: class = %q, want omit", legacyCredentialStore, entry.Class)
			}
			return
		}
	}
	t.Fatalf("core-l1 has no %s row", legacyCredentialStore)
}

// providerPathActions runs one completion through the real broker, sender and journal against a loopback fixture.
// It returns the journal actions of that trace in order.
func providerPathActions(t *testing.T, status int) []string {
	t.Helper()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = io.WriteString(w, providerFixtureBody)
		}
	}))
	t.Cleanup(fixture.Close)
	t.Setenv(credential.EnvCompatTestAPIKey, providerFixtureKey)
	boot := platform.SnapshotBootEnvironment(credential.EnvCompatTestAPIKey)
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(credential.NewEnvSource(boot), nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := journalstore.Open(filepath.Join(t.TempDir(), "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	broker, err := daemon.NewProviderBroker(daemon.ProviderConfig{
		Config: localProviderConfig(t, fixture.URL), ConfigGeneration: "inventory-gen", Sender: sender,
		Journal: store, Clock: time.Now, Wait: func(_ stdcontext.Context, _ time.Duration) error { return nil },
		Jitter: func() float64 { return 0 }, NewID: func() (string, error) { return newTestUUID(t), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	trace := newTestUUID(t)
	_, _ = broker.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-inventory", TraceID: trace, Mode: attempt.WorkerModeSandboxed, Prompt: "question",
	})
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, row := range rows {
		if row.TraceID == trace {
			actions = append(actions, row.ActionType)
		}
	}
	return actions
}

func localProviderConfig(t *testing.T, origin string) schemas.Config {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte(fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
provider = "openai-chat"
[ai.compatible]
profile = "local-test"
endpoint = %q
allow_insecure_loopback = true
[[security.egress.destinations]]
id = "inventory-fixture"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, origin[len("http://"):], origin+"/v1/chat/completions", origin)), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func newTestUUID(t *testing.T) string {
	t.Helper()
	raw := make([]byte, providerUUIDBytes)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:])
}

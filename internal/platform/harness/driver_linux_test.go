//go:build linux

package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestFixModeAPodmanHardeningAndEnvScrub(t *testing.T) {
	manifest := schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             "mode-a-harden",
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportCLIExec,
		IsolationMode:  schemas.HarnessIsolationModeContainerUDSProxy,
		WorkerImage:    testModeADigestImage,
		Binary:         "claude",
		Args:           []string{"--print"},
		PromptDelivery: schemas.HarnessPromptDeliveryStdin,
		UDSProxyEnv: map[string]string{
			"ANTHROPIC_BASE_URL": "http://127.0.0.1:{{.ProxyPort}}",
		},
		BillingMode: schemas.HarnessBillingModeAPIMetered,
	}

	t.Run("podman args include hardening flags", func(t *testing.T) {
		assertModeAPodmanArgsAndEnv(t, manifest)
	})
	t.Run("rejects colon in mount path", func(t *testing.T) {
		assertModeAColonPathRejected(t, manifest)
	})
	t.Run("ensureModeAIPCDir rejects symlink without chmodding target", func(t *testing.T) {
		assertModeAIPCSymlinkRejected(t)
	})
}

func assertModeAPodmanArgsAndEnv(t *testing.T, manifest schemas.HarnessManifest) {
	t.Helper()
	argsDump := filepath.Join(t.TempDir(), "args.json")
	envDump := filepath.Join(t.TempDir(), "env.json")
	wrapper := writeFakePodmanScriptForTest(t, argsDump, envDump, "", "")
	hostExaix := filepath.Join(t.TempDir(), "exaix")
	if err := os.WriteFile(hostExaix, []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: staticTestCredentialResolver{secret: "sk-test-secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	driver := NewBrokeredDelegateDriver(DriverConfig{
		Sender:         sender,
		HostExecutable: hostExaix,
		PodmanBinary:   wrapper,
		HostEnv: func() []string {
			return []string{
				"PATH=" + os.Getenv("PATH"),
				"HOME=" + t.TempDir(),
				"EXAIX_CLIENT_TOKEN=secret-token",
				"EXAIX_SECRET=secret-exaix",
				"EXA_INTERNAL=secret-exa",
				"OPENAI_API_KEY=sk-openai-host",
				"ANTHROPIC_API_KEY=sk-anthropic-host",
				"UNRELATED_SECRET=do-not-pass",
			}
		},
	})
	_, execErr := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:         "attempt-harden-1",
		Manifest:          manifest,
		WorkDir:           t.TempDir(),
		Prompt:            "hello",
		Timeout:           10 * time.Second,
		ObjectFormat:      l0.GitObjectFormatSHA1,
		StepPlan:          testStepPlanForFile("src/a.txt"),
		UpstreamOrigin:    "http://127.0.0.1:1",
		AllowLoopbackTest: true,
		CredentialRef:     "anthropic-default",
		AttemptToken:      "tok-1",
	})
	if execErr != nil {
		t.Fatalf("Execute Mode A: %v", execErr)
	}

	assertJSONStringListContains(t, argsDump, []string{
		"--entrypoint=",
		"--pull=never",
		"--ipc=none",
		"--pids-limit=256",
	})
	assertPodmanEnvScrubbed(t, envDump, []string{
		"EXAIX_CLIENT_TOKEN", "EXAIX_SECRET", "EXA_INTERNAL",
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "UNRELATED_SECRET",
	})
}

func assertJSONStringListContains(t *testing.T, dumpPath string, wantFlags []string) {
	t.Helper()
	raw, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatalf("read args dump: %v", err)
	}
	var got []string
	if unmarshalErr := json.Unmarshal(raw, &got); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	joined := strings.Join(got, " ")
	for _, want := range wantFlags {
		if !strings.Contains(joined, want) {
			t.Fatalf("podman args %q missing %q", joined, want)
		}
	}
}

func assertPodmanEnvScrubbed(t *testing.T, envDump string, forbiddenKeys []string) {
	t.Helper()
	raw, err := os.ReadFile(envDump)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	var gotEnv []string
	if unmarshalErr := json.Unmarshal(raw, &gotEnv); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	envMap := make(map[string]string, len(gotEnv))
	for _, e := range gotEnv {
		if k, v, ok := strings.Cut(e, "="); ok {
			envMap[k] = v
		}
	}
	for _, forbidden := range forbiddenKeys {
		if _, present := envMap[forbidden]; present {
			t.Fatalf("forbidden env %q leaked to podman subprocess", forbidden)
		}
	}
}

func assertModeAColonPathRejected(t *testing.T, manifest schemas.HarnessManifest) {
	t.Helper()
	colonDir := filepath.Join(t.TempDir(), "bad:dir")
	if err := os.MkdirAll(colonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: staticTestCredentialResolver{secret: "sk-test-secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hostExaix := filepath.Join(t.TempDir(), "exaix")
	if writeErr := os.WriteFile(hostExaix, []byte("fake"), 0o755); writeErr != nil {
		t.Fatal(writeErr)
	}
	driver := NewBrokeredDelegateDriver(DriverConfig{
		Sender:         sender,
		HostExecutable: hostExaix,
		PodmanBinary:   "/bin/true",
	})
	_, execErr := driver.Execute(t.Context(), harnesspkg.ExecuteRequest{
		AttemptID:         "attempt-colon",
		Manifest:          manifest,
		WorkDir:           colonDir,
		Prompt:            "hello",
		Timeout:           5 * time.Second,
		ObjectFormat:      l0.GitObjectFormatSHA1,
		StepPlan:          testStepPlanForFile("src/a.txt"),
		UpstreamOrigin:    "http://127.0.0.1:1",
		AllowLoopbackTest: true,
		CredentialRef:     "anthropic-default",
		AttemptToken:      "tok-1",
	})
	if !errors.Is(execErr, ErrInvalidDriverRequest) {
		t.Fatalf("colon mount path err = %v, want ErrInvalidDriverRequest", execErr)
	}
}

func assertModeAIPCSymlinkRejected(t *testing.T) {
	t.Helper()
	targetDir := filepath.Join(t.TempDir(), "target")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(t.TempDir(), "ipc-link")
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatal(err)
	}
	_, cleanup, err := ensureModeAIPCDir(linkPath)
	defer cleanup()
	if err == nil {
		t.Fatalf("expected error for symlink IPCDir, got nil")
	}
	info, statErr := os.Lstat(targetDir)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("target dir mode changed to %o, want 0700", info.Mode().Perm())
	}
}

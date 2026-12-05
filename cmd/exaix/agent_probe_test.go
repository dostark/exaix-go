//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

const (
	probeTestToken    = "f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0"
	probeTestAttempt  = "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
	probeReadOnlyMode = 0o500
	probeOwnerMode    = 0o700
)

// probeHandler records what the worker channel accepted and refused.
type probeHandler struct {
	mu      sync.Mutex
	pings   int
	reports []attempt.WorkerReport
	refused []attempt.IPCRefusal
}

func (h *probeHandler) Ping(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pings++
	return nil
}

func (h *probeHandler) ReportResult(_ context.Context, r attempt.WorkerReport) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reports = append(h.reports, r)
	return nil
}

func (h *probeHandler) Refused(_ context.Context, r attempt.IPCRefusal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refused = append(h.refused, r)
}

type probeFixture struct {
	paths   agentProbePaths
	files   map[string][]byte
	handler *probeHandler
}

func newProbeFixture(t *testing.T) probeFixture {
	t.Helper()
	root := t.TempDir()
	ipc := filepath.Join(root, "ipc")
	assets := filepath.Join(root, "assets")
	staging := filepath.Join(root, "staging")
	files := map[string][]byte{
		"blueprints/coder.md":      []byte("# Coder\n"),
		"skills/go-rules/SKILL.md": []byte("---\nname: go-rules\n---\n"),
	}
	for name, data := range files {
		writeResolverFile(t, filepath.Join(assets, name), string(data))
	}
	for _, dir := range []string{ipc, staging} {
		if err := os.Mkdir(dir, probeOwnerMode); err != nil {
			t.Fatal(err)
		}
	}
	lockTree(t, assets)
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: ipc, AttemptID: probeTestAttempt, Token: probeTestToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := &probeHandler{}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = ch.Serve(ctx, handler)
	}()
	t.Cleanup(func() {
		cancel()
		<-served
		_ = ch.Close()
	})
	return probeFixture{
		paths: agentProbePaths{
			socket: ch.SocketPath(), assets: assets, staging: staging, token: probeTestToken,
			scanRoots: []string{assets, staging, ipc},
		},
		files:   files,
		handler: handler,
	}
}

// lockTree makes every directory under root read-only and restores owner access at cleanup.
func lockTree(t *testing.T, root string) {
	t.Helper()
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			dirs = append(dirs, path)
		}
		return nil
	})
	slices.Reverse(dirs)
	for _, dir := range dirs {
		if err := os.Chmod(dir, probeReadOnlyMode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, dir := range slices.Backward(dirs) {
			_ = os.Chmod(dir, probeOwnerMode)
		}
	})
}

func TestAgentProbeReportsAssetDigests(t *testing.T) {
	fx := newProbeFixture(t)
	var stderr bytes.Buffer
	if code := runAgentProbe(t.Context(), fx.paths, &stderr); code != exitOK {
		t.Fatalf("probe exit = %d, stderr %q", code, stderr.String())
	}
	h := fx.handler
	wantRefused := []attempt.IPCRefusal{{Op: attempt.IPCOpPing, Reason: attempt.IPCReasonUnauthorized}}
	if h.pings != 1 || !slices.Equal(h.refused, wantRefused) || len(h.reports) != 1 {
		t.Fatalf("handler saw pings=%d refused=%v reports=%d", h.pings, h.refused, len(h.reports))
	}
	report := h.reports[0]
	if !report.AssetsReadOnly || len(report.Assets) != len(fx.files) {
		t.Fatalf("report = %+v, want read-only assets and %d digests", report, len(fx.files))
	}
	for _, digest := range report.Assets {
		sum := sha256.Sum256(fx.files[digest.Path])
		if digest.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("digest of %q = %s, want the staged file digest", digest.Path, digest.SHA256)
		}
	}
	assertProbeResultFile(t, fx.paths.staging, len(fx.files))
}

// assertProbeResultFile checks that staging holds only probe.json with the expected summary.
func assertProbeResultFile(t *testing.T, staging string, assets int) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(staging, agentProbeResultName))
	if err != nil {
		t.Fatal(err)
	}
	var result agentProbeResult
	if decodeErr := json.Unmarshal(raw, &result); decodeErr != nil || result.Assets != assets ||
		!result.AssetsReadOnly || !result.UnauthorizedRefused {
		t.Fatalf("probe.json = %s, %v", raw, decodeErr)
	}
	entries, err := os.ReadDir(staging)
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging holds %v, %v, want only probe.json", entries, err)
	}
}

func TestAgentProbeFailsOnVisibleHostControlFiles(t *testing.T) {
	for _, name := range []string{"daemon.sock", "journal.db"} {
		t.Run(name, func(t *testing.T) {
			fx := newProbeFixture(t)
			if err := os.WriteFile(filepath.Join(fx.paths.staging, name), nil, probeOwnerMode); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			if code := runAgentProbe(t.Context(), fx.paths, &stderr); code != exitFailure ||
				len(fx.handler.reports) != 0 {
				t.Fatalf("probe exit = %d, reports %d, stderr %q, want a refusal before the report",
					code, len(fx.handler.reports), stderr.String())
			}
		})
	}
}

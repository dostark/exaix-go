package oci_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const liveOCIImageEnv = "EXA_LIVE_OCI_IMAGE"

type flagStrippingRunner struct {
	inner     oci.ReadyProcessRunner
	stripFlag string
}

func (f *flagStrippingRunner) strip(req l1.ProcessRequest) l1.ProcessRequest {
	if len(req.Args) == 0 || req.Args[0] != "run" {
		return req
	}
	cloned := req
	filtered := make([]string, 0, len(req.Args))
	for _, arg := range req.Args {
		if arg == f.stripFlag {
			continue
		}
		filtered = append(filtered, arg)
	}
	cloned.Args = filtered
	return cloned
}

func (f *flagStrippingRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	return f.inner.Run(ctx, f.strip(req))
}

func (f *flagStrippingRunner) RunUntilReady(
	ctx context.Context, req l1.ProcessRequest, readyLine string, onReady func(),
) (l1.RawProcessOutput, error) {
	return f.inner.RunUntilReady(ctx, f.strip(req), readyLine, onReady)
}

func liveUUID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16]), nil
}

func runNegativeControl(t *testing.T, image, stripFlag, expectFailedCheck string) {
	t.Helper()
	resolved := oci.DiscoverTrustedBinaries(oci.DefaultTrustedDirs())
	if len(resolved) == 0 {
		t.Fatal("no trusted OCI binary found on host")
	}
	runner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{string(attempt.BackendPodman), string(attempt.BackendDocker)}},
		resolved,
	)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	boot := platform.SnapshotBootEnvironment("HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "CONTAINER_HOST")
	hostEnv, err := oci.BuildHostCLIEnv(boot)
	if err != nil {
		t.Fatalf("BuildHostCLIEnv: %v", err)
	}
	adapter, err := oci.NewAdapter(&flagStrippingRunner{inner: runner, stripFlag: stripFlag}, attempt.BackendAuto)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	adapter.SetHostEnv(hostEnv)

	report, err := attempt.Qualify(context.Background(), adapter, attempt.QualifyConfig{
		Backend:     attempt.BackendAuto,
		ImageDigest: image,
		Timeout:     attempt.DefaultQualifyTimeout,
		Now:         time.Now,
		NewID:       liveUUID,
	})
	if err != nil {
		t.Fatalf("Qualify: %v", err)
	}
	if report.Qualified {
		t.Fatalf("expected Qualified=false when stripping %s, got true", stripFlag)
	}
	idx := slices.IndexFunc(report.Checks, func(c attempt.CheckResult) bool { return c.Name == expectFailedCheck })
	if idx < 0 || report.Checks[idx].Passed {
		t.Fatalf("expected check %q to fail when stripping %s; checks=%+v", expectFailedCheck, stripFlag, report.Checks)
	}
}

func TestLiveNegativeControls(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		return
	}
	t.Run("removing --read-only fails readonly_rootfs", func(t *testing.T) {
		runNegativeControl(t, image, "--read-only", attempt.CheckReadonlyRootfs)
	})
	t.Run("removing --network=none fails no_network_egress", func(t *testing.T) {
		runNegativeControl(t, image, "--network=none", attempt.CheckNoNetworkEgress)
	})
}

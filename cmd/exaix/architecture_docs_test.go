package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

// architectureChannelName matches a backticked socket or database name in the runtime view.
var architectureChannelName = regexp.MustCompile("`([A-Za-z0-9_./-]+\\.(?:sock|db))`")

func TestArchitectureDocNamesEveryChannel(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "architecture.md"))
	if err != nil {
		t.Fatalf("read docs/architecture.md: %v", err)
	}
	doc := string(raw)
	channels := []string{
		daemonhost.SocketFileName, daemonhost.JournalFileName,
		workeripc.SocketName, attempt.ContainerWorkerSocket,
	}
	for _, name := range channels {
		if !strings.Contains(doc, "`"+name+"`") {
			t.Errorf("docs/architecture.md does not name the channel %q", name)
		}
	}
	for _, match := range architectureChannelName.FindAllStringSubmatch(doc, -1) {
		if !slices.Contains(channels, match[1]) {
			t.Errorf("docs/architecture.md names %q, which no channel constant defines", match[1])
		}
	}
	caps := daemon.SoloLinuxCapabilities()
	boundaries := []string{
		caps.ControlAuth, caps.Journal, attempt.EnvAttemptToken,
		daemon.ControlOpPortalGrantIssue, daemon.ControlOpAttemptRun,
	}
	for _, boundary := range boundaries {
		if !strings.Contains(doc, "`"+boundary+"`") {
			t.Errorf("docs/architecture.md does not name the trust boundary %q", boundary)
		}
	}
	for _, link := range []string{"layout.md", "factory-model.md", "daemon.md", "attempt-isolation.md"} {
		if !strings.Contains(doc, "]("+link) {
			t.Errorf("docs/architecture.md does not link %s", link)
		}
	}
}

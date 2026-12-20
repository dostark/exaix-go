package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
)

func isRuntimeEventValue(value string) bool {
	return strings.HasPrefix(value, "daemon.") ||
		strings.HasPrefix(value, "shutdown.") ||
		strings.HasPrefix(value, "watcher.")
}

func assertDaemonDomainEvents(t *testing.T, entries []domainEventEntry) {
	t.Helper()
	wantKept := map[string]struct {
		value string
		step  int
	}{
		"DaemonStarting":     {value: daemon.EventDaemonStarting, step: 2},
		"DaemonStopping":     {value: daemon.EventDaemonStopping, step: 2},
		"DaemonStopped":      {value: daemon.EventDaemonStopped, step: 2},
		"DaemonFileDetected": {value: daemon.EventFileDetected, step: 4},
		"DaemonReady":        {value: daemon.EventDaemonReady, step: 5},
		"DaemonStartFailed":  {value: daemon.EventDaemonStartFailed, step: 5},
	}

	seen := map[string]bool{}
	for _, entry := range entries {
		if want, ok := wantKept[entry.Key]; ok {
			seen[entry.Key] = true
			if entry.Class != classKeep || entry.Value != want.value || entry.Step != want.step {
				t.Errorf("%s: got class=%q value=%q step=%d, want keep/%q/%d",
					entry.Key, entry.Class, entry.Value, entry.Step, want.value, want.step)
			}
			continue
		}
		if isRuntimeEventValue(entry.Value) &&
			(entry.Class != storageClassMove || entry.TargetPhase != "stage-4-runtime") {
			t.Errorf("unemitted runtime event %s (%s): got class=%q target=%q, want move/stage-4-runtime",
				entry.Key, entry.Value, entry.Class, entry.TargetPhase)
		}
	}
	if len(seen) != len(wantKept) {
		t.Fatalf("matched %d kept daemon keys, want %d", len(seen), len(wantKept))
	}
}

// declaredInternalEventConstants walks internal/ and returns every exported Event* string constant (value by name).
func declaredInternalEventConstants(t *testing.T) map[string]string {
	t.Helper()
	return declaredInternalEventConstantsIn(t, "../../internal")
}

func declaredInternalEventConstantsIn(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		return collectInternalEventFile(t, path, entry, walkErr, found)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) == 0 {
		t.Fatal("no internal Event* constant found")
	}
	return found
}

func collectInternalEventFile(
	t *testing.T, filePath string, entry fs.DirEntry, walkErr error, found map[string]string,
) error {
	t.Helper()
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
		return nil
	}
	skip, skipErr := isPlanwitnessFile(filePath)
	if skipErr != nil || skip {
		return skipErr
	}
	file, parseErr := parser.ParseFile(token.NewFileSet(), filePath, nil, parser.SkipObjectResolution)
	if parseErr != nil {
		return parseErr
	}
	ast.Inspect(file, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok {
			collectEventConstants(t, spec, found)
		}
		return true
	})
	return nil
}

func collectEventConstants(t *testing.T, spec *ast.ValueSpec, found map[string]string) {
	t.Helper()
	for index, name := range spec.Names {
		if !strings.HasPrefix(name.Name, "Event") || index >= len(spec.Values) {
			continue
		}
		literal, ok := spec.Values[index].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			continue
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatal(err)
		}
		found[name.Name] = value
	}
}

// assertEveryDaemonEventAccounted requires an inventory keep row or a declared Go-only action for each event.
func assertEveryDaemonEventAccounted(t *testing.T, entries []domainEventEntry, goOnly []string) {
	t.Helper()
	kept := map[string]bool{}
	for _, entry := range entries {
		if entry.Class == classKeep {
			kept[entry.Value] = true
		}
	}
	for name, value := range declaredInternalEventConstants(t) {
		if !kept[value] && !slices.Contains(goOnly, value) {
			t.Errorf("%s (%s) has no keep row and is not a declared Go-only action", name, value)
		}
	}
}

func assertCoreL1RuntimeMoves(t *testing.T, entries []entry) {
	t.Helper()
	bySymbol := make(map[string]string, len(entries))
	for _, entry := range entries {
		bySymbol[entry.Symbol] = entry.Class
	}
	for _, wantSym := range []string{"ProcessManager", "consumeFsEvents"} {
		class, found := bySymbol[wantSym]
		if !found || class != storageClassMove {
			t.Errorf("core-l1 %s: found=%t class=%q, want move", wantSym, found, class)
		}
	}
}

func TestDaemonEventInventory(t *testing.T) {
	inv, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	assertDaemonDomainEvents(t, inv.Entries)
	// These actions have no reference event to keep.
	goOnly := []string{
		daemon.EventControlRefused, daemon.EventFactoryIngressAdmitted, daemon.EventRequestPortalBound,
		daemon.EventPlanApproved, daemon.EventPlanViewWriteFailed,
		broker.EventReadDenied, broker.EventRequestDenied,
		broker.EventListAllowed, broker.EventListCompleted, broker.EventListFailed, broker.EventListDenied,
		broker.EventPortalActivated, broker.EventPortalDeactivated,
		broker.EventGrantIssued, broker.EventGrantRevoked, broker.EventGrantAlertAcknowledged,
		broker.EventReadAllowed, broker.EventReadCompleted, broker.EventReadFailed,
		daemon.EventAttemptQualified, daemon.EventAttemptRefused, daemon.EventAttemptStarted,
		daemon.EventAttemptIPCDenied, daemon.EventAttemptFinished, daemon.EventAttemptQuarantined,
		daemon.EventRequestQualityAssessed,
		daemon.EventRequestQualityEnriched, daemon.EventRequestClarificationRefused,
		l1.ActionRequestClarificationRequested, l1.ActionRequestQualityRejected, l1.ActionRequestClarificationExhausted,
		l1.ActionRequestClarificationAnswered,
		daemon.EventEgressAllowed, daemon.EventEgressDenied, daemon.EventProviderAdmissionRefused,
		daemon.EventProviderCallSettled, l0.EventMockFixtureDrift, l0.EventAgentResponseRefused,
		daemon.EventPlanningToolsUnported,
		daemon.EventJournalCheckpoint,
		daemon.EventConfigReloadApplied, daemon.EventConfigReloadFailed,
		broker.EventBrokerPortalToolsAllowed, broker.EventBrokerPortalToolsCompleted,
		broker.EventBrokerPortalToolsFailed,
	}
	assertEveryDaemonEventAccounted(t, inv.Entries, goOnly)
	for _, want := range []string{broker.EventGrantAlertAcknowledged, daemon.EventJournalCheckpoint} {
		if !slices.Contains(goOnly, want) {
			t.Errorf("Go-only inventory list missing %q", want)
		}
	}

	coreL1, err := loadInventory("../../port/inventory/core-l1.json")
	if err != nil {
		t.Fatal(err)
	}
	assertCoreL1RuntimeMoves(t, coreL1.Entries)

	t.Run("ignores witness-only event constants while keeping production controls", func(t *testing.T) {
		dir := t.TempDir()
		writeEv := func(rel, body string) {
			t.Helper()
			full := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeEv("daemon/prod.go", "package daemon\n\nconst EventRealControl = \"daemon.real\"\n")
		writeEv("daemon/witness_tagged.go",
			"//go:build planwitness\n\npackage daemon\n\nconst EventWitnessOnly = \"daemon.witness\"\n")
		got := declaredInternalEventConstantsIn(t, dir)
		if got["EventRealControl"] != "daemon.real" {
			t.Fatalf("missing control event: %v", got)
		}
		if _, leaked := got["EventWitnessOnly"]; leaked {
			t.Fatalf("witness-only event leaked into declaredInternalEventConstants: %v", got)
		}
	})
}

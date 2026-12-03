package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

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

// declaredDaemonConstants returns each Event constant that internal/daemon declares, as value by name.
func declaredDaemonConstants(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob("../../internal/daemon/*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, path := range paths {
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if spec, ok := node.(*ast.ValueSpec); ok {
				collectEventConstants(t, spec, found)
			}
			return true
		})
	}
	if len(found) == 0 {
		t.Fatal("no daemon event constant found")
	}
	return found
}

func collectEventConstants(t *testing.T, spec *ast.ValueSpec, found map[string]string) {
	t.Helper()
	for index, name := range spec.Names {
		if !strings.HasPrefix(name.Name, "Event") || index >= len(spec.Values) {
			continue
		}
		literal, ok := spec.Values[index].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			t.Fatalf("%s: a daemon event constant must be a string literal", name.Name)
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
	for name, value := range declaredDaemonConstants(t) {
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
	// The refusal row has no reference event, so no inventory entry can keep it.
	assertEveryDaemonEventAccounted(t, inv.Entries, []string{daemon.EventControlRefused})

	coreL1, err := loadInventory("../../port/inventory/core-l1.json")
	if err != nil {
		t.Fatal(err)
	}
	assertCoreL1RuntimeMoves(t, coreL1.Entries)
}

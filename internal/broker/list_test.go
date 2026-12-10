package broker

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestBrokerListRequiresGrantAndAcknowledgedAudit(t *testing.T) {
	f := newManagementFixture(t, nil)
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	f.roots.held = true
	f.roots.entries = map[string][]PortalEntry{
		".": {
			{Name: "b.md"}, {Name: "a", IsDir: true}, {Name: ".hidden"},
		},
		"a": {
			{Name: "c.md"},
		},
	}
	reply := f.broker.List(t.Context(), 42, ListRequest{Alias: "docs", GrantID: grant.GrantID})
	if reply.Reason != "" || strings.Join(reply.Names, ",") != "a,a/c.md,b.md" {
		t.Fatalf("list = %+v", reply)
	}
	if active.Generation != grant.Generation {
		t.Fatalf("generation changed: %d/%d", active.Generation, grant.Generation)
	}
	actions := listActions(f.journal.inputs)
	if f.journal.permits == 0 || !slices.Contains(actions, EventListCompleted) {
		t.Fatalf("permits = %d, actions = %v", f.journal.permits, actions)
	}
	if strings.Contains(f.log.String(), "private-name") {
		t.Fatal("the listing log exposed a path")
	}

	denied := f.broker.List(t.Context(), 42, ListRequest{Alias: "docs", GrantID: "missing"})
	if denied.Reason != ReasonGrantNotFound {
		t.Fatalf("missing grant = %+v", denied)
	}
	f.broker.active["docs"] = active.Generation + 1
	stale := f.broker.List(t.Context(), 42, ListRequest{Alias: "docs", GrantID: grant.GrantID})
	if stale.Reason != ReasonStaleGeneration {
		t.Fatalf("stale generation = %+v", stale)
	}
}

func TestBrokerListCapsEntriesAndSkipsDotNames(t *testing.T) {
	f := newManagementFixture(t, nil)
	_ = mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	f.roots.held = true
	entries := make([]PortalEntry, 0, MaxPortalListEntries+10)
	entries = append(entries, PortalEntry{Name: ".hidden"})
	for index := range MaxPortalListEntries + 10 {
		entries = append(entries, PortalEntry{Name: "file-" + strconv.Itoa(index) + ".md"})
	}
	f.roots.entries = map[string][]PortalEntry{".": entries}
	reply := f.broker.List(t.Context(), 42, ListRequest{Alias: "docs", GrantID: grant.GrantID})
	if reply.Reason != "" || len(reply.Names) != MaxPortalListEntries {
		t.Fatalf("capped list = %+v, count=%d", reply, len(reply.Names))
	}
	if slices.ContainsFunc(reply.Names, func(name string) bool { return strings.HasPrefix(name, ".") }) {
		t.Fatalf("dot name returned: %v", reply.Names)
	}
}

func listActions(inputs []l1.JournalInput) []string {
	actions := make([]string, 0, len(inputs))
	for _, input := range inputs {
		actions = append(actions, input.ActionType)
	}
	return actions
}

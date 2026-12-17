package main

import (
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

// planningToolsEvent couples one kept planning-tools event row with its Go symbol or literal.
type planningToolsEvent struct {
	key      string
	value    string
	constant string
	step     int
}

func keptPlanningToolsEvents() []planningToolsEvent {
	return []planningToolsEvent{
		{"AgentDynamicToolCall", "dynamic_tool_call", leaf.ActivityEventDynamicToolCall, 5},
		{"PlanningToolLoopCompleted", "planning.tools.completed", daemon.EventPlanningToolLoopCompleted, 5},
		{"PlanningToolLoopAborted", "planning.tools.aborted", daemon.EventPlanningToolLoopAborted, 5},
		{"ToolAliasRewritten", "tool.alias.rewritten", "tool.alias.rewritten", 5},
		{"SecurityPathAccessDenied", "security.path_access_denied", "security.path_access_denied", 5},
		{"ContextBudgetExceeded", "context.budget.exceeded", daemon.EventContextBudgetExceeded, 7},
		{"PlanningToolsSkipped", "planning.tools.skipped", daemon.EventPlanningToolsSkipped, 8},
		{"SkillsMatchCompleted", "skills.match_completed", daemon.EventSkillsMatchCompleted, 12},
		{"RequestAnalyzed", "request.analyzed", daemon.EventRequestAnalyzed, 13},
	}
}

func goOnlyPlanningToolsEvents() []string {
	return []string{
		l0.EventAgentResponseRefused,
		daemon.EventPlanningToolsUnported,
		broker.EventBrokerPortalToolsAllowed,
		broker.EventBrokerPortalToolsCompleted,
		broker.EventBrokerPortalToolsFailed,
	}
}

// TestPlanningToolsEventInventory ties every kept planning-tools, skill-match and request-analysis event to its
// frozen inventory row, key, value, emitting step and class, and keeps the Go-only planning rows out of the export.
func TestPlanningToolsEventInventory(t *testing.T) {
	inv, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	byKey, byValue := indexDomainEvents(inv.Entries)
	assertKeptPlanningToolsEvents(t, byKey)
	assertGoOnlyPlanningToolsEvents(t, byValue)
	assertSkillsResolvedCoreL0(t, byValue)
	assertPlanningEventBuilders(t)
}

func assertSkillsResolvedCoreL0(t *testing.T, byValue map[string]domainEventEntry) {
	t.Helper()
	if entry, found := byValue[leaf.SkillEventResolved]; found {
		t.Errorf("skills.resolved has a domain_events.json row %+v, want only core-l0 SKILL_EVENT_RESOLVED", entry)
	}
	if daemon.EventSkillsResolved != leaf.SkillEventResolved {
		t.Errorf("daemon.EventSkillsResolved = %q, want leaf.SkillEventResolved %q",
			daemon.EventSkillsResolved, leaf.SkillEventResolved)
	}
	exports, err := loadDomainEventExports("../../port/inventory/domain_events_exports.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range exports.Events {
		if event.Value == leaf.SkillEventResolved {
			t.Errorf("domain_events_exports.json invented row %+v", event)
		}
	}
	core, err := loadInventory("../../port/inventory/core-l0.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range core.Entries {
		if entry.Symbol != "SKILL_EVENT_RESOLVED" {
			continue
		}
		if entry.Class != classKeep || entry.Kind != kindConstant ||
			entry.Module != "packages/core/src/types/constants.ts" ||
			entry.Evidence.Target != "leaf.SkillEventResolved" {
			t.Errorf("core-l0 SKILL_EVENT_RESOLVED row = %+v, want keep constant leaf.SkillEventResolved", entry)
		}
		return
	}
	t.Fatal("core-l0 has no SKILL_EVENT_RESOLVED keep row")
}

func indexDomainEvents(entries []domainEventEntry) (
	byKey, byValue map[string]domainEventEntry,
) {
	byKey = make(map[string]domainEventEntry, len(entries))
	byValue = make(map[string]domainEventEntry, len(entries))
	for _, entry := range entries {
		byKey[entry.Key] = entry
		byValue[entry.Value] = entry
	}
	return byKey, byValue
}

func assertKeptPlanningToolsEvents(t *testing.T, byKey map[string]domainEventEntry) {
	t.Helper()
	for _, want := range keptPlanningToolsEvents() {
		if want.constant != want.value {
			t.Errorf("%s constant = %q, want %q", want.key, want.constant, want.value)
		}
		entry, found := byKey[want.key]
		if !found {
			t.Errorf("%s missing from inventory", want.key)
			continue
		}
		assertKeptPlanningToolsEntry(t, want, entry)
	}
}

func assertKeptPlanningToolsEntry(t *testing.T, want planningToolsEvent, entry domainEventEntry) {
	t.Helper()
	if entry.Class != classKeep || entry.Value != want.value || entry.Step != want.step {
		t.Errorf("%s = class %q value %q step %d, want keep %q %d",
			want.key, entry.Class, entry.Value, entry.Step, want.value, want.step)
	}
	if entry.Reason != "" || entry.TargetPhase != "" {
		t.Errorf("%s keep row carries reason or target: %+v", want.key, entry)
	}
}

func assertGoOnlyPlanningToolsEvents(t *testing.T, byValue map[string]domainEventEntry) {
	t.Helper()
	for _, value := range goOnlyPlanningToolsEvents() {
		if entry, found := byValue[value]; found {
			t.Errorf("Go-only planning event %q has a TypeScript row %+v", value, entry)
		}
	}
}

func assertPlanningEventBuilders(t *testing.T) {
	t.Helper()
	// The loop builders own the two literals that have no exported Event constant.
	denied, err := l0.PathAccessDeniedEvent("read_file", nil, l0.PathAccessDeniedMessage)
	if err != nil || denied.Type != "security.path_access_denied" {
		t.Fatalf("PathAccessDeniedEvent type = %q, err = %v", denied.Type, err)
	}
	if got := l0.CanonicalizeToolName("Read"); got != string(leaf.ToolReadFile) {
		t.Fatalf("CanonicalizeToolName(Read) = %q, want %q", got, leaf.ToolReadFile)
	}
}

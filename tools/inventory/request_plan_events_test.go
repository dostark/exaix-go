package main

import (
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/daemon"
)

// requestPlanEvent is one kept request-to-plan event: its inventory key, Go constant, expected value and the
// Phase 261 step that first emits it.
type requestPlanEvent struct {
	key      string
	constant string
	value    string
	step     int
}

// goOnlyEvent is one request-to-plan event with no TypeScript counterpart.
type goOnlyEvent struct {
	constant string
	value    string
}

func keptRequestPlanEvents() []requestPlanEvent {
	return []requestPlanEvent{
		{"RequestProcessing", daemon.EventRequestProcessing, "request.processing", 7},
		{"RequestInvalid", daemon.EventRequestInvalid, "request.invalid", 7},
		{"RequestSkipped", daemon.EventRequestSkipped, "request.skipped", 7},
		{"FrontmatterInvalid", daemon.EventFrontmatterInvalid, "frontmatter.invalid", 7},
		{"FrontmatterMissingTraceId", daemon.EventFrontmatterMissingTraceID, "frontmatter.missing_trace_id", 7},
		{"FrontmatterParseFailed", daemon.EventFileParseFailed, "file.parse_failed", 7},
		{"RequestBlueprintNotFound", daemon.EventBlueprintNotFound, "blueprint.not_found", 8},
		{"PlanningToolsSkipped", daemon.EventPlanningToolsSkipped, "planning.tools.skipped", 8},
		{"PlanValidationSuccess", daemon.EventPlanValidationSuccess, "plan.validation.success", 8},
		{"PlanParsed", daemon.EventPlanParsed, "plan.parsed", 8},
		{"PlanCreated", daemon.EventPlanCreated, "plan.created", 8},
		{"RequestPlanned", daemon.EventRequestPlanned, "request.planned", 8},
		{"RequestValidationRetry", daemon.EventPlanValidationRetry, "plan.validation.retry", 9},
		{"PlanValidationFailed", daemon.EventPlanValidationFailed, "plan.validation.failed", 9},
		{"RequestFailed", daemon.EventRequestFailed, "request.failed", 9},
	}
}

func goOnlyRequestPlanEvents() []goOnlyEvent {
	return []goOnlyEvent{
		{daemon.EventFactoryIngressAdmitted, "factory.ingress.admitted"},
		{daemon.EventRequestPortalBound, "request.portal.bound"},
		{daemon.EventRequestAnalysisSkipped, "request.analysis.skipped"},
		{daemon.EventRequestQualityGateSkipped, "request.quality_gate.skipped"},
		{broker.EventListAllowed, "broker.portal.list.allowed"},
		{broker.EventListCompleted, "broker.portal.list.completed"},
		{broker.EventListFailed, "broker.portal.list.failed"},
		{broker.EventListDenied, "broker.portal.list.denied"},
	}
}

// TestRequestToPlanEventInventory compares each request-to-plan Go constant with its expected value. A kept event
// must have a keep row under its inventory key with that value and its emitting step. A Go-only event, including
// the portal binding and listing evidence, must have no TypeScript row.
func TestRequestToPlanEventInventory(t *testing.T) {
	inv, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]domainEventEntry{}
	byValue := map[string]domainEventEntry{}
	for _, entry := range inv.Entries {
		byKey[entry.Key] = entry
		byValue[entry.Value] = entry
	}
	for _, want := range keptRequestPlanEvents() {
		if want.constant != want.value {
			t.Errorf("%s constant = %q, want %q", want.key, want.constant, want.value)
		}
		entry, found := byKey[want.key]
		if !found || entry.Class != classKeep || entry.Value != want.constant || entry.Step != want.step {
			t.Errorf("%s row = %+v (found %t), want keep/%q/step %d", want.key, entry, found, want.constant, want.step)
		}
	}
	for _, want := range goOnlyRequestPlanEvents() {
		if want.constant != want.value {
			t.Errorf("Go-only constant = %q, want %q", want.constant, want.value)
		}
		if entry, found := byValue[want.constant]; found {
			t.Errorf("Go-only event %q has a TypeScript row %+v", want.constant, entry)
		}
	}
}

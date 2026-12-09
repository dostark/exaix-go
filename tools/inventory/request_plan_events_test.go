package main

import (
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
)

func TestRequestToPlanEventInventory(t *testing.T) {
	inv, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]domainEventEntry{}
	for _, entry := range inv.Entries {
		rows[entry.Value] = entry
	}
	want := map[string]string{
		daemon.EventRequestProcessing:         "request.processing",
		daemon.EventRequestInvalid:            "request.invalid",
		daemon.EventRequestSkipped:            "request.skipped",
		daemon.EventRequestFailed:             "request.failed",
		daemon.EventRequestPlanned:            "request.planned",
		daemon.EventFrontmatterInvalid:        "frontmatter.invalid",
		daemon.EventFrontmatterMissingTraceID: "frontmatter.missing_trace_id",
		daemon.EventFileParseFailed:           "file.parse_failed",
		daemon.EventBlueprintNotFound:         "blueprint.not_found",
		daemon.EventPlanningToolsSkipped:      "planning.tools.skipped",
		daemon.EventPlanValidationSuccess:     "plan.validation.success",
		daemon.EventPlanValidationRetry:       "plan.validation.retry",
		daemon.EventPlanValidationFailed:      "plan.validation.failed",
		daemon.EventPlanParsed:                "plan.parsed",
		daemon.EventPlanCreated:               "plan.created",
	}
	for constant, value := range want {
		entry, found := rows[value]
		if !found || entry.Class != classKeep {
			t.Errorf("%s (%s) is not a keep row", constant, value)
		}
	}
}

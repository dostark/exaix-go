package main

import (
	"slices"
	"strings"
	"testing"
)

func TestQualificationChecksRunForEachDriver(t *testing.T) {
	if len(checkNames) != 12 {
		t.Fatalf("got %d canonical checks", len(checkNames))
	}
	if len(slices.Compact(slices.Sorted(slices.Values(checkNames)))) != len(checkNames) {
		t.Fatal("the canonical check list repeats a name")
	}
	if problems := validateReport(completeReport()); len(problems) != 0 {
		t.Fatalf("a complete report was rejected: %v", problems)
	}
	tests := map[string]struct {
		mutate func(*Report)
		want   string
	}{
		"missing check": {
			mutate: func(report *Report) { report.Drivers[0].Checks = report.Drivers[0].Checks[1:] },
			want:   "missing check " + checkNames[0],
		},
		"unknown status": {
			mutate: func(report *Report) { report.Drivers[0].Checks[0].Status = "skip" },
			want:   "has status skip",
		},
		"duplicate check": {
			mutate: func(report *Report) {
				report.Drivers[0].Checks = append(report.Drivers[0].Checks, report.Drivers[0].Checks[0])
			},
			want: "duplicate check " + checkNames[0],
		},
		"missing build target": {
			mutate: func(report *Report) { report.Drivers[0].Builds = report.Drivers[0].Builds[1:] },
			want:   "missing build target " + buildTargets[0],
		},
		"unknown decision": {
			mutate: func(report *Report) { report.Decision = "example.com/other" },
			want:   "decision names an unknown driver",
		},
		"missing driver": {
			mutate: func(report *Report) { report.Drivers = report.Drivers[1:] },
			want:   "expected 2",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			report := completeReport()
			test.mutate(&report)
			problems := strings.Join(validateReport(report), "\n")
			if !strings.Contains(problems, test.want) {
				t.Fatalf("problems %q do not mention %q", problems, test.want)
			}
		})
	}
}

func completeReport() Report {
	report := Report{SchemaVersion: reportSchemaVersion}
	for _, spec := range drivers {
		checks := make([]Check, 0, len(checkNames))
		for _, name := range checkNames {
			checks = append(checks, Check{Name: name, Status: statusPass, Detail: "recorded"})
		}
		builds := make([]Build, 0, len(buildTargets))
		for _, target := range buildTargets {
			builds = append(builds, Build{Target: target, Status: statusPass, Bytes: 1, Detail: "recorded"})
		}
		report.Drivers = append(report.Drivers, DriverReport{
			Module: spec.Module, Version: spec.Version, Checks: checks, Builds: builds,
		})
	}
	return report
}

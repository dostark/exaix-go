package main

import (
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const fixturesFromModule = "../../internal/platform/journalstore/testdata/reference"

// TestMain runs the writer child modes when the checks start this binary as a child.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "-child=") {
		main()
	}
	os.Exit(m.Run())
}

func runCheapChecks(t *testing.T, spec driverSpec) map[string]Check {
	t.Helper()
	results := map[string]Check{}
	for _, result := range cheapChecks(spec, fixturesFromModule, t.TempDir()) {
		results[result.Name] = result.Check
	}
	return results
}

func TestQualificationChecksRunForEachDriver(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the runtime checks are measured on linux/amd64")
	}
	// The recorded differences: the default ncruces build has no FTS5 module and converts a CAST
	// timestamp to time.Time.
	failing := map[string][]string{"ncruces": {checkFTS5, checkFixtureRead}}
	for _, spec := range drivers() {
		t.Run(spec.Slug, func(t *testing.T) {
			for name, result := range runCheapChecks(t, spec) {
				want := statusPass
				if slices.Contains(failing[spec.Slug], name) {
					want = statusFail
				}
				if result.Status != want {
					t.Errorf("%s: %s (%s), want %s", name, result.Status, result.Detail, want)
				}
			}
		})
	}
}

func TestChecksFailForABrokenDriver(t *testing.T) {
	broken := driverSpec{Module: "example.com/none", Name: "not-registered", Slug: "none"}
	for name, result := range runCheapChecks(t, broken) {
		if result.Status != statusFail {
			t.Errorf("%s: %s, want a failure", name, result.Status)
		}
	}
}

func TestBusyCodeIsRequired(t *testing.T) {
	if isBusy(os.ErrNotExist) {
		t.Fatal("an unrelated error reads as busy")
	}
}

func TestReportValidationRejectsIncompleteReports(t *testing.T) {
	if len(checkNames()) != 12 {
		t.Fatalf("got %d canonical checks", len(checkNames()))
	}
	if len(slices.Compact(slices.Sorted(slices.Values(checkNames())))) != len(checkNames()) {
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
			want:   "missing check " + checkNames()[0],
		},
		"unknown status": {
			mutate: func(report *Report) { report.Drivers[0].Checks[0].Status = "skip" },
			want:   "has status skip",
		},
		"duplicate check": {
			mutate: func(report *Report) {
				report.Drivers[0].Checks = append(report.Drivers[0].Checks, report.Drivers[0].Checks[0])
			},
			want: "duplicate check " + checkNames()[0],
		},
		"missing build target": {
			mutate: func(report *Report) { report.Drivers[0].Builds = report.Drivers[0].Builds[1:] },
			want:   "missing build target " + buildTargets()[0],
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
	for _, spec := range drivers() {
		checks := make([]Check, 0, len(checkNames()))
		for _, name := range checkNames() {
			checks = append(checks, Check{Name: name, Status: statusPass, Detail: "recorded"})
		}
		builds := make([]Build, 0, len(buildTargets()))
		for _, target := range buildTargets() {
			builds = append(builds, Build{Target: target, Status: statusPass, Bytes: 1, Detail: "recorded"})
		}
		report.Drivers = append(report.Drivers, DriverReport{
			Module: spec.Module, Version: spec.Version, Checks: checks, Builds: builds,
		})
	}
	return report
}

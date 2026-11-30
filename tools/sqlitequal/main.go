// Command sqlitequal measures the two CGO-free SQLite drivers on the D17 targets.
//
// Boundary: tool. It reads the journal fixtures and writes the driver report.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

type driverRun struct {
	spec      driverSpec
	raw       []check
	builds    []Build
	modules   []string
	moduleErr error
}

func main() {
	childMode := flag.String("child", "", "run as a child: writer or kill-writer")
	childDriver := flag.String("driver", "", "driver slug of a child")
	childDB := flag.String("db", "", "database path of a child")
	childID := flag.String("id", "", "row id of a child writer")
	reportPath := flag.String("report", "../../port/decisions/sqlite_driver.json", "report path")
	fixturesDir := flag.String(
		"fixtures", "../../internal/platform/journalstore/testdata/reference", "fixture directory",
	)
	decision := flag.String("decision", "", "owner decision module")
	flag.Parse()
	if *childMode != "" {
		os.Exit(runChild(*childMode, *childDriver, *childDB, *childID))
	}
	os.Exit(run(*reportPath, *fixturesDir, *decision))
}

func run(reportPath, fixturesDir, decision string) int {
	moduleRoot, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fixtures, err := filepath.Abs(fixturesDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	tempDir, err := os.MkdirTemp("", "sqlitequal-build-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	report := Report{
		SchemaVersion: reportSchemaVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		GoVersion:     runtime.Version(),
		Decision:      decision,
	}
	if decision == "" {
		report.Decision = existingDecision(reportPath)
	}
	runs := make([]driverRun, 0, len(drivers()))
	for _, spec := range drivers() {
		raw, runErr := runtimeChecks(spec, fixtures)
		if runErr != nil {
			fmt.Fprintln(os.Stderr, spec.Module+": "+runErr.Error())
			return 1
		}
		raw = append(raw, check{Check: vulnerabilityCheck(spec, moduleRoot)})
		builds := buildSizes(spec, moduleRoot, tempDir)
		raw = append(raw, check{Check: buildCheck(builds)})
		modules, moduleErr := moduleList(moduleRoot)
		runs = append(runs, driverRun{spec: spec, raw: raw, builds: builds, modules: modules, moduleErr: moduleErr})
	}
	compareFixtureReads(runs)
	for _, item := range runs {
		report.Drivers = append(report.Drivers, driverReportOf(item))
		printRun(item)
	}
	if problems := validateReport(report); len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(reportPath), dirPerm); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := writeReport(reportPath, report); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	absolute, _ := filepath.Abs(reportPath)
	fmt.Println("report:", absolute)
	return 0
}

// compareFixtureReads fails both fixture checks when the drivers read different bytes.
func compareFixtureReads(runs []driverRun) {
	digests := map[string]bool{}
	for _, item := range runs {
		for _, result := range item.raw {
			if result.Name == checkFixtureRead && result.Status == statusPass {
				digests[result.digest] = true
			}
		}
	}
	if len(digests) <= 1 {
		return
	}
	for index := range runs {
		for checkIndex := range runs[index].raw {
			result := &runs[index].raw[checkIndex]
			if result.Name == checkFixtureRead {
				result.Check = fail(checkFixtureRead, "the drivers read different fixture bytes")
				result.digest = ""
			}
		}
	}
}

func driverReportOf(item driverRun) DriverReport {
	checks := make([]Check, 0, len(item.raw))
	for _, result := range item.raw {
		checks = append(checks, result.Check)
	}
	modules := item.modules
	if item.moduleErr != nil {
		modules = []string{"error: " + item.moduleErr.Error()}
	}
	return DriverReport{
		Module:  item.spec.Module,
		Version: moduleVersion(item.spec.Module, item.spec.Version),
		Checks:  checks,
		Builds:  item.builds,
		Modules: modules,
	}
}

func printRun(item driverRun) {
	passed, failed, unsupported := 0, 0, 0
	for _, result := range item.raw {
		switch result.Status {
		case statusPass:
			passed++
		case statusFail:
			failed++
		default:
			unsupported++
		}
		fmt.Printf("  %-26s %-11s %s\n", result.Name, result.Status, result.Detail)
	}
	built := 0
	for _, build := range item.builds {
		if build.Status == statusPass {
			built++
		}
	}
	fmt.Printf("%s %s: %d pass, %d fail, %d unsupported; %d/%d builds\n",
		item.spec.Module, moduleVersion(item.spec.Module, item.spec.Version),
		passed, failed, unsupported, built, len(item.builds))
}

// existingDecision keeps the recorded decision when a run does not name one.
func existingDecision(path string) string {
	// #nosec G304 -- The report path is a tool flag.
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var report Report
	if err = json.Unmarshal(data, &report); err != nil {
		return ""
	}
	return report.Decision
}

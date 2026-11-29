package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
)

const (
	reportSchemaVersion = 1
	statusPass          = "pass"
	statusFail          = "fail"
	statusUnsupported   = "unsupported"

	checkFixtureRead     = "fixture_read"
	checkTwoWriters      = "wal_two_writers"
	checkBusyZero        = "busy_timeout_zero"
	checkBusy5000        = "busy_timeout_5000"
	checkPragmas         = "dsn_pragmas"
	checkImmediateTxlock = "immediate_txlock"
	checkKill            = "kill_between_insert_commit"
	checkFTS5            = "fts5"
	checkAppendRate      = "append_rate_1000"
	checkChainRead       = "chain_read_100000"
	checkVulnerabilities = "vulnerabilities"
	checkBuildSize       = "build_size"
)

// checkNames is the canonical set every driver must report.
var checkNames = []string{
	checkFixtureRead,
	checkTwoWriters,
	checkBusyZero,
	checkBusy5000,
	checkPragmas,
	checkImmediateTxlock,
	checkKill,
	checkFTS5,
	checkAppendRate,
	checkChainRead,
	checkVulnerabilities,
	checkBuildSize,
}

// buildTargets is the D17 target set for the build-size check.
var buildTargets = []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"}

// Report is the measured comparison of the two CGO-free drivers.
type Report struct {
	SchemaVersion int            `json:"schema_version"`
	GeneratedAt   string         `json:"generated_at"`
	Platform      string         `json:"platform"`
	GoVersion     string         `json:"go_version"`
	Decision      string         `json:"decision"`
	Drivers       []DriverReport `json:"drivers"`
}

// DriverReport is the result set of one driver.
type DriverReport struct {
	Module  string   `json:"module"`
	Version string   `json:"version"`
	Checks  []Check  `json:"checks"`
	Builds  []Build  `json:"builds"`
	Modules []string `json:"modules"`
}

// Check is the result of one named check.
type Check struct {
	Name    string         `json:"name"`
	Status  string         `json:"status"`
	Detail  string         `json:"detail"`
	Metrics map[string]any `json:"metrics,omitempty"`
}

// Build is the size of one cross-compiled binary.
type Build struct {
	Target string `json:"target"`
	Status string `json:"status"`
	Bytes  int64  `json:"bytes,omitempty"`
	Detail string `json:"detail"`
}

func (report Report) find(driverIndex int, name string) *Check {
	for index := range report.Drivers[driverIndex].Checks {
		if report.Drivers[driverIndex].Checks[index].Name == name {
			return &report.Drivers[driverIndex].Checks[index]
		}
	}
	return nil
}

// validateReport rejects a report that misses a check or a target for a driver.
func validateReport(report Report) []string {
	var problems []string
	if report.SchemaVersion != reportSchemaVersion {
		problems = append(problems, fmt.Sprintf("unsupported report schema version %d", report.SchemaVersion))
	}
	modules := map[string]bool{}
	for _, driver := range report.Drivers {
		if modules[driver.Module] {
			problems = append(problems, "duplicate driver "+driver.Module)
		}
		modules[driver.Module] = true
		problems = append(problems, validateDriverReport(driver)...)
	}
	if len(report.Drivers) != len(drivers) {
		problems = append(problems, fmt.Sprintf("report names %d drivers, expected %d", len(report.Drivers), len(drivers)))
	}
	if report.Decision != "" && !modules[report.Decision] {
		problems = append(problems, "decision names an unknown driver "+report.Decision)
	}
	return problems
}

func validateDriverReport(driver DriverReport) []string {
	var problems []string
	seen := map[string]bool{}
	for _, check := range driver.Checks {
		if seen[check.Name] {
			problems = append(problems, driver.Module+": duplicate check "+check.Name)
		}
		seen[check.Name] = true
		if !slices.Contains([]string{statusPass, statusFail, statusUnsupported}, check.Status) {
			problems = append(problems, driver.Module+": check "+check.Name+" has status "+check.Status)
		}
	}
	for _, name := range checkNames {
		if !seen[name] {
			problems = append(problems, driver.Module+": missing check "+name)
		}
	}
	if len(driver.Builds) != len(buildTargets) {
		problems = append(problems, fmt.Sprintf("%s: reports %d build targets", driver.Module, len(driver.Builds)))
	}
	for _, target := range buildTargets {
		found := false
		for _, build := range driver.Builds {
			if build.Target == target {
				found = true
				if !slices.Contains([]string{statusPass, statusFail}, build.Status) {
					problems = append(problems, driver.Module+": build "+target+" has status "+build.Status)
				}
			}
		}
		if !found {
			problems = append(problems, driver.Module+": missing build target "+target)
		}
	}
	return problems
}

func writeReport(path string, report Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err = os.WriteFile(temporary, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

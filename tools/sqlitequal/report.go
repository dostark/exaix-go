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
func checkNames() []string {
	return []string{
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
}

// buildTargets is the D17 target set for the build-size check.
func buildTargets() []string {
	return []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"}
}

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
	if want := len(drivers()); len(report.Drivers) != want {
		problems = append(problems, fmt.Sprintf("report names %d drivers, expected %d", len(report.Drivers), want))
	}
	if report.Decision != "" && !modules[report.Decision] {
		problems = append(problems, "decision names an unknown driver "+report.Decision)
	}
	return problems
}

func validateDriverReport(driver DriverReport) []string {
	return append(validateDriverChecks(driver), validateDriverBuilds(driver)...)
}

func validateDriverChecks(driver DriverReport) []string {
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
	for _, name := range checkNames() {
		if !seen[name] {
			problems = append(problems, driver.Module+": missing check "+name)
		}
	}
	return problems
}

func validateDriverBuilds(driver DriverReport) []string {
	var problems []string
	targets := buildTargets()
	if len(driver.Builds) != len(targets) {
		problems = append(problems, fmt.Sprintf("%s: reports %d build targets", driver.Module, len(driver.Builds)))
	}
	for _, target := range targets {
		index := slices.IndexFunc(driver.Builds, func(build Build) bool { return build.Target == target })
		if index < 0 {
			problems = append(problems, driver.Module+": missing build target "+target)
			continue
		}
		status := driver.Builds[index].Status
		if !slices.Contains([]string{statusPass, statusFail}, status) {
			problems = append(problems, driver.Module+": build "+target+" has status "+status)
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
	if writeErr := os.WriteFile(temporary, append(data, '\n'), filePerm); writeErr != nil {
		return writeErr
	}
	return os.Rename(temporary, path)
}

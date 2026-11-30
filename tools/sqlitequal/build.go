package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

const (
	goCommand        = "go"
	goToolVerb       = "tool"
	buildDetailOK    = "CGO_ENABLED=0 build"
	vulnExitFindings = 3
	detailLines      = 3
)

// buildSizes cross-builds the minimal command for each D17 target.
func buildSizes(spec driverSpec, moduleRoot, tempDir string) []Build {
	targets := buildTargets()
	builds := make([]Build, 0, len(targets))
	for _, target := range targets {
		goos, goarch, _ := strings.Cut(target, "/")
		output := tempDir + "/minbin-" + spec.Slug + "-" + goos + "-" + goarch
		// #nosec G204 -- The command is the Go tool and the arguments come from the fixed driver set.
		command := exec.CommandContext(
			context.Background(), goCommand, "build", "-trimpath", "-o", output, "./cmd/"+spec.Slug,
		)
		command.Dir = moduleRoot
		command.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch, "GOWORK=off")
		var stderr bytes.Buffer
		command.Stderr = &stderr
		if err := command.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			builds = append(builds, Build{Target: target, Status: statusFail, Detail: detail})
			continue
		}
		info, err := os.Stat(output)
		if err != nil {
			builds = append(builds, Build{Target: target, Status: statusFail, Detail: err.Error()})
			continue
		}
		builds = append(builds, Build{Target: target, Status: statusPass, Bytes: info.Size(), Detail: buildDetailOK})
		_ = os.Remove(output)
	}
	return builds
}

// buildCheck summarizes the four target builds as one check.
func buildCheck(builds []Build) Check {
	failed := 0
	sizes := map[string]any{}
	for _, build := range builds {
		if build.Status != statusPass {
			failed++
			continue
		}
		sizes[build.Target] = build.Bytes
	}
	if failed > 0 {
		return fail(checkBuildSize, fmt.Sprintf("%d of %d targets failed", failed, len(builds)))
	}
	return pass(checkBuildSize, "every D17 target built with CGO disabled", map[string]any{"bytes": sizes})
}

// vulnerabilityCheck runs govulncheck over the minimal command of one driver.
func vulnerabilityCheck(spec driverSpec, moduleRoot string) Check {
	// #nosec G204 -- The command is the Go tool and the argument is a fixed driver slug.
	command := exec.CommandContext(
		context.Background(), goCommand, goToolVerb, "govulncheck", "-format=text", "./cmd/"+spec.Slug,
	)
	command.Dir = moduleRoot
	command.Env = append(os.Environ(), "GOWORK=off")
	output, err := command.CombinedOutput()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return pass(checkVulnerabilities, "govulncheck found no vulnerabilities reachable from the command", nil)
	case errors.As(err, &exitErr) && exitErr.ExitCode() == vulnExitFindings:
		return fail(checkVulnerabilities, "govulncheck found reachable vulnerabilities")
	default:
		return fail(checkVulnerabilities, firstLines(string(output), err))
	}
}

// moduleList records the transitive module set of the qualification module.
func moduleList(moduleRoot string) ([]string, error) {
	command := exec.CommandContext(context.Background(), goCommand, "list", "-m", "all")
	command.Dir = moduleRoot
	command.Env = append(os.Environ(), "GOWORK=off")
	output, err := command.Output()
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	modules := make([]string, 0, len(lines))
	for index, line := range lines {
		if index == 0 {
			continue
		}
		if line = strings.TrimSpace(line); line != "" {
			modules = append(modules, line)
		}
	}
	sort.Strings(modules)
	return modules, nil
}

func firstLines(text string, err error) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > detailLines {
		lines = lines[:detailLines]
	}
	detail := strings.Join(lines, " | ")
	if detail == "" {
		return err.Error()
	}
	return detail
}

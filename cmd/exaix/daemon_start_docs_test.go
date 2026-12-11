//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	startGuideHeading = "## Starting a detached daemon"
	startGuideEnd     = "## Starting and waiting for readiness"
)

var guideBlock = regexp.MustCompile("(?s)```(bash|text|json)\n(.*?)```")

// startGuide returns the fenced blocks of the guide's start section by language, in order.
func startGuide(t *testing.T) (section string, blocks map[string][]string) {
	t.Helper()
	data, err := os.ReadFile("../../docs/daemon.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := string(data)
	start, end := strings.Index(guide, startGuideHeading), strings.Index(guide, startGuideEnd)
	if start < 0 || end < start {
		t.Fatalf("docs/daemon.md lacks the %q section", startGuideHeading)
	}
	section = guide[start:end]
	blocks = map[string][]string{}
	for _, match := range guideBlock.FindAllStringSubmatch(section, -1) {
		blocks[match[1]] = append(blocks[match[1]], match[2])
	}
	if len(blocks["bash"]) == 0 || len(blocks["text"]) == 0 || len(blocks["json"]) < 2 {
		t.Fatalf("the start section needs the commands, the text line, the JSON output and the failure record")
	}
	return section, blocks
}

// runGuideCommand runs one documented exactl command line in the workspace directory.
func runGuideCommand(t *testing.T, binary, dir, line string) result {
	t.Helper()
	fields := strings.Fields(line)
	if len(fields) == 0 || fields[0] != controllerProgram {
		t.Fatalf("documented command %q does not run exactl", line)
	}
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(t.Context(), controllerBinary(binary), fields[1:]...)
	command.Dir = dir
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	code := wantOK
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		code = exitErr.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func jsonKeys(t *testing.T, raw string) (keys []string, values map[string]any) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	delete(values, "time")
	return slices.Sorted(maps.Keys(values)), values
}

// textTemplate turns the documented text line into a pattern for the real output.
func textTemplate(line string) *regexp.Regexp {
	pattern := regexp.QuoteMeta(strings.TrimSpace(line))
	pattern = strings.ReplaceAll(pattern, "<pid>", `\d+`)
	pattern = strings.ReplaceAll(pattern, "<instance_id>", `[0-9a-f-]{36}`)
	return regexp.MustCompile("^" + pattern + "\n$")
}

// TestDaemonGuideStartCommands runs the documented start commands and compares their output with the guide.
func TestDaemonGuideStartCommands(t *testing.T) {
	t.Parallel()
	section, blocks := startGuide(t)
	for _, stated := range []string{
		errExitedBeforeReady.Error(), reasonReadyTimeout, reasonInterrupted, errInstanceUnverified.Error(),
		daemonhost.ErrSpawnFailed.Error(), eventDaemonAlreadyRunning, readyTimeoutFlag, daemonhost.DaemonLogFileName,
	} {
		if !strings.Contains(section, "`"+stated) {
			t.Errorf("the start section does not state %q", stated)
		}
	}
	commands := strings.Split(strings.TrimSpace(blocks["bash"][0]), "\n")
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, plainDaemonConfig)
	stopOnCleanup(t, binary, cfgPath)

	first := runGuideCommand(t, binary, root, commands[0])
	if first.code != wantOK || !textTemplate(blocks["text"][0]).MatchString(first.stdout) {
		t.Fatalf("documented start: code=%d stdout=%q, guide shows %q", first.code, first.stdout, blocks["text"][0])
	}
	second := runGuideCommand(t, binary, root, commands[len(commands)-1])
	gotKeys, got := jsonKeys(t, second.stdout)
	wantKeys, _ := jsonKeys(t, blocks["json"][0])
	if second.code != wantOK || !slices.Equal(gotKeys, wantKeys) || got["event"] != eventDaemonAlreadyRunning {
		t.Fatalf("documented JSON start on a running daemon: code=%d output=%v", second.code, got)
	}
	stopDaemon(t, binary, cfgPath)

	writeDaemonConfig(t, root, badPlanImageConfig)
	failed := runGuideCommand(t, binary, root, commands[0])
	gotKeys, got = jsonKeys(t, failed.stderr)
	wantKeys, want := jsonKeys(t, blocks["json"][1])
	if failed.code != wantInvalid || failed.stdout != "" || !slices.Equal(gotKeys, wantKeys) ||
		got["reason"] != want["reason"] {
		t.Fatalf("documented failure: code=%d record=%v, guide shows %v", failed.code, got, want)
	}
	if logData, err := os.ReadFile(filepath.Join(root, ".exa", daemonhost.DaemonLogFileName)); err != nil ||
		!strings.Contains(string(logData), "daemon error: plan_image_invalid") {
		t.Fatalf("daemon.log %q (%v) lacks the documented refusal", logData, err)
	}
}

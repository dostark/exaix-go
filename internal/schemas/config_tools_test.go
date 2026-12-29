package schemas

import (
	"errors"
	"strings"
	"testing"
)

func TestConfigMaxFileBytes(t *testing.T) {
	t.Parallel()

	const table = "[system]\n[tools]\n"
	accepted := map[string]int{
		table:                                 4194304,
		table + "max_file_bytes = 1024\n":     1024,
		table + "max_file_bytes = 33554432\n": 33554432,
	}
	for source, want := range accepted {
		if got := mustDecodeConfig(t, []byte(source)).Tools.MaxFileBytes; got != want {
			t.Errorf("max_file_bytes of %q = %d, want %d", source, got, want)
		}
	}
	if got := mustDecodeConfig(t, []byte("[system]\n")).Tools.MaxFileBytes; got != 4194304 {
		t.Errorf("default max_file_bytes = %d, want 4194304", got)
	}
	for _, value := range []string{"1023", "33554433", "2048.5", "-1", `"4096"`} {
		_, err := DecodeConfig([]byte(table+"max_file_bytes = "+value+"\n"), DefaultLimits())
		if _, ok := errors.AsType[*ValidationError](err); !ok {
			t.Errorf("max_file_bytes = %s error = %v, want a validation error", value, err)
		}
	}
}

func TestRunCommandConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	defaults := mustDecodeConfig(t, []byte("[system]\n")).Tools.RunCommand
	wantDefaults := RunCommandConfig{
		Enabled: false, Image: "", TimeoutMS: 120000, StallTimeoutMS: 30000,
		MaxOutputBytes: 1048576, MemoryLimit: "2g", CPULimit: "2.0", PIDsLimit: 64,
		TmpfsLimit: "256m", WorkDiskLimit: "1g",
	}
	if defaults != wantDefaults {
		t.Errorf("default run_command config = %+v, want %+v", defaults, wantDefaults)
	}
	image := "docker.io/library/golang@sha256:" + strings.Repeat("a", 64)
	source := "[system]\n[tools.run_command]\n" +
		"enabled = true\n" +
		"image = \"" + image + "\"\n" +
		"timeout_ms = 180000\n" +
		"stall_timeout_ms = 15000\n" +
		"max_output_bytes = 2097152\n" +
		"memory_limit = \"4g\"\n" +
		"cpu_limit = \"2.5\"\n" +
		"pids_limit = 128\n" +
		"tmpfs_limit = \"128m\"\n" +
		"work_disk_limit = \"2g\"\n"
	got := mustDecodeConfig(t, []byte(source)).Tools.RunCommand
	want := RunCommandConfig{
		Enabled: true, Image: image, TimeoutMS: 180000, StallTimeoutMS: 15000,
		MaxOutputBytes: 2097152, MemoryLimit: "4g", CPULimit: "2.5", PIDsLimit: 128,
		TmpfsLimit: "128m", WorkDiskLimit: "2g",
	}
	if got != want {
		t.Errorf("run_command config = %+v, want %+v", got, want)
	}
}

func TestRunCommandConfigRefusesTagOnlyImage(t *testing.T) {
	t.Parallel()

	table := "[system]\n[tools.run_command]\n"
	cases := []string{
		"image = \"golang:1.23\"\n",
		"image = \"docker.io/library/golang:latest\"\n",
		"image = \"golang\"\n",
		"image = \"golang@sha256:0123\"\n",
		"image = \"docker.io/library/golang@sha256:" + strings.Repeat("A", 64) + "\"\n",
		"enabled = true\n",
	}
	for _, line := range cases {
		_, err := DecodeConfig([]byte(table+line), DefaultLimits())
		verr, ok := errors.AsType[*ValidationError](err)
		if !ok {
			t.Errorf("%q error = %v, want ValidationError", line, err)
			continue
		}
		wantIssue := false
		for _, issue := range verr.Issues {
			if issue.Path.String() == "tools.run_command.image" &&
				issue.Code == IssueCustom && issue.Message == "tag_only_image_refused" {
				wantIssue = true
			}
		}
		if !wantIssue {
			t.Errorf("%q issues = %+v, want tag_only_image_refused at tools.run_command.image", line, verr.Issues)
		}
	}
}

func TestRunCommandConfigBounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		key   string
		value string
		code  IssueCode
	}{
		{"timeout_ms", "999", IssueTooSmall},
		{"timeout_ms", "1800001", IssueTooBig},
		{"timeout_ms", "2048.5", IssueInvalidType},
		{"stall_timeout_ms", "999", IssueTooSmall},
		{"stall_timeout_ms", "1800001", IssueTooBig},
		{"max_output_bytes", "4095", IssueTooSmall},
		{"max_output_bytes", "16777217", IssueTooBig},
		{"max_output_bytes", "2048.5", IssueInvalidType},
		{"memory_limit", "\"0m\"", IssueTooSmall},
		{"memory_limit", "\"64g\"", IssueTooBig},
		{"memory_limit", "\"1t\"", IssueCustom},
		{"cpu_limit", "\"0\"", IssueCustom},
		{"cpu_limit", "\"-1\"", IssueCustom},
		{"cpu_limit", "\"65\"", IssueCustom},
		{"cpu_limit", "\"fast\"", IssueCustom},
		{"pids_limit", "0", IssueTooSmall},
		{"pids_limit", "1025", IssueTooBig},
		{"pids_limit", "4.5", IssueInvalidType},
		{"tmpfs_limit", "\"0m\"", IssueTooSmall},
		{"tmpfs_limit", "\"8g\"", IssueTooBig},
		{"work_disk_limit", "\"0m\"", IssueTooSmall},
		{"work_disk_limit", "\"32g\"", IssueTooBig},
	}
	table := "[system]\n[tools.run_command]\n"
	for _, tc := range cases {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Parallel()
			assertValidationIssueAt(
				t, "config.ConfigSchema", table+tc.key+" = "+tc.value+"\n",
				"tools.run_command."+tc.key, tc.code,
			)
		})
	}
}

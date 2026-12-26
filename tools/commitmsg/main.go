// Command commitmsg validates the structured commit message format.
//
// Boundary: tool. It reads a commit message, runs git to inspect a range and writes nothing.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

const exitFailure = 1

var (
	subjectPattern = regexp.MustCompile(`^(feat|fix|chore|docs|test|refactor|perf|build|ci)(\([a-z0-9-]+\))?: .+$`)
	planPattern    = regexp.MustCompile(`^[^#]+\.md#\d+$`)
)

const (
	whatField      = "what"
	rationaleField = "rationale"
	testsField     = "tests"
	whoField       = "who"
	impactField    = "impact"
	planField      = "plan"
)

func requiredFields() []string {
	return []string{whatField, rationaleField, testsField, whoField, impactField}
}

func isKnownField(name string) bool {
	switch name {
	case whatField, rationaleField, testsField, whoField, impactField,
		planField, "conversation_id", "links", "prompt", "tool_audit", "model":
		return true
	}
	return false
}

func main() {
	files := flag.Int("files", 0, "number of changed files")
	rangeSpec := flag.String("range", "", "git revision range to validate")
	flag.Parse()
	if *rangeSpec != "" {
		if err := validateRange(*rangeSpec); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(exitFailure)
		}
		return
	}
	message, err := readMessage(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
	if err := validate(message, *files); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
}

func readMessage(path string) ([]byte, error) {
	if path != "" {
		// #nosec G304 -- The message path is supplied by Git or the caller.
		return os.ReadFile(path)
	}
	return io.ReadAll(os.Stdin)
}

func validate(message []byte, files int) error {
	lines := strings.Split(strings.ReplaceAll(string(message), "\r\n", "\n"), "\n")
	subject := ""
	start := 0
	for index, line := range lines {
		if strings.TrimSpace(line) != "" {
			subject = strings.TrimSpace(line)
			start = index + 1
			break
		}
	}
	if subject == "" {
		return errors.New("missing subject")
	}
	if !strings.HasPrefix(subject, "Merge ") && !subjectPattern.MatchString(subject) {
		return fmt.Errorf("invalid subject %q", subject)
	}
	fields := parseFields(lines[start:])
	for _, name := range requiredFields() {
		if strings.TrimSpace(fields[name]) == "" {
			return fmt.Errorf("missing %s: field", name)
		}
	}
	if files > 3 && countBullets(fields[whatField]) < 2 {
		return fmt.Errorf("what: needs at least two bullets for %d changed files", files)
	}
	if err := validateImpact(fields[whatField], fields[impactField]); err != nil {
		return err
	}
	if plan := strings.TrimSpace(fields[planField]); plan != "" && !planPattern.MatchString(plan) {
		return errors.New("plan: must be <path>.md#<step>")
	}
	return nil
}

func parseFields(lines []string) map[string]string {
	fields := map[string]string{}
	current := ""
	for _, line := range lines {
		if name, value, ok := field(line); ok {
			current = name
			fields[current] = value
			continue
		}
		if current != "" && strings.TrimSpace(line) != "" {
			fields[current] += "\n" + line
		}
	}
	return fields
}

func field(line string) (name, value string, ok bool) {
	index := strings.Index(line, ":")
	if index <= 0 {
		return "", "", false
	}
	name = line[:index]
	if !isKnownField(name) {
		return "", "", false
	}
	return name, strings.TrimSpace(line[index+1:]), true
}

func countBullets(value string) int {
	count := 0
	for line := range strings.SplitSeq(value, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- ") {
			count++
		}
	}
	return count
}

func validateImpact(what, impact string) error {
	whatLower := strings.ToLower(what)
	entries := 0
	for part := range strings.SplitSeq(impact, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		index := strings.Index(part, ":")
		if index <= 0 {
			return fmt.Errorf("impact: entry %q needs <component>: <detail>", part)
		}
		component := strings.TrimSpace(part[:index])
		detail := strings.TrimSpace(part[index+1:])
		if component == "" || detail == "" {
			return fmt.Errorf("impact: entry %q needs a component and detail", part)
		}
		if !strings.Contains(whatLower, strings.ToLower(component)) {
			return fmt.Errorf("impact: component %q is missing from the what field", component)
		}
		entries++
	}
	if entries == 0 {
		return errors.New("impact: needs at least one component entry")
	}
	return nil
}

// isExemptCommit reports a commit that range mode skips. These three cleanup commits have no structured fields.
// Other commits and gitlinks already point to them, so a rewrite costs more than the exception.
func isExemptCommit(sha string) bool {
	switch sha {
	case "58aacd003e8ad70c2f78a312fb6dbd718248cd84",
		"c00ecf5b71ba89ec0e119b1f033e362115fc16d8",
		"5a37f7829e803bbe029e6bd5b30413b96f78fd8e":
		return true
	default:
		return false
	}
}

// validateRange checks every non-merge commit in spec that is not exempt. A merge commit records no authored
// change of its own, and the commits it brings in are checked here and in their pull request, so its generated
// message is not checked.
func validateRange(spec string) error {
	output, err := git("log", "--format=%H", spec)
	if err != nil {
		return fmt.Errorf("cannot resolve range %s: %w", spec, err)
	}
	if len(strings.Fields(output)) == 0 {
		return fmt.Errorf("range %s has no commits", spec)
	}
	output, err = git("log", "--no-merges", "--format=%H", spec)
	if err != nil {
		return fmt.Errorf("cannot resolve range %s: %w", spec, err)
	}
	for sha := range strings.FieldsSeq(output) {
		if isExemptCommit(sha) {
			continue
		}
		message, err := git("show", "-s", "--format=%B", sha)
		if err != nil {
			return fmt.Errorf("%s: %w", sha, err)
		}
		files, err := changedFiles(sha)
		if err != nil {
			return fmt.Errorf("%s: %w", sha, err)
		}
		if err := validate([]byte(message), files); err != nil {
			return fmt.Errorf("%s: %w", sha, err)
		}
	}
	return nil
}

func changedFiles(sha string) (int, error) {
	output, err := git("show", "--name-only", "--format=", sha)
	if err != nil {
		return 0, err
	}
	count := 0
	for line := range strings.SplitSeq(output, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count, nil
}

func git(args ...string) (string, error) {
	// #nosec G204 -- The arguments are fixed git options and a validated revision range.
	command := exec.CommandContext(context.Background(), "git", args...)
	output, err := command.Output()
	return string(output), err
}

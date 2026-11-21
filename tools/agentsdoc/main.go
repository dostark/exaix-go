// Command agentsdoc checks AGENTS.md, skill frontmatter, aliases and Markdown links.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	exitFailure = 1
	agentsDir   = ".agents"
)

func requiredSkills() []string {
	return []string{
		"plan",
		"review-phase-plan",
		"next-steps",
		"go-development",
		"go-tdd-workflow",
		"go-test-development",
		"go-review-code",
		"review-phase-code",
		"remediate-plan-gaps",
		"remediate-code-gaps",
		"fix-bug",
		"refactor",
		"explore",
		"audit-security",
		"conformance-corpus",
		"commit",
		"self-improvement",
		"doc",
	}
}

func requiredAliases() map[string]string {
	return map[string]string{
		".claude":                         agentsDir,
		".cursor":                         agentsDir,
		".github/copilot-instructions.md": "../AGENTS.md",
	}
}

var (
	linkPattern        = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	denoCommandPattern = regexp.MustCompile(`deno (run|task|test|check|lint|fmt)\b`)
)

func main() {
	parent := flag.String("parent", "", "initialized parent checkout for external references")
	flag.Parse()
	root, err := repoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
	problems := validate(root, *parent)
	if len(problems) > 0 {
		sort.Strings(problems)
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		os.Exit(exitFailure)
	}
	fmt.Println("agentsdoc: ok")
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "tools", "agentsdoc", "main.go")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("tools/agentsdoc not found")
		}
		dir = parent
	}
}

func validate(root, parent string) []string {
	problems := skills(root)
	problems = append(problems, aliases(root)...)
	problems = append(problems, denoCommands(root)...)
	files, err := markdownFiles(root)
	if err != nil {
		return append(problems, err.Error())
	}
	for _, file := range files {
		problems = append(problems, links(root, parent, file)...)
	}
	return problems
}

func skills(root string) []string {
	var problems []string
	for _, name := range requiredSkills() {
		path := filepath.Join(root, agentsDir, "skills", name, "SKILL.md")
		// #nosec G304 -- The skill path is fixed under the repository root.
		data, err := os.ReadFile(path)
		if err != nil {
			problems = append(problems, "missing skill: "+name)
			continue
		}
		fields, err := frontmatter(string(data))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		for _, key := range []string{"name", "description", "version"} {
			if strings.TrimSpace(fields[key]) == "" {
				problems = append(problems, fmt.Sprintf("%s: missing %s frontmatter", name, key))
			}
		}
		if fields["name"] != name {
			problems = append(problems, fmt.Sprintf("%s: frontmatter name is %q", name, fields["name"]))
		}
	}
	return problems
}

func frontmatter(text string) (map[string]string, error) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil, errors.New("missing frontmatter")
	}
	fields := map[string]string{}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "---" {
			return fields, nil
		}
		index := strings.Index(line, ":")
		if index <= 0 {
			continue
		}
		fields[line[:index]] = strings.TrimSpace(line[index+1:])
	}
	return nil, errors.New("unterminated frontmatter")
}

func denoCommands(root string) []string {
	files, err := markdownFiles(root)
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	for _, file := range files {
		// #nosec G304 -- Markdown files are enumerated under the repository root.
		data, err := os.ReadFile(file)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", file, err))
			continue
		}
		relative, _ := filepath.Rel(root, file)
		lines := strings.Split(string(data), "\n")
		for index, line := range lines {
			if !denoCommandPattern.MatchString(line) {
				continue
			}
			context := strings.ToLower(line)
			if index > 0 {
				context += " " + strings.ToLower(lines[index-1])
			}
			if !strings.Contains(context, "parent") {
				problems = append(problems, fmt.Sprintf("%s: unlabelled parent Deno command: %s",
					filepath.ToSlash(relative), strings.TrimSpace(line)))
			}
		}
	}
	return problems
}

func aliases(root string) []string {
	var problems []string
	for alias, target := range requiredAliases() {
		actual, err := os.Readlink(filepath.Join(root, alias))
		if err != nil || filepath.Clean(actual) != target {
			problems = append(problems, fmt.Sprintf("%s must resolve to %s", alias, target))
		}
	}
	return problems
}

func markdownFiles(root string) ([]string, error) {
	files := []string{filepath.Join(root, "AGENTS.md"), filepath.Join(root, "README.md")}
	for _, tree := range []string{"docs", agentsDir, ".github"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") && !entry.Type().IsRegular() {
				return nil
			}
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func links(root, parent, file string) []string {
	// #nosec G304 -- Markdown files are enumerated under the repository root.
	data, err := os.ReadFile(file)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", file, err)}
	}
	relative, _ := filepath.Rel(root, file)
	relative = filepath.ToSlash(relative)
	directory := filepath.Dir(file)
	var problems []string
	for _, match := range linkPattern.FindAllStringSubmatch(string(data), -1) {
		target, _, _ := strings.Cut(match[1], "#")
		if skipTarget(target) {
			continue
		}
		if strings.Contains(target, "exaix-dev-docs/") {
			problems = append(problems, external(root, parent, relative, target)...)
			continue
		}
		candidate := filepath.Join(directory, target)
		if filepath.IsAbs(target) || !contained(root, candidate) {
			problems = append(problems, fmt.Sprintf("%s: escaping link %s", relative, target))
			continue
		}
		// #nosec G703 -- The target is checked for containment under the repository.
		if _, err := os.Stat(candidate); err != nil {
			problems = append(problems, fmt.Sprintf("%s: broken link %s", relative, target))
		}
	}
	return problems
}

func skipTarget(target string) bool {
	return target == "" || strings.HasPrefix(target, "#") ||
		strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") ||
		strings.HasPrefix(target, "mailto:")
}

func external(root, parent, relative, target string) []string {
	if parent == "" {
		if strings.HasPrefix(target, "../exaix-dev-docs/") || strings.HasPrefix(target, "exaix-dev-docs/") {
			return nil
		}
		return []string{fmt.Sprintf("%s: external reference is not repository-qualified: %s", relative, target)}
	}
	candidate := filepath.Join(parent, strings.TrimPrefix(target, "../"))
	if !contained(root, candidate) && !contained(parent, candidate) {
		return []string{fmt.Sprintf("%s: external link escapes the parent: %s", relative, target)}
	}
	// #nosec G703 -- The target is checked for containment under the parent checkout.
	if _, err := os.Stat(candidate); err != nil {
		return []string{fmt.Sprintf("%s: external link missing from parent: %s", relative, target)}
	}
	return nil
}

func contained(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

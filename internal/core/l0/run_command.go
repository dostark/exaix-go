package l0

import (
	pathpkg "path"
	"slices"
	"strings"
	"unicode/utf8"
)

// Exact refusal reasons of run_command policy, manifest and protected-path checks.
const (
	RunCommandReasonProgramNotAllowed     = "program_not_allowed"
	RunCommandReasonDependencyUnavailable = "dependency_unavailable"
	RunCommandReasonToolchainTooOld       = "toolchain_too_old"
	RunCommandReasonManifestEscapeRefused = "manifest_escape_refused"
	RunCommandReasonProtectedPathTampered = "protected_path_tampered"
	RunCommandReasonTagOnlyImageRefused   = "tag_only_image_refused"
	goModulePackageMarker                 = "no required module provides package"
	goModuleLegacyMarker                  = "cannot find module providing package"
	runCommandGitGenerate                 = "generate"
	runCommandToolArbitraryExecFlag       = "-exec"
	runCommandToolToolexecFlag            = "-toolexec"
	windowsPathSeparator                  = "\\"
	absolutePathPrefix                    = "/"
	manifestGoModFileName                 = "go.mod"
	manifestNpmrcFileName                 = ".npmrc"
	manifestPyprojectFileName             = "pyproject.toml"
	protectedTestdataSegment              = "testdata"
	protectedTestGoSuffix                 = "_test.go"
	protectedTestMarker                   = ".test."
	protectedSpecMarker                   = ".spec."
	protectedWorkflowsPrefix              = ".github/workflows/"
	manifestLineCommentGo                 = "//"
	manifestLineCommentNpmHash            = "#"
	manifestLineCommentNpmSemicolon       = ";"
	manifestAssignSign                    = "="
	manifestReplaceArrow                  = "=>"
	manifestNpmIgnoreScripts              = "ignore-scripts"
	manifestNpmPrePostScripts             = "enable-pre-post-scripts"
	manifestNpmScriptShell                = "script-shell"
	manifestNpmRegistry                   = "registry"
	manifestNpmAuthTokenSuffix            = "_authtoken"
	manifestNpmAuthSuffix                 = "_auth"
	manifestNpmPasswordSuffix             = "_password"
	manifestNpmAuthKey                    = "always-auth"
	manifestFileScheme                    = "file:"
	manifestPackageDirectSeparator        = "@"
	manifestLocalPrefixDot                = "."
	manifestLocalPrefixSlash              = "/"
	manifestLocalPrefixTilde              = "~"
	commandProgramGo                      = "go"
	commandProgramNode                    = "node"
	commandProgramNpm                     = "npm"
	commandProgramPython                  = "python"
	commandProgramPython3                 = "python3"
	commandProgramPip                     = "pip"
	commandProgramPip3                    = "pip3"
	goModReplaceMinFields                 = 2
)

// RunCommandError reports one run_command refusal with a stable reason.
type RunCommandError struct {
	Reason string
}

// Error returns the stable refusal reason.
func (e *RunCommandError) Error() string { return e.Reason }

func runCommandRefusal(reason string) error {
	return &RunCommandError{Reason: reason}
}

// CommandPolicy holds the run_command program allowlist and argv validators.
// The isolated command container is the security boundary. This policy is hygiene.
type CommandPolicy struct{}

// Validate checks one program and its argument vector against the policy.
func (CommandPolicy) Validate(program string, args []string) error {
	if !isAllowedCommandProgram(program) || strings.ContainsAny(program, "/\\") || !validCommandText(program) {
		return runCommandRefusal(RunCommandReasonProgramNotAllowed)
	}
	for _, arg := range args {
		if !validCommandText(arg) || hasAbsolutePath(arg) {
			return runCommandRefusal(RunCommandReasonProgramNotAllowed)
		}
	}
	if commandArgsForbidden(program, args) {
		return runCommandRefusal(RunCommandReasonProgramNotAllowed)
	}
	return nil
}

func isAllowedCommandProgram(program string) bool {
	switch program {
	case "echo", "printf", "pwd", "whoami", "id", "date", "uptime", "type", "command",
		"hash", "alias", "ls", "grep", "gofmt", "pytest", "make",
		commandProgramGo, commandProgramNode, commandProgramNpm, commandProgramPython,
		commandProgramPython3, commandProgramPip, commandProgramPip3:
		return true
	default:
		return false
	}
}

func validCommandText(value string) bool {
	if value == "" || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func hasAbsolutePath(arg string) bool {
	if strings.HasPrefix(arg, absolutePathPrefix) || strings.HasPrefix(arg, windowsPathSeparator) {
		return true
	}
	if _, value, found := strings.Cut(arg, manifestAssignSign); found {
		return strings.HasPrefix(value, absolutePathPrefix) ||
			strings.HasPrefix(value, windowsPathSeparator)
	}
	return false
}

func commandArgsForbidden(program string, args []string) bool {
	switch program {
	case commandProgramGo:
		return goArgsForbidden(args)
	case commandProgramNpm:
		return npmArgsForbidden(args)
	case commandProgramPip, commandProgramPip3:
		return commandSubcommand(args) == "install"
	case commandProgramPython, commandProgramPython3:
		return pythonPipInstall(args)
	default:
		return false
	}
}

func goArgsForbidden(args []string) bool {
	for _, arg := range args {
		if hasFlagPrefix(arg, runCommandToolArbitraryExecFlag) ||
			hasFlagPrefix(arg, runCommandToolToolexecFlag) {
			return true
		}
	}
	return commandSubcommand(args) == runCommandGitGenerate
}

func hasFlagPrefix(arg, flag string) bool {
	if arg == flag || strings.HasPrefix(arg, flag+"=") {
		return true
	}
	return strings.HasPrefix(arg, "-"+flag) || strings.HasPrefix(arg, "--"+flag)
}

func commandSubcommand(args []string) string {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "-") {
			return arg
		}
		if subcommandOptionTakesValue(arg) {
			index++
		}
	}
	return ""
}

func subcommandOptionTakesValue(arg string) bool {
	switch arg {
	case "-C", "-mod", "-modfile", "-tags", "-compiler", "-buildmode", "-p", "-pkgdir",
		"-installsuffix", "-gcflags", "-ldflags", "-asmflags", "-gccgoflags",
		"--prefix", "--registry", "--cache", "-w", "--workspace":
		return true
	default:
		return false
	}
}

func npmArgsForbidden(args []string) bool {
	subcommand := commandSubcommand(args)
	return subcommand == "exec" || subcommand == "x"
}

func pythonPipInstall(args []string) bool {
	for index := 0; index+1 < len(args); index++ {
		if args[index] != "-m" {
			continue
		}
		if args[index+1] != commandProgramPip && args[index+1] != commandProgramPip3 {
			continue
		}
		if slices.Contains(args[index+2:], "install") {
			return true
		}
	}
	return false
}

// Toolchain names one build and test toolchain family.
type Toolchain string

const (
	// ToolchainGo is the Go toolchain family.
	ToolchainGo Toolchain = "go"
	// ToolchainNode is the Node.js toolchain family.
	ToolchainNode Toolchain = "node"
	// ToolchainPython is the Python toolchain family.
	ToolchainPython Toolchain = "python"
)

// DetectToolchain returns the toolchain family of a program name.
func DetectToolchain(program string) (Toolchain, bool) {
	switch program {
	case commandProgramGo, "gofmt":
		return ToolchainGo, true
	case commandProgramNode, commandProgramNpm, "npx":
		return ToolchainNode, true
	case commandProgramPython, commandProgramPython3, commandProgramPip, commandProgramPip3, "pytest":
		return ToolchainPython, true
	default:
		return "", false
	}
}

// ClassifyCommandFailure returns the stable refusal reason of a command result, or empty when none matches.
func ClassifyCommandFailure(exitCode int, output string) string {
	if exitCode == 0 {
		return ""
	}
	if toolchainTooOld(output) {
		return RunCommandReasonToolchainTooOld
	}
	if dependencyUnavailable(output) {
		return RunCommandReasonDependencyUnavailable
	}
	return ""
}

func toolchainTooOld(output string) bool {
	markers := []string{
		"requires go >=",
		"go.mod requires go",
		"cannot find toolchain",
		"toolchain not available",
	}
	return slices.ContainsFunc(markers, func(marker string) bool { return strings.Contains(output, marker) })
}

func dependencyUnavailable(output string) bool {
	if strings.Contains(output, "ModuleNotFoundError: No module named") ||
		strings.Contains(output, "ERR_MODULE_NOT_FOUND") ||
		strings.Contains(output, "Cannot find module") {
		return true
	}
	for line := range strings.SplitSeq(output, "\n") {
		if goDependencyUnavailableLine(line) {
			return true
		}
	}
	return false
}

func goDependencyUnavailableLine(line string) bool {
	if strings.Contains(line, goModulePackageMarker) {
		return goDependencyMarkerNotLocal(line, goModulePackageMarker)
	}
	if strings.Contains(line, goModuleLegacyMarker) {
		return goDependencyMarkerNotLocal(line, goModuleLegacyMarker)
	}
	return false
}

func goDependencyMarkerNotLocal(line, marker string) bool {
	_, after, found := strings.Cut(line, marker)
	if !found {
		return false
	}
	modulePath := firstCommandToken(after)
	if modulePath == "" {
		return true
	}
	return !isLocalModulePath(modulePath)
}

func firstCommandToken(text string) string {
	text = strings.TrimSpace(text)
	text = strings.TrimLeft(text, ":\"`'")
	if text == "" {
		return ""
	}
	index := strings.IndexFunc(text, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ';' || r == ':' || r == ',' || r == '\n'
	})
	if index < 0 {
		return text
	}
	return text[:index]
}

func isLocalModulePath(modulePath string) bool {
	return strings.HasPrefix(modulePath, ".") ||
		strings.HasPrefix(modulePath, "/") ||
		strings.Contains(modulePath, "/work/")
}

// CheckManifestEscape refuses manifest directives that escape the offline dependency cache.
func CheckManifestEscape(manifestPath, content string) error {
	switch pathpkg.Base(manifestPath) {
	case manifestGoModFileName:
		if goModHasEscape(content) {
			return runCommandRefusal(RunCommandReasonManifestEscapeRefused)
		}
	case manifestNpmrcFileName:
		if npmrcHasEscape(content) {
			return runCommandRefusal(RunCommandReasonManifestEscapeRefused)
		}
	case manifestPyprojectFileName:
		if pyprojectHasEscape(content) {
			return runCommandRefusal(RunCommandReasonManifestEscapeRefused)
		}
	}
	return nil
}

func manifestLines(content string) []string {
	lines := strings.Split(content, "\n")
	for index := range lines {
		lines[index] = strings.TrimSpace(lines[index])
	}
	return lines
}

func goModHasEscape(content string) bool {
	inReplaceBlock := false
	for _, line := range manifestLines(content) {
		if line == "" || strings.HasPrefix(line, manifestLineCommentGo) {
			continue
		}
		escape, nextBlock := goModLineEscape(line, inReplaceBlock)
		if escape {
			return true
		}
		inReplaceBlock = nextBlock
	}
	return false
}

func goModLineEscape(line string, inReplaceBlock bool) (escape, nextBlock bool) {
	if inReplaceBlock {
		if line == ")" {
			return false, false
		}
		return goModReplaceEscape(line), true
	}
	rest, found := strings.CutPrefix(line, "replace")
	if !found {
		return false, false
	}
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "(") {
		return false, !strings.Contains(rest, ")")
	}
	return goModReplaceEscape(rest), false
}

func goModReplaceEscape(spec string) bool {
	_, target, found := strings.Cut(spec, manifestReplaceArrow)
	if !found {
		return false
	}
	fields := strings.Fields(target)
	if len(fields) < goModReplaceMinFields {
		return true
	}
	if hostReplaceTarget(fields[0]) {
		return true
	}
	return !strings.HasPrefix(fields[1], "v")
}

func hostReplaceTarget(target string) bool {
	lower := strings.ToLower(target)
	if strings.HasPrefix(target, manifestLocalPrefixDot) ||
		strings.HasPrefix(target, manifestLocalPrefixSlash) ||
		strings.HasPrefix(target, manifestLocalPrefixTilde) ||
		strings.Contains(target, windowsPathSeparator) ||
		strings.Contains(target, "://") {
		return true
	}
	for _, prefix := range []string{"git@", "file:", "ssh:", "http:", "https:", "git+", "git://"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func npmrcHasEscape(content string) bool {
	for _, line := range manifestLines(content) {
		if line == "" || strings.HasPrefix(line, manifestLineCommentNpmHash) ||
			strings.HasPrefix(line, manifestLineCommentNpmSemicolon) {
			continue
		}
		key, value, found := strings.Cut(line, manifestAssignSign)
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if npmrcLineEscapes(key, value, found) {
			return true
		}
	}
	return false
}

func npmrcLineEscapes(key, value string, hasValue bool) bool {
	if strings.HasSuffix(key, manifestNpmAuthTokenSuffix) ||
		strings.HasSuffix(key, manifestNpmAuthSuffix) ||
		strings.HasSuffix(key, manifestNpmPasswordSuffix) ||
		key == manifestNpmAuthKey {
		return true
	}
	if key == manifestNpmIgnoreScripts {
		return !hasValue || value != "true"
	}
	if key == manifestNpmPrePostScripts {
		return !hasValue || value != "false"
	}
	if key == manifestNpmScriptShell {
		return true
	}
	if key == manifestNpmRegistry || strings.HasSuffix(key, ":"+manifestNpmRegistry) {
		return fileRegistryValue(value)
	}
	return false
}

func fileRegistryValue(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, manifestFileScheme) ||
		strings.HasPrefix(value, manifestLocalPrefixSlash) ||
		strings.HasPrefix(value, "."+manifestLocalPrefixSlash) ||
		strings.HasPrefix(value, ".."+manifestLocalPrefixSlash) ||
		strings.HasPrefix(value, manifestLocalPrefixTilde) ||
		strings.Contains(value, windowsPathSeparator)
}

func pyprojectHasEscape(content string) bool {
	for _, line := range manifestLines(content) {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "git+") ||
			strings.Contains(lower, "hg+") ||
			strings.Contains(lower, "svn+") ||
			strings.Contains(lower, "bzr+") ||
			strings.Contains(lower, "git://") ||
			strings.Contains(lower, manifestFileScheme) ||
			pyprojectLocalReference(line) {
			return true
		}
	}
	return false
}

func pyprojectLocalReference(line string) bool {
	fields := strings.Fields(line)
	for index, field := range fields {
		if field == manifestPackageDirectSeparator && index+1 < len(fields) && localReference(fields[index+1]) {
			return true
		}
		if at := strings.LastIndex(field, manifestPackageDirectSeparator); at >= 0 && localReference(field[at+1:]) {
			return true
		}
	}
	return false
}

func localReference(value string) bool {
	return strings.HasPrefix(value, manifestLocalPrefixDot) ||
		strings.HasPrefix(value, manifestLocalPrefixSlash) ||
		strings.HasPrefix(value, manifestLocalPrefixTilde)
}

// CheckProtectedPaths refuses a change to an immutable protected path unless an approved write covers it.
// Pre-existing test files and every protected configuration file are immutable. New test files are allowed.
func CheckProtectedPaths(basePaths []string, changes []TreeChange, approvedPaths []string) error {
	for _, change := range changes {
		if !isProtectedPath(change.Path) {
			continue
		}
		if slices.Contains(approvedPaths, change.Path) {
			continue
		}
		if isProtectedConfigPath(change.Path) || slices.Contains(basePaths, change.Path) {
			return runCommandRefusal(RunCommandReasonProtectedPathTampered)
		}
	}
	return nil
}

func isProtectedPath(path string) bool {
	return isProtectedTestPath(path) || isProtectedConfigPath(path)
}

func isProtectedTestPath(path string) bool {
	base := pathpkg.Base(path)
	if strings.HasSuffix(base, protectedTestGoSuffix) ||
		strings.Contains(base, protectedTestMarker) ||
		strings.Contains(base, protectedSpecMarker) {
		return true
	}
	return slices.Contains(strings.Split(path, "/"), protectedTestdataSegment)
}

func isProtectedConfigPath(path string) bool {
	if strings.HasPrefix(path, protectedWorkflowsPrefix) {
		return true
	}
	switch pathpkg.Base(path) {
	case "Makefile", "go.mod", "go.sum", ".golangci.yml", "package.json", "package-lock.json",
		"pyproject.toml":
		return true
	default:
		return false
	}
}

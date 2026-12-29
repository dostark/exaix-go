package l0

import (
	"encoding/json"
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
	manifestGoWorkFileName                = "go.work"
	manifestGoWorkSumFileName             = "go.work.sum"
	manifestNpmrcFileName                 = ".npmrc"
	manifestPyprojectFileName             = "pyproject.toml"
	manifestGoWorkUse                     = "use"
	manifestReplaceDirective              = "replace"
	manifestNpmCache                      = "cache"
	manifestNpmPrefix                     = "prefix"
	manifestNpmUserconfig                 = "userconfig"
	manifestNpmGlobalconfig               = "globalconfig"
	manifestParentSegment                 = ".."
	manifestPyprojectToolSegment          = "tool"
	manifestPyprojectPoetrySegment        = "poetry"
	manifestPyprojectDepsSegment          = "dependencies"
	manifestPyprojectDevDepsSegment       = "dev-dependencies"
	manifestPyprojectGroupSegment         = "group"
	manifestPyprojectUVSegment            = "uv"
	manifestPyprojectSourcesSegment       = "sources"
	manifestPyprojectPathKey              = "path"
	manifestPyprojectGitKey               = "git"
	manifestPyprojectURLKey               = "url"
	manifestPyprojectDevelopKey           = "develop"
	commandNpmExecSubcommand              = "exec"
	commandNpmExecAlias                   = "x"
	commandPipInstallSubcommand           = "install"
	pipModulePrefix                       = "pip."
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
	pythonModuleFlagLength                = len("-m")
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
		if !validCommandText(arg) || argumentEscapesPolicy(arg) {
			return runCommandRefusal(RunCommandReasonProgramNotAllowed)
		}
	}
	if commandArgsForbidden(program, args) {
		return runCommandRefusal(RunCommandReasonProgramNotAllowed)
	}
	return nil
}

type runCommandCallParams struct {
	program string
	args    []string
	cwd     string
}

// ValidateCall checks the parameters of one run_command tool call against the policy.
func (p CommandPolicy) ValidateCall(params ToolParams) error {
	decoded, ok := decodeRunCommandCallParams(params)
	if !ok {
		return runCommandRefusal(RunCommandReasonProgramNotAllowed)
	}
	if decoded.cwd != "" {
		if _, valid := CanonicalWorkPath(decoded.cwd); !valid {
			return runCommandRefusal(RunCommandReasonProgramNotAllowed)
		}
	}
	return p.Validate(decoded.program, decoded.args)
}

func decodeRunCommandCallParams(params ToolParams) (runCommandCallParams, bool) {
	var decoded runCommandCallParams
	for _, param := range params {
		if !decodeRunCommandCallParam(&decoded, param) {
			return runCommandCallParams{}, false
		}
	}
	if decoded.program == "" {
		return runCommandCallParams{}, false
	}
	return decoded, true
}

func decodeRunCommandCallParam(decoded *runCommandCallParams, param ToolParam) bool {
	switch param.Key {
	case toolParamCommand:
		value, ok := jsonStringValue(param.Value)
		decoded.program = value
		return ok
	case toolParamArgs:
		return json.Unmarshal(param.Value, &decoded.args) == nil
	case toolParamCwd:
		value, ok := jsonStringValue(param.Value)
		decoded.cwd = value
		return ok
	default:
		return true
	}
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

func argumentEscapesPolicy(arg string) bool {
	return hasAbsolutePath(arg) || hasParentTraversal(arg)
}

func hasAbsolutePath(arg string) bool {
	if isAbsolutePathValue(arg) {
		return true
	}
	if _, value, found := strings.Cut(arg, manifestAssignSign); found && isAbsolutePathValue(value) {
		return true
	}
	if attached, ok := attachedShortOptionValue(arg); ok && isAbsolutePathValue(attached) {
		return true
	}
	return false
}

func isAbsolutePathValue(value string) bool {
	return strings.HasPrefix(value, absolutePathPrefix) ||
		strings.HasPrefix(value, windowsPathSeparator)
}

func hasParentTraversal(arg string) bool {
	if hasParentPathSegment(arg) {
		return true
	}
	if _, value, found := strings.Cut(arg, manifestAssignSign); found && hasParentPathSegment(value) {
		return true
	}
	if attached, ok := attachedShortOptionValue(arg); ok && hasParentPathSegment(attached) {
		return true
	}
	return false
}

func hasParentPathSegment(value string) bool {
	segments := strings.FieldsFunc(value, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	return slices.Contains(segments, manifestParentSegment)
}

func attachedShortOptionValue(arg string) (string, bool) {
	if !strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "--") || len(arg) < 2 {
		return "", false
	}
	index := 1
	for index < len(arg) && isShortOptionChar(arg[index]) {
		index++
	}
	if index >= len(arg) {
		return "", false
	}
	value := arg[index:]
	if strings.HasPrefix(value, manifestAssignSign) {
		value = value[1:]
	}
	return value, true
}

func isShortOptionChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9')
}

func commandArgsForbidden(program string, args []string) bool {
	switch program {
	case commandProgramGo:
		return goArgsForbidden(args)
	case commandProgramNpm:
		return npmArgsForbidden(args)
	case commandProgramPip, commandProgramPip3:
		return slices.Contains(args, commandPipInstallSubcommand)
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
	return slices.Contains(args, commandNpmExecSubcommand) ||
		slices.Contains(args, commandNpmExecAlias)
}

func pythonPipInstall(args []string) bool {
	for index := 0; index < len(args); index++ {
		module, rest, ok := pythonModuleFlag(args, index)
		if !ok {
			continue
		}
		if isPipModule(module) && slices.Contains(args[rest:], commandPipInstallSubcommand) {
			return true
		}
		index = rest - 1
	}
	return false
}

func pythonModuleFlag(args []string, index int) (module string, rest int, ok bool) {
	arg := args[index]
	if arg == "-m" {
		if index+1 >= len(args) {
			return "", 0, false
		}
		return args[index+1], index + pythonModuleFlagLength, true
	}
	if strings.HasPrefix(arg, "-m") && len(arg) > pythonModuleFlagLength {
		return arg[pythonModuleFlagLength:], index + 1, true
	}
	return "", 0, false
}

func isPipModule(module string) bool {
	return module == commandProgramPip || module == commandProgramPip3 ||
		strings.HasPrefix(module, pipModulePrefix)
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
	case manifestGoWorkFileName:
		if goWorkHasEscape(content) {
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
		line = stripManifestInlineComment(line)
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
	rest, found := manifestDirective(line, manifestReplaceDirective)
	if !found {
		return false, false
	}
	if strings.HasPrefix(rest, "(") {
		inner, closed := manifestBlockEntry(rest)
		if inner != "" {
			return goModReplaceEscape(inner), !closed
		}
		return false, !closed
	}
	return goModReplaceEscape(rest), false
}

func manifestBlockEntry(rest string) (string, bool) {
	body := strings.TrimSpace(strings.TrimPrefix(rest, "("))
	if before, _, found := strings.CutLast(body, ")"); found {
		return strings.TrimSpace(before), true
	}
	return body, false
}

func goModReplaceEscape(spec string) bool {
	_, target, found := strings.Cut(spec, manifestReplaceArrow)
	if !found {
		return false
	}
	fields, ok := splitManifestTokens(target)
	if !ok || len(fields) < goModReplaceMinFields {
		return true
	}
	if hostReplaceTarget(fields[0]) {
		return true
	}
	return !strings.HasPrefix(fields[1], "v")
}

type goWorkScanner struct {
	block string
}

func goWorkHasEscape(content string) bool {
	var scanner goWorkScanner
	return slices.ContainsFunc(manifestLines(content), scanner.lineEscapes)
}

func (s *goWorkScanner) lineEscapes(line string) bool {
	line = stripManifestInlineComment(line)
	if line == "" || strings.HasPrefix(line, manifestLineCommentGo) {
		return false
	}
	if s.block != "" {
		return s.blockLineEscapes(line)
	}
	if rest, found := manifestDirective(line, manifestGoWorkUse); found {
		return s.useDirectiveEscapes(rest)
	}
	if rest, found := manifestDirective(line, manifestReplaceDirective); found {
		return s.replaceDirectiveEscapes(rest)
	}
	return false
}

func (s *goWorkScanner) blockLineEscapes(line string) bool {
	if line == ")" {
		s.block = ""
		return false
	}
	if s.block == manifestGoWorkUse {
		return goWorkUseEscape(line)
	}
	return goModReplaceEscape(line)
}

func (s *goWorkScanner) useDirectiveEscapes(rest string) bool {
	if !strings.HasPrefix(rest, "(") {
		return goWorkUseEscape(rest)
	}
	inner, closed := manifestBlockEntry(rest)
	if !closed {
		s.block = manifestGoWorkUse
	}
	return inner != "" && goWorkUseEscape(inner)
}

func (s *goWorkScanner) replaceDirectiveEscapes(rest string) bool {
	if !strings.HasPrefix(rest, "(") {
		return goModReplaceEscape(rest)
	}
	inner, closed := manifestBlockEntry(rest)
	if !closed {
		s.block = manifestReplaceDirective
	}
	return inner != "" && goModReplaceEscape(inner)
}

func goWorkUseEscape(spec string) bool {
	tokens, ok := splitManifestTokens(spec)
	if !ok || len(tokens) != 1 {
		return true
	}
	token := tokens[0]
	if token == "" || strings.HasPrefix(token, manifestLocalPrefixSlash) ||
		strings.HasPrefix(token, manifestLocalPrefixTilde) ||
		strings.Contains(token, windowsPathSeparator) ||
		strings.Contains(token, ":") {
		return true
	}
	return hasParentPathSegment(token)
}

func manifestDirective(line, directive string) (string, bool) {
	rest, found := strings.CutPrefix(line, directive)
	if !found {
		return "", false
	}
	if rest == "" {
		return "", true
	}
	switch rest[0] {
	case ' ', '\t', '(':
		return strings.TrimSpace(rest), true
	default:
		return "", false
	}
}

func stripManifestInlineComment(line string) string {
	var quote byte
	for index := range len(line) {
		ch := line[index]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '"', '\'', '`':
			quote = ch
		case '/':
			if index+1 < len(line) && line[index+1] == '/' {
				return strings.TrimSpace(line[:index])
			}
		}
	}
	return line
}

func splitManifestTokens(input string) ([]string, bool) {
	var tokens []string
	for index := 0; index < len(input); {
		for index < len(input) && isManifestSpace(input[index]) {
			index++
		}
		if index >= len(input) {
			break
		}
		if isManifestQuote(input[index]) {
			token, next, ok := readQuotedManifestToken(input, index)
			if !ok {
				return nil, false
			}
			tokens = append(tokens, token)
			index = next
			continue
		}
		start := index
		for index < len(input) && !isManifestSpace(input[index]) {
			index++
		}
		tokens = append(tokens, input[start:index])
	}
	return tokens, true
}

func readQuotedManifestToken(input string, start int) (token string, next int, ok bool) {
	quote := input[start]
	for index := start + 1; index < len(input); index++ {
		if input[index] == quote {
			return input[start+1 : index], index + 1, true
		}
	}
	return "", 0, false
}

func isManifestQuote(ch byte) bool {
	return ch == '"' || ch == '\'' || ch == '`'
}

func isManifestSpace(ch byte) bool {
	return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n'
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
		unquotedKey, keyOK := unquoteManifestValue(key)
		unquotedValue, valueOK := unquoteManifestValue(value)
		if !keyOK || !valueOK {
			return true
		}
		key = strings.ToLower(strings.TrimSpace(unquotedKey))
		value = strings.TrimSpace(unquotedValue)
		if npmrcLineEscapes(key, value, found) {
			return true
		}
	}
	return false
}

func unquoteManifestValue(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" || !isManifestQuote(value[0]) {
		return value, true
	}
	inner, _, ok := readQuotedManifestToken(value, 0)
	if !ok {
		return "", false
	}
	return inner, true
}

func npmrcLineEscapes(key, value string, hasValue bool) bool {
	if npmrcKeyRedirectsFilesystem(key) ||
		strings.HasSuffix(key, manifestNpmAuthTokenSuffix) ||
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

func npmrcKeyRedirectsFilesystem(key string) bool {
	switch key {
	case manifestNpmCache, manifestNpmPrefix, manifestNpmUserconfig, manifestNpmGlobalconfig:
		return true
	default:
		return false
	}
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
	dependencyTable := false
	for _, line := range manifestLines(content) {
		if pyprojectLineEscapes(line) {
			return true
		}
		if table, ok := pyprojectTableHeader(line); ok {
			dependencyTable = pyprojectDependencyTable(table)
			continue
		}
		if dependencyTable && pyprojectTableLineEscapes(line) {
			return true
		}
	}
	return false
}

func pyprojectLineEscapes(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "git+") ||
		strings.Contains(lower, "hg+") ||
		strings.Contains(lower, "svn+") ||
		strings.Contains(lower, "bzr+") ||
		strings.Contains(lower, "git://") ||
		strings.Contains(lower, manifestFileScheme) ||
		pyprojectLocalReference(line)
}

func pyprojectTableHeader(line string) (string, bool) {
	if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
		return "", false
	}
	inner := strings.TrimSpace(line[1 : len(line)-1])
	if strings.HasPrefix(inner, "[") && strings.HasSuffix(inner, "]") {
		inner = strings.TrimSpace(inner[1 : len(inner)-1])
	}
	return inner, true
}

func pyprojectDependencyTable(table string) bool {
	segments := strings.Split(table, ".")
	for index := range segments {
		segments[index] = strings.Trim(strings.TrimSpace(segments[index]), `"'`)
	}
	if len(segments) < 2 || segments[0] != manifestPyprojectToolSegment {
		return false
	}
	switch segments[1] {
	case manifestPyprojectPoetrySegment:
		return pyprojectPoetryDependencyTable(segments[2:])
	case manifestPyprojectUVSegment:
		return len(segments) >= 3 && segments[2] == manifestPyprojectSourcesSegment
	default:
		return false
	}
}

func pyprojectPoetryDependencyTable(rest []string) bool {
	if len(rest) == 0 {
		return false
	}
	if rest[0] == manifestPyprojectDepsSegment || rest[0] == manifestPyprojectDevDepsSegment {
		return true
	}
	return len(rest) >= 3 && rest[0] == manifestPyprojectGroupSegment &&
		rest[2] == manifestPyprojectDepsSegment
}

func pyprojectTableLineEscapes(line string) bool {
	if line == "" || strings.HasPrefix(line, manifestLineCommentNpmHash) {
		return false
	}
	if strings.Contains(strings.ToLower(line), manifestFileScheme) {
		return true
	}
	for _, key := range [...]string{
		manifestPyprojectPathKey, manifestPyprojectGitKey,
		manifestPyprojectURLKey, manifestPyprojectDevelopKey,
	} {
		if tomlLineHasKey(line, key) {
			return true
		}
	}
	return false
}

func tomlLineHasKey(line, key string) bool {
	for offset := 0; offset < len(line); {
		relative := strings.Index(line[offset:], key)
		if relative < 0 {
			return false
		}
		index := offset + relative
		if tomlKeyAt(line, index, key) {
			return true
		}
		offset = index + len(key)
	}
	return false
}

func tomlKeyAt(line string, index int, key string) bool {
	if index > 0 && !isTomlKeyBoundary(line[index-1]) {
		return false
	}
	next := index + len(key)
	if next < len(line) && isManifestQuote(line[next]) {
		next++
	}
	for next < len(line) && isManifestSpace(line[next]) {
		next++
	}
	return next < len(line) && line[next] == '='
}

func isTomlKeyBoundary(ch byte) bool {
	return isManifestSpace(ch) || ch == '{' || ch == ',' || isManifestQuote(ch)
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
		path, ok := CanonicalWorkPath(change.Path)
		if !ok {
			return runCommandRefusal(RunCommandReasonProtectedPathTampered)
		}
		if !isProtectedPath(path) {
			continue
		}
		if slices.Contains(approvedPaths, path) {
			continue
		}
		if isProtectedConfigPath(path) || slices.Contains(basePaths, path) {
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
	case "Makefile", manifestGoModFileName, "go.sum", manifestGoWorkFileName,
		manifestGoWorkSumFileName, ".golangci.yml", "package.json", "package-lock.json",
		manifestPyprojectFileName:
		return true
	default:
		return false
	}
}

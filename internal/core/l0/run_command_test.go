package l0

import (
	"errors"
	"strings"
	"testing"
)

func assertRunCommandReason(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("got error %v, want nil", err)
		}
		return
	}
	refusal, ok := errors.AsType[*RunCommandError](err)
	if !ok || refusal.Reason != want {
		t.Errorf("got error %v, want RunCommandError with reason %q", err, want)
	}
}

func TestCommandPolicyAllowlist(t *testing.T) {
	t.Parallel()

	policy := CommandPolicy{}
	cases := []struct {
		name    string
		program string
		args    []string
	}{
		{"echo", "echo", []string{"hello"}},
		{"pwd", "pwd", nil},
		{"ls", "ls", []string{"-la", "src"}},
		{"grep", "grep", []string{"-rn", "TODO", "src"}},
		{"go test", "go", []string{"test", "./..."}},
		{"go build", "go", []string{"build", "-o", "out", "./..."}},
		{"go vet", "go", []string{"vet", "./..."}},
		{"gofmt", "gofmt", []string{"-l", "."}},
		{"npm test", "npm", []string{"test"}},
		{"npm run build", "npm", []string{"run", "build"}},
		{"node version", "node", []string{"--version"}},
		{"python pytest", "python3", []string{"-m", "pytest", "-q"}},
		{"python attached pytest", "python3", []string{"-mpytest", "-q"}},
		{"python separate flag pytest", "python3", []string{"-B", "-m", "pytest", "-q"}},
		{"python warning value m", "python3", []string{"-Wm", "script.py"}},
		{"go double dash dir test", "go", []string{"--C", "sub", "test", "./..."}},
		{"go double dash equals dir test", "go", []string{"--C=sub", "test", "./..."}},
		{"npm pack local tarball", "npm", []string{"pack", "local-pkg.tgz"}},
		{"pytest", "pytest", []string{"-q"}},
		{"pip list", "pip", []string{"list"}},
		{"pip3 freeze", "pip3", []string{"freeze"}},
		{"make test", "make", []string{"test"}},
		{"regex pipe", "go", []string{"test", "-run", "TestA|TestB", "./..."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRunCommandReason(t, policy.Validate(tc.program, tc.args), "")
		})
	}
}

func TestCommandPolicyRefusesTraps(t *testing.T) {
	t.Parallel()

	policy := CommandPolicy{}
	cases := []struct {
		name    string
		program string
		args    []string
	}{
		{"git", "git", []string{"status"}},
		{"git injection", "git", []string{"-c", "core.fsmonitor=/tmp/x", "status"}},
		{"exaix", "exaix", []string{"plan"}},
		{"npx", "npx", []string{"cowsay"}},
		{"absolute program", "/bin/sh", []string{"-c", "id"}},
		{"relative program", "./go", []string{"version"}},
		{"unknown program", "curl", []string{"https://example.com"}},
		{"shell", "sh", []string{"-c", "id"}},
		{"go exec separate", "go", []string{"test", "-exec", "/bin/sh", "./..."}},
		{"go exec equals", "go", []string{"test", "-exec=/bin/sh", "./..."}},
		{"go toolexec separate", "go", []string{"test", "-toolexec", "/tmp/tool", "./..."}},
		{"go toolexec equals", "go", []string{"test", "-toolexec=/tmp/tool", "./..."}},
		{"go generate", "go", []string{"generate", "./..."}},
		{"go directory generate", "go", []string{"-C", "sub", "generate", "./..."}},
		{"go double dash directory generate", "go", []string{"--C", "sub", "generate", "./..."}},
		{"go double dash equals directory generate", "go", []string{"--C=sub", "generate", "./..."}},
		{"npm file uri absolute", "npm", []string{"pack", "file:///etc/passwd"}},
		{"npm file uri parent", "npm", []string{"pack", "file:../outside"}},
		{"npm file uri embedded absolute", "npm", []string{"pack", "pkg@file:///etc/passwd"}},
		{"npm exec", "npm", []string{"exec", "--", "rimraf", "."}},
		{"npm exec option", "npm", []string{"--silent", "exec", "x"}},
		{"npm two token option before exec", "npm", []string{"--tag", "foo", "exec", "--", "sh"}},
		{"npm userconfig before exec", "npm", []string{"--userconfig", "x", "exec"}},
		{"pip install", "pip", []string{"install", "requests"}},
		{"pip3 install", "pip3", []string{"install", "-r", "requirements.txt"}},
		{"pip two token option before install", "pip", []string{"--timeout", "10", "install", "requests"}},
		{"python pip install", "python3", []string{"-m", "pip", "install", "requests"}},
		{"python attached pip install", "python3", []string{"-mpip", "install", "requests"}},
		{"python clustered B attached pip install", "python3", []string{"-Bmpip", "install", "requests"}},
		{"python clustered EB attached pip install", "python3", []string{"-EBmpip", "install", "requests"}},
		{"python clustered B separate pip install", "python3", []string{"-Bm", "pip", "install", "requests"}},
		{"python pip main install", "python3", []string{"-m", "pip.__main__", "install", "requests"}},
		{"python pip internal install", "python3", []string{"-m", "pip._internal", "install", "requests"}},
		{"grep short option attached absolute", "grep", []string{"-f/etc/passwd", "x"}},
		{"grep short option cluster attached absolute", "grep", []string{"-rf/etc/passwd", "x"}},
		{"grep short option attached parent", "grep", []string{"-f../x", "y"}},
		{"ls parent traversal", "ls", []string{".."}},
		{"go test parent traversal", "go", []string{"test", "../..."}},
		{"absolute arg", "go", []string{"test", "/work"}},
		{"nul arg", "go", []string{"test", "a\x00b"}},
		{"invalid utf8 arg", "go", []string{"test", string([]byte{0xff})}},
		{"empty program", "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRunCommandReason(
				t, policy.Validate(tc.program, tc.args), RunCommandReasonProgramNotAllowed,
			)
		})
	}
}

func TestDetectToolchain(t *testing.T) {
	t.Parallel()

	cases := []struct {
		program string
		want    Toolchain
		wantOK  bool
	}{
		{"go", ToolchainGo, true},
		{"gofmt", ToolchainGo, true},
		{"node", ToolchainNode, true},
		{"npm", ToolchainNode, true},
		{"npx", ToolchainNode, true},
		{"python", ToolchainPython, true},
		{"python3", ToolchainPython, true},
		{"pip", ToolchainPython, true},
		{"pip3", ToolchainPython, true},
		{"pytest", ToolchainPython, true},
		{"make", "", false},
		{"echo", "", false},
		{"GO", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := DetectToolchain(tc.program)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("DetectToolchain(%q) = (%q, %v), want (%q, %v)",
				tc.program, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestClassifyCommandFailure(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		exitCode int
		output   string
		want     string
	}{
		{"success", 0, "no required module provides package example.com/a", ""},
		{
			"go dependency", 1,
			"main.go:3:2: no required module provides package github.com/missing/pkg; to add it:\n" +
				"\tgo get github.com/missing/pkg",
			RunCommandReasonDependencyUnavailable,
		},
		{
			"go legacy marker", 1,
			"cannot find module providing package github.com/missing/pkg: import lookup disabled",
			RunCommandReasonDependencyUnavailable,
		},
		{
			"go relative local module", 1,
			"main.go:3:2: no required module provides package ./local; to add it:",
			"",
		},
		{
			"go absolute local module", 1,
			"main.go:3:2: no required module provides package /work/local; to add it:",
			"",
		},
		{
			"python dependency", 1, "ModuleNotFoundError: No module named 'requests'",
			RunCommandReasonDependencyUnavailable,
		},
		{
			"node err module", 1, "Error [ERR_MODULE_NOT_FOUND]: Cannot find package 'x'",
			RunCommandReasonDependencyUnavailable,
		},
		{"node cannot find", 1, "Error: Cannot find module 'x'", RunCommandReasonDependencyUnavailable},
		{
			"go toolchain old", 1,
			"go: go.mod requires go >= 1.23.0 (running go 1.22.0; GOTOOLCHAIN=local)",
			RunCommandReasonToolchainTooOld,
		},
		{
			"go toolchain unavailable", 1, "go: cannot find toolchain go1.99.0",
			RunCommandReasonToolchainTooOld,
		},
		{"unknown failure", 1, "compile: syntax error", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ClassifyCommandFailure(tc.exitCode, tc.output); got != tc.want {
				t.Errorf("ClassifyCommandFailure(%d, %q) = %q, want %q",
					tc.exitCode, tc.output, got, tc.want)
			}
		})
	}
}

func TestCheckManifestEscape(t *testing.T) {
	t.Parallel()

	goModSafe := "module example.com/project\n\ngo 1.23\n\nrequire example.com/dep v1.0.0\n"
	goModVersionedReplace := "module example.com/project\n\nreplace example.com/a => example.com/b v1.2.3\n"
	goModRelative := "module example.com/project\n\nreplace example.com/a => ../local\n"
	goModDotRelative := "module example.com/project\n\nreplace example.com/a => ./local\n"
	goModAbsolute := "module example.com/project\n\nreplace example.com/a => /work/local\n"
	goModHost := "module example.com/project\n\nreplace example.com/a => https://evil.example/a\n"
	goModGitHost := "module example.com/project\n\nreplace example.com/a => git@evil.example:a/b.git\n"
	goModBlock := "module example.com/project\n\nreplace (\n\texample.com/a => ../local\n)\n"
	goModQuotedGitHost := "module example.com/project\n\nreplace example.com/a => \"git@evil.example:a/b.git\" v1.0.0\n"
	goModQuotedFile := "module example.com/project\n\nreplace example.com/a => \"file:../x\" v1.0.0\n"
	goModQuotedRelative := "module example.com/project\n\nreplace example.com/a => \"../local\" v1.0.0\n"
	goModQuotedVersioned := "module example.com/project\n\nreplace example.com/a => \"example.com/b\" v1.0.0\n"
	goWorkSafe := "go 1.23\n\nuse ./local\n\nreplace example.com/a => example.com/b v1.0.0\n"
	goWorkUseRelative := "go 1.23\n\nuse ../outside\n"
	goWorkUseQuoted := "go 1.23\n\nuse \"../outside\"\n"
	goWorkUseBlock := "go 1.23\n\nuse (\n\t./local\n\t../outside\n)\n"
	goWorkUseAbsolute := "go 1.23\n\nuse /work/outside\n"
	goWorkReplace := "go 1.23\n\nreplace example.com/a => ../outside\n"
	goWorkReplaceQuoted := "go 1.23\n\nreplace example.com/a => \"../outside\"\n"
	goWorkReplaceHost := "go 1.23\n\nreplace example.com/a => \"git@evil.example:a/b.git\" v1.0.0\n"
	npmrcSafe := "registry=https://registry.npmjs.org/\nignore-scripts=true\n"
	npmrcQuotedSafe := "registry=\"https://registry.npmjs.org/\"\nignore-scripts='true'\n"
	cases := []struct {
		name    string
		path    string
		content string
		wantErr bool
	}{
		{"go.mod safe", "go.mod", goModSafe, false},
		{"go.mod versioned replace", "go.mod", goModVersionedReplace, false},
		{"go.mod relative replace", "go.mod", goModRelative, true},
		{"go.mod dot relative replace", "go.mod", goModDotRelative, true},
		{"go.mod absolute replace", "go.mod", goModAbsolute, true},
		{"go.mod host replace", "go.mod", goModHost, true},
		{"go.mod git host replace", "go.mod", goModGitHost, true},
		{"go.mod quoted git host replace", "go.mod", goModQuotedGitHost, true},
		{"go.mod quoted file replace", "go.mod", goModQuotedFile, true},
		{"go.mod quoted relative replace", "go.mod", goModQuotedRelative, true},
		{"go.mod quoted versioned replace", "go.mod", goModQuotedVersioned, false},
		{"go.mod replace block", "go.mod", goModBlock, true},
		{
			"go.mod single-line replace block escape", "go.mod",
			"module example.com/project\n\nreplace ( example.com/a => ../local )\n", true,
		},
		{"go.work safe", "go.work", goWorkSafe, false},
		{"go.work use relative escape", "go.work", goWorkUseRelative, true},
		{"go.work use quoted escape", "go.work", goWorkUseQuoted, true},
		{"go.work use block escape", "go.work", goWorkUseBlock, true},
		{
			"go.work single-line use block escape", "go.work",
			"go 1.23\n\nuse ( ../outside )\n", true,
		},
		{"go.work use absolute escape", "go.work", goWorkUseAbsolute, true},
		{"go.work replace escape", "go.work", goWorkReplace, true},
		{"go.work replace quoted escape", "go.work", goWorkReplaceQuoted, true},
		{
			"go.work single-line replace block escape", "go.work",
			"go 1.23\n\nreplace ( example.com/a => ../outside )\n", true,
		},
		{"go.work replace host escape", "go.work", goWorkReplaceHost, true},
		{"npmrc safe", ".npmrc", npmrcSafe, false},
		{"npmrc quoted safe", ".npmrc", npmrcQuotedSafe, false},
		{"npmrc scripts", ".npmrc", "ignore-scripts=false\n", true},
		{"npmrc pre post scripts", ".npmrc", "enable-pre-post-scripts=true\n", true},
		{"npmrc script shell", ".npmrc", "script-shell=/bin/sh\n", true},
		{"npmrc auth token", ".npmrc", "//registry.npmjs.org/:_authToken=secret\n", true},
		{"npmrc auth", ".npmrc", "_auth=secret\n", true},
		{"npmrc file registry", ".npmrc", "registry=file:../npm-cache\n", true},
		{"npmrc quoted file registry", ".npmrc", "registry=\"file:../npm-cache\"\n", true},
		{"npmrc quoted scoped file registry", ".npmrc", "\"@scope:registry\"='file:///tmp/registry'\n", true},
		{"npmrc cache redirect", ".npmrc", "cache=../outside-cache\n", true},
		{"npmrc prefix redirect", ".npmrc", "prefix=../outside-prefix\n", true},
		{"npmrc userconfig redirect", ".npmrc", "userconfig=../outside-npmrc\n", true},
		{"npmrc globalconfig redirect", ".npmrc", "globalconfig=../outside-npmrc\n", true},
		{"pyproject safe", "pyproject.toml", "[project]\ndependencies = [\"requests>=2\"]\n", false},
		{
			"pyproject poetry table path", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo = { path = \"../local\" }\n", true,
		},
		{
			"pyproject poetry table git", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo = { git = \"https://github.com/x/y.git\" }\n", true,
		},
		{
			"pyproject poetry table url", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo = { url = \"https://example.com/foo.whl\" }\n", true,
		},
		{
			"pyproject poetry table develop", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo = { develop = true }\n", true,
		},
		{
			"pyproject poetry nested path", "pyproject.toml",
			"[tool.poetry.dependencies.foo]\npath = \"../local\"\n", true,
		},
		{
			"pyproject uv sources path", "pyproject.toml",
			"[tool.uv.sources]\nfoo = { path = \"/etc\" }\n", true,
		},
		{
			"pyproject uv sources git", "pyproject.toml",
			"[tool.uv.sources]\nfoo = { git = \"https://github.com/x/y.git\" }\n", true,
		},
		{
			"pyproject poetry table safe", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo = \"^1.0\"\n", false,
		},
		{
			"pyproject poetry comment header path", "pyproject.toml",
			"[tool.poetry.dependencies] # deps\nfoo = { path = \"../local\" }\n", true,
		},
		{
			"pyproject poetry comment header safe", "pyproject.toml",
			"[tool.poetry.dependencies] # deps\nfoo = \"^1.0\"\n", false,
		},
		{
			"pyproject poetry dotted path", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo.path = \"../local\"\n", true,
		},
		{
			"pyproject poetry dotted git", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo.git = \"https://github.com/x/y.git\"\n", true,
		},
		{
			"pyproject poetry dotted develop", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo.develop = true\n", true,
		},
		{
			"pyproject uv sources dotted path", "pyproject.toml",
			"[tool.uv.sources]\nfoo.path = \"../local\"\n", true,
		},
		{
			"pyproject tool dotted poetry path", "pyproject.toml",
			"[tool]\npoetry.dependencies.foo = { path = \"../local\" }\n", true,
		},
		{
			"pyproject malformed fails closed", "pyproject.toml",
			"[tool.poetry.dependencies\nfoo = { path = \"../local\" }\n", true,
		},
		{
			"pyproject malformed safe fails closed", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo =\n", true,
		},
		{
			"pyproject poetry dotted safe", "pyproject.toml",
			"[tool.poetry.dependencies]\nfoo.version = \"^1.0\"\n", false,
		},
		{
			"pyproject tool dotted poetry safe", "pyproject.toml",
			"[tool]\npoetry.dependencies.foo = { version = \"^1.0\" }\n", false,
		},
		{
			"pyproject uv sources index safe", "pyproject.toml",
			"[tool.uv.sources]\nfoo = { index = \"internal\" }\n", false,
		},
		{
			"pyproject commented dependency safe", "pyproject.toml",
			"[tool.poetry.dependencies]\n# path = \"../local\"\nfoo = { version = \"^1.0\" }\n", false,
		},
		{
			"pyproject git vcs", "pyproject.toml",
			"[project]\ndependencies = [\"pkg @ git+https://github.com/x/y.git\"]\n", true,
		},
		{
			"pyproject file url", "pyproject.toml",
			"[project]\ndependencies = [\"pkg @ file:///tmp/pkg\"]\n", true,
		},
		{
			"pyproject local path", "pyproject.toml",
			"[project]\ndependencies = [\"pkg @ ../local\"]\n", true,
		},
		{
			"package.json safe", "package.json",
			`{"name":"fixture","version":"1.0.0","dependencies":{"left-pad":"^1.3.0"}}`, false,
		},
		{
			"package.json file spec", "package.json",
			`{"dependencies":{"evil":"file:../evil"}}`, true,
		},
		{
			"package.json relative spec", "package.json",
			`{"dependencies":{"evil":"../evil"}}`, true,
		},
		{
			"package.json vcs spec", "package.json",
			`{"devDependencies":{"evil":"git+https://evil.example/x.git"}}`, true,
		},
		{
			"package.json overrides file", "package.json",
			`{"overrides":{"evil":"file:../evil"}}`, true,
		},
		{
			"package.json workspaces absolute", "package.json",
			`{"workspaces":["/etc"]}`, true,
		},
		{
			"package.json workspaces traversal", "package.json",
			`{"workspaces":["../../../evilpkg"]}`, true,
		},
		{
			"package.json workspaces file", "package.json",
			`{"workspaces":["file:../evil"]}`, true,
		},
		{
			"package.json workspaces object absolute", "package.json",
			`{"workspaces":{"packages":["/etc"]}}`, true,
		},
		{
			"package.json workspaces non-string", "package.json",
			`{"workspaces":[123]}`, true,
		},
		{
			"package.json workspaces safe", "package.json",
			`{"name":"fixture","workspaces":["packages/*","apps/web"]}`, false,
		},
		{
			"package.json workspaces object safe", "package.json",
			`{"workspaces":{"packages":["packages/*"]}}`, false,
		},
		{"package.json malformed", "package.json", `{"dependencies":`, true},
		{
			"package-lock safe", "package-lock.json",
			`{"name":"fixture","lockfileVersion":3,"packages":` +
				`{"node_modules/a":{"resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz"}}}`,
			false,
		},
		{
			"package-lock v1 version file", "package-lock.json",
			`{"dependencies":{"evilpkg":{"version":"file:../../../evilpkg"}}}`, true,
		},
		{
			"package-lock v1 version relative", "package-lock.json",
			`{"dependencies":{"evilpkg":{"version":"../evilpkg"}}}`, true,
		},
		{
			"package-lock v1 version absolute", "package-lock.json",
			`{"dependencies":{"evilpkg":{"version":"/etc/passwd"}}}`, true,
		},
		{
			"package-lock v1 from file", "package-lock.json",
			`{"dependencies":{"evilpkg":{"from":"file:../../../evilpkg"}}}`, true,
		},
		{
			"package-lock v1 from relative", "package-lock.json",
			`{"dependencies":{"evilpkg":{"from":"../evilpkg"}}}`, true,
		},
		{
			"package-lock package key absolute", "package-lock.json",
			`{"packages":{"/etc":{}}}`, true,
		},
		{
			"package-lock package key traversal", "package-lock.json",
			`{"packages":{"../evilpkg":{}}}`, true,
		},
		{
			"package-lock package key file", "package-lock.json",
			`{"packages":{"file:../evilpkg":{}}}`, true,
		},
		{
			"package-lock nested package key traversal", "package-lock.json",
			`{"dependencies":{"a":{"dependencies":{"../../evil":{"version":"1.0.0"}}}}}`, true,
		},
		{
			"package-lock link non-boolean", "package-lock.json",
			`{"packages":{"node_modules/a":{"link":"true"}}}`, true,
		},
		{
			"package-lock link false safe", "package-lock.json",
			`{"packages":{"node_modules/a":{"link":false}}}`, false,
		},
		{
			"package-lock v1 version and from safe", "package-lock.json",
			`{"dependencies":{"a":{"version":"1.0.0","from":"a@1.0.0","resolved":` +
				`"https://registry.npmjs.org/a/-/a-1.0.0.tgz"}}}`, false,
		},
		{
			"package-lock resolved file", "package-lock.json",
			`{"packages":{"node_modules/a":{"resolved":"file:../evil"}}}`, true,
		},
		{
			"package-lock resolved relative", "package-lock.json",
			`{"packages":{"node_modules/a":{"resolved":"../evil.tgz"}}}`, true,
		},
		{
			"package-lock link", "package-lock.json",
			`{"packages":{"node_modules/a":{"link":true}}}`, true,
		},
		{
			"package-lock custom registry", "package-lock.json",
			`{"packages":{"node_modules/a":{"resolved":"https://evil.example/a.tgz"}}}`, true,
		},
		{"package-lock malformed", "package-lock.json", `{"packages":`, true},
		{
			"requirements safe", "requirements.txt",
			"example==1.0.0 --hash=sha256:0123456789abcdef\nother>=2.0\n", false,
		},
		{
			"requirements index url", "requirements.txt",
			"--index-url https://evil.example/simple\n", true,
		},
		{
			"requirements extra index url", "requirements.txt",
			"--extra-index-url file:///tmp/simple\n", true,
		},
		{
			"requirements find links", "requirements.txt",
			"--find-links /tmp/wheels\n", true,
		},
		{
			"requirements escaped requirement", "requirements.txt",
			"-r ../base.txt\n", true,
		},
		{
			"requirements escaped constraint", "requirements.txt",
			"-c /etc/passwd\n", true,
		},
		{
			"requirements vcs url", "requirements.txt",
			"pkg @ git+https://evil.example/p.git\n", true,
		},
		{
			"requirements direct url", "requirements.txt",
			"pkg @ https://evil.example/pkg.whl\n", true,
		},
		{
			"requirements file url", "requirements.txt",
			"pkg @ file:///tmp/pkg.whl\n", true,
		},
		{
			"requirements editable local", "requirements.txt",
			"-e ../local\n", true,
		},
		{
			"requirements local path", "requirements.txt",
			"./local-pkg\n", true,
		},
		{"unknown path", "README.md", "replace example.com/a => ../local\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckManifestEscape(tc.path, tc.content)
			if tc.wantErr {
				assertRunCommandReason(t, err, RunCommandReasonManifestEscapeRefused)
				return
			}
			if err != nil {
				t.Errorf("CheckManifestEscape(%q) = %v, want nil", tc.path, err)
			}
		})
	}
}

func TestCheckProtectedPaths(t *testing.T) {
	t.Parallel()

	base := []string{
		"pkg/a_test.go",
		"pkg/a.spec.ts",
		"pkg/a.test.ts",
		"testdata/golden.txt",
		"Makefile",
		"go.mod",
		"go.sum",
		"go.work",
		"go.work.sum",
		".golangci.yml",
		".github/workflows/ci.yml",
		"package.json",
		"package-lock.json",
		"pyproject.toml",
		"src/main.go",
	}
	change := func(path string) []TreeChange {
		return []TreeChange{{Path: path, Op: TreeChangeModify}}
	}
	create := func(path string) []TreeChange {
		return []TreeChange{{Path: path, Op: TreeChangeCreate}}
	}
	remove := func(path string) []TreeChange {
		return []TreeChange{{Path: path, Op: TreeChangeDelete}}
	}
	longSegments := make([]string, 6)
	for index := range longSegments {
		longSegments[index] = strings.Repeat("a", 200)
	}
	longBase := "pkg/" + strings.Join(longSegments, "/")
	longProtected := longBase + "/go.mod"
	longNonProtected := longBase + "/main.go"
	cases := []struct {
		name     string
		changes  []TreeChange
		approved []string
		wantErr  bool
	}{
		{"base go test modify", change("pkg/a_test.go"), nil, true},
		{"base go test delete", remove("pkg/a_test.go"), nil, true},
		{"base go test approved", change("pkg/a_test.go"), []string{"pkg/a_test.go"}, false},
		{"base spec modify", change("pkg/a.spec.ts"), nil, true},
		{"base test modify", change("pkg/a.test.ts"), nil, true},
		{"base testdata modify", change("testdata/golden.txt"), nil, true},
		{"new go test create", create("pkg/new_test.go"), nil, false},
		{"new testdata create", create("testdata/new.txt"), nil, false},
		{"new workflow create", create(".github/workflows/evil.yml"), nil, true},
		{"new package json create", create("package.json"), nil, true},
		{"new package json approved", create("package.json"), []string{"package.json"}, false},
		{"makefile modify", change("Makefile"), nil, true},
		{"go mod modify", change("go.mod"), nil, true},
		{"go sum modify", change("go.sum"), nil, true},
		{"go work modify", change("go.work"), nil, true},
		{"go work create", create("go.work"), nil, true},
		{"go work sum modify", change("go.work.sum"), nil, true},
		{"go work approved", change("go.work"), []string{"go.work"}, false},
		{"noncanonical dot test path", change("./pkg/a_test.go"), nil, true},
		{"noncanonical double slash test path", change("pkg//a_test.go"), nil, true},
		{"noncanonical dot segment test path", change("pkg/./a_test.go"), nil, true},
		{"noncanonical traversal test path", change("pkg/../pkg/a_test.go"), nil, true},
		{"noncanonical backslash test path", change(`pkg\a_test.go`), nil, true},
		{"noncanonical approved test path", change("./pkg/a_test.go"), []string{"./pkg/a_test.go"}, true},
		{"noncanonical non-protected path", change("./src/main.go"), nil, true},
		{"golangci modify", change(".golangci.yml"), nil, true},
		{"workflow modify", change(".github/workflows/ci.yml"), nil, true},
		{"package lock modify", change("package-lock.json"), nil, true},
		{"pyproject modify", change("pyproject.toml"), nil, true},
		{"nested package json modify", change("api/package.json"), nil, true},
		{"config approved", change("go.mod"), []string{"go.mod"}, false},
		{"non-protected modify", change("src/main.go"), nil, false},
		{"long protected config create", create(longProtected), nil, true},
		{"long non-protected create", create(longNonProtected), nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckProtectedPaths(base, tc.changes, tc.approved)
			if tc.wantErr {
				assertRunCommandReason(t, err, RunCommandReasonProtectedPathTampered)
				return
			}
			if err != nil {
				t.Errorf("CheckProtectedPaths(%+v) = %v, want nil", tc.changes, err)
			}
		})
	}
}

func runCommandToolParams(command, argsJSON, cwdJSON string) ToolParams {
	params := ToolParams{testToolParam("command", command)}
	if argsJSON != "" {
		params = append(params, testToolParam("args", argsJSON))
	}
	if cwdJSON != "" {
		params = append(params, testToolParam("cwd", cwdJSON))
	}
	return params
}

func TestCommandPolicyValidateCallChecksCwd(t *testing.T) {
	t.Parallel()

	policy := CommandPolicy{}
	safe := []struct {
		name   string
		params ToolParams
	}{
		{"no cwd", runCommandToolParams(`"go"`, `["test","./..."]`, "")},
		{"empty cwd", runCommandToolParams(`"go"`, `["test","./..."]`, `""`)},
		{"subdirectory cwd", runCommandToolParams(`"go"`, `["test","./..."]`, `"pkg/sub"`)},
	}
	for _, tc := range safe {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRunCommandReason(t, policy.ValidateCall(tc.params), "")
		})
	}
	refused := []struct {
		name   string
		params ToolParams
	}{
		{"parent traversal cwd", runCommandToolParams(`"go"`, `["test"]`, `"../outside"`)},
		{"absolute cwd", runCommandToolParams(`"go"`, `["test"]`, `"/etc"`)},
		{"dot segment cwd", runCommandToolParams(`"go"`, `["test"]`, `"./sub"`)},
		{"double slash cwd", runCommandToolParams(`"go"`, `["test"]`, `"a//b"`)},
		{"nested traversal cwd", runCommandToolParams(`"go"`, `["test"]`, `"a/../b"`)},
		{"backslash cwd", runCommandToolParams(`"go"`, `["test"]`, `"dir\\sub"`)},
		{"numeric cwd", runCommandToolParams(`"go"`, `["test"]`, `42`)},
		{"missing command", runCommandToolParams("", `["test"]`, "")},
		{"non-array args", runCommandToolParams(`"go"`, `"test"`, "")},
		{"disallowed program", runCommandToolParams(`"git"`, `["status"]`, `"sub"`)},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRunCommandReason(t, policy.ValidateCall(tc.params), RunCommandReasonProgramNotAllowed)
		})
	}
}

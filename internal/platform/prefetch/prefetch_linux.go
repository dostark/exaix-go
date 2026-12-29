//go:build linux

package prefetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/trustedbin"
)

const (
	projectDirName   = "project"
	goDirName        = "go"
	npmDirName       = "npm"
	pythonDirName    = "python"
	manifestSizeCap  = 1 << 20
	prefetchDirMode  = 0o755
	prefetchFileMode = 0o600
	goManifestName   = "go.mod"
	goSumName        = "go.sum"
	npmManifestName  = "package.json"
	npmLockName      = "package-lock.json"
	npmConfigName    = ".npmrc"
	pythonManifest   = "requirements.txt"
	pyprojectName    = "pyproject.toml"
	goWorkName       = "go.work"
	npmUserConfig    = "userconfig"
	npmGlobalConfig  = "globalconfig"
	pipConfigName    = "pip.conf"
	envHomeKey       = "HOME"
	envTmpDirKey     = "TMPDIR"
	envXDGCacheKey   = "XDG_CACHE_HOME"
	envXDGConfigKey  = "XDG_CONFIG_HOME"
	envXDGDataKey    = "XDG_DATA_HOME"
	cacheDirName     = "cache"
	dataDirName      = "data"
	configDirName    = "config"
	tmpDirName       = "tmp"
	homeDirName      = "home"
)

type manifestCopy struct {
	name     string
	required bool
}

type toolchainPlan struct {
	binaryName string
	args       []string
	env        []oci.ProcessEnvironment
}

func dependencyDir(toolchain l0.Toolchain) string {
	switch toolchain {
	case l0.ToolchainGo:
		return goDirName
	case l0.ToolchainNode:
		return npmDirName
	case l0.ToolchainPython:
		return pythonDirName
	default:
		return ""
	}
}

// Prefetch runs one host toolchain fetch with lifecycle scripts disabled and writes only inside DepsDir.
func (a *Adapter) Prefetch(ctx context.Context, req Request) (Result, error) {
	origin, originOK := l0.DependencyRegistryOrigin(req.Toolchain)
	if !originOK || !req.Registry.Valid() || req.Registry.Origin() != origin {
		return Result{}, ErrRegistryBinding
	}
	ecoDir := dependencyDir(req.Toolchain)
	if ecoDir == "" {
		return Result{}, fmt.Errorf("%w: toolchain", ErrFetchFailed)
	}
	if err := validatePrefetchRoot(req.WorkDir); err != nil {
		return Result{}, err
	}
	if err := validatePrefetchRoot(req.DepsDir); err != nil {
		return Result{}, err
	}
	if err := validatePrefetchRoots(req.WorkDir, req.DepsDir); err != nil {
		return Result{}, err
	}
	workRoot, err := os.OpenRoot(req.WorkDir)
	if err != nil {
		return Result{}, ErrRootInvalid
	}
	defer func() { _ = workRoot.Close() }()
	depsRoot, err := os.OpenRoot(req.DepsDir)
	if err != nil {
		return Result{}, ErrRootInvalid
	}
	defer func() { _ = depsRoot.Close() }()
	if manifestErr := checkPrefetchManifests(workRoot); manifestErr != nil {
		return Result{}, manifestErr
	}
	if layoutErr := prepareDepsLayout(workRoot, depsRoot, req.Toolchain, ecoDir); layoutErr != nil {
		return Result{}, layoutErr
	}
	plan, err := buildToolchainPlan(req.Toolchain, req.DepsDir, origin)
	if err != nil {
		return Result{}, err
	}
	binaryPath, ok := trustedbin.Resolve(plan.binaryName, a.trustedDirs)
	if !ok {
		return Result{}, ErrBinaryUnavailable
	}
	return a.runPrefetch(ctx, req, plan, binaryPath)
}

func (a *Adapter) runPrefetch(
	ctx context.Context, req Request, plan toolchainPlan, binaryPath string,
) (Result, error) {
	runner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{plan.binaryName}},
		map[string]string{plan.binaryName: binaryPath},
	)
	if err != nil {
		return Result{}, ErrBinaryUnavailable
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	raw, runErr := runner.Run(ctx, oci.ProcessRequest{
		Executable:     plan.binaryName,
		Args:           plan.args,
		Cwd:            filepath.Join(req.DepsDir, dependencyDir(req.Toolchain), projectDirName),
		Environment:    mergeProcessEnv(a.hostEnv, plan.env),
		MaxOutputBytes: oci.MaxProcessOutputBytes,
		Timeout:        timeout,
	})
	result := Result{Toolchain: req.Toolchain, ExitCode: raw.ExitCode, Output: raw.Stdout + raw.Stderr}
	if runErr != nil {
		return result, fmt.Errorf("%w: %w", ErrFetchFailed, runErr)
	}
	if raw.ExitCode != 0 {
		return result, fmt.Errorf("%w: exit %d", ErrFetchFailed, raw.ExitCode)
	}
	return result, nil
}

func validatePrefetchRoot(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir ||
		dir == string(filepath.Separator) || strings.ContainsRune(dir, 0) {
		return ErrRootInvalid
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved != dir {
		return ErrRootInvalid
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return ErrRootInvalid
	}
	return nil
}

func validatePrefetchRoots(workDir, depsDir string) error {
	if workDir == depsDir || insidePrefetchRoot(workDir, depsDir) || insidePrefetchRoot(depsDir, workDir) {
		return ErrRootInvalid
	}
	return nil
}

func insidePrefetchRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	return err == nil && filepath.IsLocal(rel) && rel != "."
}

func checkPrefetchManifests(workRoot *os.Root) error {
	for _, name := range []string{
		goManifestName, goWorkName, npmConfigName, pyprojectName,
		npmManifestName, npmLockName, pythonManifest,
	} {
		data, present, err := readOptionalManifest(workRoot, name)
		if err != nil {
			return err
		}
		if !present {
			continue
		}
		if checkErr := l0.CheckManifestEscape(name, string(data)); checkErr != nil {
			return fmt.Errorf("%w: %w", ErrManifestEscape, checkErr)
		}
	}
	return nil
}

func readOptionalManifest(workRoot *os.Root, name string) (data []byte, present bool, err error) {
	info, err := workRoot.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, ErrManifestEscape
	}
	file, err := workRoot.Open(name)
	if err != nil {
		return nil, false, ErrManifestEscape
	}
	defer func() { _ = file.Close() }()
	raw, readErr := io.ReadAll(io.LimitReader(file, manifestSizeCap+1))
	if readErr != nil || len(raw) > manifestSizeCap {
		return nil, false, ErrManifestEscape
	}
	return raw, true, nil
}

func ecosystemDirs(ecoDir string) []string {
	return []string{
		ecoDir + "/" + projectDirName,
		ecoDir + "/" + cacheDirName,
		ecoDir + "/" + configDirName,
		ecoDir + "/" + dataDirName,
		ecoDir + "/" + tmpDirName,
		ecoDir + "/" + homeDirName,
	}
}

func prepareDepsLayout(
	workRoot, depsRoot *os.Root, toolchain l0.Toolchain, ecoDir string,
) error {
	projectRel := ecoDir + "/" + projectDirName
	dirs := ecosystemDirs(ecoDir)
	switch toolchain {
	case l0.ToolchainGo:
		dirs = append(dirs, ecoDir+"/modcache", ecoDir+"/build-cache")
		if err := ensureDepsDirs(depsRoot, dirs...); err != nil {
			return err
		}
		return copyManifests(workRoot, depsRoot, projectRel, []manifestCopy{
			{name: goManifestName, required: true},
			{name: goSumName, required: false},
		})
	case l0.ToolchainNode:
		if err := ensureDepsDirs(depsRoot, dirs...); err != nil {
			return err
		}
		if err := writeDepsFile(depsRoot, ecoDir+"/"+npmUserConfig, nil); err != nil {
			return err
		}
		if err := writeDepsFile(depsRoot, ecoDir+"/"+npmGlobalConfig, nil); err != nil {
			return err
		}
		return copyManifests(workRoot, depsRoot, projectRel, []manifestCopy{
			{name: npmManifestName, required: true},
			{name: npmLockName, required: true},
		})
	case l0.ToolchainPython:
		dirs = append(dirs, ecoDir+"/wheels")
		if err := ensureDepsDirs(depsRoot, dirs...); err != nil {
			return err
		}
		if err := writeDepsFile(depsRoot, ecoDir+"/"+pipConfigName, nil); err != nil {
			return err
		}
		return copyManifests(workRoot, depsRoot, projectRel, []manifestCopy{
			{name: pythonManifest, required: true},
			{name: pyprojectName, required: false},
		})
	default:
		return fmt.Errorf("%w: toolchain", ErrFetchFailed)
	}
}

func ensureDepsDirs(depsRoot *os.Root, rels ...string) error {
	for _, rel := range rels {
		if err := depsRoot.MkdirAll(rel, prefetchDirMode); err != nil {
			return ErrRootInvalid
		}
	}
	return nil
}

func copyManifests(
	workRoot, depsRoot *os.Root, projectRel string, copies []manifestCopy,
) error {
	for _, item := range copies {
		data, present, err := readOptionalManifest(workRoot, item.name)
		if err != nil {
			return err
		}
		if !present {
			if item.required {
				return ErrManifestMissing
			}
			continue
		}
		if checkErr := l0.CheckManifestEscape(item.name, string(data)); checkErr != nil {
			return fmt.Errorf("%w: %w", ErrManifestEscape, checkErr)
		}
		if err := writeDepsFile(depsRoot, projectRel+"/"+item.name, data); err != nil {
			return err
		}
	}
	return nil
}

func writeDepsFile(depsRoot *os.Root, rel string, data []byte) error {
	if err := depsRoot.WriteFile(rel, data, prefetchFileMode); err != nil {
		return ErrRootInvalid
	}
	return nil
}

func buildToolchainPlan(toolchain l0.Toolchain, depsDir, origin string) (toolchainPlan, error) {
	switch toolchain {
	case l0.ToolchainGo:
		return goPrefetchPlan(depsDir, origin), nil
	case l0.ToolchainNode:
		return npmPrefetchPlan(depsDir, origin), nil
	case l0.ToolchainPython:
		return pythonPrefetchPlan(depsDir, origin), nil
	default:
		return toolchainPlan{}, fmt.Errorf("%w: toolchain", ErrFetchFailed)
	}
}

func containedEnv(ecoDir string) []oci.ProcessEnvironment {
	return []oci.ProcessEnvironment{
		{Key: envHomeKey, Value: filepath.Join(ecoDir, homeDirName)},
		{Key: envTmpDirKey, Value: filepath.Join(ecoDir, tmpDirName)},
		{Key: envXDGCacheKey, Value: filepath.Join(ecoDir, cacheDirName)},
		{Key: envXDGConfigKey, Value: filepath.Join(ecoDir, configDirName)},
		{Key: envXDGDataKey, Value: filepath.Join(ecoDir, dataDirName)},
	}
}

func goPrefetchPlan(depsDir, origin string) toolchainPlan {
	goDir := filepath.Join(depsDir, goDirName)
	env := containedEnv(goDir)
	env = append(env,
		oci.ProcessEnvironment{Key: "GOWORK", Value: "off"},
		oci.ProcessEnvironment{Key: "GOTOOLCHAIN", Value: "local"},
		oci.ProcessEnvironment{Key: "GOENV", Value: "off"},
		oci.ProcessEnvironment{Key: "GOFLAGS", Value: "-mod=readonly"},
		oci.ProcessEnvironment{Key: "GOVCS", Value: "*:off"},
		oci.ProcessEnvironment{Key: "GOPROXY", Value: origin},
		oci.ProcessEnvironment{Key: "GOSUMDB", Value: "off"},
		oci.ProcessEnvironment{Key: "GOPATH", Value: goDir},
		oci.ProcessEnvironment{Key: "GOMODCACHE", Value: filepath.Join(goDir, "modcache")},
		oci.ProcessEnvironment{Key: "GOCACHE", Value: filepath.Join(goDir, "build-cache")},
		oci.ProcessEnvironment{Key: "GOTMPDIR", Value: filepath.Join(goDir, tmpDirName)},
	)
	return toolchainPlan{binaryName: "go", args: []string{"mod", "download"}, env: env}
}

func npmPrefetchPlan(depsDir, origin string) toolchainPlan {
	npmDir := filepath.Join(depsDir, npmDirName)
	cacheDir := filepath.Join(npmDir, cacheDirName)
	userConfig := filepath.Join(npmDir, npmUserConfig)
	globalConfig := filepath.Join(npmDir, npmGlobalConfig)
	env := containedEnv(npmDir)
	env = append(env,
		oci.ProcessEnvironment{Key: "npm_config_ignore_scripts", Value: "true"},
		oci.ProcessEnvironment{Key: "npm_config_registry", Value: origin},
		oci.ProcessEnvironment{Key: "npm_config_cache", Value: cacheDir},
		oci.ProcessEnvironment{Key: "npm_config_userconfig", Value: userConfig},
		oci.ProcessEnvironment{Key: "npm_config_globalconfig", Value: globalConfig},
	)
	return toolchainPlan{
		binaryName: "npm",
		args: []string{
			"ci", "--ignore-scripts", "--no-audit", "--no-fund",
			"--registry", origin,
			"--cache", cacheDir,
			"--userconfig", userConfig,
			"--globalconfig", globalConfig,
		},
		env: env,
	}
}

func pythonPrefetchPlan(depsDir, origin string) toolchainPlan {
	pythonDir := filepath.Join(depsDir, pythonDirName)
	cacheDir := filepath.Join(pythonDir, cacheDirName)
	wheelsDir := filepath.Join(pythonDir, "wheels")
	configFile := filepath.Join(pythonDir, pipConfigName)
	env := containedEnv(pythonDir)
	env = append(env,
		oci.ProcessEnvironment{Key: "PIP_CACHE_DIR", Value: cacheDir},
		oci.ProcessEnvironment{Key: "PIP_CONFIG_FILE", Value: configFile},
		oci.ProcessEnvironment{Key: "PIP_DISABLE_PIP_VERSION_CHECK", Value: "1"},
		oci.ProcessEnvironment{Key: "PIP_NO_INPUT", Value: "1"},
	)
	return toolchainPlan{
		binaryName: "pip",
		args: []string{
			"download", "--require-hashes", "--only-binary=:all:",
			"--dest", wheelsDir,
			"--cache-dir", cacheDir,
			"--index-url", origin,
			"-r", pythonManifest,
		},
		env: env,
	}
}

func mergeProcessEnv(base, overrides []oci.ProcessEnvironment) []oci.ProcessEnvironment {
	overridden := make(map[string]struct{}, len(overrides))
	for _, entry := range overrides {
		overridden[entry.Key] = struct{}{}
	}
	merged := make([]oci.ProcessEnvironment, 0, len(base)+len(overrides))
	for _, entry := range base {
		if _, replace := overridden[entry.Key]; !replace {
			merged = append(merged, entry)
		}
	}
	return append(merged, overrides...)
}

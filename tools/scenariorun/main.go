package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/dostark/exaix-go/internal/attempt"
)

// Exit codes and output formats.
const (
	exitFailure  = 1
	exitUsage    = 2
	formatText   = "text"
	formatJSON   = "json"
	catalogDir   = "scenarios"
	mockProvider = "mock"
	runRecord    = "scenario.run.summary"
	exportRecord = "scenario.export.rejected"
	usageText    = "usage: scenariorun --bin <path> --scenarios-dir <path> [--profile <ci-smoke|all>] " +
		"[--pack <name>] [--scenario <id>] [--output <dir>] [--work-dir <dir>] [--oci-image <ref@sha256:...>] " +
		"[--export-manifest <path>] [--fail-on-unavailable] [-o <text|json>]"
)

// ReasonExportMismatch marks every case of an export that failed verification.
const ReasonExportMismatch = "export_mismatch"

var errUsage = errors.New(usageText)

// options holds the parsed command line.
type options struct {
	bin, scenariosDir, profile, pack, scenario string
	output, workDir, ociImage, exportManifest  string
	format                                     string
	failOnUnavailable                          bool
}

// catalogScenario is one decoded scenario of the catalog with its selection entry.
type catalogScenario struct {
	entry    CatalogEntry
	scenario ScenarioFile
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Environ())
	stop()
	os.Exit(code)
}

// run executes the command and returns its exit code: 0 when no scenario failed, 1 on a fail, an
// infrastructure_failure, a refused unavailable or an interruption, and 2 on a usage or catalog error.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, environ []string) int {
	opts, err := parseOptions(args, stderr)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	manifests, err := runSelection(ctx, opts, environ, logger)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitUsage
	}
	summary := Summarize(manifests)
	logger.Info(runRecord, string(VerdictPass), summary.Counts[VerdictPass],
		string(VerdictFail), summary.Counts[VerdictFail],
		string(VerdictUnavailable), summary.Counts[VerdictUnavailable],
		string(VerdictInfrastructureFailure), summary.Counts[VerdictInfrastructureFailure])
	if err := printSummary(stdout, opts.format, summary); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitFailure
	}
	if err := publish(opts.output, manifests); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return exitFailure
	}
	return exitCode(summary, opts.failOnUnavailable, ctx.Err() != nil)
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("scenariorun", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.bin, "bin", "", "path to the exaix program; exactl must sit beside it")
	flags.StringVar(&opts.scenariosDir, "scenarios-dir", "", "scenario pack with scenarios/, fixtures and Blueprints/")
	flags.StringVar(&opts.profile, "profile", ProfileSmoke, "catalog profile: ci-smoke or all")
	flags.StringVar(&opts.pack, "pack", "", "run only scenarios of this pack")
	flags.StringVar(&opts.scenario, "scenario", "", "run only the scenario with this ID")
	flags.StringVar(&opts.output, "output", "", "directory for run_manifest.json files and summary.json")
	flags.StringVar(&opts.workDir, "work-dir", os.TempDir(), "directory for the disposable sandboxes")
	flags.StringVar(&opts.ociImage, "oci-image", "", "planning image <ref>@sha256:<64 hex>")
	flags.StringVar(&opts.exportManifest, "export-manifest", "", "verify the pack against this export manifest first")
	flags.BoolVar(&opts.failOnUnavailable, "fail-on-unavailable", false, "exit 1 when a scenario is unavailable")
	flags.StringVar(&opts.format, "o", formatText, "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return options{}, errUsage
	}
	switch {
	case flags.NArg() > 0, opts.bin == "", opts.scenariosDir == "":
		return options{}, errUsage
	case opts.profile != ProfileSmoke && opts.profile != ProfileAll:
		return options{}, fmt.Errorf("unknown profile %q: %w", opts.profile, errUsage)
	case opts.format != formatText && opts.format != formatJSON:
		return options{}, fmt.Errorf("unknown output format %q: %w", opts.format, errUsage)
	case !holdsExecutable(filepath.Dir(opts.bin), controllerProgramName):
		return options{}, fmt.Errorf("%w: %s", ErrExactlMissing, opts.bin)
	}
	if opts.ociImage != "" {
		if err := attempt.ValidateImageDigest(opts.ociImage); err != nil {
			return options{}, fmt.Errorf("--oci-image: %w", err)
		}
	}
	return opts, nil
}

// runSelection verifies the export when a manifest is named, then runs the selected scenarios in order.
// An error is a usage or catalog error.
func runSelection(ctx context.Context, opts options, environ []string, logger *slog.Logger) ([]RunManifest, error) {
	if opts.exportManifest != "" {
		mismatch, rejected, err := checkExport(opts, logger)
		if err != nil || rejected {
			return mismatch, err
		}
	}
	selected, err := selectScenarios(opts)
	if err != nil {
		return nil, err
	}
	cfg := RunConfig{
		Bin: opts.bin, ExportDir: opts.scenariosDir, WorkDir: opts.workDir, PlanningImage: opts.ociImage,
		BaseEnv: environ, Logger: logger,
	}
	env := environMap(environ)
	manifests := make([]RunManifest, 0, len(selected))
	for _, item := range selected {
		select {
		case <-ctx.Done():
			return manifests, nil
		default:
		}
		cell, active := selectCell(item.scenario, env)
		if !active {
			manifests = append(manifests, noActiveCell(item.scenario))
			continue
		}
		manifest, err := RunScenario(ctx, cfg, item.scenario, cell)
		if err != nil {
			return nil, err
		}
		manifests = append(manifests, manifest)
	}
	return manifests, nil
}

// checkExport verifies the pack against the named export manifest. A mismatch is not an error: it
// logs the rejection record and returns one infrastructure_failure manifest per case. A --scenario that
// names no exported case is a usage error, so a rejected export never reports zero results.
func checkExport(opts options, logger *slog.Logger) (mismatch []RunManifest, rejected bool, err error) {
	manifest, err := ReadExportManifest(opts.exportManifest)
	if err != nil {
		return nil, false, err
	}
	verifyErr := VerifyExport(opts.scenariosDir, manifest)
	if verifyErr == nil {
		return nil, false, nil
	}
	logger.Error(exportRecord, logReason, ReasonExportMismatch, "cause", verifyErr.Error())
	mismatch = mismatchManifests(manifest, opts.scenario)
	if len(mismatch) == 0 {
		return nil, true, fmt.Errorf("scenario %q is not in the export: %w", opts.scenario, errUsage)
	}
	return mismatch, true, nil
}

// mismatchManifests reports every case of a failed export as infrastructure_failure; no scenario runs.
func mismatchManifests(manifest ExportManifest, only string) []RunManifest {
	manifests := make([]RunManifest, 0, len(manifest.Cases))
	for _, exported := range manifest.Cases {
		if only != "" && exported.ID != only {
			continue
		}
		manifests = append(manifests, RunManifest{
			SchemaVersion: ManifestSchemaVersion, ScenarioID: exported.ID, Verdict: VerdictInfrastructureFailure,
			Reason: ReasonExportMismatch, Steps: []StepResult{},
		})
	}
	return manifests
}

// noActiveCell reports a matrix scenario whose cells all lack a program, an opt-in or a key.
func noActiveCell(scenario ScenarioFile) RunManifest {
	return RunManifest{
		SchemaVersion: ManifestSchemaVersion, ScenarioID: scenario.ID, Verdict: VerdictUnavailable,
		Reason: ReasonCredentialMissing, Steps: []StepResult{},
	}
}

// selectScenarios decodes the catalog and returns the scenarios that the profile, pack and ID select.
func selectScenarios(opts options) ([]catalogScenario, error) {
	catalog, err := loadCatalog(opts.scenariosDir)
	if err != nil {
		return nil, err
	}
	entries := make([]CatalogEntry, 0, len(catalog))
	for _, item := range catalog {
		entries = append(entries, item.entry)
	}
	var selected []catalogScenario
	for _, id := range SelectCatalog(entries, opts.profile, EditionSolo) {
		item := catalog[id]
		if (opts.pack == "" || item.entry.Pack == opts.pack) && (opts.scenario == "" || id == opts.scenario) {
			selected = append(selected, item)
		}
	}
	if opts.scenario != "" && len(selected) == 0 {
		return nil, fmt.Errorf("scenario %q is not in the %s selection: %w", opts.scenario, opts.profile, errUsage)
	}
	return selected, nil
}

// loadCatalog decodes every YAML file under <dir>/scenarios. A malformed file or a duplicate ID is an error.
func loadCatalog(dir string) (map[string]catalogScenario, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	catalog := map[string]catalogScenario{}
	err = fs.WalkDir(root.FS(), catalogDir, func(name string, entry fs.DirEntry, walkErr error) error {
		switch {
		case walkErr != nil:
			return walkErr
		case entry.IsDir() || !isScenarioFile(name):
			return nil
		case !entry.Type().IsRegular():
			return fmt.Errorf("%s is not a regular file", name)
		}
		scenario, decodeErr := decodeCatalogFile(root, name)
		if decodeErr != nil {
			return fmt.Errorf("%s: %w", name, decodeErr)
		}
		if _, duplicate := catalog[scenario.ID]; duplicate {
			return fmt.Errorf("%s: scenario ID %q appears twice", name, scenario.ID)
		}
		catalog[scenario.ID] = catalogScenario{scenario: scenario, entry: CatalogEntry{
			ID: scenario.ID, ScenarioPath: name, Pack: scenario.Pack, Tags: scenario.Tags,
			ModeSupport: scenario.ModeSupport, Edition: scenario.Edition,
		}}
		return nil
	})
	return catalog, err
}

func isScenarioFile(name string) bool {
	extension := path.Ext(name)
	return extension == ".yaml" || extension == ".yml"
}

func decodeCatalogFile(root *os.Root, name string) (ScenarioFile, error) {
	file, err := root.Open(name)
	if err != nil {
		return ScenarioFile{}, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, MaxScenarioYAMLBytes+1))
	if err != nil {
		return ScenarioFile{}, err
	}
	return DecodeScenario(raw)
}

// selectCell picks the exactl mock cell when it is active, else the first active cell. A scenario without a
// matrix runs in the zero cell. No active cell returns false.
func selectCell(scenario ScenarioFile, env map[string]string) (MatrixCell, bool) {
	if scenario.Matrix == nil {
		return MatrixCell{}, true
	}
	active := ActiveCells(scenario, env, onPath)
	if len(active) == 0 {
		return MatrixCell{}, false
	}
	for _, index := range active {
		if cell := scenario.Matrix.Cells[index]; cell.Tool == StepExactl && cell.Provider == mockProvider {
			return cell, true
		}
	}
	return scenario.Matrix.Cells[active[0]], true
}

func onPath(program string) bool {
	if program == "" {
		return true
	}
	_, err := exec.LookPath(program)
	return err == nil
}

func environMap(environ []string) map[string]string {
	env := make(map[string]string, len(environ))
	for _, entry := range environ {
		if key, value, found := strings.Cut(entry, "="); found {
			env[key] = value
		}
	}
	return env
}

func printSummary(stdout io.Writer, format string, summary RunSummary) error {
	if format == formatJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(summary)
	}
	for _, entry := range summary.Scenarios {
		line := strings.Join(slices.DeleteFunc([]string{
			string(entry.Verdict), entry.ScenarioID, entry.Reason, entry.FailedStep, entry.CellID,
		}, func(field string) bool { return field == "" }), " ")
		if _, err := fmt.Fprintln(stdout, line); err != nil {
			return err
		}
	}
	counts := make([]string, 0, len(summary.Counts))
	for _, verdict := range verdictOrder() {
		counts = append(counts, fmt.Sprintf("%s=%d", verdict, summary.Counts[verdict]))
	}
	_, err := fmt.Fprintln(stdout, "summary "+strings.Join(counts, " "))
	return err
}

func verdictOrder() []Verdict {
	return []Verdict{VerdictPass, VerdictFail, VerdictUnavailable, VerdictInfrastructureFailure}
}

// publish writes every manifest and the summary under output. An empty output publishes nothing.
func publish(output string, manifests []RunManifest) error {
	if output == "" {
		return nil
	}
	for _, manifest := range manifests {
		if err := WriteManifest(output, manifest); err != nil {
			return err
		}
	}
	return WriteSummary(output, manifests)
}

func exitCode(summary RunSummary, failOnUnavailable, interrupted bool) int {
	failed := summary.Counts[VerdictFail] + summary.Counts[VerdictInfrastructureFailure]
	if failOnUnavailable {
		failed += summary.Counts[VerdictUnavailable]
	}
	if failed > 0 || interrupted {
		return exitFailure
	}
	return 0
}

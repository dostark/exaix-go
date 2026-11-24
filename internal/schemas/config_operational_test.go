package schemas

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestDecodeConfigKeepsOperationalValues(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "config", "exa.config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var authored map[string]any
	if err := toml.Unmarshal(raw, &authored); err != nil {
		t.Fatal(err)
	}
	withWatcher := mustDecodeConfig(t, raw)
	assertOperationalValues(t, operationalProjection(withWatcher)["watcher"], authored["watcher"])

	omitted := mustDecodeConfig(t, []byte("[system]"))
	emptyTables := []byte("[system]\n[database]\n[watcher]\n[git]\n[ui]\n[cost_tracking]\n[health]")
	explicitEmpty := mustDecodeConfig(t, emptyTables)
	want := readOperationalReference(t).Defaults
	assertOperationalValues(t, operationalProjection(omitted), want)
	assertOperationalValues(t, operationalProjection(explicitEmpty), want)
}

type operationalReference struct {
	Defaults map[string]any            `json:"defaults"`
	Fixtures map[string]map[string]any `json:"fixtures"`
}

func readOperationalReference(t *testing.T) operationalReference {
	t.Helper()
	// Operational and root projections of the TypeScript ConfigSchema at a956e0c8.
	raw, err := os.ReadFile(filepath.Join("testdata", "config", "operational-reference.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reference operationalReference
	if err := json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	return reference
}

func FuzzDecodeConfigPreservesOperationalOverrides(f *testing.F) {
	f.Add(uint16(0), uint16(0))
	f.Add(uint16(1), uint16(1))
	f.Add(uint16(99), uint16(2))
	f.Add(uint16(65535), uint16(4))
	f.Fuzz(func(t *testing.T, seed, collections uint16) {
		authored := generatedOperationalSettings(seed, collections)
		cfg := decodeAuthoredOperationalValues(t, authored)
		assertOperationalValues(t, operationalProjection(cfg), authored)

		// A nested override changes only the explicitly supplied members.
		partial := mustDecodeConfig(t, []byte("[system]"))
		partial.Database.SQLite.ForeignKeys = !partial.Database.SQLite.ForeignKeys
		partial.Git.Operations.MaxRetries = 1 + float64(seed%10)
		cfg = decodeAuthoredOperationalValues(t, map[string]any{
			"database": map[string]any{"sqlite": map[string]any{"foreign_keys": partial.Database.SQLite.ForeignKeys}},
			"git":      map[string]any{"operations": map[string]any{"max_retries": partial.Git.Operations.MaxRetries}},
		})
		assertOperationalValues(t, operationalProjection(cfg), operationalProjection(partial))
	})
}

func generatedOperationalSettings(seed, collections uint16) map[string]any {
	delta := float64(seed % 100)
	enabled := seed%2 == 0
	label := fmt.Sprintf("sample-%d", seed)
	journalModes := []string{"WAL", "delete", "truncate", "persist", "memory", "off"}
	prefixes := make([]string, 0, collections%4)
	rates := map[string]float64{}
	for i := range collections % 4 {
		key := fmt.Sprintf("%s-%d", label, i)
		prefixes = append(prefixes, key+"/")
		rates[key] = float64((seed+i)%100) / 100
	}
	return map[string]any{
		"database": map[string]any{
			"batch_flush_ms": 10 + delta/2, "batch_max_size": 1 + delta,
			"path": label + ".sqlite", "failure_threshold": 3 + delta,
			"reset_timeout_ms": 100 + delta, "half_open_success_threshold": 1 + delta/2,
			"sqlite": map[string]any{
				"journal_mode": journalModes[int(seed)%len(journalModes)],
				"foreign_keys": enabled, "busy_timeout_ms": delta,
			},
		},
		"watcher": map[string]any{"debounce_ms": 50 + delta/2, "stability_check": !enabled},
		"git": map[string]any{
			"branch_prefix_pattern": "^" + label + "/", "allowed_prefixes": prefixes,
			"operations": map[string]any{
				"status_timeout_ms": 1000 + delta, "ls_files_timeout_ms": 2000 + delta,
				"checkout_timeout_ms": 3000 + delta, "clean_timeout_ms": 4000 + delta,
				"log_timeout_ms": 5000 + delta, "diff_timeout_ms": 6000 + delta,
				"command_timeout_ms": 7000 + delta, "max_retries": 1 + float64(seed%10),
				"retry_backoff_base_ms": 100 + delta, "branch_name_collision_max_retries": 1 + float64((seed/10)%10),
				"trace_id_short_length": 4 + float64(seed%13), "branch_suffix_length": 4 + float64((seed/13)%13),
			},
		},
		"ui": map[string]any{"prompt_preview_length": 10 + delta/2, "prompt_preview_extended": 50 + delta},
		"cost_tracking": map[string]any{
			"batch_delay_ms": 100 + delta, "max_batch_size": 1 + delta,
			"rates": rates,
		},
		"health": map[string]any{
			"check_timeout_ms": 1000 + delta, "cache_ttl_ms": 1100 + delta,
			"poll_interval_ms": 1200 + int(seed), "memory_warn_percent": 1 + delta/2,
			"memory_critical_percent": 40 + delta/2,
		},
	}
}

func decodeAuthoredOperationalValues(t *testing.T, sections map[string]any) Config {
	t.Helper()
	raw, err := toml.Marshal(sections)
	if err != nil {
		t.Fatal(err)
	}
	return mustDecodeConfig(t, append(raw, "\n[system]\n"...))
}

func operationalProjection(cfg Config) map[string]any {
	db := cfg.Database
	database := map[string]any{
		"batch_flush_ms": db.BatchFlushMs, "batch_max_size": db.BatchMaxSize,
		"failure_threshold": db.FailureThreshold, "reset_timeout_ms": db.ResetTimeoutMs,
		"half_open_success_threshold": db.HalfOpenSuccessThreshold,
		"sqlite": map[string]any{
			"journal_mode": db.SQLite.JournalMode, "foreign_keys": db.SQLite.ForeignKeys,
			"busy_timeout_ms": db.SQLite.BusyTimeoutMs,
		},
	}
	if db.Path.IsSet() {
		database["path"] = db.Path.Value
	}
	ops := cfg.Git.Operations
	return map[string]any{
		"database": database,
		"watcher": map[string]any{
			"debounce_ms": cfg.Watcher.DebounceMs, "stability_check": cfg.Watcher.StabilityCheck,
		},
		"git": map[string]any{
			"branch_prefix_pattern": cfg.Git.BranchPrefixPattern, "allowed_prefixes": cfg.Git.AllowedPrefixes,
			"operations": map[string]any{
				"status_timeout_ms": ops.StatusTimeoutMs, "ls_files_timeout_ms": ops.LsFilesTimeoutMs,
				"checkout_timeout_ms": ops.CheckoutTimeoutMs, "clean_timeout_ms": ops.CleanTimeoutMs,
				"log_timeout_ms": ops.LogTimeoutMs, "diff_timeout_ms": ops.DiffTimeoutMs,
				"command_timeout_ms": ops.CommandTimeoutMs, "max_retries": ops.MaxRetries,
				"retry_backoff_base_ms":             ops.RetryBackoffBaseMs,
				"branch_name_collision_max_retries": ops.BranchNameCollisionMaxRetries,
				"trace_id_short_length":             ops.TraceIDShortLength,
				"branch_suffix_length":              ops.BranchSuffixLength,
			},
		},
		"ui": map[string]any{
			"prompt_preview_length":   cfg.UI.PromptPreviewLength,
			"prompt_preview_extended": cfg.UI.PromptPreviewExtended,
		},
		"cost_tracking": map[string]any{
			"batch_delay_ms": cfg.CostTracking.BatchDelayMs, "max_batch_size": cfg.CostTracking.MaxBatchSize,
			"rates": cfg.CostTracking.Rates,
		},
		"health": map[string]any{
			"check_timeout_ms": cfg.Health.CheckTimeoutMs, "cache_ttl_ms": cfg.Health.CacheTTLms,
			"poll_interval_ms": cfg.Health.PollIntervalMs, "memory_warn_percent": cfg.Health.MemoryWarnPercent,
			"memory_critical_percent": cfg.Health.MemoryCriticalPercent,
		},
	}
}

func assertOperationalValues(t *testing.T, got, want any) {
	t.Helper()
	gotJSON := operationalJSON(t, got)
	wantJSON := operationalJSON(t, want)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("decoded operational values differ from expected values\ngot:  %s\nwant: %s", gotJSON, wantJSON)
	}
}

func operationalJSON(t *testing.T, data any) []byte {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDecodeConfigRejectsInvalidOperationalValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		key   string
		input string
		code  IssueCode
	}{
		{"database", "database = false", IssueInvalidType},
		{"database.path", "[database]\npath = 42", IssueInvalidType},
		{"database.batch_flush_ms", "[database]\nbatch_flush_ms = 9", IssueTooSmall},
		{"database.batch_max_size", "[database]\nbatch_max_size = 1001", IssueTooBig},
		{"database.failure_threshold", "[database]\nfailure_threshold = false", IssueInvalidType},
		{"database.sqlite", "[database]\nsqlite = []", IssueInvalidType},
		{"database.sqlite.journal_mode", "[database.sqlite]\njournal_mode = 'unknown'", IssueInvalidValue},
		{"database.sqlite.foreign_keys", "[database.sqlite]\nforeign_keys = 'true'", IssueInvalidType},
		{"database.sqlite.busy_timeout_ms", "[database.sqlite]\nbusy_timeout_ms = 30001", IssueTooBig},
		{"watcher.debounce_ms", "[watcher]\ndebounce_ms = 49", IssueTooSmall},
		{"watcher.stability_check", "[watcher]\nstability_check = 'true'", IssueInvalidType},
		{"git.branch_prefix_pattern", "[git]\nbranch_prefix_pattern = true", IssueInvalidType},
		{"git.allowed_prefixes[0]", "[git]\nallowed_prefixes = [42]", IssueInvalidType},
		{"git.operations", "[git]\noperations = false", IssueInvalidType},
		{"git.operations.status_timeout_ms", "[git.operations]\nstatus_timeout_ms = 999", IssueTooSmall},
		{"git.operations.max_retries", "[git.operations]\nmax_retries = 11", IssueTooBig},
		{"git.operations.retry_backoff_base_ms", "[git.operations]\nretry_backoff_base_ms = 99", IssueTooSmall},
		{"git.operations.trace_id_short_length", "[git.operations]\ntrace_id_short_length = 3", IssueTooSmall},
		{"git.operations.branch_suffix_length", "[git.operations]\nbranch_suffix_length = 17", IssueTooBig},
		{"ui.prompt_preview_length", "[ui]\nprompt_preview_length = 9", IssueTooSmall},
		{"ui.prompt_preview_extended", "[ui]\nprompt_preview_extended = 1001", IssueTooBig},
		{"cost_tracking.batch_delay_ms", "[cost_tracking]\nbatch_delay_ms = 99", IssueTooSmall},
		{"cost_tracking.max_batch_size", "[cost_tracking]\nmax_batch_size = 0", IssueTooSmall},
		{"cost_tracking.rates", "[cost_tracking]\nrates = []", IssueInvalidType},
		{"cost_tracking.rates.custom", "[cost_tracking.rates]\ncustom = 1.1", IssueTooBig},
		{"health.check_timeout_ms", "[health]\ncheck_timeout_ms = 999", IssueTooSmall},
		{"health.cache_ttl_ms", "[health]\ncache_ttl_ms = 3600001", IssueTooBig},
		{"health.poll_interval_ms", "[health]\npoll_interval_ms = 2.5", IssueInvalidType},
		{"health.memory_critical_percent", "[health]\nmemory_critical_percent = 100", IssueTooBig},
	}
	for _, test := range cases {
		t.Run(test.key, func(t *testing.T) {
			t.Parallel()
			assertValidationIssueAt(t, "config.ConfigSchema", test.input+"\n[system]\n", test.key, test.code)
		})
	}
}

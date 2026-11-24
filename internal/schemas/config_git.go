package schemas

const (
	keyBranchPrefixPattern    = "branch_prefix_pattern"
	keyAllowedPrefixes        = "allowed_prefixes"
	keyStatusTimeoutMs        = "status_timeout_ms"
	keyLsFilesTimeoutMs       = "ls_files_timeout_ms"
	keyCheckoutTimeoutMs      = "checkout_timeout_ms"
	keyCleanTimeoutMs         = "clean_timeout_ms"
	keyLogTimeoutMs           = "log_timeout_ms"
	keyDiffTimeoutMs          = "diff_timeout_ms"
	keyCommandTimeoutMs       = "command_timeout_ms"
	keyGitMaxRetries          = "max_retries"
	keyRetryBackoffBaseMs     = "retry_backoff_base_ms"
	keyBranchCollisionRetries = "branch_name_collision_max_retries"
	keyTraceIDShortLength     = "trace_id_short_length"
	keyBranchSuffixLength     = "branch_suffix_length"

	defaultGitBranchPrefix       = "^(feature|bugfix|hotfix|chore)/"
	defaultGitStatusTimeoutMs    = 10000
	defaultGitLsFilesTimeoutMs   = 15000
	defaultGitCheckoutTimeoutMs  = 30000
	defaultGitCleanTimeoutMs     = 20000
	defaultGitLogTimeoutMs       = 20000
	defaultGitDiffTimeoutMs      = 30000
	defaultGitCommandTimeoutMs   = 60000
	defaultGitMaxRetries         = 3
	defaultGitRetryBackoffBaseMs = 1000
	defaultGitCollisionRetries   = 5
	defaultGitTraceIDLength      = 8
	defaultGitSuffixLength       = 8
	minGitTimeoutMs              = 1000
	maxGitTimeoutMs              = 60000
	minGitRetries                = 1
	maxGitRetries                = 10
	minGitRetryBackoffBaseMs     = 100
	maxGitRetryBackoffBaseMs     = 10000
	minGitBranchComponentLength  = 4
	maxGitBranchComponentLength  = 16
)

// GitConfig holds the [git] branch naming and operation settings.
type GitConfig struct {
	BranchPrefixPattern string
	AllowedPrefixes     []string
	Operations          GitOperationsConfig
}

// GitOperationsConfig holds the [git.operations] timeouts, retries and name lengths.
type GitOperationsConfig struct {
	StatusTimeoutMs               float64
	LsFilesTimeoutMs              float64
	CheckoutTimeoutMs             float64
	CleanTimeoutMs                float64
	LogTimeoutMs                  float64
	DiffTimeoutMs                 float64
	CommandTimeoutMs              float64
	MaxRetries                    float64
	RetryBackoffBaseMs            float64
	BranchNameCollisionMaxRetries float64
	TraceIDShortLength            float64
	BranchSuffixLength            float64
}

func defaultGitConfig() GitConfig {
	return GitConfig{
		BranchPrefixPattern: defaultGitBranchPrefix,
		AllowedPrefixes:     []string{"feature/", "bugfix/", "hotfix/", "chore/"},
		Operations: GitOperationsConfig{
			StatusTimeoutMs: defaultGitStatusTimeoutMs, LsFilesTimeoutMs: defaultGitLsFilesTimeoutMs,
			CheckoutTimeoutMs: defaultGitCheckoutTimeoutMs, CleanTimeoutMs: defaultGitCleanTimeoutMs,
			LogTimeoutMs: defaultGitLogTimeoutMs, DiffTimeoutMs: defaultGitDiffTimeoutMs,
			CommandTimeoutMs: defaultGitCommandTimeoutMs, MaxRetries: defaultGitMaxRetries,
			RetryBackoffBaseMs: defaultGitRetryBackoffBaseMs, BranchNameCollisionMaxRetries: defaultGitCollisionRetries,
			TraceIDShortLength: defaultGitTraceIDLength, BranchSuffixLength: defaultGitSuffixLength,
		},
	}
}

func decodeGitConfig(val Value, out GitConfig, base Path, issues []Issue) (GitConfig, []Issue) {
	known := []string{keyBranchPrefixPattern, keyAllowedPrefixes, keyOperations}
	kept, foundIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.BranchPrefixPattern, issues = optionalStringDefault(
		kept, keyBranchPrefixPattern, out.BranchPrefixPattern, base, issues,
	)
	out.AllowedPrefixes, issues = optionalStringSliceDefault(
		kept, keyAllowedPrefixes, out.AllowedPrefixes, base, issues,
	)
	out.Operations, issues = decodeConfigBlock(
		kept, keyOperations, out.Operations, base, issues, decodeGitOperationsConfig,
	)
	return out, issues
}

func decodeGitOperationsConfig(
	val Value, out GitOperationsConfig, base Path, issues []Issue,
) (GitOperationsConfig, []Issue) {
	timeouts := rangeFloat(minGitTimeoutMs, maxGitTimeoutMs)
	retries := rangeFloat(minGitRetries, maxGitRetries)
	lengths := rangeFloat(minGitBranchComponentLength, maxGitBranchComponentLength)
	backoff := rangeFloat(minGitRetryBackoffBaseMs, maxGitRetryBackoffBaseMs)
	fields := []struct {
		key    string
		target *float64
		bounds floatBounds
	}{
		{keyStatusTimeoutMs, &out.StatusTimeoutMs, timeouts},
		{keyLsFilesTimeoutMs, &out.LsFilesTimeoutMs, timeouts},
		{keyCheckoutTimeoutMs, &out.CheckoutTimeoutMs, timeouts},
		{keyCleanTimeoutMs, &out.CleanTimeoutMs, timeouts},
		{keyLogTimeoutMs, &out.LogTimeoutMs, timeouts},
		{keyDiffTimeoutMs, &out.DiffTimeoutMs, timeouts},
		{keyCommandTimeoutMs, &out.CommandTimeoutMs, timeouts},
		{keyGitMaxRetries, &out.MaxRetries, retries},
		{keyRetryBackoffBaseMs, &out.RetryBackoffBaseMs, backoff},
		{keyBranchCollisionRetries, &out.BranchNameCollisionMaxRetries, retries},
		{keyTraceIDShortLength, &out.TraceIDShortLength, lengths},
		{keyBranchSuffixLength, &out.BranchSuffixLength, lengths},
	}
	if val.Kind != KindMap {
		return out, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	for _, field := range fields {
		*field.target, issues = optionalFloatDefault(val.Fields, field.key, *field.target, field.bounds, base, issues)
	}
	return out, issues
}

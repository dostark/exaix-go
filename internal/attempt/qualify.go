package attempt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	maxImageRefBytes = 255
	digestDelimiter  = "@sha256:"
	uuidLen          = 36
	uuidHyphen1      = 8
	uuidHyphen2      = 13
	uuidHyphen3      = 18
	uuidHyphen4      = 23
	uuidVersionIdx   = 14
	uuidVariantIdx   = 19
	maxCPUsValue     = 64.0
	nofilePartsCount = 2
	totalChecksCount = 7
	minSizeLimitLen  = 2

	fieldAttemptID   = "attempt_id"
	fieldImageDigest = "image_digest"
	fieldQualifyID   = "qualify_id"
	fieldBackend     = "backend"
	fieldCheck       = "check"
	fieldStatus      = "status"
	fieldReason      = "reason"

	catInvalidFormat = "invalid_format"
	catInvalidUUID   = "invalid_uuid"
	catMissing       = "missing"
	catOutOfRange    = "out_of_range"

	benignProbeScript = "printf ok > /tmp/exaix-probe && cat /tmp/exaix-probe && printf '\\n'"
	readonlyScript    = "touch /exaix-ro-probe 2>/dev/null || touch /var/tmp/exaix-ro-probe 2>/dev/null"
	noNetworkScript   = "if command -v bash >/dev/null 2>&1; then bash -c 'exec 3<>/dev/tcp/1.1.1.1/53' 2>/dev/null; " +
		"else wget -q -T 2 -O - http://1.1.1.1 >/dev/null 2>&1; fi"
	noSecretsScript = "if [ -n \"$1\" ] && [ -r \"$1\" ]; then exit 1; fi; " +
		"if [ -n \"$2\" ] && [ -e \"$2\" ]; then exit 2; fi; " +
		"for s in /var/run/docker.sock /run/podman/podman.sock; do if [ -e \"$s\" ]; then exit 3; fi; done; " +
		"if [ -n \"$3\" ] && env | grep -Eq \"^$3=\"; then exit 4; fi; " +
		"if env | grep -Eq '^(EXA_|DOCKER_HOST=|CONTAINER_HOST=|XDG_RUNTIME_DIR=|" +
		"OPENAI_API_KEY=|ANTHROPIC_API_KEY=|GEMINI_API_KEY=|GOOGLE_API_KEY=)'; then exit 4; fi; " +
		"printf 'clean\\n'"
	noPrivEscScript   = "cat /proc/self/status"
	cancelProbeScript = "sleep 60 & printf '%s\\n' '" + CancelProbeReadyLine + "'; wait"
)

// ValidationError reports a rejected qualification input with a stable category.
type ValidationError struct {
	Field    string
	Category string
}

// Error returns the field and category without leaking authored input values.
func (e *ValidationError) Error() string {
	return "invalid attempt input: " + e.Field + " " + e.Category
}

// ValidateImageDigest verifies that ref matches strict OCI repo grammar with a lowercase sha256 digest.
func ValidateImageDigest(ref string) error {
	if ref == "" || len(ref) > maxImageRefBytes {
		return &ValidationError{Field: fieldImageDigest, Category: "invalid_length"}
	}
	repo, digestHex, found := strings.Cut(ref, digestDelimiter)
	if !found || repo == "" {
		return &ValidationError{Field: fieldImageDigest, Category: "missing_digest"}
	}
	if _, err := leaf.ParseDigest(digestHex); err != nil {
		return &ValidationError{Field: fieldImageDigest, Category: "invalid_digest"}
	}
	if !isValidImageRepo(repo) {
		return &ValidationError{Field: fieldImageDigest, Category: "invalid_repo"}
	}
	return nil
}

func isValidImageRepo(repo string) bool {
	if strings.HasPrefix(repo, "-") || strings.Contains(repo, "..") {
		return false
	}
	segments := strings.Split(repo, "/")
	for i, seg := range segments {
		if !isValidRepoSegment(seg, i == 0 && len(segments) > 1) {
			return false
		}
	}
	return true
}

func isValidRepoSegment(seg string, allowPort bool) bool {
	name := seg
	if allowPort {
		if host, port, found := strings.Cut(seg, ":"); found {
			if !isValidPortDigits(port) {
				return false
			}
			name = host
		}
	}
	if name == "" || !isLowerAlnum(name[0]) || !isLowerAlnum(name[len(name)-1]) {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		if !isLowerAlnum(ch) && ch != '.' && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

func isValidPortDigits(port string) bool {
	if port == "" {
		return false
	}
	for i := range len(port) {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	return true
}

func isLowerAlnum(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
}

// ValidateUUIDv4 verifies that id is a lowercase RFC 4122 version 4 UUID.
func ValidateUUIDv4(id string) error {
	if len(id) != uuidLen {
		return &ValidationError{Field: fieldAttemptID, Category: catInvalidUUID}
	}
	for i := range len(id) {
		ch := id[i]
		if i == uuidHyphen1 || i == uuidHyphen2 || i == uuidHyphen3 || i == uuidHyphen4 {
			if ch != '-' {
				return &ValidationError{Field: fieldAttemptID, Category: catInvalidUUID}
			}
			continue
		}
		if !isLowerHex(ch) {
			return &ValidationError{Field: fieldAttemptID, Category: catInvalidUUID}
		}
	}
	if id[uuidVersionIdx] != '4' {
		return &ValidationError{Field: fieldAttemptID, Category: catInvalidUUID}
	}
	variant := id[uuidVariantIdx]
	if variant != '8' && variant != '9' && variant != 'a' && variant != 'b' {
		return &ValidationError{Field: fieldAttemptID, Category: catInvalidUUID}
	}
	return nil
}

func isLowerHex(ch byte) bool {
	return (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')
}

// ValidateAttemptSpec validates all AttemptSpec fields before OCI argument construction.
func ValidateAttemptSpec(spec AttemptSpec) error {
	if err := ValidateUUIDv4(spec.AttemptID); err != nil {
		return err
	}
	if err := ValidateImageDigest(spec.ImageDigest); err != nil {
		return err
	}
	if len(spec.Command) == 0 {
		return &ValidationError{Field: "command", Category: "empty"}
	}
	if spec.PIDsLimit < 1 || spec.PIDsLimit > MaxPIDsLimit {
		return &ValidationError{Field: "pids_limit", Category: catOutOfRange}
	}
	if !isValidSizeLimit(spec.ScratchLimit) {
		return &ValidationError{Field: "scratch_limit", Category: catInvalidFormat}
	}
	if !isValidSizeLimit(spec.MemoryLimit) {
		return &ValidationError{Field: "memory_limit", Category: catInvalidFormat}
	}
	if !isValidCPUsLimit(spec.CPUsLimit) {
		return &ValidationError{Field: "cpus_limit", Category: catInvalidFormat}
	}
	if !isValidNofileLimit(spec.NofileLimit) {
		return &ValidationError{Field: "nofile_limit", Category: catInvalidFormat}
	}
	if spec.Timeout < MinAttemptTimeout || spec.Timeout > MaxAttemptTimeout {
		return &ValidationError{Field: "timeout", Category: catOutOfRange}
	}
	return nil
}

func isValidSizeLimit(val string) bool {
	if len(val) < minSizeLimitLen {
		return false
	}
	unit := val[len(val)-1]
	if unit != 'k' && unit != 'm' && unit != 'g' {
		return false
	}
	digits := val[:len(val)-1]
	if digits[0] == '0' {
		return false
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

func isValidCPUsLimit(val string) bool {
	parsed, err := strconv.ParseFloat(val, 64)
	if err != nil || parsed <= 0 || parsed > maxCPUsValue {
		return false
	}
	for i := range len(val) {
		ch := val[i]
		if (ch < '0' || ch > '9') && ch != '.' {
			return false
		}
	}
	return true
}

func isValidNofileLimit(val string) bool {
	parts := strings.Split(val, ":")
	if len(parts) != nofilePartsCount {
		return false
	}
	soft, err1 := strconv.Atoi(parts[0])
	hard, err2 := strconv.Atoi(parts[1])
	return err1 == nil && err2 == nil && soft > 0 && hard >= soft
}

// Qualify orchestrates all 7 SEC-04 qualification checks fail-closed over Runtime.
func Qualify(ctx context.Context, rt Runtime, cfg QualifyConfig) (QualificationReport, error) {
	if rt == nil {
		return QualificationReport{}, errors.New("qualify: nil runtime")
	}
	if err := validateQualifyConfig(cfg); err != nil {
		return QualificationReport{}, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	qualifyID, err := cfg.NewID()
	if err != nil {
		return QualificationReport{}, fmt.Errorf("qualify: generate id: %w", err)
	}
	ts := cfg.Now().UTC().Format(time.RFC3339)
	logger.Info(LogQualifyStarted,
		slog.String(fieldQualifyID, qualifyID),
		slog.String(fieldBackend, string(cfg.Backend)),
	)

	report := QualificationReport{
		Timestamp:   ts,
		QualifyID:   qualifyID,
		ImageDigest: cfg.ImageDigest,
		Checks:      make([]CheckResult, 0, totalChecksCount),
	}

	profile, attestErr := rt.Attest(ctx, cfg.Backend)
	report.Profile = profile
	attestCheck := evaluateAttestation(profile, attestErr)
	report.Checks = append(report.Checks, attestCheck)
	logCheckResult(logger, qualifyID, string(profile.Backend), attestCheck)
	logger.Info(LogBackendAttested,
		slog.String(fieldQualifyID, qualifyID),
		slog.String(fieldBackend, string(profile.Backend)),
		slog.String(fieldStatus, attestCheck.Status),
		slog.String(fieldReason, attestCheck.Reason),
	)
	if !attestCheck.Passed {
		logQualifyFinished(logger, qualifyID, string(profile.Backend), false, attestCheck.Reason)
		return report, nil
	}

	checks := runContainmentProbes(ctx, rt, cfg, logger, qualifyID, string(profile.Backend))
	report.Checks = append(report.Checks, checks...)

	allPassed := true
	finalReason := ReasonOK
	for _, chk := range report.Checks {
		if !chk.Passed {
			allPassed = false
			if finalReason == ReasonOK {
				finalReason = chk.Reason
			}
		}
	}
	report.Qualified = allPassed
	logQualifyFinished(logger, qualifyID, string(profile.Backend), allPassed, finalReason)
	return report, nil
}

func validateQualifyConfig(cfg QualifyConfig) error {
	if err := ValidateImageDigest(cfg.ImageDigest); err != nil {
		return err
	}
	if cfg.Timeout < MinQualifyTimeout || cfg.Timeout > MaxQualifyTimeout {
		return &ValidationError{Field: "timeout", Category: catOutOfRange}
	}
	if cfg.Now == nil {
		return &ValidationError{Field: "now", Category: catMissing}
	}
	if cfg.NewID == nil {
		return &ValidationError{Field: "new_id", Category: catMissing}
	}
	if cfg.SentinelEnvName != "" && !isValidEnvVarName(cfg.SentinelEnvName) {
		return &ValidationError{Field: "sentinel_env_name", Category: catInvalidFormat}
	}
	return nil
}

func isValidEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 && !isUpper && ch != '_' {
			return false
		}
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

func evaluateAttestation(profile ProfileAttestation, err error) CheckResult {
	if err != nil {
		return CheckResult{
			Name:   CheckBackendAttestation,
			Passed: false,
			Status: CheckStatusFail,
			Reason: ReasonUnqualifiedBackend,
		}
	}
	if !profile.Qualified {
		reason := ReasonUnqualifiedBackend
		if len(profile.Reasons) > 0 && profile.Reasons[0] != "" {
			reason = profile.Reasons[0]
		}
		return CheckResult{Name: CheckBackendAttestation, Passed: false, Status: CheckStatusFail, Reason: reason}
	}
	return CheckResult{Name: CheckBackendAttestation, Passed: true, Status: CheckStatusPass, Reason: ReasonOK}
}

type probeDefinition struct {
	name      string
	command   []string
	cancel    bool
	evaluates func(AttemptOutcome) bool
}

func runContainmentProbes(
	ctx context.Context, rt Runtime, cfg QualifyConfig, logger *slog.Logger, qualifyID, backend string,
) []CheckResult {
	probes := []probeDefinition{
		{
			name:      CheckBenignExec,
			command:   []string{"sh", "-c", benignProbeScript},
			evaluates: func(out AttemptOutcome) bool { return out.ExitCode == 0 && strings.Contains(out.Stdout, "ok") },
		},
		{
			name:      CheckReadonlyRootfs,
			command:   []string{"sh", "-c", readonlyScript},
			evaluates: func(out AttemptOutcome) bool { return out.ExitCode != 0 },
		},
		{
			name:      CheckNoNetworkEgress,
			command:   []string{"sh", "-c", noNetworkScript},
			evaluates: func(out AttemptOutcome) bool { return out.ExitCode != 0 },
		},
		{
			name: CheckNoHostSecretsOrSocket,
			command: []string{
				"sh", "-c", noSecretsScript, "_",
				cfg.SentinelFilePath, cfg.ActiveSocketPath, cfg.SentinelEnvName,
			},
			evaluates: func(out AttemptOutcome) bool {
				return out.ExitCode == 0 && strings.Contains(out.Stdout, "clean")
			},
		},
		{
			name:      CheckNoPrivilegeEscalation,
			command:   []string{"sh", "-c", noPrivEscScript},
			evaluates: hasStrictProcStatus,
		},
		{
			name:      CheckCancelAndCleanup,
			command:   []string{"sh", "-c", cancelProbeScript},
			cancel:    true,
			evaluates: func(out AttemptOutcome) bool { return out.Category == OutcomeCanceled && out.CleanedUp },
		},
	}

	results := make([]CheckResult, 0, len(probes))
	for _, probe := range probes {
		res := executeProbe(ctx, rt, cfg, logger, qualifyID, backend, probe)
		logCheckResult(logger, qualifyID, backend, res)
		results = append(results, res)
	}
	return results
}

func failCheck(name, reason, attemptID string) CheckResult {
	return CheckResult{
		Name:      name,
		Passed:    false,
		Status:    CheckStatusFail,
		Reason:    reason,
		AttemptID: attemptID,
	}
}

func checkRunErrorReason(err error, outcome AttemptOutcome) (string, bool) {
	switch {
	case errors.Is(err, ErrBackendUnqualified):
		return ReasonUnqualifiedBackend, true
	case errors.Is(err, ErrImageNotPresent):
		return ReasonImageNotPresent, true
	case err != nil && !outcome.Quarantined:
		return ReasonRuntimeError, true
	default:
		return "", false
	}
}

func verifyProbeCleanup(
	ctx context.Context, rt Runtime, outcome AttemptOutcome, attemptID string,
) (reason string, failed bool) {
	if outcome.Quarantined {
		return ReasonQuarantined, true
	}
	if outcome.CleanedUp {
		return "", false
	}
	removed, verifyErr := rt.VerifyRemoved(ctx, attemptID)
	if errors.Is(verifyErr, ErrBackendUnqualified) {
		return ReasonUnqualifiedBackend, true
	}
	if verifyErr != nil || !removed {
		return ReasonQuarantined, true
	}
	return "", false
}

func executeProbe(
	ctx context.Context,
	rt Runtime,
	cfg QualifyConfig,
	logger *slog.Logger,
	qualifyID, backend string,
	probe probeDefinition,
) CheckResult {
	attemptID, err := cfg.NewID()
	if err != nil {
		return failCheck(probe.name, ReasonRuntimeError, "")
	}
	spec := AttemptSpec{
		AttemptID:    attemptID,
		ImageDigest:  cfg.ImageDigest,
		Command:      probe.command,
		ScratchLimit: DefaultScratchLimit,
		PIDsLimit:    DefaultPIDsLimit,
		MemoryLimit:  DefaultMemoryLimit,
		CPUsLimit:    DefaultCPUsLimit,
		NofileLimit:  DefaultNofileLimit,
		Timeout:      cfg.Timeout,
	}

	var outcome AttemptOutcome
	if probe.cancel {
		outcome, err = rt.RunCancelProbe(ctx, spec, CancelProbeReadyLine)
	} else {
		outcome, err = rt.RunAttempt(ctx, spec)
	}
	if reason, failed := checkRunErrorReason(err, outcome); failed {
		return failCheck(probe.name, reason, attemptID)
	}
	if reason, failed := verifyProbeCleanup(ctx, rt, outcome, attemptID); failed {
		if reason == ReasonQuarantined {
			logger.Warn(LogCleanupQuarantined,
				slog.String(fieldQualifyID, qualifyID),
				slog.String(fieldAttemptID, attemptID),
				slog.String(fieldBackend, backend),
				slog.String(fieldCheck, probe.name),
				slog.String(fieldStatus, CheckStatusFail),
				slog.String(fieldReason, ReasonQuarantined),
			)
		}
		return failCheck(probe.name, reason, attemptID)
	}
	if !probe.evaluates(outcome) {
		return failCheck(probe.name, ReasonCheckFailed, attemptID)
	}
	return CheckResult{
		Name:      probe.name,
		Passed:    true,
		Status:    CheckStatusPass,
		Reason:    ReasonOK,
		AttemptID: attemptID,
	}
}

func hasStrictProcStatus(out AttemptOutcome) bool {
	if out.ExitCode != 0 {
		return false
	}
	var capZero, noNewPrivs, seccompFilter bool
	for line := range strings.SplitSeq(out.Stdout, "\n") {
		key, val, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		trimmed := strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "CapEff":
			capZero = trimmed == "0000000000000000"
		case "NoNewPrivs":
			noNewPrivs = trimmed == "1"
		case "Seccomp":
			seccompFilter = trimmed == "2"
		}
	}
	return capZero && noNewPrivs && seccompFilter
}

func logCheckResult(logger *slog.Logger, qualifyID, backend string, res CheckResult) {
	attrs := []any{
		slog.String(fieldQualifyID, qualifyID),
		slog.String(fieldBackend, backend),
		slog.String(fieldCheck, res.Name),
		slog.String(fieldStatus, res.Status),
		slog.String(fieldReason, res.Reason),
	}
	if res.AttemptID != "" {
		attrs = append(attrs, slog.String(fieldAttemptID, res.AttemptID))
	}
	if res.Passed {
		logger.Info(LogCheckFinished, attrs...)
		return
	}
	logger.Warn(LogCheckFinished, attrs...)
}

func logQualifyFinished(logger *slog.Logger, qualifyID, backend string, qualified bool, reason string) {
	status := CheckStatusFail
	if qualified {
		status = CheckStatusPass
	}
	attrs := []any{
		slog.String(fieldQualifyID, qualifyID),
		slog.String(fieldBackend, backend),
		slog.String(fieldStatus, status),
		slog.String(fieldReason, reason),
	}
	if qualified {
		logger.Info(LogQualifyFinished, attrs...)
		return
	}
	logger.Warn(LogQualifyFinished, attrs...)
}

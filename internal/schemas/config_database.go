package schemas

import "github.com/dostark/exaix-go/internal/leaf"

const (
	keyDatabaseBatchFlushMs     = "batch_flush_ms"
	keyDatabaseBatchMaxSize     = "batch_max_size"
	keySQLite                   = "sqlite"
	keyJournalMode              = "journal_mode"
	keyForeignKeys              = "foreign_keys"
	keyBusyTimeoutMs            = "busy_timeout_ms"
	keyFailureThreshold         = "failure_threshold"
	keyResetTimeoutMs           = "reset_timeout_ms"
	keyHalfOpenSuccessThreshold = "half_open_success_threshold"

	defaultDatabaseBatchFlushMs     = 1000
	minDatabaseBatchFlushMs         = 10
	maxDatabaseBatchFlushMs         = 10000
	defaultDatabaseBatchMaxSize     = 100
	minDatabaseBatchMaxSize         = 1
	maxDatabaseBatchMaxSize         = 1000
	defaultFailureThreshold         = 5
	defaultResetTimeoutMs           = 60000
	defaultHalfOpenSuccessThreshold = 2
)

// The bounds of [database.sqlite] busy_timeout_ms, which the journal store shares.
const (
	DefaultSQLiteBusyTimeoutMs = 5000
	MaxSQLiteBusyTimeoutMs     = 30000
)

// DatabaseConfig holds the [database] configuration block.
type DatabaseConfig struct {
	BatchFlushMs             float64
	BatchMaxSize             float64
	Path                     Field[string]
	SQLite                   SQLiteConfig
	FailureThreshold         float64
	ResetTimeoutMs           float64
	HalfOpenSuccessThreshold float64
}

// SQLiteConfig holds the [database.sqlite] connection settings.
type SQLiteConfig struct {
	JournalMode   leaf.SqliteJournalMode
	ForeignKeys   bool
	BusyTimeoutMs float64
}

func defaultDatabaseConfig() DatabaseConfig {
	return DatabaseConfig{
		BatchFlushMs: defaultDatabaseBatchFlushMs,
		BatchMaxSize: defaultDatabaseBatchMaxSize,
		Path:         Absent[string](),
		SQLite: SQLiteConfig{
			JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, BusyTimeoutMs: DefaultSQLiteBusyTimeoutMs,
		},
		FailureThreshold: defaultFailureThreshold, ResetTimeoutMs: defaultResetTimeoutMs,
		HalfOpenSuccessThreshold: defaultHalfOpenSuccessThreshold,
	}
}

func decodeDatabaseConfig(val Value, out DatabaseConfig, base Path, issues []Issue) (DatabaseConfig, []Issue) {
	known := []string{
		keyDatabaseBatchFlushMs, keyDatabaseBatchMaxSize, keyPath, keySQLite,
		keyFailureThreshold, keyResetTimeoutMs, keyHalfOpenSuccessThreshold,
	}
	kept, foundIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.BatchFlushMs, issues = optionalFloatDefault(
		kept, keyDatabaseBatchFlushMs, out.BatchFlushMs,
		rangeFloat(minDatabaseBatchFlushMs, maxDatabaseBatchFlushMs), base, issues,
	)
	out.BatchMaxSize, issues = optionalFloatDefault(
		kept, keyDatabaseBatchMaxSize, out.BatchMaxSize,
		rangeFloat(minDatabaseBatchMaxSize, maxDatabaseBatchMaxSize), base, issues,
	)
	out.Path, issues = optionalStringField(kept, keyPath, base, issues)
	out.SQLite, issues = decodeConfigBlock(kept, keySQLite, out.SQLite, base, issues, decodeSQLiteConfig)
	out.FailureThreshold, issues = optionalFloatDefault(
		kept, keyFailureThreshold, out.FailureThreshold, floatBounds{}, base, issues,
	)
	out.ResetTimeoutMs, issues = optionalFloatDefault(
		kept, keyResetTimeoutMs, out.ResetTimeoutMs, floatBounds{}, base, issues,
	)
	out.HalfOpenSuccessThreshold, issues = optionalFloatDefault(
		kept, keyHalfOpenSuccessThreshold, out.HalfOpenSuccessThreshold, floatBounds{}, base, issues,
	)
	return out, issues
}

func decodeSQLiteConfig(val Value, out SQLiteConfig, base Path, issues []Issue) (SQLiteConfig, []Issue) {
	known := []string{keyJournalMode, keyForeignKeys, keyBusyTimeoutMs}
	kept, foundIssues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	issues = append(issues, foundIssues...)
	out.JournalMode, issues = optionalEnumDefault(
		kept, keyJournalMode, out.JournalMode, leaf.ParseSqliteJournalMode, base, issues,
	)
	out.ForeignKeys, issues = optionalBool(kept, keyForeignKeys, out.ForeignKeys, base, issues)
	out.BusyTimeoutMs, issues = optionalFloatDefault(
		kept, keyBusyTimeoutMs, out.BusyTimeoutMs, rangeFloat(0, MaxSQLiteBusyTimeoutMs), base, issues,
	)
	return out, issues
}

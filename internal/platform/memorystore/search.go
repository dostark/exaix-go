package memorystore

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	snippetSelect = `snippet(memory_fts, -1, '', '', '...', ?)`
	textSearchSQL = `SELECT e.id, e.kind, e.portal, e.title, ` + snippetSelect + `,
		e.tags, e.trust, e.trace_id, e.run_id, e.principal, e.source, e.created_at, e.expires_at,
		-bm25(memory_fts, ?, ?, ?) AS score
		FROM main.memory_fts JOIN main.memory_entries e ON e.rowid = memory_fts.rowid
		WHERE memory_fts MATCH ? AND e.status IN ('active', 'stale')
		AND (e.expires_at = '' OR e.expires_at > ?)`
	tagSearchSQL = `SELECT e.id, e.kind, e.portal, e.title, e.body,
		e.tags, e.trust, e.trace_id, e.run_id, e.principal, e.source, e.created_at, e.expires_at
		FROM main.memory_entries e
		WHERE e.status IN ('active', 'stale') AND (e.expires_at = '' OR e.expires_at > ?)`
	tagFilterSQL = " AND instr(? || lower(e.tags) || ?, ?) > 0"

	textSearchArgCapacity = 7
	tagSearchArgCapacity  = 2
)

// Search returns ranked memory hits from the derived index, bounded by the query limit.
func (s *Store) Search(ctx context.Context, q l0.MemoryQuery) ([]schemas.MemoryHit, error) {
	return s.search(ctx, q, false)
}

// SearchMemory returns planning-safe hits: global and portal-scoped entries without run-derived,
// untrusted, or missing-run entries.
func (s *Store) SearchMemory(ctx context.Context, q l0.MemoryQuery) ([]schemas.MemoryHit, error) {
	limit := normalizedLimit(q.Limit)
	searchQuery := q
	searchQuery.Limit = maxMemorySearchLimit
	hits, err := s.search(ctx, searchQuery, true)
	if err != nil {
		return nil, err
	}
	filtered := make([]schemas.MemoryHit, 0, len(hits))
	for _, hit := range hits {
		if hit.Trust == schemas.MemoryTrustRunDerived || hit.Trust == schemas.MemoryTrustUntrusted {
			continue
		}
		if hit.Provenance.RunID != "" && !s.runExists(hit.Provenance.RunID) {
			continue
		}
		filtered = append(filtered, hit)
		if len(filtered) == limit {
			break
		}
	}
	return filtered, nil
}

func (s *Store) search(ctx context.Context, q l0.MemoryQuery, includeGlobal bool) ([]schemas.MemoryHit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.requireDB(); err != nil {
		return nil, err
	}
	limit := normalizedLimit(q.Limit)
	tokens := queryTokens(q.Text)
	tags := normalizedTags(q.Tags)
	if len(tokens) == 0 && len(tags) == 0 {
		return []schemas.MemoryHit{}, nil
	}
	now := s.now().UTC().Format(timestampLayout)
	if len(tokens) == 0 {
		return s.searchByTags(ctx, q.Portal, tags, limit, now, includeGlobal)
	}
	return s.searchByText(ctx, q.Portal, tokens, tags, limit, now, includeGlobal)
}

func (s *Store) runExists(runID string) bool {
	if s.runsDir == "" || !validSegment(runID) {
		return false
	}
	info, err := os.Lstat(filepath.Join(s.runsDir, runID))
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	return true
}

func normalizedLimit(limit int) int {
	if limit <= 0 {
		return defaultMemorySearchLimit
	}
	if limit > maxMemorySearchLimit {
		return maxMemorySearchLimit
	}
	return limit
}

func queryTokens(text string) []string {
	tokens := make([]string, 0)
	builder := strings.Builder{}
	flush := func() {
		if builder.Len() > 0 {
			tokens = append(tokens, builder.String())
			builder.Reset()
		}
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			builder.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func matchQuery(tokens []string) string {
	quoted := make([]string, 0, len(tokens))
	for _, token := range tokens {
		quoted = append(quoted, `"`+token+`"`)
	}
	return strings.Join(quoted, " ")
}

func normalizedTags(tags []string) []string {
	normalized := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		clean := strings.ToLower(strings.TrimSpace(tag))
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		normalized = append(normalized, clean)
	}
	return normalized
}

func appendPortalFilter(query string, args []any, portal string, includeGlobal bool) (filtered string, nextArgs []any) {
	if portal == "" {
		return query, args
	}
	if includeGlobal {
		return query + " AND (e.portal = ? OR e.portal = '')", append(args, portal)
	}
	return query + " AND e.portal = ?", append(args, portal)
}

func appendTagFilters(query string, args []any, tags []string) (filtered string, nextArgs []any) {
	if len(tags) == 0 {
		return query, args
	}
	builder := strings.Builder{}
	builder.WriteString(query)
	for _, tag := range tags {
		builder.WriteString(tagFilterSQL)
		args = append(args, tagSeparator, tagSeparator, tagSeparator+tag+tagSeparator)
	}
	return builder.String(), args
}

func (s *Store) searchByText(
	ctx context.Context, portal string, tokens, tags []string, limit int, now string, includeGlobal bool,
) ([]schemas.MemoryHit, error) {
	query := textSearchSQL
	args := make([]any, 0, textSearchArgCapacity)
	args = append(args, snippetMaxTokens, bm25TitleWeight, bm25BodyWeight, bm25TagsWeight, matchQuery(tokens), now)
	query, args = appendPortalFilter(query, args, portal, includeGlobal)
	query, args = appendTagFilters(query, args, tags)
	query += " ORDER BY score DESC, e.rowid ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	hits := make([]schemas.MemoryHit, 0)
	for rows.Next() {
		hit, scanErr := scanTextHit(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

type hitRecord struct {
	id, kind, portal, title, snippet, tags, trust string
	traceID, runID, principal, source             string
	createdAt, expiresAt                          string
	score                                         float64
}

func scanTextHit(rows *sql.Rows) (schemas.MemoryHit, error) {
	var record hitRecord
	if err := rows.Scan(&record.id, &record.kind, &record.portal, &record.title, &record.snippet,
		&record.tags, &record.trust, &record.traceID, &record.runID, &record.principal,
		&record.source, &record.createdAt, &record.expiresAt, &record.score); err != nil {
		return schemas.MemoryHit{}, err
	}
	record.snippet = boundSnippet(record.snippet)
	return buildHit(record), nil
}

func (s *Store) searchByTags(
	ctx context.Context, portal string, tags []string, limit int, now string, includeGlobal bool,
) ([]schemas.MemoryHit, error) {
	query := tagSearchSQL
	args := make([]any, 0, tagSearchArgCapacity)
	args = append(args, now)
	query, args = appendPortalFilter(query, args, portal, includeGlobal)
	query, args = appendTagFilters(query, args, tags)
	query += " ORDER BY e.created_at DESC, e.rowid ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	hits := make([]schemas.MemoryHit, 0)
	for rows.Next() {
		hit, scanErr := scanTagHit(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

func scanTagHit(rows *sql.Rows) (schemas.MemoryHit, error) {
	var record hitRecord
	var body string
	if err := rows.Scan(&record.id, &record.kind, &record.portal, &record.title, &body,
		&record.tags, &record.trust, &record.traceID, &record.runID, &record.principal,
		&record.source, &record.createdAt, &record.expiresAt); err != nil {
		return schemas.MemoryHit{}, err
	}
	record.snippet = boundedTagSnippet(body)
	return buildHit(record), nil
}

func buildHit(record hitRecord) schemas.MemoryHit {
	return schemas.MemoryHit{
		ID: record.id, Kind: leaf.MemoryType(record.kind), Portal: record.portal,
		Title: record.title, Snippet: record.snippet, Tags: splitTags(record.tags),
		Trust: schemas.ParseMemoryTrust(record.trust),
		Provenance: schemas.MemoryProvenance{
			TraceID: record.traceID, RunID: record.runID, Principal: record.principal,
			Source: record.source, CreatedAt: record.createdAt, ExpiresAt: record.expiresAt,
		},
		Score: record.score,
	}
}

func splitTags(tags string) []string {
	if tags == "" {
		return []string{}
	}
	return strings.Split(tags, tagSeparator)
}

func boundedTagSnippet(text string) string {
	fields := strings.Fields(text)
	if len(fields) > snippetMaxTokens {
		text = strings.Join(fields[:snippetMaxTokens], " ") + " " + snippetEllipsis
	}
	return boundSnippet(text)
}

func boundSnippet(text string) string {
	if len(text) <= snippetMaxBytes {
		return text
	}
	limit := max(snippetMaxBytes-len(snippetEllipsis), 0)
	truncated := text[:limit]
	for truncated != "" && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + snippetEllipsis
}

package l1

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// MaxBlueprintCacheEntries bounds a loader cache. A full cache is cleared before it takes a new entry.
const MaxBlueprintCacheEntries = 256

const (
	frontmatterOpen        = "---\n"
	frontmatterClose       = "\n---"
	retiredFrontmatterOpen = "+++\n"
	maxBlueprintRoleLength = 128
	byteOrderMark          = 0xFEFF
	nextLine               = 0x85
	emptyYAMLObject        = "{}"
)

// includePattern finds a fragment include. Fragments need their own grant, so a loaded prompt must not hold one.
var includePattern = regexp.MustCompile(`{{include:([^}]+)}}`)

// ErrBlueprintAbsent marks a role that has no blueprint file.
var ErrBlueprintAbsent = errors.New("blueprint absent")

// BlueprintSource reads the blueprint files of one agents directory.
// The platform owns the root, the file checks and the byte limit.
type BlueprintSource interface {
	// ScopeKey names the tenant, the directory and the generation of the source. A loader cache never mixes keys.
	ScopeKey() string
	// ReadBlueprint returns the bytes of the file of one role. A missing file satisfies fs.ErrNotExist.
	ReadBlueprint(ctx context.Context, role string) ([]byte, error)
	// ListBlueprints returns the roles that have a file, in sorted order. It returns an empty list for none.
	ListBlueprints(ctx context.Context) ([]string, error)
}

// BlueprintRejectionKind names why a blueprint was rejected.
type BlueprintRejectionKind string

// The categories of a rejected blueprint.
const (
	BlueprintInvalidRole         BlueprintRejectionKind = "invalid_role"
	BlueprintRetiredFormat       BlueprintRejectionKind = "retired_format"
	BlueprintInvalidYAML         BlueprintRejectionKind = "invalid_yaml"
	BlueprintInvalidFrontmatter  BlueprintRejectionKind = "invalid_frontmatter"
	BlueprintFragmentUnavailable BlueprintRejectionKind = "fragment_unavailable"
	BlueprintFragmentRejected    BlueprintRejectionKind = "fragment_rejected"
	BlueprintUnreadable          BlueprintRejectionKind = "unreadable"
)

// BlueprintRejectedError reports a blueprint that cannot be loaded. Its text names the role and the category only.
// Issues holds field paths and codes, never an authored value.
type BlueprintRejectedError struct {
	Role   string
	Kind   BlueprintRejectionKind
	Issues []schemas.Issue
	cause  error
}

// Error returns the role and the category.
func (e *BlueprintRejectedError) Error() string {
	return fmt.Sprintf("blueprint %q rejected: %s", e.Role, e.Kind)
}

// Unwrap returns the cause of the rejection, when there is one.
func (e *BlueprintRejectedError) Unwrap() error { return e.cause }

// LoadedBlueprint is a blueprint with its resolved fields and its decoded frontmatter.
type LoadedBlueprint struct {
	AgentRole    string
	Name         string
	Model        string
	Provider     schemas.Field[string]
	Capabilities []string
	SystemPrompt string
	Version      string
	Frontmatter  schemas.RuntimeBlueprintFrontmatter
	Warnings     []string
}

// LoadBlueprint loads the blueprint of one trusted role from the source.
// It rejects a role that is not a file name before any read. It rejects a retired frontmatter,
// an invalid one and a YAML prompt with a fragment include. It returns ErrBlueprintAbsent for a role without a file.
func LoadBlueprint(ctx context.Context, source BlueprintSource, role, defaultModel string) (LoadedBlueprint, error) {
	return LoadBlueprintWithFragments(ctx, source, nil, role, defaultModel)
}

// LoadBlueprintWithFragments loads one trusted role and expands YAML fragments through their own facet.
// A nil facet keeps the closed behavior: a YAML prompt with an include is rejected before any fragment read.
func LoadBlueprintWithFragments(
	ctx context.Context, source BlueprintSource, fragments BlueprintFragmentSource, role, defaultModel string,
) (LoadedBlueprint, error) {
	text, err := readBlueprintText(ctx, source, role)
	if err != nil {
		return LoadedBlueprint{}, err
	}
	return parseBlueprint(ctx, role, text, defaultModel, fragments)
}

func readBlueprintText(ctx context.Context, source BlueprintSource, role string) (string, error) {
	if !validBlueprintRole(role) {
		return "", &BlueprintRejectedError{Role: role, Kind: BlueprintInvalidRole}
	}
	raw, err := source.ReadBlueprint(ctx, role)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("%w: %q", ErrBlueprintAbsent, role)
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return "", fmt.Errorf("load blueprint %q: %w", role, err)
	case err != nil:
		return "", &BlueprintRejectedError{Role: role, Kind: BlueprintUnreadable, cause: err}
	case !utf8.Valid(raw):
		return "", &BlueprintRejectedError{Role: role, Kind: BlueprintUnreadable, cause: errors.New("not valid UTF-8")}
	}
	return string(raw), nil
}

// validBlueprintRole accepts the kebab-case file names that blueprints use.
func validBlueprintRole(role string) bool {
	if role == "" || len(role) > maxBlueprintRoleLength {
		return false
	}
	for _, char := range role {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
			return false
		}
	}
	return true
}

// splitFrontmatter follows the pinned delimiter rule: the file starts with "---" and a newline, and the
// frontmatter ends at the first newline followed by "---". Anything after the mark is the body.
func splitFrontmatter(text string) (frontmatter, body string, found bool) {
	rest, opened := strings.CutPrefix(text, frontmatterOpen)
	if !opened {
		return "", "", false
	}
	before, after, closed := strings.Cut(rest, frontmatterClose)
	if !closed {
		return "", "", false
	}
	return before, after, true
}

func parseBlueprint(
	ctx context.Context, role, text, defaultModel string, fragments BlueprintFragmentSource,
) (LoadedBlueprint, error) {
	frontmatterText, body, found := splitFrontmatter(text)
	if !found {
		if strings.HasPrefix(text, retiredFrontmatterOpen) {
			return LoadedBlueprint{}, &BlueprintRejectedError{Role: role, Kind: BlueprintRetiredFormat}
		}
		defaults, err := schemas.DecodeRuntimeBlueprintFrontmatter([]byte(emptyYAMLObject), schemas.DefaultLimits())
		if err != nil {
			return LoadedBlueprint{}, fmt.Errorf("decode default frontmatter: %w", err)
		}
		return resolveBlueprint(role, jsTrim(text), defaults, defaultModel), nil
	}
	frontmatter, err := schemas.DecodeRuntimeBlueprintFrontmatter([]byte(frontmatterText), schemas.DefaultLimits())
	if err != nil {
		return LoadedBlueprint{}, frontmatterRejection(role, err)
	}
	prompt := jsTrim(body)
	warnings := []string{}
	if includePattern.MatchString(prompt) {
		if fragments == nil {
			return LoadedBlueprint{}, &BlueprintRejectedError{Role: role, Kind: BlueprintFragmentUnavailable}
		}
		expansion, err := ExpandBlueprintFragments(ctx, fragments, prompt)
		if err != nil {
			return LoadedBlueprint{}, &BlueprintRejectedError{Role: role, Kind: BlueprintFragmentRejected, cause: err}
		}
		prompt = expansion.Prompt
		warnings = expansion.Warnings
	}
	loaded := resolveBlueprint(role, prompt, frontmatter, defaultModel)
	loaded.Warnings = warnings
	return loaded, nil
}

func frontmatterRejection(role string, err error) error {
	invalid, ok := errors.AsType[*schemas.ValidationError](err)
	if !ok {
		return &BlueprintRejectedError{Role: role, Kind: BlueprintInvalidFrontmatter, cause: err}
	}
	kind := BlueprintInvalidFrontmatter
	if len(invalid.Issues) > 0 &&
		(invalid.Issues[0].Code == schemas.IssueSyntaxError || invalid.Issues[0].Code == schemas.IssueLimitExceeded) {
		kind = BlueprintInvalidYAML
	}
	return &BlueprintRejectedError{Role: role, Kind: kind, Issues: invalid.Issues}
}

func resolveBlueprint(
	role, prompt string, frontmatter schemas.RuntimeBlueprintFrontmatter, defaultModel string,
) LoadedBlueprint {
	loaded := LoadedBlueprint{
		AgentRole: role, Name: deriveBlueprintName(role), Model: leaf.DefaultAiModel, Provider: frontmatter.Provider,
		Capabilities: frontmatter.Capabilities, SystemPrompt: prompt, Version: frontmatter.Version,
		Frontmatter: frontmatter,
	}
	if defaultModel != "" {
		loaded.Model = defaultModel
	}
	if frontmatter.AgentRole.IsSet() {
		loaded.AgentRole = frontmatter.AgentRole.Value
	}
	if frontmatter.Name.IsSet() {
		loaded.Name = frontmatter.Name.Value
	}
	if frontmatter.Model.IsSet() && frontmatter.Model.Value != "" {
		loaded.Model = frontmatter.Model.Value
	}
	return loaded
}

// deriveBlueprintName turns a kebab-case role into a display name: "code-reviewer" becomes "Code Reviewer".
func deriveBlueprintName(role string) string {
	words := strings.Split(role, "-")
	for index, word := range words {
		if word != "" {
			words[index] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return strings.Join(words, " ")
}

// jsTrim removes the leading and trailing white space that the reference trims: the byte order mark counts as
// white space and the next-line character does not.
func jsTrim(text string) string {
	return strings.TrimFunc(text, func(char rune) bool {
		return char == byteOrderMark || (unicode.IsSpace(char) && char != nextLine)
	})
}

type blueprintCacheKey struct {
	scope string
	role  string
}

// BlueprintLoader loads blueprints and keeps the text of each successful load for one source scope.
// A cache entry belongs to the scope key of its source, so another directory, tenant or generation reads its own files.
// Absence and rejections are never cached.
type BlueprintLoader struct {
	defaultModel string
	fragments    BlueprintFragmentSource
	mu           sync.Mutex
	entries      map[blueprintCacheKey]string
}

// NewBlueprintLoader returns a loader that gives a blueprint without a model the configured model.
func NewBlueprintLoader(defaultModel string) *BlueprintLoader {
	return &BlueprintLoader{defaultModel: defaultModel, entries: map[blueprintCacheKey]string{}}
}

// NewBlueprintLoaderWithFragments returns a loader that expands YAML fragments through the given facet.
func NewBlueprintLoaderWithFragments(defaultModel string, fragments BlueprintFragmentSource) *BlueprintLoader {
	return &BlueprintLoader{
		defaultModel: defaultModel, fragments: fragments, entries: map[blueprintCacheKey]string{},
	}
}

// Load returns the blueprint of one role. A repeated load for the same scope key and role reads no file.
func (l *BlueprintLoader) Load(ctx context.Context, source BlueprintSource, role string) (LoadedBlueprint, error) {
	key := blueprintCacheKey{scope: source.ScopeKey(), role: role}
	l.mu.Lock()
	text, cached := l.entries[key]
	l.mu.Unlock()
	if !cached {
		var err error
		if text, err = readBlueprintText(ctx, source, role); err != nil {
			return LoadedBlueprint{}, err
		}
	}
	loaded, err := parseBlueprint(ctx, role, text, l.defaultModel, l.fragments)
	if err != nil {
		return LoadedBlueprint{}, err
	}
	if !cached {
		l.mu.Lock()
		if len(l.entries) >= MaxBlueprintCacheEntries {
			clear(l.entries)
		}
		l.entries[key] = text
		l.mu.Unlock()
	}
	return loaded, nil
}

// ListAll loads every blueprint of the source in the order of the listing.
// A role that is not a valid file name is skipped.
// An empty directory gives an empty list. The first rejection ends the listing.
func (l *BlueprintLoader) ListAll(ctx context.Context, source BlueprintSource) ([]LoadedBlueprint, error) {
	roles, err := source.ListBlueprints(ctx)
	if err != nil {
		return nil, &BlueprintRejectedError{Kind: BlueprintUnreadable, cause: err}
	}
	loaded := []LoadedBlueprint{}
	for _, role := range roles {
		if !validBlueprintRole(role) {
			continue
		}
		blueprint, err := l.Load(ctx, source, role)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, blueprint)
	}
	return loaded, nil
}

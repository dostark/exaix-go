package l1

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

const (
	userNotesMarker      = "## User Notes\n"
	userNotesPlaceholder = "Add your notes here..."
	contextCardCreated   = "context_card.created"
	contextCardUpdated   = "context_card.updated"
	cardAliasMax         = 128
	cardPathMax          = 1024
	cardStackMax         = 64
	cardStackItemMax     = 128

	// CardRejectedInvalid reports invalid portal data.
	CardRejectedInvalid = "invalid_input"
	// CardRejectedCollision reports a normalized alias collision.
	CardRejectedCollision = "alias_collision"
	// CardRejectedStore reports a failed read or replace.
	CardRejectedStore = "store_failed"
)

var unsafeCardAlias = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// PortalCardInput is the trusted portal-lifecycle input of one card.
type PortalCardInput struct {
	PortalID  string
	Alias     string
	Path      string
	TechStack []string
}

// ContextCardAccess updates one card slot under the host lock and atomic replace.
// The callback receives the old bytes, or an absent flag, and returns the new bytes.
type ContextCardAccess interface {
	UpdateContextCard(
		ctx context.Context, safeAlias string,
		update func(old []byte, exists bool) ([]byte, error),
	) (existed bool, err error)
}

// ContextCardBinding is the host-verified portal identity and card access.
type ContextCardBinding struct {
	Tenant   string
	PortalID string
	Snapshot map[string]string
	Access   ContextCardAccess
}

// ContextCardRecord is the redacted lifecycle record of one card.
type ContextCardRecord struct {
	TraceID  string
	PortalID string
	Outcome  string
}

// ContextCardObserver receives the card lifecycle records.
type ContextCardObserver interface {
	ContextCardChanged(record ContextCardRecord)
}

// SlogContextCardObserver writes the card records at info level.
type SlogContextCardObserver struct {
	Logger *slog.Logger
}

// ContextCardChanged records one created or updated card.
func (o SlogContextCardObserver) ContextCardChanged(record ContextCardRecord) {
	if o.Logger == nil {
		return
	}
	switch record.Outcome {
	case contextCardCreated:
		o.Logger.Info(contextCardCreated, logFieldTraceID, record.TraceID, logFieldPortalID, record.PortalID)
	default:
		o.Logger.Info(contextCardUpdated, logFieldTraceID, record.TraceID, logFieldPortalID, record.PortalID)
	}
}

// ContextCardError reports a refused card operation with a bounded category.
type ContextCardError struct {
	Category string
}

// Error returns the category and no path or notes.
func (e *ContextCardError) Error() string { return "context card: " + e.Category }

// WriteContextCard renders or updates one portal card and preserves its user notes.
func WriteContextCard(
	ctx context.Context, input PortalCardInput, binding ContextCardBinding,
	traceID string, observer ContextCardObserver,
) (string, error) {
	if binding.Tenant == "" || binding.PortalID != input.PortalID || binding.Access == nil {
		return "", &ContextCardError{Category: CardRejectedInvalid}
	}
	if err := validateCardInput(input); err != nil {
		return "", err
	}
	safeAlias := SafeCardAlias(input.Alias)
	if safeAlias == "" {
		return "", &ContextCardError{Category: CardRejectedInvalid}
	}
	if collidesWithAnotherPortal(input, safeAlias, binding.Snapshot) {
		return "", &ContextCardError{Category: CardRejectedCollision}
	}
	existed, err := binding.Access.UpdateContextCard(ctx, safeAlias, func(old []byte, exists bool) ([]byte, error) {
		notes := ""
		if exists {
			notes = extractUserNotes(old)
		}
		return renderContextCard(input, notes), nil
	})
	if err != nil {
		return "", &ContextCardError{Category: CardRejectedStore}
	}
	outcome := contextCardCreated
	if existed {
		outcome = contextCardUpdated
	}
	if observer != nil {
		observer.ContextCardChanged(ContextCardRecord{TraceID: traceID, PortalID: input.PortalID, Outcome: outcome})
	}
	return outcome, nil
}

// SafeCardAlias returns the pinned sanitized alias.
func SafeCardAlias(alias string) string {
	return unsafeCardAlias.ReplaceAllString(alias, "_")
}

func collidesWithAnotherPortal(input PortalCardInput, safeAlias string, snapshot map[string]string) bool {
	for portalID, alias := range snapshot {
		if portalID == input.PortalID {
			continue
		}
		if strings.EqualFold(SafeCardAlias(alias), safeAlias) {
			return true
		}
	}
	return false
}

func validateCardInput(input PortalCardInput) error {
	if input.PortalID == "" || input.Alias == "" || input.Path == "" ||
		len(input.Alias) > cardAliasMax || len(input.Path) > cardPathMax ||
		len(input.TechStack) > cardStackMax || hasControl(input.Alias) || hasControl(input.Path) {
		return &ContextCardError{Category: CardRejectedInvalid}
	}
	for _, item := range input.TechStack {
		if item == "" || len(item) > cardStackItemMax || hasControl(item) {
			return &ContextCardError{Category: CardRejectedInvalid}
		}
	}
	return nil
}

func hasControl(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}

func extractUserNotes(old []byte) string {
	text := string(old)
	_, notes, found := strings.Cut(text, userNotesMarker)
	if !found {
		return ""
	}
	return strings.TrimSpace(notes)
}

func renderContextCard(input PortalCardInput, notes string) []byte {
	if notes == "" {
		notes = userNotesPlaceholder
	}
	lines := []string{
		"# Portal: " + input.Alias,
		"- **Path**: `" + input.Path + "`",
		"- **Tech Stack**: " + strings.Join(input.TechStack, ", "),
		"",
		"## User Notes",
		"",
		notes,
		"",
	}
	return []byte(strings.Join(lines, "\n"))
}

// DescribeContextCardError returns the bounded category of a refused card operation.
func DescribeContextCardError(err error) (string, error) {
	rejected, ok := errors.AsType[*ContextCardError](err)
	if !ok {
		return "", fmt.Errorf("not a context card error: %w", err)
	}
	return rejected.Category, nil
}

//layercheck:host-test writes real context cards in a temporary memory tree

package l1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

type memoryCardAccess struct {
	root     string
	mu       sync.Mutex
	readErr  error
	writeErr error
	writes   int
}

func (m *memoryCardAccess) UpdateContextCard(
	_ context.Context, safeAlias string, update func(old []byte, exists bool) ([]byte, error),
) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readErr != nil {
		return false, m.readErr
	}
	path := filepath.Join(m.root, safeAlias, "portal.md")
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	content, err := update(old, exists)
	if err != nil {
		return false, err
	}
	if m.writeErr != nil {
		return false, m.writeErr
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return false, err
	}
	m.writes++
	return exists, nil
}

type recordingCardObserver struct {
	records []l1.ContextCardRecord
}

func (o *recordingCardObserver) ContextCardChanged(record l1.ContextCardRecord) {
	o.records = append(o.records, record)
}

func cardInput() l1.PortalCardInput {
	return l1.PortalCardInput{
		PortalID: "portal-1", Alias: "live-portal", Path: "Portals/live",
		TechStack: []string{"Go", "Deno"},
	}
}

func cardBinding(access *memoryCardAccess) l1.ContextCardBinding {
	return l1.ContextCardBinding{
		Tenant: "tenant-1", PortalID: "portal-1",
		Snapshot: map[string]string{"portal-1": "live-portal", "portal-2": "other-portal"},
		Access:   access,
	}
}

const createdCard = "# Portal: live-portal\n" +
	"- **Path**: `Portals/live`\n" +
	"- **Tech Stack**: Go, Deno\n" +
	"\n## User Notes\n\nAdd your notes here...\n"

func TestContextCardAfterTreeMatchesReference(t *testing.T) {
	root := t.TempDir()
	access := &memoryCardAccess{root: root}
	observer := &recordingCardObserver{}
	binding := cardBinding(access)
	input := l1.PortalCardInput{
		PortalID: "portal-1", Alias: "live-portal", Path: "Portals/live",
		TechStack: []string{"Go", "Deno"},
	}
	created, err := l1.WriteContextCard(t.Context(), input, binding, "trace-card", observer)
	if err != nil {
		t.Fatal(err)
	}
	if created != "context_card.created" {
		t.Errorf("got %q, want a created card", created)
	}
	if got := readCard(t, root); got != createdCard {
		t.Errorf("got %q, want the pinned card bytes", got)
	}
	createdTree := runTreeDigest(t, root)
	if len(createdTree) != 3 {
		t.Errorf("got %d entries, want the card directory, the card and its root", len(createdTree))
	}

	updatedPath := filepath.Join(root, "live-portal", "portal.md")
	existing := "# Portal: live-portal\n- **Path**: `Portals/live`\n\n## User Notes\n\nKeep these notes.\n"
	if writeErr := os.WriteFile(updatedPath, []byte(existing), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	outcome, err := l1.WriteContextCard(t.Context(), input, binding, "trace-card", observer)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != "context_card.updated" {
		t.Errorf("got %q, want an updated card", outcome)
	}
	wantUpdated := "# Portal: live-portal\n" +
		"- **Path**: `Portals/live`\n" +
		"- **Tech Stack**: Go, Deno\n" +
		"\n## User Notes\n\nKeep these notes.\n"
	if got := readCard(t, root); got != wantUpdated {
		t.Errorf("got %q, want the notes preserved", got)
	}
	if len(observer.records) != 2 || observer.records[0].Outcome != "context_card.created" ||
		observer.records[1].Outcome != "context_card.updated" {
		t.Errorf("got %+v, want the created and updated records", observer.records)
	}
	for _, record := range observer.records {
		if record.TraceID != "trace-card" || record.PortalID != "portal-1" {
			t.Errorf("record %+v, want the trace and portal identity", record)
		}
	}
}

func readCard(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "live-portal", "portal.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestContextCardFailurePreservesOldCard(t *testing.T) {
	root, old := cardFailureFixture(t)
	t.Run("alias collision", func(t *testing.T) { checkCardAliasCollision(t, root, old) })
	t.Run("sanitized collision", func(t *testing.T) { checkCardSanitizedCollision(t, root, old) })
	t.Run("read failure", func(t *testing.T) { checkCardReadFailure(t, root, old) })
	t.Run("write failure", func(t *testing.T) { checkCardWriteFailure(t, root, old) })
	t.Run("invalid stack", func(t *testing.T) { checkCardInvalidStack(t, root) })
}

func cardFailureFixture(t *testing.T) (root, old string) {
	t.Helper()
	root = t.TempDir()
	path := filepath.Join(root, "live-portal", "portal.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	old = "# Portal: live-portal\n\n## User Notes\n\nOld notes.\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, old
}

func checkCardAliasCollision(t *testing.T, root, old string) {
	t.Helper()
	binding := cardBinding(&memoryCardAccess{root: root})
	binding.Snapshot["portal-2"] = "Live-Portal"
	if _, err := l1.WriteContextCard(t.Context(), cardInput(), binding, "trace", nil); categoryOfCard(err) !=
		l1.CardRejectedCollision {
		t.Fatalf("got %v, want a collision", err)
	}
	if got := readCard(t, root); got != old {
		t.Error("the collision changed the old card")
	}
}

func checkCardSanitizedCollision(t *testing.T, root, old string) {
	t.Helper()
	binding := cardBinding(&memoryCardAccess{root: root})
	binding.Snapshot["portal-1"] = "live_portal"
	binding.Snapshot["portal-2"] = "live.portal"
	input := cardInput()
	input.Alias = "live_portal"
	if _, err := l1.WriteContextCard(t.Context(), input, binding, "trace", nil); categoryOfCard(err) !=
		l1.CardRejectedCollision {
		t.Fatalf("got %v, want a collision", err)
	}
	if got := readCard(t, root); got != old {
		t.Error("the sanitized collision changed the old card")
	}
}

func checkCardReadFailure(t *testing.T, root, old string) {
	t.Helper()
	access := &memoryCardAccess{root: root, readErr: errors.New("read fault")}
	_, err := l1.WriteContextCard(t.Context(), cardInput(), cardBinding(access), "trace", nil)
	if categoryOfCard(err) != l1.CardRejectedStore {
		t.Fatalf("got %v, want a store failure", err)
	}
	if got := readCard(t, root); got != old {
		t.Error("a read fault changed the old card")
	}
}

func checkCardWriteFailure(t *testing.T, root, old string) {
	t.Helper()
	access := &memoryCardAccess{root: root, writeErr: errors.New("write fault")}
	_, err := l1.WriteContextCard(t.Context(), cardInput(), cardBinding(access), "trace", nil)
	if categoryOfCard(err) != l1.CardRejectedStore {
		t.Fatalf("got %v, want a store failure", err)
	}
	if got := readCard(t, root); got != old {
		t.Error("a write fault changed the old card")
	}
}

func checkCardInvalidStack(t *testing.T, root string) {
	t.Helper()
	input := cardInput()
	input.TechStack = []string{"Go\nInjected"}
	access := &memoryCardAccess{root: root}
	if _, err := l1.WriteContextCard(t.Context(), input, cardBinding(access), "trace", nil); categoryOfCard(err) !=
		l1.CardRejectedInvalid {
		t.Fatalf("got %v, want an invalid input", err)
	}
	if access.writes != 0 {
		t.Error("an invalid input reached the store")
	}
}

func categoryOfCard(err error) string {
	category, describeErr := l1.DescribeContextCardError(err)
	if describeErr != nil {
		return ""
	}
	return category
}

func TestSlogContextCardRecordsAreRedacted(t *testing.T) {
	var buffer bytes.Buffer
	observer := l1.SlogContextCardObserver{Logger: slog.New(slog.NewJSONHandler(&buffer, nil))}
	observer.ContextCardChanged(l1.ContextCardRecord{
		TraceID: "trace-card", PortalID: "portal-1", Outcome: "context_card.updated",
	})
	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buffer.Bytes()), &record); err != nil {
		t.Fatal(err)
	}
	if record["msg"] != "context_card.updated" || record["level"] != "INFO" ||
		record["trace_id"] != "trace-card" || record["portal_id"] != "portal-1" {
		t.Errorf("got %v, want the correlated card record", record)
	}
	if bytes.Contains(buffer.Bytes(), []byte("Portals/")) || bytes.Contains(buffer.Bytes(), []byte("notes")) {
		t.Error("a card record carries a path or notes")
	}
}

package journalstore

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
)

func TestPortalBindingReadsLatestRow(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{
		"portal": "docs", "generation": 2, "grant_id": "grant-1",
		"file_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"expires_at":  time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).Format(time.RFC3339Nano),
	})
	input := appendInput("binding-1", "trace-1")
	input.ActionType, input.Payload = daemon.EventRequestPortalBound, payload
	if _, err := store.AppendInputs(context.Background(), []l1.JournalInput{input}); err != nil {
		t.Fatal(err)
	}
	binding, found, err := store.PortalBinding(context.Background(),
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "docs")
	if err != nil || !found || binding.Generation != 2 || binding.Alias != "docs" {
		t.Fatalf("binding = %+v, found=%t, err=%v", binding, found, err)
	}
	none, found, err := store.PortalBinding(context.Background(),
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "other")
	if err != nil || found || none.Alias != "" {
		t.Fatalf("other = %+v, found=%t, err=%v", none, found, err)
	}
}

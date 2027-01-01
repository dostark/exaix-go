package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func clientToken(t *testing.T, stdout string) string {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSuffix(stdout, "\n"), "\n") {
		if token, ok := strings.CutPrefix(line, "token: "); ok && token != "" {
			return token
		}
	}
	t.Fatalf("create output has no token line: %q", stdout)
	return ""
}

func TestExactlClientCreateListRevoke(t *testing.T) {
	binary := buildBinary(t)
	db := filepath.Join(t.TempDir(), "journal.db")
	refused := runExactl(t, binary, "client", "create", "--db", db, "--client-id=-foo",
		"--principal", "principal-1", "--tenant", "tenant-1", "--role", "requester")
	if refused.code != wantUsage || !strings.HasPrefix(refused.stderr, "usage: exactl client ") ||
		refused.stdout != "" {
		t.Fatalf("leading-dash create = %+v, want usage failure without output", refused)
	}
	empty := runExactl(t, binary, "client", "list", "--db", db)
	if empty.code != wantOK || strings.Contains(empty.stdout, "-foo") {
		t.Fatalf("list after refused create = %+v, want no leading-dash row", empty)
	}
	token := exactlCreateClient(t, binary, db)
	exactlListClient(t, binary, db, token)
	assertExactlClientToken(t, db, token, true)
	exactlRevokeClient(t, binary, db)
	assertExactlClientToken(t, db, token, false)
}

func exactlCreateClient(t *testing.T, binary, db string) string {
	t.Helper()
	createArgs := []string{
		"client", "create", "--db", db,
		"--client-id", "webhook-1", "--principal", "principal-1",
		"--tenant", "tenant-1", "--role", "requester",
	}
	created := runExactl(t, binary, createArgs...)
	if created.code != wantOK {
		t.Fatalf("create = %+v, want success", created)
	}
	token := clientToken(t, created.stdout)
	if strings.Count(created.stdout, token) != 1 || strings.Contains(created.stderr, token) {
		t.Fatalf("token leaked or repeated: stdout=%q stderr=%q", created.stdout, created.stderr)
	}
	if !strings.Contains(created.stdout, "client_id: webhook-1\n") ||
		!strings.Contains(created.stdout, "role: requester\n") {
		t.Fatalf("create output = %q", created.stdout)
	}
	duplicate := runExactl(t, binary, createArgs...)
	if duplicate.code != wantInvalid || !strings.Contains(duplicate.stderr, clientExistsText) ||
		strings.Contains(duplicate.stdout+duplicate.stderr, token) {
		t.Fatalf("duplicate create = %+v, want client_exists failure without token", duplicate)
	}
	return token
}

func exactlListClient(t *testing.T, binary, db, token string) {
	t.Helper()
	listed := runExactl(t, binary, "client", "list", "--db", db)
	if listed.code != wantOK || !strings.Contains(listed.stdout, "client_id=webhook-1") ||
		!strings.Contains(listed.stdout, "role=requester") || strings.Contains(listed.stdout, token) {
		t.Fatalf("list = %+v", listed)
	}
}

func assertExactlClientToken(t *testing.T, db, token string, wantOK bool) {
	t.Helper()
	store, err := journalstore.Open(db, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	_, ok, authErr := store.AuthenticateRegisteredClient(context.Background(), token)
	if authErr != nil || ok != wantOK {
		t.Fatalf("authenticate ok=%t, want %t, err=%v", ok, wantOK, authErr)
	}
}

func exactlRevokeClient(t *testing.T, binary, db string) {
	t.Helper()
	revoked := runExactl(t, binary, "client", "revoke", "--db", db, "webhook-1")
	if revoked.code != wantOK || !strings.Contains(revoked.stdout, "webhook-1") {
		t.Fatalf("revoke = %+v", revoked)
	}
	verified := runExactl(t, binary, "log", "verify", "--db", db)
	if verified.code != wantOK || !strings.Contains(verified.stdout, "OK: true") {
		t.Fatalf("log verify after revoke = %+v", verified)
	}
	absent := runExactl(t, binary, "client", "revoke", "--db", db, "client-absent")
	if absent.code != wantInvalid || !strings.Contains(absent.stderr, clientNotFoundText) {
		t.Fatalf("revoke absent = %+v, want client_not_found failure", absent)
	}
}

func TestExactlClientUsageErrors(t *testing.T) {
	binary := buildBinary(t)
	db := filepath.Join(t.TempDir(), "journal.db")
	bogus := []string{
		"client", "create", "--db", db, "--client-id", "c1", "--principal", "p1",
		"--tenant", "t1", "--role", "requester", "--bogus", "x",
	}
	cases := [][]string{
		{"client", "create", "--db", db, "--client-id", "c1", "--principal", "p1", "--tenant", "t1"},
		{"client", "create", "--db", db, "--client-id", "c1", "--principal", "p1", "--tenant", "t1", "--role", "owner"},
		bogus,
		{"client", "list"},
		{"client", "revoke", "--db", db},
	}
	for _, args := range cases {
		got := runExactl(t, binary, args...)
		if got.code != wantUsage || !strings.HasPrefix(got.stderr, "usage: exactl client ") || got.stdout != "" {
			t.Fatalf("args %v result = %+v, want usage failure", args, got)
		}
	}
}

func TestExactlClientCreateMigratesPre290Journal(t *testing.T) {
	binary := buildBinary(t)
	db := copyJournal(t)
	created := runExactl(t, binary,
		"client", "create", "--db", db, "--client-id", "legacy-1",
		"--principal", "principal-9", "--tenant", "tenant-9", "--role", "admin")
	if created.code != wantOK {
		t.Fatalf("create on pre-290 journal = %+v", created)
	}
	token := clientToken(t, created.stdout)
	store, err := journalstore.Open(db, journalstore.Options{JournalMode: leaf.SqliteJournalWAL})
	if err != nil {
		t.Fatal(err)
	}
	got, ok, authErr := store.AuthenticateRegisteredClient(context.Background(), token)
	if authErr != nil || !ok || got.ClientID != "legacy-1" || got.Role != journalstore.ClientRoleAdmin {
		t.Fatalf("authenticate = %+v, ok=%t, err=%v", got, ok, authErr)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	verified := runExactl(t, binary, "log", "verify", "--db", db)
	if verified.code != wantOK || !strings.Contains(verified.stdout, "OK: true") {
		t.Fatalf("log verify on migrated journal = %+v", verified)
	}
}

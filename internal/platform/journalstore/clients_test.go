package journalstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

func openClientsStore(t *testing.T, path string, create bool, logger *slog.Logger) *Store {
	t.Helper()
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, Create: create, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func clientsStorePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "journal.db")
}

func ensureClientsStore(t *testing.T) *Store {
	t.Helper()
	store := openClientsStore(t, clientsStorePath(t), true, nil)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

func createTestClient(t *testing.T, store *Store, clientID string, role ClientRole) (string, RegisteredClient) {
	t.Helper()
	token, client, err := store.CreateRegisteredClient(t.Context(), CreateRegisteredClientInput{
		ClientID: clientID, CanonicalPrincipal: "principal-1", TenantID: "tenant-1", Role: role,
	})
	if err != nil {
		t.Fatal(err)
	}
	return token, client
}

func userVersion(t *testing.T, store *Store) int {
	t.Helper()
	version, err := readUserVersion(t.Context(), store.db)
	if err != nil {
		t.Fatal(err)
	}
	return version
}

func clientsTableCount(t *testing.T, store *Store) int64 {
	t.Helper()
	var count int64
	err := store.db.QueryRowContext(t.Context(),
		"SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?", clientsTable).Scan(&count)
	if err != nil {
		t.Fatal(err)
	}
	return count
}

func TestRegisteredClientTokenAuthenticates(t *testing.T) {
	store := ensureClientsStore(t)
	token, client := createTestClient(t, store, "client-1", ClientRoleRequester)

	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 32 {
		t.Fatalf("token decodes to %d bytes with error %v, want 32 bytes", len(raw), err)
	}
	var stored string
	err = store.db.QueryRowContext(t.Context(),
		"SELECT token_sha256 FROM registered_clients WHERE client_id = ?", client.ClientID).Scan(&stored)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(token))
	if stored != hex.EncodeToString(sum[:]) {
		t.Fatalf("stored token hash = %q, want SHA-256 of the presented token", stored)
	}
	if stored == token {
		t.Fatal("the plaintext token was stored")
	}

	got, ok, authErr := store.AuthenticateRegisteredClient(t.Context(), token)
	if authErr != nil || !ok {
		t.Fatalf("authenticate = %+v, ok=%t, err=%v", got, ok, authErr)
	}
	if got.ClientID != "client-1" || got.CanonicalPrincipal != leaf.SubjectID("principal-1") ||
		got.TenantID != leaf.TenantID("tenant-1") || got.Role != ClientRoleRequester || got.RevokedAt != nil {
		t.Fatalf("authenticated client = %+v", got)
	}
}

func TestRegisteredClientRevokedTokenDenied(t *testing.T) {
	var logs bytes.Buffer
	store := openClientsStore(t, clientsStorePath(t), true, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	token, client := createTestClient(t, store, "client-revoked", ClientRoleReviewer)

	revoked, revokedNow, err := store.RevokeClient(t.Context(), client.ClientID)
	if err != nil || !revokedNow || revoked.ClientID != client.ClientID || revoked.RevokedAt == nil {
		t.Fatalf("revoke = %+v, now=%t, err=%v", revoked, revokedNow, err)
	}
	if _, ok, authErr := store.AuthenticateRegisteredClient(t.Context(), token); authErr != nil || ok {
		t.Fatalf("revoked token authenticate ok=%t, err=%v", ok, authErr)
	}
	again, againNow, err := store.RevokeClient(t.Context(), client.ClientID)
	if err != nil || againNow || again.RevokedAt == nil {
		t.Fatalf("second revoke = %+v, now=%t, err=%v", again, againNow, err)
	}
	unknown, unknownNow, err := store.RevokeClient(t.Context(), "client-absent")
	if err != nil || unknownNow || unknown.ClientID != "" {
		t.Fatalf("unknown revoke = %+v, now=%t, err=%v", unknown, unknownNow, err)
	}
	assertRevokeRecord(t, logs.String(), client.ClientID, token)
}

func assertRevokeRecord(t *testing.T, text, clientID, token string) {
	t.Helper()
	if strings.Count(text, EventClientTokenRevoked) != 1 {
		t.Fatalf("revoke event count in %q, want one %q record", text, EventClientTokenRevoked)
	}
	if !strings.Contains(text, clientID) || strings.Contains(text, token) {
		t.Fatalf("revoke record leaks the token or lacks the client id: %q", text)
	}
	sum := sha256.Sum256([]byte(token))
	if strings.Contains(text, hex.EncodeToString(sum[:])) {
		t.Fatalf("revoke record leaks the token hash: %q", text)
	}
}

func TestRegisteredClientUnknownAndMalformedTokensDenied(t *testing.T) {
	store := ensureClientsStore(t)
	token, _ := createTestClient(t, store, "client-known", ClientRoleAdmin)
	flipped := token[:len(token)-1] + "A"
	if token[len(token)-1] == 'A' {
		flipped = token[:len(token)-1] + "B"
	}
	cases := map[string]string{
		"empty":               "",
		"short":               "abc",
		"unknown valid shape": strings.Repeat("A", 43),
		"flipped token":       flipped,
	}
	for name, candidate := range cases {
		t.Run(name, func(t *testing.T) {
			got, ok, err := store.AuthenticateRegisteredClient(t.Context(), candidate)
			if err != nil || ok || got.ClientID != "" {
				t.Fatalf("authenticate = %+v, ok=%t, err=%v", got, ok, err)
			}
		})
	}
}

func TestCreateRegisteredClientRejectsInvalidInput(t *testing.T) {
	store := ensureClientsStore(t)
	valid := CreateRegisteredClientInput{
		ClientID: "client-valid", CanonicalPrincipal: "principal-1", TenantID: "tenant-1", Role: ClientRoleRequester,
	}
	cases := []struct {
		name   string
		mutate func(*CreateRegisteredClientInput)
	}{
		{"empty client id", func(in *CreateRegisteredClientInput) { in.ClientID = "" }},
		{"client id with space", func(in *CreateRegisteredClientInput) { in.ClientID = "client one" }},
		{"empty principal", func(in *CreateRegisteredClientInput) { in.CanonicalPrincipal = "" }},
		{"padded principal", func(in *CreateRegisteredClientInput) { in.CanonicalPrincipal = " principal-1" }},
		{"empty tenant", func(in *CreateRegisteredClientInput) { in.TenantID = "" }},
		{"unknown role", func(in *CreateRegisteredClientInput) { in.Role = ClientRole("owner") }},
		{"empty role", func(in *CreateRegisteredClientInput) { in.Role = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := valid
			tc.mutate(&input)
			_, _, err := store.CreateRegisteredClient(t.Context(), input)
			if !errors.Is(err, l1.ErrInvalidJournalInput) {
				t.Fatalf("create error = %v, want invalid journal input", err)
			}
		})
	}
}

func TestCreateRegisteredClientRejectsLeadingDashClientID(t *testing.T) {
	store := ensureClientsStore(t)
	for _, clientID := range []string{"-foo", "-", "--"} {
		t.Run(clientID, func(t *testing.T) {
			assertLeadingDashRefused(t, store, clientID)
		})
	}
	assertInteriorDashClientRoundTrip(t, store)
	assertLegacyLeadingDashFailsClosed(t)
}

func assertLeadingDashRefused(t *testing.T, store *Store, clientID string) {
	t.Helper()
	token, _, err := store.CreateRegisteredClient(t.Context(), CreateRegisteredClientInput{
		ClientID: clientID, CanonicalPrincipal: "principal-1", TenantID: "tenant-1",
		Role: ClientRoleRequester,
	})
	if token != "" || !errors.Is(err, l1.ErrInvalidJournalInput) {
		t.Fatalf("create %q token=%q err=%v, want invalid journal input", clientID, token, err)
	}
	_, revokedNow, err := store.RevokeClient(t.Context(), clientID)
	if revokedNow || !errors.Is(err, l1.ErrInvalidJournalInput) {
		t.Fatalf("revoke %q err=%v, want invalid journal input", clientID, err)
	}
	_, err = parseRegisteredClient(clientID, "principal-1", "tenant-1", "requester", sql.NullString{})
	if KindOf(err) != StoreSchemaRefused {
		t.Fatalf("parse %q err=%v, want schema refused", clientID, err)
	}
}

func assertInteriorDashClientRoundTrip(t *testing.T, store *Store) {
	t.Helper()
	token, client := createTestClient(t, store, "a-b", ClientRoleRequester)
	got, ok, authErr := store.AuthenticateRegisteredClient(t.Context(), token)
	if authErr != nil || !ok || got.ClientID != "a-b" {
		t.Fatalf("interior-dash authenticate = %+v ok=%t err=%v", got, ok, authErr)
	}
	revoked, revokedNow, revokeErr := store.RevokeClient(t.Context(), client.ClientID)
	if revokeErr != nil || !revokedNow || revoked.ClientID != "a-b" {
		t.Fatalf("interior-dash revoke = %+v now=%t err=%v", revoked, revokedNow, revokeErr)
	}
	if _, ok, authErr = store.AuthenticateRegisteredClient(t.Context(), token); authErr != nil || ok {
		t.Fatalf("revoked interior-dash authenticate ok=%t err=%v", ok, authErr)
	}
}

func assertLegacyLeadingDashFailsClosed(t *testing.T) {
	t.Helper()
	legacy := ensureClientsStore(t)
	legacyToken, genErr := generateClientToken()
	if genErr != nil {
		t.Fatal(genErr)
	}
	if _, err := legacy.db.ExecContext(t.Context(), clientsInsertSQL,
		"-foo", clientTokenHash(legacyToken), "principal-1", "tenant-1", "requester"); err != nil {
		t.Fatal(err)
	}
	_, ok, err := legacy.AuthenticateRegisteredClient(t.Context(), legacyToken)
	if ok || KindOf(err) != StoreSchemaRefused {
		t.Fatalf("legacy leading-dash authenticate ok=%t err=%v, want schema refused", ok, err)
	}
	if _, err := legacy.ListRegisteredClients(t.Context()); KindOf(err) != StoreSchemaRefused {
		t.Fatalf("legacy leading-dash list err=%v, want schema refused", err)
	}
}

func TestCreateRegisteredClientRejectsDuplicateClientID(t *testing.T) {
	store := ensureClientsStore(t)
	createTestClient(t, store, "client-duplicate", ClientRoleRequester)
	_, _, err := store.CreateRegisteredClient(t.Context(), CreateRegisteredClientInput{
		ClientID: "client-duplicate", CanonicalPrincipal: "principal-2", TenantID: "tenant-1", Role: ClientRoleAdmin,
	})
	if !errors.Is(err, ErrRegisteredClientExists) {
		t.Fatalf("duplicate create error = %v, want %v", err, ErrRegisteredClientExists)
	}
}

func TestPre290JournalMigratesAdditively(t *testing.T) {
	ctx := context.Background()
	path := copyReferenceJournal(t)
	store := openClientsStore(t, path, true, nil)
	assertClientsMigrationState(t, store, 0, 0)
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	assertClientsMigrationState(t, store, 1, 1)
	rows, err := store.ChainRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != journalRows || !l1.VerifyJournalChain(rows).OK {
		t.Fatalf("historical rows = %d, want %d intact rows", len(rows), journalRows)
	}
	token, client := createTestClient(t, store, "client-migrated", ClientRoleClientGuestApprover)
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openClientsStore(t, path, false, nil)
	if err = reopened.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	assertClientsMigrationState(t, reopened, 1, 1)
	assertAuthenticatedClient(t, reopened, token, client.ClientID, ClientRoleClientGuestApprover)
}

func assertClientsMigrationState(t *testing.T, store *Store, wantVersion int, wantTables int64) {
	t.Helper()
	if version := userVersion(t, store); version != wantVersion {
		t.Fatalf("user_version = %d, want %d", version, wantVersion)
	}
	if count := clientsTableCount(t, store); count != wantTables {
		t.Fatalf("clients tables = %d, want %d", count, wantTables)
	}
}

func assertAuthenticatedClient(
	t *testing.T, store *Store, token, clientID string, role ClientRole,
) {
	t.Helper()
	got, ok, err := store.AuthenticateRegisteredClient(t.Context(), token)
	if err != nil || !ok || got.ClientID != clientID || got.Role != role {
		t.Fatalf("authenticate = %+v, ok=%t, err=%v", got, ok, err)
	}
}

func TestEnsureSchemaRefusesNewerUserVersion(t *testing.T) {
	store := ensureClientsStore(t)
	token, _ := createTestClient(t, store, "client-newer", ClientRoleRequester)
	if _, err := store.db.ExecContext(t.Context(), "PRAGMA main.user_version = 2"); err != nil {
		t.Fatal(err)
	}
	if kind := KindOf(store.EnsureSchema(t.Context())); kind != StoreSchemaRefused {
		t.Fatalf("EnsureSchema kind = %q, want %q", kind, StoreSchemaRefused)
	}
	if _, _, err := store.AuthenticateRegisteredClient(t.Context(), token); KindOf(err) != StoreSchemaRefused {
		t.Fatalf("authenticate error = %v, want schema refused", err)
	}
}

func TestEnsureSchemaRefusesTamperedClientsDefinition(t *testing.T) {
	cases := map[string][]string{
		"missing column": {
			"DROP TABLE registered_clients",
			"CREATE TABLE registered_clients (client_id TEXT PRIMARY KEY, token_sha256 TEXT NOT NULL UNIQUE, " +
				"canonical_principal TEXT NOT NULL, tenant_id TEXT NOT NULL, role TEXT NOT NULL)",
		},
		"extra column": {
			"ALTER TABLE registered_clients ADD COLUMN extra TEXT",
		},
		"token uniqueness dropped": {
			"DROP TABLE registered_clients",
			"CREATE TABLE registered_clients (client_id TEXT PRIMARY KEY, token_sha256 TEXT NOT NULL, " +
				"canonical_principal TEXT NOT NULL, tenant_id TEXT NOT NULL, role TEXT NOT NULL, revoked_at TEXT)",
		},
		"extra unique index": {
			"CREATE UNIQUE INDEX registered_clients_tenant_unique ON registered_clients(tenant_id)",
		},
		"trigger": {
			"CREATE TRIGGER registered_clients_after AFTER INSERT ON registered_clients BEGIN SELECT 1; END",
		},
	}
	for name, statements := range cases {
		t.Run(name, func(t *testing.T) {
			store := ensureClientsStore(t)
			token, _ := createTestClient(t, store, "client-tampered", ClientRoleRequester)
			for _, statement := range statements {
				if _, err := store.db.ExecContext(t.Context(), statement); err != nil {
					t.Fatal(err)
				}
			}
			if kind := KindOf(store.EnsureSchema(t.Context())); kind != StoreSchemaRefused {
				t.Fatalf("EnsureSchema kind = %q, want %q", kind, StoreSchemaRefused)
			}
			if _, _, err := store.AuthenticateRegisteredClient(t.Context(), token); KindOf(err) != StoreSchemaRefused {
				t.Fatalf("authenticate error = %v, want schema refused", err)
			}
		})
	}
}

func TestAuthenticateFailsClosedOnAbsentClientsTable(t *testing.T) {
	ctx := context.Background()
	path := copyReferenceJournal(t)
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	_, _, authErr := store.AuthenticateRegisteredClient(ctx, strings.Repeat("A", 43))
	if KindOf(authErr) != StoreSchemaRefused {
		t.Fatalf("authenticate error = %v, want schema refused", authErr)
	}
	if _, listErr := store.ListRegisteredClients(ctx); KindOf(listErr) != StoreSchemaRefused {
		t.Fatalf("list error = %v, want schema refused", listErr)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}

	query, err := OpenQuery(ctx, path, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = query.Close() }()
	rows, err := query.ChainRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != journalRows {
		t.Fatalf("read-only rows = %d, want %d", len(rows), journalRows)
	}
}

func TestRevokePreservesHistoricalJournal(t *testing.T) {
	ctx := context.Background()
	path := copyReferenceJournal(t)
	store := openClientsStore(t, path, true, nil)
	if err := store.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := store.ChainRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	token, client := createTestClient(t, store, "client-history", ClientRoleReviewer)
	listed, err := store.ListRegisteredClients(ctx)
	if err != nil || len(listed) != 1 || listed[0].ClientID != client.ClientID {
		t.Fatalf("list = %+v, err=%v", listed, err)
	}
	if _, _, err = store.RevokeClient(ctx, client.ClientID); err != nil {
		t.Fatal(err)
	}
	after, err := store.ChainRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) || !l1.VerifyJournalChain(after).OK {
		t.Fatalf("historical rows after revoke = %d, want %d intact rows", len(after), len(before))
	}
	listed, err = store.ListRegisteredClients(ctx)
	if err != nil || len(listed) != 1 || listed[0].RevokedAt == nil {
		t.Fatalf("list after revoke = %+v, err=%v", listed, err)
	}
	if _, ok, authErr := store.AuthenticateRegisteredClient(ctx, token); authErr != nil || ok {
		t.Fatalf("revoked token authenticate ok=%t, err=%v", ok, authErr)
	}
}

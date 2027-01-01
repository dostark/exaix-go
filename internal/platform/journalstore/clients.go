package journalstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"modernc.org/sqlite"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

// EventClientTokenRevoked is the log record of one revoked registered client token.
const EventClientTokenRevoked = "client.token.revoked"

const (
	clientsTable             = "registered_clients"
	clientsSchemaVersion     = 1
	clientTokenBytes         = 32
	maxClientIdentifierBytes = 512
	sqliteConstraintCode     = 19
	fieldClientID            = "client_id"
	fieldClientRole          = "role"
	clientsCreateSQL         = `CREATE TABLE IF NOT EXISTS registered_clients (
  client_id TEXT PRIMARY KEY,
  token_sha256 TEXT NOT NULL UNIQUE,
  canonical_principal TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  role TEXT NOT NULL CHECK (role IN ('requester', 'reviewer', 'admin', 'client_guest_approver')),
  revoked_at TEXT
)`
	clientsVersionSQL       = "PRAGMA main.user_version = 1"
	clientsUserVersionQuery = "PRAGMA main.user_version"
	clientsUniqueIndexQuery = `SELECT name FROM pragma_index_list(?) WHERE "unique" = 1 AND origin = 'u'`
	clientsExtraUniqueQuery = `SELECT count(*) FROM pragma_index_list(?) ` +
		`WHERE "unique" = 1 AND origin NOT IN ('pk', 'u')`
	clientsInsertSQL = "INSERT INTO registered_clients " +
		"(client_id, token_sha256, canonical_principal, tenant_id, role, revoked_at) VALUES (?, ?, ?, ?, ?, NULL)"
	clientsByTokenSQL = "SELECT client_id, token_sha256, canonical_principal, tenant_id, role, revoked_at " +
		"FROM registered_clients WHERE token_sha256 = ?"
	clientsByIDSQL = "SELECT client_id, canonical_principal, tenant_id, role, revoked_at " +
		"FROM registered_clients WHERE client_id = ?"
	clientsListSQL = "SELECT client_id, canonical_principal, tenant_id, role, revoked_at " +
		"FROM registered_clients ORDER BY client_id"
	clientsRevokeSQL = "UPDATE registered_clients SET revoked_at = ? WHERE client_id = ? AND revoked_at IS NULL"
)

// ErrRegisteredClientExists reports a client id that is already registered.
var ErrRegisteredClientExists = errors.New("registered_client_exists")

// ClientRole is the access role of one registered client.
type ClientRole string

// The closed client roles.
const (
	ClientRoleRequester           ClientRole = "requester"
	ClientRoleReviewer            ClientRole = "reviewer"
	ClientRoleAdmin               ClientRole = "admin"
	ClientRoleClientGuestApprover ClientRole = "client_guest_approver"
)

// Valid reports whether the role is one of the closed client roles.
func (r ClientRole) Valid() bool {
	switch r {
	case ClientRoleRequester, ClientRoleReviewer, ClientRoleAdmin, ClientRoleClientGuestApprover:
		return true
	default:
		return false
	}
}

// ParseClientRole validates one client role.
func ParseClientRole(raw string) (ClientRole, error) {
	role := ClientRole(raw)
	if !role.Valid() {
		return "", fmt.Errorf("%w: invalid client role", l1.ErrInvalidJournalInput)
	}
	return role, nil
}

// RegisteredClient is one registered client row without token material.
type RegisteredClient struct {
	ClientID           string
	CanonicalPrincipal leaf.SubjectID
	TenantID           leaf.TenantID
	Role               ClientRole
	RevokedAt          *time.Time
}

// CreateRegisteredClientInput carries the operator-selected client identity.
type CreateRegisteredClientInput struct {
	ClientID           string
	CanonicalPrincipal string
	TenantID           string
	Role               ClientRole
}

// CreateRegisteredClient stores a fresh 32-byte token as its SHA-256 hash and returns the token once.
func (s *Store) CreateRegisteredClient(
	ctx context.Context, input CreateRegisteredClientInput,
) (string, RegisteredClient, error) {
	principal, tenant, err := validateCreateClientInput(input)
	if err != nil {
		return "", RegisteredClient{}, err
	}
	if useErr := s.validateClientsForUse(ctx); useErr != nil {
		return "", RegisteredClient{}, useErr
	}
	token, genErr := generateClientToken()
	if genErr != nil {
		return "", RegisteredClient{}, failure(ctx, genErr, StoreWriteFailed)
	}
	tx, beginErr := s.db.BeginTx(ctx, nil)
	if beginErr != nil {
		return "", RegisteredClient{}, failure(ctx, beginErr, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	_, insertErr := tx.ExecContext(ctx, clientsInsertSQL,
		input.ClientID, clientTokenHash(token), string(principal), string(tenant), string(input.Role))
	if insertErr != nil {
		if isConstraintError(insertErr) {
			return "", RegisteredClient{}, ErrRegisteredClientExists
		}
		return "", RegisteredClient{}, failure(ctx, insertErr, StoreWriteFailed)
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return "", RegisteredClient{}, failure(ctx, commitErr, StoreWriteFailed)
	}
	client := RegisteredClient{
		ClientID: input.ClientID, CanonicalPrincipal: principal, TenantID: tenant, Role: input.Role,
	}
	return token, client, nil
}

// AuthenticateRegisteredClient resolves one bearer token in constant time. An unknown, malformed or
// revoked token returns no client and no error. A refused clients schema returns an error.
func (s *Store) AuthenticateRegisteredClient(ctx context.Context, token string) (RegisteredClient, bool, error) {
	if useErr := s.validateClientsForUse(ctx); useErr != nil {
		return RegisteredClient{}, false, useErr
	}
	if !validClientTokenShape(token) {
		return RegisteredClient{}, false, nil
	}
	sum := sha256.Sum256([]byte(token))
	var clientID, storedHash, principal, tenant, role string
	var revoked sql.NullString
	err := s.db.QueryRowContext(ctx, clientsByTokenSQL, hex.EncodeToString(sum[:])).
		Scan(&clientID, &storedHash, &principal, &tenant, &role, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return RegisteredClient{}, false, nil
	}
	if err != nil {
		return RegisteredClient{}, false, failure(ctx, err, StoreSchemaRefused)
	}
	stored, decodeErr := hex.DecodeString(storedHash)
	if decodeErr != nil || len(stored) != sha256.Size ||
		subtle.ConstantTimeCompare(sum[:], stored) != 1 {
		if decodeErr != nil {
			return RegisteredClient{}, false, failure(ctx, decodeErr, StoreSchemaRefused)
		}
		return RegisteredClient{}, false, nil
	}
	client, parseErr := parseRegisteredClient(clientID, principal, tenant, role, revoked)
	if parseErr != nil {
		return RegisteredClient{}, false, parseErr
	}
	if client.RevokedAt != nil {
		return RegisteredClient{}, false, nil
	}
	return client, true, nil
}

// RevokeClient sets revoked_at for one client. It reports the row and whether this call revoked it.
func (s *Store) RevokeClient(
	ctx context.Context, clientID string,
) (RegisteredClient, bool, error) {
	if !validClientIdentifier(clientID) {
		return RegisteredClient{}, false, invalidClientInput("invalid client id")
	}
	if useErr := s.validateClientsForUse(ctx); useErr != nil {
		return RegisteredClient{}, false, useErr
	}
	tx, beginErr := s.db.BeginTx(ctx, nil)
	if beginErr != nil {
		return RegisteredClient{}, false, failure(ctx, beginErr, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	result, execErr := tx.ExecContext(ctx, clientsRevokeSQL,
		time.Now().UTC().Format(time.RFC3339Nano), clientID)
	if execErr != nil {
		return RegisteredClient{}, false, failure(ctx, execErr, StoreWriteFailed)
	}
	affected, countErr := result.RowsAffected()
	if countErr != nil {
		return RegisteredClient{}, false, failure(ctx, countErr, StoreWriteFailed)
	}
	client, found, fetchErr := queryRegisteredClientByID(ctx, tx, clientID)
	if fetchErr != nil {
		return RegisteredClient{}, false, fetchErr
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return RegisteredClient{}, false, failure(ctx, commitErr, StoreWriteFailed)
	}
	if !found {
		return client, false, nil
	}
	if affected == 1 {
		s.records.log.Info(EventClientTokenRevoked,
			fieldClientID, client.ClientID, fieldClientRole, string(client.Role))
		return client, true, nil
	}
	return client, false, nil
}

// ListRegisteredClients returns every registered client in client id order without token material.
func (s *Store) ListRegisteredClients(ctx context.Context) ([]RegisteredClient, error) {
	if useErr := s.validateClientsForUse(ctx); useErr != nil {
		return nil, useErr
	}
	rows, err := s.db.QueryContext(ctx, clientsListSQL)
	if err != nil {
		return nil, failure(ctx, err, StoreSchemaRefused)
	}
	defer func() { _ = rows.Close() }()
	clients := make([]RegisteredClient, 0)
	for rows.Next() {
		client, scanErr := scanRegisteredClientRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		clients = append(clients, client)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, failure(ctx, rowsErr, StoreSchemaRefused)
	}
	return clients, nil
}

func queryRegisteredClientByID(
	ctx context.Context, queryer schemaQueryer, clientID string,
) (RegisteredClient, bool, error) {
	var storedID, principal, tenant, role string
	var revoked sql.NullString
	err := queryer.QueryRowContext(ctx, clientsByIDSQL, clientID).
		Scan(&storedID, &principal, &tenant, &role, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return RegisteredClient{}, false, nil
	}
	if err != nil {
		return RegisteredClient{}, false, failure(ctx, err, StoreSchemaRefused)
	}
	client, parseErr := parseRegisteredClient(storedID, principal, tenant, role, revoked)
	return client, parseErr == nil, parseErr
}

func scanRegisteredClientRow(rows *sql.Rows) (RegisteredClient, error) {
	var clientID, principal, tenant, role string
	var revoked sql.NullString
	if err := rows.Scan(&clientID, &principal, &tenant, &role, &revoked); err != nil {
		return RegisteredClient{}, storeError(StoreSchemaRefused)
	}
	return parseRegisteredClient(clientID, principal, tenant, role, revoked)
}

func parseRegisteredClient(
	clientID, principalRaw, tenantRaw, roleRaw string, revoked sql.NullString,
) (RegisteredClient, error) {
	if !validClientIdentifier(clientID) {
		return RegisteredClient{}, storeError(StoreSchemaRefused)
	}
	principal, err := leaf.ParseSubjectID(principalRaw)
	if err != nil || !validClientIdentifier(principalRaw) {
		return RegisteredClient{}, storeError(StoreSchemaRefused)
	}
	tenant, err := leaf.ParseTenantID(tenantRaw)
	if err != nil || !validClientIdentifier(tenantRaw) {
		return RegisteredClient{}, storeError(StoreSchemaRefused)
	}
	role, err := ParseClientRole(roleRaw)
	if err != nil {
		return RegisteredClient{}, storeError(StoreSchemaRefused)
	}
	client := RegisteredClient{
		ClientID: clientID, CanonicalPrincipal: principal, TenantID: tenant, Role: role,
	}
	if revoked.Valid {
		at, parseErr := time.Parse(time.RFC3339Nano, revoked.String)
		if parseErr != nil {
			return RegisteredClient{}, storeError(StoreSchemaRefused)
		}
		client.RevokedAt = &at
	}
	return client, nil
}

func validateCreateClientInput(
	input CreateRegisteredClientInput,
) (leaf.SubjectID, leaf.TenantID, error) {
	if !validClientIdentifier(input.ClientID) {
		return "", "", invalidClientInput("invalid client id")
	}
	principal, err := leaf.ParseSubjectID(input.CanonicalPrincipal)
	if err != nil || !validClientIdentifier(input.CanonicalPrincipal) {
		return "", "", invalidClientInput("invalid canonical principal")
	}
	tenant, err := leaf.ParseTenantID(input.TenantID)
	if err != nil || !validClientIdentifier(input.TenantID) {
		return "", "", invalidClientInput("invalid tenant id")
	}
	if !input.Role.Valid() {
		return "", "", invalidClientInput("invalid client role")
	}
	return principal, tenant, nil
}

func invalidClientInput(message string) error {
	return fmt.Errorf("%w: %s", l1.ErrInvalidJournalInput, message)
}

func validClientIdentifier(raw string) bool {
	if raw == "" || strings.HasPrefix(raw, "-") || len(raw) > maxClientIdentifierBytes || !utf8.ValidString(raw) {
		return false
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func generateClientToken() (string, error) {
	var raw [clientTokenBytes]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func validClientTokenShape(token string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(raw) == clientTokenBytes
}

func clientTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func isConstraintError(err error) bool {
	driverErr, ok := errors.AsType[*sqlite.Error](err)
	return ok && driverErr.Code()&sqlitePrimary == sqliteConstraintCode
}

func (s *Store) validateClientsForUse(ctx context.Context) error {
	return validateClientsForUse(ctx, s.db)
}

func validateClientsForUse(ctx context.Context, queryer schemaQueryer) error {
	version, err := readUserVersion(ctx, queryer)
	if err != nil {
		return err
	}
	if version != clientsSchemaVersion {
		return storeError(StoreSchemaRefused)
	}
	return checkClientsSchema(ctx, queryer)
}

func readUserVersion(ctx context.Context, queryer schemaQueryer) (int, error) {
	var version int
	err := queryer.QueryRowContext(ctx, clientsUserVersionQuery).Scan(&version)
	if err != nil {
		return 0, failure(ctx, err, StoreSchemaRefused)
	}
	return version, nil
}

// ensureClientsSchema migrates a version 0 journal additively and validates a version 1 journal.
func (s *Store) ensureClientsSchema(ctx context.Context) error {
	version, err := readUserVersion(ctx, s.db)
	if err != nil {
		return err
	}
	switch {
	case version < 0 || version > clientsSchemaVersion:
		return storeError(StoreSchemaRefused)
	case version == clientsSchemaVersion:
		return checkClientsSchema(ctx, s.db)
	}
	tx, beginErr := s.db.BeginTx(ctx, nil)
	if beginErr != nil {
		return failure(ctx, beginErr, StoreWriteFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if _, execErr := tx.ExecContext(ctx, clientsCreateSQL); execErr != nil {
		return failure(ctx, execErr, StoreWriteFailed)
	}
	if checkErr := checkClientsSchema(ctx, tx); checkErr != nil {
		return checkErr
	}
	if _, execErr := tx.ExecContext(ctx, clientsVersionSQL); execErr != nil {
		return failure(ctx, execErr, StoreWriteFailed)
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return failure(ctx, commitErr, StoreWriteFailed)
	}
	return nil
}

func checkClientsSchema(ctx context.Context, queryer schemaQueryer) error {
	var tables int64
	err := queryer.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?", clientsTable).Scan(&tables)
	if err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	if tables != 1 {
		return storeError(StoreSchemaRefused)
	}
	var definition string
	err = queryer.QueryRowContext(ctx, definitionQuery, clientsTable).Scan(&definition)
	if err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	upper := strings.ToUpper(strings.TrimSpace(definition))
	if strings.HasPrefix(upper, "CREATE VIRTUAL TABLE") || strings.Contains(upper, "WITHOUT ROWID") {
		return storeError(StoreSchemaRefused)
	}
	cols, colsErr := sqlitefile.TableColumns(ctx, queryer, clientsTable)
	if colsErr != nil {
		return failure(ctx, colsErr, StoreSchemaRefused)
	}
	if !slices.Equal(cols, expectedClientsColumns()) {
		return storeError(StoreSchemaRefused)
	}
	if countErr := refuseClientsCount(ctx, queryer, triggerQuery); countErr != nil {
		return countErr
	}
	if countErr := refuseClientsCount(ctx, queryer, clientsExtraUniqueQuery); countErr != nil {
		return countErr
	}
	return checkClientsTokenIndex(ctx, queryer)
}

func refuseClientsCount(ctx context.Context, queryer schemaQueryer, query string) error {
	var count int64
	if err := queryer.QueryRowContext(ctx, query, clientsTable).Scan(&count); err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	if count > 0 {
		return storeError(StoreSchemaRefused)
	}
	return nil
}

func checkClientsTokenIndex(ctx context.Context, queryer schemaQueryer) error {
	names, err := queryClientsUniqueIndexNames(ctx, queryer)
	if err != nil {
		return err
	}
	if len(names) != 1 || !strings.HasPrefix(names[0], "sqlite_autoindex_registered_clients_") {
		return storeError(StoreSchemaRefused)
	}
	rows, queryErr := queryer.QueryContext(ctx, "PRAGMA main.index_info('"+names[0]+"')")
	if queryErr != nil {
		return failure(ctx, queryErr, StoreSchemaRefused)
	}
	defer func() { _ = rows.Close() }()
	var columns []string
	for rows.Next() {
		var seqno, cid int
		var name string
		if scanErr := rows.Scan(&seqno, &cid, &name); scanErr != nil {
			return failure(ctx, scanErr, StoreSchemaRefused)
		}
		columns = append(columns, name)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return failure(ctx, rowsErr, StoreSchemaRefused)
	}
	if !slices.Equal(columns, []string{"token_sha256"}) {
		return storeError(StoreSchemaRefused)
	}
	return nil
}

func queryClientsUniqueIndexNames(ctx context.Context, queryer schemaQueryer) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, clientsUniqueIndexQuery, clientsTable)
	if err != nil {
		return nil, failure(ctx, err, StoreSchemaRefused)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if scanErr := rows.Scan(&name); scanErr != nil {
			return nil, failure(ctx, scanErr, StoreSchemaRefused)
		}
		names = append(names, name)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, failure(ctx, rowsErr, StoreSchemaRefused)
	}
	return names, nil
}

func expectedClientsColumns() []sqlitefile.TableColumn {
	return []sqlitefile.TableColumn{
		{Name: "client_id", PK: 1},
		{Name: "token_sha256", NotNull: true},
		{Name: "canonical_principal", NotNull: true},
		{Name: "tenant_id", NotNull: true},
		{Name: "role", NotNull: true},
		{Name: "revoked_at"},
	}
}

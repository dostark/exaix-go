package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	clientWord           = "client"
	clientCreateWord     = "create"
	clientListWord       = "list"
	clientRevokeWord     = "revoke"
	clientIDFlag         = "--client-id"
	clientPrincipalFlag  = "--principal"
	clientTenantFlag     = "--tenant"
	clientRoleFlag       = "--role"
	clientErrorPrefix    = "client error: "
	clientExistsText     = "client_exists"
	clientNotFoundText   = "client_not_found"
	clientCommandTimeout = 30 * time.Second
	clientCreateSyntax   = "exactl client create --db <path> --client-id <id> --principal <subject> " +
		"--tenant <id> --role <requester|reviewer|admin|client_guest_approver>"
	clientListSyntax      = "exactl client list --db <path>"
	clientRevokeSyntax    = "exactl client revoke --db <path> <client-id>"
	clientCreateUsageText = "usage: " + clientCreateSyntax
	clientListUsageText   = "usage: " + clientListSyntax
	clientRevokeUsageText = "usage: " + clientRevokeSyntax
	revokedMark           = "-"
	alreadyRevokedMark    = "already_revoked: "
	revokedMarkPrefix     = "revoked: "
	createdClientFormat   = "client_id: %s\ncanonical_principal: %s\ntenant_id: %s\nrole: %s\ntoken: %s"
	listedClientFormat    = "client_id=%s canonical_principal=%s tenant_id=%s role=%s revoked_at=%s"
)

type clientCommandOptions struct {
	db         string
	clientID   string
	principal  string
	tenant     string
	role       string
	parsedRole journalstore.ClientRole
	positional string
}

// runClientCreate registers one client and prints its token once on stdout.
func runClientCreate(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseClientCommandOptions(args, false)
	if !valid || opts.positional != "" || opts.db == "" || opts.clientID == "" ||
		opts.principal == "" || opts.tenant == "" || opts.role == "" || !opts.validIdentity() {
		return writeLine(stderr, clientCreateUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clientCommandTimeout)
	defer cancel()
	store, err := openClientStore(ctx, opts.db)
	if err != nil {
		return writeClientError(stderr, err, clientCreateUsageText)
	}
	defer func() { _ = store.Close() }()
	token, client, createErr := store.CreateRegisteredClient(ctx, journalstore.CreateRegisteredClientInput{
		ClientID: opts.clientID, CanonicalPrincipal: opts.principal, TenantID: opts.tenant, Role: opts.parsedRole,
	})
	if createErr != nil {
		return writeClientError(stderr, createErr, clientCreateUsageText)
	}
	text := fmt.Sprintf(createdClientFormat, client.ClientID, string(client.CanonicalPrincipal),
		string(client.TenantID), string(client.Role), token)
	return writeLine(stdout, text, exitOK)
}

// runClientList prints every registered client without token material.
func runClientList(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseClientCommandOptions(args, false)
	if !valid || opts.db == "" || opts.clientID != "" || opts.principal != "" ||
		opts.tenant != "" || opts.role != "" || opts.positional != "" {
		return writeLine(stderr, clientListUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clientCommandTimeout)
	defer cancel()
	store, err := openClientStore(ctx, opts.db)
	if err != nil {
		return writeClientError(stderr, err, clientListUsageText)
	}
	defer func() { _ = store.Close() }()
	clients, listErr := store.ListRegisteredClients(ctx)
	if listErr != nil {
		return writeClientError(stderr, listErr, clientListUsageText)
	}
	if len(clients) == 0 {
		return exitOK
	}
	lines := make([]string, 0, len(clients))
	for _, client := range clients {
		lines = append(lines, fmt.Sprintf(listedClientFormat, client.ClientID,
			string(client.CanonicalPrincipal), string(client.TenantID), string(client.Role),
			clientRevokedText(client)))
	}
	return writeLine(stdout, strings.Join(lines, "\n"), exitOK)
}

// runClientRevoke revokes one client so its token no longer authenticates.
func runClientRevoke(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseClientCommandOptions(args, true)
	if !valid || opts.db == "" || opts.positional == "" || opts.clientID != "" ||
		opts.principal != "" || opts.tenant != "" || opts.role != "" {
		return writeLine(stderr, clientRevokeUsageText, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), clientCommandTimeout)
	defer cancel()
	store, err := openClientStore(ctx, opts.db)
	if err != nil {
		return writeClientError(stderr, err, clientRevokeUsageText)
	}
	defer func() { _ = store.Close() }()
	client, revokedNow, revokeErr := store.RevokeClient(ctx, opts.positional)
	if revokeErr != nil {
		return writeClientError(stderr, revokeErr, clientRevokeUsageText)
	}
	if client.ClientID == "" {
		return writeLine(stderr, clientErrorPrefix+clientNotFoundText, exitFailure)
	}
	if revokedNow {
		return writeLine(stdout, revokedMarkPrefix+client.ClientID, exitOK)
	}
	return writeLine(stdout, alreadyRevokedMark+client.ClientID, exitOK)
}

func clientRevokedText(client journalstore.RegisteredClient) string {
	if client.RevokedAt == nil {
		return revokedMark
	}
	return client.RevokedAt.Format(time.RFC3339Nano)
}

// validIdentity checks principal, tenant and role before the store is opened.
func (o *clientCommandOptions) validIdentity() bool {
	if _, err := leaf.ParseSubjectID(o.principal); err != nil {
		return false
	}
	if _, err := leaf.ParseTenantID(o.tenant); err != nil {
		return false
	}
	role, err := journalstore.ParseClientRole(o.role)
	if err != nil {
		return false
	}
	o.parsedRole = role
	return true
}

func parseClientCommandOptions(args []string, allowPositional bool) (clientCommandOptions, bool) {
	var opts clientCommandOptions
	for len(args) > 0 {
		if !strings.HasPrefix(args[0], "-") {
			if !allowPositional || opts.positional != "" {
				return clientCommandOptions{}, false
			}
			opts.positional = args[0]
			args = args[1:]
			continue
		}
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return clientCommandOptions{}, false
		}
		args = rest
	}
	return opts, true
}

func (o *clientCommandOptions) set(option, value string) bool {
	switch option {
	case dbOption:
		return setLogValue(&o.db, value)
	case clientIDFlag:
		return setLogValue(&o.clientID, value)
	case clientPrincipalFlag:
		return setLogValue(&o.principal, value)
	case clientTenantFlag:
		return setLogValue(&o.tenant, value)
	case clientRoleFlag:
		return setLogValue(&o.role, value)
	default:
		return false
	}
}

func openClientStore(ctx context.Context, path string) (*journalstore.Store, error) {
	//nolint:contextcheck // journalstore.Open opens the handle without a context; the caller owns the timeout.
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode:   leaf.SqliteJournalWAL,
		BusyTimeoutMs: schemas.DefaultSQLiteBusyTimeoutMs,
		Create:        true,
		Logger:        slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return nil, err
	}
	if schemaErr := store.EnsureSchema(ctx); schemaErr != nil {
		_ = store.Close()
		return nil, schemaErr
	}
	return store, nil
}

func writeClientError(stderr io.Writer, err error, usage string) int {
	switch {
	case errors.Is(err, journalstore.ErrRegisteredClientExists):
		return writeLine(stderr, clientErrorPrefix+clientExistsText, exitFailure)
	case errors.Is(err, l1.ErrInvalidJournalInput):
		return writeLine(stderr, usage, exitUsage)
	default:
		return writeLine(stderr, clientErrorPrefix+string(storeFailureKind(err)), exitFailure)
	}
}

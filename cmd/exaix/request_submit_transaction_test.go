//go:build linux

package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
)

func TestPortalSubmitResumesPublication(t *testing.T) {
	t.Parallel()
	const trace = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	const body = "Review the docs."
	const uid = 1000
	journal := newBudgetJournal(t)
	dir, _, err := platform.OpenLocalDir(journal.dir, "Requests")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	now := journal.clock()
	fake := fakeGrantIssuer{
		grant: broker.Grant{
			ID: "grant-1", PrincipalID: "uid:1000", Alias: "docs", Generation: 1,
			ExpiresAt: now.Add(leaf.DefaultPortalGrantTTL),
		}, ok: true,
	}
	issuer := &countingGrantIssuer{fakeGrantIssuer: fake}
	s := daemonRequestSubmitter{
		broker: issuer, git: submitTestGitResolver{}, journal: journal.store, requestsDir: dir, uid: uid,
		clock: journal.clock, newID: newUUIDv4, logger: slog.New(slog.DiscardHandler),
		publish: func(string, []byte) error { return errors.New("publication unavailable") },
	}
	first := portalTransactionRequest(t, trace, body, now, uid)
	if got := s.Submit(t.Context(), first); got.OK {
		t.Fatalf("unpublished request succeeded: %+v", got)
	}
	if _, statErr := dir.Stat(first.RequestName); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused publication left a file: %v", statErr)
	}
	s.publish = func(name string, data []byte) error { return platform.WriteRequestFileNoReplace(dir, name, data) }
	conflict := portalTransactionRequest(t, trace, "Review another page.", now, uid)
	if got := s.Submit(t.Context(), conflict); got.OK || got.Reason != requestSubmitReasonConflict {
		t.Fatalf("different request = %+v", got)
	}
	retry := portalTransactionRequest(t, trace, body, now.Add(time.Second), uid)
	assertConcurrentPortalRetries(t, &s, retry)
	data, err := platform.ReadBoundedRequestFile(t.Context(), dir, first.RequestName, len(first.Request))
	if err != nil || string(data) != string(first.Request) || issuer.calls != 1 {
		t.Fatalf("stable publication = %q, err = %v, grants = %d", data, err, issuer.calls)
	}
}

func assertConcurrentPortalRetries(t *testing.T, s *daemonRequestSubmitter, request daemon.ControlRequest) {
	t.Helper()
	var group sync.WaitGroup
	responses := make(chan daemon.ControlResponse, 2)
	for range cap(responses) {
		group.Go(func() { responses <- s.Submit(t.Context(), request) })
	}
	group.Wait()
	close(responses)
	outcomes := map[string]int{}
	for response := range responses {
		if !response.OK || response.Result == nil {
			t.Fatalf("equivalent retry = %+v", response)
		}
		outcomes[response.Result.Outcome]++
	}
	if outcomes["created"] != 1 || outcomes["unchanged"] != 1 {
		t.Fatalf("retry outcomes = %v", outcomes)
	}
}

func portalTransactionRequest(t *testing.T, trace, body string, created time.Time, uid uint32) daemon.ControlRequest {
	t.Helper()
	name, content, err := l0.FormatRequestFile(l0.RequestCreateInput{
		Description: body, TraceID: trace, Portal: "docs", CreatedAt: created,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(content)
	return daemon.ControlRequest{
		Portal: "docs", TraceID: trace, RequestName: name, Request: raw,
		FileSHA256: string(daemon.PlanReplyDigest(raw)), Peer: daemon.PeerIdentity{UID: uid},
	}
}

type countingGrantIssuer struct {
	fakeGrantIssuer
	calls int
}

func (i *countingGrantIssuer) IssueGrant(ctx context.Context, uid uint32, alias string, ttl *int64) broker.Reply {
	i.calls++
	return i.fakeGrantIssuer.IssueGrant(ctx, uid, alias, ttl)
}

type submitTestGit struct{ broker.PortalGit }

func (submitTestGit) ResolveBase(
	context.Context, broker.PortalRef, string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	return l0.GitObjectFormatSHA1, l0.GitOID("0123456789abcdef0123456789abcdef01234567"), nil
}

type submitTestGitResolver struct{}

func (submitTestGitResolver) Git(broker.PortalRef) (broker.PortalGit, error) {
	return submitTestGit{}, nil
}

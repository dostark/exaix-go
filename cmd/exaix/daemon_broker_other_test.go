//go:build !unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/leaf"
)

type errorPortalRoots struct {
	active map[string]uint64
}

func (r *errorPortalRoots) Activate(alias string, generation uint64, _ leaf.ResourceID, _ string) error {
	if r.active == nil {
		r.active = make(map[string]uint64)
	}
	r.active[alias] = generation
	return nil
}

func (r *errorPortalRoots) Deactivate(alias string) error {
	delete(r.active, alias)
	return nil
}

func (r *errorPortalRoots) Reader(alias string, generation uint64) (broker.PortalReader, error) {
	if r.active[alias] != generation {
		return nil, errors.New("wrong root generation")
	}
	return errorPortalReader{}, nil
}

func (r *errorPortalRoots) Lister(alias string, generation uint64) (broker.PortalLister, error) {
	if r.active[alias] != generation {
		return nil, errors.New("wrong root generation")
	}
	return errorPortalLister{}, nil
}

type errorPortalReader struct{}

func (errorPortalReader) Hold(_ context.Context, fn func(broker.ReadFunc) error) error {
	return fn(func(context.Context, string) ([]byte, error) {
		return nil, errors.New("io failure")
	})
}

func (errorPortalReader) HoldTools(_ context.Context, fn func(readtools.FS) error) error {
	return fn(errorPortalToolFS{})
}

type errorPortalToolFS struct{}

func (errorPortalToolFS) Read(context.Context, string, int) ([]byte, error) {
	return nil, errors.New("io failure")
}

func (errorPortalToolFS) List(context.Context, string) ([]readtools.Entry, error) {
	return nil, errors.New("io failure")
}

type errorPortalLister struct{}

func (errorPortalLister) List(context.Context, string) ([]broker.PortalEntry, error) {
	return nil, errors.New("io failure")
}

func TestBrokerReadRefusesWithoutIdentity(t *testing.T) {
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "guide.md"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newToolBrokerFixture(t, target, nil)
	reply := f.broker.Read(t.Context(), 42, broker.ReadRequest{
		Alias: "docs", GrantID: f.grantID, Path: "guide.md", Action: leaf.ActionKindRead,
	})
	if reply.Reason != broker.ReasonUnsupported || reply.Content != nil {
		t.Fatalf("Broker.Read = %+v, want unsupported and no content", reply)
	}
	fakeRoots := &errorPortalRoots{}
	failing := newToolBrokerFixture(t, target, func(broker.PortalRoots) broker.PortalRoots { return fakeRoots })
	reply = failing.broker.Read(t.Context(), 42, broker.ReadRequest{
		Alias: "docs", GrantID: failing.grantID, Path: "guide.md", Action: leaf.ActionKindRead,
	})
	if reply.Reason != broker.ReasonFileUnreadable || reply.Content != nil {
		t.Fatalf("Broker.Read I/O error = %+v, want file_unreadable and no content", reply)
	}
}

func TestBrokerListRefusesWithoutIdentity(t *testing.T) {
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "guide.md"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newToolBrokerFixture(t, target, nil)
	reply := f.broker.List(t.Context(), 42, broker.ListRequest{Alias: "docs", GrantID: f.grantID})
	if reply.Reason != broker.ReasonUnsupported || reply.Names != nil {
		t.Fatalf("Broker.List = %+v, want unsupported and no names", reply)
	}
	fakeRoots := &errorPortalRoots{}
	failing := newToolBrokerFixture(t, target, func(broker.PortalRoots) broker.PortalRoots { return fakeRoots })
	reply = failing.broker.List(t.Context(), 42, broker.ListRequest{Alias: "docs", GrantID: failing.grantID})
	if reply.Reason != broker.ReasonFileUnreadable || reply.Names != nil {
		t.Fatalf("Broker.List I/O error = %+v, want file_unreadable and no names", reply)
	}
}

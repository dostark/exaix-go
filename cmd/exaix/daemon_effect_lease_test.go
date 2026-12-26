//go:build linux

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
)

//nolint:gocyclo // The lease test checks serialization, cancellation and validation together.
func TestRunEffectLeaseHoldsWriterLock(t *testing.T) {
	var _ l1.RunWriterLock = runEffectLease{}
	var _ l1.EffectLease = runEffectLease{}

	runRoot, cleanup, err := openPlanningRunRoot(t.TempDir(), planViewStartup())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	lease := runEffectLease{root: runRoot}

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- lease.Hold(t.Context(), func() error {
			close(firstEntered)
			<-releaseFirst
			return nil
		})
	}()
	select {
	case <-firstEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("first callback did not start")
	}
	secondEntered := make(chan struct{}, 1)
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- lease.Hold(t.Context(), func() error {
			secondEntered <- struct{}{}
			return nil
		})
	}()
	select {
	case <-secondEntered:
		t.Fatal("second writer entered while the first callback held the lock")
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseFirst)
	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("first Hold: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first callback did not finish")
	}
	select {
	case <-secondEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("second callback did not run after the lock was released")
	}
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("second Hold: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second callback did not finish")
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	ran := false
	if err := lease.Hold(cancelled, func() error {
		ran = true
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Hold error = %v, want %v", err, context.Canceled)
	}
	if ran {
		t.Fatal("cancelled context ran the callback")
	}
	var nilLease runEffectLease
	if err := nilLease.Hold(t.Context(), func() error { return nil }); !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("nil root Hold error = %v, want %v", err, daemon.ErrInvalidStartup)
	}
	if err := lease.Hold(t.Context(), nil); !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("nil callback Hold error = %v, want %v", err, daemon.ErrInvalidStartup)
	}
}

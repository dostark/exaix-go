//go:build !linux

package daemonhost

import (
	"context"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

// Endpoint owns the authenticated local Unix socket listener on Linux.
type Endpoint struct{}

// Client is a connected local control client on Linux.
type Client struct{}

// EffectiveUID reports no Linux UID on unsupported targets.
func EffectiveUID() (uint32, bool) { return 0, false }

// Listen refuses non-Linux targets with ErrUnsupportedProfile.
func (d *RuntimeDir) Listen(_ uint32) (*Endpoint, error) { return nil, ErrUnsupportedProfile }

// Serve refuses non-Linux targets with ErrUnsupportedProfile.
func (e *Endpoint) Serve(_ context.Context, _ daemon.Handler) error { return ErrUnsupportedProfile }

// Close releases the control endpoint.
func (e *Endpoint) Close() error { return nil }

// ReleaseStopHold closes any held stop connection on Linux.
func (e *Endpoint) ReleaseStopHold() {}

// Dial refuses non-Linux targets with ErrUnsupportedProfile.
func (d *RuntimeDir) Dial(_ context.Context) (*Client, error) { return nil, ErrUnsupportedProfile }

// Status refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) Status(_ context.Context) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// ConfigReload refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) ConfigReload(_ context.Context) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// Stop refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) Stop(_ context.Context, _ string, _ time.Duration) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// Portal refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) Portal(_ context.Context, _ daemon.ControlRequest) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// RequestSubmit refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) RequestSubmit(_ context.Context, _ daemon.ControlRequest) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// RequestClarify refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) RequestClarify(_ context.Context, _ daemon.ControlRequest) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// PlanShow refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) PlanShow(_ context.Context, _ leaf.RunID) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// PlanApprove refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) PlanApprove(
	_ context.Context, _ leaf.RunID, _ leaf.Digest, _ string,
) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// PlanReject refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) PlanReject(
	_ context.Context, _ leaf.RunID, _ leaf.Digest, _ string,
) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// PlanRevise refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) PlanRevise(
	_ context.Context, _ leaf.RunID, _ leaf.Digest, _, _ string,
) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// RunReverify refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) RunReverify(_ context.Context, _ leaf.RunID, _ string) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// RunAttempt refuses non-Linux targets with ErrUnsupportedProfile.
func (c *Client) RunAttempt(_ context.Context, _ daemon.AttemptRunRequest) (daemon.ControlResponse, error) {
	return daemon.ControlResponse{}, ErrUnsupportedProfile
}

// Close closes the client connection.
func (c *Client) Close() error { return nil }

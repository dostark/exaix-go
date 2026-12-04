package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

type daemonPortalAdapter struct {
	broker *broker.Broker
}

func openDaemonPortal(
	startup l1.StartupConfig, instanceID string, journal broker.Journal, logger *slog.Logger,
) (*daemonPortalAdapter, error) {
	policy, err := l1.LoadTrustedPolicy(broker.SoloPortalPolicy(), instanceID, l1.SlogPolicyLifecycle{Logger: logger})
	if err != nil {
		return nil, err
	}
	service, err := broker.New(broker.Config{
		InstanceID: instanceID, Portals: startup.Config.Portals, Policy: policy,
		Journal: journal, Clock: time.Now, NewID: newUUIDv4, Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	return &daemonPortalAdapter{broker: service}, nil
}

func (a *daemonPortalAdapter) HandlePortal(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	reply := a.broker.Read(ctx, req.Peer.UID, broker.ReadRequest{
		Alias: req.Portal, GrantID: leaf.GrantID(req.GrantID), Path: req.Path, Action: leaf.ActionKindRead,
	})
	return portalRefusalReply(reply)
}

func (a *daemonPortalAdapter) RejectPortal(
	ctx context.Context, peer daemon.PeerIdentity, op, reason string,
) daemon.ControlResponse {
	return portalRefusalReply(a.broker.RejectRequest(ctx, peer.UID, op, broker.Reason(reason)))
}

func portalRefusalReply(reply broker.Reply) daemon.ControlResponse {
	return daemon.ControlResponse{
		Version: daemon.ControlProtocolVersion, TraceID: reply.TraceID, Reason: string(reply.Reason),
	}
}

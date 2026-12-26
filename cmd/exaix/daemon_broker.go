package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

func openDaemonPortal(
	startup l1.StartupConfig, instanceID string, journal broker.Journal, logger *slog.Logger, clock func() time.Time,
) (*broker.Broker, func() error, error) {
	policy, err := l1.LoadTrustedPolicy(broker.SoloPortalPolicy(), instanceID, logger)
	if err != nil {
		return nil, nil, err
	}
	roots := platform.NewScopedRoots()
	service, err := broker.New(broker.Config{
		InstanceID: instanceID, Portals: startup.Config.Portals, Policy: policy,
		Roots:   daemonPortalRoots{roots: roots, tenant: string(policy.Tenant())},
		Journal: journal, Clock: clock, NewID: newUUIDv4, Logger: logger,
	})
	if err != nil {
		_ = roots.Close()
		return nil, nil, err
	}
	return service, roots.Close, nil
}

type daemonPortalRoots struct {
	roots  *platform.ScopedRoots
	tenant string
}

const portalRootPrefix = "portal/"

func (r daemonPortalRoots) Activate(alias string, generation uint64, target string) error {
	resource := portalRootPrefix + alias
	return r.roots.Activate(platform.RootGrant{
		Tenant: r.tenant, Resource: resource, RootID: resource, Generation: generation,
		Operations: []platform.Operation{platform.OperationRead, platform.OperationList},
	}, target)
}

func (r daemonPortalRoots) Deactivate(alias string) error {
	return r.roots.Revoke(r.tenant, portalRootPrefix+alias)
}

func (r daemonPortalRoots) Hold(
	ctx context.Context, alias string, generation uint64, fn func(broker.PortalFS) error,
) error {
	reader, err := r.roots.Reader(platform.AccessRequest{
		Tenant: r.tenant, Resource: portalRootPrefix + alias, Generation: generation,
	})
	if err != nil {
		return portalPlatformError(err)
	}
	err = reader.HoldTools(ctx, func(read platform.LeasedRead, list platform.LeasedList) error {
		return fn(daemonPortalFS{read: read, list: list})
	})
	return portalPlatformError(err)
}

type daemonPortalFS struct {
	read platform.LeasedRead
	list platform.LeasedList
}

func (f daemonPortalFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	data, err := f.read(ctx, name, limit)
	return data, portalPlatformError(err)
}

func (f daemonPortalFS) List(ctx context.Context, dir string) ([]broker.PortalEntry, error) {
	if dir == "" {
		dir = "."
	}
	entries, err := f.list(ctx, dir)
	if err != nil {
		return nil, portalPlatformError(err)
	}
	out := make([]broker.PortalEntry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, broker.PortalEntry{Name: entry.Name, IsDir: entry.IsDir})
	}
	return out, nil
}

func portalPlatformError(err error) error {
	if denied, ok := errors.AsType[*platform.AccessDeniedError](err); ok {
		return &broker.ReadError{Reason: portalRootDenial(denied.Decision.Reason)}
	}
	if failed, ok := errors.AsType[*platform.FileReadError](err); ok {
		return &broker.ReadError{Reason: portalFileDenial(failed.Kind)}
	}
	return err
}

func portalRootDenial(reason platform.DenialReason) broker.Reason {
	switch reason {
	case platform.DenialStaleGeneration:
		return broker.ReasonStaleGeneration
	case platform.DenialRevoked, platform.DenialUnknownResource:
		return broker.ReasonPortalInactive
	default:
		return broker.ReasonPolicyDenied
	}
}

func portalFileDenial(kind platform.FileReadKind) broker.Reason {
	switch kind {
	case platform.FileReadInvalidName:
		return broker.ReasonPathTraversal
	case platform.FileReadSymlink:
		return broker.ReasonSymlinkRefused
	case platform.FileReadNotRegular, platform.FileReadNotDirectory:
		return broker.ReasonNotRegular
	case platform.FileReadMissing:
		return broker.ReasonFileMissing
	case platform.FileReadTooLarge:
		return broker.ReasonFileTooLarge
	case platform.FileReadUnsupported:
		return broker.ReasonUnsupported
	default:
		return broker.ReasonFileUnreadable
	}
}

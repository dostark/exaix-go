package main

import (
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/egress"
	platformharness "github.com/dostark/exaix-go/internal/platform/harness"
	"github.com/dostark/exaix-go/internal/schemas"
)

// eventExecutionUnavailable warns that approved steps do not run on the selected provider.
const eventExecutionUnavailable = "daemon.execution.unavailable"

// daemonExecutionJournal is the journal contract consumed by execution handoff, executor and scheduler.
type daemonExecutionJournal interface {
	daemon.RunJournal
	l1.RunStateScanner
	l1.StepProgressReader
	l1.ApprovalRunScanner
	l1.ApprovalReader
	l1.PortalSubmissionReader
	l1.RunPortalReader
}

// executionResources carries the borrowed planning seams used to build the execution slice.
type executionResources struct {
	Journal           daemonExecutionJournal
	Runs              daemon.RunDirectoryFactory
	Blueprints        l1.BlueprintSource
	Config            func() daemon.PlanningConfigSnapshot
	Git               daemon.PortalGitResolver
	Broker            daemon.BrokerPort
	ActivePortals     daemon.ActivePortalReader
	IgnoreCheck       l0.IgnoreCheck
	Lease             l1.EffectLease
	Attempts          *daemon.AttemptCoordinator
	Runtime           daemon.AttemptReclaimer
	TreeRuntime       daemon.ValidationTreeRuntime
	RunDepsRoot       string
	Parks             *daemon.ParkWriter
	CommandRunner     daemon.CommandRunner
	HarnessDriver     daemon.HarnessDriver
	HarnessManifest   *schemas.HarnessManifest
	HarnessFallbacks  []schemas.HarnessManifest
	Sender            *egress.Sender
	ProviderSelection l0.ProviderSelection
	Image             string
	ContextWindow     int64
	BudgetPolicy      l0.PromptBudgetPolicy
	Skills            daemon.SkillCatalogReader
	Recovery          daemon.PlanningRecovery
	Clock             func() time.Time
	NewID             func() (string, error)
	Logger            *slog.Logger
	Dependencies      *daemon.DependencyGate
}

// daemonExecution is the assembled execution handoff and serial scheduler.
type daemonExecution struct {
	handoff   *daemon.ExecutionHandoff
	scheduler *daemon.StepScheduler
}

// openExecution constructs the shared park writer, handoff, scheduler and executor over borrowed seams.
func openExecution(res executionResources) (daemonExecution, error) {
	if res.Image == "" || res.Attempts == nil || res.Journal == nil {
		return daemonExecution{}, nil
	}
	logger := res.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	// Planning works on each provider. Only step execution stays off, so the daemon still starts.
	if !daemon.SupportsStepExecution(res.ProviderSelection.Provider) {
		logger.Warn(eventExecutionUnavailable,
			"reason", "provider_unsupported", "provider", string(res.ProviderSelection.Provider))
		return daemonExecution{}, nil
	}
	rt := daemon.ExecutionRuntime{
		Journal: res.Journal, Runs: res.Runs, Clock: res.Clock, NewID: res.NewID, Logger: logger,
	}
	parks := res.Parks
	if parks == nil {
		var err error
		parks, err = daemon.NewParkWriter(daemon.ParkWriterConfig{
			ExecutionRuntime: rt, Config: res.Config,
		})
		if err != nil {
			return daemonExecution{}, err
		}
	}
	finalizer, ok := res.Broker.(daemon.FinalizationBroker)
	if !ok {
		return daemonExecution{}, daemon.ErrInvalidStartup
	}
	receipts, ok := res.Journal.(daemon.EffectReceiptReader)
	if !ok {
		return daemonExecution{}, daemon.ErrInvalidStartup
	}
	var scheduler *daemon.StepScheduler
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		ExecutionRuntime: rt, Approvals: res.Journal, Scanner: res.Journal,
		Notify: func(runID leaf.RunID) {
			if scheduler != nil {
				scheduler.Notify(runID)
			}
		},
	})
	if err != nil {
		return daemonExecution{}, err
	}
	executor, err := daemon.NewStepExecutor(daemon.StepExecutorConfig{
		ExecutionRuntime: rt, Parks: parks, Progress: res.Journal, Approvals: res.Journal,
		Submissions: res.Journal, Portals: res.Journal, Lease: res.Lease,
		Git: res.Git, Broker: res.Broker, IgnoreCheck: res.IgnoreCheck,
		Attempts: res.Attempts, Blueprints: res.Blueprints,
		Config: res.Config, CommandRunner: res.CommandRunner,
		HarnessDriver:     resolveHarnessDriver(res, logger),
		HarnessManifest:   res.HarnessManifest,
		HarnessFallbacks:  res.HarnessFallbacks,
		ProviderSelection: res.ProviderSelection, Image: res.Image,
		ContextWindow: res.ContextWindow, BudgetPolicy: res.BudgetPolicy, Skills: res.Skills,
	})
	if err != nil {
		return daemonExecution{}, err
	}
	var reverified l1.RunTreeReverifiedRunReader
	if reader, ok := res.Journal.(l1.RunTreeReverifiedRunReader); ok {
		reverified = reader
	}
	schedulerCfg := daemon.StepSchedulerConfig{
		ExecutionRuntime: rt, Parks: parks, State: res.Journal, Progress: res.Journal,
		Revisions: res.Journal, Recovery: res.Recovery, Reverified: reverified,
		Handoff: handoff, Executor: executor, Runtime: res.Runtime,
		Portals: res.Journal, ActivePortals: res.ActivePortals, Git: res.Git,
		Config:         res.Config,
		ValidatorTrees: daemonValidationTrees{depsRoot: res.RunDepsRoot, runtime: res.TreeRuntime},
		CommandRunner:  res.CommandRunner,
		Broker:         finalizer, Receipts: receipts,
		Dependencies: res.Dependencies,
	}
	scheduler, err = daemon.NewStepScheduler(schedulerCfg)
	if err != nil {
		return daemonExecution{}, err
	}
	return daemonExecution{handoff: handoff, scheduler: scheduler}, nil
}

// resolveHarnessDriver returns the injected harness driver or builds the default brokered delegate driver.
func resolveHarnessDriver(res executionResources, logger *slog.Logger) daemon.HarnessDriver {
	if res.HarnessDriver != nil {
		return res.HarnessDriver
	}
	return platformharness.NewBrokeredDelegateDriver(platformharness.DriverConfig{
		Sender: res.Sender,
		Logger: logger,
	})
}

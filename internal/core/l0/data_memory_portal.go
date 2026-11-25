package l0

import (
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EmbeddingSearchResult is one hit of an embedding similarity search.
type EmbeddingSearchResult struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	Summary    string           `json:"summary"`
	Similarity float64          `json:"similarity"`
	Kind       *leaf.MemoryType `json:"kind,omitzero"`
}

// TieredMemorySource names the plan step that produced a tiered memory entry.
type TieredMemorySource struct {
	PlanID string `json:"planId"`
	StepID string `json:"stepId"`
}

// TieredMemoryEntry is one entry of the tiered working memory.
type TieredMemoryEntry struct {
	ID             string             `json:"id"`
	Content        string             `json:"content"`
	Tier           leaf.MemoryTier    `json:"tier"`
	Source         TieredMemorySource `json:"source"`
	CreatedAt      int64              `json:"createdAt"`
	LastAccessedAt int64              `json:"lastAccessedAt"`
	AccessCount    int64              `json:"accessCount"`
	PromotionScore float64            `json:"promotionScore"`
}

// MemoryNotification is one system notification.
type MemoryNotification struct {
	ID          *string                `json:"id,omitzero"`
	Type        MemoryNotificationType `json:"type"`
	Message     string                 `json:"message"`
	ProposalID  *string                `json:"proposal_id,omitzero"`
	TraceID     *string                `json:"trace_id,omitzero"`
	CreatedAt   *string                `json:"created_at,omitzero"`
	DismissedAt schemas.Field[string]  `json:"dismissed_at,omitzero"`
	Metadata    *string                `json:"metadata,omitzero"`
}

// PortalConfigEntry is one portal row of the configuration file.
type PortalConfigEntry struct {
	Alias             string                        `json:"alias"`
	TargetPath        string                        `json:"target_path"`
	Created           *string                       `json:"created,omitzero"`
	DefaultBranch     *string                       `json:"default_branch,omitzero"`
	AgentsAllowed     []string                      `json:"agents_allowed,omitzero"`
	Operations        []leaf.PortalOperation        `json:"operations,omitzero"`
	ExecutionStrategy *leaf.PortalExecutionStrategy `json:"execution_strategy,omitzero"`
}

// ContextCardPortalInfo names the portal data that a context card shows.
type ContextCardPortalInfo struct {
	Alias     string   `json:"alias"`
	Path      string   `json:"path"`
	TechStack []string `json:"techStack"`
}

// PortalInfo describes one mounted portal.
type PortalInfo struct {
	Alias             string                        `json:"alias"`
	TargetPath        string                        `json:"targetPath"`
	SymlinkPath       string                        `json:"symlinkPath"`
	ContextCardPath   string                        `json:"contextCardPath"`
	Status            leaf.PortalStatus             `json:"status"`
	Created           *string                       `json:"created,omitzero"`
	LastVerified      *string                       `json:"lastVerified,omitzero"`
	DefaultBranch     *string                       `json:"defaultBranch,omitzero"`
	ExecutionStrategy *leaf.PortalExecutionStrategy `json:"executionStrategy,omitzero"`
}

// PortalDetails extends PortalInfo with the portal permissions.
type PortalDetails struct {
	PortalInfo
	Permissions *string `json:"permissions,omitzero"`
}

// VerificationResult is the outcome of one portal verification.
type VerificationResult struct {
	Alias  string                  `json:"alias"`
	Status leaf.VerificationStatus `json:"status"`
	Issues []string                `json:"issues,omitzero"`
}

// PlanMetadata is the frontmatter metadata of one plan file.
type PlanMetadata struct {
	ID               string  `json:"id"`
	Status           string  `json:"status"`
	TraceID          *string `json:"trace_id,omitzero"`
	AgentRole        *string `json:"agent_role,omitzero"`
	Author           *string `json:"author,omitzero"`
	RequestID        *string `json:"request_id,omitzero"`
	RequestSubject   *string `json:"request_subject,omitzero"`
	RequestAgentRole *string `json:"request_agent_role,omitzero"`
	RequestPortal    *string `json:"request_portal,omitzero"`
	RequestPriority  *string `json:"request_priority,omitzero"`
	RequestCreatedBy *string `json:"request_created_by,omitzero"`
	InputTokens      *string `json:"input_tokens,omitzero"`
	OutputTokens     *string `json:"output_tokens,omitzero"`
	TotalTokens      *string `json:"total_tokens,omitzero"`
	TokenProvider    *string `json:"token_provider,omitzero"`
	TokenModel       *string `json:"token_model,omitzero"`
	TokenCostUSD     *string `json:"token_cost_usd,omitzero"`
	CreatedAt        *string `json:"created_at,omitzero"`
	ApprovedBy       *string `json:"approved_by,omitzero"`
	ApprovedAt       *string `json:"approved_at,omitzero"`
	RejectedBy       *string `json:"rejected_by,omitzero"`
	RejectedAt       *string `json:"rejected_at,omitzero"`
	RejectionReason  *string `json:"rejection_reason,omitzero"`
	ReviewedBy       *string `json:"reviewed_by,omitzero"`
	ReviewedAt       *string `json:"reviewed_at,omitzero"`
	Subject          *string `json:"subject,omitzero"`
}

// PlanDetails pairs plan metadata with the plan body.
type PlanDetails struct {
	Metadata PlanMetadata `json:"metadata"`
	Content  string       `json:"content"`
}

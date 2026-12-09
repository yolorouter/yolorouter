package gateway

import (
	"context"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
)

// The kernel's vocabulary lives in the rows leaf so the attempt
// subpackage can share it without a cycle; the bare names here keep the
// kernel's own reads unqualified.
type (
	Provider             = rows.Provider
	ProviderKey          = rows.ProviderKey
	ModelCandidate       = rows.ModelCandidate
	Model                = rows.Model
	APIKey               = rows.APIKey
	VideoTask            = rows.VideoTask
	SchedulingMode       = rows.SchedulingMode
	QueryResult          = rows.QueryResult
	BudgetExceededError  = rows.BudgetExceededError
	PricingOverflowError = rows.PricingOverflowError
	ImagePricingTiers    = rows.ImagePricingTiers
	ImagePricingTier     = rows.ImagePricingTier
	VideoPricingTiers    = rows.VideoPricingTiers
	VideoPricingTier     = rows.VideoPricingTier
	VideoCancelVerdict   = rows.VideoCancelVerdict
	VideoCancelAudit     = rows.VideoCancelAudit
	ExtensionAsk         = rows.ExtensionAsk
	ExtensionSubmission  = rows.ExtensionSubmission
	ExtensionRefusal     = rows.ExtensionRefusal
	VideoExtensionAudit  = rows.VideoExtensionAudit
)

const (
	ModelStatusEnabled                 = rows.ModelStatusEnabled
	ModelCandidateStatusEnabled        = rows.ModelCandidateStatusEnabled
	ModelVerificationStatusPassed      = rows.ModelVerificationStatusPassed
	VerificationStatusPassed           = rows.VerificationStatusPassed
	ProviderStatusEnabled              = rows.ProviderStatusEnabled
	ProviderKeyStatusEnabled           = rows.ProviderKeyStatusEnabled
	APIKeyStatusRevoked                = rows.APIKeyStatusRevoked
	APIKeyStatusActive                 = rows.APIKeyStatusActive
	VerificationStatusFailed           = rows.VerificationStatusFailed
	ModelVerificationStatusUntested    = rows.ModelVerificationStatusUntested
	ModelVerificationStatusFailed      = rows.ModelVerificationStatusFailed
	ProviderStatusDisabled             = rows.ProviderStatusDisabled
	ProviderKeyStatusDisabled          = rows.ProviderKeyStatusDisabled
	ModelStatusDisabled                = rows.ModelStatusDisabled
	ModelCandidateStatusDisabled       = rows.ModelCandidateStatusDisabled
	BillingModeToken                   = rows.BillingModeToken
	BillingModeImage                   = rows.BillingModeImage
	BillingModeVideo                   = rows.BillingModeVideo
	BillingModeAudio                   = rows.BillingModeAudio
	BillingModeVideoToken              = rows.BillingModeVideoToken
	MeterRequests                      = rows.MeterRequests
	MeterTokens                        = rows.MeterTokens
	VideoTaskPending                   = rows.VideoTaskPending
	VideoTaskProcessing                = rows.VideoTaskProcessing
	VideoTaskCompleted                 = rows.VideoTaskCompleted
	VideoTaskFailed                    = rows.VideoTaskFailed
	VideoTaskExpired                   = rows.VideoTaskExpired
	VideoTaskCancelled                 = rows.VideoTaskCancelled
	RequestLogSourceVisionFallback     = rows.RequestLogSourceVisionFallback
	RequestLogSourcePlayground         = rows.RequestLogSourcePlayground
	OutputModalityText                 = rows.OutputModalityText
	OutputModalityImage                = rows.OutputModalityImage
	OutputModalityVideo                = rows.OutputModalityVideo
	OutputModalityAudio                = rows.OutputModalityAudio
	ModelSchedulingModeFailover        = rows.ModelSchedulingModeFailover
	ModelSchedulingModeBalanced        = rows.ModelSchedulingModeBalanced
	perImageMode                       = rows.PerImageMode
	VideoCancelVerdictNone             = rows.VideoCancelVerdictNone
	VideoCancelVerdictCancelled        = rows.VideoCancelVerdictCancelled
	VideoCancelVerdictUpstreamTerminal = rows.VideoCancelVerdictUpstreamTerminal
	VideoCancelVerdictUpstreamRunning  = rows.VideoCancelVerdictUpstreamRunning
	VideoCancelVerdictUpstreamUnknown  = rows.VideoCancelVerdictUpstreamUnknown
)

var (
	ErrVideoTaskNotFound     = rows.ErrVideoTaskNotFound
	ErrVideoTaskTerminal     = rows.ErrVideoTaskTerminal
	ErrCancelUnsupported     = rows.ErrCancelUnsupported
	ErrExtenderUnavailable   = rows.ErrExtenderUnavailable
	ErrExtensionSubmitFailed = rows.ErrExtensionSubmitFailed
	ErrNotFound              = rows.ErrNotFound
	ParseImagePricingTiers   = rows.ParseImagePricingTiers
	ParseVideoPricingTiers   = rows.ParseVideoPricingTiers
	NormalizeBillingMode     = rows.NormalizeBillingMode
)

// Store is every database touch the kernel makes, behind one port. A
// deployment implements it against its own storage, converting rows to
// the vocabulary above; the kernel never sees a query.
type Store interface {
	FindModelByName(ctx context.Context, name string) (*Model, error)
	ListModels(ctx context.Context) ([]Model, error)
	FindAPIKeyByID(ctx context.Context, id uint) (*APIKey, error)
	FindAPIKeyModelIDs(ctx context.Context, apiKeyID uint) ([]uint, error)
	HasAPIKeyModelAccess(ctx context.Context, apiKeyID, modelID uint) (bool, error)
	ListModelCandidatesByModelID(ctx context.Context, modelID uint) ([]ModelCandidate, error)
	ListProviderKeysByProvider(ctx context.Context, providerID uint) ([]ProviderKey, error)
	FindProviderByID(ctx context.Context, id uint) (*Provider, error)
	FindProviderKeyByID(ctx context.Context, id uint) (*ProviderKey, error)
	MarkProviderKeyVerificationFailedIfCurrent(ctx context.Context, keyID uint, providerDestinationVersion, configVersion, testGeneration int, now time.Time) (applied bool, err error)
	UpsertObservedRateLimit(ctx context.Context, keyID uint, meter string, limit *int64, windowSecs *int64, remaining *int64, resetAt *time.Time, now time.Time) error
	IncrementAPIKeyBudgetSpent(ctx context.Context, apiKeyID uint, micros int64) error
	// RecordVideoCancelAudit writes the audit row one cancel action
	// leaves — the request-log row that says who cancelled what and what
	// the answer was. Best-effort on the caller's side: an audit write
	// that fails is logged by the store's owner and never reshapes the
	// HTTP answer the caller already earned.
	RecordVideoCancelAudit(ctx context.Context, entry VideoCancelAudit) error
	// RecordVideoExtensionAudit writes the audit row one extension action
	// leaves — the same request-log shape under its own source word, for
	// the submit-shaped action that continues a completed job's film.
	// Best-effort on the caller's side like the cancel row: a write that
	// fails is logged and never reshapes the HTTP answer.
	RecordVideoExtensionAudit(ctx context.Context, entry VideoExtensionAudit) error
}

// VideoTasks is the video job domain behind a kernel port: the store
// the video modality submits through, the budget door its speech
// sibling shares, the getter the job resource routes read, and the
// cancel and extension conversations the task routes drive. The poller
// that drives upstream task state is kernel-side (see
// NewVideoTaskPoller); this port is the persistent domain around it.
type VideoTasks interface {
	Create(ctx context.Context, task *VideoTask, now time.Time) error
	PrecheckBudget(ctx context.Context, apiKeyID uint, modelName, size string, seconds int, hasReference bool) error
	Get(ctx context.Context, apiKeyID uint, id string, now time.Time) (*VideoTask, error)
	// Cancel runs the cancel conversation for one owned task: ownership,
	// state machine, the fresh-upstream race guard, the dialect's cancel
	// verb. The verdict tells the caller which answer to render; the
	// errors are the port's own sentinels.
	Cancel(ctx context.Context, apiKeyID uint, id string, now time.Time) (*VideoTask, VideoCancelVerdict, error)
	// Extend runs the extension conversation for one owned task: the
	// source checks, the pinned submit through the domain's dialer, and
	// the new row's pricing and budget gate. The returned row is the new
	// task on success, the source row a refusal was judged against (nil
	// when even that never loaded); the errors are the port's own
	// sentinels and refusal type.
	Extend(ctx context.Context, apiKeyID uint, id string, ask ExtensionAsk, now time.Time) (*VideoTask, error)
}

// UpstreamVideoTaskPoller is the exported name of the kernel-side task
// poller a deployment wraps for its video job domain.
type UpstreamVideoTaskPoller = videoTaskQuerier

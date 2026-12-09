package osswire

import (
	"context"
	"errors"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/repository"

	"gorm.io/gorm"
)

// VideoStore implements the videotask domain's Store over this
// deployment's repository, converting rows into the kernel vocabulary.
type VideoStore struct{ db *gorm.DB }

// NewVideoStore wires the domain's data port to the repository.
func NewVideoStore(db *gorm.DB) *VideoStore { return &VideoStore{db: db} }

func (s *VideoStore) notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return rows.ErrNotFound
	}
	return err
}

func (s *VideoStore) FindModelByName(ctx context.Context, name string) (*rows.Model, error) {
	m, err := repository.FindModelByName(s.db.WithContext(ctx), name)
	if err != nil {
		return nil, s.notFound(err)
	}
	out := Model(m)
	return &out, nil
}

func (s *VideoStore) ListModelCandidatesByModelID(ctx context.Context, modelID uint) ([]rows.ModelCandidate, error) {
	cs, err := repository.ListModelCandidatesByModelID(s.db.WithContext(ctx), modelID)
	if err != nil {
		return nil, err
	}
	return Candidates(cs), nil
}

func (s *VideoStore) FindModelCandidateByID(ctx context.Context, id uint) (*rows.ModelCandidate, error) {
	c, err := repository.FindModelCandidateByID(s.db.WithContext(ctx), id)
	if err != nil {
		return nil, s.notFound(err)
	}
	out := Candidate(c)
	return &out, nil
}

func (s *VideoStore) FindAPIKeyByID(ctx context.Context, id uint) (*rows.APIKey, error) {
	k, err := repository.FindAPIKeyByID(s.db.WithContext(ctx), id)
	if err != nil {
		return nil, s.notFound(err)
	}
	return APIKey(k), nil
}

func (s *VideoStore) CreateVideoTask(ctx context.Context, task *rows.VideoTask) error {
	return repository.CreateVideoTask(s.db.WithContext(ctx), rowsVideoToModel(task))
}

func (s *VideoStore) FindVideoTaskForOwner(ctx context.Context, apiKeyID uint, id string) (*rows.VideoTask, error) {
	t, err := repository.FindVideoTaskForOwner(s.db.WithContext(ctx), apiKeyID, id)
	if err != nil {
		return nil, s.notFound(err)
	}
	return rowsVideoFromModel(t), nil
}

func (s *VideoStore) SaveVideoTaskPollResult(ctx context.Context, id string, result map[string]any, now time.Time) (bool, error) {
	return repository.SaveVideoTaskPollResult(s.db.WithContext(ctx), id, result, now)
}

func (s *VideoStore) ClaimVideoTaskPoll(ctx context.Context, apiKeyID uint, id string, prev, next time.Time) (bool, error) {
	return repository.ClaimVideoTaskPoll(s.db.WithContext(ctx), apiKeyID, id, prev, next)
}

func (s *VideoStore) FindModelCandidateByProviderAndModelName(ctx context.Context, providerID uint, providerModelName string) (*rows.ModelCandidate, error) {
	c, err := repository.FindModelCandidateByProviderAndModelName(s.db.WithContext(ctx), providerID, providerModelName)
	if err != nil {
		return nil, s.notFound(err)
	}
	out := Candidate(c)
	return &out, nil
}

func (s *VideoStore) ChargeVideoTask(ctx context.Context, id string, micros int64, servedModelPriceFallback bool, now time.Time) (bool, error) {
	return repository.ChargeVideoTask(s.db.WithContext(ctx), id, micros, servedModelPriceFallback, now)
}

func (s *VideoStore) UpdateRequestLogVideoSettlement(ctx context.Context, requestID string, micros int64, costKnown bool, seconds int, usageMs *int64, outputTokens int, snapshot string) error {
	return repository.UpdateRequestLogVideoSettlement(s.db.WithContext(ctx), requestID, micros, costKnown, seconds, usageMs, outputTokens, snapshot)
}

// RecordVideoCallbackAudit writes the audit row one callback notification
// leaves — the repository's one assembly of the callback request-log row,
// shared by every shim of the domain's Store.
func (s *VideoStore) RecordVideoCallbackAudit(ctx context.Context, entry rows.VideoCallbackAudit) error {
	return repository.CreateVideoCallbackAudit(s.db.WithContext(ctx), entry.RequestID, entry.APIKeyID, entry.ModelName,
		entry.StatusCode, entry.Path, entry.FailReason, entry.Detail)
}

func (s *VideoStore) ListVideoTasksDueForPoll(ctx context.Context, olderThan time.Time, limit int) ([]rows.VideoTask, error) {
	tasks, err := repository.ListVideoTasksDueForPoll(s.db.WithContext(ctx), olderThan, limit)
	if err != nil {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *rowsVideoFromModel(&tasks[i]))
	}
	return out, nil
}

func (s *VideoStore) ClaimVideoTaskPollForSweep(ctx context.Context, id string, prev, next time.Time) (bool, error) {
	return repository.ClaimVideoTaskPollForSweep(s.db.WithContext(ctx), id, prev, next)
}

func (s *VideoStore) ExpireConfirmedVideoTasks(ctx context.Context, ids []string, now time.Time) ([]rows.VideoTask, error) {
	expired, err := repository.ExpireConfirmedVideoTasks(s.db.WithContext(ctx), ids, now)
	if err != nil || len(expired) == 0 {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(expired))
	for i := range expired {
		out = append(out, *rowsVideoFromModel(&expired[i]))
	}
	return out, nil
}

func (s *VideoStore) ListProviderInFlightVideoTasks(ctx context.Context, providerID uint) ([]rows.VideoTask, error) {
	tasks, err := repository.ListProviderInFlightVideoTasks(s.db.WithContext(ctx), providerID)
	if err != nil {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *rowsVideoFromModel(&tasks[i]))
	}
	return out, nil
}

func (s *VideoStore) ExpireProviderInFlightVideoTasks(ctx context.Context, providerID uint, newDestinationVersion int, now time.Time) ([]rows.VideoTask, error) {
	expired, err := repository.ExpireProviderInFlightVideoTasks(s.db.WithContext(ctx), providerID, newDestinationVersion, now)
	if err != nil || len(expired) == 0 {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(expired))
	for i := range expired {
		out = append(out, *rowsVideoFromModel(&expired[i]))
	}
	return out, nil
}

func (s *VideoStore) SumInFlightVideoEstimated(ctx context.Context, apiKeyID uint) (int64, error) {
	return repository.SumInFlightVideoEstimated(s.db.WithContext(ctx), apiKeyID)
}

func (s *VideoStore) ListUnbilledCompletedVideoTasks(ctx context.Context) ([]rows.VideoTask, error) {
	tasks, err := repository.ListUnbilledCompletedVideoTasks(s.db.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *rowsVideoFromModel(&tasks[i]))
	}
	return out, nil
}

func rowsVideoToModel(t *rows.VideoTask) *model.VideoTask {
	var keyID *uint
	if t.APIKeyID != 0 {
		owned := t.APIKeyID
		keyID = &owned
	}
	// The credential suffix folds the same way its column does: an empty
	// word in this vocabulary is "nothing recorded", and the column says
	// that with NULL, never with ''.
	var credentialSuffix *string
	if t.ProviderKeyID != "" {
		suffix := t.ProviderKeyID
		credentialSuffix = &suffix
	}
	// The extension lineage folds the same way: an empty word is "born
	// from its own submit", and the column says that with NULL.
	var remixedFrom *string
	if t.RemixedFromVideoID != "" {
		source := t.RemixedFromVideoID
		remixedFrom = &source
	}
	// The callback endpoint folds the same way: an empty word is "no
	// callback was asked for", and the column says that with NULL.
	var callbackURL *string
	if t.CallbackURL != "" {
		endpoint := t.CallbackURL
		callbackURL = &endpoint
	}
	return &model.VideoTask{
		ID: t.ID, APIKeyID: keyID, ModelID: t.ModelID, ModelName: t.ModelName,
		CandidateID: t.CandidateID, ProviderID: t.ProviderID, ProviderModelName: t.ProviderModelName,
		ProviderTaskID: t.ProviderTaskID, DestinationVersion: t.DestinationVersion,
		RequestID: t.RequestID, Status: t.Status, ErrorCode: t.ErrorCode, ErrorMessage: t.ErrorMessage,
		RequestSnapshot: t.RequestSnapshot, Size: t.Size, Seconds: t.Seconds,
		ResultURL: t.ResultURL, CoverURL: t.CoverURL, UsageSeconds: t.UsageSeconds,
		UsageMS: t.UsageMs, UsageTokens: t.UsageTokens, UsageInputImages: t.UsageInputImages,
		PricingSnapshot: t.PricingSnapshot,
		Source:          t.Source, ProviderKeyID: credentialSuffix, ServedModel: t.ServedModel,
		ServedModelPriceFallback: t.ServedModelPriceFallback,
		RemixedFromVideoID:       remixedFrom, CallbackURL: callbackURL,
		EstimatedMicros: t.EstimatedMicros, Billed: t.Billed, BilledMicros: t.BilledMicros,
		ExpiresAt: t.ExpiresAt, LastPolledAt: t.LastPolledAt,
		UpstreamSubmittedAt: t.UpstreamSubmittedAt, UpstreamCompletedAt: t.UpstreamCompletedAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

// VideoTaskFromModel copies a stored video task row into the kernel
// vocabulary — the exported face of the conversion the domain's Store
// shim runs. The paths outside the shim that hold model rows and must
// hand them to the kernel's notification seam (the provider service's
// own transactional expiries) convert through here, so the field set
// never forks.
func VideoTaskFromModel(t *model.VideoTask) *rows.VideoTask {
	return rowsVideoFromModel(t)
}

func rowsVideoFromModel(t *model.VideoTask) *rows.VideoTask {
	out := &rows.VideoTask{
		ID: t.ID, ModelID: t.ModelID, ModelName: t.ModelName,
		CandidateID: t.CandidateID, ProviderID: t.ProviderID, ProviderModelName: t.ProviderModelName,
		ProviderTaskID: t.ProviderTaskID, DestinationVersion: t.DestinationVersion,
		RequestID: t.RequestID, Status: t.Status, ErrorCode: t.ErrorCode, ErrorMessage: t.ErrorMessage,
		RequestSnapshot: t.RequestSnapshot, Size: t.Size, Seconds: t.Seconds,
		ResultURL: t.ResultURL, CoverURL: t.CoverURL, UsageSeconds: t.UsageSeconds,
		UsageMs: t.UsageMS, UsageTokens: t.UsageTokens, UsageInputImages: t.UsageInputImages,
		PricingSnapshot: t.PricingSnapshot,
		Source:          t.Source, ServedModel: t.ServedModel, ServedModelPriceFallback: t.ServedModelPriceFallback,
		EstimatedMicros: t.EstimatedMicros, Billed: t.Billed, BilledMicros: t.BilledMicros,
		ExpiresAt: t.ExpiresAt, LastPolledAt: t.LastPolledAt,
		UpstreamSubmittedAt: t.UpstreamSubmittedAt, UpstreamCompletedAt: t.UpstreamCompletedAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	if t.RemixedFromVideoID != nil {
		out.RemixedFromVideoID = *t.RemixedFromVideoID
	}
	if t.CallbackURL != nil {
		out.CallbackURL = *t.CallbackURL
	}
	if t.APIKeyID != nil {
		out.APIKeyID = *t.APIKeyID
	}
	if t.ProviderKeyID != nil {
		out.ProviderKeyID = *t.ProviderKeyID
	}
	return out
}

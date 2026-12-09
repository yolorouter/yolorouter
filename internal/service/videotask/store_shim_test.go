package videotask

// Test-store shim: the domain's tests drive it through the same Store
// port production goes through, implemented here straight over the
// repository — imports a test file may carry even though the domain's
// production files may not.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/internal/testutil"

	"gorm.io/gorm"
)

type testStore struct{ db *gorm.DB }

func testStoreFrom(db *gorm.DB) *testStore { return &testStore{db: db} }

func (s *testStore) notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return rows.ErrNotFound
	}
	return err
}

func (s *testStore) FindModelByName(ctx context.Context, name string) (*rows.Model, error) {
	m, err := repository.FindModelByName(s.db.WithContext(ctx), name)
	if err != nil {
		return nil, s.notFound(err)
	}
	return &rows.Model{ID: m.ID, Name: m.Name, ManagementStatus: m.ManagementStatus,
		SchedulingMode: rows.SchedulingMode(m.SchedulingMode), OutputModalities: m.OutputModalities}, nil
}

// providerRows copies the provider face the domain reads off a candidate
// listing — the base URL the video range judgment routes on, beside the
// identity fields.
func providerRows(p *model.Provider) *rows.Provider {
	if p == nil {
		return nil
	}
	return &rows.Provider{ID: p.ID, Name: p.Name, ProviderType: p.ProviderType,
		BaseURL: p.BaseURL, ManagementStatus: p.ManagementStatus,
		DestinationVersion: p.DestinationVersion, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

func (s *testStore) ListModelCandidatesByModelID(ctx context.Context, modelID uint) ([]rows.ModelCandidate, error) {
	cs, err := repository.ListModelCandidatesByModelID(s.db.WithContext(ctx), modelID)
	if err != nil {
		return nil, err
	}
	out := make([]rows.ModelCandidate, 0, len(cs))
	for i := range cs {
		c := &cs[i]
		out = append(out, rows.ModelCandidate{ID: c.ID, ModelID: c.ModelID, ProviderID: c.ProviderID,
			ProviderModelName: c.ProviderModelName, Provider: providerRows(c.Provider),
			InputPrice: c.InputPrice, OutputPrice: c.OutputPrice,
			MaxOutput: c.MaxOutput, BillingMode: c.BillingMode, VideoPricingTiers: c.VideoPricingTiers,
			ManagementStatus: c.ManagementStatus, VerificationStatus: c.VerificationStatus, SortOrder: c.SortOrder})
	}
	return out, nil
}

func (s *testStore) FindModelCandidateByID(ctx context.Context, id uint) (*rows.ModelCandidate, error) {
	c, err := repository.FindModelCandidateByID(s.db.WithContext(ctx), id)
	if err != nil {
		return nil, s.notFound(err)
	}
	return &rows.ModelCandidate{ID: c.ID, ModelID: c.ModelID, ProviderID: c.ProviderID,
		ProviderModelName: c.ProviderModelName, InputPrice: c.InputPrice, OutputPrice: c.OutputPrice,
		MaxOutput: c.MaxOutput, BillingMode: c.BillingMode, VideoPricingTiers: c.VideoPricingTiers,
		ManagementStatus: c.ManagementStatus, VerificationStatus: c.VerificationStatus, SortOrder: c.SortOrder}, nil
}

func (s *testStore) FindAPIKeyByID(ctx context.Context, id uint) (*rows.APIKey, error) {
	k, err := repository.FindAPIKeyByID(s.db.WithContext(ctx), id)
	if err != nil {
		return nil, s.notFound(err)
	}
	return &rows.APIKey{ID: k.ID, UserID: k.UserID, Status: k.Status,
		BudgetLimitMicros: k.BudgetLimitMicros, BudgetSpentMicros: k.BudgetSpentMicros,
		EncryptedKey: k.EncryptedKey}, nil
}

func (s *testStore) CreateVideoTask(ctx context.Context, task *rows.VideoTask) error {
	return repository.CreateVideoTask(s.db.WithContext(ctx), videoToModel(task))
}

func (s *testStore) FindVideoTaskForOwner(ctx context.Context, apiKeyID uint, id string) (*rows.VideoTask, error) {
	t, err := repository.FindVideoTaskForOwner(s.db.WithContext(ctx), apiKeyID, id)
	if err != nil {
		return nil, s.notFound(err)
	}
	return videoFromModel(t), nil
}

func (s *testStore) SaveVideoTaskPollResult(ctx context.Context, id string, result map[string]any, now time.Time) (bool, error) {
	return repository.SaveVideoTaskPollResult(s.db.WithContext(ctx), id, result, now)
}

func (s *testStore) ClaimVideoTaskPoll(ctx context.Context, apiKeyID uint, id string, prev, next time.Time) (bool, error) {
	return repository.ClaimVideoTaskPoll(s.db.WithContext(ctx), apiKeyID, id, prev, next)
}

func (s *testStore) FindModelCandidateByProviderAndModelName(ctx context.Context, providerID uint, providerModelName string) (*rows.ModelCandidate, error) {
	c, err := repository.FindModelCandidateByProviderAndModelName(s.db.WithContext(ctx), providerID, providerModelName)
	if err != nil {
		return nil, s.notFound(err)
	}
	return &rows.ModelCandidate{ID: c.ID, ModelID: c.ModelID, ProviderID: c.ProviderID,
		ProviderModelName: c.ProviderModelName, InputPrice: c.InputPrice, OutputPrice: c.OutputPrice,
		MaxOutput: c.MaxOutput, BillingMode: c.BillingMode, VideoPricingTiers: c.VideoPricingTiers,
		ManagementStatus: c.ManagementStatus, VerificationStatus: c.VerificationStatus, SortOrder: c.SortOrder}, nil
}

func (s *testStore) ChargeVideoTask(ctx context.Context, id string, micros int64, servedModelPriceFallback bool, now time.Time) (bool, error) {
	return repository.ChargeVideoTask(s.db.WithContext(ctx), id, micros, servedModelPriceFallback, now)
}

func (s *testStore) UpdateRequestLogVideoSettlement(ctx context.Context, requestID string, micros int64, costKnown bool, seconds int, usageMs *int64, outputTokens int, snapshot string) error {
	return repository.UpdateRequestLogVideoSettlement(s.db.WithContext(ctx), requestID, micros, costKnown, seconds, usageMs, outputTokens, snapshot)
}

func (s *testStore) ListVideoTasksDueForPoll(ctx context.Context, olderThan time.Time, limit int) ([]rows.VideoTask, error) {
	tasks, err := repository.ListVideoTasksDueForPoll(s.db.WithContext(ctx), olderThan, limit)
	if err != nil {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *videoFromModel(&tasks[i]))
	}
	return out, nil
}

func (s *testStore) ClaimVideoTaskPollForSweep(ctx context.Context, id string, prev, next time.Time) (bool, error) {
	return repository.ClaimVideoTaskPollForSweep(s.db.WithContext(ctx), id, prev, next)
}

func (s *testStore) ExpireConfirmedVideoTasks(ctx context.Context, ids []string, now time.Time) ([]rows.VideoTask, error) {
	expired, err := repository.ExpireConfirmedVideoTasks(s.db.WithContext(ctx), ids, now)
	if err != nil || len(expired) == 0 {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(expired))
	for i := range expired {
		out = append(out, *videoFromModel(&expired[i]))
	}
	return out, nil
}

func (s *testStore) ListProviderInFlightVideoTasks(ctx context.Context, providerID uint) ([]rows.VideoTask, error) {
	tasks, err := repository.ListProviderInFlightVideoTasks(s.db.WithContext(ctx), providerID)
	if err != nil {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *videoFromModel(&tasks[i]))
	}
	return out, nil
}

func (s *testStore) ExpireProviderInFlightVideoTasks(ctx context.Context, providerID uint, newDestinationVersion int, now time.Time) ([]rows.VideoTask, error) {
	expired, err := repository.ExpireProviderInFlightVideoTasks(s.db.WithContext(ctx), providerID, newDestinationVersion, now)
	if err != nil || len(expired) == 0 {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(expired))
	for i := range expired {
		out = append(out, *videoFromModel(&expired[i]))
	}
	return out, nil
}

func (s *testStore) RecordVideoCallbackAudit(ctx context.Context, entry rows.VideoCallbackAudit) error {
	return repository.CreateVideoCallbackAudit(s.db.WithContext(ctx), entry.RequestID, entry.APIKeyID, entry.ModelName,
		entry.StatusCode, entry.Path, entry.FailReason, entry.Detail)
}

func (s *testStore) SumInFlightVideoEstimated(ctx context.Context, apiKeyID uint) (int64, error) {
	return repository.SumInFlightVideoEstimated(s.db.WithContext(ctx), apiKeyID)
}

func (s *testStore) ListUnbilledCompletedVideoTasks(ctx context.Context) ([]rows.VideoTask, error) {
	tasks, err := repository.ListUnbilledCompletedVideoTasks(s.db.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	out := make([]rows.VideoTask, 0, len(tasks))
	for i := range tasks {
		out = append(out, *videoFromModel(&tasks[i]))
	}
	return out, nil
}

func videoToModel(t *rows.VideoTask) *model.VideoTask {
	var keyID *uint
	if t.APIKeyID != 0 {
		owned := t.APIKeyID
		keyID = &owned
	}
	var credentialSuffix *string
	if t.ProviderKeyID != "" {
		suffix := t.ProviderKeyID
		credentialSuffix = &suffix
	}
	var callbackURL *string
	if t.CallbackURL != "" {
		endpoint := t.CallbackURL
		callbackURL = &endpoint
	}
	return &model.VideoTask{ID: t.ID, APIKeyID: keyID, ModelID: t.ModelID, ModelName: t.ModelName,
		CandidateID: t.CandidateID, ProviderID: t.ProviderID, ProviderModelName: t.ProviderModelName,
		ProviderTaskID: t.ProviderTaskID, DestinationVersion: t.DestinationVersion, RequestID: t.RequestID,
		Status: t.Status, ErrorCode: t.ErrorCode, ErrorMessage: t.ErrorMessage, RequestSnapshot: t.RequestSnapshot,
		Size: t.Size, Seconds: t.Seconds, ResultURL: t.ResultURL, CoverURL: t.CoverURL, UsageSeconds: t.UsageSeconds,
		UsageMS: t.UsageMs, UsageTokens: t.UsageTokens, UsageInputImages: t.UsageInputImages, PricingSnapshot: t.PricingSnapshot,
		Source: t.Source, ProviderKeyID: credentialSuffix, ServedModel: t.ServedModel,
		ServedModelPriceFallback: t.ServedModelPriceFallback,
		CallbackURL:              callbackURL,
		EstimatedMicros:          t.EstimatedMicros, Billed: t.Billed, BilledMicros: t.BilledMicros, ExpiresAt: t.ExpiresAt,
		LastPolledAt: t.LastPolledAt, UpstreamSubmittedAt: t.UpstreamSubmittedAt, UpstreamCompletedAt: t.UpstreamCompletedAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

func videoFromModel(t *model.VideoTask) *rows.VideoTask {
	out := &rows.VideoTask{ID: t.ID, ModelID: t.ModelID, ModelName: t.ModelName,
		CandidateID: t.CandidateID, ProviderID: t.ProviderID, ProviderModelName: t.ProviderModelName,
		ProviderTaskID: t.ProviderTaskID, DestinationVersion: t.DestinationVersion, RequestID: t.RequestID,
		Status: t.Status, ErrorCode: t.ErrorCode, ErrorMessage: t.ErrorMessage, RequestSnapshot: t.RequestSnapshot,
		Size: t.Size, Seconds: t.Seconds, ResultURL: t.ResultURL, CoverURL: t.CoverURL, UsageSeconds: t.UsageSeconds,
		UsageMs: t.UsageMS, UsageTokens: t.UsageTokens, UsageInputImages: t.UsageInputImages, PricingSnapshot: t.PricingSnapshot,
		Source: t.Source, ServedModel: t.ServedModel, ServedModelPriceFallback: t.ServedModelPriceFallback,
		EstimatedMicros: t.EstimatedMicros, Billed: t.Billed, BilledMicros: t.BilledMicros, ExpiresAt: t.ExpiresAt,
		LastPolledAt: t.LastPolledAt, UpstreamSubmittedAt: t.UpstreamSubmittedAt, UpstreamCompletedAt: t.UpstreamCompletedAt,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
	if t.APIKeyID != nil {
		out.APIKeyID = *t.APIKeyID
	}
	if t.ProviderKeyID != nil {
		out.ProviderKeyID = *t.ProviderKeyID
	}
	if t.CallbackURL != nil {
		out.CallbackURL = *t.CallbackURL
	}
	return out
}

// The observed-usage columns must survive the shim's row conversions in
// both directions — the probe that caught this file missing them wrote
// the values into the database and watched them come back nil.
func TestVideoRowShimCarriesUsageColumns(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	store := testStoreFrom(db)
	ms, tokens := int64(5500), int64(585938)
	in := &rows.VideoTask{
		ID: "vid_shim", APIKeyID: 1, Status: rows.VideoTaskCompleted,
		UsageSeconds: 6, UsageMs: &ms, UsageTokens: &tokens,
	}
	if err := store.CreateVideoTask(context.Background(), in); err != nil {
		t.Fatalf("create: %v", err)
	}
	out, err := store.FindVideoTaskForOwner(context.Background(), 1, "vid_shim")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if out.UsageSeconds != 6 {
		t.Fatalf("usage seconds = %d, want 6", out.UsageSeconds)
	}
	if out.UsageMs == nil || *out.UsageMs != 5500 || out.UsageTokens == nil || *out.UsageTokens != 585938 {
		t.Fatalf("the usage columns must round-trip, got %v/%v", out.UsageMs, out.UsageTokens)
	}

	// The rows that never observed usage keep it that way both ways.
	plain := videoFromModel(videoToModel(&rows.VideoTask{ID: "vid_plain"}))
	if plain.UsageMs != nil || plain.UsageTokens != nil {
		t.Fatalf("unobserved usage must stay empty: %+v", plain)
	}
}

// The pricing snapshot must survive the shim's row conversions in both
// directions: settlement reads it back off the stored row, so a converter
// that drops it would silently re-price every task as legacy.
func TestVideoRowShimCarriesPricingSnapshot(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	store := testStoreFrom(db)
	in := &rows.VideoTask{
		ID: "vid_snap", APIKeyID: 1, Status: rows.VideoTaskPending,
		PricingSnapshot: `{"billing_mode":"video_token","resolution":"720P","unit_price":70}`,
	}
	if err := store.CreateVideoTask(context.Background(), in); err != nil {
		t.Fatalf("create: %v", err)
	}
	out, err := store.FindVideoTaskForOwner(context.Background(), 1, "vid_snap")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if out.PricingSnapshot != in.PricingSnapshot {
		t.Fatalf("the pricing snapshot must round-trip, got %q", out.PricingSnapshot)
	}
}

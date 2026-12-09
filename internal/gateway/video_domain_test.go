package gateway

// Test-side wiring of the real video job domain: the kernel's own tests
// exercise the actual Create/budget/settle machinery, so newSvc installs
// this the way the router assembly installs its adapter. A test file
// may import the storage-facing model package; production files may not.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
	"github.com/yolorouter/yolorouter/pkg/crypto"

	"gorm.io/gorm"
)

type testVideoTasks struct{ svc *videotask.Service }

func (v testVideoTasks) Create(ctx context.Context, task *VideoTask, now time.Time) error {
	if err := v.svc.Create(ctx, task, now); err != nil {
		return translateVideoErr(err)
	}
	return nil
}

func (v testVideoTasks) PrecheckBudget(ctx context.Context, apiKeyID uint, modelName, size string, seconds int, hasReference bool) error {
	return translateVideoErr(v.svc.PrecheckBudget(ctx, apiKeyID, modelName, size, seconds, hasReference))
}

func (v testVideoTasks) Get(ctx context.Context, apiKeyID uint, id string, now time.Time) (*VideoTask, error) {
	t, err := v.svc.Get(ctx, apiKeyID, id, now)
	if err != nil {
		return nil, translateVideoErr(err)
	}
	return t, nil
}

func (v testVideoTasks) Cancel(ctx context.Context, apiKeyID uint, id string, now time.Time) (*VideoTask, VideoCancelVerdict, error) {
	t, verdict, err := v.svc.Cancel(ctx, apiKeyID, id, now)
	if err != nil {
		// The row rides the refusal where one was loaded — the caller's
		// 400 names the state it stands in.
		return t, VideoCancelVerdictNone, translateVideoErr(err)
	}
	return t, translateCancelVerdict(verdict), nil
}

func (v testVideoTasks) Extend(ctx context.Context, apiKeyID uint, id string, ask ExtensionAsk, now time.Time) (*VideoTask, error) {
	t, err := v.svc.Extend(ctx, apiKeyID, id, videotask.ExtensionAsk{
		Prompt: ask.Prompt, Seconds: ask.Seconds, RequestID: ask.RequestID,
	}, now)
	if err != nil {
		// The row rides the refusal where one was loaded — the caller's
		// 400 names the source it was judged against.
		return t, translateVideoErr(err)
	}
	return t, nil
}

// translateCancelVerdict maps the domain's cancel verdict onto the
// kernel vocabulary's, word for word.
func translateCancelVerdict(verdict videotask.CancelVerdict) VideoCancelVerdict {
	switch verdict {
	case videotask.CancelVerdictCancelled:
		return VideoCancelVerdictCancelled
	case videotask.CancelVerdictUpstreamTerminal:
		return VideoCancelVerdictUpstreamTerminal
	case videotask.CancelVerdictUpstreamRunning:
		return VideoCancelVerdictUpstreamRunning
	case videotask.CancelVerdictUpstreamUnknown:
		return VideoCancelVerdictUpstreamUnknown
	}
	return VideoCancelVerdictNone
}

// testVideoQuerierAdapter adapts the kernel poller to the domain's
// Querier and Canceler, converting the task row in and the results out.
type testVideoQuerierAdapter struct{ poller *UpstreamVideoTaskPoller }

func (a testVideoQuerierAdapter) QueryTask(ctx context.Context, task rows.VideoTask) (videotask.QueryResult, error) {
	res, err := a.poller.PollTask(ctx, task)
	if err != nil {
		return videotask.QueryResult{}, err
	}
	return videotask.QueryResult{
		Status:          res.Status,
		ResultURL:       res.ResultURL,
		CoverURL:        res.CoverURL,
		UsageSeconds:    res.UsageSeconds,
		UsageMs:         res.UsageMs,
		UsageTokens:     res.CompletionTokens,
		InputImageCount: res.InputImageCount,
		ServedModel:     res.ServedModel,
		ErrorCode:       res.ErrorCode,
		ErrorMessage:    res.ErrorMessage,
	}, nil
}

func (a testVideoQuerierAdapter) CancelsTask(ctx context.Context, task rows.VideoTask) bool {
	return a.poller.CancelsTask(ctx, task)
}

func (a testVideoQuerierAdapter) CancelTask(ctx context.Context, task rows.VideoTask) error {
	return a.poller.CancelTask(ctx, task)
}

// SubmitExtension adapts the kernel poller's submit dial to the domain's
// Extender face, folding the dial's answer into the domain's submission
// shape — the production adapter's twin.
func (a testVideoQuerierAdapter) SubmitExtension(ctx context.Context, task rows.VideoTask, ask videotask.ExtensionAsk, totalSeconds int) (videotask.ExtensionSubmission, error) {
	taskID, destinationVersion, err := a.poller.SubmitExtension(ctx, task, ask.Prompt, totalSeconds)
	if err != nil {
		return videotask.ExtensionSubmission{}, err
	}
	return videotask.ExtensionSubmission{ProviderTaskID: taskID, DestinationVersion: destinationVersion}, nil
}

// newTestVideoTasks builds the real domain over the test database; the
// poller rides the service's own client so polls use the same
// loopback-enabled transport the tests swap in.
func newTestVideoTasks(t *testing.T, db *gorm.DB, secrets crypto.SecretBox, store Store, client *UpstreamClient) testVideoTasks {
	t.Helper()
	poller := NewVideoTaskPoller(store, secrets, client)
	return testVideoTasks{svc: videotask.NewService(testVideoStoreFrom(db), testVideoQuerierAdapter{poller: poller})}
}

// translateVideoErr maps the domain's own error types onto the kernel
// vocabulary's, so the kernel's errors.As/Is checks see what they expect
// through the port.
func translateVideoErr(err error) error {
	var budget *videotask.BudgetExceededError
	if errors.As(err, &budget) {
		return &rows.BudgetExceededError{Limit: budget.Limit, Spent: budget.Spent, InFlight: budget.InFlight, Ask: budget.Ask}
	}
	var overflow *videotask.PricingOverflowError
	if errors.As(err, &overflow) {
		return &rows.PricingOverflowError{UnitPrice: overflow.UnitPrice, Seconds: overflow.Seconds}
	}
	var refusal *videotask.ExtensionRefusal
	if errors.As(err, &refusal) {
		return &rows.ExtensionRefusal{Message: refusal.Message}
	}
	if errors.Is(err, repository.ErrVideoTaskNotFound) {
		return rows.ErrVideoTaskNotFound
	}
	if errors.Is(err, videotask.ErrVideoTaskTerminal) {
		return rows.ErrVideoTaskTerminal
	}
	if errors.Is(err, videotask.ErrCancelUnsupported) {
		return rows.ErrCancelUnsupported
	}
	if errors.Is(err, videotask.ErrExtenderUnavailable) {
		return rows.ErrExtenderUnavailable
	}
	return err
}

// testVideoStoreFrom builds a videotask Store over the test database so
// the real domain (Create/budget/settle) runs in the kernel's own tests.
type testVideoStore struct{ inner *testStore }

func testVideoStoreFrom(db *gorm.DB) *testVideoStore {
	return &testVideoStore{inner: testStoreFrom(db)}
}

func (s *testVideoStore) FindModelByName(ctx context.Context, name string) (*rows.Model, error) {
	return s.inner.FindModelByName(ctx, name)
}
func (s *testVideoStore) ListModelCandidatesByModelID(ctx context.Context, modelID uint) ([]rows.ModelCandidate, error) {
	return s.inner.ListModelCandidatesByModelID(ctx, modelID)
}
func (s *testVideoStore) FindModelCandidateByID(ctx context.Context, id uint) (*rows.ModelCandidate, error) {
	return s.inner.FindModelCandidateByID(ctx, id)
}
func (s *testVideoStore) FindAPIKeyByID(ctx context.Context, id uint) (*rows.APIKey, error) {
	return s.inner.FindAPIKeyByID(ctx, id)
}
func (s *testVideoStore) CreateVideoTask(ctx context.Context, task *rows.VideoTask) error {
	return s.inner.CreateVideoTask(ctx, task)
}
func (s *testVideoStore) FindVideoTaskForOwner(ctx context.Context, apiKeyID uint, id string) (*rows.VideoTask, error) {
	return s.inner.FindVideoTaskForOwner(ctx, apiKeyID, id)
}
func (s *testVideoStore) SaveVideoTaskPollResult(ctx context.Context, id string, result map[string]any, now time.Time) (bool, error) {
	return s.inner.SaveVideoTaskPollResult(ctx, id, result, now)
}
func (s *testVideoStore) ClaimVideoTaskPoll(ctx context.Context, apiKeyID uint, id string, prev, next time.Time) (bool, error) {
	return s.inner.ClaimVideoTaskPoll(ctx, apiKeyID, id, prev, next)
}
func (s *testVideoStore) FindModelCandidateByProviderAndModelName(ctx context.Context, providerID uint, providerModelName string) (*rows.ModelCandidate, error) {
	return s.inner.FindModelCandidateByProviderAndModelName(ctx, providerID, providerModelName)
}

func (s *testVideoStore) ChargeVideoTask(ctx context.Context, id string, micros int64, servedModelPriceFallback bool, now time.Time) (bool, error) {
	return s.inner.ChargeVideoTask(ctx, id, micros, servedModelPriceFallback, now)
}
func (s *testVideoStore) UpdateRequestLogVideoSettlement(ctx context.Context, requestID string, micros int64, costKnown bool, seconds int, usageMs *int64, outputTokens int, snapshot string) error {
	return s.inner.UpdateRequestLogVideoSettlement(ctx, requestID, micros, costKnown, seconds, usageMs, outputTokens, snapshot)
}
func (s *testVideoStore) ListVideoTasksDueForPoll(ctx context.Context, olderThan time.Time, limit int) ([]rows.VideoTask, error) {
	return s.inner.ListVideoTasksDueForPoll(ctx, olderThan, limit)
}

func (s *testVideoStore) ClaimVideoTaskPollForSweep(ctx context.Context, id string, prev, next time.Time) (bool, error) {
	return s.inner.ClaimVideoTaskPollForSweep(ctx, id, prev, next)
}

func (s *testVideoStore) ExpireConfirmedVideoTasks(ctx context.Context, ids []string, now time.Time) ([]rows.VideoTask, error) {
	return s.inner.ExpireConfirmedVideoTasks(ctx, ids, now)
}

func (s *testVideoStore) ListProviderInFlightVideoTasks(ctx context.Context, providerID uint) ([]rows.VideoTask, error) {
	return s.inner.ListProviderInFlightVideoTasks(ctx, providerID)
}
func (s *testVideoStore) ExpireProviderInFlightVideoTasks(ctx context.Context, providerID uint, newDestinationVersion int, now time.Time) ([]rows.VideoTask, error) {
	return s.inner.ExpireProviderInFlightVideoTasks(ctx, providerID, newDestinationVersion, now)
}

func (s *testVideoStore) RecordVideoCallbackAudit(ctx context.Context, entry rows.VideoCallbackAudit) error {
	return s.inner.RecordVideoCallbackAudit(ctx, entry)
}
func (s *testVideoStore) SumInFlightVideoEstimated(ctx context.Context, apiKeyID uint) (int64, error) {
	return s.inner.SumInFlightVideoEstimated(ctx, apiKeyID)
}
func (s *testVideoStore) ListUnbilledCompletedVideoTasks(ctx context.Context) ([]rows.VideoTask, error) {
	return s.inner.ListUnbilledCompletedVideoTasks(ctx)
}

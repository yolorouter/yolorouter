package osswire

import (
	"context"
	"errors"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway"
	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
)

// VideoTasks adapts the video job domain to the kernel's collaborator
// port, converting task rows both ways at the boundary.
type VideoTasks struct {
	svc *videotask.Service
}

// NewVideoTasks wraps the domain service as the kernel port.
func NewVideoTasks(svc *videotask.Service) *VideoTasks {
	return &VideoTasks{svc: svc}
}

func (v *VideoTasks) Create(ctx context.Context, task *rows.VideoTask, now time.Time) error {
	if err := v.svc.Create(ctx, task, now); err != nil {
		return translateVideoErr(err)
	}
	// The domain mutates the task row in place (id minting, expiry
	// horizon, price estimate); the caller's rows.VideoTask is the same
	// object, so no writeback is needed.
	return nil
}

func (v *VideoTasks) PrecheckBudget(ctx context.Context, apiKeyID uint, modelName, size string, seconds int, hasReference bool) error {
	return translateVideoErr(v.svc.PrecheckBudget(ctx, apiKeyID, modelName, size, seconds, hasReference))
}

func (v *VideoTasks) Get(ctx context.Context, apiKeyID uint, id string, now time.Time) (*rows.VideoTask, error) {
	return v.svc.Get(ctx, apiKeyID, id, now)
}

func (v *VideoTasks) Cancel(ctx context.Context, apiKeyID uint, id string, now time.Time) (*rows.VideoTask, rows.VideoCancelVerdict, error) {
	task, verdict, err := v.svc.Cancel(ctx, apiKeyID, id, now)
	if err != nil {
		// The row rides the refusal where one was loaded — the caller's
		// 400 names the state it stands in.
		return task, rows.VideoCancelVerdictNone, translateVideoErr(err)
	}
	return task, cancelVerdictFromDomain(verdict), nil
}

func (v *VideoTasks) Extend(ctx context.Context, apiKeyID uint, id string, ask rows.ExtensionAsk, now time.Time) (*rows.VideoTask, error) {
	task, err := v.svc.Extend(ctx, apiKeyID, id, videotask.ExtensionAsk{
		Prompt: ask.Prompt, Seconds: ask.Seconds, RequestID: ask.RequestID,
	}, now)
	if err != nil {
		// The row rides the refusal where one was loaded — the caller's
		// 400 names the source it was judged against.
		return task, translateVideoErr(err)
	}
	return task, nil
}

// cancelVerdictFromDomain maps the domain's cancel verdict onto the
// kernel vocabulary's, word for word — the same ladder, one conversion
// named here so tests can hold every step.
func cancelVerdictFromDomain(verdict videotask.CancelVerdict) rows.VideoCancelVerdict {
	switch verdict {
	case videotask.CancelVerdictCancelled:
		return rows.VideoCancelVerdictCancelled
	case videotask.CancelVerdictUpstreamTerminal:
		return rows.VideoCancelVerdictUpstreamTerminal
	case videotask.CancelVerdictUpstreamRunning:
		return rows.VideoCancelVerdictUpstreamRunning
	case videotask.CancelVerdictUpstreamUnknown:
		return rows.VideoCancelVerdictUpstreamUnknown
	}
	return rows.VideoCancelVerdictNone
}

// QuerierAdapter turns the kernel's poller into the domain service's
// Querier, converting the task row in and the query result out.
type QuerierAdapter struct {
	Poller *gateway.UpstreamVideoTaskPoller
}

// SubmitExtension implements videotask.Extender, forwarding the submit
// dial to the poller the adapter already wraps and folding the dial's
// answer into the domain's submission shape.
func (a QuerierAdapter) SubmitExtension(ctx context.Context, task rows.VideoTask, ask videotask.ExtensionAsk, totalSeconds int) (videotask.ExtensionSubmission, error) {
	taskID, destinationVersion, err := a.Poller.SubmitExtension(ctx, task, ask.Prompt, totalSeconds)
	if err != nil {
		return videotask.ExtensionSubmission{}, err
	}
	return videotask.ExtensionSubmission{ProviderTaskID: taskID, DestinationVersion: destinationVersion}, nil
}

// queryResultFromRows converts one kernel poll result into the task
// domain's vocabulary, field by field — the whole conversion QueryTask
// performs after the poll, named so tests can hold every field (the
// observed usage among them) without standing up a poller.
func queryResultFromRows(res rows.QueryResult) videotask.QueryResult {
	return videotask.QueryResult{
		Status:       res.Status,
		ResultURL:    res.ResultURL,
		CoverURL:     res.CoverURL,
		UsageSeconds: res.UsageSeconds,
		// The observed usage crosses under the names the task row's
		// columns use: the millisecond duration, the token count a
		// token-priced completion reported, and the input-picture count
		// the picture-metering family's overage reads.
		UsageMs:         res.UsageMs,
		UsageTokens:     res.CompletionTokens,
		InputImageCount: res.InputImageCount,
		ServedModel:     res.ServedModel,
		ErrorCode:       res.ErrorCode,
		ErrorMessage:    res.ErrorMessage,
	}
}

// QueryTask implements videotask.Querier.
func (a QuerierAdapter) QueryTask(ctx context.Context, task rows.VideoTask) (videotask.QueryResult, error) {
	res, err := a.Poller.PollTask(ctx, task)
	if err != nil {
		return videotask.QueryResult{}, err
	}
	return queryResultFromRows(res), nil
}

// CancelsTask implements videotask.Canceler, forwarding the dialect
// judgment to the poller the adapter already wraps.
func (a QuerierAdapter) CancelsTask(ctx context.Context, task rows.VideoTask) bool {
	return a.Poller.CancelsTask(ctx, task)
}

// CancelTask implements videotask.Canceler, forwarding the cancel dial
// to the poller the adapter already wraps.
func (a QuerierAdapter) CancelTask(ctx context.Context, task rows.VideoTask) error {
	return a.Poller.CancelTask(ctx, task)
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

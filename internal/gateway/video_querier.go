package gateway

// The DashScope poll side: an implementation of the videotask Querier
// that asks about one task. It resolves everything a poll needs from the
// task's own snapshots — which provider, which destination, which task id
// — plus the live provider row and a usable key, and refuses quietly when
// the world moved under the task: a provider whose destination version
// advanced past the task's, or a provider with no key left that could ask.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/pkg/crypto"
)

// taskDoer is the HTTP surface both task pollers (the video querier and
// the kling image poller) need; *http.Client and the gateway's own client
// both satisfy it through one adapter.
type taskDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// videoTaskQuerier polls whichever vendor the task's provider speaks,
// one task at a time: the shared half — resolve the provider, check the
// destination version, pick a key — then the dialect's own route and
// parser.
type videoTaskQuerier struct {
	store   Store
	secrets crypto.SecretBox
	client  taskDoer
}

// videoPollTimeout bounds one task query. A poll is a cheap status read;
// a provider that cannot answer it in this window is not worth holding
// the caller's GET open for.
const videoPollTimeout = 15 * time.Second

// errNoUsableVideoKey is a poll that had no key to ask with. It is not a
// task failure — the task keeps its state and the zombie horizon or the
// provider-change hook retires it.
var errNoUsableVideoKey = errors.New("no provider key authorized for this destination")

// QueryTask polls one upstream task, kernel-vocabulary in and out.
func (q *videoTaskQuerier) QueryTask(ctx context.Context, task VideoTask) (QueryResult, error) {
	pprovider, err := q.store.FindProviderByID(ctx, task.ProviderID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// The provider row is gone: the destination that issued this
			// task id does not exist anymore — deletion is the last
			// destination change, and the answer is the same in-band
			// expiry the version guard below gives a stranded task. The
			// sweep reads this as a query-confirmed retirement; answering
			// an error instead would soft-fail the row every round
			// forever, since no round can ever ask its upstream.
			return QueryResult{
				Status: VideoTaskExpired, ErrorCode: "provider_destination_changed",
				ErrorMessage: "the provider address changed after this task was submitted",
			}, nil
		}
		return QueryResult{}, fmt.Errorf("load provider %d: %w", task.ProviderID, err)
	}
	// A task issued by an older destination cannot be known at the new
	// one; the provider-change hook normally retires these first, and
	// this check is the backstop that never asks a foreign destination.
	provider := *pprovider
	if int(provider.DestinationVersion) != task.DestinationVersion {
		return QueryResult{
			Status: VideoTaskExpired, ErrorCode: "provider_destination_changed",
			ErrorMessage: "the provider address changed after this task was submitted",
		}, nil
	}

	plaintext, err := authorizedTaskKey(ctx, q.store, q.secrets, provider)
	if err != nil {
		return QueryResult{}, err
	}

	if isArkBase(provider.BaseURL) {
		return q.pollArk(ctx, provider, task, plaintext)
	}
	if isKlingBase(provider.BaseURL) {
		return q.pollKling(ctx, provider, task, plaintext)
	}
	if isMiniMaxBase(provider.BaseURL) {
		return q.pollMiniMax(ctx, provider, task, plaintext)
	}
	return q.pollDashScope(ctx, provider, task, plaintext)
}

// pollDashScope asks the dashscope task route and normalizes its answer.
func (q *videoTaskQuerier) pollDashScope(ctx context.Context, provider Provider, task VideoTask, plaintext string) (QueryResult, error) {
	obs, biz, err := q.getTask(ctx, provider, plaintext, task.ProviderTaskID,
		func(id string) string { return videos.DashScopeTaskPathPrefix + id }, "dashscope",
		func(body []byte) (taskObservation, *videos.Refusal, error) {
			parsed, biz, perr := videos.ParseDashScopeTaskResponse(body)
			var served *string
			if parsed.ServedModel != "" {
				served = &parsed.ServedModel
			}
			return taskObservation{Status: parsed.Status, VideoURL: parsed.VideoURL, UsageSecs: parsed.UsageSecs,
				UsageMs: parsed.UsageMs, CompletionTokens: parsed.CompletionTokens,
				ServedModel: served,
				ErrorCode:   parsed.ErrorCode, ErrorMessage: parsed.ErrorMessage}, refusal(biz), perr
		})
	if err != nil {
		return QueryResult{}, err
	}
	if biz != nil {
		// A business refusal inside a 200: the task itself is refused,
		// which is a terminal observation for the caller, not a poll error.
		return QueryResult{
			Status: VideoTaskFailed, ErrorCode: biz.Code, ErrorMessage: biz.Message,
		}, nil
	}
	// The vendor's own duration figure, when the answer carries one, is
	// the observation — the newest wan family spells it as a float, and
	// the read keeps that native precision. A terminal answer without one
	// still bills what the task asked for: the wan families
	// run billed seconds like every other dialect here, and the wan2.2
	// family — which takes no duration parameter at all and runs its own
	// fixed length — is the shape whose answers may arrive with no figure
	// to read. A delivered clip must not bill zero because the usage
	// block came back without a number in it.
	obs.fallBackToRequestedSeconds(task.Seconds)
	return obs.result(), nil
}

// pollKling asks the kling task query route and normalizes its answer.
func (q *videoTaskQuerier) pollKling(ctx context.Context, provider Provider, task VideoTask, plaintext string) (QueryResult, error) {
	obs, biz, err := q.getTask(ctx, provider, plaintext, task.ProviderTaskID,
		videos.KlingTaskRoute, "kling",
		func(body []byte) (taskObservation, *videos.Refusal, error) {
			parsed, biz, perr := videos.ParseKlingTaskResponse(body)
			return taskObservation{Status: parsed.Status, VideoURL: parsed.VideoURL, UsageSecs: parsed.UsageSecs,
				UsageMs: parsed.UsageMs, CompletionTokens: parsed.CompletionTokens,
				ErrorCode: parsed.ErrorCode, ErrorMessage: parsed.ErrorMessage}, klingRefusal(biz), perr
		})
	if err != nil {
		return QueryResult{}, err
	}
	if biz != nil {
		// A business refusal inside a 200: the same terminal reading the
		// dashscope poll gives one.
		return QueryResult{
			Status: VideoTaskFailed, ErrorCode: biz.Code, ErrorMessage: biz.Message,
		}, nil
	}
	// The billing duration the answer states is the observed length
	// whenever it reads as a duration, the delivered clip's own figure
	// when it does not; a completion that arrives without either still
	// bills the task's echo of what was asked — the same stance the ark
	// poll takes.
	obs.fallBackToRequestedSeconds(task.Seconds)
	return obs.result(), nil
}

// pollMiniMax asks the minimax task query route and normalizes its
// answer. No refusal arm: this vendor carries refusals as real HTTP
// statuses (the transport's non-200 path answers them). The first-chance
// duration fallback lives in the dialect's own parse — the vendor's
// duration echo rides in the same body as the usage — and the
// requested-seconds fallback below is the same last resort the kling and
// ark polls take.
func (q *videoTaskQuerier) pollMiniMax(ctx context.Context, provider Provider, task VideoTask, plaintext string) (QueryResult, error) {
	obs, _, err := q.getTask(ctx, provider, plaintext, task.ProviderTaskID,
		videos.MiniMaxTaskRoute, "minimax",
		func(body []byte) (taskObservation, *videos.Refusal, error) {
			parsed, perr := videos.ParseMiniMaxTaskResponse(body)
			return taskObservation{Status: parsed.Status, VideoURL: parsed.VideoURL, UsageSecs: parsed.UsageSecs,
				UsageMs: parsed.UsageMs, CompletionTokens: parsed.CompletionTokens,
				InputImageCount: parsed.InputImageCount,
				ErrorCode:       parsed.ErrorCode, ErrorMessage: parsed.ErrorMessage}, nil, perr
		})
	if err != nil {
		var httpErr *taskHTTPError
		if errors.As(err, &httpErr) && httpErr.status == http.StatusBadRequest && strings.Contains(string(httpErr.body), "invalid task_id") {
			// The vendor answers a task id outside its 7-day query window
			// with 400 "invalid task_id" — the same reading the kling half
			// gives its empty-data array: expired on sight and unbilled,
			// not a poll error limping on until the zombie horizon.
			return QueryResult{
				Status:       VideoTaskExpired,
				ErrorCode:    videos.ErrCodeTaskExpired,
				ErrorMessage: "task id is unknown to the upstream (the minimax query window is 7 days)",
			}, nil
		}
		return QueryResult{}, err
	}
	obs.fallBackToRequestedSeconds(task.Seconds)
	return obs.result(), nil
}

// pollArk asks the Ark task route and normalizes its answer.
func (q *videoTaskQuerier) pollArk(ctx context.Context, provider Provider, task VideoTask, plaintext string) (QueryResult, error) {
	obs, _, err := q.getTask(ctx, provider, plaintext, task.ProviderTaskID,
		func(id string) string { return videos.ArkTaskPathPrefix + id }, "ark",
		func(body []byte) (taskObservation, *videos.Refusal, error) {
			parsed, perr := videos.ParseArkTaskResponse(body)
			return taskObservation{Status: parsed.Status, VideoURL: parsed.VideoURL, UsageSecs: parsed.UsageSecs,
				UsageMs: parsed.UsageMs, CompletionTokens: parsed.CompletionTokens,
				ErrorCode: parsed.ErrorCode, ErrorMessage: parsed.ErrorMessage}, nil, perr
		})
	if err != nil {
		return QueryResult{}, err
	}
	// The vendor's own duration figure, when the answer carries one, is
	// the observation. A completion that arrives without one still bills
	// what this dialect stated in the submit: asking for a duration and
	// forgetting it upstream-side is not a reason to bill zero for a
	// delivered video.
	obs.fallBackToRequestedSeconds(task.Seconds)
	return obs.result(), nil
}

// CancelsTask answers whether the task's own upstream speaks a dialect
// that documents a cancel route. It is the local verdict the cancel
// conversation reaches BEFORE anything is dialled: Kling documents no
// cancel endpoint at all, and a task riding it is refused here rather
// than hung on a route that does not exist. A provider row that cannot
// be read leans true — the fresh-state check that runs first will answer
// that stranded task in band, and a false here would shadow that answer
// with a dialect-shaped refusal that says the wrong thing.
func (q *videoTaskQuerier) CancelsTask(ctx context.Context, task VideoTask) bool {
	provider, err := q.store.FindProviderByID(ctx, task.ProviderID)
	if err != nil {
		return true
	}
	return !isKlingBase(provider.BaseURL)
}

// CancelTask asks the task's own upstream to cancel it — the dialect's
// cancel verb, one per vendor: DashScope POSTs the task tree's cancel
// route (PENDING only), Ark and MiniMax DELETE the task resource (queued
// only; a terminal id DELETES the record instead, which is why every
// caller must have confirmed a queued answer moments before). A returned
// error means the upstream did not confirm the cancellation — a
// transport failure, a non-200 refusal, or (MiniMax only) an answer
// naming the deleted action — and the caller must read the task as
// unchanged.
func (q *videoTaskQuerier) CancelTask(ctx context.Context, task VideoTask) error {
	pprovider, err := q.store.FindProviderByID(ctx, task.ProviderID)
	if err != nil {
		return fmt.Errorf("load provider %d: %w", task.ProviderID, err)
	}
	provider := *pprovider
	if int(provider.DestinationVersion) != task.DestinationVersion {
		return fmt.Errorf("the provider address changed after this task was submitted")
	}
	plaintext, err := authorizedTaskKey(ctx, q.store, q.secrets, provider)
	if err != nil {
		return err
	}
	// A cancel is provider-bound traffic like the submit it undoes: the
	// same proxy stance the task's poll travels under.
	ctx = WithUpstreamProxyStance(ctx, UpstreamProxyStance{Mode: provider.ProxyMode, URL: provider.ProxyURL})
	url := videos.Origin(provider.BaseURL)
	switch {
	case isArkBase(provider.BaseURL):
		return sendUpstreamCancel(ctx, q.client, url+videos.ArkCancelRoute(task.ProviderTaskID),
			plaintext, "ark", http.MethodDelete, videos.ParseArkCancelResponse)
	case isMiniMaxBase(provider.BaseURL):
		return sendUpstreamCancel(ctx, q.client, url+videos.MiniMaxCancelRoute(task.ProviderTaskID),
			plaintext, "minimax", http.MethodDelete, parseMiniMaxCancel)
	default:
		return sendUpstreamCancel(ctx, q.client, url+videos.DashScopeCancelRoute(task.ProviderTaskID),
			plaintext, "dashscope", http.MethodPost, parseDashScopeCancel)
	}
}

// parseDashScopeCancel folds the DashScope cancel parse onto the one
// face the shared dial skeleton reads: a business refusal is an error
// carrying the vendor's own code and message, a success is nil.
func parseDashScopeCancel(body []byte) error {
	if biz := videos.ParseDashScopeCancelResponse(body); biz != nil {
		return fmt.Errorf("dashscope cancel refused: %s: %s", biz.Code, biz.Message)
	}
	return nil
}

// parseMiniMaxCancel folds the MiniMax cancel parse the same way, with
// one extra rule the dialect leaves to its caller: the deleted action —
// the vendor removing a finished task's record — is not a cancellation,
// and reading it as one would tell the caller a task survived that the
// upstream no longer keeps.
func parseMiniMaxCancel(body []byte) error {
	action, err := videos.ParseMiniMaxCancelResponse(body)
	if err != nil {
		return err
	}
	if action != videos.MiniMaxCancelActionCancelled {
		return fmt.Errorf("minimax answered %q, not a cancellation", action)
	}
	return nil
}

// sendUpstreamCancel is the one bounded cancel dial every dialect
// shares — the cancel verb's transport half: time-boxed like a poll,
// bearer-authenticated like one, body-capped like one, with the
// dialect's parser deciding what the 200 means.
func sendUpstreamCancel(ctx context.Context, client taskDoer, url, plaintext, vendor, method string, parse func(body []byte) error) error {
	cancelCtx, cancel := context.WithTimeout(ctx, videoPollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cancelCtx, method, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+plaintext)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body := videos.ReadTaskBounded(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return &taskHTTPError{vendor: vendor, status: resp.StatusCode, body: body}
	}
	return parse(body)
}

// SubmitExtension submits one extension task to the source's own
// upstream: the pinned candidate's dialect, the source film's result URL
// riding as that dialect's extension input, the total seconds as the
// duration. The source task's own snapshots resolve everything — which
// provider, which destination, which model and size — and the answer is
// the new task's id beside the destination that issued it, since the
// submit dialed the provider's current destination whatever destination
// issued the source. Only the two dialects whose capability rows document
// an extension reach here (the task domain refuses the others first);
// this arm is the backstop that names the boundary rather than guessing
// a wire shape.
func (q *videoTaskQuerier) SubmitExtension(ctx context.Context, task VideoTask, prompt string, totalSeconds int) (string, int, error) {
	pprovider, err := q.store.FindProviderByID(ctx, task.ProviderID)
	if err != nil {
		return "", 0, fmt.Errorf("load provider %d: %w", task.ProviderID, err)
	}
	provider := *pprovider
	plaintext, err := authorizedTaskKey(ctx, q.store, q.secrets, provider)
	if err != nil {
		return "", 0, err
	}
	// A submit is provider-bound traffic like the poll that follows it:
	// the same proxy stance the task's other exchanges travel under.
	ctx = WithUpstreamProxyStance(ctx, UpstreamProxyStance{Mode: provider.ProxyMode, URL: provider.ProxyURL})
	origin := videos.Origin(provider.BaseURL)
	switch {
	case isArkBase(provider.BaseURL):
		resolution, _, ok := videos.MapArkSize(task.ProviderModelName, task.Size)
		if !ok {
			return "", 0, fmt.Errorf("size %q has no ark mapping for model %q", task.Size, task.ProviderModelName)
		}
		body, err := videos.EncodeArkExtension(videos.ArkExtensionRequest{
			Model: task.ProviderModelName, Prompt: prompt,
			Resolution: resolution, SourceURL: task.ResultURL, Duration: totalSeconds,
		})
		if err != nil {
			return "", 0, err
		}
		respBody, err := submitUpstreamExtension(ctx, q.client, origin+videos.ArkSubmitPath, plaintext, "ark", body, nil)
		if err != nil {
			return "", 0, err
		}
		id, biz, perr := videos.ParseArkSubmitResponse(respBody)
		if perr != nil {
			return "", 0, perr
		}
		if biz != nil {
			return "", 0, fmt.Errorf("ark refused the extension submit: %s: %s", biz.Code, biz.Message)
		}
		return id, int(provider.DestinationVersion), nil
	case isDashScopeBase(provider.BaseURL):
		resolution, _, ok := videos.MapDashScopeSize(task.ProviderModelName, task.Size)
		if !ok {
			return "", 0, fmt.Errorf("size %q has no dashscope mapping for model %q", task.Size, task.ProviderModelName)
		}
		body, err := videos.EncodeDashScopeExtension(videos.DashScopeExtensionRequest{
			Model: task.ProviderModelName, Prompt: prompt,
			Resolution: resolution, SourceURL: task.ResultURL, Duration: totalSeconds,
		})
		if err != nil {
			return "", 0, err
		}
		respBody, err := submitUpstreamExtension(ctx, q.client, origin+videos.DashScopeSubmitPath, plaintext, "dashscope", body,
			map[string]string{videos.DashScopeAsyncHeader: "enable"})
		if err != nil {
			return "", 0, err
		}
		id, biz, perr := videos.ParseDashScopeSubmitResponse(respBody)
		if perr != nil {
			return "", 0, perr
		}
		if biz != nil {
			return "", 0, fmt.Errorf("dashscope refused the extension submit: %s: %s", biz.Code, biz.Message)
		}
		return id, int(provider.DestinationVersion), nil
	default:
		return "", 0, fmt.Errorf("the source's upstream does not speak a dialect this build submits extensions through")
	}
}

// videoSubmitTimeout bounds one extension submit dial. A submit is a task
// accept, not a render: a provider that cannot answer it in this window
// is not worth holding the caller's extension open for.
const videoSubmitTimeout = 30 * time.Second

// submitUpstreamExtension is the one bounded submit dial the extension's
// dialects share — the transport half: time-boxed, bearer-authenticated,
// body-capped, with the status gate the poll reads. Extra headers (the
// async flag DashScope requires) ride through the map.
func submitUpstreamExtension(ctx context.Context, client taskDoer, url, plaintext, vendor string, body []byte, headers map[string]string) ([]byte, error) {
	submitCtx, cancel := context.WithTimeout(ctx, videoSubmitTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(submitCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+plaintext)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	read := videos.ReadTaskBounded(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, &taskHTTPError{vendor: vendor, status: resp.StatusCode, body: read}
	}
	return read, nil
}

// taskObservation is one poll's normalized answer before it becomes the
// querier's result — the shape every dialect's parser reduces to, so the
// GET skeleton below stays dialect-free.
type taskObservation struct {
	Status    string
	VideoURL  string
	UsageSecs int
	// UsageMs is the observed duration at the precision the vendor
	// reported; nil means unobserved, which is what lets the per-dialect
	// fallbacks below decide what stands in. CompletionTokens is the
	// token count a token-priced completion reports; the per-second
	// dialects never set it. ServedModel is the model the upstream named
	// as the one that actually rendered the task — only the DashScope
	// documents define it, so only its adapter fills it; nil means the
	// answer named none. InputImageCount is the input-picture count the
	// one picture-metering family's completion answers with, the
	// settlement's overage figure; nil means the answer named none.
	UsageMs          *int64
	CompletionTokens *int64
	ServedModel      *string
	InputImageCount  *int64
	ErrorCode        string
	ErrorMessage     string
}

func (o taskObservation) result() QueryResult {
	return QueryResult{
		Status: o.Status, ResultURL: o.VideoURL, UsageSeconds: o.UsageSecs,
		UsageMs: o.UsageMs, CompletionTokens: o.CompletionTokens,
		ServedModel: o.ServedModel, InputImageCount: o.InputImageCount,
		ErrorCode: o.ErrorCode, ErrorMessage: o.ErrorMessage,
	}
}

// fallBackToRequestedSeconds tops an unobserved duration up with the
// seconds the task itself asked for: a delivered clip must not bill zero
// because the upstream forgot to report how long it ran. The stand-in
// rides at the same millisecond precision as a real observation.
func (o *taskObservation) fallBackToRequestedSeconds(seconds int) {
	if o.UsageMs != nil {
		return
	}
	ms := int64(seconds) * 1000
	o.UsageSecs, o.UsageMs = seconds, &ms
}

// refusal adapts the dashscope parse's own refusal type onto the one
// shared face; a nil stays nil so "no refusal" keeps its meaning.
func refusal(biz *videos.DashScopeBizError) *videos.Refusal {
	if biz == nil {
		return nil
	}
	return &videos.Refusal{Code: biz.Code, Message: biz.Message}
}

// klingRefusal adapts the kling parse's own refusal type the same way.
func klingRefusal(biz *videos.KlingBizError) *videos.Refusal {
	if biz == nil {
		return nil
	}
	return &videos.Refusal{Code: biz.Code, Message: biz.Message}
}

// getTask is the GET-and-read skeleton every task dialect shares: one
// bounded, time-boxed, bearer-authenticated status read against the
// provider's origin, handed to the dialect's parser. The route is a
// builder rather than a prefix because the dialects do not agree on the
// shape — the first two append the id to a path, kling carries it as a
// query parameter — and the skeleton takes no side in that.
func (q *videoTaskQuerier) getTask(ctx context.Context, provider Provider, plaintext, taskID string,
	route func(taskID string) string, vendor string,
	parse func(body []byte) (taskObservation, *videos.Refusal, error),
) (taskObservation, *videos.Refusal, error) {
	// A poll is provider-bound traffic like the submit it follows: stamp the
	// provider's proxy stance so the poll travels the same channel the
	// delivery's upstream exchange did.
	ctx = WithUpstreamProxyStance(ctx, UpstreamProxyStance{Mode: provider.ProxyMode, URL: provider.ProxyURL})
	body, err := fetchTaskBounded(ctx, q.client, videos.Origin(provider.BaseURL)+route(taskID), plaintext, vendor)
	if err != nil {
		return taskObservation{}, nil, err
	}
	return parse(body)
}

// fetchTaskBounded performs the one bounded status read both task pollers
// share — the video querier and the kling image poller — so the transport
// half of a poll (timeout, bearer, bounded body, status gate) exists once.
func fetchTaskBounded(ctx context.Context, client taskDoer, url, plaintext, vendor string) ([]byte, error) {
	pollCtx, cancel := context.WithTimeout(ctx, videoPollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+plaintext)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body := videos.ReadTaskBounded(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, &taskHTTPError{vendor: vendor, status: resp.StatusCode, body: body}
	}
	return body, nil
}

// taskHTTPError is a task poll's non-200 answer, kept as a type so the
// one dialect that reads meaning in a particular status (minimax's
// window-exhausted 400) can act on it; every other consumer keeps
// treating it as the transport failure it always was, message included.
type taskHTTPError struct {
	vendor string
	status int
	body   []byte
}

func (e *taskHTTPError) Error() string {
	return fmt.Sprintf("%s task query status %d: %.200s", e.vendor, e.status, e.body)
}

// authorizedTaskKey picks a key authorized for the provider's current
// destination — the one selection rule both task pollers (the video
// querier and the kling image poller) share. Verification status is
// deliberately not consulted: a task in flight was submitted with a key
// that passed at the time, and a later retest downgrade must not orphan
// the poll that settles its bill. The first authorized key wins: a poll
// is a read, any working key asks it equally well, and spreading polls
// across a pool buys nothing.
func authorizedTaskKey(ctx context.Context, store Store, secrets crypto.SecretBox, provider Provider) (string, error) {
	keys, err := store.ListProviderKeysByProvider(ctx, provider.ID)
	if err != nil {
		return "", err
	}
	for i := range keys {
		k := &keys[i]
		if k.ManagementStatus != ProviderKeyStatusEnabled {
			continue
		}
		if k.AuthorizedDestinationVersion != provider.DestinationVersion {
			continue
		}
		plaintext, derr := secrets.Decrypt(k.EncryptedKey)
		if derr != nil {
			continue
		}
		return plaintext, nil
	}
	return "", errNoUsableVideoKey
}

// NewVideoTaskPoller builds the kernel-side task poller for a deployment
// to hand its video job domain. The client is the deployment's own
// upstream transport; the poller asks through the Store and the key
// decryption box like every other kernel path.
func NewVideoTaskPoller(store Store, secrets crypto.SecretBox, client *UpstreamClient) *videoTaskQuerier {
	return &videoTaskQuerier{
		store:   store,
		secrets: secrets,
		client:  upstreamDoer{client: client},
	}
}

// PollTask is the exported poll entry a deployment's adapter calls after
// converting its task row into the kernel vocabulary.
func (q *videoTaskQuerier) PollTask(ctx context.Context, task VideoTask) (QueryResult, error) {
	return q.QueryTask(ctx, task)
}

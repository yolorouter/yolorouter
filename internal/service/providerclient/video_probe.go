package providerclient

// The video generation probe. A video mapping is a task dialect, so the
// probe proves both halves of the conversation a routed request actually
// runs: a submit the upstream accepts (task id back), and one query the
// upstream answers (any documented status, RUNNING very much included —
// a video takes longer than any probe should wait, and the mapping's
// health is the protocol working, not the render finishing). Asking the
// OpenAI images path instead would measure a 404 no routed request would
// ever hit, the same trap the DashScope image probe avoids on its side.
//
// Everything the probe branches on per base lives in one table below —
// the third dialect arrived and the per-helper if-chains were six copies
// of the same dispatch, so the dispatch is written once and each row
// carries its dialect's own spellings. The gateway-side dispatch stays
// per-modality (Supports gates and submit builders differ in shape there)
// and is the remaining half of the descriptor consolidation.
//
// An accepted submit starts a real render the vendor bills for, so the
// probe reports it to the VideoProbeRecorder riding its context (when a
// caller stamped one): the task row that lands is the billing evidence
// the vendor's bill can be reconciled against. Recording is the caller's
// side affair — the probe's verdicts, classifications, and durations are
// untouched by whether a recorder exists.

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
)

// videoProbePrompt is the minimal render the video probe asks for: a
// cheap, short clip at the smallest documented duration.
const videoProbePrompt = "a red balloon drifting across a plain sky"

// videoProbeAsk is the render ask one probe submit carries: the
// resolution word and the seconds — the two axes a real render prices
// at, and the two a task row records as the probe's own arguments.
type videoProbeAsk struct {
	Resolution string
	Seconds    int
}

// VideoProbeSubmit is one accepted video probe submit — the moment the
// upstream gave a task id back and a real, billable render began. The
// fields are the probe's own arguments plus the task id the submit
// earned. The submitting credential's identity travels on the scope's
// ProviderKeyID (its display suffix, derived by the caller), so the
// plaintext never crosses this interface.
type VideoProbeSubmit struct {
	ProviderTaskID string
	Model          string
	Resolution     string
	Seconds        int
}

// VideoProbeTaskAnswer is the probe's one task query, normalized to the
// state machine's vocabulary — the same words the gateway's poll side
// writes to a task row. A refusal inside the HTTP 200 arrives here as a
// failed answer (the terminal reading the poll side gives it), which
// leaves the probe's own verdict untouched: the row records the upstream
// fact, the admin still hears what the probe has always answered.
type VideoProbeTaskAnswer struct {
	Status       string
	ResultURL    string
	UsageSeconds int
	UsageMs      *int64
	UsageTokens  *int64
	// ServedModel is the model the upstream named as the one that actually
	// rendered the task — the DashScope usage block's own account, which
	// the probe's task row records exactly as a routed poll's would.
	// Empty when the answer named none; the other dialects never set it.
	ServedModel  string
	ErrorCode    string
	ErrorMessage string
}

// VideoProbeRecorder is the optional ledger a caller stamps onto the
// probe's context so an accepted submit — a real render the vendor bills
// for — lands as a task row the same way a routed submit does. Both calls
// are best-effort on the recorder's side: a ledger write that fails must
// never turn a healthy mapping red, and a nil recorder (no caller
// stamped one) means the probe runs exactly as it always has, rowless.
type VideoProbeRecorder interface {
	// RecordVideoProbeSubmit writes the row one accepted submit earned.
	// It runs BEFORE the task query: a probe whose query half fails (or
	// never returns) has still started a billable render upstream, and
	// the row is what keeps that render from being invisible.
	RecordVideoProbeSubmit(ctx context.Context, submit VideoProbeSubmit)
	// RecordVideoProbeResult lands the one query's answer on the row the
	// submit created — the row's terminal state included, when the first
	// query is where the task already ended.
	RecordVideoProbeResult(ctx context.Context, taskID string, answer VideoProbeTaskAnswer)
}

// videoProbeRecorderKey is the context key the probe's recorder rides.
type videoProbeRecorderKey struct{}

// VideoProbeScope is the identity a caller supplies for the task row a
// billable probe submit gets: which provider row it probed through (and
// which destination version that submit answered to), which stored model
// and candidate the probe aimed at. Zero ids mean the probed thing is not
// stored yet — a preview, a test-and-create — and the row then records
// the probe by its own arguments alone. ProviderKeyID carries the display
// suffix of the credential the probe submits with, derived by the caller
// through the same rule the key rows write.
type VideoProbeScope struct {
	ProviderID         uint
	ModelID            uint
	CandidateID        uint
	DestinationVersion int
	ProviderKeyID      string
}

// WithVideoProbeRecorder stamps the recorder onto the probe's context.
func WithVideoProbeRecorder(ctx context.Context, recorder VideoProbeRecorder) context.Context {
	return context.WithValue(ctx, videoProbeRecorderKey{}, recorder)
}

// VideoProbeRecorderFromContext returns the context's recorder, nil when
// none was stamped.
func VideoProbeRecorderFromContext(ctx context.Context) VideoProbeRecorder {
	recorder, _ := ctx.Value(videoProbeRecorderKey{}).(VideoProbeRecorder)
	return recorder
}

// videoProbeDialect is one row of the probe's dispatch table: the submit
// body and route, the submit-answer and task-answer parsers, and the task
// route — the whole per-dialect surface the probe needs, in one place.
type videoProbeDialect struct {
	name        string
	matches     func(string) bool
	build       func(model string) (body []byte, path string, headers map[string]string, ask videoProbeAsk, err error)
	parseSubmit func(body []byte) (taskID string, refuse *videos.Refusal, err error)
	taskURL     func(baseURL, taskID string) string
	parseTask   func(body []byte) (VideoProbeTaskAnswer, error)
}

// videoProbeDialects is the dispatch table, first match wins.
var videoProbeDialects = []videoProbeDialect{{
	name: "ark",
	// A closure over the package var, not the var itself: tests override
	// these detectors per fake upstream, and a table row that captured
	// the function value at init would never see the override.
	matches: func(b string) bool { return isArkBase(b) },
	build: func(model string) ([]byte, string, map[string]string, videoProbeAsk, error) {
		// Every ark family the capability table lists floors at four
		// seconds and carries a 480p tier, so 480p, 16:9, 4 seconds is
		// the cheapest legal ask for every model name this dialect
		// serves — a probe task renders and bills for real, and the ask
		// is an internal one, not the caller-facing vocabulary.
		ask := videoProbeAsk{Resolution: "480p", Seconds: 4}
		body, err := videos.EncodeArkSubmit(videos.ArkSubmitRequest{
			Model: model, Prompt: videoProbePrompt, Resolution: ask.Resolution, Ratio: "16:9", Duration: ask.Seconds,
		})
		if err != nil {
			return nil, "", nil, videoProbeAsk{}, fmt.Errorf("encode ark video probe: %w", err)
		}
		return body, videos.ArkSubmitPath, nil, ask, nil
	},
	parseSubmit: func(body []byte) (string, *videos.Refusal, error) {
		id, biz, err := videos.ParseArkSubmitResponse(body)
		if biz != nil {
			return id, &videos.Refusal{Code: biz.Code, Message: biz.Message}, nil
		}
		return id, nil, err
	},
	taskURL: func(baseURL, taskID string) string {
		return videos.Origin(baseURL) + videos.ArkTaskPathPrefix + taskID
	},
	parseTask: func(body []byte) (VideoProbeTaskAnswer, error) {
		obs, err := videos.ParseArkTaskResponse(body)
		if err != nil {
			return VideoProbeTaskAnswer{}, err
		}
		return arkTaskAnswer(obs), nil
	},
}, {
	name:    "dashscope",
	matches: func(b string) bool { return isDashScopeBase(b) },
	build: func(model string) ([]byte, string, map[string]string, videoProbeAsk, error) {
		// The cheapest legal ask per model family, because a probe task
		// renders and bills for real — and legality reads the capability
		// table the range gates route on: the wan3.0 family floors at
		// two seconds and has a 480P tier; the wan2.7 families floor at
		// two but have no 480P (their tiers are 720P/1080P, so a 480P
		// ask would draw an illegal-parameter refusal the upstream only
		// answers after the task id came back); every other model name
		// has read no documentation here, so its ask does not move —
		// 720P, 16:9, 4 seconds, the request this probe has always made.
		// Names never documented are not invented.
		resolution, seconds := "720P", 4
		name := strings.ToLower(model)
		switch {
		case strings.HasPrefix(name, "wan3.0"):
			resolution, seconds = "480P", 2
		case strings.HasPrefix(name, "wan2.7"):
			seconds = 2
		}
		ask := videoProbeAsk{Resolution: resolution, Seconds: seconds}
		body, err := videos.EncodeDashScopeSubmit(videos.DashScopeSubmitRequest{
			Model: model, Prompt: videoProbePrompt, Resolution: ask.Resolution, Ratio: "16:9", Duration: ask.Seconds,
		})
		if err != nil {
			return nil, "", nil, videoProbeAsk{}, fmt.Errorf("encode dashscope video probe: %w", err)
		}
		return body, videos.DashScopeSubmitPath, map[string]string{videos.DashScopeAsyncHeader: "enable"}, ask, nil
	},
	parseSubmit: func(body []byte) (string, *videos.Refusal, error) {
		id, biz, err := videos.ParseDashScopeSubmitResponse(body)
		if biz != nil {
			return id, &videos.Refusal{Code: biz.Code, Message: biz.Message}, nil
		}
		return id, nil, err
	},
	taskURL: func(baseURL, taskID string) string {
		return videos.Origin(baseURL) + videos.DashScopeTaskPathPrefix + taskID
	},
	parseTask: func(body []byte) (VideoProbeTaskAnswer, error) {
		obs, biz, err := videos.ParseDashScopeTaskResponse(body)
		if err != nil {
			return VideoProbeTaskAnswer{}, err
		}
		if biz != nil {
			// A refusal inside the 200 is the task itself refused — the
			// terminal reading the gateway's poll side gives it. The
			// probe's verdict is untouched by this arm (the answer above
			// stays the success the parse reports); the row records the
			// upstream fact.
			return VideoProbeTaskAnswer{Status: rows.VideoTaskFailed, ErrorCode: biz.Code, ErrorMessage: biz.Message}, nil
		}
		return dashScopeTaskAnswer(obs), nil
	},
}, {
	name:    "kling",
	matches: func(b string) bool { return isKlingBase(b) },
	build: func(model string) ([]byte, string, map[string]string, videoProbeAsk, error) {
		// Every kling row floors at three seconds — 3..15 on the 3.0
		// pair, longer windows on the 4.0 pair — and the probe asks
		// that floor because a probe task renders and bills for real.
		// The ask is an internal one, not the caller-facing vocabulary.
		ask := videoProbeAsk{Resolution: "720p", Seconds: 3}
		body, err := videos.EncodeKlingSubmit(videos.KlingSubmitRequest{
			Model: model, Prompt: videoProbePrompt, Resolution: ask.Resolution, Ratio: "16:9", Duration: ask.Seconds,
		})
		if err != nil {
			return nil, "", nil, videoProbeAsk{}, fmt.Errorf("encode kling video probe: %w", err)
		}
		return body, videos.KlingSubmitPath(model, false), nil, ask, nil
	},
	parseSubmit: func(body []byte) (string, *videos.Refusal, error) {
		id, biz, err := videos.ParseKlingSubmitResponse(body)
		if biz != nil {
			return id, &videos.Refusal{Code: biz.Code, Message: biz.Message}, nil
		}
		return id, nil, err
	},
	taskURL: func(baseURL, taskID string) string {
		return videos.Origin(baseURL) + videos.KlingTaskRoute(taskID)
	},
	parseTask: func(body []byte) (VideoProbeTaskAnswer, error) {
		obs, biz, err := videos.ParseKlingTaskResponse(body)
		if err != nil {
			return VideoProbeTaskAnswer{}, err
		}
		if biz != nil {
			// Same terminal reading the dashscope arm gives a refusal
			// inside the 200: the row records the task refused, the
			// verdict stays what the parse reported.
			return VideoProbeTaskAnswer{Status: rows.VideoTaskFailed, ErrorCode: biz.Code, ErrorMessage: biz.Message}, nil
		}
		return klingTaskAnswer(obs), nil
	},
}, {
	name:    "minimax",
	matches: func(b string) bool { return isMiniMaxBase(b) },
	build: func(model string) ([]byte, string, map[string]string, videoProbeAsk, error) {
		// The cheapest legal ask per model, because a probe task renders
		// and bills for real: H3 floors at 4 seconds and 768P is its
		// base tier; H3-Max floors at 5 — the gateway's own duration
		// gate refuses a 4-second H3-Max ask, and the probe must stay
		// on the legal side of the gate it shares — with 480P its
		// cheapest tier; the two smaller siblings floor at 4 with 480P
		// theirs. Internal asks, not the caller-facing vocabulary.
		resolution, seconds := "768P", 4
		switch model {
		case videos.MiniMaxH3MaxModel:
			resolution, seconds = "480P", 5
		case videos.MiniMaxH3HighspeedModel, videos.MiniMaxH3LiteModel:
			resolution, seconds = "480P", 4
		}
		ask := videoProbeAsk{Resolution: resolution, Seconds: seconds}
		body, err := videos.EncodeMiniMaxSubmit(videos.MiniMaxSubmitRequest{
			Model: model, Prompt: videoProbePrompt, Resolution: ask.Resolution, Ratio: "16:9", Duration: ask.Seconds,
		})
		if err != nil {
			return nil, "", nil, videoProbeAsk{}, fmt.Errorf("encode minimax video probe: %w", err)
		}
		return body, videos.MiniMaxSubmitPath, nil, ask, nil
	},
	parseSubmit: func(body []byte) (string, *videos.Refusal, error) {
		// No refusal arm: this vendor carries refusals as real HTTP
		// statuses, which the status gate above answers before this
		// parser ever runs.
		id, err := videos.ParseMiniMaxSubmitResponse(body)
		return id, nil, err
	},
	taskURL: func(baseURL, taskID string) string {
		return videos.Origin(baseURL) + videos.MiniMaxTaskRoute(taskID)
	},
	parseTask: func(body []byte) (VideoProbeTaskAnswer, error) {
		obs, err := videos.ParseMiniMaxTaskResponse(body)
		if err != nil {
			return VideoProbeTaskAnswer{}, err
		}
		return miniMaxTaskAnswer(obs), nil
	},
}}

// arkTaskAnswer, dashScopeTaskAnswer, klingTaskAnswer, and miniMaxTaskAnswer
// map one dialect's parsed observation onto the answer shape a task row
// reads — the same fields the poll side copies out of the same parsers.
func arkTaskAnswer(obs videos.ArkTaskObservation) VideoProbeTaskAnswer {
	return VideoProbeTaskAnswer{Status: obs.Status, ResultURL: obs.VideoURL, UsageSeconds: obs.UsageSecs,
		UsageMs: obs.UsageMs, UsageTokens: obs.CompletionTokens, ErrorCode: obs.ErrorCode, ErrorMessage: obs.ErrorMessage}
}

func dashScopeTaskAnswer(obs videos.DashScopeTaskObservation) VideoProbeTaskAnswer {
	return VideoProbeTaskAnswer{Status: obs.Status, ResultURL: obs.VideoURL, UsageSeconds: obs.UsageSecs,
		UsageMs: obs.UsageMs, UsageTokens: obs.CompletionTokens, ServedModel: obs.ServedModel,
		ErrorCode: obs.ErrorCode, ErrorMessage: obs.ErrorMessage}
}

func klingTaskAnswer(obs videos.KlingTaskObservation) VideoProbeTaskAnswer {
	return VideoProbeTaskAnswer{Status: obs.Status, ResultURL: obs.VideoURL, UsageSeconds: obs.UsageSecs,
		UsageMs: obs.UsageMs, UsageTokens: obs.CompletionTokens, ErrorCode: obs.ErrorCode, ErrorMessage: obs.ErrorMessage}
}

func miniMaxTaskAnswer(obs videos.MiniMaxTaskObservation) VideoProbeTaskAnswer {
	return VideoProbeTaskAnswer{Status: obs.Status, ResultURL: obs.VideoURL, UsageSeconds: obs.UsageSecs,
		UsageMs: obs.UsageMs, UsageTokens: obs.CompletionTokens, ErrorCode: obs.ErrorCode, ErrorMessage: obs.ErrorMessage}
}

// videoProbeDialectFor resolves a base to its row, nil when no wired
// dialect speaks it.
func videoProbeDialectFor(baseURL string) *videoProbeDialect {
	for i := range videoProbeDialects {
		if videoProbeDialects[i].matches(baseURL) {
			return &videoProbeDialects[i]
		}
	}
	return nil
}

// mediaDialectGate is MediaDialectBase's implementation, held as a var for
// the same reason the is*Base detectors are: a local httptest upstream
// never carries the real hostname, and the verification fallback's gate
// needs exercising against a live stub.
var mediaDialectGate = func(baseURL string) bool { return videoProbeDialectFor(baseURL) != nil }

// MediaDialectBase reports whether a base URL is one the media dialects
// speak — the same dispatch TestVideoGeneration routes on, so a caller
// gating on it can never drift from the probe's own routing. Key
// verification uses it to gate BOTH media fallbacks (video, then image):
// these are the vendors whose one base serves chat, image, and video
// dialects side by side, which is what makes a chat-shaped refusal here
// ambiguous — a wrong model name on an ordinary OpenAI-compatible host is
// just a wrong model name, and probing it with a billable render would
// measure nothing a routed request ever hits.
func MediaDialectBase(baseURL string) bool {
	return mediaDialectGate(baseURL)
}

// ReplaceMediaDialectGateForTest swaps the media-dialect gate and returns
// the restore that puts the production one back. The var above is the
// seam this package's own tests already use; it is exported for the
// CROSS-package tests (the key-verification fallback chain's, which run
// the real probe against a local stub) because they face the same wall
// those in-package tests do: the gate reads the hostname, and a stub has
// none. Production callers never touch it; tests must defer the restore.
func ReplaceMediaDialectGateForTest(gate func(string) bool) (restore func()) {
	prev := mediaDialectGate
	mediaDialectGate = gate
	return func() { mediaDialectGate = prev }
}

// TestVideoGeneration probes a video mapping the way a video request
// reaches the provider: a submit through the task dialect the base
// speaks, then one query. A base no wired dialect serves has no video
// upstream this build routes to, and the probe says so rather than
// measuring an endpoint that cannot serve the mapping.
func (c *HTTPProviderClient) TestVideoGeneration(ctx context.Context, baseURL, apiKey, model string) (TestResult, error) {
	dialect := videoProbeDialectFor(baseURL)
	if dialect == nil {
		return TestResult{Outcome: TestUpstreamError, Detail: "video probing is wired for dashscope, ark, kling, and minimax bases in this build"}, nil
	}
	submitBody, submitPath, headers, ask, err := dialect.build(model)
	if err != nil {
		return TestResult{}, err
	}

	return c.runRawTestRequestAt(ctx, videos.Origin(baseURL)+submitPath, protocols.ProtocolOpenAI, apiKey, "application/json", submitBody, headers,
		func(resp *http.Response, duration int64) (TestResult, error) {
			body, ok := readBoundedBody(resp)
			if !ok {
				return TestResult{Outcome: TestUpstreamError, DurationMs: duration}, nil
			}
			if resp.StatusCode != http.StatusOK {
				return classifyResponse(protocols.ProtocolOpenAI, resp, body, model, duration), nil
			}
			taskID, refuse, perr := dialect.parseSubmit(body)
			if perr != nil {
				return TestResult{Outcome: TestUpstreamError, DurationMs: duration, Detail: "submit body: " + perr.Error()}, nil
			}
			if refuse != nil {
				return TestResult{Outcome: TestUpstreamError, DurationMs: duration,
					Detail: fmt.Sprintf("HTTP 200: %s error %s: %s", dialect.name, refuse.Code, refuse.Message)}, nil
			}
			// The submit half passed: a real, billable render now exists
			// upstream. The recorder (when the caller stamped one) gets
			// the row written before the query runs, so a query that
			// fails or never returns still leaves the render recorded.
			if recorder := VideoProbeRecorderFromContext(ctx); recorder != nil {
				recorder.RecordVideoProbeSubmit(ctx, VideoProbeSubmit{
					ProviderTaskID: taskID,
					Model:          model,
					Resolution:     ask.Resolution,
					Seconds:        ask.Seconds,
				})
			}
			// The query half is one read of the task it created. Any
			// documented status answers, including one still running —
			// that is the protocol working.
			return c.queryVideoProbeTask(ctx, dialect.taskURL(baseURL, taskID), apiKey, taskID, duration, dialect.parseTask)
		})
}

// queryVideoProbeTask performs the one task query whose 200 answer
// completes the probe, validating the body through the dialect's own
// parser and handing the normalized answer to the context's recorder —
// the row's first (and possibly terminal) observation.
func (c *HTTPProviderClient) queryVideoProbeTask(ctx context.Context, url, apiKey, taskID string, submitDuration int64, parseTask func([]byte) (VideoProbeTaskAnswer, error)) (TestResult, error) {
	ctx, cancel := context.WithTimeout(ctx, providerClientTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return TestResult{}, fmt.Errorf("build task query: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return TestResult{Outcome: TestUpstreamError, DurationMs: submitDuration, Detail: "task query: " + err.Error()}, nil
	}
	defer func() { _ = resp.Body.Close() }()
	body := videos.ReadTaskBounded(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return TestResult{Outcome: TestUpstreamError, DurationMs: submitDuration,
			Detail: fmt.Sprintf("task query status %d", resp.StatusCode)}, nil
	}
	answer, perr := parseTask(body)
	if perr != nil {
		return TestResult{Outcome: TestUpstreamError, DurationMs: submitDuration, Detail: "task query body: " + perr.Error()}, nil
	}
	if recorder := VideoProbeRecorderFromContext(ctx); recorder != nil {
		recorder.RecordVideoProbeResult(ctx, taskID, answer)
	}
	return TestResult{Outcome: TestSuccess, DurationMs: submitDuration}, nil
}

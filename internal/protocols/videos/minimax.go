package videos

// The MiniMax half of the video dialect: the V2 task conversation — one
// submit route for every capability with the model in the body, and a
// query route with the task id in the path. Errors arrive as real HTTP
// status codes in an OpenAI-shaped body, unlike the 200-with-code
// envelopes the kling and dashscope halves read, so this dialect has no
// business-refusal arm on the submit parse: a non-200 answer is parsed
// for its error face where the caller can surface the vendor's own
// message. Duration is an integer within the model's own range (the H3
// family runs 4..15, H3-Max 5..15), and the duration gate refuses an
// ask outside it rather than silently rewriting it into a clip the
// caller never chose.
// The poll side states the delivered length in usage.output_seconds;
// the task object's own echo of the requested duration answers only when
// that field arrives empty — the same stance the ark and kling queriers
// take, read from the same body here because this vendor carries the
// echo beside the usage. Both halves are read leniently: an unreadable
// figure leaves the observation without usage, never fails the parse.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// The provider model names the V2 endpoints enumerate. They ride in the
// request body, not the path, so a name outside the enumeration is a
// body value the upstream would refuse — the whitelist keeps the refusal
// this side of the wire.
const (
	MiniMaxH3Model          = "MiniMax-H3"
	MiniMaxH3MaxModel       = "MiniMax-H3-Max"
	MiniMaxH3HighspeedModel = "MiniMax-H3-Highspeed"
	MiniMaxH3LiteModel      = "MiniMax-H3-Lite"
)

// MiniMaxSubmitPath is the submit route, served from the provider's
// ORIGIN. The V2 family is the current API; the V1 /v1 endpoints with
// their base_resp envelopes and per-mode routes are a legacy dialect
// this build does not wire.
const MiniMaxSubmitPath = "/v2/video_generation"

// MiniMaxTaskQueryPathPrefix is the poll route's fixed prefix; the task
// id the submit returned is appended as a path segment.
const MiniMaxTaskQueryPathPrefix = "/v2/query/video_generation/"

// MiniMaxTaskRoute builds the poll route for one task id: the one
// spelling of the path-append shape, escape included, so the gateway's
// poller and the verification probe cannot diverge on it.
func MiniMaxTaskRoute(taskID string) string {
	return MiniMaxTaskQueryPathPrefix + url.PathEscape(taskID)
}

// IsMiniMaxBase reports whether a provider base URL points at MiniMax's
// API. The single documented host is the whole signal — every V2 page
// names api.minimax.cn and no other — so unlike the regional-suffix
// detectors this one compares the hostname exactly.
func IsMiniMaxBase(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	return u.Hostname() == "api.minimax.cn"
}

// miniMaxModels is the dialect model list the gate below reads: the
// enumerated names introduced above, held as a slice rather than a
// switch so a test can walk the list against the capability table row
// by row.
var miniMaxModels = []string{
	MiniMaxH3Model,
	MiniMaxH3MaxModel,
	MiniMaxH3HighspeedModel,
	MiniMaxH3LiteModel,
}

// MiniMaxModelSupported reports whether a provider model name is on the
// dialect model list. The comparison is exact and case-sensitive: the
// enum lives in the request body, and only the verbatim spellings are
// enumerated.
func MiniMaxModelSupported(providerModel string) bool {
	return slices.Contains(miniMaxModels, providerModel)
}

// miniMaxCapabilities is the MiniMax table; the rows whose names extend
// minimax-h3 must precede its row, whose name is a prefix of theirs. The
// vendor's resolution words are its own spellings rather than the shared
// tiers': the base tier submits as 768P, H3's large tier as 2K, no row
// spells a 4K, and H3 is the one row without a word for the small tier.
var miniMaxCapabilities = []capabilityEntry{
	{
		prefixes: []string{"minimax-h3-max"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "768P"},
			MinSeconds:      5, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
		},
	},
	{
		prefixes: []string{"minimax-h3-highspeed"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "768P"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
		},
	},
	{
		prefixes: []string{"minimax-h3-lite"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "768P"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
		},
	},
	{
		prefixes: []string{"minimax-h3"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "768P", Tier1080P: "2K"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
		},
	},
}

// MiniMaxModelCapability answers the documented generation range of a
// MiniMax model name; ok=false for a name the body enum does not carry.
func MiniMaxModelCapability(providerModel string) (ModelCapability, bool) {
	return matchCapability(miniMaxCapabilities, providerModel)
}

// MapMiniMaxSize maps a dialect size (WIDTHxHEIGHT) onto MiniMax's two
// axes for one provider model, through the shared mapping with an
// unlisted arm that maps nothing. The vendor's resolution words are its
// own spellings rather than the shared tiers', so the mapping reads them
// from the table or not at all: a tier the model's row lacks — H3-Max
// has no large tier, the base H3 no small one — stays unmapped, and so
// does a name the enum does not carry (the whitelist gate refuses that
// candidate first; the map must not invent a word for it). The pricing
// tier is deliberately NOT this vocabulary: candidates price at the
// shared tiers (TierForSize), and the vendor's word lives only on the
// wire.
func MapMiniMaxSize(providerModel, dialectSize string) (resolution, ratio string, ok bool) {
	return mapSizeFor(MiniMaxModelCapability, providerModel, dialectSize, func(string) (string, bool) { return "", false })
}

// MiniMaxSubmitRequest is one video submit, already mapped: resolution
// and ratio came from MapMiniMaxSize, duration is the dialect's seconds
// verbatim. Reference is the caller's input_reference already resolved
// to bytes or a URL — at most one of the two is set; a submit without
// one is a text generation.
type MiniMaxSubmitRequest struct {
	Model      string
	Prompt     string
	Resolution string
	Ratio      string
	Duration   int
	// RefURL is the reference image as the caller gave it (a URL or a
	// data URI); RefData/RefContentType is the uploaded-file form. The
	// data URI spelling carries the content type inline, so the upload
	// form keeps the slot the kling request deliberately dropped.
	RefURL         string
	RefData        []byte
	RefContentType string
}

// EncodeMiniMaxSubmit builds the native submit body: a content array —
// the prompt as the required text item, the reference as an image_url
// with its role when one rides along — plus the required resolution and
// duration. The ratio rule mirrors the ark half: a text-to-video submit
// states it (the upstream requires one); an image-referenced one omits
// it and lets the forced-adaptive default follow the reference.
//
// aigc_watermark is omitted entirely: it defaults to false, and off is
// this gateway's stance.
func EncodeMiniMaxSubmit(req MiniMaxSubmitRequest) ([]byte, error) {
	if !MiniMaxModelSupported(req.Model) {
		return nil, fmt.Errorf("model %q is not one the minimax video dialect knows", req.Model)
	}
	ref := minimaxReference(req.RefURL, req.RefContentType, req.RefData)
	content := []any{map[string]any{"type": "text", "text": req.Prompt}}
	if ref != "" {
		content = append(content, map[string]any{
			"type": "image_url", "image_url": map[string]any{"url": ref}, "role": "first_frame",
		})
	}
	body := map[string]any{
		"model": req.Model, "content": content,
		"resolution": req.Resolution, "duration": req.Duration,
	}
	if ref == "" && req.Ratio != "" {
		body["ratio"] = req.Ratio
	}
	return json.Marshal(body)
}

// minimaxReference normalizes the reference into the url field the
// image_url item carries: an http(s) URL verbatim, a data URI with its
// media-type token lowercased (the upstream documents the token as
// lowercase — a caller's uppercase spelling is normalized rather than
// passed along to be refused), and uploaded bytes as the videos
// dialects' shared data-URI builder. A malformed data URI without a
// comma passes through untouched for the upstream to refuse: guessing a
// repair would hide the one fact the caller needs to learn. The upload
// form honors the part's own content type when it carries one, the same
// trust the ark and dashscope halves place in it.
func minimaxReference(refURL, contentType string, data []byte) string {
	if refURL != "" {
		if strings.HasPrefix(refURL, "data:") {
			if i := strings.IndexByte(refURL, ','); i >= 0 {
				return strings.ToLower(refURL[:i]) + refURL[i:]
			}
		}
		return refURL
	}
	if len(data) > 0 {
		return dataURI(contentType, data)
	}
	return ""
}

// ParseMiniMaxSubmitResponse reads a submit answer: a task id to keep
// asking about. No refusal arm — this vendor carries refusals as real
// HTTP statuses, which never reach a 200-answer parser; a body without
// a task id is a shape this dialect cannot read.
func ParseMiniMaxSubmitResponse(body []byte) (taskID string, err error) {
	var resp struct {
		TaskID string `json:"task_id"`
	}
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return "", fmt.Errorf("minimax submit response is not JSON: %w", jerr)
	}
	if resp.TaskID == "" {
		return "", fmt.Errorf("minimax submit response carries no task id")
	}
	return resp.TaskID, nil
}

// MiniMaxTaskObservation is one poll's answer in normalized form; the
// status spellings are the gateway's, and the billable duration is the
// usage the upstream states, with the task's own duration echo as the
// fallback the ark and kling queriers take from the task row — this
// vendor carries the echo in the same body, so the fallback reads it
// here. CompletionTokens is the token-count slot of the shared
// observation shape; these endpoints price by the second, so it stays
// empty here.
type MiniMaxTaskObservation struct {
	Status           string
	VideoURL         string
	UsageSecs        int
	UsageMs          *int64
	CompletionTokens *int64
	ErrorCode        string
	ErrorMessage     string
}

// minimaxTaskResponse is the wire shape of a poll answer: one task
// object the query endpoint wraps. The duration echo and the usage block
// are captured raw and read leniently, on their own, for the reason the
// file header states — an unreadable figure, even one too large for a
// float64, must not cost a finished task its completion.
type minimaxTaskResponse struct {
	Task struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Content struct {
			URL string `json:"url"`
		} `json:"content"`
		Duration json.RawMessage `json:"duration"`
		Usage    json.RawMessage `json:"usage"`
	} `json:"task"`
}

// mapMiniMaxTaskStatus maps the vendor's status word onto the gateway's
// task vocabulary. The vendor can say cancelled, and the internal
// vocabulary keeps it — the wire's four-value contract renders it as a
// failure with the task_cancelled code, the same rendering every
// dialect's cancelled lands on.
func mapMiniMaxTaskStatus(word string) (status string, err error) {
	switch word {
	case "queued":
		return StatusPending, nil
	case "running":
		return StatusProcessing, nil
	case "succeeded":
		return StatusCompleted, nil
	case "failed":
		return StatusFailed, nil
	case "cancelled":
		return StatusCancelled, nil
	}
	return "", fmt.Errorf("minimax task status %q is outside the documented vocabulary", word)
}

// ParseMiniMaxTaskResponse reads a poll answer into the normalized
// observation. No business-refusal half: this vendor carries refusals as
// real HTTP statuses, and they land in the transport layer, not a 200
// body.
func ParseMiniMaxTaskResponse(body []byte) (MiniMaxTaskObservation, error) {
	var resp minimaxTaskResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return MiniMaxTaskObservation{}, fmt.Errorf("minimax task response is not JSON: %w", jerr)
	}
	task := resp.Task
	status, merr := mapMiniMaxTaskStatus(task.Status)
	if merr != nil {
		return MiniMaxTaskObservation{}, merr
	}
	obs := MiniMaxTaskObservation{Status: status, VideoURL: task.Content.URL}
	var usage struct {
		OutputSeconds any `json:"output_seconds"`
	}
	if len(task.Usage) > 0 && json.Unmarshal(task.Usage, &usage) == nil {
		obs.UsageMs = usageMilliseconds(usage.OutputSeconds)
	}
	if obs.UsageMs == nil {
		// The vendor's own fallback: the task object's duration echo
		// stands in when the usage half carries nothing readable.
		obs.UsageMs = usageMillisecondsRaw(task.Duration)
	}
	obs.UsageSecs = usageSeconds(obs.UsageMs)
	if task.Error != nil && task.Error.Code != "" {
		obs.ErrorCode, obs.ErrorMessage = task.Error.Code, task.Error.Message
	}
	if status == StatusFailed && obs.ErrorCode == "" {
		obs.ErrorCode = "minimax_task_failed"
	}
	// A completion without its clip URL is a shape this dialect cannot
	// act on — reporting it completed would bill seconds for a video
	// nobody can retrieve. Read as a parse error instead: the task keeps
	// its state and the zombie horizon expires it unbilled. The shape has
	// never been observed live; the guard pins it defensively.
	if status == StatusCompleted && obs.VideoURL == "" {
		return MiniMaxTaskObservation{}, fmt.Errorf("minimax succeeded task carries no content url")
	}
	return obs, nil
}

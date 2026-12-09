package videos

// The Kling half of the video dialect: the new-design task conversation —
// the model version rides in the path, auth is the single API key, and
// there is exactly one query route for every capability. Each model row
// accepts any integer duration inside its own window — 3..15 on the 3.0
// pair, 3..30 on 4.0 and 3..20 on flash — so the dialect's seconds pass
// through verbatim with no mapping. The poll side reads the task's
// billable duration from the billing figure the answer itself states —
// usage.output_duration, the chargeable seconds the 4.x usage block
// carries — falling back to the delivered clip's own duration, a decimal
// string kept at its native precision; only when neither is readable
// does the task's echo of what was asked stand in — the same stance the
// Ark half takes.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// KlingT2VPathPrefix and KlingI2VPathPrefix are the submit routes' fixed
// prefixes; the provider model name is appended to form the full path —
// the version-in-path spelling that distinguishes the new-design API.
// Served from the provider's ORIGIN.
const (
	KlingT2VPathPrefix = "/text-to-video/"
	KlingI2VPathPrefix = "/image-to-video/"
)

// KlingTaskQueryPath is the poll route, served from the provider's ORIGIN
// with the task id as the task_ids query parameter — a query-param route,
// unlike the path-append routes the other two dialects spell.
const KlingTaskQueryPath = "/tasks"

// KlingTaskRoute builds the poll route for one task id: the one spelling
// of the query-param shape, escape included, so the gateway's poller and
// the verification probe cannot diverge on it.
func KlingTaskRoute(taskID string) string {
	return KlingTaskQueryPath + "?task_ids=" + url.QueryEscape(taskID)
}

// IsKlingBase reports whether a provider base URL points at Kling AI's
// API. The host suffix is the whole signal: it carries the regional
// spelling (api-beijing, api-singapore) and the legacy api.klingai.com
// alike, and the task routes are the same on all of them. The images
// dialect keeps a twin of this rule (images.IsKlingBase) — one vendor,
// one rule, written twice with the comments pointing at each other.
func IsKlingBase(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	return strings.HasSuffix(u.Hostname(), ".klingai.com")
}

// klingModels is the dialect model list: the provider model names the
// new-design endpoints spell verbatim submit paths for. The path is the
// model name, so a name outside the list would dial a route that does
// not exist. The slice (rather than a switch) keeps the list walkable,
// so a test can hold it against the capability table row by row.
var klingModels = []string{
	"kling-3.0",
	"kling-3.0-turbo",
	"kling-4.0",
	"kling-4.0-flash",
}

// KlingModelSupported reports whether a provider model name is on the
// dialect model list. The comparison is exact and case-sensitive — never
// a prefix, because a prefix match on "kling-" would happily spell
// garbage into the URL.
func KlingModelSupported(providerModel string) bool {
	return slices.Contains(klingModels, providerModel)
}

// klingCapabilities is Kling's documented model table. A row whose name
// extends a shorter spelling's must precede that shorter row — flash
// ahead of the 4.0 name it extends, turbo ahead of the 3.0 one. The 3.0
// pair spells only the 16:9 and 1:1 aspect words (16:9 standing for its
// 9:16 portrait spelling too) and runs three to fifteen seconds by the
// whole second; the 4.0 pair spells the four-word full aspect set, 4.0
// running three to thirty seconds and flash three to twenty.
// Resolution words are Kling's own lowercase. The slot and parameter
// sets are the pages' own: every row carries its first frame (flash and
// turbo first-frame-only by their own words — turbo's page says so in
// terms), the 4.0 and 3.0 rows carry the tail frame, only the 4.0 row
// takes the ordered middle frames its multi-keyframe page documents,
// and that page caps the frame pictures together — first, middle, and
// last are ten pictures at most, not ten of each kind — so the row
// carries the combined count beside the per-kind bounds it implies. The
// watermark knob rides every row while the dynamic-range knob rides the
// 4.0 row alone — its page is the only one that spells a
// dynamic_range field. Kling names no reference slots, no seed, no
// negative prompt, and no smart duration anywhere, so no row declares
// them and the walks refuse the asks.
var klingCapabilities = []capabilityEntry{
	{
		prefixes: []string{"kling-4.0-flash"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "720p"},
			MinSeconds:      3, MaxSeconds: 20,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots:      &SlotRange{FirstFrame: 1},
			Params:     &ParamSet{Watermark: true},
		},
	},
	{
		prefixes: []string{"kling-4.0"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"},
			MinSeconds:      3, MaxSeconds: 30,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots:      &SlotRange{FirstFrame: 1, LastFrame: 1, MiddleFrames: 10, KeyframesTotal: 10},
			Params:     &ParamSet{Watermark: true, HDR: true},
		},
	},
	{
		prefixes: []string{"kling-3.0-turbo"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "720p", Tier1080P: "1080p"},
			MinSeconds:      3, MaxSeconds: 15,
			Aspects:    aspectSetKling,
			References: ReferenceOptional,
			Slots:      &SlotRange{FirstFrame: 1},
			Params:     &ParamSet{Watermark: true},
		},
	},
	{
		prefixes: []string{"kling-3.0"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"},
			MinSeconds:      3, MaxSeconds: 15,
			Aspects:    aspectSetKling,
			References: ReferenceOptional,
			Slots:      &SlotRange{FirstFrame: 1, LastFrame: 1},
			Params:     &ParamSet{Watermark: true},
		},
	},
}

// KlingModelCapability answers the documented generation range of a
// Kling model name; ok=false for a name no row lists, which the gateway
// does not judge.
func KlingModelCapability(providerModel string) (ModelCapability, bool) {
	return matchCapability(klingCapabilities, providerModel)
}

// MapKlingSize maps a dialect size (WIDTHxHEIGHT) onto Kling's two axes
// for one provider model. A listed model submits the wire word its row
// gives the size's tier — a tier the row lacks has no mapping, and the
// caller skips the candidate; an unlisted name submits the tier at
// Kling's own lowercase, exactly as it always has. The pricing tier
// keeps its one uppercase spelling (TierForSize).
func MapKlingSize(providerModel, dialectSize string) (resolution, ratio string, ok bool) {
	return mapSizeFor(KlingModelCapability, providerModel, dialectSize, func(tier string) (string, bool) {
		return strings.ToLower(tier), true
	})
}

// KlingSubmitRequest is one video submit, already mapped: resolution and
// ratio came from MapKlingSize, duration is the dialect's seconds
// verbatim. RefURL/RefData is the caller's first frame — a URL or data
// URI, or the uploaded-file bytes; a submit whose frame slots all arrive
// empty is a text generation.
type KlingSubmitRequest struct {
	Model      string
	Prompt     string
	Resolution string
	Ratio      string
	Duration   int
	// RefURL is the reference image as the caller gave it (a URL or a
	// data URI); RefData is the uploaded-file form. Kling's first_frame
	// slot takes a URL or bare base64 in the same field, so both normalize
	// to whichever spelling the source already is — and a bare-base64
	// payload carries no content type, hence no RefContentType twin here.
	RefURL  string
	RefData []byte

	// The named frame slots the walk approved, in the caller's own
	// spellings: the tail frame and the ordered middle frames, whose
	// entries append to contents[] after the first frame in the order the
	// vendor's page pins — first, then the middle run in play order, then
	// the tail. Each normalizes through the first-frame slot's own
	// spelling: a named URL verbatim, a data URI stripped to bare base64,
	// uploaded bytes as bare base64. The rows whose pages document no
	// such slot assemble none of them, and the walk refused the ask
	// before this submit was ever built.
	LastFrame    *FrameRef
	MiddleFrames []FrameRef

	// The parameters, pointers exactly as the parse carries them: nil
	// means not sent, and the assembly forwards an explicit true only on
	// the row whose page documents the knob — watermark into the options
	// block, HDR into the settings block — keeping silent otherwise, so
	// the standing defaults ride exactly as they always have.
	Watermark *bool
	HDR       *bool
}

// klingFrameURL normalizes one named frame slot into the wire's url
// field, through the first-frame slot's own normalizer: a named URL
// verbatim, a data URI stripped to its bare base64 payload, uploaded
// bytes as bare base64 directly. Empty means the slot carried nothing —
// the same content reading the slot gates count with.
func klingFrameURL(ref *FrameRef) string {
	if ref == nil {
		return ""
	}
	var data []byte
	if ref.File != nil {
		data = ref.File.Data
	}
	return klingReference(ref.ImageURL, data)
}

// KlingSubmitReferenced reports whether the submit carries frame media
// the kling wire can hold — the first-frame channel's image or any named
// frame slot's — the one judgment the endpoint choice and the encoder's
// own body shape both answer from, so a submit whose frames all arrived
// present-but-empty routes and encodes as the text generation it is (the
// wan and ark halves treat an empty frame the same way, silently). The
// first-frame channel is the canonical spelling the parser rewrites the
// input_reference alias into.
func KlingSubmitReferenced(req KlingSubmitRequest) bool {
	if klingReference(req.RefURL, req.RefData) != "" {
		return true
	}
	if klingFrameURL(req.LastFrame) != "" {
		return true
	}
	for i := range req.MiddleFrames {
		if klingFrameURL(&req.MiddleFrames[i]) != "" {
			return true
		}
	}
	return false
}

// KlingSubmitPath builds the submit route for a model: the
// image-to-video endpoint when the submit carries frame media — the
// first frame or any named frame slot — the text-to-video one when not.
func KlingSubmitPath(model string, referenced bool) string {
	if referenced {
		return KlingI2VPathPrefix + model
	}
	return KlingT2VPathPrefix + model
}

// EncodeKlingSubmit builds the native submit body. A text generation
// states prompt and the full settings block; a frame-carrying one moves
// the prompt into contents[] beside the frame entries and leaves
// aspect_ratio out of settings — the frames decide the aspect, exactly
// the ratio rule the other dialects already follow. The frame entries
// ride in the order the vendor's page pins: the first frame through its
// standing channel, then the middle frames in the order the caller
// listed them, then the tail frame.
//
// The named slots and knobs assemble only what the row's own page
// documents — a slot a row lacks rides nowhere and a knob it lacks keeps
// the standing default, the walk's refusals being the caller face for
// any ask those rows cannot serve. options is otherwise omitted
// entirely: its callback and external-id knobs stay off, and the
// watermark's enabled defaults to false, which is this gateway's stance.
func EncodeKlingSubmit(req KlingSubmitRequest) ([]byte, error) {
	if !KlingModelSupported(req.Model) {
		return nil, fmt.Errorf("model %q is not one the kling video dialect knows", req.Model)
	}
	row, listed := KlingModelCapability(req.Model)
	settings := map[string]any{"resolution": req.Resolution, "duration": req.Duration}
	// HDR is the 4.0 row's own knob, and an explicit true is the one value
	// the default does not already say: the settings block grows
	// dynamic_range only when the caller chose it on the row that
	// documents it. The tier bound the same page states is the walk's
	// kling face — this assembly only ever spells what arrived legal.
	if listed && row.Params != nil && row.Params.HDR && req.HDR != nil && *req.HDR {
		settings["dynamic_range"] = "hdr"
	}
	var body map[string]any
	if !KlingSubmitReferenced(req) {
		settings["aspect_ratio"] = req.Ratio
		body = map[string]any{"prompt": req.Prompt, "settings": settings}
	} else {
		contents := []any{map[string]any{"type": "prompt", "text": req.Prompt}}
		if ref := klingReference(req.RefURL, req.RefData); ref != "" {
			contents = append(contents, map[string]any{"type": "first_frame", "url": ref})
		}
		if listed && row.Slots != nil {
			if row.Slots.MiddleFrames > 0 {
				for i := range req.MiddleFrames {
					if u := klingFrameURL(&req.MiddleFrames[i]); u != "" {
						contents = append(contents, map[string]any{"type": "middle_frame", "url": u})
					}
				}
			}
			if row.Slots.LastFrame > 0 {
				if u := klingFrameURL(req.LastFrame); u != "" {
					contents = append(contents, map[string]any{"type": "last_frame", "url": u})
				}
			}
		}
		body = map[string]any{"contents": contents, "settings": settings}
	}
	// The watermark's one wire shape is the options block the 4.0 page
	// spells: watermark_info.enabled. On only when the caller chose it and
	// the row documents the knob; absent otherwise, the standing default
	// the body has always ridden with.
	if listed && row.Params != nil && row.Params.Watermark && req.Watermark != nil && *req.Watermark {
		body["options"] = map[string]any{
			"watermark_info": map[string]any{"enabled": true},
		}
	}
	return json.Marshal(body)
}

// klingHDRTierUnsupported is the HDR verdict: the vendor's own page bounds
// the dynamic-range knob to its two large tiers — HDR is supported only
// while the settings resolution is 1080p or 4k — so a smaller tier's HDR
// ask is a combination the page does not offer, refused in the official
// bound's own words rather than dialled into an upstream refusal.
const klingHDRTierUnsupported = "%s supports HDR only on the 1080P and 4K tiers; %s video is a tier its page leaves out of HDR"

// KlingHDRRefusal judges an explicit HDR ask against one kling row's
// documented dynamic-range reach. The knob rides only on the row whose
// page documents it — the 4.0 row; the other rows' own parameter verdicts
// answer for them — and only on the 1080P and 4K tiers the page bounds it
// to, so a 720p ask carrying HDR refuses the candidate here, per
// candidate, before anything is dialled. A default or unset ask, and a
// row without the knob, judge nothing.
func KlingHDRRefusal(providerModel, tier string, hdr *bool) (string, bool) {
	if hdr == nil || !*hdr {
		return "", true
	}
	capability, listed := KlingModelCapability(providerModel)
	if !listed || capability.Params == nil || !capability.Params.HDR {
		return "", true
	}
	if tier == Tier1080P || tier == Tier4K {
		return "", true
	}
	return fmt.Sprintf(klingHDRTierUnsupported, providerModel, tier), false
}

// klingReference normalizes the reference into the one field Kling's
// first_frame slot has: an http(s) URL verbatim, a data URI stripped to
// its bare base64 payload (the upstream's documented spelling — a
// prefixed data URI is its documented wrong example), and uploaded bytes
// as bare base64 directly. A malformed data URI without a comma passes
// through untouched for the upstream to refuse: guessing a repair would
// hide the one fact the caller needs to learn.
func klingReference(refURL string, data []byte) string {
	if refURL != "" {
		if strings.HasPrefix(refURL, "data:") {
			if i := strings.IndexByte(refURL, ','); i >= 0 {
				return refURL[i+1:]
			}
		}
		return refURL
	}
	if len(data) > 0 {
		return base64.StdEncoding.EncodeToString(data)
	}
	return ""
}

// KlingBizError is a refusal that arrived inside an HTTP 200: the request
// was rejected, not the transport. The wire's code is numeric; the error
// face keeps the string spelling the other dialects' refusals share.
type KlingBizError struct {
	Code    string
	Message string
}

func (e *KlingBizError) Error() string { return e.Code + ": " + e.Message }

// klingEnvelope is the half of every Kling answer that precedes the
// payload: zero means success, anything else is a refusal with its
// message beside it.
type klingEnvelope struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// klingSubmitResponse is the wire shape of a submit answer: the envelope
// plus the task object it accepted.
type klingSubmitResponse struct {
	klingEnvelope
	Data struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	} `json:"data"`
}

// ParseKlingSubmitResponse reads a submit answer: a task id to keep
// asking about, a business refusal to answer the caller with, or a shape
// this dialect cannot read.
func ParseKlingSubmitResponse(body []byte) (taskID string, biz *KlingBizError, err error) {
	var resp klingSubmitResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return "", nil, fmt.Errorf("kling submit response is not JSON: %w", jerr)
	}
	if resp.Code != 0 {
		return "", &KlingBizError{Code: strconv.Itoa(resp.Code), Message: resp.Message}, nil
	}
	if resp.Data.ID == "" {
		return "", nil, fmt.Errorf("kling submit response carries no task id")
	}
	return resp.Data.ID, nil, nil
}

// KlingTaskObservation is one poll's answer in normalized form; the
// status spellings are the gateway's, and the billable duration is the
// billing figure the upstream states whenever it reads as a duration,
// the delivered clip's own figure at its native precision otherwise.
// CompletionTokens is the token-count slot of the shared observation
// shape; these endpoints price by the second, so it stays empty here.
type KlingTaskObservation struct {
	Status           string
	VideoURL         string
	UsageSecs        int
	UsageMs          *int64
	CompletionTokens *int64
	ErrorCode        string
	ErrorMessage     string
}

// klingTaskResponse is the wire shape of a poll answer: the envelope plus
// a data array — one element per task id asked about, this dialect asks
// about one. The delivered duration and the usage block beside it are
// captured raw and read leniently: an unreadable figure — including a
// literal too large for a float64 — or a usage block that is not an
// object at all must not cost a finished task its completion.
type klingTaskResponse struct {
	klingEnvelope
	Data []struct {
		ID      string `json:"id"`
		Status  string `json:"status"`
		Message string `json:"message"`
		Outputs []struct {
			Type     string          `json:"type"`
			URL      string          `json:"url"`
			Duration json.RawMessage `json:"duration"`
		} `json:"outputs"`
		Usage json.RawMessage `json:"usage"`
	} `json:"data"`
}

// klingTaskUsage is the usage block a 4.x poll answer may carry beside
// the delivered clip: the input video's total seconds and the chargeable
// output seconds, the figure the provider bills by. Only the output
// figure is read; the input one is captured for the shape of the block
// and has no reader. The block is decoded leniently out of the raw
// capture: a block that is not an object at all, or any unreadable
// spelling of the output figure, reads as no usage rather than failing
// the answer it rode in on.
type klingTaskUsage struct {
	InputDuration  json.RawMessage `json:"input_duration"`
	OutputDuration json.RawMessage `json:"output_duration"`
}

// klingUsageMs reads the stated billing figure out of a poll answer's
// raw usage capture with the shared lenient reader: a number or numeric
// string is an observation in milliseconds; a missing, zero, negative,
// non-numeric, or oversized figure — and a capture that never decodes —
// is no observation at all.
func klingUsageMs(raw json.RawMessage) *int64 {
	var usage klingTaskUsage
	if len(raw) > 0 && json.Unmarshal(raw, &usage) == nil {
		return usageMillisecondsRaw(usage.OutputDuration)
	}
	return nil
}

// mapKlingTaskStatus maps the vendor's status word onto the gateway's
// task vocabulary. The wire cannot say cancelled or expired as statuses;
// this vendor has no such words, and an unknown task id arrives as an
// empty data array instead.
func mapKlingTaskStatus(word string) (status string, err error) {
	switch word {
	case "submitted":
		return "pending", nil
	case "processing":
		return "processing", nil
	case "succeeded":
		return "completed", nil
	case "failed":
		return "failed", nil
	}
	return "", fmt.Errorf("kling task status %q is outside the documented vocabulary", word)
}

// ParseKlingTaskResponse reads a poll answer into the normalized
// observation, with a business refusal behind its own face the way the
// dashscope twin carries one. An empty data array is the upstream saying
// it knows no such task — observed live against a fabricated id, which
// answered 200 with code 0 and no elements — and that is the expired
// spelling here, the same reading the dashscope half gives its UNKNOWN.
func ParseKlingTaskResponse(body []byte) (KlingTaskObservation, *KlingBizError, error) {
	var resp klingTaskResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return KlingTaskObservation{}, nil, fmt.Errorf("kling task response is not JSON: %w", jerr)
	}
	if resp.Code != 0 {
		return KlingTaskObservation{}, &KlingBizError{Code: strconv.Itoa(resp.Code), Message: resp.Message}, nil
	}
	if len(resp.Data) == 0 {
		return KlingTaskObservation{Status: "expired", ErrorCode: "task_expired",
			ErrorMessage: "task id is unknown to the upstream"}, nil, nil
	}
	task := resp.Data[0]
	status, merr := mapKlingTaskStatus(task.Status)
	if merr != nil {
		return KlingTaskObservation{}, nil, merr
	}
	obs := KlingTaskObservation{Status: status}
	if status == "failed" {
		obs.ErrorMessage = task.Message
		obs.ErrorCode = "kling_task_failed"
	}
	// The video output's address is the deliverable, and its own duration
	// is the observation's fallback; the billing figure the answer states
	// outranks it whenever the answer states a readable one.
	var deliveredMs *int64
	for _, out := range task.Outputs {
		if out.Type == "video" {
			obs.VideoURL = out.URL
			deliveredMs = usageMillisecondsRaw(out.Duration)
			break
		}
	}
	obs.UsageMs = klingUsageMs(task.Usage)
	if obs.UsageMs == nil {
		obs.UsageMs = deliveredMs
	}
	obs.UsageSecs = usageSeconds(obs.UsageMs)
	return obs, nil, nil
}

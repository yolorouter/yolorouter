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
// The poll side states the delivered length in usage.output_seconds, and
// usage.total_seconds — input plus output — wherever the task carried
// reference clips, whose input seconds this vendor meters alongside the
// rendered ones; the task object's own echo of the requested duration
// answers only when neither field arrives — the same stance the ark and
// kling queriers take, read from the same body here because this vendor
// carries the echo beside the usage. Both halves are read leniently: an
// unreadable figure leaves the observation without usage, never fails
// the parse.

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
// Every row documents the same multimodal-reference input shape: one
// frame of each kind, nine reference pictures, three reference clips,
// three reference audios — the frame kinds and the reference kinds
// mutually exclusive, the create page's own sentence — and the audio and
// watermark knobs, and nothing else: no seed, no negative prompt, no
// dynamic range, no upstream-decided length.
var miniMaxCapabilities = []capabilityEntry{
	{
		prefixes: []string{"minimax-h3-max"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "768P"},
			MinSeconds:      5, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true},
		},
	},
	{
		prefixes: []string{"minimax-h3-highspeed"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "768P"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true},
		},
	},
	{
		prefixes: []string{"minimax-h3-lite"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "768P"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true},
		},
	},
	{
		prefixes: []string{"minimax-h3"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "768P", Tier1080P: "2K"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true},
		},
	},
}

// MiniMaxModelCapability answers the documented generation range of a
// MiniMax model name; ok=false for a name the body enum does not carry.
func MiniMaxModelCapability(providerModel string) (ModelCapability, bool) {
	return matchCapability(miniMaxCapabilities, providerModel)
}

// miniMaxImageTerms is one row's input-image billing terms as its pricing
// page states them: the images one task may carry free, and the per-image
// price past that quota. The page prices the picture input per task, not
// per output resolution — its own sentence — so one pair serves a row.
type miniMaxImageTerms struct {
	freeQuota     int
	pricePerImage float64
}

// miniMaxInputImagePricing pins the input-image terms of the pricing
// page's H3 tables: the flagship table gives the base and Highspeed rows
// ¥0.20 a picture past five free ones and the Lite row ¥0.13 past the
// same five, and the extended-model table gives H3-Max ¥0.50 a picture
// past two free ones. Every picture of a task counts against the quota —
// the query page states input_image_count as first, last, and reference
// images summed — so the terms key on the row, not on which slot carried
// the picture.
var miniMaxInputImagePricing = map[string]miniMaxImageTerms{
	MiniMaxH3Model:          {freeQuota: 5, pricePerImage: 0.20},
	MiniMaxH3HighspeedModel: {freeQuota: 5, pricePerImage: 0.20},
	MiniMaxH3LiteModel:      {freeQuota: 5, pricePerImage: 0.13},
	MiniMaxH3MaxModel:       {freeQuota: 2, pricePerImage: 0.50},
}

// MiniMaxInputImagePricing answers one H3 row's input-image billing terms
// as the vendor's pricing page states them — the pictures one task may
// carry free, and the per-image price past that quota — the numbers a
// settlement needs to bill the overage the page documents. ok=false for a
// name the body enum does not carry; the whitelist keeps every committed
// MiniMax name inside the enum, so a miss here is an operator-edited row,
// not a routed task.
func MiniMaxInputImagePricing(providerModel string) (freeQuota int, pricePerImage float64, ok bool) {
	terms, listed := miniMaxInputImagePricing[providerModel]
	if !listed {
		return 0, 0, false
	}
	return terms.freeQuota, terms.pricePerImage, true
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
// one is a text generation. The named slots and the two knobs are the
// request's declared vocabulary: the walk judged them against the row's
// own sets before this candidate could be picked, and the encoder
// assembles what the row documents and leaves the rest out.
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

	// The named slots the walk approved, in the caller's own spellings —
	// the tail frame beside the first, then the three reference kinds the
	// multimodal-reference scene takes. Every media kind this vendor
	// documents a public-URL form and a data-URI form for, so uploads ride
	// the shared data-URI builder on every slot here; a slot that arrived
	// carrying nothing is no slot, the same content reading the gates
	// judge with.
	LastFrame       *FrameRef
	ReferenceImages []ImageRef
	ReferenceVideos []VideoRef
	ReferenceAudios []AudioRef

	// The parameters, pointers exactly as the parse carries them: nil
	// means not sent. aigc_watermark rides only on an explicit true — the
	// default is false and off is this gateway's stance — and
	// generate_audio rides only on an explicit false, the one value the
	// upstream default does not already say.
	Watermark     *bool
	GenerateAudio *bool
}

// EncodeMiniMaxSubmit builds the native submit body: a content array —
// the prompt as the required text item, then the frames and reference
// media as typed items with their roles — plus the required resolution
// and duration. The ratio rule mirrors the ark half: a text-to-video
// submit states it (the upstream requires one); a submit carrying media
// omits it and lets the adaptive default follow the input — except the
// Lite reference submit, which states the concrete ratio the size fold
// answered, the vendor's create page barring the adaptive default there.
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
	// The named slots assemble only on a row that declares the slot
	// vocabulary. The enum admits no undeclared name — the whitelist gate
	// refuses one before a submit is ever built — so the guard here is the
	// defensive one, keeping a direct call from assembling what its row
	// cannot spell.
	if row, listed := MiniMaxModelCapability(req.Model); listed && row.Slots != nil {
		if u := minimaxSlotURI(req.LastFrame.slotURL()); u != "" {
			content = append(content, map[string]any{
				"type": "image_url", "image_url": map[string]any{"url": u}, "role": "last_frame",
			})
		}
		for i := range req.ReferenceImages {
			if u := minimaxSlotURI(req.ReferenceImages[i].slotURL()); u != "" {
				content = append(content, map[string]any{
					"type": "image_url", "image_url": map[string]any{"url": u}, "role": "reference_image",
				})
			}
		}
		for i := range req.ReferenceVideos {
			if u := minimaxSlotURI(req.ReferenceVideos[i].slotURL()); u != "" {
				content = append(content, map[string]any{
					"type": "video_url", "video_url": map[string]any{"url": u}, "role": "reference_video",
				})
			}
		}
		for i := range req.ReferenceAudios {
			if u := minimaxSlotURI(req.ReferenceAudios[i].slotURL()); u != "" {
				content = append(content, map[string]any{
					"type": "audio_url", "audio_url": map[string]any{"url": u}, "role": "reference_audio",
				})
			}
		}
	}
	body := map[string]any{
		"model": req.Model, "content": content,
		"resolution": req.Resolution, "duration": req.Duration,
	}
	// Watermark on is the one choice the standing default does not say,
	// and only a row documenting the knob takes it.
	if req.Watermark != nil && *req.Watermark {
		if row, listed := MiniMaxModelCapability(req.Model); listed && row.Params != nil && row.Params.Watermark {
			body["aigc_watermark"] = true
		}
	}
	// generate_audio false is the other such choice; an explicit true and
	// an omitted knob ride silent exactly as the default does.
	if req.GenerateAudio != nil && !*req.GenerateAudio {
		if row, listed := MiniMaxModelCapability(req.Model); listed && row.Params != nil && row.Params.GenerateAudio {
			body["generate_audio"] = false
		}
	}
	// The ratio rule, three scenes the create page's ratio section draws:
	// a text-only submit states the folded ratio (the upstream requires
	// one); a frame-carrying submit omits it — the page fixes the image
	// scene's ratio at adaptive and states any other value is ignored —
	// and so does a reference submit of every model but one. The exception
	// is the page's own sentence about the Lite row: "MiniMax-H3-Lite
	// 暂不支持 adaptive，需显式指定具体比例" — a reference submit
	// (content carrying reference_image / reference_video / reference_audio
	// and no frame, the r2va shape) of the Lite model states the concrete
	// ratio the size fold answered rather than the adaptive default
	// (docs/vendor-reference/minimax/video-generation-v2-create.md). The
	// ratio is the caller's mapped one — the same fold the text scene
	// submits — so a caller that mapped no ratio keeps the silence and the
	// upstream's refusal is the fact it names.
	if ref == "" && !minimaxHasNamedMedia(req) && req.Ratio != "" {
		body["ratio"] = req.Ratio
	} else if req.Model == MiniMaxH3LiteModel && req.Ratio != "" &&
		minimaxHasReferenceMedia(req) && ref == "" && req.LastFrame.slotURL() == "" {
		body["ratio"] = req.Ratio
	}
	return json.Marshal(body)
}

// minimaxHasNamedMedia answers whether the submit carries any of the
// named slots — the tail frame or a reference picture, clip, or audio —
// by the content reading the gates judge with. Media decides the aspect
// on this vendor, so a media-carrying submit omits the ratio the
// text-only scene is the one to state; the first frame is judged by the
// caller through the reference the encoder already holds.
func minimaxHasNamedMedia(req MiniMaxSubmitRequest) bool {
	if req.LastFrame.slotURL() != "" {
		return true
	}
	return minimaxHasReferenceMedia(req)
}

// minimaxHasReferenceMedia answers whether the submit carries any of the
// three reference kinds — the r2va scene the create page's ratio section
// names by its content: reference_image, reference_video, reference_audio.
// The frame slots stay outside this reading: the page's frame scene (i2va)
// is a ratio rule of its own, and the capability gates keep the two shapes
// mutually exclusive anyway.
func minimaxHasReferenceMedia(req MiniMaxSubmitRequest) bool {
	for i := range req.ReferenceImages {
		if req.ReferenceImages[i].slotURL() != "" {
			return true
		}
	}
	for i := range req.ReferenceVideos {
		if req.ReferenceVideos[i].slotURL() != "" {
			return true
		}
	}
	for i := range req.ReferenceAudios {
		if req.ReferenceAudios[i].slotURL() != "" {
			return true
		}
	}
	return false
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
		return minimaxSlotURI(refURL)
	}
	if len(data) > 0 {
		return dataURI(contentType, data)
	}
	return ""
}

// minimaxSlotURI is the URL-half normalization every media item of this
// dialect rides through — the first frame's rule, extended to the named
// slots: a URL verbatim, a data URI with its media-type token lowercased
// (the page documents the lowercase token on the image, the clip, and
// the audio alike), and a malformed data URI untouched for the upstream
// to refuse.
func minimaxSlotURI(u string) string {
	if strings.HasPrefix(u, "data:") {
		if i := strings.IndexByte(u, ','); i >= 0 {
			return strings.ToLower(u[:i]) + u[i:]
		}
	}
	return u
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
// usage the upstream states — output_seconds on a task without reference
// media, the input-plus-output total_seconds wherever clips rode — with
// the task's own duration echo as the fallback the ark and kling
// queriers take from the task row; this vendor carries the echo in the
// same body, so the fallback reads it here. InputSeconds and
// InputImageCount are the input-metering figures the query documents
// beside them (the input clip seconds, and every picture the task took —
// first, last, and reference frames summed), zero and nil respectively
// when the answer carried none. CompletionTokens is the token-count slot
// of the shared observation shape; these endpoints price by the second,
// so it stays empty here.
type MiniMaxTaskObservation struct {
	Status           string
	VideoURL         string
	UsageSecs        int
	UsageMs          *int64
	InputSeconds     int
	InputImageCount  *int64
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
		OutputSeconds   any `json:"output_seconds"`
		TotalSeconds    any `json:"total_seconds"`
		InputSeconds    any `json:"input_seconds"`
		InputImageCount any `json:"input_image_count"`
	}
	if len(task.Usage) > 0 && json.Unmarshal(task.Usage, &usage) == nil {
		obs.UsageMs = usageMilliseconds(usage.OutputSeconds)
		// The input metering, read on its own: a task that carried
		// reference clips bills the total the query page states as input
		// plus output, and the picture count and clip seconds the page
		// spells beside it land on the observation for the settlement's
		// input-side figures. All three read leniently, on their own.
		if input, ok := usageWholeCount(usage.InputSeconds); ok && input > 0 {
			obs.InputSeconds = input
			if total, ok := usageWholeCount(usage.TotalSeconds); ok && total > 0 {
				ms := int64(total) * 1000
				obs.UsageMs = &ms
			}
		}
		if count, ok := usageWholeCount(usage.InputImageCount); ok {
			images := int64(count)
			obs.InputImageCount = &images
		}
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

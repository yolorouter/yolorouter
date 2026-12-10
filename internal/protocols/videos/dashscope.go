package videos

// The DashScope half of the video dialect: the submit-then-poll
// conversation the wan model families run over X-DashScope-Async. Two
// request shapes exist and the model family decides which one a submit
// carries — wan2.7 and newer take input.prompt with a typed input.media[]
// reference, older families the flat input.img_url — and the poll side is
// one shape for all of them: GET /api/v1/tasks/{id} with the six-value
// task_status vocabulary. This file is the pure dialect (encode, parse,
// classify); the gateway-side poller that carries credentials lives
// outside the protocols tree, like the images dialect's own split.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// IsDashScopeBase reports whether a provider base URL points at a
// DashScope host: the mainland and international endpoints, any subdomain
// of either, or a Model Studio workspace domain under maas.aliyuncs.com.
// The images dialect keeps a twin of this rule (images.IsDashScopeBase) —
// one vendor, one rule, held in step by this package's twin-consistency
// test.
func IsDashScopeBase(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "dashscope.aliyuncs.com" ||
		h == "dashscope-intl.aliyuncs.com" ||
		strings.HasSuffix(h, ".dashscope.aliyuncs.com") ||
		strings.HasSuffix(h, ".dashscope-intl.aliyuncs.com") ||
		strings.HasSuffix(h, ".maas.aliyuncs.com")
}

// DashScopeSubmitPath is the submit route, served from the provider's
// ORIGIN (scheme://host), not its versioned base: a DashScope provider's
// configured base points at the OpenAI-compatible tree while the native
// task tree hangs off the same host's root.
const DashScopeSubmitPath = "/api/v1/services/aigc/video-generation/video-synthesis"

// DashScopeTaskPathPrefix is the poll route's fixed prefix; the task id
// the submit returned is appended to it. Served from the provider's
// ORIGIN like the submit route, and named beside it for the same reason:
// a dialect's routes should not live as half constants, half literals.
const DashScopeTaskPathPrefix = "/api/v1/tasks/"

// DashScopeAsyncHeader must ride every submit or the endpoint refuses the
// call with "current user api does not support synchronous calls" — the
// one header that distinguishes a task submit from a sync generation.
const DashScopeAsyncHeader = "X-DashScope-Async"

// DashScopeFamily is which request shape a model name submits with.
type DashScopeFamily int

const (
	// DashScopeFamilyNone means the name is not a wan video model this
	// dialect knows; a candidate carrying it is refused per candidate
	// rather than guessed at.
	DashScopeFamilyNone DashScopeFamily = iota
	// DashScopeFamilyMedia is wan2.7 and newer (including wan3.0): the
	// typed input.media[] reference form.
	DashScopeFamilyMedia
	// DashScopeFamilyLegacy is wan2.1 through wan2.6 (and the wanx
	// spellings): the flat input.img_url form.
	DashScopeFamilyLegacy
)

// DashScopeModelFamily classifies a provider model name for the request
// shape. Only the wan families the dialect has read shape documentation
// for are classified; anything else is none of its business — adding a
// family means reading its docs, not widening a prefix.
func DashScopeModelFamily(providerModel string) DashScopeFamily {
	name := strings.ToLower(providerModel)
	switch {
	case strings.HasPrefix(name, "wan3."), strings.HasPrefix(name, "wan2.7"):
		return DashScopeFamilyMedia
	case strings.HasPrefix(name, "wan"), strings.HasPrefix(name, "wanx"):
		return DashScopeFamilyLegacy
	}
	return DashScopeFamilyNone
}

// dashScopeTakesDuration answers whether a model still accepts the
// duration parameter. The wan2.2 family does not: DashScope rejects any
// submit carrying the knob — "duration customization is not supported"
// — and the refusal surfaces only after the task id came back, so the
// submit looks successful and generation fails. For that family the
// dialect leaves the parameter off and the model runs at its fixed
// length; the gateway's seconds field keeps driving pricing and the
// task snapshot, only the wire parameter is dropped.
func dashScopeTakesDuration(providerModel string) bool {
	return !strings.HasPrefix(strings.ToLower(providerModel), "wan2.2")
}

// dashScopeCapabilities is the wan table. The wan3.0 prefix covers the
// prime spelling by construction; the text-to-video model spells no 21:9
// and takes no reference image (its request shape has no slot for one),
// while the image-to-video model is the reverse — no aspect knob at all,
// and a first frame is what it exists to render from. Resolution words
// are DashScope's own uppercase. The slot and parameter sets are the
// pages' own counts and knobs: wan3.0 takes one frame of each kind plus
// ten reference images, five reference clips and five reference audios —
// frames and references mutually exclusive, its page says — and carries
// the seed, the audio toggle and the smart-duration sentinel; the wan2.7
// rows carry the seed too — theirs runs from zero, their pages list no
// -1 pick — beside a negative prompt and a watermark, the text-to-video
// row its one audio input, the image-to-video row its frames and one
// driving audio. The extension bounds are the pages' own: wan3.0's extension form
// feeds the finished film back as a reference clip, and its reference
// input caps the clip at fifteen seconds; wan2.7-i2v's continuation page
// bounds the first_clip at two to ten.
var dashScopeCapabilities = []capabilityEntry{
	{
		prefixes: []string{"wan3.0-video"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480P", Tier720P: "720P", Tier1080P: "1080P"},
			MinSeconds:      2, MaxSeconds: 30,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 10, ReferenceVideos: 5, ReferenceAudios: 5,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true, Seed: true, SmartDuration: true},
			Extend: &ExtendRange{MaxSourceSeconds: 15},
		},
	},
	{
		prefixes: []string{"wan2.7-t2v"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "720P", Tier1080P: "1080P"},
			MinSeconds:      2, MaxSeconds: 15,
			Aspects:    aspectSetWanText,
			References: ReferenceForbidden,
			Slots:      &SlotRange{ReferenceAudios: 1},
			Params:     &ParamSet{Watermark: true, NegativePrompt: true, Seed: true},
		},
	},
	{
		prefixes: []string{"wan2.7-i2v"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier720P: "720P", Tier1080P: "1080P"},
			MinSeconds:      2, MaxSeconds: 15,
			Aspects:    nil,
			References: ReferenceRequired,
			Slots:      &SlotRange{FirstFrame: 1, LastFrame: 1, ReferenceAudios: 1},
			Params:     &ParamSet{Watermark: true, NegativePrompt: true, Seed: true},
			Extend:     &ExtendRange{MinSourceSeconds: 2, MaxSourceSeconds: 10},
		},
	},
}

// DashScopeModelCapability answers the documented generation range of a
// wan model name; ok=false for a family the table does not list (the
// wan2.1–2.6 spellings and the wanx family), which the gateway does not
// judge.
func DashScopeModelCapability(providerModel string) (ModelCapability, bool) {
	return matchCapability(dashScopeCapabilities, providerModel)
}

// MapDashScopeSize maps a dialect size (WIDTHxHEIGHT) onto the two axes
// DashScope wants — resolution tier and aspect ratio — for one provider
// model. A listed model submits the wire word its row gives the size's
// tier and folds the aspect inside its own vocabulary (the image-to-video
// model takes no aspect knob, so its mapping answers none); a family the
// table does not list submits the tier at DashScope's uppercase and folds
// the aspect against the full set, as always. The pricing tier shares the
// listed spelling (TierForSize is its one spelling).
func MapDashScopeSize(providerModel, dialectSize string) (resolution, ratio string, ok bool) {
	return mapSizeFor(DashScopeModelCapability, providerModel, dialectSize, func(tier string) (string, bool) {
		return tier, true
	})
}

// DashScopeSubmitRequest is one video submit, already mapped: the
// resolution and ratio came from MapDashScopeSize, the duration is the
// dialect's seconds verbatim. Reference is the caller's first frame
// already resolved to bytes or a URL — at most one of the two is set; a
// submit without one is a text generation.
type DashScopeSubmitRequest struct {
	Model      string
	Prompt     string
	Resolution string
	Ratio      string
	Duration   int
	// RefURL is the reference image as the caller gave it (a URL or a
	// data URI); RefData/RefContentType is the uploaded-file form. The
	// file form is normalized to a data URI here, because the upstream
	// accepts the same spelling for both and the family shapes differ
	// only in the field that carries it.
	RefURL         string
	RefData        []byte
	RefContentType string

	// The named slots the walk approved, in the caller's own spellings.
	// The dialect maps each onto the wire shape its row documents and
	// leaves an empty element out: a slot that arrived carrying nothing
	// is no slot, the same content reading the gates judge with.
	LastFrame       *FrameRef
	ReferenceImages []ImageRef
	ReferenceVideos []VideoRef
	ReferenceAudios []AudioRef

	// The parameters, pointers exactly as the parse carries them: nil
	// means not sent, and a dialect forwards an explicit value and keeps
	// silent about an omitted one. The assembly still consults the row's
	// own declared set, so a knob a listed row does not document stays
	// off the wire even before a gate refuses it.
	Watermark      *bool
	GenerateAudio  *bool
	Seed           *int64
	NegativePrompt *string
}

// dashScopeRowShape is which slot wire shape a listed media-family row
// takes its named slots in: wan3.0's reference vocabulary (the frames
// plus the three reference kinds, every one a media[] entry), wan2.7-i2v's
// driving vocabulary (the frames plus the driving audio), or
// wan2.7-t2v's audio field (the audio rides input.audio_url, and the row
// takes no frame slot at all). dashScopeShapeNone covers the names the
// table does not list: they carry none of the new vocabulary, and their
// submits keep the first frame and nothing else, exactly as before this
// vocabulary existed.
type dashScopeRowShape int

const (
	dashScopeShapeNone dashScopeRowShape = iota
	dashScopeShapeReference
	dashScopeShapeDriving
	dashScopeShapeAudioField
)

// dashScopeRowShapeOf classifies by the same prefixes the capability
// table's rows carry — a row added there without a shape here, or the
// reverse, fails the pin this package's tests hold between the two.
func dashScopeRowShapeOf(providerModel string) dashScopeRowShape {
	name := strings.ToLower(providerModel)
	switch {
	case strings.HasPrefix(name, "wan3.0-video"):
		return dashScopeShapeReference
	case strings.HasPrefix(name, "wan2.7-i2v"):
		return dashScopeShapeDriving
	case strings.HasPrefix(name, "wan2.7-t2v"):
		return dashScopeShapeAudioField
	}
	return dashScopeShapeNone
}

// dashScopeRowSlots renders the named slots into the row's own wire
// shape, in the order the row's page lists its types: the last frame,
// then the reference kinds, each entry the official type-and-url pair.
// The audio-field shape renders no media at all — its row's audio rides
// the input field, handed back as audioURL, and the first carried audio
// is the one it takes. An unlisted name renders nothing.
func dashScopeRowSlots(req DashScopeSubmitRequest) (media []any, audioURL string) {
	switch dashScopeRowShapeOf(req.Model) {
	case dashScopeShapeReference:
		if u := req.LastFrame.slotURL(); u != "" {
			media = append(media, map[string]any{"type": "last_frame", "url": u})
		}
		for i := range req.ReferenceImages {
			if u := req.ReferenceImages[i].slotURL(); u != "" {
				media = append(media, map[string]any{"type": "reference_image", "url": u})
			}
		}
		for i := range req.ReferenceVideos {
			if u := req.ReferenceVideos[i].slotURL(); u != "" {
				media = append(media, map[string]any{"type": "reference_video", "url": u})
			}
		}
		for i := range req.ReferenceAudios {
			if u := req.ReferenceAudios[i].slotURL(); u != "" {
				media = append(media, map[string]any{"type": "reference_audio", "url": u})
			}
		}
	case dashScopeShapeDriving:
		if u := req.LastFrame.slotURL(); u != "" {
			media = append(media, map[string]any{"type": "last_frame", "url": u})
		}
		for i := range req.ReferenceAudios {
			if u := req.ReferenceAudios[i].slotURL(); u != "" {
				media = append(media, map[string]any{"type": "driving_audio", "url": u})
			}
		}
	case dashScopeShapeAudioField:
		for i := range req.ReferenceAudios {
			if u := req.ReferenceAudios[i].slotURL(); u != "" {
				audioURL = u
				break
			}
		}
	}
	return media, audioURL
}

// dashScopeHasVisualMedia answers whether the submit carries media that
// decides the aspect: a last frame, a reference image, or a reference
// clip. Reference audio is not visual media — it guides the clip's
// sound, not its shape — and the first frame is judged by the caller
// through the normalized reference it already holds.
func dashScopeHasVisualMedia(req DashScopeSubmitRequest) bool {
	if req.LastFrame.slotURL() != "" {
		return true
	}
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
	return false
}

// EncodeDashScopeSubmit builds the native submit body for the model's
// family.
//
// The ratio rule both families share: a text-to-video submit states the
// aspect ratio it wants; a media-referenced one does not, because the
// media decide the aspect and the upstream's ratio knob is documented as
// ignored (or invalid) there. The media family's rule covers the whole
// slot vocabulary — any visual slot decides the aspect, audio does not —
// exactly as the first-frame rule always has.
func EncodeDashScopeSubmit(req DashScopeSubmitRequest) ([]byte, error) {
	family := DashScopeModelFamily(req.Model)
	if family == DashScopeFamilyNone {
		return nil, fmt.Errorf("model %q is not one the dashscope video dialect knows", req.Model)
	}
	ref := req.RefURL
	if ref == "" && len(req.RefData) > 0 {
		ref = dataURI(req.RefContentType, req.RefData)
	}
	row, listed := DashScopeModelCapability(req.Model)

	// prompt_extend on is this gateway's standing choice (a short prompt
	// paints a better picture expanded), and watermark off is the neutral
	// delivery default — on only when the caller chose it and the row
	// documents the knob, so an unlisted row keeps the standing false a
	// caller's knob must not override.
	watermark := req.Watermark != nil && *req.Watermark && listed && row.Params != nil && row.Params.Watermark
	params := map[string]any{
		"resolution":    req.Resolution,
		"prompt_extend": true,
		"watermark":     watermark,
	}
	if dashScopeTakesDuration(req.Model) {
		params["duration"] = req.Duration
	}
	// generate_audio false is the one value the caller can choose that
	// the upstream default does not already say; an explicit true rides
	// silent exactly as an omitted one does.
	if req.GenerateAudio != nil && !*req.GenerateAudio && listed && row.Params != nil && row.Params.GenerateAudio {
		params["audio"] = false
	}
	// The seed rides as the caller wrote it, wan 3.0's -1 sentinel
	// included: that page reads -1 as "pick one yourself", and the 2.7
	// pages bound theirs at zero with no sentinel of their own.
	if req.Seed != nil && listed && row.Params != nil && row.Params.Seed {
		params["seed"] = *req.Seed
	}
	referenced := ref != "" || (family == DashScopeFamilyMedia && dashScopeHasVisualMedia(req))
	if !referenced && req.Ratio != "" {
		params["ratio"] = req.Ratio
	}

	var input map[string]any
	switch family {
	case DashScopeFamilyMedia:
		// wan2.7 and newer: input.prompt with the caller's media, when
		// there is any, as typed input.media[] entries — the flat form the
		// image-to-video and wan3.0 references both document — plus the
		// row's own input fields (the text-to-video audio, the wan2.7
		// negative prompt).
		input = map[string]any{"prompt": req.Prompt}
		var media []any
		if ref != "" {
			media = append(media, map[string]any{"type": "first_frame", "url": ref})
		}
		rowMedia, audioURL := dashScopeRowSlots(req)
		media = append(media, rowMedia...)
		if len(media) > 0 {
			input["media"] = media
		}
		if audioURL != "" {
			input["audio_url"] = audioURL
		}
		if req.NegativePrompt != nil && listed && row.Params != nil && row.Params.NegativePrompt {
			input["negative_prompt"] = *req.NegativePrompt
		}
	case DashScopeFamilyLegacy:
		input = map[string]any{"prompt": req.Prompt}
		if ref != "" {
			input["img_url"] = ref
		}
	}
	return json.Marshal(map[string]any{"model": req.Model, "input": input, "parameters": params})
}

// DashScopeTaskObservation is one poll's answer in normalized form; the
// status spellings are the gateway's six, with the vendor's UNKNOWN
// already mapped to expired — a task the upstream cannot know is one this
// gateway must stop asking about. UsageMs is the duration the vendor
// reported, at its native precision; the newest wan family spells it as a
// float and the older ones as an integer, and both land here. Nil means
// the answer carried none this dialect could read. CompletionTokens is
// the token-count slot of the shared observation shape; these families
// price by the second, so it stays empty here.
type DashScopeTaskObservation struct {
	Status           string
	VideoURL         string
	UsageSecs        int
	UsageMs          *int64
	CompletionTokens *int64
	// ServedModel is the model the upstream says actually rendered the
	// task — the vendor downgrades a busy prime tier to the standard one,
	// bills accordingly, and names the served model in the usage block.
	// Empty when the answer carried none; this dialect is the only one
	// whose documents define the field, and the only one that reads it.
	ServedModel  string
	ErrorCode    string
	ErrorMessage string
}

// DashScopeBizError is a refusal that arrived inside an HTTP 200: the
// request was rejected, not the transport.
type DashScopeBizError struct {
	Code    string
	Message string
}

func (e *DashScopeBizError) Error() string { return e.Code + ": " + e.Message }

// dashScopeSubmitResponse is the wire shape of a submit answer.
type dashScopeSubmitResponse struct {
	Output struct {
		TaskID     string `json:"task_id"`
		TaskStatus string `json:"task_status"`
	} `json:"output"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

// ParseDashScopeSubmitResponse reads a submit answer: a task id to keep
// asking about, a business refusal to answer the caller with, or a shape
// this dialect cannot read.
func ParseDashScopeSubmitResponse(body []byte) (taskID string, biz *DashScopeBizError, err error) {
	var resp dashScopeSubmitResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return "", nil, fmt.Errorf("dashscope submit response is not JSON: %w", jerr)
	}
	if resp.Code != "" {
		return "", &DashScopeBizError{Code: resp.Code, Message: resp.Message}, nil
	}
	if resp.Output.TaskID == "" {
		return "", nil, fmt.Errorf("dashscope submit response carries no task_id")
	}
	return resp.Output.TaskID, nil, nil
}

// dashScopeTaskResponse is the wire shape of a poll answer. The usage
// block is captured raw and read on its own, leniently: the vendor spells
// its duration as a float on the newest wan family and an integer on the
// older ones, and a usage block this dialect cannot read must not cost
// the answer its status and video URL.
type dashScopeTaskResponse struct {
	Output struct {
		TaskStatus string `json:"task_status"`
		VideoURL   string `json:"video_url"`
		Code       string `json:"code"`
		Message    string `json:"message"`
	} `json:"output"`
	Usage   json.RawMessage `json:"usage"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
}

// mapDashScopeTaskStatus maps the vendor's status word onto the gateway's
// task vocabulary, with the error-channel words for the states the wire
// cannot say directly.
func mapDashScopeTaskStatus(word string) (status, errCode, errMsg string, err error) {
	switch word {
	case "PENDING":
		return "pending", "", "", nil
	case "RUNNING":
		return "processing", "", "", nil
	case "SUCCEEDED":
		return "completed", "", "", nil
	case "FAILED":
		return "failed", "upstream_failed", "", nil
	case "CANCELED":
		return "cancelled", "task_cancelled", "", nil
	case "UNKNOWN":
		// The vendor's own "this id means nothing to me" — past the task
		// window or never theirs. Asking again cannot change the answer.
		return "expired", "task_expired", "", nil
	}
	return "", "", "", fmt.Errorf("dashscope task_status %q is outside the documented vocabulary", word)
}

// ParseDashScopeTaskResponse reads a poll answer into the normalized
// observation. The status fields are decided where the status word is
// decided; the usage half is read afterwards and on its own, so it can
// never fail the parse.
func ParseDashScopeTaskResponse(body []byte) (DashScopeTaskObservation, *DashScopeBizError, error) {
	var resp dashScopeTaskResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return DashScopeTaskObservation{}, nil, fmt.Errorf("dashscope task response is not JSON: %w", jerr)
	}
	if resp.Code != "" {
		return DashScopeTaskObservation{}, &DashScopeBizError{Code: resp.Code, Message: resp.Message}, nil
	}
	status, errCode, errMsg, merr := mapDashScopeTaskStatus(resp.Output.TaskStatus)
	if merr != nil {
		return DashScopeTaskObservation{}, nil, merr
	}
	// A FAILED answer names itself in the output block; the stock code is
	// only the fallback for one that arrived nameless.
	if status == "failed" {
		errMsg = resp.Output.Message
		if resp.Output.Code != "" {
			errCode = resp.Output.Code
		}
	}
	obs := DashScopeTaskObservation{
		Status:       status,
		VideoURL:     resp.Output.VideoURL,
		ErrorCode:    errCode,
		ErrorMessage: errMsg,
	}
	var usage struct {
		Duration    any    `json:"duration"`
		ServedModel string `json:"served_model"`
	}
	if len(resp.Usage) > 0 && json.Unmarshal(resp.Usage, &usage) == nil {
		obs.UsageMs = usageMilliseconds(usage.Duration)
		obs.UsageSecs = usageSeconds(obs.UsageMs)
		obs.ServedModel = usage.ServedModel
	}
	return obs, nil, nil
}

// Origin strips a base URL down to scheme://host — the native task
// trees hang off the provider's origin, and any configured path would
// corrupt the route. Named without a vendor: every task dialect answers
// it the same way.
func Origin(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return strings.TrimRight(baseURL, "/")
	}
	return u.Scheme + "://" + u.Host
}

// ReadTaskBounded reads a task response body whole up to a small cap —
// task payloads are status reads measured in bytes, not media. Vendor
// neutral for the same reason Origin is.
func ReadTaskBounded(r io.Reader) []byte {
	const capBytes = 1 << 20
	body, _ := io.ReadAll(io.LimitReader(r, capBytes))
	return body
}

package videos

// The Ark half of the video dialect: Volcengine's content-generation
// task conversation. One uniform endpoint family serves every Seedance
// model, so unlike the dashscope half there is no family gate — a model
// name (or an inference endpoint id, which the same field accepts) is the
// operator's own spelling, and the probe judges whether it works. The
// poll side speaks the six lowercase statuses and carries the token
// counts the token-priced families bill from; its whole-seconds duration
// figure is the vendor's own reading of the delivered clip, and a
// completion without one falls back to the seconds the task asked for.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ArkSubmitPath is the submit route, served from the provider's ORIGIN:
// the path carries its own /api/v3 segment, so a configured base with or
// without that prefix must not be joined ahead of it.
const ArkSubmitPath = "/api/v3/contents/generations/tasks"

// ArkTaskPathPrefix is the poll route's fixed prefix; the task id the
// submit returned is appended. Same origin rule as the submit route.
const ArkTaskPathPrefix = ArkSubmitPath + "/"

// IsArkBase reports whether a provider base URL points at Volcengine
// Ark. The host is the whole signal — the task routes are the same on
// every regional spelling.
func IsArkBase(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	return strings.HasSuffix(u.Hostname(), ".volces.com")
}

// arkCapabilities is Ark's documented model table, ordered so the more
// specific prefix wins: the flash spelling precedes the 2.5 family it
// extends, and the fast/mini spellings precede the 2.0 family. The
// resolution words are Ark's own lowercase. The slot and parameter sets
// are the pages' own counts and knobs: the 2.5 series takes one frame of
// each kind plus its reference caps (2.5 thirty images and ten clips and
// audios, flash ten and five and five) with frames and references
// mutually exclusive, and carries the audio and watermark knobs and the
// smart-duration sentinel; the 2.0 rows take nine images and three clips
// and three audios under the same exclusivity, carry the same two knobs
// and the same sentinel — their page's duration rules admit -1 beside
// [4, 15] — and refuse audios alone: their page answers for a
// reference image or clip riding beside every audio. Every Seedance row
// documents an extension (the 2.5 page through its explicit extend task
// type, the 2.0 page through its prompt-stated intent), and none of them
// bounds the source clip's length — the pages state no such limit.
var arkCapabilities = []capabilityEntry{
	{
		prefixes: []string{"doubao-seedance-2-5-flash-"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480p", Tier720P: "720p"},
			MinSeconds:      4, MaxSeconds: 30,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 10, ReferenceVideos: 5, ReferenceAudios: 5,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true},
			Extend: &ExtendRange{},
		},
	},
	{
		prefixes: []string{"doubao-seedance-2-5-"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480p", Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"},
			MinSeconds:      4, MaxSeconds: 30,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 30, ReferenceVideos: 10, ReferenceAudios: 10,
				FramesExcludeReferences: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true},
			Extend: &ExtendRange{},
		},
	},
	{
		prefixes: []string{"doubao-seedance-2-0-fast-", "doubao-seedance-2-0-mini-"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480p", Tier720P: "720p"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
				FramesExcludeReferences:   true,
				ReferenceAudiosNeedVisual: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true},
			Extend: &ExtendRange{},
		},
	},
	{
		prefixes: []string{"doubao-seedance-2-0-"},
		capability: ModelCapability{
			ResolutionWords: map[string]string{Tier480P: "480p", Tier720P: "720p", Tier1080P: "1080p", Tier4K: "4k"},
			MinSeconds:      4, MaxSeconds: 15,
			Aspects:    aspectSetFull,
			References: ReferenceOptional,
			Slots: &SlotRange{
				FirstFrame: 1, LastFrame: 1,
				ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
				FramesExcludeReferences:   true,
				ReferenceAudiosNeedVisual: true,
			},
			Params: &ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true},
			Extend: &ExtendRange{},
		},
	},
}

// ArkModelCapability answers the documented generation range of an Ark
// model name; ok=false for a name no row lists. Ark's model field also
// accepts inference endpoint ids, so an unlisted name is ordinary there:
// it passes through unjudged for the upstream to answer.
func ArkModelCapability(providerModel string) (ModelCapability, bool) {
	return matchCapability(arkCapabilities, providerModel)
}

// MapArkSize maps a dialect size (WIDTHxHEIGHT) onto Ark's two axes for
// one provider model. A listed model submits the wire word its row gives
// the size's tier — a tier the row lacks has no mapping, and the caller
// skips the candidate; an unlisted model submits the tier at Ark's own
// lowercase, exactly as it always has. The pricing tier the tables key
// on stays uppercase everywhere (TierForSize is its one spelling).
func MapArkSize(providerModel, dialectSize string) (resolution, ratio string, ok bool) {
	return mapSizeFor(ArkModelCapability, providerModel, dialectSize, func(tier string) (string, bool) {
		return strings.ToLower(tier), true
	})
}

// ArkSubmitRequest is one video submit, already mapped: resolution and
// ratio came from MapArkSize, duration is the dialect's seconds
// verbatim — the smart-duration sentinel included, which the 2.5 rows'
// own parameter set admits and the other rows' walk refuses before a
// submit is ever built.
type ArkSubmitRequest struct {
	Model      string
	Prompt     string
	Resolution string
	Ratio      string
	Duration   int
	// RefURL is the reference image as the caller gave it (a URL or a
	// data URI); RefData/RefContentType is the uploaded-file form,
	// normalized here exactly as the dashscope half normalizes it.
	RefURL         string
	RefData        []byte
	RefContentType string

	// The named slots the walk approved, in the caller's own spellings.
	// The dialect maps each onto the wire shape its row documents and
	// leaves an empty element out: a slot that arrived carrying nothing
	// is no slot, the same content reading the gates judge with. The
	// reference clips are the one slot without an upload channel — the
	// vendor's clip input documents a public URL and nothing else — so
	// a clip that arrived in any other shape is an error here, the
	// backstop behind the walk's own per-candidate refusal.
	LastFrame       *FrameRef
	ReferenceImages []ImageRef
	ReferenceVideos []VideoRef
	ReferenceAudios []AudioRef

	// The parameters, pointers exactly as the parse carries them: nil
	// means not sent, and a dialect forwards an explicit value and keeps
	// silent about an omitted one. The assembly still consults the row's
	// own declared set, so a knob a listed row does not document stays
	// off the wire even before a gate refuses it.
	Watermark     *bool
	GenerateAudio *bool
}

// arkReferenceVideoNotURL is the reference-clip verdict: the vendor's
// clip input names a public URL or its own platform's asset ids and no
// Base64 form, so the shapes this gateway could otherwise produce for an
// uploaded slot are ones the wire cannot carry.
const arkReferenceVideoNotURL = "%s takes reference videos only as public URLs: its clip input documents no Base64 form, and an uploaded clip, a data URI, or an asset:// material id is a shape this gateway cannot hand over"

// ArkReferenceVideoRefusal judges a request's reference clips against
// the ark dialect's one clip-input form: a public URL. ok=false answers
// the attempt record's sentence for a clip that arrived as an uploaded
// file, a data URI, or an asset:// material id — forms the vendor's clip
// input documents no channel for and this gateway cannot produce — and
// the gateway's walk refuses the candidate with it. A slot carrying
// nothing judges nothing, the same content reading every slot gate
// counts with.
func ArkReferenceVideoRefusal(providerModel string, refs []VideoRef) (string, bool) {
	for i := range refs {
		v := refs[i]
		if v.VideoURL == "" && (v.File == nil || len(v.File.Data) == 0) {
			continue
		}
		if !arkVideoRefIsURL(v) {
			return fmt.Sprintf(arkReferenceVideoNotURL, providerModel), false
		}
	}
	return "", true
}

// arkVideoRefIsURL reports whether one reference video arrives in the
// one form ark's clip input carries: a public web URL. The vendor's
// clip field names a public URL or its platform's own asset ids and no
// Base64 form, so a data URI and an asset:// id are both shapes this
// gateway neither produces nor hands over.
func arkVideoRefIsURL(v VideoRef) bool {
	if v.VideoURL == "" {
		return false
	}
	u, err := url.Parse(v.VideoURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https")
}

// arkHasVisualMedia answers whether the submit carries media that
// decides the aspect: a last frame, a reference image, or a reference
// clip. Reference audio is not visual media — it guides the clip's
// sound, not its shape — and the first frame is judged by the caller
// through the normalized reference the encoder already holds.
func arkHasVisualMedia(req ArkSubmitRequest) bool {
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

// EncodeArkSubmit builds the native submit body: a content[] of typed
// items — the prompt as text, then the frames and reference media in the
// order the vendor's page lists its types, each with its role — plus the
// output knobs on top.
//
// The ratio rule mirrors the dashscope half: a text-to-video submit
// states the aspect ratio; a submit carrying visual media omits it and
// lets Ark's adaptive default follow the media, which its own docs say
// is what the knob does there.
//
// Audio is deliberately left to the upstream default (the Seedance
// models generate it by default and bill it in their token count): an
// omitted knob and an explicit true ride silent, and false is the one
// value the caller can choose that the default does not already say.
func EncodeArkSubmit(req ArkSubmitRequest) ([]byte, error) {
	ref := req.RefURL
	if ref == "" && len(req.RefData) > 0 {
		ref = dataURI(req.RefContentType, req.RefData)
	}
	row, listed := ArkModelCapability(req.Model)

	content := []any{map[string]any{"type": "text", "text": req.Prompt}}
	if ref != "" {
		content = append(content, map[string]any{
			"type": "image_url", "image_url": map[string]any{"url": ref}, "role": "first_frame",
		})
	}
	// The named slots assemble only on a row that declares the slot
	// vocabulary — an unlisted name (an inference endpoint id, an older
	// family) carries none of the new shapes, exactly as before the
	// vocabulary existed; the walk refuses such a request outright, and
	// the guard keeps a direct call from assembling what its row cannot
	// spell.
	if listed && row.Slots != nil {
		if u := req.LastFrame.slotURL(); u != "" {
			content = append(content, map[string]any{
				"type": "image_url", "image_url": map[string]any{"url": u}, "role": "last_frame",
			})
		}
		for i := range req.ReferenceImages {
			if u := req.ReferenceImages[i].slotURL(); u != "" {
				content = append(content, map[string]any{
					"type": "image_url", "image_url": map[string]any{"url": u}, "role": "reference_image",
				})
			}
		}
		for i := range req.ReferenceVideos {
			v := req.ReferenceVideos[i]
			if v.VideoURL == "" && (v.File == nil || len(v.File.Data) == 0) {
				continue
			}
			if !arkVideoRefIsURL(v) {
				return nil, fmt.Errorf(arkReferenceVideoNotURL, req.Model)
			}
			content = append(content, map[string]any{
				"type": "video_url", "video_url": map[string]any{"url": v.VideoURL}, "role": "reference_video",
			})
		}
		for i := range req.ReferenceAudios {
			if u := req.ReferenceAudios[i].slotURL(); u != "" {
				content = append(content, map[string]any{
					"type": "audio_url", "audio_url": map[string]any{"url": u}, "role": "reference_audio",
				})
			}
		}
	}

	// Watermark off is the deployment's own standing knob — on only when
	// the caller chose it and the row documents the knob, so an unlisted
	// row keeps the standing false a caller's knob must not override.
	// camera_fixed stays off the wire entirely: where the models
	// document it at all it is already the default, and the current
	// families give no basis for sending it.
	watermark := req.Watermark != nil && *req.Watermark && listed && row.Params != nil && row.Params.Watermark
	body := map[string]any{
		"model": req.Model, "content": content,
		"resolution": req.Resolution, "duration": req.Duration,
		"watermark": watermark,
	}
	// generate_audio false is the one value the caller can choose that
	// the upstream default does not already say; an explicit true rides
	// silent exactly as an omitted one does.
	if req.GenerateAudio != nil && !*req.GenerateAudio && listed && row.Params != nil && row.Params.GenerateAudio {
		body["generate_audio"] = false
	}
	if ref == "" && !arkHasVisualMedia(req) && req.Ratio != "" {
		body["ratio"] = req.Ratio
	}
	return json.Marshal(body)
}

// dataURI is the videos dialects' one upload normalizer: sniff the
// content type when the upload's own header is missing or is the
// multipart default curl sends — an octet-stream from a file part is
// still an image here, the lesson the images dialect learned first.
func dataURI(contentType string, data []byte) string {
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = http.DetectContentType(data)
	}
	return "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// ArkBizError is a refusal that arrived in the task's own error shape.
type ArkBizError struct {
	Code    string
	Message string
}

func (e *ArkBizError) Error() string { return e.Code + ": " + e.Message }

// arkSubmitResponse is the wire shape of a submit answer: the task id
// and, on refusal, the error object.
type arkSubmitResponse struct {
	ID    string `json:"id"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// ParseArkSubmitResponse reads a submit answer: a task id to keep asking
// about, a refusal to answer the caller with, or a shape this dialect
// cannot read.
func ParseArkSubmitResponse(body []byte) (taskID string, biz *ArkBizError, err error) {
	var resp arkSubmitResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return "", nil, fmt.Errorf("ark submit response is not JSON: %w", jerr)
	}
	if resp.Error != nil && resp.Error.Code != "" {
		return "", &ArkBizError{Code: resp.Error.Code, Message: resp.Error.Message}, nil
	}
	if resp.ID == "" {
		return "", nil, fmt.Errorf("ark submit response carries no task id")
	}
	return resp.ID, nil, nil
}

// ArkTaskObservation is one poll's answer in normalized form, with the
// vendor's statuses already on the gateway's six. UsageMs is the
// vendor's whole-seconds duration figure at millisecond precision, nil
// when the answer carried none; CompletionTokens is the token count the
// token-priced families bill from, nil on answers without a usage block.
type ArkTaskObservation struct {
	Status           string
	VideoURL         string
	UsageSecs        int
	UsageMs          *int64
	CompletionTokens *int64
	ErrorCode        string
	ErrorMessage     string
}

// arkUsage is the usage block of a poll answer: the completion count the
// token-priced families bill from, and the total beside it — mirrored
// for video, where the vendor counts no input tokens, so only the
// completion figure is surfaced on the observation.
type arkUsage struct {
	CompletionTokens any `json:"completion_tokens"`
	TotalTokens      any `json:"total_tokens"`
}

// arkTaskResponse is the wire shape of a poll answer. Duration and the
// usage block are captured raw and read leniently, on their own: an
// unreadable figure — including a literal too large for a float64 — must
// not cost a finished task its completion.
type arkTaskResponse struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Content struct {
		VideoURL string `json:"video_url"`
	} `json:"content"`
	Duration json.RawMessage `json:"duration"`
	Usage    json.RawMessage `json:"usage"`
	Error    *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// mapArkTaskStatus maps the vendor's status word onto the gateway's
// task vocabulary; the wire cannot say cancelled or expired, but this
// vendor can, so they keep their own spellings instead of borrowing the
// error channel.
func mapArkTaskStatus(word string) (status string, err error) {
	switch word {
	case "queued":
		return "pending", nil
	case "running":
		return "processing", nil
	case "succeeded":
		return "completed", nil
	case "failed":
		return "failed", nil
	case "cancelled":
		return "cancelled", nil
	case "expired":
		return "expired", nil
	}
	return "", fmt.Errorf("ark task status %q is outside the documented vocabulary", word)
}

// ParseArkTaskResponse reads a poll answer into the normalized
// observation. No business refusal half: this vendor carries its refusals
// inside the task object itself, and they land in the observation's error
// fields. The usage half is read after the status, on its own, so it can
// never fail the parse.
func ParseArkTaskResponse(body []byte) (ArkTaskObservation, error) {
	var resp arkTaskResponse
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return ArkTaskObservation{}, fmt.Errorf("ark task response is not JSON: %w", jerr)
	}
	status, merr := mapArkTaskStatus(resp.Status)
	if merr != nil {
		return ArkTaskObservation{}, merr
	}
	obs := ArkTaskObservation{Status: status, VideoURL: resp.Content.VideoURL}
	obs.UsageMs = usageMillisecondsRaw(resp.Duration)
	obs.UsageSecs = usageSeconds(obs.UsageMs)
	var usage arkUsage
	if len(resp.Usage) > 0 && json.Unmarshal(resp.Usage, &usage) == nil {
		obs.CompletionTokens = usageTokenCount(usage.CompletionTokens)
	}
	if resp.Error != nil && resp.Error.Code != "" {
		obs.ErrorCode, obs.ErrorMessage = resp.Error.Code, resp.Error.Message
	}
	if status == "failed" && obs.ErrorCode == "" {
		obs.ErrorCode = "upstream_failed"
	}
	return obs, nil
}

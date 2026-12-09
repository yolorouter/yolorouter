package gateway

// The video modality: the caller-facing half of the OpenAI Videos job
// dialect over the wan task dialect. The door parses and judges the
// caller's ask against the API's own vocabulary; here the payload picks
// candidates through per-candidate gates — the dialect and model a base
// speaks, how the mapping bills, whether the request's reference image
// matches what the model generates from, whether the requested
// resolution tier and clip length sit inside the model's documented
// range, and which of the named slots and submit parameters the model's
// own page documents — submits on the kernel's wire, and turns an
// accepted task into a durable row plus the queued job resource the
// caller polls. Settlement is permanently absent from the submit request:
// a video bill is decided when a completed job is observed, not when the
// job is accepted, so FinalizeUsage is nil on this path by design rather
// than by omission.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yolorouter/yolorouter/internal/fact"
	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
)

// ModalityVideo names the video modality. The spelling is the model row's
// output_modalities value, the audit trail's modality column, and nothing
// else — one vocabulary, three readers.
const ModalityVideo ModalityID = "video"

type videoModality struct{}

// NewVideoModality returns the stateless half of the video modality.
func NewVideoModality() Modality { return videoModality{} }

func (videoModality) ID() ModalityID { return ModalityVideo }

// Limits declares nothing beyond the shared budgets: a create call's
// answer is one small JSON job resource, bounded by the kernel's own
// caps, and a modality that repeated them here would be one more place
// for them to drift.
func (videoModality) Limits() TransferLimits { return TransferLimits{} }

func (videoModality) Admit(ctx context.Context, in Ingress) (Payload, *Rejection) {
	req, err := videos.ParseCreateRequest(in.ContentType, in.Body)
	if err != nil {
		message := "invalid request body"
		if strings.HasPrefix(in.ContentType, "multipart/") {
			message = "invalid multipart body"
		}
		return nil, &Rejection{
			Status: http.StatusBadRequest, ErrorType: errTypeInvalidRequest,
			Message: message, FailReason: "parse: " + err.Error(),
			Fault: fact.FaultClient,
		}
	}
	if req.Model == "" {
		return nil, rejectMissingField("model", "empty_model")
	}
	if req.Prompt == "" {
		return nil, rejectMissingField("prompt", "empty_prompt")
	}
	// The dialect's vocabulary is judged here rather than parsed away: a
	// caller who asks for 40 seconds or a size that parses as nothing
	// must learn the vocabulary's edges, not receive a silently
	// different clip. The smart-duration sentinel rides past this gate
	// on purpose — the vocabulary defines the value, and whether a model
	// may be asked for it is the per-model judgment the candidate walk
	// makes.
	if req.Seconds != 0 && !videos.ValidSeconds(req.Seconds) {
		return nil, &Rejection{
			Status: http.StatusBadRequest, ErrorType: errTypeInvalidRequest,
			Message:    "seconds must be -1 or an integer from 1 to 30",
			FailReason: "invalid_seconds",
			Fault:      fact.FaultClient,
		}
	}
	if req.Size != "" && !videos.ValidSize(req.Size) {
		return nil, &Rejection{
			Status: http.StatusBadRequest, ErrorType: errTypeInvalidRequest,
			Message:    "size must be WIDTHxHEIGHT, for example 1280x720",
			FailReason: "invalid_size",
			Fault:      fact.FaultClient,
		}
	}
	// The callback endpoint the task's terminal notification will be
	// signed and POSTed to: judged here, before anything routes — an
	// endpoint no outbound POST can mean is the caller's 400, not a row
	// carrying a URL the notifier would fail on days later. Absent and
	// empty read alike as "no callback", so a multipart field left blank
	// stays the valueless field it looks like.
	if req.CallbackURL != nil && *req.CallbackURL != "" {
		if err := videos.ValidateCallbackURL(*req.CallbackURL); err != nil {
			return nil, &Rejection{
				Status: http.StatusBadRequest, ErrorType: errTypeInvalidRequest,
				Message:    err.Error(),
				FailReason: "invalid_callback_url",
				Fault:      fact.FaultClient,
			}
		}
	}
	// A Files-API id names an upload this gateway has no Files API to
	// hold; pretending to serve it would strand the caller's reference.
	// URL and file attachments are the shapes this gateway can carry.
	if ref := req.InputReference; ref != nil && ref.FileID != "" {
		return nil, &Rejection{
			Status: http.StatusBadRequest, ErrorType: errTypeInvalidRequest,
			Message:    "input_reference.file_id is not supported; provide image_url or attach the reference image",
			FailReason: "input_reference_file_id_unsupported",
			Fault:      fact.FaultClient,
		}
	}
	payload := &videoPayload{body: in.Body, contentType: in.ContentType, apiKeyID: in.APIKeyID, req: req}
	// The budget pre-gate: a create call every enabled candidate would
	// price past the key's ceiling is refused here, before anything is
	// dialled — once a provider task is submitted it renders at the
	// operator's cost whether or not the caller is ever billed. Only a
	// certain refusal answers; every other failure of the precheck
	// (unreadable tables, a transient read error) stays silent because
	// the exact gate in Create still runs.
	if videoTasks != nil {
		if err := videoTasks.PrecheckBudget(ctx, in.APIKeyID, req.Model, payload.effectiveSize(),
			payload.effectiveSeconds(), carriesReference(req.FirstFrame)); err != nil {
			var budget *BudgetExceededError
			if errors.As(err, &budget) {
				return nil, &Rejection{
					Status: http.StatusTooManyRequests, ErrorType: errTypeInsufficientQuota,
					Message: budget.Error(), FailReason: failVideoBudgetExceeded,
					Fault: fact.FaultClient,
				}
			}
			var overflow *PricingOverflowError
			if errors.As(err, &overflow) {
				// Every priced candidate the walk could submit overflows:
				// the certain case, answered at the door before any
				// upstream is touched.
				return nil, &Rejection{
					Status: http.StatusBadRequest, ErrorType: errTypeInvalidRequest,
					Message: overflow.Error(), FailReason: failVideoPricingOverflow,
					Fault: fact.FaultClient,
				}
			}
		}
	}
	return payload, nil
}

// videoPayload is one create call: the caller's bytes as they arrived,
// the parsed request the door and the router read, and — once a candidate
// is chosen — the submit that candidate is owed, memoized by Supports and
// read back by PrepareUpstream exactly as the call-order contract allows.
type videoPayload struct {
	body        []byte
	contentType string
	apiKeyID    uint
	req         *videos.CreateRequest
	// cand is the candidate Supports approved; submitErr is what
	// PrepareUpstream would fail with. Set by Supports, consumed by
	// PrepareUpstream.
	cand      *Candidate
	submitErr error
}

func (p *videoPayload) Routing() RoutingIntent {
	return RoutingIntent{Model: p.req.Model}
}

// EstimateCost cannot be known at submit time in the token-priced view
// the kernel asks about — a video bill is settled when completion is
// observed, from the observed seconds or the reported token count times
// the candidate's tier price. The estimate the budget gate needs is
// computed from the request's own seconds and the candidate's tier table
// on the task path, not from this view.
func (p *videoPayload) EstimateCost(PricingView) CostEstimate { return CostEstimate{} }

// failVideoBudgetExceeded is the fail reason both budget refusals of this
// modality carry — the door's certain precheck and Create's exact gate —
// so analytics keeps one spelling however a caller hit the ceiling.
const failVideoBudgetExceeded = "video_budget_exceeded"

// failVideoPricingOverflow is the fail reason both overflow refusals of
// this modality carry — the door's certain precheck and Create's exact
// gate — the ask whose reservation cannot be held by the money column,
// answered before the upstream sees it.
const failVideoPricingOverflow = "video_pricing_overflow"

// pricingOverflowUnsupported is the per-candidate gate refusal: this
// mapping's price at the ask's tier overflows the money column, so the
// candidate is skipped and the walk moves on.
const pricingOverflowUnsupported = "the mapping's price at this request's resolution overflows the representable range"

// videoTierPrice reads one candidate's sell price at the resolution tier
// the request's size folds to — the same fold the range gates and the
// budget precheck read, and the same table the task domain's snapshot
// pricing reads. priced=false covers a size that folds to no tier and a
// table with no rung for it: such a candidate prices nothing here and
// stays counted, never reinterpreted as free or as overflowing.
func videoTierPrice(cand Candidate, size string) (tier string, price float64, priced bool) {
	resolution, ok := videos.TierForSize(size)
	if !ok {
		return "", 0, false
	}
	tiers := ParseVideoPricingTiers(cand.VideoPricingTiers)
	price, ok = tiers.ResolveSellPrice(resolution)
	if !ok || price < 0 || math.IsNaN(price) {
		return resolution, 0, false
	}
	return resolution, price, true
}

// failNoRouteSupportsRequest is the fail reason and error code of the
// exhausted-chain answer when every candidate was refused by this
// modality's gates: a stable code the request log, the caller's error body,
// and the console's reason mapping all spell the same way.
const failNoRouteSupportsRequest = "no_route_supports_request"

const (
	// openAIVideoUnsupported is the verdict for a candidate on a base
	// neither task dialect speaks: proxying an OpenAI-shaped video
	// upstream is not a thing this build does.
	openAIVideoUnsupported = "video tasks are served through the dashscope, ark, kling, and minimax native dialects in this build"
	// wanFamilyUnsupported is the verdict for a DashScope candidate whose
	// provider model is not a wan video family the dialect can encode.
	wanFamilyUnsupported = "model not in a wan video family the dashscope dialect encodes"
	// klingModelUnsupported is the verdict for a Kling candidate whose
	// provider model is not on the new-design endpoint list: the model
	// name rides in the submit path, so a name without an endpoint would
	// dial a route that does not exist.
	klingModelUnsupported = "model not on the kling new-design endpoint list this dialect encodes"
	// minimaxModelUnsupported is the verdict for a MiniMax candidate whose
	// provider model is outside the V2 endpoints' body enum — the upstream
	// would refuse the name, so the gate keeps that answer local.
	minimaxModelUnsupported = "model not on the minimax v2 endpoint enum this dialect encodes"
	// billingModeUnsupported is the billing gate's verdict: a candidate
	// whose mapping prices some other quantity would settle this request on
	// numbers that mean something else, so it is skipped rather than
	// submitted and mispriced.
	billingModeUnsupported = "candidate bills %s; a video model's candidate must bill per second or per million tokens of video"
)

// isArkBase is videos.IsArkBase, overridable in tests for the same
// reason isDashScopeBase is: a local httptest server never carries the
// real hostname, and the branch needs exercising against a live stub.
var isArkBase = videos.IsArkBase

// isKlingBase is videos.IsKlingBase, overridable in tests for the same
// reason isArkBase is. One package, one spelling: both the video and the
// images modality's kling branches route on this detector.
var isKlingBase = videos.IsKlingBase

// isMiniMaxBase is videos.IsMiniMaxBase, overridable in tests for the same
// reason isArkBase is.
var isMiniMaxBase = videos.IsMiniMaxBase

// ReplaceArkBaseDetectorForTest swaps the Ark base detector and returns
// the restore that puts the production one back. The var above is the
// seam this package's own tests already use; it is exported for the
// CROSS-package end-to-end tests (the console Playground's, which drive
// the whole relay from the router package) because they face the same
// wall those in-package tests do: a local httptest upstream never
// carries the real hostname, so the vendor branch cannot be exercised
// against a live stub without pointing the detector at the stub's URL.
// Only the Ark detector is exposed — the ark branch has no model-name
// gate, so one override opens the whole submit-then-poll dialect to a
// stub without touching any other modality's routing. Production callers
// never touch it; tests must defer the restore.
func ReplaceArkBaseDetectorForTest(detector func(string) bool) (restore func()) {
	prev := isArkBase
	isArkBase = detector
	return func() { isArkBase = prev }
}

// videoRefusal is the verdict shape every gate refusal of this modality
// returns: not OK, carrying the reason the attempt record quotes, and
// marked as the modality's own judgment — the mark is what lets the
// exhausted-chain terminal answer a fully refused walk with the
// request-shaped 400 instead of the upstream-failure 502.
func videoRefusal(reason string) CandidateVerdict {
	return CandidateVerdict{OK: false, Reason: reason, LocalRefusal: true}
}

// carriesReference answers whether the parsed request actually carries a
// reference image a submit would hold: a reference that arrived
// present-but-empty is the text generation it is on every dialect's wire,
// so the reference gate judges content, not the key's presence. The read
// is the canonical first-frame slot — the parser rewrites the
// input_reference alias into it, so both spellings answer alike — and
// the same content predicate the slot census counts with, so the range
// gate and the slot gates can never disagree about whether a frame rode
// in. (A file_id reference never reaches here — the door refuses it
// first.)
func carriesReference(ref *videos.FrameRef) bool {
	if ref == nil {
		return false
	}
	return ref.ImageURL != "" || (ref.File != nil && len(ref.File.Data) > 0)
}

// Supports judges one candidate against the request, gate by gate, and
// stops at the first gate the candidate fails — its reason is the one the
// attempt record keeps, and the last one a fully refused walk answers
// with. The gates order from "is this even a candidate of ours" to the
// finest capability facts, so a refusal names the outermost problem first.
//
// The range gates (reference, tier, seconds) judge only a model the
// capability tables list: a name no row covers — an inference endpoint
// id, an older family — passes the range unjudged for the upstream to
// answer, exactly as it always has. The slot and parameter gates run for
// every candidate regardless: the rows that declare the vocabulary judge
// it, and the rows that do not declare it refuse the shapes this
// vocabulary added, because no construction layer assembles them for an
// undeclared row.
func (p *videoPayload) Supports(cand Candidate) CandidateVerdict {
	// Gate 1 — dialect and model: the request must be submittable in a task
	// dialect this build speaks, to a model that dialect can encode.
	var capability videos.ModelCapability
	listed := false
	switch {
	case isArkBase(cand.BaseURL):
		// One uniform endpoint family serves every Ark video model, and
		// the model field also accepts inference endpoint ids — a name
		// gate would refuse spellings the endpoint answers to, so the
		// probe judges the mapping instead.
		capability, listed = videos.ArkModelCapability(cand.ProviderModelName)
	case isDashScopeBase(cand.BaseURL):
		if videos.DashScopeModelFamily(cand.ProviderModelName) == videos.DashScopeFamilyNone {
			return videoRefusal(wanFamilyUnsupported)
		}
		capability, listed = videos.DashScopeModelCapability(cand.ProviderModelName)
	case isKlingBase(cand.BaseURL):
		if !videos.KlingModelSupported(cand.ProviderModelName) {
			return videoRefusal(klingModelUnsupported)
		}
		capability, listed = videos.KlingModelCapability(cand.ProviderModelName)
	case isMiniMaxBase(cand.BaseURL):
		if !videos.MiniMaxModelSupported(cand.ProviderModelName) {
			return videoRefusal(minimaxModelUnsupported)
		}
		capability, listed = videos.MiniMaxModelCapability(cand.ProviderModelName)
	default:
		return videoRefusal(openAIVideoUnsupported)
	}
	// Gate 2 — billing mode: the mapping row's stored spelling is
	// normalized here, at the point the verdict is worded, so an unset mode
	// reads as the token billing it would settle with. A token-priced (or
	// otherwise mispriced) mapping would settle this request on numbers
	// that mean something else — skipped, never reinterpreted.
	switch mode := NormalizeBillingMode(cand.BillingMode); mode {
	case BillingModeVideo, BillingModeVideoToken:
	default:
		return videoRefusal(fmt.Sprintf(billingModeUnsupported, mode))
	}
	// Gate 3 — the smart-duration sentinel, judged for every candidate,
	// listed or not: a name no table lists has no document to lean on,
	// and a listed row that does not document the sentinel refuses the
	// ask with the sentinel's own verdict. The door let the value through
	// because the vocabulary defines it; the walk is where the per-model
	// judgment lives.
	if p.effectiveSeconds() == videos.SmartSeconds && !capability.SupportsSmartDuration() {
		return videoRefusal(videos.SmartDurationRefusal(cand.ProviderModelName))
	}
	// Gates 4 to 6 — reference image, resolution tier, clip length — read
	// the model's documented range through the one judge the task domain's
	// budget precheck reads too: the range-gate span of the two answers is
	// a single judgment, so a candidate this walk refuses for its range is
	// never a price the precheck counts. The gates before these are this
	// walk's alone. The size folds onto the shared tier spelling (the door
	// validated the size, and the dialect default parses, so the fold
	// always answers).
	if listed {
		tier, _ := videos.TierForSize(p.effectiveSize())
		if reason, ok := capability.RangeRefusal(cand.ProviderModelName, tier,
			p.effectiveSeconds(), carriesReference(p.req.FirstFrame)); !ok {
			return videoRefusal(reason)
		}
	}
	// Gate 7 — the named slots, judged for every candidate: a declared row
	// judges its counts and its frame-versus-reference exclusivity; an
	// undeclared row refuses the slots this vocabulary added, which no
	// construction layer assembles for it — carrying one would drop it
	// silently on the way upstream.
	if reason, ok := capability.SlotRefusal(cand.ProviderModelName, p.req); !ok {
		return videoRefusal(reason)
	}
	// Gate 7's ark face — the reference clips' input form: this vendor's
	// clip input names a public URL or its platform's own asset ids and
	// no Base64 form, so a clip that arrived as an upload or a data URI
	// is refused here, per candidate, instead of being re-encoded into a
	// shape the upstream refuses only after the task id came back.
	if isArkBase(cand.BaseURL) {
		if reason, ok := videos.ArkReferenceVideoRefusal(cand.ProviderModelName, p.req.ReferenceVideos); !ok {
			return videoRefusal(reason)
		}
	}
	// Gate 7's kling face — HDR's tier: this vendor's own page bounds the
	// dynamic-range knob to its two large tiers, so a 720p ask carrying
	// HDR is refused here, per candidate, in the official bound's own
	// words instead of being dialled into an upstream refusal. The rows
	// whose pages document no HDR knob answer at the parameter gate.
	if isKlingBase(cand.BaseURL) {
		tier, _ := videos.TierForSize(p.effectiveSize())
		if reason, ok := videos.KlingHDRRefusal(cand.ProviderModelName, tier, p.req.HDR); !ok {
			return videoRefusal(reason)
		}
	}
	// Gate 8 — the submit parameters: a declared row judges its set, and
	// an undeclared row refuses a non-default knob of the new vocabulary
	// with the slot refusal's own sentence — no capability range is
	// registered to carry it, and no construction layer assembles it. A
	// default-equal value, and a request carrying none of the new
	// vocabulary, ride exactly as they always have.
	if reason, ok := capability.ParamRefusal(cand.ProviderModelName, p.req); !ok {
		return videoRefusal(reason)
	}
	// Gate 9 — representable reservation: the candidate's own price at the
	// resolution tier this request folds to, over the seconds the
	// reservation prices — the ask, or the routed row's longest documented
	// clip when the ask is the smart-duration sentinel — must fit the
	// money column. A candidate it cannot hold is skipped before the
	// upstream sees the submit — the walk moves on to whatever healthy
	// alternative the mapping has, and the chain's terminal answer (the
	// door's certain precheck, or this walk's own exhausted 400) is where
	// the caller hears the overflow. An unpriced candidate prices nothing
	// here and stays counted, the same lean the budget precheck takes.
	if tier, price, priced := videoTierPrice(cand, p.effectiveSize()); priced {
		if _, fits := rows.ReserveMicros(NormalizeBillingMode(cand.BillingMode), tier, price,
			capability.ReserveSeconds(p.effectiveSeconds())); !fits {
			return videoRefusal(pricingOverflowUnsupported)
		}
	}
	// Memoize the winner so PrepareUpstream builds the same submit this
	// verdict approved — the coupling the call-order contract sanctions.
	p.cand = &cand
	return CandidateVerdict{OK: true}
}

// attachReference carries the caller's first frame onto a submit
// request's reference slots, whichever vendor's struct they live in —
// the one block both dialect branches spelled verbatim. The read is the
// canonical first-frame slot the parser rewrites the input_reference
// alias into.
func attachReference(refURL *string, refData *[]byte, refContentType *string, ref *videos.FrameRef) {
	if ref == nil {
		return
	}
	*refURL = ref.ImageURL
	if ref.File != nil {
		*refData = ref.File.Data
		*refContentType = ref.File.ContentType
	}
}

// effectiveSize / effectiveSeconds apply the dialect defaults the door
// deliberately left unapplied: an omitted field means the API's own
// default, and the snapshot the task row keeps is what the caller
// effectively asked for.
func (p *videoPayload) effectiveSize() string {
	if p.req.Size != "" {
		return p.req.Size
	}
	return videos.DefaultSize
}

func (p *videoPayload) effectiveSeconds() int {
	if p.req.Seconds != 0 {
		return p.req.Seconds
	}
	return videos.DefaultSeconds
}

// callbackURL reads the endpoint the submit named for its terminal
// notification — nil and empty reading alike as "no callback", the same
// reading the door's validation judges.
func (p *videoPayload) callbackURL() string {
	if p.req.CallbackURL == nil {
		return ""
	}
	return *p.req.CallbackURL
}

func (p *videoPayload) PrepareUpstream(cand Candidate) (*UpstreamCall, error) {
	// Supports memoized its verdict; a PrepareUpstream for a different
	// candidate would mean the kernel picked one nobody approved.
	memo := p.cand
	if memo == nil || memo.ProviderModelName != cand.ProviderModelName || memo.BaseURL != cand.BaseURL {
		p.submitErr = fmt.Errorf("video payload prepared for a candidate Supports did not approve")
		return nil, p.submitErr
	}
	var body []byte
	var call UpstreamCall
	call.OriginRelative = true
	call.ContentType = "application/json"
	switch {
	case isArkBase(cand.BaseURL):
		resolution, ratio, ok := videos.MapArkSize(cand.ProviderModelName, p.effectiveSize())
		if !ok {
			// A size this model cannot submit: a tier its capability row
			// lacks, or a spelling that parses as no size at all. The
			// candidate is skipped and the chain walks on.
			p.submitErr = fmt.Errorf("size %q has no ark mapping for model %q", p.effectiveSize(), cand.ProviderModelName)
			return nil, p.submitErr
		}
		submit := videos.ArkSubmitRequest{
			Model: cand.ProviderModelName, Prompt: p.req.Prompt,
			Resolution: resolution, Ratio: ratio, Duration: p.effectiveSeconds(),
		}
		attachReference(&submit.RefURL, &submit.RefData, &submit.RefContentType, p.req.FirstFrame)
		// The named slots and parameters ride whole; the dialect assembles
		// the row's own wire shapes and leaves what the row does not carry
		// out — the gates refused unsupported asks before this candidate
		// could be picked.
		submit.LastFrame = p.req.LastFrame
		submit.ReferenceImages = p.req.ReferenceImages
		submit.ReferenceVideos = p.req.ReferenceVideos
		submit.ReferenceAudios = p.req.ReferenceAudios
		submit.Watermark = p.req.Watermark
		submit.GenerateAudio = p.req.GenerateAudio
		encoded, err := videos.EncodeArkSubmit(submit)
		if err != nil {
			p.submitErr = err
			return nil, err
		}
		body = encoded
		call.Path = videos.ArkSubmitPath
	case isKlingBase(cand.BaseURL):
		resolution, ratio, ok := videos.MapKlingSize(cand.ProviderModelName, p.effectiveSize())
		if !ok {
			// A size this model cannot submit: a tier its capability row
			// lacks, or a spelling that parses as no size at all. The
			// candidate is skipped and the chain walks on.
			p.submitErr = fmt.Errorf("size %q has no kling mapping for model %q", p.effectiveSize(), cand.ProviderModelName)
			return nil, p.submitErr
		}
		submit := videos.KlingSubmitRequest{
			Model: cand.ProviderModelName, Prompt: p.req.Prompt,
			Resolution: resolution, Ratio: ratio, Duration: p.effectiveSeconds(),
		}
		// Two slots, not attachReference's three: the kling dialect has no
		// content-type slot — its bare-base64 payload carries none.
		if ref := p.req.FirstFrame; ref != nil {
			submit.RefURL = ref.ImageURL
			if ref.File != nil {
				submit.RefData = ref.File.Data
			}
		}
		// The named frame slots and the two knobs ride whole; the dialect
		// assembles the row's own wire shapes and leaves what the row does
		// not carry out — the gates refused unsupported asks before this
		// candidate could be picked.
		submit.LastFrame = p.req.LastFrame
		submit.MiddleFrames = p.req.MiddleFrames
		submit.Watermark = p.req.Watermark
		submit.HDR = p.req.HDR
		encoded, err := videos.EncodeKlingSubmit(submit)
		if err != nil {
			p.submitErr = err
			return nil, err
		}
		body = encoded
		// The endpoint family follows the frames' content, judged by the
		// same helper the encoder's body shape answers from — a submit
		// whose frames all arrived present-but-empty is the text
		// generation it is, on both sides of the wire.
		call.Path = videos.KlingSubmitPath(cand.ProviderModelName, videos.KlingSubmitReferenced(submit))
	case isMiniMaxBase(cand.BaseURL):
		// The model rides in the body, so the size map needs it too: the
		// vendor's resolution words are its own spellings, and a tier the
		// model's row lacks — H3-Max's large tier — maps to nothing.
		resolution, ratio, ok := videos.MapMiniMaxSize(cand.ProviderModelName, p.effectiveSize())
		if !ok {
			// A size this model cannot submit: a tier its capability row
			// lacks, or a spelling that parses as no size at all. The
			// candidate is skipped and the chain walks on.
			p.submitErr = fmt.Errorf("size %q has no minimax mapping for model %q", p.effectiveSize(), cand.ProviderModelName)
			return nil, p.submitErr
		}
		submit := videos.MiniMaxSubmitRequest{
			Model: cand.ProviderModelName, Prompt: p.req.Prompt,
			Resolution: resolution, Ratio: ratio, Duration: p.effectiveSeconds(),
		}
		// All three slots: the dialect's data-URI spelling carries the
		// content type inline, uploads keep theirs. The named slots and
		// the two knobs ride whole; the dialect assembles the row's own
		// wire shapes and leaves what the row does not carry out — the
		// gates refused unsupported asks before this candidate could be
		// picked.
		attachReference(&submit.RefURL, &submit.RefData, &submit.RefContentType, p.req.FirstFrame)
		submit.LastFrame = p.req.LastFrame
		submit.ReferenceImages = p.req.ReferenceImages
		submit.ReferenceVideos = p.req.ReferenceVideos
		submit.ReferenceAudios = p.req.ReferenceAudios
		submit.Watermark = p.req.Watermark
		submit.GenerateAudio = p.req.GenerateAudio
		encoded, err := videos.EncodeMiniMaxSubmit(submit)
		if err != nil {
			p.submitErr = err
			return nil, err
		}
		body = encoded
		call.Path = videos.MiniMaxSubmitPath
	default:
		resolution, ratio, ok := videos.MapDashScopeSize(cand.ProviderModelName, p.effectiveSize())
		if !ok {
			// A size this model cannot submit: a tier its capability row
			// lacks, or a spelling that parses as no size at all. The
			// candidate is skipped and the chain walks on.
			p.submitErr = fmt.Errorf("size %q has no dashscope mapping for model %q", p.effectiveSize(), cand.ProviderModelName)
			return nil, p.submitErr
		}
		submit := videos.DashScopeSubmitRequest{
			Model: cand.ProviderModelName, Prompt: p.req.Prompt,
			Resolution: resolution, Ratio: ratio, Duration: p.effectiveSeconds(),
		}
		attachReference(&submit.RefURL, &submit.RefData, &submit.RefContentType, p.req.FirstFrame)
		// The named slots and parameters ride whole; the dialect assembles
		// the row's own wire shapes and leaves what the row does not carry
		// out — the gates refused unsupported asks before this candidate
		// could be picked.
		submit.LastFrame = p.req.LastFrame
		submit.ReferenceImages = p.req.ReferenceImages
		submit.ReferenceVideos = p.req.ReferenceVideos
		submit.ReferenceAudios = p.req.ReferenceAudios
		submit.Watermark = p.req.Watermark
		submit.GenerateAudio = p.req.GenerateAudio
		submit.Seed = p.req.Seed
		submit.NegativePrompt = p.req.NegativePrompt
		encoded, err := videos.EncodeDashScopeSubmit(submit)
		if err != nil {
			p.submitErr = err
			return nil, err
		}
		body = encoded
		call.Path = videos.DashScopeSubmitPath
		call.Headers = map[string]string{videos.DashScopeAsyncHeader: "enable"}
	}
	call.Body = body
	return &call, nil
}

// videoTaskStore is the slice of the videotask service a delivery needs;
// a narrow seam so the modality stays testable without a whole service.
type videoTaskStore interface {
	Create(ctx context.Context, task *VideoTask, now time.Time) error
	// PrecheckBudget is the create call's budget gate asked before any
	// upstream submit: a certain refusal (every candidate routing could
	// submit prices past the key's ceiling) is answered here so no provider
	// task renders that the caller would never be billed for. Its verdict
	// is advisory — the exact gate still runs in Create, where the routed
	// candidate's own price decides.
	PrecheckBudget(ctx context.Context, apiKeyID uint, modelName, size string, seconds int, hasReference bool) error
}

// videoTasks is the delivery-side task store, wired by NewService and
// overridable in tests. Nil in a bare assembly (no service built) — a
// delivery that cannot persist a task answers nothing, because a job id
// the caller could never poll again is worse than an error.
var videoTasks videoTaskStore

func (p *videoPayload) Deliver(tools DeliveryTools, resp *http.Response) fact.Delivery {
	if p.submitErr != nil {
		return fact.HandedOn(fact.FaultGateway, "video_prepare: "+p.submitErr.Error(), p.submitErr)
	}
	if p.cand == nil {
		return fact.HandedOn(fact.FaultGateway, "video delivery without an approved candidate", nil)
	}
	defer func() { _ = resp.Body.Close() }()
	// One byte past the budget, so an oversized body is refused rather
	// than silently truncated into something that parses; the budget is
	// the kernel's, not a number this modality invents.
	body, err := io.ReadAll(io.LimitReader(resp.Body, tools.Limits.MaxResponseBytes+1))
	if err != nil {
		if tools.Client.CallerGone() {
			return fact.Undelivered(499, fact.VerdictSettled, fact.FaultClient, "client_disconnected", err)
		}
		return fact.HandedOn(fact.FaultUpstream, "read_body: "+err.Error(), err)
	}
	if int64(len(body)) > tools.Limits.MaxResponseBytes {
		return fact.HandedOn(fact.FaultUpstream, "response_too_large", nil)
	}

	taskID, bizErr, perr := parseVideoSubmitResponse(p.cand.BaseURL, body)
	if perr != nil {
		return fact.HandedOn(fact.FaultUpstream, "video_submit_decode: "+perr.Error(), perr)
	}
	if bizErr != nil {
		// A business refusal inside a 200: the request itself was refused,
		// so it is answered, not failed over — any other candidate of the
		// same dialect would refuse the same body.
		return p.deliverNativeRefusal(tools, body, bizErr)
	}

	if videoTasks == nil {
		return fact.HandedOn(fact.FaultGateway, "video task store is not wired", nil)
	}
	task := &VideoTask{
		APIKeyID: p.apiKeyID,
		ModelID:  p.cand.ModelID, ModelName: p.req.Model,
		CandidateID: p.cand.CandidateID, ProviderID: p.cand.ProviderID,
		ProviderModelName:  p.cand.ProviderModelName,
		ProviderTaskID:     taskID,
		DestinationVersion: p.cand.DestinationVersion,
		RequestID:          tools.RequestID,
		RequestSnapshot:    p.SanitizeForLog(BodyClientRequest, p.contentType, p.body),
		Size:               p.effectiveSize(), Seconds: p.effectiveSeconds(),
		// The endpoint this task's terminal notification goes to — the
		// door validated it, so whatever non-empty value survived is the
		// URL the row stores verbatim. An extension submit (its own
		// route, its own ask) never passes through here, so an extension
		// row carries no callback endpoint and none is inherited.
		CallbackURL: p.callbackURL(),
	}
	// The row outlives this delivery: the upstream accepted the task, so
	// the create must land even if the caller hangs up mid-response —
	// caller-lifetime contexts are exactly the wrong scope for it.
	if err := videoTasks.Create(context.Background(), task, time.Now().UTC()); err != nil {
		var budget *BudgetExceededError
		if errors.As(err, &budget) {
			// The caller's own ceiling, not any candidate's health:
			// answered 429 and settled here so the attempt loop does not
			// walk every other candidate into the same wall.
			body, _ := json.Marshal(map[string]any{"error": map[string]string{
				"message": budget.Error(), "type": errTypeInsufficientQuota,
			}})
			if failed := writeVideoJSON(tools, http.StatusTooManyRequests, body); failed != nil {
				return *failed
			}
			return fact.Rejected(http.StatusTooManyRequests, fact.FaultClient, failVideoBudgetExceeded, budget)
		}
		var overflow *PricingOverflowError
		if errors.As(err, &overflow) {
			// The reservation cannot be held by the money column. The
			// walk's gate skips overflowing candidates before anything is
			// submitted, so this fires only when the door stayed silent —
			// an unpriced sibling kept it unsure — and the overflow was
			// caught here after the submit; the render is orphaned to the
			// vendor's own expiry, and the caller hears the price problem
			// either way.
			body, _ := json.Marshal(map[string]any{"error": map[string]string{
				"message": overflow.Error(), "type": errTypeInvalidRequest,
			}})
			if failed := writeVideoJSON(tools, http.StatusBadRequest, body); failed != nil {
				return *failed
			}
			return fact.Rejected(http.StatusBadRequest, fact.FaultClient, failVideoPricingOverflow, overflow)
		}
		return fact.HandedOn(fact.FaultGateway, "persist video task: "+err.Error(), err)
	}

	tools.Capture.Upstream(body)
	rendered, _ := json.Marshal(videos.NewResource(task.ID, p.req.Model, p.req.Prompt, task.Size, task.Seconds, task.CreatedAt.Unix()))
	if failed := writeVideoJSON(tools, http.StatusOK, rendered); failed != nil {
		return *failed
	}
	return fact.Succeeded(http.StatusOK)
}

// parseVideoSubmitResponse reads a submit answer in the dialect the
// approved candidate speaks — one branch per vendor, one normalized
// answer out.
func parseVideoSubmitResponse(baseURL string, body []byte) (string, *videos.Refusal, error) {
	if isArkBase(baseURL) {
		id, biz, err := videos.ParseArkSubmitResponse(body)
		if biz != nil {
			return id, &videos.Refusal{Code: biz.Code, Message: biz.Message}, nil
		}
		return id, nil, err
	}
	if isKlingBase(baseURL) {
		id, biz, err := videos.ParseKlingSubmitResponse(body)
		return id, klingRefusal(biz), err
	}
	if isMiniMaxBase(baseURL) {
		// No refusal arm: this vendor carries refusals as real HTTP
		// statuses, which never reach a 200-answer parser — the kernel's
		// own classification answers those before a delivery runs.
		id, err := videos.ParseMiniMaxSubmitResponse(body)
		return id, nil, err
	}
	id, biz, err := videos.ParseDashScopeSubmitResponse(body)
	if biz != nil {
		return id, &videos.Refusal{Code: biz.Code, Message: biz.Message}, nil
	}
	return id, nil, err
}

// deliverNativeRefusal answers a business refusal with the dialect's own
// error rendered into the videos error shape, served as 422: the caller's
// request was rejected, not the provider's. Delivered rather than failed
// over — settling with no task bills nothing, and the status the caller
// sees is the refusal's, not a gateway 5xx that reads like an outage.
func (p *videoPayload) deliverNativeRefusal(tools DeliveryTools, upstreamBody []byte, bizErr *videos.Refusal) fact.Delivery {
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"code": bizErr.Code, "message": bizErr.Message}})
	tools.Capture.Upstream(upstreamBody)
	if failed := writeVideoJSON(tools, http.StatusUnprocessableEntity, body); failed != nil {
		return *failed
	}
	return fact.Rejected(http.StatusUnprocessableEntity, fact.FaultClient, "video_business_error", errors.New(bizErr.Code+": "+bizErr.Message))
}

// writeVideoJSON hands the video answers' handshake to the gateway-wide
// commitJSONAnswer — kept as a thin alias so the video call sites keep
// their modality-local spelling.
func writeVideoJSON(tools DeliveryTools, status int, body []byte) *fact.Delivery {
	return commitJSONAnswer(tools, status, body)
}

// NormalizeUpstreamError is not on the video path: the kernel's own
// classification shapes upstream failures before a delivery ever runs.
func (p *videoPayload) NormalizeUpstreamError(status int, _ []byte, _ string) ErrorEnvelope {
	return ErrorEnvelope{Status: status, ErrorType: errTypeUpstream, Message: "upstream error"}
}

// FinalizeUsage is nil on the submit path by design: nothing about a
// create call is billable at the moment it returns. The bill is decided
// when a completed job is first observed, on the task path.
func (p *videoPayload) FinalizeUsage(fact.Delivery) *fact.UsageReported { return nil }

func (p *videoPayload) LogPolicy() LogPolicy {
	return LogPolicy{Store: map[BodyKind]BodyStorage{
		BodyClientRequest:    BodyStoredRendered,
		BodyUpstreamRequest:  BodyStoredRendered,
		BodyUpstreamResponse: BodyStoredRendered,
		BodyClientResponse:   BodyStoredRendered,
	}}
}

func (p *videoPayload) SanitizeForLog(k BodyKind, contentType string, body []byte) string {
	if k == BodyClientResponse {
		// The submit answer is a job resource this gateway rendered —
		// URLs and statuses, no pixels.
		return string(body)
	}
	if strings.HasPrefix(contentType, "multipart/") {
		return videos.RenderBodyForLog(contentType, body)
	}
	if utf8.Valid(body) {
		return videos.RedactRequestBody(body)
	}
	return "[BINARY:" + strconv.Itoa(len(body)) + " bytes]"
}

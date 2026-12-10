package videos

// The capability tables: what each documented model can generate, as the
// vendors' own pages state it — the resolution tiers it produces (with
// the wire word each tier submits under), the clip seconds it accepts,
// the aspect vocabulary its text-to-video form spells, whether a submit
// must, must not, or may carry a reference image, and — for the rows
// whose dialect vertical has carried the slot-and-parameter vocabulary —
// how much of each named slot one submit may take and which named knobs
// it accepts. Each dialect file owns its vendors' rows; the matcher they
// share walks a table in order and answers the first row whose prefix
// the model name carries. A name no row lists — an inference endpoint
// id, an older family — is answered as unlisted: no capability is
// invented for a model whose page was never read, and such a name passes
// through for the upstream to judge.

import (
	"fmt"
	"strings"
)

// ReferencePolicy is a model's documented stance on reference images.
type ReferencePolicy int

const (
	// ReferenceOptional: the model generates with or without one.
	ReferenceOptional ReferencePolicy = iota
	// ReferenceRequired: the model generates from a first frame only —
	// a submit without one has nothing for it to render.
	ReferenceRequired
	// ReferenceForbidden: the model generates from text only — the
	// request shape has no slot a reference could ride in.
	ReferenceForbidden
)

// SlotRange is one model's documented slot range: the most items of each
// named slot one submit may carry, exactly as the vendor's page states
// them. Every count is a hard cap — zero names a slot the model's request
// shape has no row for.
type SlotRange struct {
	FirstFrame      int
	LastFrame       int
	MiddleFrames    int
	ReferenceImages int
	ReferenceVideos int
	ReferenceAudios int
	// FramesExcludeReferences is the exclusivity some families document:
	// a submit naming a first or last frame may not also name reference
	// media, and the reverse — the two input kinds cannot mix in one
	// request. False covers families whose pages document frame and
	// reference inputs composing (a driving audio beside an
	// image-to-video model's frames, for one).
	FramesExcludeReferences bool
	// ReferenceAudiosNeedVisual is the audio-alone restriction one
	// family's page documents: reference audios ride only beside at
	// least one reference image or reference clip, so a submit whose
	// audio slots carry content while both visual reference slots stay
	// empty is refused locally, the vendor's own sentence answering for
	// it. False covers families whose pages allow the audios alone (the
	// series that accepts an audio-only submit outright).
	ReferenceAudiosNeedVisual bool
	// KeyframesTotal is the combined frame-picture cap one family's page
	// documents: the first frame, the ordered middle frames, and the
	// last frame are pictures in one request, and the page caps the
	// pictures rather than each kind, so a submit whose frames pass
	// every per-kind cap but together pass the picture cap is refused
	// locally with the combined count's own sentence. Zero covers
	// families whose pages cap each kind separately or name no frames.
	KeyframesTotal int
}

// ParamSet is the set of submit parameters a model's page documents — one
// flag per named knob, so an undeclared knob is a refusal the row's page
// never had to spell out. The flags say the knob exists for the row, not
// what it defaults to: the dialects' own encoders keep their standing
// defaults.
type ParamSet struct {
	Watermark      bool
	GenerateAudio  bool
	Seed           bool
	NegativePrompt bool
	HDR            bool
	SmartDuration  bool
}

// ExtendRange is the source-clip bounds a model's page documents for its
// extension channel: how long the finished film an extension continues
// may be. A zero on either side means the page states no bound there —
// most pages state none at all, and the type's zero value is exactly the
// "no documented bound" shape. The output length an extension submits is
// not bounded here: the rows' own clip range (MinSeconds/MaxSeconds)
// already carries it, and the duration judgment caps against that.
type ExtendRange struct {
	MinSourceSeconds int
	MaxSourceSeconds int
}

// The slot words the verdicts name: the API's own field names, quoted
// verbatim so a refusal names the field the caller sent.
const (
	slotFirstFrame      = "first_frame"
	slotLastFrame       = "last_frame"
	slotMiddleFrames    = "middle_frames"
	slotReferenceImages = "reference_images"
	slotReferenceVideos = "reference_videos"
	slotReferenceAudios = "reference_audios"
)

// ModelCapability is one model's documented generation range. The
// resolution words key on the gateway's tier spelling and value at the
// wire word; a tier the map lacks is a tier the model does not produce.
type ModelCapability struct {
	ResolutionWords map[string]string
	MinSeconds      int
	MaxSeconds      int
	// Aspects is the text-to-video aspect vocabulary; nil when the model
	// takes no aspect parameter at all.
	Aspects aspectSet
	// References is when a submit must carry a reference image.
	References ReferencePolicy
	// Slots and Params carry the two dimensions the slot-and-parameter
	// vocabulary judges: how much of each named slot one submit may
	// carry, and which named knobs the row accepts. A nil (the zero for
	// rows whose dialect vertical has not carried the vocabulary yet)
	// leaves the row to the older range gates alone — its slots and
	// parameters are not judged, and the dialect construction layer
	// assembles none of the new shapes for it, exactly as before this
	// vocabulary existed.
	Slots  *SlotRange
	Params *ParamSet
	// Extend is the row's documented extension channel, with the page's
	// own bounds on the source clip an extension continues from. Nil
	// means the page documents no extension at all: a job on the row
	// cannot be extended, and the extension door refuses the ask before
	// any upstream sees it.
	Extend *ExtendRange
}

// SupportsSeconds reports whether a seconds ask sits inside the
// documented range.
func (c ModelCapability) SupportsSeconds(seconds int) bool {
	return seconds >= c.MinSeconds && seconds <= c.MaxSeconds
}

// ResolutionWord is the wire word a tier submits under on this model,
// ok=false for a tier the model does not produce.
func (c ModelCapability) ResolutionWord(tier string) (string, bool) {
	word, ok := c.ResolutionWords[tier]
	return word, ok
}

// The range gates' verdicts, worded once here: every caller that judges a
// request against a documented range — the gateway's per-candidate walk
// and the task domain's budget precheck alike — quotes the same sentence,
// so the two answers cannot drift apart. Each names the model and the one
// fact it cannot serve.
const (
	// referenceRequiredAbsent is a first-frame model's verdict for a
	// request without one: a submit with nothing for it to render.
	referenceRequiredAbsent = "%s generates video from a first frame image; the request carries none"
	// referenceForbiddenPresent is a text-only model's verdict for a
	// request that carries one: its request shape has no slot a reference
	// could ride in.
	referenceForbiddenPresent = "%s generates video from text only; the request carries a reference image"
	// tierUnsupported is the resolution verdict: the documented range has
	// no row for the requested tier, so a submit would fail upstream or
	// silently degrade to a tier the caller never chose.
	tierUnsupported = "%s does not generate %s video"
	// secondsUnsupported is the clip-length verdict: the requested length
	// sits outside the documented range, and clamping it would bill the
	// caller for a clip they did not ask for.
	secondsUnsupported = "%s generates %d to %d second clips; %d seconds is not one it can make"
	// slotUnsupported is the slot verdict for a row whose request shape
	// has no row for the named slot at all.
	slotUnsupported = "%s takes no %s slot"
	// slotCountExceeded is the slot verdict for a documented cap the
	// request passes: the vendor refuses the overflow upstream, and the
	// caller should learn the cap instead of the error.
	slotCountExceeded = "%s takes at most %d %s; the request carries %d"
	// keyframeTotalExceeded is the keyframe verdict: the row's page caps
	// its frame pictures together — the first frame, the ordered middle
	// frames, and the last frame are pictures in one request, and the
	// page caps the pictures, not each kind — so a submit whose frames
	// pass every per-kind cap but together pass the picture cap is one
	// the upstream refuses outright.
	keyframeTotalExceeded = "%s takes at most %d keyframes in one submit, first, middle, and last frames together; the request carries %d"
	// slotUndeclared is an undeclared row's verdict for the slots this
	// vocabulary added: no row data exists to judge or carry them, and a
	// submit naming one would be dropped silently on the way upstream.
	slotUndeclared = "%s has no documented %s slot this gateway can carry"
	// paramUndeclared is the same verdict's parameter face — the one
	// sentence family for every new input a row without a registered
	// capability range cannot carry, so no new input rides as silence.
	paramUndeclared = "%s has no documented %s parameter this gateway can carry"
	// slotMutexFramesReferences is the exclusivity verdict: the family's
	// page documents the frame inputs and the reference inputs as
	// mutually exclusive, so a submit naming both kinds is one the
	// upstream refuses outright.
	slotMutexFramesReferences = "%s takes first or last frames or reference media, not both in one submit"
	// slotMutexAudioOnly is the audio-alone verdict the same pages
	// document for one family: reference audios ride only beside a
	// reference image or clip, so a submit whose audios arrive alone is
	// one the upstream refuses outright.
	slotMutexAudioOnly = "%s takes reference audios only beside a reference image or video; audios alone are not an input it accepts"
	// paramUnsupported is the parameter verdict: the knob is not one the
	// row's page documents, and sending it would ask the upstream for a
	// behavior the model does not have.
	paramUnsupported = "%s takes no %s parameter"
	// smartDurationUnsupported is the sentinel's verdict, in the seconds
	// family's own voice: the value is legal vocabulary, but this row's
	// page never offers the upstream-decided length it names.
	smartDurationUnsupported = "%s does not support the smart duration; seconds -1 is not a length it can make"
	// extendUnsupported is the extension verdict for a row whose page
	// documents no extension channel — or that no page covers at all: the
	// ask is one the vendor's own request shape has no reading of.
	extendUnsupported = "%s does not document a video extension; a job on it cannot be extended"
	// extendSourceTooShort and extendSourceTooLong are the source-length
	// verdicts: the row's page bounds the finished film an extension
	// starts from, and the source stands outside the bound.
	extendSourceTooShort = "%s extends source clips of %d to %d seconds; the source runs %d"
	extendSourceTooLong  = "%s extends source clips of at most %d seconds; the source runs %d"
)

// RangeRefusal judges a request against one model's documented range —
// the reference-image stance, the resolution tiers, then the clip length,
// in that order — and answers the first mismatch's verdict, worded for an
// attempt record; ok=true means every gate passed. tier is the size's
// folded resolution tier, an empty one (a size that folds to none)
// skipping the tier gate. The clip-length arm carries the
// smart-duration sentinel: the value is legal vocabulary the door let
// through, so a row that documents it skips the length check the
// sentinel has no place in, and one that does not is refused with the
// sentinel's own verdict rather than the length's. Whether a model is
// judged at all is the caller's call: a name no capability table lists
// has no range to read, and this method only ever speaks for the range
// it was handed.
func (c ModelCapability) RangeRefusal(providerModel, tier string, seconds int, hasReference bool) (string, bool) {
	switch c.References {
	case ReferenceRequired:
		if !hasReference {
			return fmt.Sprintf(referenceRequiredAbsent, providerModel), false
		}
	case ReferenceForbidden:
		if hasReference {
			return fmt.Sprintf(referenceForbiddenPresent, providerModel), false
		}
	}
	if tier != "" {
		if _, has := c.ResolutionWord(tier); !has {
			return fmt.Sprintf(tierUnsupported, providerModel, tier), false
		}
	}
	switch {
	case seconds == SmartSeconds:
		if !c.SupportsSmartDuration() {
			return SmartDurationRefusal(providerModel), false
		}
	case !c.SupportsSeconds(seconds):
		return fmt.Sprintf(secondsUnsupported, providerModel, c.MinSeconds, c.MaxSeconds, seconds), false
	}
	return "", true
}

// SupportsSmartDuration reports whether the model's page documents the
// smart-duration sentinel. A row whose parameter vocabulary has not been
// declared supports none of the knobs, the sentinel included.
func (c ModelCapability) SupportsSmartDuration() bool {
	return c.Params != nil && c.Params.SmartDuration
}

// ReserveSeconds answers the seconds a reservation for this ask prices
// at: the ask verbatim, except the smart-duration sentinel — a length
// the upstream decides, which no bill can price — where the reservation
// runs at the row's longest documented clip, the upper bound a smart
// clip cannot pass. A sentinel ask on a row that does not document the
// sentinel prices at the sentinel itself, the zero hold an unpriceable
// ask always carried; the routing walk refuses such a submit before any
// task exists, so that arm is the defensive one, never the billed path.
func (c ModelCapability) ReserveSeconds(seconds int) int {
	if seconds == SmartSeconds && c.SupportsSmartDuration() {
		return c.MaxSeconds
	}
	return seconds
}

// SmartDurationRefusal is the sentinel's verdict, worded once for the
// layers that judge it: this package's range gate and the gateway's
// per-candidate walk, which must refuse the sentinel on the unlisted
// names its range gates never read.
func SmartDurationRefusal(providerModel string) string {
	return fmt.Sprintf(smartDurationUnsupported, providerModel)
}

// SupportsExtension reports whether the model's page documents an
// extension channel. A row whose capability has not been declared
// supports none of the new vocabulary, the extension included.
func (c ModelCapability) SupportsExtension() bool {
	return c.Extend != nil
}

// ExtendRefusal judges one source clip against the row's documented
// extension channel — the channel's existence, then the page's own
// source-length bounds — and answers the first mismatch's verdict,
// worded for the refusal the caller's 400 carries; ok=true means the
// row takes this source. An unlisted name (a row no capability table
// covers) is the same refusal as a listed row whose page documents no
// extension: neither has a channel to name, and neither may ride one as
// silence.
func (c ModelCapability) ExtendRefusal(providerModel string, sourceSeconds int) (string, bool) {
	if c.Extend == nil {
		return fmt.Sprintf(extendUnsupported, providerModel), false
	}
	if c.Extend.MinSourceSeconds > 0 && sourceSeconds < c.Extend.MinSourceSeconds {
		return fmt.Sprintf(extendSourceTooShort, providerModel, c.Extend.MinSourceSeconds, c.Extend.MaxSourceSeconds, sourceSeconds), false
	}
	if c.Extend.MaxSourceSeconds > 0 && sourceSeconds > c.Extend.MaxSourceSeconds {
		return fmt.Sprintf(extendSourceTooLong, providerModel, c.Extend.MaxSourceSeconds, sourceSeconds), false
	}
	return "", true
}

// ExtensionDuration answers the total output seconds an extension on this
// row submits: the source's observed length plus the segment the caller
// asked for, capped at the row's longest documented clip. That total is
// the wire's duration — the output film the dialect renders.
func (c ModelCapability) ExtensionDuration(sourceSeconds, segmentSeconds int) int {
	total := sourceSeconds + segmentSeconds
	if total > c.MaxSeconds {
		return c.MaxSeconds
	}
	return total
}

// ExtensionReserveSeconds answers the seconds an extension on this row
// can be billed for at the outside: the source's observed length beside
// the capped output. Every extension page bills the input-plus-output
// total — the wan3 pricing rule sets the billed length to the input film
// plus the output film, and the ark token formula multiplies the same
// sum — so the reservation prices this bound while the settlement still
// lands on what the upstream observes.
func (c ModelCapability) ExtensionReserveSeconds(sourceSeconds, segmentSeconds int) int {
	return sourceSeconds + c.ExtensionDuration(sourceSeconds, segmentSeconds)
}

// SlotRefusal judges the request's named slots against one model's
// documented slot range — each slot's carried count, then the row's
// combined keyframe cap where its page documents one, then the row's
// frame-versus-reference exclusivity, then the row's audio-alone
// restriction where its page documents one — and answers the first
// mismatch's verdict, worded for an attempt record; ok=true means every
// gate passed. The census counts content, not keys: a slot that arrived
// present-but-empty is no slot, the same reading the reference gate has
// always made. A row whose slot range has not been declared judges no
// counts (there is no range to read) but still refuses the slots this
// vocabulary added, which no construction layer assembles for an
// undeclared row — carrying one would drop it silently on the way
// upstream. first_frame is not one of them: it is the input_reference
// channel's canonical spelling, carried by every dialect before this
// vocabulary existed, and its judgment is the reference gate's own.
func (c ModelCapability) SlotRefusal(providerModel string, req *CreateRequest) (string, bool) {
	census := censusSlots(req)
	if c.Slots == nil {
		switch {
		case census.lastFrame > 0:
			return fmt.Sprintf(slotUndeclared, providerModel, slotLastFrame), false
		case census.middleFrames > 0:
			return fmt.Sprintf(slotUndeclared, providerModel, slotMiddleFrames), false
		case census.referenceImages > 0:
			return fmt.Sprintf(slotUndeclared, providerModel, slotReferenceImages), false
		case census.referenceVideos > 0:
			return fmt.Sprintf(slotUndeclared, providerModel, slotReferenceVideos), false
		case census.referenceAudios > 0:
			return fmt.Sprintf(slotUndeclared, providerModel, slotReferenceAudios), false
		}
		return "", true
	}
	for _, slot := range []struct {
		word    string
		count   int
		carried int
	}{
		{slotFirstFrame, c.Slots.FirstFrame, census.firstFrame},
		{slotLastFrame, c.Slots.LastFrame, census.lastFrame},
		{slotMiddleFrames, c.Slots.MiddleFrames, census.middleFrames},
		{slotReferenceImages, c.Slots.ReferenceImages, census.referenceImages},
		{slotReferenceVideos, c.Slots.ReferenceVideos, census.referenceVideos},
		{slotReferenceAudios, c.Slots.ReferenceAudios, census.referenceAudios},
	} {
		if slot.carried == 0 {
			continue
		}
		if slot.count == 0 {
			return fmt.Sprintf(slotUnsupported, providerModel, slot.word), false
		}
		if slot.carried > slot.count {
			return fmt.Sprintf(slotCountExceeded, providerModel, slot.count, slot.word, slot.carried), false
		}
	}
	// The combined keyframe cap rides after the per-slot caps: a frame
	// kind past its own bound names the kind — a bound the page's picture
	// cap implies — and frames that pass every per-kind bound but
	// together pass the picture cap name the picture count, the one fact
	// the row's page actually states.
	if total := census.firstFrame + census.middleFrames + census.lastFrame; c.Slots.KeyframesTotal > 0 && total > c.Slots.KeyframesTotal {
		return fmt.Sprintf(keyframeTotalExceeded, providerModel, c.Slots.KeyframesTotal, total), false
	}
	if c.Slots.FramesExcludeReferences &&
		(census.firstFrame > 0 || census.lastFrame > 0) &&
		(census.referenceImages > 0 || census.referenceVideos > 0 || census.referenceAudios > 0) {
		return fmt.Sprintf(slotMutexFramesReferences, providerModel), false
	}
	// The audio-alone arm sits behind the exclusivity arm on purpose: a
	// frame beside reference audios is the exclusivity refusal's answer,
	// so the audios-alone arm is only ever reached by a submit that
	// carried nothing but audios — the one shape the restricting rows'
	// page refuses in its own words.
	if c.Slots.ReferenceAudiosNeedVisual &&
		census.referenceAudios > 0 &&
		census.referenceImages == 0 && census.referenceVideos == 0 {
		return fmt.Sprintf(slotMutexAudioOnly, providerModel), false
	}
	return "", true
}

// paramVerdict words one knob's refusal for the row's declaredness: a
// declared row's page does not document the knob, and an undeclared one
// has no registered capability range at all — both are the same refusal,
// a new input the row cannot carry, in the slot verdict's own sentence
// family.
func paramVerdict(providerModel string, declared bool, knob string) string {
	if declared {
		return fmt.Sprintf(paramUnsupported, providerModel, knob)
	}
	return fmt.Sprintf(paramUndeclared, providerModel, knob)
}

// ParamRefusal judges the request's explicit parameters against one
// model's declared set and answers the first mismatch's verdict, worded
// for an attempt record; ok=true means every gate passed. A knob the
// caller never sent judges nothing, and an explicit value equal to the
// knob's own default is no choice — it rides exactly as the default
// does — so only a non-default value on a knob the row lacks is
// refused. That refusal covers the undeclared rows too: a name no table
// lists has no capability range registered to carry any of the new
// inputs, and the construction layer assembles none of them for it, so
// a non-default knob on such a row is refused in the slot verdict's own
// family rather than riding as the unknown-field silence — while a
// default-equal value, and a request carrying none of the new
// vocabulary, behave exactly as they always have.
func (c ModelCapability) ParamRefusal(providerModel string, req *CreateRequest) (string, bool) {
	params := c.Params
	declared := params != nil
	if req.Watermark != nil && *req.Watermark && (params == nil || !params.Watermark) {
		return paramVerdict(providerModel, declared, "watermark"), false
	}
	// generate_audio defaults to on: an explicit true is the default's
	// own restatement and rides silent, an explicit false is the one
	// choice the row must have documented to serve.
	if req.GenerateAudio != nil && !*req.GenerateAudio && (params == nil || !params.GenerateAudio) {
		return paramVerdict(providerModel, declared, "generate_audio"), false
	}
	if req.Seed != nil && (params == nil || !params.Seed) {
		return paramVerdict(providerModel, declared, "seed"), false
	}
	if req.NegativePrompt != nil && (params == nil || !params.NegativePrompt) {
		return paramVerdict(providerModel, declared, "negative_prompt"), false
	}
	if req.HDR != nil && *req.HDR && (params == nil || !params.HDR) {
		return paramVerdict(providerModel, declared, "hdr"), false
	}
	return "", true
}

// slotCensus is the request's named-slot content, counted the way the
// wire reads it: a slot carries content when its URL is set or its
// attached bytes are non-empty — the slot normalizer's own answer, so
// what the gates count is exactly what a submit would carry.
type slotCensus struct {
	firstFrame      int
	lastFrame       int
	middleFrames    int
	referenceImages int
	referenceVideos int
	referenceAudios int
}

// censusSlots counts the request's carried slots. The content reading is
// the first-frame slot's own: a present-but-empty slot object names no
// media and counts as none, on every dialect's wire.
func censusSlots(req *CreateRequest) slotCensus {
	var c slotCensus
	if req.FirstFrame.slotURL() != "" {
		c.firstFrame = 1
	}
	if req.LastFrame.slotURL() != "" {
		c.lastFrame = 1
	}
	for i := range req.MiddleFrames {
		if req.MiddleFrames[i].slotURL() != "" {
			c.middleFrames++
		}
	}
	for i := range req.ReferenceImages {
		if req.ReferenceImages[i].slotURL() != "" {
			c.referenceImages++
		}
	}
	for i := range req.ReferenceVideos {
		if req.ReferenceVideos[i].slotURL() != "" {
			c.referenceVideos++
		}
	}
	for i := range req.ReferenceAudios {
		if req.ReferenceAudios[i].slotURL() != "" {
			c.referenceAudios++
		}
	}
	return c
}

// ModelCapabilityByName answers the documented generation range of a
// provider model name across every dialect's table — the billing-side
// lookup, for a caller that holds a routed task's committed name rather
// than a candidate being routed. The routing walk matches a table by the
// provider's base URL first; the vendor name prefixes never overlap
// between the tables, so the committed name alone resolves the same row
// the walk judged. ok=false for a name no table lists.
func ModelCapabilityByName(providerModel string) (ModelCapability, bool) {
	for _, entries := range [][]capabilityEntry{
		dashScopeCapabilities, arkCapabilities, klingCapabilities, miniMaxCapabilities,
	} {
		if capability, ok := matchCapability(entries, providerModel); ok {
			return capability, true
		}
	}
	return ModelCapability{}, false
}

// capabilityEntry is one row of a dialect's table: the model-name
// prefixes the row covers (lowercase — the matcher lowercases before it
// compares) and the generation range they document.
type capabilityEntry struct {
	prefixes   []string
	capability ModelCapability
}

// matchCapability walks a table in order and answers the first row one
// of its prefixes covers — order matters wherever a row's prefix extends
// another's, so the more specific spelling must sit ahead of it. ok=false
// names a model the table does not list.
func matchCapability(entries []capabilityEntry, providerModel string) (ModelCapability, bool) {
	name := strings.ToLower(providerModel)
	for _, entry := range entries {
		for _, prefix := range entry.prefixes {
			if strings.HasPrefix(name, prefix) {
				return entry.capability, true
			}
		}
	}
	return ModelCapability{}, false
}

// mapSizeFor is the shared size mapping the dialect maps answer through.
// A listed model submits the wire word its row gives the size's tier (a
// tier the row lacks stays unmapped, and the caller skips the candidate)
// with the aspect folded inside the row's own vocabulary. What an
// unlisted name maps is the dialect's own call, handed over as the
// unlisted arm: ark, kling, and dashscope pass the tier at their own
// casing (the aspect then folds against the full set, exactly as before
// these tables existed), while minimax maps nothing — a name its body
// enum does not carry must not grow a word.
func mapSizeFor(lookup func(string) (ModelCapability, bool), providerModel, dialectSize string, unlisted func(tier string) (resolution string, ok bool)) (resolution, ratio string, ok bool) {
	width, height, ok := ParseSize(dialectSize)
	if !ok {
		return "", "", false
	}
	tier := SizeToTier(width, height)
	capability, listed := lookup(providerModel)
	if !listed {
		resolution, ok := unlisted(tier)
		if !ok {
			return "", "", false
		}
		return resolution, ratioForSize(width, height, aspectSetFull), true
	}
	word, has := capability.ResolutionWord(tier)
	if !has {
		return "", "", false
	}
	return word, ratioForSize(width, height, capability.Aspects), true
}

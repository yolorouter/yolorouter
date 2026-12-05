package videos

// The capability tables: what each documented model can generate, as the
// vendors' own pages state it — the resolution tiers it produces (with
// the wire word each tier submits under), the clip seconds it accepts,
// the aspect vocabulary its text-to-video form spells, and whether a
// submit must, must not, or may carry a reference image. Each dialect
// file owns its vendors' rows; the matcher they share walks a table in
// order and answers the first row whose prefix the model name carries.
// A name no row lists — an inference endpoint id, an older family — is
// answered as unlisted: no capability is invented for a model whose page
// was never read, and such a name passes through for the upstream to
// judge.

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
)

// RangeRefusal judges a request against one model's documented range —
// the reference-image stance, the resolution tiers, then the clip length,
// in that order — and answers the first mismatch's verdict, worded for an
// attempt record; ok=true means every gate passed. tier is the size's
// folded resolution tier, an empty one (a size that folds to none)
// skipping the tier gate. Whether a model is judged at all is the
// caller's call: a name no capability table lists has no range to read,
// and this method only ever speaks for the range it was handed.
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
	if !c.SupportsSeconds(seconds) {
		return fmt.Sprintf(secondsUnsupported, providerModel, c.MinSeconds, c.MaxSeconds, seconds), false
	}
	return "", true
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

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

import "strings"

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

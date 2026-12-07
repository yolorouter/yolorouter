package videos

// The size folding half of the video dialect: an arbitrary WIDTHxHEIGHT
// ask folds onto a coarse resolution tier (the pricing axis) and onto the
// nearest aspect word of one vocabulary (the text-to-video submit axis).
// Both folds are nearest-neighbor judgments over integer pixel math —
// the upstreams grade a size by its total pixel count and its aspect
// ratio, so the fold answers what the upstream itself would have graded,
// and no floating point takes part in a comparison a pair of integers
// decides.

// The resolution tiers, spelled the way the pricing tables key them —
// the one casing of this axis the gateway keeps everywhere. Vendor wire
// words live in the capability tables; this is the shared spelling.
const (
	Tier480P  = "480P"
	Tier720P  = "720P"
	Tier1080P = "1080P"
	Tier4K    = "4K"
)

// The tiers' base areas, each the 16:9 cell of that tier's documented
// pixel table — the one aspect every tier documents, so the fold has one
// anchor per tier.
const (
	tier480PArea  = 854 * 480   // 409,920
	tier720PArea  = 1280 * 720  // 921,600
	tier1080PArea = 1920 * 1080 // 2,073,600
	tier4KArea    = 3840 * 2160 // 8,294,400
)

// SizeToTier answers the tier a size's total pixel count sits nearest to.
// The boundary between two tiers is the midpoint of their base areas,
// compared as 2*pixels against the areas' sum so the boundary never leans
// on the sums dividing evenly; an exact midpoint grades up to the higher
// tier; the ends clamp, so a count below the first midpoint is the base
// tier and one above the last is the top tier.
func SizeToTier(width, height int) string {
	// The pixel count and its double are held in int64 before they compare:
	// the widest legal size is about ten billion pixels, which a 32-bit int
	// cannot hold, and an overflowed count would fold onto the wrong tier.
	pixels := int64(width) * int64(height)
	switch {
	case 2*pixels < tier480PArea+tier720PArea:
		return Tier480P
	case 2*pixels < tier720PArea+tier1080PArea:
		return Tier720P
	case 2*pixels < tier1080PArea+tier4KArea:
		return Tier1080P
	default:
		return Tier4K
	}
}

// TierForSize is the pricing tier a dialect size prices at — the one
// spelling of the resolution axis the whole video surface shares: the
// candidate tables key on it, the vendor maps submit beside it, so a size
// cannot price at one tier and submit at another.
func TierForSize(dialectSize string) (string, bool) {
	width, height, ok := ParseSize(dialectSize)
	if !ok {
		return "", false
	}
	return SizeToTier(width, height), true
}

// aspectRatio is one landscape aspect word: the whole-number form the
// distance comparisons multiply against, and the portrait spelling a
// portrait submit carries instead (empty where the vocabulary has none).
type aspectRatio struct {
	word   string
	mirror string
	wide   int
	tall   int
}

// aspectSet is one model's landscape aspect vocabulary, widest first —
// the ordering carries the tie rule (an exact midpoint grades to the
// wider word) because the scan keeps the first of two equally distant
// candidates. A nil set is a model with no aspect parameter at all: its
// aspect follows the first frame instead. The sets are data of this
// package alone; callers fold through the dialect maps.
type aspectSet []aspectRatio

// The three documented vocabularies. Every model that documents an aspect
// knob spells 21:9, 16:9, 4:3, and 1:1 except two: the wan text-to-video
// model has no 21:9, and the kling 3.0 pair spells only 16:9 and 1:1.
var (
	aspectSetFull    = aspectSet{{"21:9", "", 21, 9}, {"16:9", "9:16", 16, 9}, {"4:3", "3:4", 4, 3}, {"1:1", "1:1", 1, 1}}
	aspectSetWanText = aspectSet{{"16:9", "9:16", 16, 9}, {"4:3", "3:4", 4, 3}, {"1:1", "1:1", 1, 1}}
	aspectSetKling   = aspectSet{{"16:9", "9:16", 16, 9}, {"1:1", "1:1", 1, 1}}
)

// ratioForSize folds a size onto the nearest landscape aspect of the set
// and answers the word a text-to-video submit carries: a landscape size
// answers the winner directly, a portrait one the winner's portrait
// spelling (9:16 beside 16:9, 3:4 beside 4:3, 1:1 unchanged). 21:9 has no
// portrait spelling anywhere, so a portrait size never competes against
// it. A nil set — a model with no aspect parameter — answers "".
func ratioForSize(width, height int, set aspectSet) string {
	if len(set) == 0 {
		return ""
	}
	// The fold compares shapes, not orientations: a portrait ask grades
	// against the landscape words, then carries the mirror of the winner.
	w, h := width, height
	if h > w {
		w, h = h, w
	}
	portrait := height > width
	best := aspectRatio{}
	haveBest := false
	for _, cand := range set {
		if portrait && cand.mirror == "" {
			continue // no portrait spelling: a portrait ask cannot want it
		}
		if !haveBest || aspectCloser(w, h, cand, best) {
			best, haveBest = cand, true
		}
	}
	if !haveBest {
		return ""
	}
	if portrait {
		return best.mirror
	}
	return best.word
}

// aspectCloser answers whether cand sits strictly nearer to w:h than best
// does. The raw distances |w*t - h*n| live on different denominators, so
// the comparison cross-multiplies by the other candidate's height word
// rather than dividing; a tie answers false, keeping the wider word the
// scan met first.
func aspectCloser(w, h int, cand, best aspectRatio) bool {
	left := abs(w*cand.tall-h*cand.wide) * best.tall
	right := abs(w*best.tall-h*best.wide) * cand.tall
	return left < right
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

package videos

// Shared readers for the usage half of task poll answers. Each task
// dialect reports usage in its own spelling — float seconds, whole
// seconds, a decimal string, token counts — and none of them may break
// the observation that carries them: a usage field that is missing,
// mistyped, or negative reads as "no usage observed", never as a parse
// failure, so a finished task still completes and hands over its video
// when its usage is unreadable.

import (
	"encoding/json"
	"math"
	"strconv"
)

// usageMilliseconds reads one duration observation, spelled as a JSON
// number or a numeric string, at the precision it was reported with,
// rounded to whole milliseconds. Zero, negative, unreadable, and
// sub-millisecond values all read as no observation at all: the
// dialects' zero has always meant "the upstream stayed silent", which is
// what lets a poller fall back to the seconds the task itself asked for.
func usageMilliseconds(v any) *int64 {
	f, ok := observationNumber(v)
	if !ok || f <= 0 || f > maxObservedFigure || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	ms := int64(math.Round(f * 1000))
	if ms == 0 {
		// A positive figure this small rounds below one millisecond — no
		// measurable length was delivered, so this is no observation
		// rather than a zero that would block the pollers' stand-in.
		return nil
	}
	return &ms
}

// usageMillisecondsRaw reads one duration observation captured raw: the
// raw capture can never fail the enclosing decode, and a literal the
// float64 cannot hold (or any other unreadable spelling) reads as no
// observation.
func usageMillisecondsRaw(raw json.RawMessage) *int64 {
	var v any
	if len(raw) > 0 && json.Unmarshal(raw, &v) == nil {
		return usageMilliseconds(v)
	}
	return nil
}

// usageSeconds projects a millisecond observation onto the whole-second
// figure beside it, rounded to nearest with the half-second going up.
// Small observations can project to zero — that is the projection's own
// rounding, not a missing observation, which is why presence is read
// from the millisecond value.
func usageSeconds(ms *int64) int {
	if ms == nil {
		return 0
	}
	return int(math.Round(float64(*ms) / 1000))
}

// usageTokenCount reads one token-count observation: integral and
// positive, as the vendors report it. Fractional, zero, negative, and
// unreadable values read as no observation, for the same reason the
// duration reader refuses them.
func usageTokenCount(v any) *int64 {
	f, ok := observationNumber(v)
	if !ok || f <= 0 || f > maxObservedFigure || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return nil
	}
	tokens := int64(f)
	return &tokens
}

// usageWholeCount reads one integral usage figure the zero is legal for —
// a picture count, a whole-second metering total — with the family's own
// leniency: unreadable, fractional, and negative values read as absent,
// and a stated zero reads as the zero it is, never as absence.
func usageWholeCount(v any) (int, bool) {
	f, ok := observationNumber(v)
	if !ok || f < 0 || f > maxObservedFigure || math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	return int(f), true
}

// observationNumber reads one JSON-decoded value as a number: the float64
// a JSON number literal decodes to, or a string whose content is a
// number (some vendors spell numeric fields as strings). Anything else is
// not a number here.
func observationNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		parsed, err := strconv.ParseFloat(n, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

// maxObservedFigure bounds one observed figure, a duration in seconds or a
// token count: no real clip is anywhere near it, and the cap keeps an
// absurd literal from overflowing the int64 the observation lands in.
const maxObservedFigure = 1e9

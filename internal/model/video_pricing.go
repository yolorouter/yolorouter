package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The video billing declaration: tier pricing through VideoPricingTiers,
// shared by both video billing modes — per second of the duration the
// vendor reported a completed job by (mode "video") and per million
// delivered tokens (mode "video_token"). The stored shape is the one the
// shared admin frontend's editor produces —
// {tiers:[{resolution,purchase_price,sell_price}]} — so the backend
// accepts it verbatim rather than inventing a second vocabulary.
// SellPrice is what a caller is charged per unit of the billed quantity
// (that reported second, or a million delivered tokens, as the mode
// says); PurchasePrice is the operator's own cost reference and prices
// nothing.

// VideoTierNames returns the closed vocabulary a named tier may spell,
// as a fresh slice per call so no caller can rewrite the vocabulary out
// from under the validator. The canonical spellings are uppercase;
// matching folds case and trims surrounding whitespace so a table
// written in a vendor's lowercase dialect still prices what it names.
func VideoTierNames() []string {
	return []string{"480P", "720P", "1080P", "4K"}
}

// normalizeVideoTierName folds a tier name (or a request's resolution)
// into the comparison form: surrounding whitespace stripped, case
// folded. The stored spelling is never rewritten by this — it is only
// the matching key.
func normalizeVideoTierName(name string) string {
	return strings.ToUpper(strings.TrimSpace(name))
}

// validVideoTierName reports whether a non-empty tier name is one the
// vocabulary defines. The empty string is not judged here — it is the
// generic tier, a different thing from a mistyped name.
func validVideoTierName(name string) bool {
	n := normalizeVideoTierName(name)
	for _, want := range VideoTierNames() {
		if n == want {
			return true
		}
	}
	return false
}

// VideoPricingTier is one row of a tier price table. An empty
// Resolution is the generic tier: what a request prices at when its
// resolution matches no named tier. A non-empty Resolution must spell a
// standard tier name (case- and whitespace-insensitive at save time,
// stored as written).
type VideoPricingTier struct {
	Resolution    string  `json:"resolution"`
	PurchasePrice float64 `json:"purchase_price"`
	SellPrice     float64 `json:"sell_price"`
	// The input-video column: what a request that carries a reference
	// video (or extends one) prices at — the ark pricing page bills those
	// on its own column, never dearer than the base. Optional per side;
	// unset falls back to the base rung, so every table stored before
	// the column keeps pricing exactly as it did.
	InputVideoPurchasePrice *float64 `json:"input_video_purchase_price,omitempty"`
	InputVideoSellPrice     *float64 `json:"input_video_sell_price,omitempty"`
}

// VideoPricingTiers is a candidate's tier video price table.
type VideoPricingTiers struct {
	Tiers []VideoPricingTier `json:"tiers"`
}

// ParseVideoPricingTiers reads the stored declaration. Lenient by design:
// an empty or malformed value reads as "no table", which prices nothing
// rather than failing a request — validation happened once, at save time.
func ParseVideoPricingTiers(raw string) *VideoPricingTiers {
	if raw == "" {
		return nil
	}
	var tiers VideoPricingTiers
	if err := json.Unmarshal([]byte(raw), &tiers); err != nil {
		return nil
	}
	return &tiers
}

// ValidateVideoPricingTiers is the write-path check: at least one tier
// (a video-billed candidate without a table has nothing to price its
// unit with), no negative price, every non-empty tier name a
// standard one — a tier keyed "768P" or "HD" is outside the vocabulary
// callers phrase their requests in, so accepting it would store a row
// that prices nothing — and no blank resolution string other than the
// generic tier's own. A whitespace-only name is a typo of the generic
// tier, not a key.
func ValidateVideoPricingTiers(t *VideoPricingTiers) error {
	if t == nil {
		return errors.New("video pricing tiers must not be empty when submitted")
	}
	if len(t.Tiers) == 0 {
		return errors.New("video pricing tiers need at least one tier")
	}
	for _, tier := range t.Tiers {
		if tier.Resolution != "" && strings.TrimSpace(tier.Resolution) == "" {
			return errors.New("tier resolution must be a name or empty for the generic tier, not whitespace")
		}
		if tier.Resolution != "" && !validVideoTierName(tier.Resolution) {
			return fmt.Errorf("tier resolution %q is not a standard tier (%s); leave it empty for the generic tier",
				tier.Resolution, strings.Join(VideoTierNames(), ", "))
		}
		if tier.SellPrice < 0 {
			return fmt.Errorf("tier sell price must not be negative (resolution=%q)", tier.Resolution)
		}
		if tier.PurchasePrice < 0 {
			return fmt.Errorf("tier purchase price must not be negative (resolution=%q)", tier.Resolution)
		}
		if err := validateInputVideoColumn(tier); err != nil {
			return err
		}
	}
	return nil
}

// validateInputVideoColumn checks one tier's optional column: a declared
// price must be positive — a zero would read as free, and unpriced and
// free are different facts — and never dearer than the base rung, the
// shape the vendor's own two-column table keeps on every tier, which
// also holds the gateway's overflow gate conservative on the base price.
func validateInputVideoColumn(tier VideoPricingTier) error {
	if tier.InputVideoSellPrice != nil {
		if *tier.InputVideoSellPrice <= 0 {
			return fmt.Errorf("tier input-video sell price must be positive when declared (resolution=%q)", tier.Resolution)
		}
		if *tier.InputVideoSellPrice > tier.SellPrice {
			return fmt.Errorf("tier input-video sell price must not exceed the base sell price (resolution=%q)", tier.Resolution)
		}
	}
	if tier.InputVideoPurchasePrice != nil {
		if *tier.InputVideoPurchasePrice <= 0 {
			return fmt.Errorf("tier input-video purchase price must be positive when declared (resolution=%q)", tier.Resolution)
		}
		if *tier.InputVideoPurchasePrice > tier.PurchasePrice {
			return fmt.Errorf("tier input-video purchase price must not exceed the base purchase price (resolution=%q)", tier.Resolution)
		}
	}
	return nil
}

// MarshalVideoPricingTiers validates and serializes a declaration for
// storage, so a row can only ever hold a table that prices.
func MarshalVideoPricingTiers(t *VideoPricingTiers) (string, error) {
	if err := ValidateVideoPricingTiers(t); err != nil {
		return "", err
	}
	out, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// ResolveSellPrice returns the sell price for one resolution, and whether
// any tier answered. A named tier matches its resolution under the same
// fold the save-time check applies — surrounding whitespace trimmed, case
// insensitive — so a table spelled in a vendor dialect prices what it
// names; the stored spelling itself is never rewritten. The generic tier
// (empty resolution) answers everything else. First match wins, so a
// table that lists the generic tier before a named one has decided what
// it wants. No match is reported as ok=false rather than a zero —
// unpriced and free are different facts, and settlement must not mistake
// one for the other.
func (t *VideoPricingTiers) ResolveSellPrice(resolution string) (price float64, ok bool) {
	if t == nil {
		return 0, false
	}
	for _, tier := range t.Tiers {
		if tier.Resolution == "" {
			return tier.SellPrice, true
		}
		if normalizeVideoTierName(tier.Resolution) == normalizeVideoTierName(resolution) {
			return tier.SellPrice, true
		}
	}
	return 0, false
}

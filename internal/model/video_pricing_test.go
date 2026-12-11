package model

import (
	"strings"
	"testing"
)

func TestVideoPricingValidation(t *testing.T) {
	if err := ValidateVideoPricingTiers(nil); err == nil {
		t.Fatal("nil table must be refused")
	}
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{}); err == nil {
		t.Fatal("empty table must be refused — a video-billed candidate with no tier prices nothing")
	}
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", SellPrice: -0.1, PurchasePrice: 0},
	}}); err == nil {
		t.Fatal("negative sell price must be refused")
	}
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", SellPrice: 0.6, PurchasePrice: -1},
	}}); err == nil {
		t.Fatal("negative purchase price must be refused")
	}
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: " ", SellPrice: 1},
	}}); err == nil {
		t.Fatal("a whitespace resolution is a typo of the generic tier, not a key")
	}
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "768P", SellPrice: 1},
	}}); err == nil {
		t.Fatal("a tier outside the standard vocabulary would price nothing and must be refused")
	}
	// Zero sell price is a free tier, a legal declaration.
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", SellPrice: 0},
	}}); err != nil {
		t.Fatalf("a free tier is legal: %v", err)
	}
}

// TestVideoTierNameVocabulary pins the save-time tier vocabulary: a named
// tier must spell a standard tier, compared without case or surrounding
// whitespace; the generic tier's empty name is legal; anything else is
// refused with the offending name in the message. Both video billing modes
// (per second, per million tokens) share this one validation through the
// one table shape, so there is no per-mode variant to pin.
func TestVideoTierNameVocabulary(t *testing.T) {
	for _, name := range []string{"4k", "480p", "720P", "  1080P  "} {
		table := &VideoPricingTiers{Tiers: []VideoPricingTier{{Resolution: name, SellPrice: 1}}}
		if err := ValidateVideoPricingTiers(table); err != nil {
			t.Fatalf("tier name %q must be accepted: %v", name, err)
		}
		// The stored spelling is the writer's own — never rewritten.
		raw, err := MarshalVideoPricingTiers(table)
		if err != nil {
			t.Fatalf("marshal %q: %v", name, err)
		}
		if !strings.Contains(raw, `"resolution":"`+name+`"`) {
			t.Fatalf("stored form must keep the submitted spelling %q, got %s", name, raw)
		}
	}
	if err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "", SellPrice: 0.3},
	}}); err != nil {
		t.Fatalf("the empty generic tier must be accepted: %v", err)
	}
	for _, name := range []string{"768P", "HD", " "} {
		err := ValidateVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
			{Resolution: name, SellPrice: 1},
		}})
		if err == nil {
			t.Fatalf("tier name %q must be refused", name)
		}
		trimmed := strings.TrimSpace(name)
		if trimmed != "" && !strings.Contains(err.Error(), trimmed) {
			t.Fatalf("the refusal must name the offending tier %q, got: %v", name, err)
		}
	}
}

// TestVideoTierNameNormalization pins the matching side: a request's tier
// and a table's tier name compare under the same fold the save-time check
// applies (whitespace trimmed, case folded), the stored spelling survives
// verbatim, and the table's order decides which tier answers.
func TestVideoTierNameNormalization(t *testing.T) {
	table := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720p", SellPrice: 0.5},
		{Resolution: " 1080P ", SellPrice: 1.0},
	}}
	if price, ok := table.ResolveSellPrice("720P"); !ok || price != 0.5 {
		t.Fatalf("a request in canonical case must reach a tier spelled in dialect case, got %v %v", price, ok)
	}
	if price, ok := table.ResolveSellPrice("1080p"); !ok || price != 1.0 {
		t.Fatalf("a request in dialect case must reach a tier surrounded by whitespace, got %v %v", price, ok)
	}

	// Without a generic tier, an unlisted resolution is unpriced — not free.
	strict := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720p", SellPrice: 0.5},
	}}
	if _, ok := strict.ResolveSellPrice("1080P"); ok {
		t.Fatal("no match and no generic tier is unpriced, not free")
	}

	// Adding the generic tier answers what no named tier did.
	withGeneric := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720p", SellPrice: 0.5},
		{Resolution: "", SellPrice: 0.3},
	}}
	if price, ok := withGeneric.ResolveSellPrice("1080P"); !ok || price != 0.3 {
		t.Fatalf("1080P must fall through to the generic tier, got %v %v", price, ok)
	}

	// The generic tier placed FIRST takes a 720P request too: the table's
	// order is the order tiers are consulted in, first match wins.
	genericFirst := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "", SellPrice: 0.3},
		{Resolution: "720P", SellPrice: 0.5},
	}}
	if price, ok := genericFirst.ResolveSellPrice("720P"); !ok || price != 0.3 {
		t.Fatalf("a generic tier listed first must win by table order, got %v %v", price, ok)
	}

	// The generic tier is the EMPTY name, not one that merely reads empty
	// once trimmed: a legacy tier stored under a blank name before names
	// were validated matches nothing. Reading it as the generic tier would
	// turn it into a catch-all.
	blankNamed := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: " ", SellPrice: 9.9},
		{Resolution: "720P", SellPrice: 0.5},
	}}
	if price, ok := blankNamed.ResolveSellPrice("1080P"); ok {
		t.Fatalf("a blank-named legacy tier must not answer as the generic tier, got %v %v", price, ok)
	}
	if price, ok := blankNamed.ResolveSellPrice("720P"); !ok || price != 0.5 {
		t.Fatalf("the named tier beside a blank-named one must still price, got %v %v", price, ok)
	}
}

func TestVideoPricingMarshalRoundTrip(t *testing.T) {
	raw, err := MarshalVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "", PurchasePrice: 0.4, SellPrice: 0.5},
		{Resolution: "1080P", PurchasePrice: 0.8, SellPrice: 1.0},
	}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// The stored shape is the frontend editor's own field names.
	for _, want := range []string{`"resolution"`, `"purchase_price"`, `"sell_price"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("stored form must keep the editor's field names, missing %s in %s", want, raw)
		}
	}
	parsed := ParseVideoPricingTiers(raw)
	if parsed == nil || len(parsed.Tiers) != 2 {
		t.Fatalf("round trip lost tiers: %+v", parsed)
	}
	if ParseVideoPricingTiers("") != nil || ParseVideoPricingTiers("{bad") != nil {
		t.Fatal("empty and malformed stored values read as no table, not as errors")
	}
}

func TestResolveSellPrice(t *testing.T) {
	table := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", SellPrice: 0.5},
		{Resolution: "1080P", SellPrice: 1.0},
		{Resolution: "", SellPrice: 0.3},
	}}
	if price, ok := table.ResolveSellPrice("720P"); !ok || price != 0.5 {
		t.Fatalf("named tier must price its own resolution, got %v %v", price, ok)
	}
	if price, ok := table.ResolveSellPrice("1080P"); !ok || price != 1.0 {
		t.Fatalf("1080P tier must price, got %v %v", price, ok)
	}
	if price, ok := table.ResolveSellPrice("480P"); !ok || price != 0.3 {
		t.Fatalf("unlisted resolution must fall to the generic tier, got %v %v", price, ok)
	}
	// Case is folded on the request side too — a caller phrasing the tier
	// in a vendor's lowercase reaches the same row.
	if price, ok := table.ResolveSellPrice("1080p"); !ok || price != 1.0 {
		t.Fatalf("the comparison must fold case on the request as well, got %v %v", price, ok)
	}
	strict := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "1080P", SellPrice: 1.0},
	}}
	if _, ok := strict.ResolveSellPrice("720P"); ok {
		t.Fatal("no match and no generic tier is unpriced, not free")
	}
	var nilTable *VideoPricingTiers
	if _, ok := nilTable.ResolveSellPrice("720P"); ok {
		t.Fatal("a nil table prices nothing")
	}
}

func TestNormalizeBillingModeIncludesVideo(t *testing.T) {
	if NormalizeBillingMode("video") != BillingModeVideo {
		t.Fatal("video must survive normalization")
	}
	if NormalizeBillingMode(BillingModeVideoToken) != BillingModeVideoToken {
		t.Fatal("video_token must survive normalization")
	}
	if NormalizeBillingMode("image") != BillingModeImage || NormalizeBillingMode("audio") != BillingModeAudio {
		t.Fatal("the other named modes must survive normalization")
	}
	if NormalizeBillingMode("") != BillingModeToken || NormalizeBillingMode("nonsense") != BillingModeToken {
		t.Fatal("empty and unknown must read as the token default")
	}
}

// The input-video column: an optional second price pair per tier, what a
// request that carries a reference video (or extends one) prices at. The
// ark pricing page bills those requests on its own cheaper column, and a
// tier that declares no column of its own falls back to the base rung.
func TestVideoPricingInputVideoRoundTrip(t *testing.T) {
	cheaper := 0.28
	base := 0.46
	raw, err := MarshalVideoPricingTiers(&VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "", PurchasePrice: base, SellPrice: base,
			InputVideoPurchasePrice: &cheaper, InputVideoSellPrice: &cheaper},
	}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"input_video_purchase_price"`, `"input_video_sell_price"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("stored form must keep the column's field name, missing %s in %s", want, raw)
		}
	}
	parsed := ParseVideoPricingTiers(raw)
	if parsed == nil || len(parsed.Tiers) != 1 {
		t.Fatalf("round trip lost tiers: %+v", parsed)
	}
	tier := parsed.Tiers[0]
	if tier.InputVideoSellPrice == nil || *tier.InputVideoSellPrice != cheaper ||
		tier.InputVideoPurchasePrice == nil || *tier.InputVideoPurchasePrice != cheaper {
		t.Fatalf("the input-video column must survive the round trip, got %+v", tier)
	}
	// An old shape — the column's keys absent — reads as unset, so every
	// stored table keeps its behavior untouched.
	legacy := ParseVideoPricingTiers(`{"tiers":[{"resolution":"","purchase_price":0.46,"sell_price":0.46}]}`)
	if legacy == nil || legacy.Tiers[0].InputVideoSellPrice != nil || legacy.Tiers[0].InputVideoPurchasePrice != nil {
		t.Fatalf("a table stored before the column must read as unset, got %+v", legacy)
	}
}

func TestVideoPricingInputVideoValidation(t *testing.T) {
	cheaper, same, dearer := 0.28, 0.46, 0.70
	base := 0.46
	mk := func(sell, purchase *float64) *VideoPricingTiers {
		return &VideoPricingTiers{Tiers: []VideoPricingTier{{
			Resolution: "", PurchasePrice: base, SellPrice: base,
			InputVideoSellPrice: sell, InputVideoPurchasePrice: purchase,
		}}}
	}
	if err := ValidateVideoPricingTiers(mk(&cheaper, &cheaper)); err != nil {
		t.Fatalf("a cheaper column must pass: %v", err)
	}
	if err := ValidateVideoPricingTiers(mk(&same, &same)); err != nil {
		t.Fatalf("a column equal to the base must pass: %v", err)
	}
	if err := ValidateVideoPricingTiers(mk(nil, &cheaper)); err != nil {
		t.Fatalf("either side may carry the column alone: %v", err)
	}
	zero := 0.0
	if err := ValidateVideoPricingTiers(mk(&zero, nil)); err == nil {
		t.Fatal("a zero column is unset-by-zero, not free: it must be refused")
	}
	negative := -0.1
	if err := ValidateVideoPricingTiers(mk(nil, &negative)); err == nil {
		t.Fatal("a negative column must be refused")
	}
	if err := ValidateVideoPricingTiers(mk(&dearer, nil)); err == nil {
		t.Fatal("a column dearer than the base contradicts the vendor's own table and must be refused")
	}
}

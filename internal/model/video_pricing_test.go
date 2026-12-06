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

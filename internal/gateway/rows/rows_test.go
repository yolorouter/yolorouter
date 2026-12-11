package rows

import "testing"

// TestVideoSellPriceNormalization pins the runtime matching side: a table
// spelled in a vendor's dialect still prices what it names (whitespace
// trimmed, case folded on both the stored name and the request), an
// unlisted resolution with no generic tier is unpriced, the generic tier
// answers what no named tier did, and a generic tier listed first wins by
// table order — first match wins.
func TestVideoSellPriceNormalization(t *testing.T) {
	table := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720p", SellPrice: 0.5},
		{Resolution: " 1080P ", SellPrice: 1.0},
	}}
	if price, ok := table.ResolveSellPrice("720P"); !ok || price != 0.5 {
		t.Fatalf("a 720P request must reach a tier spelled 720p, got %v %v", price, ok)
	}
	if price, ok := table.ResolveSellPrice("1080p"); !ok || price != 1.0 {
		t.Fatalf("a 1080p request must reach a tier spelled ' 1080P ', got %v %v", price, ok)
	}

	strict := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", SellPrice: 0.5},
	}}
	if _, ok := strict.ResolveSellPrice("1080P"); ok {
		t.Fatal("only a 720P row must leave a 1080P request unpriced, not free")
	}

	withGeneric := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", SellPrice: 0.5},
		{Resolution: "", SellPrice: 0.3},
	}}
	if price, ok := withGeneric.ResolveSellPrice("1080P"); !ok || price != 0.3 {
		t.Fatalf("1080P must fall through to the generic tier, got %v %v", price, ok)
	}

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

	var nilTable *VideoPricingTiers
	if _, ok := nilTable.ResolveSellPrice("720P"); ok {
		t.Fatal("a nil table prices nothing")
	}
}

// TestNormalizeBillingModeIncludesVideoToken pins the kernel's own copy of
// the billing-mode vocabulary: both video unit modes survive, and the
// empty pre-column value plus anything unknown still read as the token
// default.
func TestNormalizeBillingModeIncludesVideoToken(t *testing.T) {
	for _, mode := range []string{BillingModeImage, BillingModeVideo, BillingModeAudio, BillingModeVideoToken} {
		if NormalizeBillingMode(mode) != mode {
			t.Fatalf("mode %q must survive normalization", mode)
		}
	}
	if NormalizeBillingMode("") != BillingModeToken || NormalizeBillingMode("nonsense") != BillingModeToken {
		t.Fatal("empty and unknown must read as the token default")
	}
}

// The input-video column resolvers: a tier that declares the column
// answers it, a tier without one falls back to its base rung, and no
// matching tier stays unpriced rather than free.
func TestVideoPricingInputVideoResolve(t *testing.T) {
	column := 42.0
	table := &VideoPricingTiers{Tiers: []VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 70, SellPrice: 70, InputVideoPurchasePrice: &column, InputVideoSellPrice: &column},
		{Resolution: "1080P", PurchasePrice: 77, SellPrice: 77},
	}}
	if price, ok := table.ResolveSellPriceForInput("720P"); !ok || price != 42 {
		t.Fatalf("a declared column must answer its own price, got %v %v", price, ok)
	}
	if price, ok := table.ResolvePurchasePriceForInput("720p"); !ok || price != 42 {
		t.Fatalf("the cost side must answer the column and fold case, got %v %v", price, ok)
	}
	if price, ok := table.ResolveSellPriceForInput("1080P"); !ok || price != 77 {
		t.Fatalf("a tier without the column must fall back to its base, got %v %v", price, ok)
	}
	if _, ok := table.ResolveSellPriceForInput("4K"); ok {
		t.Fatal("no matching tier is unpriced, not free")
	}
	var nilTable *VideoPricingTiers
	if _, ok := nilTable.ResolveSellPriceForInput("720P"); ok {
		t.Fatal("a nil table prices nothing on the column either")
	}
}

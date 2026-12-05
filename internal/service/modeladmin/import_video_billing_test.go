package modeladmin_test

// The bulk import's billing derivation for video output: a video-only
// model's mapping bills the way its provider's upstream settles videos —
// per million tokens of video on an Ark host, per second on the per-second
// vendors' hosts (DashScope, Kling, MiniMax), token on any other upstream —
// and a model that also serves text keeps token settlement on every host.
// Imported rows never carry a tier table, so a per-million-tokens row
// stores prices_declared=false (the per-second and per-image modes declare
// outright), and no video row ever carries the auto-enable promise — a
// passing probe records the verdict and leaves the row disabled until an
// admin prices its ladder and enables it by hand.

import (
	"context"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

func TestImportDerivesVideoBillingMode(t *testing.T) {
	providerService, db, client := newTestProviderService(t)
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
	ark := seedProviderWithBaseURL(t, providerService, "ark-vimport", arkBaseURL)
	dashscope := seedProviderWithBaseURL(t, providerService, "dashscope-vimport", "https://dashscope.aliyuncs.com/api/v1")
	kling := seedProviderWithBaseURL(t, providerService, "kling-vimport", "https://api-singapore.klingai.com")
	minimax := seedProviderWithBaseURL(t, providerService, "minimax-vimport", "https://api.minimax.cn")
	plain := seedProviderWithBaseURL(t, providerService, "plain-vimport", "https://video-import.example.com")

	// The video-only rows share one model name across the providers, so
	// every provider after the first lands on the append branch and derives
	// its mapping's mode from the same stored declaration — the derivation
	// is per provider host, not per model row.
	type expectation struct {
		providerID         uint
		wantMode           string
		wantPricesDeclared bool
	}
	cases := []expectation{
		{ark.ID, model.BillingModeVideoToken, false},
		{dashscope.ID, model.BillingModeVideo, true},
		{kling.ID, model.BillingModeVideo, true},
		{minimax.ID, model.BillingModeVideo, true},
		{plain.ID, model.BillingModeToken, false},
	}
	for _, tc := range cases {
		result, err := svc.ImportProviderModels(tc.providerID, []modeladmin.ImportModelItem{
			{ProviderModelName: "video-only", OutputModalities: []string{model.OutputModalityVideo}},
			{ProviderModelName: "text-and-video", OutputModalities: []string{model.OutputModalityText, model.OutputModalityVideo}},
		}, time.Now().UTC())
		if err != nil {
			t.Fatalf("ImportProviderModels failed: %v", err)
		}
		for _, item := range result.Items {
			if item.Status != modeladmin.ImportStatusCreated && item.Status != modeladmin.ImportStatusAppended {
				t.Fatalf("provider %d: unexpected row status %+v", tc.providerID, item)
			}
			c := loadCandidate(t, db, item.CandidateID)
			wantMode := tc.wantMode
			wantDeclared := tc.wantPricesDeclared
			if item.Name == "text-and-video" {
				// A model that also serves text bills token on every host —
				// the mapping carries its chat traffic too — and with no
				// price slots submitted the token row is undeclared.
				wantMode = model.BillingModeToken
				wantDeclared = false
			}
			if c.BillingMode != wantMode {
				t.Fatalf("provider %d / %s: billing mode = %q, want %q", tc.providerID, item.Name, c.BillingMode, wantMode)
			}
			if c.PricesDeclared != wantDeclared {
				t.Fatalf("provider %d / %s: prices_declared = %v, want %v", tc.providerID, item.Name, c.PricesDeclared, wantDeclared)
			}
			// The import carries no tier table, and an imported row starts
			// disabled, disarmed and owed its probe whatever its mode.
			if c.VideoPricingTiers != "" {
				t.Fatalf("provider %d / %s: the import never carries a video table, got %q", tc.providerID, item.Name, c.VideoPricingTiers)
			}
			if c.ManagementStatus != model.ModelCandidateStatusDisabled || c.AutoEnableOnPass || !c.ProbeOwed {
				t.Fatalf("provider %d / %s: got status %d armed %v owed %v, want disabled, disarmed, probe owed",
					tc.providerID, item.Name, c.ManagementStatus, c.AutoEnableOnPass, c.ProbeOwed)
			}
		}
	}

	// The token slots never declare a per-million-tokens row: its declaration
	// rides the tier table, and submitted per-M prices are stored losslessly
	// but stay undeclared.
	result, err := svc.ImportProviderModels(ark.ID, []modeladmin.ImportModelItem{
		{ProviderModelName: "video-priced", OutputModalities: []string{model.OutputModalityVideo}, InputPrice: ptrFloat(1), OutputPrice: ptrFloat(2)},
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("ImportProviderModels failed: %v", err)
	}
	c := loadCandidate(t, db, result.Items[0].CandidateID)
	if c.BillingMode != model.BillingModeVideoToken || c.PricesDeclared {
		t.Fatalf("a priced video_token row = mode %q declared %v, want video_token and undeclared", c.BillingMode, c.PricesDeclared)
	}
	if c.InputPrice != 1 || c.OutputPrice != 2 {
		t.Fatalf("submitted prices must be stored verbatim, got %v/%v", c.InputPrice, c.OutputPrice)
	}

	// A passing probe never enables an imported video row: the verdict
	// records, the promise stays unmade (a video-only model never arms), and
	// the probe debt clears — the row waits for a ladder and a manual enable.
	probeResult, err := svc.ImportProviderModels(ark.ID, []modeladmin.ImportModelItem{
		{ProviderModelName: "video-probe-check", OutputModalities: []string{model.OutputModalityVideo}},
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("ImportProviderModels failed: %v", err)
	}
	item := probeResult.Items[0]
	if item.Status != modeladmin.ImportStatusCreated {
		t.Fatalf("import status = %q, want created (%+v)", item.Status, item)
	}
	if err := svc.ProbeQueuedCandidate(context.Background(), item.CandidateID, time.Now().UTC()); err != nil {
		t.Fatalf("ProbeQueuedCandidate failed: %v", err)
	}
	probed := loadCandidate(t, db, item.CandidateID)
	if probed.VerificationStatus != model.ModelVerificationStatusPassed || probed.ManagementStatus != model.ModelCandidateStatusDisabled {
		t.Fatalf("after the pass = verification %d / status %d, want passed but still disabled",
			probed.VerificationStatus, probed.ManagementStatus)
	}
	if probed.AutoEnableOnPass || probed.PricesDeclared || probed.ProbeOwed {
		t.Fatalf("after the pass = armed %v declared %v owed %v, want all clear",
			probed.AutoEnableOnPass, probed.PricesDeclared, probed.ProbeOwed)
	}
}

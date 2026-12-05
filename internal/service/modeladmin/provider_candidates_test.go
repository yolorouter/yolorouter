package modeladmin_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/testutil"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

func TestListProviderCandidatesReturnsMappingsWithModelNamesAndProbeState(t *testing.T) {
	providerService, db, client := newTestProviderService(t)
	prov := seedEnabledProviderForModelTest(t, providerService, "prov-a")
	other := seedEnabledProviderForModelTest(t, providerService, "prov-b")
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)

	// Two mappings for prov-a in a known state each — one probed and failed
	// (reason persisted), one untouched — plus one for another provider that
	// must not leak into prov-a's listing.
	failedID := seedUntestedCandidate(t, svc, db, prov.ID, "vendor/failing-model")
	client.Result = providerclient.TestResult{Outcome: providerclient.TestModelNotFound, Detail: "upstream returned 404"}
	if err := svc.ProbeQueuedCandidate(t.Context(), failedID, time.Now().UTC()); err != nil {
		t.Fatalf("seed probe failed: %v", err)
	}
	untestedID := seedUntestedCandidate(t, svc, db, prov.ID, "vendor/untested-model")
	seedUntestedCandidate(t, svc, db, other.ID, "vendor/other-provider-model")

	list, err := svc.ListProviderCandidates(prov.ID)
	if err != nil {
		t.Fatalf("ListProviderCandidates failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected exactly prov-a's two mappings, got %+v", list)
	}
	byID := map[uint]modeladmin.ProviderCandidateView{}
	for _, v := range list {
		byID[v.CandidateID] = v
	}

	failed := byID[failedID]
	if failed.ModelName != "vendor/failing-model" || failed.ProviderModelName != "vendor/failing-model" {
		t.Fatalf("expected the mapping to carry its model name, got %+v", failed)
	}
	if failed.VerificationStatus != model.ModelVerificationStatusFailed || failed.ManagementStatus != model.ModelCandidateStatusDisabled {
		t.Fatalf("expected the probed-and-failed state, got %+v", failed)
	}
	if failed.LastTestError == nil || *failed.LastTestError != "upstream returned 404" {
		t.Fatalf("expected the persisted failure reason, got %+v", failed.LastTestError)
	}
	if failed.ModelID == 0 {
		t.Fatalf("expected the model id for the retest route, got %+v", failed)
	}

	untested := byID[untestedID]
	if untested.VerificationStatus != model.ModelVerificationStatusUntested || untested.LastTestError != nil {
		t.Fatalf("expected a pristine untested mapping, got %+v", untested)
	}
	if untested.InputPrice != 1 || untested.OutputPrice != 2 {
		t.Fatalf("expected prices carried through, got %+v", untested)
	}
}

func TestListProviderCandidatesEmptyProviderReturnsEmptyList(t *testing.T) {
	providerService, db, client := newTestProviderService(t)
	prov := seedEnabledProviderForModelTest(t, providerService, "prov-a")
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)

	list, err := svc.ListProviderCandidates(prov.ID)
	if err != nil {
		t.Fatalf("ListProviderCandidates failed: %v", err)
	}
	if list == nil || len(list) != 0 {
		t.Fatalf("expected an empty (non-nil) list, got %#v", list)
	}
}

func TestListProviderCandidatesProviderNotFound(t *testing.T) {
	svc, _, _ := newTestModelService(t)
	_, err := svc.ListProviderCandidates(9999)
	if !errors.Is(err, errcode.ErrProviderNotFound) {
		t.Fatalf("expected ErrProviderNotFound, got %v", err)
	}
}

// The list view carries the billing declaration so a price column can price
// an image-billed mapping off its tier table instead of the (inert) per-M
// token slots.
func TestListProviderCandidatesCarriesBillingDeclaration(t *testing.T) {
	providerService, db, client := newTestProviderService(t)
	prov := seedEnabledProviderForModelTest(t, providerService, "billing-view-provider")
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)

	view, err := svc.CreateModel(modeladmin.CreateModelInput{
		Name: "billing-view-model", OutputModalities: []string{model.OutputModalityImage},
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("create image model: %v", err)
	}
	tiers := &model.ImagePricingTiers{Mode: "per_image", DefaultPrice: ptrFloat(0.25)}
	if _, err := svc.CreateModelCandidate(t.Context(), view.ID, modeladmin.CreateCandidateInput{
		ProviderID: prov.ID, ProviderModelName: "billing-view-model",
		InputPrice: ptrFloat(0.3), OutputPrice: ptrFloat(1.2), BillingMode: model.BillingModeImage, ImagePricingTiers: tiers,
	}, time.Now().UTC()); err != nil {
		t.Fatalf("create candidate: %v", err)
	}

	list, err := svc.ListProviderCandidatesWithQueueStates(prov.ID, nil)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected one row, got %+v", list)
	}
	row := list[0]
	if row.BillingMode != model.BillingModeImage {
		t.Fatalf("billing mode not carried, got %q", row.BillingMode)
	}
	if row.ImagePricingTiers == nil || row.ImagePricingTiers.DefaultPrice == nil || *row.ImagePricingTiers.DefaultPrice != 0.25 {
		t.Fatalf("tier table not carried, got %+v", row.ImagePricingTiers)
	}
}

// The provider-scoped view carries the tier price table both video billing
// modes read, so the provider detail page's editor opens on the stored table
// instead of an empty one; a row with no table reads as nil, not an empty
// shell.
func TestProviderCandidateViewCarriesVideoTiers(t *testing.T) {
	providerService, db, client := newTestProviderService(t)
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
	ark := seedProviderWithBaseURL(t, providerService, "video-view-ark", arkBaseURL)

	view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "video-view-model"}, time.Now().UTC())
	if err != nil {
		t.Fatalf("seed model: %v", err)
	}
	table := &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 40, SellPrice: 70},
	}}
	priced, err := svc.CreateModelCandidate(t.Context(), view.ID, modeladmin.CreateCandidateInput{
		ProviderID: ark.ID, ProviderModelName: "video-view-model",
		BillingMode: model.BillingModeVideoToken, VideoPricingTiers: table,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("seed video_token candidate: %v", err)
	}
	// A provider holds one mapping per model, so the tableless row is a second
	// model on the same provider — a plain token row stores no video table.
	other, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "video-view-other-model"}, time.Now().UTC())
	if err != nil {
		t.Fatalf("seed second model: %v", err)
	}
	unpriced, err := svc.CreateModelCandidate(t.Context(), other.ID, modeladmin.CreateCandidateInput{
		ProviderID: ark.ID, ProviderModelName: "video-view-other-model",
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("seed token candidate: %v", err)
	}

	list, err := svc.ListProviderCandidatesWithQueueStates(ark.ID, nil)
	if err != nil {
		t.Fatalf("list candidates: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected both mappings, got %+v", list)
	}
	byID := map[uint]modeladmin.ProviderCandidateView{}
	for _, v := range list {
		byID[v.CandidateID] = v
	}
	got := byID[priced.ID]
	if got.BillingMode != model.BillingModeVideoToken {
		t.Fatalf("billing mode = %q, want video_token", got.BillingMode)
	}
	if got.VideoPricingTiers == nil || len(got.VideoPricingTiers.Tiers) != 1 {
		t.Fatalf("video tier table not carried, got %+v", got.VideoPricingTiers)
	}
	row := got.VideoPricingTiers.Tiers[0]
	if row.Resolution != "720P" || row.PurchasePrice != 40 || row.SellPrice != 70 {
		t.Fatalf("carried tier = %+v, want the stored 720P row verbatim", row)
	}
	if byID[unpriced.ID].VideoPricingTiers != nil {
		t.Fatalf("a token-mode row must read as tableless, got %+v", byID[unpriced.ID].VideoPricingTiers)
	}

	// The wire key the shared frontend reads must stay spelled exactly so:
	// a renamed JSON tag would hand every provider page an empty table while
	// every in-process test still passes.
	wire, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("serialize the view: %v", err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(wire, &payload); err != nil {
		t.Fatalf("deserialize the view: %v", err)
	}
	raw, ok := payload["video_pricing_tiers"]
	if !ok {
		t.Fatalf("wire key video_pricing_tiers missing from %s", wire)
	}
	var tiersOnWire struct {
		Tiers []model.VideoPricingTier `json:"tiers"`
	}
	if err := json.Unmarshal(raw, &tiersOnWire); err != nil {
		t.Fatalf("deserialize the carried table: %v", err)
	}
	if len(tiersOnWire.Tiers) != 1 || tiersOnWire.Tiers[0].Resolution != "720P" || tiersOnWire.Tiers[0].SellPrice != 70 {
		t.Fatalf("wire table = %s, want the stored 720P row under video_pricing_tiers", raw)
	}
}

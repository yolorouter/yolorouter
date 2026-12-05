package modeladmin_test

// The per-million-tokens video billing mode at the service boundary: the
// upstream restriction (only a vendor whose task query reports token usage
// may sell it), the price-table requirement shared with the per-second
// mode, the standard-tier vocabulary both video modes validate against at
// save time, and the switch rule that keeps a stored table from crossing
// the unit boundary silently.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/testutil"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

// arkBaseURL is a provider base the per-million-tokens video mode accepts:
// a host under the one vendor whose task query reports token usage.
const arkBaseURL = "https://ark.cn-beijing.volces.com/api/v3"

func tokenVideoTable() *model.VideoPricingTiers {
	return &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 40, SellPrice: 70},
	}}
}

// The upstream restriction holds on every write path that resolves a
// billing declaration: plain create, test-and-create (which must refuse
// before spending a probe), and the edit path. A non-ark upstream — or a
// provider row that does not exist — is refused with the same sentinel
// the other billing rules use, and the reason names the token half, so
// the admin learns which capability is missing rather than that
// "something" is invalid.
func TestVideoTokenRequiresArkUpstream(t *testing.T) {
	now := time.Now().UTC()

	t.Run("plain create refuses a non-ark upstream", func(t *testing.T) {
		providerService, db, client := newTestProviderService(t)
		svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
		p := seedEnabledProviderForModelTest(t, providerService, "token-non-ark")
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "token-non-ark-model"}, now)
		if err != nil {
			t.Fatalf("seed model: %v", err)
		}
		_, err = svc.CreateModelCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: p.ID, BillingMode: model.BillingModeVideoToken, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("error = %v, want the billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "needs an upstream that reports token usage") {
			t.Fatalf("the refusal must name the missing capability, got: %v", err)
		}
	})

	t.Run("test-and-create refuses before spending a probe", func(t *testing.T) {
		providerService, db, client := newTestProviderService(t)
		svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
		p := seedEnabledProviderForModelTest(t, providerService, "token-tac-non-ark")
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "token-tac-non-ark-model"}, now)
		if err != nil {
			t.Fatalf("seed model: %v", err)
		}
		basicBefore := client.CallCountFor("basic")
		result, err := svc.TestAndCreateCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: p.ID, BillingMode: model.BillingModeVideoToken, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("error = %v, want the billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "needs an upstream that reports token usage") {
			t.Fatalf("the refusal must name the missing capability, got: %v", err)
		}
		if client.CallCountFor("basic") != basicBefore {
			t.Fatalf("the refusal spent %d probe calls", client.CallCountFor("basic")-basicBefore)
		}
		if result != nil {
			t.Fatalf("result = %+v, want nil alongside the refusal", result)
		}
		detail, err := svc.GetModelDetail(view.ID)
		if err != nil {
			t.Fatalf("get model detail: %v", err)
		}
		if len(detail.Candidates) != 0 {
			t.Fatalf("the refused declaration stored %d candidates", len(detail.Candidates))
		}
	})

	t.Run("a missing provider row counts as no usable upstream", func(t *testing.T) {
		_, db, client := newTestProviderService(t)
		svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "token-no-provider"}, now)
		if err != nil {
			t.Fatalf("seed model: %v", err)
		}
		_, err = svc.CreateModelCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: 424242, BillingMode: model.BillingModeVideoToken, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("error = %v, want the billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "needs an upstream that reports token usage") {
			t.Fatalf("the refusal must name the missing capability, got: %v", err)
		}
	})

	t.Run("test-and-create accepts an ark upstream and stores the declaration", func(t *testing.T) {
		providerService, db, client := newTestProviderService(t)
		svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
		p := seedProviderWithBaseURL(t, providerService, "token-tac-ark", arkBaseURL)
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "token-tac-ark-model"}, now)
		if err != nil {
			t.Fatalf("seed model: %v", err)
		}
		result, err := svc.TestAndCreateCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: p.ID, BillingMode: model.BillingModeVideoToken, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("test-and-create on ark upstream: %v", err)
		}
		if !result.Created || result.Candidate == nil {
			t.Fatalf("expected the candidate created, got %+v", result)
		}
		if result.Candidate.BillingMode != model.BillingModeVideoToken {
			t.Fatalf("billing mode = %q, want video_token", result.Candidate.BillingMode)
		}
		stored := loadCandidate(t, db, result.Candidate.ID)
		if stored.BillingMode != model.BillingModeVideoToken {
			t.Fatalf("stored billing mode = %q, want video_token", stored.BillingMode)
		}
		tiers := model.ParseVideoPricingTiers(stored.VideoPricingTiers)
		if tiers == nil || len(tiers.Tiers) != 1 || tiers.Tiers[0].Resolution != "720P" || tiers.Tiers[0].SellPrice != 70 {
			t.Fatalf("stored table = %q, want the submitted 720P row verbatim", stored.VideoPricingTiers)
		}
	})

	t.Run("the edit path refuses a non-ark upstream", func(t *testing.T) {
		providerService, db, client := newTestProviderService(t)
		svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
		p := seedEnabledProviderForModelTest(t, providerService, "token-edit-non-ark")
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "token-edit-non-ark-model"}, now)
		if err != nil {
			t.Fatalf("seed model: %v", err)
		}
		cand, err := svc.CreateModelCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: p.ID, InputPrice: ptrFloat(1), OutputPrice: ptrFloat(2),
		}, now)
		if err != nil {
			t.Fatalf("seed candidate: %v", err)
		}
		mode := model.BillingModeVideoToken
		_, err = svc.UpdateModelCandidate(context.Background(), cand.ID, modeladmin.UpdateCandidateInput{
			BillingMode: &mode, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("error = %v, want the billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "needs an upstream that reports token usage") {
			t.Fatalf("the refusal must name the missing capability, got: %v", err)
		}
	})

	t.Run("an ark upstream is accepted with the table stored verbatim", func(t *testing.T) {
		providerService, db, client := newTestProviderService(t)
		svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
		p := seedProviderWithBaseURL(t, providerService, "token-ark", arkBaseURL)
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "token-ark-model"}, now)
		if err != nil {
			t.Fatalf("seed model: %v", err)
		}
		cand, err := svc.CreateModelCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: p.ID, BillingMode: model.BillingModeVideoToken, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("create on ark upstream: %v", err)
		}
		if cand.BillingMode != model.BillingModeVideoToken {
			t.Fatalf("billing mode = %q, want video_token", cand.BillingMode)
		}
		if !cand.PricesDeclared {
			t.Fatal("a saved tier table is a declared row")
		}
		stored := loadCandidate(t, db, cand.ID)
		if stored.BillingMode != model.BillingModeVideoToken {
			t.Fatalf("stored billing mode = %q, want video_token", stored.BillingMode)
		}
		tiers := model.ParseVideoPricingTiers(stored.VideoPricingTiers)
		if tiers == nil || len(tiers.Tiers) != 1 || tiers.Tiers[0].Resolution != "720P" || tiers.Tiers[0].SellPrice != 70 {
			t.Fatalf("stored table = %q, want the submitted 720P row verbatim", stored.VideoPricingTiers)
		}
	})
}

// The unit-boundary switch rule: per-second and per-million-tokens numbers
// share the table's field names but not their unit, so an edit moving the
// mode across that boundary must carry the new table in the same request —
// inheriting the old one would read a per-second rate as a per-million
// one. Every other switch keeps the documented behavior, and the mappings
// here all stay disabled: the enabled-candidate video rules are a separate
// concern this file does not touch.
func TestVideoBillingModeSwitch(t *testing.T) {
	now := time.Now().UTC()
	providerService, db, client := newTestProviderService(t)
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
	ark := seedProviderWithBaseURL(t, providerService, "switch-ark", arkBaseURL)

	seed := func(t *testing.T, modelName string, mode string, tiers *model.VideoPricingTiers) uint {
		t.Helper()
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: modelName}, now)
		if err != nil {
			t.Fatalf("seed model %s: %v", modelName, err)
		}
		input := modeladmin.CreateCandidateInput{ProviderID: ark.ID, BillingMode: mode, VideoPricingTiers: tiers}
		cand, err := svc.CreateModelCandidate(context.Background(), view.ID, input, now)
		if err != nil {
			t.Fatalf("seed candidate %s: %v", modelName, err)
		}
		return cand.ID
	}
	perSecondTable := func() *model.VideoPricingTiers {
		return &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
			{Resolution: "720P", PurchasePrice: 0.4, SellPrice: 0.6},
		}}
	}

	t.Run("video to video_token without a new table is refused", func(t *testing.T) {
		id := seed(t, "switch-video-to-token-refused", model.BillingModeVideo, perSecondTable())
		mode := model.BillingModeVideoToken
		_, err := svc.UpdateModelCandidate(context.Background(), id, modeladmin.UpdateCandidateInput{
			BillingMode: &mode,
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("error = %v, want the billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "requires a new price table") {
			t.Fatalf("the refusal must name the missing table, got: %v", err)
		}
		stored := loadCandidate(t, db, id)
		if stored.BillingMode != model.BillingModeVideo {
			t.Fatalf("the refused edit must leave the row alone, mode = %q", stored.BillingMode)
		}
	})

	t.Run("video_token back to video without a new table is refused", func(t *testing.T) {
		id := seed(t, "switch-token-to-video-refused", model.BillingModeVideoToken, tokenVideoTable())
		mode := model.BillingModeVideo
		_, err := svc.UpdateModelCandidate(context.Background(), id, modeladmin.UpdateCandidateInput{
			BillingMode: &mode,
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("error = %v, want the billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "requires a new price table") {
			t.Fatalf("the refusal must name the missing table, got: %v", err)
		}
	})

	t.Run("video to video_token with a new table succeeds and declares", func(t *testing.T) {
		id := seed(t, "switch-video-to-token", model.BillingModeVideo, perSecondTable())
		mode := model.BillingModeVideoToken
		result, err := svc.UpdateModelCandidate(context.Background(), id, modeladmin.UpdateCandidateInput{
			BillingMode: &mode, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("switch with a new table: %v", err)
		}
		if result.Candidate.BillingMode != model.BillingModeVideoToken || !result.Candidate.PricesDeclared {
			t.Fatalf("result = mode %q declared %v, want video_token declared", result.Candidate.BillingMode, result.Candidate.PricesDeclared)
		}
		tiers := model.ParseVideoPricingTiers(loadCandidate(t, db, id).VideoPricingTiers)
		if tiers == nil || len(tiers.Tiers) != 1 || tiers.Tiers[0].SellPrice != 70 {
			t.Fatalf("the new table must replace the old, stored %q", loadCandidate(t, db, id).VideoPricingTiers)
		}
	})

	t.Run("token to video_token with a table succeeds", func(t *testing.T) {
		id := seed(t, "switch-token-to-tokenvideo", model.BillingModeToken, nil)
		mode := model.BillingModeVideoToken
		result, err := svc.UpdateModelCandidate(context.Background(), id, modeladmin.UpdateCandidateInput{
			BillingMode: &mode, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("token to video_token with a table: %v", err)
		}
		if result.Candidate.BillingMode != model.BillingModeVideoToken || !result.Candidate.PricesDeclared {
			t.Fatalf("result = mode %q declared %v, want video_token declared", result.Candidate.BillingMode, result.Candidate.PricesDeclared)
		}
	})

	t.Run("video_token to audio with a character price succeeds", func(t *testing.T) {
		id := seed(t, "switch-tokenvideo-to-audio", model.BillingModeVideoToken, tokenVideoTable())
		mode := model.BillingModeAudio
		result, err := svc.UpdateModelCandidate(context.Background(), id, modeladmin.UpdateCandidateInput{
			BillingMode: &mode, AudioUnitPrice: ptrFloat(350),
		}, now)
		if err != nil {
			t.Fatalf("video_token to audio: %v", err)
		}
		if result.Candidate.BillingMode != model.BillingModeAudio || !result.Candidate.PricesDeclared {
			t.Fatalf("result = mode %q declared %v, want audio declared", result.Candidate.BillingMode, result.Candidate.PricesDeclared)
		}
	})
}

// A tier name outside the standard vocabulary is refused at save time on
// both video billing modes alike — one table shape, one validation — the
// refusal names the offending tier so the admin can fix the row instead
// of guessing which name was wrong, and nothing is stored.
func TestNonStandardTierNameIsRejectedOnSave(t *testing.T) {
	now := time.Now().UTC()
	providerService, db, client := newTestProviderService(t)
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
	ark := seedProviderWithBaseURL(t, providerService, "tier-vocab-ark", arkBaseURL)

	badTable := func() *model.VideoPricingTiers {
		return &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
			{Resolution: "768P", PurchasePrice: 1, SellPrice: 2},
		}}
	}

	for _, mode := range []string{model.BillingModeVideo, model.BillingModeVideoToken} {
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: "tier-vocab-" + mode}, now)
		if err != nil {
			t.Fatalf("seed model %s: %v", mode, err)
		}
		_, err = svc.CreateModelCandidate(context.Background(), view.ID, modeladmin.CreateCandidateInput{
			ProviderID: ark.ID, BillingMode: mode, VideoPricingTiers: badTable(),
		}, now)
		if !errors.Is(err, errcode.ErrModelBillingInvalid) {
			t.Fatalf("%s: error = %v, want the billing sentinel", mode, err)
		}
		if !strings.Contains(err.Error(), "768P") {
			t.Fatalf("%s: the refusal must name the offending tier, got: %v", mode, err)
		}
		var count int64
		if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", view.ID).Count(&count).Error; err != nil {
			t.Fatalf("%s: count candidates: %v", mode, err)
		}
		if count != 0 {
			t.Fatalf("%s: the refused declaration stored %d candidates", mode, count)
		}
	}
}

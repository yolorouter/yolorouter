package modeladmin_test

// The video enable rule at the service boundary: on a model whose only
// declared output is video, an ENABLED candidate must bill per second or per
// million tokens of video with at least one priced tier. Every path that can
// flip a row to enabled asserts it — the save paths through the shared
// consistency re-assertion, the status toggle as its own precondition, and a
// retest's first-pass auto-enable (which then records the verdict but leaves
// the row disabled). A model that also serves other outputs is exempt: its
// token-billed mappings price that other traffic.

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/service/provider"
	"github.com/yolorouter/yolorouter/internal/service/providerclient/providerclienttest"
	"github.com/yolorouter/yolorouter/internal/testutil"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

// videoBillingFixture builds the service pair on a fresh SQLite db with two
// enabled providers: one on the ark host (the only upstream video_token may
// bill on) and one on a plain host (fine for token and per-second video).
func videoBillingFixture(t *testing.T, slug string) (*modeladmin.ModelService, *gorm.DB, *providerclienttest.Fake, *provider.ProviderService, *provider.ProviderView, *provider.ProviderView) {
	t.Helper()
	providerService, db, client := newTestProviderService(t)
	svc := modeladmin.NewModelService(db, testutil.ProviderSecrets(), client)
	return svc, db, client, providerService,
		seedProviderWithBaseURL(t, providerService, slug+"-ark", arkBaseURL),
		seedEnabledProviderForModelTest(t, providerService, slug+"-plain")
}

// videoBillingModel creates a video-only model, failing on anything else.
func videoBillingModel(t *testing.T, svc *modeladmin.ModelService, name string) uint {
	t.Helper()
	return consistencyCreateModel(t, svc, modeladmin.CreateModelInput{
		Name: name, OutputModalities: []string{model.OutputModalityVideo},
	})
}

// perSecondVideoTable is a minimal per-second video table that prices.
func perSecondVideoTable() *model.VideoPricingTiers {
	return &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0.4, SellPrice: 0.6},
	}}
}

// seedLegacyVideoCandidate inserts a candidate row directly, for the shapes no
// save path can produce any more — an enabled token-billed mapping on a
// video-only model is exactly the legacy data the rule refuses to let back in
// through an enable, while leaving the stored row itself alone. The sort order
// follows the model's stored rows, so a model carrying several legacy rows
// stays inside the (model, sort_order) uniqueness.
func seedLegacyVideoCandidate(t *testing.T, db *gorm.DB, modelID, providerID uint, upstream string, management, verification int, now time.Time) model.ModelCandidate {
	t.Helper()
	var maxOrder int
	if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", modelID).
		Select("COALESCE(MAX(sort_order), -1)").Scan(&maxOrder).Error; err != nil {
		t.Fatalf("read max sort order: %v", err)
	}
	row := model.ModelCandidate{
		ModelID: modelID, ProviderID: providerID, ProviderModelName: upstream,
		BillingMode:        model.BillingModeToken,
		ManagementStatus:   management,
		VerificationStatus: verification,
		SortOrder:          maxOrder + 1,
		CreatedAt:          now, UpdatedAt: now, PriceUpdatedAt: now,
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("seed legacy candidate: %v", err)
	}
	return row
}

// TestVideoBillingConsistencyRule is the save-path half of the rule: a save
// that would leave (or put) a candidate in the enabled state on a video-only
// model is judged by its billing declaration, with the model and the siblings
// re-read at save time — and a save asking for a disabled row is exempt.
func TestVideoBillingConsistencyRule(t *testing.T) {
	svc, db, client, _, ark, plain := videoBillingFixture(t, "vidbill")
	now := time.Now().UTC()

	t.Run("a token-billed save that asks to enable is refused with the two-part reason", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidbill-token")
		videoProbesBefore := client.CallCountFor("video")
		_, err := svc.TestAndCreateCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidbill-token-real",
			BillingMode:      model.BillingModeToken,
			ManagementStatus: model.ModelCandidateStatusEnabled,
		}, now)
		if !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatalf("error = %v, want the video billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "a video-output model's enabled candidates must bill per second or per million tokens of video with a pricing table") {
			t.Fatalf("the refusal must state the rule, got: %v", err)
		}
		wantSecond := fmt.Sprintf("enabled candidate of provider %d bills %q", plain.ID, model.BillingModeToken)
		if !strings.Contains(err.Error(), wantSecond) {
			t.Fatalf("the refusal must name the candidate and its mode, want %q in: %v", wantSecond, err)
		}
		// The refusal must land before any probe is spent: a save the rules
		// reject regardless of the outcome must not cost upstream requests.
		if got := client.CallCountFor("video") - videoProbesBefore; got != 0 {
			t.Fatalf("a refused save spent %d video probes", got)
		}
		var count int64
		if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", id).Count(&count).Error; err != nil {
			t.Fatalf("count candidates: %v", err)
		}
		if count != 0 {
			t.Fatalf("a refused save stored %d candidates", count)
		}
	})

	t.Run("the same declaration stored disabled succeeds", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidbill-disabled")
		res, err := svc.TestAndCreateCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidbill-disabled-real",
		}, now)
		if err != nil {
			t.Fatalf("a disabled work-in-progress mapping must store: %v", err)
		}
		stored := loadCandidate(t, db, res.Candidate.ID)
		if stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("status = %d, want the row stored disabled", stored.ManagementStatus)
		}
	})

	t.Run("video_token with a price table enables", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidbill-vt")
		res, err := svc.TestAndCreateCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: ark.ID, ProviderModelName: "vidbill-vt-real",
			BillingMode:       model.BillingModeVideoToken,
			VideoPricingTiers: tokenVideoTable(),
			ManagementStatus:  model.ModelCandidateStatusEnabled,
		}, now)
		if err != nil {
			t.Fatalf("a tabled video_token mapping must enable: %v", err)
		}
		if res.Candidate.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("status = %d, want enabled", res.Candidate.ManagementStatus)
		}
	})

	t.Run("a video-mode row whose stored table vanished is refused as having no price table", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidbill-notable")
		// The plain create path stores the row disabled with the table; the
		// wipe below recreates the legacy shape no API path can produce any
		// more — video mode with nothing to price a second with.
		cand, err := svc.CreateModelCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidbill-notable-real",
			BillingMode:       model.BillingModeVideo,
			VideoPricingTiers: perSecondVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("seed disabled video-mode row: %v", err)
		}
		if err := db.Model(&model.ModelCandidate{}).Where("id = ?", cand.ID).Update("video_pricing_tiers", "").Error; err != nil {
			t.Fatalf("wipe tiers: %v", err)
		}
		enabled := model.ModelCandidateStatusEnabled
		_, err = svc.UpdateModelCandidate(t.Context(), cand.ID, modeladmin.UpdateCandidateInput{ManagementStatus: &enabled}, now)
		if !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatalf("error = %v, want the video billing sentinel", err)
		}
		if !strings.Contains(err.Error(), "has no price table") {
			t.Fatalf("the refusal must name the missing table, got: %v", err)
		}
		if stored := loadCandidate(t, db, cand.ID); stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("a refused enable must not persist, got status %d", stored.ManagementStatus)
		}
	})

	t.Run("a model that also serves text bills token freely", func(t *testing.T) {
		id := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{
			Name: "vidbill-mixed", OutputModalities: []string{model.OutputModalityText, model.OutputModalityVideo},
		})
		res, err := svc.TestAndCreateCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidbill-mixed-real",
			ManagementStatus: model.ModelCandidateStatusEnabled,
		}, now)
		if err != nil {
			t.Fatalf("a mixed-output model's token mapping is its text traffic's billing: %v", err)
		}
		if res.Candidate.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("status = %d, want enabled", res.Candidate.ManagementStatus)
		}
	})
}

// TestVideoBillingEnablePaths is the two non-save enable paths. The toggle
// carries the rule as another precondition after its existing verified gate;
// the retest applies it only to the FIRST-pass auto-enable, so a refused
// mapping still records its verdict — the fixture rows sit untested where the
// auto-enable actually fires.
func TestVideoBillingEnablePaths(t *testing.T) {
	svc, db, _, _, ark, plain := videoBillingFixture(t, "vidpath")
	now := time.Now().UTC()

	t.Run("the status toggle refuses a verified token-billed row", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidpath-toggle")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidpath-toggle-real",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusPassed, now)
		err := svc.SetCandidateStatus(row.ID, true, now)
		if !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatalf("error = %v, want the video billing sentinel", err)
		}
		if stored := loadCandidate(t, db, row.ID); stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("a refused enable must not persist, got status %d", stored.ManagementStatus)
		}
	})

	t.Run("the toggle still answers the verification error for an unverified row", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidpath-unverified")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidpath-unverified-real",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusUntested, now)
		err := svc.SetCandidateStatus(row.ID, true, now)
		if !errors.Is(err, errcode.ErrModelCandidateNotVerified) {
			t.Fatalf("error = %v, want the verification gate to answer first", err)
		}
		if errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatal("the billing precondition must not mask the verification gate")
		}
	})

	t.Run("a retest's first pass records the verdict but leaves a token-billed row disabled", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidpath-retest")
		row := seedLegacyVideoCandidate(t, db, id, plain.ID, "vidpath-retest-real",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusUntested, now)
		view, applied, err := svc.RetestModelCandidate(t.Context(), row.ID, now)
		if err != nil {
			t.Fatalf("RetestModelCandidate: %v", err)
		}
		if !applied {
			t.Fatal("expected this run's verdict to be the recorded one")
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed {
			t.Fatalf("verification = %d, want the pass recorded", view.VerificationStatus)
		}
		if view.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("status = %d, want the auto-enable suppressed by the billing rule", view.ManagementStatus)
		}
		stored := loadCandidate(t, db, row.ID)
		if stored.VerificationStatus != model.ModelVerificationStatusPassed || stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("stored = verification %d / status %d, want passed but disabled", stored.VerificationStatus, stored.ManagementStatus)
		}
	})

	t.Run("a video_token mapping with a table enables through both paths", func(t *testing.T) {
		vt := model.BillingModeVideoToken
		// Path (b), the toggle: the row starts verified and token-billed; the
		// edit onto the tabled mode is what makes the flip pass.
		toggleID := videoBillingModel(t, svc, "vidpath-ctrl-toggle")
		toggleRow := seedLegacyVideoCandidate(t, db, toggleID, ark.ID, "vidpath-ctrl-toggle-real",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusPassed, now)
		if _, err := svc.UpdateModelCandidate(t.Context(), toggleRow.ID, modeladmin.UpdateCandidateInput{
			BillingMode: &vt, VideoPricingTiers: tokenVideoTable(),
		}, now); err != nil {
			t.Fatalf("reprice onto video_token: %v", err)
		}
		if err := svc.SetCandidateStatus(toggleRow.ID, true, now); err != nil {
			t.Fatalf("a tabled video_token row must enable through the toggle: %v", err)
		}
		if stored := loadCandidate(t, db, toggleRow.ID); stored.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("status = %d, want enabled", stored.ManagementStatus)
		}

		// Path (c), the retest: an untested row repriced onto the tabled mode
		// is enabled by its first passing probe.
		retestID := videoBillingModel(t, svc, "vidpath-ctrl-retest")
		retestRow := seedLegacyVideoCandidate(t, db, retestID, ark.ID, "vidpath-ctrl-retest-real",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusUntested, now)
		if _, err := svc.UpdateModelCandidate(t.Context(), retestRow.ID, modeladmin.UpdateCandidateInput{
			BillingMode: &vt, VideoPricingTiers: tokenVideoTable(),
		}, now); err != nil {
			t.Fatalf("reprice onto video_token: %v", err)
		}
		view, applied, err := svc.RetestModelCandidate(t.Context(), retestRow.ID, now)
		if err != nil {
			t.Fatalf("RetestModelCandidate: %v", err)
		}
		if !applied {
			t.Fatal("expected this run's verdict to be the recorded one")
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("verdict = verification %d / status %d, want passed and auto-enabled", view.VerificationStatus, view.ManagementStatus)
		}
	})

	t.Run("a text model's toggle is untouched by the rule", func(t *testing.T) {
		id := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{Name: "vidpath-text"})
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidpath-text-real",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusPassed, now)
		if err := svc.SetCandidateStatus(row.ID, true, now); err != nil {
			t.Fatalf("the billing precondition must not bind a non-video model: %v", err)
		}
	})
}

// TestVideoBillingBlocksModelSave is the model-save leg: the save re-asserts
// the whole enabled set, so one legacy token-billed mapping holds the model's
// every save hostage until it is disabled or repriced.
func TestVideoBillingBlocksModelSave(t *testing.T) {
	svc, db, _, _, ark, _ := videoBillingFixture(t, "vidsave")
	now := time.Now().UTC()
	id := videoBillingModel(t, svc, "vidsave-legacy")
	row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidsave-legacy-real",
		model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)

	_, err := svc.UpdateModel(id, modeladmin.UpdateModelInput{Name: "vidsave-legacy-renamed"}, now)
	if !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
		t.Fatalf("error = %v, want the video billing sentinel", err)
	}
	var stored model.Model
	if err := db.Where("id = ?", id).First(&stored).Error; err != nil {
		t.Fatalf("read stored model: %v", err)
	}
	if stored.Name != "vidsave-legacy" {
		t.Fatalf("a refused rename must not persist, got %q", stored.Name)
	}

	// Disabling the offending mapping is the repair the rule itself names as
	// legal; the same save must pass afterwards.
	if err := svc.SetCandidateStatus(row.ID, false, now); err != nil {
		t.Fatalf("disable the legacy mapping: %v", err)
	}
	if _, err := svc.UpdateModel(id, modeladmin.UpdateModelInput{Name: "vidsave-legacy-renamed"}, now); err != nil {
		t.Fatalf("the save must pass once no enabled candidate violates the rule: %v", err)
	}
}

// TestCandidateBlockedByVideoBilling is the view leg: the reason rides the
// same position the enable gate does in the repair order (after the probe,
// before the switch), only on a video-only model — and the single-candidate
// view the edit/retest endpoints answer with must agree with the model detail
// view about the same row.
func TestCandidateBlockedByVideoBilling(t *testing.T) {
	svc, db, _, _, ark, plain := videoBillingFixture(t, "vidblock")
	now := time.Now().UTC()

	t.Run("a legacy token-billed mapping reads unroutable with the reason", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidblock-token")
		seedLegacyVideoCandidate(t, db, id, ark.ID, "vidblock-token-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			t.Fatalf("GetModelDetail: %v", err)
		}
		if len(detail.Candidates) != 1 {
			t.Fatalf("candidates = %d, want the one legacy row", len(detail.Candidates))
		}
		cand := detail.Candidates[0]
		if cand.Routable {
			t.Fatal("a mapping that cannot price a delivered video must read unroutable")
		}
		if cand.BlockedBy != modeladmin.CandidateBlockedByVideoBilling {
			t.Fatalf("blocked_by = %q, want %q", cand.BlockedBy, modeladmin.CandidateBlockedByVideoBilling)
		}
		if detail.RunningStatus != modeladmin.ModelRunningStatusUnavailable {
			t.Fatalf("running status = %q, want the aggregation to count it unroutable", detail.RunningStatus)
		}
	})

	t.Run("a video_token mapping with a table reads routable", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidblock-vt")
		if _, err := svc.TestAndCreateCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: ark.ID, ProviderModelName: "vidblock-vt-real",
			BillingMode:       model.BillingModeVideoToken,
			VideoPricingTiers: tokenVideoTable(),
			ManagementStatus:  model.ModelCandidateStatusEnabled,
		}, now); err != nil {
			t.Fatalf("seed tabled video_token row: %v", err)
		}
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			t.Fatalf("GetModelDetail: %v", err)
		}
		cand := detail.Candidates[0]
		if !cand.Routable || cand.BlockedBy != "" {
			t.Fatalf("routable = %v / blocked_by = %q, want a tabled video mapping routable", cand.Routable, cand.BlockedBy)
		}
		if detail.RunningStatus != modeladmin.ModelRunningStatusAvailable {
			t.Fatalf("running status = %q, want available", detail.RunningStatus)
		}
	})

	t.Run("a text-and-video model's token mapping does not carry the reason", func(t *testing.T) {
		id := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{
			Name: "vidblock-mixed", OutputModalities: []string{model.OutputModalityText, model.OutputModalityVideo},
		})
		seedLegacyVideoCandidate(t, db, id, plain.ID, "vidblock-mixed-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			t.Fatalf("GetModelDetail: %v", err)
		}
		cand := detail.Candidates[0]
		if !cand.Routable || cand.BlockedBy != "" {
			t.Fatalf("routable = %v / blocked_by = %q, want a mixed-output model's token mapping routable", cand.Routable, cand.BlockedBy)
		}
	})

	t.Run("the reason keeps the repair order: probe first, billing second, switch last", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidblock-order")
		seedLegacyVideoCandidate(t, db, id, ark.ID, "vidblock-order-unverified",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusUntested, now)
		seedLegacyVideoCandidate(t, db, id, plain.ID, "vidblock-order-verified",
			model.ModelCandidateStatusDisabled, model.ModelVerificationStatusPassed, now)
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			t.Fatalf("GetModelDetail: %v", err)
		}
		byName := make(map[string]modeladmin.CandidateView, len(detail.Candidates))
		for _, c := range detail.Candidates {
			byName[c.ProviderModelName] = c
		}
		// A row that has not passed its probe reports that: running the probe
		// is the repair before the reprice.
		if got := byName["vidblock-order-unverified"].BlockedBy; got != modeladmin.CandidateBlockedByUnverified {
			t.Fatalf("unverified row blocked_by = %q, want %q — the probe comes before the billing repair", got, modeladmin.CandidateBlockedByUnverified)
		}
		// A verified row with a passing probe but a refused billing reports the
		// billing: the reprice is the repair before the switch.
		if got := byName["vidblock-order-verified"].BlockedBy; got != modeladmin.CandidateBlockedByVideoBilling {
			t.Fatalf("verified token-billed row blocked_by = %q, want %q — the reprice comes before the switch", got, modeladmin.CandidateBlockedByVideoBilling)
		}
	})

	t.Run("the single-candidate view agrees with the model detail view", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidblock-agree")
		row := seedLegacyVideoCandidate(t, db, id, plain.ID, "vidblock-agree-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			t.Fatalf("GetModelDetail: %v", err)
		}
		// The retest endpoint answers with the single-candidate view; its
		// re-confirming pass changes nothing about the billing refusal, so
		// both views must report the same reason for the same row.
		view, _, err := svc.RetestModelCandidate(t.Context(), row.ID, now)
		if err != nil {
			t.Fatalf("RetestModelCandidate: %v", err)
		}
		if view.BlockedBy != detail.Candidates[0].BlockedBy || view.Routable != detail.Candidates[0].Routable {
			t.Fatalf("single view = routable %v / %q, list view = routable %v / %q — the two views disagree",
				view.Routable, view.BlockedBy, detail.Candidates[0].Routable, detail.Candidates[0].BlockedBy)
		}
		if view.BlockedBy != modeladmin.CandidateBlockedByVideoBilling {
			t.Fatalf("blocked_by = %q, want %q", view.BlockedBy, modeladmin.CandidateBlockedByVideoBilling)
		}
	})
}

// TestUnroutableVideoCandidateOperations is the rule's reach: only the
// operations that make a mapping become or stay enabled are refused. Editing
// the billing onto a tabled video mode, disabling, deleting and retesting a
// legacy token-billed row all stay legal — the row already cannot route, and
// none of those operations can make it route.
func TestUnroutableVideoCandidateOperations(t *testing.T) {
	svc, db, _, _, ark, _ := videoBillingFixture(t, "vidops")
	now := time.Now().UTC()
	vt := model.BillingModeVideoToken

	t.Run("editing the billing onto a tabled video mode succeeds", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidops-edit")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidops-edit-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		result, err := svc.UpdateModelCandidate(t.Context(), row.ID, modeladmin.UpdateCandidateInput{
			BillingMode: &vt, VideoPricingTiers: tokenVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("the repair edit must pass: %v", err)
		}
		if result.Candidate.BillingMode != model.BillingModeVideoToken || result.Candidate.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("result = mode %q / status %d, want the tabled mode kept enabled", result.Candidate.BillingMode, result.Candidate.ManagementStatus)
		}
		if !result.Candidate.Routable {
			t.Fatal("the repaired mapping must read routable")
		}
	})

	t.Run("an edit that keeps the row token-billed and enabled is refused", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidops-keep")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidops-keep-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		price := 3.0
		_, err := svc.UpdateModelCandidate(t.Context(), row.ID, modeladmin.UpdateCandidateInput{InputPrice: &price}, now)
		if !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatalf("error = %v, want the video billing sentinel", err)
		}
		if stored := loadCandidate(t, db, row.ID); stored.InputPrice != 0 {
			t.Fatalf("a refused edit must not persist, got input price %v", stored.InputPrice)
		}
	})

	t.Run("disabling a legacy row succeeds", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidops-disable")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidops-disable-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		if err := svc.SetCandidateStatus(row.ID, false, now); err != nil {
			t.Fatalf("disable: %v", err)
		}
		if stored := loadCandidate(t, db, row.ID); stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("status = %d, want disabled", stored.ManagementStatus)
		}
	})

	t.Run("deleting a legacy row succeeds", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidops-delete")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidops-delete-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		if err := svc.DeleteModelCandidate(row.ID); err != nil {
			t.Fatalf("delete: %v", err)
		}
		var count int64
		if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", id).Count(&count).Error; err != nil {
			t.Fatalf("count: %v", err)
		}
		if count != 0 {
			t.Fatalf("the deleted row left %d candidates", count)
		}
	})

	t.Run("retesting a legacy row succeeds and leaves its state alone", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidops-retest")
		row := seedLegacyVideoCandidate(t, db, id, ark.ID, "vidops-retest-real",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		view, applied, err := svc.RetestModelCandidate(t.Context(), row.ID, now)
		if err != nil {
			t.Fatalf("retest: %v", err)
		}
		if !applied {
			t.Fatal("expected this run's verdict to be the recorded one")
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("verdict = verification %d / status %d, want the re-confirming pass to leave the row alone", view.VerificationStatus, view.ManagementStatus)
		}
	})
}

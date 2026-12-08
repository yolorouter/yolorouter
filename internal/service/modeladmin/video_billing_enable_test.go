package modeladmin_test

// The video enable rule at the service boundary: on a model whose only
// declared output is video, an ENABLED candidate must bill per second or per
// million tokens of video with at least one priced tier. The rule binds the
// save paths through the shared consistency re-assertion, the status toggle
// as its own precondition, and every flow that can honor an enable outside a
// save: a retest's first-pass auto-enable and its armed mode, the queue's
// probe commit and its already-passed fulfill, a discarded verdict's
// recommit, and the probe an edit triggers — and once more after a probe,
// before its verdict commits, for a model that turned video-only while the
// probe was upstream. A refused armed promise is
// revoked outright while the verdict still records; a refused plain enable
// leaves the row untouched. A model that also serves other outputs is exempt:
// its token-billed mappings price that other traffic.

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/service/provider"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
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

// videoCandidateSeed describes a directly-inserted candidate row: the shapes
// no save path can produce any more (an enabled token-billed mapping on a
// video-only model) plus the armed shapes only the import can produce.
type videoCandidateSeed struct {
	providerID   uint
	upstream     string
	billingMode  string
	tiers        *model.VideoPricingTiers
	management   int
	verification int
	// armed seeds the import's standing auto-enable promise, aligned with the
	// row clock the way the import writes it (ArmedAt = UpdatedAt).
	armed bool
}

// seedVideoCandidate inserts a candidate row directly. The sort order follows
// the model's stored rows, so a model carrying several seeded rows stays
// inside the (model, sort_order) uniqueness.
func seedVideoCandidate(t *testing.T, db *gorm.DB, modelID uint, seed videoCandidateSeed, now time.Time) model.ModelCandidate {
	t.Helper()
	var maxOrder int
	if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", modelID).
		Select("COALESCE(MAX(sort_order), -1)").Scan(&maxOrder).Error; err != nil {
		t.Fatalf("read max sort order: %v", err)
	}
	row := model.ModelCandidate{
		ModelID: modelID, ProviderID: seed.providerID, ProviderModelName: seed.upstream,
		BillingMode:        seed.billingMode,
		ManagementStatus:   seed.management,
		VerificationStatus: seed.verification,
		SortOrder:          maxOrder + 1,
		CreatedAt:          now, UpdatedAt: now, PriceUpdatedAt: now,
	}
	if seed.tiers != nil {
		out, err := model.MarshalVideoPricingTiers(seed.tiers)
		if err != nil {
			t.Fatalf("marshal tiers: %v", err)
		}
		row.VideoPricingTiers = out
	}
	if seed.armed {
		row.AutoEnableOnPass = true
		row.ArmedAt = &now
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
	return row
}

// seedLegacyVideoCandidate inserts a token-billed candidate row directly, for
// the legacy shapes no save path can produce any more — an enabled token-billed
// mapping on a video-only model is exactly the legacy data the rule refuses to
// let back in through an enable, while leaving the stored row itself alone.
func seedLegacyVideoCandidate(t *testing.T, db *gorm.DB, modelID, providerID uint, upstream string, management, verification int, now time.Time) model.ModelCandidate {
	t.Helper()
	return seedVideoCandidate(t, db, modelID, videoCandidateSeed{
		providerID: providerID, upstream: upstream,
		billingMode: model.BillingModeToken,
		management:  management, verification: verification,
	}, now)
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
		if !strings.Contains(err.Error(), "a video-output model's enabled candidates must bill per second or per million tokens of video") {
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
		if !errors.Is(err, errcode.ErrModelVideoBillingPriceTableMissing) {
			t.Fatalf("error = %v, want the price-table sentinel", err)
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

	t.Run("the plain create path refuses an enable request too, and accepts a tabled one", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidbill-plain")
		_, err := svc.CreateModelCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidbill-plain-real",
			BillingMode:      model.BillingModeToken,
			ManagementStatus: model.ModelCandidateStatusEnabled,
		}, now)
		if !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatalf("error = %v, want the video billing sentinel", err)
		}
		var count int64
		if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", id).Count(&count).Error; err != nil {
			t.Fatalf("count candidates: %v", err)
		}
		if count != 0 {
			t.Fatalf("a refused create stored %d candidates", count)
		}
		// The same provider is free again (nothing was stored), and a tabled
		// declaration sails through the same assertion and lands enabled.
		cand, err := svc.CreateModelCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidbill-plain-real",
			BillingMode:       model.BillingModeVideo,
			VideoPricingTiers: perSecondVideoTable(),
			ManagementStatus:  model.ModelCandidateStatusEnabled,
		}, now)
		if err != nil {
			t.Fatalf("a tabled enable request must pass: %v", err)
		}
		if cand.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("status = %d, want enabled", cand.ManagementStatus)
		}
	})
}

// TestVideoBillingEmptyTableLegacyRow pins the rule's reading of a stored
// table that parses but prices nothing — the empty tier list. No save path
// stores that shape any more (a video mode is saved only with at least one
// tier), so it can only be old data or a direct database edit; the rule
// reads the stored table exactly as every reader will, so such a row is "no
// price table" on the toggle, in the view, and for its model's save.
func TestVideoBillingEmptyTableLegacyRow(t *testing.T) {
	svc, db, _, _, ark, plain := videoBillingFixture(t, "vidempty")
	now := time.Now().UTC()
	// seedEmptyTable stores a video-mode row through the normal save, then
	// swaps its table for the empty list the way only a direct write can.
	seedEmptyTable := func(t *testing.T, modelID uint, providerID uint, upstream, billingMode string, management int) model.ModelCandidate {
		t.Helper()
		row, err := svc.CreateModelCandidate(t.Context(), modelID, modeladmin.CreateCandidateInput{
			ProviderID: providerID, ProviderModelName: upstream,
			BillingMode:       billingMode,
			VideoPricingTiers: perSecondVideoTable(),
		}, now)
		if err != nil {
			t.Fatalf("seed a video-mode row: %v", err)
		}
		// Passed, so the toggle's verified gate lets the billing rule speak.
		if err := db.Model(&model.ModelCandidate{}).Where("id = ?", row.ID).
			UpdateColumns(map[string]interface{}{
				"video_pricing_tiers": `{"tiers":[]}`,
				"management_status":   management,
				"verification_status": model.ModelVerificationStatusPassed,
			}).Error; err != nil {
			t.Fatalf("swap in the empty table: %v", err)
		}
		return loadCandidate(t, db, row.ID)
	}

	t.Run("the toggle refuses it as having no price table and the view names the reason", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidempty-toggle")
		row := seedEmptyTable(t, id, ark.ID, "vidempty-toggle-real", model.BillingModeVideoToken, model.ModelCandidateStatusDisabled)
		err := svc.SetCandidateStatus(row.ID, true, now)
		if !errors.Is(err, errcode.ErrModelVideoBillingPriceTableMissing) || !strings.Contains(err.Error(), "has no price table") {
			t.Fatalf("error = %v, want the price-table sentinel naming the missing table", err)
		}
		if stored := loadCandidate(t, db, row.ID); stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("a refused enable must not persist, got status %d", stored.ManagementStatus)
		}
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			t.Fatalf("GetModelDetail: %v", err)
		}
		if cand := detail.Candidates[0]; cand.Routable || cand.BlockedBy != modeladmin.CandidateBlockedByVideoBilling {
			t.Fatalf("routable = %v / blocked_by = %q, want unroutable with the video billing reason", cand.Routable, cand.BlockedBy)
		}
	})

	t.Run("an enabled one blocks its model's save until it is disabled", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidempty-save")
		row := seedEmptyTable(t, id, plain.ID, "vidempty-save-real", model.BillingModeVideo, model.ModelCandidateStatusEnabled)
		if _, err := svc.UpdateModel(id, modeladmin.UpdateModelInput{Name: "vidempty-save-renamed"}, now); !errors.Is(err, errcode.ErrModelVideoBillingPriceTableMissing) {
			t.Fatalf("model save = %v, want the price-table sentinel", err)
		}
		if err := svc.SetCandidateStatus(row.ID, false, now); err != nil {
			t.Fatalf("disable the row: %v", err)
		}
		if _, err := svc.UpdateModel(id, modeladmin.UpdateModelInput{Name: "vidempty-save-renamed"}, now); err != nil {
			t.Fatalf("model save after the disable: %v", err)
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

	t.Run("the toggle judges only the flipped row, never the siblings", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidpath-siblings")
		// A legacy violating row stays enabled on the model; the toggle must
		// not turn that fact into a refusal for a compliant sibling — the
		// toggle is not a candidate save, so no sibling re-assertion runs.
		seedLegacyVideoCandidate(t, db, id, plain.ID, "vidpath-siblings-violating",
			model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed, now)
		compliant := seedVideoCandidate(t, db, id, videoCandidateSeed{
			providerID: ark.ID, upstream: "vidpath-siblings-compliant",
			billingMode: model.BillingModeVideoToken, tiers: tokenVideoTable(),
			management:   model.ModelCandidateStatusDisabled,
			verification: model.ModelVerificationStatusPassed,
		}, now)
		if err := svc.SetCandidateStatus(compliant.ID, true, now); err != nil {
			t.Fatalf("a compliant sibling must enable regardless of the violating one: %v", err)
		}
		if stored := loadCandidate(t, db, compliant.ID); stored.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("status = %d, want enabled", stored.ManagementStatus)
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

// TestVideoBillingArmedEnable is the import-promise leg of the rule: the
// import only arms rows whose model serves neither image nor video, but the
// model's declaration can change afterwards — and every flow that would honor
// a standing promise (an armed retest, the queue's probe commit, startup
// recovery's fulfill, a discarded verdict's recommit, the probe an edit
// triggers) must judge the promise against the CURRENT declaration. A refusal
// revokes the promise outright — it was made for a token-billed text model
// and cannot be honored — while the verdict still records and the row keeps
// its management state; leaving the promise armed would make startup recovery
// re-dispatch the row on every restart and let it flip itself on the moment
// an admin fixes the price table.
func TestVideoBillingArmedEnable(t *testing.T) {
	svc, db, client, providerService, ark, plain := videoBillingFixture(t, "vidarm")
	now := time.Now().UTC()

	// armByTextImport imports a text model with token prices — the exact
	// shape the import leaves its standing promise on.
	armByTextImport := func(t *testing.T, upstream string) modeladmin.ImportItemResult {
		t.Helper()
		item := importRow(t, svc, plain.ID, modeladmin.ImportModelItem{
			ProviderModelName: upstream, InputPrice: ptrFloat(1), OutputPrice: ptrFloat(2),
		})
		if item.Status != modeladmin.ImportStatusCreated {
			t.Fatalf("import status = %q, want created (%+v)", item.Status, item)
		}
		if stored := loadCandidate(t, db, item.CandidateID); !stored.AutoEnableOnPass {
			t.Fatalf("the import must arm a priced text row, got %+v", stored)
		}
		return item
	}

	// modelToVideoOnly flips an imported model's output declaration to
	// video-only. The save passes: the rules bind enabled candidates, and the
	// armed row sits disabled.
	modelToVideoOnly := func(t *testing.T, modelID uint) {
		t.Helper()
		var stored model.Model
		if err := db.Where("id = ?", modelID).First(&stored).Error; err != nil {
			t.Fatalf("read imported model: %v", err)
		}
		if _, err := svc.UpdateModel(modelID, modeladmin.UpdateModelInput{
			Name: stored.Name, OutputModalitiesSet: true,
			OutputModalities: []string{model.OutputModalityVideo},
		}, now); err != nil {
			t.Fatalf("flip the model to video-only: %v", err)
		}
	}

	t.Run("an armed retest records the pass and revokes the promise", func(t *testing.T) {
		item := armByTextImport(t, "vidarm-failed-round")
		// A failed round comes first: the chat probe fails, and the promise
		// survives it (an auth failure is an inconclusive verdict — no
		// evidence either way — so the row stays untested with the promise
		// intact).
		client.Result = providerclient.TestResult{Outcome: providerclient.TestAuthFailed}
		defer func() { client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess} }()
		if err := svc.ProbeQueuedCandidate(t.Context(), item.CandidateID, now); err != nil {
			t.Fatalf("queue probe: %v", err)
		}
		failed := loadCandidate(t, db, item.CandidateID)
		if failed.VerificationStatus == model.ModelVerificationStatusPassed || !failed.AutoEnableOnPass {
			t.Fatalf("after the failed round = verification %d / armed %v, want unproven but still armed",
				failed.VerificationStatus, failed.AutoEnableOnPass)
		}
		armedAtBefore := failed.ArmedAt

		modelToVideoOnly(t, item.ModelID)
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		view, applied, err := svc.RetestModelCandidate(t.Context(), item.CandidateID, now)
		if err != nil {
			t.Fatalf("armed retest: %v", err)
		}
		if !applied {
			t.Fatal("expected this run's verdict to be the recorded one")
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				view.VerificationStatus, view.ManagementStatus)
		}
		stored := loadCandidate(t, db, item.CandidateID)
		if stored.AutoEnableOnPass {
			t.Fatal("the refused promise must be revoked, not left armed")
		}
		if !stored.ArmedAt.Equal(*armedAtBefore) {
			t.Fatal("a rule revocation must not touch armed_at")
		}
	})

	t.Run("the queue's armed commit refuses the same way", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		item := armByTextImport(t, "vidarm-queue")
		armedAtBefore := loadCandidate(t, db, item.CandidateID).ArmedAt

		modelToVideoOnly(t, item.ModelID)
		if err := svc.ProbeQueuedCandidate(t.Context(), item.CandidateID, now); err != nil {
			t.Fatalf("queue probe: %v", err)
		}
		stored := loadCandidate(t, db, item.CandidateID)
		if stored.VerificationStatus != model.ModelVerificationStatusPassed || stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				stored.VerificationStatus, stored.ManagementStatus)
		}
		if stored.AutoEnableOnPass {
			t.Fatal("the refused promise must be revoked")
		}
		if !stored.ArmedAt.Equal(*armedAtBefore) {
			t.Fatal("a rule revocation must not touch armed_at")
		}
	})

	// A model can turn video-only WHILE a probe is upstream. Every path that
	// commits an enable with a verdict judges the declaration after the probe,
	// not only when the run starts — the retest's gates sit after its probe,
	// and the shared probe-and-commit path re-judges its enable legs once the
	// verdict is in — and each expects the outcome a refusal seen up front
	// produces: the verdict records, the row stays disabled, and a promise is
	// revoked.
	t.Run("the model turning video-only during the queue's probe withholds the enable", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		item := armByTextImport(t, "vidarm-midprobe-queue")
		client.SideEffect = func() { modelToVideoOnly(t, item.ModelID) }
		defer func() { client.SideEffect = nil }()
		if err := svc.ProbeQueuedCandidate(t.Context(), item.CandidateID, now); err != nil {
			t.Fatalf("queue probe: %v", err)
		}
		stored := loadCandidate(t, db, item.CandidateID)
		if stored.VerificationStatus != model.ModelVerificationStatusPassed || stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				stored.VerificationStatus, stored.ManagementStatus)
		}
		if stored.AutoEnableOnPass {
			t.Fatal("the promise the probe outran must be revoked, not left armed")
		}
	})

	t.Run("the model turning video-only during an armed retest withholds the enable", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		item := armByTextImport(t, "vidarm-midprobe-retest")
		client.SideEffect = func() { modelToVideoOnly(t, item.ModelID) }
		defer func() { client.SideEffect = nil }()
		view, applied, err := svc.RetestModelCandidate(t.Context(), item.CandidateID, now)
		if err != nil || !applied {
			t.Fatalf("armed retest: applied=%v err=%v", applied, err)
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				view.VerificationStatus, view.ManagementStatus)
		}
		if stored := loadCandidate(t, db, item.CandidateID); stored.AutoEnableOnPass {
			t.Fatal("the promise the probe outran must be revoked, not left armed")
		}
	})

	t.Run("the model turning video-only during a first-pass retest withholds the auto-enable", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		// An unarmed, never-proven token-billed row on a text model: its
		// first pass would enable it through the explicit leg.
		textID := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{Name: "vidarm-midprobe-first"})
		row := seedVideoCandidate(t, db, textID, videoCandidateSeed{
			providerID: plain.ID, upstream: "vidarm-midprobe-first-real",
			billingMode: model.BillingModeToken,
			management:  model.ModelCandidateStatusDisabled, verification: model.ModelVerificationStatusUntested,
		}, now)
		client.SideEffect = func() { modelToVideoOnly(t, textID) }
		defer func() { client.SideEffect = nil }()
		view, applied, err := svc.RetestModelCandidate(t.Context(), row.ID, now)
		if err != nil || !applied {
			t.Fatalf("first-pass retest: applied=%v err=%v", applied, err)
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				view.VerificationStatus, view.ManagementStatus)
		}
	})

	t.Run("the model turning video-only during a create's probe withholds the requested enable", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		textID := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{Name: "vidarm-midprobe-create"})
		client.SideEffect = func() { modelToVideoOnly(t, textID) }
		defer func() { client.SideEffect = nil }()
		res, err := svc.CreateModelCandidate(t.Context(), textID, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidarm-midprobe-create-real",
			BillingMode:      model.BillingModeToken,
			ManagementStatus: model.ModelCandidateStatusEnabled,
		}, now)
		if err != nil {
			t.Fatalf("create with enable: %v", err)
		}
		stored := loadCandidate(t, db, res.ID)
		if stored.VerificationStatus != model.ModelVerificationStatusPassed || stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				stored.VerificationStatus, stored.ManagementStatus)
		}
	})

	t.Run("the model turning video-only during a test-and-create probe lands the row disabled with its verdict", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		// This path has no row to re-judge while the probe is upstream — the
		// row is inserted only once the verdict is in — so the enable it was
		// asked for is judged again right before that insert.
		textID := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{Name: "vidarm-midprobe-testcreate"})
		client.SideEffect = func() { modelToVideoOnly(t, textID) }
		defer func() { client.SideEffect = nil }()
		res, err := svc.TestAndCreateCandidate(t.Context(), textID, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidarm-midprobe-testcreate-real",
			BillingMode:      model.BillingModeToken,
			ManagementStatus: model.ModelCandidateStatusEnabled,
		}, now)
		if err != nil || !res.Created {
			t.Fatalf("test-and-create with enable: created=%v err=%v", res.Created, err)
		}
		stored := loadCandidate(t, db, res.Candidate.ID)
		if stored.VerificationStatus != model.ModelVerificationStatusPassed || stored.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				stored.VerificationStatus, stored.ManagementStatus)
		}
	})

	t.Run("a re-judge that cannot read the model fails the call and stores nothing", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		// From the probe onward the next read of a model fails once, standing
		// in for a transient database fault at the moment the requested enable
		// is judged again. That judgment cannot be made, so the call fails with
		// that error and nothing is stored — neither an enabled row nor a
		// disabled one carrying a verdict nobody asked for.
		textID := consistencyCreateModel(t, svc, modeladmin.CreateModelInput{Name: "vidarm-midprobe-blip"})
		blip := errors.New("transient read blip")
		var armed, readFailed atomic.Bool
		if err := db.Callback().Query().Before("gorm:query").Register("test:fail-the-rejudge-read", func(tx *gorm.DB) {
			if _, isModel := tx.Statement.Dest.(*model.Model); !isModel || !armed.Load() {
				return
			}
			if !readFailed.CompareAndSwap(false, true) {
				return
			}
			_ = tx.AddError(blip)
		}); err != nil {
			t.Fatalf("register query fault: %v", err)
		}
		defer func() {
			if err := db.Callback().Query().Remove("test:fail-the-rejudge-read"); err != nil {
				t.Fatalf("remove query fault: %v", err)
			}
		}()
		client.SideEffect = func() { armed.Store(true) }
		defer func() { client.SideEffect = nil }()
		res, err := svc.TestAndCreateCandidate(t.Context(), textID, modeladmin.CreateCandidateInput{
			ProviderID: plain.ID, ProviderModelName: "vidarm-midprobe-blip-real",
			BillingMode:      model.BillingModeToken,
			ManagementStatus: model.ModelCandidateStatusEnabled,
		}, now)
		if !errors.Is(err, blip) {
			t.Fatalf("an enable that could not be judged again must fail the call with the read's error, got created=%v err=%v",
				res != nil && res.Created, err)
		}
		if !readFailed.Load() {
			t.Fatal("the fault never fired: no model read reached the re-judge after the probe")
		}
		var stored int64
		if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", textID).Count(&stored).Error; err != nil {
			t.Fatalf("count candidates: %v", err)
		}
		if stored != 0 {
			t.Fatalf("%d candidate row(s) stored for an enable that could not be judged, want none", stored)
		}
	})

	t.Run("startup recovery settles an already-passed armed row without enabling", func(t *testing.T) {
		id := videoBillingModel(t, svc, "vidarm-recovery")
		row := seedVideoCandidate(t, db, id, videoCandidateSeed{
			providerID: plain.ID, upstream: "vidarm-recovery-real",
			billingMode: model.BillingModeToken,
			management:  model.ModelCandidateStatusDisabled, verification: model.ModelVerificationStatusPassed,
			armed: true,
		}, now)
		armedAtBefore := row.ArmedAt
		videoBefore := client.CallCountFor("video")
		if err := svc.ProbeQueuedCandidate(t.Context(), row.ID, now); err != nil {
			t.Fatalf("queue fulfill: %v", err)
		}
		if got := client.CallCountFor("video") - videoBefore; got != 0 {
			t.Fatalf("the refused fulfill must settle without a probe, spent %d", got)
		}
		stored := loadCandidate(t, db, row.ID)
		if stored.ManagementStatus != model.ModelCandidateStatusDisabled || stored.AutoEnableOnPass {
			t.Fatalf("after recovery = status %d / armed %v, want disabled with the promise revoked",
				stored.ManagementStatus, stored.AutoEnableOnPass)
		}
		if !stored.ArmedAt.Equal(*armedAtBefore) {
			t.Fatal("a rule revocation must not touch armed_at")
		}
	})

	t.Run("a discarded armed verdict re-lands without the enable", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		item := armByTextImport(t, "vidarm-recommit")
		modelToVideoOnly(t, item.ModelID)
		armedAtBefore := loadCandidate(t, db, item.CandidateID).ArmedAt

		// A concurrent non-probe write advances the row's token while the
		// probe is upstream; the first commit misses and the verdict re-lands
		// through the recommit path — still without the enable.
		client.SideEffect = func() {
			if err := db.Model(&model.ModelCandidate{}).Where("id = ?", item.CandidateID).
				UpdateColumns(map[string]interface{}{"last_probe_run_id": "admin-write", "updated_at": now}).Error; err != nil {
				t.Errorf("side-effect write: %v", err)
			}
		}
		defer func() { client.SideEffect = nil }()

		view, applied, err := svc.RetestModelCandidate(t.Context(), item.CandidateID, now)
		if err != nil {
			t.Fatalf("retest through the recommit: %v", err)
		}
		if !applied {
			t.Fatal("expected the re-landed verdict to count as applied")
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusDisabled {
			t.Fatalf("verdict = verification %d / status %d, want the pass recorded, the row disabled",
				view.VerificationStatus, view.ManagementStatus)
		}
		stored := loadCandidate(t, db, item.CandidateID)
		if stored.AutoEnableOnPass {
			t.Fatal("the refused promise must be revoked")
		}
		if !stored.ArmedAt.Equal(*armedAtBefore) {
			t.Fatal("a rule revocation must not touch armed_at")
		}
	})

	t.Run("a compliant promise is still honored: the queue fulfills and the retest enables", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		// Startup recovery's contrast: an aligned, tabled, already-passed row
		// is fulfilled without a probe.
		fulfilID := videoBillingModel(t, svc, "vidarm-ctrl-fulfill")
		fulfilRow := seedVideoCandidate(t, db, fulfilID, videoCandidateSeed{
			providerID: ark.ID, upstream: "vidarm-ctrl-fulfill-real",
			billingMode: model.BillingModeVideoToken, tiers: tokenVideoTable(),
			management:   model.ModelCandidateStatusDisabled,
			verification: model.ModelVerificationStatusPassed,
			armed:        true,
		}, now)
		if err := svc.ProbeQueuedCandidate(t.Context(), fulfilRow.ID, now); err != nil {
			t.Fatalf("queue fulfill: %v", err)
		}
		if stored := loadCandidate(t, db, fulfilRow.ID); stored.ManagementStatus != model.ModelCandidateStatusEnabled || stored.AutoEnableOnPass {
			t.Fatalf("after fulfill = status %d / armed %v, want enabled with the promise consumed",
				stored.ManagementStatus, stored.AutoEnableOnPass)
		}

		// The armed retest's contrast: a first pass enables a tabled row.
		retestID := videoBillingModel(t, svc, "vidarm-ctrl-retest")
		retestRow := seedVideoCandidate(t, db, retestID, videoCandidateSeed{
			providerID: ark.ID, upstream: "vidarm-ctrl-retest-real",
			billingMode: model.BillingModeVideoToken, tiers: tokenVideoTable(),
			management:   model.ModelCandidateStatusDisabled,
			verification: model.ModelVerificationStatusUntested,
			armed:        true,
		}, now)
		view, applied, err := svc.RetestModelCandidate(t.Context(), retestRow.ID, now)
		if err != nil || !applied {
			t.Fatalf("armed retest: applied=%v err=%v", applied, err)
		}
		if view.VerificationStatus != model.ModelVerificationStatusPassed || view.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("verdict = verification %d / status %d, want passed and auto-enabled",
				view.VerificationStatus, view.ManagementStatus)
		}
	})

	t.Run("the edit path's probe honors a compliant promise, and a violating one is refused at the save", func(t *testing.T) {
		client.Result = providerclient.TestResult{Outcome: providerclient.TestSuccess}
		id := videoBillingModel(t, svc, "vidarm-edit")
		row := seedVideoCandidate(t, db, id, videoCandidateSeed{
			providerID: ark.ID, upstream: "vidarm-edit-real",
			billingMode: model.BillingModeVideoToken, tiers: tokenVideoTable(),
			management:   model.ModelCandidateStatusDisabled,
			verification: model.ModelVerificationStatusPassed,
			armed:        true,
		}, now)
		enabled := model.ModelCandidateStatusEnabled
		result, err := svc.UpdateModelCandidate(t.Context(), row.ID, modeladmin.UpdateCandidateInput{ManagementStatus: &enabled}, now)
		if err != nil {
			t.Fatalf("an enable edit on a compliant armed row: %v", err)
		}
		if result.Candidate.ManagementStatus != model.ModelCandidateStatusEnabled {
			t.Fatalf("status = %d, want the armed commit to fulfill the promise", result.Candidate.ManagementStatus)
		}
		if stored := loadCandidate(t, db, row.ID); stored.AutoEnableOnPass {
			t.Fatal("a fulfilled promise must be consumed")
		}

		// The refusing arm of this path is unreachable through the API: an
		// enable-requesting edit on a violating row hits the save assertion
		// before any probe. Pinned here so a future relaxation of the
		// assertion cannot silently reopen the armed hole.
		refusedID := videoBillingModel(t, svc, "vidarm-edit-refused")
		violating := seedVideoCandidate(t, db, refusedID, videoCandidateSeed{
			providerID: plain.ID, upstream: "vidarm-edit-refused-real",
			billingMode:  model.BillingModeToken,
			management:   model.ModelCandidateStatusDisabled,
			verification: model.ModelVerificationStatusPassed,
			armed:        true,
		}, now)
		if _, err := svc.UpdateModelCandidate(t.Context(), violating.ID, modeladmin.UpdateCandidateInput{ManagementStatus: &enabled}, now); !errors.Is(err, errcode.ErrModelVideoBillingMismatch) {
			t.Fatalf("error = %v, want the save assertion to refuse the edit", err)
		}
		if stored := loadCandidate(t, db, violating.ID); stored.ManagementStatus != model.ModelCandidateStatusDisabled || !stored.AutoEnableOnPass {
			t.Fatalf("after the refused edit = status %d / armed %v, want the row untouched",
				stored.ManagementStatus, stored.AutoEnableOnPass)
		}
	})

	// The queue's gate runs before its probe on purpose: a promise the rule
	// already refuses is revoked even when the probe never starts, instead of
	// being re-dispatched by startup recovery until some round happens to
	// return a verdict.
	t.Run("the queue revokes the promise even when its probe cannot start", func(t *testing.T) {
		// A provider of its own: removing its keys must leave the fixture's
		// providers usable.
		keyless := seedEnabledProviderForModelTest(t, providerService, "vidarm-nokey-provider")
		item := importRow(t, svc, keyless.ID, modeladmin.ImportModelItem{
			ProviderModelName: "vidarm-nokey", InputPrice: ptrFloat(1), OutputPrice: ptrFloat(2),
		})
		if item.Status != modeladmin.ImportStatusCreated || !loadCandidate(t, db, item.CandidateID).AutoEnableOnPass {
			t.Fatalf("import status = %q, want an armed created row", item.Status)
		}
		modelToVideoOnly(t, item.ModelID)
		if err := db.Where("provider_id = ?", keyless.ID).Delete(&model.ProviderKey{}).Error; err != nil {
			t.Fatalf("remove the provider's keys: %v", err)
		}
		if err := svc.ProbeQueuedCandidate(t.Context(), item.CandidateID, now); err == nil {
			t.Fatal("a probe with no key to use cannot run")
		}
		stored := loadCandidate(t, db, item.CandidateID)
		if stored.VerificationStatus == model.ModelVerificationStatusPassed {
			t.Fatal("no probe ran, so no pass can have been recorded")
		}
		if stored.AutoEnableOnPass {
			t.Fatal("a promise the rule refuses must be revoked even without a verdict")
		}
	})
}

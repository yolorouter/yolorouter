package videotask

// The settlement and budget battery: what a priced submit reserves, what
// a completed task charges, what a failed one does not, and the
// once-only guarantees both rest on.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

// pricedFixture is one model whose candidate bills per second at a
// declared tier, plus the key that submits to it.
type pricedFixture struct {
	db        *gorm.DB
	svc       *Service
	apiKey    *rows.APIKey
	candidate *rows.ModelCandidate
	extra     int
}

func newPricedFixture(t *testing.T, sellPrice float64, limitMicros *int64) *pricedFixture {
	t.Helper()
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "video-priced-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	m := &rows.Model{Name: "video-priced", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(m).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0, SellPrice: sellPrice},
		{Resolution: "1080P", PurchasePrice: 0, SellPrice: sellPrice * 2},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	cand := &rows.ModelCandidate{
		ModelID: m.ID, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: tiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(cand).Error; err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
	key := &rows.APIKey{
		KeyHash: "hash-video-priced", KeyPrefix: "sk-yr-video-priced", Status: rows.APIKeyStatusActive,
		BudgetLimitMicros: limitMicros, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	return &pricedFixture{db: db, svc: NewService(testStoreFrom(db), nil), apiKey: key, candidate: cand}
}

func (f *pricedFixture) task(seconds int) *rows.VideoTask {
	return &rows.VideoTask{
		APIKeyID: f.apiKey.ID, ModelID: f.candidate.ModelID, ModelName: "video-priced",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: "up-1", DestinationVersion: 1,
		Size: "720x1280", Seconds: seconds,
	}
}

func (f *pricedFixture) spent(t *testing.T) int64 {
	t.Helper()
	var key rows.APIKey
	if err := f.db.Where("id = ?", f.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	return key.BudgetSpentMicros
}

func TestSettlementChargesObservedSecondsOnce(t *testing.T) {
	f := newPricedFixture(t, 0.5, nil) // 0.5 yuan/s at 720P
	q := &stubQuerier{answers: []QueryResult{
		{Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 8},
	}}
	f.svc.querier = q
	now := time.Now()
	task := f.task(8)
	if err := f.svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	// The submit-time bound: 8s × 0.5 yuan = 4,000,000 micros.
	if task.EstimatedMicros != 4_000_000 {
		t.Fatalf("estimated = %d, want 4000000", task.EstimatedMicros)
	}

	got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if !got.Billed || got.BilledMicros != 4_000_000 {
		t.Fatalf("settlement must charge the observed seconds once, got billed=%v micros=%d", got.Billed, got.BilledMicros)
	}
	if f.spent(t) != 4_000_000 {
		t.Fatalf("the owning key's spend must rise by the charge, got %d", f.spent(t))
	}

	// A second poll of the same completed task settles nothing further.
	if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(2*time.Second)); err != nil {
		t.Fatalf("repoll: %v", err)
	}
	if f.spent(t) != 4_000_000 {
		t.Fatalf("double poll must not double charge, spend=%d", f.spent(t))
	}
}

func TestSettlementUsesSubmitTimeSnapshotPrice(t *testing.T) {
	f := newPricedFixture(t, 0.5, nil)
	q := &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskCompleted, UsageSeconds: 4}}}
	f.svc.querier = q
	now := time.Now()
	task := f.task(4)
	_ = f.svc.Create(context.Background(), task, now)

	// The tier price doubles after submit: the snapshot was taken at
	// creation, so the bill must not follow the edit.
	doubled, _ := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", SellPrice: 9.9},
	}})
	if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).Update("video_pricing_tiers", doubled).Error; err != nil {
		t.Fatalf("retier: %v", err)
	}

	got, _ := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
	if !got.Billed || got.BilledMicros != 2_000_000 {
		t.Fatalf("an in-flight task bills its submit-time price, got %+v", got.BilledMicros)
	}
	// And a task created AFTER the edit bills the new one.
	q2 := &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskCompleted, UsageSeconds: 4}}}
	f.svc.querier = q2
	later := f.task(4)
	later.ProviderTaskID = "up-2"
	_ = f.svc.Create(context.Background(), later, now.Add(time.Minute))
	got, _ = f.svc.Get(context.Background(), f.apiKey.ID, later.ID, now.Add(61*time.Second))
	if !got.Billed || got.BilledMicros != 39_600_000 {
		t.Fatalf("a new task bills the edited price, got %d", got.BilledMicros)
	}
}

func TestFailuresBillNothing(t *testing.T) {
	for _, terminal := range []string{rows.VideoTaskFailed, rows.VideoTaskCancelled, rows.VideoTaskExpired} {
		t.Run(terminal, func(t *testing.T) {
			f := newPricedFixture(t, 0.5, nil)
			f.svc.querier = &stubQuerier{answers: []QueryResult{{Status: terminal, ErrorCode: "x"}}}
			now := time.Now()
			task := f.task(8)
			_ = f.svc.Create(context.Background(), task, now)
			got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
			if err != nil {
				t.Fatalf("poll: %v", err)
			}
			if got.Billed || got.BilledMicros != 0 {
				t.Fatalf("a %s task must bill nothing, got billed=%v micros=%d", terminal, got.Billed, got.BilledMicros)
			}
			if f.spent(t) != 0 {
				t.Fatalf("spend must be untouched, got %d", f.spent(t))
			}
		})
	}
}

func TestBudgetGateRejectsAndReleases(t *testing.T) {
	limit := int64(5_000_000) // enough for one 8s task at 0.5, not two
	f := newPricedFixture(t, 0.5, &limit)
	now := time.Now()

	first := f.task(8)
	if err := f.svc.Create(context.Background(), first, now); err != nil {
		t.Fatalf("first task must fit the budget: %v", err)
	}
	second := f.task(8)
	second.ProviderTaskID = "up-2"
	err := f.svc.Create(context.Background(), second, now)
	var budget *BudgetExceededError
	if !errors.As(err, &budget) {
		t.Fatalf("second task must exceed the budget, got %v", err)
	}
	if budget.InFlight != 4_000_000 || budget.Ask != 4_000_000 {
		t.Fatalf("the refusal must carry the numbers, got %+v", budget)
	}

	// The first task fails: its reservation releases, and the second now
	// fits.
	f.svc.querier = &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskFailed}}}
	if _, err := f.svc.Get(context.Background(), f.apiKey.ID, first.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("poll first: %v", err)
	}
	third := f.task(8)
	third.ProviderTaskID = "up-3"
	if err := f.svc.Create(context.Background(), third, now.Add(2*time.Second)); err != nil {
		t.Fatalf("a failed task's reservation must release: %v", err)
	}
}

func TestUnpricedTasksSkipTheBudgetGate(t *testing.T) {
	zero := int64(1)
	f := newPricedFixture(t, 0.5, &zero)
	// A candidate with no video pricing bills nothing and reserves
	// nothing — the lenient reading, same as the image settlement.
	f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
		Updates(map[string]any{"billing_mode": rows.BillingModeToken, "video_pricing_tiers": ""})
	now := time.Now()
	task := f.task(8)
	if err := f.svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("an unpriced task must pass a tiny budget: %v", err)
	}
	if task.EstimatedMicros != 0 {
		t.Fatalf("unpriced means no reservation, got %d", task.EstimatedMicros)
	}
}

func TestCompletionBackstopSettlesUnbilledRows(t *testing.T) {
	// The crash window: completion recorded, settlement never landed.
	// Reading the task again settles it — exactly once, because the CAS
	// in the store, not the read, decides.
	f := newPricedFixture(t, 0.5, nil)
	now := time.Now()
	task := f.task(4)
	_ = f.svc.Create(context.Background(), task, now)
	if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status": rows.VideoTaskCompleted, "usage_seconds": 4, "result_url": "https://v",
	}).Error; err != nil {
		t.Fatalf("forge completion: %v", err)
	}
	got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !got.Billed || got.BilledMicros != 2_000_000 || f.spent(t) != 2_000_000 {
		t.Fatalf("the backstop must settle the row, got billed=%v micros=%d spent=%d", got.Billed, got.BilledMicros, f.spent(t))
	}
}

func TestSweepSettlesUnbilledCompletedRows(t *testing.T) {
	// The reconciliation half: a task that completed while nobody was
	// watching — crashed between observation and charge, or simply never
	// polled again — is settled by the reaper's tick, not left unbilled.
	f := newPricedFixture(t, 0.5, nil)
	now := time.Now()
	task := f.task(8)
	_ = f.svc.Create(context.Background(), task, now)
	if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"status": rows.VideoTaskCompleted, "usage_seconds": 8, "result_url": "https://v",
	}).Error; err != nil {
		t.Fatalf("forge completion: %v", err)
	}
	if _, err := f.svc.SweepExpired(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if f.spent(t) != 4_000_000 {
		t.Fatalf("the sweep must settle the row, spent=%d", f.spent(t))
	}
	// And the sweep settles it once: a second tick charges nothing more.
	if _, err := f.svc.SweepExpired(context.Background(), now.Add(2*time.Minute)); err != nil {
		t.Fatalf("second sweep: %v", err)
	}
	if f.spent(t) != 4_000_000 {
		t.Fatalf("repeated sweeps must not recharge, spent=%d", f.spent(t))
	}
}

func TestBudgetReservesForUnsettledCompletions(t *testing.T) {
	// A completed-but-unsettled task's charge is coming; the reservation
	// must hold its bound until the charge lands, or the window between
	// observation and settle is a hole the next submit slips through.
	limit := int64(5_000_000)
	f := newPricedFixture(t, 0.5, &limit)
	now := time.Now()
	first := f.task(8)
	_ = f.svc.Create(context.Background(), first, now)
	if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", first.ID).Updates(map[string]any{
		"status": rows.VideoTaskCompleted, "usage_seconds": 8, "billed": false,
	}).Error; err != nil {
		t.Fatalf("forge unsettled completion: %v", err)
	}
	second := f.task(4)
	second.ProviderTaskID = "up-2"
	err := f.svc.Create(context.Background(), second, now.Add(time.Second))
	var budget *BudgetExceededError
	if !errors.As(err, &budget) {
		t.Fatalf("the unsettled completion must still reserve, got %v", err)
	}
	if budget.InFlight != 4_000_000 {
		t.Fatalf("reservation must count the unbilled completion, got %+v", budget)
	}
}

// addCandidate seeds one more candidate on the fixture's model — on its
// own provider, because the table is unique per (model, provider) — so a
// precheck table can price differently per candidate.
func (f *pricedFixture) addCandidate(t *testing.T, sellPrice float64, enabled bool, billing string) {
	t.Helper()
	now := time.Now().UTC()
	provider := &model.Provider{
		Name: fmt.Sprintf("video-priced-extra-%s-%v", billing, sellPrice), ProviderType: "openai",
		BaseURL: "https://up2.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(provider).Error; err != nil {
		t.Fatalf("seed extra provider: %v", err)
	}
	tiers := ""
	if billing == rows.BillingModeVideo || billing == rows.BillingModeVideoToken {
		var err error
		tiers, err = rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
			{Resolution: "720P", PurchasePrice: 0, SellPrice: sellPrice},
		}})
		if err != nil {
			t.Fatalf("marshal tiers: %v", err)
		}
	}
	status := rows.ModelCandidateStatusDisabled
	if enabled {
		status = rows.ModelCandidateStatusEnabled
	}
	f.extra++
	cand := &rows.ModelCandidate{
		ModelID: f.candidate.ModelID, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v-alt",
		BillingMode: billing, VideoPricingTiers: tiers,
		ManagementStatus: status, SortOrder: f.extra + 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(cand).Error; err != nil {
		t.Fatalf("seed extra candidate: %v", err)
	}
}

func TestPrecheckBudgetRefusesCertainOverflow(t *testing.T) {
	limit := int64(1_000_000) // a 4s task at 0.5/s asks 2M — no candidate fits
	f := newPricedFixture(t, 0.5, &limit)
	err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false)
	var budget *BudgetExceededError
	if !errors.As(err, &budget) {
		t.Fatalf("the precheck must refuse a certain overflow, got %v", err)
	}
	if budget.Limit != 1_000_000 || budget.Spent != 0 || budget.InFlight != 0 || budget.Ask != 2_000_000 {
		t.Fatalf("the refusal must carry the numbers, got %+v", budget)
	}
}

// TestPrecheckBudgetOverflowQuadrants pins the certainty arithmetic the
// overflow refusal hangs on: an overflowing candidate counts toward the
// certain refusal only when every priced candidate the range gates admit
// overflows and none is unpriced — a fitting candidate keeps the door
// silent (Create's exact gate catches whichever routes), an unpriced one
// might route free, and a candidate the range gates refuse never counts.
func TestPrecheckBudgetOverflowQuadrants(t *testing.T) {
	// Every candidate rides a DashScope-shaped provider base, so the range
	// gates (the same judge the walk runs) fire per family: wan2.7 tops
	// out at fifteen seconds, wan3.0 runs to thirty — the shape the
	// range-refusal quadrants turn on.
	tiers := func(t *testing.T, sellPrice float64) string {
		t.Helper()
		raw, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
			{Resolution: "720P", PurchasePrice: sellPrice / 2, SellPrice: sellPrice},
		}})
		if err != nil {
			t.Fatalf("marshal tiers: %v", err)
		}
		return raw
	}
	seedCandidate := func(t *testing.T, f *pricedFixture, now time.Time, pmn, tiers string) {
		t.Helper()
		provider := &model.Provider{
			Name: fmt.Sprintf("overflow-quadrant-%s", pmn), ProviderType: "openai",
			BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", DestinationVersion: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := f.db.Create(provider).Error; err != nil {
			t.Fatalf("seed provider for %s: %v", pmn, err)
		}
		cand := &rows.ModelCandidate{
			ModelID: f.candidate.ModelID, ProviderID: provider.ID, ProviderModelName: pmn,
			BillingMode: rows.BillingModeVideo, VideoPricingTiers: tiers,
			ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 10 + int(f.candidate.ID)*100 + int(provider.ID),
			VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
		}
		if err := f.db.Create(cand).Error; err != nil {
			t.Fatalf("seed candidate %s: %v", pmn, err)
		}
	}
	aimFixtureBaseAtDashscope := func(t *testing.T, f *pricedFixture) {
		t.Helper()
		if err := f.db.Model(&model.Provider{}).Where("id = ?", f.candidate.ProviderID).
			Update("base_url", "https://dashscope.aliyuncs.com/compatible-mode/v1").Error; err != nil {
			t.Fatalf("aim fixture provider at dashscope: %v", err)
		}
	}

	t.Run("an overflowing candidate beside a fitting one stays silent on an unlimited key", func(t *testing.T) {
		f := newPricedFixture(t, 1e13, nil)
		now := time.Now().UTC()
		seedCandidate(t, f, now, "wan3.0-video", tiers(t, 0.6)) // wan3.0 admits 5s, prices 3M
		aimFixtureBaseAtDashscope(t, f)
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1280x720", 5, false); err != nil {
			t.Fatalf("a fitting candidate keeps the door silent: %v", err)
		}
	})

	t.Run("an overflowing candidate beside a fitting one over the limit refuses with the budget answer", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 1e13, &limit)
		now := time.Now().UTC()
		seedCandidate(t, f, now, "wan3.0-video", tiers(t, 0.6)) // fits the column, not the limit: 3M over 1M
		aimFixtureBaseAtDashscope(t, f)
		err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1280x720", 5, false)
		var budget *BudgetExceededError
		if !errors.As(err, &budget) {
			t.Fatalf("every candidate breaks the ceiling: the budget refusal decides, got %v", err)
		}
	})

	t.Run("an overflowing candidate beside an unpriced one stays silent", func(t *testing.T) {
		f := newPricedFixture(t, 1e13, nil)
		now := time.Now().UTC()
		seedCandidate(t, f, now, "wan3.0-video", "") // unpriced: might route free
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1280x720", 5, false); err != nil {
			t.Fatalf("an unpriced candidate un-clarifies the overflow: %v", err)
		}
	})

	t.Run("an overflowing candidate the range gates refuse does not trigger", func(t *testing.T) {
		f := newPricedFixture(t, 1e13, nil)
		aimFixtureBaseAtDashscope(t, f)
		// wan2.7 tops out at fifteen seconds: a twenty-second ask is
		// range-refused, and the overflowing candidate never counts.
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1280x720", 20, false); err != nil {
			t.Fatalf("a range-refused candidate must not trigger the overflow refusal: %v", err)
		}
	})

	t.Run("a routable overflow triggers past a range-refused cheaper candidate", func(t *testing.T) {
		f := newPricedFixture(t, 0.5, nil) // the cheap candidate fits the column
		aimFixtureBaseAtDashscope(t, f)
		now := time.Now().UTC()
		seedCandidate(t, f, now, "wan3.0-video", tiers(t, 1e13)) // wan3.0 admits 20s, overflows
		// Twenty seconds: the cheap wan2.7 candidate is range-refused, the
		// overflowing wan3.0 one is admitted — every routable candidate
		// overflows, and the refusal is certain.
		err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1280x720", 20, false)
		var overflow *PricingOverflowError
		if !errors.As(err, &overflow) {
			t.Fatalf("a routable overflow must be refused past a range-refused cheaper candidate, got %v", err)
		}
	})
}

func TestPrecheckBudgetCheapestCandidateDecides(t *testing.T) {
	// The cheapest estimate decides the precheck: one candidate that
	// fits means the call is not certainly over, and the exact gate in
	// Create still holds whichever candidate actually routes.
	limit := int64(1_000_000)
	f := newPricedFixture(t, 0.5, &limit)               // 4s at 0.5 asks 2M
	f.addCandidate(t, 0.2, true, rows.BillingModeVideo) // 4s at 0.2 asks 800k
	if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false); err != nil {
		t.Fatalf("a candidate that fits means the precheck must stay silent, got %v", err)
	}

	// Tighten past even the cheapest: now the refusal reports the
	// cheapest ask, not the routed candidate's one.
	tight := int64(500_000)
	f.db.Model(&rows.APIKey{}).Where("id = ?", f.apiKey.ID).Update("budget_limit_micros", tight)
	err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false)
	var budget *BudgetExceededError
	if !errors.As(err, &budget) {
		t.Fatalf("the precheck must refuse once every candidate breaks the ceiling, got %v", err)
	}
	if budget.Ask != 800_000 {
		t.Fatalf("the refusal must carry the cheapest ask, got %+v", budget)
	}
}

func TestPrecheckBudgetIgnoresDisabledAndNonVideoCandidates(t *testing.T) {
	// A disabled cheap candidate or a token-billed one is not a price
	// this call could ever be charged at — only enabled video tables
	// count, exactly the candidates the router could pick.
	limit := int64(1_000_000)
	f := newPricedFixture(t, 0.5, &limit) // enabled video, asks 2M
	f.addCandidate(t, 0.1, false, rows.BillingModeVideo)
	f.addCandidate(t, 0.05, true, rows.BillingModeToken)
	err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false)
	var budget *BudgetExceededError
	if !errors.As(err, &budget) {
		t.Fatalf("only enabled video candidates may price the precheck, got %v", err)
	}
	if budget.Ask != 2_000_000 {
		t.Fatalf("the ask must come from the enabled video table, got %+v", budget)
	}
}

func TestPrecheckBudgetSilentWhenItCannotPrice(t *testing.T) {
	// An unknown model, and a resolution no enabled table prices, are
	// both "cannot say" — the precheck never shadows routing's own
	// answer or the exact gate in Create with a coarser refusal.
	limit := int64(1)
	f := newPricedFixture(t, 0.5, &limit)
	if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "no-such-model", "720x1280", 4, false); err != nil {
		t.Fatalf("an unknown model must pass silently, got %v", err)
	}
	f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
		Updates(map[string]any{"billing_mode": rows.BillingModeToken, "video_pricing_tiers": ""})
	if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false); err != nil {
		t.Fatalf("an unpriced table must pass silently, got %v", err)
	}
}

// repointBase moves the fixture's own provider and mapping onto a vendor
// base and provider model spelling the capability tables read, so the
// precheck's range judgment has a table to read for the mapping it was
// seeded with.
func (f *pricedFixture) repointBase(t *testing.T, baseURL, providerModel string) {
	t.Helper()
	if err := f.db.Model(&model.Provider{}).Where("id = ?", f.candidate.ProviderID).
		Update("base_url", baseURL).Error; err != nil {
		t.Fatalf("repoint provider: %v", err)
	}
	if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
		Update("provider_model_name", providerModel).Error; err != nil {
		t.Fatalf("rename provider model: %v", err)
	}
}

// addRoutingCandidate seeds one more candidate on the fixture's model —
// on its own provider, because the table is unique per (model, provider) —
// with the vendor base, provider model spelling, billing mode, price
// table, and management stance one filter scenario needs. The tiers map
// the resolution tiers the candidate prices at, in yuan.
func (f *pricedFixture) addRoutingCandidate(t *testing.T, providerModel, baseURL, billing string, enabled bool, tiers map[string]float64) {
	t.Helper()
	now := time.Now().UTC()
	f.extra++
	provider := &model.Provider{
		Name: fmt.Sprintf("video-priced-routing-%d", f.extra), ProviderType: "openai",
		BaseURL: baseURL, DestinationVersion: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(provider).Error; err != nil {
		t.Fatalf("seed routing provider: %v", err)
	}
	table := ""
	if len(tiers) > 0 {
		list := make([]rows.VideoPricingTier, 0, len(tiers))
		for resolution, price := range tiers {
			list = append(list, rows.VideoPricingTier{Resolution: resolution, PurchasePrice: 0, SellPrice: price})
		}
		raw, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: list})
		if err != nil {
			t.Fatalf("marshal routing tiers: %v", err)
		}
		table = raw
	}
	status := rows.ModelCandidateStatusDisabled
	if enabled {
		status = rows.ModelCandidateStatusEnabled
	}
	cand := &rows.ModelCandidate{
		ModelID: f.candidate.ModelID, ProviderID: provider.ID, ProviderModelName: providerModel,
		BillingMode: billing, VideoPricingTiers: table,
		ManagementStatus: status, SortOrder: f.extra + 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(cand).Error; err != nil {
		t.Fatalf("seed routing candidate: %v", err)
	}
}

// TestPrecheckFiltersUnroutableCandidates walks the precheck's candidate
// filter one condition at a time. A candidate routing would skip —
// disabled, billing some other quantity, or refused by the reference,
// tier, or seconds gates the walk reads — is not a price this call could
// ever be charged at, however cheap its table: it must neither lower the
// certain refusal nor keep the door silent. Every scenario arms a cheap
// candidate that would fit the limit and an expensive one that would not,
// so counting the cheap one is what turns the refusal off.
func TestPrecheckFiltersUnroutableCandidates(t *testing.T) {
	// The vendor hosts the capability tables key on: the wan rows live
	// under DashScope, the doubao rows under Ark, the H3 rows under
	// MiniMax.
	const (
		dashBase    = "https://dashscope.aliyuncs.com/compatible-mode/v1"
		arkBase     = "https://ark.cn-beijing.volces.com/api/v3"
		minimaxBase = "https://api.minimax.cn"
	)
	expectRefusal := func(t *testing.T, err error, wantAsk int64) {
		t.Helper()
		var budget *BudgetExceededError
		if !errors.As(err, &budget) {
			t.Fatalf("the cheap unroutable candidate must not soften the refusal, got %v", err)
		}
		if budget.Ask != wantAsk {
			t.Fatalf("the refusal must carry the routable candidate's ask %d, got %+v", wantAsk, budget)
		}
	}

	t.Run("a disabled candidate is not counted", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 0.5, &limit) // the enabled mapping asks 2,000,000 for 4s
		f.repointBase(t, dashBase, "wan2.7-t2v")
		f.addRoutingCandidate(t, "wan2.7-t2v", dashBase, rows.BillingModeVideo, false, map[string]float64{"720P": 0.05})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false), 2_000_000)
	})

	t.Run("a candidate that bills tokens is not counted", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 0.5, &limit)
		f.repointBase(t, dashBase, "wan2.7-t2v")
		f.addRoutingCandidate(t, "wan2.7-t2v", dashBase, rows.BillingModeToken, true, map[string]float64{"720P": 0.05})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false), 2_000_000)
	})

	t.Run("a candidate with no row for the requested tier is not counted", func(t *testing.T) {
		limit := int64(2_000_000)
		f := newPricedFixture(t, 0.5, &limit) // the 1080P ask prices 1.0 yuan a second: 4,000,000 for 4s
		f.repointBase(t, dashBase, "wan2.7-t2v")
		// The flash row documents no 1080P tier: routing skips it, so its
		// table — priced at this tier precisely to catch a gateless filter —
		// says nothing about this call.
		f.addRoutingCandidate(t, "doubao-seedance-2-5-flash-260128", arkBase, rows.BillingModeVideo, true,
			map[string]float64{"720P": 0.05, "1080P": 0.05})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1920x1080", 4, false), 4_000_000)
	})

	t.Run("a candidate whose range lacks the seconds is not counted", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 0.5, &limit) // the enabled mapping asks 1,500,000 for 3s
		f.repointBase(t, dashBase, "wan2.7-t2v")
		// The 2.0 family documents four seconds and up: a 3-second ask is
		// one it cannot make, whatever its table would have charged.
		f.addRoutingCandidate(t, "doubao-seedance-2-0-260128", arkBase, rows.BillingModeVideo, true,
			map[string]float64{"720P": 0.05})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 3, false), 1_500_000)
	})

	t.Run("a first-frame candidate is not counted when the request carries no reference", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 0.5, &limit)
		f.repointBase(t, dashBase, "wan2.7-t2v")
		f.addRoutingCandidate(t, "wan2.7-i2v", dashBase, rows.BillingModeVideo, true, map[string]float64{"720P": 0.05})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false), 2_000_000)
	})

	t.Run("a text-only candidate is not counted when the request carries a reference", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 0.5, &limit)
		// The fixture's own mapping becomes the first-frame model, so the
		// carried reference has a candidate it fits — just not the cheap
		// text-only one.
		f.repointBase(t, dashBase, "wan2.7-i2v")
		f.addRoutingCandidate(t, "wan2.7-t2v", dashBase, rows.BillingModeVideo, true, map[string]float64{"720P": 0.05})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, true), 2_000_000)
	})

	t.Run("no candidate the gates admit leaves the precheck silent", func(t *testing.T) {
		limit := int64(1)
		f := newPricedFixture(t, 0.5, &limit)
		f.repointBase(t, dashBase, "wan2.7-t2v")
		// A referenced request is one the text-only mapping cannot serve:
		// with nothing else priced, nothing is computable, and refusing on
		// an empty ledger would shadow routing's own answer.
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, true); err != nil {
			t.Fatalf("a request shape no candidate serves must pass silently, got %v", err)
		}
	})

	t.Run("a per-million-tokens candidate reserves its upper bound", func(t *testing.T) {
		limit := int64(1_000_000)
		f := newPricedFixture(t, 0.5, &limit)
		f.repointBase(t, arkBase, "doubao-seedance-2-5-260128")
		// The fixture's own mapping bills chat tokens — skipped — so the
		// token-priced video mapping is the only price left, and the ask it
		// carries is the token estimate's upper bound at the tier ceiling:
		// floor(927408 x 4 x 24 / 1024) tokens at 70 yuan, margined a tenth.
		f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
			Update("billing_mode", rows.BillingModeToken)
		f.addRoutingCandidate(t, "doubao-seedance-2-5-260128", arkBase, rows.BillingModeVideoToken, true,
			map[string]float64{"720P": 70})
		expectRefusal(t, f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false), 6_694_688)
	})

	t.Run("a listed candidate past the gates with no price keeps the precheck silent", func(t *testing.T) {
		limit := int64(2_000_000)
		f := newPricedFixture(t, 0.5, &limit) // the 1080P ask prices 1.0 yuan a second: 4,000,000 for 4s
		f.repointBase(t, dashBase, "wan2.7-t2v")
		// The shape that must keep the door silent: a mapping the tables
		// list, past every range gate for this ask, whose price table
		// lacks the tier. If routed it skips the exact gate entirely and
		// bills nothing, so even against the priced mapping's 4,000,000
		// the refusal is not certain — the door stays silent.
		f.addRoutingCandidate(t, "wan2.7-t2v", dashBase, rows.BillingModeVideo, true,
			map[string]float64{"720P": 0.05})
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1920x1080", 4, false); err != nil {
			t.Fatalf("a cheap candidate the gates admit must keep the door silent even unpriced, got %v", err)
		}
	})

	t.Run("a tier the range gate refuses is not counted, its priced siblings still are", func(t *testing.T) {
		limit := int64(1)
		f := newPricedFixture(t, 0.5, &limit)
		f.repointBase(t, minimaxBase, "MiniMax-H3")
		// The fixture's own candidate must price the disputed tier, or the
		// silence below would only measure the unpriced-tier arm: one cheap
		// 480P line beside the base tier leaves the tier gate as the only
		// thing standing between this ask and a count. At the floor of 4
		// seconds the cheap line asks 200,000 micros — were the row to
		// carry the tier, that count would break the 1-micro ceiling.
		retiered, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
			{Resolution: "480P", PurchasePrice: 0, SellPrice: 0.05},
			{Resolution: "720P", PurchasePrice: 0, SellPrice: 0.5},
		}})
		if err != nil {
			t.Fatalf("marshal tiers: %v", err)
		}
		if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
			Update("video_pricing_tiers", retiered).Error; err != nil {
			t.Fatalf("retier: %v", err)
		}
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "854x480", 4, false); err != nil {
			t.Fatalf("a 480P ask the mapping's row cannot serve must pass silently, got %v", err)
		}
		// Contrast: the same mapping does price the base tier, so the same
		// ask folded there counts and refuses on the exact numbers.
		var budget *BudgetExceededError
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "1280x720", 4, false); !errors.As(err, &budget) {
			t.Fatalf("the same mapping must count a 720P ask, got %v", err)
		}
		if budget.Ask != 2_000_000 {
			t.Fatalf("the 720P ask must price at the base line, got %+v", budget)
		}
	})
}

func TestSettlementProjectsCostOntoRequestLog(t *testing.T) {
	// The submit request wrote its audit row with cost unknown; the
	// completion's charge must reach that same row, so the video bill
	// lands in the analytics per-request bills already feed. A task
	// without a request id (pre-column history) settles without a
	// projection, and a second observation of the same completion must
	// not move the number again.
	f := newPricedFixture(t, 0.5, nil)
	now := time.Now()
	log := &model.RequestLog{RequestID: "req-1", APIKeyID: &f.apiKey.ID, ModelName: "video-priced", StatusCode: 200}
	if err := f.db.Create(log).Error; err != nil {
		t.Fatalf("seed request log: %v", err)
	}
	task := f.task(8)
	task.RequestID = "req-1"
	if err := f.svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create task: %v", err)
	}
	f.svc.querier = &stubQuerier{answers: []QueryResult{
		{Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 8},
	}}
	if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("poll to completion: %v", err)
	}
	var row model.RequestLog
	if err := f.db.Where("request_id = ?", "req-1").First(&row).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	// 8 observed seconds at the 0.5 yuan/s submit-time snapshot.
	if row.CostMicros != 4_000_000 || !row.CostKnown {
		t.Fatalf("the charge must project onto the request row, got cost=%d known=%v", row.CostMicros, row.CostKnown)
	}
	// The usage half of the digest lands in the same write: the row then
	// reads in the billing unit it settled in.
	if row.UsageSeconds != 8 {
		t.Fatalf("the delivered seconds must project with the charge, got %d", row.UsageSeconds)
	}
}

func TestSettlementSkipsProjectionWithoutRequestID(t *testing.T) {
	f := newPricedFixture(t, 0.5, nil)
	now := time.Now()
	task := f.task(8)
	if err := f.svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create task: %v", err)
	}
	if task.RequestID != "" {
		t.Fatalf("fixture task must carry no request id for this test")
	}
	f.svc.querier = &stubQuerier{answers: []QueryResult{
		{Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 8},
	}}
	if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("poll to completion: %v", err)
	}
	if f.spent(t) != 4_000_000 {
		t.Fatalf("the charge itself must still land, got %d", f.spent(t))
	}
}

func TestPrecheckBudgetSilentWhileAnUnpricedCandidateCouldRoute(t *testing.T) {
	// A refusal at the door is only honest when EVERY enabled video
	// candidate would break the ceiling. One whose table does not price
	// this resolution — if routed — skips Create's gate entirely and bills
	// nothing, so while it exists the call was not necessarily over budget
	// and the precheck must stay silent.
	limit := int64(1_000_000)
	f := newPricedFixture(t, 0.5, &limit) // enabled, prices 720P at 2M for 4s
	f.addCandidate(t, 0, true, rows.BillingModeVideo)
	f.db.Model(&rows.ModelCandidate{}).
		Where("provider_model_name = ?", "wan2.7-t2v-alt").
		Update("video_pricing_tiers", "")
	if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false); err != nil {
		t.Fatalf("an unpriced enabled candidate makes the refusal uncertain, got %v", err)
	}
	// With the unpriced candidate gone, every priced one exceeds and the
	// certain refusal returns.
	f.db.Where("provider_model_name = ?", "wan2.7-t2v-alt").Delete(&rows.ModelCandidate{})
	err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 4, false)
	var budget *BudgetExceededError
	if !errors.As(err, &budget) || budget.Ask != 2_000_000 {
		t.Fatalf("without the unpriced candidate the refusal must be certain, got %v", err)
	}
}

// tokenFixture is one model whose candidate bills per million tokens of
// video at the documented per-tier prices, plus the key that submits to
// it. The table's shape is the per-second one — only what a unit means
// changes with the mode.
type tokenFixture struct {
	db        *gorm.DB
	svc       *Service
	apiKey    *rows.APIKey
	candidate *rows.ModelCandidate
}

func newTokenFixture(t *testing.T, limitMicros *int64) *tokenFixture {
	t.Helper()
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "video-token-provider", ProviderType: "openai", BaseURL: "https://ark.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	m := &rows.Model{Name: "video-token", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(m).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "480P", PurchasePrice: 0, SellPrice: 70},
		{Resolution: "720P", PurchasePrice: 0, SellPrice: 70},
		{Resolution: "1080P", PurchasePrice: 0, SellPrice: 77},
		{Resolution: "4K", PurchasePrice: 0, SellPrice: 31},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	cand := &rows.ModelCandidate{
		ModelID: m.ID, ProviderID: provider.ID, ProviderModelName: "doubao-seedance-2-5-260128",
		BillingMode: rows.BillingModeVideoToken, VideoPricingTiers: tiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(cand).Error; err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
	key := &rows.APIKey{
		KeyHash: "hash-video-token", KeyPrefix: "sk-yr-video-token", Status: rows.APIKeyStatusActive,
		BudgetLimitMicros: limitMicros, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	return &tokenFixture{db: db, svc: NewService(testStoreFrom(db), nil), apiKey: key, candidate: cand}
}

func (f *tokenFixture) task(size string, seconds int) *rows.VideoTask {
	return &rows.VideoTask{
		APIKeyID: f.apiKey.ID, ModelID: f.candidate.ModelID, ModelName: "video-token",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID, ProviderModelName: "doubao-seedance-2-5-260128",
		ProviderTaskID: "up-1", DestinationVersion: 1,
		Size: size, Seconds: seconds,
	}
}

func (f *tokenFixture) spent(t *testing.T) int64 {
	t.Helper()
	var key rows.APIKey
	if err := f.db.Where("id = ?", f.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	return key.BudgetSpentMicros
}

// seedVideoRequestLog plants the request_logs row a video submit would
// have written — cost unknown, no usage — so a settlement has a row to
// project its digest onto.
func seedVideoRequestLog(t *testing.T, db *gorm.DB, requestID string, apiKeyID uint, now time.Time) {
	t.Helper()
	log := &model.RequestLog{RequestID: requestID, APIKeyID: &apiKeyID, ModelName: "video-model", StatusCode: 200, CreatedAt: now}
	if err := db.Create(log).Error; err != nil {
		t.Fatalf("seed request log: %v", err)
	}
}

// TestTokenReserveUpperBound pins the token-billed reservation: the
// vendors' own token-estimate formula — floor(pixels × seconds × frames ÷
// 1024) at the widest pixel cell the tier documents — priced and margined,
// plus the snapshot that prices it, whose JSON the eventual settlement
// reads back off the row.
func TestTokenReserveUpperBound(t *testing.T) {
	f := newTokenFixture(t, nil)
	now := time.Now()

	t.Run("a 720P five-second ask reserves its bound and prices its snapshot", func(t *testing.T) {
		task := f.task("1280x720", 5)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if task.EstimatedMicros != 8_368_360 {
			t.Fatalf("the token reserve = %d, want 8368360", task.EstimatedMicros)
		}
		if task.PricingSnapshot != `{"billing_mode":"video_token","resolution":"720P","unit_price":70}` {
			t.Fatalf("the snapshot must name the mode, tier and unit price, got %q", task.PricingSnapshot)
		}
	})

	t.Run("every tier at every documented duration reserves its bound", func(t *testing.T) {
		cases := []struct {
			size    string
			seconds int
			want    int64
		}{
			{"854x480", 4, 3_093_552},
			{"854x480", 5, 3_866_940},
			{"854x480", 10, 7_733_880},
			{"854x480", 30, 23_201_640},
			{"1280x720", 4, 6_694_688},
			{"1280x720", 5, 8_368_360},
			{"1280x720", 10, 16_736_797},
			{"1280x720", 30, 50_210_391},
			{"1920x1080", 4, 16_571_047},
			{"1920x1080", 5, 20_713_809},
			{"1920x1080", 10, 41_427_702},
			{"1920x1080", 30, 124_283_190},
			{"3840x2160", 4, 26_518_206},
			{"3840x2160", 5, 33_147_758},
			{"3840x2160", 10, 66_295_515},
			{"3840x2160", 30, 198_886_613},
		}
		for i, c := range cases {
			task := f.task(c.size, c.seconds)
			task.ProviderTaskID = fmt.Sprintf("up-reserve-%d", i)
			if err := f.svc.Create(context.Background(), task, now); err != nil {
				t.Fatalf("create %s at %ds: %v", c.size, c.seconds, err)
			}
			if task.EstimatedMicros != c.want {
				t.Fatalf("reserve for %s at %ds = %d, want %d", c.size, c.seconds, task.EstimatedMicros, c.want)
			}
		}
	})
}

// TestTokenVideoBudgetGate: a token-billed ask reserves its own upper
// bound against the key's ceiling, and an in-flight per-second
// reservation counts toward the same ceiling — one gate, both modes.
func TestTokenVideoBudgetGate(t *testing.T) {
	t.Run("a reserve inside the limit passes", func(t *testing.T) {
		limit := int64(10_000_000)
		f := newTokenFixture(t, &limit)
		now := time.Now()
		task := f.task("1280x720", 5)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("an 8.37 yuan reserve must fit a 10 yuan budget: %v", err)
		}
		if task.EstimatedMicros != 8_368_360 {
			t.Fatalf("reserve = %d, want 8368360", task.EstimatedMicros)
		}
	})

	t.Run("a reserve past the limit is refused carrying its number", func(t *testing.T) {
		limit := int64(8_000_000)
		f := newTokenFixture(t, &limit)
		now := time.Now()
		err := f.svc.Create(context.Background(), f.task("1280x720", 5), now)
		var budget *BudgetExceededError
		if !errors.As(err, &budget) {
			t.Fatalf("an 8.37 yuan reserve must break an 8 yuan budget, got %v", err)
		}
		if budget.Ask != 8_368_360 {
			t.Fatalf("the refusal must carry the reserve as this task's number, got %+v", budget)
		}
	})

	t.Run("an in-flight per-second reservation counts toward the same ceiling", func(t *testing.T) {
		limit := int64(12_000_000)
		f := newTokenFixture(t, &limit)
		now := time.Now()
		// A per-second sibling candidate on the same model: 0.5 yuan per
		// second at 720P, so an 8-second ask reserves 4,000,000.
		f.addVideoCandidate(t, 0.5)
		var second rows.ModelCandidate
		if err := f.db.Where("model_id = ? AND billing_mode = ?", f.candidate.ModelID, rows.BillingModeVideo).
			First(&second).Error; err != nil {
			t.Fatalf("find per-second candidate: %v", err)
		}

		inFlight := &rows.VideoTask{
			APIKeyID: f.apiKey.ID, ModelID: f.candidate.ModelID, ModelName: "video-token",
			CandidateID: second.ID, ProviderID: second.ProviderID, ProviderModelName: second.ProviderModelName,
			ProviderTaskID: "up-second", DestinationVersion: 1,
			Size: "1280x720", Seconds: 8,
		}
		if err := f.svc.Create(context.Background(), inFlight, now); err != nil {
			t.Fatalf("the per-second task must submit: %v", err)
		}
		if inFlight.EstimatedMicros != 4_000_000 {
			t.Fatalf("in-flight reserve = %d, want 4000000", inFlight.EstimatedMicros)
		}

		// The token ask fits 12M on its own; with the per-second
		// reservation in flight it does not, and the refusal reads both
		// kinds of rows.
		token := f.task("1280x720", 5)
		token.ProviderTaskID = "up-token-refused"
		err := f.svc.Create(context.Background(), token, now)
		var budget *BudgetExceededError
		if !errors.As(err, &budget) || budget.InFlight != 4_000_000 || budget.Ask != 8_368_360 {
			t.Fatalf("the refusal must sum both modes' reservations, got %v", err)
		}

		// With headroom for the sum, the same ask passes: the in-flight
		// sum never treated the token reservation as less than it is.
		if err := f.db.Model(&rows.APIKey{}).Where("id = ?", f.apiKey.ID).
			Update("budget_limit_micros", 13_000_000).Error; err != nil {
			t.Fatalf("raise limit: %v", err)
		}
		token.ProviderTaskID = "up-token-passed"
		if err := f.svc.Create(context.Background(), token, now.Add(time.Second)); err != nil {
			t.Fatalf("the sum of both reservations must fit the raised ceiling: %v", err)
		}
	})
}

// addVideoCandidate seeds one per-second-billed candidate on the fixture's
// model — on its own provider, because the table is unique per (model,
// provider) — so a budget walk can hold both billing modes at once.
func (f *tokenFixture) addVideoCandidate(t *testing.T, sellPrice float64) {
	t.Helper()
	now := time.Now().UTC()
	provider := &model.Provider{Name: "video-token-second", ProviderType: "openai", BaseURL: "https://second.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(provider).Error; err != nil {
		t.Fatalf("seed second provider: %v", err)
	}
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0, SellPrice: sellPrice},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	cand := &rows.ModelCandidate{
		ModelID: f.candidate.ModelID, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: tiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 2,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(cand).Error; err != nil {
		t.Fatalf("seed per-second candidate: %v", err)
	}
}

// TestTokenVideoSettlement: a token-billed completion bills the token
// count the upstream reported, at the snapshot's per-million price, and
// the digest lands on the request row in the token unit.
func TestTokenVideoSettlement(t *testing.T) {
	t.Run("bills the reported token count once and projects the digest", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-token-1", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-token-1"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		tokens := int64(108000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v.example/v.mp4", UsageTokens: &tokens,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		// 108000 tokens at 70 yuan per million bills 7.56 yuan — the
		// documented example for this exact shape.
		if !got.Billed || got.BilledMicros != 7_560_000 {
			t.Fatalf("the token bill must be 7560000, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 7_560_000 {
			t.Fatalf("the owning key's spend must rise by the charge, got %d", f.spent(t))
		}
		var row rows.VideoTask
		if err := f.db.Where("id = ?", task.ID).First(&row).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if row.UsageTokens == nil || *row.UsageTokens != 108000 {
			t.Fatalf("the row must keep the reported token count, got %v", row.UsageTokens)
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-token-1").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 7_560_000 || !log.CostKnown {
			t.Fatalf("the request row must carry the known cost, got %d known=%v", log.CostMicros, log.CostKnown)
		}
		if log.OutputTokens != 108000 || log.UsageSeconds != 0 || log.UsageMS != nil {
			t.Fatalf("the request row must read in tokens: output=%d seconds=%d ms=%v",
				log.OutputTokens, log.UsageSeconds, log.UsageMS)
		}
		if log.VideoPricingSnapshot != `{"billing_mode":"video_token","resolution":"720P","unit_price":70}` {
			t.Fatalf("the request row must carry the pricing snapshot, got %q", log.VideoPricingSnapshot)
		}
		// A second poll of the same completion settles nothing further.
		if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(2*time.Second)); err != nil {
			t.Fatalf("repoll: %v", err)
		}
		if f.spent(t) != 7_560_000 {
			t.Fatalf("double polling must not double charge, spent=%d", f.spent(t))
		}
	})

	t.Run("a spend past the reservation bills as observed, unclipped", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		task := f.task("1280x720", 5)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if task.EstimatedMicros != 8_368_360 {
			t.Fatalf("the reservation = %d, want 8368360", task.EstimatedMicros)
		}
		tokens := int64(120000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v.example/v.mp4", UsageTokens: &tokens,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 8_400_000 {
			t.Fatalf("a 120000-token completion must bill 8400000 past the reservation, got %d", got.BilledMicros)
		}
		if f.spent(t) != 8_400_000 {
			t.Fatalf("the actual spend must land unclipped, got %d", f.spent(t))
		}
	})

	t.Run("a product landing on a half-micro bills the micro above it", func(t *testing.T) {
		// A fractional unit price can put the bill exactly on the half-micro
		// grid, and both float shortcuts read one micro low. The multiply
		// itself drifts below the point when the price's float error
		// survives it: 50 tokens at 0.29 per million is exactly 14.5 micros
		// (a float multiply reads 14.4999… and books 14), 90 at 0.35 is
		// exactly 31.5 (the float reads 31). And dropping the round on the
		// price-to-micros conversion truncates one micro off the unit: 5
		// tokens at 33.3 is exactly 166.5 micros (truncated unit books
		// 166), 5 at 4.1 is exactly 20.5 (truncated books 20). The integer
		// formula — round the unit, round the half up — books 15, 32, 167,
		// and 21.
		cases := []struct {
			sellPrice  float64
			tokens     int64
			wantMicros int64
		}{
			{0.29, 50, 15},
			{0.35, 90, 32},
			{33.3, 5, 167},
			{4.1, 5, 21},
		}
		for i, c := range cases {
			f := newTokenFixture(t, nil)
			now := time.Now()
			tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
				{Resolution: "720P", PurchasePrice: 0, SellPrice: c.sellPrice},
			}})
			if err != nil {
				t.Fatalf("marshal tiers: %v", err)
			}
			if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
				Update("video_pricing_tiers", tiers).Error; err != nil {
				t.Fatalf("retier: %v", err)
			}
			task := f.task("1280x720", 5)
			task.ProviderTaskID = fmt.Sprintf("up-half-%d", i)
			if err := f.svc.Create(context.Background(), task, now); err != nil {
				t.Fatalf("create: %v", err)
			}
			tokens := c.tokens
			f.svc.querier = &stubQuerier{answers: []QueryResult{{
				Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageTokens: &tokens,
			}}}
			got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
			if err != nil {
				t.Fatalf("poll: %v", err)
			}
			if !got.Billed || got.BilledMicros != c.wantMicros {
				t.Fatalf("a half-micro bill at %v for %d tokens must round up to %d, got %d",
					c.sellPrice, c.tokens, c.wantMicros, got.BilledMicros)
			}
		}
	})
}

// TestTokenVideoCompletedWithoutUsage: a completion that states no usable
// token count still completes and delivers its video, but bills nothing
// and records the cost as unknown rather than a known free bill. The two
// upstream shapes arrive as different observations with the same missing
// piece (the wire half — a response with no usage object, or a fractional
// count like 108000.5 — is pinned where the dialect is parsed): one
// carries no usage block at all, the other a duration beside the missing
// count, which a token row must keep to itself.
func TestTokenVideoCompletedWithoutUsage(t *testing.T) {
	t.Run("a completion without a usage block", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-token-unknown", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-token-unknown"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v.example/v.mp4",
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if got.Status != rows.VideoTaskCompleted || got.ResultURL == "" {
			t.Fatalf("the task must complete with its video, got %q %q", got.Status, got.ResultURL)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an unbilled completion must still claim its row, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("nothing was chargeable, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-token-unknown").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
	})

	t.Run("a completion whose token count is not an integer", func(t *testing.T) {
		// The observation carries a duration beside the missing count: a
		// per-million-tokens row bills tokens only, so the duration must
		// not leak into the row's seconds or milliseconds, whatever the
		// upstream reported.
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-token-frac", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-token-frac"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v.example/v.mp4",
			UsageSeconds: 5, UsageMs: &ms,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if got.Status != rows.VideoTaskCompleted || got.ResultURL == "" {
			t.Fatalf("the task must complete with its video, got %q %q", got.Status, got.ResultURL)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an unbilled completion must still claim its row, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("nothing was chargeable, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-token-frac").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
		if log.UsageSeconds != 0 || log.UsageMS != nil {
			t.Fatalf("a token row must carry no duration even when one was observed, got %d/%v", log.UsageSeconds, log.UsageMS)
		}
	})
}

// TestPerSecondSettlementFromMillis: a snapshot-priced per-second bill is
// computed from the observed milliseconds, and the whole-second column is
// that duration rounded for the statistics and the CSV — the half-second
// going up.
func TestPerSecondSettlementFromMillis(t *testing.T) {
	cases := []struct {
		name         string
		usageMs      int64
		usageSeconds int
		wantMicros   int64
		wantSeconds  int
	}{
		{"a fractional second bills its milliseconds", 5500, 6, 6_600_000, 6},
		{"a whole number of seconds is exact", 12000, 12, 14_400_000, 12},
		{"half a second rounds up to one second", 500, 1, 600_000, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPricedFixture(t, 1.2, nil) // 1.2 yuan per second at 720P
			now := time.Now()
			seedVideoRequestLog(t, f.db, "req-millis", f.apiKey.ID, now)
			task := f.task(6)
			task.RequestID = "req-millis"
			if err := f.svc.Create(context.Background(), task, now); err != nil {
				t.Fatalf("create: %v", err)
			}
			ms := c.usageMs
			f.svc.querier = &stubQuerier{answers: []QueryResult{{
				Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: c.usageSeconds, UsageMs: &ms,
			}}}
			got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
			if err != nil {
				t.Fatalf("poll: %v", err)
			}
			if !got.Billed || got.BilledMicros != c.wantMicros {
				t.Fatalf("bill = %d, want %d", got.BilledMicros, c.wantMicros)
			}
			if got.UsageSeconds != c.wantSeconds {
				t.Fatalf("whole-second projection = %d, want %d", got.UsageSeconds, c.wantSeconds)
			}
			var row model.RequestLog
			if err := f.db.Where("request_id = ?", "req-millis").First(&row).Error; err != nil {
				t.Fatalf("reload request log: %v", err)
			}
			if row.UsageSeconds != c.wantSeconds || row.UsageMS == nil || *row.UsageMS != c.usageMs {
				t.Fatalf("the request row must carry the exact duration, got %ds at %v", row.UsageSeconds, row.UsageMS)
			}
		})
	}
}

// TestLegacyPerSecondSettlementUnchanged: a row the pre-snapshot code
// created — priced into its estimate, no snapshot — bills the stored rate
// by the old formula, to the micro, no matter what the newer usage columns
// say.
func TestLegacyPerSecondSettlementUnchanged(t *testing.T) {
	t.Run("a priced legacy row bills its stored rate", func(t *testing.T) {
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-legacy", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-legacy"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		// Rewind the row to the upgrade-day shape: no snapshot, the estimate
		// the old submit path stored, no millisecond observation.
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"pricing_snapshot": "", "estimated_micros": 2_400_000,
		}).Error; err != nil {
			t.Fatalf("rewind row: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{
			{Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5},
		}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		// 5 observed seconds at the stored rate 2,400,000 ÷ 4 = 600,000.
		if !got.Billed || got.BilledMicros != 3_000_000 {
			t.Fatalf("the old formula must bill 5s at the stored rate, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-legacy").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 3_000_000 || !row.CostKnown {
			t.Fatalf("the legacy bill must project as a known cost, got cost=%d known=%v", row.CostMicros, row.CostKnown)
		}
		if row.VideoPricingSnapshot != "" {
			t.Fatalf("a legacy row must project no snapshot, got %q", row.VideoPricingSnapshot)
		}
	})

	t.Run("a fractional observation still bills whole seconds", func(t *testing.T) {
		// The legacy formula prices the whole-second column, not the
		// milliseconds: 6 rounded seconds at the stored rate, not 5.5
		// pro-rated — a legacy row has no snapshot price to pro-rate with.
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-legacy-frac", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-legacy-frac"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"pricing_snapshot": "", "estimated_micros": 2_400_000,
		}).Error; err != nil {
			t.Fatalf("rewind row: %v", err)
		}
		ms := int64(5500)
		f.svc.querier = &stubQuerier{answers: []QueryResult{
			{Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: &ms},
		}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		// 6 whole seconds at 600,000 per second — not 5500 ms pro-rated,
		// which would read 3,300,000.
		if !got.Billed || got.BilledMicros != 3_600_000 {
			t.Fatalf("a legacy row must bill its whole seconds, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
	})

	t.Run("no observable duration leaves a legacy row unknown", func(t *testing.T) {
		// A priced legacy row whose completion observed no duration
		// anywhere bills nothing — and records the cost unknown, exactly
		// the reading a snapshot-priced row takes: the stored rate is
		// known, but without a length there is no bill.
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-legacy-blind", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-legacy-blind"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"pricing_snapshot": "", "estimated_micros": 2_400_000,
		}).Error; err != nil {
			t.Fatalf("rewind row: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{
			{Status: rows.VideoTaskCompleted, ResultURL: "https://v"},
		}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("a duration-less legacy completion claims its row at zero, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("nothing was chargeable, spent=%d", f.spent(t))
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-legacy-blind").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 0 || row.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", row.CostMicros, row.CostKnown)
		}
	})
}

// TestLegacyInFlightTaskSettlesWithOldFormula: a task created before the
// snapshot column existed and still in flight when the new code lands —
// its completion writes the observed duration into the newer columns, and
// the bill still comes from the stored estimate, because the snapshot is
// the judge, not the millisecond column.
func TestLegacyInFlightTaskSettlesWithOldFormula(t *testing.T) {
	t.Run("a task in flight across the upgrade bills the stored rate", func(t *testing.T) {
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-inflight", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-inflight"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"pricing_snapshot": "", "estimated_micros": 2_400_000,
		}).Error; err != nil {
			t.Fatalf("rewind row: %v", err)
		}
		// The first observation after the upgrade reports 5.0 seconds, and
		// the completion write lands it on both usage columns.
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{
			{Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: &ms},
		}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if got.UsageSeconds != 5 || got.UsageMs == nil || *got.UsageMs != 5000 {
			t.Fatalf("the completion must land the observed duration, got %d/%v", got.UsageSeconds, got.UsageMs)
		}
		if !got.Billed || got.BilledMicros != 3_000_000 {
			t.Fatalf("an empty snapshot must bill the old formula, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 3_000_000 {
			t.Fatalf("the stored rate must be what the key is charged, spent=%d", f.spent(t))
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-inflight").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 3_000_000 || !row.CostKnown || row.VideoPricingSnapshot != "" {
			t.Fatalf("the projection must keep the legacy shape, got %d known=%v snap=%q",
				row.CostMicros, row.CostKnown, row.VideoPricingSnapshot)
		}
		// The sweep finds the row already billed and charges nothing more.
		if _, err := f.svc.SweepExpired(context.Background(), now.Add(time.Minute)); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if f.spent(t) != 3_000_000 {
			t.Fatalf("the sweep must not recharge a settled row, spent=%d", f.spent(t))
		}
	})

	t.Run("the sweep's makeup charge re-derives the same number", func(t *testing.T) {
		// The crash window: the completion write landed (the millisecond
		// column is filled) but the charge never did. The sweep re-reads
		// the row from the store and must bill the old formula — an empty
		// snapshot is the legacy mark, not the filled millisecond column,
		// and keying on the column would re-price the row to zero.
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-sweep-legacy", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-sweep-legacy"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"pricing_snapshot": "", "estimated_micros": 2_400_000,
		}).Error; err != nil {
			t.Fatalf("rewind row: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"status": rows.VideoTaskCompleted, "usage_seconds": 5, "usage_ms": 5000, "result_url": "https://v",
		}).Error; err != nil {
			t.Fatalf("forge completion: %v", err)
		}
		if _, err := f.svc.SweepExpired(context.Background(), now.Add(time.Minute)); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if f.spent(t) != 3_000_000 {
			t.Fatalf("the sweep must settle the legacy row at the old formula, spent=%d", f.spent(t))
		}
		if _, err := f.svc.SweepExpired(context.Background(), now.Add(2*time.Minute)); err != nil {
			t.Fatalf("second sweep: %v", err)
		}
		if f.spent(t) != 3_000_000 {
			t.Fatalf("the sweep must settle once, spent=%d", f.spent(t))
		}
	})
}

// TestUnpricedVideoSettlementIsUnknown: cost is unknown — never a known
// zero — whenever there is no price to read or no duration to bill on,
// and the duration order prices whole seconds when the millisecond column
// came back empty.
func TestUnpricedVideoSettlementIsUnknown(t *testing.T) {
	t.Run("an unpriced per-second completion bills nothing, unknown", func(t *testing.T) {
		f := newPricedFixture(t, 0.5, nil)
		// The table only prices the large tier, so a 720P ask resolves no
		// price: the row submits unpriced, reserves nothing, and its
		// completion must not later read as a known free bill.
		tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
			{Resolution: "1080P", PurchasePrice: 0, SellPrice: 2},
		}})
		if err != nil {
			t.Fatalf("marshal tiers: %v", err)
		}
		if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
			Update("video_pricing_tiers", tiers).Error; err != nil {
			t.Fatalf("retier: %v", err)
		}
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-unpriced", f.apiKey.ID, now)
		task := f.task(8)
		task.RequestID = "req-unpriced"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if task.EstimatedMicros != 0 || task.PricingSnapshot != "" {
			t.Fatalf("an unpriced submit reserves nothing, got %d %q", task.EstimatedMicros, task.PricingSnapshot)
		}
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: &ms,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an unpriced completion claims its row at zero, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-unpriced").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 0 || row.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", row.CostMicros, row.CostKnown)
		}
		// Unknown cost is not unknown usage: what the upstream reported
		// still lands on the row.
		if row.UsageSeconds != 5 || row.UsageMS == nil || *row.UsageMS != 5000 {
			t.Fatalf("the observed usage must land, got %ds at %v", row.UsageSeconds, row.UsageMS)
		}
	})

	t.Run("a priced completion with no duration anywhere stays unknown", func(t *testing.T) {
		// The observation reached the service with neither a millisecond
		// figure nor a whole-second one: nothing to bill on, and the cost
		// must stay unknown rather than read as free.
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-noduration", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-noduration"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v",
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("a duration-less completion claims its row at zero, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-noduration").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 0 || row.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", row.CostMicros, row.CostKnown)
		}
	})

	t.Run("a completion the millisecond column missed bills its whole seconds", func(t *testing.T) {
		// The duration order: an empty millisecond column falls back to
		// the whole-second observation raised to milliseconds, so a row
		// the upstream reported only in whole seconds bills those seconds.
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-fallback", f.apiKey.ID, now)
		task := f.task(4)
		task.RequestID = "req-fallback"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 2_500_000 {
			t.Fatalf("the whole-second fallback must bill 5s at 0.5, got %d", got.BilledMicros)
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-fallback").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 2_500_000 || !row.CostKnown {
			t.Fatalf("the fallback bill must project as known, got cost=%d known=%v", row.CostMicros, row.CostKnown)
		}
		if row.UsageMS == nil || *row.UsageMS != 5000 {
			t.Fatalf("the row must carry the duration the bill was computed from, got %v", row.UsageMS)
		}
	})
}

// TestVideoSettlementOnce: the once-only guarantees hold for the new
// pricing too — repeated polls of the same completion charge once, and
// the sweep's makeup charge re-derives the same number and lands once.
func TestVideoSettlementOnce(t *testing.T) {
	t.Run("a token bill survives repeated polls", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		task := f.task("1280x720", 5)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		tokens := int64(108000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageTokens: &tokens,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 7_560_000 {
			t.Fatalf("the first settle must bill 7560000, got %d", got.BilledMicros)
		}
		if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(2*time.Second)); err != nil {
			t.Fatalf("repoll: %v", err)
		}
		if f.spent(t) != 7_560_000 {
			t.Fatalf("repeated polls must not double charge, spent=%d", f.spent(t))
		}
	})

	t.Run("the sweep's makeup charge matches the observation and lands once", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		task := f.task("1280x720", 5)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		// Completed and observed but never charged: the crash window the
		// sweep exists for. The reported token count rides the row.
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).Updates(map[string]any{
			"status": rows.VideoTaskCompleted, "usage_tokens": 108000, "result_url": "https://v",
		}).Error; err != nil {
			t.Fatalf("forge completion: %v", err)
		}
		if _, err := f.svc.SweepExpired(context.Background(), now.Add(time.Minute)); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if f.spent(t) != 7_560_000 {
			t.Fatalf("the sweep must re-derive the same bill, spent=%d", f.spent(t))
		}
		if _, err := f.svc.SweepExpired(context.Background(), now.Add(2*time.Minute)); err != nil {
			t.Fatalf("second sweep: %v", err)
		}
		if f.spent(t) != 7_560_000 {
			t.Fatalf("repeated sweeps must not recharge, spent=%d", f.spent(t))
		}
	})
}

// TestVideoTaskPricingNormalizesTierNames: a price table spelled in a
// vendor's dialect still prices the tiers it names — the size folds to the
// gateway's own tier spelling and the match folds case and padding, so the
// snapshot carries the gateway spelling whatever the table wrote.
func TestVideoTaskPricingNormalizesTierNames(t *testing.T) {
	f := newPricedFixture(t, 0.5, nil)
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720p", PurchasePrice: 0, SellPrice: 0.5},
		{Resolution: " 1080P ", PurchasePrice: 0, SellPrice: 1.0},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
		Update("video_pricing_tiers", tiers).Error; err != nil {
		t.Fatalf("retier: %v", err)
	}
	now := time.Now()

	lower := f.task(4) // a 720P-shaped ask
	if err := f.svc.Create(context.Background(), lower, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	if lower.EstimatedMicros != 2_000_000 {
		t.Fatalf("the lowercase tier must price, got %d", lower.EstimatedMicros)
	}
	if lower.PricingSnapshot != `{"billing_mode":"video","resolution":"720P","unit_price":0.5}` {
		t.Fatalf("the snapshot must carry the gateway spelling, got %q", lower.PricingSnapshot)
	}

	padded := f.task(2)
	padded.Size = "1920x1080"
	padded.ProviderTaskID = "up-1080"
	if err := f.svc.Create(context.Background(), padded, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	if padded.EstimatedMicros != 2_000_000 {
		t.Fatalf("the padded tier must price, got %d", padded.EstimatedMicros)
	}
	if padded.PricingSnapshot != `{"billing_mode":"video","resolution":"1080P","unit_price":1}` {
		t.Fatalf("the snapshot must carry the gateway spelling, got %q", padded.PricingSnapshot)
	}
}

// TestSettlementRejectsUnusableSnapshotPrices: the stored snapshot is
// data, and a hand-edited row can carry a price that prices nothing — a
// missing unit price, or a negative one. The settlement reads such a row
// as cost unknown at a zero charge, never as a known free bill and never
// as a negative that would credit the key's spend back.
func TestSettlementRejectsUnusableSnapshotPrices(t *testing.T) {
	t.Run("a snapshot without a unit price prices nothing", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-no-price", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-no-price"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		// Only a hand-edited row loses its price key — the writer always
		// stores one beside the mode.
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).
			Update("pricing_snapshot", `{"billing_mode":"video_token","resolution":"720P"}`).Error; err != nil {
			t.Fatalf("edit snapshot: %v", err)
		}
		// The completion carries a duration beside the countless usage: a
		// token row must not project it, and must not fall back to billing
		// its reservation through the legacy formula either — either way
		// the assertions below go red.
		tokens := int64(108000)
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v",
			UsageTokens: &tokens, UsageSeconds: 5, UsageMs: &ms,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("a price-less snapshot must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("nothing was chargeable, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-no-price").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
		if log.OutputTokens != 0 || log.UsageSeconds != 0 || log.UsageMS != nil {
			t.Fatalf("a token row with an unusable price must write no usage at all, got output=%d seconds=%d ms=%v",
				log.OutputTokens, log.UsageSeconds, log.UsageMS)
		}
	})

	t.Run("a negative unit price cannot credit the key", func(t *testing.T) {
		f := newPricedFixture(t, 1.2, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-neg-price", f.apiKey.ID, now)
		task := f.task(6)
		task.RequestID = "req-neg-price"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).
			Update("pricing_snapshot", `{"billing_mode":"video","resolution":"720P","unit_price":-1.2}`).Error; err != nil {
			t.Fatalf("edit snapshot: %v", err)
		}
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: &ms,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("a negative price must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("a negative price must not move the key's spend, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-neg-price").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
		if log.UsageSeconds != 5 || log.UsageMS == nil || *log.UsageMS != 5000 {
			t.Fatalf("the observed usage must still land, got %ds at %v", log.UsageSeconds, log.UsageMS)
		}
	})

	t.Run("a zero token count reads as no usable count", func(t *testing.T) {
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-zero-tokens", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-zero-tokens"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		zero := int64(0)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageTokens: &zero,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("a zero-token completion must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-zero-tokens").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
	})

	t.Run("a token price past the int64 conversion prices nothing", func(t *testing.T) {
		// A price so large its micros amount passes the int64 ceiling. The
		// conversion guard refuses the amount before it converts — on some
		// platforms the conversion itself yields the most negative int64 —
		// so the bill can never debit the key by a wrapped negative.
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-huge-token-price", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-huge-token-price"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).
			Update("pricing_snapshot", `{"billing_mode":"video_token","resolution":"720P","unit_price":9300000000000}`).Error; err != nil {
			t.Fatalf("edit snapshot: %v", err)
		}
		tokens := int64(108000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageTokens: &tokens,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an overflowing price must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("an overflowing price must not move the key's spend, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-huge-token-price").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
	})

	t.Run("a per-second price past the int64 conversion prices nothing", func(t *testing.T) {
		// The same conversion sits under the per-second bill: an overflowing
		// price must read unknown there too, not debit a wrapped negative
		// against the observed milliseconds.
		f := newPricedFixture(t, 1.2, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-huge-second-price", f.apiKey.ID, now)
		task := f.task(6)
		task.RequestID = "req-huge-second-price"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).
			Update("pricing_snapshot", `{"billing_mode":"video","resolution":"720P","unit_price":9300000000000}`).Error; err != nil {
			t.Fatalf("edit snapshot: %v", err)
		}
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: &ms,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an overflowing price must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("an overflowing price must not move the key's spend, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-huge-second-price").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
		if log.UsageSeconds != 5 || log.UsageMS == nil || *log.UsageMS != 5000 {
			t.Fatalf("the observed usage must still land, got %ds at %v", log.UsageSeconds, log.UsageMS)
		}
	})

	t.Run("a price whose product cannot be represented prices nothing", func(t *testing.T) {
		// A huge-but-representable unit price (5e12 converts cleanly) overflows
		// the token product instead: the product bound reads the cost as
		// unknown rather than wrapping the counter.
		f := newTokenFixture(t, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-product-overflow", f.apiKey.ID, now)
		task := f.task("1280x720", 5)
		task.RequestID = "req-product-overflow"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).
			Update("pricing_snapshot", `{"billing_mode":"video_token","resolution":"720P","unit_price":5000000000000}`).Error; err != nil {
			t.Fatalf("edit snapshot: %v", err)
		}
		tokens := int64(108000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageTokens: &tokens,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an unrepresentable product must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("an unrepresentable product must not move the key's spend, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-product-overflow").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
	})

	t.Run("a per-second price whose product cannot be represented prices nothing", func(t *testing.T) {
		// The unit converts cleanly at 5e12 yuan a second; five observed
		// seconds then price past what the column holds. The bill reads
		// unknown — never a negative wrapped against the key's spend — and
		// the observed usage still lands on the row. The row arrives here
		// hand-edited: the submit-time gates now refuse an overflowing
		// ask outright, and only a row edited past them can carry the
		// price for the settlement side to read.
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-second-product-overflow", f.apiKey.ID, now)
		task := f.task(6)
		task.RequestID = "req-second-product-overflow"
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", task.ID).
			Update("pricing_snapshot", `{"billing_mode":"video","resolution":"720P","unit_price":5000000000000}`).Error; err != nil {
			t.Fatalf("edit snapshot: %v", err)
		}
		ms := int64(5000)
		f.svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: &ms,
		}}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 {
			t.Fatalf("an unrepresentable product must bill nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 0 {
			t.Fatalf("an unrepresentable product must not move the key's spend, spent=%d", f.spent(t))
		}
		var log model.RequestLog
		if err := f.db.Where("request_id = ?", "req-second-product-overflow").First(&log).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if log.CostMicros != 0 || log.CostKnown {
			t.Fatalf("the cost must stay unknown, got cost=%d known=%v", log.CostMicros, log.CostKnown)
		}
		if log.UsageSeconds != 5 || log.UsageMS == nil || *log.UsageMS != 5000 {
			t.Fatalf("the observed usage must still land, got %ds at %v", log.UsageSeconds, log.UsageMS)
		}
	})
}

// TestMicrosOf pins the conversion guard on its own: whatever the money
// column can hold converts, and everything else — a negative, a NaN, an
// infinity, an amount at or past the int64 ceiling — is refused before it
// converts. The verdict is read off the amount, never off a conversion Go
// leaves undefined out of range, so it holds on every platform.
func TestMicrosOf(t *testing.T) {
	cases := []struct {
		name   string
		amount float64
		want   int64
		ok     bool
	}{
		{"zero", 0, 0, true},
		{"an ordinary amount", 1_500_000, 1_500_000, true},
		{"the largest amount below the ceiling", maxMicros - 1024, int64(maxMicros - 1024), true},
		{"at the ceiling", maxMicros, 0, false},
		{"past the ceiling", 1e19, 0, false},
		{"negative", -1, 0, false},
		{"not a number", math.NaN(), 0, false},
		{"infinite", math.Inf(1), 0, false},
	}
	for _, c := range cases {
		got, ok := microsOf(c.amount)
		if got != c.want || ok != c.ok {
			t.Fatalf("%s: microsOf(%v) = %d, %v; want %d, %v", c.name, c.amount, got, ok, c.want, c.ok)
		}
	}
}

// TestReserveHoldsOnlyWhatTheColumnHolds pins the reservation's conversions
// in both modes: an ordinary price reserves its number exactly as before, and
// a price whose estimate the money column cannot hold reserves nothing and
// reports it — in the per-second mode when the unit alone or unit × seconds
// passes the ceiling, in the token mode when the margined estimate does —
// the report the submit-time gates turn into a refusal.
func TestReserveHoldsOnlyWhatTheColumnHolds(t *testing.T) {
	perSecond := func(price float64) pricingSnapshot {
		return pricingSnapshot{BillingMode: rows.BillingModeVideo, Resolution: "720P", UnitPrice: price}
	}
	perToken := func(price float64) pricingSnapshot {
		return pricingSnapshot{BillingMode: rows.BillingModeVideoToken, Resolution: "720P", UnitPrice: price}
	}
	cases := []struct {
		name    string
		snap    pricingSnapshot
		seconds int
		want    int64
		fits    bool
	}{
		{"per-second at an ordinary price", perSecond(1.2), 5, 6_000_000, true},
		{"per-second, unit past the ceiling", perSecond(1e13), 5, 0, false},
		{"per-second, unit × seconds past the ceiling", perSecond(5e12), 5, 0, false},
		{"per-second, not a number", perSecond(math.NaN()), 5, 0, false},
		{"per-second, infinite", perSecond(math.Inf(1)), 5, 0, false},
		{"token at an ordinary price", perToken(70), 5, 8_368_360, true},
		{"token, estimate past the ceiling", perToken(1e14), 5, 0, false},
		{"token, not a number", perToken(math.NaN()), 5, 0, false},
		{"a tier off the table", pricingSnapshot{BillingMode: rows.BillingModeVideoToken, Resolution: "768P", UnitPrice: 70}, 5, 0, true},
		{"no seconds", perSecond(1.2), 0, 0, true},
	}
	for _, c := range cases {
		got, fits := reserveMicros(c.snap, c.seconds)
		if got != c.want || fits != c.fits {
			t.Fatalf("%s: reserve = %d, %v; want %d, %v", c.name, got, fits, c.want, c.fits)
		}
	}

	t.Run("a price with no representable estimate is refused at both gates", func(t *testing.T) {
		limit := int64(10_000_000) // ten yuan
		f := newPricedFixture(t, 1e13, &limit)
		now := time.Now().UTC()
		task := f.task(5)
		err := f.svc.Create(context.Background(), task, now)
		var overflow *PricingOverflowError
		if !errors.As(err, &overflow) {
			t.Fatalf("the create must refuse a reservation the column cannot hold, got %v", err)
		}
		if overflow.UnitPrice != 1e13 || overflow.Seconds != 5 {
			t.Fatalf("the refusal must name the price that overflowed, got %+v", overflow)
		}
		if !strings.Contains(overflow.Error(), "beyond the largest amount the money column can hold") {
			t.Fatalf("the refusal must say the price is beyond the representable range, got %q", overflow.Error())
		}
		var rows_ int64
		f.db.Model(&rows.VideoTask{}).Count(&rows_)
		if rows_ != 0 {
			t.Fatalf("a refused submit must not leave a task row behind, got %d", rows_)
		}
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 5, false); !errors.As(err, &overflow) {
			t.Fatalf("the precheck must refuse the certain overflow, got %v", err)
		}
		if overflow.UnitPrice != 1e13 || overflow.Seconds != 5 {
			t.Fatalf("the precheck's refusal must name the price that overflowed, got %+v", overflow)
		}
	})

	t.Run("a huge but representable price still submits", func(t *testing.T) {
		// Nine hundred thousand yuan a second over five seconds lands past
		// any sane budget but inside the money column: the narrow criterion
		// refuses only what cannot be represented, and this submits —
		// on a key with no limit, so the budget arithmetic cannot be the
		// reason it passes.
		f := newPricedFixture(t, 9e11, nil)
		now := time.Now().UTC()
		task := f.task(5)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if task.EstimatedMicros != 4_500_000_000_000_000_000 {
			t.Fatalf("the estimate = %d, want the full representable reservation", task.EstimatedMicros)
		}
		if err := f.svc.PrecheckBudget(context.Background(), f.apiKey.ID, "video-priced", "720x1280", 5, false); err != nil {
			t.Fatalf("a representable price must pass the precheck on an unlimited key, got %v", err)
		}
	})
}

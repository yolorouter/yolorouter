package videotask

// The served-model repricing: the upstream names the model that actually
// rendered the task (the vendor downgrades a busy prime tier and bills by
// the standard one), and the settlement follows that account — the served
// model's own price at the row's tier, on the side the row bills on. A
// downgrade whose served model prices nothing usable settles at the
// submit-time snapshot and says so on the row, never stopping the
// settlement for the missing price.

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"

	"gorm.io/gorm"
)

// servedFixture is the downgrade's own shape: one provider carrying two
// gateway models' candidates — the prime spelling the mapping submits
// with, and the standard model the vendor's usage block names when it
// downgrades — each priced per the vendor's published table.
type servedFixture struct {
	db             *gorm.DB
	apiKey         *rows.APIKey
	primeCandidate *rows.ModelCandidate
}

func newServedFixture(t *testing.T) *servedFixture {
	t.Helper()
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "served-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	primeModel := &rows.Model{Name: "wan3.0-video", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(primeModel).Error; err != nil {
		t.Fatalf("seed prime model: %v", err)
	}
	standardModel := &rows.Model{Name: "wan3.0-video-standard", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(standardModel).Error; err != nil {
		t.Fatalf("seed standard model: %v", err)
	}
	primeTiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0.45, SellPrice: 0.9},
	}})
	if err != nil {
		t.Fatalf("marshal prime tiers: %v", err)
	}
	prime := &rows.ModelCandidate{
		ModelID: primeModel.ID, ProviderID: provider.ID, ProviderModelName: "wan3.0-video-prime",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: primeTiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(prime).Error; err != nil {
		t.Fatalf("seed prime candidate: %v", err)
	}
	standardTiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0.3, SellPrice: 0.6},
	}})
	if err != nil {
		t.Fatalf("marshal standard tiers: %v", err)
	}
	standard := &rows.ModelCandidate{
		ModelID: standardModel.ID, ProviderID: provider.ID, ProviderModelName: "wan3.0-video",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: standardTiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(standard).Error; err != nil {
		t.Fatalf("seed standard candidate: %v", err)
	}
	key := &rows.APIKey{
		KeyHash: "hash-served", KeyPrefix: "sk-yr-served", Status: rows.APIKeyStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	return &servedFixture{db: db, apiKey: key, primeCandidate: prime}
}

// servedTask submits against the prime mapping, with the request row the
// settlement projects onto already in place.
func (f *servedFixture) servedTask(t *testing.T, svc *Service, providerTaskID string) *rows.VideoTask {
	t.Helper()
	now := time.Now().UTC()
	task := &rows.VideoTask{
		APIKeyID: f.apiKey.ID, ModelID: f.primeCandidate.ModelID, ModelName: "wan3.0-video",
		CandidateID: f.primeCandidate.ID, ProviderID: f.primeCandidate.ProviderID,
		ProviderModelName: "wan3.0-video-prime", ProviderTaskID: providerTaskID,
		DestinationVersion: 1, RequestID: "req-" + providerTaskID,
		Size: "1280x720", Seconds: 8,
	}
	if err := svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	log := &model.RequestLog{RequestID: task.RequestID, APIKeyID: &f.apiKey.ID, ModelName: "wan3.0-video", StatusCode: 200, CreatedAt: now}
	if err := f.db.Create(log).Error; err != nil {
		t.Fatalf("seed request log: %v", err)
	}
	return task
}

func (f *servedFixture) readRow(t *testing.T, id string) model.VideoTask {
	t.Helper()
	var row model.VideoTask
	if err := f.db.Where("id = ?", id).First(&row).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	return row
}

func (f *servedFixture) readRequestLog(t *testing.T, requestID string) model.RequestLog {
	t.Helper()
	var log model.RequestLog
	if err := f.db.Where("request_id = ?", requestID).First(&log).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	return log
}

func (f *servedFixture) keySpent(t *testing.T) int64 {
	t.Helper()
	var key rows.APIKey
	if err := f.db.Where("id = ?", f.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	return key.BudgetSpentMicros
}

// The downgrade the vendor documents: a prime submit the standard model
// finished. The answer names the served model, the row records it, and
// the settlement prices both sides of the row at the served model's own
// 720P rung — the amount charged to the caller and the cost the request
// row records, 6000ms at the standard sell price instead of the prime
// one the submit froze.
func TestSettlementServedModelRepricesBothSides(t *testing.T) {
	f := newServedFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	// A DIFFERENT provider carrying a candidate with the same served
	// provider model name, priced absurdly: the repricing searches the
	// row's own provider, and this row must never price from it.
	otherProvider := &model.Provider{Name: "served-provider-elsewhere", ProviderType: "openai", BaseURL: "https://elsewhere.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(otherProvider).Error; err != nil {
		t.Fatalf("seed other provider: %v", err)
	}
	elsewhere := &rows.ModelCandidate{
		ModelID: f.primeCandidate.ModelID, ProviderID: otherProvider.ID, ProviderModelName: "wan3.0-video",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: func() string {
			raw, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
				{Resolution: "720P", PurchasePrice: 9, SellPrice: 9.9},
			}})
			if err != nil {
				t.Fatalf("marshal elsewhere tiers: %v", err)
			}
			return raw
		}(),
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 2,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(elsewhere).Error; err != nil {
		t.Fatalf("seed elsewhere candidate: %v", err)
	}
	svc := NewService(testStoreFrom(f.db), nil)
	task := f.servedTask(t, svc, "up-downgraded")

	q := &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
		ServedModel: strPtr("wan3.0-video"),
	}}}
	svc.querier = q
	got, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != rows.VideoTaskCompleted || !got.Billed {
		t.Fatalf("the downgrade must complete and settle, got %s billed=%v", got.Status, got.Billed)
	}

	row := f.readRow(t, task.ID)
	// The row carries the upstream's own account of what rendered it.
	if row.ServedModel == nil || *row.ServedModel != "wan3.0-video" {
		t.Fatalf("the row must record the served model, got %v", row.ServedModel)
	}
	// 6000ms at the STANDARD sell rung (0.6 yuan/s) — the prime snapshot's
	// 0.9 would have billed 5,400,000, and that is exactly the overcharge
	// this repricing exists to remove.
	if row.ServedModelPriceFallback {
		t.Fatalf("the served model's own price decided the settlement — no fallback")
	}
	if row.BilledMicros != 3_600_000 {
		t.Fatalf("billed = %d, want the served model's sell price 3600000", row.BilledMicros)
	}
	log := f.readRequestLog(t, task.RequestID)
	if log.CostMicros != 3_600_000 || !log.CostKnown {
		t.Fatalf("the request row's cost must re-price with the settlement, got cost=%d known=%v", log.CostMicros, log.CostKnown)
	}
	// The projection names the pricing that decided it — the served
	// model's own 720P rung, not the prime snapshot the submit froze.
	if !strings.Contains(log.VideoPricingSnapshot, `"resolution":"720P"`) ||
		!strings.Contains(log.VideoPricingSnapshot, `"unit_price":0.6`) {
		t.Fatalf("the request row must project the served model's pricing, got %s", log.VideoPricingSnapshot)
	}
	if spent := f.keySpent(t); spent != 3_600_000 {
		t.Fatalf("the key's spend must book the re-priced charge, got %d", spent)
	}
	// The submit-time snapshot stays frozen on the row — the wall that
	// keeps a later price edit from re-pricing an in-flight task; the
	// repricing lives in the settlement, not in a rewritten snapshot.
	if !strings.Contains(row.PricingSnapshot, `"unit_price":0.9`) {
		t.Fatalf("the submit-time snapshot must stand untouched, got %s", row.PricingSnapshot)
	}
}

// A store error reading the served candidate aborts the settlement —
// the row stays completed-unbilled, nothing is charged, the request row
// stays unset — and the next observation re-runs it, this time landing
// the full repricing. Falling back to the snapshot on a transient error
// would settle the row at a price nothing vouched for, forever.
func TestSettlementServedModelStoreErrorRetries(t *testing.T) {
	f := newServedFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)
	task := f.servedTask(t, svc, "up-store-error")

	// The store's served-candidate read fails once, transiently; the rest
	// of the store keeps working.
	store := &flakyServedCandidateStore{testStore: testStoreFrom(f.db)}
	store.failNext.Store(true)
	svc.store = store
	svc.querier = &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
		ServedModel: strPtr("wan3.0-video"),
	}}}
	if _, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("get: %v", err)
	}
	// The observation landed (the completion is on the row); the
	// settlement did not.
	row := f.readRow(t, task.ID)
	if row.Status != model.VideoTaskCompleted {
		t.Fatalf("the completion must land even when the pricing read fails, got %s", row.Status)
	}
	if row.Billed || row.BilledMicros != 0 {
		t.Fatalf("an aborted settlement must leave the row unbilled, got billed=%v micros=%d", row.Billed, row.BilledMicros)
	}
	log := f.readRequestLog(t, task.RequestID)
	if log.CostMicros != 0 || log.CostKnown {
		t.Fatalf("the request row must stay unset, got cost=%d known=%v", log.CostMicros, log.CostKnown)
	}

	// The error was transient — the failing read already consumed the
	// toggle — so the next read succeeds and the settlement lands the
	// full repricing.
	if _, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(3*time.Second)); err != nil {
		t.Fatalf("retried get: %v", err)
	}
	row = f.readRow(t, task.ID)
	if !row.Billed || row.BilledMicros != 3_600_000 {
		t.Fatalf("the retried settlement must re-price, got billed=%v micros=%d", row.Billed, row.BilledMicros)
	}
	if row.ServedModelPriceFallback {
		t.Fatalf("the retried settlement is the served model's own price, not a fallback")
	}
	log = f.readRequestLog(t, task.RequestID)
	if log.CostMicros != 3_600_000 {
		t.Fatalf("the request row must carry the re-priced cost, got %d", log.CostMicros)
	}
}

// flakyServedCandidateStore fails the served-candidate read on demand —
// one toggle, so the retry half of the pin can watch it recover.
type flakyServedCandidateStore struct {
	*testStore
	failNext atomic.Bool
}

func (s *flakyServedCandidateStore) FindModelCandidateByProviderAndModelName(ctx context.Context, providerID uint, providerModelName string) (*rows.ModelCandidate, error) {
	if s.failNext.CompareAndSwap(true, false) {
		return nil, errors.New("transient store outage")
	}
	return s.testStore.FindModelCandidateByProviderAndModelName(ctx, providerID, providerModelName)
}

// A probe row bills the gateway's own cost, so its downgrade re-prices on
// the served model's PURCHASE rung — the same tier, the cost side the
// probe rows settle on.
func TestSettlementServedModelProbeRowPricesPurchaseSide(t *testing.T) {
	f := newServedFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)

	task := &rows.VideoTask{
		ModelID: f.primeCandidate.ModelID, ModelName: "wan3.0-video",
		CandidateID: f.primeCandidate.ID, ProviderID: f.primeCandidate.ProviderID,
		ProviderModelName: "wan3.0-video-prime", ProviderTaskID: "probe-downgraded",
		DestinationVersion: 1,
		Size:               "720P", Seconds: 4,
	}
	if err := svc.CreateProbeTask(ctx, task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}

	q := &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
		ServedModel: strPtr("wan3.0-video"),
	}}}
	sweep := NewService(testStoreFrom(f.db), q)
	if _, err := sweep.SweepExpired(ctx, now.Add(time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	row := f.readRow(t, task.ID)
	if row.Status != model.VideoTaskCompleted || !row.Billed {
		t.Fatalf("the probe downgrade must complete and settle, got %s billed=%v", row.Status, row.Billed)
	}
	if row.ServedModelPriceFallback {
		t.Fatalf("the probe row's downgrade re-priced on the purchase side — no fallback")
	}
	// 6000ms at the STANDARD purchase rung (0.3 yuan/s) — the cost the
	// vendor actually charged, not the prime purchase price the submit
	// froze (which would have recorded 2,700,000).
	if row.BilledMicros != 1_800_000 {
		t.Fatalf("billed = %d, want the served model's purchase price 1800000", row.BilledMicros)
	}
}

// Every fallback lands billed: a downgrade whose served model prices
// nothing this row can use settles at the submit-time snapshot price and
// records the miss on the row — never stopping the settlement for the
// missing price.
func TestSettlementServedModelFallback(t *testing.T) {
	f := newServedFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()

	t.Run("no candidate for the served model", func(t *testing.T) {
		svc := NewService(testStoreFrom(f.db), nil)
		task := f.servedTask(t, svc, "up-no-candidate")
		svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
			ServedModel: strPtr("wan3.0-video-unheard-of"),
		}}}
		got, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status != rows.VideoTaskCompleted || !got.Billed {
			t.Fatalf("the fallback must still settle, got %s billed=%v", got.Status, got.Billed)
		}
		row := f.readRow(t, task.ID)
		if row.ServedModel == nil || *row.ServedModel != "wan3.0-video-unheard-of" {
			t.Fatalf("the downgrade itself is still recorded, got %v", row.ServedModel)
		}
		if !row.ServedModelPriceFallback {
			t.Fatalf("the fallback must record that the served model priced nothing")
		}
		// The snapshot price stands: 6000ms at the prime sell rung.
		if row.BilledMicros != 5_400_000 {
			t.Fatalf("billed = %d, want the snapshot price 5400000", row.BilledMicros)
		}
		log := f.readRequestLog(t, task.RequestID)
		if log.CostMicros != 5_400_000 {
			t.Fatalf("the request row must carry the snapshot price, got %d", log.CostMicros)
		}
		// The projection names the pricing that decided it — the fallback
		// settled by the submit-time snapshot, so that is what the request
		// row carries.
		if !strings.Contains(log.VideoPricingSnapshot, `"unit_price":0.9`) {
			t.Fatalf("the request row must project the snapshot the fallback settled by, got %s", log.VideoPricingSnapshot)
		}
	})

	t.Run("the served model prices no tier for this row", func(t *testing.T) {
		// A standard candidate whose table prices only the 1080P rung: the
		// row's 720P tier has no price on the served model's side.
		model1080 := &rows.Model{Name: "wan3.0-video-1080-only", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
		if err := f.db.Create(model1080).Error; err != nil {
			t.Fatalf("seed 1080-only model: %v", err)
		}
		standardOnly1080 := &rows.ModelCandidate{
			ModelID: model1080.ID, ProviderID: f.primeCandidate.ProviderID,
			ProviderModelName: "wan3.0-video-1080-only",
			BillingMode:       rows.BillingModeVideo,
			VideoPricingTiers: func() string {
				raw, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
					{Resolution: "1080P", PurchasePrice: 0.5, SellPrice: 1.2},
				}})
				if err != nil {
					t.Fatalf("marshal tiers: %v", err)
				}
				return raw
			}(),
			ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 2,
			VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
		}
		if err := f.db.Create(standardOnly1080).Error; err != nil {
			t.Fatalf("seed 1080-only candidate: %v", err)
		}
		svc := NewService(testStoreFrom(f.db), nil)
		task := f.servedTask(t, svc, "up-no-tier")
		svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
			ServedModel: strPtr("wan3.0-video-1080-only"),
		}}}
		got, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status != rows.VideoTaskCompleted || !got.Billed {
			t.Fatalf("the fallback must still settle, got %s billed=%v", got.Status, got.Billed)
		}
		row := f.readRow(t, task.ID)
		if !row.ServedModelPriceFallback {
			t.Fatalf("a tier the served model does not price must fall back")
		}
		if row.BilledMicros != 5_400_000 {
			t.Fatalf("billed = %d, want the snapshot price 5400000", row.BilledMicros)
		}
	})

	t.Run("the served model bills a different quantity", func(t *testing.T) {
		// A candidate that bills per million tokens: its numbers mean
		// something else, and the snapshot's per-second settlement stands.
		tokenModel := &rows.Model{Name: "wan3.0-video-token-priced", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
		if err := f.db.Create(tokenModel).Error; err != nil {
			t.Fatalf("seed token-priced model: %v", err)
		}
		tokenPriced := &rows.ModelCandidate{
			ModelID: tokenModel.ID, ProviderID: f.primeCandidate.ProviderID,
			ProviderModelName: "wan3.0-video-token-priced",
			BillingMode:       rows.BillingModeVideoToken,
			VideoPricingTiers: func() string {
				raw, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
					{Resolution: "720P", PurchasePrice: 0.3, SellPrice: 0.6},
				}})
				if err != nil {
					t.Fatalf("marshal tiers: %v", err)
				}
				return raw
			}(),
			ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 2,
			VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
		}
		if err := f.db.Create(tokenPriced).Error; err != nil {
			t.Fatalf("seed token-priced candidate: %v", err)
		}
		svc := NewService(testStoreFrom(f.db), nil)
		task := f.servedTask(t, svc, "up-other-mode")
		svc.querier = &stubQuerier{answers: []QueryResult{{
			Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
			ServedModel: strPtr("wan3.0-video-token-priced"),
		}}}
		got, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status != rows.VideoTaskCompleted || !got.Billed {
			t.Fatalf("the fallback must still settle, got %s billed=%v", got.Status, got.Billed)
		}
		row := f.readRow(t, task.ID)
		if !row.ServedModelPriceFallback {
			t.Fatalf("a served model that bills a different quantity must fall back")
		}
		if row.BilledMicros != 5_400_000 {
			t.Fatalf("billed = %d, want the snapshot price 5400000", row.BilledMicros)
		}
	})
}

// No downgrade, no repricing: an answer that names no served model, or
// one that names the model the submit already used, settles exactly as
// the submit-time snapshot says — the shared shape every existing
// settlement test pins.
func TestSettlementServedModelSameNameStands(t *testing.T) {
	f := newServedFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)
	task := f.servedTask(t, svc, "up-same-name")
	svc.querier = &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
		ServedModel: strPtr("wan3.0-video-prime"),
	}}}
	got, err := svc.Get(ctx, f.apiKey.ID, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != rows.VideoTaskCompleted || !got.Billed {
		t.Fatalf("the same-name answer must settle normally, got %s billed=%v", got.Status, got.Billed)
	}
	row := f.readRow(t, task.ID)
	if row.ServedModel == nil || *row.ServedModel != "wan3.0-video-prime" {
		t.Fatalf("the same-name served model is still recorded, got %v", row.ServedModel)
	}
	if row.ServedModelPriceFallback {
		t.Fatalf("the same-name answer is not a downgrade and prices nothing anew")
	}
	// The snapshot price stands: 6000ms at the prime sell rung.
	if row.BilledMicros != 5_400_000 {
		t.Fatalf("billed = %d, want the snapshot price 5400000", row.BilledMicros)
	}

	// An answer that names nothing at all is the every-day shape.
	unnamed := f.servedTask(t, svc, "up-unnamed")
	svc.querier = &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
	}}}
	if _, err = svc.Get(ctx, f.apiKey.ID, unnamed.ID, now.Add(2*time.Second)); err != nil {
		t.Fatalf("get: %v", err)
	}
	row = f.readRow(t, unnamed.ID)
	if row.ServedModel != nil {
		t.Fatalf("an answer that names no model must leave the column NULL, got %v", row.ServedModel)
	}
	if row.BilledMicros != 5_400_000 || row.ServedModelPriceFallback {
		t.Fatalf("the unnamed answer settles on the snapshot, got micros=%d fallback=%v", row.BilledMicros, row.ServedModelPriceFallback)
	}
}

func strPtr(v string) *string { return &v }

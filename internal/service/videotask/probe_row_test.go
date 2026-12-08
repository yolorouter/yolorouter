package videotask

// The probe-originated task row: what a probe submit records, what its
// first query writes, and what its settlement charges — a probe is a cost
// the gateway paid (the purchase side of the candidate's table), belongs
// to no key, and must therefore never appear in any key's budgets.

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/testutil"

	"gorm.io/gorm"
)

func msPtr(v int64) *int64 { return &v }

func int64Ptr(v int64) *int64 { return &v }

// probeFixture is one candidate whose table prices the 480P tier on both
// sides — a probe of it records the PURCHASE side — plus a key the
// budget assertions read.
type probeFixture struct {
	db        *gorm.DB
	svc       *Service
	apiKey    *rows.APIKey
	candidate *rows.ModelCandidate
}

func newProbeFixture(t *testing.T, purchasePrice, sellPrice float64, limitMicros *int64) *probeFixture {
	t.Helper()
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "probe-priced-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	m := &rows.Model{Name: "probe-priced", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(m).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "480P", PurchasePrice: purchasePrice, SellPrice: sellPrice},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	cand := &rows.ModelCandidate{
		ModelID: m.ID, ProviderID: provider.ID, ProviderModelName: "doubao-seedance-2-0-260128",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: tiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(cand).Error; err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
	key := &rows.APIKey{
		KeyHash: "hash-probe-priced", KeyPrefix: "sk-yr-probe-priced", Status: rows.APIKeyStatusActive,
		BudgetLimitMicros: limitMicros, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	return &probeFixture{db: db, svc: NewService(testStoreFrom(db), nil), apiKey: key, candidate: cand}
}

func (f *probeFixture) keySpent(t *testing.T) int64 {
	t.Helper()
	var key rows.APIKey
	if err := f.db.Where("id = ?", f.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	return key.BudgetSpentMicros
}

// A probe row prices on the PURCHASE side of the probed candidate's table
// — the resolution word the probe submits ("480p", the dialect's own
// spelling) folds to the tier the table names — and records its estimate
// at that unit. The row belongs to no key: source 'probe', APIKeyID zero.
func TestProbeRowSettlesAtPurchasePrice(t *testing.T) {
	f := newProbeFixture(t, 0.2, 0.9, nil) // purchase 0.2, sell 0.9 yuan/s at 480P
	now := time.Now().UTC()
	task := &rows.VideoTask{
		ModelID: f.candidate.ModelID, ModelName: "probe-priced",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: "cgt-1",
		DestinationVersion: 1,
		Size:               "480p", Seconds: 4,
	}
	if err := f.svc.CreateProbeTask(context.Background(), task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}
	if task.Source != rows.VideoTaskSourceProbe {
		t.Fatalf("a probe row must carry source 'probe', got %q", task.Source)
	}
	if task.APIKeyID != 0 {
		t.Fatalf("a probe row belongs to no key, got %d", task.APIKeyID)
	}
	// 4s × 0.2 yuan/s at the PURCHASE unit — the sell side (0.9) must
	// never touch a probe row's numbers.
	if task.EstimatedMicros != 800_000 {
		t.Fatalf("estimated = %d, want the purchase estimate 800000", task.EstimatedMicros)
	}
	var snap struct {
		BillingMode string  `json:"billing_mode"`
		Resolution  string  `json:"resolution"`
		UnitPrice   float64 `json:"unit_price"`
	}
	if err := json.Unmarshal([]byte(task.PricingSnapshot), &snap); err != nil {
		t.Fatalf("snapshot JSON: %v (%s)", err, task.PricingSnapshot)
	}
	if snap.UnitPrice != 0.2 || snap.Resolution != "480P" || snap.BillingMode != rows.BillingModeVideo {
		t.Fatalf("the probe row must freeze the purchase unit at the folded tier, got %+v", snap)
	}

	// The first query lands the completion with its observation, and the
	// reconciliation pass settles the row exactly once at that purchase
	// price.
	if err := f.svc.RecordProbeQueryResult(context.Background(), task.ID, QueryResult{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: msPtr(5000),
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record first query: %v", err)
	}
	if _, err := f.svc.SweepExpired(context.Background(), now.Add(2*time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := f.svc.store.FindVideoTaskForOwner(context.Background(), f.apiKey.ID, task.ID); err == nil {
		// A probe row must not be findable through a key-scoped read —
		// the owning key's included. The settled read below goes by id.
		t.Fatalf("a probe row must be invisible to every key-scoped read")
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload probe row: %v", err)
	}
	if reloaded.Status != model.VideoTaskCompleted || !reloaded.Billed {
		t.Fatalf("a completed probe row must settle through the reconciliation pass, got status %s billed %v", reloaded.Status, reloaded.Billed)
	}
	// 5000ms × 0.2 yuan/s — the purchase cost, not the sell price.
	if reloaded.BilledMicros != 1_000_000 {
		t.Fatalf("billed = %d, want the purchase cost 1000000", reloaded.BilledMicros)
	}
}

// A probe of a mapping that is not stored yet (a preview, a
// test-and-create) carries no candidate and so no snapshot: its
// completion settles as cost unknown — billed at zero, never a known
// free bill.
func TestProbeRowSettlesCostUnknownWithoutPrice(t *testing.T) {
	f := newProbeFixture(t, 0.2, 0.9, nil)
	now := time.Now().UTC()
	task := &rows.VideoTask{
		ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: "cgt-2",
		Size: "480p", Seconds: 4,
	}
	if err := f.svc.CreateProbeTask(context.Background(), task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}
	if task.PricingSnapshot != "" || task.EstimatedMicros != 0 {
		t.Fatalf("a probe with no candidate must carry no snapshot and no estimate, got %q / %d", task.PricingSnapshot, task.EstimatedMicros)
	}

	// The settle-side reading of an empty snapshot is the legacy formula,
	// which for an unreserved row has no rate to read: cost unknown.
	bill := settleBill(&rows.VideoTask{Seconds: 4, UsageSeconds: 5})
	if bill.costKnown || bill.costMicros != 0 {
		t.Fatalf("an unpriced probe row must read cost unknown, got %+v", bill)
	}

	// And a priced probe row whose completion observed no duration reads
	// the same way — unknown, not a known zero.
	bill = settleBill(&rows.VideoTask{Seconds: 4, PricingSnapshot: task_PricedSnapshot()})
	if bill.costKnown || bill.costMicros != 0 {
		t.Fatalf("a completion with no observed duration must read cost unknown, got %+v", bill)
	}

	if err := f.svc.RecordProbeQueryResult(context.Background(), task.ID, QueryResult{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: msPtr(5000),
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record first query: %v", err)
	}
	if _, err := f.svc.SweepExpired(context.Background(), now.Add(2*time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload probe row: %v", err)
	}
	if !reloaded.Billed || reloaded.BilledMicros != 0 {
		t.Fatalf("the row is claimed once even when the cost stays unknown, got billed=%v micros=%d", reloaded.Billed, reloaded.BilledMicros)
	}
}

// task_PricedSnapshot is a well-formed per-second snapshot JSON with a
// usable price, for the settle-side readings that need one.
func task_PricedSnapshot() string {
	return `{"billing_mode":"video","resolution":"480P","unit_price":0.2}`
}

// The probe never moves anyone's money: it runs no budget gate (a probe
// is deliberately not anyone's reservation), its row never enters any
// key's in-flight sum, and its settlement books no key's spend — even
// with a candidate price and a real charge on the row.
func TestProbeRowSettlementNeverTouchesKeyBudgets(t *testing.T) {
	// A 1-micro limit: a relay submit would refuse, a probe must not care.
	f := newProbeFixture(t, 0.2, 0.9, int64Ptr(1))
	now := time.Now().UTC()
	ctx := context.Background()

	task := &rows.VideoTask{
		ModelID: f.candidate.ModelID, ModelName: "probe-priced",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: "cgt-3",
		DestinationVersion: 1,
		Size:               "480p", Seconds: 4,
	}
	if err := f.svc.CreateProbeTask(ctx, task, now); err != nil {
		t.Fatalf("a probe must run no budget gate, got %v", err)
	}
	if task.EstimatedMicros != 800_000 {
		t.Fatalf("estimated = %d, want 800000", task.EstimatedMicros)
	}
	// The in-flight sum that holds every relay reservation together reads
	// zero while the probe's estimate stands.
	inFlight, err := f.svc.store.SumInFlightVideoEstimated(ctx, f.apiKey.ID)
	if err != nil {
		t.Fatalf("sum in flight: %v", err)
	}
	if inFlight != 0 {
		t.Fatalf("a probe row must enter no key's in-flight sum, got %d", inFlight)
	}

	// Settle the probe row's completion and watch the key's spend: the
	// charge lands on the row, nowhere on a key.
	if err := f.svc.RecordProbeQueryResult(ctx, task.ID, QueryResult{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: msPtr(5000),
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record first query: %v", err)
	}
	if _, err := f.svc.SweepExpired(ctx, now.Add(2*time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if spent := f.keySpent(t); spent != 0 {
		t.Fatalf("a probe settlement must book no key's spend, got %d", spent)
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload probe row: %v", err)
	}
	if !reloaded.Billed || reloaded.BilledMicros != 1_000_000 {
		t.Fatalf("the probe row settles at its purchase cost, got billed=%v micros=%d", reloaded.Billed, reloaded.BilledMicros)
	}

	// And the relay side of the same key still behaves as always: a
	// submit that would pass the 1-micro limit is refused, which is the
	// budget gate working exactly as it did before probes carried rows.
	relay := &rows.VideoTask{
		APIKeyID: f.apiKey.ID, ModelID: f.candidate.ModelID, ModelName: "probe-priced",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: "up-relay",
		DestinationVersion: 1,
		Size:               "480x720", Seconds: 4,
	}
	if err := f.svc.Create(ctx, relay, now.Add(3*time.Second)); err == nil {
		t.Fatalf("a relay submit against a 1-micro limit must refuse")
	} else if _, ok := err.(*BudgetExceededError); !ok {
		t.Fatalf("the relay refusal must be the budget gate's own answer, got %v", err)
	}
}

// The MiniMax families' own wire words price at the tier they mean: a
// probe that asks the vendor's "768P" renders the candidate's 720P rung,
// so its row freezes and settles at the 720P PURCHASE price — not at no
// price, and never at the sell side.
func TestProbeRowSettlesMiniMaxResolutionWordAtItsTier(t *testing.T) {
	f := newProbeFixture(t, 0, 0, nil)
	now := time.Now().UTC()
	ctx := context.Background()

	// A candidate priced the way a MiniMax mapping is: the tier table
	// names 720P, the dialect's ask for it spells "768P".
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0.5, SellPrice: 1.5},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	// A fresh model row, since a candidate is unique per (model, provider)
	// and the fixture's candidate already owns that pair.
	minimaxModel := &rows.Model{Name: "probe-priced-minimax", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(minimaxModel).Error; err != nil {
		t.Fatalf("seed minimax model: %v", err)
	}
	cand := &rows.ModelCandidate{
		ModelID: minimaxModel.ID, ProviderID: f.candidate.ProviderID, ProviderModelName: "MiniMax-H3",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: tiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 2,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(cand).Error; err != nil {
		t.Fatalf("seed minimax candidate: %v", err)
	}

	task := &rows.VideoTask{
		ModelID: minimaxModel.ID, ModelName: "probe-priced-minimax",
		CandidateID: cand.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "MiniMax-H3", ProviderTaskID: "mm-1",
		DestinationVersion: 1,
		Size:               "768P", Seconds: 4,
	}
	if err := f.svc.CreateProbeTask(ctx, task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}
	var snap struct {
		Resolution string  `json:"resolution"`
		UnitPrice  float64 `json:"unit_price"`
	}
	if err := json.Unmarshal([]byte(task.PricingSnapshot), &snap); err != nil {
		t.Fatalf("snapshot JSON: %v (%s)", err, task.PricingSnapshot)
	}
	if snap.Resolution != videos.Tier720P || snap.UnitPrice != 0.5 {
		t.Fatalf("the 768P ask must price at the candidate's 720P purchase rung, got %+v", snap)
	}
	if task.EstimatedMicros != 2_000_000 {
		t.Fatalf("estimated = %d, want the 720P purchase estimate 2000000", task.EstimatedMicros)
	}

	if err := f.svc.RecordProbeQueryResult(ctx, task.ID, QueryResult{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record first query: %v", err)
	}
	if _, err := f.svc.SweepExpired(ctx, now.Add(2*time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload probe row: %v", err)
	}
	if !reloaded.Billed || reloaded.BilledMicros != 3_000_000 {
		t.Fatalf("the settlement must ride the same tier's purchase price, got billed=%v micros=%d", reloaded.Billed, reloaded.BilledMicros)
	}
}

// The fold every probe ask rides: the four documented tiers in their own
// spellings and case, and the vendors' wire words that mean another tier
// — MiniMax's 720P is spelled 768P and its 1080P is spelled 2K, so a
// probe asking either prices at the rung it actually renders. A word no
// tier names folds to the empty spelling, which probePricingFor reads as
// unpriced rather than as the wildcard rung.
func TestTierForResolutionWordFoldsVendorWords(t *testing.T) {
	for word, want := range map[string]string{
		"480p":  videos.Tier480P,
		"480P":  videos.Tier480P,
		"720p":  videos.Tier720P,
		"768P":  videos.Tier720P,
		"1080P": videos.Tier1080P,
		"2K":    videos.Tier1080P,
		"2k":    videos.Tier1080P,
		"4k":    videos.Tier4K,
		"768p":  videos.Tier720P,
		"":      "",
		"8K":    "",
	} {
		if got := tierForResolutionWord(word); got != want {
			t.Errorf("tierForResolutionWord(%q) = %q, want %q", word, got, want)
		}
	}
}

// A probe ask whose word no tier names prices nothing even when the
// candidate carries a wildcard rung: the wildcard is the routed
// request's reading, and an unasked-for probe word is not that — the row
// settles as cost unknown instead.
func TestProbeRowSettlesCostUnknownOnUnfoldableWord(t *testing.T) {
	f := newProbeFixture(t, 0, 0, nil)
	now := time.Now().UTC()
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "", PurchasePrice: 0.4, SellPrice: 1.2},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	minimaxModel := &rows.Model{Name: "probe-priced-wildcard", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := f.db.Create(minimaxModel).Error; err != nil {
		t.Fatalf("seed wildcard model: %v", err)
	}
	cand := &rows.ModelCandidate{
		ModelID: minimaxModel.ID, ProviderID: f.candidate.ProviderID, ProviderModelName: "MiniMax-H3",
		BillingMode: rows.BillingModeVideo, VideoPricingTiers: tiers,
		ManagementStatus: rows.ModelCandidateStatusEnabled, SortOrder: 2,
		VerificationStatus: rows.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := f.db.Create(cand).Error; err != nil {
		t.Fatalf("seed wildcard candidate: %v", err)
	}

	task := &rows.VideoTask{
		ModelID: minimaxModel.ID, ModelName: "probe-priced-wildcard",
		CandidateID: cand.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "MiniMax-H3", ProviderTaskID: "mm-2",
		DestinationVersion: 1,
		Size:               "960P", Seconds: 4,
	}
	if err := f.svc.CreateProbeTask(context.Background(), task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}
	if task.PricingSnapshot != "" || task.EstimatedMicros != 0 {
		t.Fatalf("an unfoldable ask must carry no snapshot and no estimate even with a wildcard rung priced, got %q / %d", task.PricingSnapshot, task.EstimatedMicros)
	}
}

// A probe whose purchase price overflows the money column still lands:
// the probe runs no budget gate, so the estimate stays a zero hold — the
// cost the settlement records — while the snapshot and the pricing kind
// ride the row untouched.
func TestProbeRowOverflowPurchasePriceStillLands(t *testing.T) {
	f := newProbeFixture(t, 1e13, 2e13, nil)
	now := time.Now().UTC()
	ctx := context.Background()

	task := &rows.VideoTask{
		ModelID: f.candidate.ModelID, ModelName: "probe-priced",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: "cgt-huge",
		DestinationVersion: 1,
		Size:               "480p", Seconds: 5,
	}
	if err := f.svc.CreateProbeTask(ctx, task, now); err != nil {
		t.Fatalf("a probe must run no budget gate on an overflowing price, got %v", err)
	}
	if task.EstimatedMicros != 0 {
		t.Fatalf("the unholdable estimate must stay a zero hold, got %d", task.EstimatedMicros)
	}
	var snap struct {
		BillingMode string  `json:"billing_mode"`
		Resolution  string  `json:"resolution"`
		UnitPrice   float64 `json:"unit_price"`
	}
	if err := json.Unmarshal([]byte(task.PricingSnapshot), &snap); err != nil {
		t.Fatalf("snapshot JSON: %v (%s)", err, task.PricingSnapshot)
	}
	if snap.UnitPrice != 1e13 || snap.Resolution != "480P" {
		t.Fatalf("the overflowing purchase price must ride the row's snapshot, got %+v", snap)
	}
}

// The probe's first query writes what a poll answer writes: terminal
// answers retire the row right there, a running answer leaves it on the
// clock, and an observation outside the vocabulary is dropped.
func TestProbeRowFirstQueryWritesLikeAPollAnswer(t *testing.T) {
	f := newProbeFixture(t, 0.2, 0.9, nil)
	now := time.Now().UTC()
	ctx := context.Background()

	mkRow := func(t *testing.T, providerTaskID string) *rows.VideoTask {
		t.Helper()
		task := &rows.VideoTask{
			ModelID: f.candidate.ModelID, ModelName: "probe-priced",
			CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
			ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: providerTaskID,
			DestinationVersion: 1,
			Size:               "480p", Seconds: 4,
		}
		if err := f.svc.CreateProbeTask(ctx, task, now); err != nil {
			t.Fatalf("create probe task: %v", err)
		}
		return task
	}
	read := func(t *testing.T, id string) model.VideoTask {
		t.Helper()
		var reloaded model.VideoTask
		if err := f.db.Where("id = ?", id).First(&reloaded).Error; err != nil {
			t.Fatalf("reload probe row: %v", err)
		}
		return reloaded
	}

	// A first query that already answers failure retires the row on the
	// spot — the upstream refused the task it accepted.
	refused := mkRow(t, "cgt-refused")
	if err := f.svc.RecordProbeQueryResult(ctx, refused.ID, QueryResult{
		Status: rows.VideoTaskFailed, ErrorCode: "upstream_failed", ErrorMessage: "content policy",
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record refused query: %v", err)
	}
	if got := read(t, refused.ID); got.Status != model.VideoTaskFailed || got.ErrorCode != "upstream_failed" {
		t.Fatalf("a first-query failure must land terminal immediately, got %s / %s", got.Status, got.ErrorCode)
	}

	// A running answer keeps the row non-terminal, and stamps nothing
	// beyond the poll answer's own fields.
	running := mkRow(t, "cgt-running")
	if err := f.svc.RecordProbeQueryResult(ctx, running.ID, QueryResult{
		Status: rows.VideoTaskProcessing,
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record running query: %v", err)
	}
	if got := read(t, running.ID); got.Status != model.VideoTaskProcessing || got.ResultURL != "" {
		t.Fatalf("a running answer must leave the row on the clock without result fields, got %s url %q", got.Status, got.ResultURL)
	}

	// A spelling no dialect may write is dropped, the same reading the
	// routed poll gives one.
	weird := mkRow(t, "cgt-weird")
	if err := f.svc.RecordProbeQueryResult(ctx, weird.ID, QueryResult{
		Status: "almost_done",
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("record weird query: %v", err)
	}
	if got := read(t, weird.ID); got.Status != model.VideoTaskPending {
		t.Fatalf("an out-of-vocabulary answer must be dropped, got %s", got.Status)
	}
}

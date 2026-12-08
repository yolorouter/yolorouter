package videotask

// The active sweep: the reaper's queries nobody else runs. A task the
// client polled this instant is claimed by nobody else (the stamp CAS is
// the mutual exclusion); a task nobody polled is queried here, its
// completion settling through the same settle the request path uses; a
// query that fails confirms nothing; and "expired" is the conclusion a
// row's own query reached, never the default for rows nobody looked at.

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"

	"gorm.io/gorm"
)

// sweepFixture is one relay-priced mapping (the 720P tier on both sides,
// so a routed-size task prices and settles at the tier its size folds to)
// plus the key its submits own.
type sweepFixture struct {
	db        *gorm.DB
	apiKey    *rows.APIKey
	candidate *rows.ModelCandidate
}

func newSweepFixture(t *testing.T) *sweepFixture {
	t.Helper()
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "sweep-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	m := &rows.Model{Name: "sweep-model", ManagementStatus: rows.ModelStatusEnabled, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(m).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	tiers, err := rows.MarshalVideoPricingTiers(&rows.VideoPricingTiers{Tiers: []rows.VideoPricingTier{
		{Resolution: "720P", PurchasePrice: 0.5, SellPrice: 1.5},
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
		KeyHash: "hash-sweep", KeyPrefix: "sk-yr-sweep", Status: rows.APIKeyStatusActive,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed key: %v", err)
	}
	return &sweepFixture{db: db, apiKey: key, candidate: cand}
}

func (f *sweepFixture) task(t *testing.T, providerTaskID string) *rows.VideoTask {
	t.Helper()
	return &rows.VideoTask{
		APIKeyID: f.apiKey.ID, ModelID: f.candidate.ModelID, ModelName: "sweep-model",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "wan2.7-t2v", ProviderTaskID: providerTaskID,
		DestinationVersion: 1,
		Size:               "1280x720", Seconds: 8,
	}
}

func (f *sweepFixture) keySpent(t *testing.T) int64 {
	t.Helper()
	var key rows.APIKey
	if err := f.db.Where("id = ?", f.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	return key.BudgetSpentMicros
}

// ageTask rewrites the stored horizon and stamp directly: Create always
// sets a fresh horizon, and the sweep's input is the stored clock, not
// the service's memory of it.
func ageTask(t *testing.T, db *gorm.DB, id string, expiresAt time.Time, lastPolled *time.Time) {
	t.Helper()
	updates := map[string]any{"expires_at": expiresAt, "last_polled_at": lastPolled}
	if err := db.Model(&rows.VideoTask{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		t.Fatalf("age task %s: %v", id, err)
	}
}

// A task nobody polled is queried by the sweep, and its completion
// settles exactly as a routed poll's would: same snapshot, same charge,
// same key-side booking. The round is the row's settlement even though
// no client ever came back for it.
func TestActiveSweepSettles(t *testing.T) {
	f := newSweepFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)
	task := f.task(t, "up-settle")
	if err := svc.Create(ctx, task, now); err != nil {
		t.Fatalf("create: %v", err)
	}

	q := &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
	}}}
	sweep := NewService(testStoreFrom(f.db), q)
	if _, err := sweep.SweepExpired(ctx, now.Add(time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if q.calls.Load() != 1 {
		t.Fatalf("the sweep must query the due task once, got %d", q.calls.Load())
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Status != model.VideoTaskCompleted || !reloaded.Billed {
		t.Fatalf("the sweep must land the completion and settle it, got status %s billed %v", reloaded.Status, reloaded.Billed)
	}
	// 6000ms at the row's own sell unit (1.5 yuan/s) — the same bill the
	// request path's settle computes, with the key's spend booked beside
	// it (a relay row owns its key; the probe rows' non-booking is pinned
	// in their own tests).
	if reloaded.BilledMicros != 9_000_000 {
		t.Fatalf("billed = %d, want the snapshot-priced settlement 9000000", reloaded.BilledMicros)
	}
	if reloaded.UpstreamCompletedAt == nil {
		t.Fatalf("the completion must stamp the upstream clock")
	}
	if spent := f.keySpent(t); spent != 9_000_000 {
		t.Fatalf("the key's spend must book the settlement, got %d", spent)
	}
}

// A query that fails confirms nothing: the row keeps its status, keeps
// its horizon, and retries next round — the soft failure accelerates
// nothing. And a task a client polled within the interval is not the
// sweep's to query at all: the stamp says someone else owns this round.
func TestActiveSweepSoftFail(t *testing.T) {
	f := newSweepFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)

	softTask := f.task(t, "up-soft")
	if err := svc.Create(ctx, softTask, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Past the horizon AND due: under the old sweep this row was already
	// expired. The query here fails, which confirms nothing — the row
	// stays non-terminal and waits for a round whose query answers.
	past := now.Add(-time.Hour)
	ageTask(t, f.db, softTask.ID, past, nil)

	// Recently polled by a client: not due, so not the sweep's to touch.
	clientTask := f.task(t, "up-client")
	if err := svc.Create(ctx, clientTask, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	stamped := now
	if err := f.db.Model(clientTask).Update("last_polled_at", stamped).Error; err != nil {
		t.Fatalf("stamp client poll: %v", err)
	}

	sweep := NewService(testStoreFrom(f.db), &stubQuerier{}) // no answers: every query errors
	if _, err := sweep.SweepExpired(ctx, now); err != nil {
		t.Fatalf("sweep with failing querier must not fail the round: %v", err)
	}

	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", softTask.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload soft task: %v", err)
	}
	if reloaded.Status != model.VideoTaskPending {
		t.Fatalf("a failed query must not change the row's state, got %s", reloaded.Status)
	}
	if reloaded.LastPolledAt == nil {
		t.Fatalf("the failed round still claimed the stamp — the throttle must tick")
	}
	var client model.VideoTask
	if err := f.db.Where("id = ?", clientTask.ID).First(&client).Error; err != nil {
		t.Fatalf("reload client task: %v", err)
	}
	if client.LastPolledAt == nil || !client.LastPolledAt.Equal(stamped) {
		t.Fatalf("a recently polled task must keep the client's stamp, got %v", client.LastPolledAt)
	}
}

// sweepQuerier answers by the task's own upstream id — the sweep's query
// order follows the due list's ordering, so a per-id script is the only
// deterministic way to give each row its own verdict.
type sweepQuerier struct {
	calls       atomic.Int64
	callsByTask map[string]int64
	byTask      map[string]QueryResult
	failFor     map[string]bool
}

func (q *sweepQuerier) QueryTask(_ context.Context, task rows.VideoTask) (QueryResult, error) {
	q.calls.Add(1)
	if q.callsByTask == nil {
		q.callsByTask = map[string]int64{}
	}
	q.callsByTask[task.ProviderTaskID]++
	if q.failFor[task.ProviderTaskID] {
		return QueryResult{}, errors.New("upstream unreachable")
	}
	res, ok := q.byTask[task.ProviderTaskID]
	if !ok {
		return QueryResult{}, errors.New("no scripted answer for " + task.ProviderTaskID)
	}
	return res, nil
}

// "Expired" is what the row's own query says, not what silence assumes:
// a past-horizon row the vendor answers still-running expires (the
// horizon's verdict, now query-confirmed); a past-horizon row the vendor
// answers COMPLETED settles instead of being buried unbilled; a
// past-horizon row whose query failed stays pending for the next round.
func TestSweepExpiresOnlyStaleNonTerminal(t *testing.T) {
	f := newSweepFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)

	expiring := f.task(t, "up-expiring")
	if err := svc.Create(ctx, expiring, now); err != nil {
		t.Fatalf("create expiring: %v", err)
	}
	settling := f.task(t, "up-settling")
	if err := svc.Create(ctx, settling, now); err != nil {
		t.Fatalf("create settling: %v", err)
	}
	failing := f.task(t, "up-failing")
	if err := svc.Create(ctx, failing, now); err != nil {
		t.Fatalf("create failing: %v", err)
	}
	fresh := f.task(t, "up-fresh")
	if err := svc.Create(ctx, fresh, now); err != nil {
		t.Fatalf("create fresh: %v", err)
	}
	terminal := f.task(t, "up-terminal")
	terminal.Status = rows.VideoTaskFailed
	if err := svc.Create(ctx, terminal, now); err != nil {
		t.Fatalf("create terminal: %v", err)
	}

	past := now.Add(-time.Hour)
	ageTask(t, f.db, expiring.ID, past, nil)
	ageTask(t, f.db, settling.ID, past, nil)
	ageTask(t, f.db, failing.ID, past, nil)

	q := &sweepQuerier{
		byTask: map[string]QueryResult{
			"up-expiring": {Status: rows.VideoTaskProcessing},
			"up-settling": {Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000)},
			"up-fresh":    {Status: rows.VideoTaskProcessing},
		},
		failFor: map[string]bool{"up-failing": true},
	}
	sweep := NewService(testStoreFrom(f.db), q)
	moved, err := sweep.SweepExpired(ctx, now)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if moved != 1 {
		t.Fatalf("exactly the query-confirmed past-horizon row expires, got moved=%d", moved)
	}

	var row model.VideoTask
	if err := f.db.Where("id = ?", expiring.ID).First(&row).Error; err != nil {
		t.Fatalf("reload expiring: %v", err)
	}
	if row.Status != model.VideoTaskExpired || row.ErrorCode != "task_expired" {
		t.Fatalf("a past-horizon row its query confirmed running must expire, got %s / %s", row.Status, row.ErrorCode)
	}
	row = model.VideoTask{}
	if err := f.db.Where("id = ?", settling.ID).First(&row).Error; err != nil {
		t.Fatalf("reload settling: %v", err)
	}
	if row.Status != model.VideoTaskCompleted || !row.Billed || row.BilledMicros != 9_000_000 {
		t.Fatalf("a past-horizon completion must settle instead of expiring, got %s billed=%v micros=%d", row.Status, row.Billed, row.BilledMicros)
	}
	row = model.VideoTask{}
	if err := f.db.Where("id = ?", failing.ID).First(&row).Error; err != nil {
		t.Fatalf("reload failing: %v", err)
	}
	if row.Status != model.VideoTaskPending {
		t.Fatalf("a failed query confirms nothing — the row must wait for the next round, got %s", row.Status)
	}
	row = model.VideoTask{}
	if err := f.db.Where("id = ?", fresh.ID).First(&row).Error; err != nil {
		t.Fatalf("reload fresh: %v", err)
	}
	if rows.VideoTaskTerminal(row.Status) {
		t.Fatalf("a fresh row its query confirmed running must not be retired, got %s", row.Status)
	}
	row = model.VideoTask{}
	if err := f.db.Where("id = ?", terminal.ID).First(&row).Error; err != nil {
		t.Fatalf("reload terminal: %v", err)
	}
	if row.Status != model.VideoTaskFailed {
		t.Fatalf("terminal rows are never revisited, got %s", row.Status)
	}
}

// The probe rows are the sweep's to settle: no client
// can ever poll them (their api_key_id is NULL and every key-scoped read
// misses), so the sweep is the only path their completion can take — and
// it charges the row's own purchase price without ever touching a key.
func TestActiveSweepProbeRow(t *testing.T) {
	f := newProbeFixture(t, 0.2, 0.9, nil)
	now := time.Now().UTC()
	ctx := context.Background()

	task := &rows.VideoTask{
		ModelID: f.candidate.ModelID, ModelName: "probe-priced",
		CandidateID: f.candidate.ID, ProviderID: f.candidate.ProviderID,
		ProviderModelName: "doubao-seedance-2-0-260128", ProviderTaskID: "cgt-swept",
		DestinationVersion: 1,
		Size:               "480p", Seconds: 4,
	}
	if err := f.svc.CreateProbeTask(ctx, task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}

	q := &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 5, UsageMs: msPtr(5000),
	}}}
	sweep := NewService(testStoreFrom(f.db), q)
	if _, err := sweep.SweepExpired(ctx, now.Add(time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload probe row: %v", err)
	}
	if reloaded.Status != model.VideoTaskCompleted || !reloaded.Billed {
		t.Fatalf("the probe row must be settled by the sweep, got %s billed %v", reloaded.Status, reloaded.Billed)
	}
	// 5000ms at the purchase unit the probe row froze — the cost the
	// gateway paid, settled by the background round nobody's client ran.
	if reloaded.BilledMicros != 1_000_000 {
		t.Fatalf("billed = %d, want the purchase settlement 1000000", reloaded.BilledMicros)
	}
	if spent := f.keySpent(t); spent != 0 {
		t.Fatalf("the probe row's settlement must book no key's spend, got %d", spent)
	}
}

// The cap rotates the backlog by staleness instead of hammering or
// starving: one round queries the cap rows that have gone longest without
// an answer, and the rounds after it pick up the remainder — every row
// gets its turn even when the head of the queue fails or runs long, which
// is why the rounds sit a real interval apart rather than on the stamp
// boundary the throttle's equality would blur.
func TestActiveSweepCap(t *testing.T) {
	f := newSweepFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)

	const total = activeSweepCap + 10
	ids := make([]string, 0, total)
	byTask := make(map[string]QueryResult, total)
	for i := 0; i < total; i++ {
		task := f.task(t, fmt.Sprintf("up-cap-%02d", i))
		if err := svc.Create(ctx, task, now); err != nil {
			t.Fatalf("create task %d: %v", i, err)
		}
		ids = append(ids, task.ID)
		byTask[task.ProviderTaskID] = QueryResult{Status: rows.VideoTaskProcessing}
	}

	q := &sweepQuerier{byTask: byTask, callsByTask: map[string]int64{}}
	sweep := NewService(testStoreFrom(f.db), q)
	if _, err := sweep.SweepExpired(ctx, now.Add(time.Second)); err != nil {
		t.Fatalf("first round: %v", err)
	}
	if got := q.calls.Load(); got != activeSweepCap {
		t.Fatalf("a round must query at most the cap, got %d", got)
	}
	// A real interval later, every stamp has aged past the throttle: the
	// never-asked rows go first (the ordering's whole point), the rest
	// follow by staleness, and the backlog keeps rotating until every row
	// has had its turn.
	for round := 2; q.calls.Load() < total && round <= 4; round++ {
		if _, err := sweep.SweepExpired(ctx, now.Add(time.Duration(round)*time.Minute)); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
	}
	if got := q.calls.Load(); got < total {
		t.Fatalf("the rounds must reach every row, got %d of %d", got, total)
	}
	var tasks []model.VideoTask
	if err := f.db.Find(&tasks).Error; err != nil {
		t.Fatalf("reload rows: %v", err)
	}
	if len(tasks) != total {
		t.Fatalf("every seeded row must still exist, got %d", len(tasks))
	}
	for _, task := range tasks {
		if task.LastPolledAt == nil {
			t.Fatalf("the rotation must reach %s: a row the cap keeps skipping starves", task.ID)
		}
		if q.callsByTask[task.ProviderTaskID] < 1 {
			t.Fatalf("the rotation must query %s at least once, got %d", task.ProviderTaskID, q.callsByTask[task.ProviderTaskID])
		}
	}
}

// A task issued by a provider that is gone cannot ever be asked again:
// the querier answers the retirement in band, and the sweep lands it —
// the row is retired on the first round instead of soft-failing forever.
func TestActiveSweepRetiresDeletedProviderRows(t *testing.T) {
	f := newSweepFixture(t)
	now := time.Now().UTC()
	ctx := context.Background()
	svc := NewService(testStoreFrom(f.db), nil)

	orphan := f.task(t, "up-orphan")
	if err := svc.Create(ctx, orphan, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Delete the provider out from under the row — its dependent
	// candidate rows go first (the foreign keys enforce that much), which
	// is exactly the shape a real provider deletion leaves behind.
	if err := f.db.Where("provider_id = ?", f.candidate.ProviderID).Delete(&rows.ModelCandidate{}).Error; err != nil {
		t.Fatalf("delete candidates: %v", err)
	}
	if err := f.db.Delete(&model.Provider{}, f.candidate.ProviderID).Error; err != nil {
		t.Fatalf("delete provider: %v", err)
	}

	q := &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskExpired, ErrorCode: "provider_destination_changed",
		ErrorMessage: "the provider address changed after this task was submitted",
	}}}
	sweep := NewService(testStoreFrom(f.db), q)
	if _, err := sweep.SweepExpired(ctx, now.Add(time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var reloaded model.VideoTask
	if err := f.db.Where("id = ?", orphan.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload orphan: %v", err)
	}
	if reloaded.Status != model.VideoTaskExpired || reloaded.ErrorCode != "provider_destination_changed" {
		t.Fatalf("a deleted provider's row must retire on the first round, got %s / %s", reloaded.Status, reloaded.ErrorCode)
	}
}

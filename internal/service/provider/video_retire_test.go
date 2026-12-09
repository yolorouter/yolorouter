package provider

// The provider change/delete paths' query round: before an expiry that
// retires rows no client will ever poll again, the provider's in-flight
// tasks are asked upstream once — a completion the vendor already
// finished settles instead of being buried unbilled, and the expiry
// buries only what the answers left non-terminal. The retirer here is
// the real video task domain over the stub querier, so the tests pin the
// whole wiring, not just the call.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/osswire"
	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
	"github.com/yolorouter/yolorouter/internal/testutil"

	"gorm.io/gorm"
)

// retireQuerier answers by the task's own upstream id: the query round
// runs over the provider's in-flight set oldest first, so per-id scripts
// are the deterministic way to hand each row its verdict.
type retireQuerier struct {
	calls  atomic.Int64
	byTask map[string]videotask.QueryResult
	// errFor turns a row's query into a failure, the soft-fail shape the
	// expiry must treat as "confirmed nothing".
	errFor map[string]bool
	// onQuery runs inside QueryTask — the hook that inspects the world at
	// the moment the query fires, which is where the delete path's
	// ordering (credentials still present when the round runs) is proven.
	onQuery func()
}

func (q *retireQuerier) QueryTask(_ context.Context, task rows.VideoTask) (videotask.QueryResult, error) {
	q.calls.Add(1)
	if q.onQuery != nil {
		q.onQuery()
	}
	if q.errFor[task.ProviderTaskID] {
		return videotask.QueryResult{}, errors.New("upstream unreachable")
	}
	res, ok := q.byTask[task.ProviderTaskID]
	if !ok {
		return videotask.QueryResult{Status: rows.VideoTaskProcessing}, nil
	}
	return res, nil
}

func msPtrRetire(v int64) *int64 { return &v }

// seedRetireTask plants one pending relay-shaped task row with a priced
// snapshot (the settle-side reading the tests assert on) and answers with
// the provider's key rows, whose ids the delete path drives.
func seedRetireTask(t *testing.T, db *gorm.DB, providerID uint, now time.Time, id, providerTaskID string) []model.ProviderKey {
	t.Helper()
	task := &model.VideoTask{
		ID: id, ModelID: 1, ModelName: "m",
		CandidateID: 1, ProviderID: providerID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: providerTaskID, DestinationVersion: 1,
		Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
		PricingSnapshot:     `{"billing_mode":"video","resolution":"720P","unit_price":1.5}`,
		UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(task).Error; err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
	var keys []model.ProviderKey
	if err := db.Where("provider_id = ?", providerID).Order("sort_order").Find(&keys).Error; err != nil {
		t.Fatalf("list provider keys: %v", err)
	}
	return keys
}

// The destination-change path: the pre-expiry query round settles the
// completion the vendor already finished and the expiry buries only the
// row the answers left non-terminal.
func TestExpireInFlightQueriesBeforeDestinationChange(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "retire-provider", ProviderType: "openai", BaseURL: "https://old.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	owner := &model.APIKey{KeyHash: "hash-retire", KeyPrefix: "sk-yr-retire", Status: model.APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(owner).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}

	seed := func(id, providerTaskID string, snapshot string) {
		task := &model.VideoTask{
			ID: id, APIKeyID: &owner.ID, ModelID: 1, ModelName: "m",
			CandidateID: 1, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
			ProviderTaskID: providerTaskID, DestinationVersion: 1,
			Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
			PricingSnapshot:     snapshot,
			ExpiresAt:           &now,
			UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
		}
		if err := db.Create(task).Error; err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	// Both rows sit PAST their horizon: under a blind expiry both would be
	// expired and unbilled. The query round decides their fates apart.
	seed("vid_retire_finished", "up-finished", `{"billing_mode":"video","resolution":"720P","unit_price":1.5}`)
	seed("vid_retire_running", "up-running", `{"billing_mode":"video","resolution":"720P","unit_price":1.5}`)

	providerSvc := NewProviderService(db, testutil.ProviderSecrets(), nil)
	q := &retireQuerier{byTask: map[string]videotask.QueryResult{
		"up-finished": {Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtrRetire(6000)},
	}}
	providerSvc.SetVideoTaskRetirer(videotask.NewService(osswire.NewVideoStore(db), q))

	if _, err := providerSvc.UpdateProvider(context.Background(), provider.ID, UpdateProviderInput{
		Name: provider.Name, BaseURL: "https://new.test",
	}, now); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}
	if got := q.calls.Load(); got != 2 {
		t.Fatalf("the query round must ask both in-flight rows, got %d", got)
	}

	var finished model.VideoTask
	if err := db.Where("id = ?", "vid_retire_finished").First(&finished).Error; err != nil {
		t.Fatalf("reload finished: %v", err)
	}
	if finished.Status != model.VideoTaskCompleted || !finished.Billed || finished.BilledMicros != 9_000_000 {
		t.Fatalf("the vendor's finished task must settle instead of expiring, got %s billed=%v micros=%d", finished.Status, finished.Billed, finished.BilledMicros)
	}
	var running model.VideoTask
	if err := db.Where("id = ?", "vid_retire_running").First(&running).Error; err != nil {
		t.Fatalf("reload running: %v", err)
	}
	if running.Status != model.VideoTaskExpired || running.ErrorCode != "provider_destination_changed" {
		t.Fatalf("the row the answers left non-terminal must expire with the hook's code, got %s / %s", running.Status, running.ErrorCode)
	}
	var key model.APIKey
	if err := db.First(&key, owner.ID).Error; err != nil {
		t.Fatalf("reload api key: %v", err)
	}
	if key.BudgetSpentMicros != 9_000_000 {
		t.Fatalf("the settled row's charge must book on its key, got %d", key.BudgetSpentMicros)
	}
}

// The last-key-deleted path: the query round runs before the expiry, and
// a vendor that already finished the task gets its row settled and kept.
// Unwired, the expiry runs blind — the shape it had before this wiring.
func TestExpireInFlightLastKeyDeletedQueriesFirst(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	providerSvc := NewProviderService(db, testutil.ProviderSecrets(), nil)
	// The provider and its one key are seeded straight into the database:
	// the delete path only needs the rows, and standing the provider up
	// through CreateProvider would run a real credential probe against
	// its base URL — upstream traffic no test here may spend.
	provider := &model.Provider{Name: "last-key-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := &model.ProviderKey{
		ProviderID: provider.ID, Label: "k1", EncryptedKey: "sealed-not-read-here",
		KeyPrefix: "sk-yr", KeySuffix: "1234", TestModel: "gpt-4o-mini",
		SortOrder: 1, ManagementStatus: model.ProviderKeyStatusEnabled,
		VerificationStatus: model.VerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	seedRetireTask(t, db, provider.ID, now, "vid_retire_lastkey", "up-lastkey")

	q := &retireQuerier{
		byTask: map[string]videotask.QueryResult{
			"up-lastkey": {Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtrRetire(6000)},
		},
		// The round must run while the credentials it resolves through are
		// still in the database — after the delete there is nothing to
		// resolve, and the round would soft-fail on every row, the exact
		// ordering bug this assertion is here to catch.
		onQuery: func() {
			var remaining int64
			if err := db.Model(&model.ProviderKey{}).Where("provider_id = ?", provider.ID).Count(&remaining).Error; err != nil {
				t.Errorf("count keys at query time: %v", err)
			}
			if remaining == 0 {
				t.Errorf("the query round must run before the key row is deleted")
			}
		},
	}
	providerSvc.SetVideoTaskRetirer(videotask.NewService(osswire.NewVideoStore(db), q))

	// Delete the provider's only key: the tasks it could poll are up for
	// expiry, and the query round runs first — credentials still present.
	if err := providerSvc.DeleteProviderKey(provider.ID, key.ID); err != nil {
		t.Fatalf("DeleteProviderKey: %v", err)
	}
	if got := q.calls.Load(); got != 1 {
		t.Fatalf("the delete path must run its query round, got %d", got)
	}

	var task model.VideoTask
	if err := db.Where("id = ?", "vid_retire_lastkey").First(&task).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if task.Status != model.VideoTaskCompleted || !task.Billed {
		t.Fatalf("the finished task must be settled and kept, got %s billed=%v", task.Status, task.Billed)
	}
}

// Deleting the whole provider asks its in-flight rows once BEFORE the
// cascade removes the provider row and its keys — the rows' last chance
// at an answer, since every later round finds no provider row and the
// querier answers those retirements in band. The query-time hook proves
// the ordering: provider and key rows still present when the round fires,
// and the vendor's finished task settled and kept through the cascade.
func TestExpireInFlightDeleteProviderSweepsBeforeCascade(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	providerSvc := NewProviderService(db, testutil.ProviderSecrets(), nil)
	provider := &model.Provider{Name: "cascade-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := &model.ProviderKey{
		ProviderID: provider.ID, Label: "k1", EncryptedKey: "sealed-not-read-here",
		KeyPrefix: "sk-yr", KeySuffix: "1234", TestModel: "gpt-4o-mini",
		SortOrder: 1, ManagementStatus: model.ProviderKeyStatusEnabled,
		VerificationStatus: model.VerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	owner := &model.APIKey{KeyHash: "hash-cascade", KeyPrefix: "sk-yr-cascade", Status: model.APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(owner).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	task := &model.VideoTask{
		ID: "vid_retire_cascade", APIKeyID: &owner.ID, ModelID: 1, ModelName: "m",
		CandidateID: 1, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: "up-cascade", DestinationVersion: 1,
		Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
		PricingSnapshot:     `{"billing_mode":"video","resolution":"720P","unit_price":1.5}`,
		UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(task).Error; err != nil {
		t.Fatalf("seed task: %v", err)
	}

	q := &retireQuerier{
		byTask: map[string]videotask.QueryResult{
			"up-cascade": {Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtrRetire(6000)},
		},
		// The world at query time is the ordering's proof: the provider
		// row and its credentials must still be there, or the round is
		// asking through rows that no longer exist.
		onQuery: func() {
			var providers, keys int64
			if err := db.Model(&model.Provider{}).Where("id = ?", provider.ID).Count(&providers).Error; err != nil {
				t.Errorf("count providers at query time: %v", err)
			}
			if err := db.Model(&model.ProviderKey{}).Where("provider_id = ?", provider.ID).Count(&keys).Error; err != nil {
				t.Errorf("count keys at query time: %v", err)
			}
			if providers != 1 || keys != 1 {
				t.Errorf("the query round must run before the cascade removes the provider and its keys")
			}
		},
	}
	providerSvc.SetVideoTaskRetirer(videotask.NewService(osswire.NewVideoStore(db), q))

	if err := providerSvc.DeleteProvider(provider.ID); err != nil {
		t.Fatalf("DeleteProvider: %v", err)
	}
	if got := q.calls.Load(); got != 1 {
		t.Fatalf("the delete path must run its query round, got %d", got)
	}

	var finished model.VideoTask
	if err := db.Where("id = ?", "vid_retire_cascade").First(&finished).Error; err != nil {
		t.Fatalf("reload finished: %v", err)
	}
	if finished.Status != model.VideoTaskCompleted || !finished.Billed || finished.BilledMicros != 9_000_000 {
		t.Fatalf("the vendor's finished task must settle and survive the cascade, got %s billed=%v micros=%d", finished.Status, finished.Billed, finished.BilledMicros)
	}
	var providerGone int64
	if err := db.Model(&model.Provider{}).Where("id = ?", provider.ID).Count(&providerGone).Error; err != nil || providerGone != 0 {
		t.Fatalf("the provider row must be gone after the cascade, err=%v count=%d", err, providerGone)
	}
	var keyGone int64
	if err := db.Model(&model.ProviderKey{}).Where("provider_id = ?", provider.ID).Count(&keyGone).Error; err != nil || keyGone != 0 {
		t.Fatalf("the key rows must be gone after the cascade, err=%v count=%d", err, keyGone)
	}
	var apiKey model.APIKey
	if err := db.First(&apiKey, owner.ID).Error; err != nil {
		t.Fatalf("reload api key: %v", err)
	}
	if apiKey.BudgetSpentMicros != 9_000_000 {
		t.Fatalf("the settled row's charge must book on its key, got %d", apiKey.BudgetSpentMicros)
	}
}

// A query that fails confirms nothing: the delete path's expiry still
// runs — blind, its caller's last word — and the row expires as it did
// before any wiring existed.
func TestExpireInFlightLastKeyDeletedQueryErrorStillExpires(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	providerSvc := NewProviderService(db, testutil.ProviderSecrets(), nil)
	provider := &model.Provider{Name: "err-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := &model.ProviderKey{
		ProviderID: provider.ID, Label: "k1", EncryptedKey: "sealed-not-read-here",
		KeyPrefix: "sk-yr", KeySuffix: "1234", TestModel: "gpt-4o-mini",
		SortOrder: 1, ManagementStatus: model.ProviderKeyStatusEnabled,
		VerificationStatus: model.VerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	seedRetireTask(t, db, provider.ID, now, "vid_retire_err", "up-err")

	q := &retireQuerier{errFor: map[string]bool{"up-err": true}}
	providerSvc.SetVideoTaskRetirer(videotask.NewService(osswire.NewVideoStore(db), q))

	if err := providerSvc.DeleteProviderKey(provider.ID, key.ID); err != nil {
		t.Fatalf("DeleteProviderKey: %v", err)
	}
	if got := q.calls.Load(); got != 1 {
		t.Fatalf("the query round must run even when it will fail, got %d", got)
	}
	var task model.VideoTask
	if err := db.Where("id = ?", "vid_retire_err").First(&task).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if task.Status != model.VideoTaskExpired {
		t.Fatalf("a failed query confirms nothing and the expiry must still run, got %s", task.Status)
	}
}

// The notification seam on the destination-change path: the rows the
// transaction's own expiry buried are collected inside the transaction
// and notified after it — the POST observes the COMMITTED world (the
// destination bump visible at delivery time), lands once, and leaves its
// audit row naming the task. A row without a callback URL beside it
// notifies nothing.
func TestExpiryNotifiesCallbackOnDestinationChange(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	box := testutil.ProviderSecrets()
	provider := &model.Provider{Name: "callback-provider", ProviderType: "openai", BaseURL: "https://old.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	owner := &model.APIKey{KeyHash: "hash-cb-dest", KeyPrefix: "sk-yr-cb", Status: model.APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(owner).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	callerKey := "sk-yr-callback-provider-destination-key"
	enc, err := box.Encrypt(callerKey)
	if err != nil {
		t.Fatalf("encrypt caller key: %v", err)
	}
	if err := db.Model(&model.APIKey{}).Where("id = ?", owner.ID).Update("encrypted_key", enc).Error; err != nil {
		t.Fatalf("store encrypted key: %v", err)
	}

	// The receiver records the POSTs and the world they observe: the
	// destination version the provider row carries at delivery time is
	// the proof the notification ran AFTER the commit, not inside the
	// transaction that could still have rolled back.
	var mu sync.Mutex
	posts := 0
	destAtPost := int64(0)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		posts++
		var p model.Provider
		if err := db.First(&p, provider.ID).Error; err == nil {
			destAtPost = int64(p.DestinationVersion)
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	// The real video task domain, its sink the real notifier aimed at the
	// local receiver, its deliveries inline so the assertions run without
	// racing a goroutine.
	domain := videotask.NewService(osswire.NewVideoStore(db), nil)
	notifier := videotask.NewCallbackNotifier(osswire.NewVideoStore(db), box, nil)
	restore := videotask.ReplaceCallbackDeliveryForTest(domain, notifier)
	defer restore()
	providerSvc := NewProviderService(db, box, nil)
	providerSvc.SetVideoCallbackNotifier(domain)

	target := receiver.URL + "/notify"
	task := &model.VideoTask{
		ID: "vid_cb_dest", APIKeyID: &owner.ID, ModelID: 1, ModelName: "m",
		CandidateID: 1, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: "up-cb-dest", DestinationVersion: 1,
		Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
		CallbackURL:         &target,
		UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(task).Error; err != nil {
		t.Fatalf("seed task: %v", err)
	}
	// A neighbour without a callback endpoint: buried by the same write,
	// notified by nothing.
	quiet := &model.VideoTask{
		ID: "vid_cb_dest_quiet", ModelID: 1, ModelName: "m",
		CandidateID: 1, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: "up-cb-dest-quiet", DestinationVersion: 1,
		Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
		UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(quiet).Error; err != nil {
		t.Fatalf("seed quiet task: %v", err)
	}

	if _, err := providerSvc.UpdateProvider(context.Background(), provider.ID, UpdateProviderInput{
		Name: provider.Name, BaseURL: "https://new.test",
	}, now); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}

	var buried model.VideoTask
	if err := db.Where("id = ?", "vid_cb_dest").First(&buried).Error; err != nil {
		t.Fatalf("reload buried task: %v", err)
	}
	if buried.Status != model.VideoTaskExpired || buried.ErrorCode != "provider_destination_changed" {
		t.Fatalf("the destination change must bury the task, got %s / %s", buried.Status, buried.ErrorCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 {
		t.Fatalf("the buried task must notify exactly once, got %d posts", posts)
	}
	if destAtPost != int64(provider.DestinationVersion)+1 {
		t.Fatalf("the POST must observe the committed destination bump, saw version %d", destAtPost)
	}
	var audit struct {
		Total  int64
		OK     int64
		Path   string
		Detail string
	}
	if err := db.Table("request_logs").
		Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN fail_reason IS NULL THEN 1 ELSE 0 END), 0) AS ok, "+
			"COALESCE(MAX(request_path), '') AS path, COALESCE(MAX(attempts_detail), '') AS detail").
		Where("source = ?", "video_callback").Scan(&audit).Error; err != nil {
		t.Fatalf("read audit rows: %v", err)
	}
	if audit.Total != 1 || audit.OK != 1 {
		t.Fatalf("one delivered audit row, got total=%d ok=%d", audit.Total, audit.OK)
	}
	if audit.Path != strings.TrimPrefix(receiver.URL, "http://") {
		t.Fatalf("the audit row must name the target host, got %q", audit.Path)
	}
	if !strings.Contains(audit.Detail, "vid_cb_dest") {
		t.Fatalf("the audit row must name the notified task, got %q", audit.Detail)
	}
}

// The notification seam on the last-key-deleted path: the rows the hook
// buried after the delete notify exactly once, and the POST observes the
// world the delete committed — no keys left for the provider it names.
func TestExpiryNotifiesCallbackOnLastKeyDeleted(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	box := testutil.ProviderSecrets()
	providerSvc := NewProviderService(db, box, nil)
	provider := &model.Provider{Name: "callback-lastkey-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := &model.ProviderKey{
		ProviderID: provider.ID, Label: "k1", EncryptedKey: "sealed-not-read-here",
		KeyPrefix: "sk-yr", KeySuffix: "1234", TestModel: "gpt-4o-mini",
		SortOrder: 1, ManagementStatus: model.ProviderKeyStatusEnabled,
		VerificationStatus: model.VerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	owner := &model.APIKey{KeyHash: "hash-cb-lastkey", KeyPrefix: "sk-yr-cb", Status: model.APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(owner).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	callerKey := "sk-yr-callback-provider-lastkey-key"
	enc, err := box.Encrypt(callerKey)
	if err != nil {
		t.Fatalf("encrypt caller key: %v", err)
	}
	if err := db.Model(&model.APIKey{}).Where("id = ?", owner.ID).Update("encrypted_key", enc).Error; err != nil {
		t.Fatalf("store encrypted key: %v", err)
	}

	var mu sync.Mutex
	posts := 0
	keysAtPost := int64(-1)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		posts++
		var remaining int64
		if err := db.Model(&model.ProviderKey{}).Where("provider_id = ?", provider.ID).Count(&remaining).Error; err == nil {
			keysAtPost = remaining
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	domain := videotask.NewService(osswire.NewVideoStore(db), nil)
	notifier := videotask.NewCallbackNotifier(osswire.NewVideoStore(db), box, nil)
	restore := videotask.ReplaceCallbackDeliveryForTest(domain, notifier)
	defer restore()
	providerSvc.SetVideoCallbackNotifier(domain)

	target := receiver.URL + "/notify"
	task := &model.VideoTask{
		ID: "vid_cb_lastkey", APIKeyID: &owner.ID, ModelID: 1, ModelName: "m",
		CandidateID: 1, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: "up-cb-lastkey", DestinationVersion: 1,
		Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
		CallbackURL:         &target,
		UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(task).Error; err != nil {
		t.Fatalf("seed task: %v", err)
	}

	if err := providerSvc.DeleteProviderKey(provider.ID, key.ID); err != nil {
		t.Fatalf("DeleteProviderKey: %v", err)
	}

	var buried model.VideoTask
	if err := db.Where("id = ?", "vid_cb_lastkey").First(&buried).Error; err != nil {
		t.Fatalf("reload buried task: %v", err)
	}
	if buried.Status != model.VideoTaskExpired || buried.ErrorCode != "provider_destination_changed" {
		t.Fatalf("the last-key delete must bury the task, got %s / %s", buried.Status, buried.ErrorCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if posts != 1 {
		t.Fatalf("the buried task must notify exactly once, got %d posts", posts)
	}
	if keysAtPost != 0 {
		t.Fatalf("the POST must observe the committed delete (no keys left), saw %d keys", keysAtPost)
	}
	var audit struct {
		Total int64
		OK    int64
	}
	if err := db.Table("request_logs").
		Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN fail_reason IS NULL THEN 1 ELSE 0 END), 0) AS ok").
		Where("source = ?", "video_callback").Scan(&audit).Error; err != nil {
		t.Fatalf("read audit rows: %v", err)
	}
	if audit.Total != 1 || audit.OK != 1 {
		t.Fatalf("one delivered audit row, got total=%d ok=%d", audit.Total, audit.OK)
	}
}

// Unwired, nothing can be queried and the expiry runs blind — the
// pre-existing behavior the wiring must not change for embedders.
func TestExpireInFlightBlindWithoutRetirer(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	providerSvc := NewProviderService(db, testutil.ProviderSecrets(), nil)
	provider := &model.Provider{Name: "blind-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	key := &model.ProviderKey{
		ProviderID: provider.ID, Label: "k1", EncryptedKey: "sealed-not-read-here",
		KeyPrefix: "sk-yr", KeySuffix: "1234", TestModel: "gpt-4o-mini",
		SortOrder: 1, ManagementStatus: model.ProviderKeyStatusEnabled,
		VerificationStatus: model.VerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	seedRetireTask(t, db, provider.ID, now, "vid_retire_blind", "up-blind")

	if err := providerSvc.DeleteProviderKey(provider.ID, key.ID); err != nil {
		t.Fatalf("DeleteProviderKey: %v", err)
	}
	var task model.VideoTask
	if err := db.Where("id = ?", "vid_retire_blind").First(&task).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if task.Status != model.VideoTaskExpired {
		t.Fatalf("an unwired expiry must expire blind as before, got %s", task.Status)
	}
}

package videotask

// The state machine battery, against a stub querier: lifecycle, one-way
// transitions, ownership, poll pacing, single-flight, the reaper, and the
// provider-change hook. No dialect is involved — that is the point of the
// seam this package exists to own.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

// stubQuerier scripts one answer per call and counts them.
type stubQuerier struct {
	calls    atomic.Int64
	mu       sync.Mutex
	answers  []QueryResult
	blockFor time.Duration
}

func (q *stubQuerier) QueryTask(_ context.Context, _ rows.VideoTask) (QueryResult, error) {
	q.calls.Add(1)
	if q.blockFor > 0 {
		time.Sleep(q.blockFor)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.answers) == 0 {
		return QueryResult{}, errors.New("stub querier has no scripted answer")
	}
	ans := q.answers[0]
	q.answers = q.answers[1:]
	return ans, nil
}

func newTask(t *testing.T, apiKeyID, providerID uint) *rows.VideoTask {
	t.Helper()
	return &rows.VideoTask{
		APIKeyID: apiKeyID, ModelID: 1, ModelName: "sora-2",
		CandidateID: 1, ProviderID: providerID, ProviderModelName: "wan2.7-t2v",
		ProviderTaskID: "up-1", DestinationVersion: 1,
		Size: "720x1280", Seconds: 8,
	}
}

func TestStatusSpellingsMatchDialect(t *testing.T) {
	// The model layer and the dialect layer each spell the six states on
	// purpose (the model imports nothing); this pin is what keeps the two
	// vocabularies from drifting apart silently.
	pairs := map[string]string{
		rows.VideoTaskPending:    videos.StatusPending,
		rows.VideoTaskProcessing: videos.StatusProcessing,
		rows.VideoTaskCompleted:  videos.StatusCompleted,
		rows.VideoTaskFailed:     videos.StatusFailed,
		rows.VideoTaskCancelled:  videos.StatusCancelled,
		rows.VideoTaskExpired:    videos.StatusExpired,
	}
	for modelSpelling, dialectSpelling := range pairs {
		if modelSpelling != dialectSpelling {
			t.Fatalf("model %q != dialect %q: the state machine and the wire mapping disagree", modelSpelling, dialectSpelling)
		}
	}
}

func TestLifecyclePendingProcessingCompleted(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	q := &stubQuerier{answers: []QueryResult{
		{Status: rows.VideoTaskProcessing},
		{Status: rows.VideoTaskCompleted, ResultURL: "https://up.test/v.mp4", CoverURL: "https://up.test/c.jpg", UsageSeconds: 8},
	}}
	svc := NewService(testStoreFrom(db), q)
	now := time.Now()
	task := newTask(t, 1, 1)
	if err := svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	if task.ID == "" || task.Status != rows.VideoTaskPending {
		t.Fatalf("create must mint an id and set pending, got %q %q", task.ID, task.Status)
	}

	first, err := svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if first.Status != rows.VideoTaskProcessing {
		t.Fatalf("first poll must observe processing, got %q", first.Status)
	}
	second, err := svc.Get(context.Background(), 1, task.ID, now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if second.Status != rows.VideoTaskCompleted || second.ResultURL == "" || second.UsageSeconds != 8 {
		t.Fatalf("completion must carry result and usage, got %+v", second)
	}
	if q.calls.Load() != 2 {
		t.Fatalf("two due polls must mean two upstream queries, got %d", q.calls.Load())
	}
}

func TestTerminalTasksAreNeverRequeried(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	q := &stubQuerier{answers: []QueryResult{
		{Status: rows.VideoTaskFailed, ErrorCode: "upstream_rejected", ErrorMessage: "content policy"},
	}}
	svc := NewService(testStoreFrom(db), q)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	first, _ := svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))
	if first.Status != rows.VideoTaskFailed || first.ErrorCode != "upstream_rejected" {
		t.Fatalf("failure must carry the upstream's error, got %+v", first)
	}
	for i := 0; i < 3; i++ {
		again, _ := svc.Get(context.Background(), 1, task.ID, now.Add(time.Duration(i+2)*time.Second))
		if again.Status != rows.VideoTaskFailed {
			t.Fatalf("terminal state must hold, got %q", again.Status)
		}
	}
	if q.calls.Load() != 1 {
		t.Fatalf("a terminal task must not be queried again, got %d calls", q.calls.Load())
	}
}

func TestQuerierErrorIsNotATaskFailure(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	q := &stubQuerier{} // no scripted answers: every call errors
	svc := NewService(testStoreFrom(db), q)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	got, err := svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != rows.VideoTaskPending {
		t.Fatalf("a failed poll must leave the task's last known state, got %q", got.Status)
	}
}

func TestOwnershipIsAFortyFour(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	svc := NewService(testStoreFrom(db), nil)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	if _, err := svc.Get(context.Background(), 2, task.ID, now); !errors.Is(err, repository.ErrVideoTaskNotFound) {
		t.Fatalf("a foreign key must read as not-found, got %v", err)
	}
}

func TestPollIntervalThrottles(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	q := &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}}}
	svc := NewService(testStoreFrom(db), q)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	_, _ = svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))           // due: first
	_, _ = svc.Get(context.Background(), 1, task.ID, now.Add(1500*time.Millisecond)) // not due
	if q.calls.Load() != 1 {
		t.Fatalf("a poll inside the interval must not reach upstream, got %d calls", q.calls.Load())
	}
}

func TestConcurrentGetsSingleFlight(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	// The query blocks long enough for every goroutine to pile onto the
	// flight lock; only the claim winner reaches it.
	q := &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}}, blockFor: 60 * time.Millisecond}
	svc := NewService(testStoreFrom(db), q)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))
		}()
	}
	wg.Wait()
	if q.calls.Load() != 1 {
		t.Fatalf("eight concurrent polls must cost one upstream query, got %d", q.calls.Load())
	}
}

func TestProviderDestinationChangeExpiresOldTasks(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	svc := NewService(testStoreFrom(db), nil)
	now := time.Now()

	oldDest := newTask(t, 1, 7)
	oldDest.DestinationVersion = 1
	_ = svc.Create(context.Background(), oldDest, now)
	newDest := newTask(t, 1, 7)
	newDest.ProviderTaskID = "up-2"
	newDest.DestinationVersion = 2
	_ = svc.Create(context.Background(), newDest, now)

	moved, err := svc.ExpireProviderTasks(context.Background(), 7, 2, now)
	if err != nil || moved != 1 {
		t.Fatalf("hook must expire exactly the old-destination task, got moved=%d err=%v", moved, err)
	}
	got, _ := svc.Get(context.Background(), 1, oldDest.ID, now)
	if got.Status != rows.VideoTaskExpired || got.ErrorCode != "provider_destination_changed" {
		t.Fatalf("old-destination task must expire with the hook's code, got %+v", got)
	}
	got, _ = svc.Get(context.Background(), 1, newDest.ID, now)
	if got.Status != rows.VideoTaskPending {
		t.Fatalf("current-destination task must be untouched, got %q", got.Status)
	}
}

// Reading a row past its horizon asks the upstream before anything buries
// it — the same refresh the poll path runs — and the verdict the row's
// own query reaches is what lands: still running expires (the horizon's
// verdict, now query-confirmed), completed settles instead of expiring, a
// failed query confirms nothing and the row keeps its state. Without a
// querier nothing can be asked, and the on-sight expiry stays the
// blind-but-only-option it is there.
func TestOnSightExpiryAfterHorizon(t *testing.T) {
	f := newSweepFixture(t)
	now := time.Now().UTC()
	svc := NewService(testStoreFrom(f.db), nil)

	mkAged := func(t *testing.T, providerTaskID string) *rows.VideoTask {
		t.Helper()
		task := f.task(t, providerTaskID)
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create %s: %v", providerTaskID, err)
		}
		past := now.Add(-time.Hour)
		if err := f.db.Model(task).Update("expires_at", past).Error; err != nil {
			t.Fatalf("age task: %v", err)
		}
		return task
	}
	read := func(t *testing.T, id string) *rows.VideoTask {
		t.Helper()
		got, err := svc.Get(context.Background(), f.apiKey.ID, id, now)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		return got
	}

	// A wired querier and a vendor that says the clip is still rendering:
	// the horizon's verdict, now confirmed by the row's own query.
	stillRunning := mkAged(t, "up-onsight-running")
	svc.querier = &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}}}
	got := read(t, stillRunning.ID)
	if got.Status != rows.VideoTaskExpired || got.ErrorCode != "task_expired" {
		t.Fatalf("a past-horizon read its query confirmed running must expire, got %q / %q", got.Status, got.ErrorCode)
	}

	// A vendor that already finished the clip: the read lands the
	// completion and its settlement instead of expiring the row unbilled.
	finished := mkAged(t, "up-onsight-done")
	svc.querier = &stubQuerier{answers: []QueryResult{{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v", UsageSeconds: 6, UsageMs: msPtr(6000),
	}}}
	got = read(t, finished.ID)
	if got.Status != rows.VideoTaskCompleted || !got.Billed {
		t.Fatalf("a past-horizon read its query completed must settle instead of expiring, got %q billed=%v", got.Status, got.Billed)
	}
	// 6000ms at the row's own snapshot unit (720P, 1.5 yuan/s) — the
	// settlement the row was priced with, not a zero.
	if got.BilledMicros != 9_000_000 {
		t.Fatalf("the settlement rides the row's own snapshot, got %d", got.BilledMicros)
	}

	// A query that fails confirms nothing: the row keeps its state and
	// waits for a later round, its horizon unaccelerated.
	failing := mkAged(t, "up-onsight-fail")
	svc.querier = &stubQuerier{} // no answers: every query errors
	got = read(t, failing.ID)
	if got.Status != rows.VideoTaskPending {
		t.Fatalf("a failed query must not accelerate the horizon, got %q", got.Status)
	}

	// No querier: nothing can be asked, and the expiry is blind as it has
	// always been on this path.
	blind := mkAged(t, "up-onsight-blind")
	svc.querier = nil
	got = read(t, blind.ID)
	if got.Status != rows.VideoTaskExpired {
		t.Fatalf("a nil-querier read past the horizon must expire blind as before, got %q", got.Status)
	}
}

func TestNilQuerierPollsFailSoftly(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	svc := NewService(testStoreFrom(db), nil)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	got, err := svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("get with no querier must not fail the read: %v", err)
	}
	if got.Status != rows.VideoTaskPending {
		t.Fatalf("task must keep its state, got %q", got.Status)
	}
}

func TestVocabularyGuardDropsUnknownStatus(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	q := &stubQuerier{answers: []QueryResult{{Status: "succeed"}}} // a vendor spelling, unmapped
	svc := NewService(testStoreFrom(db), q)
	now := time.Now()
	task := newTask(t, 1, 1)
	_ = svc.Create(context.Background(), task, now)

	got, _ := svc.Get(context.Background(), 1, task.ID, now.Add(time.Second))
	if got.Status != rows.VideoTaskPending {
		t.Fatalf("an out-of-vocabulary observation must be dropped, got %q", got.Status)
	}
}

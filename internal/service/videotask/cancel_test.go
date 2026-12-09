package videotask

// The cancel conversation, at the state machine's own level: no dialect
// on the wire, just the rules — who may cancel, what the fresh upstream
// answer does to a task that is about to be cancelled, where the bill
// stays at zero, and why a cancelled row is nobody's poll target again.

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/repository"
)

// cancelQuerier is a stub querier that also speaks the Canceler face —
// the shape NewService discovers through, so the cancel conversation
// runs without a dialect anywhere in sight.
type cancelQuerier struct {
	stubQuerier
	supports  bool
	cancelErr error
	cancels   atomic.Int64
}

func (q *cancelQuerier) CancelsTask(_ context.Context, _ rows.VideoTask) bool {
	return q.supports
}

func (q *cancelQuerier) CancelTask(_ context.Context, _ rows.VideoTask) error {
	q.cancels.Add(1)
	return q.cancelErr
}

// TestCancelSettlesNothing walks the one rule money cares about: a
// cancelled job bills exactly nothing — not at the cancel, not at the
// next poll's terminal read, not at the sweep's reconciliation pass.
func TestCancelSettlesNothing(t *testing.T) {
	fixture := newSweepFixture(t)
	q := &cancelQuerier{
		stubQuerier: stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskPending}}},
		supports:    true,
	}
	svc := NewService(testStoreFrom(fixture.db), q)
	now := time.Now()
	task := fixture.task(t, "up-1")
	if err := svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	if task.EstimatedMicros <= 0 {
		t.Fatalf("fixture: the priced row must carry a reservation, got %d", task.EstimatedMicros)
	}

	cancelled, verdict, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if verdict != CancelVerdictCancelled || cancelled.Status != rows.VideoTaskCancelled {
		t.Fatalf("the cancel must land cancelled, got verdict %d status %q", verdict, cancelled.Status)
	}
	if cancelled.Billed || cancelled.BilledMicros != 0 {
		t.Fatalf("a cancelled row must stand unbilled, got %+v", cancelled)
	}
	var key rows.APIKey
	if err := fixture.db.Where("id = ?", fixture.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	if key.BudgetSpentMicros != 0 {
		t.Fatalf("a cancelled job must charge nothing, spent=%d", key.BudgetSpentMicros)
	}

	// The cancelled row is terminal: reading it again asks nothing and
	// charges nothing.
	if _, err := svc.Get(context.Background(), fixture.apiKey.ID, task.ID, now.Add(2*time.Second)); err != nil {
		t.Fatalf("get: %v", err)
	}
	if q.calls.Load() != 1 {
		t.Fatalf("a cancelled row must never be queried again, calls=%d", q.calls.Load())
	}

	// The sweep's reconciliation pass has nothing to settle either: only
	// completed rows carry a charge, and this one stands cancelled.
	if _, err := svc.SweepExpired(context.Background(), now.Add(3*time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if err := fixture.db.Where("id = ?", fixture.apiKey.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	if key.BudgetSpentMicros != 0 {
		t.Fatalf("the sweep must not charge a cancelled job, spent=%d", key.BudgetSpentMicros)
	}
	if q.calls.Load() != 1 {
		t.Fatalf("the sweep must skip a cancelled row entirely, calls=%d", q.calls.Load())
	}
}

// TestCancelSwept pins the active sweep's side of the same rule: a row
// the caller cancelled is terminal, so no sweep round claims or queries
// it — the upstream is never asked about a task this gateway already
// knows is finished — and the zombie horizon cannot bury a row that
// already reached its destination state.
func TestCancelSwept(t *testing.T) {
	fixture := newSweepFixture(t)
	q := &cancelQuerier{
		stubQuerier: stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskPending}}},
		supports:    true,
	}
	svc := NewService(testStoreFrom(fixture.db), q)
	now := time.Now()
	task := fixture.task(t, "up-1")
	if err := svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, _, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	// Two sweep rounds, the second one long past the zombie horizon: the
	// cancelled row is neither queried nor expired by either.
	if _, err := svc.SweepExpired(context.Background(), now.Add(2*time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := svc.SweepExpired(context.Background(), now.Add(ZombieHorizon+time.Minute)); err != nil {
		t.Fatalf("late sweep: %v", err)
	}
	if q.calls.Load() != 1 {
		t.Fatalf("the sweep rounds must not query a cancelled row, calls=%d", q.calls.Load())
	}
	var reloaded rows.VideoTask
	if err := fixture.db.Where("id = ?", task.ID).First(&reloaded).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if reloaded.Status != rows.VideoTaskCancelled {
		t.Fatalf("the zombie horizon must not bury a cancelled row, got %q", reloaded.Status)
	}
}

// TestCancelStateMachine walks the race guard's arms at the state
// machine's own level: an upstream that already finished (landing the
// completion and settling it, never dialling the cancel verb), one
// already rendering, one that cannot be asked, and one that refuses the
// verb — every non-cancel answer leaving the row exactly as the truth
// left it.
func TestCancelStateMachine(t *testing.T) {
	t.Run("an upstream that already completed lands the answer and settles", func(t *testing.T) {
		fixture := newSweepFixture(t)
		q := &cancelQuerier{
			stubQuerier: stubQuerier{answers: []QueryResult{
				{Status: rows.VideoTaskCompleted, ResultURL: "https://up.test/v.mp4", UsageSeconds: 8},
			}},
			supports: true,
		}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		finished, verdict, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil || verdict != CancelVerdictUpstreamTerminal {
			t.Fatalf("verdict = %d, err = %v; want the upstream-terminal arm", verdict, err)
		}
		if finished.Status != rows.VideoTaskCompleted || finished.ResultURL == "" {
			t.Fatalf("the fresh answer must land on the row, got %+v", finished)
		}
		if q.cancels.Load() != 0 {
			t.Fatalf("the cancel verb must never ride a finished task, cancels=%d", q.cancels.Load())
		}
		var key rows.APIKey
		if err := fixture.db.Where("id = ?", fixture.apiKey.ID).First(&key).Error; err != nil {
			t.Fatalf("reload key: %v", err)
		}
		// The landed completion settles by the row's own snapshot: 8s at
		// the fixture's 1.5 per second.
		if key.BudgetSpentMicros != 12_000_000 {
			t.Fatalf("the landed completion must settle once, spent=%d", key.BudgetSpentMicros)
		}
	})
	t.Run("an upstream already rendering answers without dialling", func(t *testing.T) {
		fixture := newSweepFixture(t)
		q := &cancelQuerier{
			stubQuerier: stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}}},
			supports:    true,
		}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		same, verdict, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil || verdict != CancelVerdictUpstreamRunning {
			t.Fatalf("verdict = %d, err = %v; want the running arm", verdict, err)
		}
		if same.Status != rows.VideoTaskProcessing {
			t.Fatalf("the task must keep running, got %q", same.Status)
		}
		if q.cancels.Load() != 0 {
			t.Fatalf("a rendering task must not be dialled, cancels=%d", q.cancels.Load())
		}
	})
	t.Run("an unaskable upstream answers unknown and changes nothing", func(t *testing.T) {
		fixture := newSweepFixture(t)
		// The stub answers nothing: every query is an error, the shape a
		// network outage wears in this package's tests.
		q := &cancelQuerier{stubQuerier: stubQuerier{}, supports: true}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		same, verdict, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil || verdict != CancelVerdictUpstreamUnknown {
			t.Fatalf("verdict = %d, err = %v; want the unknown arm", verdict, err)
		}
		if same.Status != rows.VideoTaskPending {
			t.Fatalf("the row must keep its state, got %q", same.Status)
		}
		if q.cancels.Load() != 0 {
			t.Fatalf("no cancel verb may ride a query that failed, cancels=%d", q.cancels.Load())
		}
	})
	t.Run("a refused cancel verb leaves the row for the next round", func(t *testing.T) {
		fixture := newSweepFixture(t)
		q := &cancelQuerier{
			stubQuerier: stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskPending}}},
			supports:    true,
			cancelErr:   errors.New("upstream refused the verb"),
		}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		same, verdict, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil || verdict != CancelVerdictUpstreamUnknown {
			t.Fatalf("verdict = %d, err = %v; want the unknown arm", verdict, err)
		}
		if same.Status != rows.VideoTaskPending {
			t.Fatalf("the row must keep its state, got %q", same.Status)
		}
	})
	t.Run("a dialect without a cancel route refuses before any query", func(t *testing.T) {
		fixture := newSweepFixture(t)
		q := &cancelQuerier{stubQuerier: stubQuerier{}, supports: false}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		_, _, err := svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
		if !errors.Is(err, ErrCancelUnsupported) {
			t.Fatalf("err = %v; want the unsupported sentinel", err)
		}
		if q.calls.Load() != 0 {
			t.Fatalf("the unsupported verdict is local: no upstream query may run, calls=%d", q.calls.Load())
		}
	})
	t.Run("a terminal task refuses as too late", func(t *testing.T) {
		fixture := newSweepFixture(t)
		q := &cancelQuerier{
			stubQuerier: stubQuerier{answers: []QueryResult{
				{Status: rows.VideoTaskFailed, ErrorCode: "upstream_rejected", ErrorMessage: "content policy"},
			}},
			supports: true,
		}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		failed, err := svc.Get(context.Background(), fixture.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil || failed.Status != rows.VideoTaskFailed {
			t.Fatalf("fixture: the task must finish first, got %+v err %v", failed, err)
		}
		_, _, err = svc.Cancel(context.Background(), fixture.apiKey.ID, task.ID, now.Add(2*time.Second))
		if !errors.Is(err, ErrVideoTaskTerminal) {
			t.Fatalf("err = %v; want the terminal sentinel", err)
		}
	})
	t.Run("a foreign or unknown id is the same miss", func(t *testing.T) {
		fixture := newSweepFixture(t)
		q := &cancelQuerier{stubQuerier: stubQuerier{}, supports: true}
		svc := NewService(testStoreFrom(fixture.db), q)
		now := time.Now()
		task := fixture.task(t, "up-1")
		if err := svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, _, err := svc.Cancel(context.Background(), fixture.apiKey.ID+1, task.ID, now); !errors.Is(err, repository.ErrVideoTaskNotFound) {
			t.Fatalf("err = %v; want the not-found sentinel for a foreign key", err)
		}
		if _, _, err := svc.Cancel(context.Background(), fixture.apiKey.ID, "vid_nope", now); !errors.Is(err, repository.ErrVideoTaskNotFound) {
			t.Fatalf("err = %v; want the not-found sentinel for an unknown id", err)
		}
	})
}

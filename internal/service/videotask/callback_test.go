package videotask

// The callback notification battery, at the state machine's own level:
// which terminal landings owe the caller's endpoint a notification and
// which owe it nothing, the exactly-once rule the terminal
// compare-and-set carries, the Standard Webhooks signature a known key
// recomputes, and the one-attempt delivery contract — including every
// way an attempt can fail without a retry following.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/pkg/crypto"
)

// recordingSink is a CallbackSink that keeps every task it was handed —
// the spy the firing tests assert against.
type recordingSink struct {
	mu    sync.Mutex
	hands []rows.VideoTask
}

func (r *recordingSink) DeliverCallback(_ context.Context, task rows.VideoTask) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hands = append(r.hands, task)
}

func (r *recordingSink) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.hands)
}

func (r *recordingSink) last() rows.VideoTask {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.hands) == 0 {
		return rows.VideoTask{}
	}
	return r.hands[len(r.hands)-1]
}

// callbackFixture is the sweep fixture with the pieces the notification
// tests need on top: the owning key's plaintext stored encrypted under a
// test master key, and a service whose deliveries run inline, so a
// terminal observation's notification is observable before the
// observation call returns.
type callbackFixture struct {
	*sweepFixture
	sink *recordingSink
	svc  *Service
	box  crypto.SecretBox
}

// callbackTestCallerKey is the caller key every fixture stores encrypted:
// the known secret the signature test recomputes the HMAC from.
const callbackTestCallerKey = "sk-yr-callback-test-caller-key"

func newCallbackFixture(t *testing.T, sink CallbackSink, querier Querier) *callbackFixture {
	t.Helper()
	f := &callbackFixture{sweepFixture: newSweepFixture(t), sink: &recordingSink{}}
	f.box = crypto.NewSecretBox(bytes.Repeat([]byte{0x5c}, 32))
	enc, err := f.box.Encrypt(callbackTestCallerKey)
	if err != nil {
		t.Fatalf("encrypt caller key: %v", err)
	}
	if err := f.db.Model(&rows.APIKey{}).Where("id = ?", f.apiKey.ID).Update("encrypted_key", enc).Error; err != nil {
		t.Fatalf("store encrypted key: %v", err)
	}
	var opts []Option
	if sink != nil {
		opts = append(opts, WithCallbackSink(sink))
		if rec, ok := sink.(*recordingSink); ok {
			f.sink = rec
		}
	}
	f.svc = NewService(testStoreFrom(f.db), querier, opts...)
	// Inline deliveries: the observation call runs the notification
	// before returning, so a test asserts without racing a goroutine.
	f.svc.spawnDelivery = func(fn func()) { fn() }
	return f
}

// ageHorizon pulls a task's stored horizon into the past — the sweep and
// the on-sight expiry read the stored clock, not the service's memory.
func (f *callbackFixture) ageHorizon(t *testing.T, id string) {
	t.Helper()
	if err := f.db.Model(&rows.VideoTask{}).Where("id = ?", id).
		Update("expires_at", time.Now().UTC().Add(-time.Hour)).Error; err != nil {
		t.Fatalf("age horizon: %v", err)
	}
}

// completion is the scripted upstream answer the firing tests land: a
// finished job with its usage observed.
var completion = QueryResult{Status: rows.VideoTaskCompleted, ResultURL: "https://up.test/v.mp4", UsageSeconds: 8, UsageMs: msPtr(8000)}

// TestCallbackFiresOnTerminal is the trigger matrix: every terminal
// state, reached by the paths that reach it — the caller's poll, the
// sweep's active round (its landings and its confirmed expiry), the
// on-sight expiries, and the cancel conversation — fires exactly one
// notification, and no later observation of the same row fires another.
func TestCallbackFiresOnTerminal(t *testing.T) {
	type scripted struct {
		name   string
		status string
		fire   func(t *testing.T, f *callbackFixture, task *rows.VideoTask)
	}
	cases := []scripted{
		{
			// The caller's poll landing a completion: the non-terminal
			// landing notified nothing, the terminal one notified once, and
			// three further polls of the same row are no-op reads.
			name: "poll/completed", status: rows.VideoTaskCompleted,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				f.svc.querier = &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}, completion}}
				if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(time.Second)); err != nil {
					t.Fatalf("first poll: %v", err)
				}
				if f.sink.count() != 0 {
					t.Fatalf("a non-terminal landing must notify nothing, got %d", f.sink.count())
				}
				got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(3*time.Second))
				if err != nil {
					t.Fatalf("second poll: %v", err)
				}
				if got.Status != rows.VideoTaskCompleted {
					t.Fatalf("second poll must complete, got %q", got.Status)
				}
				for i := 0; i < 3; i++ {
					if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(time.Duration(5+i)*time.Second)); err != nil {
						t.Fatalf("repeat poll: %v", err)
					}
				}
			},
		},
		{
			name: "poll/failed", status: rows.VideoTaskFailed,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				f.svc.querier = &stubQuerier{answers: []QueryResult{
					{Status: rows.VideoTaskFailed, ErrorCode: "upstream_rejected", ErrorMessage: "content policy"},
				}}
				got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(time.Second))
				if err != nil {
					t.Fatalf("poll: %v", err)
				}
				if got.Status != rows.VideoTaskFailed {
					t.Fatalf("poll must land failed, got %q", got.Status)
				}
			},
		},
		{
			// The sweep's active round lands the completion nobody polled
			// for — the landing the sweep owns settles and notifies like
			// any other.
			name: "sweep/completed", status: rows.VideoTaskCompleted,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				f.svc.querier = &stubQuerier{answers: []QueryResult{completion}}
				moved, err := f.svc.SweepExpired(context.Background(), time.Now().UTC())
				if err != nil {
					t.Fatalf("sweep: %v", err)
				}
				if moved != 0 {
					t.Fatalf("a completion is not an expiry, moved=%d", moved)
				}
			},
		},
		{
			// The sweep's query-confirmed expiry: the row's own query said
			// still running past the horizon, so the round buries it — and
			// the read-back of that bury is exactly the set notified.
			name: "sweep/expired", status: rows.VideoTaskExpired,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				f.ageHorizon(t, task.ID)
				f.svc.querier = &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}}}
				moved, err := f.svc.SweepExpired(context.Background(), time.Now().UTC())
				if err != nil {
					t.Fatalf("sweep: %v", err)
				}
				if moved != 1 {
					t.Fatalf("the confirmed row must expire, moved=%d", moved)
				}
			},
		},
		{
			// The on-sight expiry, blind: no querier wired, the horizon
			// passed, the read buries the row.
			name: "expiry/blind", status: rows.VideoTaskExpired,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				f.svc.querier = nil
				f.ageHorizon(t, task.ID)
				got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC())
				if err != nil {
					t.Fatalf("get: %v", err)
				}
				if got.Status != rows.VideoTaskExpired {
					t.Fatalf("the read must expire blind, got %q", got.Status)
				}
			},
		},
		{
			// The on-sight expiry after the row's own query confirmed it
			// still running: the query lands non-terminal (no
			// notification), then the bury lands expired (one).
			name: "expiry/query-confirmed", status: rows.VideoTaskExpired,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				f.ageHorizon(t, task.ID)
				f.svc.querier = &stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskProcessing}}}
				got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC())
				if err != nil {
					t.Fatalf("get: %v", err)
				}
				if got.Status != rows.VideoTaskExpired {
					t.Fatalf("the query-confirmed read must expire, got %q", got.Status)
				}
			},
		},
		{
			// The cancel conversation's cancelled landing: the fresh check
			// found the upstream still queued, the verb went out, the row
			// landed cancelled — that landing notifies, and the post-cancel
			// read is a terminal no-op.
			name: "cancel/cancelled", status: rows.VideoTaskCancelled,
			fire: func(t *testing.T, f *callbackFixture, task *rows.VideoTask) {
				q := &cancelQuerier{
					stubQuerier: stubQuerier{answers: []QueryResult{{Status: rows.VideoTaskPending}}},
					supports:    true,
				}
				f.svc.querier = q
				f.svc.canceler = q
				got, verdict, err := f.svc.Cancel(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC())
				if err != nil {
					t.Fatalf("cancel: %v", err)
				}
				if verdict != CancelVerdictCancelled || got.Status != rows.VideoTaskCancelled {
					t.Fatalf("the cancel must land cancelled, got verdict %d status %q", verdict, got.Status)
				}
				if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(time.Second)); err != nil {
					t.Fatalf("post-cancel read: %v", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCallbackFixture(t, &recordingSink{}, nil)
			task := f.task(t, "up-"+strings.ReplaceAll(tc.name, "/", "-"))
			task.CallbackURL = "https://caller.test/hook"
			if err := f.svc.Create(context.Background(), task, time.Now().UTC()); err != nil {
				t.Fatalf("create: %v", err)
			}
			tc.fire(t, f, task)
			if f.sink.count() != 1 {
				t.Fatalf("the terminal landing must fire exactly one notification, got %d", f.sink.count())
			}
			handed := f.sink.last()
			if handed.ID != task.ID || handed.CallbackURL != task.CallbackURL {
				t.Fatalf("the notification must carry the landed task, got id=%q url=%q", handed.ID, handed.CallbackURL)
			}
			if handed.Status != tc.status {
				t.Fatalf("the notification must carry the landed status, got %q want %q", handed.Status, tc.status)
			}
		})
	}
}

// TestNoCallbackNoNotify is the zero side: a task that submitted without
// a callback URL notifies nothing on any landing — the landing itself,
// its settlement included, is untouched — and a deployment with no sink
// wired still lands, settles, and expires callbacks-bearing tasks
// without noticing anything is missing.
func TestNoCallbackNoNotify(t *testing.T) {
	t.Run("no url no hand", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		task := f.task(t, "up-no-callback")
		if err := f.svc.Create(context.Background(), task, time.Now().UTC()); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{completion}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if got.Status != rows.VideoTaskCompleted || !got.Billed {
			t.Fatalf("the landing itself must be untouched, got %+v", got)
		}
		if f.sink.count() != 0 {
			t.Fatalf("a task without a callback URL must notify nothing, got %d", f.sink.count())
		}
	})
	t.Run("no sink no panic", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		// The nil-sink case builds its own service so the port a
		// deployment may leave unwired is the one exercised.
		f.svc = NewService(testStoreFrom(f.db), nil)
		f.svc.spawnDelivery = func(fn func()) { fn() }
		task := f.task(t, "up-no-sink")
		task.CallbackURL = "https://caller.test/hook"
		if err := f.svc.Create(context.Background(), task, time.Now().UTC()); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.ageHorizon(t, task.ID)
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC())
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.Status != rows.VideoTaskExpired {
			t.Fatalf("the landing must not notice the missing sink, got %q", got.Status)
		}
		if f.sink.count() != 0 {
			t.Fatalf("no sink means no hand, got %d", f.sink.count())
		}
	})
}

// TestCreateProbeTaskDropsCallbackURL pins the probe side of the
// submission rule: the probe submit path passes no callback URL, and the
// recorder makes that structural — whatever arrived on the row it
// records, the stored probe row carries no endpoint to notify (probe
// rows belong to no key, so there would be no secret to sign with
// anyway).
func TestCreateProbeTaskDropsCallbackURL(t *testing.T) {
	db := newSweepFixture(t).db
	svc := NewService(testStoreFrom(db), nil)
	now := time.Now().UTC()
	task := &rows.VideoTask{
		ModelID: 1, ModelName: "probe-model", CandidateID: 1, ProviderID: 1,
		ProviderModelName: "wan3.0-video", ProviderTaskID: "up-probe-1",
		Size: "720P", Seconds: 6, CallbackURL: "https://caller.test/hook",
	}
	if err := svc.CreateProbeTask(context.Background(), task, now); err != nil {
		t.Fatalf("create probe task: %v", err)
	}
	var stored struct {
		CallbackURL *string `gorm:"column:callback_url"`
		Source      string  `gorm:"column:source"`
		APIKeyID    *uint   `gorm:"column:api_key_id"`
	}
	if err := db.Table("video_tasks").Select("callback_url", "source", "api_key_id").
		Where("id = ?", task.ID).Scan(&stored).Error; err != nil {
		t.Fatalf("read probe row: %v", err)
	}
	if stored.CallbackURL != nil {
		t.Fatalf("a probe row must carry no callback endpoint, got %q", *stored.CallbackURL)
	}
	if stored.Source != rows.VideoTaskSourceProbe || stored.APIKeyID != nil {
		t.Fatalf("fixture: expected a keyless probe row, got source=%q key=%v", stored.Source, stored.APIKeyID)
	}
}

// extendQuerier is a stub querier that also speaks the Extender face —
// the shape NewService discovers through, so the extension conversation
// runs without a dialect anywhere in sight.
type extendQuerier struct {
	stubQuerier
}

func (q *extendQuerier) SubmitExtension(_ context.Context, _ rows.VideoTask, _ ExtensionAsk, _ int) (ExtensionSubmission, error) {
	return ExtensionSubmission{ProviderTaskID: "up-ext-1", DestinationVersion: 1}, nil
}

// TestExtensionDoesNotInheritCallbackURL pins the extension side of the
// submission rule: an extension is its own submit — a separate POST
// /v1/videos/{id}/extensions ask the caller launched — and it inherits
// nothing from the source row it continues. A caller that wants its
// continuation announced names an endpoint on a submit that carries one;
// the extension row reads empty whether or not its source announced
// itself.
func TestExtensionDoesNotInheritCallbackURL(t *testing.T) {
	f := newCallbackFixture(t, &recordingSink{}, nil)
	q := &extendQuerier{stubQuerier: stubQuerier{answers: []QueryResult{completion}}}
	f.svc = NewService(testStoreFrom(f.db), q, WithCallbackSink(f.sink))
	f.svc.spawnDelivery = func(fn func()) { fn() }

	source := f.task(t, "up-ext-source")
	source.ProviderModelName = "wan3.0-video"
	source.CallbackURL = "https://caller.test/hook"
	if err := f.svc.Create(context.Background(), source, time.Now().UTC()); err != nil {
		t.Fatalf("create source: %v", err)
	}
	if _, err := f.svc.Get(context.Background(), f.apiKey.ID, source.ID, time.Now().UTC().Add(time.Second)); err != nil {
		t.Fatalf("complete source: %v", err)
	}
	if f.sink.count() != 1 {
		t.Fatalf("fixture: the source completion must have notified once, got %d", f.sink.count())
	}

	extended, err := f.svc.Extend(context.Background(), f.apiKey.ID, source.ID,
		ExtensionAsk{Prompt: "keep going", Seconds: 8, RequestID: "req-ext-1"}, time.Now().UTC().Add(2*time.Second))
	if err != nil {
		t.Fatalf("extend: %v", err)
	}
	if extended.ID == source.ID || extended.RemixedFromVideoID != source.ID {
		t.Fatalf("fixture: expected a new row named after its source, got %+v", extended)
	}
	if extended.CallbackURL != "" {
		t.Fatalf("an extension row must not inherit its source's callback endpoint, got %q", extended.CallbackURL)
	}
	if f.sink.count() != 1 {
		t.Fatalf("the extension submit must notify nothing, got %d", f.sink.count())
	}
}

// TestNotifyExpiredTasks pins the seam the provider-side expiries hand
// their buried rows through — the same sink and the same fire-and-forget
// guard a landing inside the state machine runs, with the real notifier
// behind it: the handed row's POST lands at the receiver, its audit row
// lands in the request log, and a callback-less row in the same hand
// notifies nothing.
func TestNotifyExpiredTasks(t *testing.T) {
	f := newCallbackFixture(t, &recordingSink{}, nil)
	hits := 0
	var mu sync.Mutex
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
	restore := ReplaceCallbackDeliveryForTest(f.svc, notifier)
	defer restore()

	withURL := rows.VideoTask{ID: "vid_notify_1", APIKeyID: f.apiKey.ID, ModelName: "m",
		CallbackURL: receiver.URL + "/hook"}
	without := rows.VideoTask{ID: "vid_notify_2", APIKeyID: f.apiKey.ID, ModelName: "m"}
	f.svc.NotifyExpiredTasks([]rows.VideoTask{withURL, without})
	mu.Lock()
	defer mu.Unlock()
	if hits != 1 {
		t.Fatalf("one callback-less row beside a callback-bearing one: exactly one POST, got %d", hits)
	}
	var audit struct {
		Total  int64
		OK     int64
		Detail string
	}
	if err := f.db.Table("request_logs").
		Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN fail_reason IS NULL THEN 1 ELSE 0 END), 0) AS ok, "+
			"COALESCE(MAX(attempts_detail), '') AS detail").
		Where("source = ?", "video_callback").Scan(&audit).Error; err != nil {
		t.Fatalf("read audit rows: %v", err)
	}
	if audit.Total != 1 || audit.OK != 1 {
		t.Fatalf("one delivered audit row, got total=%d ok=%d", audit.Total, audit.OK)
	}
	if !strings.Contains(audit.Detail, "vid_notify_1") {
		t.Fatalf("the audit row must name the notified task, got %q", audit.Detail)
	}
}

// TestCallbackSignature pins the signature scheme on a known key: the
// three Standard Webhooks headers, the "{id}.{timestamp}.{rawBody}"
// signed material, and HMAC-SHA256 under the caller's own API key
// plaintext — no prefix, no decode step — verifiable by any receiver
// that holds the same key. The POST the receiver sees is the exact
// notification the state machine fired for a completed landing.
func TestCallbackSignature(t *testing.T) {
	f := newCallbackFixture(t, &recordingSink{}, nil)
	task := f.task(t, "up-signature")
	task.CallbackURL = "https://caller.test/hook"
	if err := f.svc.Create(context.Background(), task, time.Now().UTC()); err != nil {
		t.Fatalf("create: %v", err)
	}
	f.svc.querier = &stubQuerier{answers: []QueryResult{completion}}
	if _, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, time.Now().UTC().Add(time.Second)); err != nil {
		t.Fatalf("poll: %v", err)
	}
	if f.sink.count() != 1 {
		t.Fatalf("fixture: the completion must have fired once, got %d", f.sink.count())
	}

	var gotID, gotTS, gotSig string
	var gotBody []byte
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotID = r.Header.Get("webhook-id")
		gotTS = r.Header.Get("webhook-timestamp")
		gotSig = r.Header.Get("webhook-signature")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, receiver.Client())
	// The fired notification, re-aimed at the local receiver: the payload
	// and the signature are the state machine's own, only the host is
	// the test's.
	handed := f.sink.last()
	handed.CallbackURL = receiver.URL + "/hook"
	notifier.DeliverCallback(context.Background(), handed)

	if !strings.HasPrefix(gotID, "evt_") {
		t.Fatalf("webhook-id must carry the notification id prefix, got %q", gotID)
	}
	var ts int64
	if _, err := fmt.Sscanf(gotTS, "%d", &ts); err != nil {
		t.Fatalf("webhook-timestamp must be a plain unix second, got %q", gotTS)
	}
	if delta := time.Now().Unix() - ts; delta < -5 || delta > 5 {
		t.Fatalf("webhook-timestamp must be the send moment, got %d (now %d)", ts, time.Now().Unix())
	}
	if !strings.HasPrefix(gotSig, "v1,") {
		t.Fatalf("webhook-signature must carry the v1 scheme prefix, got %q", gotSig)
	}
	mac := hmac.New(sha256.New, []byte(callbackTestCallerKey))
	_, _ = fmt.Fprintf(mac, "%s.%d.", gotID, ts)
	mac.Write(gotBody)
	if want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)); gotSig != want {
		t.Fatalf("signature must be base64(HMAC-SHA256(key, \"{id}.{ts}.{rawBody}\")), got %q want %q", gotSig, want)
	}
	// The payload is the job resource: same shape the poll answers with,
	// landed status included, completion timestamps rendered where the
	// poll renders them.
	var res videos.Resource
	if err := json.Unmarshal(gotBody, &res); err != nil {
		t.Fatalf("payload must be the job resource JSON: %v", err)
	}
	if res.ID != task.ID || res.Status != videos.WireCompleted {
		t.Fatalf("payload must name the task in the wire vocabulary, got id=%q status=%q", res.ID, res.Status)
	}
	if res.CompletedAt == nil || res.ExpiresAt == nil {
		t.Fatalf("a completed payload renders the timestamps the poll renders, got %+v", res)
	}
	if res.Error != nil {
		t.Fatalf("a completed payload carries no error, got %+v", res.Error)
	}
}

// TestCallbackDelivery is the one-attempt contract: a 2xx delivers and
// stops; a non-2xx, a transport failure, a slow receiver, and a redirect
// all fail the attempt and none of them retries; the answer body is read
// to release the connection and discarded; and every attempt — delivered
// or not — leaves its audit row naming the task, the target host, and
// the outcome.
func TestCallbackDelivery(t *testing.T) {
	// countAudits reads the request_logs rows the notifier wrote under
	// the video_callback source word.
	countAudits := func(t *testing.T, f *callbackFixture) (total, failed, delivered int64, path, detail string) {
		t.Helper()
		type agg struct {
			Total     int64
			Failed    int64
			Delivered int64
		}
		var a agg
		if err := f.db.Table("request_logs").
			Select("COUNT(*) AS total, "+
				"COALESCE(SUM(CASE WHEN fail_reason IS NOT NULL THEN 1 ELSE 0 END), 0) AS failed, "+
				"COALESCE(SUM(CASE WHEN fail_reason IS NULL THEN 1 ELSE 0 END), 0) AS delivered").
			Where("source = ?", "video_callback").Scan(&a).Error; err != nil {
			t.Fatalf("read audit rows: %v", err)
		}
		if a.Total == 0 {
			return 0, 0, 0, "", ""
		}
		var last struct {
			Path   string
			Detail string
		}
		if err := f.db.Table("request_logs").
			Select("request_path AS path, attempts_detail AS detail").
			Where("source = ?", "video_callback").
			Order("id DESC").Limit(1).Scan(&last).Error; err != nil {
			t.Fatalf("read last audit row: %v", err)
		}
		return a.Total, a.Failed, a.Delivered, last.Path, last.Detail
	}

	t.Run("delivered stops at one attempt", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		hits := 0
		var mu sync.Mutex
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			// A body the answer has no use for — read to release the
			// connection, never interpreted.
			_, _ = w.Write(bytes.Repeat([]byte("x"), 4096))
		}))
		defer receiver.Close()
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
		task := f.task(t, "up-deliver-ok")
		task.CallbackURL = receiver.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if hits != 1 {
			t.Fatalf("exactly one attempt, got %d", hits)
		}
		total, failed, delivered, path, detail := countAudits(t, f)
		if total != 1 || failed != 0 || delivered != 1 {
			t.Fatalf("one delivered audit row, got total=%d failed=%d delivered=%d", total, failed, delivered)
		}
		if path != strings.TrimPrefix(receiver.URL, "http://") {
			t.Fatalf("the audit row must name the target host, got %q", path)
		}
		if !strings.Contains(detail, task.ID) {
			t.Fatalf("the audit row must name the task, got %q", detail)
		}
	})

	t.Run("non 2xx fails without retry", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		hits := 0
		var mu sync.Mutex
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer receiver.Close()
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
		task := f.task(t, "up-deliver-500")
		task.CallbackURL = receiver.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if hits != 1 {
			t.Fatalf("a failure must not retry, got %d attempts", hits)
		}
		total, failed, delivered, _, detail := countAudits(t, f)
		if total != 1 || failed != 1 || delivered != 0 {
			t.Fatalf("one failed audit row, got total=%d failed=%d delivered=%d", total, failed, delivered)
		}
		if !strings.Contains(detail, "HTTP 500") {
			t.Fatalf("the failure must name the receiver's answer, got %q", detail)
		}
	})

	t.Run("transport failure fails without retry", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		url := receiver.URL
		receiver.Close() // dead endpoint: nothing to hit, nothing to retry
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
		task := f.task(t, "up-deliver-dead")
		task.CallbackURL = url + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		total, failed, delivered, _, _ := countAudits(t, f)
		if total != 1 || failed != 1 || delivered != 0 {
			t.Fatalf("one failed audit row, got total=%d failed=%d delivered=%d", total, failed, delivered)
		}
	})

	t.Run("slow receiver fails inside the attempt budget", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		hits := 0
		var mu sync.Mutex
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		defer receiver.Close()
		// The production client's whole-attempt budget is ten seconds; the
		// injected one makes the same failure mode observable in
		// milliseconds — the timeout is the client's, the contract is the
		// notifier's.
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, &http.Client{Timeout: 50 * time.Millisecond})
		task := f.task(t, "up-deliver-slow")
		task.CallbackURL = receiver.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if hits != 1 {
			t.Fatalf("one timed-out attempt, got %d", hits)
		}
		total, failed, _, _, _ := countAudits(t, f)
		if total != 1 || failed != 1 {
			t.Fatalf("the timeout must fail the attempt once, got total=%d failed=%d", total, failed)
		}
	})

	t.Run("redirect is not followed", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		var mu sync.Mutex
		redirectHits, targetHits := 0, 0
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			targetHits++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			redirectHits++
			mu.Unlock()
			w.Header().Set("Location", target.URL+"/elsewhere")
			w.WriteHeader(http.StatusFound)
		}))
		defer redirector.Close()
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
		task := f.task(t, "up-deliver-redirect")
		task.CallbackURL = redirector.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if redirectHits != 1 || targetHits != 0 {
			t.Fatalf("the 3xx must be the answer, not a redirect to follow, got redirect=%d target=%d", redirectHits, targetHits)
		}
		total, failed, _, _, _ := countAudits(t, f)
		if total != 1 || failed != 1 {
			t.Fatalf("the unanswered 3xx must fail the attempt, got total=%d failed=%d", total, failed)
		}
	})

	t.Run("unsignable task sends nothing", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		// The key predates the encrypted-plaintext storage: its plaintext
		// survives nowhere, so there is no secret to sign with.
		if err := f.db.Model(&rows.APIKey{}).Where("id = ?", f.apiKey.ID).Update("encrypted_key", "").Error; err != nil {
			t.Fatalf("strip encrypted key: %v", err)
		}
		hits := 0
		var mu sync.Mutex
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer receiver.Close()
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
		task := f.task(t, "up-deliver-unsignable")
		task.CallbackURL = receiver.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if hits != 0 {
			t.Fatalf("an unsignable task must send nothing, got %d attempts", hits)
		}
		total, failed, _, _, detail := countAudits(t, f)
		if total != 1 || failed != 1 {
			t.Fatalf("the unsent attempt still audits, got total=%d failed=%d", total, failed)
		}
		if !strings.Contains(detail, "secret") {
			t.Fatalf("the audit row must say why nothing was sent, got %q", detail)
		}
	})

	t.Run("corrupted ciphertext sends nothing", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		// The stored ciphertext no master key opens: not even a base64
		// payload, so the recovery fails before any plaintext exists. The
		// attempt fails once, audits once, and nothing dials — and no
		// panic escapes the delivery.
		if err := f.db.Model(&rows.APIKey{}).Where("id = ?", f.apiKey.ID).Update("encrypted_key", "!!not-base64-ciphertext!!").Error; err != nil {
			t.Fatalf("corrupt encrypted key: %v", err)
		}
		hits := 0
		var mu sync.Mutex
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer receiver.Close()
		notifier := NewCallbackNotifier(testStoreFrom(f.db), f.box, nil)
		task := f.task(t, "up-deliver-corrupt")
		task.CallbackURL = receiver.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if hits != 0 {
			t.Fatalf("an undecryptable key must send nothing, got %d attempts", hits)
		}
		total, failed, _, _, detail := countAudits(t, f)
		if total != 1 || failed != 1 {
			t.Fatalf("the undecryptable attempt still audits, got total=%d failed=%d", total, failed)
		}
		if !strings.Contains(detail, "plaintext") {
			t.Fatalf("the audit row must name the recovery failure, got %q", detail)
		}
	})

	t.Run("unreadable key sends nothing", func(t *testing.T) {
		f := newCallbackFixture(t, &recordingSink{}, nil)
		hits := 0
		var mu sync.Mutex
		receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer receiver.Close()
		// The key read itself fails — the store answering an error instead
		// of a row — while the audit write rides the real store, so the
		// attempt fails and audits exactly like every other unsent one.
		notifier := NewCallbackNotifier(failingKeyStore{Store: testStoreFrom(f.db)}, f.box, nil)
		task := f.task(t, "up-deliver-nokey")
		task.CallbackURL = receiver.URL + "/hook"
		notifier.DeliverCallback(context.Background(), *task)
		mu.Lock()
		defer mu.Unlock()
		if hits != 0 {
			t.Fatalf("a task whose key cannot be read must send nothing, got %d attempts", hits)
		}
		total, failed, _, _, detail := countAudits(t, f)
		if total != 1 || failed != 1 {
			t.Fatalf("the unreadable-key attempt still audits, got total=%d failed=%d", total, failed)
		}
		if !strings.Contains(detail, "key") {
			t.Fatalf("the audit row must name the key read failure, got %q", detail)
		}
	})
}

// failingKeyStore is a Store whose key reads fail — the store failure a
// delivery must survive — delegating everything else to the real store
// so the audit row the failed attempt leaves is a real row.
type failingKeyStore struct{ Store }

func (s failingKeyStore) FindAPIKeyByID(_ context.Context, _ uint) (*rows.APIKey, error) {
	return nil, errors.New("the key read failed")
}

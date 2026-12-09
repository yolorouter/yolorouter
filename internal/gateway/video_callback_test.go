package gateway

// The callback endpoint's gateway-side battery: the door's URL judgment
// (scheme, host, length — refused before anything routes, JSON and
// multipart alike), the row the submit stores, and the end-to-end walk
// from a submit carrying a callback_url through a completion to the
// receiver's verified signature.

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
	"github.com/yolorouter/yolorouter/pkg/crypto"
)

// submitMultipart drives the create call as a multipart form — the shape
// the official SDK always sends — with the caller's fields as plain
// form values.
func (r *videoRig) submitMultipart(t *testing.T, fields map[string]string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write multipart field: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	c, w := newCtxPath("/v1/videos", buf.Bytes())
	c.Request.Header.Set("Content-Type", mw.FormDataContentType())
	c.Set("request_id", "req-video-e2e")
	c.Set(BodiesDirContextKey, t.TempDir())
	r.svc.Handle(c, r.key)
	return c, w
}

// callbackURLMax constructs a callback_url of exactly n characters —
// the boundary the door judges the length bound at.
func callbackURLMax(n int) string {
	prefix := "https://example.test/hook/"
	return prefix + strings.Repeat("a", n-len(prefix))
}

// TestCallbackURLValidation is the door's judgment on callback_url: an
// http(s) URL with a host, at most 2048 characters, accepted and stored
// verbatim in both body shapes; anything else is the caller's 400 with
// nothing routed upstream; and a blank or absent field is no callback at
// all — the valueless field the A1 contract lets ride unchanged.
func TestCallbackURLValidation(t *testing.T) {
	type scripted struct {
		name    string
		url     string
		want    int
		stored  bool // whether a 200 must leave the URL on the row
		noDial  bool // whether the door must refuse before any submit
		comment string
	}
	cases := []scripted{
		{name: "https accepted", url: "https://caller.test/hook", want: 200, stored: true},
		{name: "http accepted", url: "http://caller.test:8080/hook", want: 200, stored: true},
		{name: "ftp refused", url: "ftp://caller.test/hook", want: 400, noDial: true},
		{name: "bare host refused", url: "caller.test/hook", want: 400, noDial: true},
		{name: "scheme without host refused", url: "https://", want: 400, noDial: true},
		{name: "garbage refused", url: "not a url at all", want: 400, noDial: true},
		{name: "2049 characters refused", url: callbackURLMax(2049), want: 400, noDial: true},
		{name: "2048 characters accepted", url: callbackURLMax(2048), want: 200, stored: true},
	}
	for _, tc := range cases {
		t.Run("json/"+tc.name, func(t *testing.T) {
			rig := newVideoRig(t, "wan2.7-t2v")
			body := fmt.Sprintf(`{"model":"video-model","prompt":"a calico cat at a piano","seconds":8,"size":"1280x720","callback_url":%q}`, tc.url)
			_, w := rig.submit(t, body)
			if w.Code != tc.want {
				t.Fatalf("submit status = %d, want %d; body = %s", w.Code, tc.want, w.Body.String())
			}
			if tc.noDial && rig.upstream.submitHits != 0 {
				t.Fatalf("the door must refuse before anything routes, got %d upstream submits", rig.upstream.submitHits)
			}
			if !tc.stored {
				return
			}
			var task VideoTask
			jobID := jobIDOf(t, w)
			if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
				t.Fatalf("task row missing: %v", err)
			}
			if task.CallbackURL != tc.url {
				t.Fatalf("the row must store the endpoint verbatim, got %q want %q", task.CallbackURL, tc.url)
			}
		})
	}
	for _, tc := range []scripted{
		{name: "valid accepted", url: "https://caller.test/hook", want: 200, stored: true},
		{name: "ftp refused", url: "ftp://caller.test/hook", want: 400, noDial: true},
	} {
		t.Run("multipart/"+tc.name, func(t *testing.T) {
			rig := newVideoRig(t, "wan2.7-t2v")
			_, w := rig.submitMultipart(t, map[string]string{
				"model": "video-model", "prompt": "a calico cat at a piano",
				"seconds": "8", "size": "1280x720", "callback_url": tc.url,
			})
			if w.Code != tc.want {
				t.Fatalf("submit status = %d, want %d; body = %s", w.Code, tc.want, w.Body.String())
			}
			if tc.noDial && rig.upstream.submitHits != 0 {
				t.Fatalf("the door must refuse before anything routes, got %d upstream submits", rig.upstream.submitHits)
			}
			if !tc.stored {
				return
			}
			var task VideoTask
			if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&task).Error; err != nil {
				t.Fatalf("task row missing: %v", err)
			}
			if task.CallbackURL != tc.url {
				t.Fatalf("the row must store the endpoint verbatim, got %q", task.CallbackURL)
			}
		})
	}

	// A blank field and an absent field are the same no-callback submit:
	// both land, and the row reads empty — the column's "no callback was
	// asked for", never an empty string.
	t.Run("blank multipart field is no callback", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		_, w := rig.submitMultipart(t, map[string]string{
			"model": "video-model", "prompt": "a calico cat at a piano",
			"seconds": "8", "size": "1280x720", "callback_url": "",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("a blank callback_url must not refuse the submit, got %d; body = %s", w.Code, w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.CallbackURL != "" {
			t.Fatalf("a blank field must store no endpoint, got %q", task.CallbackURL)
		}
	})
	t.Run("absent field is no callback", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"a calico cat at a piano","seconds":8,"size":"1280x720"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body = %s", w.Code, w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.CallbackURL != "" {
			t.Fatalf("an absent field must store no endpoint, got %q", task.CallbackURL)
		}
	})
}

// TestCallbackE2E walks the whole chain against a loopback receiver: a
// submit carrying callback_url, a completion the caller's own poll
// observes, and the one signed POST landing at the receiver — its
// signature recomputable from the caller's own API key, its payload the
// job resource the poll answers with. A later poll of the finished job
// posts nothing more.
func TestCallbackE2E(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":8,"video_count":1}}`,
	}
	rig.upstream.media["/media/v.mp4"] = "mp4-bytes-here"

	// The receiver and the secret: the caller's key plaintext, stored
	// encrypted under a master key the notifier alone shares — the same
	// custody rule the production assembly wires.
	callerKey := "sk-yr-callback-e2e-caller-key"
	box := crypto.NewSecretBox(bytes.Repeat([]byte{0x33}, 32))
	enc, err := box.Encrypt(callerKey)
	if err != nil {
		t.Fatalf("encrypt caller key: %v", err)
	}
	if err := rig.db.Model(&APIKey{}).Where("id = ?", rig.key.ID).Update("encrypted_key", enc).Error; err != nil {
		t.Fatalf("store encrypted key: %v", err)
	}

	var mu sync.Mutex
	var posts []struct {
		id, ts, sig string
		body        []byte
	}
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := struct {
			id, ts, sig string
			body        []byte
		}{
			id: r.Header.Get("webhook-id"), ts: r.Header.Get("webhook-timestamp"), sig: r.Header.Get("webhook-signature"),
		}
		if b, rerr := io.ReadAll(r.Body); rerr == nil {
			p.body = b
		}
		posts = append(posts, p)
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	// The domain the rig's relay carries, with the production sink wired
	// and its deliveries inline so the poll that lands the completion
	// returns after the POST did.
	domain := rig.svc.videoTasks.(testVideoTasks).svc
	sink := videotask.NewCallbackNotifier(testVideoStoreFrom(rig.db), box, nil)
	restore := videotask.ReplaceCallbackDeliveryForTest(domain, sink)
	defer restore()

	_, w := rig.submit(t, fmt.Sprintf(`{"model":"video-model","prompt":"a calico cat at a piano","seconds":8,"size":"1280x720","callback_url":%q}`, receiver.URL+"/notify"))
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body = %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)

	var task VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
		t.Fatalf("task row missing: %v", err)
	}
	if task.CallbackURL != receiver.URL+"/notify" {
		t.Fatalf("the row must carry the endpoint the submit named, got %q", task.CallbackURL)
	}
	if len(posts) != 0 {
		t.Fatalf("a queued submit notifies nothing yet, got %d posts", len(posts))
	}

	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("poll 1 must show in_progress: %s", w.Body.String())
	}
	if len(posts) != 0 {
		t.Fatalf("a non-terminal landing notifies nothing, got %d posts", len(posts))
	}

	rig.agePoll(t, jobID)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("poll 2 must complete: %s", w.Body.String())
	}
	if len(posts) != 1 {
		t.Fatalf("the completion must fire exactly one notification, got %d", len(posts))
	}
	post := posts[0]
	if !strings.HasPrefix(post.id, "evt_") {
		t.Fatalf("webhook-id must carry the notification id prefix, got %q", post.id)
	}
	var ts int64
	if _, err := fmt.Sscanf(post.ts, "%d", &ts); err != nil {
		t.Fatalf("webhook-timestamp must be a plain unix second, got %q", post.ts)
	}
	if delta := time.Now().Unix() - ts; delta < -30 || delta > 30 {
		t.Fatalf("webhook-timestamp must be the send moment, got %d", ts)
	}
	mac := hmac.New(sha256.New, []byte(callerKey))
	fmt.Fprintf(mac, "%s.%d.", post.id, ts)
	mac.Write(post.body)
	if want := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil)); post.sig != want {
		t.Fatalf("the receiver must be able to verify the signature with the caller's own key, got %q want %q", post.sig, want)
	}
	var payload, pollAnswer videos.Resource
	if err := json.Unmarshal(post.body, &payload); err != nil {
		t.Fatalf("payload must be the job resource JSON: %v", err)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pollAnswer); err != nil {
		t.Fatalf("poll answer must be the job resource JSON: %v", err)
	}
	if payload.ID != jobID || payload.Status != videos.WireCompleted || payload.Model != "video-model" {
		t.Fatalf("payload must be the finished job in the wire vocabulary, got %+v", payload)
	}
	if payload.CompletedAt == nil || payload.ExpiresAt == nil {
		t.Fatalf("the finished payload must render the timestamps the poll renders, got %+v", payload)
	}
	if (payload.CompletedAt == nil) != (pollAnswer.CompletedAt == nil) ||
		(payload.ExpiresAt == nil) != (pollAnswer.ExpiresAt == nil) ||
		(payload.CompletedAt != nil && *payload.CompletedAt != *pollAnswer.CompletedAt) ||
		(payload.ExpiresAt != nil && *payload.ExpiresAt != *pollAnswer.ExpiresAt) ||
		payload.Status != pollAnswer.Status {
		t.Fatalf("the payload and the poll answer must read alike, payload=%+v poll=%+v", payload, pollAnswer)
	}

	// A repeat poll of the finished job is a no-op read: no second POST,
	// one notification per task, for good.
	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the finished job must poll as finished: %s", w.Body.String())
	}
	if len(posts) != 1 {
		t.Fatalf("a repeated observation must not re-notify, got %d posts", len(posts))
	}
}

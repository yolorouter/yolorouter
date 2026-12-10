package gateway

// The video vertical, end to end against a scripted wan upstream: submit
// through the gateway's own Handle, poll through the job resource route,
// download through the content proxy. The door, the task domain, and the
// dialect all have to hold hands here for any of these to pass.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/fact"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"
	ycrypto "github.com/yolorouter/yolorouter/pkg/crypto"
)

// wanUpstream is a scriptable DashScope task upstream: submits return a
// fresh task id, and each task id has a queue of poll answers it serves
// in order.
type wanUpstream struct {
	mu sync.Mutex
	// submits is the queue of submit outcomes; nil entries mean a plain
	// acceptance. Exhausted or nil → plain acceptance.
	submits []string // JSON error body to return instead, "" = accept
	// tasks maps task id → queue of poll response bodies (dashscope
	// route); arkTasks the same for the ark route; klingTasks for the
	// kling query route; minimaxTasks for the minimax query route.
	tasks        map[string][]string
	arkTasks     map[string][]string
	klingTasks   map[string][]string
	minimaxTasks map[string][]string
	// minimaxSubmits queues submit refusals for the minimax route: a
	// non-empty head is served as an error body with minimaxSubmitStatus;
	// "" accepts. minimaxSubmitStatus is 0 (fall back to 402) between
	// scripted refusals.
	minimaxSubmits      []string
	minimaxSubmitStatus int
	// minimaxQueryErrors maps task id → error body served on the query
	// route with status 400 (the vendor's window-exhausted answer).
	minimaxQueryErrors map[string]string
	// media serves /media/* verbatim with the given content type.
	media map[string]string
	// queriesFail turns every query route (the GET routes) into a 500
	// answer while set — the controllable failure the cancel race guard's
	// query-failure arm needs; unsetting it lets the next round speak.
	queriesFail bool
	// cancelScripts maps upstream task id → canned cancel answer, served
	// verbatim with its status. Unscripted ids take the dialect's plain
	// success shape.
	cancelScripts map[string]wanCancelScript
	// recorded requests
	lastSubmitBody  []byte
	lastSubmitPath  string
	lastAsyncHdr    string
	lastAuthHeader  string
	lastQueryPath   string
	lastCancelPath  string
	lastCancelMeth  string
	submitHits      int
	queryHits       int
	cancelHitsTotal int
}

// wanCancelScript is one canned cancel answer: the status code and the
// body to serve verbatim.
type wanCancelScript struct {
	status int
	body   string
}

func newWanUpstream() *wanUpstream {
	return &wanUpstream{tasks: map[string][]string{}, arkTasks: map[string][]string{}, klingTasks: map[string][]string{}, minimaxTasks: map[string][]string{}, minimaxQueryErrors: map[string]string{}, media: map[string]string{}, cancelScripts: map[string]wanCancelScript{}}
}

// serveCancelScript answers one cancel hit: the scripted entry when the
// task id carries one, the dialect's plain success shape otherwise.
func (u *wanUpstream) serveCancelScript(w http.ResponseWriter, id, okBody string) {
	if script, scripted := u.cancelScripts[id]; scripted {
		w.WriteHeader(script.status)
		_, _ = w.Write([]byte(script.body))
		return
	}
	_, _ = w.Write([]byte(okBody))
}

func (u *wanUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	// The controllable query failure sits ahead of every dialect route:
	// while set, each due poll reads a 500 and the poller treats it as
	// the transport failure it looks like — the task keeps its state and
	// nothing is accelerated.
	if u.queriesFail && r.Method == http.MethodGet {
		u.queryHits++
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"scripted outage"}`))
		return
	}
	switch {
	// The cancel routes stand ahead of the poll routes that share their
	// path prefixes: the verb and the /cancel suffix are what tell the
	// cancel arm from the query arm on the two trees that overlap.
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/tasks/") && strings.HasSuffix(r.URL.Path, "/cancel"):
		u.cancelHitsTotal++
		u.lastCancelPath = r.URL.Path
		u.lastCancelMeth = r.Method
		u.lastAuthHeader = r.Header.Get("Authorization")
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/"), "/cancel")
		u.serveCancelScript(w, id, `{"request_id":"r-cancel"}`)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/"):
		u.cancelHitsTotal++
		u.lastCancelPath = r.URL.Path
		u.lastCancelMeth = r.Method
		u.lastAuthHeader = r.Header.Get("Authorization")
		id := strings.TrimPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/")
		u.serveCancelScript(w, id, `{}`)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v2/video_generation/"):
		u.cancelHitsTotal++
		u.lastCancelPath = r.URL.Path
		u.lastCancelMeth = r.Method
		u.lastAuthHeader = r.Header.Get("Authorization")
		id := strings.TrimPrefix(r.URL.Path, "/v2/video_generation/")
		u.serveCancelScript(w, id, `{"task_id":"`+id+`","action":"cancelled","status":"cancelled"}`)
	case r.URL.Path == "/api/v1/services/aigc/video-generation/video-synthesis":
		u.submitHits++
		u.lastSubmitPath = r.URL.Path
		u.lastAsyncHdr = r.Header.Get("X-DashScope-Async")
		u.lastAuthHeader = r.Header.Get("Authorization")
		buf := &bytes.Buffer{}
		_, _ = buf.ReadFrom(r.Body)
		u.lastSubmitBody = buf.Bytes()
		if len(u.submits) > 0 {
			errBody := u.submits[0]
			u.submits = u.submits[1:]
			if errBody != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(errBody))
				return
			}
		}
		id := fmt.Sprintf("up-task-%d", u.submitHits)
		_, _ = w.Write([]byte(`{"output":{"task_id":"` + id + `","task_status":"PENDING"},"request_id":"r-1"}`))
	case r.URL.Path == "/api/v3/contents/generations/tasks":
		u.submitHits++
		u.lastSubmitPath = r.URL.Path
		u.lastAsyncHdr = r.Header.Get("X-DashScope-Async")
		u.lastAuthHeader = r.Header.Get("Authorization")
		buf := &bytes.Buffer{}
		_, _ = buf.ReadFrom(r.Body)
		u.lastSubmitBody = buf.Bytes()
		// The same scripted-refusal queue the dashscope route serves: a
		// non-empty head is an error body with a 400 status, "" accepts.
		// An ark-only rig never fills it, so the plain acceptance below
		// is what every earlier ark test took.
		if len(u.submits) > 0 {
			errBody := u.submits[0]
			u.submits = u.submits[1:]
			if errBody != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(errBody))
				return
			}
		}
		id := fmt.Sprintf("ark-task-%d", u.submitHits)
		_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
	case strings.HasPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/"):
		u.queryHits++
		u.lastQueryPath = r.URL.Path
		id := strings.TrimPrefix(r.URL.Path, "/api/v3/contents/generations/tasks/")
		queue := u.arkTasks[id]
		if len(queue) == 0 {
			_, _ = w.Write([]byte(`{"id":"` + id + `","status":"running"}`))
			return
		}
		body := queue[0]
		u.arkTasks[id] = queue[1:]
		_, _ = w.Write([]byte(body))
	case strings.HasPrefix(r.URL.Path, "/api/v1/tasks/"):
		u.queryHits++
		u.lastQueryPath = r.URL.Path
		id := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/")
		queue := u.tasks[id]
		if len(queue) == 0 {
			_, _ = w.Write([]byte(`{"output":{"task_status":"UNKNOWN"}}`))
			return
		}
		body := queue[0]
		u.tasks[id] = queue[1:]
		_, _ = w.Write([]byte(body))
	case strings.HasPrefix(r.URL.Path, "/text-to-video/") || strings.HasPrefix(r.URL.Path, "/image-to-video/"):
		u.submitHits++
		u.lastSubmitPath = r.URL.Path
		u.lastAsyncHdr = r.Header.Get("X-DashScope-Async")
		u.lastAuthHeader = r.Header.Get("Authorization")
		buf := &bytes.Buffer{}
		_, _ = buf.ReadFrom(r.Body)
		u.lastSubmitBody = buf.Bytes()
		id := fmt.Sprintf("kling-task-%d", u.submitHits)
		_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"id":"` + id + `","status":"submitted"}}`))
	case r.URL.Path == "/tasks":
		u.queryHits++
		// The kling query carries its id as a query parameter; the full
		// request URI is what an assertion on that spelling needs.
		u.lastQueryPath = r.URL.RequestURI()
		u.lastAuthHeader = r.Header.Get("Authorization")
		id := r.URL.Query().Get("task_ids")
		queue := u.klingTasks[id]
		if len(queue) == 0 {
			_, _ = w.Write([]byte(`{"code":0,"data":[{"id":"` + id + `","status":"processing"}]}`))
			return
		}
		u.klingTasks[id] = queue[1:]
		_, _ = w.Write([]byte(queue[0]))
	case r.URL.Path == "/v2/video_generation":
		u.submitHits++
		u.lastSubmitPath = r.URL.Path
		u.lastAuthHeader = r.Header.Get("Authorization")
		buf := &bytes.Buffer{}
		_, _ = buf.ReadFrom(r.Body)
		u.lastSubmitBody = buf.Bytes()
		if len(u.minimaxSubmits) > 0 {
			errBody := u.minimaxSubmits[0]
			u.minimaxSubmits = u.minimaxSubmits[1:]
			if errBody != "" {
				// This vendor carries refusals as real statuses, so the
				// scripted refusal needs its own status, not the 400 the
				// dashscope queue hardcodes.
				status := u.minimaxSubmitStatus
				if status == 0 {
					status = http.StatusPaymentRequired
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(errBody))
				return
			}
		}
		id := fmt.Sprintf("mm-task-%d", u.submitHits)
		_, _ = w.Write([]byte(`{"task_id":"` + id + `"}`))
	case strings.HasPrefix(r.URL.Path, "/v2/query/video_generation/"):
		u.queryHits++
		u.lastQueryPath = r.URL.Path
		u.lastAuthHeader = r.Header.Get("Authorization")
		id := strings.TrimPrefix(r.URL.Path, "/v2/query/video_generation/")
		if errBody, scripted := u.minimaxQueryErrors[id]; scripted {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(errBody))
			return
		}
		queue := u.minimaxTasks[id]
		if len(queue) == 0 {
			_, _ = w.Write([]byte(`{"task":{"id":"` + id + `","status":"running"}}`))
			return
		}
		u.minimaxTasks[id] = queue[1:]
		_, _ = w.Write([]byte(queue[0]))
	case strings.HasPrefix(r.URL.Path, "/media/"):
		body, ok := u.media[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write([]byte(body))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// videoRig is the video vertical's fixture.
type videoRig struct {
	svc      *Service
	db       *gorm.DB
	key      *APIKey
	upstream *wanUpstream
	server   *httptest.Server
	modelID  uint
	// candidateSeq names the extra provider rows addVideoCandidate seeds,
	// so a two-mapping fixture never collides on the provider's name.
	candidateSeq int
}

func newVideoRig(t *testing.T, providerModel string) *videoRig {
	t.Helper()
	rig := &videoRig{upstream: newWanUpstream()}
	rig.server = httptest.NewServer(rig.upstream)
	t.Cleanup(rig.server.Close)

	// The DashScope gate matches by hostname; a local test server never
	// carries the real one, so the gate is overridden to this rig's base —
	// the same override the images vertical uses.
	prev := isDashScopeBase
	isDashScopeBase = func(baseURL string) bool { return baseURL == rig.server.URL }
	t.Cleanup(func() { isDashScopeBase = prev })

	rig.db = testutil.NewSQLiteDB(t)
	rig.svc = newSvc(t, rig.db)
	p := createProvider(t, rig.db, "video-provider", rig.server.URL)
	createProviderKey(t, rig.db, rig.svc.secrets, p.ID, "sk-video-up", "video-key", 1, true)
	m := createModelAndCandidate(t, rig.db, p, "video-model", providerModel, false, false, 1)
	// The billing gate skips a mapping that bills any other quantity, so a
	// video rig's candidate is born per-second priced; priceVideo adds the
	// tier table on top when a test needs real prices.
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", m.ID).
		Update("billing_mode", BillingModeVideo).Error; err != nil {
		t.Fatalf("seed video billing: %v", err)
	}
	setOutputModalities(t, rig.db, m.ID, `["video"]`)
	rig.modelID = m.ID
	rig.key = createAPIKey(t, rig.db, APIKeyStatusActive, []uint{m.ID})
	return rig
}

// newVideoArkRig is the rig on the ark dialect: same fake upstream, the
// ark gate flipped on and the dashscope gate off, so Supports and the
// poller both take the ark branch.
func newVideoArkRig(t *testing.T, providerModel string) *videoRig {
	rig := newVideoRig(t, providerModel)
	prevArk := isArkBase
	isArkBase = func(baseURL string) bool { return baseURL == rig.server.URL }
	prevDS := isDashScopeBase
	isDashScopeBase = func(string) bool { return false }
	t.Cleanup(func() {
		isArkBase = prevArk
		isDashScopeBase = prevDS
	})
	return rig
}

// newVideoKlingRig is the rig on the kling dialect: same fake upstream,
// the kling gate flipped on and the other two off.
func newVideoKlingRig(t *testing.T, providerModel string) *videoRig {
	rig := newVideoRig(t, providerModel)
	prevKling := isKlingBase
	isKlingBase = func(baseURL string) bool { return baseURL == rig.server.URL }
	prevDS := isDashScopeBase
	isDashScopeBase = func(string) bool { return false }
	t.Cleanup(func() {
		isKlingBase = prevKling
		isDashScopeBase = prevDS
	})
	return rig
}

// newVideoMiniMaxRig is the rig on the minimax dialect: same fake upstream,
// the minimax gate flipped on and the dashscope gate off.
func newVideoMiniMaxRig(t *testing.T, providerModel string) *videoRig {
	rig := newVideoRig(t, providerModel)
	prevMM := isMiniMaxBase
	isMiniMaxBase = func(baseURL string) bool { return baseURL == rig.server.URL }
	prevDS := isDashScopeBase
	isDashScopeBase = func(string) bool { return false }
	t.Cleanup(func() {
		isMiniMaxBase = prevMM
		isDashScopeBase = prevDS
	})
	return rig
}

func (r *videoRig) submit(t *testing.T, body string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	c, w := newCtxPath("/v1/videos", []byte(body))
	c.Set("request_id", "req-video-e2e")
	c.Set(BodiesDirContextKey, t.TempDir())
	r.svc.Handle(c, r.key)
	return c, w
}

// poll drives the job resource route the way the router would, for the
// rig's caller key or a foreign one.
func (r *videoRig) poll(t *testing.T, key *APIKey, jobID string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+jobID, nil)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	c.Set(gatewayAPIKeyKey, key)
	c.Set("request_id", "req-video-poll")
	GetVideoResource(r.svc)(c)
	return w
}

func (r *videoRig) content(t *testing.T, jobID string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+jobID+"/content", nil)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	c.Set(gatewayAPIKeyKey, r.key)
	c.Set("request_id", "req-video-content")
	GetVideoContent(r.svc)(c)
	return w
}

// cancel drives the cancel route the way the router would, for the rig's
// caller key or a foreign one.
func (r *videoRig) cancel(t *testing.T, key *APIKey, jobID string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos/"+jobID+"/cancel", nil)
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	c.Set(gatewayAPIKeyKey, key)
	c.Set("request_id", "req-video-cancel")
	CancelVideoResource(r.svc)(c)
	return w
}

// agePoll pulls the poll throttle back so a second observation can happen
// in the same test without sleeping the interval.
func (r *videoRig) agePoll(t *testing.T, jobID string) {
	t.Helper()
	// Read-then-write through gorm rather than raw SQL: the claim's
	// compare-and-set matches the stored stamp by value, and a raw
	// datetime() string would not round-trip to the same bytes gorm binds.
	var task VideoTask
	if err := r.db.Where("id = ?", jobID).First(&task).Error; err != nil {
		t.Fatalf("load task: %v", err)
	}
	if task.LastPolledAt == nil {
		t.Fatal("fixture bug: aging a task that was never polled")
	}
	aged := task.LastPolledAt.Add(-10 * time.Second)
	if err := r.db.Model(&VideoTask{}).Where("id = ?", jobID).Update("last_polled_at", aged).Error; err != nil {
		t.Fatalf("age poll stamp: %v", err)
	}
}

func jobIDOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var doc struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || doc.ID == "" {
		t.Fatalf("no job id in submit answer: %d %s", w.Code, w.Body.String())
	}
	return doc.ID
}

func TestVideoSubmitAndPollEndToEnd(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":8,"video_count":1}}`,
	}
	rig.upstream.media["/media/v.mp4"] = "mp4-bytes-here"

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a calico cat at a piano","seconds":8,"size":"1024x1792"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var created struct {
		ID        string `json:"id"`
		Object    string `json:"object"`
		Status    string `json:"status"`
		Size      string `json:"size"`
		Seconds   string `json:"seconds"`
		CreatedAt int64  `json:"created_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("submit answer is not a job resource: %v", err)
	}
	if created.Object != "video" || created.Status != "queued" || created.Size != "1024x1792" || created.Seconds != "8" {
		t.Fatalf("submit answer shape wrong: %s", w.Body.String())
	}
	jobID := created.ID
	if !strings.HasPrefix(jobID, "vid_") {
		t.Fatalf("job id must be gateway-minted, got %q", jobID)
	}
	// The row was minted moments before this read, so its second sits
	// within a minute of now either way; the window only has to catch a
	// placeholder or a stale stamp.
	if age := time.Since(time.Unix(created.CreatedAt, 0)); age < -time.Minute || age > 5*time.Minute {
		t.Fatalf("submit answer must carry the job's own creation second, got age %v", age)
	}

	// The submit reached the upstream in the native dialect: the async
	// header, the bearer, and the mapped axes.
	if rig.upstream.lastAsyncHdr != "enable" {
		t.Fatalf("submit must carry X-DashScope-Async: enable, got %q", rig.upstream.lastAsyncHdr)
	}
	if !strings.HasPrefix(rig.upstream.lastAuthHeader, "Bearer ") {
		t.Fatalf("submit must carry bearer auth, got %q", rig.upstream.lastAuthHeader)
	}
	var sent map[string]any
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body is not JSON: %v", err)
	}
	if sent["model"] != "wan2.7-t2v" {
		t.Fatalf("submit model = %v, want the candidate's provider name", sent["model"])
	}
	params := sent["parameters"].(map[string]any)
	if params["resolution"] != "1080P" || params["ratio"] != "9:16" || params["duration"] != float64(8) {
		t.Fatalf("size/seconds mapping wrong: %v", params)
	}
	input := sent["input"].(map[string]any)
	if input["prompt"] != "a calico cat at a piano" {
		t.Fatalf("wan2.7 family carries the flat input.prompt, got %v", input)
	}
	if _, ok := input["media"]; ok {
		t.Fatalf("a text-only submit carries no media array, got %v", input)
	}

	// The task row exists in pending with the sanitized snapshot.
	var task VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
		t.Fatalf("task row missing: %v", err)
	}
	if task.Status != VideoTaskPending || task.ProviderTaskID != "up-task-1" || task.APIKeyID != rig.key.ID {
		t.Fatalf("task row wrong: %+v", task)
	}
	if !strings.Contains(task.RequestSnapshot, "calico cat") {
		t.Fatalf("snapshot must keep the prompt: %q", task.RequestSnapshot)
	}

	// Poll 1: in_progress. Poll 2 (throttle aged): completed.
	w = rig.poll(t, rig.key, jobID)
	if w.Code != http.StatusOK {
		t.Fatalf("poll 1 status = %d, body %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("poll 1 must show in_progress: %s", w.Body.String())
	}
	rig.agePoll(t, jobID)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"completed"`) || !strings.Contains(w.Body.String(), `"completed_at"`) {
		t.Fatalf("poll 2 must show completed with a timestamp: %s", w.Body.String())
	}
	var completedDoc struct {
		CompletedAt *int64 `json:"completed_at"`
		ExpiresAt   *int64 `json:"expires_at"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &completedDoc); err != nil || completedDoc.CompletedAt == nil || completedDoc.ExpiresAt == nil {
		t.Fatalf("a completed job must carry both timestamps: %s", w.Body.String())
	}
	// The wire's expires_at is the upstream result URL's own 24h window.
	if *completedDoc.ExpiresAt-*completedDoc.CompletedAt != 24*3600 {
		t.Fatalf("expires_at must be completed_at + 24h, got %d..%d", *completedDoc.CompletedAt, *completedDoc.ExpiresAt)
	}
	if rig.upstream.queryHits != 2 {
		t.Fatalf("two due polls must mean two upstream queries, got %d", rig.upstream.queryHits)
	}

	// Content: the upstream's bytes, proxied.
	w = rig.content(t, jobID)
	if w.Code != http.StatusOK || w.Body.String() != "mp4-bytes-here" {
		t.Fatalf("content proxy wrong: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Content-Type"), "video/mp4") {
		t.Fatalf("content type must be forwarded, got %q", w.Header().Get("Content-Type"))
	}

	// The submit left exactly one request log row — the polls and the
	// content download are task-domain reads, not relay requests.
	var logCount int64
	rig.db.Model(&model.RequestLog{}).Where("model_name = ?", "video-model").Count(&logCount)
	if logCount != 1 {
		t.Fatalf("a submit and its polls must leave one request log row, got %d", logCount)
	}
}

func TestVideoContentWithDeadUpstreamURLIsNotFound(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	// The result URL points at a path this upstream does not serve: the
	// caller's download is a miss, not a hang or a gateway error.
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/gone.mp4"},"usage":{"duration":4}}`,
	}
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
	jobID := jobIDOf(t, w)
	rig.poll(t, rig.key, jobID)
	if w := rig.content(t, jobID); w.Code != http.StatusNotFound {
		t.Fatalf("a dead upstream result URL must 404, got %d", w.Code)
	}
}

func TestVideoLegacyFamilySubmitsFlatForm(t *testing.T) {
	rig := newVideoRig(t, "wan2.6-t2v")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"legacy shape","size":"1280x720"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	var sent map[string]any
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body: %v", err)
	}
	input := sent["input"].(map[string]any)
	if _, ok := input["img_url"]; ok {
		t.Fatalf("a text-only submit must not carry img_url: %v", input)
	}
	if input["prompt"] != "legacy shape" {
		t.Fatalf("legacy family carries the flat prompt field, got %v", input)
	}
	params := sent["parameters"].(map[string]any)
	if params["resolution"] != "720P" || params["ratio"] != "16:9" || params["duration"] != float64(4) {
		t.Fatalf("default size/seconds mapping wrong: %v", params)
	}
}

func TestVideoReferenceImageReachesUpstream(t *testing.T) {
	rig := newVideoRig(t, "wan2.6-i2v")
	pixels := "QUJDREVG" + strings.Repeat("h6tF", 300)
	body := `{"model":"video-model","prompt":"animate this","input_reference":{"image_url":"data:image/png;base64,` + pixels + `"}}`
	_, w := rig.submit(t, body)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	if !strings.Contains(string(rig.upstream.lastSubmitBody), pixels) {
		t.Fatalf("the reference image must reach the upstream")
	}
	// And neither audit surface keeps the pixels: the task's request
	// snapshot, and the upstream request body the log policy stores —
	// the re-encoded native spelling is where a caller-side-only
	// redactor would let them back in.
	jobID := jobIDOf(t, w)
	var task VideoTask
	_ = rig.db.Where("id = ?", jobID).First(&task).Error
	if strings.Contains(task.RequestSnapshot, pixels) {
		t.Fatalf("the snapshot must redact reference pixels")
	}
	var logBody model.RequestLogBody
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&logBody).Error; err != nil {
		t.Fatalf("the submit's log body row must exist: %v", err)
	}
	if strings.Contains(logBody.UpstreamRequestBody, pixels) {
		t.Fatalf("the stored upstream request must redact reference pixels: %.160s", logBody.UpstreamRequestBody)
	}
}

func TestVideoFailurePathsRenderThroughErrorChannel(t *testing.T) {
	cases := []struct {
		name string
		// upstream poll answer after a successful submit
		poll       string
		wantStatus string
		wantCode   string
	}{
		{
			name:       "failed carries the upstream's error",
			poll:       `{"output":{"task_status":"FAILED","code":"InvalidParameter","message":"prompt too short"},"usage":{}}`,
			wantStatus: "failed", wantCode: "InvalidParameter",
		},
		{
			name:       "cancelled maps to failed with the gateway's code",
			poll:       `{"output":{"task_status":"CANCELED"},"usage":{}}`,
			wantStatus: "failed", wantCode: "task_cancelled",
		},
		{
			name:       "unknown maps to expired, rendered as failed",
			poll:       `{"output":{"task_status":"UNKNOWN"},"usage":{}}`,
			wantStatus: "failed", wantCode: "task_expired",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoRig(t, "wan2.7-t2v")
			rig.upstream.tasks["up-task-1"] = []string{tc.poll}
			_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
			}
			jobID := jobIDOf(t, w)
			w = rig.poll(t, rig.key, jobID)
			var res struct {
				Status string `json:"status"`
				Error  *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatalf("poll answer: %v (%s)", err, w.Body.String())
			}
			if res.Status != tc.wantStatus || res.Error == nil || res.Error.Code != tc.wantCode {
				t.Fatalf("rendering wrong: %s", w.Body.String())
			}
		})
	}
}

func TestVideoOwnershipIsANotFound(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
	jobID := jobIDOf(t, w)
	now := time.Now().UTC()
	foreign := &APIKey{KeyHash: ycrypto.HashToken("sk-yr-video-foreign"), KeyPrefix: "sk-yr-video-foreign", Status: APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := rig.db.Create(foreign).Error; err != nil {
		t.Fatalf("seed foreign key: %v", err)
	}
	w = rig.poll(t, foreign, jobID)
	if w.Code != http.StatusNotFound {
		t.Fatalf("a foreign key must read 404, got %d %s", w.Code, w.Body.String())
	}
}

func TestVideoContentBeforeCompletionIsNotFound(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
	jobID := jobIDOf(t, w)
	if w := rig.content(t, jobID); w.Code != http.StatusNotFound {
		t.Fatalf("content on a pending job must 404, got %d", w.Code)
	}
}

func TestVideoSubmitFailoverToSecondCandidate(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	// A second provider whose submits fail; the candidate ordering puts it
	// first, so the gateway must fail over to the healthy one. The rig's
	// dialect detector matches only the healthy base, so this test widens
	// it to the broken one too — otherwise the broken candidate would be
	// skipped at the dialect gate and the failover would never be exercised.
	var brokenHits atomic.Int32
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		brokenHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"code":"InternalError","message":"broken"}`))
	}))
	t.Cleanup(broken.Close)
	prevDS := isDashScopeBase
	isDashScopeBase = func(baseURL string) bool { return baseURL == rig.server.URL || baseURL == broken.URL }
	t.Cleanup(func() { isDashScopeBase = prevDS })
	brokenProvider := createProvider(t, rig.db, "video-broken", broken.URL)
	createProviderKey(t, rig.db, rig.svc.secrets, brokenProvider.ID, "sk-video-broken", "broken-key", 1, true)
	var healthy Provider
	if err := rig.db.Where("name = ?", "video-provider").First(&healthy).Error; err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).Update("sort_order", 2).Error; err != nil {
		t.Fatalf("fixture: %v", err)
	}
	now := time.Now().UTC()
	brokenCand := &ModelCandidate{
		ModelID: rig.modelID, ProviderID: brokenProvider.ID, ProviderModelName: "wan2.7-t2v",
		InputPrice: 1, OutputPrice: 2, MaxOutput: 4096,
		// Per-second billing like the rig's own candidate: the billing gate
		// skips anything else before the dial, which would turn this test
		// into a local refusal instead of the failover it exists to pin.
		BillingMode:      BillingModeVideo,
		ManagementStatus: ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := rig.db.Create(brokenCand).Error; err != nil {
		t.Fatalf("seed broken candidate: %v", err)
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"failover me"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit must fail over to the healthy candidate, got %d %s", w.Code, w.Body.String())
	}
	if brokenHits.Load() != 1 {
		t.Fatalf("the broken upstream must have been dialled exactly once, hits=%d", brokenHits.Load())
	}
	if rig.upstream.submitHits != 1 {
		t.Fatalf("the healthy upstream must have received the submit, hits=%d", rig.upstream.submitHits)
	}
}

func TestVideoBusinessRefusalIsAnsweredNotFailedOver(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	// A 400 from the upstream is classified by the kernel; what must NOT
	// happen is a success. The kernel's aggregation answers the caller.
	rig.upstream.submits = []string{`{"code":"InvalidApiKey","message":"bad key"}`}
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
	if w.Code == http.StatusOK {
		t.Fatalf("a refused submit must not answer 200, body %s", w.Body.String())
	}
	var taskCount int64
	rig.db.Model(&VideoTask{}).Count(&taskCount)
	if taskCount != 0 {
		t.Fatalf("a refused submit must leave no task row, got %d", taskCount)
	}
}

// priceVideo gives the rig's candidate a one-tier price table covering
// every resolution, and optionally caps the caller key's budget. The
// candidate's billing mode itself is the rig's seed; this only prices it.
func (r *videoRig) priceVideo(t *testing.T, sellPrice float64, limitMicros *int64) {
	t.Helper()
	tiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
		{Resolution: "", PurchasePrice: 0, SellPrice: sellPrice},
	}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	if err := r.db.Model(&ModelCandidate{}).Where("model_id = ?", r.modelID).
		Update("video_pricing_tiers", tiers).Error; err != nil {
		t.Fatalf("price candidate: %v", err)
	}
	if limitMicros != nil {
		if err := r.db.Model(&APIKey{}).Where("id = ?", r.key.ID).
			Update("budget_limit_micros", *limitMicros).Error; err != nil {
			t.Fatalf("limit key: %v", err)
		}
	}
}

func (r *videoRig) keySpent(t *testing.T) int64 {
	t.Helper()
	var key APIKey
	if err := r.db.Where("id = ?", r.key.ID).First(&key).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	return key.BudgetSpentMicros
}

func TestVideoPricedSubmitSettlesExactlyOnce(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":8}}`,
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"priced","seconds":8}`)
	if w.Code != http.StatusOK {
		t.Fatalf("priced submit must pass, got %d %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	var task VideoTask
	_ = rig.db.Where("id = ?", jobID).First(&task).Error
	if task.EstimatedMicros != 4_000_000 {
		t.Fatalf("the submit-time bound must land on the row, got %d", task.EstimatedMicros)
	}

	rig.poll(t, rig.key, jobID) // RUNNING
	rig.agePoll(t, jobID)
	rig.poll(t, rig.key, jobID) // SUCCEEDED → settle
	if spent := rig.keySpent(t); spent != 4_000_000 {
		t.Fatalf("completion must charge observed seconds once, spent=%d", spent)
	}
	rig.agePoll(t, jobID)
	rig.poll(t, rig.key, jobID) // completed re-read settles nothing further
	if spent := rig.keySpent(t); spent != 4_000_000 {
		t.Fatalf("re-reading a settled task must not recharge, spent=%d", spent)
	}
}

func TestVideoPricingOverflowAnswers400(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 1e13, nil) // the unit alone cannot be held: no seconds fix it

	_, w := rig.submit(t, `{"model":"video-model","prompt":"unrepresentable","seconds":8}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("an unrepresentable price must answer 400, got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "video pricing overflow") ||
		!strings.Contains(w.Body.String(), "beyond the largest amount the money column can hold") {
		t.Fatalf("the body must say the price is beyond the representable range: %s", w.Body.String())
	}
	var doc struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("parse body: %v (%s)", err, w.Body.String())
	}
	if doc.Error.Type != errTypeInvalidRequest {
		t.Fatalf("the body must name the request-shaped error type, got %q", doc.Error.Type)
	}
	var log model.RequestLog
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&log).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	if log.FailReason == nil || *log.FailReason != "video_pricing_overflow" {
		t.Fatalf("the log must carry the pricing-overflow fail reason, got %v", log.FailReason)
	}
	if rig.upstream.submitHits != 0 {
		t.Fatalf("the overflow refusal must reach no upstream, got %d submits", rig.upstream.submitHits)
	}
	var taskCount int64
	rig.db.Model(&VideoTask{}).Count(&taskCount)
	if taskCount != 0 {
		t.Fatalf("a refused submit must leave no task row, got %d", taskCount)
	}
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("nothing was charged, spent=%d", spent)
	}
}

// The walk's overflow gate: the mapping whose price cannot be held is
// skipped before the upstream sees anything, and the request lands on the
// healthy alternative — the overflow candidate never reaches its
// upstream, and the served body names the alternative's own model.
func TestVideoPricingOverflowCandidateSkippedToHealthyAlternative(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 1e13, nil) // the primary's unit alone cannot be held
	altID := rig.addVideoCandidate(t, "wan2.7-t2v-alt", BillingModeVideo, 2)
	altTiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
		{Resolution: "", PurchasePrice: 0.2, SellPrice: 0.5},
	}})
	if err != nil {
		t.Fatalf("marshal alt tiers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("id = ?", altID).
		Update("video_pricing_tiers", altTiers).Error; err != nil {
		t.Fatalf("price alternative: %v", err)
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"skipped to health","seconds":8}`)
	if w.Code != http.StatusOK {
		t.Fatalf("the walk must land on the healthy alternative, got %d %s", w.Code, w.Body.String())
	}
	// One upstream submit, and its body names the alternative's model —
	// the overflowing primary never reached its upstream.
	if rig.upstream.submitHits != 1 {
		t.Fatalf("exactly the healthy candidate submits, got %d", rig.upstream.submitHits)
	}
	if body := string(rig.upstream.lastSubmitBody); strings.Contains(body, `"model":"wan2.7-t2v"`) ||
		!strings.Contains(body, `"model":"wan2.7-t2v-alt"`) {
		t.Fatalf("the submit must carry the alternative's model, got %s", body)
	}
	var task VideoTask
	if err := rig.db.Where("provider_model_name = ?", "wan2.7-t2v-alt").First(&task).Error; err != nil {
		t.Fatalf("the served row must hang off the alternative: %v", err)
	}
	if task.PricingSnapshot == "" || !strings.Contains(task.PricingSnapshot, `"unit_price":0.5`) {
		t.Fatalf("the served row prices at the alternative's own tier, got %q", task.PricingSnapshot)
	}
}

// Every priced candidate the walk could submit overflows and none is
// unpriced: the door's precheck calls it certain and answers 400 before
// any upstream is touched — zero submits, the fail reason on the log.
func TestVideoAllOverflowCandidatesAnswer400AtDoor(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 1e13, nil) // the primary overflows
	altID := rig.addVideoCandidate(t, "wan2.7-t2v-alt", BillingModeVideo, 2)
	altTiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
		{Resolution: "", PurchasePrice: 2e13, SellPrice: 3e13},
	}})
	if err != nil {
		t.Fatalf("marshal alt tiers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("id = ?", altID).
		Update("video_pricing_tiers", altTiers).Error; err != nil {
		t.Fatalf("price alternative: %v", err)
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"all overflow","seconds":8}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("the certain overflow must answer 400 at the door, got %d %s", w.Code, w.Body.String())
	}
	var doc struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("parse body: %v (%s)", err, w.Body.String())
	}
	if doc.Error.Type != errTypeInvalidRequest {
		t.Fatalf("the body must name the request-shaped error type, got %q", doc.Error.Type)
	}
	var log model.RequestLog
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&log).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	if log.FailReason == nil || *log.FailReason != "video_pricing_overflow" {
		t.Fatalf("the log must carry the pricing-overflow fail reason, got %v", log.FailReason)
	}
	if rig.upstream.submitHits != 0 {
		t.Fatalf("the certain overflow must reach no upstream, got %d submits", rig.upstream.submitHits)
	}
	var taskCount int64
	rig.db.Model(&VideoTask{}).Count(&taskCount)
	if taskCount != 0 {
		t.Fatalf("a refused submit must leave no task row, got %d", taskCount)
	}
}

func TestVideoBudgetExceededAnswers429(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	limit := int64(1_000_000)
	rig.priceVideo(t, 0.5, &limit) // an 8s ask is 4,000,000: over the ceiling

	_, w := rig.submit(t, `{"model":"video-model","prompt":"too rich","seconds":8}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("an over-budget submit must answer 429, got %d %s", w.Code, w.Body.String())
	}
	var taskCount int64
	rig.db.Model(&VideoTask{}).Count(&taskCount)
	if taskCount != 0 {
		t.Fatalf("a refused submit must leave no task row, got %d", taskCount)
	}
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("nothing was charged, spent=%d", spent)
	}
}

// TestVideoPrecheckSkipsUnroutableCandidates: the door's budget precheck
// counts only the candidates routing could submit. Two mappings of one
// model — the flash row priced at 720P only, the full 2.5 row at 1080P —
// and a 1080P ask: the flash row cannot make the tier, so the precheck
// prices the 2.5 row alone, and its token bound breaks a 10-yuan ceiling
// at the door. Counting the flash row too — as its unpriced status at
// this tier invites — would keep the door silent and leave the refusal
// to the exact gate, one upstream render too late.
func TestVideoPrecheckSkipsUnroutableCandidates(t *testing.T) {
	rig := newVideoArkRig(t, "doubao-seedance-2-5-flash-260128")
	rig.addVideoCandidate(t, "doubao-seedance-2-5-260128", BillingModeVideoToken, 2)
	// The precheck finds each candidate's capability table through the
	// vendor host its provider names, so both mappings point at Ark's real
	// host spelling. Nothing ever dials it — the precheck refuses first —
	// and a precheck that failed to refuse would fall through every
	// dialect gate here (the rig's fake upstream answers no other host)
	// rather than render anything.
	arkBase := "https://ark.cn-beijing.volces.com/api/v3"
	if err := rig.db.Model(&Provider{}).Where("id > 0").Update("base_url", arkBase).Error; err != nil {
		t.Fatalf("repoint providers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
		Update("billing_mode", BillingModeVideoToken).Error; err != nil {
		t.Fatalf("set token billing: %v", err)
	}
	tier := func(resolution string, price float64) string {
		raw, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
			{Resolution: resolution, PurchasePrice: 0, SellPrice: price},
		}})
		if err != nil {
			t.Fatalf("marshal tiers: %v", err)
		}
		return raw
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ? AND provider_model_name = ?",
		rig.modelID, "doubao-seedance-2-5-flash-260128").Update("video_pricing_tiers", tier("720P", 46)).Error; err != nil {
		t.Fatalf("price the flash row: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ? AND provider_model_name = ?",
		rig.modelID, "doubao-seedance-2-5-260128").Update("video_pricing_tiers", tier("1080P", 77)).Error; err != nil {
		t.Fatalf("price the full row: %v", err)
	}
	limit := int64(10_000_000)
	if err := rig.db.Model(&APIKey{}).Where("id = ?", rig.key.ID).
		Update("budget_limit_micros", limit).Error; err != nil {
		t.Fatalf("limit key: %v", err)
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":5,"size":"1920x1080"}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("the surviving mapping's bound must refuse the submit at the door, got %d %s", w.Code, w.Body.String())
	}
	// The refusal carries the arithmetic of the only candidate that could
	// route: floor(2206 x 946 x 5 x 24 / 1024) tokens at 77 yuan, margined
	// a tenth — about 20.7 yuan against the 10-yuan ceiling. The ceiling
	// opens the message, and the bound figures as this submit's own ask,
	// ahead of the request-id suffix the door appends.
	var doc struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("refusal body is not an error document: %v (%s)", err, w.Body.String())
	}
	if !strings.HasPrefix(doc.Error.Message, "video budget exceeded: limit 10000000") {
		t.Fatalf("the refusal must open with the ceiling, got %q", doc.Error.Message)
	}
	if bound := fmt.Sprintf("this task %d", 20_713_809); !strings.Contains(doc.Error.Message, bound) {
		t.Fatalf("the refusal must name the token bound as this submit's own ask, got %q", doc.Error.Message)
	}
	if doc.Error.Type != "insufficient_quota" {
		t.Fatalf("the refusal must be quota-shaped, got %q", doc.Error.Type)
	}
	if rig.upstream.submitHits != 0 {
		t.Fatalf("a door refusal must submit nothing upstream, hits=%d", rig.upstream.submitHits)
	}
	var taskCount int64
	rig.db.Model(&VideoTask{}).Count(&taskCount)
	if taskCount != 0 {
		t.Fatalf("a refused submit must leave no task row, got %d", taskCount)
	}
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("nothing was charged, spent=%d", spent)
	}
}

func TestArkVideoSubmitAndPollEndToEnd(t *testing.T) {
	rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.arkTasks["ark-task-1"] = []string{
		`{"id":"ark-task-1","status":"running"}`,
		`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":8}`,
	}
	rig.upstream.media["/media/v.mp4"] = "ark-mp4-bytes"

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a lantern festival at night","seconds":8,"size":"1280x720"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("ark submit status = %d, body %s", w.Code, w.Body.String())
	}
	// The submit reached the upstream in the ark shape: content[] items,
	// lowercase resolution, the stated ratio of a text-only ask, and no
	// async header — ark's task endpoint is task-only already.
	var sent struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Resolution string `json:"resolution"`
		Ratio      string `json:"ratio"`
		Duration   int    `json:"duration"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("ark submit body: %v", err)
	}
	if len(sent.Content) != 1 || sent.Content[0].Type != "text" || sent.Content[0].Text != "a lantern festival at night" {
		t.Fatalf("ark content shape wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Resolution != "720p" || sent.Ratio != "16:9" || sent.Duration != 8 {
		t.Fatalf("ark knobs wrong: %s", rig.upstream.lastSubmitBody)
	}
	if rig.upstream.lastAsyncHdr != "" {
		t.Fatalf("the ark dialect carries no async header, got %q", rig.upstream.lastAsyncHdr)
	}

	jobID := jobIDOf(t, w)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("ark poll 1 must show in_progress: %s", w.Body.String())
	}
	rig.agePoll(t, jobID)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("ark poll 2 must show completed: %s", w.Body.String())
	}
	// Settlement rides the echoed duration: 8s × 0.5 = 4,000,000.
	if spent := rig.keySpent(t); spent != 4_000_000 {
		t.Fatalf("ark settlement must charge the echoed duration once, spent=%d", spent)
	}
	w = rig.content(t, jobID)
	if w.Code != http.StatusOK || w.Body.String() != "ark-mp4-bytes" {
		t.Fatalf("ark content proxy wrong: %d %q", w.Code, w.Body.String())
	}
}

func TestArkVideoReferenceAndFailurePaths(t *testing.T) {
	t.Run("reference rides the content array and omits ratio", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		body := `{"model":"video-model","prompt":"animate this","input_reference":{"image_url":"https://example.test/first.png"}}`
		_, w := rig.submit(t, body)
		if w.Code != http.StatusOK {
			t.Fatalf("submit %d %s", w.Code, w.Body.String())
		}
		var sent struct {
			Content []struct {
				Type     string `json:"type"`
				Role     string `json:"role"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
			Ratio string `json:"ratio"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("body: %v", err)
		}
		if len(sent.Content) != 2 || sent.Content[1].Role != "first_frame" || sent.Content[1].ImageURL == nil ||
			sent.Content[1].ImageURL.URL != "https://example.test/first.png" {
			t.Fatalf("ark reference shape wrong: %s", rig.upstream.lastSubmitBody)
		}
		if sent.Ratio != "" {
			t.Fatalf("an image-referenced ark submit must not state a ratio: %s", rig.upstream.lastSubmitBody)
		}
	})
	for _, tc := range []struct {
		name, poll, wantStatus, wantCode string
	}{
		{
			name:       "failed carries the upstream's error",
			poll:       `{"id":"a","status":"failed","error":{"code":"SensitiveContentDetected","message":"refused"}}`,
			wantStatus: "failed", wantCode: "SensitiveContentDetected",
		},
		{
			name:       "cancelled maps through the error channel",
			poll:       `{"id":"a","status":"cancelled"}`,
			wantStatus: "failed", wantCode: "task_cancelled",
		},
		{
			name:       "expired maps through the error channel",
			poll:       `{"id":"a","status":"expired"}`,
			wantStatus: "failed", wantCode: "task_expired",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
			rig.priceVideo(t, 0.5, nil)
			rig.upstream.arkTasks["ark-task-1"] = []string{tc.poll}
			_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("submit %d %s", w.Code, w.Body.String())
			}
			jobID := jobIDOf(t, w)
			w = rig.poll(t, rig.key, jobID)
			var res struct {
				Status string `json:"status"`
				Error  *struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
				t.Fatalf("poll answer: %v (%s)", err, w.Body.String())
			}
			if res.Status != tc.wantStatus || res.Error == nil || res.Error.Code != tc.wantCode {
				t.Fatalf("rendering wrong: %s", w.Body.String())
			}
			if spent := rig.keySpent(t); spent != 0 {
				t.Fatalf("a %s task must bill nothing, spent=%d", tc.wantStatus, spent)
			}
		})
	}
}

func TestKlingVideoSubmitAndPollEndToEnd(t *testing.T) {
	rig := newVideoKlingRig(t, "kling-3.0-turbo")
	rig.priceVideo(t, 0.8, nil)
	rig.upstream.klingTasks["kling-task-1"] = []string{
		`{"code":0,"data":[{"id":"kling-task-1","status":"processing"}]}`,
		`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":"8"}]}]}`,
	}
	rig.upstream.media["/media/v.mp4"] = "kling-mp4-bytes"

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a lantern festival at night","seconds":8,"size":"1024x1792"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("kling submit status = %d, body %s", w.Code, w.Body.String())
	}
	// The submit reached the upstream in the new-design shape: the model
	// rides in the path, settings carries the mapped axes with the stated
	// aspect ratio of a text-only ask, and there is no options block and
	// no async header.
	if rig.upstream.lastSubmitPath != "/text-to-video/kling-3.0-turbo" {
		t.Fatalf("submit path = %q, want the version-in-path route", rig.upstream.lastSubmitPath)
	}
	if rig.upstream.lastAsyncHdr != "" {
		t.Fatalf("the kling dialect carries no async header, got %q", rig.upstream.lastAsyncHdr)
	}
	if !strings.HasPrefix(rig.upstream.lastAuthHeader, "Bearer ") {
		t.Fatalf("submit must carry the single-key bearer, got %q", rig.upstream.lastAuthHeader)
	}
	var sent struct {
		Prompt   string `json:"prompt"`
		Settings struct {
			Resolution  string `json:"resolution"`
			AspectRatio string `json:"aspect_ratio"`
			Duration    int    `json:"duration"`
		} `json:"settings"`
		Contents any `json:"contents"`
		Options  any `json:"options"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("kling submit body: %v", err)
	}
	if sent.Prompt != "a lantern festival at night" {
		t.Fatalf("prompt must ride the flat field, got %q", sent.Prompt)
	}
	if sent.Settings.Resolution != "1080p" || sent.Settings.AspectRatio != "9:16" || sent.Settings.Duration != 8 {
		t.Fatalf("settings knobs wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Contents != nil || sent.Options != nil {
		t.Fatalf("a text-only submit carries neither contents nor options: %s", rig.upstream.lastSubmitBody)
	}

	jobID := jobIDOf(t, w)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("kling poll 1 must show in_progress: %s", w.Body.String())
	}
	// The query asked the one-route shape: the id as a query parameter.
	if !strings.HasPrefix(rig.upstream.lastQueryPath, "/tasks?task_ids=kling-task-1") {
		t.Fatalf("the kling poll must carry the task id as task_ids, got %q", rig.upstream.lastQueryPath)
	}
	rig.agePoll(t, jobID)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("kling poll 2 must show completed: %s", w.Body.String())
	}
	// Settlement rides the delivered-duration string: 8s × 0.8 = 6,400,000.
	if spent := rig.keySpent(t); spent != 6_400_000 {
		t.Fatalf("kling settlement must charge the delivered seconds once, spent=%d", spent)
	}
	w = rig.content(t, jobID)
	if w.Code != http.StatusOK || w.Body.String() != "kling-mp4-bytes" {
		t.Fatalf("kling content proxy wrong: %d %q", w.Code, w.Body.String())
	}
}

// The kling 4.0 family runs submit → poll → settle on each new mapping:
// the wire words of the mapped tier and the folded aspect ride the
// version-in-path route, the seconds pass through verbatim at either end
// of the row's window, the referenced shape moves the prompt into
// contents[] and drops the aspect, and every accepted task reaches
// completion and settles at the price the rig gave it (0.5 per delivered
// second). Each subtest builds its own rig: every submit the fixture
// takes is logged under one fixed request id, so a shared rig would pile
// the subtests' audit rows on top of one another.
func TestKling40SubmitsWithinItsRange(t *testing.T) {
	// submitShape is what the four subtests read out of the vendor-bound
	// body. One rule holds for every shape: the request format adds no
	// field for this family, so the HDR knob and the options block are
	// never on the wire — decode fails the test the moment either shows.
	type submitShape struct {
		Prompt   string `json:"prompt"`
		Settings struct {
			Resolution   string `json:"resolution"`
			AspectRatio  string `json:"aspect_ratio"`
			Duration     int    `json:"duration"`
			DynamicRange string `json:"dynamic_range"`
		} `json:"settings"`
		Contents []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"contents"`
		Options any `json:"options"`
	}
	decode := func(t *testing.T, rig *videoRig) submitShape {
		t.Helper()
		var sent submitShape
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		if sent.Settings.DynamicRange != "" || sent.Options != nil {
			t.Fatalf("a submit carries neither dynamic_range nor options: %s", rig.upstream.lastSubmitBody)
		}
		return sent
	}
	// completeNow scripts the one poll answer that finishes the task,
	// reporting the delivered duration the submit asked for so the
	// settlement assertion below can price off it.
	completeNow := func(rig *videoRig, seconds int) {
		rig.upstream.klingTasks["kling-task-1"] = []string{
			`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":"` + strconv.Itoa(seconds) + `"}]}]}`,
		}
	}
	pollToCompletion := func(t *testing.T, rig *videoRig, jobID string) {
		t.Helper()
		w := rig.poll(t, rig.key, jobID)
		if !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("the task must run to completion, got %s", w.Body.String())
		}
	}
	textKnobs := func(t *testing.T, rig *videoRig, sent submitShape, resolution, aspect string, seconds int) {
		t.Helper()
		if sent.Prompt != "p" || sent.Settings.Resolution != resolution || sent.Settings.AspectRatio != aspect || sent.Settings.Duration != seconds {
			t.Fatalf("the text submit is wrong, got %s", rig.upstream.lastSubmitBody)
		}
		if sent.Contents != nil {
			t.Fatalf("a text submit keeps its prompt flat and carries no contents: %+v", sent.Contents)
		}
	}

	t.Run("kling-4.0 rides the 4k word at the thirty-second ceiling", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		rig.priceVideo(t, 0.5, nil)
		completeNow(rig, 30)
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":30,"size":"3840x2160"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastSubmitPath != "/text-to-video/kling-4.0" {
			t.Fatalf("submit path = %q, want the version-in-path route", rig.upstream.lastSubmitPath)
		}
		textKnobs(t, rig, decode(t, rig), "4k", "16:9", 30)
		pollToCompletion(t, rig, jobIDOf(t, w))
		if spent := rig.keySpent(t); spent != 15_000_000 {
			t.Fatalf("30s at 0.5 must settle 15,000,000, spent=%d", spent)
		}
	})
	t.Run("kling-4.0 folds a 21:9 ask onto the 1080p tier", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		rig.priceVideo(t, 0.5, nil)
		completeNow(rig, 8)
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"2100x900"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		textKnobs(t, rig, decode(t, rig), "1080p", "21:9", 8)
		pollToCompletion(t, rig, jobIDOf(t, w))
		if spent := rig.keySpent(t); spent != 4_000_000 {
			t.Fatalf("8s at 0.5 must settle 4,000,000, spent=%d", spent)
		}
	})
	t.Run("kling-4.0-flash rides its twenty-second ceiling on the small tier", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0-flash")
		rig.priceVideo(t, 0.5, nil)
		completeNow(rig, 20)
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":20,"size":"1280x720"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastSubmitPath != "/text-to-video/kling-4.0-flash" {
			t.Fatalf("submit path = %q, want the version-in-path route", rig.upstream.lastSubmitPath)
		}
		textKnobs(t, rig, decode(t, rig), "720p", "16:9", 20)
		pollToCompletion(t, rig, jobIDOf(t, w))
		if spent := rig.keySpent(t); spent != 10_000_000 {
			t.Fatalf("20s at 0.5 must settle 10,000,000, spent=%d", spent)
		}
	})
	t.Run("kling-4.0-flash carries the first frame on the image route", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0-flash")
		rig.priceVideo(t, 0.5, nil)
		completeNow(rig, 4)
		_, w := rig.submit(t, `{"model":"video-model","prompt":"animate","input_reference":{"image_url":"https://example.test/first.png"}}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastSubmitPath != "/image-to-video/kling-4.0-flash" {
			t.Fatalf("a referenced submit must ride the image-to-video route, got %q", rig.upstream.lastSubmitPath)
		}
		sent := decode(t, rig)
		if sent.Prompt != "" || len(sent.Contents) != 2 || sent.Contents[0].Type != "prompt" || sent.Contents[0].Text != "animate" ||
			sent.Contents[1].Type != "first_frame" || sent.Contents[1].URL != "https://example.test/first.png" {
			t.Fatalf("the referenced contents shape is wrong, got %s", rig.upstream.lastSubmitBody)
		}
		if sent.Settings.AspectRatio != "" || sent.Settings.Resolution != "720p" || sent.Settings.Duration != 4 {
			t.Fatalf("a referenced submit states no aspect and keeps its tier word and seconds, got %s", rig.upstream.lastSubmitBody)
		}
		pollToCompletion(t, rig, jobIDOf(t, w))
		if spent := rig.keySpent(t); spent != 2_000_000 {
			t.Fatalf("4s at 0.5 must settle 2,000,000, spent=%d", spent)
		}
	})
}

// Each kling 4.0 model refuses, locally and unbilled, every ask its row
// cannot serve: the tiers it lacks a word for, and the clip lengths
// outside its window, with the refusal sentence on the caller's answer
// and the attempt record alike. Above the rows the door takes over: the
// seconds vocabulary it judges ends at thirty, the 4.0 ceiling coincides
// with that edge, so a longer ask is the door's own refusal and never
// reaches a model row.
func TestKling40LocalRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, model, body, wantWords string
	}{
		{
			name:      "flash refuses the 1080p tier",
			model:     "kling-4.0-flash",
			body:      `{"model":"video-model","prompt":"p","size":"1920x1080"}`,
			wantWords: "kling-4.0-flash does not generate 1080P video",
		},
		{
			name:      "flash refuses the 4K tier",
			model:     "kling-4.0-flash",
			body:      `{"model":"video-model","prompt":"p","size":"3840x2160"}`,
			wantWords: "kling-4.0-flash does not generate 4K video",
		},
		{
			name:      "flash refuses the 480p tier",
			model:     "kling-4.0-flash",
			body:      `{"model":"video-model","prompt":"p","size":"854x480"}`,
			wantWords: "kling-4.0-flash does not generate 480P video",
		},
		{
			name:      "flash refuses over its twenty-second ceiling",
			model:     "kling-4.0-flash",
			body:      `{"model":"video-model","prompt":"p","seconds":21}`,
			wantWords: "kling-4.0-flash generates 3 to 20 second clips; 21 seconds is not one it can make",
		},
		{
			name:      "flash refuses under its floor",
			model:     "kling-4.0-flash",
			body:      `{"model":"video-model","prompt":"p","seconds":2}`,
			wantWords: "kling-4.0-flash generates 3 to 20 second clips; 2 seconds is not one it can make",
		},
		{
			name:      "kling 4.0 refuses the 480p tier",
			model:     "kling-4.0",
			body:      `{"model":"video-model","prompt":"p","size":"854x480"}`,
			wantWords: "kling-4.0 does not generate 480P video",
		},
		{
			name:      "kling 4.0 refuses under its floor",
			model:     "kling-4.0",
			body:      `{"model":"video-model","prompt":"p","seconds":2}`,
			wantWords: "kling-4.0 generates 3 to 30 second clips; 2 seconds is not one it can make",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoKlingRig(t, tc.model)
			_, w := rig.submit(t, tc.body)
			assertLocalRefusal(t, rig, w, tc.wantWords)
			if spent := rig.keySpent(t); spent != 0 {
				t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
			}
			log := videoRequestLog(t, rig)
			if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, tc.wantWords) {
				t.Fatalf("the refusal must land on the attempt record, got %v", log.AttemptsDetail)
			}
		})
	}
	t.Run("the door refuses thirty-one seconds before any row is walked", func(t *testing.T) {
		// The one ask beyond a row's judgment: the door refuses it with
		// the vocabulary's own sentence before any candidate is walked —
		// still local, still unbilled, still nothing dialled.
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":31}`)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want the door's 400; body = %s", w.Code, w.Body.String())
		}
		if rig.upstream.submitHits != 0 {
			t.Fatalf("a door-refused submit must never dial the upstream, hits=%d", rig.upstream.submitHits)
		}
		if !strings.Contains(w.Body.String(), "seconds must be -1 or an integer from 1 to 30") {
			t.Fatalf("the door must word its own refusal, got %s", w.Body.String())
		}
		if spent := rig.keySpent(t); spent != 0 {
			t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
		}
		log := videoRequestLog(t, rig)
		if log.FailReason == nil || *log.FailReason != "invalid_seconds" {
			t.Fatalf("the log row must carry the door's fail reason, got %v", log.FailReason)
		}
	})
}

func TestKlingVideoReferenceRidesContents(t *testing.T) {
	rig := newVideoKlingRig(t, "kling-3.0")
	body := `{"model":"video-model","prompt":"animate this","input_reference":{"image_url":"https://example.test/first.png"}}`
	_, w := rig.submit(t, body)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	// The reference's presence is the endpoint family.
	if rig.upstream.lastSubmitPath != "/image-to-video/kling-3.0" {
		t.Fatalf("a referenced submit must ride the image-to-video route, got %q", rig.upstream.lastSubmitPath)
	}
	var sent struct {
		Contents []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"contents"`
		Settings struct {
			AspectRatio string `json:"aspect_ratio"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	if len(sent.Contents) != 2 || sent.Contents[0].Type != "prompt" || sent.Contents[0].Text != "animate this" ||
		sent.Contents[1].Type != "first_frame" || sent.Contents[1].URL != "https://example.test/first.png" {
		t.Fatalf("contents shape wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Settings.AspectRatio != "" {
		t.Fatalf("a referenced submit must let the frame decide the aspect: %s", rig.upstream.lastSubmitBody)
	}
}

func TestKlingVideoReferenceStripsDataURIToBareBase64(t *testing.T) {
	rig := newVideoKlingRig(t, "kling-3.0")
	pixels := "cGxhaW4tcGl4ZWxz"
	body := `{"model":"video-model","prompt":"animate this","input_reference":{"image_url":"data:image/png;base64,` + pixels + `"}}`
	_, w := rig.submit(t, body)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(string(rig.upstream.lastSubmitBody), `"url":"`+pixels+`"`) {
		t.Fatalf("a data-URI reference must reach the upstream as bare base64: %s", rig.upstream.lastSubmitBody)
	}
	if strings.Contains(string(rig.upstream.lastSubmitBody), "data:image") {
		t.Fatalf("the data: prefix must not survive: %s", rig.upstream.lastSubmitBody)
	}
}

// A present-but-empty input_reference is the text generation it is: the
// endpoint choice follows content, in lockstep with the encoded body.
func TestKlingEmptyReferenceRidesTextRoute(t *testing.T) {
	rig := newVideoKlingRig(t, "kling-3.0")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"empty ref","input_reference":{}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	if rig.upstream.lastSubmitPath != "/text-to-video/kling-3.0" {
		t.Fatalf("an empty reference must ride the text route, got %q", rig.upstream.lastSubmitPath)
	}
	var sent map[string]any
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("body: %v", err)
	}
	if _, ok := sent["contents"]; ok {
		t.Fatalf("an empty reference must encode the text shape: %s", rig.upstream.lastSubmitBody)
	}
}

func TestKlingFailurePaths(t *testing.T) {
	for _, tc := range []struct {
		name, poll, wantStatus, wantCode string
	}{
		{
			name:       "failed carries the upstream's message",
			poll:       `{"code":0,"data":[{"id":"k","status":"failed","message":"content risk control"}]}`,
			wantStatus: "failed", wantCode: "kling_task_failed",
		},
		{
			name:       "an unknown task id is the empty data array",
			poll:       `{"code":0,"message":"SUCCEED","data":[]}`,
			wantStatus: "failed", wantCode: "task_expired",
		},
		{
			name:       "the old API's succeed spelling is not a status",
			poll:       `{"code":0,"data":[{"id":"k","status":"succeed"}]}`,
			wantStatus: "in_progress", wantCode: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoKlingRig(t, "kling-3.0")
			rig.priceVideo(t, 0.8, nil)
			// An undocumented status word is a decode error, not a task
			// verdict: the task keeps its state, so that case asserts the
			// poll stays in_progress rather than rendering an error.
			if tc.wantStatus == "in_progress" {
				rig.upstream.klingTasks["kling-task-1"] = []string{
					`{"code":0,"data":[{"id":"k","status":"processing"}]}`,
					tc.poll,
				}
			} else {
				rig.upstream.klingTasks["kling-task-1"] = []string{tc.poll}
			}
			_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("submit %d %s", w.Code, w.Body.String())
			}
			jobID := jobIDOf(t, w)
			rig.poll(t, rig.key, jobID)
			if tc.wantStatus == "in_progress" {
				rig.agePoll(t, jobID)
			}
			w = rig.poll(t, rig.key, jobID)
			if !strings.Contains(w.Body.String(), `"`+tc.wantStatus+`"`) {
				t.Fatalf("rendering wrong: %s", w.Body.String())
			}
			if tc.wantCode != "" && !strings.Contains(w.Body.String(), tc.wantCode) {
				t.Fatalf("error code missing: %s", w.Body.String())
			}
			if spent := rig.keySpent(t); spent != 0 {
				t.Fatalf("a %s task must bill nothing, spent=%d", tc.wantStatus, spent)
			}
		})
	}
}

func TestMiniMaxVideoSubmitAndPollEndToEnd(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.minimaxTasks["mm-task-1"] = []string{
		`{"task":{"id":"mm-task-1","status":"running"}}`,
		`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"},"resolution":"2K","duration":8,"usage":{"total_seconds":8,"input_seconds":0,"output_seconds":8,"input_image_count":0},"ratio":"9:16","task_type":"generation","modality":"video"}}`,
	}
	rig.upstream.media["/media/v.mp4"] = "minimax-mp4-bytes"

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a paper lantern drifting up a stairwell","seconds":8,"size":"1024x1792"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("minimax submit status = %d, body %s", w.Code, w.Body.String())
	}
	// The submit reached the upstream in the V2 shape: one route, the model
	// in the body, the content array carrying the prompt, the large door
	// size riding at H3's 2K top with the stated ratio, and no watermark
	// knob anywhere.
	if rig.upstream.lastSubmitPath != "/v2/video_generation" {
		t.Fatalf("submit path = %q, want the one V2 route", rig.upstream.lastSubmitPath)
	}
	if !strings.HasPrefix(rig.upstream.lastAuthHeader, "Bearer ") {
		t.Fatalf("submit must carry the bearer key, got %q", rig.upstream.lastAuthHeader)
	}
	var sent struct {
		Model   string `json:"model"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Resolution string `json:"resolution"`
		Duration   int    `json:"duration"`
		Ratio      string `json:"ratio"`
		Watermark  any    `json:"aigc_watermark"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("minimax submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	if sent.Model != "MiniMax-H3" || len(sent.Content) != 1 || sent.Content[0].Type != "text" ||
		sent.Content[0].Text != "a paper lantern drifting up a stairwell" {
		t.Fatalf("content shape wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Resolution != "2K" || sent.Ratio != "9:16" || sent.Duration != 8 {
		t.Fatalf("knobs wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Watermark != nil {
		t.Fatalf("aigc_watermark must be omitted: %s", rig.upstream.lastSubmitBody)
	}

	jobID := jobIDOf(t, w)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("minimax poll 1 must show in_progress: %s", w.Body.String())
	}
	// The query asked the path-append shape.
	if rig.upstream.lastQueryPath != "/v2/query/video_generation/mm-task-1" {
		t.Fatalf("the minimax poll must carry the task id in the path, got %q", rig.upstream.lastQueryPath)
	}
	rig.agePoll(t, jobID)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("minimax poll 2 must show completed: %s", w.Body.String())
	}
	// Settlement rides the stated output seconds: 8 × 0.5 = 4,000,000.
	if spent := rig.keySpent(t); spent != 4_000_000 {
		t.Fatalf("minimax settlement must charge the output seconds once, spent=%d", spent)
	}
	w = rig.content(t, jobID)
	if w.Code != http.StatusOK || w.Body.String() != "minimax-mp4-bytes" {
		t.Fatalf("minimax content proxy wrong: %d %q", w.Code, w.Body.String())
	}
}

func TestMiniMaxVideoReferenceRidesFirstFrame(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3")
	body := `{"model":"video-model","prompt":"animate this","input_reference":{"image_url":"https://example.test/first.png"}}`
	_, w := rig.submit(t, body)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	// One route for every capability — the reference changes the body, not
	// the endpoint.
	if rig.upstream.lastSubmitPath != "/v2/video_generation" {
		t.Fatalf("the minimax dialect has one submit route, got %q", rig.upstream.lastSubmitPath)
	}
	var sent struct {
		Content []struct {
			Type     string `json:"type"`
			Role     string `json:"role"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
		Ratio string `json:"ratio"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	if len(sent.Content) != 2 || sent.Content[0].Type != "text" ||
		sent.Content[1].Type != "image_url" || sent.Content[1].Role != "first_frame" ||
		sent.Content[1].ImageURL.URL != "https://example.test/first.png" {
		t.Fatalf("content shape wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Ratio != "" {
		t.Fatalf("a referenced submit must let the frame decide the aspect: %s", rig.upstream.lastSubmitBody)
	}
}

func TestMiniMaxReferenceDataURIIsNormalizedNotStripped(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3")
	pixels := "cGxhaW4tcGl4ZWxz" + strings.Repeat("h6tF", 300)
	body := `{"model":"video-model","prompt":"animate this","input_reference":{"image_url":"data:image/PNG;base64,` + pixels + `"}}`
	_, w := rig.submit(t, body)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	// The dialect's spelling is the data URI itself — kept, with the media
	// type token lowercased to the form the upstream documents.
	if !strings.Contains(string(rig.upstream.lastSubmitBody), `"url":"data:image/png;base64,`+pixels+`"`) {
		t.Fatalf("the data URI must ride whole with a lowercase media type: %.200s", rig.upstream.lastSubmitBody)
	}
	// No seconds stated means the door's default 4 — legal on H3, the one
	// door value the duration gate refuses only for H3-Max.
	var ask struct {
		Duration int `json:"duration"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &ask); err != nil {
		t.Fatalf("submit body: %v", err)
	}
	if ask.Duration != 4 {
		t.Fatalf("the door default 4 seconds must ride H3 verbatim, got %d", ask.Duration)
	}
	// And neither audit surface keeps the pixels: the task's request
	// snapshot and the stored upstream request body — the re-encoded native
	// spelling is where a caller-side-only redactor would let them back in.
	jobID := jobIDOf(t, w)
	var task VideoTask
	_ = rig.db.Where("id = ?", jobID).First(&task).Error
	if strings.Contains(task.RequestSnapshot, pixels) {
		t.Fatalf("the snapshot must redact reference pixels")
	}
	var logBody model.RequestLogBody
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&logBody).Error; err != nil {
		t.Fatalf("the submit's log body row must exist: %v", err)
	}
	if strings.Contains(logBody.UpstreamRequestBody, pixels) {
		t.Fatalf("the stored upstream request must redact reference pixels: %.160s", logBody.UpstreamRequestBody)
	}
}

// videoRequestLog reads the submit's request log row — every rig submit
// carries the same request id, so there is exactly one to find.
func videoRequestLog(t *testing.T, rig *videoRig) model.RequestLog {
	t.Helper()
	var log model.RequestLog
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&log).Error; err != nil {
		t.Fatalf("the submit's request log row must exist: %v", err)
	}
	return log
}

// assertLocalRefusal checks the whole 400 shape a fully locally refused
// submit answers with: no upstream contact, the error body's code and type,
// the fixed prefix and the refusal sentence in the message, the request id
// header, the answer's own bytes on the audit row, and the fail reason on
// the log row.
func assertLocalRefusal(t *testing.T, rig *videoRig, w *httptest.ResponseRecorder, wantWords string) {
	t.Helper()
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want the local-refusal 400; body = %s", w.Code, w.Body.String())
	}
	if rig.upstream.submitHits != 0 {
		t.Fatalf("a locally refused submit must never dial the upstream, hits=%d", rig.upstream.submitHits)
	}
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("the refusal must be an error body: %v (%s)", err, w.Body.String())
	}
	if body.Error.Code != failNoRouteSupportsRequest || body.Error.Type != errTypeInvalidRequest {
		t.Fatalf("the refusal must carry the local code and an invalid-request type, got %+v", body.Error)
	}
	const prefix = "no enabled route for this model supports the request: "
	if !strings.HasPrefix(body.Error.Message, prefix) {
		t.Fatalf("the message must keep its fixed prefix, got %q", body.Error.Message)
	}
	if !strings.HasSuffix(body.Error.Message, " (request: req-video-e2e)") {
		t.Fatalf("the message must end with the request id the way every local answer does, got %q", body.Error.Message)
	}
	if !strings.Contains(body.Error.Message, wantWords) {
		t.Fatalf("the refusal must name the last reason %q, got %q", wantWords, body.Error.Message)
	}
	if got := w.Header().Get(requestIDHeader); got != "req-video-e2e" {
		t.Fatalf("the answer must carry the request id header, got %q", got)
	}
	var bodyRow model.RequestLogBody
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&bodyRow).Error; err != nil {
		t.Fatalf("the submit's log body row must exist: %v", err)
	}
	if !strings.Contains(bodyRow.ResponseBody, failNoRouteSupportsRequest) {
		t.Fatalf("the audit row must keep the caller's answer body, got %.200s", bodyRow.ResponseBody)
	}
	log := videoRequestLog(t, rig)
	if log.FailReason == nil || *log.FailReason != failNoRouteSupportsRequest {
		t.Fatalf("the log row must carry the local fail reason, got %v", log.FailReason)
	}
}

// MiniMax-H3-Max documents no word for the large tier: the candidate is
// refused by the tier gate on the way to the wire — no submit reaches the
// upstream, nothing is billed — and the caller is answered 400 naming the
// refusal, not a 502 that blames an upstream nobody talked to.
func TestMiniMaxH3MaxSkips1080p(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3-Max")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"1920x1080"}`)
	assertLocalRefusal(t, rig, w, "MiniMax-H3-Max does not generate 1080P video")
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("a skipped submit must bill nothing, spent=%d", spent)
	}
	log := videoRequestLog(t, rig)
	if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, "does not generate 1080P video") {
		t.Fatalf("the tier reason must land on the attempt record, got %v", log.AttemptsDetail)
	}
}

// A 4-second ask on H3-Max sits below the model's documented minimum: the
// seconds gate refuses with the configured model name verbatim, before any
// upstream is dialled, and the caller gets the refusal as a 400.
func TestMiniMaxH3MaxRefusesFourSeconds(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3-Max")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4}`)
	assertLocalRefusal(t, rig, w, "MiniMax-H3-Max generates 5 to 15 second clips")
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
	}
	log := videoRequestLog(t, rig)
	if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, "MiniMax-H3-Max generates 5 to 15 second clips") {
		t.Fatalf("the duration reason must land on the attempt record, got %v", log.AttemptsDetail)
	}
}

// This vendor's refusals ride real HTTP statuses: the kernel's own
// classification answers the caller (the standing stance — the upstream
// body can echo request fragments — keeps the vendor wording in the audit
// row, not the caller face), and nothing is billed.
func TestMiniMaxUpstreamRefusalSurfacesStatus(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		errType         string
		message         string
		wantCallerWords string // empty = the status digits must appear
	}{
		{
			name:    "insufficient balance answers its own 402",
			status:  http.StatusPaymentRequired,
			errType: "insufficient_balance_error",
			message: "insufficient balance (1008)",
		},
		{
			// A content-safety 422 additionally crosses the kernel's
			// cross-protocol content inspection, which rewords the caller
			// face to its vendor-neutral refusal — the caller never sees
			// the vendor's wording, the audit row still keeps it.
			name:            "sensitive content 422 reworded by the content inspection",
			status:          http.StatusUnprocessableEntity,
			errType:         "unprocessable_entity_error",
			message:         "video description contains sensitive content (1026)",
			wantCallerWords: "content inspection",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoMiniMaxRig(t, "MiniMax-H3")
			rig.upstream.minimaxSubmits = []string{
				`{"type":"error","error":{"type":"` + tc.errType + `","message":"` + tc.message + `","http_code":"` + strconv.Itoa(tc.status) + `"},"request_id":"r-1"}`,
			}
			rig.upstream.minimaxSubmitStatus = tc.status
			_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want the upstream's own %d; body = %s", w.Code, tc.status, w.Body.String())
			}
			wantWords := tc.wantCallerWords
			if wantWords == "" {
				wantWords = strconv.Itoa(tc.status)
			}
			if !strings.Contains(w.Body.String(), wantWords) {
				t.Fatalf("the caller answer must carry %q: %s", wantWords, w.Body.String())
			}
			if spent := rig.keySpent(t); spent != 0 {
				t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
			}
			// The vendor's own wording lives on the audit row, not the
			// caller face — the refusal arrived with a real status, and
			// the kernel's standing stance keeps the body in storage.
			var logBody model.RequestLogBody
			if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&logBody).Error; err != nil {
				t.Fatalf("the refused submit's log body row must exist: %v", err)
			}
			if !strings.Contains(logBody.UpstreamResponseBody, tc.message) {
				t.Fatalf("the vendor's message must land on the audit row, got %.200s", logBody.UpstreamResponseBody)
			}
		})
	}
}

// A poll answered 400 "invalid task_id" — the vendor's spelling for a
// task outside its 7-day query window — expires the task on sight,
// unbilled, instead of limping pending until the zombie horizon.
func TestMiniMaxWindowExhaustedPollExpiresUnbilled(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3")
	rig.upstream.minimaxQueryErrors["mm-task-1"] = `{"type":"error","error":{"type":"bad_request_error","message":"invalid task_id","http_code":"400"},"request_id":"r-1"}`
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"failed"`) || !strings.Contains(w.Body.String(), "task_expired") {
		t.Fatalf("a window-exhausted poll must render failed with task_expired, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("an expired task must bill nothing, spent=%d", spent)
	}
}

func TestMiniMaxFailedAndCancelledTasksRenderUnbilled(t *testing.T) {
	cases := []struct {
		name       string
		poll       string
		wantStatus string
		wantCode   string
	}{
		{
			name:       "failed carries the vendor's error",
			poll:       `{"task":{"id":"mm-task-1","status":"failed","error":{"code":"1026","message":"video description contains sensitive content"},"duration":4,"usage":{}}}`,
			wantStatus: "failed", wantCode: "1026",
		},
		{
			name:       "cancelled maps to failed with the gateway's code",
			poll:       `{"task":{"id":"mm-task-1","status":"cancelled"}}`,
			wantStatus: "failed", wantCode: "task_cancelled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoMiniMaxRig(t, "MiniMax-H3")
			rig.upstream.minimaxTasks["mm-task-1"] = []string{tc.poll}
			_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("submit %d %s", w.Code, w.Body.String())
			}
			jobID := jobIDOf(t, w)
			w = rig.poll(t, rig.key, jobID)
			if !strings.Contains(w.Body.String(), `"`+tc.wantStatus+`"`) {
				t.Fatalf("rendering wrong: %s", w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantCode) {
				t.Fatalf("error code missing: %s", w.Body.String())
			}
			if spent := rig.keySpent(t); spent != 0 {
				t.Fatalf("a %s task must bill nothing, spent=%d", tc.wantStatus, spent)
			}
		})
	}
}

// addCandidateOnProvider seeds an extra mapping on the rig's model with its
// own provider, provider model name, billing mode, and walk order — the
// multi-mapping fixtures the gate and terminal tests walk.
func (r *videoRig) addCandidateOnProvider(t *testing.T, providerID uint, providerModel, billingMode string, order int) uint {
	t.Helper()
	now := time.Now().UTC()
	cand := &ModelCandidate{
		ModelID: r.modelID, ProviderID: providerID, ProviderModelName: providerModel,
		InputPrice: 1, OutputPrice: 2, MaxOutput: 4096,
		BillingMode:      billingMode,
		ManagementStatus: ModelCandidateStatusEnabled, SortOrder: order,
		VerificationStatus: ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := r.db.Create(cand).Error; err != nil {
		t.Fatalf("seed candidate: %v", err)
	}
	return cand.ID
}

// addVideoCandidate seeds an extra mapping on a fresh provider pointed at
// the rig's upstream: the schema allows one mapping per provider and model,
// so a second mapping is a second provider row.
func (r *videoRig) addVideoCandidate(t *testing.T, providerModel, billingMode string, order int) uint {
	t.Helper()
	r.candidateSeq++
	name := fmt.Sprintf("video-provider-%d", r.candidateSeq)
	p := createProvider(t, r.db, name, r.server.URL)
	createProviderKey(t, r.db, r.svc.secrets, p.ID, "sk-video-up-"+name, "video-key-"+name, 1, true)
	return r.addCandidateOnProvider(t, p.ID, providerModel, billingMode, order)
}

// The tier gate judges per mapping, not per model: two mappings of one ark
// model, the flash row without a large tier walked first, must skip the
// flash row with its own refusal and land the 1080P ask on the full row.
func TestVideoTierGateSkipsFlashAt1080p(t *testing.T) {
	rig := newVideoArkRig(t, "doubao-seedance-2-5-flash-260128")
	rig.addVideoCandidate(t, "doubao-seedance-2-5-260128", BillingModeVideo, 2)

	_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"1792x1024"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("the full mapping must serve the 1080P ask, got %d %s", w.Code, w.Body.String())
	}
	if rig.upstream.submitHits != 1 {
		t.Fatalf("exactly one mapping must be submitted, hits=%d", rig.upstream.submitHits)
	}
	var sent struct {
		Model      string `json:"model"`
		Resolution string `json:"resolution"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body: %v", err)
	}
	if sent.Model != "doubao-seedance-2-5-260128" || sent.Resolution != "1080p" {
		t.Fatalf("the full mapping must carry the 1080P ask, got %+v", sent)
	}
	log := videoRequestLog(t, rig)
	if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, "doubao-seedance-2-5-flash-260128 does not generate 1080P video") {
		t.Fatalf("the flash refusal must land on its attempt record, got %v", log.AttemptsDetail)
	}
}

// A request whose seconds sit outside the routed model's documented range
// is refused locally: nothing dials, the caller is answered 400 with the
// model's own range, and the log row carries the stable fail reason.
func TestVideoLocalRefusalAnswers400(t *testing.T) {
	t.Run("ark seconds outside the model's range", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":20}`)
		assertLocalRefusal(t, rig, w, "generates 4 to 15 second clips; 20 seconds is not one it can make")
	})
	t.Run("minimax seconds below the model's range", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3-Max")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4}`)
		assertLocalRefusal(t, rig, w, "MiniMax-H3-Max generates 5 to 15 second clips")
	})
}

// H3 carries the large tier its Max sibling lacks, so the same ask rides
// the vendor's own 2K word with the landscape ratio stated.
func TestMiniMaxH3Maps1080pTo2K(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3")
	_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"1920x1080"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	var sent struct {
		Model      string `json:"model"`
		Resolution string `json:"resolution"`
		Ratio      string `json:"ratio"`
		Duration   int    `json:"duration"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	if sent.Model != "MiniMax-H3" || sent.Resolution != "2K" || sent.Ratio != "16:9" || sent.Duration != 8 {
		t.Fatalf("knobs wrong: %s", rig.upstream.lastSubmitBody)
	}
}

// The two smaller H3 siblings ride their own rows end to end: the small
// tier submits as the vendor's 480P word at the model's 4-second floor,
// the base tier as 768P at the 15-second ceiling, the model name riding
// the body verbatim, both asks walk through to a completed task, and
// settlement charges the stated output seconds once at the priced line.
func TestMiniMaxH3SiblingsSubmitWithinTheirRange(t *testing.T) {
	for _, model := range []string{"MiniMax-H3-Lite", "MiniMax-H3-Highspeed"} {
		for _, ask := range []struct {
			name, size, resolution string
			seconds                int
			spent                  int64
		}{
			{"at the floor of its small tier", "854x480", "480P", 4, 2_000_000},
			{"at the ceiling of its base tier", "1280x720", "768P", 15, 7_500_000},
		} {
			t.Run(model+" "+ask.name, func(t *testing.T) {
				rig := newVideoMiniMaxRig(t, model)
				rig.priceVideo(t, 0.5, nil)
				rig.upstream.minimaxTasks["mm-task-1"] = []string{fmt.Sprintf(
					`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"%s/media/v.mp4"},"duration":%d,"usage":{"output_seconds":%d}}}`,
					rig.server.URL, ask.seconds, ask.seconds)}

				_, w := rig.submit(t, fmt.Sprintf(`{"model":"video-model","prompt":"p","seconds":%d,"size":"%s"}`, ask.seconds, ask.size))
				if w.Code != http.StatusOK {
					t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
				}
				if rig.upstream.lastSubmitPath != "/v2/video_generation" {
					t.Fatalf("submit path = %q, want the one V2 route", rig.upstream.lastSubmitPath)
				}
				var sent struct {
					Model      string `json:"model"`
					Resolution string `json:"resolution"`
					Duration   int    `json:"duration"`
					Ratio      string `json:"ratio"`
				}
				if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
					t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
				}
				if sent.Model != model || sent.Resolution != ask.resolution || sent.Duration != ask.seconds || sent.Ratio != "16:9" {
					t.Fatalf("knobs wrong: %s", rig.upstream.lastSubmitBody)
				}
				jobID := jobIDOf(t, w)
				if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"completed"`) {
					t.Fatalf("the task must walk to completion: %s", w.Body.String())
				}
				// Settlement rides the stated output seconds at 0.5 a second.
				if spent := rig.keySpent(t); spent != ask.spent {
					t.Fatalf("%s settlement must charge the output seconds once, spent=%d, want %d", model, spent, ask.spent)
				}
			})
		}
	}
}

// The siblings refuse out-of-range asks locally, each verdict naming the
// model and the one fact it cannot serve: a large tier their rows spell
// no word for, and clip lengths one step outside 4..15 on either side.
// Every ask is put to both rows, so neither can drift from the other.
// Nothing dials, nothing bills, and the request log carries the stable
// no-route fail reason.
func TestMiniMaxH3SiblingsLocalRefusals(t *testing.T) {
	for _, model := range []string{"MiniMax-H3-Lite", "MiniMax-H3-Highspeed"} {
		for _, ask := range []struct{ name, body, verdict string }{
			{"a 1080P ask", `{"model":"video-model","prompt":"p","seconds":8,"size":"1920x1080"}`,
				model + " does not generate 1080P video"},
			{"a 3-second ask below the floor", `{"model":"video-model","prompt":"p","seconds":3}`,
				model + " generates 4 to 15 second clips; 3 seconds is not one it can make"},
			{"a 16-second ask above the ceiling", `{"model":"video-model","prompt":"p","seconds":16}`,
				model + " generates 4 to 15 second clips; 16 seconds is not one it can make"},
		} {
			t.Run(model+" "+ask.name, func(t *testing.T) {
				rig := newVideoMiniMaxRig(t, model)
				_, w := rig.submit(t, ask.body)
				assertLocalRefusal(t, rig, w, ask.verdict)
				if spent := rig.keySpent(t); spent != 0 {
					t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
				}
			})
		}
	}
}

// The base H3 row documents no small tier: a 480P ask is refused locally
// with the model's own verdict — no submit, no bill, the no-route fail
// reason on the log row — while the tiers the row does spell keep riding
// their vendor words.
func TestMiniMaxH3Refuses480p(t *testing.T) {
	t.Run("the 480P ask is refused locally", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"854x480"}`)
		assertLocalRefusal(t, rig, w, "MiniMax-H3 does not generate 480P video")
		if spent := rig.keySpent(t); spent != 0 {
			t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
		}
	})
	t.Run("the 720P ask still rides 768P", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"720x1280"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Model      string `json:"model"`
			Resolution string `json:"resolution"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		if sent.Model != "MiniMax-H3" || sent.Resolution != "768P" {
			t.Fatalf("the 720P ask must keep riding the 768P word, got %s", rig.upstream.lastSubmitBody)
		}
	})
	t.Run("the 1080P ask still rides 2K", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8,"size":"1920x1080"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Model      string `json:"model"`
			Resolution string `json:"resolution"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		if sent.Model != "MiniMax-H3" || sent.Resolution != "2K" {
			t.Fatalf("the 1080P ask must keep riding the 2K word, got %s", rig.upstream.lastSubmitBody)
		}
	})
}

// A model name outside the capability tables — an inference endpoint id on
// ark, a preview spelling on dashscope — is judged by no gate: the 4K,
// 20-second ask rides the dialect's own casing verbatim for the upstream
// to answer.
func TestUnknownEnvelopeNotJudged(t *testing.T) {
	t.Run("ark endpoint id", func(t *testing.T) {
		rig := newVideoArkRig(t, "ep-20260105-123456")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":20,"size":"3840x2160"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Resolution string `json:"resolution"`
			Duration   int    `json:"duration"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Resolution != "4k" || sent.Duration != 20 {
			t.Fatalf("an unlisted name must ride ark's own casing unjudged, got %+v", sent)
		}
	})
	t.Run("dashscope preview spelling", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.5-t2v-preview")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":20,"size":"3840x2160"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Parameters struct {
				Resolution string `json:"resolution"`
				Duration   int    `json:"duration"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Parameters.Resolution != "4K" || sent.Parameters.Duration != 20 {
			t.Fatalf("an unlisted family must ride dashscope's own casing unjudged, got %+v", sent)
		}
	})
}

// The aspect fold reads each listed model's own vocabulary: a 21:9 ask
// folds to 16:9 on the wan text-to-video model, whose vocabulary has no
// 21:9, and rides 21:9 on the ark row that has it; the kling 3.0 pair,
// whose vocabulary is only 16:9 and 1:1, folds a 4:3-shaped ask onto 1:1,
// while the kling 4.0 rows spell the four-word full set, 21:9 and 4:3
// included.
func TestRatioNearestPerModel(t *testing.T) {
	t.Run("wan text-to-video has no 21:9", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4,"size":"2100x900"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Parameters struct {
				Ratio      string `json:"ratio"`
				Resolution string `json:"resolution"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Parameters.Ratio != "16:9" || sent.Parameters.Resolution != "1080P" {
			t.Fatalf("the 21:9 ask must fold to the nearest wan word, got %+v", sent.Parameters)
		}
	})
	t.Run("ark keeps 21:9", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-5-260128")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4,"size":"2100x900"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Ratio string `json:"ratio"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Ratio != "21:9" {
			t.Fatalf("the ark row has the 21:9 word, got %q", sent.Ratio)
		}
	})
	t.Run("kling folds 4:3 onto 1:1", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-3.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4,"size":"1112x834"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Settings struct {
				AspectRatio string `json:"aspect_ratio"`
				Resolution  string `json:"resolution"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Settings.AspectRatio != "1:1" || sent.Settings.Resolution != "720p" {
			t.Fatalf("a 4:3-shaped ask must fold onto the nearest kling word, got %+v", sent.Settings)
		}
	})
	t.Run("kling 4.0 keeps 21:9", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4,"size":"2100x900"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Settings struct {
				AspectRatio string `json:"aspect_ratio"`
				Resolution  string `json:"resolution"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Settings.AspectRatio != "21:9" || sent.Settings.Resolution != "1080p" {
			t.Fatalf("the 4.0 row spells the 21:9 word and must keep it, got %+v", sent.Settings)
		}
	})
	t.Run("kling 4.0 keeps 4:3", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":4,"size":"1112x834"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Settings struct {
				AspectRatio string `json:"aspect_ratio"`
				Resolution  string `json:"resolution"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if sent.Settings.AspectRatio != "4:3" || sent.Settings.Resolution != "720p" {
			t.Fatalf("the 4.0 row spells the 4:3 word and must keep it, got %+v", sent.Settings)
		}
	})
}

// Both video billing modes route: the mapping's mode only decides how the
// task will be priced, not whether the request can be served.
func TestVideoTokenCandidateIsRoutable(t *testing.T) {
	t.Run("per-second mapping", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		rig.priceVideo(t, 0.5, nil)
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&task).Error; err != nil {
			t.Fatalf("the accepted task must land as a row: %v", err)
		}
	})
	t.Run("per-million-tokens mapping", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-5-260128")
		// The token-priced table stays empty here: this case is about
		// routing through the billing gate, and a mapping that prices
		// nothing routes all the same.
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeVideoToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&task).Error; err != nil {
			t.Fatalf("the accepted task must land as a row: %v", err)
		}
	})
}

// The billing gate skips a mapping that prices some other quantity, with
// the reason on its attempt record; the request then lands on the
// per-second mapping. Left alone, that same mapping is a local refusal.
func TestVideoBillingModeGate(t *testing.T) {
	const wantReason = "candidate bills token; a video model's candidate must bill per second or per million tokens of video"
	t.Run("the token-priced mapping is skipped, the video one serves", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		rig.addVideoCandidate(t, "wan2.7-t2v", BillingModeVideo, 2)

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("the per-second mapping must serve, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("exactly one mapping must be submitted, hits=%d", rig.upstream.submitHits)
		}
		log := videoRequestLog(t, rig)
		if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, wantReason) {
			t.Fatalf("the billing refusal must land on its attempt record, got %v", log.AttemptsDetail)
		}
	})
	t.Run("only a token-priced mapping is refused locally", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		assertLocalRefusal(t, rig, w, wantReason)
	})
	t.Run("only an empty-mode mapping is refused locally as token", func(t *testing.T) {
		// The stored mode is left empty — the shape an unmigrated mapping
		// has — and the gate must read it as the token billing it settles
		// with, refusing with the same sentence an explicit token spells.
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", "").Error; err != nil {
			t.Fatalf("clear billing mode: %v", err)
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		assertLocalRefusal(t, rig, w, wantReason)
	})
}

// The ways a candidate chain can end with nothing served, and the one
// answer each gets: an upstream failure, a provider-level skip, or any
// other non-gate abandonment keeps the standing 502, a walk refused only by
// the gates gets the request-shaped 400, and a request budget spent first
// is still the budget answer.
func TestVideoChainTerminalPriority(t *testing.T) {
	t.Run("a refused candidate ahead of a failed upstream keeps the 502", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		// The rig's own mapping bills token, so the billing gate refuses it
		// without a dial; the broken upstream sits behind it.
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		var brokenHits atomic.Int32
		broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			brokenHits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"InternalError","message":"broken"}`))
		}))
		t.Cleanup(broken.Close)
		prevDS := isDashScopeBase
		isDashScopeBase = func(baseURL string) bool { return baseURL == rig.server.URL || baseURL == broken.URL }
		t.Cleanup(func() { isDashScopeBase = prevDS })
		brokenProvider := createProvider(t, rig.db, "video-broken", broken.URL)
		createProviderKey(t, rig.db, rig.svc.secrets, brokenProvider.ID, "sk-video-broken", "broken-key", 1, true)
		rig.addCandidateOnProvider(t, brokenProvider.ID, "wan2.7-t2v", BillingModeVideo, 2)

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("an upstream that was really tried must keep the 502, got %d %s", w.Code, w.Body.String())
		}
		if brokenHits.Load() != 1 {
			t.Fatalf("the broken upstream must have been dialled once, hits=%d", brokenHits.Load())
		}
		if log := videoRequestLog(t, rig); log.FailReason == nil || *log.FailReason != "all_candidates_failed" {
			t.Fatalf("the log row must keep the exhausted-chain reason, got %v", log.FailReason)
		}
	})
	t.Run("a refused candidate ahead of a provider dead end keeps the 502", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		// A provider without any key rows: the walk's dead end, behind the
		// refused mapping.
		keyless := createProvider(t, rig.db, "video-keyless", rig.server.URL)
		rig.addCandidateOnProvider(t, keyless.ID, "wan2.7-t2v", BillingModeVideo, 2)

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("a provider-level skip must keep the 502, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.submitHits != 0 {
			t.Fatalf("nothing may reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		if log := videoRequestLog(t, rig); log.FailReason == nil || *log.FailReason != "all_candidates_failed" {
			t.Fatalf("the log row must keep the exhausted-chain reason, got %v", log.FailReason)
		}
	})
	t.Run("a walk refused only by the gates answers 400", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		// A base none of the four dialects claim: the first gate refuses,
		// and with nothing dispatched and no provider skipped, the walk
		// ends as the caller's own request-shaped answer.
		prevDS := isDashScopeBase
		prevArk := isArkBase
		prevKling := isKlingBase
		prevMM := isMiniMaxBase
		isDashScopeBase = func(string) bool { return false }
		isArkBase = func(string) bool { return false }
		isKlingBase = func(string) bool { return false }
		isMiniMaxBase = func(string) bool { return false }
		t.Cleanup(func() {
			isDashScopeBase = prevDS
			isArkBase = prevArk
			isKlingBase = prevKling
			isMiniMaxBase = prevMM
		})
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		assertLocalRefusal(t, rig, w, "video tasks are served through the dashscope, ark, kling, and minimax native dialects in this build")
	})
	t.Run("a request budget spent first keeps the budget answer", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		rig.addVideoCandidate(t, "wan2.7-t2v", BillingModeVideo, 2)
		// One probe of walk budget: the first refusal spends it, and the
		// walk stops at the next candidate's gate with nothing dispatched.
		cfg := testGatewayConfig()
		cfg.MaxCandidateProbes = 1
		rig.svc = newSvcWithGateway(t, rig.db, cfg)

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusGatewayTimeout {
			t.Fatalf("a budget spent first must keep the budget answer, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.submitHits != 0 {
			t.Fatalf("nothing may reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		if log := videoRequestLog(t, rig); log.FailReason == nil || *log.FailReason != "request_budget_exhausted" {
			t.Fatalf("the log row must keep the budget reason, got %v", log.FailReason)
		}
	})
	// The request-shaped 400 needs the counts to vouch for the walk's whole
	// story. A candidate entered and abandoned for anything but a payload
	// refusal — a request that will not build, a provider whose breaker is
	// open, a wire the provider will not negotiate — leaves the counts
	// unequal, and that walk keeps the standing 502.
	t.Run("a refused candidate ahead of an unbuildable request keeps the 502", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		// A provider whose base URL cannot join into a dispatchable URL: the
		// candidate passes every gate and dies in the request build, before
		// anything is sent.
		badBase := "http://ba d"
		bad := createProvider(t, rig.db, "video-badurl", badBase)
		createProviderKey(t, rig.db, rig.svc.secrets, bad.ID, "sk-video-bad", "bad-key", 1, true)
		prevDS := isDashScopeBase
		isDashScopeBase = func(baseURL string) bool { return baseURL == rig.server.URL || baseURL == badBase }
		t.Cleanup(func() { isDashScopeBase = prevDS })
		rig.addCandidateOnProvider(t, bad.ID, "wan2.7-t2v", BillingModeVideo, 2)

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("a walk that tripped over an unbuildable request must keep the 502, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.submitHits != 0 {
			t.Fatalf("nothing may reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		log := videoRequestLog(t, rig)
		if log.FailReason == nil || *log.FailReason != "all_candidates_failed" {
			t.Fatalf("the log row must keep the exhausted-chain reason, got %v", log.FailReason)
		}
		if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, "build request") {
			t.Fatalf("the second candidate must have been skipped in the request build, got %v", log.AttemptsDetail)
		}
	})
	t.Run("a refused candidate ahead of an open circuit keeps the 502", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		p2 := createProvider(t, rig.db, "video-open", rig.server.URL)
		createProviderKey(t, rig.db, rig.svc.secrets, p2.ID, "sk-video-open", "open-key", 1, true)
		rig.addCandidateOnProvider(t, p2.ID, "wan2.7-t2v", BillingModeVideo, 2)
		// Open the provider's breaker before the request: the configured
		// threshold of consecutive booked faults, then the read-back that
		// says the record really is refusing.
		for i := 0; i < rig.svc.gateway.CircuitFailureThreshold; i++ {
			_, gen := rig.svc.breaker.Allow(p2.ID, 1)
			rig.svc.breaker.RecordFailure(p2.ID, gen)
		}
		if !rig.svc.breaker.IsOpen(p2.ID, 1) {
			t.Fatal("fixture bug: the breaker never opened, the walk would dispatch")
		}

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("a walk a provider's circuit refused must keep the 502, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.submitHits != 0 {
			t.Fatalf("nothing may reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		if log := videoRequestLog(t, rig); log.FailReason == nil || *log.FailReason != "all_candidates_failed" {
			t.Fatalf("the log row must keep the exhausted-chain reason, got %v", log.FailReason)
		}
	})
	t.Run("the message quotes the last refusal, not the first", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		// First walked mapping: refused by the billing gate. Second: billed
		// per second but outside its seconds range — refused by the seconds
		// gate. The answer quotes the walk's last refusal, and the refusal
		// is the gateway's judgment, not an upstream fault.
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		rig.addVideoCandidate(t, "wan2.7-t2v", BillingModeVideo, 2)
		var captured *Exchange
		prevHook := testHookHandleDone
		testHookHandleDone = func(rc *Exchange) { captured = rc }
		t.Cleanup(func() { testHookHandleDone = prevHook })

		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":20}`)
		assertLocalRefusal(t, rig, w, "wan2.7-t2v generates 2 to 15 second clips; 20 seconds is not one it can make")
		if strings.Contains(w.Body.String(), "candidate bills token") {
			t.Fatalf("the first candidate's refusal must not be the one quoted: %s", w.Body.String())
		}
		if captured == nil {
			t.Fatal("the end-of-handle hook never ran")
		}
		quoted := false
		for _, e := range captured.timeline.All() {
			if obs, ok := e.Record.(fact.DeliveryObserved); ok {
				quoted = true
				if obs.Fault != "gateway" {
					t.Fatalf("the local refusal must be faulted to the gateway side, got %q", obs.Fault)
				}
			}
		}
		if !quoted {
			t.Fatal("no delivery observation on the timeline; the request never settled")
		}
	})
}

// The reference gate: a first-frame model refuses a frameless ask, and a
// text-only model refuses a carried frame — both before anything is
// dialled, both answered as the request-shaped 400.
func TestVideoReferenceGate(t *testing.T) {
	t.Run("a first-frame model refuses a frameless ask", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-i2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		assertLocalRefusal(t, rig, w, "wan2.7-i2v generates video from a first frame image; the request carries none")
	})
	t.Run("a text-only model refuses a carried frame", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","input_reference":{"image_url":"https://example.test/first.png"}}`)
		assertLocalRefusal(t, rig, w, "wan2.7-t2v generates video from text only; the request carries a reference image")
	})
	t.Run("an empty reference object is no reference", func(t *testing.T) {
		// A reference that arrived carrying no image is the text generation
		// it is on every dialect's wire, so the first-frame model refuses it
		// exactly like a frameless ask.
		rig := newVideoRig(t, "wan2.7-i2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","input_reference":{}}`)
		assertLocalRefusal(t, rig, w, "wan2.7-i2v generates video from a first frame image; the request carries none")
	})
}

// TestDashScopeSlotsE2E drives the wan3.0 slot vocabulary end to end: the
// orders the row's exclusivity allows reach the fake upstream in the
// official shapes, a completed order settles by observation, and the
// smart-duration order rides its sentinel verbatim.
func TestDashScopeSlotsE2E(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":5}}`,
	}
	rig.upstream.tasks["up-task-3"] = []string{
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":9}}`,
	}

	// Order one: the tail frame and the seed ride the official shapes —
	// a one-entry media array, the seed verbatim, the standing watermark
	// false, and no ratio (the frame decides the aspect).
	_, w := rig.submit(t, `{"model":"video-model","prompt":"a cat","last_frame":{"image_url":"https://example.test/last.png"},"seed":42}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	var sent map[string]any
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body is not JSON: %v", err)
	}
	input := sent["input"].(map[string]any)
	media := input["media"].([]any)
	if len(media) != 1 {
		t.Fatalf("the tail frame must ride a one-entry media array, got %v", media)
	}
	entry := media[0].(map[string]any)
	if entry["type"] != "last_frame" || entry["url"] != "https://example.test/last.png" {
		t.Fatalf("the media entry shape is wrong: %v", entry)
	}
	params := sent["parameters"].(map[string]any)
	if params["seed"] != float64(42) || params["watermark"] != false || params["duration"] != float64(4) {
		t.Fatalf("the parameters are wrong: %v", params)
	}
	if _, ok := params["ratio"]; ok {
		t.Fatal("a submit whose frame decides the aspect must not state a ratio")
	}

	// Order two: the three reference kinds compose freely, in the order
	// the page lists its types.
	_, w = rig.submit(t, `{"model":"video-model","prompt":"a cat",
		"reference_images":[{"image_url":"https://example.test/1.png"},{"image_url":"https://example.test/2.png"}],
		"reference_videos":[{"video_url":"https://example.test/v.mp4"}],
		"reference_audios":[{"audio_url":"https://example.test/a.wav"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("reference submit status = %d, body %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body is not JSON: %v", err)
	}
	input = sent["input"].(map[string]any)
	media = input["media"].([]any)
	wantTypes := []any{"reference_image", "reference_image", "reference_video", "reference_audio"}
	for i, entry := range media {
		if entry.(map[string]any)["type"] != wantTypes[i] {
			t.Fatalf("media entry %d = %v, want %v", i, entry, wantTypes[i])
		}
	}
	params = sent["parameters"].(map[string]any)
	if _, ok := params["seed"]; ok {
		t.Fatal("an omitted seed must stay absent")
	}

	// Order three, the smart-duration one: the sentinel rides verbatim
	// and the text submit states the aspect no media decides.
	_, w = rig.submit(t, `{"model":"video-model","prompt":"a cat","seconds":-1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("smart submit status = %d, body %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body is not JSON: %v", err)
	}
	if got := sent["parameters"].(map[string]any)["duration"]; got != float64(-1) {
		t.Fatalf("the sentinel must ride verbatim, got %v", got)
	}
	if _, ok := sent["input"].(map[string]any)["media"]; ok {
		t.Fatal("a text submit carries no media array")
	}
	var created struct {
		ID      string `json:"id"`
		Seconds string `json:"seconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Seconds != "-1" {
		t.Fatalf("the job resource must echo the ask, got %v err=%v", created.Seconds, err)
	}
	smartID := created.ID

	// Order one completes and settles by observation: five observed
	// seconds at the 0.5 rate, billed once.
	w = rig.poll(t, rig.key, mustJobID(t, rig, 1))
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the first order must be completed, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 2_500_000 {
		t.Fatalf("observed seconds must settle once, spent=%d", spent)
	}
	// The smart order settles the same way, on its own observation.
	w = rig.poll(t, rig.key, smartID)
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the smart order must be completed, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 2_500_000+4_500_000 {
		t.Fatalf("the smart order must settle at its observed length, spent=%d", spent)
	}
}

// mustJobID reads the job id of the Nth submit order out of the log: the
// orders share one request-log table and the rig mints ids in submit
// order.
func mustJobID(t *testing.T, rig *videoRig, n int) string {
	t.Helper()
	var rows []VideoTask
	if err := rig.db.Model(&VideoTask{}).Order("created_at ASC, id ASC").Limit(n).Find(&rows).Error; err != nil {
		t.Fatalf("read tasks: %v", err)
	}
	if len(rows) < n {
		t.Fatalf("task row %d missing, have %d", n, len(rows))
	}
	return rows[n-1].ID
}

// TestSmartDurationReserve pins the sentinel's billing floor end to end:
// the reservation prices the routed row's longest documented clip —
// wan3.0's thirty seconds, the ark 2.5 row's the same — while the wire
// ask rides as -1 and the bill itself is decided by the observed length.
func TestSmartDurationReserve(t *testing.T) {
	t.Run("the wan3.0 row", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":12}}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"smart","seconds":-1}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("provider_task_id = ?", "up-task-1").First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.Seconds != -1 {
			t.Fatalf("the row must keep the ask verbatim, got %d", task.Seconds)
		}
		if task.EstimatedMicros != 15_000_000 {
			t.Fatalf("the reservation must price the row's longest clip (30 × 0.5), got %d", task.EstimatedMicros)
		}
		rig.poll(t, rig.key, task.ID) // SUCCEEDED → settle
		if spent := rig.keySpent(t); spent != 6_000_000 {
			t.Fatalf("the bill must read the observed length (12 × 0.5), spent=%d", spent)
		}
	})
	t.Run("the ark 2.0 row", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.arkTasks["ark-task-1"] = []string{
			`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":9}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"smart","seconds":-1}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("provider_task_id = ?", "ark-task-1").First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.EstimatedMicros != 7_500_000 {
			t.Fatalf("the 2.0 reservation must price its longest clip (15 × 0.5), got %d", task.EstimatedMicros)
		}
		rig.poll(t, rig.key, task.ID)
		if spent := rig.keySpent(t); spent != 4_500_000 {
			t.Fatalf("the bill must read the observed length (9 × 0.5), spent=%d", spent)
		}
	})
	t.Run("the ark 2.5 row", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-5-251028")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.arkTasks["ark-task-1"] = []string{
			`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":12}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"smart","seconds":-1}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent map[string]any
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body is not JSON: %v", err)
		}
		if got := sent["duration"]; got != float64(-1) {
			t.Fatalf("the sentinel must ride the ark wire verbatim, got %v", got)
		}
		var task VideoTask
		if err := rig.db.Where("provider_task_id = ?", "ark-task-1").First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.Seconds != -1 {
			t.Fatalf("the row must keep the ask verbatim, got %d", task.Seconds)
		}
		if task.EstimatedMicros != 15_000_000 {
			t.Fatalf("the reservation must price the ark row's longest clip (30 × 0.5), got %d", task.EstimatedMicros)
		}
		rig.poll(t, rig.key, task.ID) // SUCCEEDED → settle
		if spent := rig.keySpent(t); spent != 6_000_000 {
			t.Fatalf("the bill must read the observed length (12 × 0.5), spent=%d", spent)
		}
	})
}

// TestSmartDurationRefusal pins the sentinel's per-model judgment: a row
// that does not document the smart duration — and a name no table lists —
// refuses the candidate locally with the sentinel's own sentence, before
// anything is dialled.
func TestSmartDurationRefusal(t *testing.T) {
	for _, tc := range []struct{ model, wantWords string }{
		{"wan2.7-t2v", "wan2.7-t2v does not support the smart duration; seconds -1 is not a length it can make"},
		{"wan2.6-t2v", "wan2.6-t2v does not support the smart duration; seconds -1 is not a length it can make"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			rig := newVideoRig(t, tc.model)
			if strings.HasPrefix(tc.model, "doubao-") {
				prevArk := isArkBase
				isArkBase = func(baseURL string) bool { return baseURL == rig.server.URL }
				prevDS := isDashScopeBase
				isDashScopeBase = func(string) bool { return false }
				t.Cleanup(func() { isArkBase = prevArk; isDashScopeBase = prevDS })
			}
			_, w := rig.submit(t, `{"model":"video-model","prompt":"smart","seconds":-1}`)
			assertLocalRefusal(t, rig, w, tc.wantWords)
			log := videoRequestLog(t, rig)
			if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, tc.wantWords) {
				t.Fatalf("the refusal must land on the attempt record, got %v", log.AttemptsDetail)
			}
		})
	}
}

// TestArkAudioOnlyRefusal pins the seedance 2.0 family's audio-alone
// rule end to end: the row's page answers that reference audios ride
// only beside a reference image or clip, so an audio-only submit refuses
// the candidate locally with the page's own sentence — while the 2.5
// series, whose page allows the audios alone, submits the same ask, and
// the 2.0 row takes its audios beside a reference image.
func TestArkAudioOnlyRefusal(t *testing.T) {
	t.Run("a 2.0 row refuses audios alone", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p",
			"reference_audios":[{"audio_url":"https://example.test/a.wav"}]}`)
		want := "doubao-seedance-2-0-260128 takes reference audios only beside a reference image or video; audios alone are not an input it accepts"
		assertLocalRefusal(t, rig, w, want)
		log := videoRequestLog(t, rig)
		if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, want) {
			t.Fatalf("the refusal must land on the attempt record, got %v", log.AttemptsDetail)
		}
	})
	t.Run("the same row takes audios beside a reference image", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p",
			"reference_images":[{"image_url":"https://example.test/r.png"}],
			"reference_audios":[{"audio_url":"https://example.test/a.wav"}]}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Content []struct {
				Type     string `json:"type"`
				Role     string `json:"role"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
				AudioURL *struct {
					URL string `json:"url"`
				} `json:"audio_url"`
			} `json:"content"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if len(sent.Content) != 3 || sent.Content[1].Role != "reference_image" ||
			sent.Content[1].ImageURL == nil || sent.Content[1].ImageURL.URL != "https://example.test/r.png" ||
			sent.Content[2].Role != "reference_audio" ||
			sent.Content[2].AudioURL == nil || sent.Content[2].AudioURL.URL != "https://example.test/a.wav" {
			t.Fatalf("the paired submit must ride both roles in order: %s", rig.upstream.lastSubmitBody)
		}
	})
	t.Run("the 2.5 series submits audios alone", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-5-251028")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p",
			"reference_audios":[{"audio_url":"https://example.test/a.wav"}]}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent struct {
			Content []struct {
				Type     string `json:"type"`
				Role     string `json:"role"`
				AudioURL *struct {
					URL string `json:"url"`
				} `json:"audio_url"`
			} `json:"content"`
			Ratio string `json:"ratio"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if len(sent.Content) != 2 || sent.Content[1].Role != "reference_audio" ||
			sent.Content[1].AudioURL == nil || sent.Content[1].AudioURL.URL != "https://example.test/a.wav" {
			t.Fatalf("the audio-only submit must ride the audio role: %s", rig.upstream.lastSubmitBody)
		}
		// Audio alone decides no aspect: the mapped ratio of the ask's
		// size still rides.
		if sent.Ratio != "9:16" {
			t.Fatalf("an audio-only submit must state its ratio, got %q", sent.Ratio)
		}
	})
}

// TestArkSlotsE2E drives the ark slot-and-parameter vocabulary end to
// end on the seedance 2.5 row: the tail frame and the two knobs ride the
// official shapes, the three reference kinds compose in the order the
// page lists its types, and both orders settle by observation.
func TestArkSlotsE2E(t *testing.T) {
	rig := newVideoArkRig(t, "doubao-seedance-2-5-251028")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.arkTasks["ark-task-1"] = []string{
		`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":12}`,
	}
	rig.upstream.arkTasks["ark-task-2"] = []string{
		`{"id":"ark-task-2","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":6}`,
	}

	// Order one: the tail frame, the watermark on, the audio off, and the
	// smart-duration sentinel — the frame decides the aspect, so no ratio
	// rides, and the reservation prices the row's longest clip.
	_, w := rig.submit(t, `{"model":"video-model","prompt":"a cat",
		"last_frame":{"image_url":"https://example.test/last.png"},
		"watermark":true,"generate_audio":false,"seconds":-1}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	var sent struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
		Resolution    string `json:"resolution"`
		Ratio         string `json:"ratio"`
		Duration      int    `json:"duration"`
		Watermark     *bool  `json:"watermark"`
		GenerateAudio *bool  `json:"generate_audio"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body is not JSON: %v", err)
	}
	if len(sent.Content) != 2 || sent.Content[0].Type != "text" || sent.Content[1].Role != "last_frame" ||
		sent.Content[1].ImageURL == nil || sent.Content[1].ImageURL.URL != "https://example.test/last.png" {
		t.Fatalf("the tail frame must ride the official item shape: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Watermark == nil || !*sent.Watermark {
		t.Fatalf("watermark true must ride the wire: %s", rig.upstream.lastSubmitBody)
	}
	if sent.GenerateAudio == nil || *sent.GenerateAudio {
		t.Fatalf("generate_audio false must ride the wire: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Duration != -1 || sent.Resolution != "720p" || sent.Ratio != "" {
		t.Fatalf("knobs wrong: duration=%d resolution=%s ratio=%q (%s)", sent.Duration, sent.Resolution, sent.Ratio, rig.upstream.lastSubmitBody)
	}
	var created struct {
		ID      string `json:"id"`
		Seconds string `json:"seconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Seconds != "-1" {
		t.Fatalf("the job resource must echo the ask, got %v err=%v", created.Seconds, err)
	}
	var task VideoTask
	if err := rig.db.Where("provider_task_id = ?", "ark-task-1").First(&task).Error; err != nil {
		t.Fatalf("task row missing: %v", err)
	}
	if task.EstimatedMicros != 15_000_000 {
		t.Fatalf("the smart order's reservation must price the row's longest clip (30 × 0.5), got %d", task.EstimatedMicros)
	}

	// Order two: the three reference kinds compose, in the order the page
	// lists its types, under the standing watermark false and the silent
	// audio default.
	_, w = rig.submit(t, `{"model":"video-model","prompt":"a cat",
		"reference_images":[{"image_url":"https://example.test/1.png"},{"image_url":"https://example.test/2.png"}],
		"reference_videos":[{"video_url":"https://example.test/ref.mp4"}],
		"reference_audios":[{"audio_url":"https://example.test/a.wav"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("reference submit status = %d, body %s", w.Code, w.Body.String())
	}
	var refs struct {
		Content []struct {
			Type     string `json:"type"`
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
			VideoURL *struct {
				URL string `json:"url"`
			} `json:"video_url"`
			AudioURL *struct {
				URL string `json:"url"`
			} `json:"audio_url"`
		} `json:"content"`
		Ratio         string `json:"ratio"`
		Watermark     *bool  `json:"watermark"`
		GenerateAudio *bool  `json:"generate_audio"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &refs); err != nil {
		t.Fatalf("reference submit body: %v", err)
	}
	if len(refs.Content) != 5 {
		t.Fatalf("the reference submit must carry text plus four media items: %s", rig.upstream.lastSubmitBody)
	}
	if refs.Content[1].Role != "reference_image" || refs.Content[1].ImageURL == nil || refs.Content[1].ImageURL.URL != "https://example.test/1.png" ||
		refs.Content[2].Role != "reference_image" || refs.Content[2].ImageURL == nil || refs.Content[2].ImageURL.URL != "https://example.test/2.png" ||
		refs.Content[3].Role != "reference_video" || refs.Content[3].VideoURL == nil || refs.Content[3].VideoURL.URL != "https://example.test/ref.mp4" ||
		refs.Content[4].Role != "reference_audio" || refs.Content[4].AudioURL == nil || refs.Content[4].AudioURL.URL != "https://example.test/a.wav" {
		t.Fatalf("the reference items must ride the official roles in order: %s", rig.upstream.lastSubmitBody)
	}
	if refs.Ratio != "" || refs.Watermark == nil || *refs.Watermark || refs.GenerateAudio != nil {
		t.Fatalf("the reference knobs are wrong: ratio=%q watermark=%v audio=%v (%s)", refs.Ratio, refs.Watermark, refs.GenerateAudio, rig.upstream.lastSubmitBody)
	}

	// Both orders settle by observation, each once: twelve observed
	// seconds, then six, at the 0.5 rate.
	w = rig.poll(t, rig.key, mustJobID(t, rig, 1))
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the first order must be completed, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 6_000_000 {
		t.Fatalf("the first order must settle at its observed length, spent=%d", spent)
	}
	w = rig.poll(t, rig.key, mustJobID(t, rig, 2))
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the second order must be completed, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 6_000_000+3_000_000 {
		t.Fatalf("the second order must settle at its observed length, spent=%d", spent)
	}
}

// TestVideoGateMediaLimitsLeftToUpstream pins the judgment's edge: the
// official per-media limits that are not counts or exclusivity — a
// reference clip's duration, a file's size — are the upstream's to cut.
// The gate assembles and submits the oversized ask, and the refusal the
// caller sees is the upstream's own failure, never a gateway-local one.
func TestVideoGateMediaLimitsLeftToUpstream(t *testing.T) {
	t.Run("a wan reference clip beyond the documented length", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.upstream.submits = []string{`{"code":"InvalidParameter","message":"reference video duration exceeds the limit"}`}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p",
			"reference_videos":[{"video_url":"https://example.test/twenty-seconds.mp4"}]}`)
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the oversized reference must reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		if !strings.Contains(string(rig.upstream.lastSubmitBody), "https://example.test/twenty-seconds.mp4") {
			t.Fatalf("the reference clip must ride the submit whole: %s", rig.upstream.lastSubmitBody)
		}
		// The upstream's refusal is the existing upstream-failure semantics —
		// the kernel's own wording of the upstream status, never a
		// gateway-local slot refusal.
		if !strings.Contains(w.Body.String(), "upstream returned status 400") {
			t.Fatalf("the caller face must be the upstream failure, got %d %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "no_route_supports_request") {
			t.Fatalf("the gate must not intercept a media-limit ask, got %s", w.Body.String())
		}
	})
	t.Run("an ark reference clip beyond the documented length", func(t *testing.T) {
		// The ark pages carry the same shape of edge — a clip's own
		// length, the total across clips — and the same reading: a URL
		// the gateway cannot measure is the upstream's to cut.
		rig := newVideoArkRig(t, "doubao-seedance-2-5-251028")
		rig.upstream.submits = []string{`{"error":{"code":"InvalidParameter","message":"reference video duration exceeds the limit"}}`}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p",
			"reference_videos":[{"video_url":"https://example.test/forty-seconds.mp4"}]}`)
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the oversized reference must reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		if !strings.Contains(string(rig.upstream.lastSubmitBody), "https://example.test/forty-seconds.mp4") {
			t.Fatalf("the reference clip must ride the submit whole: %s", rig.upstream.lastSubmitBody)
		}
		if !strings.Contains(w.Body.String(), "upstream returned status 400") {
			t.Fatalf("the caller face must be the upstream failure, got %d %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "no_route_supports_request") {
			t.Fatalf("the gate must not intercept a media-limit ask, got %s", w.Body.String())
		}
	})
	t.Run("a minimax reference clip beyond the documented length", func(t *testing.T) {
		// The H3 pages carry the same shape of edge — a clip's own [2,15]
		// seconds and the fifteen-second total across clips — and the same
		// reading: a URL the gateway cannot measure is the upstream's to
		// cut. The counts and the exclusivity are the gateway's judgment
		// and passed here; the length is not.
		rig := newVideoMiniMaxRig(t, "MiniMax-H3-Lite")
		rig.upstream.minimaxSubmits = []string{
			`{"type":"error","error":{"type":"bad_request_error","message":"reference video duration exceeds the limit","http_code":"400"},"request_id":"r-1"}`,
		}
		rig.upstream.minimaxSubmitStatus = http.StatusBadRequest
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p",
			"reference_videos":[{"video_url":"https://example.test/twenty-seconds.mp4"}]}`)
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the oversized reference must reach the upstream, hits=%d", rig.upstream.submitHits)
		}
		if !strings.Contains(string(rig.upstream.lastSubmitBody), "https://example.test/twenty-seconds.mp4") {
			t.Fatalf("the reference clip must ride the submit whole: %s", rig.upstream.lastSubmitBody)
		}
		// This vendor carries refusals as real statuses, so the caller
		// face is the status itself — the same surface every minimax
		// refusal takes — never a gateway-local slot refusal.
		if !strings.Contains(w.Body.String(), "400") {
			t.Fatalf("the caller face must be the upstream failure, got %d %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "no_route_supports_request") {
			t.Fatalf("the gate must not intercept a media-limit ask, got %s", w.Body.String())
		}
	})
}

// TestVideoSlotAndParamRefusalsReachTheAttemptRecord: the slot and
// parameter verdicts travel the same attempt record the sentinel's does —
// the caller sees the sentence and the audit row keeps it.
func TestVideoSlotAndParamRefusalsReachTheAttemptRecord(t *testing.T) {
	cases := []struct{ name, body, wantWords string }{
		{"a slot refusal", `{"model":"video-model","prompt":"p","last_frame":{"image_url":"https://example.test/last.png"}}`, "wan2.7-t2v takes no last_frame slot"},
		{"a parameter refusal", `{"model":"video-model","prompt":"p","generate_audio":false}`, "wan2.7-t2v takes no generate_audio parameter"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoRig(t, "wan2.7-t2v")
			_, w := rig.submit(t, tc.body)
			assertLocalRefusal(t, rig, w, tc.wantWords)
			log := videoRequestLog(t, rig)
			if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, tc.wantWords) {
				t.Fatalf("the refusal must land on the attempt record, got %v", log.AttemptsDetail)
			}
		})
	}
}

// TestKlingHDR drives the HDR knob end to end: the 4.0 row's page bounds
// the dynamic range to its two large tiers, so a 720p ask carrying HDR
// refuses the candidate locally in the official bound's own words, the
// 1080p ask rides settings.dynamic_range=hdr, false and omitted keep the
// standing body, and the rows whose pages spell no dynamic_range field
// refuse the ask at the parameter gate.
func TestKlingHDR(t *testing.T) {
	t.Run("720p with HDR refuses the candidate", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","hdr":true}`)
		want := "kling-4.0 supports HDR only on the 1080P and 4K tiers; 720P video is a tier its page leaves out of HDR"
		assertLocalRefusal(t, rig, w, want)
		if spent := rig.keySpent(t); spent != 0 {
			t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
		}
		log := videoRequestLog(t, rig)
		if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, want) {
			t.Fatalf("the refusal must land on the attempt record, got %v", log.AttemptsDetail)
		}
	})
	t.Run("an explicit 720p size with HDR refuses too", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","size":"1280x720","hdr":true}`)
		assertLocalRefusal(t, rig, w, "720P video is a tier its page leaves out of HDR")
	})
	t.Run("1080p carries HDR onto the wire", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.klingTasks["kling-task-1"] = []string{
			`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":"4"}]}]}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","size":"1920x1080","hdr":true}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastSubmitPath != "/text-to-video/kling-4.0" {
			t.Fatalf("submit path = %q, want the version-in-path route", rig.upstream.lastSubmitPath)
		}
		var sent struct {
			Settings struct {
				Resolution   string `json:"resolution"`
				AspectRatio  string `json:"aspect_ratio"`
				Duration     int    `json:"duration"`
				DynamicRange string `json:"dynamic_range"`
			} `json:"settings"`
			Options any `json:"options"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		if sent.Settings.Resolution != "1080p" || sent.Settings.DynamicRange != "hdr" || sent.Settings.Duration != 4 || sent.Settings.AspectRatio != "16:9" {
			t.Fatalf("settings wrong: %s", rig.upstream.lastSubmitBody)
		}
		if sent.Options != nil {
			t.Fatalf("a submit without the watermark knob must keep the options block out: %s", rig.upstream.lastSubmitBody)
		}
		w = rig.poll(t, rig.key, jobIDOf(t, w))
		if !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("the task must complete: %s", w.Body.String())
		}
		if spent := rig.keySpent(t); spent != 2_000_000 {
			t.Fatalf("4s at 0.5 must settle 2,000,000, spent=%d", spent)
		}
	})
	t.Run("false and omitted keep the knob off the wire", func(t *testing.T) {
		for _, tc := range []struct{ name, body string }{
			{"omitted", `{"model":"video-model","prompt":"p","size":"1920x1080"}`},
			{"explicit false", `{"model":"video-model","prompt":"p","size":"1920x1080","hdr":false}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rig := newVideoKlingRig(t, "kling-4.0")
				_, w := rig.submit(t, tc.body)
				if w.Code != http.StatusOK {
					t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
				}
				var sent struct {
					Settings struct {
						DynamicRange string `json:"dynamic_range"`
					} `json:"settings"`
				}
				if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
					t.Fatalf("submit body: %v", err)
				}
				if sent.Settings.DynamicRange != "" {
					t.Fatalf("a default HDR ask must keep dynamic_range out: %s", rig.upstream.lastSubmitBody)
				}
			})
		}
	})
	t.Run("rows without the knob refuse the ask", func(t *testing.T) {
		for _, tc := range []struct{ model, wantWords string }{
			{"kling-4.0-flash", "kling-4.0-flash takes no hdr parameter"},
			{"kling-3.0", "kling-3.0 takes no hdr parameter"},
		} {
			t.Run(tc.model, func(t *testing.T) {
				rig := newVideoKlingRig(t, tc.model)
				_, w := rig.submit(t, `{"model":"video-model","prompt":"p","hdr":true}`)
				assertLocalRefusal(t, rig, w, tc.wantWords)
			})
		}
	})
}

// TestKlingWatermark drives the watermark knob end to end: an explicit
// true rides the options block the pages spell — watermark_info.enabled —
// on every kling row, and false and omitted keep the options block out
// exactly as the start always rode, callback and external-id knobs
// staying out with it.
func TestKlingWatermark(t *testing.T) {
	type submitShape struct {
		Settings map[string]any `json:"settings"`
		Options  *struct {
			CallbackURL    any `json:"callback_url"`
			ExternalTaskID any `json:"external_task_id"`
			WatermarkInfo  *struct {
				Enabled *bool `json:"enabled"`
			} `json:"watermark_info"`
		} `json:"options"`
	}
	decode := func(t *testing.T, rig *videoRig) submitShape {
		t.Helper()
		var sent submitShape
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		return sent
	}

	t.Run("true rides the options block", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","watermark":true}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		sent := decode(t, rig)
		if sent.Options == nil || sent.Options.WatermarkInfo == nil || sent.Options.WatermarkInfo.Enabled == nil || !*sent.Options.WatermarkInfo.Enabled {
			t.Fatalf("watermark true must ride options.watermark_info.enabled: %s", rig.upstream.lastSubmitBody)
		}
		if sent.Options.CallbackURL != nil || sent.Options.ExternalTaskID != nil {
			t.Fatalf("the other options knobs must stay out: %s", rig.upstream.lastSubmitBody)
		}
	})
	t.Run("false keeps the options block out", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","watermark":false}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		if sent := decode(t, rig); sent.Options != nil {
			t.Fatalf("watermark false must keep the options block out: %s", rig.upstream.lastSubmitBody)
		}
	})
	t.Run("omitted keeps the options block out", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-3.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		if sent := decode(t, rig); sent.Options != nil {
			t.Fatalf("an omitted watermark must keep the options block out: %s", rig.upstream.lastSubmitBody)
		}
	})
	t.Run("the 3.0 row rides it too", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-3.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","watermark":true}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		sent := decode(t, rig)
		if sent.Options == nil || sent.Options.WatermarkInfo == nil || sent.Options.WatermarkInfo.Enabled == nil || !*sent.Options.WatermarkInfo.Enabled {
			t.Fatalf("the 3.0 row's watermark true must ride the options block: %s", rig.upstream.lastSubmitBody)
		}
	})
}

// TestKlingParamRefusal drives the kling rows' parameter judgment end to
// end: no kling page spells an audio switch, a seed, a negative prompt,
// or the smart duration, so each non-default ask refuses the candidate
// locally with the row's own sentence — while the audio default's own
// restatement rides exactly as silence always has.
func TestKlingParamRefusal(t *testing.T) {
	for _, tc := range []struct{ name, body, wantWords string }{
		{
			name:      "generate_audio false",
			body:      `{"model":"video-model","prompt":"p","generate_audio":false}`,
			wantWords: "kling-4.0 takes no generate_audio parameter",
		},
		{
			name:      "seed",
			body:      `{"model":"video-model","prompt":"p","seed":42}`,
			wantWords: "kling-4.0 takes no seed parameter",
		},
		{
			name:      "negative_prompt",
			body:      `{"model":"video-model","prompt":"p","negative_prompt":"blurry"}`,
			wantWords: "kling-4.0 takes no negative_prompt parameter",
		},
		{
			name:      "the smart duration",
			body:      `{"model":"video-model","prompt":"p","seconds":-1}`,
			wantWords: "kling-4.0 does not support the smart duration; seconds -1 is not a length it can make",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoKlingRig(t, "kling-4.0")
			_, w := rig.submit(t, tc.body)
			assertLocalRefusal(t, rig, w, tc.wantWords)
			if spent := rig.keySpent(t); spent != 0 {
				t.Fatalf("a refused submit must bill nothing, spent=%d", spent)
			}
			log := videoRequestLog(t, rig)
			if log.AttemptsDetail == nil || !strings.Contains(*log.AttemptsDetail, tc.wantWords) {
				t.Fatalf("the refusal must land on the attempt record, got %v", log.AttemptsDetail)
			}
		})
	}
	t.Run("an explicit generate_audio true is the default's restatement and rides", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-4.0")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","generate_audio":true}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		var sent map[string]any
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
			t.Fatalf("submit body: %v", err)
		}
		if _, ok := sent["generate_audio"]; ok {
			t.Fatalf("an explicit true must ride silent exactly as an omitted one: %s", rig.upstream.lastSubmitBody)
		}
	})
}

// TestKlingSlotsE2E drives the 4.0 row's multi-keyframe vocabulary end to
// end: one order carrying the first frame, two ordered middle frames, the
// tail frame, HDR and the watermark rides the image route with its
// contents[] in the order the vendor's page pins — prompt, first frame,
// the middle run in play order, the tail — the settings block stating the
// 1080p tier's dynamic range and no aspect for the frames to decide, and
// the order settles by observation once.
func TestKlingSlotsE2E(t *testing.T) {
	rig := newVideoKlingRig(t, "kling-4.0")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.klingTasks["kling-task-1"] = []string{
		`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":"6"}]}]}`,
	}
	rig.upstream.media["/media/v.mp4"] = "kling-mp4-bytes"

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a cat walks, turns, and leaves",
		"size":"1920x1080","seconds":6,
		"first_frame":{"image_url":"https://example.test/first.png"},
		"middle_frames":[{"image_url":"https://example.test/m1.png"},{"image_url":"https://example.test/m2.png"}],
		"last_frame":{"image_url":"https://example.test/last.png"},
		"hdr":true,"watermark":true}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	if rig.upstream.lastSubmitPath != "/image-to-video/kling-4.0" {
		t.Fatalf("a frame-carrying submit must ride the image-to-video route, got %q", rig.upstream.lastSubmitPath)
	}
	var sent struct {
		Contents []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"contents"`
		Settings struct {
			Resolution   string `json:"resolution"`
			AspectRatio  string `json:"aspect_ratio"`
			Duration     int    `json:"duration"`
			DynamicRange string `json:"dynamic_range"`
		} `json:"settings"`
		Options *struct {
			WatermarkInfo *struct {
				Enabled *bool `json:"enabled"`
			} `json:"watermark_info"`
		} `json:"options"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	wantTypes := []string{"prompt", "first_frame", "middle_frame", "middle_frame", "last_frame"}
	wantURLs := []string{"", "https://example.test/first.png", "https://example.test/m1.png", "https://example.test/m2.png", "https://example.test/last.png"}
	if len(sent.Contents) != len(wantTypes) {
		t.Fatalf("contents length = %d, want %d: %s", len(sent.Contents), len(wantTypes), rig.upstream.lastSubmitBody)
	}
	for i := range sent.Contents {
		if sent.Contents[i].Type != wantTypes[i] || sent.Contents[i].URL != wantURLs[i] {
			t.Fatalf("contents[%d] = %s/%s, want %s/%s: %s", i, sent.Contents[i].Type, sent.Contents[i].URL, wantTypes[i], wantURLs[i], rig.upstream.lastSubmitBody)
		}
	}
	if sent.Contents[0].Text != "a cat walks, turns, and leaves" {
		t.Fatalf("the prompt must ride the first contents entry: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Settings.Resolution != "1080p" || sent.Settings.DynamicRange != "hdr" || sent.Settings.Duration != 6 || sent.Settings.AspectRatio != "" {
		t.Fatalf("settings wrong: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Options == nil || sent.Options.WatermarkInfo == nil || sent.Options.WatermarkInfo.Enabled == nil || !*sent.Options.WatermarkInfo.Enabled {
		t.Fatalf("watermark true must ride options.watermark_info.enabled: %s", rig.upstream.lastSubmitBody)
	}

	// The delivered clip settles the order: six observed seconds at the
	// 0.5 rate, billed once, and the content proxy serves the clip.
	w = rig.poll(t, rig.key, jobIDOf(t, w))
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the order must complete: %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 3_000_000 {
		t.Fatalf("6s at 0.5 must settle 3,000,000, spent=%d", spent)
	}
	if w := rig.content(t, mustJobID(t, rig, 1)); w.Code != http.StatusOK || w.Body.String() != "kling-mp4-bytes" {
		t.Fatalf("content proxy wrong: %d %q", w.Code, w.Body.String())
	}
}

// TestMiniMaxSlotsE2E drives the H3 family's declared vocabulary end to
// end on the Lite row: the first-and-last-frame scene rides its two
// image_url items under their roles with the two knobs on the wire, the
// multimodal-reference scene rides pictures, clip, and audio in the page's
// own order under its roles, and the two settlements read the input side —
// a frames-only task keeps the output path, while a reference-clip task
// bills the metered total and the pictures past the row's free quota.
func TestMiniMaxSlotsE2E(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3-Lite")
	rig.priceVideo(t, 0.5, nil)
	// The frames order answers plain output usage; the reference order
	// answers the metering shape — three input seconds, six output, six
	// pictures taken, one past the five-picture free quota.
	rig.upstream.minimaxTasks["mm-task-1"] = []string{
		`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"},"duration":6,"usage":{"total_seconds":6,"input_seconds":0,"output_seconds":6,"input_image_count":2}}}`,
	}
	rig.upstream.minimaxTasks["mm-task-2"] = []string{
		`{"task":{"id":"mm-task-2","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"},"duration":6,"usage":{"total_seconds":9,"input_seconds":3,"output_seconds":6,"input_image_count":6}}}`,
	}

	// Order one — the first-and-last scene with both knobs chosen: the
	// wire carries the two frames under their roles, the watermark on, the
	// audio off, and no ratio (the media decides the aspect).
	_, w := rig.submit(t, `{"model":"video-model","prompt":"a cat wakes and stretches",
		"first_frame":{"image_url":"https://example.test/first.png"},
		"last_frame":{"image_url":"https://example.test/last.png"},
		"watermark":true,"generate_audio":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	var sent struct {
		Model   string `json:"model"`
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
		Resolution    string `json:"resolution"`
		Ratio         string `json:"ratio"`
		Duration      int    `json:"duration"`
		Watermark     *bool  `json:"aigc_watermark"`
		GenerateAudio *bool  `json:"generate_audio"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &sent); err != nil {
		t.Fatalf("submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	if len(sent.Content) != 3 || sent.Content[0].Type != "text" ||
		sent.Content[1].Role != "first_frame" || sent.Content[1].ImageURL == nil || sent.Content[1].ImageURL.URL != "https://example.test/first.png" ||
		sent.Content[2].Role != "last_frame" || sent.Content[2].ImageURL == nil || sent.Content[2].ImageURL.URL != "https://example.test/last.png" {
		t.Fatalf("the frames must ride the official item shapes in order: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Watermark == nil || !*sent.Watermark {
		t.Fatalf("watermark true must ride aigc_watermark: %s", rig.upstream.lastSubmitBody)
	}
	if sent.GenerateAudio == nil || *sent.GenerateAudio {
		t.Fatalf("generate_audio false must ride the wire: %s", rig.upstream.lastSubmitBody)
	}
	if sent.Ratio != "" || sent.Resolution != "768P" || sent.Duration != 4 {
		t.Fatalf("knobs wrong: ratio=%q resolution=%s duration=%d (%s)", sent.Ratio, sent.Resolution, sent.Duration, rig.upstream.lastSubmitBody)
	}

	// Order two — the multimodal-reference scene: six pictures, a clip,
	// and an audio, no knobs, in the order the page lists its types. The
	// Lite row is the one model whose reference submit states a ratio —
	// the page bars the adaptive default there — so the folded aspect of
	// the default 720x1280 ask rides along.
	refs := make([]string, 6)
	for i := range refs {
		refs[i] = `{"image_url":"https://example.test/r` + strconv.Itoa(i+1) + `.png"}`
	}
	_, w = rig.submit(t, `{"model":"video-model","prompt":"a cat in three acts",
		"reference_images":[`+strings.Join(refs, ",")+`],
		"reference_videos":[{"video_url":"https://example.test/ref.mp4"}],
		"reference_audios":[{"audio_url":"https://example.test/ref.wav"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("reference submit status = %d, body %s", w.Code, w.Body.String())
	}
	var refSent struct {
		Content []struct {
			Type     string `json:"type"`
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
			VideoURL *struct {
				URL string `json:"url"`
			} `json:"video_url"`
			AudioURL *struct {
				URL string `json:"url"`
			} `json:"audio_url"`
		} `json:"content"`
		Ratio         string `json:"ratio"`
		Watermark     *bool  `json:"aigc_watermark"`
		GenerateAudio *bool  `json:"generate_audio"`
	}
	if err := json.Unmarshal(rig.upstream.lastSubmitBody, &refSent); err != nil {
		t.Fatalf("reference submit body: %v (%s)", err, rig.upstream.lastSubmitBody)
	}
	if len(refSent.Content) != 9 {
		t.Fatalf("the reference submit must carry text plus eight media items: %s", rig.upstream.lastSubmitBody)
	}
	for i := 1; i <= 6; i++ {
		item := refSent.Content[i]
		if item.Role != "reference_image" || item.ImageURL == nil || item.ImageURL.URL != "https://example.test/r"+strconv.Itoa(i)+".png" {
			t.Fatalf("reference picture %d rode wrong: %s", i, rig.upstream.lastSubmitBody)
		}
	}
	if refSent.Content[7].Role != "reference_video" || refSent.Content[7].VideoURL == nil || refSent.Content[7].VideoURL.URL != "https://example.test/ref.mp4" ||
		refSent.Content[8].Role != "reference_audio" || refSent.Content[8].AudioURL == nil || refSent.Content[8].AudioURL.URL != "https://example.test/ref.wav" {
		t.Fatalf("the clip and audio must ride the official roles in order: %s", rig.upstream.lastSubmitBody)
	}
	if refSent.Ratio != "9:16" || refSent.Watermark != nil || refSent.GenerateAudio != nil {
		t.Fatalf("the reference defaults must hold — the Lite row's stated 9:16, the two knobs silent: %s", rig.upstream.lastSubmitBody)
	}

	// Both orders settle once, each on its own observation: the frames
	// order on its six output seconds — two pictures, well inside the
	// quota — and the reference order on the metered nine (three input
	// seconds riding the output price) plus one picture past the free
	// five at the Lite row's 0.13.
	w = rig.poll(t, rig.key, mustJobID(t, rig, 1))
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the frames order must be completed, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 3_000_000 {
		t.Fatalf("the frames order must settle on its output seconds, spent=%d", spent)
	}
	w = rig.poll(t, rig.key, mustJobID(t, rig, 2))
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the reference order must be completed, got %s", w.Body.String())
	}
	if spent := rig.keySpent(t); spent != 3_000_000+4_630_000 {
		t.Fatalf("the reference order must settle on the metered total plus the picture overage, spent=%d", spent)
	}
	var refTask VideoTask
	if err := rig.db.Where("provider_task_id = ?", "mm-task-2").First(&refTask).Error; err != nil {
		t.Fatalf("reference task row missing: %v", err)
	}
	if refTask.UsageSeconds != 9 || refTask.UsageMs == nil || *refTask.UsageMs != 9000 {
		t.Fatalf("the row must carry the metered total, got %ds/%v", refTask.UsageSeconds, refTask.UsageMs)
	}
	if refTask.UsageInputImages == nil || *refTask.UsageInputImages != 6 {
		t.Fatalf("the row must keep the answer's picture count, got %v", refTask.UsageInputImages)
	}
	if refTask.BilledMicros != 4_630_000 {
		t.Fatalf("the row must bill the total plus the overage, got %d", refTask.BilledMicros)
	}
}

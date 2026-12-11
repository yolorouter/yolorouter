package gateway

// The extension route's battery, against the same scripted wan upstream
// the submit/poll/cancel batteries run on: the source checks' five
// refusals, the pinned candidate's own verdicts, the pricing of the new
// row and the wire's lineage, the request door, and the full
// complete → extend → poll → settle loop on both extension dialects.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
)

// extend drives the extension route the way the router would, for the
// rig's caller key or a foreign one.
func (r *videoRig) extend(t *testing.T, key *APIKey, jobID, body string) (int, string) {
	t.Helper()
	w := extendWithContentType(t, r, key, jobID, "application/json", body)
	return w.Code, w.Body.String()
}

// extendWithContentType is the raw extension driver, content type and
// body as the caller sent them.
func extendWithContentType(t *testing.T, r *videoRig, key *APIKey, jobID, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodPost, "/v1/videos/"+jobID+"/extensions", strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	c.Request = req
	c.Params = gin.Params{{Key: "id", Value: jobID}}
	c.Set(gatewayAPIKeyKey, key)
	c.Set("request_id", "req-video-extend")
	ExtendVideoResource(r.svc)(c)
	return w
}

// extendMultipart drives the extension route with a form-encoded body —
// the shape an SDK-style caller sends.
func (r *videoRig) extendMultipart(t *testing.T, key *APIKey, jobID string, fields map[string]string) (int, string) {
	t.Helper()
	var buf strings.Builder
	boundary := "videorigboundary"
	for name, val := range fields {
		buf.WriteString("--" + boundary + "\r\nContent-Disposition: form-data; name=\"" + name + "\"\r\n\r\n" + val + "\r\n")
	}
	buf.WriteString("--" + boundary + "--\r\n")
	w := extendWithContentType(t, r, key, jobID, "multipart/form-data; boundary="+boundary, buf.String())
	return w.Code, w.Body.String()
}

// extensionAuditRow reads the one extension audit row a test's fixed
// request id produced.
func extensionAuditRow(t *testing.T, rig *videoRig) model.RequestLog {
	t.Helper()
	var row model.RequestLog
	if err := rig.db.Where("request_id = ? AND source = ?", "req-video-extend", model.RequestLogSourceVideoExtension).
		First(&row).Error; err != nil {
		t.Fatalf("the extension action must leave one audit row: %v", err)
	}
	return row
}

// completeSource submits a job on the rig's dashscope dialect and walks
// it to a completed row observed at the given seconds, answering the
// source job's id.
func completeSource(t *testing.T, rig *videoRig, submitBody string, observedSeconds int) string {
	t.Helper()
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/source.mp4"},"usage":{"duration":` + strconv.Itoa(observedSeconds) + `}}`,
	}
	_, w := rig.submit(t, submitBody)
	if w.Code != http.StatusOK {
		t.Fatalf("fixture: submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("fixture: the source must finish first: %s", w.Body.String())
	}
	return jobID
}

// dashscopeSource submits a plain text job on the rig.
func dashscopeSource(seconds int) string {
	return `{"model":"video-model","prompt":"a calico cat at a piano","seconds":` + strconv.Itoa(seconds) + `}`
}

// referencedSource submits a job carrying the first frame the
// image-to-video rows require.
func referencedSource(seconds int) string {
	return `{"model":"video-model","prompt":"a calico cat at a piano","seconds":` + strconv.Itoa(seconds) + `,` +
		`"input_reference":{"image_url":"https://example.test/first.png"}}`
}

// completeArkSource is the ark twin of completeSource.
func completeArkSource(t *testing.T, rig *videoRig, askSeconds, observedSeconds int) string {
	t.Helper()
	rig.upstream.arkTasks["ark-task-1"] = []string{
		`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/source.mp4"},"duration":` + strconv.Itoa(observedSeconds) + `}`,
	}
	_, w := rig.submit(t, dashscopeSource(askSeconds))
	if w.Code != http.StatusOK {
		t.Fatalf("fixture: submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("fixture: the source must finish first: %s", w.Body.String())
	}
	return jobID
}

// TestExtensionSourceChecks walks the five refusals, each its own
// sentence: ownership (the same 404 a miss answers), the completed
// reading (freshened, not trusted), the result URL's 24-hour window, the
// row's own extension channel (kling, the text-to-video wan row, and an
// unlisted name all refuse), and the channel's source-length bounds.
func TestExtensionSourceChecks(t *testing.T) {
	t.Run("a foreign key reads the same 404 an unknown id does", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		foreign := foreignKeyOf(t, rig)
		code, body := rig.extend(t, foreign, sourceID, `{"prompt":"go on","seconds":4}`)
		missCode, missBody := rig.extend(t, rig.key, "vid_does-not-exist", `{"prompt":"go on","seconds":4}`)
		if code != http.StatusNotFound || missCode != http.StatusNotFound {
			t.Fatalf("both misses must read 404, got %d and %d", code, missCode)
		}
		if body != missBody {
			t.Fatalf("a foreign id must be indistinguishable from an unknown one: %q vs %q", body, missBody)
		}
		var count int64
		rig.db.Model(&VideoTask{}).Where("remixed_from_video_id = ?", sourceID).Count(&count)
		if count != 0 {
			t.Fatalf("a 404 extension must leave no new row, got %d", count)
		}
	})
	t.Run("a source still rendering is refused with its fresh state", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.upstream.tasks["up-task-1"] = []string{`{"output":{"task_status":"RUNNING"},"usage":{}}`}
		_, w := rig.submit(t, dashscopeSource(8))
		sourceID := jobIDOf(t, w)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("a rendering source must refuse with 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "not completed") || !strings.Contains(body, "processing") {
			t.Fatalf("the refusal must name the fresh state it stands in: %s", body)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the refused extension must reach no submit route, hits=%d", rig.upstream.submitHits)
		}
		if row := extensionAuditRow(t, rig); row.StatusCode != http.StatusBadRequest {
			t.Fatalf("the refusal must leave its audit row, got %+v", row)
		}
	})
	t.Run("a source past the result link's window is refused by name", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		stale := time.Now().UTC().Add(-25 * time.Hour)
		if err := rig.db.Model(&VideoTask{}).Where("id = ?", sourceID).
			Update("upstream_completed_at", stale).Error; err != nil {
			t.Fatalf("age the source completion: %v", err)
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("an expired source must refuse with 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "result link has expired") {
			t.Fatalf("the refusal must name the expired link: %s", body)
		}
	})
	t.Run("a job on a row without an extension channel refuses", func(t *testing.T) {
		t.Run("kling", func(t *testing.T) {
			rig := newVideoKlingRig(t, "kling-3.0-turbo")
			rig.upstream.klingTasks["kling-task-1"] = []string{
				`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/source.mp4","duration":"5"}]}]}`,
			}
			_, w := rig.submit(t, dashscopeSource(5))
			sourceID := jobIDOf(t, w)
			if w := rig.poll(t, rig.key, sourceID); !strings.Contains(w.Body.String(), `"completed"`) {
				t.Fatalf("fixture: the source must finish first: %s", w.Body.String())
			}
			code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
			if code != http.StatusBadRequest {
				t.Fatalf("a kling source must refuse with 400, got %d %s", code, body)
			}
			if !strings.Contains(body, "does not document a video extension") {
				t.Fatalf("the refusal must name the missing channel: %s", body)
			}
			if rig.upstream.submitHits != 1 {
				t.Fatalf("the refused extension must reach no submit route, hits=%d", rig.upstream.submitHits)
			}
		})
		t.Run("the text-to-video wan row and an unlisted name", func(t *testing.T) {
			for _, providerModel := range []string{"wan2.7-t2v", "wan2.2-t2v"} {
				rig := newVideoRig(t, providerModel)
				sourceID := completeSource(t, rig, dashscopeSource(5), 5)
				code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
				if code != http.StatusBadRequest {
					t.Fatalf("%s: a non-extendable source must refuse with 400, got %d %s", providerModel, code, body)
				}
				if !strings.Contains(body, "does not document a video extension") {
					t.Fatalf("%s: the refusal must name the missing channel: %s", providerModel, body)
				}
				if rig.upstream.submitHits != 1 {
					t.Fatalf("%s: the refused extension must reach no submit route, hits=%d", providerModel, rig.upstream.submitHits)
				}
			}
		})
	})
	t.Run("a source with no length anywhere refuses in its own voice", func(t *testing.T) {
		// The smart-duration corner: the source's completion reported no
		// duration and its ask was the sentinel — a delegation to the
		// upstream, not a length. The row's bounds and the submitted
		// duration are both length arithmetic, so the ask is refused with
		// the unknown-length sentence before either runs: no row, no
		// reservation, nothing dialed.
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/source.mp4"},"usage":{}}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":-1}`)
		if w.Code != http.StatusOK {
			t.Fatalf("fixture: the smart-duration ask must pass its own row, got %d %s", w.Code, w.Body.String())
		}
		sourceID := jobIDOf(t, w)
		if w := rig.poll(t, rig.key, sourceID); !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("fixture: the source must finish first: %s", w.Body.String())
		}
		spentBefore := rig.keySpent(t)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("an unknowable source length must refuse with 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "observed duration is unknown") || !strings.Contains(body, "no length to judge the extension against") {
			t.Fatalf("the refusal must name the unknown length: %s", body)
		}
		var count int64
		rig.db.Model(&VideoTask{}).Where("remixed_from_video_id = ?", sourceID).Count(&count)
		if count != 0 {
			t.Fatalf("the unknown-length refusal must leave no row, got %d", count)
		}
		if spent := rig.keySpent(t); spent != spentBefore {
			t.Fatalf("the unknown-length refusal must reserve nothing, spent %d → %d", spentBefore, spent)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the unknown-length refusal must reach no submit route, hits=%d", rig.upstream.submitHits)
		}
	})
	t.Run("a lower-bound row with an unknown source length reads the unknown sentence", func(t *testing.T) {
		// The ordering's own corner: on a row whose bounds carry a lower
		// limit, an unknown length must answer the unknown sentence, never
		// a bounds verdict against a figure that does not exist — a guard
		// that ran after the bounds judgment would read the nonsense
		// "the source runs 0" here. Routing produces neither zero on a
		// lower-bound row (the walk refuses the sentinel ask, and the door
		// defaults keep every plain ask at one second or more), so the
		// fixture lands the row state directly — but the state itself is
		// stored shape the domain reads honestly wherever it comes from:
		// a NULL or zero observation is "nothing was observed", never a
		// length, and the guard is the backstop that says so instead of
		// judging a figure that does not exist.
		rig := newVideoRig(t, "wan2.7-i2v")
		sourceID := completeSource(t, rig, referencedSource(5), 8)
		if err := rig.db.Model(&VideoTask{}).Where("id = ?", sourceID).
			Updates(map[string]any{"usage_seconds": 0, "usage_ms": nil, "seconds": 0}).Error; err != nil {
			t.Fatalf("strip every length the row holds: %v", err)
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("an unknown length on a lower-bound row must refuse with 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "observed duration is unknown") || !strings.Contains(body, "no length to judge the extension against") {
			t.Fatalf("the refusal must be the unknown-length sentence, not a bounds verdict: %s", body)
		}
		if strings.Contains(body, "the source runs 0") {
			t.Fatalf("the bounds verdict must never judge a figure that does not exist: %s", body)
		}
	})
	t.Run("a source outside the row's documented length bounds refuses", func(t *testing.T) {
		t.Run("wan3.0 at most fifteen seconds", func(t *testing.T) {
			rig := newVideoRig(t, "wan3.0-video")
			sourceID := completeSource(t, rig, dashscopeSource(8), 16)
			code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
			if code != http.StatusBadRequest {
				t.Fatalf("a 16-second wan3.0 source must refuse with 400, got %d %s", code, body)
			}
			if !strings.Contains(body, "extends source clips of at most 15 seconds") || !strings.Contains(body, "the source runs 16") {
				t.Fatalf("the refusal must name the bound and the source: %s", body)
			}
		})
		t.Run("wan2.7-i2v takes a source of two to ten seconds", func(t *testing.T) {
			rig := newVideoRig(t, "wan2.7-i2v")
			sourceID := completeSource(t, rig, referencedSource(5), 1)
			code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
			if code != http.StatusBadRequest {
				t.Fatalf("a 1-second first_clip source must refuse with 400, got %d %s", code, body)
			}
			if !strings.Contains(body, "extends source clips of 2 to 10 seconds") {
				t.Fatalf("the too-short refusal must name the window: %s", body)
			}
			rig = newVideoRig(t, "wan2.7-i2v")
			sourceID = completeSource(t, rig, referencedSource(5), 11)
			code, body = rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
			if code != http.StatusBadRequest {
				t.Fatalf("an 11-second first_clip source must refuse with 400, got %d %s", code, body)
			}
			if !strings.Contains(body, "extends source clips of at most 10 seconds") || !strings.Contains(body, "the source runs 11") {
				t.Fatalf("the too-long refusal must name the bound and the source: %s", body)
			}
		})
		t.Run("a source inside the bounds passes the check", func(t *testing.T) {
			rig := newVideoRig(t, "wan2.7-i2v")
			sourceID := completeSource(t, rig, referencedSource(5), 10)
			code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
			if code != http.StatusOK {
				t.Fatalf("a 10-second first_clip source must extend, got %d %s", code, body)
			}
			if !strings.Contains(body, `"seconds":"14"`) {
				t.Fatalf("the extension must submit source+segment as its total, got %s", body)
			}
		})
	})
}

// TestExtensionPinsSourceCandidate pins the routing rule: an extension is
// judged against and submitted to the source task's own mapping — the
// chain is not walked — and a mapping deleted or disabled since the
// source submitted is refused, not re-routed.
func TestExtensionPinsSourceCandidate(t *testing.T) {
	t.Run("a deleted candidate refuses the extension", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		var source VideoTask
		if err := rig.db.Where("id = ?", sourceID).First(&source).Error; err != nil {
			t.Fatalf("reload source: %v", err)
		}
		if err := rig.db.Delete(&ModelCandidate{}, source.CandidateID).Error; err != nil {
			t.Fatalf("delete candidate: %v", err)
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("a deleted mapping must refuse with 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "model mapping is no longer available") {
			t.Fatalf("the refusal must name the mapping: %s", body)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the refused extension must reach no submit route, hits=%d", rig.upstream.submitHits)
		}
	})
	t.Run("a disabled candidate refuses the extension", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		var source VideoTask
		if err := rig.db.Where("id = ?", sourceID).First(&source).Error; err != nil {
			t.Fatalf("reload source: %v", err)
		}
		if err := rig.db.Model(&ModelCandidate{}).Where("id = ?", source.CandidateID).
			Update("management_status", ModelCandidateStatusDisabled).Error; err != nil {
			t.Fatalf("disable candidate: %v", err)
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest || !strings.Contains(body, "model mapping is no longer available") {
			t.Fatalf("a disabled mapping must refuse the same way, got %d %s", code, body)
		}
	})
	t.Run("a candidate whose billing drifted off the video modes refuses", func(t *testing.T) {
		// A mapping that re-priced into some other quantity would settle
		// the extension on numbers that mean something else — the same
		// verdict the routing walk answers for a live submit, pinned here
		// for the pinned route.
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeToken).Error; err != nil {
			t.Fatalf("drift the billing mode: %v", err)
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("a drifted mapping must refuse with 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "model mapping is no longer available") {
			t.Fatalf("the refusal must name the mapping: %s", body)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the refused extension must reach no submit route, hits=%d", rig.upstream.submitHits)
		}
		var count int64
		rig.db.Model(&VideoTask{}).Where("remixed_from_video_id = ?", sourceID).Count(&count)
		if count != 0 {
			t.Fatalf("a drifted mapping must leave no row, got %d", count)
		}
	})
	t.Run("a live mapping submits to its own upstream", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusOK {
			t.Fatalf("a live mapping must extend, got %d %s", code, body)
		}
		var ext VideoTask
		if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		var source VideoTask
		if err := rig.db.Where("id = ?", sourceID).First(&source).Error; err != nil {
			t.Fatalf("reload source: %v", err)
		}
		if ext.CandidateID != source.CandidateID || ext.ProviderID != source.ProviderID ||
			ext.ProviderModelName != source.ProviderModelName {
			t.Fatalf("the extension must ride the source's own mapping, got %+v", ext)
		}
		if ext.ProviderTaskID == "" {
			t.Fatal("the extension must carry the upstream task id its submit earned")
		}
	})
}

// TestExtensionRowAndReserve pins the new row's shape: both extension
// pages bill the input-plus-output total (the wan3 pricing page and the
// ark token formula say so outright), so the reservation prices the
// source's observed seconds beside the capped output the dialect submits
// — per second and through the token formula alike — and the row and its
// wire both name the source job.
func TestExtensionRowAndReserve(t *testing.T) {
	t.Run("the reserve is the input-plus-output bound at the tier price", func(t *testing.T) {
		// The measured pair from the field: a 2-second source extended
		// by 2 reserved 4 seconds' price and billed 6 — the reservation
		// now holds the bound the bill lands on (2 + 4 = 6).
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		sourceID := completeSource(t, rig, dashscopeSource(2), 2)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":2}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		var ext VideoTask
		if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		if ext.Seconds != 4 {
			t.Fatalf("the extension row's duration = %d, want the output 4", ext.Seconds)
		}
		if ext.EstimatedMicros != 3_000_000 {
			t.Fatalf("the reserve = %d, want 6 seconds at 0.5 yuan (3000000)", ext.EstimatedMicros)
		}
		if ext.RemixedFromVideoID != sourceID {
			t.Fatalf("the row must name its source, got %q want %q", ext.RemixedFromVideoID, sourceID)
		}
		var answer struct {
			CreatedAt int64 `json:"created_at"`
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatalf("extend answer: %v", err)
		}
		if age := time.Since(time.Unix(answer.CreatedAt, 0)); age < -time.Minute || age > 5*time.Minute {
			t.Fatalf("extend answer must carry the row's own creation second, got age %v", age)
		}
	})
	t.Run("a capped output prices at the source beside the cap", func(t *testing.T) {
		// wan2.7-i2v caps its output at 15 seconds: the wire's duration
		// is the cap, and the reservation prices the 10-second source
		// beside it (10 + 15 = 25), never the arithmetic 40.
		rig := newVideoRig(t, "wan2.7-i2v")
		rig.priceVideo(t, 0.2, nil)
		sourceID := completeSource(t, rig, referencedSource(5), 10)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":30}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		var ext VideoTask
		if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		if ext.Seconds != 15 {
			t.Fatalf("the capped duration = %d, want the row's 15-second ceiling", ext.Seconds)
		}
		if ext.EstimatedMicros != 5_000_000 {
			t.Fatalf("the reserve = %d, want 25 seconds at 0.2 yuan (5000000)", ext.EstimatedMicros)
		}
	})
	t.Run("a long source prices the source beside the row's ceiling", func(t *testing.T) {
		// The escalation the old reserve missed: a 15-second source
		// extended by 30 billed roughly twice its reserve in the field —
		// the bound now holds the source beside the capped output
		// (15 + 30 = 45).
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		sourceID := completeSource(t, rig, dashscopeSource(15), 15)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":30}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		var ext VideoTask
		if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		if ext.Seconds != 30 {
			t.Fatalf("the capped duration = %d, want the row's 30-second ceiling", ext.Seconds)
		}
		if ext.EstimatedMicros != 22_500_000 {
			t.Fatalf("the reserve = %d, want 45 seconds at 0.5 yuan (22500000)", ext.EstimatedMicros)
		}
	})
	t.Run("a token-priced mapping reserves through the same bound", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
			Update("billing_mode", BillingModeVideoToken).Error; err != nil {
			t.Fatalf("seed token billing: %v", err)
		}
		rig.priceVideo(t, 0.015, nil)
		sourceID := completeSource(t, rig, dashscopeSource(5), 5)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		var ext VideoTask
		if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		resolution, _ := videos.TierForSize("720x1280")
		want, fits := rows.ReserveMicros(BillingModeVideoToken, resolution, 0.015, 14)
		if !fits {
			t.Fatal("fixture: the token estimate must be representable")
		}
		if ext.EstimatedMicros != want {
			t.Fatalf("the token reserve = %d, want the formula at the bound 14 (%d)", ext.EstimatedMicros, want)
		}
	})
	t.Run("the wire names the source where it always read null", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/source.mp4"},"usage":{"duration":8}}`,
		}
		_, w := rig.submit(t, dashscopeSource(8))
		if !strings.Contains(w.Body.String(), `"remixed_from_video_id":null`) {
			t.Fatalf("a submit's own resource must keep the null lineage: %s", w.Body.String())
		}
		sourceID := jobIDOf(t, w)
		if w := rig.poll(t, rig.key, sourceID); !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("fixture: the source must finish first: %s", w.Body.String())
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		if !strings.Contains(body, `"remixed_from_video_id":"`+sourceID+`"`) {
			t.Fatalf("the extension resource must name its source: %s", body)
		}
		var ext VideoTask
		if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		if w := rig.poll(t, rig.key, ext.ID); !strings.Contains(w.Body.String(), `"remixed_from_video_id":"`+sourceID+`"`) {
			t.Fatalf("the poll must keep the lineage on the resource: %s", w.Body.String())
		}
	})
}

// TestExtensionRequestValidation pins the request door: the two required
// fields, the segment's own one-to-thirty vocabulary (no smart-duration
// sentinel — an extension's segment is a definite length), and the size
// field's unknown-field silence — an extension's aspect follows its
// source, and a body that sends a size is ignored, not refused.
func TestExtensionRequestValidation(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	sourceID := completeSource(t, rig, dashscopeSource(8), 8)
	for _, tc := range []struct {
		name, body, wantMessage string
	}{
		{"a missing prompt refuses", `{"seconds":4}`, "prompt is required"},
		{"a missing segment refuses", `{"prompt":"go on"}`, "seconds must be an integer from 1 to 30"},
		{"a zero segment refuses", `{"prompt":"go on","seconds":0}`, "seconds must be an integer from 1 to 30"},
		{"a 31-second segment refuses", `{"prompt":"go on","seconds":31}`, "seconds must be an integer from 1 to 30"},
		{"the smart-duration sentinel is not this call's vocabulary", `{"prompt":"go on","seconds":-1}`, "seconds must be an integer from 1 to 30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body := rig.extend(t, rig.key, sourceID, tc.body)
			if code != http.StatusBadRequest {
				t.Fatalf("status = %d, body %s", code, body)
			}
			if !strings.Contains(body, tc.wantMessage) {
				t.Fatalf("the refusal must name the door's rule: %s", body)
			}
			if row := extensionAuditRow(t, rig); row.StatusCode != http.StatusBadRequest {
				t.Fatalf("the door refusal must leave its audit row, got %+v", row)
			}
		})
	}
	t.Run("a carried size rides as the unknown field it is", func(t *testing.T) {
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4,"size":"1920x1080"}`)
		if code != http.StatusOK {
			t.Fatalf("a carried size must be ignored, got %d %s", code, body)
		}
		if !strings.Contains(string(rig.upstream.lastSubmitBody), `"duration":12`) {
			t.Fatalf("the submit must carry source+segment, got %s", rig.upstream.lastSubmitBody)
		}
	})
	t.Run("the multipart shape reads the same two fields", func(t *testing.T) {
		code, body := rig.extendMultipart(t, rig.key, sourceID, map[string]string{
			"prompt": "go on", "seconds": "4", "size": "1920x1080",
		})
		if code != http.StatusOK {
			t.Fatalf("multipart status = %d, body %s", code, body)
		}
		if !strings.Contains(body, `"remixed_from_video_id":"`) {
			t.Fatalf("the multipart answer must be a lineage-carrying resource: %s", body)
		}
	})
}

// TestExtensionPortAnswers pins the port-level answers that are not a
// source judgment: the budget ceiling, the unrepresentable reserve, and
// the unwired submitter — each its own status, its own body word, and its
// own audit row where one was decided.
func TestExtensionPortAnswers(t *testing.T) {
	t.Run("a reservation past the key's ceiling answers 429 before any dial", func(t *testing.T) {
		// The source's own bill spends 4M of the 11M ceiling; the
		// extension's input-plus-output bound (8 + 12 = 20 seconds, 10M)
		// pushes the sum past the remaining 7M — while the output alone
		// (12 seconds, 6M) would have fit, so the ceiling proves the
		// gate prices the bound. The certain refusal answers at the
		// pre-gate, before the pinned submit dials: no provider task
		// renders that the caller would never be billed for.
		limit := int64(11_000_000)
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, &limit)
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusTooManyRequests {
			t.Fatalf("a reservation past the ceiling must answer 429, got %d %s", code, body)
		}
		if !strings.Contains(body, "video budget exceeded") {
			t.Fatalf("the body must carry the budget refusal: %s", body)
		}
		row := extensionAuditRow(t, rig)
		if row.StatusCode != http.StatusTooManyRequests || row.FailReason == nil || *row.FailReason != "video_budget_exceeded" {
			t.Fatalf("the 429 must carry its audit word, got %+v", row)
		}
		var count int64
		rig.db.Model(&VideoTask{}).Where("remixed_from_video_id = ?", sourceID).Count(&count)
		if count != 0 {
			t.Fatalf("a budget-refused extension must leave no row, got %d", count)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the budget refusal must answer before the dial, hits=%d", rig.upstream.submitHits)
		}
	})
	t.Run("a reserve the money column cannot hold answers 400 and audits", func(t *testing.T) {
		// The source's snapshot froze its own price; the extension prices
		// from the candidate's current table, so the drift lands on the
		// extension's reserve alone.
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		rig.priceVideo(t, 1e13, nil)
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("an unrepresentable reserve must answer 400, got %d %s", code, body)
		}
		if !strings.Contains(body, "video pricing overflow") {
			t.Fatalf("the body must carry the overflow refusal: %s", body)
		}
		row := extensionAuditRow(t, rig)
		if row.StatusCode != http.StatusBadRequest || row.FailReason == nil || *row.FailReason != "video_pricing_overflow" {
			t.Fatalf("the overflow must carry its audit word, got %+v", row)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the overflow refusal must reach no submit route, hits=%d", rig.upstream.submitHits)
		}
	})
	t.Run("an unwired submitter answers 500 and audits nothing", func(t *testing.T) {
		// The wiring gap: a domain whose querier carries no submitter
		// face — the source judged, the mapping pinned, and no dial behind
		// either. Nothing was decided, so nothing is audited.
		rig := newVideoRig(t, "wan3.0-video")
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		rig.svc.videoTasks = testVideoTasks{svc: videotask.NewService(testVideoStoreFrom(rig.db), nil)}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusInternalServerError {
			t.Fatalf("an unwired submitter must answer 500, got %d %s", code, body)
		}
		if !strings.Contains(body, "internal error") {
			t.Fatalf("the body must carry the wiring gap's own answer: %s", body)
		}
		var count int64
		rig.db.Model(&model.RequestLog{}).Where("request_id = ? AND source = ?",
			"req-video-extend", model.RequestLogSourceVideoExtension).Count(&count)
		if count != 0 {
			t.Fatalf("a wiring gap must audit nothing, got %d rows", count)
		}
		if rig.upstream.submitHits != 1 {
			t.Fatalf("the wiring gap must reach no submit route, hits=%d", rig.upstream.submitHits)
		}
	})
}

// TestExtensionE2E walks the full loop on both extension dialects: the
// source completes at the fake upstream, the extension submits to the
// same provider under the dialect's own shape, the new row carries the
// source's id, and the extension settles by what it is observed to run.
func TestExtensionE2E(t *testing.T) {
	t.Run("wan3.0: complete, extend, poll, settle, audit", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		sourceID := completeSource(t, rig, dashscopeSource(8), 5)

		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"the camera follows the baker","seconds":4}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		var doc struct {
			ID                 string `json:"id"`
			Status             string `json:"status"`
			Seconds            string `json:"seconds"`
			RemixedFromVideoID string `json:"remixed_from_video_id"`
		}
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatalf("extend answer is not a job resource: %v (%s)", err, body)
		}
		if doc.ID == sourceID || doc.Status != "queued" || doc.Seconds != "9" || doc.RemixedFromVideoID != sourceID {
			t.Fatalf("the extension resource drifted: %+v (%s)", doc, body)
		}

		// The submit the vendor saw: the source film riding as the
		// reference clip, the aspect pinned, the total as the duration —
		// under the async header the task endpoint requires.
		var wire struct {
			Input struct {
				Prompt string `json:"prompt"`
				Media  []struct {
					Type string `json:"type"`
					URL  string `json:"url"`
				} `json:"media"`
			} `json:"input"`
			Parameters struct {
				Duration   int    `json:"duration"`
				Ratio      string `json:"ratio"`
				Resolution string `json:"resolution"`
			} `json:"parameters"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &wire); err != nil {
			t.Fatalf("extension submit body is not JSON: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		if wire.Input.Prompt != "the camera follows the baker" {
			t.Errorf("submit prompt = %q", wire.Input.Prompt)
		}
		if len(wire.Input.Media) != 1 || wire.Input.Media[0].Type != "reference_video" ||
			wire.Input.Media[0].URL != rig.server.URL+"/media/source.mp4" {
			t.Errorf("submit media = %+v, want the source film as the reference clip", wire.Input.Media)
		}
		// The resolution rides the source film's own tier — the source
		// submitted 720x1280, so the continuation asks for the same tier.
		if wire.Parameters.Duration != 9 || wire.Parameters.Ratio != "adaptive" || wire.Parameters.Resolution != "720P" {
			t.Errorf("submit parameters = %+v, want duration 9, adaptive, and the source's 720P", wire.Parameters)
		}
		if rig.upstream.lastAsyncHdr != "enable" {
			t.Errorf("async header = %q, want enable", rig.upstream.lastAsyncHdr)
		}

		// The extension renders at its own pace and settles by what the
		// vendor reports — the reserve was an upper bound, not a bill.
		// The upstream id is the second submit's: the source consumed the
		// first.
		rig.upstream.tasks["up-task-2"] = []string{
			`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/extended.mp4"},"usage":{"duration":9}}`,
		}
		if w := rig.poll(t, rig.key, doc.ID); !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("the extension must finish through its poll: %s", w.Body.String())
		}
		var ext VideoTask
		if err := rig.db.Where("id = ?", doc.ID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		if !ext.Billed || ext.BilledMicros != 4_500_000 {
			t.Fatalf("the extension must settle at 9 observed seconds × 0.5, got billed=%v micros=%d", ext.Billed, ext.BilledMicros)
		}
		// The key carries both bills: the source's own 5 observed seconds
		// settled when it completed, the extension's 9 when it did.
		if spent := rig.keySpent(t); spent != 7_000_000 {
			t.Fatalf("the key must carry both bills, spent=%d", spent)
		}

		// The audit row the action left is the row the settlement
		// projects onto — one request id, both facts.
		row := extensionAuditRow(t, rig)
		if row.StatusCode != http.StatusOK || (row.FailReason != nil && *row.FailReason != "") {
			t.Fatalf("the success audit row drifted: %+v", row)
		}
		if row.CostMicros != 4_500_000 || !row.CostKnown || row.UsageSeconds != 9 {
			t.Fatalf("the settlement must project onto the audit row, got micros=%d known=%v seconds=%d",
				row.CostMicros, row.CostKnown, row.UsageSeconds)
		}
	})
	t.Run("ark: complete, extend with the guided shape, poll, settle", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-5-260128")
		rig.priceVideo(t, 0.4, nil)
		sourceID := completeArkSource(t, rig, 8, 8)

		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"向后延长","seconds":4}`)
		if code != http.StatusOK {
			t.Fatalf("extend status = %d, body %s", code, body)
		}
		var doc struct {
			ID                 string `json:"id"`
			RemixedFromVideoID string `json:"remixed_from_video_id"`
		}
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatalf("extend answer is not a job resource: %v (%s)", err, body)
		}
		if doc.RemixedFromVideoID != sourceID {
			t.Fatalf("the ark extension resource must name its source: %s", body)
		}
		var wire struct {
			Model      string `json:"model"`
			Guide      string `json:"omni_reference_task_type"`
			Ratio      string `json:"ratio"`
			Resolution string `json:"resolution"`
			Duration   int    `json:"duration"`
		}
		if err := json.Unmarshal(rig.upstream.lastSubmitBody, &wire); err != nil {
			t.Fatalf("ark submit body is not JSON: %v (%s)", err, rig.upstream.lastSubmitBody)
		}
		// The resolution rides the source film's own tier at Ark's own
		// casing — the source submitted 720x1280, so the continuation
		// asks for the same tier.
		if wire.Model != "doubao-seedance-2-5-260128" || wire.Guide != "extend" ||
			wire.Ratio != "adaptive" || wire.Resolution != "720p" || wire.Duration != 12 {
			t.Fatalf("ark submit drifted: %+v (%s)", wire, rig.upstream.lastSubmitBody)
		}
		if rig.upstream.lastSubmitPath != "/api/v3/contents/generations/tasks" {
			t.Fatalf("ark submit path = %q", rig.upstream.lastSubmitPath)
		}

		// The ark poll answers by the upstream task id — the second
		// submit's, after the source consumed the first.
		rig.upstream.arkTasks["ark-task-2"] = []string{
			`{"id":"ark-task-2","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/extended.mp4"},"duration":12}`,
		}
		if w := rig.poll(t, rig.key, doc.ID); !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("the ark extension must finish through its poll: %s", w.Body.String())
		}
		var ext VideoTask
		if err := rig.db.Where("id = ?", doc.ID).First(&ext).Error; err != nil {
			t.Fatalf("reload extension: %v", err)
		}
		if !ext.Billed || ext.BilledMicros != 4_800_000 {
			t.Fatalf("the ark extension must settle at 12 observed seconds × 0.4, got billed=%v micros=%d", ext.Billed, ext.BilledMicros)
		}
		if row := extensionAuditRow(t, rig); row.CostMicros != 4_800_000 {
			t.Fatalf("the settlement must project onto the ark audit row, got %d", row.CostMicros)
		}
	})
	t.Run("a refused extension on a finished bill answers and audits without a row", func(t *testing.T) {
		// The window arm's money corner: the source has long settled, its
		// link is dead, and the extension answers 400 without reserving
		// anything — the key's spent total stays the source's own bill.
		rig := newVideoRig(t, "wan3.0-video")
		rig.priceVideo(t, 0.5, nil)
		sourceID := completeSource(t, rig, dashscopeSource(8), 8)
		stale := time.Now().UTC().Add(-25 * time.Hour)
		if err := rig.db.Model(&VideoTask{}).Where("id = ?", sourceID).
			Update("upstream_completed_at", stale).Error; err != nil {
			t.Fatalf("age the source completion: %v", err)
		}
		code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":4}`)
		if code != http.StatusBadRequest {
			t.Fatalf("status = %d, body %s", code, body)
		}
		var count int64
		rig.db.Model(&VideoTask{}).Where("remixed_from_video_id = ?", sourceID).Count(&count)
		if count != 0 {
			t.Fatalf("a refused extension must leave no row, got %d", count)
		}
		if spent := rig.keySpent(t); spent != 4_000_000 {
			t.Fatalf("the key must carry only the source's bill, spent=%d", spent)
		}
		row := extensionAuditRow(t, rig)
		if row.FailReason == nil || *row.FailReason != "video_extension_refused" {
			t.Fatalf("the refusal must carry its audit word, got %+v", row)
		}
	})
}

// An extension is an input-video request by construction, so a tier
// that declares the input-video column prices its reserve on the
// column — and the settle that lands later bills the same frozen price.
func TestExtensionPricesOnTheInputVideoColumn(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	column := 0.3
	tiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{{
		Resolution: "", PurchasePrice: 0.5, SellPrice: 0.5,
		InputVideoPurchasePrice: &column, InputVideoSellPrice: &column,
	}}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
		Update("video_pricing_tiers", tiers).Error; err != nil {
		t.Fatalf("price candidate: %v", err)
	}
	sourceID := completeSource(t, rig, dashscopeSource(2), 2)
	code, body := rig.extend(t, rig.key, sourceID, `{"prompt":"go on","seconds":2}`)
	if code != http.StatusOK {
		t.Fatalf("extend status = %d, body %s", code, body)
	}
	var ext VideoTask
	if err := rig.db.Where("remixed_from_video_id = ?", sourceID).First(&ext).Error; err != nil {
		t.Fatalf("reload extension: %v", err)
	}
	// The bound is the input-plus-output 6 seconds (2 + 4) at the
	// column's 0.3 — not the base rung's 3,000,000.
	if ext.EstimatedMicros != 1_800_000 {
		t.Fatalf("the extension must reserve on the column, got %d", ext.EstimatedMicros)
	}
	if !strings.Contains(ext.PricingSnapshot, `"input_video":true`) {
		t.Fatalf("the extension snapshot must record the column, got %s", ext.PricingSnapshot)
	}
}

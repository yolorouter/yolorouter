package gateway

// The usage-observation battery, end to end against the scripted video
// upstreams: the duration a poll answer reports a completed job by must
// reach the task row — at the precision the vendor reported it, whether
// that is the delivered clip's own length or a billing figure stated
// beside it — and with the requested-seconds fallback standing in when
// a completion arrives without a duration of its own.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// wanTaskSuccessBody is the vendor's documented success answer for a
// finished task, response body verbatim: the usage duration is the float
// spelling the older families never send.
const wanTaskSuccessBody = `{
    "request_id": "78c9b768-0285-996c-b682-xxxxxx",
    "output": {
        "task_id": "17ed7e50-00cf-4509-aea1-xxxxxx",
        "task_status": "SUCCEEDED",
        "submit_time": "2026-08-06 10:01:35.452",
        "scheduled_time": "2026-08-06 10:01:35.507",
        "end_time": "2026-08-06 10:13:33.838",
        "orig_prompt": "A golden retriever running on a sunny beach, waves crashing in the background, cinematic lighting",
        "video_url": "https://dashscope-result-bj.oss-cn-beijing.aliyuncs.com/xxx/video.mp4"
    },
    "usage": {
        "served_model": "wan3.0-video",
        "video_count": 1,
        "duration": 5.0,
        "SR": 480,
        "output_video_duration": 5.0,
        "input_video_duration": 0.0,
        "fps": 30,
        "ratio": "16:9"
    }
}`

func TestWan3FloatDurationCompletes(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	// The completion is the vendor's documented success answer, response
	// body verbatim: the usage duration is the float "5.0" spelling the
	// older families never send.
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		wanTaskSuccessBody,
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a golden retriever on a beach","seconds":5,"size":"1280x720"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("poll 1 must show in_progress: %s", w.Body.String())
	}
	rig.agePoll(t, jobID)
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("the float-duration answer must complete the task: %s", w.Body.String())
	}

	var task VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
		t.Fatalf("task row missing: %v", err)
	}
	// The video address the answer carried is the one delivered for download.
	if task.Status != VideoTaskCompleted || task.ResultURL != "https://dashscope-result-bj.oss-cn-beijing.aliyuncs.com/xxx/video.mp4" {
		t.Fatalf("task must complete with the answer's own video address: %+v", task)
	}
	if task.UsageSeconds != 5 {
		t.Fatalf("usage seconds = %d, want 5", task.UsageSeconds)
	}
	if task.UsageMs == nil || *task.UsageMs != 5000 {
		t.Fatalf("usage ms = %v, want 5000", task.UsageMs)
	}
}

func TestVideoQuerierDurationFallback(t *testing.T) {
	t.Run("ark", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		// A completion with neither a duration figure nor a usage block.
		rig.upstream.arkTasks["ark-task-1"] = []string{
			`{"id":"ark-task-1","status":"running"}`,
			`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"}}`,
		}
		assertRequestedSecondsStandIn(t, rig)
	})
	t.Run("kling", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-3.0-turbo")
		// A completion whose delivered-duration string arrives empty.
		rig.upstream.klingTasks["kling-task-1"] = []string{
			`{"code":0,"data":[{"id":"kling-task-1","status":"processing"}]}`,
			`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":""}]}]}`,
		}
		assertRequestedSecondsStandIn(t, rig)
	})
	t.Run("minimax", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		// A completion with no usage object and no duration echo — nothing
		// the dialect's own fallback could read.
		rig.upstream.minimaxTasks["mm-task-1"] = []string{
			`{"task":{"id":"mm-task-1","status":"running"}}`,
			`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"}}}`,
		}
		assertRequestedSecondsStandIn(t, rig)
	})
	t.Run("dashscope", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		// A completion with no usage block at all — the wan2.2 family's
		// shape, whose fixed-length renders promise no duration figure.
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"RUNNING"},"usage":{}}`,
			`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"}}`,
		}
		assertRequestedSecondsStandIn(t, rig)
	})
}

// TestPollersShareRequestedSecondsFallback is the alignment pin for the
// requested-seconds stand-in: every task dialect's poller carries the
// same last-resort fallback — a delivered clip bills the seconds the
// submit asked for when the vendor's answer reports no duration anywhere
// — and this battery holds all four to the identical assertion, so a
// poller that loses its fallback call reds here by name.
func TestPollersShareRequestedSecondsFallback(t *testing.T) {
	for _, dialect := range []struct {
		name string
		rig  func(t *testing.T) *videoRig
	}{
		{"ark", func(t *testing.T) *videoRig { return newVideoArkRig(t, "doubao-seedance-2-0-260128") }},
		{"kling", func(t *testing.T) *videoRig { return newVideoKlingRig(t, "kling-3.0-turbo") }},
		{"minimax", func(t *testing.T) *videoRig { return newVideoMiniMaxRig(t, "MiniMax-H3") }},
		{"dashscope", func(t *testing.T) *videoRig { return newVideoRig(t, "wan2.7-t2v") }},
	} {
		t.Run(dialect.name, func(t *testing.T) {
			rig := dialect.rig(t)
			switch dialect.name {
			case "ark":
				rig.upstream.arkTasks["ark-task-1"] = []string{
					`{"id":"ark-task-1","status":"running"}`,
					`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"}}`,
				}
			case "kling":
				rig.upstream.klingTasks["kling-task-1"] = []string{
					`{"code":0,"data":[{"id":"kling-task-1","status":"processing"}]}`,
					`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4"}]}]}`,
				}
			case "minimax":
				rig.upstream.minimaxTasks["mm-task-1"] = []string{
					`{"task":{"id":"mm-task-1","status":"running"}}`,
					`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"}}}`,
				}
			case "dashscope":
				rig.upstream.tasks["up-task-1"] = []string{
					`{"output":{"task_status":"RUNNING"},"usage":{}}`,
					`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"}}`,
				}
			}
			assertRequestedSecondsStandIn(t, rig)
		})
	}
}

// submitUntilCompleted submits the given create body, polls past the
// throttle until the task completes, and returns the task row as stored.
func submitUntilCompleted(t *testing.T, rig *videoRig, body string) *VideoTask {
	t.Helper()
	_, w := rig.submit(t, body)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"in_progress"`) {
		t.Fatalf("poll 1 must show in_progress: %s", w.Body.String())
	}
	rig.agePoll(t, jobID)
	if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"completed"`) {
		t.Fatalf("poll 2 must show completed: %s", w.Body.String())
	}
	var task VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
		t.Fatalf("task row missing: %v", err)
	}
	return &task
}

// readTaskThroughDomain re-reads a completed task the way the caller's
// next poll would — through the domain service and the test store's row
// conversion — so an observation those conversions drop cannot pass.
func readTaskThroughDomain(t *testing.T, rig *videoRig, jobID string) *VideoTask {
	t.Helper()
	task, err := rig.svc.videoTasks.Get(context.Background(), rig.key.ID, jobID, time.Now())
	if err != nil {
		t.Fatalf("domain read: %v", err)
	}
	return task
}

// assertRequestedSecondsStandIn submits an 8-second ask whose completion
// answer reports no duration anywhere and asserts the poller's
// requested-seconds stand-in: the task lands completed with 8 seconds on
// the whole-second column and 8000 on the millisecond one.
func assertRequestedSecondsStandIn(t *testing.T, rig *videoRig) {
	t.Helper()
	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":8,"size":"1280x720"}`)
	if task.Status != VideoTaskCompleted || task.ResultURL == "" {
		t.Fatalf("task must complete with its video: %+v", task)
	}
	if task.UsageSeconds != 8 {
		t.Fatalf("stand-in usage seconds = %d, want 8", task.UsageSeconds)
	}
	if task.UsageMs == nil || *task.UsageMs != 8000 {
		t.Fatalf("stand-in usage ms = %v, want 8000", task.UsageMs)
	}
	observed := readTaskThroughDomain(t, rig, task.ID)
	if observed.UsageMs == nil || *observed.UsageMs != 8000 {
		t.Fatalf("the stand-in must survive the read back, got %v", observed.UsageMs)
	}
}

// TestVideoTokenBillingSettlesEndToEnd drives the whole token-billed arc
// over this package's test adapters (the gateway package cannot import
// the production osswire wiring; the production adapters' snapshot
// round-trip is pinned by the osswire package's own test) — submit prices
// the snapshot onto the row, the completion's own duration and token
// count both land, and the settlement reads the snapshot: the bill is the
// reported token count at the submit-time price, and the request row
// reads in the token unit with no duration on it even though the
// completion carried one (the CSV's billing-unit decision keys on exactly
// those columns; its rendering is pinned in the log service's own tests).
// A row converter that drops the snapshot, or a projection that leaks
// duration onto a token row, turns these assertions red.
func TestVideoTokenBillingSettlesEndToEnd(t *testing.T) {
	const wantSnapshot = `{"billing_mode":"video_token","resolution":"720P","unit_price":70}`
	rig := newVideoArkRig(t, "doubao-seedance-2-5-260128")
	// One tier row priced 70 — its meaning flips with the billing mode, so
	// the same table prices per million tokens once the mode is switched.
	rig.priceVideo(t, 70, nil)
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
		Update("billing_mode", BillingModeVideoToken).Error; err != nil {
		t.Fatalf("seed token billing: %v", err)
	}
	// The completion carries both facts a token-priced task can report: the
	// vendor's duration echo (5 on a 5-second ask) and the billing count.
	rig.upstream.arkTasks["ark-task-1"] = []string{
		`{"id":"ark-task-1","status":"running"}`,
		`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":5,"usage":{"completion_tokens":108000,"total_tokens":108000}}`,
	}

	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":5}`)
	// The submit-side bound is the token estimate's upper bound: the
	// widest 720P cell at 24 frames, priced and margined.
	if task.EstimatedMicros != 8_368_360 {
		t.Fatalf("the token reservation = %d, want 8368360", task.EstimatedMicros)
	}
	if task.PricingSnapshot != wantSnapshot {
		t.Fatalf("the row must carry the submit-time snapshot, got %q", task.PricingSnapshot)
	}
	// The bill is the reported count at the snapshot price, not the
	// reservation and not the echoed duration.
	if !task.Billed || task.BilledMicros != 7_560_000 {
		t.Fatalf("the token bill must be 7560000, got billed=%v micros=%d", task.Billed, task.BilledMicros)
	}
	if task.UsageTokens == nil || *task.UsageTokens != 108000 {
		t.Fatalf("the row must keep the reported token count, got %v", task.UsageTokens)
	}
	// The observed duration stays on the task row for the record.
	if task.UsageSeconds != 5 || task.UsageMs == nil || *task.UsageMs != 5000 {
		t.Fatalf("the echoed duration must land on the task row, got %d/%v", task.UsageSeconds, task.UsageMs)
	}
	if spent := rig.keySpent(t); spent != 7_560_000 {
		t.Fatalf("the key must be charged the token bill once, spent=%d", spent)
	}

	// The request row reads in the token unit: the count and the snapshot
	// land, the duration does not — not even one the completion carried.
	log := videoRequestLog(t, rig)
	if log.OutputTokens != 108000 || log.UsageSeconds != 0 || log.UsageMS != nil {
		t.Fatalf("the request row must read in tokens: output=%d seconds=%d ms=%v",
			log.OutputTokens, log.UsageSeconds, log.UsageMS)
	}
	if !log.CostKnown || log.CostMicros != 7_560_000 {
		t.Fatalf("the request row must carry the known cost, got %d known=%v", log.CostMicros, log.CostKnown)
	}
	if log.VideoPricingSnapshot != wantSnapshot {
		t.Fatalf("the request row must carry the submit-time snapshot, got %q", log.VideoPricingSnapshot)
	}
}

func TestArkTokenUsageReachesTheTaskRow(t *testing.T) {
	rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
	// The vendor's duration figure is 4 on a 5-second ask, and the token
	// count rides beside it — neither number is one the requested-seconds
	// stand-in could produce.
	rig.upstream.arkTasks["ark-task-1"] = []string{
		`{"id":"ark-task-1","status":"running"}`,
		`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":4,"usage":{"completion_tokens":108000,"total_tokens":999999}}`,
	}
	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":5,"size":"1280x720"}`)
	if task.UsageSeconds != 4 {
		t.Fatalf("usage seconds = %d, want 4", task.UsageSeconds)
	}
	if task.UsageMs == nil || *task.UsageMs != 4000 {
		t.Fatalf("usage ms = %v, want 4000", task.UsageMs)
	}
	if task.UsageTokens == nil || *task.UsageTokens != 108000 {
		t.Fatalf("usage tokens = %v, want the completion count 108000", task.UsageTokens)
	}
	observed := readTaskThroughDomain(t, rig, task.ID)
	if observed.UsageMs == nil || *observed.UsageMs != 4000 || observed.UsageTokens == nil || *observed.UsageTokens != 108000 {
		t.Fatalf("the observation must survive the read back, got %v/%v", observed.UsageMs, observed.UsageTokens)
	}
}

// The DashScope answer's own duration beats the requested-seconds
// stand-in: a 5.5-second clip delivered on an 8-second ask bills the
// observed milliseconds (and the whole-second projection rounds the same
// figure), unreachable by the stand-in — the pin that dies if the
// poller stops carrying the answer's usage through, or if the fallback
// stops deferring to it.
func TestPollDashScopeObservedDurationBeatsFallback(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":5.5}}`,
	}
	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":8,"size":"1280x720"}`)
	if task.UsageSeconds != 6 {
		t.Fatalf("usage seconds = %d, want the observed figure rounded to 6", task.UsageSeconds)
	}
	if task.UsageMs == nil || *task.UsageMs != 5500 {
		t.Fatalf("usage ms = %v, want the vendor's own 5500", task.UsageMs)
	}
	observed := readTaskThroughDomain(t, rig, task.ID)
	if observed.UsageMs == nil || *observed.UsageMs != 5500 {
		t.Fatalf("the observation must survive the read back, got %v", observed.UsageMs)
	}
}

func TestKlingObservedDurationReachesTheTaskRow(t *testing.T) {
	rig := newVideoKlingRig(t, "kling-3.0-turbo")
	// The delivered clip reports 4.0 seconds on a 5-second ask: shorter
	// than what was requested, and unreachable by the stand-in.
	rig.upstream.klingTasks["kling-task-1"] = []string{
		`{"code":0,"data":[{"id":"kling-task-1","status":"processing"}]}`,
		`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":"4.0"}]}]}`,
	}
	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":5,"size":"1280x720"}`)
	if task.UsageSeconds != 4 {
		t.Fatalf("usage seconds = %d, want 4", task.UsageSeconds)
	}
	if task.UsageMs == nil || *task.UsageMs != 4000 {
		t.Fatalf("usage ms = %v, want 4000", task.UsageMs)
	}
	observed := readTaskThroughDomain(t, rig, task.ID)
	if observed.UsageMs == nil || *observed.UsageMs != 4000 {
		t.Fatalf("the observation must survive the read back, got %v", observed.UsageMs)
	}
}

func TestKlingBillingDurationReachesTheTaskRow(t *testing.T) {
	// Each completion reports a 4.2-second clip on a five-second ask, so
	// the delivered figure (4) and the requested-seconds fallback (5) are
	// two stand-ins a stated figure has to beat to show it was read.
	for _, tc := range []struct {
		name, usage string
		wantMs      int64
		wantSecs    int
		wantSpent   int64
	}{
		{"the stated billing duration bills", `,"usage":{"input_duration":"0","output_duration":"5"}`, 5000, 5, 5_000_000},
		{"a stated figure unlike both stand-ins bills as stated", `,"usage":{"input_duration":"0","output_duration":"6"}`, 6000, 6, 6_000_000},
		{"the delivered duration bills without a usage block", "", 4200, 4, 4_200_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newVideoKlingRig(t, "kling-4.0")
			rig.priceVideo(t, 1.0, nil)
			rig.upstream.klingTasks["kling-task-1"] = []string{
				`{"code":0,"data":[{"id":"kling-task-1","status":"processing"}]}`,
				`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded","outputs":[{"type":"video","url":"` + rig.server.URL + `/media/v.mp4","duration":"4.2"}]` + tc.usage + `}]}`,
			}
			task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":5,"size":"1280x720"}`)
			if task.UsageSeconds != tc.wantSecs {
				t.Fatalf("usage seconds = %d, want %d", task.UsageSeconds, tc.wantSecs)
			}
			if task.UsageMs == nil || *task.UsageMs != tc.wantMs {
				t.Fatalf("usage ms = %v, want %d", task.UsageMs, tc.wantMs)
			}
			observed := readTaskThroughDomain(t, rig, task.ID)
			if observed.UsageMs == nil || *observed.UsageMs != tc.wantMs {
				t.Fatalf("the observation must survive the read back, got %v", observed.UsageMs)
			}
			if spent := rig.keySpent(t); spent != tc.wantSpent {
				t.Fatalf("the key must be charged the reported seconds, spent=%d, want %d", spent, tc.wantSpent)
			}
		})
	}
}

func TestMiniMaxObservedSecondsReachTheTaskRow(t *testing.T) {
	rig := newVideoMiniMaxRig(t, "MiniMax-H3")
	// The usage output states 6 seconds on an 8-second ask (the echo
	// beside it repeats the ask): the stated output is what lands, and no
	// stand-in could produce it.
	rig.upstream.minimaxTasks["mm-task-1"] = []string{
		`{"task":{"id":"mm-task-1","status":"running"}}`,
		`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"},"duration":8,"usage":{"total_seconds":6,"input_seconds":0,"output_seconds":6,"input_image_count":0}}}`,
	}
	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"p","seconds":8,"size":"1280x720"}`)
	if task.UsageSeconds != 6 {
		t.Fatalf("usage seconds = %d, want 6", task.UsageSeconds)
	}
	if task.UsageMs == nil || *task.UsageMs != 6000 {
		t.Fatalf("usage ms = %v, want 6000", task.UsageMs)
	}
	observed := readTaskThroughDomain(t, rig, task.ID)
	if observed.UsageMs == nil || *observed.UsageMs != 6000 {
		t.Fatalf("the observation must survive the read back, got %v", observed.UsageMs)
	}
}

// The served model the usage block names reaches the task row through the
// same poll the usage rides in on — the settlement's served-model
// repricing reads exactly that column. Only the DashScope documents
// define the field, so the other dialects' same-shaped usage blocks leave
// the column exactly as they found it: named by the vendor or not, a
// poll never invents the account.
func TestVideoServedModelReachesTaskRow(t *testing.T) {
	t.Run("dashscope names the served model", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"RUNNING"},"usage":{}}`,
			// The vendor's documented success answer verbatim: the usage
			// block carries served_model beside the duration.
			wanTaskSuccessBody,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"a golden retriever on a beach","seconds":5,"size":"1280x720"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		jobID := jobIDOf(t, w)
		rig.poll(t, rig.key, jobID)
		rig.agePoll(t, jobID)
		rig.poll(t, rig.key, jobID)
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.Status != VideoTaskCompleted {
			t.Fatalf("the poll must complete the task, got %s", task.Status)
		}
		if task.ServedModel == nil || *task.ServedModel != "wan3.0-video" {
			t.Fatalf("the served model must reach the task row, got %v", task.ServedModel)
		}
	})

	t.Run("dashscope without the field leaves the row untouched", func(t *testing.T) {
		rig := newVideoRig(t, "wan3.0-video")
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"RUNNING"},"usage":{}}`,
			`{"output":{"task_status":"SUCCEEDED","video_url":"https://v.mp4"},"usage":{"duration":5.0}}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"a golden retriever on a beach","seconds":5,"size":"1280x720"}`)
		if w.Code != http.StatusOK {
			t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
		}
		jobID := jobIDOf(t, w)
		rig.poll(t, rig.key, jobID)
		rig.agePoll(t, jobID)
		rig.poll(t, rig.key, jobID)
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("task row missing: %v", err)
		}
		if task.ServedModel != nil {
			t.Fatalf("an answer that names no model must leave the column NULL, got %v", task.ServedModel)
		}
	})

	for _, dialect := range []struct {
		name string
		rig  func(t *testing.T) *videoRig
		body string
	}{
		{"ark", func(t *testing.T) *videoRig { return newVideoArkRig(t, "doubao-seedance-2-0-260128") },
			`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"https://up.test/v.mp4"},` +
				`"usage":{"completion_tokens":12902,"served_model":"wan3.0-video"}}`},
		{"kling", func(t *testing.T) *videoRig { return newVideoKlingRig(t, "kling-3.0-turbo") },
			`{"code":0,"data":[{"id":"kling-task-1","status":"succeeded",` +
				`"outputs":[{"type":"video","url":"https://up.test/v.mp4"}],` +
				`"usage":{"input_duration":5,"output_duration":5,"served_model":"wan3.0-video"}}]}`},
		{"minimax", func(t *testing.T) *videoRig { return newVideoMiniMaxRig(t, "MiniMax-H3") },
			`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"https://up.test/v.mp4"},` +
				`"usage":{"served_model":"wan3.0-video"}}}`},
	} {
		t.Run(dialect.name+" ignores a same-shaped usage block", func(t *testing.T) {
			rig := dialect.rig(t)
			switch dialect.name {
			case "ark":
				rig.upstream.arkTasks["ark-task-1"] = []string{
					`{"id":"ark-task-1","status":"running"}`,
					dialect.body,
				}
			case "kling":
				rig.upstream.klingTasks["kling-task-1"] = []string{
					`{"code":0,"data":[{"id":"kling-task-1","status":"processing"}]}`,
					dialect.body,
				}
			case "minimax":
				rig.upstream.minimaxTasks["mm-task-1"] = []string{
					`{"task":{"id":"mm-task-1","status":"running"}}`,
					dialect.body,
				}
			}
			_, w := rig.submit(t, `{"model":"video-model","prompt":"a golden retriever on a beach","seconds":5,"size":"1280x720"}`)
			if w.Code != http.StatusOK {
				t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
			}
			jobID := jobIDOf(t, w)
			rig.poll(t, rig.key, jobID)
			rig.agePoll(t, jobID)
			rig.poll(t, rig.key, jobID)
			var task VideoTask
			if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
				t.Fatalf("task row missing: %v", err)
			}
			if task.Status != VideoTaskCompleted {
				t.Fatalf("the poll must complete the task, got %s", task.Status)
			}
			if task.ServedModel != nil {
				t.Fatalf("the %s dialect does not define served_model and must leave the column NULL, got %v", dialect.name, task.ServedModel)
			}
		})
	}
}

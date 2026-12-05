package gateway

// The usage-observation battery, end to end against the scripted video
// upstreams: what a poll answer reports about the delivered clip must
// reach the task row — at the precision the vendor reported it, and with
// the requested-seconds fallback standing in when a completion arrives
// without a duration of its own.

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

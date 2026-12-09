package gateway

// The cancel route's battery, against the same scripted wan upstream the
// submit/poll e2e runs on: routing and ownership, the race guard's arms
// (an upstream that already finished, one already rendering, one that
// cannot be asked), the three vendors' cancel verbs on the wire, and the
// full submit → cancel → poll loop with its zero bill and its audit row.

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	ycrypto "github.com/yolorouter/yolorouter/pkg/crypto"
)

// foreignKeyOf seeds a second key the rig's jobs do not belong to.
func foreignKeyOf(t *testing.T, rig *videoRig) *APIKey {
	t.Helper()
	now := time.Now().UTC()
	foreign := &APIKey{KeyHash: ycrypto.HashToken("sk-yr-cancel-foreign"), KeyPrefix: "sk-yr-cancel-foreign", Status: APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := rig.db.Create(foreign).Error; err != nil {
		t.Fatalf("seed foreign key: %v", err)
	}
	return foreign
}

// cancelAuditRow reads the one cancel audit row a test's fixed request id
// produced.
func cancelAuditRow(t *testing.T, rig *videoRig) model.RequestLog {
	t.Helper()
	var row model.RequestLog
	if err := rig.db.Where("request_id = ? AND source = ?", "req-video-cancel", model.RequestLogSourceVideoCancel).
		First(&row).Error; err != nil {
		t.Fatalf("the cancel action must leave one audit row: %v", err)
	}
	return row
}

// TestCancelRouting pins the route's edges: a foreign or unknown id is
// the same 404 (existence is not confirmed across keys), an already
// finished job answers 400 with its state, and a kling job answers 400
// naming the unsupported upstream — reached without dialling anything,
// because that vendor documents no cancel route at all.
func TestCancelRouting(t *testing.T) {
	t.Run("a foreign key reads the same 404 an unknown id does", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		foreign := foreignKeyOf(t, rig)
		owned := rig.cancel(t, foreign, jobID)
		unknown := rig.cancel(t, rig.key, "vid_does-not-exist")
		if owned.Code != http.StatusNotFound || unknown.Code != http.StatusNotFound {
			t.Fatalf("both misses must read 404, got %d and %d", owned.Code, unknown.Code)
		}
		if owned.Body.String() != unknown.Body.String() {
			t.Fatalf("a foreign id must be indistinguishable from an unknown one: %q vs %q", owned.Body.String(), unknown.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskPending {
			t.Fatalf("a 404 cancel must leave the row untouched, got %q", task.Status)
		}
	})
	t.Run("a finished job answers 400 with its state", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":8}}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"completed"`) {
			t.Fatalf("fixture: the job must finish first: %s", w.Body.String())
		}
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("a completed job must refuse cancellation with 400, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "already finished") || !strings.Contains(w.Body.String(), "completed") {
			t.Fatalf("the refusal must name the state it stands in: %s", w.Body.String())
		}
		row := cancelAuditRow(t, rig)
		if row.StatusCode != http.StatusBadRequest || row.FailReason == nil || *row.FailReason != "video_cancel_terminal" {
			t.Fatalf("the audit row must carry the refusal, got %d %v", row.StatusCode, row.FailReason)
		}
	})
	t.Run("a kling job answers 400 before any upstream dial", func(t *testing.T) {
		rig := newVideoKlingRig(t, "kling-3.0-turbo")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("a kling job must refuse cancellation locally, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "does not support cancellation") {
			t.Fatalf("the refusal must name the unsupported upstream: %s", w.Body.String())
		}
		if rig.upstream.queryHits != 0 || rig.upstream.cancelHitsTotal != 0 {
			t.Fatalf("the kling refusal must reach no upstream route, queries=%d cancels=%d", rig.upstream.queryHits, rig.upstream.cancelHitsTotal)
		}
		row := cancelAuditRow(t, rig)
		if row.FailReason == nil || *row.FailReason != "video_cancel_unsupported" {
			t.Fatalf("the audit row must carry the unsupported word, got %v", row.FailReason)
		}
	})
}

// TestCancelRaceUpstreamTerminal is the race guard's family: the gateway
// row still reads non-terminal, but the upstream may have already
// finished the render — and on the two vendors whose DELETE removes a
// finished task's RECORD, sending the cancel verb now would destroy the
// result the vendor billed for. Every arm here pins the same rule from a
// different corner: ask first, land what the answer says, and never dial
// the cancel verb on a task the upstream already finished. The
// query-failure arm pins the quiet corner: an upstream that cannot be
// asked answers 409, changes nothing, accelerates nothing, and the next
// round speaks.
func TestCancelRaceUpstreamTerminal(t *testing.T) {
	t.Run("an ark cancel on an already-succeeded task settles it and never DELETEs", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.arkTasks["ark-task-1"] = []string{
			`{"id":"ark-task-1","status":"succeeded","content":{"video_url":"` + rig.server.URL + `/media/v.mp4"},"duration":8}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict {
			t.Fatalf("an upstream-finished task must answer 409, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "already finished") || !strings.Contains(w.Body.String(), "completed") {
			t.Fatalf("the 409 must name the actual terminal state: %s", w.Body.String())
		}
		if rig.upstream.cancelHitsTotal != 0 {
			t.Fatalf("the cancel verb must never reach a finished task, deletes=%d", rig.upstream.cancelHitsTotal)
		}
		if rig.upstream.queryHits < 1 {
			t.Fatalf("the race guard must have asked the upstream first, queries=%d", rig.upstream.queryHits)
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskCompleted || task.ResultURL == "" {
			t.Fatalf("the fresh answer must have landed on the row, got %q", task.Status)
		}
		if spent := rig.keySpent(t); spent != 4_000_000 {
			t.Fatalf("the landed completion must settle once, spent=%d", spent)
		}
		row := cancelAuditRow(t, rig)
		if row.StatusCode != http.StatusConflict || row.FailReason == nil || *row.FailReason != "video_cancel_terminal" {
			t.Fatalf("the audit row must carry the conflict, got %d %v", row.StatusCode, row.FailReason)
		}
	})
	t.Run("a minimax cancel on an already-succeeded task settles it and never DELETEs", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		rig.priceVideo(t, 0.5, nil)
		rig.upstream.minimaxTasks["mm-task-1"] = []string{
			`{"task":{"id":"mm-task-1","status":"succeeded","content":{"url":"` + rig.server.URL + `/media/v.mp4"},"duration":8}}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict || rig.upstream.cancelHitsTotal != 0 {
			t.Fatalf("the finished task must 409 with zero cancel verbs, got %d deletes=%d body=%s", w.Code, rig.upstream.cancelHitsTotal, w.Body.String())
		}
		if spent := rig.keySpent(t); spent != 4_000_000 {
			t.Fatalf("the landed completion must settle once, spent=%d", spent)
		}
	})
	t.Run("an upstream already cancelled stands answered, 409 with its state", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		rig.upstream.tasks["up-task-1"] = []string{
			`{"output":{"task_status":"CANCELED"},"usage":{}}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict {
			t.Fatalf("an upstream-cancelled task must answer 409, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "cancelled") {
			t.Fatalf("the 409 must name the actual terminal state: %s", w.Body.String())
		}
		if rig.upstream.cancelHitsTotal != 0 {
			t.Fatalf("no cancel verb may ride a task the upstream already finished, deletes=%d", rig.upstream.cancelHitsTotal)
		}
	})
	t.Run("a query that fails answers 409 and leaves the task for the next round", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p","seconds":8}`)
		jobID := jobIDOf(t, w)
		rig.upstream.queriesFail = true
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict {
			t.Fatalf("an unaskable upstream must answer 409, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.cancelHitsTotal != 0 {
			t.Fatalf("no cancel verb may ride a query that failed, deletes=%d", rig.upstream.cancelHitsTotal)
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskPending {
			t.Fatalf("a failed query must leave the row as it stood, got %q", task.Status)
		}
		if spent := rig.keySpent(t); spent != 0 {
			t.Fatalf("nothing was charged, spent=%d", spent)
		}
		// The next round speaks: the failure accelerated nothing and the
		// cancel's fresh query claimed no poll stamp, so the row is due a
		// normal poll right away — and reads the scripted RUNNING.
		rig.upstream.queriesFail = false
		rig.upstream.tasks["up-task-1"] = []string{`{"output":{"task_status":"RUNNING"},"usage":{}}`}
		if w := rig.poll(t, rig.key, jobID); !strings.Contains(w.Body.String(), `"in_progress"`) {
			t.Fatalf("the task must speak for itself next round, got %s", w.Body.String())
		}
	})
}

// TestCancelForwarding pins each vendor's cancel verb on the wire and the
// running arm: a queued answer sends the dialect's own route with its own
// method, a running answer refuses without dialling, and every success
// lands the row on cancelled with the wire's folded rendering.
func TestCancelForwarding(t *testing.T) {
	t.Run("dashscope cancels a PENDING task on the POST cancel route", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		rig.upstream.tasks["up-task-1"] = []string{`{"output":{"task_status":"PENDING"},"usage":{}}`}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusOK {
			t.Fatalf("a queued task must cancel, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastCancelPath != "/api/v1/tasks/up-task-1/cancel" || rig.upstream.lastCancelMeth != http.MethodPost {
			t.Fatalf("the dashscope cancel verb is wrong: %s %s", rig.upstream.lastCancelMeth, rig.upstream.lastCancelPath)
		}
		if !strings.HasPrefix(rig.upstream.lastAuthHeader, "Bearer ") {
			t.Fatalf("the cancel verb must carry the bearer, got %q", rig.upstream.lastAuthHeader)
		}
		var res struct {
			Status string `json:"status"`
			Error  *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("cancel answer: %v (%s)", err, w.Body.String())
		}
		if res.Status != "failed" || res.Error == nil || res.Error.Code != "task_cancelled" {
			t.Fatalf("the cancelled job must render folded: %s", w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskCancelled || task.ErrorCode != "task_cancelled" {
			t.Fatalf("the row must stand cancelled, got %q %q", task.Status, task.ErrorCode)
		}
		row := cancelAuditRow(t, rig)
		if row.StatusCode != http.StatusOK || row.FailReason != nil {
			t.Fatalf("the success audit row must carry no refusal, got %d %v", row.StatusCode, row.FailReason)
		}
	})
	t.Run("ark cancels a queued task on the DELETE task resource", func(t *testing.T) {
		rig := newVideoArkRig(t, "doubao-seedance-2-0-260128")
		rig.upstream.arkTasks["ark-task-1"] = []string{`{"id":"ark-task-1","status":"queued"}`}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusOK {
			t.Fatalf("a queued ark task must cancel, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastCancelPath != "/api/v3/contents/generations/tasks/ark-task-1" || rig.upstream.lastCancelMeth != http.MethodDelete {
			t.Fatalf("the ark cancel verb is wrong: %s %s", rig.upstream.lastCancelMeth, rig.upstream.lastCancelPath)
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskCancelled {
			t.Fatalf("the row must stand cancelled, got %q", task.Status)
		}
	})
	t.Run("minimax cancels a queued task on the DELETE task resource", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		rig.upstream.minimaxTasks["mm-task-1"] = []string{`{"task":{"id":"mm-task-1","status":"queued"}}`}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusOK {
			t.Fatalf("a queued minimax task must cancel, got %d %s", w.Code, w.Body.String())
		}
		if rig.upstream.lastCancelPath != "/v2/video_generation/mm-task-1" || rig.upstream.lastCancelMeth != http.MethodDelete {
			t.Fatalf("the minimax cancel verb is wrong: %s %s", rig.upstream.lastCancelMeth, rig.upstream.lastCancelPath)
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskCancelled {
			t.Fatalf("the row must stand cancelled, got %q", task.Status)
		}
	})
	t.Run("a running task answers 409 without dialling the cancel verb", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		rig.upstream.tasks["up-task-1"] = []string{`{"output":{"task_status":"RUNNING"},"usage":{}}`}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict {
			t.Fatalf("a rendering task must answer 409, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "already rendering") {
			t.Fatalf("the 409 must say the task runs on: %s", w.Body.String())
		}
		if rig.upstream.cancelHitsTotal != 0 {
			t.Fatalf("a running task must not be dialled with the cancel verb, deletes=%d", rig.upstream.cancelHitsTotal)
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskProcessing {
			t.Fatalf("the task must keep running, got %q", task.Status)
		}
		row := cancelAuditRow(t, rig)
		if row.FailReason == nil || *row.FailReason != "video_cancel_running" {
			t.Fatalf("the audit row must carry the running word, got %v", row.FailReason)
		}
	})
	t.Run("a dashscope verb the vendor refuses is a 409, not a gateway fault", func(t *testing.T) {
		rig := newVideoRig(t, "wan2.7-t2v")
		rig.upstream.tasks["up-task-1"] = []string{`{"output":{"task_status":"PENDING"},"usage":{}}`}
		// The fresh query says queued, the verb goes out, and the vendor
		// refuses it with its own UnsupportedOperation — the corner the
		// race guard cannot see coming, answered as an unconfirmed
		// cancellation with the row exactly as it stood.
		rig.upstream.cancelScripts["up-task-1"] = wanCancelScript{
			status: http.StatusBadRequest,
			body:   `{"code":"UnsupportedOperation","message":"task is not PENDING"}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict {
			t.Fatalf("a refused verb must answer 409, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "could not be confirmed") {
			t.Fatalf("the 409 must say the cancellation did not land: %s", w.Body.String())
		}
		if rig.upstream.cancelHitsTotal != 1 {
			t.Fatalf("the refused verb must have gone out exactly once, cancels=%d", rig.upstream.cancelHitsTotal)
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskPending {
			t.Fatalf("a refused cancellation must leave the row untouched, got %q", task.Status)
		}
		row := cancelAuditRow(t, rig)
		if row.FailReason == nil || *row.FailReason != "video_cancel_unconfirmed" {
			t.Fatalf("the audit row must carry the unconfirmed word, got %v", row.FailReason)
		}
	})
	t.Run("a minimax delete answering the deleted action is not read as a cancellation", func(t *testing.T) {
		rig := newVideoMiniMaxRig(t, "MiniMax-H3")
		rig.upstream.minimaxTasks["mm-task-1"] = []string{`{"task":{"id":"mm-task-1","status":"queued"}}`}
		// The fresh query says queued and the verb goes out, but the
		// vendor answers with the deleted action — the record-removal arm
		// the guard exists to keep unreachable. Reading it as success
		// would land cancelled on a row whose upstream record is gone;
		// the answer is the same unconfirmed 409, the row untouched.
		rig.upstream.cancelScripts["mm-task-1"] = wanCancelScript{
			status: http.StatusOK,
			body:   `{"task_id":"mm-task-1","action":"deleted","status":"deleted"}`,
		}
		_, w := rig.submit(t, `{"model":"video-model","prompt":"p"}`)
		jobID := jobIDOf(t, w)
		w = rig.cancel(t, rig.key, jobID)
		if w.Code != http.StatusConflict {
			t.Fatalf("a deleted-action answer must not cancel, got %d %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "could not be confirmed") {
			t.Fatalf("the 409 must say the cancellation did not land: %s", w.Body.String())
		}
		var task VideoTask
		if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if task.Status != VideoTaskPending {
			t.Fatalf("the row must not stand cancelled on a deleted answer, got %q", task.Status)
		}
	})
}

// TestCancelE2E walks the whole loop once on a priced mapping: submit →
// cancel inside the upstream's PENDING window → the cancelled terminal
// the next poll reads back — billed at nothing, audited once, and never
// queried again, because a terminal row is nobody's poll target.
func TestCancelE2E(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.tasks["up-task-1"] = []string{`{"output":{"task_status":"PENDING"},"usage":{}}`}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"a calico cat at a piano","seconds":8,"size":"1024x1792"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)

	// The cancel inside the PENDING window: 200 with the updated job
	// resource, the wire's folded rendering of the internal cancelled.
	w = rig.cancel(t, rig.key, jobID)
	if w.Code != http.StatusOK {
		t.Fatalf("cancel status = %d, body %s", w.Code, w.Body.String())
	}
	var doc struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Error  *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatalf("cancel answer is not a job resource: %v", err)
	}
	if doc.ID != jobID || doc.Status != "failed" || doc.Error == nil || doc.Error.Code != "task_cancelled" {
		t.Fatalf("the cancelled resource must fold cancelled onto the error channel: %s", w.Body.String())
	}

	// Zero billing, on the row and on the key.
	var task VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&task).Error; err != nil {
		t.Fatalf("reload task: %v", err)
	}
	if task.Status != VideoTaskCancelled || task.Billed || task.BilledMicros != 0 {
		t.Fatalf("a cancelled job must stand unbilled, got %+v", task)
	}
	if spent := rig.keySpent(t); spent != 0 {
		t.Fatalf("a cancelled job must bill nothing, spent=%d", spent)
	}

	// The cancelled job is terminal: the next poll reads the row without
	// asking the upstream again — the terminal check answers before any
	// due-poll logic can dial anything.
	hitsBefore := rig.upstream.queryHits
	w = rig.poll(t, rig.key, jobID)
	if !strings.Contains(w.Body.String(), `"task_cancelled"`) {
		t.Fatalf("the poll must read the cancelled terminal back: %s", w.Body.String())
	}
	if rig.upstream.queryHits != hitsBefore {
		t.Fatalf("a cancelled job must never be queried again, hits %d → %d", hitsBefore, rig.upstream.queryHits)
	}

	// Exactly one audit row for the action, on the submit's own key.
	var auditCount int64
	rig.db.Model(&model.RequestLog{}).
		Where("source = ? AND api_key_id = ?", model.RequestLogSourceVideoCancel, rig.key.ID).
		Count(&auditCount)
	if auditCount != 1 {
		t.Fatalf("one cancel action must leave exactly one audit row, got %d", auditCount)
	}

	// The submit itself still owns its request row — the audit row is a
	// second one, not an overwrite.
	var logCount int64
	rig.db.Model(&model.RequestLog{}).Where("model_name = ?", "video-model").Count(&logCount)
	if logCount < 2 {
		t.Fatalf("the submit row and the cancel audit row must both exist, got %d", logCount)
	}
}

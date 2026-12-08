package providerclient

// The video probe battery: a mapping is healthy when the task
// conversation works — a submit the upstream accepts and one query it
// answers — not when a render finishes inside the probe's budget.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// probeRecorderStub is the in-package recorder stub: it captures what the
// probe reports so the payload tests can pin the row's material — the
// accepted submit's arguments and the first query's normalized answer.
type probeRecorderStub struct {
	submits []VideoProbeSubmit
	results []struct {
		taskID string
		answer VideoProbeTaskAnswer
	}
}

func (s *probeRecorderStub) RecordVideoProbeSubmit(_ context.Context, submit VideoProbeSubmit) {
	s.submits = append(s.submits, submit)
}

func (s *probeRecorderStub) RecordVideoProbeResult(_ context.Context, taskID string, answer VideoProbeTaskAnswer) {
	s.results = append(s.results, struct {
		taskID string
		answer VideoProbeTaskAnswer
	}{taskID, answer})
}

// An accepted submit is a real render the vendor bills for, so the probe
// reports it to the context's recorder before the query runs, and the
// first query's normalized answer right after it — the two reports the
// probe task row's whole record hangs on.
func TestVideoGenerationProbeRecordsSubmitAndFirstQuery(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-9","task_status":"PENDING"},"request_id":"r"}`))
		case "/api/v1/tasks/t-9":
			_, _ = w.Write([]byte(`{"output":{"task_status":"RUNNING"},"usage":{}}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	recorder := &probeRecorderStub{}
	ctx := WithVideoProbeRecorder(t.Context(), recorder)
	res, err := c.TestVideoGeneration(ctx, srv.URL, "sk-abcdef123456", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestSuccess {
		t.Fatalf("the probe verdict is untouched by recording, got %+v", res)
	}
	if len(recorder.submits) != 1 {
		t.Fatalf("exactly one accepted submit must be reported, got %d", len(recorder.submits))
	}
	submit := recorder.submits[0]
	if submit.ProviderTaskID != "t-9" || submit.Model != "wan2.7-t2v" {
		t.Fatalf("the submit report must carry the task id and the model, got %+v", submit)
	}
	if submit.Resolution != "720P" || submit.Seconds != 2 {
		t.Fatalf("the submit report must carry the probe's own ask (wan2.7: 720P, 2s), got %+v", submit)
	}
	if len(recorder.results) != 1 || recorder.results[0].taskID != "t-9" {
		t.Fatalf("the first query must be reported against the submitted task, got %+v", recorder.results)
	}
	if recorder.results[0].answer.Status != "processing" {
		t.Fatalf("a RUNNING answer must normalize to the poll side's word, got %+v", recorder.results[0].answer)
	}
}

// The served model the usage block names crosses the probe's report —
// the task row the probe earned records the downgrade exactly as a
// routed poll's row would — and an answer that names none reports none.
func TestVideoGenerationProbeReportsServedModel(t *testing.T) {
	withDashScopeBase(t)

	var servedInUsage string
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-sm","task_status":"PENDING"},"request_id":"r"}`))
		case "/api/v1/tasks/t-sm":
			usage := `{"duration":5.0`
			if servedInUsage != "" {
				usage += `,"served_model":"` + servedInUsage + `"`
			}
			usage += `}`
			_, _ = w.Write([]byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://v.mp4"},"usage":` + usage + `}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	run := func() *probeRecorderStub {
		recorder := &probeRecorderStub{}
		ctx := WithVideoProbeRecorder(t.Context(), recorder)
		res, err := c.TestVideoGeneration(ctx, srv.URL, "sk-test", "wan2.7-t2v")
		if err != nil {
			t.Fatalf("probe errored: %v", err)
		}
		if res.Outcome != TestSuccess {
			t.Fatalf("the probe verdict is untouched by the served-model read, got %+v", res)
		}
		if len(recorder.results) != 1 {
			t.Fatalf("the first query must be reported, got %d", len(recorder.results))
		}
		return recorder
	}

	servedInUsage = "wan3.0-video"
	recorder := run()
	if recorder.results[0].answer.ServedModel != "wan3.0-video" {
		t.Fatalf("the served model must cross the probe's report, got %q", recorder.results[0].answer.ServedModel)
	}

	servedInUsage = ""
	recorder = run()
	if recorder.results[0].answer.ServedModel != "" {
		t.Fatalf("an answer that names no model must report none, got %q", recorder.results[0].answer.ServedModel)
	}
}

// A submit the upstream refuses starts no render — no row, no report.
func TestVideoGenerationProbeRecordsNothingOnFailedSubmit(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key","type":"invalid_request_error","code":"invalid_api_key"}}`))
	})
	defer srv.Close()

	recorder := &probeRecorderStub{}
	ctx := WithVideoProbeRecorder(t.Context(), recorder)
	res, err := c.TestVideoGeneration(ctx, srv.URL, "sk-bad", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestAuthFailed {
		t.Fatalf("a 401 submit must classify as auth failure, got %+v", res)
	}
	if len(recorder.submits) != 0 || len(recorder.results) != 0 {
		t.Fatalf("a refused submit must record nothing, got %+v", recorder)
	}
}

// The row is written BEFORE the query: a query that dies (or hangs past
// its budget) leaves a billable render upstream, and the submit report is
// what keeps it from being invisible. The verdict keeps its own words.
func TestVideoGenerationProbeRecordsSubmitEvenWhenQueryDies(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-1","task_status":"PENDING"},"request_id":"r"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	defer srv.Close()

	recorder := &probeRecorderStub{}
	ctx := WithVideoProbeRecorder(t.Context(), recorder)
	res, err := c.TestVideoGeneration(ctx, srv.URL, "sk-test", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestUpstreamError || !strings.Contains(res.Detail, "task query") {
		t.Fatalf("a failed task query must fail the probe with its own words, got %+v", res)
	}
	if len(recorder.submits) != 1 || len(recorder.results) != 0 {
		t.Fatalf("the submit must be reported and the dead query must not be, got %+v", recorder)
	}
}

// A refusal inside the task query's 200 is the task itself refused — the
// row records the terminal reading the poll side gives it. The probe's
// verdict stays what it has always been (a parseable query answer passes),
// deliberately: this test pins BOTH halves of that divergence.
func TestVideoGenerationProbeRecordsRefusedTaskTerminal(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-2","task_status":"PENDING"},"request_id":"r"}`))
		case "/api/v1/tasks/t-2":
			_, _ = w.Write([]byte(`{"code":"InvalidTaskId","message":"the task does not exist"}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	recorder := &probeRecorderStub{}
	ctx := WithVideoProbeRecorder(t.Context(), recorder)
	res, err := c.TestVideoGeneration(ctx, srv.URL, "sk-test", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestSuccess {
		t.Fatalf("the verdict is unchanged by the refusal arm: a parseable query answer passes, got %+v", res)
	}
	if len(recorder.results) != 1 {
		t.Fatalf("the refused task must still be reported, got %+v", recorder)
	}
	if recorder.results[0].answer.Status != "failed" || recorder.results[0].answer.ErrorCode != "InvalidTaskId" {
		t.Fatalf("a refusal inside the 200 must land as the terminal failed reading, got %+v", recorder.results[0].answer)
	}
}

// No recorder, no recording: a probe without a stamped ledger runs exactly
// as it always has, rowless.
func TestVideoGenerationProbeWithoutRecorderRunsRowless(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-1","task_status":"PENDING"},"request_id":"r"}`))
		case "/api/v1/tasks/t-1":
			_, _ = w.Write([]byte(`{"output":{"task_status":"RUNNING"},"usage":{}}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	if got := VideoProbeRecorderFromContext(t.Context()); got != nil {
		t.Fatalf("an unstamped context must carry no recorder, got %+v", got)
	}
	res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestSuccess {
		t.Fatalf("the rowless probe must pass, got %+v", res)
	}
}

func TestVideoGenerationProbePassesOnRunningTask(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			if r.Header.Get("X-DashScope-Async") != "enable" {
				t.Errorf("submit must carry the async header, got %q", r.Header.Get("X-DashScope-Async"))
			}
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				t.Errorf("submit must carry bearer auth, got %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-1","task_status":"PENDING"},"request_id":"r"}`))
		case "/api/v1/tasks/t-1":
			// RUNNING answers the probe: the protocol works, the render
			// simply outlasts any sane probe budget.
			_, _ = w.Write([]byte(`{"output":{"task_status":"RUNNING"},"usage":{}}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL+"/compatible-mode/v1", "sk-test", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestSuccess {
		t.Fatalf("a submit+query round trip must pass, got %+v", res)
	}
}

func TestVideoGenerationProbeClassifiesSubmitFailures(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key","type":"invalid_request_error","code":"invalid_api_key"}}`))
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-bad", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestAuthFailed {
		t.Fatalf("a 401 submit must classify as auth failure, got %+v", res)
	}
}

func TestVideoGenerationProbeRefusesTasklessAcceptance(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":{"task_status":"PENDING"}}`))
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestUpstreamError {
		t.Fatalf("a 200 without a task id is not a healthy mapping, got %+v", res)
	}
}

func TestVideoGenerationProbeFailsOnDeadQuery(t *testing.T) {
	withDashScopeBase(t)
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-1","task_status":"PENDING"}}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", "wan2.7-t2v")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestUpstreamError || !strings.Contains(res.Detail, "task query") {
		t.Fatalf("a failed task query must fail the probe with its own words, got %+v", res)
	}
}

func TestVideoGenerationProbeNonDashScopeBaseSaysSo(t *testing.T) {
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a non-dashscope base must not be probed over HTTP")
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", "sora-2")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestUpstreamError || !strings.Contains(res.Detail, "dashscope") {
		t.Fatalf("the probe must name what it cannot do, got %+v", res)
	}
}

func TestVideoGenerationProbePassesOnArkBase(t *testing.T) {
	// A local server is neither vendor by hostname; both gates flip on
	// for this one test so the ark branch is exercised against a live
	// stub.
	prevArk := isArkBase
	isArkBase = func(string) bool { return true }
	t.Cleanup(func() { isArkBase = prevArk })

	var submitBody []byte
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/contents/generations/tasks":
			if r.Header.Get("X-DashScope-Async") != "" {
				t.Errorf("the ark dialect carries no async header, got %q", r.Header.Get("X-DashScope-Async"))
			}
			buf, _ := io.ReadAll(r.Body)
			submitBody = buf
			_, _ = w.Write([]byte(`{"id":"cgt-1"}`))
		case "/api/v3/contents/generations/tasks/cgt-1":
			_, _ = w.Write([]byte(`{"id":"cgt-1","status":"running"}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL+"/api/v3", "sk-test", "doubao-seedance-2-0-260128")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestSuccess {
		t.Fatalf("an ark submit+query round trip must pass, got %+v", res)
	}
	// The probe's ask is the cheapest clip every ark family legally takes:
	// each row of the capability table floors at four seconds and carries
	// a 480p tier, so the ask is 480p, 16:9, 4 seconds — a probe task
	// renders and bills for real.
	var sent struct {
		Resolution string `json:"resolution"`
		Duration   int    `json:"duration"`
		Ratio      string `json:"ratio"`
	}
	if err := json.Unmarshal(submitBody, &sent); err != nil {
		t.Fatalf("probe submit body: %v (%s)", err, submitBody)
	}
	if sent.Resolution != "480p" || sent.Duration != 4 || sent.Ratio != "16:9" {
		t.Fatalf("the ark probe must ask the 480p, 16:9, 4-second floor, got %s", submitBody)
	}
}

// The dashscope ask is priced per family, because legality reads the
// capability table the range gates route on: wan3.0 floors at two seconds
// and has a 480P tier; wan2.7 floors at two but has no 480P (its tiers are
// 720P/1080P — a 480P ask would be refused after the task id came back);
// every model name that has read no documentation keeps the ask this
// probe has always made.
func TestVideoGenerationProbeDowngradesDashScopeByFamily(t *testing.T) {
	withDashScopeBase(t)

	var submitBody []byte
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/services/aigc/video-generation/video-synthesis":
			buf, _ := io.ReadAll(r.Body)
			submitBody = buf
			_, _ = w.Write([]byte(`{"output":{"task_id":"t-1","task_status":"PENDING"},"request_id":"r"}`))
		case "/api/v1/tasks/t-1":
			_, _ = w.Write([]byte(`{"output":{"task_status":"RUNNING"},"usage":{}}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	type probeAsk struct {
		Parameters struct {
			Resolution string `json:"resolution"`
			Duration   *int   `json:"duration"`
			Ratio      string `json:"ratio"`
		} `json:"parameters"`
	}
	// The duration column each case expects, spelled as either a seconds
	// figure or an "absent": wan2.2 is the dialect's own exception — it
	// takes no duration parameter at all (the upstream rejects any submit
	// carrying the knob), so its ask is 720P with the knob absent, exactly
	// as it has always been, and the probe's recorded seconds stay the
	// pricing axis they are.
	type wantDuration struct {
		seconds int
		absent  bool
	}
	for _, tc := range []struct {
		model      string
		resolution string
		duration   wantDuration
	}{
		{"wan3.0-video", "480P", wantDuration{seconds: 2}},
		{"wan2.7-t2v", "720P", wantDuration{seconds: 2}},
		{"wan2.2-t2v", "720P", wantDuration{absent: true}},
		{"wan2.5-t2v-preview", "720P", wantDuration{seconds: 4}},
	} {
		res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", tc.model)
		if err != nil {
			t.Fatalf("%s probe errored: %v", tc.model, err)
		}
		if res.Outcome != TestSuccess {
			t.Fatalf("a %s round trip must pass, got %+v", tc.model, res)
		}
		var sent probeAsk
		if err := json.Unmarshal(submitBody, &sent); err != nil {
			t.Fatalf("%s probe submit body: %v (%s)", tc.model, err, submitBody)
		}
		ask := sent.Parameters
		if ask.Resolution != tc.resolution || ask.Ratio != "16:9" {
			t.Fatalf("%s probe must ask %s 16:9, got %s", tc.model, tc.resolution, submitBody)
		}
		if tc.duration.absent && ask.Duration != nil {
			t.Fatalf("%s takes no duration knob and the probe must not send one, got %s", tc.model, submitBody)
		}
		if !tc.duration.absent && (ask.Duration == nil || *ask.Duration != tc.duration.seconds) {
			t.Fatalf("%s probe must ask %d seconds, got %s", tc.model, tc.duration.seconds, submitBody)
		}
	}
}

func TestVideoGenerationProbePassesOnKlingBase(t *testing.T) {
	// A local server is no vendor by hostname; the kling gate flips on
	// and the others off so the kling branch is exercised against a live
	// stub.
	prevKling := isKlingBase
	isKlingBase = func(string) bool { return true }
	prevArk := isArkBase
	isArkBase = func(string) bool { return false }
	t.Cleanup(func() {
		isKlingBase = prevKling
		isArkBase = prevArk
	})

	var submitPath string
	var submitBody []byte
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/text-to-video/"):
			buf, _ := io.ReadAll(r.Body)
			submitPath = r.URL.Path
			submitBody = buf
			_, _ = w.Write([]byte(`{"code":0,"message":"SUCCEED","data":{"id":"893605","status":"submitted"}}`))
		case r.URL.Path == "/tasks" && r.URL.Query().Get("task_ids") == "893605":
			_, _ = w.Write([]byte(`{"code":0,"data":[{"id":"893605","status":"processing"}]}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.RequestURI())
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	// The probe's ask is the cheapest clip the dialect can request — a
	// probe task renders and bills for real — and every kling model
	// floors at three seconds: 720p, 16:9, the model's own name in the
	// submit path.
	for _, model := range []string{"kling-3.0-turbo", "kling-4.0", "kling-4.0-flash"} {
		res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", model)
		if err != nil {
			t.Fatalf("%s probe errored: %v", model, err)
		}
		if res.Outcome != TestSuccess {
			t.Fatalf("a %s submit+query round trip must pass, got %+v", model, res)
		}
		if submitPath != "/text-to-video/"+model {
			t.Fatalf("%s probe submit path = %q", model, submitPath)
		}
		var sent struct {
			Settings struct {
				Resolution  string `json:"resolution"`
				AspectRatio string `json:"aspect_ratio"`
				Duration    int    `json:"duration"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(submitBody, &sent); err != nil {
			t.Fatalf("%s probe submit body: %v (%s)", model, err, submitBody)
		}
		if sent.Settings.Resolution != "720p" || sent.Settings.AspectRatio != "16:9" || sent.Settings.Duration != 3 {
			t.Fatalf("the %s probe must ask the 720p, 16:9, 3-second floor, got %s", model, submitBody)
		}
	}
}

func TestVideoGenerationProbePassesOnMiniMaxBase(t *testing.T) {
	// A local server is no vendor by hostname; the minimax gate flips on
	// and the others off so the minimax branch is exercised against a live
	// stub.
	prevMM := isMiniMaxBase
	isMiniMaxBase = func(string) bool { return true }
	prevDS := isDashScopeBase
	isDashScopeBase = func(string) bool { return false }
	t.Cleanup(func() {
		isMiniMaxBase = prevMM
		isDashScopeBase = prevDS
	})

	var submitBody []byte
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/video_generation":
			buf, _ := io.ReadAll(r.Body)
			submitBody = buf
			_, _ = w.Write([]byte(`{"task_id":"424010985738629"}`))
		case "/v2/query/video_generation/424010985738629":
			_, _ = w.Write([]byte(`{"task":{"id":"424010985738629","status":"running"}}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.RequestURI())
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	// The probe's ask is the cheapest legal clip for the model, because a
	// probe task renders and bills for real: the base model floors at 4
	// seconds with 768P its base tier, the max floors at 5 — the probe
	// must stay on the legal side of the gateway's own duration gate —
	// with 480P its cheapest tier, and both smaller siblings floor at 4
	// with 480P theirs.
	type probeAsk struct {
		Model      string `json:"model"`
		Resolution string `json:"resolution"`
		Duration   int    `json:"duration"`
		Ratio      string `json:"ratio"`
	}
	for _, tc := range []struct {
		model, resolution string
		duration          int
	}{
		{"MiniMax-H3", "768P", 4},
		{"MiniMax-H3-Max", "480P", 5},
		{"MiniMax-H3-Highspeed", "480P", 4},
		{"MiniMax-H3-Lite", "480P", 4},
	} {
		res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", tc.model)
		if err != nil {
			t.Fatalf("%s probe errored: %v", tc.model, err)
		}
		if res.Outcome != TestSuccess {
			t.Fatalf("a %s round trip must pass, got %+v", tc.model, res)
		}
		var sent probeAsk
		if err := json.Unmarshal(submitBody, &sent); err != nil {
			t.Fatalf("%s probe submit body: %v (%s)", tc.model, err, submitBody)
		}
		if sent.Model != tc.model || sent.Resolution != tc.resolution || sent.Duration != tc.duration || sent.Ratio != "16:9" {
			t.Fatalf("%s probe must ask its cheapest legal clip, got %s", tc.model, submitBody)
		}
	}
}

// The refusals of this vendor ride real HTTP statuses: a 402 answer is
// classified from its OpenAI-shaped body, not a 200-parser refusal arm.
func TestVideoGenerationProbeClassifiesMiniMaxRefusal(t *testing.T) {
	prevMM := isMiniMaxBase
	isMiniMaxBase = func(string) bool { return true }
	t.Cleanup(func() { isMiniMaxBase = prevMM })

	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"insufficient_balance_error","message":"insufficient balance (1008)","http_code":"402"},"request_id":"r-1"}`))
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL, "sk-test", "MiniMax-H3")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome == TestSuccess {
		t.Fatalf("a 402 submit must not pass, got %+v", res)
	}
}

func TestVideoGenerationProbeArkOmitsCameraFixed(t *testing.T) {
	prevArk := isArkBase
	isArkBase = func(string) bool { return true }
	t.Cleanup(func() { isArkBase = prevArk })

	var submitBody []byte
	c, srv := newTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/contents/generations/tasks":
			buf, _ := io.ReadAll(r.Body)
			submitBody = buf
			_, _ = w.Write([]byte(`{"id":"cgt-1"}`))
		case "/api/v3/contents/generations/tasks/cgt-1":
			_, _ = w.Write([]byte(`{"id":"cgt-1","status":"running"}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	defer srv.Close()

	res, err := c.TestVideoGeneration(t.Context(), srv.URL+"/api/v3", "sk-test", "doubao-seedance-2-5-251028")
	if err != nil {
		t.Fatalf("probe errored: %v", err)
	}
	if res.Outcome != TestSuccess {
		t.Fatalf("an ark submit+query round trip must pass, got %+v", res)
	}
	var doc map[string]any
	if err := json.Unmarshal(submitBody, &doc); err != nil {
		t.Fatalf("probe submit body: %v", err)
	}
	if _, ok := doc["camera_fixed"]; ok {
		t.Fatalf("the probe submit must leave camera_fixed off, got %s", submitBody)
	}
	if watermark, ok := doc["watermark"].(bool); !ok || watermark {
		t.Fatalf("the probe submit must keep watermark=false, got %s", submitBody)
	}
}

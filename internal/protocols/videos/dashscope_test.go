package videos

// Unit pins for the DashScope half of the video dialect: family
// classification, size mapping, and the response parsers. The
// submit/poll round trips are held by the gateway's end-to-end battery;
// these are the vocabulary tables underneath them.

import (
	"strings"
	"testing"

	"github.com/yolorouter/yolorouter/internal/protocols/images"
)

func TestDashScopeModelFamily(t *testing.T) {
	cases := map[string]DashScopeFamily{
		"wan2.7-t2v":         DashScopeFamilyMedia,
		"wan2.7-i2v":         DashScopeFamilyMedia,
		"wan3.0-video":       DashScopeFamilyMedia,
		"wan3.0-video-prime": DashScopeFamilyMedia,
		"wan2.6-t2v":         DashScopeFamilyLegacy,
		"wan2.5-t2v-preview": DashScopeFamilyLegacy,
		"wan2.2-t2v-plus":    DashScopeFamilyLegacy,
		"wanx2.1-i2v-turbo":  DashScopeFamilyLegacy,
		// A family the dialect has not read shape documentation for is
		// none of its business, however wan-adjacent the name looks.
		"happyhorse-1.1-t2v": DashScopeFamilyNone,
		"happyhorse-1.0-t2v": DashScopeFamilyNone,
		"qwen-video":         DashScopeFamilyNone,
		"sora-2":             DashScopeFamilyNone,
		"":                   DashScopeFamilyNone,
	}
	for name, want := range cases {
		if got := DashScopeModelFamily(name); got != want {
			t.Errorf("DashScopeModelFamily(%q) = %v, want %v", name, got, want)
		}
	}
}

// The wan2.2 family stopped accepting the duration parameter: a submit
// carrying it is refused only after the task id came back, so the
// encoder must leave it off there — and only there, the other families
// keep the knob.
func TestEncodeDashScopeSubmitWan22DropsDuration(t *testing.T) {
	for _, model := range []string{"wan2.2-t2v-plus", "wan2.2-t2v-flash", "wan2.2-i2v-flash", "WAN2.2-T2V-PLUS"} {
		body, err := EncodeDashScopeSubmit(DashScopeSubmitRequest{
			Model: model, Prompt: "p", Resolution: "720P", Duration: 4,
		})
		if err != nil {
			t.Fatalf("encode %s: %v", model, err)
		}
		if strings.Contains(string(body), `"duration"`) {
			t.Fatalf("wan2.2 submit must not carry duration: %s", body)
		}
	}
	for _, model := range []string{"wan2.1-t2v", "wan2.5-t2v-preview", "wan2.6-i2v", "wan2.7-t2v", "wan3.0-video", "wanx2.1-i2v-turbo"} {
		body, err := EncodeDashScopeSubmit(DashScopeSubmitRequest{
			Model: model, Prompt: "p", Resolution: "720P", Duration: 4,
		})
		if err != nil {
			t.Fatalf("encode %s: %v", model, err)
		}
		if !strings.Contains(string(body), `"duration":4`) {
			t.Fatalf("%s submit keeps the duration knob: %s", model, body)
		}
	}
}

func TestMapDashScopeSize(t *testing.T) {
	cases := []struct{ model, size, res, ratio string }{
		{"wan3.0-video", "720x1280", "720P", "9:16"},
		// the prime spelling rides the same row by prefix
		{"wan3.0-video-prime", "1280x720", "720P", "16:9"},
		{"wan2.7-t2v", "1024x1792", "1080P", "9:16"},
		{"wan2.7-t2v-2025-08-15", "1792x1024", "1080P", "16:9"},
		// the image-to-video model has no aspect knob: no ratio answers
		{"wan2.7-i2v", "1280x720", "720P", ""},
		// a family the table does not list maps direct, aspect and all
		{"wan2.6-t2v", "1792x1024", "1080P", "16:9"},
	}
	for _, tc := range cases {
		res, ratio, ok := MapDashScopeSize(tc.model, tc.size)
		if !ok || res != tc.res || ratio != tc.ratio {
			t.Errorf("MapDashScopeSize(%q,%q) = %q,%q,%v; want %q,%q", tc.model, tc.size, res, ratio, ok, tc.res, tc.ratio)
		}
	}
	// Tiers the text model's row lacks stay unmapped: it documents no
	// 480P and no 4K, and a spelling that parses as no size maps for no
	// model at all.
	for _, size := range []string{"854x480", "3840x2160"} {
		if _, _, ok := MapDashScopeSize("wan2.7-t2v", size); ok {
			t.Errorf("MapDashScopeSize(wan2.7-t2v,%q) must not map", size)
		}
	}
	if _, _, ok := MapDashScopeSize("wan3.0-video", "854x480"); !ok {
		t.Error("wan3.0-video documents a 480P row; the size must map")
	}
	for _, size := range []string{"", "720p"} {
		if _, _, ok := MapDashScopeSize("wan3.0-video", size); ok {
			t.Errorf("MapDashScopeSize(%q) must not map", size)
		}
	}
}

func TestEncodeDashScopeSubmitFamilyShapes(t *testing.T) {
	// The media family, text-only: input.prompt and no media array — the
	// flat shape the image-to-video and wan3.0 references document — with
	// the ratio stated because no reference image decides it.
	body, err := EncodeDashScopeSubmit(DashScopeSubmitRequest{
		Model: "wan2.7-t2v", Prompt: "p", Resolution: "720P", Ratio: "16:9", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode media: %v", err)
	}
	for _, wrong := range []string{`"messages"`, `"img_url"`, `"media"`} {
		if strings.Contains(string(body), wrong) {
			t.Fatalf("media family text-only shape wrong (%s): %s", wrong, body)
		}
	}
	if !strings.Contains(string(body), `"prompt":"p"`) || !strings.Contains(string(body), `"ratio":"16:9"`) {
		t.Fatalf("media family must carry input.prompt and the ratio: %s", body)
	}
	// The media family with a reference: a typed input.media[] entry, and
	// NO ratio — the reference image decides the aspect.
	body, err = EncodeDashScopeSubmit(DashScopeSubmitRequest{
		Model: "wan2.7-i2v", Prompt: "p", Resolution: "720P", Ratio: "16:9", Duration: 4,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode media with ref: %v", err)
	}
	if !strings.Contains(string(body), `"media":[{"type":"first_frame","url":"https://example.test/first.png"}]`) {
		t.Fatalf("media family reference shape wrong: %s", body)
	}
	if strings.Contains(string(body), `"ratio"`) {
		t.Fatalf("an image-referenced submit must not state a ratio: %s", body)
	}
	// The legacy family: the flat prompt, img_url only with a reference.
	body, err = EncodeDashScopeSubmit(DashScopeSubmitRequest{
		Model: "wan2.6-i2v", Prompt: "p", Resolution: "720P", Duration: 8,
		RefURL: "data:image/png;base64,QUJD",
	})
	if err != nil {
		t.Fatalf("encode legacy: %v", err)
	}
	if !strings.Contains(string(body), `"img_url"`) || strings.Contains(string(body), `"messages"`) || strings.Contains(string(body), `"ratio"`) {
		t.Fatalf("legacy family shape wrong (img_url in, messages and ratio out): %s", body)
	}
	// A model outside the families refuses to encode — a candidate like
	// that was already refused by the verdict; this is the same rule on
	// the encode side.
	if _, err := EncodeDashScopeSubmit(DashScopeSubmitRequest{Model: "qwen-video", Prompt: "p"}); err == nil {
		t.Fatal("a non-wan model must refuse to encode")
	}
}

func TestEncodeDashScopeSubmitSniffsFileContentType(t *testing.T) {
	body, err := EncodeDashScopeSubmit(DashScopeSubmitRequest{
		Model: "wan2.6-i2v", Prompt: "p", Resolution: "720P", Duration: 4,
		RefData: []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !strings.Contains(string(body), "data:image/png;base64,") {
		t.Fatalf("an unlabelled PNG upload must sniff to image/png: %s", body)
	}
}

func TestParseDashScopeSubmitResponse(t *testing.T) {
	id, biz, err := ParseDashScopeSubmitResponse([]byte(`{"output":{"task_id":"t-1","task_status":"PENDING"},"request_id":"r"}`))
	if err != nil || biz != nil || id != "t-1" {
		t.Fatalf("plain acceptance: id=%q biz=%v err=%v", id, biz, err)
	}
	_, biz, err = ParseDashScopeSubmitResponse([]byte(`{"code":"InvalidApiKey","message":"bad"}`))
	if err != nil || biz == nil || biz.Code != "InvalidApiKey" {
		t.Fatalf("business refusal: biz=%v err=%v", biz, err)
	}
	if _, _, err := ParseDashScopeSubmitResponse([]byte(`{"output":{}}`)); err == nil {
		t.Fatal("a task-less acceptance must be a decode error, not a job with an empty id")
	}
}

func TestParseDashScopeTaskStatusVocabulary(t *testing.T) {
	cases := map[string]struct{ status, code string }{
		`{"output":{"task_status":"PENDING"}}`:                         {"pending", ""},
		`{"output":{"task_status":"RUNNING"}}`:                         {"processing", ""},
		`{"output":{"task_status":"SUCCEEDED","video_url":"u"}}`:       {"completed", ""},
		`{"output":{"task_status":"FAILED","code":"X","message":"m"}}`: {"failed", "X"},
		`{"output":{"task_status":"FAILED"}}`:                          {"failed", "upstream_failed"},
		`{"output":{"task_status":"CANCELED"}}`:                        {"cancelled", "task_cancelled"},
		`{"output":{"task_status":"UNKNOWN"}}`:                         {"expired", "task_expired"},
	}
	for body, want := range cases {
		obs, _, err := ParseDashScopeTaskResponse([]byte(body))
		if err != nil {
			t.Fatalf("%s: err=%v", body, err)
		}
		if obs.Status != want.status || obs.ErrorCode != want.code {
			t.Fatalf("%s: got %q/%q, want %q/%q", body, obs.Status, obs.ErrorCode, want.status, want.code)
		}
	}
	obs, _, err := ParseDashScopeTaskResponse([]byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://v"},"usage":{"duration":8}}`))
	if err != nil || obs.VideoURL != "https://v" || obs.UsageSecs != 8 {
		t.Fatalf("completion must carry url and usage: %+v err=%v", obs, err)
	}
	if _, _, err := ParseDashScopeTaskResponse([]byte(`{"output":{"task_status":"WEIRD"}}`)); err == nil {
		t.Fatal("an undocumented status word must be a decode error, never a guess")
	}
}

func TestOrigin(t *testing.T) {
	if got := Origin("https://dashscope.aliyuncs.com/compatible-mode/v1"); got != "https://dashscope.aliyuncs.com" {
		t.Fatalf("origin = %q", got)
	}
}

// wanTaskSuccessBody is the vendor's documented success answer for a
// finished task, response body verbatim: the usage duration is a float
// here, where the older families spell the same field as an integer.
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

func TestDashScopeDurationFloat(t *testing.T) {
	obs, biz, err := ParseDashScopeTaskResponse([]byte(wanTaskSuccessBody))
	if err != nil || biz != nil {
		t.Fatalf("the documented success answer must parse: err=%v biz=%v", err, biz)
	}
	if obs.Status != "completed" || obs.VideoURL == "" {
		t.Fatalf("status and video URL must survive: %+v", obs)
	}
	if obs.UsageSecs != 5 {
		t.Fatalf("usage seconds = %d, want 5", obs.UsageSecs)
	}
	if obs.UsageMs == nil || *obs.UsageMs != 5000 {
		t.Fatalf("usage ms = %v, want 5000", obs.UsageMs)
	}

	// The integer spelling of the older families and the numeric-string
	// spelling all land on the same millisecond observation.
	cases := map[string]int64{
		`{"output":{"task_status":"SUCCEEDED","video_url":"u"},"usage":{"duration":10}}`:    10000,
		`{"output":{"task_status":"SUCCEEDED","video_url":"u"},"usage":{"duration":5.5}}`:   5500,
		`{"output":{"task_status":"SUCCEEDED","video_url":"u"},"usage":{"duration":"5.0"}}`: 5000,
	}
	for body, wantMS := range cases {
		obs, biz, err := ParseDashScopeTaskResponse([]byte(body))
		if err != nil || biz != nil {
			t.Fatalf("%s: err=%v biz=%v", body, err, biz)
		}
		if obs.UsageMs == nil || *obs.UsageMs != wantMS {
			t.Fatalf("%s: usage ms = %v, want %d", body, obs.UsageMs, wantMS)
		}
		// The whole-second projection rounds half up: 5500ms reads as 6s.
		wantSecs := int((wantMS + 500) / 1000)
		if obs.UsageSecs != wantSecs {
			t.Fatalf("%s: usage seconds = %d, want %d", body, obs.UsageSecs, wantSecs)
		}
	}
}

func TestMalformedUsageDoesNotFailParse(t *testing.T) {
	// Every dialect: a usage field that is garbage, negative, or the
	// wrong shape — including a numeric literal too large for a float64 —
	// leaves the observation without usage but must not cost a finished
	// task its completion.
	t.Run("dashscope", func(t *testing.T) {
		for _, duration := range []string{`"abc"`, `-3`, `{"secs":5}`, `1e400`} {
			body := []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"u"},"usage":{"duration":` + duration + `}}`)
			obs, biz, err := ParseDashScopeTaskResponse(body)
			if err != nil || biz != nil {
				t.Fatalf("duration %s must not fail the parse: err=%v biz=%v", duration, err, biz)
			}
			if obs.Status != "completed" || obs.VideoURL != "u" {
				t.Fatalf("duration %s: status and URL must survive: %+v", duration, obs)
			}
			if obs.UsageMs != nil || obs.UsageSecs != 0 {
				t.Fatalf("duration %s: usage must stay empty, got %d/%v", duration, obs.UsageSecs, obs.UsageMs)
			}
		}
	})
	t.Run("ark", func(t *testing.T) {
		for _, duration := range []string{`"abc"`, `-4`, `{"secs":4}`, `1e400`} {
			body := []byte(`{"id":"c","status":"succeeded","content":{"video_url":"u"},"duration":` + duration + `}`)
			obs, err := ParseArkTaskResponse(body)
			if err != nil {
				t.Fatalf("duration %s must not fail the parse: %v", duration, err)
			}
			if obs.Status != "completed" || obs.VideoURL != "u" {
				t.Fatalf("duration %s: status and URL must survive: %+v", duration, obs)
			}
			if obs.UsageMs != nil || obs.UsageSecs != 0 || obs.CompletionTokens != nil {
				t.Fatalf("duration %s: usage must stay empty, got %d/%v/%v", duration, obs.UsageSecs, obs.UsageMs, obs.CompletionTokens)
			}
		}
		// The token count gets the same treatment.
		for _, tokens := range []string{`"many"`, `-5`, `5.5`, `1e400`} {
			body := []byte(`{"id":"c","status":"succeeded","content":{"video_url":"u"},"duration":4,"usage":{"completion_tokens":` + tokens + `}}`)
			obs, err := ParseArkTaskResponse(body)
			if err != nil {
				t.Fatalf("tokens %s must not fail the parse: %v", tokens, err)
			}
			if obs.CompletionTokens != nil {
				t.Fatalf("tokens %s: token usage must stay empty, got %d", tokens, *obs.CompletionTokens)
			}
			if obs.UsageMs == nil || *obs.UsageMs != 4000 {
				t.Fatalf("tokens %s: a readable duration must stand, got %v", tokens, obs.UsageMs)
			}
		}
	})
	t.Run("kling", func(t *testing.T) {
		for _, duration := range []string{`"abc"`, `"-1"`, `{"secs":5}`, `1e400`} {
			body := []byte(`{"code":0,"data":[{"id":"k","status":"succeeded","outputs":[{"type":"video","url":"u","duration":` + duration + `}]}]}`)
			obs, biz, err := ParseKlingTaskResponse(body)
			if err != nil || biz != nil {
				t.Fatalf("duration %s must not fail the parse: err=%v biz=%v", duration, err, biz)
			}
			if obs.Status != "completed" || obs.VideoURL != "u" {
				t.Fatalf("duration %s: status and URL must survive: %+v", duration, obs)
			}
			if obs.UsageMs != nil || obs.UsageSecs != 0 {
				t.Fatalf("duration %s: usage must stay empty, got %d/%v", duration, obs.UsageSecs, obs.UsageMs)
			}
		}
	})
	t.Run("minimax", func(t *testing.T) {
		// Both halves unreadable: the usage output and the duration echo,
		// so nothing stands in and the observation carries no usage.
		for _, usage := range []string{`"abc"`, `{"output_seconds":"abc"}`, `{"output_seconds":-2}`} {
			body := []byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":"abc","usage":` + usage + `}}`)
			obs, err := ParseMiniMaxTaskResponse(body)
			if err != nil {
				t.Fatalf("usage %s must not fail the parse: %v", usage, err)
			}
			if obs.Status != "completed" || obs.VideoURL != "u" {
				t.Fatalf("usage %s: status and URL must survive: %+v", usage, obs)
			}
			if obs.UsageMs != nil || obs.UsageSecs != 0 {
				t.Fatalf("usage %s: usage must stay empty, got %d/%v", usage, obs.UsageSecs, obs.UsageMs)
			}
		}
		// An echo too large for a float64 gets the same treatment, with
		// the usage half unreadable beside it.
		body := []byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":1e400,"usage":{"output_seconds":"abc"}}}`)
		obs, err := ParseMiniMaxTaskResponse(body)
		if err != nil {
			t.Fatalf("an overflowing echo must not fail the parse: %v", err)
		}
		if obs.Status != "completed" || obs.VideoURL != "u" || obs.UsageMs != nil || obs.UsageSecs != 0 {
			t.Fatalf("an overflowing echo must leave the observation without usage: %+v", obs)
		}
	})
}

func TestUsageObservationGuards(t *testing.T) {
	// The reader's own bounds, exercised through one dialect: absurd
	// magnitudes, non-finite spellings, and sub-millisecond figures read
	// as no observation, while a fractional millisecond keeps its
	// rounding direction.
	cases := map[string]struct {
		ms int64
		ok bool
	}{
		`2000000000`: {0, false},
		`"NaN"`:      {0, false},
		`"Inf"`:      {0, false},
		`0.0004`:     {0, false},
		`5.0009`:     {5001, true},
	}
	for duration, want := range cases {
		body := []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"u"},"usage":{"duration":` + duration + `}}`)
		obs, biz, err := ParseDashScopeTaskResponse(body)
		if err != nil || biz != nil {
			t.Fatalf("duration %s: err=%v biz=%v", duration, err, biz)
		}
		if want.ok {
			if obs.UsageMs == nil || *obs.UsageMs != want.ms {
				t.Fatalf("duration %s: usage ms = %v, want %d", duration, obs.UsageMs, want.ms)
			}
		} else if obs.UsageMs != nil {
			t.Fatalf("duration %s: usage must read as unobserved, got %d", duration, *obs.UsageMs)
		}
	}
}

func TestIsDashScopeBase(t *testing.T) {
	// The detector keys on the host alone: the scheme, the port, and
	// whatever path or trailing slash rides behind it change nothing,
	// while a lookalike that merely carries the name inside another
	// domain — a prefix, a suffix, the bare registry domain — is not
	// DashScope. The URL parser folds the scheme but not the host, so a
	// name spelled in capitals reads as a different host; callers hand
	// over what their HTTP client resolved, and clients spell hosts
	// lowercase.
	cases := []struct {
		baseURL string
		want    bool
	}{
		{"https://dashscope.aliyuncs.com", true},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", true},
		{"https://dashscope.aliyuncs.com/compatible-mode/v1/", true},
		{"https://dashscope.aliyuncs.com:8443/v1", true},
		{"http://dashscope.aliyuncs.com", true},
		{"https://dashscope-intl.aliyuncs.com/api/v1", true},
		{"https://api.dashscope.aliyuncs.com", true},
		{"https://x.dashscope-intl.aliyuncs.com", true},
		{"https://workspace.maas.aliyuncs.com/v1", true},
		{"https://maas.aliyuncs.com", false},
		{"https://dashscope.aliyuncs.com.evil.test", false},
		{"https://notdashscope.aliyuncs.com", false},
		{"https://aliyuncs.com", false},
		{"https://dashscope.example.com", false},
		{"https://example.test", false},
		{"https://DASHSCOPE.ALIYUNCS.COM/v1", false},
		{"", false},
		{"not a url", false},
	}
	for _, c := range cases {
		if got := IsDashScopeBase(c.baseURL); got != c.want {
			t.Errorf("IsDashScopeBase(%q) = %v, want %v", c.baseURL, got, c.want)
		}
	}
}

// TestIsDashScopeBaseTwinHolds: this dialect's host rule and the images
// dialect's must answer alike — one vendor, one rule — so a tightening on
// one side that skips the other goes red here instead of splitting the
// two detectors silently. The packages never import each other; the test
// imports the twin only to compare.
func TestIsDashScopeBaseTwinHolds(t *testing.T) {
	for _, baseURL := range []string{
		"https://dashscope.aliyuncs.com/compatible-mode/v1",
		"https://dashscope-intl.aliyuncs.com",
		"https://api.dashscope.aliyuncs.com",
		"https://workspace.maas.aliyuncs.com/v1",
		"https://dashscope.aliyuncs.com.evil.test",
		"https://notdashscope.aliyuncs.com",
		"https://example.test",
		"",
		"not a url",
	} {
		here, there := IsDashScopeBase(baseURL), images.IsDashScopeBase(baseURL)
		if here != there {
			t.Errorf("twin disagreement on %q: videos=%v images=%v", baseURL, here, there)
		}
	}
}

// The served-model read: the usage block names the model that actually
// rendered the task — the vendor downgrades a busy prime tier to the
// standard one, bills accordingly, and says so in the answer. This
// dialect is the only one whose documents define the field, and the only
// one that reads it; the other dialects' observations carry no such
// field, so a same-shaped usage block there is simply unread.
func TestDashScopeTaskResponseServedModel(t *testing.T) {
	t.Run("the usage block names the served model", func(t *testing.T) {
		body := []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://v.mp4"},` +
			`"usage":{"served_model":"wan3.0-video","duration":5.0}}`)
		obs, _, err := ParseDashScopeTaskResponse(body)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if obs.Status != "completed" || obs.VideoURL != "https://v.mp4" {
			t.Fatalf("the answer's own facts must survive the served-model read, got %+v", obs)
		}
		if obs.ServedModel != "wan3.0-video" {
			t.Fatalf("served model = %q, want the usage block's own name", obs.ServedModel)
		}
		if obs.UsageMs == nil || *obs.UsageMs != 5000 {
			t.Fatalf("the duration read must be untouched by the served-model read, got %v", obs.UsageMs)
		}
	})
	t.Run("an answer that names none leaves it empty", func(t *testing.T) {
		body := []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://v.mp4"},` +
			`"usage":{"duration":5.0}}`)
		obs, _, err := ParseDashScopeTaskResponse(body)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if obs.ServedModel != "" {
			t.Fatalf("served model = %q, want empty without the field", obs.ServedModel)
		}
	})
	t.Run("a served model outside the usage block is not the answer's", func(t *testing.T) {
		// The field lives in the usage block; a same-named key elsewhere in
		// the envelope is not the vendor's account and must not be read.
		body := []byte(`{"output":{"task_status":"SUCCEEDED","video_url":"https://v.mp4","served_model":"wan3.0-video-prime"},` +
			`"usage":{"duration":5.0}}`)
		obs, _, err := ParseDashScopeTaskResponse(body)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if obs.ServedModel != "" {
			t.Fatalf("served model = %q, want empty — the account lives in the usage block", obs.ServedModel)
		}
	})
	t.Run("a failed answer with a served model still reads both", func(t *testing.T) {
		body := []byte(`{"output":{"task_status":"FAILED","code":"Bad","message":"no"},` +
			`"usage":{"served_model":"wan3.0-video","duration":2.0}}`)
		obs, _, err := ParseDashScopeTaskResponse(body)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if obs.Status != "failed" || obs.ServedModel != "wan3.0-video" {
			t.Fatalf("the failed answer must carry its status and its served model, got %+v", obs)
		}
	})
}

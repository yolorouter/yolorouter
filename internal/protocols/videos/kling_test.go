package videos

// Unit pins for the Kling half of the video dialect: base detection, the
// model whitelist, the shared size table through Kling's spelling, both
// submit shapes, and the response parsers. The submit/poll round trips
// are held by the gateway's end-to-end battery.

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestIsKlingBase(t *testing.T) {
	for _, base := range []string{
		"https://api-beijing.klingai.com",
		"https://api-singapore.klingai.com",
		"https://api.klingai.com",
	} {
		if !IsKlingBase(base) {
			t.Errorf("IsKlingBase(%q) = false, want true", base)
		}
	}
	for _, base := range []string{
		"https://ark.cn-beijing.volces.com/api/v3",
		"https://dashscope.aliyuncs.com/compatible-mode/v1",
		"https://klingai.com.evil.test",
		"https://example.com/text-to-video/kling-3.0",
	} {
		if IsKlingBase(base) {
			t.Errorf("IsKlingBase(%q) = true, want false", base)
		}
	}
}

func TestKlingModelSupported(t *testing.T) {
	for _, name := range []string{"kling-3.0", "kling-3.0-turbo", "kling-4.0", "kling-4.0-flash"} {
		if !KlingModelSupported(name) {
			t.Errorf("KlingModelSupported(%q) = false, want true", name)
		}
	}
	// The list holds exactly these names and no others. What the checks
	// above leave open is a name nobody asked for sitting on the list and
	// passing the gate. The comparison ignores the slice's order, which
	// carries no meaning (the gate matches whole names), so want is
	// spelled in sorted order.
	want := []string{"kling-3.0", "kling-3.0-turbo", "kling-4.0", "kling-4.0-flash"}
	got := slices.Clone(klingModels)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("klingModels = %v, want exactly %v", klingModels, want)
	}
	// A prefix match would happily spell garbage into the submit path;
	// the whitelist must not behave like one. The near-miss spellings of
	// the listed names stay outside: no shorter prefix rides in, and the
	// casing is never forgiven.
	for _, name := range []string{"kling-2.6", "kling-3.0-omni", "kling-3.0 ", "kling", "kling-4", "kling-4.0-flash-pro", "Kling-4.0"} {
		if KlingModelSupported(name) {
			t.Errorf("KlingModelSupported(%q) = true, want false", name)
		}
	}
}

func TestMapKlingSizeSharesTheTierTable(t *testing.T) {
	// The four SDK sizes keep their answers on a listed model, and the
	// pricing tier stays the uppercase twin of the wire word.
	const model = "kling-3.0"
	cases := map[string]struct{ res, ratio string }{
		"720x1280":  {"720p", "9:16"},
		"1280x720":  {"720p", "16:9"},
		"1024x1792": {"1080p", "9:16"},
		"1792x1024": {"1080p", "16:9"},
	}
	for size, want := range cases {
		res, ratio, ok := MapKlingSize(model, size)
		if !ok || res != want.res || ratio != want.ratio {
			t.Errorf("MapKlingSize(%q,%q) = %q,%q,%v; want %q,%q", model, size, res, ratio, ok, want.res, want.ratio)
		}
		tier, ok := TierForSize(size)
		if !ok || tier != strings.ToUpper(want.res) {
			t.Errorf("TierForSize(%q) = %q,%v; want %q", size, tier, ok, strings.ToUpper(want.res))
		}
	}
	// The turbo row has no 4K word; the base row does.
	if _, _, ok := MapKlingSize("kling-3.0-turbo", "3840x2160"); ok {
		t.Error("the turbo row has no 4K word; the size must not map")
	}
	if res, _, ok := MapKlingSize(model, "3840x2160"); !ok || res != "4k" {
		t.Errorf("kling-3.0 4K = %q,%v; want 4k,true", res, ok)
	}
	// The 3.0 vocabulary spells no 4:3, so a 3:2 ask folds onto the
	// nearest word it does carry.
	if _, ratio, ok := MapKlingSize(model, "1500x1000"); !ok || ratio != "16:9" {
		t.Errorf("kling 3:2 ratio = %q,%v; want 16:9,true", ratio, ok)
	}
	// The 4.0 row folds inside the four-word set the 4.x endpoints spell:
	// 21:9 survives, 4:3 survives on both orientations, and a 3:2 ask —
	// nearer 4:3 than anything the set spells wider — folds onto 4:3,
	// the answer the two-word 3.0 set cannot give.
	cases40 := map[string]struct{ res, ratio string }{
		"2100x900":  {"1080p", "21:9"},
		"1112x834":  {"720p", "4:3"},
		"834x1112":  {"720p", "3:4"},
		"1500x1000": {"1080p", "4:3"},
	}
	const model40 = "kling-4.0"
	for size, want := range cases40 {
		res, ratio, ok := MapKlingSize(model40, size)
		if !ok || res != want.res || ratio != want.ratio {
			t.Errorf("MapKlingSize(%q,%q) = %q,%q,%v; want %q,%q", model40, size, res, ratio, ok, want.res, want.ratio)
		}
		tier, ok := TierForSize(size)
		if !ok || tier != strings.ToUpper(want.res) {
			t.Errorf("TierForSize(%q) = %q,%v; want %q", size, tier, ok, strings.ToUpper(want.res))
		}
	}
	// The flash row carries only the small tier: its own 720p ask maps,
	// and a large-tier or 4K ask has no word to submit and maps nothing.
	if res, ratio, ok := MapKlingSize("kling-4.0-flash", "1280x720"); !ok || res != "720p" || ratio != "16:9" {
		t.Errorf("flash 720p = %q,%q,%v; want 720p,16:9,true", res, ratio, ok)
	}
	for _, size := range []string{"1920x1080", "3840x2160"} {
		if _, _, ok := MapKlingSize("kling-4.0-flash", size); ok {
			t.Errorf("the flash row has no word for %s; the size must not map", size)
		}
	}
	for _, size := range []string{"", "1280X720"} {
		if _, _, ok := MapKlingSize(model, size); ok {
			t.Errorf("MapKlingSize(%q) must not map", size)
		}
	}
}

func TestEncodeKlingSubmitShapes(t *testing.T) {
	// Text-only: flat prompt, settings carries the aspect ratio, and no
	// options block exists to carry anything.
	body, err := EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0-turbo", Prompt: "p", Resolution: "720p", Ratio: "9:16", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var doc struct {
		Prompt   string `json:"prompt"`
		Settings struct {
			Resolution  string `json:"resolution"`
			AspectRatio string `json:"aspect_ratio"`
			Duration    int    `json:"duration"`
		} `json:"settings"`
		Options any `json:"options"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("decode submit body: %v (%s)", err, body)
	}
	if doc.Prompt != "p" || doc.Settings.Resolution != "720p" || doc.Settings.AspectRatio != "9:16" || doc.Settings.Duration != 4 {
		t.Fatalf("text-only shape wrong: %s", body)
	}
	if doc.Options != nil {
		t.Fatalf("options must be omitted entirely (watermark defaults off): %s", body)
	}

	// Referenced by URL: contents[] carries prompt beside first_frame,
	// settings loses the aspect ratio, and the URL rides verbatim.
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0", Prompt: "p", Resolution: "1080p", Ratio: "16:9", Duration: 8,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode with ref: %v", err)
	}
	var ref struct {
		Contents []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"contents"`
		Settings struct {
			AspectRatio string `json:"aspect_ratio"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(body, &ref); err != nil {
		t.Fatalf("decode referenced body: %v (%s)", err, body)
	}
	if len(ref.Contents) != 2 || ref.Contents[0].Type != "prompt" || ref.Contents[0].Text != "p" ||
		ref.Contents[1].Type != "first_frame" || ref.Contents[1].URL != "https://example.test/first.png" {
		t.Fatalf("contents shape wrong: %s", body)
	}
	if ref.Settings.AspectRatio != "" {
		t.Fatalf("a referenced submit must not state an aspect ratio: %s", body)
	}

	// A data-URI reference strips to its bare base64 payload — the
	// upstream's documented spelling; the prefixed form is its documented
	// wrong example.
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("px")),
	})
	if err != nil {
		t.Fatalf("encode data uri: %v", err)
	}
	if !strings.Contains(string(body), `"url":"`+base64.StdEncoding.EncodeToString([]byte("px"))+`"`) {
		t.Fatalf("a data URI must strip to bare base64: %s", body)
	}
	if strings.Contains(string(body), "data:image") {
		t.Fatalf("the data: prefix must not survive: %s", body)
	}

	// Uploaded bytes become bare base64 directly — no data URI detour the
	// other dialects' uploads take.
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0", Prompt: "p", Resolution: "720p", Duration: 4,
		RefData: []byte("px"),
	})
	if err != nil {
		t.Fatalf("encode upload: %v", err)
	}
	if !strings.Contains(string(body), `"url":"`+base64.StdEncoding.EncodeToString([]byte("px"))+`"`) {
		t.Fatalf("uploaded bytes must ride as bare base64: %s", body)
	}

	// klingShape decodes either wire shape: the flat prompt and the
	// settings block of a text generation, the contents array of a
	// referenced one, and the two knobs no shape may carry.
	type klingShape struct {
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
		Options      any `json:"options"`
		DynamicRange any `json:"dynamic_range"`
	}
	// Both 4.0 spellings encode the same two shapes the 3.0 rows do: a
	// text generation keeps the flat prompt with the settings block
	// carrying the aspect, a referenced one moves the prompt into
	// contents[] and drops the aspect — and neither spelling nor shape
	// carries the HDR knob or an options block, whose knobs all default
	// off. Each shape is put to both spellings so that a branch on the
	// model, should the encoder ever grow one, has nowhere to hide.
	for _, model := range []string{"kling-4.0", "kling-4.0-flash"} {
		body, err := EncodeKlingSubmit(KlingSubmitRequest{Model: model, Prompt: "p", Resolution: "720p", Ratio: "21:9", Duration: 4})
		if err != nil {
			t.Fatalf("encode %s text shape: %v", model, err)
		}
		var text klingShape
		if err := json.Unmarshal(body, &text); err != nil {
			t.Fatalf("decode %s text body: %v (%s)", model, err, body)
		}
		if text.Prompt != "p" || text.Settings.Resolution != "720p" || text.Settings.AspectRatio != "21:9" || text.Settings.Duration != 4 {
			t.Fatalf("%s text shape is wrong: %s", model, body)
		}
		if text.Settings.DynamicRange != "" || text.DynamicRange != nil || text.Options != nil || text.Contents != nil {
			t.Fatalf("a text submit carries neither dynamic_range nor options nor contents: %s", body)
		}

		body, err = EncodeKlingSubmit(KlingSubmitRequest{
			Model: model, Prompt: "animate", Resolution: "720p", Duration: 4,
			RefURL: "https://example.test/first.png",
		})
		if err != nil {
			t.Fatalf("encode %s referenced shape: %v", model, err)
		}
		var ref klingShape
		if err := json.Unmarshal(body, &ref); err != nil {
			t.Fatalf("decode %s referenced body: %v (%s)", model, err, body)
		}
		if ref.Prompt != "" || len(ref.Contents) != 2 || ref.Contents[0].Type != "prompt" || ref.Contents[0].Text != "animate" ||
			ref.Contents[1].Type != "first_frame" || ref.Contents[1].URL != "https://example.test/first.png" {
			t.Fatalf("%s referenced shape is wrong: %s", model, body)
		}
		if ref.Settings.Resolution != "720p" || ref.Settings.AspectRatio != "" || ref.Settings.Duration != 4 {
			t.Fatalf("a referenced submit keeps its tier word and seconds and states no aspect: %s", body)
		}
		if ref.Settings.DynamicRange != "" || ref.DynamicRange != nil || ref.Options != nil {
			t.Fatalf("a referenced submit carries neither dynamic_range nor options: %s", body)
		}
	}

	// A model outside the whitelist refuses at encode time; it would
	// otherwise dial a route that does not exist.
	if _, err := EncodeKlingSubmit(KlingSubmitRequest{Model: "kling-2.6", Prompt: "p", Resolution: "720p", Duration: 5}); err == nil {
		t.Fatal("an unwhitelisted model must fail the encode")
	}
}

func TestKlingSubmitPath(t *testing.T) {
	if got := KlingSubmitPath("kling-3.0-turbo", false); got != "/text-to-video/kling-3.0-turbo" {
		t.Fatalf("t2v path = %q", got)
	}
	if got := KlingSubmitPath("kling-3.0", true); got != "/image-to-video/kling-3.0" {
		t.Fatalf("i2v path = %q", got)
	}
	for _, tc := range []struct {
		model      string
		referenced bool
		want       string
	}{
		{"kling-4.0", false, "/text-to-video/kling-4.0"},
		{"kling-4.0", true, "/image-to-video/kling-4.0"},
		{"kling-4.0-flash", false, "/text-to-video/kling-4.0-flash"},
		{"kling-4.0-flash", true, "/image-to-video/kling-4.0-flash"},
	} {
		if got := KlingSubmitPath(tc.model, tc.referenced); got != tc.want {
			t.Fatalf("%s path (referenced=%v) = %q, want %q", tc.model, tc.referenced, got, tc.want)
		}
	}
}

func TestParseKlingSubmitResponse(t *testing.T) {
	id, biz, err := ParseKlingSubmitResponse([]byte(`{"code":0,"message":"SUCCEED","data":{"id":"893605","status":"submitted"}}`))
	if err != nil || biz != nil || id != "893605" {
		t.Fatalf("plain acceptance: id=%q biz=%v err=%v", id, biz, err)
	}
	_, biz, err = ParseKlingSubmitResponse([]byte(`{"code":1303,"message":"parallel task over resource pack limit","data":null}`))
	if err != nil || biz == nil || biz.Code != "1303" {
		t.Fatalf("refusal: biz=%v err=%v", biz, err)
	}
	if _, _, err := ParseKlingSubmitResponse([]byte(`{"code":0,"data":{}}`)); err == nil {
		t.Fatal("an id-less acceptance must be a decode error")
	}
	if _, _, err := ParseKlingSubmitResponse([]byte(`not json`)); err == nil {
		t.Fatal("a non-JSON answer must be a decode error")
	}
}

func TestParseKlingTaskResponseVocabulary(t *testing.T) {
	cases := map[string]struct {
		status, code, msg string
	}{
		`{"code":0,"data":[{"id":"1","status":"submitted"}]}`:                                                       {"pending", "", ""},
		`{"code":0,"data":[{"id":"1","status":"processing"}]}`:                                                      {"processing", "", ""},
		`{"code":0,"data":[{"id":"1","status":"succeeded","outputs":[{"type":"video","url":"u","duration":"8"}]}]}`: {"completed", "", ""},
		`{"code":0,"data":[{"id":"1","status":"failed","message":"content policy"}]}`:                               {"failed", "kling_task_failed", "content policy"},
	}
	for body, want := range cases {
		obs, biz, err := ParseKlingTaskResponse([]byte(body))
		if err != nil || biz != nil {
			t.Fatalf("%s: biz=%v err=%v", body, biz, err)
		}
		if obs.Status != want.status || obs.ErrorCode != want.code || obs.ErrorMessage != want.msg {
			t.Fatalf("%s: got %q/%q/%q, want %q/%q/%q", body, obs.Status, obs.ErrorCode, obs.ErrorMessage, want.status, want.code, want.msg)
		}
	}

	// Without a usage block the delivered-duration string is the billable
	// seconds, and it is a string on the wire: whole and decimal spellings
	// both parse.
	obs, biz, err := ParseKlingTaskResponse([]byte(`{"code":0,"data":[{"id":"1","status":"succeeded","outputs":[{"type":"video","url":"https://v","duration":"8"}]}]}`))
	if err != nil || biz != nil || obs.VideoURL != "https://v" || obs.UsageSecs != 8 {
		t.Fatalf("completion must carry url and delivered seconds: %+v biz=%v err=%v", obs, biz, err)
	}
	obs, _, _ = ParseKlingTaskResponse([]byte(`{"code":0,"data":[{"id":"1","status":"succeeded","outputs":[{"type":"video","url":"u","duration":"3.0"}]}]}`))
	if obs.UsageSecs != 3 {
		t.Fatalf(`duration "3.0" must read as 3 seconds, got %d`, obs.UsageSecs)
	}
	// An empty duration reads as zero — the poller falls back to the
	// task's echoed ask, decided on the gateway side like the Ark twin.
	obs, _, _ = ParseKlingTaskResponse([]byte(`{"code":0,"data":[{"id":"1","status":"succeeded","outputs":[{"type":"video","url":"u"}]}]}`))
	if obs.UsageSecs != 0 {
		t.Fatalf("an unstated duration must read as zero, got %d", obs.UsageSecs)
	}
	// Non-video outputs (audio beside the video, an image result) are
	// not the deliverable; the video entry is.
	obs, _, _ = ParseKlingTaskResponse([]byte(`{"code":0,"data":[{"id":"1","status":"succeeded","outputs":[{"type":"audio","mp3_url":"a"},{"type":"video","url":"https://v","duration":"4"}]}]}`))
	if obs.VideoURL != "https://v" || obs.UsageSecs != 4 {
		t.Fatalf("the video output decides, got %+v", obs)
	}

	// An unknown task id arrives as an empty data array — observed live —
	// and reads as expired, never as a guess at pending.
	obs, biz, err = ParseKlingTaskResponse([]byte(`{"code":0,"message":"SUCCEED","data":[]}`))
	if err != nil || biz != nil || obs.Status != "expired" || obs.ErrorCode != "task_expired" {
		t.Fatalf("empty data must read as expired: %+v biz=%v err=%v", obs, biz, err)
	}
	_, biz, err = ParseKlingTaskResponse([]byte(`{"code":1200,"message":"bad request"}`))
	if err != nil || biz == nil || biz.Code != "1200" {
		t.Fatalf("envelope refusal: biz=%v err=%v", biz, err)
	}
	if _, _, err := ParseKlingTaskResponse([]byte(`{"code":0,"data":[{"id":"1","status":"succeed"}]}`)); err == nil {
		t.Fatal("the old API's \"succeed\" spelling must be a decode error, never a guess")
	}
}

func TestKlingDecimalMillis(t *testing.T) {
	// The delivered-duration string is kept at its native precision: a
	// decimal spelling lands in milliseconds, and the whole-second
	// projection beside it rounds half up.
	cases := map[string]struct {
		secs int
		ms   int64
	}{
		"5.4": {5, 5400},
		"5":   {5, 5000},
		"3.0": {3, 3000},
	}
	for spelling, want := range cases {
		body := []byte(`{"code":0,"data":[{"id":"k","status":"succeeded","outputs":[{"type":"video","url":"u","duration":"` + spelling + `"}]}]}`)
		obs, biz, err := ParseKlingTaskResponse(body)
		if err != nil || biz != nil {
			t.Fatalf("duration %q: biz=%v err=%v", spelling, biz, err)
		}
		if obs.VideoURL != "u" {
			t.Fatalf("duration %q: the URL must survive: %+v", spelling, obs)
		}
		if obs.UsageSecs != want.secs || obs.UsageMs == nil || *obs.UsageMs != want.ms {
			t.Fatalf("duration %q: usage = %ds/%vms, want %ds/%dms", spelling, obs.UsageSecs, obs.UsageMs, want.secs, want.ms)
		}
	}
}

func TestKlingBillingDuration(t *testing.T) {
	// The 4.x poll answer states the seconds the provider bills by in a
	// usage block beside the delivered clip, the documented success
	// sample's spelling: decimal-string durations everywhere, the billing
	// figure in usage.output_duration. The stated billing figure is the
	// observation; every unreadable spelling of it — empty, non-numeric,
	// zero, negative, an object, null, a literal past float64, a usage
	// block that is not an object at all — falls back to the delivered
	// clip's own duration, and no spelling fails the parse.

	// build scripts one poll answer. An empty usage leaves the block out;
	// an empty duration leaves the output's duration key out, so the
	// delivered figure is absent rather than unreadable.
	build := func(usage, duration string) []byte {
		output := `{"type":"video","id":"v1","url":"https://v"`
		if duration != "" {
			output += `,"duration":"` + duration + `"`
		}
		body := `{"code":0,"data":[{"id":"893605946402811985","status":"succeeded","outputs":[` + output + `}]`
		if usage != "" {
			body += `,"usage":` + usage
		}
		return []byte(body + `}]}`)
	}
	positive := func(v int64) *int64 { return &v }
	cases := []struct {
		name     string
		usage    string // the raw usage block; "" leaves it out of the answer
		duration string
		wantMs   *int64
		wantSecs int
	}{
		{"stated billing figure wins", `{"input_duration":"8.03","output_duration":"5"}`, "4.2", positive(5000), 5},
		{"decimal billing figure", `{"output_duration":"5.5"}`, "4.2", positive(5500), 6},
		{"numeric billing figure", `{"output_duration":5}`, "4.2", positive(5000), 5},
		{"stated billing figure with no delivered figure", `{"output_duration":"5"}`, "", positive(5000), 5},
		{"input figure present but unreadable", `{"input_duration":"0","output_duration":"5"}`, "4.2", positive(5000), 5},
		{"no usage block", "", "4.2", positive(4200), 4},
		{"empty billing figure", `{"output_duration":""}`, "4.2", positive(4200), 4},
		{"non-numeric billing figure", `{"output_duration":"abc"}`, "4.2", positive(4200), 4},
		{"zero billing figure", `{"output_duration":"0"}`, "4.2", positive(4200), 4},
		{"negative billing figure", `{"output_duration":"-1"}`, "4.2", positive(4200), 4},
		{"object billing figure", `{"output_duration":{}}`, "4.2", positive(4200), 4},
		{"null billing figure", `{"output_duration":null}`, "4.2", positive(4200), 4},
		{"billing figure past float64", `{"output_duration":1e400}`, "4.2", positive(4200), 4},
		{"usage block is an array", `[]`, "4.2", positive(4200), 4},
		{"usage block is a string", `"x"`, "4.2", positive(4200), 4},
		{"usage block is a number", `5`, "4.2", positive(4200), 4},
		{"usage block is null", `null`, "4.2", positive(4200), 4},
		{"usage block without an output figure", `{"input_duration":"8.03"}`, "4.2", positive(4200), 4},
		{"neither figure anywhere", "", "", nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			obs, biz, err := ParseKlingTaskResponse(build(tc.usage, tc.duration))
			if err != nil || biz != nil {
				t.Fatalf("biz=%v err=%v", biz, err)
			}
			if obs.Status != "completed" || obs.VideoURL != "https://v" {
				t.Fatalf("status and video address must read as usual: %+v", obs)
			}
			if obs.UsageSecs != tc.wantSecs {
				t.Fatalf("usage %s duration %q: secs = %d, want %d", tc.usage, tc.duration, obs.UsageSecs, tc.wantSecs)
			}
			if tc.wantMs == nil {
				if obs.UsageMs != nil {
					t.Fatalf("usage %s duration %q: ms = %v, want none", tc.usage, tc.duration, obs.UsageMs)
				}
				return
			}
			if obs.UsageMs == nil || *obs.UsageMs != *tc.wantMs {
				t.Fatalf("usage %s duration %q: ms = %v, want %d", tc.usage, tc.duration, obs.UsageMs, *tc.wantMs)
			}
		})
	}
}

// TestKlingSubmitReferenced pins the one judgment the endpoint choice and
// the encoder's body shape both answer from: any carried frame media —
// the first-frame channel, the tail frame, the middle run — makes the
// submit a frame-carrying one, and a submit whose frames all arrived
// present-but-empty is the text generation it is.
func TestKlingSubmitReferenced(t *testing.T) {
	if KlingSubmitReferenced(KlingSubmitRequest{}) {
		t.Fatal("a bare submit is the text generation")
	}
	if KlingSubmitReferenced(KlingSubmitRequest{LastFrame: &FrameRef{}, MiddleFrames: []FrameRef{{}}}) {
		t.Fatal("present-but-empty frames are the text generation they are")
	}
	if KlingSubmitReferenced(KlingSubmitRequest{RefData: []byte{}}) {
		t.Fatal("an empty-bytes first frame is the text generation it is")
	}
	if KlingSubmitReferenced(KlingSubmitRequest{LastFrame: &FrameRef{File: &File{}}}) {
		t.Fatal("a file part with no bytes is not a reference")
	}
	if KlingSubmitReferenced(KlingSubmitRequest{MiddleFrames: []FrameRef{{File: &File{}}}}) {
		t.Fatal("a zero-byte middle frame part is no frame")
	}
	if !KlingSubmitReferenced(KlingSubmitRequest{RefURL: "https://x/1.png"}) {
		t.Fatal("a URL first frame is referenced")
	}
	if !KlingSubmitReferenced(KlingSubmitRequest{RefData: []byte{1}}) {
		t.Fatal("an uploaded-bytes first frame is referenced")
	}
	if !KlingSubmitReferenced(KlingSubmitRequest{LastFrame: &FrameRef{ImageURL: "https://x/2.png"}}) {
		t.Fatal("a tail frame is referenced")
	}
	if !KlingSubmitReferenced(KlingSubmitRequest{MiddleFrames: []FrameRef{{}, {ImageURL: "https://x/3.png"}}}) {
		t.Fatal("a carried middle frame is referenced")
	}
	if !KlingSubmitReferenced(KlingSubmitRequest{LastFrame: &FrameRef{File: &File{Data: []byte{1}}}}) {
		t.Fatal("an uploaded tail frame is referenced")
	}
}

// TestKlingCapabilityRows pins the kling slot-and-parameter rows: the
// pages' own caps — every row its first frame, the 4.0 and 3.0 rows the
// tail frame, only the 4.0 row the ordered middle frames, and that row's
// page capping the frame pictures together — and the parameter sets, the
// watermark knob on every row and the HDR knob on the 4.0 row alone,
// with none of the knobs the kling pages never had.
func TestKlingCapabilityRows(t *testing.T) {
	cases := []struct {
		model  string
		slots  SlotRange
		params ParamSet
	}{
		{"kling-4.0", SlotRange{FirstFrame: 1, LastFrame: 1, MiddleFrames: 10, KeyframesTotal: 10}, ParamSet{Watermark: true, HDR: true}},
		{"kling-4.0-flash", SlotRange{FirstFrame: 1}, ParamSet{Watermark: true}},
		{"kling-3.0", SlotRange{FirstFrame: 1, LastFrame: 1}, ParamSet{Watermark: true}},
		{"kling-3.0-turbo", SlotRange{FirstFrame: 1}, ParamSet{Watermark: true}},
	}
	for _, tc := range cases {
		capability, listed := KlingModelCapability(tc.model)
		if !listed {
			t.Fatalf("the table must list %q", tc.model)
		}
		if capability.Slots == nil || capability.Params == nil {
			t.Fatalf("%q must declare its slot and parameter sets", tc.model)
		}
		if *capability.Slots != tc.slots {
			t.Errorf("%q slot range = %+v, want %+v", tc.model, *capability.Slots, tc.slots)
		}
		if *capability.Params != tc.params {
			t.Errorf("%q parameter set = %+v, want %+v", tc.model, *capability.Params, tc.params)
		}
		if capability.Params.Seed || capability.Params.NegativePrompt || capability.Params.GenerateAudio || capability.Params.SmartDuration {
			t.Errorf("%q declares a knob its page never had", tc.model)
		}
	}

	// The shared judge answers the rows' own edges: a tail frame refuses
	// on the first-frame-only rows, the middle run refuses everywhere but
	// the 4.0 row, one past the ten-middle cap names the number, and the
	// 4.0 row takes its own frame trio.
	flash, _ := KlingModelCapability("kling-4.0-flash")
	lastOnly := &CreateRequest{LastFrame: &FrameRef{ImageURL: "https://example.test/last.png"}}
	if reason, ok := flash.SlotRefusal("kling-4.0-flash", lastOnly); ok ||
		reason != "kling-4.0-flash takes no last_frame slot" {
		t.Errorf("flash tail-frame verdict = %q,%v", reason, ok)
	}
	turbo, _ := KlingModelCapability("kling-3.0-turbo")
	middles := &CreateRequest{MiddleFrames: []FrameRef{{ImageURL: "https://example.test/m.png"}}}
	for _, tc := range []struct {
		name       string
		capability ModelCapability
	}{
		{"flash", flash}, {"turbo", turbo},
		{"3.0", func() ModelCapability { c, _ := KlingModelCapability("kling-3.0"); return c }()},
	} {
		if reason, ok := tc.capability.SlotRefusal("m", middles); ok ||
			reason != "m takes no middle_frames slot" {
			t.Errorf("%s middle-frame verdict = %q,%v", tc.name, reason, ok)
		}
	}
	kling40, _ := KlingModelCapability("kling-4.0")
	if _, ok := kling40.SlotRefusal("kling-4.0", lastOnly); !ok {
		t.Error("the 4.0 row takes its tail frame")
	}
	if _, ok := kling40.SlotRefusal("kling-4.0", middles); !ok {
		t.Error("the 4.0 row takes its middle frames")
	}
	eleven := &CreateRequest{}
	for i := 0; i < 11; i++ {
		eleven.MiddleFrames = append(eleven.MiddleFrames, FrameRef{ImageURL: "https://example.test/m.png"})
	}
	if reason, ok := kling40.SlotRefusal("kling-4.0", eleven); ok ||
		reason != "kling-4.0 takes at most 10 middle_frames; the request carries 11" {
		t.Errorf("cap verdict = %q,%v", reason, ok)
	}
	// The page caps the frame pictures together — first, middle, and last
	// are ten pictures at most, not ten of each kind: one first frame,
	// ten middle frames, and one last frame pass every per-kind cap and
	// refuse with the combined count's own sentence, while ten pictures
	// in one submit ride.
	full := &CreateRequest{
		FirstFrame: &FrameRef{ImageURL: "https://example.test/f.png"},
		LastFrame:  &FrameRef{ImageURL: "https://example.test/last.png"},
	}
	for i := 0; i < 10; i++ {
		full.MiddleFrames = append(full.MiddleFrames, FrameRef{ImageURL: "https://example.test/m.png"})
	}
	if reason, ok := kling40.SlotRefusal("kling-4.0", full); ok ||
		reason != "kling-4.0 takes at most 10 keyframes in one submit, first, middle, and last frames together; the request carries 12" {
		t.Errorf("keyframe-total verdict = %q,%v", reason, ok)
	}
	ten := &CreateRequest{
		FirstFrame: &FrameRef{ImageURL: "https://example.test/f.png"},
	}
	for i := 0; i < 9; i++ {
		ten.MiddleFrames = append(ten.MiddleFrames, FrameRef{ImageURL: "https://example.test/m.png"})
	}
	if _, ok := kling40.SlotRefusal("kling-4.0", ten); !ok {
		t.Error("ten frame pictures in one submit must ride")
	}
	// No kling row names reference media, so any of those slots refuses
	// with the slot verdict's own sentence.
	refs := &CreateRequest{ReferenceImages: []ImageRef{{ImageURL: "https://example.test/r.png"}}}
	if reason, ok := kling40.SlotRefusal("kling-4.0", refs); ok ||
		reason != "kling-4.0 takes no reference_images slot" {
		t.Errorf("reference verdict = %q,%v", reason, ok)
	}

	// The parameter judge answers the rows' undeclared knobs, and the HDR
	// judge answers the tier bound its page states: the 4.0 row carries
	// HDR onto the 1080P and 4K tiers and refuses the 720P one, while a
	// default or unset ask and a knob-less row judge nothing.
	flag := func(v bool) *bool { return &v }
	if reason, ok := kling40.ParamRefusal("kling-4.0", &CreateRequest{GenerateAudio: flag(false)}); ok ||
		reason != "kling-4.0 takes no generate_audio parameter" {
		t.Errorf("generate_audio verdict = %q,%v", reason, ok)
	}
	if _, ok := kling40.ParamRefusal("kling-4.0", &CreateRequest{Watermark: flag(true)}); !ok {
		t.Error("the 4.0 row takes its watermark knob")
	}
	if reason, ok := flash.ParamRefusal("kling-4.0-flash", &CreateRequest{HDR: flag(true)}); ok ||
		reason != "kling-4.0-flash takes no hdr parameter" {
		t.Errorf("flash HDR verdict = %q,%v", reason, ok)
	}
	for _, tc := range []struct {
		tier   string
		want   string
		passes bool
	}{
		{Tier720P, "kling-4.0 supports HDR only on the 1080P and 4K tiers; 720P video is a tier its page leaves out of HDR", false},
		{Tier1080P, "", true},
		{Tier4K, "", true},
	} {
		got, ok := KlingHDRRefusal("kling-4.0", tc.tier, flag(true))
		if ok != tc.passes || got != tc.want {
			t.Errorf("HDR tier %q = %q,%v; want %q,%v", tc.tier, got, ok, tc.want, tc.passes)
		}
	}
	if _, ok := KlingHDRRefusal("kling-4.0", Tier720P, nil); !ok {
		t.Error("an unset HDR ask judges nothing")
	}
	if _, ok := KlingHDRRefusal("kling-4.0", Tier720P, flag(false)); !ok {
		t.Error("a default HDR ask judges nothing")
	}
	if _, ok := KlingHDRRefusal("kling-4.0-flash", Tier720P, flag(true)); !ok {
		t.Error("a row without the knob judges nothing here — its parameter verdict answers")
	}
}

// TestKlingSubmitSlots pins the contents[] frame assembly: the entries in
// the order the vendor's page pins — the first frame, then the middle run
// in play order, then the tail — each through the first-frame slot's own
// spelling (a URL verbatim, a data URI stripped to bare base64, uploaded
// bytes as bare base64), present-but-empty slots left out, and the slots
// a row's page does not document riding nowhere.
func TestKlingSubmitSlots(t *testing.T) {
	body, err := EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-4.0", Prompt: "p", Resolution: "1080p", Duration: 8,
		RefURL: "https://example.test/first.png",
		MiddleFrames: []FrameRef{
			{ImageURL: "https://example.test/m1.png"},
			{ImageURL: "https://example.test/m2.png"},
		},
		LastFrame: &FrameRef{ImageURL: "https://example.test/last.png"},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := []string{"prompt", "first_frame", "middle_frame", "middle_frame", "last_frame"}
	if got := klingContentsTypes(t, body); !slices.Equal(got, want) {
		t.Fatalf("contents types = %v, want %v", got, want)
	}
	var doc struct {
		Contents []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			URL  string `json:"url"`
		} `json:"contents"`
		Settings struct {
			AspectRatio string `json:"aspect_ratio"`
		} `json:"settings"`
		Options any `json:"options"`
	}
	decodeKlingBody(t, body, &doc)
	if doc.Contents[1].URL != "https://example.test/first.png" || doc.Contents[2].URL != "https://example.test/m1.png" ||
		doc.Contents[3].URL != "https://example.test/m2.png" || doc.Contents[4].URL != "https://example.test/last.png" {
		t.Fatalf("the frames must ride their urls in order: %s", body)
	}
	if doc.Settings.AspectRatio != "" {
		t.Fatalf("a frame-carrying submit must let the frames decide the aspect: %s", body)
	}
	if doc.Options != nil {
		t.Fatalf("a submit without the watermark knob must keep the options block out: %s", body)
	}

	// The data-URI and upload spellings strip to bare base64 — the first
	// frame's own precedent, one normalizer for every frame slot.
	bare := base64.StdEncoding.EncodeToString([]byte("px"))
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-4.0", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL:       "data:image/png;base64," + bare,
		MiddleFrames: []FrameRef{{ImageURL: "data:image/png;base64," + bare}},
		LastFrame:    &FrameRef{File: &File{Data: []byte("px")}},
	})
	if err != nil {
		t.Fatalf("encode stripped spellings: %v", err)
	}
	if got := strings.Count(string(body), `"url":"`+bare+`"`); got != 3 {
		t.Fatalf("all three frame slots must strip to bare base64, got %d: %s", got, body)
	}
	if strings.Contains(string(body), "data:image") {
		t.Fatalf("the data: prefix must not survive: %s", body)
	}

	// Present-but-empty slots ride nowhere: the same content reading the
	// gates count with.
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-4.0", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL:       "https://example.test/first.png",
		MiddleFrames: []FrameRef{{}, {ImageURL: "https://example.test/m.png"}},
		LastFrame:    &FrameRef{},
	})
	if err != nil {
		t.Fatalf("encode empties: %v", err)
	}
	if got := klingContentsTypes(t, body); !slices.Equal(got, []string{"prompt", "first_frame", "middle_frame"}) {
		t.Fatalf("empty slot elements must be left out, got %v (%s)", got, body)
	}

	// A row whose page documents no middle run carries none: the 3.0 row
	// takes its tail frame and leaves the middle frames out — the walk's
	// own refusal being the caller face for such an ask.
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL:       "https://example.test/first.png",
		MiddleFrames: []FrameRef{{ImageURL: "https://example.test/m.png"}},
		LastFrame:    &FrameRef{ImageURL: "https://example.test/last.png"},
	})
	if err != nil {
		t.Fatalf("encode 3.0: %v", err)
	}
	if got := klingContentsTypes(t, body); !slices.Equal(got, []string{"prompt", "first_frame", "last_frame"}) {
		t.Fatalf("the 3.0 row carries no middle run, got %v (%s)", got, body)
	}
}

// TestKlingSubmitParameters pins the two knobs' three states: the
// watermark rides the options block only when the caller chose it on a
// row that documents the knob, HDR rides the settings block on the 4.0
// row alone, and every default and every knob-less row keeps the
// standing bodies this dialect has always sent.
func TestKlingSubmitParameters(t *testing.T) {
	flag := func(v bool) *bool { return &v }
	type submitShape struct {
		Settings struct {
			DynamicRange string `json:"dynamic_range"`
		} `json:"settings"`
		Options *struct {
			WatermarkInfo *struct {
				Enabled *bool `json:"enabled"`
			} `json:"watermark_info"`
		} `json:"options"`
	}
	knobs := func(t *testing.T, req KlingSubmitRequest) (sent submitShape, body []byte) {
		t.Helper()
		body, err := EncodeKlingSubmit(req)
		if err != nil {
			t.Fatalf("encode: %v (%s)", err, body)
		}
		decodeKlingBody(t, body, &sent)
		return sent, body
	}

	base := KlingSubmitRequest{Model: "kling-4.0", Prompt: "p", Resolution: "1080p", Ratio: "16:9", Duration: 4}
	sent, body := knobs(t, base)
	if sent.Options != nil || sent.Settings.DynamicRange != "" {
		t.Fatalf("a submit without either knob must keep the standing body: %s", body)
	}

	req := base
	req.Watermark = flag(false)
	sent, body = knobs(t, req)
	if sent.Options != nil {
		t.Fatalf("an explicit watermark false rides the standing absence: %s", body)
	}

	req = base
	req.Watermark = flag(true)
	sent, body = knobs(t, req)
	if sent.Options == nil || sent.Options.WatermarkInfo == nil || sent.Options.WatermarkInfo.Enabled == nil || !*sent.Options.WatermarkInfo.Enabled {
		t.Fatalf("an explicit watermark true must ride options.watermark_info.enabled: %s", body)
	}

	req = base
	req.HDR = flag(false)
	sent, body = knobs(t, req)
	if sent.Settings.DynamicRange != "" {
		t.Fatalf("an explicit HDR false rides the standing absence: %s", body)
	}

	req = base
	req.HDR = flag(true)
	sent, body = knobs(t, req)
	if sent.Settings.DynamicRange != "hdr" {
		t.Fatalf("an explicit HDR true must ride settings.dynamic_range: %s", body)
	}

	// The flash row documents the watermark and no HDR: its watermark
	// rides and its HDR ask — refused at the walk — keeps the standing
	// settings here.
	req = KlingSubmitRequest{Model: "kling-4.0-flash", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 4, Watermark: flag(true), HDR: flag(true)}
	sent, body = knobs(t, req)
	if sent.Options == nil || sent.Options.WatermarkInfo == nil || sent.Options.WatermarkInfo.Enabled == nil || !*sent.Options.WatermarkInfo.Enabled {
		t.Fatalf("the flash row takes its watermark knob: %s", body)
	}
	if sent.Settings.DynamicRange != "" {
		t.Fatalf("a row without the HDR knob must not grow a dynamic_range: %s", body)
	}
}

// TestKlingSubmitBaselineGolden freezes the kling wire shape byte for
// byte: a row carrying none of the new vocabulary submits exactly what it
// always did — the text body with its stated aspect and the referenced
// body with its first_frame entry — and a submit carrying every new slot
// and knob the row does not document submits that same referenced body,
// so a shape sneaking past the row's declared sets fails here instead of
// reaching an upstream.
func TestKlingSubmitBaselineGolden(t *testing.T) {
	flag := func(v bool) *bool { return &v }
	body, err := EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-4.0", Prompt: "p", Resolution: "720p", Ratio: "21:9", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := `{"prompt":"p","settings":{"aspect_ratio":"21:9","duration":4,"resolution":"720p"}}`
	if string(body) != want {
		t.Fatalf("the text body drifted:\n got %s\nwant %s", body, want)
	}

	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-4.0", Prompt: "p", Resolution: "1080p", Duration: 8,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode referenced: %v", err)
	}
	want = `{"contents":[{"text":"p","type":"prompt"},{"type":"first_frame","url":"https://example.test/first.png"}],"settings":{"duration":8,"resolution":"1080p"}}`
	if string(body) != want {
		t.Fatalf("the referenced body drifted:\n got %s\nwant %s", body, want)
	}

	// The turbo row documents no tail frame, no middle run, and no HDR:
	// with all of them set on the request it submits the baseline
	// referenced body, byte for byte.
	body, err = EncodeKlingSubmit(KlingSubmitRequest{
		Model: "kling-3.0-turbo", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL:       "https://example.test/first.png",
		MiddleFrames: []FrameRef{{ImageURL: "https://example.test/m.png"}},
		LastFrame:    &FrameRef{ImageURL: "https://example.test/last.png"},
		HDR:          flag(true),
	})
	if err != nil {
		t.Fatalf("encode guard: %v", err)
	}
	want = `{"contents":[{"text":"p","type":"prompt"},{"type":"first_frame","url":"https://example.test/first.png"}],"settings":{"duration":4,"resolution":"720p"}}`
	if string(body) != want {
		t.Fatalf("the guard body drifted:\n got %s\nwant %s", body, want)
	}
}

// klingContentsTypes flattens a submit body's contents[] into one word
// per entry — the type word each entry carries — in array order, the
// order the vendor's page pins for the frames.
func klingContentsTypes(t *testing.T, body []byte) []string {
	t.Helper()
	var doc struct {
		Contents []struct {
			Type string `json:"type"`
		} `json:"contents"`
	}
	decodeKlingBody(t, body, &doc)
	words := make([]string, 0, len(doc.Contents))
	for _, entry := range doc.Contents {
		words = append(words, entry.Type)
	}
	return words
}

// decodeKlingBody is the battery's one JSON decode: assertions read the
// decoded shape, not the marshaled key order a map happens to produce.
func decodeKlingBody(t *testing.T, body []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("decode submit body: %v (%s)", err, body)
	}
}

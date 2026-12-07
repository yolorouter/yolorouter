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

func TestKlingReferenced(t *testing.T) {
	if KlingReferenced(nil) {
		t.Fatal("no reference is not referenced")
	}
	if KlingReferenced(&InputRef{}) {
		t.Fatal("a present-but-empty reference is the text generation it is")
	}
	if !KlingReferenced(&InputRef{ImageURL: "https://x/1.png"}) {
		t.Fatal("a URL reference is referenced")
	}
	if !KlingReferenced(&InputRef{File: &File{Data: []byte{1}}}) {
		t.Fatal("an uploaded-bytes reference is referenced")
	}
	if KlingReferenced(&InputRef{File: &File{}}) {
		t.Fatal("a file part with no bytes is not a reference")
	}
}

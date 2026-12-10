package videos

// Unit pins for the Ark half of the video dialect: base detection, the
// shared size table through Ark's spelling, the content[] submit shape,
// and the response parsers. The submit/poll round trips are held by the
// gateway's end-to-end battery.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestIsArkBase(t *testing.T) {
	for _, base := range []string{
		"https://ark.cn-beijing.volces.com/api/v3",
		"https://ark.ap-southeast.volces.com",
		"https://ark.volces.com",
	} {
		if !IsArkBase(base) {
			t.Errorf("IsArkBase(%q) = false, want true", base)
		}
	}
	for _, base := range []string{
		"https://dashscope.aliyuncs.com/compatible-mode/v1",
		"https://ark.example.com",
		"https://volces.com.evil.test",
	} {
		if IsArkBase(base) {
			t.Errorf("IsArkBase(%q) = true, want false", base)
		}
	}
}

func TestMapArkSizeSharesTheTierTable(t *testing.T) {
	// The four SDK sizes keep their answers on a listed model, and the
	// pricing tier stays the uppercase twin of the wire word — one table,
	// two casings, never two answers.
	const model = "doubao-seedance-2-5-251028"
	cases := map[string]struct{ res, ratio string }{
		"720x1280":  {"720p", "9:16"},
		"1280x720":  {"720p", "16:9"},
		"1024x1792": {"1080p", "9:16"},
		"1792x1024": {"1080p", "16:9"},
	}
	for size, want := range cases {
		res, ratio, ok := MapArkSize(model, size)
		if !ok || res != want.res || ratio != want.ratio {
			t.Errorf("MapArkSize(%q,%q) = %q,%q,%v; want %q,%q", model, size, res, ratio, ok, want.res, want.ratio)
		}
		tier, ok := TierForSize(size)
		if !ok || tier != strings.ToUpper(want.res) {
			t.Errorf("TierForSize(%q) = %q,%v; want %q", size, tier, ok, strings.ToUpper(want.res))
		}
	}
	// A tier the model's row lacks has no mapping — the flash row tops
	// out at 720p — and neither has a spelling that parses as no size.
	if _, _, ok := MapArkSize("doubao-seedance-2-5-flash-251028", "3840x2160"); ok {
		t.Error("the flash row has no 4K word; the size must not map")
	}
	for _, size := range []string{"", "1280X720"} {
		if _, _, ok := MapArkSize(model, size); ok {
			t.Errorf("MapArkSize(%q) must not map", size)
		}
	}
}

func TestEncodeArkSubmitShapes(t *testing.T) {
	// Text-only: one text item, the ratio stated.
	body, err := EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-0-260128", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var doc struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
		Ratio    string `json:"ratio"`
		Duration int    `json:"duration"`
	}
	decodeArkBody(t, body, &doc)
	if len(doc.Content) != 1 || doc.Content[0].Type != "text" || doc.Content[0].Text != "p" {
		t.Fatalf("text-only content shape wrong: %s", body)
	}
	if doc.Ratio != "16:9" || doc.Duration != 4 {
		t.Fatalf("knobs wrong: %s", body)
	}
	// With a reference: the image item carries the first_frame role, and
	// no ratio is stated — the adaptive default follows the image.
	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-0-260128", Prompt: "p", Resolution: "1080p", Ratio: "16:9", Duration: 8,
		RefURL: "https://example.test/first.png",
	})
	if err != nil {
		t.Fatalf("encode with ref: %v", err)
	}
	var ref struct {
		Content []struct {
			Type     string `json:"type"`
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
		Ratio string `json:"ratio"`
	}
	decodeArkBody(t, body, &ref)
	if len(ref.Content) != 2 || ref.Content[1].Type != "image_url" || ref.Content[1].Role != "first_frame" ||
		ref.Content[1].ImageURL == nil || ref.Content[1].ImageURL.URL != "https://example.test/first.png" {
		t.Fatalf("reference item shape wrong: %s", body)
	}
	if ref.Ratio != "" {
		t.Fatalf("an image-referenced submit must not state a ratio: %s", body)
	}
	// An uploaded file normalizes to the data URI spelling.
	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-0-260128", Prompt: "p", Resolution: "720p", Duration: 4,
		RefData: []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
	})
	if err != nil {
		t.Fatalf("encode upload: %v", err)
	}
	if !strings.Contains(string(body), "data:image/png;base64,") {
		t.Fatalf("an unlabelled PNG upload must sniff to image/png: %s", body)
	}
}

func TestParseArkSubmitResponse(t *testing.T) {
	id, biz, err := ParseArkSubmitResponse([]byte(`{"id":"cgt-1"}`))
	if err != nil || biz != nil || id != "cgt-1" {
		t.Fatalf("plain acceptance: id=%q biz=%v err=%v", id, biz, err)
	}
	_, biz, err = ParseArkSubmitResponse([]byte(`{"error":{"code":"InvalidApiKey","message":"bad"}}`))
	if err != nil || biz == nil || biz.Code != "InvalidApiKey" {
		t.Fatalf("refusal: biz=%v err=%v", biz, err)
	}
	if _, _, err := ParseArkSubmitResponse([]byte(`{}`)); err == nil {
		t.Fatal("an id-less acceptance must be a decode error")
	}
}

func TestParseArkTaskResponseVocabulary(t *testing.T) {
	cases := map[string]struct {
		status, code string
		biz          bool
	}{
		`{"id":"c","status":"queued"}`:                                             {"pending", "", false},
		`{"id":"c","status":"running"}`:                                            {"processing", "", false},
		`{"id":"c","status":"succeeded","content":{"video_url":"u"},"duration":8}`: {"completed", "", false},
		`{"id":"c","status":"failed","error":{"code":"X","message":"m"}}`:          {"failed", "X", false},
		`{"id":"c","status":"failed"}`:                                             {"failed", "upstream_failed", false},
		`{"id":"c","status":"cancelled"}`:                                          {"cancelled", "", false},
		`{"id":"c","status":"expired"}`:                                            {"expired", "", false},
	}
	for body, want := range cases {
		obs, err := ParseArkTaskResponse([]byte(body))
		if err != nil {
			t.Fatalf("%s: err=%v", body, err)
		}
		if obs.Status != want.status || obs.ErrorCode != want.code {
			t.Fatalf("%s: got %q/%q, want %q/%q", body, obs.Status, obs.ErrorCode, want.status, want.code)
		}
	}
	obs, err := ParseArkTaskResponse([]byte(`{"id":"c","status":"succeeded","content":{"video_url":"https://v"},"duration":8}`))
	if err != nil || obs.VideoURL != "https://v" || obs.UsageSecs != 8 {
		// Usage is the echoed duration: Ark reports no seconds field
		// anywhere, and this dialect always states its seconds.
		t.Fatalf("completion must carry url and echoed duration: %+v err=%v", obs, err)
	}
	if _, err := ParseArkTaskResponse([]byte(`{"id":"c","status":"WEIRD"}`)); err == nil {
		t.Fatal("an undocumented status word must be a decode error, never a guess")
	}
}

// decodeArkBody is the battery's one JSON decode: assertions read the
// decoded shape, not the marshaled key order a map happens to produce.
func decodeArkBody(t *testing.T, body []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("decode submit body: %v (%s)", err, body)
	}
}

// arkTaskSuccessBody is the documented query answer for a finished
// generation, spelled from the response field table: the usage block
// carries the token counts (completion is the billing figure; total
// mirrors it because video counts no input tokens), beside the
// whole-seconds duration figure.
const arkTaskSuccessBody = `{
    "id": "cgt-1",
    "status": "succeeded",
    "content": {
        "video_url": "https://example.test/v.mp4"
    },
    "duration": 5,
    "usage": {
        "completion_tokens": 585938,
        "total_tokens": 585938
    }
}`

func TestArkUsageCompletionTokens(t *testing.T) {
	obs, err := ParseArkTaskResponse([]byte(arkTaskSuccessBody))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if obs.Status != "completed" || obs.VideoURL != "https://example.test/v.mp4" {
		t.Fatalf("status and URL must survive: %+v", obs)
	}
	if obs.CompletionTokens == nil || *obs.CompletionTokens != 585938 {
		t.Fatalf("completion tokens = %v, want 585938", obs.CompletionTokens)
	}
	if obs.UsageSecs != 5 || obs.UsageMs == nil || *obs.UsageMs != 5000 {
		t.Fatalf("duration observation wrong: secs=%d ms=%v", obs.UsageSecs, obs.UsageMs)
	}

	// The surfaced figure is the completion count, never the total: give
	// the two fields different values and watch which one lands.
	obs, err = ParseArkTaskResponse([]byte(`{"id":"c","status":"succeeded","content":{"video_url":"u"},"duration":4,"usage":{"completion_tokens":108000,"total_tokens":999999}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if obs.CompletionTokens == nil || *obs.CompletionTokens != 108000 {
		t.Fatalf("completion tokens = %v, want 108000", obs.CompletionTokens)
	}

	// The usage block decodes both token fields, total included, even
	// though only the completion figure is surfaced.
	var usage arkUsage
	if err := json.Unmarshal([]byte(`{"completion_tokens":108000,"total_tokens":999999}`), &usage); err != nil {
		t.Fatalf("usage decode: %v", err)
	}
	if usage.CompletionTokens == nil || usage.TotalTokens == nil {
		t.Fatalf("both token fields must decode: %+v", usage)
	}

	// A completion without a usage block: the token observation is empty
	// and the completion stands.
	obs, err = ParseArkTaskResponse([]byte(`{"id":"c","status":"succeeded","content":{"video_url":"u"},"duration":8}`))
	if err != nil {
		t.Fatalf("usage-less completion: %v", err)
	}
	if obs.Status != "completed" || obs.VideoURL != "u" {
		t.Fatalf("completion must survive a missing usage block: %+v", obs)
	}
	if obs.CompletionTokens != nil {
		t.Fatalf("no usage block must mean no token observation, got %d", *obs.CompletionTokens)
	}
	if obs.UsageSecs != 8 || obs.UsageMs == nil || *obs.UsageMs != 8000 {
		t.Fatalf("duration observation wrong: secs=%d ms=%v", obs.UsageSecs, obs.UsageMs)
	}
}

func TestArkSubmitOmitsCameraFixed(t *testing.T) {
	body, err := EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var doc map[string]any
	decodeArkBody(t, body, &doc)
	if _, ok := doc["camera_fixed"]; ok {
		t.Fatalf("camera_fixed must stay off the wire: %s", body)
	}
	if v, ok := doc["watermark"].(bool); !ok || v {
		t.Fatalf("watermark=false must still ride the wire: %s", body)
	}
}

// TestArkCapabilityRows pins the ark slot-and-parameter rows: the pages'
// own caps per series, the frames-versus-references exclusivity every
// ark row documents, the audio-alone restriction only the 2.0 family
// carries, and the parameter sets — the audio and watermark knobs on
// every row, the smart-duration sentinel on the 2.5 series only, and
// none of the knobs the ark pages never had.
func TestArkCapabilityRows(t *testing.T) {
	cases := []struct {
		model  string
		slots  SlotRange
		params ParamSet
	}{
		{"doubao-seedance-2-5-flash-251028", SlotRange{
			FirstFrame: 1, LastFrame: 1,
			ReferenceImages: 10, ReferenceVideos: 5, ReferenceAudios: 5,
			FramesExcludeReferences: true,
		}, ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true}},
		{"doubao-seedance-2-5-251028", SlotRange{
			FirstFrame: 1, LastFrame: 1,
			ReferenceImages: 30, ReferenceVideos: 10, ReferenceAudios: 10,
			FramesExcludeReferences: true,
		}, ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true}},
		{"doubao-seedance-2-0-fast-260128", SlotRange{
			FirstFrame: 1, LastFrame: 1,
			ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
			FramesExcludeReferences:   true,
			ReferenceAudiosNeedVisual: true,
		}, ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true}},
		{"doubao-seedance-2-0-mini-260128", SlotRange{
			FirstFrame: 1, LastFrame: 1,
			ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
			FramesExcludeReferences:   true,
			ReferenceAudiosNeedVisual: true,
		}, ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true}},
		{"doubao-seedance-2-0-260128", SlotRange{
			FirstFrame: 1, LastFrame: 1,
			ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
			FramesExcludeReferences:   true,
			ReferenceAudiosNeedVisual: true,
		}, ParamSet{Watermark: true, GenerateAudio: true, SmartDuration: true}},
	}
	for _, tc := range cases {
		capability, listed := ArkModelCapability(tc.model)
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
		if capability.Params.Seed || capability.Params.NegativePrompt || capability.Params.HDR {
			t.Errorf("%q declares a knob its page never had", tc.model)
		}
	}

	// The exclusivity and the audio-alone rule, through the shared judge:
	// frames beside references refuse on both series with the one
	// sentence, audios alone refuse only on the 2.0 rows, and the same
	// rows take their audios beside a reference image.
	two5, _ := ArkModelCapability("doubao-seedance-2-5-251028")
	two0, _ := ArkModelCapability("doubao-seedance-2-0-260128")
	framesAndRefs := &CreateRequest{
		LastFrame:       &FrameRef{ImageURL: "https://example.test/last.png"},
		ReferenceImages: []ImageRef{{ImageURL: "https://example.test/r.png"}},
	}
	for _, tc := range []struct {
		name       string
		capability ModelCapability
	}{
		{"2.5", two5}, {"2.0", two0},
	} {
		if reason, ok := tc.capability.SlotRefusal("m", framesAndRefs); ok ||
			reason != "m takes first or last frames or reference media, not both in one submit" {
			t.Errorf("%s exclusivity verdict = %q,%v", tc.name, reason, ok)
		}
	}
	audiosAlone := &CreateRequest{ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/a.wav"}}}
	if _, ok := two5.SlotRefusal("m", audiosAlone); !ok {
		t.Error("the 2.5 series takes audios alone")
	}
	if reason, ok := two0.SlotRefusal("m", audiosAlone); ok ||
		reason != "m takes reference audios only beside a reference image or video; audios alone are not an input it accepts" {
		t.Errorf("audios-alone verdict = %q,%v", reason, ok)
	}
	audiosBesideImage := &CreateRequest{
		ReferenceImages: []ImageRef{{ImageURL: "https://example.test/r.png"}},
		ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/a.wav"}},
	}
	if _, ok := two0.SlotRefusal("m", audiosBesideImage); !ok {
		t.Error("the 2.0 row takes audios beside a reference image")
	}
}

// TestArkSubmitSlotMedia pins the content[] slot assembly: the roles in
// the order the vendor's page lists its media types, a URL verbatim and
// an upload as a data URI — the first-frame slot's own encoding
// precedent, now for every slot but the reference clips, which carry no
// upload channel at all.
func TestArkSubmitSlotMedia(t *testing.T) {
	body, err := EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Duration: 8,
		LastFrame: &FrameRef{ImageURL: "https://example.test/last.png"},
		ReferenceImages: []ImageRef{
			{ImageURL: "https://example.test/ref1.png"},
			{File: &File{ContentType: "image/png", Data: []byte("abc")}},
		},
		ReferenceVideos: []VideoRef{{VideoURL: "https://example.test/ref.mp4"}},
		ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/ref.wav"}},
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := []string{"text", "last_frame", "reference_image", "reference_image", "reference_video", "reference_audio"}
	if got := arkContentRoles(t, body); !slices.Equal(got, want) {
		t.Fatalf("content roles = %v, want %v", got, want)
	}
	var doc struct {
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
		Ratio string `json:"ratio"`
	}
	decodeArkBody(t, body, &doc)
	if doc.Content[2].ImageURL == nil || doc.Content[2].ImageURL.URL != "https://example.test/ref1.png" {
		t.Fatalf("a named URL must ride verbatim: %s", body)
	}
	if doc.Content[3].ImageURL == nil || doc.Content[3].ImageURL.URL != "data:image/png;base64,YWJj" {
		t.Fatalf("an upload must normalize to a data URI: %s", body)
	}
	if doc.Content[4].VideoURL == nil || doc.Content[4].VideoURL.URL != "https://example.test/ref.mp4" {
		t.Fatalf("a reference clip rides its URL: %s", body)
	}
	if doc.Content[5].AudioURL == nil || doc.Content[5].AudioURL.URL != "https://example.test/ref.wav" {
		t.Fatalf("a reference audio rides its URL: %s", body)
	}
	if doc.Ratio != "" {
		t.Fatalf("a submit whose visual media decides the aspect must not state a ratio: %s", body)
	}

	// Empty elements carry nothing and ride nowhere: the same
	// present-but-empty reading the gates count with.
	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Duration: 8,
		LastFrame:       &FrameRef{},
		ReferenceImages: []ImageRef{{}, {ImageURL: "https://example.test/ref.png"}},
	})
	if err != nil {
		t.Fatalf("encode empties: %v", err)
	}
	if got := arkContentRoles(t, body); !slices.Equal(got, []string{"text", "reference_image"}) {
		t.Fatalf("empty slot elements must be left out, got %v", got)
	}

	// Audio alone decides no aspect: an audio-only submit still states
	// the ratio the caller chose.
	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 8,
		ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/ref.wav"}},
	})
	if err != nil {
		t.Fatalf("encode audio-only: %v", err)
	}
	decodeArkBody(t, body, &doc)
	if doc.Ratio != "16:9" {
		t.Fatalf("an audio-only submit must state the ratio, got %q (%s)", doc.Ratio, body)
	}
	if got := arkContentRoles(t, body); !slices.Equal(got, []string{"text", "reference_audio"}) {
		t.Fatalf("audio-only content = %v", got)
	}

	// The first-and-last-frame shape in full assembly: the first frame
	// rides its standing channel, the tail frame the named slot, both
	// image_url items with their roles, and no ratio — the frames decide
	// the aspect together.
	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 8,
		RefURL:    "https://example.test/first.png",
		LastFrame: &FrameRef{ImageURL: "https://example.test/last.png"},
	})
	if err != nil {
		t.Fatalf("encode first-and-last: %v", err)
	}
	if got := arkContentRoles(t, body); !slices.Equal(got, []string{"text", "first_frame", "last_frame"}) {
		t.Fatalf("first-and-last content roles = %v (%s)", got, body)
	}
	var frames struct {
		Content []struct {
			Role     string `json:"role"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
		Ratio string `json:"ratio"`
	}
	decodeArkBody(t, body, &frames)
	if len(frames.Content) != 3 || frames.Content[1].ImageURL == nil || frames.Content[1].ImageURL.URL != "https://example.test/first.png" ||
		frames.Content[2].ImageURL == nil || frames.Content[2].ImageURL.URL != "https://example.test/last.png" {
		t.Fatalf("the two image_url items must ride their frames in order: %s", body)
	}
	if frames.Ratio != "" {
		t.Fatalf("a first-and-last submit must not state a ratio: %s", body)
	}
}

// TestArkSubmitReferenceVideoForms pins the reference clip's one input
// form: a public URL rides, and the shapes the vendor's clip input
// documents no channel for — an uploaded file, a data URI, an
// asset:// material id — are errors at construction, the backstop
// behind the walk's per-candidate refusal.
func TestArkSubmitReferenceVideoForms(t *testing.T) {
	base := ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Duration: 8,
	}
	body, err := EncodeArkSubmit(ArkSubmitRequest(base))
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if got := arkContentRoles(t, body); !slices.Equal(got, []string{"text"}) {
		t.Fatalf("a text submit carries no media: %v", got)
	}
	for _, tc := range []struct {
		name string
		ref  VideoRef
	}{
		{"an uploaded clip", VideoRef{File: &File{ContentType: "video/mp4", Data: []byte("clip-bytes")}}},
		{"a data URI", VideoRef{VideoURL: "data:video/mp4;base64,Y2xpcA=="}},
		{"an asset id", VideoRef{VideoURL: "asset://demo-1"}},
	} {
		req := base
		req.ReferenceVideos = []VideoRef{tc.ref}
		if _, err := EncodeArkSubmit(req); err == nil {
			t.Errorf("%s must refuse at construction", tc.name)
		}
	}
	// The walk's own judge answers the same sentence per candidate, and
	// a present-but-empty clip slot judges nothing.
	model := "doubao-seedance-2-5-251028"
	if reason, ok := ArkReferenceVideoRefusal(model, []VideoRef{{VideoURL: "https://example.test/ok.mp4"}}); !ok {
		t.Errorf("a public URL must pass, got %q", reason)
	}
	want := model + " takes reference videos only as public URLs: its clip input documents no Base64 form, and an uploaded clip, a data URI, or an asset:// material id is a shape this gateway cannot hand over"
	if reason, ok := ArkReferenceVideoRefusal(model, []VideoRef{{VideoURL: "asset://demo-1"}}); ok || reason != want {
		t.Errorf("asset verdict = %q,%v", reason, ok)
	}
	if reason, ok := ArkReferenceVideoRefusal(model, []VideoRef{{}}); !ok {
		t.Errorf("a present-but-empty clip slot is no slot, got %q", reason)
	}
}

// TestArkSubmitParameters pins the parameter three-states: the watermark
// keeps the standing false unless the caller chose true, and
// generate_audio forwards exactly the one value the upstream default
// does not already say — on the listed rows, whose pages document both
// knobs, while an unlisted name keeps every standing default.
func TestArkSubmitParameters(t *testing.T) {
	flag := func(v bool) *bool { return &v }
	base := ArkSubmitRequest{Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 4}
	knobs := func(t *testing.T, req ArkSubmitRequest) (watermark *bool, generateAudio *bool, body []byte) {
		t.Helper()
		body, err := EncodeArkSubmit(req)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		var doc struct {
			Watermark     *bool `json:"watermark"`
			GenerateAudio *bool `json:"generate_audio"`
		}
		decodeArkBody(t, body, &doc)
		return doc.Watermark, doc.GenerateAudio, body
	}

	watermark, generateAudio, body := knobs(t, base)
	if watermark == nil || *watermark {
		t.Fatalf("the standing watermark false must ride the wire: %s", body)
	}
	if generateAudio != nil {
		t.Fatalf("an omitted generate_audio must stay absent: %s", body)
	}

	req := base
	req.Watermark = flag(false)
	watermark, _, body = knobs(t, req)
	if watermark == nil || *watermark {
		t.Fatalf("an explicit watermark false rides the standing false: %s", body)
	}

	req = base
	req.Watermark = flag(true)
	watermark, _, body = knobs(t, req)
	if watermark == nil || !*watermark {
		t.Fatalf("an explicit watermark true must ride true: %s", body)
	}

	req = base
	req.GenerateAudio = flag(true)
	_, generateAudio, body = knobs(t, req)
	if generateAudio != nil {
		t.Fatalf("an explicit generate_audio true rides silent exactly as an omitted one: %s", body)
	}

	req = base
	req.GenerateAudio = flag(false)
	_, generateAudio, body = knobs(t, req)
	if generateAudio == nil || *generateAudio {
		t.Fatalf("generate_audio false must forward as generate_audio=false: %s", body)
	}

	// The 2.0 rows take the smart-duration sentinel the same as the 2.5
	// ones: their page's duration rules admit -1 alongside [4, 15], so
	// the wire carries the sentinel verbatim.
	smart := ArkSubmitRequest{Model: "doubao-seedance-2-0-260128", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: -1}
	body, err := EncodeArkSubmit(smart)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var doc struct {
		Duration int `json:"duration"`
	}
	decodeArkBody(t, body, &doc)
	if doc.Duration != -1 {
		t.Fatalf("the 2.0 wire must carry the smart-duration sentinel verbatim, got %d: %s", doc.Duration, body)
	}

	// An unlisted name — an inference endpoint id — keeps every standing
	// default: its rows document no knobs, so a caller's choice stays
	// off the wire (the walk refused such a request before this build).
	req = ArkSubmitRequest{Model: "ep-20260101111111", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 4, Watermark: flag(true), GenerateAudio: flag(false)}
	watermark, generateAudio, body = knobs(t, req)
	if watermark == nil || *watermark {
		t.Fatalf("an unlisted row keeps the standing watermark false, got %s", body)
	}
	if generateAudio != nil {
		t.Fatalf("an unlisted row must not grow a generate_audio knob: %s", body)
	}
}

// TestArkSmartDuration pins the sentinel on the ark rows: every series
// documents it — the ask rides verbatim and the range gate admits it —
// and the reservation for a sentinel ask prices the row's own longest
// documented clip, thirty seconds on a 2.5 row and fifteen on a 2.0
// one.
func TestArkSmartDuration(t *testing.T) {
	body, err := EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-5-251028", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: -1,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var doc struct {
		Duration int `json:"duration"`
	}
	decodeArkBody(t, body, &doc)
	if doc.Duration != -1 {
		t.Fatalf("the sentinel must ride verbatim, got %d", doc.Duration)
	}

	two5, _ := ArkModelCapability("doubao-seedance-2-5-251028")
	if !two5.SupportsSmartDuration() {
		t.Fatal("the 2.5 series documents the smart duration")
	}
	if _, ok := two5.RangeRefusal("doubao-seedance-2-5-251028", "720P", -1, false); !ok {
		t.Error("the 2.5 series' range must admit the sentinel")
	}
	if got := two5.ReserveSeconds(-1); got != 30 {
		t.Errorf("the 2.5 reservation basis = %d, want the row's longest clip 30", got)
	}
	for _, model := range []string{
		"doubao-seedance-2-0-260128", "doubao-seedance-2-0-fast-260128", "doubao-seedance-2-0-mini-260128",
	} {
		capability, _ := ArkModelCapability(model)
		if !capability.SupportsSmartDuration() {
			t.Errorf("%q documents the smart duration: its page's duration rules admit -1 beside [4, 15]", model)
		}
		if _, ok := capability.RangeRefusal(model, Tier720P, -1, false); !ok {
			t.Errorf("%q range gate must admit the sentinel", model)
		}
		if got := capability.ReserveSeconds(-1); got != 15 {
			t.Errorf("%q reservation basis = %d, want the row's longest clip 15", model, got)
		}
	}
}

// TestArkSubmitBaselineGolden freezes the ark wire shape byte for byte:
// a listed row carrying none of the new vocabulary submits exactly what
// it always did — text-only with its stated ratio, referenced with the
// first_frame item and no ratio — and an unlisted endpoint id with every
// new field set on the request submits the same referenced body, so a
// slot or a knob sneaking past the row's declared sets fails here
// instead of reaching an upstream.
func TestArkSubmitBaselineGolden(t *testing.T) {
	flag := func(v bool) *bool { return &v }
	body, err := EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-0-260128", Prompt: "p", Resolution: "720p", Ratio: "16:9", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := `{"content":[{"text":"p","type":"text"}],"duration":4,"model":"doubao-seedance-2-0-260128","ratio":"16:9","resolution":"720p","watermark":false}`
	if string(body) != want {
		t.Fatalf("the text-only body drifted:\n got %s\nwant %s", body, want)
	}

	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "doubao-seedance-2-0-260128", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL: "data:image/png;base64,QUJD",
	})
	if err != nil {
		t.Fatalf("encode referenced: %v", err)
	}
	want = `{"content":[{"text":"p","type":"text"},{"image_url":{"url":"data:image/png;base64,QUJD"},"role":"first_frame","type":"image_url"}],"duration":4,"model":"doubao-seedance-2-0-260128","resolution":"720p","watermark":false}`
	if string(body) != want {
		t.Fatalf("the referenced body drifted:\n got %s\nwant %s", body, want)
	}

	// The unlisted endpoint id carries none of the new vocabulary: its
	// slots ride nowhere and its knobs keep the standing defaults, even
	// with every new field set on the request.
	body, err = EncodeArkSubmit(ArkSubmitRequest{
		Model: "ep-20260101111111", Prompt: "p", Resolution: "720p", Duration: 4,
		RefURL:          "data:image/png;base64,QUJD",
		LastFrame:       &FrameRef{ImageURL: "https://example.test/last.png"},
		ReferenceImages: []ImageRef{{ImageURL: "https://example.test/ref.png"}},
		ReferenceVideos: []VideoRef{{VideoURL: "https://example.test/ref.mp4"}},
		ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/ref.wav"}},
		Watermark:       flag(true), GenerateAudio: flag(false),
	})
	if err != nil {
		t.Fatalf("encode unlisted: %v", err)
	}
	want = `{"content":[{"text":"p","type":"text"},{"image_url":{"url":"data:image/png;base64,QUJD"},"role":"first_frame","type":"image_url"}],"duration":4,"model":"ep-20260101111111","resolution":"720p","watermark":false}`
	if string(body) != want {
		t.Fatalf("the unlisted body drifted:\n got %s\nwant %s", body, want)
	}
}

// arkContentRoles flattens a submit body's content[] into one word per
// item — the role word a media item carries, the type word a text item
// has no role for — in array order, the order the vendor's page lists
// its media types in.
func arkContentRoles(t *testing.T, body []byte) []string {
	t.Helper()
	var doc struct {
		Content []struct {
			Type string `json:"type"`
			Role string `json:"role"`
		} `json:"content"`
	}
	decodeArkBody(t, body, &doc)
	words := make([]string, 0, len(doc.Content))
	for _, item := range doc.Content {
		if item.Role != "" {
			words = append(words, item.Role)
			continue
		}
		words = append(words, item.Type)
	}
	return words
}

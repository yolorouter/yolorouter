package videos

// Unit pins for the MiniMax half of the video dialect: base detection,
// the model whitelist, the model-dependent size table, the duration
// gate, both submit shapes, and the response parsers. The submit/poll
// round trips are held by the gateway's end-to-end battery.

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIsMiniMaxBase(t *testing.T) {
	if !IsMiniMaxBase("https://api.minimax.cn") {
		t.Error("IsMiniMaxBase(api.minimax.cn) = false, want true")
	}
	if !IsMiniMaxBase("https://api.minimax.cn/v1") {
		t.Error("a base with a path suffix must still detect by host")
	}
	// The docs name one host and no other; a suffix or subdomain match
	// would admit hosts nobody documented.
	for _, base := range []string{
		"https://api.minimaxi.com",
		"https://api.minimax.cn.evil.test",
		"https://minimax.cn",
		"https://example.com/v2/video_generation",
	} {
		if IsMiniMaxBase(base) {
			t.Errorf("IsMiniMaxBase(%q) = true, want false", base)
		}
	}
}

func TestMiniMaxModelSupported(t *testing.T) {
	// The names are spelled out here rather than taken from the constants
	// and the slice under test: a misspelt constant must fail this test,
	// not agree with itself.
	for _, name := range []string{"MiniMax-H3", "MiniMax-H3-Max", "MiniMax-H3-Highspeed", "MiniMax-H3-Lite"} {
		if !MiniMaxModelSupported(name) {
			t.Errorf("MiniMaxModelSupported(%q) = false, want true", name)
		}
	}
	for spelled, constant := range map[string]string{
		"MiniMax-H3-Highspeed": MiniMaxH3HighspeedModel,
		"MiniMax-H3-Lite":      MiniMaxH3LiteModel,
	} {
		if constant != spelled {
			t.Errorf("the exported constant for %q is spelled %q", spelled, constant)
		}
	}
	// The V1 family and every near-miss spelling stay outside: the enum
	// lives in the request body and the upstream would refuse them.
	for _, name := range []string{
		"MiniMax-Hailuo-2.3", "MiniMax-H3 ", "minimax-h3", "MiniMax-H4",
		"MiniMax-H3-Highspeed ", "minimax-h3-lite", "MiniMax-H3-Pro",
	} {
		if MiniMaxModelSupported(name) {
			t.Errorf("MiniMaxModelSupported(%q) = true, want false", name)
		}
	}
}

// TestMiniMaxCapabilityRows pins the H3 family's declared sets row by
// row: every row documents the same slot range — one frame of each kind,
// nine reference pictures, three reference clips, three reference
// audios, frames and references mutually exclusive — the same two knobs
// and no others, and the input-image terms the pricing page publishes
// per row. The shared judge answers the caps and the exclusivity in its
// own sentences, and the rows take their own knobs and refuse the rest.
func TestMiniMaxCapabilityRows(t *testing.T) {
	wantSlots := SlotRange{
		FirstFrame: 1, LastFrame: 1,
		ReferenceImages: 9, ReferenceVideos: 3, ReferenceAudios: 3,
		FramesExcludeReferences: true,
	}
	wantParams := ParamSet{Watermark: true, GenerateAudio: true}
	for _, model := range []string{"MiniMax-H3", "MiniMax-H3-Max", "MiniMax-H3-Highspeed", "MiniMax-H3-Lite"} {
		capability, listed := MiniMaxModelCapability(model)
		if !listed {
			t.Fatalf("the table must list %q", model)
		}
		if capability.Slots == nil || *capability.Slots != wantSlots {
			t.Fatalf("%q slot range = %v, want %+v", model, capability.Slots, wantSlots)
		}
		if capability.Params == nil || *capability.Params != wantParams {
			t.Fatalf("%q parameter set = %v, want %+v", model, capability.Params, wantParams)
		}
	}

	// The slot judge, on the H3 row: a carried slot inside its cap passes,
	// a passed cap names the number, an unsupported kind names the field.
	h3, _ := MiniMaxModelCapability("MiniMax-H3")
	nine := &CreateRequest{ReferenceImages: []ImageRef{}}
	for i := 0; i < 9; i++ {
		nine.ReferenceImages = append(nine.ReferenceImages, ImageRef{ImageURL: "https://example.test/r.png"})
	}
	if _, ok := h3.SlotRefusal("MiniMax-H3", nine); !ok {
		t.Error("nine reference pictures sit exactly at the documented cap and must pass")
	}
	ten := &CreateRequest{ReferenceImages: append(append([]ImageRef{}, nine.ReferenceImages...), ImageRef{ImageURL: "https://example.test/x.png"})}
	if reason, ok := h3.SlotRefusal("MiniMax-H3", ten); ok ||
		reason != "MiniMax-H3 takes at most 9 reference_images; the request carries 10" {
		t.Errorf("picture cap verdict = %q,%v", reason, ok)
	}
	threeClips := &CreateRequest{ReferenceVideos: []VideoRef{
		{VideoURL: "https://example.test/1.mp4"}, {VideoURL: "https://example.test/2.mp4"}, {VideoURL: "https://example.test/3.mp4"},
	}}
	if _, ok := h3.SlotRefusal("MiniMax-H3", threeClips); !ok {
		t.Error("three reference clips sit at the cap and must pass")
	}
	fourClips := &CreateRequest{ReferenceVideos: append(threeClips.ReferenceVideos, VideoRef{VideoURL: "https://example.test/4.mp4"})}
	if reason, ok := h3.SlotRefusal("MiniMax-H3", fourClips); ok ||
		reason != "MiniMax-H3 takes at most 3 reference_videos; the request carries 4" {
		t.Errorf("clip cap verdict = %q,%v", reason, ok)
	}
	fourAudios := &CreateRequest{ReferenceAudios: []AudioRef{
		{AudioURL: "https://example.test/1.wav"}, {AudioURL: "https://example.test/2.wav"},
		{AudioURL: "https://example.test/3.wav"}, {AudioURL: "https://example.test/4.wav"},
	}}
	if reason, ok := h3.SlotRefusal("MiniMax-H3", fourAudios); ok ||
		reason != "MiniMax-H3 takes at most 3 reference_audios; the request carries 4" {
		t.Errorf("audio cap verdict = %q,%v", reason, ok)
	}
	if reason, ok := h3.SlotRefusal("MiniMax-H3", &CreateRequest{MiddleFrames: []FrameRef{{ImageURL: "https://example.test/m.png"}}}); ok ||
		reason != "MiniMax-H3 takes no middle_frames slot" {
		t.Errorf("middle frame verdict = %q,%v", reason, ok)
	}

	// The exclusivity the create page names outright: frames and
	// references cannot mix in one submit, either way around.
	both := &CreateRequest{
		FirstFrame:      &FrameRef{ImageURL: "https://example.test/first.png"},
		ReferenceImages: []ImageRef{{ImageURL: "https://example.test/r.png"}},
	}
	if reason, ok := h3.SlotRefusal("MiniMax-H3", both); ok ||
		reason != "MiniMax-H3 takes first or last frames or reference media, not both in one submit" {
		t.Errorf("frame-versus-reference verdict = %q,%v", reason, ok)
	}
	both.LastFrame = &FrameRef{ImageURL: "https://example.test/last.png"}
	both.FirstFrame = nil
	if reason, ok := h3.SlotRefusal("MiniMax-H3", both); ok || !strings.Contains(reason, "not both in one submit") {
		t.Errorf("tail-frame-versus-reference verdict = %q,%v", reason, ok)
	}
	if _, ok := h3.SlotRefusal("MiniMax-H3", &CreateRequest{
		FirstFrame: &FrameRef{ImageURL: "https://example.test/first.png"},
		LastFrame:  &FrameRef{ImageURL: "https://example.test/last.png"},
	}); !ok {
		t.Error("first and last frames compose — the first-and-last scene is its own")
	}
	// The audios-alone restriction is another family's sentence: this one
	// takes an audio-only reference submit.
	if _, ok := h3.SlotRefusal("MiniMax-H3", &CreateRequest{ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/a.wav"}}}); !ok {
		t.Error("an audio-only reference submit is one this family accepts")
	}

	// The parameter judge: the two documented knobs pass their own gates,
	// and the knobs no H3 page documents refuse, naming the field.
	flag := func(v bool) *bool { return &v }
	seed := func(v int64) *int64 { return &v }
	text := func(v string) *string { return &v }
	if _, ok := h3.ParamRefusal("MiniMax-H3", &CreateRequest{Watermark: flag(true), GenerateAudio: flag(false)}); !ok {
		t.Error("the H3 rows take the watermark and audio switches")
	}
	if reason, ok := h3.ParamRefusal("MiniMax-H3", &CreateRequest{Seed: seed(42)}); ok ||
		reason != "MiniMax-H3 takes no seed parameter" {
		t.Errorf("seed verdict = %q,%v", reason, ok)
	}
	if reason, ok := h3.ParamRefusal("MiniMax-H3", &CreateRequest{NegativePrompt: text("blurry")}); ok ||
		reason != "MiniMax-H3 takes no negative_prompt parameter" {
		t.Errorf("negative prompt verdict = %q,%v", reason, ok)
	}
	if reason, ok := h3.ParamRefusal("MiniMax-H3", &CreateRequest{HDR: flag(true)}); ok ||
		reason != "MiniMax-H3 takes no hdr parameter" {
		t.Errorf("hdr verdict = %q,%v", reason, ok)
	}
	if reason, ok := h3.RangeRefusal("MiniMax-H3", "720P", -1, false); ok ||
		reason != SmartDurationRefusal("MiniMax-H3") {
		t.Errorf("sentinel verdict = %q,%v", reason, ok)
	}

	// The input-image terms the pricing page publishes per row: the free
	// quota, then the per-image price past it — the same pair the
	// settlement's overage reads.
	for model, want := range map[string]struct {
		quota int
		price float64
	}{
		"MiniMax-H3":           {5, 0.20},
		"MiniMax-H3-Highspeed": {5, 0.20},
		"MiniMax-H3-Lite":      {5, 0.13},
		"MiniMax-H3-Max":       {2, 0.50},
	} {
		quota, price, ok := MiniMaxInputImagePricing(model)
		if !ok || quota != want.quota || price != want.price {
			t.Errorf("MiniMaxInputImagePricing(%q) = %d,%v,%v; want %d,%v", model, quota, price, ok, want.quota, want.price)
		}
	}
	if _, _, ok := MiniMaxInputImagePricing("MiniMax-Hailuo-2.3"); ok {
		t.Error("a name outside the body enum carries no input-image terms")
	}
}

func TestMapMiniMaxSizePerModel(t *testing.T) {
	cases := []struct {
		model, size, res, ratio string
	}{
		{MiniMaxH3Model, "720x1280", "768P", "9:16"},
		{MiniMaxH3Model, "1280x720", "768P", "16:9"},
		// The vendor's large tier is its own word, not the shared spelling.
		{MiniMaxH3Model, "1024x1792", "2K", "9:16"},
		{MiniMaxH3Model, "1792x1024", "2K", "16:9"},
		// H3-Max tops at 768P: its row carries no word for a larger tier.
		{MiniMaxH3MaxModel, "854x480", "480P", "16:9"},
		{MiniMaxH3MaxModel, "720x1280", "768P", "9:16"},
		{MiniMaxH3MaxModel, "1280x720", "768P", "16:9"},
		// The two smaller siblings carry the small tier beside the base
		// word, the same pair H3-Max spells.
		{MiniMaxH3HighspeedModel, "854x480", "480P", "16:9"},
		{MiniMaxH3HighspeedModel, "720x1280", "768P", "9:16"},
		{MiniMaxH3HighspeedModel, "1280x720", "768P", "16:9"},
		{MiniMaxH3LiteModel, "854x480", "480P", "16:9"},
		{MiniMaxH3LiteModel, "720x1280", "768P", "9:16"},
		{MiniMaxH3LiteModel, "1280x720", "768P", "16:9"},
	}
	for _, tc := range cases {
		res, ratio, ok := MapMiniMaxSize(tc.model, tc.size)
		if !ok || res != tc.res || ratio != tc.ratio {
			t.Errorf("MapMiniMaxSize(%q,%q) = %q,%q,%v; want %q,%q", tc.model, tc.size, res, ratio, ok, tc.res, tc.ratio)
		}
	}
	// The rows without a word for a tier map nothing: H3-Max has no large
	// tier, H3 has no small one, the two smaller siblings have neither of
	// the words above their base, and no row has a 4K.
	for _, tc := range []struct{ model, size string }{
		{MiniMaxH3MaxModel, "1024x1792"},
		{MiniMaxH3MaxModel, "3840x2160"},
		{MiniMaxH3Model, "854x480"},
		{MiniMaxH3Model, "3840x2160"},
		{MiniMaxH3HighspeedModel, "1024x1792"},
		{MiniMaxH3HighspeedModel, "3840x2160"},
		{MiniMaxH3LiteModel, "1024x1792"},
		{MiniMaxH3LiteModel, "3840x2160"},
	} {
		if _, _, ok := MapMiniMaxSize(tc.model, tc.size); ok {
			t.Errorf("MapMiniMaxSize(%q,%q) must not map", tc.model, tc.size)
		}
	}
	for _, size := range []string{"", "1280X720"} {
		if _, _, ok := MapMiniMaxSize(MiniMaxH3Model, size); ok {
			t.Errorf("MapMiniMaxSize(%q) must not map", size)
		}
	}
	// A model outside the enum maps nothing — the gate answers first,
	// and the map must not invent a word for a name the upstream would
	// refuse.
	if _, _, ok := MapMiniMaxSize("MiniMax-Hailuo-2.3", "720x1280"); ok {
		t.Error("MapMiniMaxSize must not map for a model outside the enum")
	}
}

func TestMiniMaxSecondsRange(t *testing.T) {
	// H3 and its two smaller siblings generate 4..15; H3-Max 5..15 — the
	// edges and one step past them are the whole judgment, read off the
	// table the per-candidate gate judges by (ModelCapability.SupportsSeconds).
	accepts := func(model string, seconds int) bool {
		capability, listed := MiniMaxModelCapability(model)
		if !listed {
			t.Fatalf("the table must list %s", model)
		}
		return capability.SupportsSeconds(seconds)
	}
	for _, seconds := range []int{4, 8, 12, 15} {
		if !accepts(MiniMaxH3Model, seconds) {
			t.Errorf("H3 must accept %d seconds", seconds)
		}
	}
	for _, seconds := range []int{3, 16} {
		if accepts(MiniMaxH3Model, seconds) {
			t.Errorf("H3 must refuse %d seconds", seconds)
		}
	}
	for _, model := range []string{MiniMaxH3HighspeedModel, MiniMaxH3LiteModel} {
		for _, seconds := range []int{4, 8, 12, 15} {
			if !accepts(model, seconds) {
				t.Errorf("%s must accept %d seconds", model, seconds)
			}
		}
		for _, seconds := range []int{3, 16} {
			if accepts(model, seconds) {
				t.Errorf("%s must refuse %d seconds", model, seconds)
			}
		}
	}
	if accepts(MiniMaxH3MaxModel, 4) {
		t.Error("H3-Max must refuse 4 seconds — its documented floor is 5")
	}
	for _, seconds := range []int{5, 8, 12, 15} {
		if !accepts(MiniMaxH3MaxModel, seconds) {
			t.Errorf("H3-Max must accept %d seconds", seconds)
		}
	}
	if accepts(MiniMaxH3MaxModel, 16) {
		t.Error("H3-Max must refuse 16 seconds")
	}
	// A name the table does not list has no range to read: the name gate
	// refuses it locally before any seconds are judged.
	if _, listed := MiniMaxModelCapability("MiniMax-Hailuo-2.3"); listed {
		t.Error("a name outside the enum must not be listed")
	}
}

func TestEncodeMiniMaxSubmitShapes(t *testing.T) {
	// Text-only: the required text item, the required resolution and
	// duration, the ratio stated, and no watermark knob anywhere — off
	// is the default and the stance.
	body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: MiniMaxH3Model, Prompt: "p", Resolution: "768P", Ratio: "16:9", Duration: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got["ratio"] != "16:9" {
		t.Errorf("text submit must state the ratio, got %v", got["ratio"])
	}
	if _, exists := got["aigc_watermark"]; exists {
		t.Error("aigc_watermark must be omitted, not stated")
	}
	content := got["content"].([]any)
	if len(content) != 1 || content[0].(map[string]any)["type"] != "text" {
		t.Errorf("text submit content = %v, want one text item", content)
	}

	// Image-referenced: the image rides as an image_url item with the
	// first_frame role, and no ratio key exists — the upstream forces
	// adaptive there and states other values are ignored.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: MiniMaxH3MaxModel, Prompt: "p", Resolution: "768P", Duration: 5,
		RefURL: "https://example.com/frame.png",
	})
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]any{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if _, exists := got["ratio"]; exists {
		t.Error("image submit must not state a ratio")
	}
	content = got["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("image submit content has %d items, want 2", len(content))
	}
	image := content[1].(map[string]any)
	if image["type"] != "image_url" || image["role"] != "first_frame" {
		t.Errorf("image item = %v, want image_url with first_frame role", image)
	}
	if image["image_url"].(map[string]any)["url"] != "https://example.com/frame.png" {
		t.Errorf("image url not carried verbatim: %v", image)
	}

	// A caller's uppercase data-URI media type is normalized to the
	// lowercase token the upstream documents; the payload is untouched.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: MiniMaxH3Model, Prompt: "p", Resolution: "768P", Duration: 4,
		RefURL: "data:image/PNG;base64,QUJD",
	})
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]any{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	image = got["content"].([]any)[1].(map[string]any)
	if url := image["image_url"].(map[string]any)["url"]; url != "data:image/png;base64,QUJD" {
		t.Errorf("data URI media type not lowercased: %q", url)
	}

	// Uploaded bytes with no content type ride as the shared data-URI
	// builder's sniffed type.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: MiniMaxH3Model, Prompt: "p", Resolution: "768P", Duration: 4,
		RefData: []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'},
	})
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]any{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	image = got["content"].([]any)[1].(map[string]any)
	if url := image["image_url"].(map[string]any)["url"]; url != "data:image/png;base64,iVBORw0KGgo=" {
		t.Errorf("sniffed data URI = %q", url)
	}

	// An upload that states its own content type is trusted with it —
	// the same trust the ark and dashscope halves place in the part's
	// header, sniffing only when the header is absent or generic.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: MiniMaxH3Model, Prompt: "p", Resolution: "768P", Duration: 4,
		RefData:        []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'},
		RefContentType: "image/webp",
	})
	if err != nil {
		t.Fatal(err)
	}
	got = map[string]any{}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	image = got["content"].([]any)[1].(map[string]any)
	if url := image["image_url"].(map[string]any)["url"]; url != "data:image/webp;base64,iVBORw0KGgo=" {
		t.Errorf("declared upload content type must be honored, got %q", url)
	}

	// Every enumerated name encodes, and the model field rides verbatim —
	// the body enum is exactly the list the name gate holds. The names are
	// spelled out rather than read off the slice, so a misspelt entry
	// cannot vouch for itself.
	for _, name := range []string{"MiniMax-H3", "MiniMax-H3-Max", "MiniMax-H3-Highspeed", "MiniMax-H3-Lite"} {
		body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
			Model: name, Prompt: "p", Resolution: "480P", Ratio: "16:9", Duration: 4,
		})
		if err != nil {
			t.Errorf("encode must accept %q: %v", name, err)
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatalf("decode %q body: %v", name, err)
		}
		if doc["model"] != name {
			t.Errorf("the model field must ride verbatim, got %v, want %q", doc["model"], name)
		}
	}

	if _, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{Model: "MiniMax-Hailuo-2.3"}); err == nil {
		t.Error("encode must refuse a model outside the whitelist")
	}
}

// TestMiniMaxSubmitReferenceSlots drives the named slots through the
// encoder: the tail frame and the three reference kinds ride content[]
// items with the official type and role words, in the order the page
// lists its media types; a data URI keeps the first-frame slot's own
// lowercase-media-type normalization on every slot; an upload rides the
// shared data-URI builder; a present-but-empty slot is no slot; and a
// media-carrying submit omits the ratio the text-only scene states.
func TestMiniMaxSubmitReferenceSlots(t *testing.T) {
	decode := func(t *testing.T, body []byte) map[string]any {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatalf("decode submit body: %v (%s)", err, body)
		}
		return doc
	}
	contentOf := func(doc map[string]any) []map[string]any {
		t.Helper()
		raw, _ := json.Marshal(doc["content"])
		var items []map[string]any
		if err := json.Unmarshal(raw, &items); err != nil {
			t.Fatalf("content is not an item array: %s", raw)
		}
		return items
	}

	// The first-and-last scene: the tail frame rides after the first, both
	// as image_url items with their roles, and no ratio rides — the media
	// decides the aspect.
	body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Duration: 4, Ratio: "16:9",
		RefURL:    "https://example.test/first.png",
		LastFrame: &FrameRef{ImageURL: "https://example.test/last.png"},
	})
	if err != nil {
		t.Fatalf("encode frames: %v", err)
	}
	items := contentOf(decode(t, body))
	if len(items) != 3 {
		t.Fatalf("the frame submit carries %d items, want text plus two frames: %s", len(items), body)
	}
	if items[1]["role"] != "first_frame" || items[2]["role"] != "last_frame" ||
		items[1]["type"] != "image_url" || items[2]["type"] != "image_url" {
		t.Fatalf("frame items wrong: %v", items)
	}
	if url := items[2]["image_url"].(map[string]any)["url"]; url != "https://example.test/last.png" {
		t.Fatalf("the tail frame must ride verbatim, got %v", url)
	}
	if _, has := decode(t, body)["ratio"]; has {
		t.Fatalf("a media submit must not state a ratio: %s", body)
	}

	// The multimodal-reference scene: the three kinds compose in the page's
	// own order — pictures, then clips, then audios — under their roles.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Duration: 4,
		ReferenceImages: []ImageRef{
			{ImageURL: "https://example.test/1.png"}, {ImageURL: "https://example.test/2.png"},
		},
		ReferenceVideos: []VideoRef{{VideoURL: "https://example.test/ref.mp4"}},
		ReferenceAudios: []AudioRef{{AudioURL: "https://example.test/ref.wav"}},
	})
	if err != nil {
		t.Fatalf("encode references: %v", err)
	}
	items = contentOf(decode(t, body))
	if len(items) != 5 {
		t.Fatalf("the reference submit carries %d items, want text plus four media: %s", len(items), body)
	}
	wantRoles := []string{"", "reference_image", "reference_image", "reference_video", "reference_audio"}
	wantTypes := []string{"text", "image_url", "image_url", "video_url", "audio_url"}
	for i := range items {
		if i > 0 && items[i]["role"] != wantRoles[i] {
			t.Fatalf("item %d role = %v, want %q: %s", i, items[i]["role"], wantRoles[i], body)
		}
		if items[i]["type"] != wantTypes[i] {
			t.Fatalf("item %d type = %v, want %q: %s", i, items[i]["type"], wantTypes[i], body)
		}
	}
	if url := items[3]["video_url"].(map[string]any)["url"]; url != "https://example.test/ref.mp4" {
		t.Fatalf("the reference clip must ride verbatim, got %v", url)
	}
	if url := items[4]["audio_url"].(map[string]any)["url"]; url != "https://example.test/ref.wav" {
		t.Fatalf("the reference audio must ride verbatim, got %v", url)
	}
	if _, has := decode(t, body)["ratio"]; has {
		t.Fatalf("a reference submit must not state a ratio: %s", body)
	}

	// A caller's uppercase data-URI media type is normalized on a named
	// slot the way the first frame normalizes its own; the payload is
	// untouched.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Duration: 4,
		ReferenceVideos: []VideoRef{{VideoURL: "data:video/MP4;base64,QUJD"}},
	})
	if err != nil {
		t.Fatalf("encode data-uri clip: %v", err)
	}
	items = contentOf(decode(t, body))
	if url := items[1]["video_url"].(map[string]any)["url"]; url != "data:video/mp4;base64,QUJD" {
		t.Fatalf("slot data URI media type not lowercased: %q", url)
	}

	// An uploaded clip and an uploaded audio ride the shared data-URI
	// builder, honoring the slot's own content type.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Duration: 4,
		ReferenceVideos: []VideoRef{{File: &File{Data: []byte("mp4-bytes"), ContentType: "VIDEO/MP4"}}},
		ReferenceAudios: []AudioRef{{File: &File{Data: []byte("wav-bytes"), ContentType: "audio/wav"}}},
	})
	if err != nil {
		t.Fatalf("encode uploads: %v", err)
	}
	items = contentOf(decode(t, body))
	if url := items[1]["video_url"].(map[string]any)["url"]; url != "data:video/mp4;base64,bXA0LWJ5dGVz" {
		t.Fatalf("uploaded clip data URI = %q, want the honored content type lowercased", url)
	}
	if url := items[2]["audio_url"].(map[string]any)["url"]; url != "data:audio/wav;base64,d2F2LWJ5dGVz" {
		t.Fatalf("uploaded audio data URI = %q", url)
	}

	// A present-but-empty slot is no slot: it rides nowhere, the same
	// content reading the gates count with.
	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Ratio: "16:9", Duration: 4,
		LastFrame:       &FrameRef{},
		ReferenceImages: []ImageRef{{}},
		ReferenceVideos: []VideoRef{{File: nil}},
		ReferenceAudios: []AudioRef{{AudioURL: ""}},
	})
	if err != nil {
		t.Fatalf("encode empty slots: %v", err)
	}
	items = contentOf(decode(t, body))
	if len(items) != 1 || items[0]["type"] != "text" {
		t.Fatalf("empty slots must ride nowhere: %s", body)
	}
	if got := decode(t, body)["ratio"]; got != "16:9" {
		t.Fatalf("a submit carrying no media is the text scene and must state the ratio, got %v", got)
	}
}

// TestMiniMaxSubmitLiteReferenceRatio pins the one media scene that still
// states a ratio. The create page's ratio section makes the reference
// scene's ratio optional at the adaptive default, then excepts the Lite
// row on its own: it takes no adaptive ratio and asks for a concrete one.
// So a Lite reference submit carries the concrete ratio the size fold
// answered (720x1280 folds to 9:16, the same fold the text scene submits),
// while the base model's identical submit and the Lite frame submit keep
// the adaptive silence the page states for them.
func TestMiniMaxSubmitLiteReferenceRatio(t *testing.T) {
	// The fold rides the same mapping a submit walks, so the pin holds the
	// whole chain: the Lite row spells 720x1280's tier 768P and its aspect
	// 9:16.
	resolution, ratio, ok := MapMiniMaxSize(MiniMaxH3LiteModel, "720x1280")
	if !ok || resolution != "768P" || ratio != "9:16" {
		t.Fatalf("the lite size fold drifted: resolution=%q ratio=%q ok=%v", resolution, ratio, ok)
	}

	t.Run("the lite reference submit states the folded ratio", func(t *testing.T) {
		body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
			Model: MiniMaxH3LiteModel, Prompt: "p", Resolution: resolution, Ratio: ratio, Duration: 4,
			ReferenceImages: []ImageRef{{ImageURL: "https://example.test/ref.png"}},
		})
		if err != nil {
			t.Fatalf("encode lite reference: %v", err)
		}
		if !strings.Contains(string(body), `"ratio":"9:16"`) {
			t.Fatalf("a lite reference submit must state the concrete ratio the page requires: %s", body)
		}
	})

	t.Run("the base model's same reference submit keeps the adaptive silence", func(t *testing.T) {
		body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
			Model: MiniMaxH3Model, Prompt: "p", Resolution: "768P", Ratio: "9:16", Duration: 4,
			ReferenceImages: []ImageRef{{ImageURL: "https://example.test/ref.png"}},
		})
		if err != nil {
			t.Fatalf("encode base reference: %v", err)
		}
		if strings.Contains(string(body), `"ratio"`) {
			t.Fatalf("a base reference submit must not state a ratio — adaptive is the default there: %s", body)
		}
	})

	t.Run("the lite frame submit keeps the adaptive silence", func(t *testing.T) {
		body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
			Model: MiniMaxH3LiteModel, Prompt: "p", Resolution: "768P", Ratio: "9:16", Duration: 4,
			RefURL: "https://example.test/first.png",
		})
		if err != nil {
			t.Fatalf("encode lite frame: %v", err)
		}
		if strings.Contains(string(body), `"ratio"`) {
			t.Fatalf("a lite frame submit must not state a ratio — the page fixes the image scene at adaptive: %s", body)
		}
	})
}

// TestMiniMaxSubmitKnobs drives the two parameters: an explicit
// aigc_watermark true and an explicit generate_audio false are the two
// choices the standing bodies never made, and they ride the wire exactly
// under those names; false, true-the-default, and omitted all keep the
// keys out — the starting bodies, byte for byte.
func TestMiniMaxSubmitKnobs(t *testing.T) {
	flag := func(v bool) *bool { return &v }
	base := MiniMaxSubmitRequest{Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Duration: 4, Ratio: "16:9"}

	body, err := EncodeMiniMaxSubmit(base)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if _, has := doc["aigc_watermark"]; has {
		t.Fatalf("an omitted watermark knob must keep the key out: %s", body)
	}
	if _, has := doc["generate_audio"]; has {
		t.Fatalf("an omitted audio knob must keep the key out: %s", body)
	}

	base.Watermark, base.GenerateAudio = flag(true), flag(false)
	body, err = EncodeMiniMaxSubmit(base)
	if err != nil {
		t.Fatal(err)
	}
	doc = map[string]any{}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["aigc_watermark"] != true {
		t.Fatalf("watermark true must ride aigc_watermark: %s", body)
	}
	if doc["generate_audio"] != false {
		t.Fatalf("generate_audio false must ride the wire: %s", body)
	}

	base.Watermark, base.GenerateAudio = flag(false), flag(true)
	body, err = EncodeMiniMaxSubmit(base)
	if err != nil {
		t.Fatal(err)
	}
	doc = map[string]any{}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if _, has := doc["aigc_watermark"]; has {
		t.Fatalf("watermark false is the standing stance and must keep the key out: %s", body)
	}
	if _, has := doc["generate_audio"]; has {
		t.Fatalf("an explicit true is the default's restatement and must keep the key out: %s", body)
	}
}

// TestMiniMaxSubmitBaselineGolden freezes the minimax wire shape byte for
// byte: a listed row carrying none of the new vocabulary submits exactly
// what it always did — text-only with its stated ratio and no knob
// anywhere, referenced with the first_frame item, no ratio, and no knob —
// so a slot or a knob sneaking into the starting bodies fails here
// instead of reaching an upstream.
func TestMiniMaxSubmitBaselineGolden(t *testing.T) {
	body, err := EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3", Prompt: "p", Resolution: "768P", Ratio: "16:9", Duration: 4,
	})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := `{"content":[{"text":"p","type":"text"}],"duration":4,"model":"MiniMax-H3","ratio":"16:9","resolution":"768P"}`
	if string(body) != want {
		t.Fatalf("the text-only body drifted:\n got %s\nwant %s", body, want)
	}

	body, err = EncodeMiniMaxSubmit(MiniMaxSubmitRequest{
		Model: "MiniMax-H3-Max", Prompt: "p", Resolution: "768P", Duration: 5,
		RefURL: "data:image/png;base64,QUJD",
	})
	if err != nil {
		t.Fatalf("encode referenced: %v", err)
	}
	want = `{"content":[{"text":"p","type":"text"},{"image_url":{"url":"data:image/png;base64,QUJD"},"role":"first_frame","type":"image_url"}],"duration":5,"model":"MiniMax-H3-Max","resolution":"768P"}`
	if string(body) != want {
		t.Fatalf("the referenced body drifted:\n got %s\nwant %s", body, want)
	}
}

func TestMiniMaxTaskRoute(t *testing.T) {
	if got := MiniMaxTaskRoute("424010985738629"); got != "/v2/query/video_generation/424010985738629" {
		t.Errorf("MiniMaxTaskRoute = %q", got)
	}
}

func TestParseMiniMaxSubmitResponse(t *testing.T) {
	id, err := ParseMiniMaxSubmitResponse([]byte(`{"task_id":"424010985738629"}`))
	if err != nil || id != "424010985738629" {
		t.Errorf("parse = %q,%v", id, err)
	}
	if _, err := ParseMiniMaxSubmitResponse([]byte(`{}`)); err == nil {
		t.Error("a body without a task id must be an error")
	}
	if _, err := ParseMiniMaxSubmitResponse([]byte(`not json`)); err == nil {
		t.Error("a non-JSON body must be an error")
	}
}

func TestParseMiniMaxTaskResponseVocabulary(t *testing.T) {
	// Completed with usage: the stated output seconds are the billable
	// ones, and the video URL rides on the content object.
	body := []byte(`{"task":{"id":"1","model":"MiniMax-H3","status":"succeeded","content":{"url":"https://cdn.example.test/v.mp4"},"resolution":"2K","duration":5,"usage":{"total_seconds":5,"input_seconds":0,"output_seconds":5,"input_image_count":0},"ratio":"16:9","task_type":"generation","modality":"video"}}`)
	obs, err := ParseMiniMaxTaskResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != StatusCompleted || obs.VideoURL != "https://cdn.example.test/v.mp4" || obs.UsageSecs != 5 {
		t.Errorf("completed observation = %+v", obs)
	}

	// Completed with an empty usage object: the task's own duration echo
	// answers — the fallback the other dialects take from the task row,
	// read from this body because the echo rides beside the usage.
	body = []byte(`{"task":{"id":"1","status":"succeeded","content":{"url":"u"},"duration":8,"usage":{}}}`)
	obs, err = ParseMiniMaxTaskResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if obs.UsageSecs != 8 {
		t.Errorf("usage fallback = %d, want the duration echo 8", obs.UsageSecs)
	}

	// Failed with the vendor's error face.
	body = []byte(`{"task":{"id":"1","status":"failed","error":{"code":"1026","message":"video description contains sensitive content"},"duration":5,"usage":{}}}`)
	obs, err = ParseMiniMaxTaskResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != StatusFailed || obs.ErrorCode != "1026" || obs.ErrorMessage != "video description contains sensitive content" {
		t.Errorf("failed observation = %+v", obs)
	}

	// Failed without an error face keeps a code the caller can branch on.
	obs, err = ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"1","status":"failed"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if obs.ErrorCode != "minimax_task_failed" {
		t.Errorf("faceless failed code = %q", obs.ErrorCode)
	}

	// A completion without its clip URL cannot be acted on: a parse
	// error, never a billable completion.
	if _, err := ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"1","status":"succeeded","duration":5,"usage":{"output_seconds":5}}}`)); err == nil {
		t.Error("a succeeded task with no content url must be a parse error")
	}

	// The vendor can say cancelled; the internal vocabulary keeps it and
	// the wire renders it as a failure with the task_cancelled code.
	obs, err = ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"1","status":"cancelled"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != StatusCancelled {
		t.Errorf("cancelled status = %q, want the internal cancelled", obs.Status)
	}
	if wire, errCode := MapWireStatus(obs.Status); wire != WireFailed || errCode != ErrCodeTaskCancelled {
		t.Errorf("cancelled wire rendering = %q,%q", wire, errCode)
	}

	// Non-terminal statuses and a word outside the vocabulary.
	for _, tc := range []struct{ word, want string }{
		{"queued", StatusPending}, {"running", StatusProcessing},
	} {
		obs, err := ParseMiniMaxTaskResponse([]byte(`{"task":{"status":"` + tc.word + `"}}`))
		if err != nil || obs.Status != tc.want {
			t.Errorf("status %q = %q,%v; want %q", tc.word, obs.Status, err, tc.want)
		}
	}
	if _, err := ParseMiniMaxTaskResponse([]byte(`{"task":{"status":"Success"}}`)); err == nil {
		t.Error("the V1 capital-S spelling must be outside the V2 vocabulary")
	}
}

func TestMiniMaxMillis(t *testing.T) {
	// The stated output seconds land at millisecond precision.
	body := []byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":8,"usage":{"total_seconds":8,"input_seconds":0,"output_seconds":8,"input_image_count":0}}}`)
	obs, err := ParseMiniMaxTaskResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	if obs.Status != StatusCompleted || obs.VideoURL != "u" {
		t.Fatalf("completed observation = %+v", obs)
	}
	if obs.UsageSecs != 8 || obs.UsageMs == nil || *obs.UsageMs != 8000 {
		t.Fatalf("usage = %ds/%vms, want 8s/8000ms", obs.UsageSecs, obs.UsageMs)
	}

	// An empty usage object: the task object's own duration echo answers,
	// at the same precision.
	obs, err = ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":6,"usage":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if obs.UsageSecs != 6 || obs.UsageMs == nil || *obs.UsageMs != 6000 {
		t.Fatalf("echo usage = %ds/%vms, want 6s/6000ms", obs.UsageSecs, obs.UsageMs)
	}

	// A task that carried reference clips meters its input: the billable
	// seconds read total_seconds — input plus output, the query page's own
	// equation — and the input figures ride beside them for the
	// settlement's input-side reading.
	obs, err = ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":6,"usage":{"total_seconds":9,"input_seconds":3,"output_seconds":6,"input_image_count":6}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if obs.UsageSecs != 9 || obs.UsageMs == nil || *obs.UsageMs != 9000 {
		t.Fatalf("reference-clip usage = %ds/%vms, want the 9s total", obs.UsageSecs, obs.UsageMs)
	}
	if obs.InputSeconds != 3 {
		t.Fatalf("input seconds = %d, want 3", obs.InputSeconds)
	}
	if obs.InputImageCount == nil || *obs.InputImageCount != 6 {
		t.Fatalf("input image count = %v, want 6", obs.InputImageCount)
	}

	// No reference media: input_seconds zero and absent alike keep the
	// output_seconds path exactly as it always read, and a stated zero
	// picture count is a zero, not an absence.
	obs, err = ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":6,"usage":{"total_seconds":6,"input_seconds":0,"output_seconds":6,"input_image_count":0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if obs.UsageSecs != 6 || obs.InputSeconds != 0 || obs.InputImageCount == nil || *obs.InputImageCount != 0 {
		t.Fatalf("no-input usage = %ds in=%d images=%v, want the output path", obs.UsageSecs, obs.InputSeconds, obs.InputImageCount)
	}
	obs, err = ParseMiniMaxTaskResponse([]byte(`{"task":{"id":"m","status":"succeeded","content":{"url":"u"},"duration":6,"usage":{"output_seconds":6}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if obs.UsageSecs != 6 || obs.InputSeconds != 0 || obs.InputImageCount != nil {
		t.Fatalf("usage without the input fields = %ds in=%d images=%v, want the output path and no count", obs.UsageSecs, obs.InputSeconds, obs.InputImageCount)
	}
}

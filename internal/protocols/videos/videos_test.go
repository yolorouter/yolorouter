package videos

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"reflect"
	"strings"
	"testing"
)

func TestParseCreateRequestJSON(t *testing.T) {
	body := `{"model":"sora-2","prompt":"a calico cat at a piano","seconds":8,"size":"1280x720","input_reference":{"image_url":"https://example.test/cat.png"},"future_knob":true}`
	req, err := ParseCreateRequest("application/json", []byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Model != "sora-2" || req.Prompt != "a calico cat at a piano" {
		t.Fatalf("model/prompt not read: %+v", req)
	}
	if req.Seconds != 8 || req.Size != "1280x720" {
		t.Fatalf("seconds/size not read: %+v", req)
	}
	if req.InputReference == nil || req.InputReference.ImageURL != "https://example.test/cat.png" {
		t.Fatalf("input_reference not read: %+v", req.InputReference)
	}
}

func TestParseCreateRequestJSONDefaultsAndOmissions(t *testing.T) {
	req, err := ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Seconds != 0 || req.Size != "" || req.InputReference != nil {
		t.Fatalf("omitted fields must stay unset, got %+v", req)
	}
}

func TestParseCreateRequestJSONWrongTypeRefused(t *testing.T) {
	if _, err := ParseCreateRequest("application/json", []byte(`{"model":42,"prompt":"p"}`)); err == nil {
		t.Fatal("a non-string model must be a parse error, not a routed request")
	}
}

// The integer-or-integer-string vocabulary: the answer side spells
// seconds as a string, so callers copying the OpenAI examples send
// strings — the door reads the integer or its exact decimal spelling and
// refuses every other shape, the same honesty the wrong-type refusal
// always kept.
func TestParseCreateRequestIntegerOrIntegerString(t *testing.T) {
	req, err := ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p","seconds":"8"}`))
	if err != nil {
		t.Fatalf("a decimal-string seconds must parse: %v", err)
	}
	if req.Seconds != 8 {
		t.Fatalf("seconds = %d, want 8", req.Seconds)
	}
	req, err = ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p","seconds":8}`))
	if err != nil || req.Seconds != 8 {
		t.Fatalf("an integer seconds must parse the same, got %d %v", req.Seconds, err)
	}
	req, err = ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p","seed":"42"}`))
	if err != nil {
		t.Fatalf("a decimal-string seed must parse: %v", err)
	}
	if req.Seed == nil || *req.Seed != 42 {
		t.Fatalf("seed = %v, want 42", req.Seed)
	}
	req, err = ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p","seed":"-1"}`))
	if err != nil {
		t.Fatalf("the sentinel's decimal string must parse: %v", err)
	}
	if req.Seed == nil || *req.Seed != -1 {
		t.Fatalf("seed = %v, want -1", req.Seed)
	}
	for _, body := range []string{
		`{"model":"m","prompt":"p","seconds":"4.5"}`,
		`{"model":"m","prompt":"p","seconds":"abc"}`,
		`{"model":"m","prompt":"p","seconds":4.0}`,
		`{"model":"m","prompt":"p","seconds":"4.0"}`,
		`{"model":"m","prompt":"p","seed":"4.5"}`,
		`{"model":"m","prompt":"p","seed":"4.0"}`,
		`{"model":"m","prompt":"p","seed":"abc"}`,
		`{"model":"m","prompt":"p","seed":4.0}`,
		`{"model":"m","prompt":"p","seconds":"+8"}`,
		`{"model":"m","prompt":"p","seconds":"08"}`,
	} {
		if _, err := ParseCreateRequest("application/json", []byte(body)); err == nil {
			t.Fatalf("a non-integer spelling must stay a parse error: %s", body)
		}
	}
}

func TestCreateRequestParsesNewSlotsAndParams(t *testing.T) {
	body := `{"model":"m","prompt":"p",` +
		`"first_frame":{"image_url":"https://example.test/first.png"},` +
		`"last_frame":{"image_url":"https://example.test/last.png"},` +
		`"middle_frames":[{"image_url":"https://example.test/m1.png"},{"image_url":"https://example.test/m2.png"}],` +
		`"reference_images":[{"image_url":"https://example.test/r1.png"},{"image_url":"https://example.test/r2.png"}],` +
		`"reference_videos":[{"video_url":"https://example.test/r.mp4"}],` +
		`"reference_audios":[{"audio_url":"https://example.test/r.mp3"}],` +
		`"watermark":true,"generate_audio":false,"seed":-1,` +
		`"negative_prompt":"blurry","hdr":true,` +
		`"callback_url":"https://example.test/hook"}`
	req, err := ParseCreateRequest("application/json", []byte(body))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.FirstFrame == nil || req.FirstFrame.ImageURL != "https://example.test/first.png" {
		t.Fatalf("first_frame not read: %+v", req.FirstFrame)
	}
	if req.LastFrame == nil || req.LastFrame.ImageURL != "https://example.test/last.png" {
		t.Fatalf("last_frame not read: %+v", req.LastFrame)
	}
	if len(req.MiddleFrames) != 2 ||
		req.MiddleFrames[0].ImageURL != "https://example.test/m1.png" ||
		req.MiddleFrames[1].ImageURL != "https://example.test/m2.png" {
		t.Fatalf("middle_frames not read in order: %+v", req.MiddleFrames)
	}
	if len(req.ReferenceImages) != 2 || req.ReferenceImages[1].ImageURL != "https://example.test/r2.png" {
		t.Fatalf("reference_images not read: %+v", req.ReferenceImages)
	}
	if len(req.ReferenceVideos) != 1 || req.ReferenceVideos[0].VideoURL != "https://example.test/r.mp4" {
		t.Fatalf("reference_videos not read: %+v", req.ReferenceVideos)
	}
	if len(req.ReferenceAudios) != 1 || req.ReferenceAudios[0].AudioURL != "https://example.test/r.mp3" {
		t.Fatalf("reference_audios not read: %+v", req.ReferenceAudios)
	}
	if req.Watermark == nil || !*req.Watermark {
		t.Fatalf("watermark not read: %+v", req.Watermark)
	}
	if req.GenerateAudio == nil || *req.GenerateAudio {
		t.Fatalf("generate_audio not read: %+v", req.GenerateAudio)
	}
	if req.Seed == nil || *req.Seed != -1 {
		t.Fatalf("seed not read: %+v", req.Seed)
	}
	if req.NegativePrompt == nil || *req.NegativePrompt != "blurry" {
		t.Fatalf("negative_prompt not read: %+v", req.NegativePrompt)
	}
	if req.HDR == nil || !*req.HDR {
		t.Fatalf("hdr not read: %+v", req.HDR)
	}
	if req.CallbackURL == nil || *req.CallbackURL != "https://example.test/hook" {
		t.Fatalf("callback_url not read: %+v", req.CallbackURL)
	}

	// An omitted slot or parameter stays nil — the tri-state the dialects
	// read, where "sent false" and "not sent" must stay apart.
	req, err = ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.FirstFrame != nil || req.LastFrame != nil || req.MiddleFrames != nil ||
		req.ReferenceImages != nil || req.ReferenceVideos != nil || req.ReferenceAudios != nil {
		t.Fatalf("omitted slots must stay unset: %+v", req)
	}
	if req.Watermark != nil || req.GenerateAudio != nil || req.Seed != nil ||
		req.NegativePrompt != nil || req.HDR != nil || req.CallbackURL != nil {
		t.Fatalf("omitted parameters must stay unset: %+v", req)
	}
	// The top of the seed vocabulary is a legal spelling.
	req, err = ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p","seed":2147483647}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Seed == nil || *req.Seed != 2147483647 {
		t.Fatalf("the top seed must ride as sent: %+v", req.Seed)
	}

	// The attached bytes are multipart-only transport state: no JSON key
	// named "file" reaches the runtime field, whatever it carries.
	req, err = ParseCreateRequest("application/json", []byte(
		`{"model":"m","prompt":"p",`+
			`"first_frame":{"image_url":"https://example.test/f.png","file":{"FieldName":"x","Data":"aGk="}},`+
			`"reference_videos":[{"video_url":"https://example.test/v.mp4","file":{"FieldName":"x","Data":"aGk="}}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.FirstFrame == nil || req.FirstFrame.ImageURL != "https://example.test/f.png" || req.FirstFrame.File != nil {
		t.Fatalf("the JSON face must not carry attached bytes: %+v", req.FirstFrame)
	}
	if len(req.ReferenceVideos) != 1 || req.ReferenceVideos[0].VideoURL != "https://example.test/v.mp4" || req.ReferenceVideos[0].File != nil {
		t.Fatalf("the JSON face must not carry attached bytes: %+v", req.ReferenceVideos)
	}

	// A modelled field carrying the wrong shape is an error, as for every
	// other field the parser reads.
	for _, body := range []string{
		`{"model":"m","prompt":"p","first_frame":"https://example.test/x.png"}`,
		`{"model":"m","prompt":"p","middle_frames":{"image_url":"https://example.test/x.png"}}`,
		`{"model":"m","prompt":"p","reference_images":"https://example.test/x.png"}`,
		`{"model":"m","prompt":"p","watermark":"yes"}`,
		`{"model":"m","prompt":"p","generate_audio":1}`,
		`{"model":"m","prompt":"p","seed":1.5}`,
		`{"model":"m","prompt":"p","negative_prompt":5}`,
		`{"model":"m","prompt":"p","hdr":"true"}`,
		`{"model":"m","prompt":"p","callback_url":true}`,
	} {
		if _, err := ParseCreateRequest("application/json", []byte(body)); err == nil {
			t.Fatalf("a wrongly typed field must be a parse error: %s", body)
		}
	}
}

// input_reference stays the compatible alias of first_frame: readers of
// the old field keep their view, the parser rewrites the image into the
// canonical slot so new readers see one spelling, and a body naming both
// is refused — in every pairing of their JSON and multipart spellings.
func TestInputReferenceAlias(t *testing.T) {
	req, err := ParseCreateRequest("application/json", []byte(
		`{"model":"m","prompt":"p","input_reference":{"image_url":"https://example.test/cat.png"}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.InputReference == nil || req.InputReference.ImageURL != "https://example.test/cat.png" {
		t.Fatalf("the alias must keep serving its own field: %+v", req.InputReference)
	}
	if req.FirstFrame == nil || req.FirstFrame.ImageURL != "https://example.test/cat.png" {
		t.Fatalf("the alias must be rewritten into first_frame: %+v", req.FirstFrame)
	}

	if _, err := ParseCreateRequest("application/json", []byte(
		`{"model":"m","prompt":"p",`+
			`"input_reference":{"image_url":"https://example.test/a.png"},`+
			`"first_frame":{"image_url":"https://example.test/b.png"}}`)); err == nil {
		t.Fatal("naming the alias and the slot together must be a parse error")
	}

	// The multipart file part keeps its alias role: the bytes land in
	// both views of the same upload.
	build := func(fn func(w *multipart.Writer)) (string, []byte) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fn(w)
		_ = w.Close()
		return w.FormDataContentType(), buf.Bytes()
	}
	ct, body := build(func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		fw, _ := w.CreateFormFile("input_reference", "cat.png")
		_, _ = fw.Write([]byte("png-bytes"))
	})
	req, err = ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.InputReference == nil || req.InputReference.File == nil ||
		string(req.InputReference.File.Data) != "png-bytes" {
		t.Fatalf("the alias file part must keep serving InputReference: %+v", req.InputReference)
	}
	if req.FirstFrame == nil || req.FirstFrame.File == nil ||
		string(req.FirstFrame.File.Data) != "png-bytes" {
		t.Fatalf("the alias file part must be rewritten into first_frame: %+v", req.FirstFrame)
	}

	// A first_frame-only request does not grow an InputReference.
	ct, body = build(func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		fw, _ := w.CreateFormFile("first_frame", "cat.png")
		_, _ = fw.Write([]byte("png-bytes"))
	})
	req, err = ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.InputReference != nil {
		t.Fatalf("first_frame must not back-fill the alias: %+v", req.InputReference)
	}
	if req.FirstFrame == nil || req.FirstFrame.File == nil || req.FirstFrame.File.FileName != "cat.png" {
		t.Fatalf("first_frame file part not read: %+v", req.FirstFrame)
	}

	// Both names in one multipart body are refused, whatever spellings
	// the pair takes.
	pairings := []func(w *multipart.Writer){
		func(w *multipart.Writer) {
			_ = w.WriteField("input_reference", `{"image_url":"https://example.test/a.png"}`)
			_ = w.WriteField("first_frame", `{"image_url":"https://example.test/b.png"}`)
		},
		func(w *multipart.Writer) {
			_ = w.WriteField("input_reference", `{"image_url":"https://example.test/a.png"}`)
			fw, _ := w.CreateFormFile("first_frame", "b.png")
			_, _ = fw.Write([]byte("b"))
		},
		func(w *multipart.Writer) {
			fw, _ := w.CreateFormFile("input_reference", "a.png")
			_, _ = fw.Write([]byte("a"))
			_ = w.WriteField("first_frame", `{"image_url":"https://example.test/b.png"}`)
		},
		func(w *multipart.Writer) {
			fw, _ := w.CreateFormFile("input_reference", "a.png")
			_, _ = fw.Write([]byte("a"))
			fw, _ = w.CreateFormFile("first_frame", "b.png")
			_, _ = fw.Write([]byte("b"))
		},
	}
	for i, pairing := range pairings {
		ct, body := build(pairing)
		if _, err := ParseCreateRequest(ct, body); err == nil {
			t.Fatalf("alias and slot together in multipart must be a parse error, pairing %d", i)
		}
	}
}

// The seconds vocabulary is one to thirty whole seconds plus the
// smart-duration sentinel: the sentinel is spelled -1 on the wire, and
// every other edge of the range stays exactly where it was.
func TestValidSeconds(t *testing.T) {
	if SmartSeconds != -1 {
		t.Fatalf("the smart-duration sentinel must be spelled %d on the wire, got %d", SmartSeconds, -1)
	}
	for _, v := range []int{-1, 1, 4, 12, 30} {
		if !ValidSeconds(v) {
			t.Fatalf("seconds %d must be valid", v)
		}
	}
	for _, v := range []int{0, -2, 31, 100} {
		if ValidSeconds(v) {
			t.Fatalf("seconds %d must not be valid", v)
		}
	}
}

// The seed vocabulary is the sentinel or [0, 2147483647] — one fixed
// range rather than a per-model judgment, which is why an out-of-range
// seed is a parse refusal in both body shapes instead of a door verdict.
func TestSeedVocabulary(t *testing.T) {
	for _, v := range []int64{-1, 0, 1, 42, 2147483647} {
		if !ValidSeed(v) {
			t.Fatalf("seed %d must be valid", v)
		}
	}
	for _, v := range []int64{-2, 2147483648, 4294967296} {
		if ValidSeed(v) {
			t.Fatalf("seed %d must not be valid", v)
		}
	}
	for _, body := range []string{
		`{"model":"m","prompt":"p","seed":-2}`,
		`{"model":"m","prompt":"p","seed":2147483648}`,
		`{"model":"m","prompt":"p","seed":99999999999999999999}`,
	} {
		if _, err := ParseCreateRequest("application/json", []byte(body)); err == nil {
			t.Fatalf("an out-of-range seed must be a parse error: %s", body)
		}
	}
	req, err := ParseCreateRequest("application/json", []byte(`{"model":"m","prompt":"p","seed":2147483647}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.Seed == nil || *req.Seed != 2147483647 {
		t.Fatalf("the top seed must ride as sent: %+v", req.Seed)
	}
	ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("seed", "-2")
	})
	if _, err := ParseCreateRequest(ct, body); err == nil {
		t.Fatal("an out-of-range seed field must be a parse error")
	}
	ct, body = buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("seed", "2147483647")
	})
	req, err = ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.Seed == nil || *req.Seed != 2147483647 {
		t.Fatalf("the top seed field must ride as sent: %+v", req.Seed)
	}
}

// The vocabulary grew, and the ignoring rule did not move: fields outside
// it — at the top level and inside a slot's object — are swallowed in
// both body shapes, and a body without them parses identically to its
// quiet baseline.
func TestUnknownFieldsStillIgnored(t *testing.T) {
	base, err := ParseCreateRequest("application/json", []byte(
		`{"model":"m","prompt":"p","seconds":8,"size":"1280x720"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	noisy, err := ParseCreateRequest("application/json", []byte(
		`{"model":"m","prompt":"p","seconds":8,"size":"1280x720",`+
			`"future_knob":true,"future_slot":{"image_url":"x"},"future_list":[1,2]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !reflect.DeepEqual(base, noisy) {
		t.Fatalf("unknown fields changed the parse:\nbase %+v\nnoisy %+v", base, noisy)
	}
	slots, err := ParseCreateRequest("application/json", []byte(
		`{"model":"m","prompt":"p","first_frame":{"image_url":"https://example.test/f.png","future_key":1}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if slots.FirstFrame == nil || slots.FirstFrame.ImageURL != "https://example.test/f.png" || slots.FirstFrame.File != nil {
		t.Fatalf("slot object not read with its unknown keys ignored: %+v", slots.FirstFrame)
	}

	ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("seconds", "8")
		_ = w.WriteField("size", "1280x720")
	})
	quiet, err := ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	ct, body = buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("seconds", "8")
		_ = w.WriteField("size", "1280x720")
		_ = w.WriteField("future_field", "x")
		fw, _ := w.CreateFormFile("future_file", "f.bin")
		_, _ = fw.Write([]byte("ignored"))
	})
	loud, err := ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if !reflect.DeepEqual(quiet, loud) {
		t.Fatalf("unknown parts changed the multipart parse:\nquiet %+v\nloud %+v", quiet, loud)
	}
}

func TestParseCreateRequestMultipartWithFile(t *testing.T) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("model", "sora-2")
	_ = w.WriteField("prompt", "piano cat")
	_ = w.WriteField("seconds", "12")
	_ = w.WriteField("size", "1024x1792")
	fw, _ := w.CreateFormFile("input_reference", "cat.png")
	_, _ = fw.Write([]byte("png-bytes"))
	_ = w.Close()

	req, err := ParseCreateRequest(w.FormDataContentType(), buf.Bytes())
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.Model != "sora-2" || req.Prompt != "piano cat" || req.Seconds != 12 || req.Size != "1024x1792" {
		t.Fatalf("fields not read: %+v", req)
	}
	if req.InputReference == nil || req.InputReference.File == nil {
		t.Fatalf("file part not attached: %+v", req.InputReference)
	}
	if req.InputReference.File.FileName != "cat.png" || string(req.InputReference.File.Data) != "png-bytes" {
		t.Fatalf("file not read: %+v", req.InputReference.File)
	}
}

func TestParseCreateRequestMultipartReferenceAsJSONField(t *testing.T) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("model", "m")
	_ = w.WriteField("prompt", "p")
	_ = w.WriteField("input_reference", `{"image_url":"data:image/png;base64,AAAA"}`)
	_ = w.Close()

	req, err := ParseCreateRequest(w.FormDataContentType(), buf.Bytes())
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.InputReference == nil || req.InputReference.ImageURL != "data:image/png;base64,AAAA" {
		t.Fatalf("reference object field not read: %+v", req.InputReference)
	}
}

func TestParseCreateRequestMultipartLongPromptWhole(t *testing.T) {
	long := strings.Repeat("word ", 300) // past formFieldCap; the prompt is exempt
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("prompt", long)
	_ = w.Close()

	req, err := ParseCreateRequest(w.FormDataContentType(), buf.Bytes())
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.Prompt != strings.TrimSpace(long) {
		t.Fatalf("prompt must be read whole, got %d bytes", len(req.Prompt))
	}
}

func TestParseCreateRequestMultipartRefusals(t *testing.T) {
	build := func(fn func(w *multipart.Writer)) (string, []byte) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fn(w)
		_ = w.Close()
		return w.FormDataContentType(), buf.Bytes()
	}
	ct, body := build(func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("model", "again")
	})
	if _, err := ParseCreateRequest(ct, body); err == nil {
		t.Fatal("duplicate model must be refused")
	}
	ct, body = build(func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("input_reference", "not-json")
	})
	if _, err := ParseCreateRequest(ct, body); err == nil {
		t.Fatal("a non-object input_reference field must be refused")
	}
	if _, err := ParseCreateRequest("multipart/form-data", []byte("x")); err == nil {
		t.Fatal("a multipart type without boundary must be refused")
	}
}

func TestVocabularyPredicates(t *testing.T) {
	for _, v := range []int{1, 2, 4, 8, 12, 15, 29, 30} {
		if !ValidSeconds(v) {
			t.Fatalf("seconds %d must be valid", v)
		}
	}
	for _, v := range []int{0, 31, 100} {
		if ValidSeconds(v) {
			t.Fatalf("seconds %d must not be valid", v)
		}
	}
	for _, s := range []string{"720x1280", "1280x720", "1024x1792", "1792x1024", "1080x1920", "854x480", "1x1", "99999x99999"} {
		if !ValidSize(s) {
			t.Fatalf("size %s must be valid", s)
		}
	}
	for _, s := range []string{"", "720p", "720X1280", "1280X720", "0x720", "01280x720", "100000x720", "1280", "1280*720", "x1280x720", "1280x", "1280x720junk"} {
		if ValidSize(s) {
			t.Fatalf("size %q must not be valid", s)
		}
	}
	// ParseSize is the one reader behind the predicate: a legal spelling
	// gives both dimensions back.
	w, h, ok := ParseSize("1280x720")
	if !ok || w != 1280 || h != 720 {
		t.Fatalf("ParseSize(1280x720) = %d,%d,%v; want 1280,720,true", w, h, ok)
	}
}

func TestMapWireStatus(t *testing.T) {
	cases := []struct {
		in, wire, errCode string
	}{
		{StatusPending, WireQueued, ""},
		{StatusProcessing, WireInProgress, ""},
		{StatusCompleted, WireCompleted, ""},
		{StatusFailed, WireFailed, ""},
		{StatusCancelled, WireFailed, ErrCodeTaskCancelled},
		{StatusExpired, WireFailed, ErrCodeTaskExpired},
		{"nonsense", WireFailed, ""},
	}
	for _, c := range cases {
		wire, code := MapWireStatus(c.in)
		if wire != c.wire || code != c.errCode {
			t.Fatalf("MapWireStatus(%q) = (%q,%q), want (%q,%q)", c.in, wire, code, c.wire, c.errCode)
		}
	}
}

func TestNewResourceRendersRequiredShape(t *testing.T) {
	res := NewResource("vid_1", "sora-2", "piano cat", "720x1280", 4, 1700000000)
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, field := range []string{"id", "object", "model", "status", "progress", "created_at",
		"completed_at", "expires_at", "prompt", "size", "seconds", "remixed_from_video_id", "error"} {
		if _, ok := doc[field]; !ok {
			t.Fatalf("required field %q missing from rendered resource: %s", field, raw)
		}
	}
	if doc["object"] != "video" || doc["status"] != WireQueued {
		t.Fatalf("object/status wrong: %s", raw)
	}
	// Seconds is a string on the resource even though the create call
	// sends an integer — the API defines it so, and strict SDKs follow.
	if s, _ := doc["seconds"].(string); s != "4" {
		t.Fatalf("seconds must render as the string \"4\", got %v", doc["seconds"])
	}
	for _, nullable := range []string{"completed_at", "expires_at", "remixed_from_video_id", "error"} {
		if doc[nullable] != nil {
			t.Fatalf("%s must render as null before it has a value, got %v", nullable, doc[nullable])
		}
	}
}

func TestRedactRequestBodyCoversUpstreamSpellings(t *testing.T) {
	// The same reference image travels under three spellings between the
	// caller's body and the native dialects' re-encodings; the redactor
	// must catch all of them or the pixels re-enter one hop after the
	// caller's copy was scrubbed.
	pixels := "QUJDREVG" + strings.Repeat("h6tF", 260) // >1000 base64 chars
	bodies := []string{
		`{"input_reference":{"image_url":"data:image/png;base64,` + pixels + `"}}`,                                                                      // caller
		`{"model":"m","input":{"img_url":"data:image/png;base64,` + pixels + `","prompt":"p"}}`,                                                         // legacy upstream
		`{"input":{"prompt":"p","media":[{"type":"first_frame","url":"data:image/png;base64,` + pixels + `"}]}}`,                                        // media upstream
		`{"content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + pixels + `"},"role":"first_frame"},{"type":"text","text":"p"}]}`, // ark upstream
	}
	for _, body := range bodies {
		out := RedactRequestBody([]byte(body))
		if strings.Contains(out, pixels) {
			t.Fatalf("reference pixels survived redaction: %.120s", out)
		}
		if !strings.Contains(out, "[base64 image omitted:") {
			t.Fatalf("omission note missing: %.120s", out)
		}
	}
	// Plain URLs under the nested key survive: an operator's debug row
	// needs the reference's address, just not its bytes.
	out := RedactRequestBody([]byte(`{"media":[{"url":"https://example.test/ref.png"}]}`))
	if !strings.Contains(out, "https://example.test/ref.png") {
		t.Fatalf("plain URLs must survive: %s", out)
	}
}

// TestRedactRequestBodyCoversReferenceMediaKeys: the reference-media
// slots' payloads — a data URI inside reference_videos[].video_url or
// reference_audios[].audio_url — are media by construction and redact at
// any length, a bare long base64 run past the same floor the image slots
// have always had, and a plain URL under the new keys survives for the
// operator's debug row. The image spellings the redactor already covered
// keep their own test above; this one holds the 01 hand-over's new keys.
func TestRedactRequestBodyCoversReferenceMediaKeys(t *testing.T) {
	pixels := "QUJDREVG" + strings.Repeat("h6tF", 260) // >1000 base64 chars
	bodies := []string{
		`{"reference_videos":[{"video_url":"data:video/mp4;base64,` + pixels + `"}]}`,
		`{"reference_audios":[{"audio_url":"data:audio/wav;base64,` + pixels + `"}]}`,
		`{"reference_videos":[{"video_url":"` + pixels + `"}]}`, // bare base64 past the floor
	}
	for _, body := range bodies {
		out := RedactRequestBody([]byte(body))
		if strings.Contains(out, pixels) {
			t.Fatalf("reference media pixels survived redaction: %.120s", out)
		}
		if !strings.Contains(out, "[base64 image omitted:") {
			t.Fatalf("omission note missing: %.120s", out)
		}
	}
	// A short bare run under the floor is no base64 this package encodes:
	// it stays, exactly as the image keys' floor reads.
	out := RedactRequestBody([]byte(`{"reference_audios":[{"audio_url":"QUJD"}]}`))
	if !strings.Contains(out, `"audio_url":"QUJD"`) {
		t.Fatalf("a short bare run under the floor must survive: %s", out)
	}
	out = RedactRequestBody([]byte(`{"reference_videos":[{"video_url":"https://example.test/clip.mp4"}]}`))
	if !strings.Contains(out, "https://example.test/clip.mp4") {
		t.Fatalf("a plain URL under the new keys must survive: %s", out)
	}
}

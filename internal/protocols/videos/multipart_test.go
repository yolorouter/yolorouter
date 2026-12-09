package videos

// The multipart half's slot-and-parameter surface: the named slots as
// file parts (the two single slots once each, the four arrays repeatable
// in part order), the same slots as JSON-serialized fields, the scalar
// parameters as text fields, and the refusals and caps that bound them.
// The legacy input_reference alias coverage lives beside the JSON tests
// in videos_test.go.

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"strings"
	"testing"
)

// buildMultipartForm is the family's one body builder: the closure writes
// the parts, the helper closes the writer and hands back what a parse
// needs.
func buildMultipartForm(t *testing.T, fn func(w *multipart.Writer)) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fn(w)
	_ = w.Close()
	return w.FormDataContentType(), buf.Bytes()
}

func TestMultipartSlotsAsFileParts(t *testing.T) {
	ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		fw, _ := w.CreateFormFile("first_frame", "first.png")
		_, _ = fw.Write([]byte("first-bytes"))
		fw, _ = w.CreateFormFile("last_frame", "last.png")
		_, _ = fw.Write([]byte("last-bytes"))
		for i := 0; i < 2; i++ {
			fw, _ := w.CreateFormFile("middle_frames", fmt.Sprintf("m%d.png", i))
			_, _ = fw.Write([]byte{byte('0' + i)})
		}
		fw, _ = w.CreateFormFile("reference_images", "ref.png")
		_, _ = fw.Write([]byte("img-bytes"))
		fw, _ = w.CreateFormFile("reference_videos", "ref.mp4")
		_, _ = fw.Write([]byte("vid-bytes"))
		fw, _ = w.CreateFormFile("reference_audios", "ref.mp3")
		_, _ = fw.Write([]byte("aud-bytes"))
	})
	req, err := ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.FirstFrame == nil || req.FirstFrame.File == nil ||
		req.FirstFrame.File.FileName != "first.png" ||
		string(req.FirstFrame.File.Data) != "first-bytes" ||
		req.FirstFrame.File.FieldName != "first_frame" {
		t.Fatalf("first_frame file part not read: %+v", req.FirstFrame)
	}
	if req.LastFrame == nil || req.LastFrame.File == nil ||
		req.LastFrame.File.FileName != "last.png" ||
		string(req.LastFrame.File.Data) != "last-bytes" {
		t.Fatalf("last_frame file part not read: %+v", req.LastFrame)
	}
	// The array slots are repeatable under their own name, and the parts'
	// order is the order the elements keep.
	if len(req.MiddleFrames) != 2 ||
		req.MiddleFrames[0].File == nil || req.MiddleFrames[0].File.FileName != "m0.png" ||
		string(req.MiddleFrames[0].File.Data) != "0" ||
		req.MiddleFrames[1].File == nil || req.MiddleFrames[1].File.FileName != "m1.png" ||
		string(req.MiddleFrames[1].File.Data) != "1" {
		t.Fatalf("middle_frames file parts not read in order: %+v", req.MiddleFrames)
	}
	if len(req.ReferenceImages) != 1 || req.ReferenceImages[0].File == nil ||
		string(req.ReferenceImages[0].File.Data) != "img-bytes" ||
		req.ReferenceImages[0].ImageURL != "" {
		t.Fatalf("reference_images file part not read: %+v", req.ReferenceImages)
	}
	if len(req.ReferenceVideos) != 1 || req.ReferenceVideos[0].File == nil ||
		string(req.ReferenceVideos[0].File.Data) != "vid-bytes" ||
		req.ReferenceVideos[0].VideoURL != "" {
		t.Fatalf("reference_videos file part not read: %+v", req.ReferenceVideos)
	}
	if len(req.ReferenceAudios) != 1 || req.ReferenceAudios[0].File == nil ||
		string(req.ReferenceAudios[0].File.Data) != "aud-bytes" ||
		req.ReferenceAudios[0].AudioURL != "" {
		t.Fatalf("reference_audios file part not read: %+v", req.ReferenceAudios)
	}
}

func TestMultipartSlotsAsJSONFields(t *testing.T) {
	ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("first_frame", `{"image_url":"https://example.test/first.png"}`)
		_ = w.WriteField("last_frame", `{"image_url":"https://example.test/last.png"}`)
		_ = w.WriteField("middle_frames", `[{"image_url":"https://example.test/a.png"},{"image_url":"https://example.test/b.png"}]`)
		_ = w.WriteField("middle_frames", `{"image_url":"https://example.test/c.png"}`)
		fw, _ := w.CreateFormFile("middle_frames", "d.png")
		_, _ = fw.Write([]byte("d-bytes"))
		_ = w.WriteField("reference_images", `[{"image_url":"https://example.test/r1.png"}]`)
		_ = w.WriteField("reference_videos", `{"video_url":"https://example.test/r.mp4"}`)
		_ = w.WriteField("reference_audios", `{"audio_url":"https://example.test/r.mp3"}`)
	})
	req, err := ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.FirstFrame == nil || req.FirstFrame.ImageURL != "https://example.test/first.png" {
		t.Fatalf("first_frame field not read: %+v", req.FirstFrame)
	}
	if req.LastFrame == nil || req.LastFrame.ImageURL != "https://example.test/last.png" {
		t.Fatalf("last_frame field not read: %+v", req.LastFrame)
	}
	// A whole-array field, a bare-object field, and an attached file all
	// append under the same name, in the order the parts appeared.
	if len(req.MiddleFrames) != 4 ||
		req.MiddleFrames[0].ImageURL != "https://example.test/a.png" ||
		req.MiddleFrames[1].ImageURL != "https://example.test/b.png" ||
		req.MiddleFrames[2].ImageURL != "https://example.test/c.png" ||
		req.MiddleFrames[3].File == nil || string(req.MiddleFrames[3].File.Data) != "d-bytes" {
		t.Fatalf("middle_frames not read in part order: %+v", req.MiddleFrames)
	}
	if len(req.ReferenceImages) != 1 || req.ReferenceImages[0].ImageURL != "https://example.test/r1.png" {
		t.Fatalf("reference_images field not read: %+v", req.ReferenceImages)
	}
	if len(req.ReferenceVideos) != 1 || req.ReferenceVideos[0].VideoURL != "https://example.test/r.mp4" {
		t.Fatalf("reference_videos field not read: %+v", req.ReferenceVideos)
	}
	if len(req.ReferenceAudios) != 1 || req.ReferenceAudios[0].AudioURL != "https://example.test/r.mp3" {
		t.Fatalf("reference_audios field not read: %+v", req.ReferenceAudios)
	}
}

func TestMultipartScalarParams(t *testing.T) {
	ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("callback_url", "https://example.test/hook")
		_ = w.WriteField("watermark", "true")
		_ = w.WriteField("generate_audio", "false")
		_ = w.WriteField("seed", "-1")
		_ = w.WriteField("negative_prompt", "blurry")
		_ = w.WriteField("hdr", "true")
	})
	req, err := ParseCreateRequest(ct, body)
	if err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	if req.CallbackURL == nil || *req.CallbackURL != "https://example.test/hook" {
		t.Fatalf("callback_url not read: %+v", req.CallbackURL)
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
}

func TestMultipartRefusals(t *testing.T) {
	cases := []struct {
		label, field, val string
	}{
		{"watermark not a boolean", "watermark", "sometimes"},
		{"generate_audio not a boolean", "generate_audio", "2"},
		{"hdr not a boolean", "hdr", "on"},
		{"seed not an integer", "seed", "abc"},
		{"seed above the vocabulary", "seed", "2147483648"},
		{"seed below the vocabulary", "seed", "-2"},
		{"first_frame not an object", "first_frame", "https://example.test/x.png"},
		{"middle_frames not a slot shape", "middle_frames", "https://example.test/x.png"},
		{"reference_audios not a slot shape", "reference_audios", `["https://example.test/x.mp3"]`},
	}
	for _, tc := range cases {
		ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			_ = w.WriteField(tc.field, tc.val)
		})
		if _, err := ParseCreateRequest(ct, body); err == nil {
			t.Fatalf("%s: must be a parse error", tc.label)
		}
	}
}

// The scalar cap did not move with the vocabulary: a form field past it
// is refused, prompt excepted as before.
func TestMultipartFieldCapStaysOn(t *testing.T) {
	long := strings.Repeat("x", formFieldCap+1)
	ct, body := buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("callback_url", long)
	})
	if _, err := ParseCreateRequest(ct, body); err == nil {
		t.Fatal("a callback_url past the form field cap must be refused")
	}
	ct, body = buildMultipartForm(t, func(w *multipart.Writer) {
		_ = w.WriteField("model", "m")
		_ = w.WriteField("prompt", "p")
		_ = w.WriteField("negative_prompt", long)
	})
	if _, err := ParseCreateRequest(ct, body); err == nil {
		t.Fatal("a negative_prompt past the form field cap must be refused")
	}
}

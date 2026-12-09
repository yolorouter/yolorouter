package videos

// The extension wire: what each documented dialect submits when the
// gateway continues a finished film. The shapes are the pages' own —
// the wan3.0 extension tab (reference_video + adaptive), the wan2.7-i2v
// continuation tab (first_clip, duration = output total), the Seedance
// 2.5 extension recipe (the extend task type, adaptive, a
// reference_video in the content), and the Seedance 2.0 page's plain
// reference-and-prompt shape — plus the parse side's own reading of the
// two fields an extension call carries.

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"testing"
)

// extensionSubmitDoc decodes an encoded extension submit into a generic
// document for the shape assertions below.
func extensionSubmitDoc(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("extension submit body is not JSON: %v (%s)", err, body)
	}
	return doc
}

// extensionMedia is the input.media[] array of a dashscope submit doc.
func extensionMedia(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	input, _ := doc["input"].(map[string]any)
	media, _ := input["media"].([]any)
	out := make([]map[string]any, 0, len(media))
	for _, entry := range media {
		m, _ := entry.(map[string]any)
		out = append(out, m)
	}
	return out
}

// TestExtensionSubmit pins the four dialect landings on the wire: the
// wan3.0 reference shape with its adaptive pin, the wan2.7-i2v first_clip
// shape without an aspect, the Seedance 2.5 guided shape, and the
// Seedance 2.0 unguided one — plus the standing choices every submit
// carries and the refusals for a row whose page documents no shape.
func TestExtensionSubmit(t *testing.T) {
	t.Run("wan3.0 submits the source as a reference_video with the aspect pinned", func(t *testing.T) {
		body, err := EncodeDashScopeExtension(DashScopeExtensionRequest{
			Model: "wan3.0-video", Prompt: "向后延长",
			Resolution: "720P", SourceURL: "https://example.test/source.mp4", Duration: 12,
		})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		doc := extensionSubmitDoc(t, body)
		if doc["model"] != "wan3.0-video" {
			t.Errorf("model = %v", doc["model"])
		}
		media := extensionMedia(t, doc)
		if len(media) != 1 || media[0]["type"] != "reference_video" || media[0]["url"] != "https://example.test/source.mp4" {
			t.Fatalf("media = %+v, want one reference_video entry carrying the source URL", media)
		}
		params, _ := doc["parameters"].(map[string]any)
		if params["ratio"] != "adaptive" {
			t.Errorf("ratio = %v, want the adaptive pin the extension tab requires", params["ratio"])
		}
		if params["duration"] != float64(12) {
			t.Errorf("duration = %v, want the submitted total 12", params["duration"])
		}
		if params["resolution"] != "720P" || params["prompt_extend"] != true || params["watermark"] != false {
			t.Errorf("standing parameters drifted: %+v", params)
		}
	})
	t.Run("wan2.7-i2v submits the source as a first_clip and states no aspect", func(t *testing.T) {
		body, err := EncodeDashScopeExtension(DashScopeExtensionRequest{
			Model: "wan2.7-i2v", Prompt: "接着续写",
			Resolution: "720P", SourceURL: "https://example.test/source.mp4", Duration: 15,
		})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		doc := extensionSubmitDoc(t, body)
		media := extensionMedia(t, doc)
		if len(media) != 1 || media[0]["type"] != "first_clip" || media[0]["url"] != "https://example.test/source.mp4" {
			t.Fatalf("media = %+v, want one first_clip entry carrying the source URL", media)
		}
		params, _ := doc["parameters"].(map[string]any)
		if _, has := params["ratio"]; has {
			t.Errorf("the image-to-video row takes no aspect knob; ratio = %v rode anyway", params["ratio"])
		}
		if params["duration"] != float64(15) {
			t.Errorf("duration = %v, want the output total 15 the continuation page bills by", params["duration"])
		}
	})
	t.Run("a wan row without an extension shape is an error, not a guess", func(t *testing.T) {
		for _, model := range []string{"wan2.7-t2v", "wan2.2-t2v"} {
			if _, err := EncodeDashScopeExtension(DashScopeExtensionRequest{
				Model: model, Prompt: "p", SourceURL: "https://example.test/s.mp4", Duration: 8,
			}); err == nil {
				t.Errorf("%q must not encode an extension submit", model)
			}
		}
	})
	t.Run("seedance 2.5 submits the guided extend shape", func(t *testing.T) {
		body, err := EncodeArkExtension(ArkExtensionRequest{
			Model: "doubao-seedance-2-5-260128", Prompt: "向后延长",
			Resolution: "720p", SourceURL: "https://example.test/source.mp4", Duration: 20,
		})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		doc := extensionSubmitDoc(t, body)
		if doc["omni_reference_task_type"] != "extend" {
			t.Errorf("omni_reference_task_type = %v, want the extend guide", doc["omni_reference_task_type"])
		}
		if doc["ratio"] != "adaptive" {
			t.Errorf("ratio = %v, want the adaptive the extend task type requires", doc["ratio"])
		}
		content, _ := doc["content"].([]any)
		if len(content) != 2 {
			t.Fatalf("content = %+v, want the text prompt and one reference_video", content)
		}
		video, _ := content[1].(map[string]any)
		if video["type"] != "video_url" || video["role"] != "reference_video" {
			t.Fatalf("source content item = %+v, want a video_url with the reference_video role", video)
		}
		inner, _ := video["video_url"].(map[string]any)
		if inner["url"] != "https://example.test/source.mp4" {
			t.Errorf("source URL = %v", inner["url"])
		}
		if doc["duration"] != float64(20) || doc["resolution"] != "720p" || doc["watermark"] != false {
			t.Errorf("submit knobs drifted: %+v", doc)
		}
		if _, has := doc["generate_audio"]; has {
			t.Error("generate_audio rides silent: the upstream default is the one the extension submits under")
		}
	})
	t.Run("seedance 2.0 submits the same content without guide parameters", func(t *testing.T) {
		body, err := EncodeArkExtension(ArkExtensionRequest{
			Model: "doubao-seedance-2-0-260128", Prompt: "延长视频1",
			Resolution: "720p", SourceURL: "https://example.test/source.mp4", Duration: 12,
		})
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		doc := extensionSubmitDoc(t, body)
		for _, guided := range []string{"omni_reference_task_type", "ratio"} {
			if _, has := doc[guided]; has {
				t.Errorf("%s = %v rode on a 2.0 row; its extension is an intent the prompt states", guided, doc[guided])
			}
		}
		content, _ := doc["content"].([]any)
		if len(content) != 2 {
			t.Fatalf("content = %+v, want the text prompt and one reference_video", content)
		}
		if doc["duration"] != float64(12) {
			t.Errorf("duration = %v, want the submitted total 12", doc["duration"])
		}
	})
	t.Run("a model without a documented ark shape is an error", func(t *testing.T) {
		if _, err := EncodeArkExtension(ArkExtensionRequest{
			Model: "doubao-seedance-1-lite", Prompt: "p", SourceURL: "https://example.test/s.mp4", Duration: 8,
		}); err == nil {
			t.Error("an unlisted name must not encode an extension submit")
		}
	})
	t.Run("a submit without the source URL is an error on both dialects", func(t *testing.T) {
		if _, err := EncodeDashScopeExtension(DashScopeExtensionRequest{Model: "wan3.0-video", Prompt: "p", Duration: 8}); err == nil {
			t.Error("dashscope must refuse a sourceless extension submit")
		}
		if _, err := EncodeArkExtension(ArkExtensionRequest{Model: "doubao-seedance-2-5-260128", Prompt: "p", Duration: 8}); err == nil {
			t.Error("ark must refuse a sourceless extension submit")
		}
	})
}

// TestExtensionRequestParse pins the extension call's parse on both body
// shapes: the two fields it models, the unknown fields it ignores (a size
// among them — an extension's aspect follows its source), and the type
// errors it refuses.
func TestExtensionRequestParse(t *testing.T) {
	t.Run("json parses the two fields and ignores the rest", func(t *testing.T) {
		req, err := ParseExtensionRequest("application/json",
			[]byte(`{"prompt":"keep going","seconds":8,"size":"1280x720","model":"x"}`))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if req.Prompt != "keep going" || req.Seconds != 8 {
			t.Fatalf("parsed = %+v", req)
		}
	})
	t.Run("multipart parses the two text fields and ignores files and the rest", func(t *testing.T) {
		ct, body := multipartExtensionBody(t, map[string]string{
			"prompt": "keep going", "seconds": "8", "size": "1280x720",
		}, map[string][]byte{})
		req, err := ParseExtensionRequest(ct, body)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if req.Prompt != "keep going" || req.Seconds != 8 {
			t.Fatalf("parsed = %+v", req)
		}
	})
	t.Run("a mistyped seconds field is an error, not a rewrite", func(t *testing.T) {
		ct, body := multipartExtensionBody(t, map[string]string{"prompt": "p", "seconds": "soon"}, map[string][]byte{})
		if _, err := ParseExtensionRequest(ct, body); err == nil {
			t.Fatal("a non-integer seconds must refuse")
		}
		if _, err := ParseExtensionRequest("application/json", []byte(`{"seconds":"soon"}`)); err == nil {
			t.Fatal("a string seconds must refuse on the JSON shape too")
		}
	})
}

// multipartExtensionBody builds a multipart extension body from text
// fields (any spelling the reader must ignore included) and optional file
// parts, for the parse tests above.
func multipartExtensionBody(t *testing.T, fields map[string]string, files map[string][]byte) (string, []byte) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for name, val := range fields {
		if err := w.WriteField(name, val); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	for name, data := range files {
		p, err := w.CreateFormFile(name, name+".bin")
		if err != nil {
			t.Fatalf("write file: %v", err)
		}
		if _, err := p.Write(data); err != nil {
			t.Fatalf("write file bytes: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	return w.FormDataContentType(), buf.Bytes()
}

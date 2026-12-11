package videotask

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"testing"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
)

// The input-video census reads the row alone: the remixed lineage names
// an extension, and the sanitized snapshot keeps the reference_videos
// slot in both body shapes the create door takes.
func TestCarriesInputVideo(t *testing.T) {
	remixed := "vid_source"
	if !carriesInputVideo(&rows.VideoTask{RemixedFromVideoID: remixed}) {
		t.Fatal("an extension row carries its source film by construction")
	}
	cases := []struct {
		name string
		raw  string
		want bool
	}{
		{"a json body with a filled slot", `{"model":"m","reference_videos":[{"video_url":"https://example.test/v.mp4"}]}`, true},
		{"a json body with an empty array", `{"model":"m","reference_videos":[]}`, false},
		{"a json body with a null slot", `{"model":"m","reference_videos":null}`, false},
		{"a json body without the slot", `{"model":"m","prompt":"p"}`, false},
		{"a json body that is not an object", `["reference_videos"]`, false},
		{"a multipart file part", "--b\nname=\"reference_videos\" filename=\"v.mp4\" content-type=video/mp4\n\n[BINARY:9 bytes]\n--b--", true},
		{"a multipart text part with an array", "--b\nname=\"reference_videos\"\n\n[{\"video_url\":\"https://example.test/v.mp4\"}]\n--b--", true},
		{"a multipart text part with a bare object", "--b\nname=\"reference_videos\"\n\n{\"video_url\":\"https://example.test/v.mp4\"}\n--b--", true},
		{"a multipart text part with a bare empty object", "--b\nname=\"reference_videos\"\n\n{}\n--b--", true},
		{"multipart text parts repeating the bare object", "--b\nname=\"reference_videos\"\n\n{\"video_url\":\"https://example.test/a.mp4\"}\n--b\nname=\"reference_videos\"\n\n{\"video_url\":\"https://example.test/b.mp4\"}\n--b--", true},
		{"a multipart text part with a bare array of nothing", "--b\nname=\"reference_videos\"\n\n[ ]\n--b--", false},
		{"a multipart text part that is not JSON", "--b\nname=\"reference_videos\"\n\na bare word\n--b--", false},
		{"a multipart text part with an empty array", "--b\nname=\"reference_videos\"\n\n[]\n--b--", false},
		{"a multipart body naming other parts only", "--b\nname=\"prompt\"\n\nhello\n--b--", false},
		{"a json body with a spaced empty array", `{"model":"m","reference_videos":[ ]}`, false},
		{"a json body with a wrapped empty array", "{\n  \"reference_videos\": [\n  ]\n}", false},
		{"a multipart prompt quoting the header words", "--b\nname=\"prompt\"\n\nname=\"reference_videos\" inside the prompt\n--b--", false},
		{"a multipart text part value holding the header words", "--b\nname=\"prompt\"\n\nsays name=\"reference_videos\" aloud\n--b--", false},
		{"a multipart body naming reference audios only", "--b\nname=\"reference_audios\" filename=\"a.wav\"\n\n[BINARY:4 bytes]\n--b--", false},
		{"a snapshot that failed to render", "[multipart parse error: bad boundary, 12 bytes]", false},
		{"an empty snapshot", "", false},
	}
	for _, tc := range cases {
		if got := snapshotNamesReferenceVideos(tc.raw); got != tc.want {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

// The table above pins hand-rendered snapshots; this family walks the real
// door instead — the strict parser reads the body, the renderer writes the
// snapshot the row stores, and the census must answer exactly what the
// parser carried. A spelling the parser accepts but the census misses is
// a video billed on the wrong column, so every accepted spelling rides
// here, not only the ones the table spells.
func TestReferenceVideosCensusMatchesTheParser(t *testing.T) {
	cases := []struct {
		name  string
		build func(w *multipart.Writer)
	}{
		{"an array text part", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			_ = w.WriteField("reference_videos", `[{"video_url":"https://example.test/v.mp4"}]`)
		}},
		{"a bare object text part", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			_ = w.WriteField("reference_videos", `{"video_url":"https://example.test/v.mp4"}`)
		}},
		{"bare object text parts repeated", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			_ = w.WriteField("reference_videos", `{"video_url":"https://example.test/a.mp4"}`)
			_ = w.WriteField("reference_videos", `{"video_url":"https://example.test/b.mp4"}`)
		}},
		{"a file part", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			writePart(t, w, "reference_videos", "v.mp4", "video/mp4")
		}},
		{"a file part beside an array text part", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			writePart(t, w, "reference_videos", "v.mp4", "video/mp4")
			_ = w.WriteField("reference_videos", `[{"video_url":"https://example.test/w.mp4"}]`)
		}},
		{"an empty array text part", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			_ = w.WriteField("reference_videos", `[]`)
		}},
		{"other parts only", func(w *multipart.Writer) {
			_ = w.WriteField("model", "m")
			_ = w.WriteField("prompt", "p")
			_ = w.WriteField("reference_audios", `[{"audio_url":"https://example.test/a.wav"}]`)
		}},
	}
	for _, tc := range cases {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		tc.build(w)
		if err := w.Close(); err != nil {
			t.Fatalf("%s: close writer: %v", tc.name, err)
		}
		contentType, body := w.FormDataContentType(), buf.Bytes()
		req, err := videos.ParseCreateRequest(contentType, body)
		if err != nil {
			t.Fatalf("%s: the parser refused a documented spelling: %v", tc.name, err)
		}
		snapshot := videos.RenderBodyForLog(contentType, body)
		census := carriesInputVideo(&rows.VideoTask{RequestSnapshot: snapshot})
		if census != (len(req.ReferenceVideos) > 0) {
			t.Errorf("%s: the census says %v while the parser carried %d reference video(s); snapshot:\n%s",
				tc.name, census, len(req.ReferenceVideos), snapshot)
		}
	}

	// The JSON shape rides the same walk: the door stores the body
	// redacted, and the census reads the key's array exactly.
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"a filled slot", `{"model":"m","prompt":"p","reference_videos":[{"video_url":"https://example.test/v.mp4"}]}`, true},
		{"an empty slot", `{"model":"m","prompt":"p","reference_videos":[]}`, false},
		{"no slot at all", `{"model":"m","prompt":"p"}`, false},
	} {
		req, err := videos.ParseCreateRequest("application/json", []byte(tc.body))
		if err != nil {
			t.Fatalf("%s: the parser refused the body: %v", tc.name, err)
		}
		snapshot := videos.RenderBodyForLog("application/json", []byte(tc.body))
		census := carriesInputVideo(&rows.VideoTask{RequestSnapshot: snapshot})
		if census != tc.want || census != (len(req.ReferenceVideos) > 0) {
			t.Errorf("%s: census %v, want %v, parser carried %d", tc.name, census, tc.want, len(req.ReferenceVideos))
		}
	}
}

// writePart attaches one file part under the field name, the way a
// sender uploads the film itself.
func writePart(t *testing.T, w *multipart.Writer, field, file, contentType string) {
	t.Helper()
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, file))
	header.Set("Content-Type", contentType)
	part, err := w.CreatePart(header)
	if err != nil {
		t.Fatalf("create part: %v", err)
	}
	if _, err := part.Write([]byte("0123456789")); err != nil {
		t.Fatalf("write part: %v", err)
	}
}

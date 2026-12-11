package videotask

import (
	"testing"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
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

package gateway

import (
	"reflect"
	"testing"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
)

// The tier vocabulary is spelled twice: as the video dialect's constants,
// which a request's size folds onto, and as the model's closed list, which
// the price-table validator accepts. Nothing else keeps the two equal, and
// a name added to one but not the other would let a request fold onto a
// tier no price table can name — or the reverse.
func TestVideoTierVocabularyIsSpelledOnce(t *testing.T) {
	want := []string{videos.Tier480P, videos.Tier720P, videos.Tier1080P, videos.Tier4K}
	if got := model.VideoTierNames(); !reflect.DeepEqual(got, want) {
		t.Fatalf("the model's tier names = %v, want the dialect's %v", got, want)
	}
}

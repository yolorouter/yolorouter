package videoprobe

// The recorder's row writes: the submit's own arguments land, and the
// first query's answer — the served model among its fields — reaches the
// video_tasks row through the same one-way write a routed poll uses.

import (
	"context"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

func TestRecorderLandsServedModelOnTheRow(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()
	provider := &model.Provider{Name: "recorder-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}

	recorder := NewProbeTaskRecorder(db, providerclient.VideoProbeScope{
		ProviderID:         provider.ID,
		DestinationVersion: provider.DestinationVersion,
		ProviderKeyID:      "1234",
	})
	ctx := context.Background()

	recorder.RecordVideoProbeSubmit(ctx, providerclient.VideoProbeSubmit{
		ProviderTaskID: "probe-1",
		Model:          "wan2.7-t2v",
		Resolution:     "720P",
		Seconds:        2,
	})

	// A first query that answers completed WITH the served model named:
	// the row records it beside the completion.
	recorder.RecordVideoProbeResult(ctx, "probe-1", providerclient.VideoProbeTaskAnswer{
		Status:      rows.VideoTaskCompleted,
		ResultURL:   "https://v.mp4",
		ServedModel: "wan3.0-video",
	})

	var named model.VideoTask
	if err := db.Where("provider_task_id = ?", "probe-1").First(&named).Error; err != nil {
		t.Fatalf("reload named row: %v", err)
	}
	if named.Status != model.VideoTaskCompleted {
		t.Fatalf("the first query lands terminal on the row, got %s", named.Status)
	}
	if named.ServedModel == nil || *named.ServedModel != "wan3.0-video" {
		t.Fatalf("the served model must reach the probe row, got %v", named.ServedModel)
	}
	if named.ProviderKeyID == nil || *named.ProviderKeyID != "1234" {
		t.Fatalf("the submit's credential suffix must be recorded, got %v", named.ProviderKeyID)
	}
	// The submit's own arguments land beside them: the probed model name,
	// the resolution word, and the duration are the axes the row bills on.
	if named.ModelName != "wan2.7-t2v" || named.ProviderModelName != "wan2.7-t2v" ||
		named.Size != "720P" || named.Seconds != 2 {
		t.Fatalf("the submit's own arguments must land on the row, got model=%q/%q size=%q seconds=%d",
			named.ModelName, named.ProviderModelName, named.Size, named.Seconds)
	}

	// A first query that answers completed WITHOUT naming a model: the
	// column stays NULL — the answer's silence is the row's.
	recorder.RecordVideoProbeSubmit(ctx, providerclient.VideoProbeSubmit{
		ProviderTaskID: "probe-2",
		Model:          "wan2.7-t2v",
		Resolution:     "720P",
		Seconds:        2,
	})
	recorder.RecordVideoProbeResult(ctx, "probe-2", providerclient.VideoProbeTaskAnswer{
		Status:    rows.VideoTaskCompleted,
		ResultURL: "https://v.mp4",
	})

	var unnamed model.VideoTask
	if err := db.Where("provider_task_id = ?", "probe-2").First(&unnamed).Error; err != nil {
		t.Fatalf("reload unnamed row: %v", err)
	}
	if unnamed.Status != model.VideoTaskCompleted {
		t.Fatalf("the second query lands terminal on the row, got %s", unnamed.Status)
	}
	if unnamed.ServedModel != nil {
		t.Fatalf("an answer that names no model must leave the column NULL, got %v", unnamed.ServedModel)
	}
}

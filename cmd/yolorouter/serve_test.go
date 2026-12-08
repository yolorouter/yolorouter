package main

// The reaper's assembly pin: the video task domain serve runs is wired
// with an upstream querier, and the sweep's queries are what retire and
// settle the rows nobody's client polls. Unwire the assembly and this
// test goes red — a nil-querier sweep confirms nothing, expires nothing,
// and every non-terminal row would be stranded forever.

import (
	"context"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/config"
	"github.com/yolorouter/yolorouter/internal/gateway/osswire"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

func TestReaperWiring(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()

	svc, querier := assembleVideoTasks(db, testutil.ProviderMasterKey(), true, config.GatewayConfig{}, nil)
	if svc == nil || querier == nil {
		t.Fatalf("the assembly must wire the sweep's querier, got svc=%v querier=%v", svc, querier)
	}

	// The behavioral half of the pin: a due task under the wired sweep is
	// claimed and queried. The provider row exists but has no keys, so the
	// poll answers its no-key refusal softly — the claim stamp is what
	// proves the query round ran, and the pending status proves the soft
	// failure changed nothing.
	provider := &model.Provider{Name: "reaper-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	seedDueTask := func(id string) {
		t.Helper()
		expires := now.Add(time.Hour)
		task := &model.VideoTask{
			ID: id, ModelID: 1, ModelName: "m",
			CandidateID: 1, ProviderID: provider.ID, ProviderModelName: "wan2.7-t2v",
			ProviderTaskID: "up-" + id, DestinationVersion: 1,
			Status: model.VideoTaskPending, Size: "1280x720", Seconds: 8,
			ExpiresAt:           &expires,
			UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
		}
		if err := db.Create(task).Error; err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	seedDueTask("vid_reaper_wired")

	if _, err := svc.SweepExpired(context.Background(), now); err != nil {
		t.Fatalf("wired sweep: %v", err)
	}
	var wired model.VideoTask
	if err := db.Where("id = ?", "vid_reaper_wired").First(&wired).Error; err != nil {
		t.Fatalf("reload wired: %v", err)
	}
	if wired.LastPolledAt == nil {
		t.Fatalf("the wired sweep must claim and query the due task (its stamp is the round's proof)")
	}
	if wired.Status != model.VideoTaskPending {
		t.Fatalf("a soft-failed query must not change the row's state, got %s", wired.Status)
	}

	// The contrast that makes the pin bite: the same sweep without a
	// querier skips the query round entirely — no claim, no query. An
	// assembly reverted to the nil-querier shape answers this branch, and
	// the wired row above goes unstamped red. The contrast's row is
	// seeded after the wired round so the round cannot have claimed it.
	seedDueTask("vid_reaper_nil")
	nilSweep := videotask.NewService(osswire.NewVideoStore(db), nil)
	if _, err := nilSweep.SweepExpired(context.Background(), now); err != nil {
		t.Fatalf("nil-querier sweep: %v", err)
	}
	var unwired model.VideoTask
	if err := db.Where("id = ?", "vid_reaper_nil").First(&unwired).Error; err != nil {
		t.Fatalf("reload unwired: %v", err)
	}
	if unwired.LastPolledAt != nil {
		t.Fatalf("a nil-querier sweep must skip the query round entirely — the assembly test reads this stamp as the wiring's proof")
	}
}

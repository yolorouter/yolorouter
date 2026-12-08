package repository

// The two claim variants interlock through one stamp CAS: the client path
// (key-scoped) and the sweep (key-less) can never both believe they won
// the same poll, and a probe row — whose api_key_id is NULL and which no
// key-scoped claim can ever match — is claimable by the sweep alone.

import (
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

func TestClaimPollSweepMutualExclusion(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()

	seed := func(id string, keyID *uint, status string) {
		task := &model.VideoTask{
			ID: id, APIKeyID: keyID, ModelID: 1, ModelName: "m",
			CandidateID: 1, ProviderID: 1, ProviderModelName: "wan2.7-t2v",
			Status: status, Size: "1280x720", Seconds: 8,
			UpstreamSubmittedAt: now, CreatedAt: now, UpdatedAt: now,
		}
		if err := db.Create(task).Error; err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	owned := uint(7)
	seed("vid_raced", &owned, model.VideoTaskPending)
	seed("vid_probe_row", nil, model.VideoTaskPending)
	seed("vid_done", &owned, model.VideoTaskCompleted)

	t0 := now
	t1 := now.Add(time.Second)

	// The client path's claim wins the first round; the sweep's claim on
	// the same never-polled stamp loses — one query, not two.
	if ok, err := ClaimVideoTaskPoll(db, owned, "vid_raced", time.Time{}, t0); err != nil || !ok {
		t.Fatalf("the client claim must win the fresh stamp, got ok=%v err=%v", ok, err)
	}
	if ok, _ := ClaimVideoTaskPollForSweep(db, "vid_raced", time.Time{}, t1); ok {
		t.Fatalf("the sweep must lose the stamp the client just claimed")
	}
	// The sweep claims the NEXT round's stamp; the client's same-stamp
	// claim then loses — the interlock runs both ways.
	if ok, err := ClaimVideoTaskPollForSweep(db, "vid_raced", t0, t1); err != nil || !ok {
		t.Fatalf("the sweep must win the stamp the client held, got ok=%v err=%v", ok, err)
	}
	if ok, _ := ClaimVideoTaskPoll(db, owned, "vid_raced", t0, t1.Add(time.Second)); ok {
		t.Fatalf("the client must lose the stamp the sweep just claimed")
	}
	// A stamp that moved under the reader claims nothing (the CAS's own
	// rule, now holding across both variants).
	if ok, _ := ClaimVideoTaskPollForSweep(db, "vid_raced", t0, t1.Add(time.Second)); ok {
		t.Fatalf("a stale stamp must claim nothing")
	}

	// The probe row: no key exists to claim it with — the key-scoped
	// variant can never match its NULL — and the sweep claims it exactly
	// because its filter is gone.
	if ok, _ := ClaimVideoTaskPoll(db, owned, "vid_probe_row", time.Time{}, t1); ok {
		t.Fatalf("a probe row must be invisible to the key-scoped claim")
	}
	if ok, err := ClaimVideoTaskPollForSweep(db, "vid_probe_row", time.Time{}, t1); err != nil || !ok {
		t.Fatalf("the sweep must claim the probe row the key path never can, got ok=%v err=%v", ok, err)
	}

	// Terminal rows claim nothing on either path: the state machine's
	// one-way rule holds in both claim shapes.
	if ok, _ := ClaimVideoTaskPoll(db, owned, "vid_done", time.Time{}, t1); ok {
		t.Fatalf("a terminal row must not be claimed by the client path")
	}
	if ok, _ := ClaimVideoTaskPollForSweep(db, "vid_done", time.Time{}, t1); ok {
		t.Fatalf("a terminal row must not be claimed by the sweep")
	}
}

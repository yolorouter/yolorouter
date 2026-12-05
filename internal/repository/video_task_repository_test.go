package repository

// The settlement projection: what a completed video task's charge writes
// back onto the request_logs row its submit created — one billing unit per
// row, with the pricing snapshot that decided the bill riding beside it.

import (
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

func TestUpdateRequestLogVideoSettlementWritesPerBillingMode(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	now := time.Now().UTC()

	seed := func(t *testing.T, requestID string) {
		t.Helper()
		row := &model.RequestLog{RequestID: requestID, ModelName: "video-model", StatusCode: 200, CreatedAt: now}
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed request log %s: %v", requestID, err)
		}
	}
	reload := func(t *testing.T, requestID string) model.RequestLog {
		t.Helper()
		var row model.RequestLog
		if err := db.Where("request_id = ?", requestID).First(&row).Error; err != nil {
			t.Fatalf("reload request log %s: %v", requestID, err)
		}
		return row
	}

	t.Run("a per-second bill writes seconds, milliseconds and the snapshot", func(t *testing.T) {
		seed(t, "req-settle-seconds")
		ms := int64(5500)
		if err := UpdateRequestLogVideoSettlement(db, "req-settle-seconds", 6_600_000, true, 6, &ms, 0,
			`{"billing_mode":"video","resolution":"720P","unit_price":1.2}`); err != nil {
			t.Fatalf("project: %v", err)
		}
		row := reload(t, "req-settle-seconds")
		if row.CostMicros != 6_600_000 || !row.CostKnown {
			t.Fatalf("cost = %d known=%v, want 6600000 known", row.CostMicros, row.CostKnown)
		}
		if row.UsageSeconds != 6 || row.UsageMS == nil || *row.UsageMS != 5500 {
			t.Fatalf("usage = %d/%v, want 6 seconds at 5500 ms", row.UsageSeconds, row.UsageMS)
		}
		if row.OutputTokens != 0 {
			t.Fatalf("a per-second bill must not write tokens, got %d", row.OutputTokens)
		}
		want := `{"billing_mode":"video","resolution":"720P","unit_price":1.2}`
		if row.VideoPricingSnapshot != want {
			t.Fatalf("snapshot = %q, want %q", row.VideoPricingSnapshot, want)
		}
	})

	t.Run("a per-million-tokens bill writes the token count and no duration", func(t *testing.T) {
		seed(t, "req-settle-tokens")
		if err := UpdateRequestLogVideoSettlement(db, "req-settle-tokens", 7_560_000, true, 0, nil, 108000,
			`{"billing_mode":"video_token","resolution":"720P","unit_price":70}`); err != nil {
			t.Fatalf("project: %v", err)
		}
		row := reload(t, "req-settle-tokens")
		if row.CostMicros != 7_560_000 || !row.CostKnown {
			t.Fatalf("cost = %d known=%v, want 7560000 known", row.CostMicros, row.CostKnown)
		}
		if row.OutputTokens != 108000 {
			t.Fatalf("output tokens = %d, want 108000", row.OutputTokens)
		}
		if row.UsageSeconds != 0 || row.UsageMS != nil {
			t.Fatalf("a token bill must leave no duration, got %d/%v", row.UsageSeconds, row.UsageMS)
		}
	})

	t.Run("an unknown-cost bill writes zero with cost_known=false", func(t *testing.T) {
		seed(t, "req-settle-unknown")
		ms := int64(5000)
		if err := UpdateRequestLogVideoSettlement(db, "req-settle-unknown", 0, false, 5, &ms, 0, ""); err != nil {
			t.Fatalf("project: %v", err)
		}
		row := reload(t, "req-settle-unknown")
		if row.CostMicros != 0 || row.CostKnown {
			t.Fatalf("cost = %d known=%v, want 0 unknown", row.CostMicros, row.CostKnown)
		}
		if row.UsageSeconds != 5 || row.UsageMS == nil || *row.UsageMS != 5000 {
			t.Fatalf("observed usage must still land, got %d/%v", row.UsageSeconds, row.UsageMS)
		}
		if row.VideoPricingSnapshot != "" {
			t.Fatalf("snapshot = %q, want empty", row.VideoPricingSnapshot)
		}
	})

	t.Run("an empty request id projects nothing", func(t *testing.T) {
		ms := int64(1000)
		if err := UpdateRequestLogVideoSettlement(db, "", 1, true, 1, &ms, 0, "{}"); err != nil {
			t.Fatalf("an empty request id must be a no-op, got %v", err)
		}
	})
}

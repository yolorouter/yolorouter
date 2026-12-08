package osswire

// The video adapter battery: every field of a poll result — the observed
// usage among them — must survive the conversion into the task domain's
// vocabulary, and the task row conversions must carry the usage columns
// both ways. QueryTask itself needs a live poller (a store, a key box, an
// upstream), so the battery holds the conversion QueryTask delegates to,
// plus the row conversions, directly.

import (
	"errors"
	"fmt"
	"testing"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
)

// queryResultFromRows is the conversion QueryTask performs; pin its port.
var _ func(rows.QueryResult) videotask.QueryResult = queryResultFromRows

func strPtrOsswire(v string) *string { return &v }

// translateVideoErr carries the pricing-overflow error onto the kernel
// vocabulary with its arithmetic intact — the numbers the caller's error
// body quotes — and through a wrapped error too, the shape a delivery
// that annotates its failures produces.
func TestTranslateVideoErrCarriesPricingOverflow(t *testing.T) {
	err := translateVideoErr(&videotask.PricingOverflowError{UnitPrice: 5e12, Seconds: 6})
	var overflow *rows.PricingOverflowError
	if !errors.As(err, &overflow) {
		t.Fatalf("the overflow must translate onto the kernel vocabulary, got %v", err)
	}
	if overflow.UnitPrice != 5e12 || overflow.Seconds != 6 {
		t.Fatalf("the translation must keep the arithmetic, got %+v", overflow)
	}

	wrapped := fmt.Errorf("persist video task: %w", &videotask.PricingOverflowError{UnitPrice: 1e13, Seconds: 5})
	if !errors.As(translateVideoErr(wrapped), &overflow) {
		t.Fatalf("a wrapped overflow must translate through, got %v", translateVideoErr(wrapped))
	}
	if overflow.UnitPrice != 1e13 || overflow.Seconds != 5 {
		t.Fatalf("the wrapped translation must keep the arithmetic, got %+v", overflow)
	}
}

func TestQuerierAdapterCarriesUsage(t *testing.T) {
	ms := int64(5500)
	tokens := int64(585938)
	res := queryResultFromRows(rows.QueryResult{
		Status:           rows.VideoTaskCompleted,
		ResultURL:        "https://up.test/v.mp4",
		CoverURL:         "https://up.test/cover.jpg",
		UsageSeconds:     6,
		UsageMs:          &ms,
		CompletionTokens: &tokens,
		ErrorCode:        "upstream_note",
		ErrorMessage:     "kept beside the result",
	})
	// The conversion is a field-for-field map, so every field crosses
	// whatever it holds — the plain fields, the observed usage, and the
	// served model are all pinned here.
	if res.Status != rows.VideoTaskCompleted || res.ResultURL != "https://up.test/v.mp4" ||
		res.CoverURL != "https://up.test/cover.jpg" || res.UsageSeconds != 6 ||
		res.ErrorCode != "upstream_note" || res.ErrorMessage != "kept beside the result" {
		t.Fatalf("the plain fields must cross untouched: %+v", res)
	}
	if res.UsageMs == nil || *res.UsageMs != 5500 {
		t.Fatalf("the observed milliseconds must cross, got %v", res.UsageMs)
	}
	if res.UsageTokens == nil || *res.UsageTokens != 585938 {
		t.Fatalf("the observed token count must cross, got %v", res.UsageTokens)
	}

	// Unobserved usage crosses as absent, not as a zero.
	empty := queryResultFromRows(rows.QueryResult{Status: rows.VideoTaskFailed})
	if empty.UsageMs != nil || empty.UsageTokens != nil {
		t.Fatalf("an answer without usage must carry none: %+v", empty)
	}

	// The served model crosses when the answer names one, and stays nil
	// when it names none — the settlement's repricing reads exactly this.
	named := queryResultFromRows(rows.QueryResult{
		Status:      rows.VideoTaskCompleted,
		ServedModel: strPtrOsswire("wan3.0-video"),
	})
	if named.ServedModel == nil || *named.ServedModel != "wan3.0-video" {
		t.Fatalf("the served model must cross the conversion, got %v", named.ServedModel)
	}
	if empty.ServedModel != nil {
		t.Fatalf("an answer without a served model must carry none, got %v", empty.ServedModel)
	}

	// The task row conversions carry the same observation both ways —
	// each direction asserted on its own, so a converter that drops a
	// field on the way in cannot hide behind the one on the way out.
	in := &rows.VideoTask{
		ID: "vid_x", Status: rows.VideoTaskCompleted, Seconds: 5,
		UsageSeconds: 5, UsageMs: &ms, UsageTokens: &tokens,
		ServedModel:              strPtrOsswire("wan3.0-video"),
		ServedModelPriceFallback: true,
		PricingSnapshot:          `{"billing_mode":"video_token","resolution":"720P","unit_price":70}`,
	}
	stored := rowsVideoToModel(in)
	if stored.PricingSnapshot != in.PricingSnapshot {
		t.Fatalf("the pricing snapshot must reach the stored row, got %q", stored.PricingSnapshot)
	}
	if stored.ServedModel == nil || *stored.ServedModel != "wan3.0-video" {
		t.Fatalf("the served model must reach the stored row, got %v", stored.ServedModel)
	}
	if !stored.ServedModelPriceFallback {
		t.Fatalf("the fallback annotation must reach the stored row")
	}
	round := rowsVideoFromModel(stored)
	if round.ID != "vid_x" || round.UsageSeconds != 5 {
		t.Fatalf("the plain columns must round-trip: %+v", round)
	}
	if round.ServedModel == nil || *round.ServedModel != "wan3.0-video" {
		t.Fatalf("the served model must round-trip, got %v", round.ServedModel)
	}
	if !round.ServedModelPriceFallback {
		t.Fatalf("the fallback annotation must round-trip")
	}

	if round.UsageMs == nil || *round.UsageMs != 5500 || round.UsageTokens == nil || *round.UsageTokens != 585938 {
		t.Fatalf("the row round trip must keep the usage observation: %+v", round)
	}
	if round.PricingSnapshot != in.PricingSnapshot {
		t.Fatalf("the pricing snapshot must survive the round trip, got %q", round.PricingSnapshot)
	}

	// And an unobserved row stays unobserved through the same trip — an
	// empty snapshot included: an empty one is the legacy mark, and a
	// converter inventing a value (or an adapter dropping a real one into
	// nothing) would re-price history. The served model's facts round-trip
	// the same way: a row with neither fact keeps neither — no served
	// model and no fallback annotation invented by the conversion.
	plainRow := &rows.VideoTask{ID: "vid_y"}
	plain := rowsVideoFromModel(rowsVideoToModel(plainRow))
	if plain.UsageMs != nil || plain.UsageTokens != nil || plain.PricingSnapshot != "" {
		t.Fatalf("unobserved usage and an empty snapshot must stay empty: %+v", plain)
	}
	if plain.ServedModel != nil || plain.ServedModelPriceFallback {
		t.Fatalf("a bare row must round-trip without a served model or a fallback, got %v / %v", plain.ServedModel, plain.ServedModelPriceFallback)
	}
}

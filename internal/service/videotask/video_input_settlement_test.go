package videotask

// The input-side settlement battery: what a completion's input metering
// adds to the bill. One family meters its input — the reference clips it
// took ride into the usage total the querier hands over, and the
// pictures it took answer their own count that the settlement prices
// past the row's free quota — and every other family's rows keep the
// settlement exactly as it always read.

import (
	"context"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
)

// newInputFixture builds a pricedFixture whose one candidate is renamed
// onto a chosen provider model, so a settlement case can name the row
// whose input-side terms (or lack of them) it exercises.
func newInputFixture(t *testing.T, providerModel string, sellPrice float64) *pricedFixture {
	t.Helper()
	f := newPricedFixture(t, sellPrice, nil)
	if err := f.db.Model(&model.Provider{}).Where("id = ?", f.candidate.ProviderID).
		Update("base_url", "https://api.minimax.cn").Error; err != nil {
		t.Fatalf("repoint provider: %v", err)
	}
	if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
		Update("provider_model_name", providerModel).Error; err != nil {
		t.Fatalf("rename provider model: %v", err)
	}
	// The fixture's in-memory candidate must read the rename too: the task
	// rows this battery builds commit the name the settlement prices by.
	f.candidate.ProviderModelName = providerModel
	return f
}

func (f *pricedFixture) inputTask(requestID string, seconds int) *rows.VideoTask {
	task := f.task(seconds)
	task.ProviderModelName = f.candidate.ProviderModelName
	task.RequestID = requestID
	return task
}

// answerWithImages is one completed observation whose input-side figures
// ride beside the usage: the picture count the metering family's
// completion answers with, nil when the answer named none.
func answerWithImages(images *int64, seconds int) QueryResult {
	ms := int64(seconds) * 1000
	return QueryResult{
		Status: rows.VideoTaskCompleted, ResultURL: "https://v",
		UsageSeconds: seconds, UsageMs: &ms, InputImageCount: images,
	}
}

func images(n int64) *int64 { return &n }

// TestTotalSecondsSettlement pins the seconds axis: a reference-clip
// completion's billable length is the usage total the parse read — input
// plus output, the query page's own equation — and the settlement bills
// that total whole, past the seconds the task itself asked for, with the
// same seconds projecting onto the request row. A task without reference
// media keeps the output path exactly as it always read.
func TestTotalSecondsSettlement(t *testing.T) {
	t.Run("a reference-clip task settles on the metered total", func(t *testing.T) {
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-total", f.apiKey.ID, now)
		task := f.inputTask("req-total", 6) // asked 6 output seconds; 3 more ride as clip input
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(nil, 9)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		// Nine metered seconds at 0.5 — input and output together — not
		// the six the task asked for, and not a clip at the ask.
		if !got.Billed || got.BilledMicros != 4_500_000 {
			t.Fatalf("the total must settle whole, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if got.UsageSeconds != 9 {
			t.Fatalf("the row must carry the metered total, got %d", got.UsageSeconds)
		}
		if f.spent(t) != 4_500_000 {
			t.Fatalf("the key's spend must rise by the total, got %d", f.spent(t))
		}
		var row model.RequestLog
		if err := f.db.Where("request_id = ?", "req-total").First(&row).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if row.CostMicros != 4_500_000 || !row.CostKnown || row.UsageSeconds != 9 {
			t.Fatalf("the request row must carry the total's cost and seconds, got cost=%d known=%v seconds=%d",
				row.CostMicros, row.CostKnown, row.UsageSeconds)
		}
	})

	t.Run("a task without reference media keeps the output path", func(t *testing.T) {
		f := newPricedFixture(t, 0.5, nil)
		now := time.Now()
		task := f.inputTask("", 6)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		// The same shape every pre-metering completion answered: an
		// output length and no input figures at all.
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(nil, 6)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 3_000_000 {
			t.Fatalf("the output path must settle as it always did, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
	})
}

// TestInputImageOverage pins the picture axis: the count a completion
// answers with — every picture the task took, first, last, and reference
// frames summed — prices past the row's free quota at the row's own
// per-image constant, and the one amount lands on both sides at once,
// the caller's charge and the request row's recorded cost. The
// constants themselves are the dialect layer's pins; what lands here is
// that the right row's terms price the right bill.
func TestInputImageOverage(t *testing.T) {
	t.Run("pictures past the quota bill the row's own constant", func(t *testing.T) {
		f := newInputFixture(t, "MiniMax-H3-Lite", 0.5)
		now := time.Now()
		seedVideoRequestLog(t, f.db, "req-overage", f.apiKey.ID, now)
		task := f.inputTask("req-overage", 6)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		// Six pictures against a five-picture quota: one picture past, at
		// the Lite row's 0.13 — on top of the six observed seconds.
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(images(6), 6)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 3_000_000+130_000 {
			t.Fatalf("one picture past the Lite quota must add 0.13, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		if f.spent(t) != 3_130_000 {
			t.Fatalf("the caller's charge must carry the surcharge, spent=%d", f.spent(t))
		}
		var stored rows.VideoTask
		if err := f.db.Where("id = ?", task.ID).First(&stored).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if stored.UsageInputImages == nil || *stored.UsageInputImages != 6 {
			t.Fatalf("the row must keep the answer's count, got %v", stored.UsageInputImages)
		}
		// The cost side records the same amount: one bill, both faces.
		var logRow model.RequestLog
		if err := f.db.Where("request_id = ?", "req-overage").First(&logRow).Error; err != nil {
			t.Fatalf("reload request log: %v", err)
		}
		if logRow.CostMicros != 3_130_000 || !logRow.CostKnown {
			t.Fatalf("the recorded cost must equal the charge, got cost=%d known=%v", logRow.CostMicros, logRow.CostKnown)
		}
	})

	t.Run("the H3-Max quota is its own two", func(t *testing.T) {
		f := newInputFixture(t, "MiniMax-H3-Max", 0.5)
		now := time.Now()
		task := f.inputTask("", 6)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		// Three pictures against the extended row's two-picture quota: one
		// past, at the Max row's own 0.50.
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(images(3), 6)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 3_000_000+500_000 {
			t.Fatalf("one picture past the Max quota must add 0.50, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
	})

	t.Run("exactly the quota adds nothing", func(t *testing.T) {
		f := newInputFixture(t, "MiniMax-H3-Lite", 0.5)
		now := time.Now()
		task := f.inputTask("", 6)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(images(5), 6)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 3_000_000 {
			t.Fatalf("the free quota's own edge must add nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
	})

	t.Run("an answer without a count adds nothing", func(t *testing.T) {
		f := newInputFixture(t, "MiniMax-H3-Lite", 0.5)
		now := time.Now()
		task := f.inputTask("", 6)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(nil, 6)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 3_000_000 {
			t.Fatalf("no stated count must add nothing, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
		var stored rows.VideoTask
		if err := f.db.Where("id = ?", task.ID).First(&stored).Error; err != nil {
			t.Fatalf("reload task: %v", err)
		}
		if stored.UsageInputImages != nil {
			t.Fatalf("an answer without a count must leave the column NULL, got %v", stored.UsageInputImages)
		}
	})

	t.Run("a non-metering row prices no overage", func(t *testing.T) {
		// A count cannot arrive here by the wire — only the metering
		// family's answers carry one — but a row spelling, a hand-seeded
		// column, or a future answer shape must not price the surcharge on
		// a row whose page publishes no picture terms.
		f := newInputFixture(t, "wan2.7-t2v", 0.5)
		now := time.Now()
		task := f.inputTask("", 9)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(images(9), 9)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 4_500_000 {
			t.Fatalf("a row without picture terms must bill seconds only, got billed=%v micros=%d", got.Billed, got.BilledMicros)
		}
	})

	t.Run("a bill whose base cost is unknown stays unknown", func(t *testing.T) {
		f := newInputFixture(t, "MiniMax-H3-Lite", 0.5)
		if err := f.db.Model(&rows.ModelCandidate{}).Where("id = ?", f.candidate.ID).
			Updates(map[string]any{"billing_mode": rows.BillingModeToken, "video_pricing_tiers": ""}).Error; err != nil {
			t.Fatalf("unprice the candidate: %v", err)
		}
		now := time.Now()
		task := f.inputTask("", 6)
		if err := f.svc.Create(context.Background(), task, now); err != nil {
			t.Fatalf("create: %v", err)
		}
		f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(images(9), 6)}}
		got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if !got.Billed || got.BilledMicros != 0 || f.spent(t) != 0 {
			t.Fatalf("an unpriceable base must not bill a bare surcharge, got billed=%v micros=%d spent=%d",
				got.Billed, got.BilledMicros, f.spent(t))
		}
	})

	t.Run("the settlement reads the row's terms, not the ask's count", func(t *testing.T) {
		// The direct reading of the arithmetic, off a row: the quota and
		// the per-image constant come from the row the task committed to.
		ms := int64(6000)
		six := int64(6)
		bill := settleBill(&rows.VideoTask{
			ProviderModelName: "MiniMax-H3-Lite",
			PricingSnapshot:   task_PricedSnapshot(),
			UsageSeconds:      6, UsageMs: &ms, UsageInputImages: &six,
		})
		if !bill.costKnown || bill.costMicros != 1_200_000+130_000 {
			t.Fatalf("settleBill overage = %d known=%v, want six 0.2 seconds plus one 0.13 picture",
				bill.costMicros, bill.costKnown)
		}
	})
}

// TestH3MaxInputVideoPricedAsOutput pins the one deliberate gap: the
// extended row's page prices its input clip seconds separately from the
// output (0.97 against 0.50 a second at 768P, the pricing page's own
// table), and this gateway does not carry that second price — the row's
// input seconds ride the output tier's snapshot price like every other
// row's, and the cost side under-reads the vendor's bill by the
// difference. Carrying the differential would mean a second price axis
// on the price data model for one row of one family; the gap is
// recorded here so the day it is carried has a pin to start from.
func TestH3MaxInputVideoPricedAsOutput(t *testing.T) {
	f := newInputFixture(t, "MiniMax-H3-Max", 0.5)
	now := time.Now()
	seedVideoRequestLog(t, f.db, "req-max-input", f.apiKey.ID, now)
	task := f.inputTask("req-max-input", 6)
	if err := f.svc.Create(context.Background(), task, now); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Nine metered seconds — six output, three of clip input — all priced
	// at the snapshot's output-tier 0.50: 4,500,000, not the
	// 6×0.50 + 3×0.97 = 5,910,000 the vendor's own two prices would sum.
	f.svc.querier = &stubQuerier{answers: []QueryResult{answerWithImages(nil, 9)}}
	got, err := f.svc.Get(context.Background(), f.apiKey.ID, task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	if !got.Billed || got.BilledMicros != 4_500_000 {
		t.Fatalf("the Max row's input seconds must ride the output tier's price, got billed=%v micros=%d",
			got.Billed, got.BilledMicros)
	}
	var logRow model.RequestLog
	if err := f.db.Where("request_id = ?", "req-max-input").First(&logRow).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	if logRow.CostMicros != 4_500_000 {
		t.Fatalf("the cost side must under-read by the same gap, got %d", logRow.CostMicros)
	}

	// And the direct reading: the metered total, whole, at the output
	// tier's unit — the input seconds never meet a second price.
	ms := int64(9000)
	bill := settleBill(&rows.VideoTask{
		ProviderModelName: "MiniMax-H3-Max",
		PricingSnapshot:   `{"billing_mode":"video","resolution":"768P","unit_price":0.5}`,
		UsageSeconds:      9, UsageMs: &ms,
	})
	if !bill.costKnown || bill.costMicros != 4_500_000 {
		t.Fatalf("the Max row's total must price at the output unit alone, got %d known=%v", bill.costMicros, bill.costKnown)
	}
}

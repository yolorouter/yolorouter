package gateway

// Five billing behaviors end to end through the relay HTTP
// entry, the real video task domain, and the real store over the same
// database — with the vendor behind a scripted fake upstream. Scenario
// one's probe chain lives in this directory's external test package
// (video_probe_e2e_test.go, package gateway_test): the probe paths sit
// in the admin services, which this package's test build cannot import
// without a cycle, and that file drives them through their own service
// pair. The admin-side probe drills — the mid-probe deletion gates among
// them — live across that cycle wall in
// internal/service/modeladmin/probe_deleted_model_test.go.

import (
	"strings"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
)

// sweepService rebuilds the video task domain's sweeper over the same
// database the relay runs on, with the real poller querier wired — the
// assembly the serve loop performs, rebuilt here so a test can run one
// sweep round on demand. The relay's own instance shares the database and
// the CAS-protected stamps, so the two never double-query.
func sweepService(t *testing.T, rig *videoRig) *videotask.Service {
	t.Helper()
	poller := NewVideoTaskPoller(testStoreFrom(rig.db), rig.svc.secrets, rig.svc.client)
	return videotask.NewService(testVideoStoreFrom(rig.db), testVideoQuerierAdapter{poller: poller})
}

// Scenario two: a submitted task nobody polls is settled by the background
// sweep — the completion the fake upstream holds lands in one round, the
// charge books on the key, and the request row the submit wrote is
// back-filled with the settled cost.
func TestE2EActiveSweep(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":8}}`,
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"swept","seconds":8}`)
	if w.Code != 200 {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)

	var pending VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&pending).Error; err != nil {
		t.Fatalf("load pending task: %v", err)
	}
	if pending.Status != VideoTaskPending || pending.LastPolledAt != nil {
		t.Fatalf("the submit must leave an unpolled pending task, got %s / %v", pending.Status, pending.LastPolledAt)
	}

	sweep := sweepService(t, rig)
	if _, err := sweep.SweepExpired(t.Context(), time.Now().UTC()); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	var settled VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&settled).Error; err != nil {
		t.Fatalf("reload settled task: %v", err)
	}
	if settled.Status != VideoTaskCompleted || !settled.Billed {
		t.Fatalf("one sweep round must settle the unpolled task, got %s billed=%v", settled.Status, settled.Billed)
	}
	if settled.BilledMicros != 4_000_000 {
		t.Fatalf("billed = %d, want the observed seconds at the row's own price 4000000", settled.BilledMicros)
	}
	if spent := rig.keySpent(t); spent != 4_000_000 {
		t.Fatalf("the key's spend must book the sweep's charge, got %d", spent)
	}
	var log model.RequestLog
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&log).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	if log.CostMicros != 4_000_000 || !log.CostKnown {
		t.Fatalf("the request row must be back-filled with the settled cost, got cost=%d known=%v", log.CostMicros, log.CostKnown)
	}
	if log.UsageSeconds != 8 || log.UsageMS == nil || *log.UsageMS != 8000 {
		t.Fatalf("the request row must carry the observed usage, got %ds at %v", log.UsageSeconds, log.UsageMS)
	}
}

// Scenario three: the vendor's usage block names a served model different
// from the one the submit used (the downgrade shape), and the settlement
// re-prices both records — the task's charge and the request row's cost —
// at the served model's own tier.
func TestE2EServedModelRepricesBothSides(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 0.5, nil) // the submit-time snapshot: wildcard sell 0.5
	// The served model's own candidate, on the same provider, prices the
	// 720P rung at 0.3 — the lookup crosses models, keyed by provider and
	// provider model name, so the candidate lives under its own gateway
	// model row (the (model, provider) unique key keeps the prime and
	// standard mappings on separate rows).
	standardModel := &model.Model{Name: "wan3.0-video-standard", ManagementStatus: ModelStatusEnabled, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := rig.db.Create(standardModel).Error; err != nil {
		t.Fatalf("seed standard model: %v", err)
	}
	standard := &ModelCandidate{
		ModelID: standardModel.ID, ProviderID: rigKeyProviderID(t, rig), ProviderModelName: "wan3.0-video",
		BillingMode: BillingModeVideo, SortOrder: 2,
		VideoPricingTiers:  `{"tiers":[{"resolution":"720P","purchase_price":0.15,"sell_price":0.3}]}`,
		ManagementStatus:   ModelCandidateStatusEnabled,
		VerificationStatus: ModelVerificationStatusPassed, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := rig.db.Create(standard).Error; err != nil {
		t.Fatalf("seed served candidate: %v", err)
	}
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		wanTaskSuccessBody, // verbatim: served_model wan3.0-video, duration 5.0
	}

	_, w := rig.submit(t, `{"model":"video-model","prompt":"downgraded","seconds":8,"size":"1280x720"}`)
	if w.Code != 200 {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	rig.poll(t, rig.key, jobID)
	rig.agePoll(t, jobID)
	rig.poll(t, rig.key, jobID)

	var settled VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&settled).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if settled.Status != VideoTaskCompleted || !settled.Billed {
		t.Fatalf("the downgrade must complete and settle, got %s billed=%v", settled.Status, settled.Billed)
	}
	if settled.ServedModel == nil || *settled.ServedModel != "wan3.0-video" {
		t.Fatalf("the row must record the served model, got %v", settled.ServedModel)
	}
	if settled.ServedModelPriceFallback {
		t.Fatalf("the served model's own price decided the settlement — no fallback")
	}
	// Both sides re-priced: 5000ms at the served model's 720P sell rung
	// (0.3 yuan/s), not the submit-time snapshot's 0.5.
	if settled.BilledMicros != 1_500_000 {
		t.Fatalf("billed = %d, want the served model's price 1500000", settled.BilledMicros)
	}
	var log model.RequestLog
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&log).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	if log.CostMicros != 1_500_000 {
		t.Fatalf("the request row's cost must re-price with the settlement, got %d", log.CostMicros)
	}
	if !strings.Contains(log.VideoPricingSnapshot, `"unit_price":0.3`) {
		t.Fatalf("the request row must project the served model's pricing, got %q", log.VideoPricingSnapshot)
	}
}

// Scenario four, observed-beats-stand-in leg: an 8-second ask whose
// completion reports 5.5 observed seconds bills the observed milliseconds
// (and the whole-second projection rounds the same figure) — the stand-in
// never fires when the vendor reported a duration.
func TestE2ERequestedSecondsFallback(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 0.5, nil)
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"},"usage":{"duration":5.5}}`,
	}
	task := submitUntilCompleted(t, rig, `{"model":"video-model","prompt":"observed wins","seconds":8,"size":"1280x720"}`)
	if task.UsageMs == nil || *task.UsageMs != 5500 {
		t.Fatalf("usage ms = %v, want the vendor's own 5500", task.UsageMs)
	}
	if task.UsageSeconds != 6 {
		t.Fatalf("usage seconds = %d, want the observed figure rounded to 6", task.UsageSeconds)
	}
	observed := readTaskThroughDomain(t, rig, task.ID)
	if observed.UsageMs == nil || *observed.UsageMs != 5500 {
		t.Fatalf("the observation must survive the read back, got %v", observed.UsageMs)
	}
}

// Scenario four, stand-in leg through the sweep: a never-polled task whose
// completion reports no duration anywhere bills the seconds the submit
// asked for when the sweep's query lands it.
func TestE2EActiveSweepUsesRequestedSeconds(t *testing.T) {
	rig := newVideoRig(t, "wan2.7-t2v")
	rig.priceVideo(t, 0.5, nil)
	// The completion carries no usage block at all — nothing to read.
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/v.mp4"}}`,
	}
	_, w := rig.submit(t, `{"model":"video-model","prompt":"stand-in","seconds":8}`)
	if w.Code != 200 {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)

	sweep := sweepService(t, rig)
	if _, err := sweep.SweepExpired(t.Context(), time.Now().UTC()); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	var settled VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&settled).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if !settled.Billed || settled.BilledMicros != 4_000_000 {
		t.Fatalf("the sweep must bill the requested seconds, got billed=%v micros=%d", settled.Billed, settled.BilledMicros)
	}
	if settled.UsageSeconds != 8 || settled.UsageMs == nil || *settled.UsageMs != 8000 {
		t.Fatalf("the stand-in must land as the observation, got %ds at %v", settled.UsageSeconds, settled.UsageMs)
	}
}

// The multipart arm of the column pick: a sender that writes one
// reference video as a bare JSON object under the reference_videos
// field — the per-element spelling the strict parser takes beside the
// array — submits the same input video the array spelling does, and the
// reservation prices the tier's column for it. The census walks the
// rendered snapshot the row stores, not a JSON key, so this family holds
// the door's other body shape to the same bill.
func TestE2EInputVideoColumnPicksPerMultipartObjectPart(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	column := 0.3
	tiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{{
		Resolution: "", PurchasePrice: 0.5, SellPrice: 0.5,
		InputVideoPurchasePrice: &column, InputVideoSellPrice: &column,
	}}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
		Update("video_pricing_tiers", tiers).Error; err != nil {
		t.Fatalf("price candidate: %v", err)
	}
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/out.mp4"},"usage":{"duration":5}}`,
	}
	_, w := rig.submitMultipart(t, map[string]string{
		"model": "video-model", "prompt": "carry",
		"seconds": "8", "size": "1280x720",
		"reference_videos": `{"video_url":"https://example.test/v.mp4"}`,
	})
	if w.Code != 200 {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	var carried VideoTask
	if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&carried).Error; err != nil {
		t.Fatalf("reload carried: %v", err)
	}
	if carried.EstimatedMicros != 2_400_000 {
		t.Fatalf("the object-part submit must reserve on the column, got %d want 8s at 0.3", carried.EstimatedMicros)
	}
	if !strings.Contains(carried.PricingSnapshot, `"input_video":true`) {
		t.Fatalf("the snapshot must record the column it priced on, got %s", carried.PricingSnapshot)
	}
}

// rigKeyProviderID reads the provider the rig's primary candidate maps
// through — the served-model repricing searches that provider's candidates.
func rigKeyProviderID(t *testing.T, rig *videoRig) uint {
	t.Helper()
	var cand ModelCandidate
	if err := rig.db.Where("model_id = ? AND provider_model_name = ?", rig.modelID, "wan2.7-t2v").
		First(&cand).Error; err != nil {
		t.Fatalf("load primary candidate: %v", err)
	}
	return cand.ProviderID
}

// The input-video column: a submit that carries reference videos prices
// on the tier's declared column — the reserved bound at submit, the
// settled bill on the same frozen price — while a submit without them
// keeps the base rung, and reference images alone never tip the pick.
func TestE2EInputVideoColumnPicksPerCarriedVideo(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	column := 0.3
	tiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{{
		Resolution: "", PurchasePrice: 0.5, SellPrice: 0.5,
		InputVideoPurchasePrice: &column, InputVideoSellPrice: &column,
	}}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
		Update("video_pricing_tiers", tiers).Error; err != nil {
		t.Fatalf("price candidate: %v", err)
	}
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/out.mp4"},"usage":{"duration":5}}`,
	}
	_, w := rig.submit(t, `{"model":"video-model","prompt":"carry","seconds":8,"size":"1280x720",`+
		`"reference_videos":[{"video_url":"https://example.test/v.mp4"}]}`)
	if w.Code != 200 {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	var carried VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&carried).Error; err != nil {
		t.Fatalf("reload carried: %v", err)
	}
	if carried.EstimatedMicros != 2_400_000 {
		t.Fatalf("the carried submit must reserve on the column, got %d want 8s at 0.3", carried.EstimatedMicros)
	}
	if !strings.Contains(carried.PricingSnapshot, `"input_video":true`) {
		t.Fatalf("the snapshot must record the column it priced on, got %s", carried.PricingSnapshot)
	}
	rig.poll(t, rig.key, jobID)
	rig.agePoll(t, jobID)
	rig.poll(t, rig.key, jobID)
	if err := rig.db.Where("id = ?", jobID).First(&carried).Error; err != nil {
		t.Fatalf("reload settled: %v", err)
	}
	if carried.BilledMicros != 1_500_000 {
		t.Fatalf("the carried settle must bill on the column, got %d want 5s at 0.3", carried.BilledMicros)
	}

	// The same table, a submit with reference images only: the base rung
	// answers, because the vendor's column is about input videos.
	rig.upstream.tasks["up-task-2"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/out2.mp4"},"usage":{"duration":5}}`,
	}
	_, w = rig.submit(t, `{"model":"video-model","prompt":"still","seconds":8,"size":"1280x720",`+
		`"reference_images":[{"image_url":"https://example.test/i.png"}]}`)
	if w.Code != 200 {
		t.Fatalf("image submit status = %d, body %s", w.Code, w.Body.String())
	}
	var images VideoTask
	if err := rig.db.Where("id = ?", jobIDOf(t, w)).First(&images).Error; err != nil {
		t.Fatalf("reload images: %v", err)
	}
	if images.EstimatedMicros != 4_000_000 {
		t.Fatalf("an image-carrying submit must keep the base rung, got %d want 8s at 0.5", images.EstimatedMicros)
	}
	if strings.Contains(images.PricingSnapshot, `"input_video":true`) {
		t.Fatalf("the snapshot must not claim the column, got %s", images.PricingSnapshot)
	}
}

// The served-model reprice crosses models on the same column it priced
// on: a downgrade of a video-carrying submit reads the served
// candidate's input-video rung, not its base one.
func TestE2EServedModelRepricesOnTheInputVideoColumn(t *testing.T) {
	rig := newVideoRig(t, "wan3.0-video")
	base, column := 0.5, 0.3
	tiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{{
		Resolution: "", PurchasePrice: base, SellPrice: base,
		InputVideoPurchasePrice: &column, InputVideoSellPrice: &column,
	}}})
	if err != nil {
		t.Fatalf("marshal tiers: %v", err)
	}
	if err := rig.db.Model(&ModelCandidate{}).Where("model_id = ?", rig.modelID).
		Update("video_pricing_tiers", tiers).Error; err != nil {
		t.Fatalf("price candidate: %v", err)
	}
	servedModel := &model.Model{Name: "wan3.0-video-served", ManagementStatus: ModelStatusEnabled, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := rig.db.Create(servedModel).Error; err != nil {
		t.Fatalf("seed served model: %v", err)
	}
	servedBase, servedColumn := 0.4, 0.2
	servedTiers, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{{
		Resolution: "", PurchasePrice: servedBase, SellPrice: servedBase,
		InputVideoPurchasePrice: &servedColumn, InputVideoSellPrice: &servedColumn,
	}}})
	if err != nil {
		t.Fatalf("marshal served tiers: %v", err)
	}
	var primary ModelCandidate
	if err := rig.db.Where("model_id = ? AND provider_model_name = ?", rig.modelID, "wan3.0-video").First(&primary).Error; err != nil {
		t.Fatalf("load primary candidate: %v", err)
	}
	served := &ModelCandidate{
		ModelID: servedModel.ID, ProviderID: primary.ProviderID, ProviderModelName: "wan3.0-video-prime",
		BillingMode: BillingModeVideo, SortOrder: 2,
		VideoPricingTiers:  servedTiers,
		ManagementStatus:   ModelCandidateStatusEnabled,
		VerificationStatus: ModelVerificationStatusPassed, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := rig.db.Create(served).Error; err != nil {
		t.Fatalf("seed served candidate: %v", err)
	}
	rig.upstream.tasks["up-task-1"] = []string{
		`{"output":{"task_status":"RUNNING"},"usage":{}}`,
		`{"output":{"task_status":"SUCCEEDED","video_url":"` + rig.server.URL + `/media/out.mp4"},"usage":{"served_model":"wan3.0-video-prime","duration":5.0}}`,
	}
	_, w := rig.submit(t, `{"model":"video-model","prompt":"carried","seconds":8,"size":"1280x720",`+
		`"reference_videos":[{"video_url":"https://example.test/v.mp4"}]}`)
	if w.Code != 200 {
		t.Fatalf("submit status = %d, body %s", w.Code, w.Body.String())
	}
	jobID := jobIDOf(t, w)
	rig.poll(t, rig.key, jobID)
	rig.agePoll(t, jobID)
	rig.poll(t, rig.key, jobID)
	var settled VideoTask
	if err := rig.db.Where("id = ?", jobID).First(&settled).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	// Five observed seconds at the served candidate's input-video rung
	// (0.2), not its base (0.4) nor the submit-time column (0.3).
	if settled.BilledMicros != 1_000_000 {
		t.Fatalf("billed = %d, want the served column 1000000", settled.BilledMicros)
	}
	var log model.RequestLog
	if err := rig.db.Where("request_id = ?", "req-video-e2e").First(&log).Error; err != nil {
		t.Fatalf("reload request log: %v", err)
	}
	if !strings.Contains(log.VideoPricingSnapshot, `"unit_price":0.2`) {
		t.Fatalf("the request row must project the served column, got %q", log.VideoPricingSnapshot)
	}
}

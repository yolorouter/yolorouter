package modeladmin_test

// The mapping probes' video arm probe rows: every entry — standalone,
// test-and-create, the enable branch, the queue, the retest — funnels
// through runCandidateProbes, so an accepted video submit lands as a
// probe task row wherever the admin triggered it from. These tests run
// the chain for real: the production HTTPProviderClient against a local
// fake ark upstream, with the ark detector and the verification gate
// pointed at the stub (the cross-package seams their comments describe).
//
// The fixture's own CreateProvider already exercises the key-verification
// video arm on the same stub, which lands a probe row of its own — so
// every assertion here reads the DELTA: the rows before, the rows after,
// and the new row's fields.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/service/provider"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/testutil"

	"gorm.io/gorm"
)

// videoProbeUpstream is a fake ark host for the mapping probes: the chat
// route is never asked by a video-shaped mapping (it probes through the
// task dialect), and the submit and task routes are origin-absolute ark.
func videoProbeUpstream(t *testing.T, taskAnswer func() string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"InternalServiceError","message":"the model does not support chat"}}`))
		case r.URL.Path == videos.ArkSubmitPath:
			_, _ = w.Write([]byte(`{"id":"cgt-1"}`))
		case strings.HasPrefix(r.URL.Path, videos.ArkTaskPathPrefix):
			_, _ = w.Write([]byte(taskAnswer()))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newVideoProbeModelService assembles the production wiring: a model
// service over one real database and the real HTTP probe client, with
// one stored provider whose key already verified through the video arm
// against the stub (the create-time verification IS the key-verification
// video arm).
func newVideoProbeModelService(t *testing.T, taskAnswer func() string) (*modeladmin.ModelService, uint, *httptest.Server, *gorm.DB) {
	t.Helper()
	restoreGate := providerclient.ReplaceMediaDialectGateForTest(func(string) bool { return true })
	t.Cleanup(restoreGate)
	restoreArk := providerclient.ReplaceArkBaseDetectorForTest(func(string) bool { return true })
	t.Cleanup(restoreArk)

	db := testutil.NewSQLiteDB(t)
	secrets := testutil.ProviderSecrets()
	realClient := providerclient.NewHTTPProviderClient(true, nil)
	providerSvc := provider.NewProviderService(db, secrets, realClient)
	upstream := videoProbeUpstream(t, taskAnswer)
	providerView, err := providerSvc.CreateProvider(context.Background(), provider.CreateProviderInput{
		Name: "video-mapping-provider", BaseURL: upstream.URL + "/api/v3",
		KeyLabel: "k1", KeyPlaintext: "sk-abcdefghijklmnopqrstuvwxyz1234",
		TestModel: "doubao-seedance-2-0-260128", ManagementStatus: model.ProviderStatusEnabled,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateProvider failed: %v", err)
	}
	svc := modeladmin.NewModelService(db, secrets, realClient)
	return svc, providerView.ID, upstream, db
}

func probeRows(t *testing.T, db *gorm.DB) []model.VideoTask {
	t.Helper()
	var rows []model.VideoTask
	if err := db.Where("source = ?", "probe").Order("created_at ASC").Find(&rows).Error; err != nil {
		t.Fatalf("read probe rows: %v", err)
	}
	return rows
}

func newRowsSince(t *testing.T, db *gorm.DB, before []model.VideoTask) []model.VideoTask {
	t.Helper()
	seen := map[string]bool{}
	for _, row := range before {
		seen[row.ID] = true
	}
	var out []model.VideoTask
	for _, row := range probeRows(t, db) {
		if !seen[row.ID] {
			out = append(out, row)
		}
	}
	return out
}

// The standalone probe stores nothing about the mapping — but its video
// submit is a real render, and the row it lands says so: provider joined,
// no model, no candidate, no price, the probe's own ask.
func TestCandidateProbeStandaloneProbeRowRecordsTheSubmit(t *testing.T) {
	svc, providerID, _, db := newVideoProbeModelService(t, func() string {
		return `{"id":"cgt-1","status":"running"}`
	})
	before := probeRows(t, db)

	report, err := svc.ProbeProviderModel(context.Background(), providerID, "doubao-seedance-2-0-260128",
		[]string{model.OutputModalityVideo})
	if err != nil {
		t.Fatalf("ProbeProviderModel failed: %v", err)
	}
	if !report.Report.Basic.Passed() {
		t.Fatalf("the video probe must pass against the stub, got %+v", report.Report.Basic)
	}

	rows := newRowsSince(t, db, before)
	if len(rows) != 1 {
		t.Fatalf("exactly one probe row must land per probe, got %d", len(rows))
	}
	row := rows[0]
	if row.ProviderID != providerID || row.ModelID != 0 || row.CandidateID != 0 {
		t.Fatalf("the standalone probe joins through the provider and nothing else, got provider=%d model=%d candidate=%d", row.ProviderID, row.ModelID, row.CandidateID)
	}
	if row.APIKeyID != nil {
		t.Fatalf("a probe row belongs to no key, got %d", *row.APIKeyID)
	}
	if row.ProviderKeyID == nil || *row.ProviderKeyID != "1234" {
		t.Fatalf("the row must record the provider credential's display suffix, got %v", row.ProviderKeyID)
	}
	if row.ModelName != "doubao-seedance-2-0-260128" || row.ProviderModelName != "doubao-seedance-2-0-260128" {
		t.Fatalf("both name columns must carry the probed model, got %q / %q", row.ModelName, row.ProviderModelName)
	}
	if row.Size != "480p" || row.Seconds != 4 {
		t.Fatalf("the row must carry the probe's own ask (ark: 480p, 4s), got %q / %d", row.Size, row.Seconds)
	}
	if row.PricingSnapshot != "" || row.EstimatedMicros != 0 {
		t.Fatalf("a probe with no candidate row carries no snapshot and no estimate, got %q / %d", row.PricingSnapshot, row.EstimatedMicros)
	}
	if row.Status != model.VideoTaskProcessing {
		t.Fatalf("a RUNNING first query must leave the row on the clock, got %s", row.Status)
	}
}

// The test-and-create flow probes before any candidate row exists: its
// probe row joins through the parent model, with no candidate and no
// price — the mapping being probed is not stored yet.
func TestCandidateProbeTestAndCreateProbeRowRecordsTheSubmit(t *testing.T) {
	svc, providerID, _, db := newVideoProbeModelService(t, func() string {
		return `{"id":"cgt-1","status":"running"}`
	})
	now := time.Now().UTC()
	videoModel, err := svc.CreateModel(modeladmin.CreateModelInput{
		Name: "video-mapping", OutputModalities: []string{model.OutputModalityVideo},
	}, now)
	if err != nil {
		t.Fatalf("create video model: %v", err)
	}
	before := probeRows(t, db)

	result, err := svc.TestAndCreateCandidate(context.Background(), videoModel.ID, modeladmin.CreateCandidateInput{
		ProviderID: providerID, ProviderModelName: "doubao-seedance-2-0-260128",
		ManagementStatus: model.ModelCandidateStatusEnabled,
		BillingMode:      model.BillingModeVideo,
		VideoPricingTiers: &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
			{Resolution: "480P", PurchasePrice: 0.2, SellPrice: 0.9},
		}},
	}, now)
	if err != nil {
		t.Fatalf("test-and-create: %v", err)
	}
	if !result.Report.Basic.Passed() {
		t.Fatalf("the video probe must pass against the stub, got %+v", result.Report.Basic)
	}

	rows := newRowsSince(t, db, before)
	if len(rows) != 1 {
		t.Fatalf("exactly one probe row must land per probe, got %d", len(rows))
	}
	row := rows[0]
	if row.ModelID != videoModel.ID || row.CandidateID != 0 {
		t.Fatalf("a test-and-create probe row joins through the parent model alone (no candidate row exists yet), got model=%d candidate=%d", row.ModelID, row.CandidateID)
	}
	if row.ProviderID != providerID {
		t.Fatalf("the row must join through the provider, got %d", row.ProviderID)
	}
	if row.PricingSnapshot != "" || row.EstimatedMicros != 0 {
		t.Fatalf("no stored candidate means no price to freeze, got %q / %d", row.PricingSnapshot, row.EstimatedMicros)
	}
}

// A probe aimed at a STORED candidate prices from it: the enable branch's
// probe (a create that asks to enable) and the retest endpoint's probe
// both carry the candidate id, and their rows freeze the candidate's
// PURCHASE price at the probe's resolution — never the sell side.
func TestCandidateProbeStoredCandidateProbeRowPricesFromTheCandidate(t *testing.T) {
	svc, providerID, _, db := newVideoProbeModelService(t, func() string {
		return `{"id":"cgt-1","status":"running"}`
	})
	now := time.Now().UTC()
	videoModel, err := svc.CreateModel(modeladmin.CreateModelInput{
		Name: "video-mapping-stored", OutputModalities: []string{model.OutputModalityVideo},
	}, now)
	if err != nil {
		t.Fatalf("create video model: %v", err)
	}
	before := probeRows(t, db)

	// The enable branch: a create asking for an enabled row runs its own
	// server-side probe after the insert.
	view, err := svc.CreateModelCandidate(context.Background(), videoModel.ID, modeladmin.CreateCandidateInput{
		ProviderID: providerID, ProviderModelName: "doubao-seedance-2-0-260128",
		ManagementStatus: model.ModelCandidateStatusEnabled,
		BillingMode:      model.BillingModeVideo,
		VideoPricingTiers: &model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
			{Resolution: "480P", PurchasePrice: 0.2, SellPrice: 0.9},
		}},
	}, now)
	if err != nil {
		t.Fatalf("create enabled candidate: %v", err)
	}
	enableRows := newRowsSince(t, db, before)
	if len(enableRows) != 1 {
		t.Fatalf("the enable branch must land exactly one probe row, got %d", len(enableRows))
	}
	enableRow := enableRows[0]
	if enableRow.CandidateID != view.ID || enableRow.ModelID != videoModel.ID {
		t.Fatalf("the enable branch's probe row joins through the stored candidate, got candidate=%d model=%d", enableRow.CandidateID, enableRow.ModelID)
	}
	assertPurchasePriced(t, enableRow)

	// The retest endpoint: a second probe of the same stored candidate,
	// its own row beside the first.
	beforeRetest := probeRows(t, db)
	if _, _, err := svc.RetestModelCandidate(context.Background(), view.ID, now.Add(time.Second)); err != nil {
		t.Fatalf("retest candidate: %v", err)
	}
	retestRows := newRowsSince(t, db, beforeRetest)
	if len(retestRows) != 1 {
		t.Fatalf("the retest must land exactly one probe row, got %d", len(retestRows))
	}
	assertPurchasePriced(t, retestRows[0])
}

// assertPurchasePriced pins what a candidate-backed probe row freezes:
// the candidate's purchase price at the resolution the probe asked for,
// the estimate riding the same unit — the sell side (0.9) must never
// appear in a probe row's numbers.
func assertPurchasePriced(t *testing.T, row model.VideoTask) {
	t.Helper()
	var snap struct {
		BillingMode string  `json:"billing_mode"`
		Resolution  string  `json:"resolution"`
		UnitPrice   float64 `json:"unit_price"`
	}
	if err := json.Unmarshal([]byte(row.PricingSnapshot), &snap); err != nil {
		t.Fatalf("probe row snapshot: %v (%s)", err, row.PricingSnapshot)
	}
	if snap.UnitPrice != 0.2 || snap.Resolution != "480P" || snap.BillingMode != model.BillingModeVideo {
		t.Fatalf("a candidate-backed probe row must freeze the purchase unit at the folded tier, got %+v", snap)
	}
	if row.EstimatedMicros != 800_000 {
		t.Fatalf("estimated = %d, want the purchase estimate 800000", row.EstimatedMicros)
	}
}

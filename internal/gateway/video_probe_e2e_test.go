package gateway_test

// The probe chain's end-to-end scenario: the
// retest path the console drives on a stored candidate — lands a
// probe-originated task row, the background sweep settles it at the
// probe's own purchase price, and no relay key's budget moves an inch
// (the probe belongs to no key). The probe paths sit in the admin
// services, which this external test package imports without a cycle;
// the services run against their real database and a real HTTP provider
// client pointed at a local fake upstream, and the sweep runs through
// the real poller querier. Both sides pick the Ark dialect through a
// hostname detector, so each gets its own override — a local httptest
// upstream carries no vendor hostname.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway"
	"github.com/yolorouter/yolorouter/internal/gateway/osswire"
	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/service/videotask"
	"github.com/yolorouter/yolorouter/internal/testutil"
	"github.com/yolorouter/yolorouter/pkg/crypto"

	"gorm.io/gorm"
)

// The fake ark host: the probe's submit answers a task id, the probe's
// own one task query answers RUNNING (so the row waits in processing),
// and every later query answers the completed clip with its duration —
// the background sweep's active query is what collects it.
func newProbeE2EUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	var queries atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == videos.ArkSubmitPath:
			_, _ = w.Write([]byte(`{"id":"cgt-e2e-probe"}`))
		case strings.HasPrefix(r.URL.Path, videos.ArkTaskPathPrefix):
			if queries.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"id":"cgt-e2e-probe","status":"running"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"cgt-e2e-probe","status":"succeeded","content":{"video_url":"https://up/media/v.mp4"},"duration":5.0}`))
		default:
			t.Errorf("unexpected probe path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestE2EProbeRowLandsAndSettles drives the whole lifecycle: a retest of
// the stored candidate submits through the real provider client, lands a
// probe-originated row priced at the candidate's purchase side (the
// retest's probe scope carries the candidate, which is what the row
// prices from — the standalone dialog's probe has no candidate to give),
// and the background sweep's active query collects the completion and
// settles the row at the observed seconds. The relay key ledger the
// probe must never touch sits beside it, untouched.
func TestE2EProbeRowLandsAndSettles(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	secrets := testutil.ProviderSecrets()
	restoreArk := providerclient.ReplaceArkBaseDetectorForTest(func(string) bool { return true })
	t.Cleanup(restoreArk)
	restoreGatewayArk := gateway.ReplaceArkBaseDetectorForTest(func(string) bool { return true })
	t.Cleanup(restoreGatewayArk)

	upstream := newProbeE2EUpstream(t)
	realClient := providerclient.NewHTTPProviderClient(true, nil)
	modelSvc := modeladmin.NewModelService(db, secrets, realClient)
	now := nowUTCProbe()

	provider := &model.Provider{Name: "probe-e2e-provider", ProviderType: "openai", BaseURL: upstream.URL + "/api/v3", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	// The credential the probe spends: a real sealed key the decrypt path
	// can open — an enabled, verified key authorized for this exact
	// destination version, or the probe refuses the provider wholesale.
	plaintext := "sk-upstream-probe-e2e"
	sealed, err := secrets.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("seal provider key: %v", err)
	}
	providerKey := &model.ProviderKey{
		ProviderID: provider.ID, Label: "probe-e2e-key", EncryptedKey: sealed,
		KeyPrefix: "sk-yr", KeySuffix: model.KeySuffixFor(plaintext), TestModel: "doubao-seedance-2-0-260128",
		SortOrder: 1, ManagementStatus: model.ProviderKeyStatusEnabled,
		VerificationStatus: model.VerificationStatusPassed, AuthorizedDestinationVersion: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(providerKey).Error; err != nil {
		t.Fatalf("seed provider key: %v", err)
	}
	// A relay-side key with its own budget ledger — the ledger a probe
	// settlement must leave alone.
	key := &model.APIKey{KeyHash: "hash-probe-e2e", KeyPrefix: "sk-yr-probe-e2e", Status: model.APIKeyStatusActive, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(key).Error; err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	declaration, err := model.CanonicalOutputModalities([]string{model.OutputModalityVideo})
	if err != nil {
		t.Fatalf("build video declaration: %v", err)
	}
	videoModel := &model.Model{Name: "probe-e2e-model", ManagementStatus: model.ModelStatusEnabled, OutputModalities: declaration, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(videoModel).Error; err != nil {
		t.Fatalf("seed model: %v", err)
	}
	cand := &model.ModelCandidate{
		ModelID: videoModel.ID, ProviderID: provider.ID, ProviderModelName: "doubao-seedance-2-0-260128",
		BillingMode: model.BillingModeVideo, VideoPricingTiers: func() string {
			raw, err := model.MarshalVideoPricingTiers(&model.VideoPricingTiers{Tiers: []model.VideoPricingTier{
				{Resolution: "480P", PurchasePrice: 0.3, SellPrice: 0.6},
			}})
			if err != nil {
				t.Fatalf("marshal tiers: %v", err)
			}
			return raw
		}(),
		ManagementStatus: model.ModelCandidateStatusEnabled, SortOrder: 1,
		VerificationStatus: model.ModelVerificationStatusPassed, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.Create(cand).Error; err != nil {
		t.Fatalf("seed candidate: %v", err)
	}

	if _, _, err := modelSvc.RetestModelCandidate(context.Background(), cand.ID, nowUTCProbe()); err != nil {
		t.Fatalf("RetestModelCandidate: %v", err)
	}
	var verified model.ModelCandidate
	if err := db.Where("id = ?", cand.ID).First(&verified).Error; err != nil {
		t.Fatalf("reload candidate: %v", err)
	}
	if verified.VerificationStatus != model.ModelVerificationStatusPassed {
		t.Fatalf("the probe must pass against the fake upstream, got verification %d", verified.VerificationStatus)
	}

	var probeRow model.VideoTask
	if err := db.Where("source = ?", rows.VideoTaskSourceProbe).First(&probeRow).Error; err != nil {
		t.Fatalf("the probe must land a probe-originated row: %v", err)
	}
	if probeRow.ProviderTaskID != "cgt-e2e-probe" {
		t.Fatalf("the row must hang off the upstream task id, got %q", probeRow.ProviderTaskID)
	}
	if probeRow.APIKeyID != nil {
		t.Fatalf("a probe row belongs to no key, got %d", *probeRow.APIKeyID)
	}
	if probeRow.ProviderKeyID == nil || *probeRow.ProviderKeyID != model.KeySuffixFor(plaintext) {
		t.Fatalf("the row must name the credential by its display suffix, got %v", probeRow.ProviderKeyID)
	}
	if probeRow.ModelID != videoModel.ID || probeRow.CandidateID != cand.ID || probeRow.ProviderID != provider.ID {
		t.Fatalf("the row must carry the mapping it probed, got model %d candidate %d provider %d", probeRow.ModelID, probeRow.CandidateID, probeRow.ProviderID)
	}
	if probeRow.Status != model.VideoTaskProcessing {
		t.Fatalf("the first query answers running: the row waits for the sweep, got %s", probeRow.Status)
	}
	// The submit-time bound records the probe's cost at the purchase side:
	// 4 asked seconds at 0.3 yuan/s.
	if probeRow.EstimatedMicros != 1_200_000 {
		t.Fatalf("estimated = %d, want the purchase-side bound 1200000", probeRow.EstimatedMicros)
	}
	if probeRow.ServedModel != nil {
		t.Fatalf("the first query named no served model (the fake answers running with no usage), got %v", probeRow.ServedModel)
	}

	// The sweep's active query collects the completion and settles the row
	// at the observed seconds — 5000ms at the purchase unit 0.3 yuan/s.
	sweep := videotask.NewService(osswire.NewVideoStore(db), sweepQuerierForProbe(db, secrets))
	if _, err := sweep.SweepExpired(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	var settled model.VideoTask
	if err := db.Where("id = ?", probeRow.ID).First(&settled).Error; err != nil {
		t.Fatalf("reload settled row: %v", err)
	}
	if settled.Status != model.VideoTaskCompleted || !settled.Billed {
		t.Fatalf("the sweep must settle the probe row, got %s billed=%v", settled.Status, settled.Billed)
	}
	if settled.BilledMicros != 1_500_000 {
		t.Fatalf("billed = %d, want the purchase-side settlement 1500000", settled.BilledMicros)
	}
	if settled.UsageSeconds != 5 || settled.UsageMS == nil || *settled.UsageMS != 5000 {
		t.Fatalf("the settled row must carry the observed usage, got %ds at %v", settled.UsageSeconds, settled.UsageMS)
	}
	var spendKey model.APIKey
	if err := db.Where("id = ?", key.ID).First(&spendKey).Error; err != nil {
		t.Fatalf("reload key: %v", err)
	}
	if spendKey.BudgetSpentMicros != 0 {
		t.Fatalf("a probe row belongs to no key: the settlement must move no budget, got %d", spendKey.BudgetSpentMicros)
	}
	if settled.RequestID != "" {
		t.Fatalf("a probe submit writes no request log, got request id %q", settled.RequestID)
	}
}

// sweepQuerierForProbe wires the sweep's query round to the real poller
// over the same database and credentials — the assembly the serve loop
// performs, rebuilt here for the test.
func sweepQuerierForProbe(db *gorm.DB, secrets crypto.SecretBox) videotask.Querier {
	poller := gateway.NewVideoTaskPoller(osswire.NewStore(db), secrets, gateway.NewUpstreamClient(true, 0, 0, 0, nil))
	return osswire.QuerierAdapter{Poller: poller}
}

func nowUTCProbe() time.Time { return time.Now().UTC() }

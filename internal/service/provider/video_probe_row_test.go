package provider

// The key-verification video arm's probe rows: every accepted video
// submit is a real render the vendor bills for, so verifyTargets' video
// arm now lands each one as a probe task row — source 'probe', owning
// key NULL, the credential's display suffix, the probe's own arguments —
// and the arm's one task query updates that row, terminal answers
// included. These tests run the whole chain for real: the production
// HTTPProviderClient against a local fake upstream, through the same
// MediaDialectBase gate production reads (swapped for one that answers
// the stub, the cross-package seam the gate's own comment describes).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

// videoProbeUpstream is a fake ark host: a chat probe that cannot serve
// the model (the shape that pushes verification into the video fallback)
// and the two video dialect routes the probe walks. The chat probe rides
// the caller's base URL (so /chat/completions lands under it); the task
// dialect rides the origin (its routes are origin-absolute, which is why
// the submit path below is exactly videos.ArkSubmitPath).
func videoProbeUpstream(t *testing.T, taskAnswer func() string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			// An opened video model asked to chat: Ark answers an
			// upstream error, the shape the fallback chain keys on.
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

func newVideoRowProviderService(t *testing.T) *ProviderService {
	t.Helper()
	db := testutil.NewSQLiteDB(t)
	return NewProviderService(db, testutil.ProviderSecrets(),
		providerclient.NewHTTPProviderClient(true, nil))
}

// A video-only account verifies through the video arm, and the arm's
// accepted submit now leaves a probe row behind: the probe's own
// arguments, the credential's suffix, no owning key, no candidate to
// price from — with the first query's RUNNING answer keeping it on the
// clock for the reconciliation pass.
func TestVerifyTargetsVideoArmProbeRowRecordsTheSubmit(t *testing.T) {
	restoreGate := providerclient.ReplaceMediaDialectGateForTest(func(string) bool { return true })
	defer restoreGate()
	restoreArk := providerclient.ReplaceArkBaseDetectorForTest(func(string) bool { return true })
	defer restoreArk()
	svc := newVideoRowProviderService(t)
	upstream := videoProbeUpstream(t, func() string {
		return `{"id":"cgt-1","status":"running"}`
	})

	result, _, err := svc.TestKeyPreview(context.Background(), upstream.URL+"/api/v3",
		"sk-abcdefghijklmnopqrstuvwxyz1234", "doubao-seedance-2-0-260128", "", "")
	if err != nil {
		t.Fatalf("TestKeyPreview failed: %v", err)
	}
	if result.Outcome != providerclient.TestSuccess {
		t.Fatalf("the video fallback must verify the key, got %+v", result)
	}

	var rows []model.VideoTask
	if err := svc.db.Where("source = ?", "probe").Find(&rows).Error; err != nil {
		t.Fatalf("read probe rows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("exactly one probe row must land, got %d", len(rows))
	}
	row := rows[0]
	if row.APIKeyID != nil {
		t.Fatalf("a probe row belongs to no key, got %d", *row.APIKeyID)
	}
	if row.ProviderKeyID == nil || *row.ProviderKeyID != "1234" {
		t.Fatalf("the row must record the submitted credential's display suffix, got %v", row.ProviderKeyID)
	}
	if row.ProviderID != 0 || row.ModelID != 0 || row.CandidateID != 0 {
		t.Fatalf("a preview probes nothing stored, got provider=%d model=%d candidate=%d", row.ProviderID, row.ModelID, row.CandidateID)
	}
	if row.ModelName != "doubao-seedance-2-0-260128" || row.ProviderModelName != "doubao-seedance-2-0-260128" {
		t.Fatalf("both name columns must carry the probed model, got %q / %q", row.ModelName, row.ProviderModelName)
	}
	if row.Size != "480p" || row.Seconds != 4 {
		t.Fatalf("the row must carry the probe's own ask (ark: 480p, 4s), got %q / %d", row.Size, row.Seconds)
	}
	if row.ProviderTaskID != "cgt-1" {
		t.Fatalf("the row must hang off the upstream task id, got %q", row.ProviderTaskID)
	}
	if row.Status != model.VideoTaskProcessing {
		t.Fatalf("a RUNNING first query must leave the row on the clock, got %s", row.Status)
	}
	if row.PricingSnapshot != "" || row.EstimatedMicros != 0 {
		t.Fatalf("a probe with no candidate row carries no snapshot and no estimate, got %q / %d", row.PricingSnapshot, row.EstimatedMicros)
	}
	if row.RequestID != "" {
		t.Fatalf("a probe writes no request_logs row, got request id %q", row.RequestID)
	}
	if row.ExpiresAt == nil {
		t.Fatalf("a probe row sits on the same zombie horizon a relay row does")
	}
}

// The stored-provider path carries the row one step further: the probe
// row joins through the provider the verification ran for.
func TestVerifyTargetsVideoArmRecordsProviderOnProbeRow(t *testing.T) {
	restoreGate := providerclient.ReplaceMediaDialectGateForTest(func(string) bool { return true })
	defer restoreGate()
	restoreArk := providerclient.ReplaceArkBaseDetectorForTest(func(string) bool { return true })
	defer restoreArk()
	svc := newVideoRowProviderService(t)
	upstream := videoProbeUpstream(t, func() string {
		return `{"id":"cgt-1","status":"running"}`
	})

	provider, err := svc.CreateProvider(context.Background(), CreateProviderInput{
		Name: "video-only", BaseURL: upstream.URL + "/api/v3",
		KeyLabel: "k1", KeyPlaintext: "sk-abcdefghijklmnopqrstuvwxyz1234",
		TestModel: "doubao-seedance-2-0-260128",
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateProvider failed: %v", err)
	}

	var rows []model.VideoTask
	if err := svc.db.Where("source = ?", "probe").Find(&rows).Error; err != nil {
		t.Fatalf("read probe rows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("exactly one probe row must land, got %d", len(rows))
	}
	row := rows[0]
	if row.ProviderID != provider.ID {
		t.Fatalf("the row must join through the provider the verification ran for, got %d want %d", row.ProviderID, provider.ID)
	}
	if row.DestinationVersion != 1 {
		t.Fatalf("the row must carry the destination the submit answered to, got %d", row.DestinationVersion)
	}
	if row.APIKeyID != nil {
		t.Fatalf("a probe row belongs to no key even when a provider row exists, got %d", *row.APIKeyID)
	}
	if row.ProviderKeyID == nil || *row.ProviderKeyID != "1234" {
		t.Fatalf("the credential suffix rides every probe row, got %v", row.ProviderKeyID)
	}
}

// A first query that already answers failure retires the row on the spot
// — the upstream refused the task it accepted, and the row says so.
func TestVerifyTargetsVideoArmProbeRowLandsRefusedTaskTerminal(t *testing.T) {
	restoreGate := providerclient.ReplaceMediaDialectGateForTest(func(string) bool { return true })
	defer restoreGate()
	restoreArk := providerclient.ReplaceArkBaseDetectorForTest(func(string) bool { return true })
	defer restoreArk()
	svc := newVideoRowProviderService(t)
	upstream := videoProbeUpstream(t, func() string {
		return `{"id":"cgt-1","status":"failed","error":{"code":"OutputVideoBlockSensitiveContent","message":"the prompt was refused"}}`
	})

	result, _, err := svc.TestKeyPreview(context.Background(), upstream.URL+"/api/v3",
		"sk-abcdefghijklmnopqrstuvwxyz1234", "doubao-seedance-2-0-260128", "", "")
	if err != nil {
		t.Fatalf("TestKeyPreview failed: %v", err)
	}
	// The probe's verdict is its own matter: the task query answered a
	// parseable observation, so the mapping's protocol works and the key
	// verifies through it — the refusal is the task's, not the dialect's.
	if result.Outcome != providerclient.TestSuccess {
		t.Fatalf("a parseable task query answers the probe, got %+v", result)
	}

	var rows []model.VideoTask
	if err := svc.db.Where("source = ?", "probe").Find(&rows).Error; err != nil {
		t.Fatalf("read probe rows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("exactly one probe row must land, got %d", len(rows))
	}
	row := rows[0]
	if row.Status != model.VideoTaskFailed || row.ErrorCode != "OutputVideoBlockSensitiveContent" {
		t.Fatalf("a first-query failure must land terminal immediately, got %s / %s", row.Status, row.ErrorCode)
	}
}

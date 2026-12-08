package gateway_test

// The in-band retirement a poll answers when the task's provider row is
// gone: deletion is the last destination change, and the querier says so
// with the same terminal shape a stranded destination gets — an error
// would soft-fail the row in every sweep round forever, since no round
// can ever ask its upstream.

import (
	"context"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway"
	"github.com/yolorouter/yolorouter/internal/gateway/osswire"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

func TestVideoQuerierAnswersDeletedProviderInBand(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	poller := gateway.NewVideoTaskPoller(osswire.NewStore(db), testutil.ProviderSecrets(), nil)
	ctx := context.Background()

	// A task whose provider row does not exist at all — provider id zero,
	// the shape the preview probe rows carry.
	res, err := poller.PollTask(ctx, gateway.VideoTask{ProviderID: 0, ProviderTaskID: "p-none", DestinationVersion: 1})
	if err != nil {
		t.Fatalf("a missing provider must answer in band, got error: %v", err)
	}
	if res.Status != gateway.VideoTaskExpired || res.ErrorCode != "provider_destination_changed" {
		t.Fatalf("a missing provider must retire the row with the stranded-destination answer, got %+v", res)
	}

	// A task issued by a provider that was deleted after the submit: the
	// destination that issued the task id is gone.
	now := time.Now().UTC()
	provider := &model.Provider{Name: "gone-provider", ProviderType: "openai", BaseURL: "https://up.test", DestinationVersion: 1, CreatedAt: now, UpdatedAt: now}
	if err := db.Create(provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	if err := db.Delete(&model.Provider{}, provider.ID).Error; err != nil {
		t.Fatalf("delete provider: %v", err)
	}
	res, err = poller.PollTask(ctx, gateway.VideoTask{ProviderID: provider.ID, ProviderTaskID: "p-gone", DestinationVersion: 1})
	if err != nil {
		t.Fatalf("a deleted provider must answer in band, got error: %v", err)
	}
	if res.Status != gateway.VideoTaskExpired || res.ErrorCode != "provider_destination_changed" {
		t.Fatalf("a deleted provider must retire the row with the stranded-destination answer, got %+v", res)
	}
}

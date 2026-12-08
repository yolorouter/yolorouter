package modeladmin_test

// The probe paths against a model deleted mid-flight: the gates that
// re-read the model after the probe returns — the save-path consistency
// re-assertion behind a test-and-create, the armed-promise gate behind a
// retest — answer the deletion with the model-not-found refusal the
// console's dictionary explains, instead of the bare gorm error that used
// to surface as a generic 500. The deletion runs mid-probe through the
// production DeleteModel (cascade and all), driven from the fake client's
// side effect, so the race's shape is the production one.

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/internal/service/providerclient/providerclienttest"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

// deleteModelMidProbe arms the fake client so the FIRST probe attempt
// deletes the model through the production cascade — the exact timing the
// gates answer: the probe session is in flight while its model row goes
// away. once guards against the retried/repeat attempts, so the deletion
// runs once.
func deleteModelMidProbe(client *providerclienttest.Fake, svc *modeladmin.ModelService, modelID uint) {
	var once sync.Once
	client.SideEffect = func() {
		once.Do(func() {
			if err := svc.DeleteModel(modelID); err != nil {
				fmt.Printf("probe-side model delete failed (the gate then sees the live row): %v\n", err)
			}
		})
	}
}

// TestProbeAgainstDeletedModel drives both post-probe model re-reads with
// the model deleted during the probe: the test-and-create path's save
// re-assertion and the retest path's armed gate both refuse with the
// model-not-found error.
func TestProbeAgainstDeletedModel(t *testing.T) {
	svc, db, client, _, ark, plain := videoBillingFixture(t, "probe-del")
	now := time.Now().UTC()

	t.Run("the test-and-create save re-assertion refuses on a deleted model", func(t *testing.T) {
		id := videoBillingModel(t, svc, "probedel-save")
		deleteModelMidProbe(client, svc, id)

		// The declaration is priced so the pre-probe consistency gate
		// ADMITS the enable and the probe spends its round trips — the
		// mid-probe delete then lands on the POST-probe re-assertion,
		// which answers the deletion instead of enabling the row.
		_, err := svc.TestAndCreateCandidate(t.Context(), id, modeladmin.CreateCandidateInput{
			ProviderID: ark.ID, ProviderModelName: "probedel-save-real",
			BillingMode:       model.BillingModeVideoToken,
			VideoPricingTiers: perSecondVideoTable(),
			ManagementStatus:  model.ModelCandidateStatusEnabled,
		}, now)
		if !errors.Is(err, errcode.ErrModelNotFound) {
			t.Fatalf("error = %v, want the model-not-found refusal, not a bare 500", err)
		}
		var count int64
		db.Model(&model.ModelCandidate{}).Count(&count)
		if count != 0 {
			t.Fatalf("a refused save stored %d candidates", count)
		}
	})

	t.Run("the retest path's armed gate refuses on a deleted model", func(t *testing.T) {
		id := videoBillingModel(t, svc, "probedel-armed")
		// The armed row is born from a passing probe, then armed: the
		// retest's mid-probe delete races its own gate.
		seedVideoCandidate(t, db, id, videoCandidateSeed{
			providerID: plain.ID, upstream: "probedel-armed-real",
			billingMode:  model.BillingModeToken,
			management:   model.ModelCandidateStatusDisabled,
			verification: model.ModelVerificationStatusPassed,
			armed:        true,
		}, now)
		var armed model.ModelCandidate
		if err := db.Where("provider_model_name = ?", "probedel-armed-real").First(&armed).Error; err != nil {
			t.Fatalf("load armed candidate: %v", err)
		}
		deleteModelMidProbe(client, svc, id)

		// The retest runs a real probe (whose SideEffect deletes the model)
		// and then re-reads the model at the armed gate.
		_, _, err := svc.RetestModelCandidate(t.Context(), armed.ID, now)
		if !errors.Is(err, errcode.ErrModelNotFound) {
			t.Fatalf("error = %v, want the model-not-found refusal from the armed gate, not a bare 500", err)
		}
		// The production cascade deletes the candidate row with its model —
		// the gone row IS the deletion's shape here; the pin is the gate's
		// own model-not-found refusal above.
		var gone int64
		db.Model(&model.ModelCandidate{}).Count(&gone)
		if gone != 0 {
			t.Fatalf("the cascade must have taken the candidate rows, got %d", gone)
		}
	})
}

package modeladmin

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/internal/testutil"
)

// An id already queued (or still being probed) must not be queued again — one
// verdict per pending mapping, however many times an import re-submits it. The
// FIFO length is the assertion that matters: the pending set deduplicates by
// construction (map keys), so only the work list can betray a double enqueue.
func TestProbeQueueEnqueueDeduplicatesPendingIDs(t *testing.T) {
	q := NewProbeQueue(nil, 4)
	q.Enqueue(1, 1, 2)
	q.Enqueue(2)
	if got := q.PendingCount(); got != 2 {
		t.Fatalf("expected 2 pending after duplicate enqueues, got %d", got)
	}
	q.mu.Lock()
	fifoLen := len(q.fifo)
	q.mu.Unlock()
	if fifoLen != 2 {
		t.Fatalf("expected 2 queued work items after duplicate enqueues, got %d", fifoLen)
	}
}

// The armed-promise gate itself: a promise on a model that has since become
// video-only is refused AND revoked (the verdict columns and armed_at stay
// untouched), a promise on a compliant row is allowed, and a row without a
// promise is allowed without even looking at the model.
func TestGateArmedEnableJudgesTheCurrentModelDeclaration(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	svc := NewModelService(db, testutil.ProviderSecrets(), nil)
	now := time.Now().UTC()

	// Candidates reference a provider row; the gate itself never reads one,
	// so a bare row satisfies the foreign key.
	provider := model.Provider{ID: 1, Name: "gate-provider", BaseURL: "https://gate.example.com"}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	second := model.Provider{ID: 2, Name: "gate-provider-two", BaseURL: "https://gate-two.example.com"}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("seed second provider: %v", err)
	}
	third := model.Provider{ID: 3, Name: "gate-provider-three", BaseURL: "https://gate-three.example.com"}
	if err := db.Create(&third).Error; err != nil {
		t.Fatalf("seed third provider: %v", err)
	}
	videoModel := model.Model{Name: "gate-video", OutputModalities: `["video"]`}
	textModel := model.Model{Name: "gate-text"}
	if err := db.Create(&videoModel).Error; err != nil {
		t.Fatalf("seed video model: %v", err)
	}
	if err := db.Create(&textModel).Error; err != nil {
		t.Fatalf("seed text model: %v", err)
	}

	// sort_order 0 on the model with two rows would trip the
	// (model, sort_order) uniqueness; hand out distinct orders instead.
	sortOrder := 0
	seed := func(modelID uint, name, billing, tiers string, armed bool) model.ModelCandidate {
		t.Helper()
		sortOrder++
		row := model.ModelCandidate{
			ModelID: modelID, ProviderID: uint(sortOrder), ProviderModelName: name,
			BillingMode: billing, VideoPricingTiers: tiers,
			SortOrder:          sortOrder,
			ManagementStatus:   model.ModelCandidateStatusDisabled,
			VerificationStatus: model.ModelVerificationStatusUntested,
			CreatedAt:          now, UpdatedAt: now, PriceUpdatedAt: now,
		}
		if armed {
			row.AutoEnableOnPass = true
			row.ArmedAt = &now
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("seed candidate %s: %v", name, err)
		}
		return row
	}

	armedToken := seed(videoModel.ID, "gate-token", model.BillingModeToken, "", true)
	armedTabled := seed(videoModel.ID, "gate-tabled", model.BillingModeVideoToken, `{"tiers":[{"resolution":"720P","purchase_price":40,"sell_price":70}]}`, true)
	unarmed := seed(textModel.ID, "gate-unarmed", model.BillingModeToken, "", false)

	allowed, err := svc.gateArmedEnable(armedToken, now)
	if err != nil || allowed {
		t.Fatalf("allowed=%v err=%v, want the video-only model's token promise refused", allowed, err)
	}
	fresh := findGateCandidate(t, db, armedToken.ID)
	if fresh.AutoEnableOnPass {
		t.Fatal("the gate must revoke the refused promise")
	}
	if !fresh.ArmedAt.Equal(*armedToken.ArmedAt) || fresh.LastTestedAt != nil {
		t.Fatal("the revocation must leave armed_at and the verdict columns untouched")
	}
	// The probe token is what an in-flight commit guards on: moving it would
	// make that commit miss and cost the run its verdict, so a rule
	// revocation — unlike the explicit disable — must leave it alone, and
	// with it the management and verification columns.
	if fresh.LastProbeRunID != armedToken.LastProbeRunID ||
		fresh.ManagementStatus != armedToken.ManagementStatus ||
		fresh.VerificationStatus != armedToken.VerificationStatus {
		t.Fatal("the revocation must leave the probe token and the management and verification columns untouched")
	}

	allowed, err = svc.gateArmedEnable(armedTabled, now)
	if err != nil || !allowed {
		t.Fatalf("allowed=%v err=%v, want a tabled promise allowed", allowed, err)
	}
	if fresh := findGateCandidate(t, db, armedTabled.ID); !fresh.AutoEnableOnPass {
		t.Fatal("an allowed promise must stay armed")
	}

	allowed, err = svc.gateArmedEnable(unarmed, now)
	if err != nil || !allowed {
		t.Fatalf("allowed=%v err=%v, want a row without a promise allowed", allowed, err)
	}
}

func findGateCandidate(t *testing.T, db *gorm.DB, id uint) model.ModelCandidate {
	t.Helper()
	var row model.ModelCandidate
	if err := db.Where("id = ?", id).First(&row).Error; err != nil {
		t.Fatalf("read candidate: %v", err)
	}
	return row
}

// The discarded-verdict recommit gates the armed commit mode the same way as
// the gates that run before a probe. Its refusing arm is built directly,
// because no API sequence reaches it: the write that discards a first commit
// also moves the row clock, which already keeps the enable from firing. The
// shape here is the one in which it could still fire — the token moved
// without the clock — so the control row comes out enabled and the test
// fails the moment the gate is removed.
func TestRecommitDiscardedVerdictGatesTheArmedMode(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	svc := NewModelService(db, testutil.ProviderSecrets(), nil)
	now := time.Now().UTC()

	// One provider per row: a model carries at most one candidate per provider.
	provider := model.Provider{ID: 1, Name: "recommit-provider", BaseURL: "https://recommit.example.com"}
	if err := db.Create(&provider).Error; err != nil {
		t.Fatalf("seed provider: %v", err)
	}
	second := model.Provider{ID: 2, Name: "recommit-provider-two", BaseURL: "https://recommit-two.example.com"}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("seed second provider: %v", err)
	}
	textModel := model.Model{Name: "recommit-text"}
	if err := db.Create(&textModel).Error; err != nil {
		t.Fatalf("seed text model: %v", err)
	}
	// Two armed, aligned, token-billed rows on the text model: the shape the
	// import leaves its standing promise on.
	seedArmed := func(owner model.Provider, name string, sortOrder int) model.ModelCandidate {
		t.Helper()
		row := model.ModelCandidate{
			ModelID: textModel.ID, ProviderID: owner.ID, ProviderModelName: name,
			BillingMode:        model.BillingModeToken,
			SortOrder:          sortOrder,
			ManagementStatus:   model.ModelCandidateStatusDisabled,
			VerificationStatus: model.ModelVerificationStatusUntested,
			AutoEnableOnPass:   true, ArmedAt: &now,
			CreatedAt: now, UpdatedAt: now, PriceUpdatedAt: now,
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatalf("seed armed candidate %s: %v", name, err)
		}
		return row
	}
	// recommit lands a passing verdict for the row as a run read it before
	// probing, after a write moved only the token.
	recommit := func(t *testing.T, baseline model.ModelCandidate) {
		t.Helper()
		if err := db.Model(&model.ModelCandidate{}).Where("id = ?", baseline.ID).UpdateColumn("last_probe_run_id", "moved").Error; err != nil {
			t.Fatalf("move the token: %v", err)
		}
		passed := model.ModelVerificationStatusPassed
		applied, err := svc.recommitDiscardedVerdict(t.Context(), baseline.ID, baseline.ProviderModelName, &baseline, "recommit-run", repository.CandidateProbeCommit{VerificationStatus: &passed}, now)
		if err != nil || !applied {
			t.Fatalf("recommit: applied=%v err=%v, want the verdict re-landed", applied, err)
		}
	}

	// Control: on a model that is still text the promise is honored — the
	// row is aligned, so the armed commit enables it.
	control := seedArmed(provider, "recommit-control", 0)
	recommit(t, control)
	if fresh := findGateCandidate(t, db, control.ID); fresh.ManagementStatus != model.ModelCandidateStatusEnabled || fresh.AutoEnableOnPass {
		t.Fatalf("text model: status %d / armed %v, want the promise fulfilled and consumed", fresh.ManagementStatus, fresh.AutoEnableOnPass)
	}

	// The model turns video-only after the promise was made.
	if err := db.Model(&model.Model{}).Where("id = ?", textModel.ID).Update("output_modalities", `["video"]`).Error; err != nil {
		t.Fatalf("turn the model video-only: %v", err)
	}
	refused := seedArmed(second, "recommit-refused", 1)
	recommit(t, refused)
	fresh := findGateCandidate(t, db, refused.ID)
	if fresh.VerificationStatus != model.ModelVerificationStatusPassed {
		t.Fatalf("verification = %d, want the re-landed pass recorded", fresh.VerificationStatus)
	}
	if fresh.ManagementStatus != model.ModelCandidateStatusDisabled {
		t.Fatalf("status = %d, want the video-only model's token promise refused: the row must stay disabled", fresh.ManagementStatus)
	}
	if fresh.AutoEnableOnPass {
		t.Fatal("the refused promise must be revoked, not left armed")
	}
}

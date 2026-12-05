package modeladmin

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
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

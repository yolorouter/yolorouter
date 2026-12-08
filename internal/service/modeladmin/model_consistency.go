package modeladmin

// Consistency rules between a model's capability declaration and its
// candidate set. The invariants span BOTH sides of the pair, so every save —
// the model save and the candidate save alike — re-reads the other side and
// re-asserts them against the effective post-save state; neither path alone
// can drift the pair into self-contradiction. The criteria are hard-coded
// constants rather than admin-configurable policy, and the gateway's
// forwarding behaviour reads none of this. Beyond the save paths, the video
// rule also binds every transition that can flip a row to enabled outside a
// save: the status toggle (which already carried a verified precondition
// before this file's rules existed), a retest's first-pass auto-enable, and
// every flow that can honor a row's standing auto-enable promise — the
// background queue's probe commit and its already-passed fulfill, a retest's
// armed mode, a discarded verdict's recommit, and the probe an edit
// triggers. A probe's enable legs are judged once more after the probe, the
// moment before its verdict commits — for a mapping that does not exist yet,
// the moment before it is inserted: a probe is seconds upstream, and the
// model's declaration may have moved while it ran. The save-time rules
// re-assert the siblings; the enable-path gates judge only the row being
// flipped, because nothing else changed.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

// The closed interval a declared model temperature must lie in — the same
// bounds the playground handler's request binding enforces (gte=0, lte=2), so
// the recorded recommendation can never name a value the playground would
// itself refuse.
const (
	modelTemperatureMin = 0
	modelTemperatureMax = 2
)

// validateTemperature applies the temperature range rule to a model's
// effective post-save declaration. nil passes: undeclared is a tri-state
// value of its own, never a zero to bound-check.
func validateTemperature(declared *float64) error {
	if declared == nil {
		return nil
	}
	if *declared < modelTemperatureMin || *declared > modelTemperatureMax {
		return fmt.Errorf("%w: %v is outside [%v, %v]",
			errcode.ErrModelTemperatureInvalid, *declared, modelTemperatureMin, modelTemperatureMax)
	}
	return nil
}

// candidateDeclaration is one candidate's effective post-save state as the
// cross-entity rules read it: the submitted values where a save changes a
// field, the stored ones where it leaves the field alone.
type candidateDeclaration struct {
	providerID     uint
	enabled        bool
	billingMode    string
	imageTiersJSON string
	videoTiersJSON string
	maxOutput      int
}

// declarationFromRow maps a stored candidate row onto the rules' view of it.
func declarationFromRow(c model.ModelCandidate) candidateDeclaration {
	return candidateDeclaration{
		providerID:     c.ProviderID,
		enabled:        c.ManagementStatus == model.ModelCandidateStatusEnabled,
		billingMode:    c.BillingMode,
		imageTiersJSON: c.ImagePricingTiers,
		videoTiersJSON: c.VideoPricingTiers,
		maxOutput:      c.MaxOutput,
	}
}

// billsDeliverableVideo reports whether a billing declaration can price a
// delivered video at all: one of the two video modes, with at least one tier
// in the stored table. Both the save-time refusal and the routable-candidate
// view read this one predicate, so the entry gate and the display cannot
// drift apart over what "bills video correctly" means.
func billsDeliverableVideo(billingMode, videoTiersJSON string) bool {
	mode := model.NormalizeBillingMode(billingMode)
	if mode != model.BillingModeVideo && mode != model.BillingModeVideoToken {
		return false
	}
	tiers := model.ParseVideoPricingTiers(videoTiersJSON)
	return tiers != nil && len(tiers.Tiers) > 0
}

// videoBillingRefusal is the video rule's verdict for one candidate: nil when
// its billing can price a delivered video, the two-part refusal otherwise.
// The first part is the rule statement, the second names the offending
// candidate. The two failure shapes carry their own codes: a candidate that
// bills a non-video quantity is the billing-mode mismatch (12114), a
// candidate that bills video without a pricing table is the missing-table
// refusal (12115) — one code per repair, so the console's dictionary and the
// admin's next step never blur.
func videoBillingRefusal(providerID uint, billingMode, videoTiersJSON string) error {
	if billsDeliverableVideo(billingMode, videoTiersJSON) {
		return nil
	}
	mode := model.NormalizeBillingMode(billingMode)
	if mode != model.BillingModeVideo && mode != model.BillingModeVideoToken {
		return fmt.Errorf("%w: enabled candidate of provider %d bills %q",
			errcode.ErrModelVideoBillingMismatch, providerID, billingMode)
	}
	return fmt.Errorf("%w: enabled candidate of provider %d has no price table",
		errcode.ErrModelVideoBillingPriceTableMissing, providerID)
}

// validateVideoEnableBilling is the video rule's enable-path form, applied by
// the transitions that flip a row to enabled outside a save: the status
// toggle (as another precondition of the flip, after the existing verified
// check), a retest deciding whether a first pass may auto-enable, the gate on
// a standing auto-enable promise, and the re-judgment after a probe (a
// refusal suppresses the flip while the verdict still records). Only the
// flipping candidate's own declaration is judged — these are not candidate
// saves, so the sibling re-assertion does not run there. A model that serves
// any other output is exempt: its token-billed mappings price its other
// traffic.
func validateVideoEnableBilling(m model.Model, c model.ModelCandidate) error {
	if !m.OutputVideoExclusive() {
		return nil
	}
	return videoBillingRefusal(c.ProviderID, c.BillingMode, c.VideoPricingTiers)
}

// gateArmedEnable is the single gate every armed-promise enable flows
// through: it judges the promise against the video rule — the model's output
// declaration as it stands NOW, not the one the import saw, because the
// import only arms rows whose model serves neither image nor video and the
// declaration can change afterwards — and, on a refusal, revokes the promise
// outright (repository.RevokeArmedEnableIfArmed — the verdict, the token,
// armed_at and management status are untouched). It reports whether the
// caller may still arm its commit or fulfill the promise; false means the
// promise has been (or concurrently was) cleared and the caller must send
// its commit without an enable. The model is fetched only for rows that
// actually carry the promise.
func (s *ModelService) gateArmedEnable(c model.ModelCandidate, now time.Time) (bool, error) {
	if !c.AutoEnableOnPass {
		return true, nil
	}
	m, err := repository.FindModelByID(s.db, c.ModelID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// The model was deleted while the armed promise stood: the gate
			// answers the deletion and the caller drops the enable, the
			// same shape a save against the deleted model gets.
			return false, errcode.ErrModelNotFound
		}
		return false, err
	}
	if validateVideoEnableBilling(*m, c) == nil {
		return true, nil
	}
	if _, err := repository.RevokeArmedEnableIfArmed(s.db, c.ID, now); err != nil {
		return false, err
	}
	return false, nil
}

// rejudgeEnableAfterProbe is the video rule's last word on a probe run's
// enable legs. The legs are decided before the probe goes upstream, and a
// probe is seconds of round trips: the model's declaration may have moved to
// video-only meanwhile, and a commit still carrying them would enable a
// token-billed mapping this rule refuses — the very row the rule exists to
// keep out. The row and its model are read again once the verdict is in,
// inside the same read-to-commit window every other guard of that write
// uses. A row that cannot price a delivered video lands its verdict with
// neither leg, and a promise it still carries is revoked on the spot; every
// other row keeps the legs its caller decided. A row (or its model) deleted
// while probing keeps its legs too: nothing is left to enable, and the
// commit misses on its own.
func (s *ModelService) rejudgeEnableAfterProbe(ctx context.Context, candidateID uint, enableOnPass, enableWhenArmed bool, now time.Time) (bool, bool, error) {
	if !enableOnPass && !enableWhenArmed {
		return enableOnPass, enableWhenArmed, nil
	}
	row, err := retryProbePersist(ctx, func() (*model.ModelCandidate, error) {
		stored, err := repository.FindModelCandidateByID(s.db, candidateID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return stored, err
	})
	if err != nil || row == nil {
		return enableOnPass, enableWhenArmed, err
	}
	m, err := retryProbePersist(ctx, func() (*model.Model, error) {
		stored, err := repository.FindModelByID(s.db, row.ModelID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return stored, err
	})
	if err != nil || m == nil {
		return enableOnPass, enableWhenArmed, err
	}
	if validateVideoEnableBilling(*m, *row) == nil {
		return enableOnPass, enableWhenArmed, nil
	}
	if row.AutoEnableOnPass {
		if _, err := retryProbePersist(ctx, func() (bool, error) {
			return repository.RevokeArmedEnableIfArmed(s.db, row.ID, now)
		}); err != nil {
			return false, false, err
		}
	}
	return false, false, nil
}

// isSaveRuleRefusal reports whether an error raised by the consistency rules
// is one of their verdicts — a declaration the rules refuse — rather than a
// failed read. A save that has already spent its probe turns a refusal into a
// disabled row; a failed read stays the error it is.
func isSaveRuleRefusal(err error) bool {
	return errors.Is(err, errcode.ErrModelImageBillingMismatch) ||
		errors.Is(err, errcode.ErrModelVideoBillingMismatch) ||
		errors.Is(err, errcode.ErrModelVideoBillingPriceTableMissing) ||
		errors.Is(err, errcode.ErrModelMaxOutputExceedsContext)
}

// validateModelCandidateConsistency applies the cross-entity invariants
// to one model's effective declaration against its candidate set's effective
// post-save states:
//
//   - image rule: a model whose output contains image prices per delivered
//     image, so every ENABLED candidate must bill per image and carry a
//     stored pricing table — a token-billed enabled candidate delivers images
//     nothing bills. Disabled candidates are exempt: they route nothing, and
//     the rule must not block storing a work-in-progress mapping.
//   - video rule: a model whose ONLY declared output is video prices per
//     delivered video, so every ENABLED candidate must bill per second or per
//     million tokens of video and carry a stored video pricing table with at
//     least one tier. The same disabled-candidate exemption applies, and a
//     model that also serves any other output is exempt entirely: its
//     token-billed mappings price that other traffic.
//   - context rule: an enabled candidate's max_output must not exceed the
//     model's declared context_length. Equal passes (a candidate may fill the
//     whole window); an undeclared context pins nothing.
//
// All rules read the LENIENT parsers (OutputModalityList,
// NormalizeBillingMode, ParseImagePricingTiers, ParseVideoPricingTiers) on
// purpose: a save re-asserts the pair exactly as every reader will read it
// back, so a legacy malformed value surfaces as a save-time rejection rather
// than passing the save and breaking at read.
func validateModelCandidateConsistency(m model.Model, candidates []candidateDeclaration) error {
	if m.ServesOutputModality(model.OutputModalityImage) {
		for _, c := range candidates {
			if !c.enabled {
				continue
			}
			if model.NormalizeBillingMode(c.billingMode) != model.BillingModeImage ||
				model.ParseImagePricingTiers(c.imageTiersJSON) == nil {
				return fmt.Errorf("%w: enabled candidate of provider %d bills %q",
					errcode.ErrModelImageBillingMismatch, c.providerID, c.billingMode)
			}
		}
	}
	if m.OutputVideoExclusive() {
		for _, c := range candidates {
			if !c.enabled {
				continue
			}
			if err := videoBillingRefusal(c.providerID, c.billingMode, c.videoTiersJSON); err != nil {
				return err
			}
		}
	}
	if m.ContextLength != nil {
		for _, c := range candidates {
			if !c.enabled {
				continue
			}
			if c.maxOutput > *m.ContextLength {
				return fmt.Errorf("%w: enabled candidate of provider %d declares max_output %d over context_length %d",
					errcode.ErrModelMaxOutputExceedsContext, c.providerID, c.maxOutput, *m.ContextLength)
			}
		}
	}
	return nil
}

// validateModelSaveConsistency applies the save-time rules to a model PATCH:
// the model's effective post-save declaration (each submitted field over the
// stored row) is checked in its own right (temperature) and against the
// candidate set, which is re-read inside the same transaction that is about
// to write — the pair cannot change between the check and the write.
// canonicalOutput is the already-validated canonical JSON of a submitted
// output declaration; empty means the PATCH leaves the stored one alone.
func (s *ModelService) validateModelSaveConsistency(tx *gorm.DB, stored model.Model, in UpdateModelInput, canonicalOutput string) error {
	effective := stored
	if in.OutputModalitiesSet {
		effective.OutputModalities = canonicalOutput
	}
	if in.ContextLengthSet {
		effective.ContextLength = in.ContextLength
	}
	if in.TemperatureSet {
		effective.Temperature = in.Temperature
	}
	if err := validateTemperature(effective.Temperature); err != nil {
		return err
	}
	rows, err := repository.ListModelCandidatesByModelID(tx, stored.ID)
	if err != nil {
		return err
	}
	declarations := make([]candidateDeclaration, len(rows))
	for i, row := range rows {
		declarations[i] = declarationFromRow(row)
	}
	return validateModelCandidateConsistency(effective, declarations)
}

// validateCandidateSaveConsistency applies the cross-entity rules to a
// candidate save: it re-reads the model and the sibling candidates — the
// other side of the pair the rules span — and swaps the saved candidate's
// entry for its effective post-save state. candidateID 0 means a create,
// whose declaration is appended to the siblings' list. The saved candidate's
// own temperature never enters this check: temperature is model-level
// metadata, validated where it is written (the model save path), and nothing
// a candidate save touches can change it.
func (s *ModelService) validateCandidateSaveConsistency(modelID, candidateID uint, effective candidateDeclaration) error {
	m, err := repository.FindModelByID(s.db, modelID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// The model was deleted while this save was in flight — the
			// candidate save answers the deletion, not a bare 500.
			return errcode.ErrModelNotFound
		}
		return err
	}
	rows, err := repository.ListModelCandidatesByModelID(s.db, modelID)
	if err != nil {
		return err
	}
	declarations := make([]candidateDeclaration, 0, len(rows)+1)
	replaced := false
	for _, row := range rows {
		if row.ID == candidateID {
			declarations = append(declarations, effective)
			replaced = true
			continue
		}
		declarations = append(declarations, declarationFromRow(row))
	}
	// A create's declaration joins the siblings at the end; candidateID 0
	// matches no stored row (primary keys start at 1), so replaced stays false
	// and the append below is what carries it in.
	if !replaced {
		declarations = append(declarations, effective)
	}
	return validateModelCandidateConsistency(*m, declarations)
}

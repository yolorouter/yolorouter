package modeladmin

// Save-time consistency rules between a model's capability declaration and
// its candidate set. The invariants span BOTH sides of the pair, so every
// save — the model save and the candidate save alike — re-reads the other
// side and re-asserts them against the effective post-save state; neither
// path alone can drift the pair into self-contradiction. The criteria are
// hard-coded constants rather than admin-configurable policy, and bind only
// the admin save paths (the gateway's forwarding behaviour reads none of
// this). Non-save transitions do not re-assert the pair, with one exception
// the video rule pays for itself: the rules govern what may be ENABLED, and
// two non-save paths can still flip a row to enabled — the dedicated status
// toggle (which already carried a verified precondition before this file's
// rules existed) and a retest's first-pass auto-enable. The toggle checks the
// video rule as another precondition of the same flip, and the retest
// suppresses its auto-enable when the rule refuses — in both cases only the
// flipping candidate's own declaration is judged, never the siblings'.

import (
	"fmt"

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
// its billing can price a delivered video, the two-part mismatch error
// otherwise. The first part is the rule statement, the second names the
// offending candidate — which provider, and whether it bills a non-video
// mode or carries no price table.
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
		errcode.ErrModelVideoBillingMismatch, providerID)
}

// validateVideoEnableBilling is the video rule's enable-path form, applied by
// the two non-save transitions that can flip a row to enabled: the status
// toggle (as another precondition of the flip, after the existing verified
// check) and a retest deciding whether a first pass may auto-enable (a
// refusal suppresses the flip while the verdict still records). Only the
// flipping candidate's own declaration is judged — the toggle and the retest
// are not candidate saves, so the sibling re-assertion does not run there.
// A model that serves any other output is exempt: its token-billed mappings
// price its other traffic.
func validateVideoEnableBilling(m model.Model, c model.ModelCandidate) error {
	if !m.OutputVideoExclusive() {
		return nil
	}
	return videoBillingRefusal(c.ProviderID, c.BillingMode, c.VideoPricingTiers)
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

// validateCandidateSaveConsistency applies the two cross-entity rules to a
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

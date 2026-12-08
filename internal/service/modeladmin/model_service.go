// Package modeladmin owns model configuration business logic,
// running-status computation, and candidate test orchestration.
package modeladmin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/gateway"
	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/pricecatalog"
	"github.com/yolorouter/yolorouter/internal/protocols"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/internal/providerproto"
	"github.com/yolorouter/yolorouter/internal/repository"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/service/videoprobe"
	"github.com/yolorouter/yolorouter/pkg/crypto"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

const (
	ModelRunningStatusNotConfigured = "not_configured"
	ModelRunningStatusPending       = "pending_test"
	ModelRunningStatusAvailable     = "available"
	ModelRunningStatusDegraded      = "degraded"
	ModelRunningStatusUnavailable   = "unavailable"
)

// modelNamePattern allows slashes as SEGMENT SEPARATORS because upstream
// catalogs routinely namespace model ids (Qwen/Qwen3-...,
// deepseek-ai/DeepSeek-...) and bulk import keeps the external name equal to
// the upstream name. Leading, trailing, and doubled slashes are rejected: no
// real upstream id has them, and the discovery route trims boundary slashes
// from its catch-all parameter, so a name like "foo/" could never be
// retrieved as itself. Known limit: a slash-named model cannot be addressed
// through the Gemini-native ingress, whose URL shape embeds the model name
// in a path segment — such models are called via the JSON-body protocols.
var modelNamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+(?:/[a-zA-Z0-9._-]+)*$`)

type ModelService struct {
	db      *gorm.DB
	secrets crypto.SecretBox
	client  providerclient.ProviderClient
	// bindingCounts, when wired by the assembly layer, supplies the
	// per-candidate sticky-binding counts the model detail view shows for
	// balanced models. Nil (tests, embedders) reads as "no bindings".
	bindingCounts BindingCounter
}

// BindingCounter is the read-only window into the gateway's sticky-binding
// registry: how many caller keys are currently pinned to each provider for
// one model. An interface rather than the concrete registry so this package
// stays independent of the gateway's internals and tests can stub it.
type BindingCounter interface {
	BindingCounts(modelID uint) map[uint]int
}

// SetBindingCounter wires the binding-count source, shared with the gateway
// so the admin view and the router read the same registry. Call once at
// assembly; a second call replaces the first, which only tests do.
func (s *ModelService) SetBindingCounter(bc BindingCounter) {
	s.bindingCounts = bc
}

func NewModelService(db *gorm.DB, secrets crypto.SecretBox, client providerclient.ProviderClient) *ModelService {
	return &ModelService{db: db, secrets: secrets, client: client}
}

type CandidateView struct {
	ID                uint     `json:"id"`
	ProviderID        uint     `json:"provider_id"`
	ProviderName      string   `json:"provider_name"`
	ProviderModelName string   `json:"provider_model_name"`
	InputPrice        float64  `json:"input_price"`
	OutputPrice       float64  `json:"output_price"`
	CacheWritePrice   *float64 `json:"cache_write_price"`
	CacheReadPrice    *float64 `json:"cache_read_price"`
	MaxOutput         int      `json:"max_output"`
	// BillingMode says what settlement prices this candidate in (token,
	// image, video, or audio); ImagePricingTiers is the per-image table,
	// VideoPricingTiers the per-second one, AudioUnitPrice the single
	// per-million-characters price, nil when none is configured.
	BillingMode       string                   `json:"billing_mode"`
	ImagePricingTiers *model.ImagePricingTiers `json:"image_pricing_tiers"`
	VideoPricingTiers *model.VideoPricingTiers `json:"video_pricing_tiers"`
	AudioUnitPrice    *float64                 `json:"audio_unit_price"`
	// PricesDeclared says the row's primary price slots were filled at write
	// time. Stored zeros alone cannot carry it: an unpriced row and an
	// explicitly free one both hold 0. prices_declared is the key the
	// frontend's unpriced classification reads — it wins whenever the server
	// sends it, with the old zero-value heuristic kept as the fallback for
	// servers predating the field.
	PricesDeclared bool `json:"prices_declared"`
	// ProbeOwed says the queue still owes this row a probe — the watch key
	// for unpriced rows, which are probed but never auto-enabled.
	ProbeOwed bool `json:"probe_owed"`
	// Mirrors model.ModelCandidate: true when the last probe confirmed the
	// capability, null when it did not. Informational — routing ignores these.
	SupportsStreaming       *bool `json:"supports_streaming"`
	SupportsFunctionCalling *bool `json:"supports_function_calling"`
	ManagementStatus        int   `json:"management_status"`
	SortOrder               int   `json:"sort_order"`
	VerificationStatus      int   `json:"verification_status"`
	Routable                bool  `json:"routable"`
	// BlockedBy names what stops this candidate being routed to, empty when
	// nothing does. Routable is kept alongside it rather than derived at every
	// call site: a list that only wants to grey out a row should not have to
	// know the vocabulary of reasons to do it.
	BlockedBy          string     `json:"blocked_by"`
	LastTestResult     *int       `json:"last_test_result"`
	LastTestDurationMs *int64     `json:"last_test_duration_ms"`
	LastTestedAt       *time.Time `json:"last_tested_at"`
	// BindingCount is how many caller API keys the gateway currently has
	// pinned to this candidate's provider for THIS model — the balanced
	// scheduling's evenness gauge. POPULATED ONLY by the model-detail
	// endpoint (the count scan takes the registry lock, a cost the list and
	// mutation responses do not pay), so a 0 anywhere else means "not
	// collected here", not "nobody bound". A momentary in-memory number a
	// restart resets; nothing but display should read it.
	BindingCount int `json:"binding_count"`
}

type ModelView struct {
	ID               uint   `json:"id"`
	Name             string `json:"name"`
	ManagementStatus int    `json:"management_status"`
	// SchedulingMode is how the gateway orders this model's candidate chain:
	// failover (sort_order priority) or balanced (per-caller-key spread).
	// Normalized to failover for rows stored before the column existed.
	SchedulingMode model.SchedulingMode `json:"scheduling_mode"`
	RunningStatus  string               `json:"running_status"`
	// SupportsImageInput mirrors the admin's tri-state declaration (nil =
	// undeclared): whether this model can read images, driving the vision
	// fallback and strip behaviors in the gateway. Deprecated in favour of
	// InputModalities, which the save path derives this field from; exposed
	// until the gateway stops reading the column.
	SupportsImageInput *bool `json:"supports_image_input"`
	// ContextLength is the admin's declared context window in tokens; nil
	// means undeclared. Informational — nothing routes on it in this phase.
	ContextLength *int `json:"context_length"`
	// InputModalities is what the model accepts as input, in the modality
	// vocabulary ("text", "image", "audio", "video"). nil means undeclared —
	// the tri-state the old image-input boolean carried, now in array form.
	InputModalities []string `json:"input_modalities"`
	// SupportsTools / SupportsReasoning are the admin's tri-state capability
	// declarations (nil = undeclared, never "no"). Distinct from the
	// candidate-level probe flags: these are model-wide and admin-declared.
	// Informational in this phase.
	SupportsTools     *bool `json:"supports_tools"`
	SupportsReasoning *bool `json:"supports_reasoning"`
	// Temperature is the admin's declared recommended default temperature;
	// nil means undeclared. Model metadata only — it never takes part in the
	// request-passthrough temperature the gateway forwards upstream.
	Temperature *float64 `json:"temperature"`
	// OutputModalities is what the model produces, in the gateway's modality
	// vocabulary ("text", "image"). Drives which endpoints the model answers:
	// a request whose endpoint serves a modality the row does not declare is
	// refused before any candidate is walked.
	OutputModalities []string        `json:"output_modalities"`
	Candidates       []CandidateView `json:"candidates"`
	CreatedAt        time.Time       `json:"created_at"`
}

// Why a candidate cannot be routed to. Each value names a different repair, and
// which one applies is the whole question an operator has when a model will not
// serve: turning a provider back on, adding a key, filling in a name, running
// a probe, and repricing a video-only model's mapping are unrelated pieces of
// work.
//
// Empty means routable.
const (
	CandidateBlockedByOwnStatus    = "candidate_disabled"
	CandidateBlockedByProvider     = "provider_disabled"
	CandidateBlockedByNoUsableKey  = "no_usable_key"
	CandidateBlockedByMissingName  = "no_provider_model_name"
	CandidateBlockedByUnverified   = "not_verified"
	CandidateBlockedByVideoBilling = "video_billing_mismatch"
)

// CandidateBlockedBy implements the exhaustive routable-candidate list,
// answering not just whether a candidate can be routed to but what stops it —
// this deliberately does NOT check anything resembling the
// authorized_destination_version/destination_version staleness gate; a
// candidate's mapping validity and a provider key's credential validity are
// different dimensions.
//
// The order is the order an operator fixes things in, and it is why only one
// reason is reported rather than all of them: each step is a precondition of
// the next. A probe needs an enabled provider with a usable key and a name to
// probe under, and the candidate's own switch refuses a candidate that has
// neither passed a probe nor — on a model that only serves video — carries a
// video billing declaration able to price a delivered video (the enable gate
// and this view read the same predicate, so the reason shown here is exactly
// the gate that would refuse the flip). The candidate's own switch therefore
// comes last: until everything before it is cleared, flipping it cannot
// succeed.
func CandidateBlockedBy(m model.Model, c model.ModelCandidate, providerEnabled, providerHasAvailableKey bool) string {
	switch {
	case !providerEnabled:
		return CandidateBlockedByProvider
	case !providerHasAvailableKey:
		return CandidateBlockedByNoUsableKey
	case c.ProviderModelName == "":
		return CandidateBlockedByMissingName
	case c.VerificationStatus != model.ModelVerificationStatusPassed:
		return CandidateBlockedByUnverified
	case m.OutputVideoExclusive() && !billsDeliverableVideo(c.BillingMode, c.VideoPricingTiers):
		return CandidateBlockedByVideoBilling
	case c.ManagementStatus != model.ModelCandidateStatusEnabled:
		return CandidateBlockedByOwnStatus
	default:
		return ""
	}
}

// computeModelRunningStatus aggregates candidate routability into one status.
// The two schedulers read "degraded" differently. Failover has a designated
// head: a healthy head is available regardless of the tail, and a dead head
// with a live backup means traffic failed over. Balanced has no head — each
// caller key enters at its own bound candidate — so any dead candidate among
// live ones means part of the spread is failing over, and swapping
// sort_order must never change the verdict.
func computeModelRunningStatus(mode model.SchedulingMode, candidates []CandidateView) string {
	if len(candidates) == 0 {
		return ModelRunningStatusNotConfigured
	}
	anyVerified := false
	routableCount := 0
	for _, c := range candidates {
		if c.VerificationStatus == model.ModelVerificationStatusPassed {
			anyVerified = true
		}
		if c.Routable {
			routableCount++
		}
	}
	if !anyVerified {
		return ModelRunningStatusPending
	}
	if routableCount == 0 {
		return ModelRunningStatusUnavailable
	}
	if mode.Normalized() == model.ModelSchedulingModeBalanced {
		if routableCount == len(candidates) {
			return ModelRunningStatusAvailable
		}
		return ModelRunningStatusDegraded
	}
	if candidates[0].Routable {
		return ModelRunningStatusAvailable
	}
	return ModelRunningStatusDegraded
}

// ProviderHasAvailableKey applies the same "available key" rule
// the provider running-status computation uses: enabled + verified +
// authorized for the provider's current destination_version.
func ProviderHasAvailableKey(keys []model.ProviderKey, destinationVersion int) bool {
	for _, k := range keys {
		if k.ManagementStatus == model.ProviderKeyStatusEnabled && k.VerificationStatus == model.VerificationStatusPassed &&
			k.AuthorizedDestinationVersion == destinationVersion {
			return true
		}
	}
	return false
}

// buildCandidateView maps a ModelCandidate plus its already-resolved
// provider name/routability into the API-facing CandidateView shape — the
// one piece of construction shared by toModelView (batched, list-wide) and
// toCandidateView (single candidate, always fetches its own provider/keys).
func buildCandidateView(c model.ModelCandidate, providerName string, blockedBy string) CandidateView {
	return CandidateView{
		ID: c.ID, ProviderID: c.ProviderID, ProviderName: providerName, ProviderModelName: c.ProviderModelName,
		InputPrice: c.InputPrice, OutputPrice: c.OutputPrice, CacheWritePrice: c.CacheWritePrice, CacheReadPrice: c.CacheReadPrice,
		MaxOutput: c.MaxOutput, BillingMode: model.NormalizeBillingMode(c.BillingMode), ImagePricingTiers: model.ParseImagePricingTiers(c.ImagePricingTiers), VideoPricingTiers: model.ParseVideoPricingTiers(c.VideoPricingTiers), AudioUnitPrice: c.AudioUnitPrice,
		PricesDeclared: c.PricesDeclared, ProbeOwed: c.ProbeOwed,
		SupportsStreaming: c.SupportsStreaming, SupportsFunctionCalling: c.SupportsFunctionCalling,
		ManagementStatus: c.ManagementStatus, SortOrder: c.SortOrder, VerificationStatus: c.VerificationStatus,
		Routable:           blockedBy == "",
		BlockedBy:          blockedBy,
		LastTestResult:     c.LastTestResult,
		LastTestDurationMs: c.LastTestDurationMs,
		LastTestedAt:       c.LastTestedAt,
	}
}

// toModelView never queries the database itself — keysByProvider must
// already hold every provider's keys referenced by candidates (batched by
// the caller via repository.ListProviderKeysByProviderIDs) so that listing
// many models doesn't turn into one key query per candidate.
func (s *ModelService) toModelView(m model.Model, candidates []model.ModelCandidate, keysByProvider map[uint][]model.ProviderKey) ModelView {
	views := s.buildCandidateViews(m, candidates, keysByProvider)
	return ModelView{
		//nolint:staticcheck // SA1019: the API keeps exposing the deprecated
		// column through the transition; the console reads it until it moves
		// to input_modalities.
		ID: m.ID, Name: m.Name, ManagementStatus: m.ManagementStatus, SupportsImageInput: m.SupportsImageInput,
		ContextLength:     m.ContextLength,
		InputModalities:   m.InputModalityList(),
		SupportsTools:     m.SupportsTools,
		SupportsReasoning: m.SupportsReasoning,
		Temperature:       m.Temperature,
		OutputModalities:  m.OutputModalityList(),
		SchedulingMode:    m.SchedulingMode.Normalized(),
		RunningStatus:     computeModelRunningStatus(m.SchedulingMode, views), Candidates: views, CreatedAt: m.CreatedAt,
	}
}

// toModelDetailView is toModelView plus the per-candidate sticky-binding
// counts, which only the detail endpoint serves: the count lookup takes the
// registry's lock and scans it, fine once per request but not as a per-model
// cost inside a list response — and the list UI shows no such column.
//
// Counts are a balanced-model concern: failover chains have no bindings to
// count, and showing zeros there would read as "balanced but nobody bound" —
// a state that model cannot even be in.
func (s *ModelService) toModelDetailView(m model.Model, candidates []model.ModelCandidate, keysByProvider map[uint][]model.ProviderKey) ModelView {
	view := s.toModelView(m, candidates, keysByProvider)
	if !m.IsBalanced() || s.bindingCounts == nil {
		return view
	}
	counts := s.bindingCounts.BindingCounts(m.ID)
	for i := range view.Candidates {
		view.Candidates[i].BindingCount = counts[view.Candidates[i].ProviderID]
	}
	return view
}

// buildCandidateViews maps one model's candidates into their API views. The
// model rides along because the blocked-reason list needs its output
// declaration (the video billing reason only applies to a model that serves
// video alone) — the same model the caller is already building the view for,
// so both views of one model cannot disagree about a candidate's routability.
func (s *ModelService) buildCandidateViews(m model.Model, candidates []model.ModelCandidate, keysByProvider map[uint][]model.ProviderKey) []CandidateView {
	views := make([]CandidateView, 0, len(candidates))
	for _, c := range candidates {
		providerEnabled := false
		hasAvailableKey := false
		providerName := ""
		if c.Provider != nil {
			providerEnabled = c.Provider.ManagementStatus == model.ProviderStatusEnabled
			providerName = c.Provider.Name
			hasAvailableKey = ProviderHasAvailableKey(keysByProvider[c.ProviderID], c.Provider.DestinationVersion)
		}
		blockedBy := CandidateBlockedBy(m, c, providerEnabled, hasAvailableKey)
		views = append(views, buildCandidateView(c, providerName, blockedBy))
	}
	return views
}

// KeysByProviderForCandidates batches the provider-keys lookup for every
// distinct ProviderID referenced across candidates into a single query
// (repository.ListProviderKeysByProviderIDs), avoiding the N+1 pattern of
// looking up one provider's keys per candidate.
func KeysByProviderForCandidates(db *gorm.DB, candidates []model.ModelCandidate) (map[uint][]model.ProviderKey, error) {
	providerIDSet := make(map[uint]struct{}, len(candidates))
	for _, c := range candidates {
		providerIDSet[c.ProviderID] = struct{}{}
	}
	providerIDs := make([]uint, 0, len(providerIDSet))
	for id := range providerIDSet {
		providerIDs = append(providerIDs, id)
	}
	keys, err := repository.ListProviderKeysByProviderIDs(db, providerIDs)
	if err != nil {
		return nil, err
	}
	keysByProvider := make(map[uint][]model.ProviderKey, len(providerIDs))
	for _, k := range keys {
		keysByProvider[k.ProviderID] = append(keysByProvider[k.ProviderID], k)
	}
	return keysByProvider, nil
}

func (s *ModelService) ListModels() ([]ModelView, error) {
	models, err := repository.ListModels(s.db)
	if err != nil {
		return nil, err
	}
	ids := make([]uint, len(models))
	for i, m := range models {
		ids[i] = m.ID
	}
	allCandidates, err := repository.ListModelCandidatesByModelIDs(s.db, ids)
	if err != nil {
		return nil, err
	}
	candidatesByModel := make(map[uint][]model.ModelCandidate, len(models))
	for _, c := range allCandidates {
		candidatesByModel[c.ModelID] = append(candidatesByModel[c.ModelID], c)
	}
	keysByProvider, err := KeysByProviderForCandidates(s.db, allCandidates)
	if err != nil {
		return nil, err
	}
	views := make([]ModelView, 0, len(models))
	for _, m := range models {
		views = append(views, s.toModelView(m, candidatesByModel[m.ID], keysByProvider))
	}
	return views, nil
}

func (s *ModelService) GetModelDetail(id uint) (*ModelView, error) {
	m, err := repository.FindModelByID(s.db, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrModelNotFound
		}
		return nil, err
	}
	candidates, err := repository.ListModelCandidatesByModelID(s.db, id)
	if err != nil {
		return nil, err
	}
	keysByProvider, err := KeysByProviderForCandidates(s.db, candidates)
	if err != nil {
		return nil, err
	}
	view := s.toModelDetailView(*m, candidates, keysByProvider)
	return &view, nil
}

type CreateModelInput struct {
	Name string
	// SchedulingMode is optional: the empty value means the default
	// (failover). Any other value must be one of the two modes.
	SchedulingMode model.SchedulingMode
	// OutputModalities is optional: an empty list creates the model as
	// text-only, which is what every model without a declaration is.
	OutputModalities []string
}

func isValidModelName(name string) bool {
	return len(name) > 0 && len(name) <= 100 && modelNamePattern.MatchString(name)
}

// resolveSchedulingMode validates a creation-submitted mode and maps the
// empty value onto the default: a create request that never mentions the
// field gets failover. Updates do NOT share this mapping — there "present but
// empty" is an invalid value, not a request for the default.
func resolveSchedulingMode(mode model.SchedulingMode) (model.SchedulingMode, error) {
	if mode == "" {
		return model.ModelSchedulingModeFailover, nil
	}
	if !mode.Valid() {
		return "", errcode.ErrModelSchedulingModeInvalid
	}
	return mode, nil
}

// resolveOutputModalities validates a creation-submitted declaration and
// maps the empty list onto the text-only default: a create request that
// never mentions the field gets a text model, same as every row that
// predates the column. Updates do NOT share this mapping — there a present
// empty list is a rejection, not a request for the default.
func resolveOutputModalities(list []string) (string, error) {
	if len(list) == 0 {
		return model.DefaultOutputModalitiesJSON, nil
	}
	out, err := model.CanonicalOutputModalities(list)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errcode.ErrModelOutputModalityInvalid, err)
	}
	return out, nil
}

func (s *ModelService) CreateModel(input CreateModelInput, now time.Time) (*ModelView, error) {
	if !isValidModelName(input.Name) {
		return nil, fmt.Errorf("%w: model name must be slash-separated segments of letters, digits, dots, hyphens, and underscores", errcode.ErrModelNameTaken)
	}
	schedulingMode, err := resolveSchedulingMode(input.SchedulingMode)
	if err != nil {
		return nil, err
	}
	outputModalities, err := resolveOutputModalities(input.OutputModalities)
	if err != nil {
		return nil, err
	}
	if _, err := repository.FindModelByName(s.db, input.Name); err == nil {
		return nil, errcode.ErrModelNameTaken
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	m := &model.Model{Name: input.Name, ManagementStatus: model.ModelStatusEnabled, SchedulingMode: schedulingMode, OutputModalities: outputModalities, CreatedAt: now, UpdatedAt: now}
	if err := repository.CreateModel(s.db, m); err != nil {
		if repository.IsUniqueViolation(err) {
			return nil, errcode.ErrModelNameTaken
		}
		return nil, err
	}
	return s.GetModelDetail(m.ID)
}

// Reasons a name is skipped by CreateModelsBatch, surfaced verbatim in the
// per-item summary so the client can group them ("already exists" vs
// "invalid name").
const (
	BatchSkipReasonExists  = "exists"
	BatchSkipReasonInvalid = "invalid"
)

type BatchSkippedModel struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type BatchCreateModelsResult struct {
	Created []ModelView         `json:"created"`
	Skipped []BatchSkippedModel `json:"skipped"`
}

// CreateModelsBatchInput is CreateModelInput's batch sibling. SchedulingMode
// and OutputModalities apply to every created row (empty mode = the failover
// default, empty modalities = text-only) — the batch endpoint is the create
// dialog's preset quick-add, and a choice made there is a statement about the
// whole submission, not one name.
type CreateModelsBatchInput struct {
	Names            []string
	SchedulingMode   model.SchedulingMode
	OutputModalities []string
}

// CreateModelsBatch creates each requested name best-effort: invalid names and
// names that already exist are skipped and reported, the rest are created. A
// name repeated within the batch is created once; later occurrences skip as
// "exists" (the first insert is visible to the later lookup inside the same
// transaction).
//
// All inserts run in ONE transaction: a genuine storage failure rolls the
// whole batch back and returns an error, so the caller never ends up with some
// models silently committed while it sees a total failure (which would make a
// retry report those committed names as already-existing). Invalid/duplicate
// names are skips, not errors, so they never abort the transaction.
func (s *ModelService) CreateModelsBatch(in CreateModelsBatchInput, now time.Time) (*BatchCreateModelsResult, error) {
	resolvedMode, err := resolveSchedulingMode(in.SchedulingMode)
	if err != nil {
		return nil, err
	}
	// The declaration is batch-level, so a bad list rejects the whole request
	// — the same treatment the single create applies — rather than skipping
	// names for a reason that is not about any one name.
	outputModalities, err := resolveOutputModalities(in.OutputModalities)
	if err != nil {
		return nil, err
	}
	result := &BatchCreateModelsResult{Created: []ModelView{}, Skipped: []BatchSkippedModel{}}
	txErr := s.db.Transaction(func(tx *gorm.DB) error {
		for _, name := range in.Names {
			if !isValidModelName(name) {
				result.Skipped = append(result.Skipped, BatchSkippedModel{Name: name, Reason: BatchSkipReasonInvalid})
				continue
			}
			if _, err := repository.FindModelByName(tx, name); err == nil {
				result.Skipped = append(result.Skipped, BatchSkippedModel{Name: name, Reason: BatchSkipReasonExists})
				continue
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			m := &model.Model{Name: name, ManagementStatus: model.ModelStatusEnabled, SchedulingMode: resolvedMode, OutputModalities: outputModalities, CreatedAt: now, UpdatedAt: now}
			if err := repository.CreateModel(tx, m); err != nil {
				// A unique violation here means a concurrent request claimed
				// the name between the lookup above and this insert; roll the
				// batch back and let the caller retry (which then skips it as
				// existing) rather than poison the transaction with a caught
				// constraint error.
				return err
			}
			// A brand-new model has no candidates, so its view is built
			// directly from the inserted row (running status not_configured)
			// instead of re-reading it — the row isn't visible outside this
			// still-open transaction anyway.
			result.Created = append(result.Created, s.toModelView(*m, nil, nil))
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return result, nil
}

type CreateCandidateInput struct {
	ProviderID        uint
	ProviderModelName string
	// InputPrice / OutputPrice are the token slot prices as pointers so an
	// absent field means "unpriced" (the row stores 0 with the declaration
	// fact false) while a submitted 0 means "free" (declared). A negative
	// value is a typo that would bill backwards and is rejected by the
	// transport binding.
	InputPrice       *float64
	OutputPrice      *float64
	CacheWritePrice  *float64
	CacheReadPrice   *float64
	MaxOutput        int
	ManagementStatus int // requested target status; only ==Enabled triggers the server-side retest
	// BillingMode and ImagePricingTiers say what settlement prices this
	// candidate in and, for image mode, the per-image table. Both optional:
	// the create default is the token mode every candidate had before.
	BillingMode       string
	ImagePricingTiers *model.ImagePricingTiers
	// VideoPricingTiers is the tier table a video-billed create requires
	// (either video unit reads it), in the shared frontend editor's shape.
	VideoPricingTiers *model.VideoPricingTiers
	// AudioUnitPrice is the per-million-characters price an audio-mode
	// create carries. Nil is a legal unpriced declaration (the row bills as
	// unknown until a price is filled in); negative is a typo that would
	// bill backwards.
	AudioUnitPrice *float64
}

// Where a suggested price came from; empty ("") means nothing matched.
const (
	PriceSourceHistory = "history"
	PriceSourceSeed    = "seed"
)

// SuggestedPrice is one auto-fill result for a provider+model pair. The four
// price slots mirror model.ModelCandidate; Source records where the value came
// from so the UI can tell the admin ("from history" vs "from official catalog")
// and is empty ("") when nothing was found — the form then stays at its default.
type SuggestedPrice struct {
	InputPrice      float64  `json:"input_price"`
	OutputPrice     float64  `json:"output_price"`
	CacheWritePrice *float64 `json:"cache_write_price"`
	CacheReadPrice  *float64 `json:"cache_read_price"`
	// AudioUnitPrice is the per-million-characters suggestion an audio-mode
	// candidate prefills from, in place of the four token slots.
	AudioUnitPrice *float64 `json:"audio_unit_price"`
	Source         string   `json:"source"` // "history" | "seed" | ""
	// CatalogUpdatedAt is the freshness date of the built-in price catalog, in
	// YYYY-MM-DD form, set only for Source "seed". The catalog is refreshed
	// daily by an automated cron (see internal/pricecatalog/live.go), so this
	// date tracks how current the suggested price is — a stale date means the
	// auto-refresh has been failing and the figure may bill an outdated rate;
	// the UI shows it next to the suggestion. Empty for the other sources,
	// where the price came from this deployment's own records.
	CatalogUpdatedAt string `json:"catalog_updated_at"`
}

// SuggestCandidatePrice looks up a price to pre-fill when adding a candidate,
// checking two sources in order: this provider's own previously-saved price
// for the same model (history), then the built-in seed catalog keyed by the
// provider's base_url host. Prices follow the provider, so history takes
// precedence — it reflects what this provider actually charges (possibly a
// negotiated rate) rather than the catalog's generic figure. An empty Source
// means neither source matched and the caller leaves the fields at default.
//
// providerModelName is the name that will actually be sent upstream. Leaving
// the field blank means "use the model's own name", and the caller resolves
// that substitution before asking — a blank name here matches nothing and
// yields an empty suggestion rather than pricing the wrong model.
func (s *ModelService) SuggestCandidatePrice(providerID uint, providerModelName string) (SuggestedPrice, error) {
	providerModelName = strings.TrimSpace(providerModelName)
	if providerModelName == "" {
		return SuggestedPrice{}, nil
	}

	// 1. History: the most recent candidate for this provider + model name.
	// An audio-mode history row suggests its character price — the four token
	// slots are inert under that mode, and prefilling them would price a
	// speech mapping as tokens.
	if hist, err := repository.FindLatestCandidatePrice(s.db, providerID, providerModelName); err == nil {
		if model.NormalizeBillingMode(hist.BillingMode) == model.BillingModeAudio {
			if hist.AudioUnitPrice == nil {
				return SuggestedPrice{}, nil
			}
			return SuggestedPrice{AudioUnitPrice: hist.AudioUnitPrice, Source: PriceSourceHistory}, nil
		}
		return SuggestedPrice{
			InputPrice:      hist.InputPrice,
			OutputPrice:     hist.OutputPrice,
			CacheWritePrice: hist.CacheWritePrice,
			CacheReadPrice:  hist.CacheReadPrice,
			Source:          PriceSourceHistory,
		}, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return SuggestedPrice{}, err
	}

	// 2. Seed catalog: needs the provider's base_url to resolve the host key.
	provider, err := repository.FindProviderByID(s.db, providerID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return SuggestedPrice{}, errcode.ErrProviderNotFound
		}
		return SuggestedPrice{}, err
	}
	if p, ok := pricecatalog.Lookup(provider.BaseURL, providerModelName); ok {
		return SuggestedPrice{
			InputPrice:       p.Input,
			OutputPrice:      p.Output,
			CacheWritePrice:  p.CacheWrite,
			CacheReadPrice:   p.CacheRead,
			Source:           PriceSourceSeed,
			CatalogUpdatedAt: pricecatalog.UpdatedAt(),
		}, nil
	}
	if a, ok := pricecatalog.LookupAudio(provider.BaseURL, providerModelName); ok {
		return SuggestedPrice{AudioUnitPrice: &a, Source: PriceSourceSeed, CatalogUpdatedAt: pricecatalog.UpdatedAt()}, nil
	}

	return SuggestedPrice{}, nil
}

// decryptHighestPriorityAvailableKey picks the sort_order-first available
// key (enabled+verified+authorized for the provider's current
// destination_version) and decrypts it — candidate tests never touch a key
// that a real request wouldn't itself be allowed to use. ListProviderKeysByProvider
// already orders by sort_order, so the first match here is the
// highest-priority one.
func (s *ModelService) decryptHighestPriorityAvailableKey(keys []model.ProviderKey, destinationVersion int) (string, error) {
	for _, k := range keys {
		if k.ManagementStatus != model.ProviderKeyStatusEnabled || k.VerificationStatus != model.VerificationStatusPassed {
			continue
		}
		// The destination-version check is what makes the promise above true.
		// Without it a probe would send a key to a base_url or protocol the key
		// was never authorized against: changing either bumps
		// destination_version precisely so existing keys stop being used until
		// they are re-entered, and the gateway honours that. A probe that ignored
		// it would hand the credential to a newly configured host — and since
		// candidates now probe on every save, it would do so routinely.
		if k.AuthorizedDestinationVersion != destinationVersion {
			continue
		}
		return s.secrets.Decrypt(k.EncryptedKey)
	}
	return "", errcode.ErrProviderNoTestableModel
}

// classifyBasicResult reduces a basic mapping probe to how verification_status
// should change. overwrite=false means "leave the stored status alone".
//
// The distinction matters because verification_status gates routing: recording an
// inconclusive probe as Failed would take a healthy candidate out of service for
// every request until someone landed a successful retest by hand.
//
// Only two outcomes are decisive about a MAPPING, since the mapping under test is
// "does this provider serve this model name": success proves it does, and the
// model not existing (or being denied specifically for this model) proves it does
// not. Everything else describes the provider's health or the credential rather
// than the mapping — and a candidate's mapping validity is deliberately a
// separate dimension from its key's credential validity (see
// CandidateBlockedBy), so a bad or rate-limited key must not brand the mapping
// broken. An unusable key already makes the candidate unroutable through
// ProviderHasAvailableKey.
func classifyBasicResult(result providerclient.TestResult) (status int, overwrite bool) {
	switch result.Outcome {
	case providerclient.TestSuccess:
		return model.ModelVerificationStatusPassed, true
	case providerclient.TestModelNotFound:
		return model.ModelVerificationStatusFailed, true
	case providerclient.TestPermissionDenied:
		if result.IsModelScoped {
			return model.ModelVerificationStatusFailed, true
		}
		return 0, false
	default:
		return 0, false
	}
}

// classifyCapabilityResult reduces a capability probe to the value to persist:
// true when the capability demonstrably worked, nil otherwise.
//
// It never records a decisive "not supported", because nothing here can tell one
// apart reliably. A model that ignores tools answers 200 with no tool call, which
// is indistinguishable from a mid-stream reset; a refusal arrives as a 4xx, which
// is shared with rate limits, billing and timeouts. Since these flags are shown
// to the admin rather than used for routing, guessing wrong costs a misleading
// tick, and guessing conservatively costs nothing — so the flag means exactly
// "last probe confirmed this", and its absence means "not confirmed".
func classifyCapabilityResult(result providerclient.TestResult) *bool {
	if result.Outcome == providerclient.TestSuccess {
		supported := true
		return &supported
	}
	return nil
}

// runCapabilityTest dispatches one of the two capability probes. The basic
// mapping probe is not routed through here — runCandidateProbes calls
// TestChatCompletion directly, because it gates the other two rather than being
// one of them.
func (s *ModelService) runCapabilityTest(ctx context.Context, proto protocols.ProtocolID, testType, baseURL, apiKey, providerModelName string) (providerclient.TestResult, error) {
	switch testType {
	case "streaming":
		return s.client.TestStreamingCompletion(ctx, proto, baseURL, apiKey, providerModelName)
	case "function_calling":
		return s.client.TestFunctionCalling(ctx, proto, baseURL, apiKey, providerModelName)
	default:
		return providerclient.TestResult{}, fmt.Errorf("unknown capability test_type %q", testType)
	}
}

// ProbeReport is one probe's admin-facing result.
type ProbeReport struct {
	// Ran is false when the probe was deliberately skipped. The UI must show
	// that as "not tested" rather than as a verdict, so an operator never reads
	// a skipped capability probe as proof the capability is missing.
	Ran bool `json:"ran"`
	// Supported is the verdict. For the basic probe it is never nil while Ran is
	// true: anything short of success means the mapping cannot be enabled. For a
	// capability probe it is tri-state — nil means the probe was inconclusive.
	Supported  *bool `json:"supported"`
	Outcome    *int  `json:"outcome"`
	DurationMs int64 `json:"duration_ms"`
	// Detail is the probe's admin-facing diagnostic (empty on success). For the
	// basic probe it is also what gets persisted as the mapping's failure
	// reason, so asynchronous probe failures stay explainable after the fact.
	Detail string `json:"detail,omitempty"`
	// verificationStatus carries the basic probe's decisive verdict for the
	// verification_status column, or nil when the probe was inconclusive and the
	// stored status must be left alone. Unexported because it is an internal
	// write decision rather than something the admin UI displays; the JSON
	// encoder simply skips it.
	verificationStatus *int
}

// Passed reports whether this probe produced an affirmative verdict.
func (p ProbeReport) Passed() bool { return p.Ran && p.Supported != nil && *p.Supported }

// CandidateTestReport is the full result of probing one mapping.
type CandidateTestReport struct {
	Basic           ProbeReport `json:"basic"`
	Streaming       ProbeReport `json:"streaming"`
	FunctionCalling ProbeReport `json:"function_calling"`
}

// TestAndCreateResult is what the test-then-save endpoint returns. Created is
// false when enablement was requested but the basic probe failed: the caller
// asked for a mapping that works now, so nothing is written and the admin can
// fix the configuration and retry without a dead row being left behind.
type TestAndCreateResult struct {
	Report    CandidateTestReport `json:"report"`
	Created   bool                `json:"created"`
	Candidate *CandidateView      `json:"candidate"`
}

// probeShape is which endpoint family a mapping's basic probe speaks.
// A pair of booleans was tried first and decayed on contact with a third
// family: one value with three spellings says what a caller may pass
// without a fourth arriving as another bool.
type probeShape int

const (
	probeShapeChat probeShape = iota
	probeShapeImage
	probeShapeVideo
	probeShapeAudio
)

// runCandidateProbes runs the basic mapping probe first and, only when it
// passes, the two capability probes concurrently.
//
// The basic probe gates the others because it is the one that proves the
// fundamentals — credential, address, model name. When it fails the capability
// probes cannot produce a meaningful verdict, so running them would spend two
// more upstream requests to learn nothing, and would risk recording a
// misleading "not supported" for a mapping that is simply misconfigured. Once
// the fundamentals hold the remaining two are independent, so they run together
// to keep the admin's wait to two round trips rather than three.
//
// probeScope is the identity the video arm's probe rows carry: every
// mapping probe path funnels through here, so every entry — retest,
// test-and-create, enable, queue, standalone — records its accepted video
// submits as probe task rows through the one stamping below.
func (s *ModelService) runCandidateProbes(ctx context.Context, proto protocols.ProtocolID, baseURL, apiKey, providerModelName string, shape probeShape, probeScope providerclient.VideoProbeScope) (CandidateTestReport, error) {
	var report CandidateTestReport

	// An image-only or video-only model is probed the way traffic reaches
	// it: through the endpoint family it actually serves. A chat probe
	// against one answers nothing the mapping needs — it would fail on a
	// working provider and never let the candidate verify — and the
	// capability probes (streaming, tool calls) describe behaviours these
	// models do not carry, so they are skipped rather than recorded as
	// absent.
	var basic providerclient.TestResult
	var err error
	switch shape {
	case probeShapeImage:
		basic, err = s.client.TestImageGeneration(ctx, baseURL, apiKey, providerModelName)
	case probeShapeVideo:
		// The video arm's submits render and bill for real, so this arm
		// is the one that carries the probe recorder: an accepted submit
		// lands as a probe task row (source 'probe', no owning key) and
		// its first query updates that row.
		basic, err = s.client.TestVideoGeneration(providerclient.WithVideoProbeRecorder(ctx, videoprobe.NewProbeTaskRecorder(s.db, probeScope)), baseURL, apiKey, providerModelName)
	case probeShapeAudio:
		basic, err = s.client.TestSpeechGeneration(ctx, baseURL, apiKey, providerModelName)
	default:
		basic, err = s.client.TestChatCompletion(ctx, proto, baseURL, apiKey, providerModelName)
	}
	if err != nil {
		return report, err
	}
	basicOutcome := int(basic.Outcome)
	basicPassed := basic.Outcome == providerclient.TestSuccess
	report.Basic = ProbeReport{Ran: true, Supported: &basicPassed, Outcome: &basicOutcome, DurationMs: basic.DurationMs, Detail: basic.Detail}
	if status, overwrite := classifyBasicResult(basic); overwrite {
		report.Basic.verificationStatus = &status
	}
	if !basicPassed {
		return report, nil
	}

	if shape != probeShapeChat {
		return report, nil
	}

	// Errors from the capability probes are deliberately not propagated: an
	// unrunnable capability probe leaves an unknown flag, which routes
	// optimistically, whereas failing the whole call would discard a basic
	// probe that already passed and block a mapping that is known to work.
	var streaming, functionCalling ProbeReport
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		streaming = s.runOneCapabilityProbe(ctx, "streaming", proto, baseURL, apiKey, providerModelName)
	}()
	go func() {
		defer wg.Done()
		functionCalling = s.runOneCapabilityProbe(ctx, "function_calling", proto, baseURL, apiKey, providerModelName)
	}()
	wg.Wait()
	report.Streaming = streaming
	report.FunctionCalling = functionCalling

	return report, nil
}

func (s *ModelService) runOneCapabilityProbe(ctx context.Context, testType string, proto protocols.ProtocolID, baseURL, apiKey, providerModelName string) ProbeReport {
	result, err := s.runCapabilityTest(ctx, proto, testType, baseURL, apiKey, providerModelName)
	if err != nil {
		// Ran stays false: an error here means the probe never reached the
		// upstream — this client's test semaphore was saturated (each
		// providerclient.ProviderClient owns its own pool of providerClientConcurrency slots, so
		// candidate probes contend only with other candidate probes), or the
		// admin's request was cancelled. Reporting it as having run would make
		// toProbeCommit treat the run as authoritative and overwrite stored
		// verdicts with "unknown", destroying an earned verdict because of a
		// local concurrency limit. It would also tell the operator the provider
		// gave no clear answer when the provider was never asked.
		return ProbeReport{Ran: false, Supported: nil, DurationMs: result.DurationMs}
	}
	outcome := int(result.Outcome)
	return ProbeReport{Ran: true, Supported: classifyCapabilityResult(result), Outcome: &outcome, DurationMs: result.DurationMs}
}

// toProbeCommit reduces a report to the row update it implies. The run's
// duration is the basic probe's: it is the only probe guaranteed to have run,
// and the two capability probes overlap so summing them would overstate the
// elapsed time.
func toProbeCommit(report CandidateTestReport) repository.CandidateProbeCommit {
	// A basic probe that never ran leaves the mapping untested, not failed:
	// "failed" is a verdict the upstream returned, and claiming one that was
	// never obtained would misreport a mapping nobody has been able to check yet.
	commit := repository.CandidateProbeCommit{
		VerificationStatus:      report.Basic.verificationStatus,
		SupportsStreaming:       report.Streaming.Supported,
		SupportsFunctionCalling: report.FunctionCalling.Supported,
		LastTestResult:          report.Basic.Outcome,
		DurationMs:              report.Basic.DurationMs,
	}
	// The failure reason is only (re)written when a basic probe actually ran:
	// a pass clears it, a failure stores the diagnostic, and a probe that
	// never happened must not erase the reason from the last one that did.
	if report.Basic.Ran {
		commit.WriteLastTestError = true
		if !report.Basic.Passed() && report.Basic.Detail != "" {
			detail := report.Basic.Detail
			commit.LastTestError = &detail
		}
	}
	return commit
}

// candidateModelID resolves a candidate row to its parent model's id. A
// missing row answers zero, which the probe path reads as "no modality
// declared" — the chat probe — rather than failing a retest over metadata
// it cannot consult.
func (s *ModelService) candidateModelID(candidateID uint) uint {
	c, err := repository.FindModelCandidateByID(s.db, candidateID)
	if err != nil {
		return 0
	}
	return c.ModelID
}

// probeCandidateMapping resolves the provider, its highest-priority usable key
// and the effective upstream model name, then probes the mapping. modelID
// names the parent model row, which is where the modality — and therefore
// which probe to run — is declared. candidateID names the stored candidate
// row the probe is aimed at, zero when the probe runs before any row
// exists (test-and-create): the probe task rows carry it, because it is
// what a probe row prices from and what a later question about "which
// candidate did that probe test" joins through.
func (s *ModelService) probeCandidateMapping(ctx context.Context, modelID, candidateID, providerID uint, providerModelName string) (CandidateTestReport, error) {
	provider, err := repository.FindProviderByID(s.db, providerID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return CandidateTestReport{}, errcode.ErrProviderNotFound
		}
		return CandidateTestReport{}, err
	}
	keys, err := repository.ListProviderKeysByProvider(s.db, providerID)
	if err != nil {
		return CandidateTestReport{}, err
	}
	plaintext, err := s.decryptHighestPriorityAvailableKey(keys, provider.DestinationVersion)
	if err != nil {
		return CandidateTestReport{}, err
	}
	shape := probeShapeChat
	if m, err := repository.FindModelByID(s.db, modelID); err == nil {
		switch {
		case m.OutputImageExclusive():
			shape = probeShapeImage
		case m.OutputVideoExclusive():
			shape = probeShapeVideo
		case m.OutputAudioExclusive():
			shape = probeShapeAudio
		}
	}
	// Same rule as the provider service's key verification: a mapping probe
	// rides the provider's proxy stance so what it measures is the channel
	// routed traffic through this candidate will actually use.
	ctx = gateway.WithUpstreamProxyStance(ctx, gateway.UpstreamProxyStance{Mode: provider.ProxyMode, URL: provider.ProxyURL})
	return s.runCandidateProbes(ctx, providerproto.TypeOf(provider.ProviderType), provider.BaseURL, plaintext, providerModelName, shape, providerclient.VideoProbeScope{
		ProviderID:         providerID,
		ModelID:            modelID,
		CandidateID:        candidateID,
		DestinationVersion: provider.DestinationVersion,
		ProviderKeyID:      model.KeySuffixFor(plaintext),
	})
}

// TestAndCreateCandidate probes a mapping and only then decides whether to
// store it, so an admin asking for a working mapping never ends up with a
// broken one saved behind their back.
//
// The probe results are produced here rather than accepted from the caller. A
// client that could assert its own verification_status would be able to create
// a candidate that reads as verified and then flip it to enabled through the
// status endpoint, which checks only that flag — bypassing the entire
// verification gate.
func (s *ModelService) TestAndCreateCandidate(ctx context.Context, modelID uint, input CreateCandidateInput, now time.Time) (*TestAndCreateResult, error) {
	m, err := repository.FindModelByID(s.db, modelID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrModelNotFound
		}
		return nil, err
	}
	providerModelName := input.ProviderModelName
	if providerModelName == "" {
		providerModelName = m.Name
	}

	requestedEnable := input.ManagementStatus == model.ModelCandidateStatusEnabled

	// The consistency rules are asserted BEFORE the probe runs: a save the
	// rules would refuse regardless of the probe's outcome must not spend
	// upstream requests learning it. requestedEnable is the premise — a save
	// asking for an enabled row is judged against the enabled rules even
	// though a failing probe would have left nothing stored. Resolving the
	// billing declaration here also surfaces its own rejections before the
	// probe rather than after it. The row this path inserts exists only once
	// the verdict is in, so the same rules are asserted again right before
	// that insert (createCandidateWithProbeResults), against the model as it
	// stands by then.
	upstreamBaseURL, err := s.billingDeclarationUpstream(input.ProviderID, input.BillingMode)
	if err != nil {
		return nil, err
	}
	billingMode, tiersJSON, videoTiersJSON, _, err := resolveBillingDeclaration(input.BillingMode, input.ImagePricingTiers, input.VideoPricingTiers, input.AudioUnitPrice, upstreamBaseURL)
	if err != nil {
		return nil, err
	}
	if err := s.validateCandidateSaveConsistency(modelID, 0, candidateDeclaration{
		providerID:     input.ProviderID,
		enabled:        requestedEnable,
		billingMode:    billingMode,
		imageTiersJSON: tiersJSON,
		videoTiersJSON: videoTiersJSON,
		maxOutput:      input.MaxOutput,
	}); err != nil {
		return nil, err
	}

	report, err := s.probeCandidateMapping(ctx, modelID, 0, input.ProviderID, providerModelName)
	if err != nil {
		// The probe could not run at all — no verified key on the provider yet, or
		// the provider vanished. Asking to enable cannot be honoured, so the
		// reason is surfaced. Saving as disabled still goes through with unknown
		// verdicts: a mapping that cannot route yet is exactly what an admin
		// configures while the provider's credential is still being sorted out,
		// and refusing it would leave them with nowhere to put the configuration.
		if requestedEnable {
			return nil, err
		}
		view, createErr := s.createCandidateWithProbeResults(modelID, input, providerModelName, CandidateTestReport{}, now)
		if createErr != nil {
			return nil, createErr
		}
		return &TestAndCreateResult{Report: CandidateTestReport{}, Created: true, Candidate: view}, nil
	}

	if requestedEnable && !report.Basic.Passed() {
		return &TestAndCreateResult{Report: report, Created: false}, nil
	}

	view, err := s.createCandidateWithProbeResults(modelID, input, providerModelName, report, now)
	if err != nil {
		return nil, err
	}
	return &TestAndCreateResult{Report: report, Created: true, Candidate: view}, nil
}

// createCandidateWithProbeResults inserts the row already carrying the verdicts
// from a probe run that happened before it existed. The billing declaration
// goes through the same resolver the plain create path uses, so a mapping
// saved from a probe lands with the pricing the admin picked, not the token
// default an unresolved declaration would silently fall back to.
func (s *ModelService) createCandidateWithProbeResults(
	modelID uint, input CreateCandidateInput, providerModelName string, report CandidateTestReport, now time.Time,
) (*CandidateView, error) {
	upstreamBaseURL, err := s.billingDeclarationUpstream(input.ProviderID, input.BillingMode)
	if err != nil {
		return nil, err
	}
	billingMode, tiersJSON, videoTiersJSON, audioPrice, err := resolveBillingDeclaration(input.BillingMode, input.ImagePricingTiers, input.VideoPricingTiers, input.AudioUnitPrice, upstreamBaseURL)
	if err != nil {
		return nil, err
	}
	managementStatus := model.ModelCandidateStatusDisabled
	if input.ManagementStatus == model.ModelCandidateStatusEnabled && report.Basic.Passed() {
		managementStatus = model.ModelCandidateStatusEnabled
		// The enable was judged before the probe went upstream, against the
		// model as it stood then. A probe is seconds of round trips, so the
		// same save rules are asserted once more against the model as it
		// stands now, the moment before the row lands. A refusal stores the
		// row disabled with its verdict — what a save asking for a disabled
		// row always produces — instead of enabling it into a state the
		// rules refuse. Any other failure is the error it is.
		if err := s.validateCandidateSaveConsistency(modelID, 0, candidateDeclaration{
			providerID:     input.ProviderID,
			enabled:        true,
			billingMode:    billingMode,
			imageTiersJSON: tiersJSON,
			videoTiersJSON: videoTiersJSON,
			maxOutput:      input.MaxOutput,
		}); err != nil {
			if !isSaveRuleRefusal(err) {
				return nil, err
			}
			managementStatus = model.ModelCandidateStatusDisabled
		}
	}
	commit := toProbeCommit(report)
	// A brand-new row has no stored status to preserve, so an inconclusive probe
	// (nil) starts it at Untested rather than leaving the column unset.
	verificationStatus := model.ModelVerificationStatusUntested
	if commit.VerificationStatus != nil {
		verificationStatus = *commit.VerificationStatus
	}
	candidate := &model.ModelCandidate{
		ModelID: modelID, ProviderID: input.ProviderID, ProviderModelName: providerModelName,
		InputPrice: priceOrDefault(input.InputPrice), OutputPrice: priceOrDefault(input.OutputPrice),
		CacheWritePrice: input.CacheWritePrice, CacheReadPrice: input.CacheReadPrice, MaxOutput: input.MaxOutput,
		BillingMode: billingMode, ImagePricingTiers: tiersJSON, VideoPricingTiers: videoTiersJSON, AudioUnitPrice: audioPrice,
		PricesDeclared: pricesDeclaredForBilling(billingMode, input.InputPrice != nil, input.OutputPrice != nil, audioPrice, videoTiersJSON != ""),
		// This row never owes the queue anything: the probe either ran just
		// now (its verdict rides on the insert) or was deliberately not
		// spent — the store-without-probe branch below. Either way the row
		// starts settled, which is what keeps restart recovery from
		// collecting it.
		ProbeOwed:               false,
		ManagementStatus:        managementStatus,
		VerificationStatus:      verificationStatus,
		SupportsStreaming:       commit.SupportsStreaming,
		SupportsFunctionCalling: commit.SupportsFunctionCalling,
		LastTestResult:          commit.LastTestResult,
		CreatedAt:               now, UpdatedAt: now, PriceUpdatedAt: now,
	}
	// The test timestamp and duration are only written when a probe actually
	// ran. Stamping them unconditionally would leave a row that simultaneously
	// reports "never tested" and "tested just now, in 0 ms", which any later
	// staleness check or report reading last_tested_at would take at face value.
	if report.Basic.Ran {
		candidate.LastTestDurationMs = &commit.DurationMs
		candidate.LastTestedAt = &now
		candidate.LastTestError = commit.LastTestError
		// A probe genuinely ran, so the row starts with a run token — the
		// baseline the next probe's compare-and-set reads.
		candidate.LastProbeRunID = newProbeRunID()
	}
	if err := s.insertCandidateWithSortOrder(candidate); err != nil {
		return nil, err
	}
	reloaded, err := repository.FindModelCandidateByID(s.db, candidate.ID)
	if err != nil {
		return nil, err
	}
	return s.toCandidateView(*reloaded)
}

// candidateSortOrderInsertAttempts bounds the retry below. A collision needs
// another concurrent insert on the same model to have won the race, so a couple
// of retries covers realistic contention while still terminating.
const candidateSortOrderInsertAttempts = 3

// insertCandidateWithSortOrder appends the candidate at the end of the model's
// route chain, retrying if a concurrent insert claimed the same position.
//
// The retry matters more here than it looks: probing happens before this runs
// and can take tens of seconds, so two admins adding candidates to one model
// read the same "next" value with a very wide window between the read and the
// insert. Without the retry the loser hit UNIQUE(model_id, sort_order) and —
// because IsUniqueViolation is a blanket match — was told its provider was
// already used by this model, which is both untrue and not something they could
// act on. The two constraints on the table are told apart so that message is
// only produced for a genuine duplicate provider.
func (s *ModelService) insertCandidateWithSortOrder(candidate *model.ModelCandidate) error {
	var lastErr error
	for attempt := 0; attempt < candidateSortOrderInsertAttempts; attempt++ {
		sortOrder, err := repository.NextCandidateSortOrder(s.db, candidate.ModelID)
		if err != nil {
			return err
		}
		candidate.SortOrder = sortOrder
		err = repository.CreateModelCandidate(s.db, candidate)
		if err == nil {
			return nil
		}
		if repository.IsSortOrderUniqueViolation(err) {
			// Someone else took this position; re-read and append after them.
			lastErr = err
			continue
		}
		if repository.IsUniqueViolation(err) {
			return errcode.ErrModelCandidateProviderTaken
		}
		return err
	}
	return lastErr
}

// videoTokenUpstreamSentence is the save-time refusal reason for a
// per-million-tokens video declaration on an upstream outside the one
// vendor family whose task query reports token usage: any other base
// would sell a mode it can never settle.
const videoTokenUpstreamSentence = "per-million-tokens video billing needs an upstream that reports token usage (Volcengine Ark)"

// videoTokenUpstreamError wraps that reason in the billing sentinel the
// admin API maps to its 400 / 12109 envelope.
func videoTokenUpstreamError() error {
	return fmt.Errorf("%w: %s", errcode.ErrModelBillingInvalid, videoTokenUpstreamSentence)
}

// billingDeclarationUpstream resolves the provider fact a billing
// declaration is judged against: the upstream base URL, which only the
// per-million-tokens video mode reads — it must point at the one vendor
// whose task query reports token usage, or the mode could never settle.
// Every other mode ignores it, so the lookup is skipped rather than
// spent. A missing provider row is judged the same as a non-matching
// one — no provider row means no token-reporting upstream. Any other
// lookup failure is a database problem, not a declaration problem, and
// travels as itself rather than disguised as a billing refusal.
func (s *ModelService) billingDeclarationUpstream(providerID uint, mode string) (string, error) {
	if mode != model.BillingModeVideoToken {
		return "", nil
	}
	p, err := repository.FindProviderByID(s.db, providerID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", videoTokenUpstreamError()
		}
		return "", err
	}
	return p.BaseURL, nil
}

// resolveBillingDeclaration validates a candidate's billing declaration
// and returns its stored form. An empty mode is the token default; image
// mode must carry a table that prices (validated, then serialized), because
// an image-mode candidate without a table prices nothing and the write path
// is where that mistake should stop — and both video modes carry the same
// rule for their shared tier table, the per-second and per-million-tokens
// readers around one shape. The per-million-tokens mode additionally
// demands an upstream that reports token usage, judged by upstreamBaseURL
// (see billingDeclarationUpstream): its money can only be observed there.
// Audio mode prices off one column, so its only check is the sign: nil is
// a legal unpriced declaration, a negative is a typo that would bill
// backwards.
func resolveBillingDeclaration(mode string, tiers *model.ImagePricingTiers, videoTiers *model.VideoPricingTiers, audioPrice *float64, upstreamBaseURL string) (string, string, string, *float64, error) {
	if mode == "" {
		mode = model.BillingModeToken
	}
	if !slices.Contains(model.ValidBillingModes, mode) {
		return "", "", "", nil, fmt.Errorf("%w: unknown billing mode %q", errcode.ErrModelBillingInvalid, mode)
	}
	tiersJSON := ""
	videoTiersJSON := ""
	switch mode {
	case model.BillingModeImage:
		if tiers == nil {
			return "", "", "", nil, fmt.Errorf("%w: image billing mode needs a pricing table", errcode.ErrModelBillingInvalid)
		}
		out, err := model.MarshalImagePricingTiers(tiers)
		if err != nil {
			return "", "", "", nil, fmt.Errorf("%w: %v", errcode.ErrModelBillingInvalid, err)
		}
		tiersJSON = out
	case model.BillingModeVideo, model.BillingModeVideoToken:
		if mode == model.BillingModeVideoToken && !videos.IsArkBase(upstreamBaseURL) {
			return "", "", "", nil, videoTokenUpstreamError()
		}
		if videoTiers == nil {
			return "", "", "", nil, fmt.Errorf("%w: video billing mode needs a pricing table", errcode.ErrModelBillingInvalid)
		}
		out, err := model.MarshalVideoPricingTiers(videoTiers)
		if err != nil {
			return "", "", "", nil, fmt.Errorf("%w: %v", errcode.ErrModelBillingInvalid, err)
		}
		videoTiersJSON = out
	case model.BillingModeAudio:
		if audioPrice != nil && *audioPrice < 0 {
			return "", "", "", nil, fmt.Errorf("%w: audio unit price must not be negative", errcode.ErrModelBillingInvalid)
		}
	}
	return mode, tiersJSON, videoTiersJSON, audioPrice, nil
}

func (s *ModelService) CreateModelCandidate(ctx context.Context, modelID uint, input CreateCandidateInput, now time.Time) (*CandidateView, error) {
	m, err := repository.FindModelByID(s.db, modelID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrModelNotFound
		}
		return nil, err
	}
	// providerModelName is optional — a blank value means "use the model's
	// own external name upstream unchanged".
	providerModelName := input.ProviderModelName
	if providerModelName == "" {
		providerModelName = m.Name
	}
	upstreamBaseURL, err := s.billingDeclarationUpstream(input.ProviderID, input.BillingMode)
	if err != nil {
		return nil, err
	}
	billingMode, tiersJSON, videoTiersJSON, audioPrice, err := resolveBillingDeclaration(input.BillingMode, input.ImagePricingTiers, input.VideoPricingTiers, input.AudioUnitPrice, upstreamBaseURL)
	if err != nil {
		return nil, err
	}
	// The row inserts disabled, but the save's requested target is what the
	// consistency rules judge it by: an enable request whose row would violate
	// the pair's invariants is refused outright rather than stored and left
	// for the probe to (possibly) enable into a contradiction.
	if err := s.validateCandidateSaveConsistency(modelID, 0, candidateDeclaration{
		providerID:     input.ProviderID,
		enabled:        input.ManagementStatus == model.ModelCandidateStatusEnabled,
		billingMode:    billingMode,
		imageTiersJSON: tiersJSON,
		videoTiersJSON: videoTiersJSON,
		maxOutput:      input.MaxOutput,
	}); err != nil {
		return nil, err
	}
	candidate := &model.ModelCandidate{
		ModelID: modelID, ProviderID: input.ProviderID, ProviderModelName: providerModelName,
		InputPrice: priceOrDefault(input.InputPrice), OutputPrice: priceOrDefault(input.OutputPrice),
		CacheWritePrice: input.CacheWritePrice, CacheReadPrice: input.CacheReadPrice, MaxOutput: input.MaxOutput,
		BillingMode: billingMode, ImagePricingTiers: tiersJSON, VideoPricingTiers: videoTiersJSON, AudioUnitPrice: audioPrice,
		PricesDeclared: pricesDeclaredForBilling(billingMode, input.InputPrice != nil, input.OutputPrice != nil, audioPrice, videoTiersJSON != ""),
		// Storing without touching the upstream is this path's documented
		// meaning: the row is untested, unstamped and owed nothing — no
		// probe debt, so restart recovery never spends an uninvited upstream
		// call on it. An enable-requesting save probes inline below instead.
		ProbeOwed:          false,
		ManagementStatus:   model.ModelCandidateStatusDisabled,
		VerificationStatus: model.ModelVerificationStatusUntested,
		CreatedAt:          now, UpdatedAt: now, PriceUpdatedAt: now,
	}
	if err := s.insertCandidateWithSortOrder(candidate); err != nil {
		return nil, err
	}

	// Probing happens only when enablement was asked for. Saving as disabled is
	// the deliberate "store this without touching the upstream" path: the mapping
	// cannot route while disabled, so there is nothing to verify yet, and it is
	// also the admin UI's escape hatch after a probe run has already failed —
	// re-probing there would spend three more upstream requests to re-learn what
	// the operator was just shown.
	//
	// That makes this path store a deliberately barer row than
	// TestAndCreateCandidate's disabled branch: Untested with no verdicts, rather
	// than the verdicts a probe produced. The asymmetry is the accepted cost of
	// not re-probing, and closing it would mean either burning those requests or
	// letting the client supply its own verification_status — which would let it
	// create a row that reads as verified and then enable it through the status
	// endpoint, since that endpoint checks only the flag.
	//
	// Best-effort: the row is already committed, so a probe that cannot run or
	// cannot be persisted leaves it at Disabled/Untested rather than failing a
	// create that otherwise succeeded. The view returned below is re-read from the
	// database, so the caller always sees the state that was actually stored.
	if input.ManagementStatus == model.ModelCandidateStatusEnabled {
		// The row was inserted moments ago and has never been probed, so the
		// commit expects no probe-run token yet.
		_, _, _, _ = s.probeAndCommitExistingCandidate(ctx, candidate.ID, input.ProviderID, providerModelName,
			model.ModelCandidateStatusDisabled, "", newProbeRunID(), true, false, candidate.UpdatedAt, now)
	}

	reloaded, err := repository.FindModelCandidateByID(s.db, candidate.ID)
	if err != nil {
		return nil, err
	}
	return s.toCandidateView(*reloaded)
}

// probePersistBackoff spaces out retries of the reads and writes that
// surround a probe. A probe is seconds of paid upstream round trips; losing
// its verdict to a transient database failure would strand the row untested —
// the progress pollers would wait on it forever — or leave a passed mapping
// disabled, and the background queue has no operator watching to click retry.
// The first retry is immediate (a dropped connection), the later ones wait
// out a brief outage; a database that stays down past the last attempt still
// surfaces as the error it is, and the row remains recoverable through a
// manual retest or a re-import.
var probePersistBackoff = []time.Duration{0, 500 * time.Millisecond, 2 * time.Second}

func retryProbePersist[T any](ctx context.Context, op func() (T, error)) (T, error) {
	var out T
	var err error
	for attempt := 0; ; attempt++ {
		out, err = op()
		if err == nil || attempt >= len(probePersistBackoff) {
			return out, err
		}
		if delay := probePersistBackoff[attempt]; delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				// A shutting-down worker must not sleep out the schedule.
				return out, err
			}
		}
	}
}

// newProbeRunID mints the unique token one probe run commits alongside its
// verdict. Random rather than sequential so concurrent runs on separate
// instances can never mint the same value.
func newProbeRunID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		// The system CSPRNG failing is not a condition to limp through with a
		// predictable token that could collide.
		panic(err)
	}
	return hex.EncodeToString(buf)
}

// requeueRunIDPrefix namespaces the tokens a re-import requeue writes: a
// requeue starts a new probe GENERATION, and a superseded run that lost its
// CAS must be able to tell "a requeue owns the row now" (give up — the fresh
// generation will probe) apart from "an admin status write advanced the
// token" (re-land the verdict — it still describes the mapping). armed_at
// cannot carry that distinction: a same-name edit re-aligns it without
// starting a generation. Tokens are opaque and only ever compared for
// equality, so the prefix costs nothing.
const requeueRunIDPrefix = "rq-"

func newRequeueRunID() string {
	return requeueRunIDPrefix + newProbeRunID()
}

func isRequeueRunID(id string) bool {
	return strings.HasPrefix(id, requeueRunIDPrefix)
}

// commitProbeResultsDurably persists one probe run's outcome under its unique
// run id, retrying transient failures with backoff — and recognizing the
// run's OWN already-applied write: the database can apply an update and lose
// the connection before acknowledging it, in which case the retry's
// compare-and-set misses its own effect. Without the readback the run would
// misreport itself as superseded, and its management transition as skipped.
// applied=false with a nil error means a competitor genuinely owns the row.
func (s *ModelService) commitProbeResultsDurably(
	ctx context.Context, candidateID uint, probedModelName, expectedRunID, runID string,
	commit repository.CandidateProbeCommit, now time.Time,
) (bool, error) {
	var lastErr error
	for attempt := 0; ; attempt++ {
		applied, err := repository.CommitModelCandidateProbeResults(s.db, candidateID, probedModelName, expectedRunID, runID, commit, now)
		if err == nil {
			if applied {
				return true, nil
			}
			// Guard miss: either a competitor moved the row, or an EARLIER
			// attempt of this very run applied before its acknowledgment was
			// lost. The run id is unique, so a readback settles which — and the
			// readback itself retries and surfaces its failure, because the
			// same flaky connection that lost the acknowledgment can fail this
			// read too, and swallowing it would misreport a stored outcome as
			// superseded.
			//
			// Ownership is (token, target), not the token alone: a retarget
			// keeps last_probe_run_id while clearing the verdict, so a row
			// whose name moved no longer holds this run's outcome even when
			// the token still reads as ours.
			c, rerr := retryProbePersist(ctx, func() (*model.ModelCandidate, error) {
				return repository.FindModelCandidateByID(s.db, candidateID)
			})
			if rerr != nil {
				return false, rerr
			}
			return c.LastProbeRunID == runID && c.ProviderModelName == probedModelName, nil
		}
		lastErr = err
		if attempt >= len(probePersistBackoff) {
			return false, lastErr
		}
		if delay := probePersistBackoff[attempt]; delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				// A shutting-down worker must not sleep out the schedule.
				return false, lastErr
			}
		}
	}
}

// verdictRecommitAttempts bounds recommitDiscardedVerdict's read-then-commit
// loop, same shape as the queue's abandonment stamp: each extra pass is only
// needed when yet another writer advanced the token inside the read→commit
// window.
const verdictRecommitAttempts = 3

// recommitDiscardedVerdict re-lands a probe verdict whose commit lost its
// token CAS to a write that was NOT a probe — an explicit disable advances the
// token without producing any evidence about the mapping, and discarding a
// verdict over it would leave the row's previous verification standing (a
// stale Passed the status toggle would trust to re-enable a mapping just
// proven broken). The verdict still describes the row's current target, so it
// commits under the current token — with this run's enable dropped, because
// whoever advanced the token owns the management decision.
//
// It gives up, reporting false, when the verdict no longer describes the row:
// the mapping was retargeted (name moved), another probe's verdict landed in
// the meantime (the attempt stamp moved — probe commits always restamp it,
// admin status writes never touch it), or the row was re-armed by a requeue
// (the armed columns moved — that requeue advanced the token precisely to
// supersede THIS run, and re-landing the old verdict would bump the row clock
// and break the alignment the requeue just established). baseline is the row
// as this run read it before probing.
func (s *ModelService) recommitDiscardedVerdict(
	ctx context.Context, candidateID uint, probedModelName string, baseline *model.ModelCandidate,
	runID string, commit repository.CandidateProbeCommit, now time.Time,
) (bool, error) {
	commit.EnableOnPass = false
	// The armed COMMIT MODE (not the enable itself) stays on for a row that
	// was armed at this run's read AND whose promise the video rule still
	// honors: the token that discarded the first commit was advanced by a
	// write that also bumped the row clock, so the enable leg's alignment
	// check cannot fire — what the mode contributes here is the armed
	// settlement rules, so a promise the row still carries is consumed or
	// revoked by its misalignment instead of surviving as a dead flag a later
	// same-name edit could re-align and resurrect. A promise the rule refuses
	// is revoked here and its mode stays off, so the re-landed verdict settles
	// the row without an enable.
	allowed, err := s.gateArmedEnable(*baseline, now)
	if err != nil {
		return false, err
	}
	commit.EnableOnPassWhenArmed = baseline.AutoEnableOnPass && allowed
	// Forced here rather than trusted from the caller: a re-landed decisive
	// failure needs its demote in the SAME statement exactly like a first
	// landing — a caller that rebuilt the commit from the report would
	// otherwise drop it, and a concurrent enable granted off the row's stale
	// Passed would survive next to the fresh Failed verdict.
	commit.DisableOnFail = true
	for attempt := 0; attempt < verdictRecommitAttempts; attempt++ {
		fresh, err := retryProbePersist(ctx, func() (*model.ModelCandidate, error) {
			return repository.FindModelCandidateByID(s.db, candidateID)
		})
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// Deleted while probing — the verdict has nothing to land on.
				return false, nil
			}
			return false, err
		}
		if fresh.ProviderModelName != probedModelName {
			return false, nil
		}
		if !timePtrEqual(fresh.LastTestedAt, baseline.LastTestedAt) {
			return false, nil
		}
		// The requeue token namespace identifies a new probe generation: a row
		// whose current token came from a requeue is owned by that fresh
		// generation, and this superseded run's verdict must not sneak back
		// in. Any OTHER token advance is an admin status write — a disable, a
		// revoked promise — which says nothing about the mapping itself, so
		// the verdict re-lands. (armed_at cannot carry this distinction: a
		// same-name edit re-aligns it without starting a generation, and an
		// explicit disable clears the flag without touching it.)
		if isRequeueRunID(fresh.LastProbeRunID) {
			return false, nil
		}
		commit.ExpectedRowUpdatedAt = fresh.UpdatedAt
		applied, err := s.commitProbeResultsDurably(ctx, candidateID, probedModelName, fresh.LastProbeRunID, runID, commit, now)
		if err != nil || applied {
			return applied, err
		}
		// Guard miss again: yet another write advanced the token inside this
		// attempt's read→commit window — loop to re-read the fresh state.
	}
	return false, nil
}

func timePtrEqual(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// probeAndCommitExistingCandidate probes an already-stored candidate and
// commits the verdicts, enabling it in the same write when the basic probe
// passes and enableIfPassed is set.
//
// expectedProbeRunID is the row's last_probe_run_id as the caller read it
// before probing ("" for a never-probed row); the commit lands only while that
// token still holds, so an overlapping probe of the same row — background
// queue vs a manual retest, on any instance — cannot overwrite the fresher
// verdict with its stale one. probeRunID is THIS run's freshly minted token,
// supplied by the caller so it can later re-check ownership (a reload that no
// longer shows this token means a competitor has taken the row since).
//
// ran reports whether a verdict was actually obtained. It is false when the probe
// could not be started at all — an unresolvable provider or key, a saturated test
// semaphore, a cancelled request — and callers must not read that as a failing
// mapping: demoting a live candidate because of a local concurrency limit would
// take it out of service for a reason that has nothing to do with the upstream.
//
// enableIfPassed and enableWhenArmed are the enable legs the caller decided
// BEFORE the probe; the video billing rule re-judges them once the verdict is
// in (rejudgeEnableAfterProbe), so a row that stopped billing video while the
// probe ran lands its verdict without the enable.
//
// Probing runs outside any transaction so a slow upstream never holds one open.
func (s *ModelService) probeAndCommitExistingCandidate(
	ctx context.Context, candidateID, providerID uint, providerModelName string,
	expectedManagementStatus int, expectedProbeRunID, probeRunID string, enableIfPassed, enableWhenArmed bool,
	expectedRowUpdatedAt time.Time, now time.Time,
) (report CandidateTestReport, applied, ran bool, err error) {
	report, err = s.probeCandidateMapping(ctx, s.candidateModelID(candidateID), candidateID, providerID, providerModelName)
	if err != nil {
		return report, false, false, err
	}
	// A context that died while the probe was upstream invalidates the whole
	// run before it is committed: the production client reports a request
	// killed mid-flight as an inconclusive RESULT (unreachable, nil error),
	// so without this check a server shutdown would stamp rows with attempt
	// timestamps and a "context canceled" diagnostic that no upstream ever
	// produced — exactly where restart recovery expects untouched rows.
	// ran=false: no verdict was obtained, and the caller must not treat this
	// as a failing mapping.
	if ctx.Err() != nil {
		return report, false, false, ctx.Err()
	}
	// Surfaced rather than swallowed: if the verdict does not reach the
	// database, silently continuing would tell the caller the save succeeded
	// while the stored state contradicts what the operator was shown. The
	// enable rides in the same statement as the verdict, so no observer can
	// catch a "passed but not yet enabled" row in between. applied=false with
	// a nil error means a competitor's probe owns the row now — this run's
	// report describes an outcome the row does not hold, and callers showing
	// the report to a user must say so instead of presenting it as current.
	commit := toProbeCommit(report)
	// The enable legs were gated before the probe went upstream; they are
	// judged once more against the row and its model as they stand now,
	// because the declaration may have moved to video-only while the probe
	// ran. ran stays true on a failure here: the verdict was obtained, it just
	// could not be persisted.
	enableIfPassed, enableWhenArmed, err = s.rejudgeEnableAfterProbe(ctx, candidateID, enableIfPassed, enableWhenArmed, now)
	if err != nil {
		return report, false, true, err
	}
	commit.EnableOnPass = enableIfPassed
	commit.EnableOnPassWhenArmed = enableWhenArmed
	commit.ExpectedManagementStatus = expectedManagementStatus
	commit.ExpectedRowUpdatedAt = expectedRowUpdatedAt
	// A decisive failure demotes in the SAME statement as the verdict (the
	// repository applies this only when the verdict is decisively not a
	// pass): splitting the demote into a follow-up write would let a
	// competing pass land between the two and be knocked off by the stale
	// failure's demote — and a crash between them would leave Failed+Enabled.
	commit.DisableOnFail = true
	applied, err = s.commitProbeResultsDurably(ctx, candidateID, providerModelName, expectedProbeRunID, probeRunID, commit, now)
	if err != nil {
		return report, false, true, err
	}
	return report, applied, true, nil
}

func (s *ModelService) toCandidateView(c model.ModelCandidate) (*CandidateView, error) {
	// The single-candidate view must agree with the list views about the same
	// row, and the blocked-reason list needs the model's output declaration
	// (the video billing reason keys off a video-only model) — so the model is
	// fetched here, exactly the row the caller's model view would pass.
	m, err := repository.FindModelByID(s.db, c.ModelID)
	if err != nil {
		return nil, err
	}
	provider, err := repository.FindProviderByID(s.db, c.ProviderID)
	if err != nil {
		return nil, err
	}
	keys, err := repository.ListProviderKeysByProvider(s.db, c.ProviderID)
	if err != nil {
		return nil, err
	}
	hasAvailableKey := ProviderHasAvailableKey(keys, provider.DestinationVersion)
	blockedBy := CandidateBlockedBy(*m, c, provider.ManagementStatus == model.ProviderStatusEnabled, hasAvailableKey)
	view := buildCandidateView(c, provider.Name, blockedBy)
	return &view, nil
}

type UpdateCandidateInput struct {
	// The scalar editables are pointers so a partial PATCH can leave any of
	// them alone: an absent field keeps what is stored, a present one
	// replaces it. With plain values, any caller PATCHing only prices would
	// send zero values for the rest — silently renaming the upstream target
	// to the model's public name (an empty string means "mirror it") and
	// zeroing prices on a name-only edit. The form posts the whole record
	// either way, so full-record callers are unaffected.
	ProviderModelName *string
	InputPrice        *float64
	OutputPrice       *float64
	MaxOutput         *int
	// Cache prices are deliberately NOT part of that convention: they keep
	// full-record semantics, where an absent field clears the price (the
	// form's clear operation relies on exactly that), matching how the
	// repository writes them unconditionally.
	CacheWritePrice *float64
	CacheReadPrice  *float64
	// ManagementStatus is the requested target status, or nil to leave the
	// current one untouched. It is a pointer because an absent field and a
	// request to disable must not be the same value: with a plain int, any
	// caller editing only prices would send the zero value and silently pull the
	// candidate out of routing.
	//
	// Asking to enable a candidate that is currently disabled triggers a
	// re-probe, because enabling asserts the mapping works right now.
	ManagementStatus *int
	// BillingMode is the billing declaration, nil to leave it untouched.
	// ImagePricingTiers is the per-image table; set-ness follows the
	// pointer, so an update can clear the table by submitting an empty one
	// alongside image mode only at its own risk of pricing nothing.
	// VideoPricingTiers follows the same convention for video mode, and
	// AudioUnitPrice the same for audio mode.
	BillingMode       *string
	ImagePricingTiers *model.ImagePricingTiers
	VideoPricingTiers *model.VideoPricingTiers
	AudioUnitPrice    *float64
}

// UpdateCandidateResult carries the updated candidate plus the probe run, if
// one was needed. Report is nil when nothing about the change could have
// invalidated the stored verdicts. ReportApplied says whether that probe's
// verdict is the one the row now holds: false means a concurrent probe won the
// commit race, the report describes an outcome the row does not carry, and a
// client presenting it as the saved state would contradict the list.
type UpdateCandidateResult struct {
	Candidate     *CandidateView       `json:"candidate"`
	Report        *CandidateTestReport `json:"report"`
	ReportApplied bool                 `json:"report_applied"`
}

// sameOptionalPrice compares two nullable prices, where nil ("this model has no
// such price") is a distinct value from any number including zero.
func sameOptionalPrice(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// UpdateModelCandidate saves the edited fields and re-probes only when the
// change could have invalidated what was previously verified.
//
// A re-probe is warranted when the upstream target changed, or when the caller
// is asking to enable a mapping that is not currently enabled — the latter
// because otherwise a mapping whose earlier probe failed could never be
// recovered from this screen. Price and max-output edits say nothing about
// whether the mapping works, so they save without touching the upstream.
//
// The field update is committed regardless of how the probe turns out. The edit
// is an explicit instruction about data the probe has no bearing on, so a
// transient upstream failure must not be able to discard it; a failing probe
// only costs the candidate its enabled state.
func (s *ModelService) UpdateModelCandidate(ctx context.Context, id uint, input UpdateCandidateInput, now time.Time) (*UpdateCandidateResult, error) {
	candidate, err := repository.FindModelCandidateByID(s.db, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrModelCandidateNotFound
		}
		return nil, err
	}
	// Absent scalars keep what is stored; a present empty provider model
	// name is the explicit "use the model's own external name upstream
	// unchanged" instruction, resolved as before.
	providerModelName := candidate.ProviderModelName
	if input.ProviderModelName != nil {
		providerModelName = *input.ProviderModelName
		if providerModelName == "" {
			m, err := repository.FindModelByID(s.db, candidate.ModelID)
			if err != nil {
				return nil, err
			}
			providerModelName = m.Name
		}
	}
	// Changing the routing target (provider_model_name) invalidates the prior
	// mapping test, so the candidate must be re-verified before it can route
	// or be enabled again (repository resets verification + capability flags).
	targetChanged := providerModelName != candidate.ProviderModelName
	// Resolve the absent scalars to their stored values first: the change
	// detection below must compare like for like, and the repository write
	// needs concrete numbers regardless of what the caller omitted.
	inputPrice := candidate.InputPrice
	if input.InputPrice != nil {
		inputPrice = *input.InputPrice
	}
	outputPrice := candidate.OutputPrice
	if input.OutputPrice != nil {
		outputPrice = *input.OutputPrice
	}
	maxOutput := candidate.MaxOutput
	if input.MaxOutput != nil {
		maxOutput = *input.MaxOutput
	}
	// The form always posts the whole record, so "a price arrived" is not the
	// same as "a price changed". Only a real change may advance the price clock
	// the auto-suggest look-up ranks candidates by.
	//
	// Retargeting counts as one even when every number stays put: the row now
	// states that rate for a DIFFERENT upstream model, which is a fresh claim
	// about a pair it had never priced. Leaving the clock behind would let some
	// other candidate's older rate for that pair keep winning the look-up.
	priceChanged := targetChanged ||
		inputPrice != candidate.InputPrice ||
		outputPrice != candidate.OutputPrice ||
		!sameOptionalPrice(input.CacheWritePrice, candidate.CacheWritePrice) ||
		!sameOptionalPrice(input.CacheReadPrice, candidate.CacheReadPrice)
	wasEnabled := candidate.ManagementStatus == model.ModelCandidateStatusEnabled
	targetEnabled := wasEnabled
	if input.ManagementStatus != nil {
		targetEnabled = *input.ManagementStatus == model.ModelCandidateStatusEnabled
	}
	// The billing declaration, resolved against what is stored when the edit
	// leaves part of it alone: a PATCH that switches only the mode keeps the
	// table, and one that replaces only the table keeps the mode. A change to
	// any half is a price change for the clock below — the auto-suggest
	// ranking is about "who last made a pricing claim", and a tier table is
	// one.
	billingMode := candidate.BillingMode
	imageTiersJSON := candidate.ImagePricingTiers
	videoTiersJSON := candidate.VideoPricingTiers
	audioPrice := candidate.AudioUnitPrice
	if input.BillingMode != nil || input.ImagePricingTiers != nil || input.VideoPricingTiers != nil || input.AudioUnitPrice != nil {
		mode := candidate.BillingMode
		if input.BillingMode != nil {
			mode = *input.BillingMode
		}
		// Switching between the two video modes must carry the table in the
		// same edit: the stored numbers share their field names across the
		// modes but not their unit — per-second and per-million-tokens — so
		// inheriting the old table across the switch would read a 0.6/second
		// rate as 0.6 per million tokens. Every other mode switch keeps the
		// documented inherit-or-replace behavior.
		oldMode := model.NormalizeBillingMode(candidate.BillingMode)
		newMode := model.NormalizeBillingMode(mode)
		switchesVideoUnit := (oldMode == model.BillingModeVideo && newMode == model.BillingModeVideoToken) ||
			(oldMode == model.BillingModeVideoToken && newMode == model.BillingModeVideo)
		if switchesVideoUnit && input.VideoPricingTiers == nil {
			return nil, fmt.Errorf("%w: switching between per-second and per-million-tokens video billing requires a new price table", errcode.ErrModelBillingInvalid)
		}
		tiers := model.ParseImagePricingTiers(candidate.ImagePricingTiers)
		if input.ImagePricingTiers != nil {
			tiers = input.ImagePricingTiers
		}
		videoTiers := model.ParseVideoPricingTiers(candidate.VideoPricingTiers)
		if input.VideoPricingTiers != nil {
			videoTiers = input.VideoPricingTiers
		}
		if input.AudioUnitPrice != nil {
			audioPrice = input.AudioUnitPrice
		}
		upstreamBaseURL, err := s.billingDeclarationUpstream(candidate.ProviderID, mode)
		if err != nil {
			return nil, err
		}
		resolvedMode, resolvedTiers, resolvedVideoTiers, resolvedAudioPrice, err := resolveBillingDeclaration(mode, tiers, videoTiers, audioPrice, upstreamBaseURL)
		if err != nil {
			return nil, err
		}
		priceChanged = priceChanged || resolvedMode != candidate.BillingMode || resolvedTiers != candidate.ImagePricingTiers || resolvedVideoTiers != candidate.VideoPricingTiers || !sameOptionalPrice(resolvedAudioPrice, candidate.AudioUnitPrice)
		billingMode, imageTiersJSON, videoTiersJSON, audioPrice = resolvedMode, resolvedTiers, resolvedVideoTiers, resolvedAudioPrice
	}

	// The declaration fact re-derives only when the edit touches a pricing
	// declaration, and then by SUBMISSION-SIDE judgment: a submitted slot is
	// judged by its submission (a submitted 0 is a free-price claim and
	// counts as filled), while an unsubmitted slot inherits the row's
	// current verdict — a declared row's slots count as filled, because
	// stored zeros alone cannot tell an explicit free from an unpriced row.
	// The inheritance holds only WITHIN one billing mode: the stored verdict
	// was read from the slots the row's existing mode prices with, so a
	// switch to another mode starts the derivation over and an unsubmitted
	// slot counts as unfilled. Letting it cross the switch would hand a
	// declared token row's fact to an audio row with no character price —
	// and the next import's requeue would then re-arm a row whose pricing
	// cannot support the enable. A save that touches no pricing at all never
	// re-derives, so an unrelated edit can neither flip the fact nor launder
	// it.
	pricesDeclared := candidate.PricesDeclared
	if input.InputPrice != nil || input.OutputPrice != nil || input.CacheWritePrice != nil ||
		input.CacheReadPrice != nil || input.AudioUnitPrice != nil || input.BillingMode != nil ||
		input.ImagePricingTiers != nil || input.VideoPricingTiers != nil {
		declaredSameMode := candidate.PricesDeclared &&
			model.NormalizeBillingMode(billingMode) == model.NormalizeBillingMode(candidate.BillingMode)
		switch model.NormalizeBillingMode(billingMode) {
		case model.BillingModeImage, model.BillingModeVideo, model.BillingModeVideoToken:
			// A resolved tier mode always carries a pricing table —
			// resolveBillingDeclaration refuses the mode without one — so
			// the table's presence is the whole verdict and there is
			// nothing to inherit.
			pricesDeclared = true
		case model.BillingModeAudio:
			pricesDeclared = input.AudioUnitPrice != nil || declaredSameMode
		default:
			pricesDeclared = (input.InputPrice != nil || declaredSameMode) &&
				(input.OutputPrice != nil || declaredSameMode)
		}
	}

	// The consistency rules span both sides of the model/candidate pair, so a
	// candidate save re-reads the model and the siblings and re-asserts them
	// against THIS candidate's effective post-save state — before anything is
	// written and before a probe is spent on a save that would be refused
	// regardless of the probe's outcome.
	if err := s.validateCandidateSaveConsistency(candidate.ModelID, id, candidateDeclaration{
		providerID:     candidate.ProviderID,
		enabled:        targetEnabled,
		billingMode:    billingMode,
		imageTiersJSON: imageTiersJSON,
		videoTiersJSON: videoTiersJSON,
		maxOutput:      maxOutput,
	}); err != nil {
		return nil, err
	}

	// One transaction for the status instruction and the field update, so a
	// failure on either write rolls back both — the caller's error response
	// then describes the whole edit, not a half-applied one where the disable
	// stuck but the fields did not.
	//
	// Within it, an explicit "disabled" lands BEFORE the field update on
	// purpose: the field update re-aligns an armed row's armed_at, and doing
	// that first would open a window in which a passing queue probe sees an
	// armed, aligned row and briefly enables it — moments before this
	// instruction disables it again. Clearing the flag and advancing the
	// token first makes any in-flight commit miss instead. It needs the same
	// write as the dedicated status toggle (token advance + armed revocation)
	// even when the stored status is already Disabled; the value-only
	// reconciliation at the end cannot cover that.
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if input.ManagementStatus != nil && !targetEnabled {
			if err := repository.SetModelCandidateManagementStatusAdvancingProbeToken(tx, id,
				model.ModelCandidateStatusDisabled, newProbeRunID(), now); err != nil {
				return err
			}
		}
		if err := repository.UpdateModelCandidate(tx, id, providerModelName, inputPrice, outputPrice,
			input.CacheWritePrice, input.CacheReadPrice, maxOutput, targetChanged, priceChanged, pricesDeclared, now); err != nil {
			return err
		}
		if billingMode != candidate.BillingMode || imageTiersJSON != candidate.ImagePricingTiers || videoTiersJSON != candidate.VideoPricingTiers || !sameOptionalPrice(audioPrice, candidate.AudioUnitPrice) {
			return repository.UpdateModelCandidateBilling(tx, id, billingMode, imageTiersJSON, videoTiersJSON, audioPrice, now)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// Probing only earns its cost when the outcome can change something: the
	// candidate is meant to end up enabled, and either its target moved or it is
	// not verified yet. Disabling never needs a probe (it only removes the mapping
	// from rotation), and a price edit on an already-verified, already-enabled
	// candidate says nothing about whether the mapping works.
	//
	// Re-probing an enabled-but-unverified candidate is what keeps this screen
	// from stranding one: verification can end up not-Passed while the row stays
	// enabled (a retest records a failure without touching enablement), and such a
	// row serves no traffic while the admin list shows it as on.
	wasVerified := candidate.VerificationStatus == model.ModelVerificationStatusPassed
	var report *CandidateTestReport
	reportApplied := false
	probeRunID := ""
	if targetEnabled && (targetChanged || !wasEnabled || !wasVerified) {
		// The run token is re-read AFTER the field update above, not taken from
		// the initial read: another probe can commit in between, advancing the
		// token, and probing with the stale one would see its guard miss even
		// though it tested the row's current target — stranding the mapping
		// untested and disabled. The commit additionally guards on the NEW
		// name, so a further concurrent retarget still discards this verdict.
		//
		// The enable's CAS baseline is the INITIAL read, not the fresh one: the
		// baseline exists to detect "someone changed the status since this edit
		// looked", and taking it from a read issued after a concurrent explicit
		// disable would make that check trivially true — the passing probe
		// would re-enable the mapping the API just acknowledged as off.
		fresh, err := repository.FindModelCandidateByID(s.db, id)
		if err != nil {
			return nil, err
		}
		// A token that moved between the edit's two reads means someone else
		// acted on the row in the meantime — an explicit disable (which may
		// change no stored value, so the status baseline cannot see it) or a
		// competing probe. Either way this edit's enable is forfeited: probing
		// with the fresh token lets the verdict land, but pairing that token
		// with the pre-move status baseline would satisfy both commit guards
		// at once and re-enable a row whose later disable was already
		// acknowledged. The row can still come out enabled through the row's
		// own state (a queue probe honoring the armed promise), just not
		// through this edit's request.
		// An armed row's probe commits in the ARMED mode here too, for the
		// same reason as the retest path: the armed mode fulfills the promise
		// under the alignment check and re-aligns it on failure, while the
		// explicit mode would bump the clock without realigning — the next
		// queue pass would then refuse the enable and revoke the promise.
		enableWhenArmed := fresh.AutoEnableOnPass
		// The armed mode is gated on the video billing rule like every other
		// armed-promise enable: on a refusal the promise is revoked and this
		// edit's probe carries the verdict without any enable — neither leg,
		// so a refusal cannot fall through into the explicit-enable mode.
		armRefused := false
		if enableWhenArmed {
			allowed, err := s.gateArmedEnable(*fresh, now)
			if err != nil {
				return nil, err
			}
			if !allowed {
				enableWhenArmed = false
				armRefused = true
			}
		}
		enableIfPassed := !enableWhenArmed && !armRefused && fresh.LastProbeRunID == candidate.LastProbeRunID
		probeRunID = newProbeRunID()
		r, applied, ran, err := s.probeAndCommitExistingCandidate(ctx, id, candidate.ProviderID, providerModelName,
			candidate.ManagementStatus, fresh.LastProbeRunID, probeRunID, enableIfPassed, enableWhenArmed, fresh.UpdatedAt, now)
		if err != nil && ran {
			// The probe produced a verdict but persisting it failed. Continuing
			// would report success over a row whose stored state no longer matches
			// what the operator is about to be shown. A probe that never started
			// (ran == false) is not an error worth failing the edit over — the
			// enablement reconciliation below handles the resulting state.
			return nil, err
		}
		if ran && !applied && err == nil {
			// Same recovery as the retest path: a guard miss caused by an admin
			// status write (not by a fresher probe) must not cost the verdict —
			// on a same-name enable-edit, discarding a decisive failure would
			// leave the row's previous Passed standing for the status toggle to
			// trust. The re-commit lands the verdict under the current token
			// without this edit's enable; it gives up when the mapping was
			// retargeted or another probe's verdict landed.
			applied, err = s.recommitDiscardedVerdict(ctx, id, providerModelName, fresh, probeRunID, toProbeCommit(r), now)
			if err != nil {
				return nil, err
			}
		}
		report = &r
		reportApplied = applied
	}

	reloaded, err := repository.FindModelCandidateByID(s.db, id)
	if err != nil {
		return nil, err
	}
	// Same post-reload ownership check as the retest path: a competitor can
	// commit right after this edit's probe and before this read, so a token
	// that is no longer this run's means the returned view carries someone
	// else's verdict — the report must not be presented as the saved state.
	// The target name is part of ownership: a concurrent retarget keeps the
	// token while replacing the mapping, and the report describes the OLD one.
	if reportApplied && (reloaded.LastProbeRunID != probeRunID || reloaded.ProviderModelName != providerModelName) {
		reportApplied = false
	}

	// The enabled-implies-verified backstop, settled from the row as it now
	// stands: a probe that never started after a rename already reset
	// verification would otherwise leave the row enabled and unverified —
	// silently serving nothing while the admin list shows it as on. The
	// demote is a CAS (only while the row STILL reads enabled-but-unverified)
	// so a competing probe landing a pass with its enable in between keeps
	// its result. Decisive failures no longer need this path — their demote
	// rides in the probe commit itself — and an explicit disable was written
	// (transactionally, token-advancing) before the field update; a row that
	// reads enabled here despite a disable request was re-enabled by a LATER
	// explicit action, which wins.
	if reloaded.ManagementStatus == model.ModelCandidateStatusEnabled &&
		reloaded.VerificationStatus != model.ModelVerificationStatusPassed {
		if _, err := repository.DemoteUnverifiedEnabledCandidate(s.db, id, providerModelName, reloaded.UpdatedAt, now); err != nil {
			return nil, err
		}
		// Re-read regardless of whether the demote applied: a CAS miss means a
		// competitor moved the row between the reload above and the demote,
		// and returning the stale reload would misdescribe the outcome. The
		// ownership check runs again on what the re-read shows.
		if reloaded, err = repository.FindModelCandidateByID(s.db, id); err != nil {
			return nil, err
		}
		if reportApplied && (reloaded.LastProbeRunID != probeRunID || reloaded.ProviderModelName != providerModelName) {
			reportApplied = false
		}
	}

	view, err := s.toCandidateView(*reloaded)
	if err != nil {
		return nil, err
	}
	return &UpdateCandidateResult{Candidate: view, Report: report, ReportApplied: reportApplied}, nil
}

// verifyCandidateEnableAllowed mirrors the provider-key enable check: enabling a
// candidate requires it to have passed its basic-text mapping test.
func verifyCandidateEnableAllowed(c *model.ModelCandidate) error {
	if c.VerificationStatus != model.ModelVerificationStatusPassed {
		return errcode.ErrModelCandidateNotVerified
	}
	return nil
}

func (s *ModelService) SetCandidateStatus(id uint, enabled bool, now time.Time) error {
	candidate, err := repository.FindModelCandidateByID(s.db, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errcode.ErrModelCandidateNotFound
		}
		return err
	}
	if !enabled {
		// The token advance is what makes this instruction visible to a probe
		// already in flight: disabling an imported (already disabled) row
		// changes no stored value, and without it the probe's in-statement
		// auto-enable would sail through and undo the admin moments later.
		return repository.SetModelCandidateManagementStatusAdvancingProbeToken(s.db, id, model.ModelCandidateStatusDisabled, newProbeRunID(), now)
	}
	if err := verifyCandidateEnableAllowed(candidate); err != nil {
		return err
	}
	// The video billing rule is the flip's other precondition, checked after
	// the verified gate so the refusals surface in the repair order the
	// blocked-reason list shows (probe first, billing second) — an unverified
	// row keeps answering with the verification error even when its billing
	// would also be refused. Only this candidate's declaration is judged: the
	// toggle is not a candidate save, so the sibling re-assertion does not
	// run here.
	m, err := repository.FindModelByID(s.db, candidate.ModelID)
	if err != nil {
		return err
	}
	if err := validateVideoEnableBilling(*m, *candidate); err != nil {
		return err
	}
	// CAS-guarded on the same verification_status just checked above — a
	// max-effort-review-style fix applied from day one instead of needing
	// its own round to discover (the same class of check-then-act race
	// exists for provider keys).
	applied, err := repository.SetModelCandidateManagementStatusIfVerified(s.db, id, model.ModelCandidateStatusEnabled, now)
	if err != nil {
		return err
	}
	if !applied {
		return errcode.ErrModelCandidateNotVerified
	}
	return nil
}

// RetestModelCandidate re-probes a stored candidate and commits the verdicts.
//
// It always runs the full set rather than a caller-chosen single probe: a
// capability flag left unknown by an inconclusive probe needs a way back to a
// definite answer, and offering one probe at a time only pushes the choice of
// which to run onto the operator.
//
// Enablement follows the verdict in one direction each way. A retest that lands
// the mapping's FIRST pass enables it — imported and failed mappings sit
// disabled only because no probe had proven them, and the one-click retest
// carries the import queue's promise that pass means routable. On a model
// that only serves video, both enable legs are gated on the billing rule: a
// first pass whose billing cannot price a delivered video records the pass
// but skips the enable, and a standing auto-enable promise is revoked
// outright before this run's commit — in both cases the row keeps whatever
// management state it had, because re-proving a mapping says nothing about
// its pricing. A mapping whose verification was ALREADY Passed is different:
// it can only be disabled by an admin's explicit choice, so a re-confirming
// retest leaves that choice alone. A decisive failure demotes an enabled
// mapping, because verification_status not being Passed already stops the
// gateway routing to it; leaving management_status enabled would only make
// the admin list claim it is serving traffic when it is not.
//
// applied reports whether THIS retest's verdict is the one that was recorded.
// It is false when a concurrent probe or edit won the commit race — the
// returned view then reflects the competitor's result, and a client that
// announced it as this retest's outcome could state the exact opposite of
// what this run observed.
func (s *ModelService) RetestModelCandidate(ctx context.Context, id uint, now time.Time) (*CandidateView, bool, error) {
	candidate, err := repository.FindModelCandidateByID(s.db, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, errcode.ErrModelCandidateNotFound
		}
		return nil, false, err
	}
	report, err := s.probeCandidateMapping(ctx, candidate.ModelID, candidate.ID, candidate.ProviderID, candidate.ProviderModelName)
	if err != nil {
		return nil, false, err
	}
	// Same cancellation guard as probeAndCommitExistingCandidate: a context
	// that died mid-probe (aborted request, shutdown) makes the "unreachable"
	// result a cancellation artifact, not something to persist.
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	// The verdict and its management transition commit as ONE write, under this
	// run's unique token: the first pass enables (unless the admin's toggle
	// moved mid-probe — the in-row CAS keeps their disable), a decisive failure
	// demotes an enabled row, and no observer can catch a half-applied state
	// in between.
	commit := toProbeCommit(report)
	// An armed row's retest commits in the ARMED mode, not the explicit one:
	// the armed mode is what keeps the promise usable across rounds — a pass
	// fulfills it under the alignment check, and a failure re-aligns armed_at
	// with the clock it just bumped. The explicit mode would bump the clock
	// without realigning, so the next queue pass would refuse the enable and
	// revoke the promise — stranding the mapping Passed+Disabled because
	// someone once clicked retest. The retest probes first and judges afterwards,
	// so both gates below read the model's declaration as it stands once the
	// verdict is in: a model turned video-only while the probe was upstream is
	// caught here.
	if candidate.AutoEnableOnPass {
		// The armed mode is also gated on the video billing rule: the promise
		// was made under the model's output declaration at import time, and a
		// model since changed to video-only must not be served by it.
		// gateArmedEnable revokes the promise in that case, so this run's
		// commit carries the verdict alone and the row keeps the management
		// state it had — the admin's repair is the price table followed by a
		// manual enable.
		allowed, err := s.gateArmedEnable(*candidate, now)
		if err != nil {
			return nil, false, err
		}
		if allowed {
			commit.EnableOnPassWhenArmed = true
		}
	} else {
		commit.EnableOnPass = candidate.VerificationStatus != model.ModelVerificationStatusPassed
		// The first pass carries the enable, but only past the video billing
		// rule: on a video-only model, a mapping whose billing cannot price a
		// delivered video stays disabled while the verdict records as usual —
		// re-probing proves the mapping works, never that the price table
		// exists, so the verdict lands and the admin's repair is the edit.
		// Only this candidate's declaration is judged; the retest is not a
		// candidate save, so the sibling re-assertion does not run here.
		if commit.EnableOnPass {
			m, err := repository.FindModelByID(s.db, candidate.ModelID)
			if err != nil {
				return nil, false, err
			}
			if err := validateVideoEnableBilling(*m, *candidate); err != nil {
				commit.EnableOnPass = false
			}
		}
	}
	commit.ExpectedManagementStatus = candidate.ManagementStatus
	// Unconditional, not gated on the status read before probing: a
	// concurrent enable does not advance the probe token, so this verdict
	// still lands — and a decisive failure must demote whatever the toggle
	// says NOW, or the row ends Failed+Enabled, listed as serving traffic it
	// cannot serve. The repository applies it only on a decisive failure, so
	// a pass or an inconclusive run never touches enablement through it.
	commit.DisableOnFail = true
	commit.ExpectedRowUpdatedAt = candidate.UpdatedAt
	runID := newProbeRunID()
	applied, err := s.commitProbeResultsDurably(ctx, id, candidate.ProviderModelName, candidate.LastProbeRunID, runID, commit, now)
	if err != nil {
		return nil, false, err
	}
	if !applied {
		// The guard miss does not have to mean a fresher verdict exists: an
		// explicit disable advances the token without probing anything, and
		// discarding this verdict over it would leave the row's PREVIOUS
		// verification standing — a stale Passed that the status toggle would
		// trust to re-enable a mapping this probe just proved broken. The
		// verdict re-commits under the row's current token, dropping this
		// run's enable (whoever advanced the token owns management), and gives
		// up only when the mapping was retargeted or another probe's verdict
		// landed in the meantime.
		applied, err = s.recommitDiscardedVerdict(ctx, id, candidate.ProviderModelName, candidate, runID, commit, now)
		if err != nil {
			return nil, false, err
		}
	}
	reloaded, err := repository.FindModelCandidateByID(s.db, id)
	if err != nil {
		return nil, false, err
	}
	// applied promises the returned view shows THIS run's outcome, so it must
	// survive the reload too: a competitor probe can commit right after this
	// run's write and before this read. Ownership is (run token, target name)
	// — timestamps could tie or even order a slow competitor BEFORE this run,
	// and a retarget keeps the token while replacing the mapping.
	if applied && (reloaded.LastProbeRunID != runID || reloaded.ProviderModelName != candidate.ProviderModelName) {
		applied = false
	}
	view, err := s.toCandidateView(*reloaded)
	if err != nil {
		return nil, false, err
	}
	return view, applied, nil
}

func (s *ModelService) ReorderModelCandidate(modelID, candidateID uint, direction string) error {
	_, err := repository.SwapModelCandidateSortOrder(s.db, modelID, candidateID, direction)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errcode.ErrModelCandidateNotFound
	}
	return err
}

func (s *ModelService) DeleteModelCandidate(id uint) error {
	if _, err := repository.FindModelCandidateByID(s.db, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errcode.ErrModelCandidateNotFound
		}
		return err
	}
	return repository.DeleteModelCandidate(s.db, id)
}

// UpdateModelInput carries one PATCH's submitted fields. ImageInput pairs a
// set-flag with a tri-state value (nil with ImageInputSet=true clears the
// declaration). SchedulingMode's pointer alone carries set-ness: nil keeps
// the current scheduler, and a present value must be one of the two modes —
// an empty string is rejected, never read as "the default", so no caller can
// reset a model's scheduler by submitting nothing.
type UpdateModelInput struct {
	Name           string
	ImageInputSet  bool
	ImageInput     *bool
	SchedulingMode *model.SchedulingMode
	// OutputModalitiesSet marks the declaration as submitted; an update
	// that omits it leaves the stored declaration alone.
	OutputModalitiesSet bool
	OutputModalities    []string
	// The capability-metadata declarations follow the ImageInput convention:
	// a set-flag paired with a tri-state value, nil with the flag set meaning
	// "clear back to undeclared".
	ContextLengthSet     bool
	ContextLength        *int
	SupportsToolsSet     bool
	SupportsTools        *bool
	SupportsReasoningSet bool
	SupportsReasoning    *bool
	TemperatureSet       bool
	Temperature          *float64
	// InputModalitiesSet marks the input declaration as submitted. Unlike the
	// output list, an empty submitted list is legal and means "clear back to
	// undeclared" — input has a meaningful no-declaration state. A submitted
	// declaration also supersedes ImageInput in the same request: the array
	// is authoritative and the deprecated boolean is derived from it.
	InputModalitiesSet bool
	InputModalities    []string
}

// UpdateModel saves the model's name and every submitted optional field in
// one statement, so concurrent PATCHes cannot interleave the fields. A
// rename also follows
// through to the vision-fallback setting when the renamed model is the
// configured describe model: the setting stores the public name, and leaving
// the old name behind would silently disable the feature at describe time.
// The model row is re-read inside the same transaction that writes it, so a
// concurrent status flip or rename cannot slip between read and write. The
// gateway's settings cache picks the renamed reference up within its 30s
// TTL; in that window a describe lookup misses and the image passes through
// unconverted, which is the feature's normal degrade mode.
func (s *ModelService) UpdateModel(id uint, in UpdateModelInput, now time.Time) (*ModelView, error) {
	if !isValidModelName(in.Name) {
		return nil, fmt.Errorf("%w: model name must be slash-separated segments of letters, digits, dots, hyphens, and underscores", errcode.ErrModelNameTaken)
	}
	if in.SchedulingMode != nil && !in.SchedulingMode.Valid() {
		return nil, errcode.ErrModelSchedulingModeInvalid
	}
	// An update that submits the declaration submits a whole list — the
	// empty list is a rejection rather than the create path's text default,
	// so a PATCH cannot silently reset a model's modality by sending [].
	outputModalities := ""
	if in.OutputModalitiesSet {
		out, err := model.CanonicalOutputModalities(in.OutputModalities)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errcode.ErrModelOutputModalityInvalid, err)
		}
		outputModalities = out
	}
	// The input list carries a tri-state, so an empty submitted list is the
	// legal "clear back to undeclared" rather than the rejection it is on
	// the output side; the canonical form of undeclared is the empty string.
	inputModalities := ""
	if in.InputModalitiesSet {
		out, err := model.CanonicalInputModalities(in.InputModalities)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errcode.ErrModelInputModalityInvalid, err)
		}
		inputModalities = out
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		m, err := repository.FindModelByID(tx, id)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errcode.ErrModelNotFound
			}
			return err
		}
		// The consistency rules run before the write, inside the same
		// transaction, against the candidate set this very transaction is
		// about to leave behind — a rejected PATCH persists nothing.
		if err := s.validateModelSaveConsistency(tx, *m, in, outputModalities); err != nil {
			return err
		}
		update := repository.ModelUpdate{
			Name: in.Name, Status: m.ManagementStatus,
			ImageInputSet: in.ImageInputSet, ImageInput: in.ImageInput,
			SchedulingMode:      in.SchedulingMode,
			OutputModalitiesSet: in.OutputModalitiesSet, OutputModalities: outputModalities,
			ContextLengthSet:     in.ContextLengthSet,
			ContextLength:        in.ContextLength,
			SupportsToolsSet:     in.SupportsToolsSet,
			SupportsTools:        in.SupportsTools,
			SupportsReasoningSet: in.SupportsReasoningSet,
			SupportsReasoning:    in.SupportsReasoning,
			TemperatureSet:       in.TemperatureSet,
			Temperature:          in.Temperature,
			InputModalitiesSet:   in.InputModalitiesSet,
			InputModalities:      inputModalities,
		}
		if err := repository.UpdateModel(tx, id, update, now); err != nil {
			return err
		}
		if in.Name != m.Name {
			return repository.RenameVisionFallbackModel(tx, m.Name, in.Name)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errcode.ErrModelNotFound) {
			return nil, err
		}
		if repository.IsUniqueViolation(err) {
			return nil, errcode.ErrModelNameTaken
		}
		return nil, err
	}
	return s.GetModelDetail(id)
}

func (s *ModelService) SetModelStatus(id uint, enabled bool, now time.Time) error {
	m, err := repository.FindModelByID(s.db, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errcode.ErrModelNotFound
		}
		return err
	}
	status := model.ModelStatusDisabled
	if enabled {
		status = model.ModelStatusEnabled
	}
	return repository.UpdateModel(s.db, id, repository.ModelUpdate{Name: m.Name, Status: status}, now)
}

// DeleteModel removes the model outright, enabled or not — no
// disable-first precondition, same rule as provider deletion: the status
// toggle changes what the confirm dialog warns about, never what the delete
// does. The row, its provider candidates, and the API-key allowlist
// references go in one transaction; the vision-fallback setting is cleared
// when this model was the configured describe model. Request history stays
// behind under the model name, so logs and per-model aggregates are
// untouched, and a same-name recreate continues where the old row left off.
// The gateway reads models fresh per request, so the commit is the cutover:
// in-flight requests finish on the configuration they already resolved,
// new ones answer not found immediately.
func (s *ModelService) DeleteModel(id uint) error {
	deleted, err := repository.DeleteModelCascade(s.db, id)
	if err != nil {
		return err
	}
	if !deleted {
		return errcode.ErrModelNotFound
	}
	return nil
}

// modelImpactRecentWindow is how far back the impact preview counts live
// traffic. A week catches weekly batch jobs, the slowest cadence a caller
// realistically runs at, without the count going stale-heavy.
const modelImpactRecentWindow = 7 * 24 * time.Hour

// ModelImpactKeyView is one key an operator would break: enough to recognize
// it in the key list (label plus prefix), nothing that could rebuild it.
type ModelImpactKeyView struct {
	ID        uint   `json:"id"`
	Remark    string `json:"remark"`
	KeyPrefix string `json:"key_prefix"`
}

// ModelImpactView is what disabling, renaming, or deleting this model
// touches. AllowlistedKeys are callable keys that name the model explicitly;
// AllowAllKeyCount is how many callable keys reach it implicitly. CandidateCount
// is every provider candidate on the model, disabled ones included — the
// cascade delete removes them all alike, so a smaller figure would understate
// what deleting takes away. Allowlists reference the model by id and survive a
// rename, so RecentRequestCount carries the rename risk instead: callers ask
// by name, and this is how many recent requests would have asked for a name
// that no longer routes.
type ModelImpactView struct {
	AllowlistedKeys    []ModelImpactKeyView `json:"allowlisted_keys"`
	AllowAllKeyCount   int64                `json:"allow_all_key_count"`
	CandidateCount     int64                `json:"candidate_count"`
	RecentRequestCount int64                `json:"recent_request_count"`
	RecentWindowDays   int                  `json:"recent_window_days"`
}

// GetModelImpact answers "what breaks if I disable, rename, or delete this
// model" for the confirm dialogs and the impact tab.
func (s *ModelService) GetModelImpact(id uint, now time.Time) (*ModelImpactView, error) {
	m, err := repository.FindModelByID(s.db, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrModelNotFound
		}
		return nil, err
	}
	keys, err := repository.ListCallableAPIKeysAllowlisting(s.db, id, now)
	if err != nil {
		return nil, err
	}
	keyViews := make([]ModelImpactKeyView, 0, len(keys))
	for _, k := range keys {
		keyViews = append(keyViews, ModelImpactKeyView{ID: k.ID, Remark: k.Remark, KeyPrefix: k.KeyPrefix})
	}
	allowAll, err := repository.CountCallableAllowAllAPIKeys(s.db, now)
	if err != nil {
		return nil, err
	}
	candidates, err := repository.CountModelCandidatesByModel(s.db, id)
	if err != nil {
		return nil, err
	}
	recent, err := repository.CountRequestLogsForModelSince(s.db, m.Name, now.Add(-modelImpactRecentWindow))
	if err != nil {
		return nil, err
	}
	return &ModelImpactView{
		AllowlistedKeys:    keyViews,
		AllowAllKeyCount:   allowAll,
		CandidateCount:     candidates,
		RecentRequestCount: recent,
		RecentWindowDays:   int(modelImpactRecentWindow / (24 * time.Hour)),
	}, nil
}

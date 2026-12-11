package handler

import (
	"encoding/json"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/internal/service/modeladmin"
	"github.com/yolorouter/yolorouter/pkg/response"
)

// scheduling_mode carries NO binding tag anywhere below: the service layer
// is its single validator, answering every invalid value with the field's
// own error code rather than the generic bad-request a binding tag would
// produce — and tags cannot reference the model package's constants, so a
// tag would also be a second, driftable copy of the vocabulary.

type createModelRequest struct {
	Name string `json:"name" binding:"required,max=100"`
	// SchedulingMode is optional; the empty value creates the model with
	// the failover default.
	SchedulingMode model.SchedulingMode `json:"scheduling_mode"`
	// OutputModalities is optional; an absent list creates the model as
	// text-only. Values are validated by the service, which owns the
	// vocabulary (a binding tag would be a second, driftable copy of it).
	OutputModalities []string `json:"output_modalities" binding:"omitempty,max=4,dive,max=32"`
}

type batchCreateModelsRequest struct {
	Names []string `json:"names" binding:"required,min=1,max=200,dive,max=100"`
	// SchedulingMode applies to every model the batch creates (empty = the
	// failover default), matching the single-create endpoint's contract.
	SchedulingMode model.SchedulingMode `json:"scheduling_mode"`
	// OutputModalities likewise applies to every created row (absent =
	// text-only); the service validates the vocabulary.
	OutputModalities []string `json:"output_modalities" binding:"omitempty,max=4,dive,max=32"`
}

type updateModelRequest struct {
	Name string `json:"name" binding:"required,max=100"`
	// ImageInput is the tri-state image-input declaration as a string enum —
	// "yes" / "no" / "unknown" — so "set back to undeclared" (unknown) stays
	// distinguishable from "field absent, don't touch" (nil), which a *bool
	// cannot express through JSON.
	ImageInput *string `json:"image_input" binding:"omitempty,oneof=yes no unknown"`
	// SchedulingMode follows the same nil-means-leave-alone convention as
	// ImageInput: present switches the model's scheduler, absent keeps it. A
	// present empty string is invalid — the service rejects it rather than
	// reading it as the default, which would let a submission that carries
	// nothing silently reset the scheduler.
	SchedulingMode *model.SchedulingMode `json:"scheduling_mode"`
	// OutputModalities follows the same convention: present replaces the
	// whole declaration (and an empty present list is rejected by the
	// service, not read as the text default), absent keeps the stored one.
	OutputModalities *[]string `json:"output_modalities" binding:"omitempty,max=4,dive,max=32"`
	// InputModalities likewise replaces the whole declaration when present,
	// with one difference the tri-state makes necessary: a present EMPTY list
	// is legal and means "clear back to undeclared" (an input declaration has
	// a meaningful no-declaration state; an output one does not). Absent
	// keeps the stored declaration. The service validates the vocabulary.
	InputModalities *[]string `json:"input_modalities" binding:"omitempty,max=4,dive,max=32"`
	// SupportsTools / SupportsReasoning are tri-state capability declarations
	// in the same string-enum form as ImageInput: "yes" / "no" / "unknown",
	// absent = don't touch.
	SupportsTools     *string `json:"supports_tools" binding:"omitempty,oneof=yes no unknown"`
	SupportsReasoning *string `json:"supports_reasoning" binding:"omitempty,oneof=yes no unknown"`
	// ContextLength / Temperature are tri-state numbers: absent keeps the
	// stored value, null clears back to undeclared, a number declares it.
	// The declaredInt / declaredFloat64 wrappers exist because a bare pointer
	// cannot tell JSON null from an absent key.
	ContextLength declaredInt     `json:"context_length"`
	Temperature   declaredFloat64 `json:"temperature"`
}

// declaredInt is the wire form of a tri-state integer: encoding/json calls
// UnmarshalJSON only when the key is present, so set=false means the key was
// absent (leave the stored value alone) while a present null carries
// set=true with a nil value (clear back to undeclared).
type declaredInt struct {
	set   bool
	value *int
}

func (d *declaredInt) UnmarshalJSON(b []byte) error {
	d.set = true
	if string(b) == "null" {
		d.value = nil
		return nil
	}
	return json.Unmarshal(b, &d.value)
}

// declaredFloat64 is declaredInt's float sibling, same tri-state contract.
type declaredFloat64 struct {
	set   bool
	value *float64
}

func (d *declaredFloat64) UnmarshalJSON(b []byte) error {
	d.set = true
	if string(b) == "null" {
		d.value = nil
		return nil
	}
	return json.Unmarshal(b, &d.value)
}

type setModelStatusRequest struct {
	Enabled bool `json:"enabled"`
}

type createCandidateRequest struct {
	ProviderID        uint   `json:"provider_id" binding:"required"`
	ProviderModelName string `json:"provider_model_name" binding:"max=200"`
	// InputPrice / OutputPrice are pointers so an absent field means
	// "unpriced" (the row stores 0 with its declaration fact false) while a
	// submitted 0 means "free" — the same nil/zero contract the import
	// carries.
	InputPrice       *float64 `json:"input_price" binding:"omitempty,min=0"`
	OutputPrice      *float64 `json:"output_price" binding:"omitempty,min=0"`
	CacheWritePrice  *float64 `json:"cache_write_price" binding:"omitempty,min=0"`
	CacheReadPrice   *float64 `json:"cache_read_price" binding:"omitempty,min=0"`
	MaxOutput        int      `json:"max_output" binding:"min=0"`
	ManagementStatus int      `json:"management_status" binding:"omitempty,oneof=1 2"`
	// BillingMode is optional (empty = the token default). The pair is
	// validated by the service, which owns the vocabulary — a binding tag
	// here would be a second copy of it.
	BillingMode       string                 `json:"billing_mode"`
	ImagePricingTiers *imagePricingTiersBody `json:"image_pricing_tiers"`
	// VideoPricingTiers is the tier table a video-billed candidate
	// requires (either video unit reads it); same validation-home rule as
	// the image table.
	VideoPricingTiers *videoPricingTiersBody `json:"video_pricing_tiers"`
	// AudioUnitPrice is the per-million-characters price an audio-mode
	// candidate carries; nil is a legal unpriced declaration.
	AudioUnitPrice *float64 `json:"audio_unit_price" binding:"omitempty,min=0"`
}

// imagePricingTiersBody is the wire form of a per-image price table, mapped
// onto the model package's declaration at the handler boundary.
type imagePricingTiersBody struct {
	Mode         string                 `json:"mode"`
	Tiers        []imagePricingTierBody `json:"tiers"`
	DefaultPrice *float64               `json:"default_price"`
}

type imagePricingTierBody struct {
	Quality string  `json:"quality"`
	Size    string  `json:"size"`
	Price   float64 `json:"price"`
}

func (b *imagePricingTiersBody) toModel() *model.ImagePricingTiers {
	if b == nil {
		return nil
	}
	tiers := make([]model.ImagePricingTier, 0, len(b.Tiers))
	for _, t := range b.Tiers {
		tiers = append(tiers, model.ImagePricingTier{Quality: t.Quality, Size: t.Size, Price: t.Price})
	}
	return &model.ImagePricingTiers{Mode: b.Mode, Tiers: tiers, DefaultPrice: b.DefaultPrice}
}

// videoPricingTiersBody is the wire form of a video price table — per
// second or per million tokens, whichever the mapping's mode bills — the
// exact shape the shared admin frontend's editor emits.
type videoPricingTiersBody struct {
	Tiers []videoPricingTierBody `json:"tiers"`
}

type videoPricingTierBody struct {
	Resolution    string  `json:"resolution"`
	PurchasePrice float64 `json:"purchase_price"`
	SellPrice     float64 `json:"sell_price"`
	// The optional input-video column rides the same body, unset when
	// the editor leaves it empty.
	InputVideoPurchasePrice *float64 `json:"input_video_purchase_price,omitempty"`
	InputVideoSellPrice     *float64 `json:"input_video_sell_price,omitempty"`
}

func (b *videoPricingTiersBody) toModel() *model.VideoPricingTiers {
	if b == nil {
		return nil
	}
	tiers := make([]model.VideoPricingTier, 0, len(b.Tiers))
	for _, t := range b.Tiers {
		tiers = append(tiers, model.VideoPricingTier{
			Resolution: t.Resolution, PurchasePrice: t.PurchasePrice, SellPrice: t.SellPrice,
			InputVideoPurchasePrice: t.InputVideoPurchasePrice, InputVideoSellPrice: t.InputVideoSellPrice,
		})
	}
	return &model.VideoPricingTiers{Tiers: tiers}
}

type updateCandidateRequest struct {
	// The scalar editables follow nil-means-leave-alone: a partial PATCH
	// keeps whatever it does not mention. A present provider_model_name of
	// "" keeps its documented meaning ("mirror the model's public name").
	ProviderModelName *string  `json:"provider_model_name" binding:"omitempty,max=200"`
	InputPrice        *float64 `json:"input_price" binding:"omitempty,min=0"`
	OutputPrice       *float64 `json:"output_price" binding:"omitempty,min=0"`
	// Cache prices are the documented exception: absent clears the price
	// (the form's clear operation omits them), full-record semantics.
	CacheWritePrice *float64 `json:"cache_write_price" binding:"omitempty,min=0"`
	CacheReadPrice  *float64 `json:"cache_read_price" binding:"omitempty,min=0"`
	MaxOutput       *int     `json:"max_output" binding:"omitempty,min=0"`
	// A pointer so an omitted field stays distinguishable from a request to
	// disable. As a plain int, any client PATCHing only prices would send the
	// zero value and silently take the candidate out of routing.
	ManagementStatus *int `json:"management_status" binding:"omitempty,oneof=1 2"`
	// Billing follows the same nil-means-leave-alone convention: absent mode
	// and absent table keep what is stored. Validation lives in the service,
	// which owns the vocabulary.
	BillingMode       *string                `json:"billing_mode"`
	ImagePricingTiers *imagePricingTiersBody `json:"image_pricing_tiers"`
	VideoPricingTiers *videoPricingTiersBody `json:"video_pricing_tiers"`
	// AudioUnitPrice follows the nil-means-leave-alone convention.
	AudioUnitPrice *float64 `json:"audio_unit_price" binding:"omitempty,min=0"`
}

type candidateReorderRequest struct {
	Direction string `json:"direction" binding:"required,oneof=up down"`
}

// parseModelAndCandidateIDs parses both the ":id" and ":candidateId" path
// segments, writing a 400 and returning ok=false on the first failure —
// mirrors provider_handler.go's parseProviderAndKeyIDs.
func parseModelAndCandidateIDs(c *gin.Context) (modelID, candidateID uint, ok bool) {
	modelID, ok = parseUintParam(c, "id")
	if !ok {
		return 0, 0, false
	}
	candidateID, ok = parseUintParam(c, "candidateId")
	if !ok {
		return 0, 0, false
	}
	return modelID, candidateID, true
}

func GetModels(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		list, err := svc.ListModels()
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, gin.H{"list": list})
	}
}

func PostModel(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req createModelRequest
		if !bindJSON(c, &req) {
			return
		}
		view, err := svc.CreateModel(modeladmin.CreateModelInput{Name: req.Name, SchedulingMode: req.SchedulingMode, OutputModalities: req.OutputModalities}, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, view)
	}
}

// PostModelsBatch creates several models at once from a list of names,
// skipping (rather than failing on) names that are invalid or already exist —
// the response carries the created models plus a per-name skip summary.
func PostModelsBatch(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req batchCreateModelsRequest
		if !bindJSON(c, &req) {
			return
		}
		result, err := svc.CreateModelsBatch(modeladmin.CreateModelsBatchInput{Names: req.Names, SchedulingMode: req.SchedulingMode, OutputModalities: req.OutputModalities}, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, result)
	}
}

func GetModel(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		detail, err := svc.GetModelDetail(id)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, detail)
	}
}

func PatchModel(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		var req updateModelRequest
		if !bindJSON(c, &req) {
			return
		}
		// Both fields go through ONE service call (one UPDATE statement), so
		// a rejected rename persists nothing and concurrent PATCHes cannot
		// interleave name and declaration into a row neither admin submitted.
		var imageInput *bool
		if req.ImageInput != nil {
			switch *req.ImageInput {
			case "yes":
				t := true
				imageInput = &t
			case "no":
				f := false
				imageInput = &f
			}
		}
		var outputModalities []string
		if req.OutputModalities != nil {
			outputModalities = *req.OutputModalities
		}
		var inputModalities []string
		if req.InputModalities != nil {
			inputModalities = *req.InputModalities
		}
		triState := func(s *string) (set bool, value *bool) {
			if s == nil {
				return false, nil
			}
			switch *s {
			case "yes":
				t := true
				return true, &t
			case "no":
				f := false
				return true, &f
			default: // "unknown" — the only other enum value the binding allows
				return true, nil
			}
		}
		toolsSet, tools := triState(req.SupportsTools)
		reasoningSet, reasoning := triState(req.SupportsReasoning)
		view, err := svc.UpdateModel(id, modeladmin.UpdateModelInput{
			Name:                 req.Name,
			ImageInputSet:        req.ImageInput != nil,
			ImageInput:           imageInput,
			SchedulingMode:       req.SchedulingMode,
			OutputModalitiesSet:  req.OutputModalities != nil,
			OutputModalities:     outputModalities,
			InputModalitiesSet:   req.InputModalities != nil,
			InputModalities:      inputModalities,
			ContextLengthSet:     req.ContextLength.set,
			ContextLength:        req.ContextLength.value,
			SupportsToolsSet:     toolsSet,
			SupportsTools:        tools,
			SupportsReasoningSet: reasoningSet,
			SupportsReasoning:    reasoning,
			TemperatureSet:       req.Temperature.set,
			Temperature:          req.Temperature.value,
		}, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, view)
	}
}

func PatchModelStatus(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		var req setModelStatusRequest
		if !bindJSON(c, &req) {
			return
		}
		if err := svc.SetModelStatus(id, req.Enabled, timeNow()); err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, nil)
	}
}

// GetCandidateSuggestPrice returns a price to pre-fill when adding a candidate
// for a provider+model, checking the provider's own history first then the
// built-in seed catalog. provider_id and provider_model_name come from query
// params because this is a look-up the candidate form fires on model-name
// select, not a candidate-scoped path. An empty Source means nothing matched
// and the form stays at its default.
func GetCandidateSuggestPrice(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		providerID, ok := requireUintQuery(c, "provider_id")
		if !ok {
			return
		}
		modelName := strings.TrimSpace(c.Query("provider_model_name"))
		if modelName == "" {
			response.ParamError(c, "provider_model_name is required")
			return
		}
		view, err := svc.SuggestCandidatePrice(providerID, modelName)
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, view)
	}
}

func PostModelCandidate(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		modelID, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		var req createCandidateRequest
		if !bindJSON(c, &req) {
			return
		}
		view, err := svc.CreateModelCandidate(c.Request.Context(), modelID, modeladmin.CreateCandidateInput{
			ProviderID: req.ProviderID, ProviderModelName: req.ProviderModelName,
			InputPrice: req.InputPrice, OutputPrice: req.OutputPrice,
			CacheWritePrice: req.CacheWritePrice, CacheReadPrice: req.CacheReadPrice,
			MaxOutput: req.MaxOutput, ManagementStatus: req.ManagementStatus,
			BillingMode: req.BillingMode, ImagePricingTiers: req.ImagePricingTiers.toModel(),
			VideoPricingTiers: req.VideoPricingTiers.toModel(), AudioUnitPrice: req.AudioUnitPrice,
		}, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, view)
	}
}

func PatchModelCandidate(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, candidateID, ok := parseModelAndCandidateIDs(c)
		if !ok {
			return
		}
		var req updateCandidateRequest
		if !bindJSON(c, &req) {
			return
		}
		result, err := svc.UpdateModelCandidate(c.Request.Context(), candidateID, modeladmin.UpdateCandidateInput{
			ProviderModelName: req.ProviderModelName, InputPrice: req.InputPrice, OutputPrice: req.OutputPrice,
			CacheWritePrice: req.CacheWritePrice, CacheReadPrice: req.CacheReadPrice, MaxOutput: req.MaxOutput,
			ManagementStatus: req.ManagementStatus,
			BillingMode:      req.BillingMode, ImagePricingTiers: req.ImagePricingTiers.toModel(),
			VideoPricingTiers: req.VideoPricingTiers.toModel(), AudioUnitPrice: req.AudioUnitPrice,
		}, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, result)
	}
}

func PatchModelCandidateOrder(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		modelID, candidateID, ok := parseModelAndCandidateIDs(c)
		if !ok {
			return
		}
		var req candidateReorderRequest
		if !bindJSON(c, &req) {
			return
		}
		if err := svc.ReorderModelCandidate(modelID, candidateID, req.Direction); err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, nil)
	}
}

func PatchModelCandidateStatus(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, candidateID, ok := parseModelAndCandidateIDs(c)
		if !ok {
			return
		}
		var req setModelStatusRequest
		if !bindJSON(c, &req) {
			return
		}
		if err := svc.SetCandidateStatus(candidateID, req.Enabled, timeNow()); err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, nil)
	}
}

// PostModelCandidateTest re-probes a stored candidate. It takes no test_type:
// one retest covers the basic mapping and both capabilities, so an operator
// never has to pick which probe to run.
func PostModelCandidateTest(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, candidateID, ok := parseModelAndCandidateIDs(c)
		if !ok {
			return
		}
		view, applied, err := svc.RetestModelCandidate(c.Request.Context(), candidateID, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		// applied=false means a concurrent probe or edit won the commit race and
		// the view reflects the competitor's result — the client needs the flag
		// to avoid announcing another probe's outcome as this retest's.
		//
		// The embedded view keeps the candidate's fields at the TOP level of
		// data alongside the nested form: this endpoint used to return the
		// bare candidate, and browser tabs loaded before a server upgrade
		// still read it that way — for them a shape-only change would turn
		// every successful retest into a warning.
		response.Success(c, struct {
			*modeladmin.CandidateView
			Candidate *modeladmin.CandidateView `json:"candidate"`
			Applied   bool                      `json:"applied"`
		}{CandidateView: view, Candidate: view, Applied: applied})
	}
}

// PostModelCandidateTestAndCreate probes a mapping and stores it only if the
// result allows what the caller asked for, so the admin UI can report the
// verdicts without a manual test step and without leaving a broken mapping
// behind when enablement was requested but the mapping does not work.
func PostModelCandidateTestAndCreate(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		modelID, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		var req createCandidateRequest
		if !bindJSON(c, &req) {
			return
		}
		// The billing declaration rides along exactly as it does on the
		// plain create path: dropping it here would silently re-price the
		// stored mapping back to the per-token default the admin never
		// chose.
		result, err := svc.TestAndCreateCandidate(c.Request.Context(), modelID, modeladmin.CreateCandidateInput{
			ProviderID: req.ProviderID, ProviderModelName: req.ProviderModelName,
			InputPrice: req.InputPrice, OutputPrice: req.OutputPrice,
			CacheWritePrice: req.CacheWritePrice, CacheReadPrice: req.CacheReadPrice,
			MaxOutput: req.MaxOutput, ManagementStatus: req.ManagementStatus,
			BillingMode: req.BillingMode, ImagePricingTiers: req.ImagePricingTiers.toModel(),
			VideoPricingTiers: req.VideoPricingTiers.toModel(), AudioUnitPrice: req.AudioUnitPrice,
		}, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, result)
	}
}

func DeleteModelCandidate(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, candidateID, ok := parseModelAndCandidateIDs(c)
		if !ok {
			return
		}
		if err := svc.DeleteModelCandidate(candidateID); err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, nil)
	}
}

// DeleteModel removes the model and every configuration row that references
// it in one transaction. The impact preview is a pure frontend safeguard;
// this endpoint deletes by id unconditionally, enabled or not.
func DeleteModel(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		if err := svc.DeleteModel(id); err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, nil)
	}
}

// GetModelImpact returns what disabling, renaming, or deleting the model
// touches, for the confirm dialogs and the impact tab.
func GetModelImpact(svc *modeladmin.ModelService) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := parseUintParam(c, "id")
		if !ok {
			return
		}
		view, err := svc.GetModelImpact(id, timeNow())
		if err != nil {
			writeServiceError(c, err)
			return
		}
		response.Success(c, view)
	}
}

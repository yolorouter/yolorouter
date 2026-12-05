// Package repository provides Model / ModelCandidate pure data access.
package repository

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
)

func FindModelByID(db *gorm.DB, id uint) (*model.Model, error) {
	var m model.Model
	if err := db.Where("id = ?", id).First(&m).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

func FindModelByName(db *gorm.DB, name string) (*model.Model, error) {
	var m model.Model
	if err := db.Where("name = ?", name).First(&m).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

func ListModels(db *gorm.DB) ([]model.Model, error) {
	var models []model.Model
	if err := db.Order("id ASC").Find(&models).Error; err != nil {
		return nil, err
	}
	return models, nil
}

func CreateModel(db *gorm.DB, m *model.Model) error {
	return db.Create(m).Error
}

// ModelUpdate carries one PATCH's writes to a model row. Name and Status are
// always written; the optional fields keep "absent, leave the column alone"
// distinguishable from a submitted value. ImageInput needs the explicit
// set-flag because its value is itself tri-state: nil with ImageInputSet=true
// stores NULL (clearing a previous declaration). SchedulingMode has no NULL
// state, so the pointer alone carries set-ness: nil leaves the column
// untouched.
type ModelUpdate struct {
	Name           string
	Status         int
	ImageInputSet  bool
	ImageInput     *bool
	SchedulingMode *model.SchedulingMode
	// OutputModalitiesSet marks the output-modalities declaration as
	// submitted; the value itself is the canonical JSON string (validated
	// and serialized by the service before it reaches here).
	OutputModalitiesSet bool
	OutputModalities    string
	// ContextLength / SupportsTools / SupportsReasoning / Temperature are the
	// capability-metadata declarations, each with the same set-flag +
	// tri-state value convention as ImageInput: the flag marks the field as
	// submitted, and nil with the flag set stores NULL (undeclared).
	ContextLengthSet     bool
	ContextLength        *int
	SupportsToolsSet     bool
	SupportsTools        *bool
	SupportsReasoningSet bool
	SupportsReasoning    *bool
	TemperatureSet       bool
	Temperature          *float64
	// InputModalitiesSet marks the input-modalities declaration as submitted;
	// the value is the canonical JSON string ("" = undeclared, validated and
	// serialized by the service before it reaches here). A submitted
	// declaration is authoritative: UpdateModel derives the deprecated
	// supports_image_input column from it in the same statement, so the pair
	// cannot drift and a request that carries both fields has the array win.
	InputModalitiesSet bool
	InputModalities    string
}

// UpdateModel writes every submitted field of u in ONE statement,
// so a concurrent PATCH can never interleave the fields into a row neither
// caller submitted.
func UpdateModel(db *gorm.DB, id uint, u ModelUpdate, now time.Time) error {
	updates := map[string]interface{}{"name": u.Name, "management_status": u.Status, "updated_at": now}
	if u.InputModalitiesSet {
		// The mirror write rides in the same statement as the declaration it
		// derives from — two statements would let a reader (and the
		// vision-fallback hot path reads this column) observe the new array
		// with the stale boolean, or the reverse after a crash between them.
		if u.InputModalities == "" {
			updates["input_modalities"] = nil
		} else {
			updates["input_modalities"] = u.InputModalities
		}
		updates["supports_image_input"] = model.DeriveImageInputSupport(u.InputModalities)
	} else if u.ImageInputSet {
		updates["supports_image_input"] = u.ImageInput
	}
	if u.SchedulingMode != nil {
		updates["scheduling_mode"] = *u.SchedulingMode
	}
	if u.OutputModalitiesSet {
		updates["output_modalities"] = u.OutputModalities
	}
	if u.ContextLengthSet {
		updates["context_length"] = u.ContextLength
	}
	if u.SupportsToolsSet {
		updates["supports_tools"] = u.SupportsTools
	}
	if u.SupportsReasoningSet {
		updates["supports_reasoning"] = u.SupportsReasoning
	}
	if u.TemperatureSet {
		updates["temperature"] = u.Temperature
	}
	return db.Model(&model.Model{}).Where("id = ?", id).Updates(updates).Error
}

// ModelCapabilityFill carries exactly the capability slots a bulk import row
// may fill on an already-existing model row — the columns the import read and
// adjudicated, no others. Unlike ModelUpdate there is no name, status,
// scheduling or output-modalities member by design: the import never proved
// anything about those columns, and writing them back from its stale read
// would silently revert a concurrent model PATCH in the window between the
// import's lookup and its write.
type ModelCapabilityFill struct {
	// Each capability slot keeps the set-flag + tri-state value convention of
	// ModelUpdate; a fill only ever writes a value into an undeclared slot,
	// so a set flag always arrives with a non-nil value here.
	ContextLengthSet     bool
	ContextLength        *int
	SupportsToolsSet     bool
	SupportsTools        *bool
	SupportsReasoningSet bool
	SupportsReasoning    *bool
	TemperatureSet       bool
	Temperature          *float64
	// InputModalitiesSet marks the input-modalities declaration as filled;
	// the value is the canonical JSON string (validated and serialized by
	// the service). A fill never clears — an empty submitted list is treated
	// as absent long before it reaches this write — but "" is still stored
	// as NULL, the column's own undeclared value.
	InputModalitiesSet bool
	InputModalities    string
}

// UpdateModelCapabilityFill writes exactly the submitted slots of f in ONE
// statement and touches no other column — not name, not management_status,
// not scheduling_mode, none of the columns the adjudication did not cover.
// UpdateModel stays the model PATCH path (its unconditional name/status
// write is PATCH semantics); the import fill path uses this narrower write
// so it cannot clobber a concurrent PATCH's rename or status change with
// values it merely carried over from its own lookup.
func UpdateModelCapabilityFill(db *gorm.DB, id uint, f ModelCapabilityFill, now time.Time) error {
	updates := map[string]interface{}{"updated_at": now}
	if f.InputModalitiesSet {
		// The mirror boolean rides in the same statement as the array it
		// derives from — the one hard rule every writer of input_modalities
		// shares, so no reader (the vision-fallback hot path reads the
		// boolean) can observe the new array with the stale mirror, or the
		// reverse after a crash between two statements.
		if f.InputModalities == "" {
			updates["input_modalities"] = nil
		} else {
			updates["input_modalities"] = f.InputModalities
		}
		updates["supports_image_input"] = model.DeriveImageInputSupport(f.InputModalities)
	}
	if f.ContextLengthSet {
		updates["context_length"] = f.ContextLength
	}
	if f.SupportsToolsSet {
		updates["supports_tools"] = f.SupportsTools
	}
	if f.SupportsReasoningSet {
		updates["supports_reasoning"] = f.SupportsReasoning
	}
	if f.TemperatureSet {
		updates["temperature"] = f.Temperature
	}
	return db.Model(&model.Model{}).Where("id = ?", id).Updates(updates).Error
}

func ListModelCandidatesByModelID(db *gorm.DB, modelID uint) ([]model.ModelCandidate, error) {
	var candidates []model.ModelCandidate
	if err := db.Preload("Provider").Where("model_id = ?", modelID).Order("sort_order ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	return candidates, nil
}

// ListModelCandidatesByModelIDs batches the N+1 that a naive per-model
// candidate lookup would cause when listing models (the same fix used for
// ListProviderKeysByProviderIDs).
func ListModelCandidatesByModelIDs(db *gorm.DB, modelIDs []uint) ([]model.ModelCandidate, error) {
	if len(modelIDs) == 0 {
		return nil, nil
	}
	var candidates []model.ModelCandidate
	if err := db.Preload("Provider").Where("model_id IN ?", modelIDs).Order("model_id ASC, sort_order ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	return candidates, nil
}

// ListModelCandidatesByProvider returns every mapping a provider serves, in
// insertion order — the provider-scoped view the import progress poll and the
// provider detail page read from.
func ListModelCandidatesByProvider(db *gorm.DB, providerID uint) ([]model.ModelCandidate, error) {
	var candidates []model.ModelCandidate
	if err := db.Where("provider_id = ?", providerID).Order("id ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	return candidates, nil
}

// ListModelCandidatesByIDs loads the requested candidate rows by primary key
// with their providers preloaded — the batch-price path reads each row's
// stored prices and needs the provider's name and base_url (suggestion
// resolution) beside them. Ids that match nothing are simply absent, which
// the caller reports per row as not_found.
func ListModelCandidatesByIDs(db *gorm.DB, ids []uint) ([]model.ModelCandidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var candidates []model.ModelCandidate
	if err := db.Preload("Provider").Where("id IN ?", ids).Order("id ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	return candidates, nil
}

// ListModelsByNames resolves a set of names in one query — the bulk-import
// preload that replaces a per-name FindModelByName loop.
func ListModelsByNames(db *gorm.DB, names []string) ([]model.Model, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var models []model.Model
	if err := db.Where("name IN ?", names).Find(&models).Error; err != nil {
		return nil, err
	}
	return models, nil
}

// bulkInsertBatchSize caps rows per INSERT so the widest table stays far below
// SQLite's 32,766 bind-variable limit (ModelCandidate maps ~20 columns; one
// unchunked 2,000-row insert would need ~40,000 variables and fail). The
// batches still run inside whatever transaction the caller opened, so
// atomicity is unchanged.
const bulkInsertBatchSize = 500

// CreateModelsBulk inserts the rows in bounded batches. GORM fills the primary
// keys back on both supported backends; per-row hooks still run.
func CreateModelsBulk(db *gorm.DB, models []*model.Model) error {
	if len(models) == 0 {
		return nil
	}
	return db.CreateInBatches(models, bulkInsertBatchSize).Error
}

// CreateModelCandidatesBulk is CreateModelsBulk for candidates; BeforeCreate
// runs per row, so the folded-name and price-clock guarantees hold for bulk
// inserts too.
func CreateModelCandidatesBulk(db *gorm.DB, candidates []*model.ModelCandidate) error {
	if len(candidates) == 0 {
		return nil
	}
	return db.CreateInBatches(candidates, bulkInsertBatchSize).Error
}

// ListProviderMappingsByModelIDs returns this provider's existing mapping for
// each of the given models, keyed by model id — one membership query instead of
// a per-model existence check. The row carries only id, model_id and
// verification_status: presence answers "already mapped?", and the verification
// status answers "finished, or still waiting on a probe?" (an unfinished
// mapping is what a re-import offers to requeue). A model with no mapping is
// simply absent. UNIQUE(model_id, provider_id) guarantees at most one row per
// key.
func ListProviderMappingsByModelIDs(db *gorm.DB, providerID uint, modelIDs []uint) (map[uint]model.ModelCandidate, error) {
	if len(modelIDs) == 0 {
		return map[uint]model.ModelCandidate{}, nil
	}
	var rows []model.ModelCandidate
	if err := db.Model(&model.ModelCandidate{}).
		Select("id", "model_id", "verification_status").
		Where("provider_id = ? AND model_id IN ?", providerID, modelIDs).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	mapped := make(map[uint]model.ModelCandidate, len(rows))
	for _, r := range rows {
		mapped[r.ModelID] = r
	}
	return mapped, nil
}

// MaxCandidateSortOrders returns each model's current highest sort_order in
// one grouped query; models with no candidates are simply absent (treat as 0).
func MaxCandidateSortOrders(db *gorm.DB, modelIDs []uint) (map[uint]int, error) {
	if len(modelIDs) == 0 {
		return map[uint]int{}, nil
	}
	var rows []struct {
		ModelID  uint
		MaxOrder int
	}
	if err := db.Model(&model.ModelCandidate{}).
		Select("model_id, COALESCE(MAX(sort_order), 0) AS max_order").
		Where("model_id IN ?", modelIDs).Group("model_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	orders := make(map[uint]int, len(rows))
	for _, r := range rows {
		orders[r.ModelID] = r.MaxOrder
	}
	return orders, nil
}

func FindModelCandidateByID(db *gorm.DB, id uint) (*model.ModelCandidate, error) {
	var c model.ModelCandidate
	if err := db.Where("id = ?", id).First(&c).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

func NextCandidateSortOrder(db *gorm.DB, modelID uint) (int, error) {
	var maxOrder int
	if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", modelID).
		Select("COALESCE(MAX(sort_order), 0)").Scan(&maxOrder).Error; err != nil {
		return 0, err
	}
	return maxOrder + 1, nil
}

func CreateModelCandidate(db *gorm.DB, c *model.ModelCandidate) error {
	return db.Create(c).Error
}

// UpdateModelCandidate writes the edited fields. priceChanged must be true only
// when one of the four price values actually differs from what is stored: the
// price clock is what the auto-suggest look-up orders by, so stamping it on an
// edit that merely re-sent the same numbers (which every save from the candidate
// form does — it always posts the full record) would let a candidate nobody
// repriced overtake one that was, and resurrect its stale rate.
//
// pricesDeclared is the service layer's submission-side re-derivation of the
// stored declaration fact; the repository only persists it.
func UpdateModelCandidate(db *gorm.DB, id uint, providerModelName string, inputPrice, outputPrice float64,
	cacheWritePrice, cacheReadPrice *float64, maxOutput int, resetVerification, priceChanged, pricesDeclared bool, now time.Time) error {
	updates := map[string]interface{}{
		"provider_model_name": providerModelName,
		// Never written without its source column: a row whose folded copy is
		// stale is silently invisible to the price look-up.
		"provider_model_name_folded": model.FoldModelName(providerModelName),
		"input_price":                inputPrice,
		"output_price":               outputPrice,
		"cache_write_price":          cacheWritePrice,
		"cache_read_price":           cacheReadPrice,
		"max_output":                 maxOutput,
		"prices_declared":            pricesDeclared,
		"updated_at":                 now,
	}
	if resetVerification {
		// Retargeting ends the auto-enable promise with the verification it
		// resets: the promise was made for the OLD mapping and nothing
		// re-enqueues the renamed row — carrying the flag forward would leave
		// an armed, untested row every poller watches while no queue owes it
		// anything. The new target still gets verified: an enable-requesting
		// edit probes (and enables) inline through the explicit commit mode,
		// and a re-import requeues — the latter is the only path that arms
		// afresh.
		updates["auto_enable_on_pass"] = false
		// The probe debt was the OLD mapping's too: the reset makes the row
		// read untested-unstamped again, which the recovery keys on, and a
		// retarget deliberately stores without probing — nothing owes the
		// fresh target a queue run.
		updates["probe_owed"] = false
	} else {
		// A same-name edit made through THIS binary knowingly preserves the
		// promise, so it re-aligns armed_at with the clock it just bumped —
		// without this, an innocent price edit while the probe is queued
		// would break the alignment and silently forfeit the enable. Writers
		// that mean disable clear the flag instead; writers too old to know
		// these columns leave the row misaligned, which is exactly the
		// conservative outcome their disable needs.
		updates["armed_at"] = gorm.Expr("CASE WHEN auto_enable_on_pass THEN ? ELSE armed_at END", now)
	}
	if priceChanged {
		updates["price_updated_at"] = now
	}
	if resetVerification {
		// The mapping test and capability probes validated the OLD
		// provider_model_name; a new name makes them stale, so clear them —
		// the candidate must be re-tested before it can route or be enabled
		// again. A map-based Updates writes these values (a struct-based one
		// would skip them).
		//
		// Capabilities clear to NULL ("not confirmed"), not false: nothing about
		// the old name's confirmation carries over to a new one, and false would
		// assert a decisive "not supported" that no probe established.
		updates["verification_status"] = model.ModelVerificationStatusUntested
		updates["supports_streaming"] = nil
		updates["supports_function_calling"] = nil
		// The last run's record goes with it: the stored outcome, duration,
		// timestamp and failure reason all describe the old target, and leaving
		// them would show the old name's error next to the new untested one —
		// while a surviving last_tested_at makes the fresh retarget read as
		// "probed but inconclusive" instead of "not probed yet".
		updates["last_test_result"] = nil
		updates["last_test_duration_ms"] = nil
		updates["last_tested_at"] = nil
		updates["last_test_error"] = nil
	}
	return db.Model(&model.ModelCandidate{}).Where("id = ?", id).Updates(updates).Error
}

// UpdateModelCandidateBilling writes the billing declaration (mode plus the
// serialized per-image table) in one statement. Separate from
// UpdateModelCandidate because the declaration is edited as a unit with its
// own validation, and callers that never touch it — the price form among
// them — must not have to carry its columns through their signatures. Run
// inside the same transaction as the field update when both fire: one edit,
// one rollback.
func UpdateModelCandidateBilling(db *gorm.DB, id uint, billingMode, imagePricingTiers, videoPricingTiers string, audioUnitPrice *float64, now time.Time) error {
	return db.Model(&model.ModelCandidate{}).Where("id = ?", id).
		Updates(map[string]interface{}{
			"billing_mode":        billingMode,
			"image_pricing_tiers": imagePricingTiers,
			"video_pricing_tiers": videoPricingTiers,
			"audio_unit_price":    audioUnitPrice,
			"updated_at":          now,
		}).Error
}

// bulkPriceUpdates assembles the column set both bulk price writes share:
// the declaration fact the service re-derived, the updated_at bump every real
// write carries, and the armed_at realignment UpdateModelCandidate applies on
// same-name edits — the same reasoning transfers verbatim, because a bulk
// price edit also bumps updated_at without invalidating the mapping, and
// skipping the realignment would silently forfeit a queued probe's
// auto-enable promise exactly as an unaligned price PATCH would.
func bulkPriceUpdates(pricesDeclared bool, now time.Time) map[string]interface{} {
	return map[string]interface{}{
		"prices_declared": pricesDeclared,
		"updated_at":      now,
		"armed_at":        gorm.Expr("CASE WHEN auto_enable_on_pass THEN ? ELSE armed_at END", now),
	}
}

// stampPriceClock conditionally advances price_updated_at, the clock the
// auto-suggest look-up ranks candidates by — only a real price change may
// move it, never a write that re-sent the same numbers (see
// UpdateModelCandidate for the full rationale).
func stampPriceClock(updates map[string]interface{}, priceChanged bool, now time.Time) {
	if priceChanged {
		updates["price_updated_at"] = now
	}
}

// UpdateModelCandidateTokenPrices writes the four token price slots of one
// candidate — the write the bulk-price path issues for token-billed rows.
// Scoped to those four columns on purpose: an audio_unit_price residue the
// row carries beside its token declaration is not a token write slot and
// must survive the write untouched, and the billing declaration (mode,
// tier tables) is not this path's business. priceChanged stamps the price
// clock only on a real change; pricesDeclared is the service layer's
// re-derived fact, persisted as given.
func UpdateModelCandidateTokenPrices(db *gorm.DB, id uint, inputPrice, outputPrice float64,
	cacheWritePrice, cacheReadPrice *float64, priceChanged, pricesDeclared bool, now time.Time) error {
	updates := bulkPriceUpdates(pricesDeclared, now)
	updates["input_price"] = inputPrice
	updates["output_price"] = outputPrice
	updates["cache_write_price"] = cacheWritePrice
	updates["cache_read_price"] = cacheReadPrice
	stampPriceClock(updates, priceChanged, now)
	return db.Model(&model.ModelCandidate{}).Where("id = ?", id).Updates(updates).Error
}

// UpdateModelCandidateAudioPrice writes one candidate's per-million-
// characters price — the write the bulk-price path issues for audio-billed
// rows, whose token slots are inert and therefore never touched by it. The
// clock and declaration handling matches UpdateModelCandidateTokenPrices.
func UpdateModelCandidateAudioPrice(db *gorm.DB, id uint, audioUnitPrice *float64, priceChanged, pricesDeclared bool, now time.Time) error {
	updates := bulkPriceUpdates(pricesDeclared, now)
	updates["audio_unit_price"] = audioUnitPrice
	stampPriceClock(updates, priceChanged, now)
	return db.Model(&model.ModelCandidate{}).Where("id = ?", id).Updates(updates).Error
}

// DemoteUnverifiedEnabledCandidate is the enabled-implies-verified backstop:
// it disables the row only while it STILL reads enabled-but-unverified, still
// points at the target the caller's edit stored (providerModelName), and its
// clock still matches the caller's snapshot (expectedUpdatedAt) — a competing
// probe that lands a pass in between keeps its result, and a LATER edit
// (even one storing the same name) that moved the row owns its own
// intermediate state, which this stale caller must not knock down. Reports
// whether the demote applied; the caller re-reads either way.
func DemoteUnverifiedEnabledCandidate(db *gorm.DB, id uint, providerModelName string, expectedUpdatedAt time.Time, now time.Time) (bool, error) {
	result := db.Model(&model.ModelCandidate{}).
		Where("id = ? AND provider_model_name = ? AND updated_at = ? AND management_status = ? AND verification_status <> ?",
			id, providerModelName, expectedUpdatedAt, model.ModelCandidateStatusEnabled, model.ModelVerificationStatusPassed).
		Updates(map[string]interface{}{"management_status": model.ModelCandidateStatusDisabled, "updated_at": now})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// FindLatestCandidatePricesByFoldedNames is the batch form of
// FindLatestCandidatePrice: one query for a whole import dialog instead of one
// per row. Keys of the returned map are folded names; a name with no history
// is simply absent. The recency rule is identical to the single look-up
// (price_updated_at DESC, id DESC): rows arrive in that order and the first
// row seen per folded name wins.
func FindLatestCandidatePricesByFoldedNames(db *gorm.DB, providerID uint, foldedNames []string) (map[string]model.ModelCandidate, error) {
	rows, err := FindCandidatePriceHistoryByFoldedNames(db, providerID, foldedNames)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]model.ModelCandidate, len(rows))
	for _, r := range rows {
		if _, seen := latest[r.ProviderModelNameFolded]; !seen {
			latest[r.ProviderModelNameFolded] = r
		}
	}
	return latest, nil
}

// FindCandidatePriceHistoryByFoldedNames returns every price-carrying
// candidate row for one provider and the given folded upstream names, newest
// first (price_updated_at DESC, id DESC) — the same recency rule the single
// and batch look-ups apply. It is the raw history the newest-per-name
// selectors are built on: FindLatestCandidatePricesByFoldedNames keeps only
// the first row per name, while the bulk-price suggestion rule must look past
// a row the candidate itself holds (a row never suggests from itself) and
// adopt an older sibling instead, which needs more than one row per name.
// Only the price columns are selected; rows are price carriers, not full
// candidates.
func FindCandidatePriceHistoryByFoldedNames(db *gorm.DB, providerID uint, foldedNames []string) ([]model.ModelCandidate, error) {
	if len(foldedNames) == 0 {
		return nil, nil
	}
	var rows []model.ModelCandidate
	err := db.
		Select("id", "input_price", "output_price", "cache_write_price", "cache_read_price", "billing_mode", "audio_unit_price", "price_updated_at", "provider_model_name_folded").
		Where("provider_id = ? AND provider_model_name_folded IN ?", providerID, foldedNames).
		Order("price_updated_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// FindLatestCandidatePrice returns the most recently PRICED candidate row for
// the given provider + provider_model_name, used to auto-suggest prices when
// adding a new candidate for the same model (prices follow the provider).
// Returns gorm.ErrRecordNotFound when no such candidate exists — the caller
// then falls back to the built-in seed catalog.
//
// Recency is price_updated_at, not updated_at. Enabling, disabling, retesting
// and probing all bump updated_at without touching a price, so ordering by it
// would let a retest on an old candidate promote its stale rate over a newer
// one. Ties break on id so the answer is deterministic rather than
// storage-order dependent.
//
// The name is matched case-insensitively, matching pricecatalog.Lookup: upstream
// model names are quoted inconsistently ("DeepSeek-V4-Pro" vs "deepseek-v4-pro")
// and a byte-exact match would miss the provider's own negotiated price and fall
// through to the catalog's generic figure — inverting the intended precedence.
// The comparison runs against the stored folded copy rather than a SQL LOWER()
// of the name, because LOWER() is not the same function on both supported
// backends and the same data would otherwise match on one and miss on the other.
// Both sides go through model.FoldModelName, and the predicate stays a plain
// equality the index can seek on — one row read, not a scan of the provider's
// whole catalogue on every keystroke in the candidate form.
//
// Only the columns needed to answer the question are selected; the row is a
// price carrier, not a full candidate, so everything else stays zero-valued and
// must not be relied on.
func FindLatestCandidatePrice(db *gorm.DB, providerID uint, providerModelName string) (*model.ModelCandidate, error) {
	folded := model.FoldModelName(providerModelName)
	if folded == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var c model.ModelCandidate
	err := db.
		Select("input_price", "output_price", "cache_write_price", "cache_read_price", "billing_mode", "audio_unit_price", "price_updated_at").
		Where("provider_id = ? AND provider_model_name_folded = ?", providerID, folded).
		// Take rather than First: First appends its own ascending primary-key
		// ordering, which would fight the descending tie-breaker here.
		Order("price_updated_at DESC, id DESC").
		Take(&c).Error
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// SetModelCandidateManagementStatusIfVerified CAS-guards enabling a candidate on
// verification_status still reading Passed — closing the check-then-act window
// between the service layer's gate check and the write. Unlike the explicit
// disable, it deliberately does NOT advance the probe token: an enable is not
// new evidence about the mapping, and advancing the token would discard an
// in-flight probe's verdict — a decisive failure would vanish and the row
// would keep routing as Passed+Enabled moments after being proven broken. A
// verdict landing after this enable is fresher evidence and must land; a
// failure flipping verification off Passed already stops the gateway routing
// to the row, whatever the toggle says.
func SetModelCandidateManagementStatusIfVerified(db *gorm.DB, id uint, status int, now time.Time) (bool, error) {
	result := db.Model(&model.ModelCandidate{}).
		Where("id = ? AND verification_status = ?", id, model.ModelVerificationStatusPassed).
		Updates(map[string]interface{}{"management_status": status, "updated_at": now})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// SetModelCandidateManagementStatusAdvancingProbeToken is the explicit-disable
// counterpart: the write may not change the stored value at all (disabling an
// already-disabled imported row), so a value-based guard cannot represent the
// admin's instruction — advancing the probe token is what makes an in-flight
// probe's commit (and its would-be auto-enable) miss. The internal
// reconciliation demote (DemoteUnverifiedEnabledCandidate) deliberately does
// NOT advance the token: it only ever changes the value, and it runs inside
// flows that still need their own probe's token to survive the reload.
func SetModelCandidateManagementStatusAdvancingProbeToken(db *gorm.DB, id uint, status int, probeRunID string, now time.Time) error {
	return db.Model(&model.ModelCandidate{}).Where("id = ?", id).
		Updates(map[string]interface{}{
			"management_status": status,
			"last_probe_run_id": probeRunID,
			// An explicit disable revokes the import's standing auto-enable
			// promise: a probe still queued (or in flight) for this row must
			// deliver its verdict without enabling.
			"auto_enable_on_pass": false,
			// It also cancels the probe debt: whoever disables a row decided
			// it must not be probed, and a restart recovery that re-collected
			// it would spend exactly the upstream call the admin's disable
			// was meant to stop.
			"probe_owed": false,
			"updated_at": now,
		}).Error
}

// ListUnprobedCandidateIDs returns every mapping the queue still OWES
// something — the probe queue is in-memory and dies with the process, so
// these rows ARE the durable queue: re-enqueueing them at startup turns every
// way a queued probe can be lost (a crash, a shutdown racing an import's
// enqueue) into a self-healing restart instead of a manual re-import.
// Two shapes are owed something, each on its own key: an untested unstamped
// row carrying probe_owed is owed a PROBE (import and requeue — the flows
// that promise a probe — write the debt, which is what separates such a row
// from a manually created candidate saved as disabled: that row is untested
// and unstamped by deliberate choice, store WITHOUT touching the upstream),
// and a Passed but disabled ARMED row is owed its ENABLE (the fulfill path
// delivers that one without spending a probe) — the armed flag remains that
// leg's key because what it carries is the enable promise, not a probe debt.
func ListUnprobedCandidateIDs(db *gorm.DB) ([]uint, error) {
	var ids []uint
	err := db.Model(&model.ModelCandidate{}).
		Where("(probe_owed AND verification_status = ? AND last_tested_at IS NULL) OR (auto_enable_on_pass AND verification_status = ? AND management_status = ?)",
			model.ModelVerificationStatusUntested, model.ModelVerificationStatusPassed, model.ModelCandidateStatusDisabled).
		Order("id ASC").
		Pluck("id", &ids).Error
	return ids, err
}

// ListCandidateIDsByProbeRunID reports which of the given rows carry the
// given probe token — the requeue flow's way to learn which rows its
// conditional re-arm ACTUALLY hit: a row a concurrent probe settled between
// the caller's read and the UPDATE keeps its own token, and reporting it as
// requeued would enqueue a probe for a row that is done (and whose enable
// promise was never renewed).
func ListCandidateIDsByProbeRunID(db *gorm.DB, ids []uint, probeRunID string) ([]uint, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var hit []uint
	err := db.Model(&model.ModelCandidate{}).
		Where("id IN ? AND last_probe_run_id = ?", ids, probeRunID).
		Order("id ASC").
		Pluck("id", &hit).Error
	return hit, err
}

// FulfillArmedEnableIfVerified settles a Passed row that still carries the
// auto-enable promise: an ALIGNED row (untouched since arming) gets the
// enable it is owed without spending another probe, and either way the flag
// is cleared — a misaligned row was touched since arming by a writer that may
// have been an old binary's explicit disable, so its promise is revoked, not
// deferred. Preconditions are re-checked in the statement. The probe token is
// deliberately NOT advanced — this is an enable, not evidence, and advancing
// would discard an in-flight probe's verdict.
func FulfillArmedEnableIfVerified(db *gorm.DB, id uint, now time.Time) (bool, error) {
	result := db.Model(&model.ModelCandidate{}).
		Where("id = ? AND verification_status = ? AND auto_enable_on_pass", id, model.ModelVerificationStatusPassed).
		Updates(map[string]interface{}{
			"management_status": gorm.Expr(
				"CASE WHEN armed_at IS NOT NULL AND updated_at = armed_at THEN ? ELSE management_status END",
				model.ModelCandidateStatusEnabled,
			),
			"auto_enable_on_pass": false,
			"updated_at":          now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// RevokeArmedEnableIfArmed clears a row's standing auto-enable promise and
// moves nothing but the row clock: management status, verification, armed_at,
// the probe token and the probe debt are all left exactly as they were (every
// writer of a row bumps updated_at, and this one is no exception). This is the
// rule-driven revocation — the enable the promise asks for is no longer
// legal for this row (the model's output declaration moved after the promise
// was made) — and it must be distinguished from the explicit disable's
// revoke inside SetModelCandidateManagementStatusAdvancingProbeToken: a
// disable means "never probe or enable this row again", so it advances the
// token and cancels the probe debt; a rule revocation only decides the
// PROMISE is unfulfillable, so an in-flight or queued probe must still
// deliver its verdict — the commit's guards read the name and the token,
// neither of which this write touches, and its in-statement enable reads the
// flag this write clears. Keyed on the row still carrying the promise: a
// concurrent writer that already revoked or renewed it makes this a no-op,
// reported through applied.
func RevokeArmedEnableIfArmed(db *gorm.DB, id uint, now time.Time) (bool, error) {
	result := db.Model(&model.ModelCandidate{}).
		Where("id = ? AND auto_enable_on_pass", id).
		Updates(map[string]interface{}{
			"auto_enable_on_pass": false,
			"updated_at":          now,
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// ClearCandidatesProbeResidue resets the last-attempt columns on mappings
// being requeued for a fresh probe, so the rows read "waiting for a probe"
// everywhere — including on instances that cannot see the enqueueing process's
// in-memory queue. The requeue supersedes the old attempt; keeping its stamp
// would let a poller on another instance mistake the requeued row for a
// settled inconclusive one and stop watching mid-probe. Verification and
// management status are untouched.
//
// The predicate re-checks Untested — the state the caller selected these ids
// by — because a concurrent probe can land a decisive verdict between that
// read and this write. Wiping such a row's fresh record would leave a settled
// mapping with no probe history, and (for a pass) nothing would ever restore
// it: the worker skips passed rows.
func ClearCandidatesProbeResidue(db *gorm.DB, ids []uint, probeRunID string, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	// The one judgment BOTH arm-state columns below must share: a requeue
	// renews the enable promise and stamps the arming together, or leaves
	// both alone. Deciding armed_at by any other rule would stamp rows the
	// predicate disarms with a fresh armed_at — a fabricated armed history
	// on a row that must never auto-enable.
	const rearmWhen = "CASE WHEN prices_declared AND NOT EXISTS (SELECT 1 FROM models " +
		"WHERE models.id = model_candidates.model_id " +
		"AND (output_modalities LIKE ? OR output_modalities LIKE ?))"
	return db.Model(&model.ModelCandidate{}).
		Where("id IN ? AND verification_status = ?", ids, model.ModelVerificationStatusUntested).
		Updates(map[string]interface{}{
			"last_test_result":      nil,
			"last_test_duration_ms": nil,
			"last_tested_at":        nil,
			"last_test_error":       nil,
			// A requeue renews the import's auto-enable promise ONLY where the
			// row's pricing supports it: a declared row on a model without
			// image/video output re-arms exactly as before, while an unpriced
			// row (or one whose model serves image or video output — tier
			// tables pending) requeues for the probe alone and stays
			// disarmed, so a pass cannot enable a mapping into a state its
			// pricing does not support. The stored prices and the declared
			// fact itself are untouched — the requeue never reprices. On a
			// re-armed row, arming and the row clock are written as the SAME
			// value — that alignment is what the probe commit's enable
			// checks, so this write both renews the promise and marks the
			// row untouched-since-arming.
			"auto_enable_on_pass": gorm.Expr(
				// TRUE/FALSE are spelled as literals, not bound parameters:
				// in a CASE's branches a bound boolean's type is unresolved
				// and Postgres guesses text, rejecting the whole statement.
				rearmWhen+" THEN TRUE ELSE FALSE END",
				`%"image"%`, `%"video"%`,
			),
			// The requeue is one of the two flows that promise a probe, so
			// every row it re-arms (or leaves disarmed) is owed that probe
			// again regardless of how its enable promise fares.
			"probe_owed": true,
			// armed_at is judged by the SAME rearmWhen predicate as
			// auto_enable_on_pass: only a re-armed row takes the fresh stamp
			// (aligned with updated_at below); a disarmed row keeps its
			// previous value — NULL for a row never armed — so the column
			// stays a truthful arming history.
			"armed_at": gorm.Expr(
				rearmWhen+" THEN ? ELSE armed_at END",
				`%"image"%`, `%"video"%`, now,
			),
			"updated_at": now,
			// The requeue supersedes every probe already in flight: advancing
			// the token here makes their commits miss instead of landing a
			// verdict whose updated_at bump would break the alignment just
			// established — stranding the renewed promise as Passed+Disabled.
			// The requeued run re-reads the row and probes under this token.
			"last_probe_run_id": probeRunID,
		}).Error
}

// CandidateProbeCommit is what to persist after a full probe run (basic plus
// the two capability probes), written in one UPDATE so last_test_result and
// last_tested_at describe the run as a whole. Committing the three probes
// through separate calls would leave those shared columns holding whichever
// probe happened to finish last.
// Every verdict field is nil-means-leave-alone. A probe that did not run, or ran
// and came back inconclusive, is no evidence at all, and writing it would throw
// away a verdict that was previously earned. For verification_status that is not
// cosmetic — the gateway drops a candidate whose status is not Passed from ALL
// routing. Callers classify; this struct only carries what they decided is worth
// persisting.
type CandidateProbeCommit struct {
	VerificationStatus      *int
	SupportsStreaming       *bool
	SupportsFunctionCalling *bool
	LastTestResult          *int
	DurationMs              int64
	// LastTestError is written only when WriteLastTestError is set — a probe
	// that ran overwrites the stored reason (nil on pass clears it), while a
	// probe that never happened leaves the previous reason in place.
	LastTestError      *string
	WriteLastTestError bool
	// EnableOnPass / EnableOnPassWhenArmed / DisableOnFail are the management
	// transitions this run may make, applied in the SAME statement as the
	// verdict. Splitting them into a follow-up write would open a window in
	// which another instance's poll sees "Passed · Disabled" and settles there
	// — with the enable landing moments later and nothing refreshing the view.
	//
	// EnableOnPass (explicit flows: retest, edit) takes effect only when this
	// commit's verdict is Passed AND management_status still equals
	// ExpectedManagementStatus (the value read before the probe): an operator
	// who disabled the row mid-probe keeps their disable.
	//
	// EnableOnPassWhenArmed (the background queue) instead keys the enable to
	// the row's auto_enable_on_pass flag AT COMMIT TIME: the flag is the
	// import's persisted promise, and an admin's explicit disable revokes it
	// by clearing the flag — which a value-based status check could never see
	// when the disable changes no stored value.
	//
	// DisableOnFail takes effect when this commit's verdict is decisive and
	// not Passed — an unverified row must not stay listed as serving traffic.
	EnableOnPass             bool
	EnableOnPassWhenArmed    bool
	ExpectedManagementStatus int
	DisableOnFail            bool
	// ExpectedRowUpdatedAt is the row's updated_at as the prober read it
	// before going upstream. Both enable transitions additionally require it
	// to still hold at commit time: updated_at is the ONE column every writer
	// of this row bumps — including binaries from before this schema existed,
	// whose explicit disable cannot clear auto_enable_on_pass or advance the
	// probe token (it predates both columns). Without this guard a
	// mixed-version rollout lets such a disable be silently overridden by a
	// passing probe's enable. Any row write during the probe therefore
	// forfeits the enable; the verdict still lands, and the operator enables
	// the verified row by hand.
	ExpectedRowUpdatedAt time.Time
}

// CommitModelCandidateProbeResults persists a whole probe run, but only if the
// candidate still points at probedModelName — the mapping the probe actually
// tested — and still carries the probe-run id the caller read before probing
// (expectedProbeRunID, "" for a row never probed). The run's own probeRunID is
// written with the verdict, becoming the next probe's expected baseline.
//
// The name guard is what keeps a slow probe from landing on a configuration it
// never examined: probing takes seconds of upstream round trips, so a concurrent
// edit can retarget the row in the meantime, and an id-only write would then
// stamp the new target with the old target's verdict. The run-id guard closes
// the same window against OTHER PROBES: the background queue and manual retests
// (on any instance) can overlap on one row, and whichever commits second must
// see its guard miss rather than overwrite the fresher verdict — ids, unlike
// timestamps, never collide or order ambiguously, and a writer can recognize
// its own already-applied write by reading the id back. applied is false when
// either guard misses, which callers must treat as "discard this result"
// rather than as an error — whatever moved the row owns the outcome.
//
// Management transitions ride in the same statement (see CandidateProbeCommit)
// so a pass and its auto-enable are one atomic write.
func CommitModelCandidateProbeResults(db *gorm.DB, id uint, probedModelName, expectedProbeRunID, probeRunID string, c CandidateProbeCommit, now time.Time) (bool, error) {
	updates := map[string]interface{}{
		"last_test_result":      c.LastTestResult,
		"last_test_duration_ms": c.DurationMs,
		"last_tested_at":        now,
		"last_probe_run_id":     probeRunID,
		"updated_at":            now,
		// The stamp settles the probe debt: every commit writes an attempt
		// timestamp (verdict, abandonment note, or both), and a stamped row
		// is no longer "waiting for its probe" anywhere — recovery, the
		// worker's consumption gate and the torn-snapshot re-read all key on
		// that combination.
		"probe_owed": false,
	}
	if c.VerificationStatus != nil {
		updates["verification_status"] = *c.VerificationStatus
	}
	if c.SupportsStreaming != nil {
		updates["supports_streaming"] = *c.SupportsStreaming
	}
	if c.SupportsFunctionCalling != nil {
		updates["supports_function_calling"] = *c.SupportsFunctionCalling
	}
	if c.WriteLastTestError {
		updates["last_test_error"] = c.LastTestError
	}
	passed := c.VerificationStatus != nil && *c.VerificationStatus == model.ModelVerificationStatusPassed
	decisiveFail := c.VerificationStatus != nil && *c.VerificationStatus != model.ModelVerificationStatusPassed
	switch {
	case c.EnableOnPass && passed:
		// Conditional inside the row, not the predicate: a mid-probe status
		// flip must keep the verdict while losing only the enable. The
		// updated_at leg is the old-writer guard (see ExpectedRowUpdatedAt):
		// a value-preserving disable from a pre-schema binary moves neither
		// the status nor the token, only the row clock.
		updates["management_status"] = gorm.Expr(
			"CASE WHEN management_status = ? AND updated_at = ? THEN ? ELSE management_status END",
			c.ExpectedManagementStatus, c.ExpectedRowUpdatedAt, model.ModelCandidateStatusEnabled,
		)
	case c.EnableOnPassWhenArmed && passed:
		// The flag is read by the SAME statement (SET expressions see the
		// row's old values), so the enable reflects the promise as it stands
		// at write time — a disable that already revoked it wins, and the
		// verdict still lands either way. The alignment leg (updated_at still
		// equal to armed_at, both written together when the row was armed) is
		// the guard old binaries can trip: they cannot clear the flag, but
		// any write bumps updated_at — including one made BEFORE the worker
		// read its baseline, which a caller-supplied expectation could never
		// see.
		updates["management_status"] = gorm.Expr(
			"CASE WHEN auto_enable_on_pass AND armed_at IS NOT NULL AND updated_at = armed_at THEN ? ELSE management_status END",
			model.ModelCandidateStatusEnabled,
		)
	case c.DisableOnFail && decisiveFail:
		updates["management_status"] = model.ModelCandidateStatusDisabled
	}
	// How a pass settles the auto-enable promise depends on the commit mode.
	// The armed mode consumes it outright: an aligned row was just fulfilled,
	// and a MISALIGNED row was touched since arming by a writer that may have
	// been an old binary's explicit disable — the flag is revoked for good,
	// because leaving (or re-aligning) it would let the very next probe
	// reverse a disable that binary's admin already saw acknowledged.
	// Explicit-flow and verdict-only commits leave an unfulfilled promise
	// armed (their forfeits come from concurrent NEW-binary writes, which
	// clear the flag themselves when they mean disable) and consume it only
	// when the enable fired or the row is already on.
	// An armed-mode commit that did NOT pass must keep the promise usable
	// across rounds without erasing a revocation: a failing verdict bumps the
	// row clock, so an ALIGNED row re-aligns armed_at to the same write (the
	// worker's own verdict is not a revocation signal) — while a row that was
	// ALREADY misaligned was touched by someone else since arming, and the
	// promise is revoked rather than left as a dead flag a later write could
	// resurrect.
	if c.EnableOnPassWhenArmed && !passed {
		updates["auto_enable_on_pass"] = gorm.Expr(
			"CASE WHEN auto_enable_on_pass AND updated_at = armed_at THEN ? ELSE ? END", true, false,
		)
		updates["armed_at"] = gorm.Expr(
			"CASE WHEN auto_enable_on_pass AND updated_at = armed_at THEN ? ELSE armed_at END", now,
		)
	}
	if passed {
		alreadyEnabled := model.ModelCandidateStatusEnabled
		switch {
		case c.EnableOnPassWhenArmed:
			updates["auto_enable_on_pass"] = false
		case c.EnableOnPass:
			updates["auto_enable_on_pass"] = gorm.Expr(
				"CASE WHEN (management_status = ? AND updated_at = ?) OR management_status = ? THEN ? ELSE auto_enable_on_pass END",
				c.ExpectedManagementStatus, c.ExpectedRowUpdatedAt, alreadyEnabled, false,
			)
		default:
			// A verdict-only commit (a re-landed discarded verdict, a plain
			// confirmation) carries no enable of its own; the promise it could
			// not fulfill stays armed unless the row is already on.
			updates["auto_enable_on_pass"] = gorm.Expr(
				"CASE WHEN management_status = ? THEN ? ELSE auto_enable_on_pass END",
				alreadyEnabled, false,
			)
		}
	}
	result := db.Model(&model.ModelCandidate{}).
		Where("id = ? AND provider_model_name = ? AND last_probe_run_id = ?", id, probedModelName, expectedProbeRunID).
		Updates(updates)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// SwapModelCandidateSortOrder atomically swaps sort_order between
// candidateID and its immediate neighbor in the given direction, scoped to
// modelID (a candidate's route-chain position is only meaningful within
// its own model). Same intermediate-negative-value pattern
// as SwapProviderKeySortOrder to avoid momentarily violating
// UNIQUE(model_id, sort_order) mid-swap.
func SwapModelCandidateSortOrder(db *gorm.DB, modelID, candidateID uint, direction string) (bool, error) {
	var applied bool
	err := db.Transaction(func(tx *gorm.DB) error {
		var current model.ModelCandidate
		if err := tx.Select("id, sort_order").Where("id = ? AND model_id = ?", candidateID, modelID).First(&current).Error; err != nil {
			return err
		}

		var neighbor model.ModelCandidate
		var neighborErr error
		if direction == "up" {
			neighborErr = tx.Select("id, sort_order").Where("model_id = ? AND sort_order < ?", modelID, current.SortOrder).
				Order("sort_order DESC").Limit(1).First(&neighbor).Error
		} else {
			neighborErr = tx.Select("id, sort_order").Where("model_id = ? AND sort_order > ?", modelID, current.SortOrder).
				Order("sort_order ASC").Limit(1).First(&neighbor).Error
		}
		if errors.Is(neighborErr, gorm.ErrRecordNotFound) {
			applied = false
			return nil
		}
		if neighborErr != nil {
			return neighborErr
		}

		// UpdateColumn on purpose: reordering is pure presentation and must
		// not touch the row clock — Update would auto-bump updated_at, and
		// the auto-enable guard reads updated_at = armed_at, so reordering an
		// armed row mid-probe would silently forfeit its enable.
		const tempOrder = -1
		if err := tx.Model(&model.ModelCandidate{}).Where("id = ?", current.ID).UpdateColumn("sort_order", tempOrder).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ModelCandidate{}).Where("id = ?", neighbor.ID).UpdateColumn("sort_order", current.SortOrder).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ModelCandidate{}).Where("id = ?", current.ID).UpdateColumn("sort_order", neighbor.SortOrder).Error; err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}

func DeleteModelCandidate(db *gorm.DB, id uint) error {
	return db.Where("id = ?", id).Delete(&model.ModelCandidate{}).Error
}

// DeleteModelCascade removes a model together with every configuration row
// that references it — its provider candidates and the API-key allowlist
// entries, whose foreign keys would otherwise reject the models DELETE
// outright — and clears the vision-fallback setting when the deleted model
// was the configured describe model, so nothing left behind points at a row
// that no longer exists. Request logs are deliberately left alone: they
// carry the model NAME together with their own price snapshot, so per-model
// history and aggregates keep answering under the deleted name, and a
// same-name recreate simply continues them. Returns whether a model row
// actually matched; the whole cascade rolls back on any error.
func DeleteModelCascade(db *gorm.DB, id uint) (bool, error) {
	deleted := false
	err := db.Transaction(func(tx *gorm.DB) error {
		// The name is needed to match the vision-fallback setting; reading
		// the row inside the transaction also settles existence before
		// anything is removed, so a missing id deletes nothing at all.
		m, err := FindModelByID(tx, id)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if err := tx.Where("model_id = ?", id).Delete(&model.ModelCandidate{}).Error; err != nil {
			return err
		}
		if err := tx.Where("model_id = ?", id).Delete(&model.APIKeyModel{}).Error; err != nil {
			return err
		}
		if err := ClearVisionFallbackModel(tx, m.Name); err != nil {
			return err
		}
		res := tx.Where("id = ?", id).Delete(&model.Model{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected > 0
		return nil
	})
	return deleted, err
}

// CountModelCandidatesByModel reports how many provider candidates a model
// has, across management states — the impact preview's figure. The cascade
// delete removes disabled candidates exactly like enabled ones, so the count
// deliberately does not filter by status: reporting fewer than the delete
// removes would understate what the operator is about to lose.
func CountModelCandidatesByModel(db *gorm.DB, modelID uint) (int64, error) {
	var n int64
	err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", modelID).Count(&n).Error
	return n, err
}

// ListModelCandidatesByProviderID returns every candidate on one provider,
// across all models and management states — the reference list an impact
// preview starts from when the provider is about to be disabled.
func ListModelCandidatesByProviderID(db *gorm.DB, providerID uint) ([]model.ModelCandidate, error) {
	var candidates []model.ModelCandidate
	if err := db.Where("provider_id = ?", providerID).Order("model_id ASC, sort_order ASC").Find(&candidates).Error; err != nil {
		return nil, err
	}
	return candidates, nil
}

// ListModelsByIDs batch-fetches models by id (the same N+1 fix as
// ListModelCandidatesByModelIDs). Empty input returns nil without querying.
func ListModelsByIDs(db *gorm.DB, ids []uint) ([]model.Model, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var models []model.Model
	if err := db.Where("id IN ?", ids).Order("id ASC").Find(&models).Error; err != nil {
		return nil, err
	}
	return models, nil
}

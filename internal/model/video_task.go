package model

import "time"

// VideoTask is one accepted video generation job: the durable half of a
// create call. The submit request that created it is over the moment it
// returned a job id; everything after that — status, results, settlement —
// hangs off this row, which is why it carries its own snapshots (the
// caller's model name, the candidate's upstream name, the destination
// version the upstream task id belongs to) rather than joining rows that
// an edit could change under it.
//
// Status is the six-state machine the dialect layer maps onto the wire's
// four; transitions are one-way (see the videotask service), and terminal
// rows are never deleted — the row is the billing evidence, in the same
// spirit request_logs rows are kept forever.
type VideoTask struct {
	// ID is the caller-facing job id (vid_ + random), unguessable by
	// construction; ownership checks answer 404 rather than 403 so a
	// foreign id does not even confirm existence.
	ID string `gorm:"primaryKey;type:varchar(32)" json:"id"`
	// APIKeyID owns the task: the key that created it is the only key
	// that may see it. NULL on probe rows — a probe belongs to no key,
	// which is what keeps it out of every key's budget and every
	// key-scoped read: ownership filters, the in-flight reservation sum,
	// and the poll claim all match on api_key_id = ?, which a NULL can
	// never satisfy.
	APIKeyID *uint `gorm:"index" json:"api_key_id"`
	// Source is where the task came from. 'relay' is a routed caller
	// request — what every row was before the column existed, and what
	// the column's default keeps every such row reading as. 'probe' is a
	// submit the gateway itself made: a background probe's real render,
	// recorded so the vendor's bill has a row to be reconciled against.
	Source string `gorm:"type:varchar(20);not null;default:'relay'" json:"source"`
	// ModelID and ModelName snapshot the routing target as the caller
	// asked for it; CandidateID and ProviderModelName snapshot what was
	// actually submitted. An operator renaming or re-pointing either side
	// later must not rewrite history the settlement already priced.
	ModelID           uint   `gorm:"not null" json:"model_id"`
	ModelName         string `gorm:"type:varchar(200);not null;default:''" json:"model_name"`
	CandidateID       uint   `gorm:"not null" json:"candidate_id"`
	ProviderID        uint   `gorm:"index;not null" json:"provider_id"`
	ProviderModelName string `gorm:"type:varchar(200);not null;default:''" json:"provider_model_name"`
	// ProviderTaskID is the upstream's task identifier; querying it is
	// only meaningful against the destination recorded in
	// DestinationVersion (a provider address change strands every task id
	// the old destination issued — the change hook expires them).
	ProviderTaskID     string `gorm:"type:varchar(128);not null;default:''" json:"provider_task_id"`
	DestinationVersion int    `gorm:"not null;default:1" json:"destination_version"`
	// RequestID names the request_logs row this task's submit wrote, so
	// settlement can back-fill that row's cost minutes or days after the
	// request itself ended. Empty on tasks created before the column
	// existed — those settle without a projection, exactly as before.
	RequestID string `gorm:"type:varchar(64);not null;default:''" json:"request_id"`

	Status       string `gorm:"type:varchar(20);not null;default:'pending';index" json:"status"`
	ErrorCode    string `gorm:"type:varchar(50);not null;default:''" json:"error_code"`
	ErrorMessage string `gorm:"not null;default:''" json:"error_message"`

	// RequestSnapshot is the sanitized create body as the audit renderer
	// wrote it — shape without pixels.
	RequestSnapshot string `gorm:"not null;default:''" json:"request_snapshot"`
	// Size and Seconds are the request's pricing axes as the caller
	// phrased them (dialect spellings, defaults already applied).
	Size    string `gorm:"type:varchar(20);not null;default:''" json:"size"`
	Seconds int    `gorm:"not null;default:0" json:"seconds"`

	ResultURL string `gorm:"not null;default:''" json:"result_url"`
	// CoverURL is part of the querier contract because task dialects in
	// the survey set report one; the wan dialect does not, so the column
	// stays empty on this build's completed tasks.
	CoverURL string `gorm:"not null;default:''" json:"cover_url"`
	// UsageSeconds is the observed billable duration the upstream
	// reported (normalized by the querier); zero until completion.
	UsageSeconds int `gorm:"not null;default:0" json:"usage_seconds"`
	// UsageMS is that same observation at its native precision,
	// milliseconds, so a job the upstream reports as 5.5 seconds settles
	// on 5500 rather than a pre-rounded 5 or 6. NULL means the duration
	// was never observed — the row predates the column, or the upstream
	// reported none — which is a different fact from a zero-length job.
	// The rounded UsageSeconds stays the statistics/CSV projection; this
	// column is what money is computed from.
	UsageMS *int64 `gorm:"column:usage_ms" json:"usage_ms"`
	// UsageTokens is the token count a per-million-tokens video job
	// consumed, as the upstream's task query reported. NULL on per-second
	// rows and on rows whose usage was never observed.
	UsageTokens *int64 `gorm:"column:usage_tokens" json:"usage_tokens"`
	// UsageInputImages is the input-picture count one video family's
	// completion answers with — every picture the task took, first, last,
	// and reference frames summed — the figure the settlement's
	// input-image overage prices past the row's free quota. NULL when the
	// answer named no count, which is every family but the one that
	// meters its picture input.
	UsageInputImages *int64 `gorm:"column:usage_input_images" json:"usage_input_images"`
	// PricingSnapshot is the {billing_mode, resolution, unit_price} JSON
	// the task was priced with when it was submitted. Empty on unpriced
	// rows and rows created before the column — and empty reads as the
	// legacy "seconds × stored rate" settlement, never as a zero unit
	// price, so history settles the same way no matter when it completes.
	// A probe row's unit price is its candidate's PURCHASE price — a
	// probe is a cost the gateway paid, not a sale — when the probed
	// candidate row existed to price from; a probe of a not-yet-stored
	// mapping carries no snapshot and settles as cost unknown.
	PricingSnapshot string `gorm:"column:pricing_snapshot;type:text;not null;default:''" json:"pricing_snapshot"`
	// ServedModel is the upstream's own account of the model that actually
	// rendered the task, when its answer names one. NULL means never
	// stated. The poll's answer writes it, and the settlement reads it to
	// re-price a downgrade by the served model's own price table.
	ServedModel *string `gorm:"column:served_model" json:"served_model"`
	// ServedModelPriceFallback is the served-model pricing annotation:
	// true means the answer named a served model, but that model priced
	// nothing this row could use and the submit-time snapshot price stood
	// in — the settlement never stopping for the missing price. False
	// covers everything else: the served model's own price decided the
	// settlement, the answer named the model the submit already used, or
	// the answer named no model at all. A reconciliation query that wants
	// the fallback rows reads served_model IS NOT NULL AND
	// served_model_price_fallback — a normal same-name answer is FALSE
	// exactly like a no-downgrade row.
	ServedModelPriceFallback bool `gorm:"column:served_model_price_fallback;not null;default:false" json:"served_model_price_fallback"`
	// RemixedFromVideoID names the completed job this task extends, on
	// extension rows — the source the new film continues and the caller
	// paid for once already. NULL on every task born from its own submit,
	// which is the column's default and the wire's remixed_from_video_id
	// null.
	RemixedFromVideoID *string `gorm:"column:remixed_from_video_id;type:varchar(64)" json:"remixed_from_video_id"`
	// CallbackURL is the caller-supplied http(s) endpoint the gateway
	// notifies once — a signed POST, one best-effort attempt, no retry —
	// when the task first lands in a terminal state. Validated at submit
	// time (scheme http or https, at most 2048 characters) and stored
	// verbatim; NULL on every task that submitted without one, which is
	// the column's "no callback was asked for" and never an empty string.
	// Probe rows never carry one: the probe submit path passes no callback
	// URL, and the probe recorder drops whatever arrived.
	CallbackURL *string `gorm:"column:callback_url" json:"callback_url"`
	// ProviderKeyID identifies the provider credential a probe submitted
	// with, as its display suffix — the same last-four derivation
	// provider_keys.key_suffix carries, because a probe may run before the
	// credential is stored anywhere (a preview, a test-and-create) and the
	// tail is what an operator reconciles a vendor bill against. NULL
	// means nothing recorded yet — the state every relay row and every
	// pre-column row reads as; probe rows are the column's writers.
	ProviderKeyID *string `gorm:"column:provider_key_id" json:"provider_key_id"`

	// EstimatedMicros is the exact upper bound known at submit time
	// (seconds × snapshot sell price): the budget gate sums it over
	// unfinished tasks. Billed/BilledMicros are the settlement's, written
	// once under the billed compare-and-set. All three are the settlement
	// ticket's to write — the columns land with the task domain so the
	// row's shape is stable from the first migration, and stay zero until
	// that ticket wires pricing into the submit path.
	EstimatedMicros int64 `gorm:"not null;default:0" json:"estimated_micros"`
	Billed          bool  `gorm:"not null;default:false" json:"billed"`
	BilledMicros    int64 `gorm:"not null;default:0" json:"billed_micros"`

	// ExpiresAt is the zombie horizon: the time after which the upstream
	// window is assumed closed and a non-terminal task may be expired
	// without another query. Not the asset-URL expiry the wire's
	// expires_at reports — that is the upstream result URL's own clock.
	ExpiresAt *time.Time `gorm:"index" json:"expires_at"`
	// LastPolledAt throttles and audits the lazy poll path.
	LastPolledAt *time.Time `json:"last_polled_at"`

	UpstreamSubmittedAt time.Time  `gorm:"not null" json:"upstream_submitted_at"`
	UpstreamCompletedAt *time.Time `json:"upstream_completed_at"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// The task state machine. The spellings match the dialect layer's
// wire-mapping inputs one for one (internal/protocols/videos); the
// equality is pinned by the videotask service's tests rather than a
// package dependency, so the model layer keeps importing nothing.
const (
	VideoTaskPending    = "pending"
	VideoTaskProcessing = "processing"
	VideoTaskCompleted  = "completed"
	VideoTaskFailed     = "failed"
	VideoTaskCancelled  = "cancelled"
	VideoTaskExpired    = "expired"
)

// VideoTaskTerminal reports whether a status is one the state machine
// never leaves. A terminal task is not polled again and is not deleted.
func VideoTaskTerminal(status string) bool {
	switch status {
	case VideoTaskCompleted, VideoTaskFailed, VideoTaskCancelled, VideoTaskExpired:
		return true
	}
	return false
}

func (VideoTask) TableName() string { return "video_tasks" }

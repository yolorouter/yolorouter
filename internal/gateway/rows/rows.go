// Package rows is the kernel's own vocabulary: the row shapes it
// actually consumes, with no dependency on any deployment's model or
// repository package. The kernel's Store answers in these shapes; a
// deployment converts from its own storage once, at assembly time.
//
// The field sets are exactly what the kernel reads (plus identity
// fields), nothing more: a field no kernel code touches does not belong
// here, because every field here is a promise every deployment's
// adapter must keep.
package rows

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Provider is the routing-relevant face of a provider row.
type Provider struct {
	ID                 uint
	Name               string
	ProviderType       string
	BaseURL            string
	ProtocolEndpoints  string
	ManagementStatus   int
	DestinationVersion int
	// ProxyMode / ProxyURL are the provider's outbound-proxy stance in the
	// stored spellings ("" inherit, "off", "custom"; URL used by "custom").
	// The kernel reads them for one purpose: stamping the dispatch's request
	// context (WithUpstreamProxyStance) so the deployment's proxy resolver
	// can send this provider's traffic through this provider's proxy.
	ProxyMode string
	ProxyURL  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProviderKey is one dispatchable credential as the walk sees it. The
// generation pair (ConfigVersion, TestGeneration) drives the bench's
// era rules; EncryptedKey is the ciphertext the kernel decrypts through
// its SecretBox.
type ProviderKey struct {
	ID           uint
	ProviderID   uint
	Label        string
	EncryptedKey string
	KeyPrefix    string
	TestModel    string
	SortOrder    int
	// ManagementStatus / VerificationStatus are int-coded exactly as the
	// deployment stores them; the kernel only compares against the
	// *StatusEnabled / VerificationStatusPassed constants below.
	ManagementStatus   int
	VerificationStatus int
	// AuthorizedDestinationVersion is the provider destination version
	// this key was last verified against; a mismatch retires the key.
	AuthorizedDestinationVersion int
	ConfigVersion                int
	TestGeneration               int
	CreatedAt                    time.Time
	UpdatedAt                    time.Time
}

// ModelCandidate is one routable mapping with its pricing snapshot.
// Provider is preloaded by the listing store call — the walk reads
// provider facts off the candidate without a second query.
type ModelCandidate struct {
	ID                uint
	ModelID           uint
	ProviderID        uint
	ProviderModelName string
	Provider          *Provider
	InputPrice        float64
	OutputPrice       float64
	CacheWritePrice   *float64
	CacheReadPrice    *float64
	MaxOutput         int
	BillingMode       string
	// ImagePricingTiers / VideoPricingTiers are the stored JSON tables,
	// parsed leniently through the Parse helpers below when the billing
	// mode names them.
	ImagePricingTiers string
	VideoPricingTiers string
	// AudioUnitPrice is per-million-characters; nil is unpriced, which is
	// deliberately not the same as free.
	AudioUnitPrice          *float64
	SupportsStreaming       *bool
	SupportsFunctionCalling *bool
	ManagementStatus        int
	VerificationStatus      int
	SortOrder               int
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// Model is the model row's routing face.
type Model struct {
	ID               uint
	Name             string
	ManagementStatus int
	SchedulingMode   SchedulingMode
	// SupportsImageInput is the deprecated vision mirror the vision-fallback
	// hot path still reads; the row converter keeps it derived from the
	// modality array until that path moves.
	SupportsImageInput *bool
	// ContextLength is the admin's declared context window in tokens, nil =
	// undeclared. The context-limit precheck is its only reader; undeclared
	// never blocks.
	ContextLength *int
	// Temperature is the admin's declared recommended default temperature,
	// nil = undeclared. The model-capability temperature policy is its only
	// reader; undeclared never injects. Despite the name it is model
	// metadata, distinct from the per-request temperature callers send.
	Temperature *float64
	// SupportsTools is the admin's tri-state declaration that the model can
	// be called with tools, nil = undeclared. The strict entry refusal is
	// its only reader; undeclared and true never refuse.
	SupportsTools *bool
	// SupportsReasoning is the admin's tri-state declaration that the model
	// produces reasoning output, nil = undeclared. The strict entry refusal
	// reads it once against the addressed model, and the egress reasoning
	// clear reads the value stamped on each landing candidate; undeclared
	// never refuses and never strips.
	SupportsReasoning *bool
	OutputModalities  string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// APIKey is the caller credential's face: quota switches, budget axes,
// and the per-key overrides capabilities read.
type APIKey struct {
	ID                                uint
	UserID                            uint
	Status                            int
	ExpiresAt                         *time.Time
	RPMLimit                          *int
	TPMLimit                          *int
	ConcurrencyLimit                  *int
	AllowAllModels                    bool
	BudgetLimitMicros                 *int64
	BudgetSpentMicros                 int64
	CustomSystemPromptEnabledOverride bool
	CustomSystemPromptEnabled         bool
	CustomSystemPrompt                string
	CompressEnabledOverride           bool
	CompressEnabled                   bool
	KeyHash                           string
	KeyPrefix                         string
	// EncryptedKey is the AES-GCM ciphertext of the key's own plaintext —
	// the copy the callback notification's signature is computed from, so
	// the secret a caller verifies the POST with is the key they called
	// with. Empty on pre-encrypted-storage keys, whose plaintext survives
	// nowhere and whose tasks therefore notify nothing (one logged
	// failure, no retry — the poll stays the fallback).
	EncryptedKey string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// VideoTask is the asynchronous job resource the video modality creates
// and the poll side renders.
type VideoTask struct {
	ID string
	// APIKeyID owns the task; zero reads as "belongs to no key" — the
	// probe rows, whose ownership fields are the probe's own arguments
	// and which no key-scoped read may ever match. The stored column is
	// NULL for those; this vocabulary keeps the plain word so the
	// ownership arithmetic never changes shape.
	APIKeyID           uint
	ModelID            uint
	ModelName          string
	CandidateID        uint
	ProviderID         uint
	ProviderModelName  string
	ProviderTaskID     string
	DestinationVersion int
	RequestID          string
	Status             string
	ErrorCode          string
	ErrorMessage       string
	RequestSnapshot    string
	Size               string
	Seconds            int
	ResultURL          string
	CoverURL           string
	UsageSeconds       int
	// Source is where the task came from: 'relay' is a routed caller
	// request (every row's historical default), 'probe' a submit the
	// gateway itself made and now records as billing evidence.
	Source string
	// ProviderKeyID is the display suffix of the provider credential a
	// probe submitted with; empty on relay rows for now.
	ProviderKeyID string
	// UsageMs and UsageTokens are the observed-usage columns written at
	// completion: the duration the upstream reported a completed job by,
	// at the precision it reported (NULL when nothing was observed), and
	// the token count a token-priced job consumed.
	UsageMs *int64
	// UsageInputImages is the input-picture count one family's completion
	// answers with — every picture the task took, first, last, and
	// reference frames summed — the figure the settlement's input-image
	// overage reads. NULL on rows whose answer named no count, which is
	// every dialect but the one that meters its picture input.
	UsageInputImages *int64
	// PricingSnapshot is the {billing_mode, resolution, unit_price} JSON
	// the submit priced the task with. Empty on unpriced rows and rows
	// created before the column — and empty reads as the legacy
	// "seconds × stored rate" settlement, never as a zero unit price.
	PricingSnapshot string
	// RemixedFromVideoID names the completed job this task extends, on
	// extension rows; empty on every task born from its own submit — the
	// column's default, and the wire's remixed_from_video_id null.
	RemixedFromVideoID string
	// CallbackURL is the endpoint the gateway notifies once — a signed
	// POST, one best-effort attempt, no retry — when the task first lands
	// in a terminal state. Empty on every task that submitted without
	// one: empty is the column's "no callback was asked for", never an
	// URL of its own. Extension rows never inherit their source's value —
	// an extension is its own submit, and a caller that wants its
	// continuation announced names an endpoint on the extension ask's
	// sibling submit.
	CallbackURL string
	// ServedModel is the upstream's own account of the model that
	// actually rendered the task, when its answer names one (nil = never
	// stated). The settlement's served-model repricing reads it.
	ServedModel *string
	// ServedModelPriceFallback says the answer named a served model, but
	// that model priced nothing the row could use and the submit-time
	// snapshot price stood in. False covers everything else: the served
	// model's own price decided the settlement, the answer named the
	// model the submit already used, or the answer named no model.
	ServedModelPriceFallback bool
	UsageTokens              *int64
	EstimatedMicros          int64
	Billed                   bool
	BilledMicros             int64
	ExpiresAt                *time.Time
	LastPolledAt             *time.Time
	UpstreamSubmittedAt      time.Time
	UpstreamCompletedAt      *time.Time
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

// Status and vocabulary constants — the values are the persisted
// spellings; the kernel compares against these only.
const (
	ModelStatusEnabled            = 1
	ModelCandidateStatusEnabled   = 1
	ModelVerificationStatusPassed = 1
	VerificationStatusPassed      = 1
	ProviderStatusEnabled         = 1
	ProviderKeyStatusEnabled      = 1
	APIKeyStatusRevoked           = 2

	APIKeyStatusActive              = 1
	VerificationStatusFailed        = 2
	ModelVerificationStatusUntested = 0
	ModelVerificationStatusFailed   = 2
	ProviderStatusDisabled          = 2
	ProviderKeyStatusDisabled       = 2
	ModelStatusDisabled             = 2
	ModelCandidateStatusDisabled    = 2

	BillingModeToken      = "token"
	BillingModeImage      = "image"
	BillingModeVideo      = "video"
	BillingModeAudio      = "audio"
	BillingModeVideoToken = "video_token"

	MeterRequests = "requests"
	MeterTokens   = "tokens"

	VideoTaskPending    = "pending"
	VideoTaskProcessing = "processing"
	VideoTaskCompleted  = "completed"
	VideoTaskFailed     = "failed"
	VideoTaskExpired    = "expired"
	VideoTaskCancelled  = "cancelled"

	// VideoTaskSourceRelay is a task a routed caller request created —
	// the historical kind, and the stored default. VideoTaskSourceProbe
	// is a task the gateway's own probe submitted, recorded so a real,
	// vendor-billed render has a row to be reconciled against.
	VideoTaskSourceRelay = "relay"
	VideoTaskSourceProbe = "probe"

	RequestLogSourceVisionFallback = "vision_fallback"
	RequestLogSourcePlayground     = "playground"
	// RequestLogSourceVideoExtension marks a request_logs row that records
	// one video extension action — the audit shape the cancel rows keep,
	// for the submit-shaped action that continues a completed job's film.
	// The extension task's own row carries the same request id, so its
	// settlement projects onto this row like any submit's does.
	RequestLogSourceVideoExtension = "video_extension"

	OutputModalityText  = "text"
	OutputModalityImage = "image"
	OutputModalityVideo = "video"
	OutputModalityAudio = "audio"
)

// SchedulingMode decides how the candidate chain picks its first
// candidate; empty reads as failover.
type SchedulingMode string

const (
	ModelSchedulingModeFailover SchedulingMode = "failover"
	ModelSchedulingModeBalanced SchedulingMode = "balanced"
)

func (m SchedulingMode) Normalized() SchedulingMode {
	if m == "" {
		return ModelSchedulingModeFailover
	}
	return m
}

func (m Model) IsBalanced() bool {
	return m.SchedulingMode.Normalized() == ModelSchedulingModeBalanced
}

func (m Model) ServesOutputModality(modality string) bool {
	for _, id := range m.OutputModalityList() {
		if id == modality {
			return true
		}
	}
	return false
}

func (m Model) OutputModalityList() []string {
	raw := strings.TrimSpace(m.OutputModalities)
	if raw == "" {
		return []string{OutputModalityText}
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil || len(list) == 0 {
		return []string{OutputModalityText}
	}
	return list
}

// ImagePricingTier is one rung of the per-image price table.
type ImagePricingTier struct {
	Quality string  `json:"quality"`
	Size    string  `json:"size"`
	Price   float64 `json:"price"`
}

// ImagePricingTiers is the per-image price table; DefaultPrice prices a
// request that matches no tier (absent is unpriced, not free).
type ImagePricingTiers struct {
	Mode         string             `json:"mode"`
	Tiers        []ImagePricingTier `json:"tiers"`
	DefaultPrice *float64           `json:"default_price,omitempty"`
}

const PerImageMode = "per_image"

// ParseImagePricingTiers reads the stored declaration leniently: empty
// or malformed reads as no table, pricing nothing.
func ParseImagePricingTiers(raw string) *ImagePricingTiers {
	if raw == "" {
		return nil
	}
	var tiers ImagePricingTiers
	if err := json.Unmarshal([]byte(raw), &tiers); err != nil {
		return nil
	}
	if tiers.Mode == "" {
		tiers.Mode = PerImageMode
	}
	return &tiers
}

// normalizeVideoTierName folds a tier name (or a request's resolution)
// into the comparison form: surrounding whitespace stripped, case
// folded, so a table written in a vendor's lowercase dialect still
// prices what it names. The stored spelling is never rewritten by this —
// it is only the matching key. The names it can produce are the closed
// set the save-time vocabulary admits (480P, 720P, 1080P, 4K), written
// once there and matched by shape here.
func normalizeVideoTierName(name string) string {
	return strings.ToUpper(strings.TrimSpace(name))
}

// VideoPricingTier is one rung of the tier price table, shared by the
// per-second and per-million-tokens video billing modes. An empty
// Resolution is the generic tier: what a request prices at when its
// resolution matches no named tier. A non-empty Resolution must spell a
// standard tier name (case- and whitespace-insensitive at save time,
// stored as written).
type VideoPricingTier struct {
	Resolution    string  `json:"resolution"`
	PurchasePrice float64 `json:"purchase_price"`
	SellPrice     float64 `json:"sell_price"`
	// The optional input-video column: what a request that carries a
	// reference video (or extends one) prices at; unset falls back to
	// the base rung of the same tier.
	InputVideoPurchasePrice *float64 `json:"input_video_purchase_price,omitempty"`
	InputVideoSellPrice     *float64 `json:"input_video_sell_price,omitempty"`
}

// VideoPricingTiers is a candidate's tier video price table.
type VideoPricingTiers struct {
	Tiers []VideoPricingTier `json:"tiers"`
}

// ParseVideoPricingTiers reads the stored declaration leniently.
func ParseVideoPricingTiers(raw string) *VideoPricingTiers {
	if raw == "" {
		return nil
	}
	var tiers VideoPricingTiers
	if err := json.Unmarshal([]byte(raw), &tiers); err != nil {
		return nil
	}
	return &tiers
}

// NormalizeBillingMode maps a stored or submitted mode onto the
// vocabulary: empty and unknown become token, the historical default.
func NormalizeBillingMode(mode string) string {
	switch mode {
	case BillingModeImage, BillingModeVideo, BillingModeAudio, BillingModeVideoToken:
		return mode
	default:
		return BillingModeToken
	}
}

// ErrVideoTaskNotFound is the sentinel for a job resource lookup that
// matched no row (or no row the caller owns).
var ErrVideoTaskNotFound = errors.New("video task not found")

// ErrVideoTaskTerminal is the sentinel for a cancel aimed at a task the
// state machine has already finished: a request-shaped refusal, the ask
// arrived too late to mean anything.
var ErrVideoTaskTerminal = errors.New("video task is already terminal")

// ErrCancelUnsupported is the sentinel for a cancel aimed at a task
// whose upstream speaks a dialect that documents no cancel route:
// refused locally, before any upstream is dialled.
var ErrCancelUnsupported = errors.New("the upstream for this task does not support cancellation")

// VideoCancelVerdict is what one cancel call did, the kernel-vocabulary
// twin of the state machine's own verdict: the caller maps it onto its
// status vocabulary, the adapters map the words across.
type VideoCancelVerdict int

const (
	// VideoCancelVerdictNone rides every error return: no verdict was
	// reached, the error says why.
	VideoCancelVerdictNone VideoCancelVerdict = iota
	// VideoCancelVerdictCancelled: the upstream accepted the cancellation
	// and the row now stands cancelled, unbilled.
	VideoCancelVerdictCancelled
	// VideoCancelVerdictUpstreamTerminal: the upstream had already
	// finished the task; the fresh answer landed on the row (a completion
	// settled, a failure recorded) and the task can no longer be
	// cancelled.
	VideoCancelVerdictUpstreamTerminal
	// VideoCancelVerdictUpstreamRunning: the upstream is already
	// rendering; nothing was dialled and nothing changed.
	VideoCancelVerdictUpstreamRunning
	// VideoCancelVerdictUpstreamUnknown: the upstream could not be asked
	// or would not confirm; nothing changed and nothing accelerated.
	VideoCancelVerdictUpstreamUnknown
)

// VideoCancelAudit is one cancel action's audit entry: the caller's own
// request id, the key that asked, the model the task renders, the HTTP
// answer it got, a stable outcome word for the non-successes, and the
// one sentence that says what happened to which task. The store turns
// it into the request-log row the audit views read.
type VideoCancelAudit struct {
	RequestID  string
	APIKeyID   uint
	ModelName  string
	StatusCode int
	// Path is the cancel request's own URL path, the same column every
	// request-log row carries.
	Path string
	// FailReason is the stable outcome word on every answer that is not a
	// cancellation; empty on a success.
	FailReason string
	// Detail is the human-readable sentence: what was decided about which
	// task, and why.
	Detail string
}

// VideoExtensionAudit is one extension action's audit entry: the same
// shape the cancel audit carries, for the submit-shaped action that
// continues a completed job's film. Unlike a cancel row it does carry a
// bill — the extension task's own row names the same request id, so its
// settlement projects onto the request-log row this becomes.
type VideoExtensionAudit struct {
	RequestID  string
	APIKeyID   uint
	ModelName  string
	StatusCode int
	// Path is the extension request's own URL path, the same column every
	// request-log row carries.
	Path string
	// FailReason is the stable outcome word on every answer that is not a
	// new extension job; empty on a success.
	FailReason string
	// Detail is the human-readable sentence: what was decided about which
	// task, and why.
	Detail string
}

// VideoCallbackAudit is one callback notification's audit entry — the
// same request-log shape the cancel and extension rows take, for the
// gateway's own outbound POST: the notification the gateway fires to the
// endpoint a submit named, once, when the task first landed terminal.
// There is no inbound request behind this row — it mints its own request
// id — and it never carries a bill.
type VideoCallbackAudit struct {
	RequestID string
	APIKeyID  uint
	ModelName string
	// StatusCode is the receiver's answer status when one arrived (a
	// success and a non-2xx refusal alike); zero when the POST never
	// earned an answer (a transport failure, an unsignable task).
	StatusCode int
	// Path is the notification's target host — the callback URL's
	// host:port, the "where did this row's POST go" fact an operator
	// filters the audit view by. A callback row has no URL path of its
	// own; the host is what the delivery outcome is about.
	Path string
	// FailReason is the stable outcome word on every delivery that did
	// not end in a 2xx answer; empty on a delivered notification.
	FailReason string
	// Detail is the human-readable sentence: which task, which host, what
	// the attempt came to.
	Detail string
}

// ExtensionAsk is one extension call, normalized: the prompt that
// continues the source film, the segment seconds the caller asked for,
// and the request id the action's audit row rides under (the extension
// task's own row carries it too, so its settlement projects onto that
// row like any submit's does).
type ExtensionAsk struct {
	Prompt    string
	Seconds   int
	RequestID string
}

// ExtensionSubmission is what one extension submit earned: the upstream's
// task id for the new job, and the destination that issued it — the
// version the new task row records, since the submit dialed the
// provider's current destination whatever destination issued the source.
type ExtensionSubmission struct {
	ProviderTaskID     string
	DestinationVersion int
}

// ExtensionRefusal says the source task cannot be extended, and why — the
// sentence the caller's 400 carries. One type rather than a constellation
// of sentinels, because each of the source checks refuses with its own
// reason and there is exactly one HTTP answer for all of them.
type ExtensionRefusal struct {
	Message string
}

func (e *ExtensionRefusal) Error() string { return e.Message }

// ErrExtenderUnavailable says the extension ask cannot be served because
// no submitter for the pinned dialect is wired: the task domain judged
// the source and pinned the mapping, and the dial that would follow has
// no implementation behind it.
var ErrExtenderUnavailable = errors.New("no video extension submitter is wired")

// ErrExtensionSubmitFailed wraps the pinned submit dial's own failures —
// a transport error, a non-200 refusal, a business refusal inside a 200 —
// so the extension route can answer the upstream-facing failures (502,
// audited) differently from the store failures around them (500, nothing
// decided, no audit).
var ErrExtensionSubmitFailed = errors.New("the extension submit did not go through")

// ErrNotFound is the store-wide sentinel for a lookup that matched no
// row; deployments translate their own not-found errors into it.
var ErrNotFound = errors.New("not found")

// Price sources a resolved per-image price can be attributed to.
const (
	PriceSourceTier    = "tier"
	PriceSourceDefault = "default"
)

// ResolvePrice matches a request's quality and size against the table:
// empty tier axes are wildcards, an explicit match wins over the
// default, and no match at all is unpriced (ok=false).
func (t *ImagePricingTiers) ResolvePrice(quality, size string) (price float64, source string, ok bool) {
	if t == nil {
		return 0, "", false
	}
	for _, tier := range t.Tiers {
		if tier.Quality != "" && tier.Quality != quality {
			continue
		}
		if tier.Size != "" && normalizeSizeAxis(tier.Size) != normalizeSizeAxis(size) {
			continue
		}
		return tier.Price, PriceSourceTier, true
	}
	if t.DefaultPrice != nil {
		return *t.DefaultPrice, PriceSourceDefault, true
	}
	return 0, "", false
}

func normalizeSizeAxis(size string) string {
	return strings.ReplaceAll(strings.ReplaceAll(size, "x", "*"), "X", "*")
}

// ResolveSellPrice matches a resolution against the tier table under the
// same fold the save-time check applies — surrounding whitespace trimmed,
// case insensitive — so a table spelled in a vendor dialect prices what
// it names; the stored spelling itself is never rewritten. An empty tier
// resolution is the wildcard. First match wins, so a table that lists the
// wildcard before a named tier has decided what it wants.
func (t *VideoPricingTiers) ResolveSellPrice(resolution string) (price float64, ok bool) {
	tier, ok := t.resolveTier(resolution)
	if !ok {
		return 0, false
	}
	return tier.SellPrice, true
}

// ResolveSellPriceForInput is ResolveSellPrice's input-video column:
// the same match and fold, but a tier that declares the column prices a
// request carrying an input video on it — the vendor's own table bills
// those requests on a column of their own. A tier without a column
// answers its base price, so a table stored before the column existed
// prices those requests exactly as it always did.
func (t *VideoPricingTiers) ResolveSellPriceForInput(resolution string) (price float64, ok bool) {
	tier, ok := t.resolveTier(resolution)
	if !ok {
		return 0, false
	}
	if tier.InputVideoSellPrice != nil {
		return *tier.InputVideoSellPrice, true
	}
	return tier.SellPrice, true
}

// ResolvePurchasePriceForInput is the cost-side twin of
// ResolveSellPriceForInput.
func (t *VideoPricingTiers) ResolvePurchasePriceForInput(resolution string) (price float64, ok bool) {
	tier, ok := t.resolveTier(resolution)
	if !ok {
		return 0, false
	}
	if tier.InputVideoPurchasePrice != nil {
		return *tier.InputVideoPurchasePrice, true
	}
	return tier.PurchasePrice, true
}

// resolveTier answers the tier one resolution prices at, under the same
// fold the save-time check applies. An empty tier resolution is the
// wildcard; first match wins.
func (t *VideoPricingTiers) resolveTier(resolution string) (*VideoPricingTier, bool) {
	if t == nil {
		return nil, false
	}
	for i := range t.Tiers {
		tier := &t.Tiers[i]
		if tier.Resolution == "" {
			return tier, true
		}
		if normalizeVideoTierName(tier.Resolution) == normalizeVideoTierName(resolution) {
			return tier, true
		}
	}
	return nil, false
}

// ResolvePurchasePrice is ResolveSellPrice's cost-side twin: the same
// table, the same fold, the same first-match-wins — read for what the
// gateway PAYS the vendor instead of what it charges the caller. The
// probe rows read this side: a probe is a cost the gateway paid, and its
// task row settles on that cost.
func (t *VideoPricingTiers) ResolvePurchasePrice(resolution string) (price float64, ok bool) {
	tier, ok := t.resolveTier(resolution)
	if !ok {
		return 0, false
	}
	return tier.PurchasePrice, true
}

// QueryResult is one poll of an upstream video task: the raw verdict
// the task domain folds into its state machine.
type QueryResult struct {
	Status       string
	ResultURL    string
	CoverURL     string
	UsageSeconds int
	// UsageMs is the observed duration at the precision the upstream
	// reported (nil when unobserved); CompletionTokens is the token count
	// a token-priced completion reports. The task domain writes them to
	// the row's usage_ms and usage_tokens columns on completion.
	UsageMs          *int64
	CompletionTokens *int64
	// ServedModel is the model the upstream named as the one that actually
	// rendered the task (nil when the answer named none) — the handle the
	// settlement's served-model repricing reads. Only the DashScope
	// documents define the field, and only that dialect's adapter fills it.
	// InputImageCount is the input-picture count the one picture-metering
	// family's completion answers with (nil when the answer named none) —
	// the figure the settlement's input-image overage reads.
	ServedModel     *string
	InputImageCount *int64
	ErrorCode       string
	ErrorMessage    string
}

// BudgetExceededError says a submit would push its key past the budget
// limit, and by how much — the numbers the caller is told, computed from
// the same reads the gate made.
type BudgetExceededError struct {
	Limit    int64
	Spent    int64
	InFlight int64
	Ask      int64
}

func (e *BudgetExceededError) Error() string {
	return fmt.Sprintf("video budget exceeded: limit %d, spent %d, in-flight %d, this task %d", e.Limit, e.Spent, e.InFlight, e.Ask)
}

// PricingOverflowError says the submit's reservation cannot be held by
// the money column — the unit price times the asked seconds, or the
// tier-ceiling token estimate, lands past what int64 micros represent.
// The submit is refused at the door instead of reserving nothing for a
// bill that can never be represented.
type PricingOverflowError struct {
	UnitPrice float64
	Seconds   int
}

func (e *PricingOverflowError) Error() string {
	return fmt.Sprintf("video pricing overflow: the price this task carries (unit price %g over %d seconds) is beyond the largest amount the money column can hold", e.UnitPrice, e.Seconds)
}

// microsPerYuan is the micro-yuan per yuan fixed point the video money
// columns price in — the same 1:1,000,000 the settlement's conversions
// use.
const microsPerYuan = 1_000_000

// tierCeilingPixels is the largest total pixel count each resolution
// tier's documented aspect cells reach — the widest cell of the tier's
// table (21:9 or 4:3, whichever that tier tops out at). The token
// estimate runs on the ceiling so the reservation bounds every aspect a
// submit in this tier can render, not just the commonest one.
var tierCeilingPixels = map[string]int{
	"480P":  992 * 432,   // 428,544 — the 21:9 cell
	"720P":  1112 * 834,  // 927,408 — the 4:3 cell
	"1080P": 2206 * 946,  // 2,086,876 — the 21:9 cell
	"4K":    3326 * 2494, // 8,295,044 — the 4:3 cell
}

// tokenBillingFrameRate is the frame rate the vendors' token-estimate
// formula multiplies duration by: every frame of the rendered clip is one
// width-by-height sample, and 24 frames a second is the rate the formula
// documents.
const tokenBillingFrameRate = 24

// tokenReserveMargin is the tenth again the reservation adds on top of the
// token estimate: the estimate runs at the tier's widest pixel cell, and a
// clip the upstream renders near that ceiling can still land the vendor's
// own count slightly above the formula's, so the reservation carries
// headroom. An actual spend past the reservation is billed as observed,
// never clipped to it.
const tokenReserveMargin = 1.1

// maxRepresentableMicros is the first whole amount of micros an int64
// cannot hold. Every float below it converts the same way on every
// platform.
var maxRepresentableMicros = float64(uint64(1) << 63)

// ReserveMicros is the video submit's reservation upper bound — the one
// formula, judged once, that every overflow caller shares: per-second
// rows reserve exactly seconds × unit (that bill is computable at submit
// to the micro), and token rows reserve the vendors' own token-estimate
// formula — floor(pixels × seconds × frames ÷ 1024) at the tier's pixel
// ceiling — priced and margined. The answer reports whether the estimate
// fits the money column at all: one that does not would reserve a zero
// hold — not a wrapped negative that would pass the budget gate and
// credit the key's in-flight sum — and the submit-time gates turn the
// report into a refusal.
func ReserveMicros(billingMode, resolutionTier string, unitPrice float64, seconds int) (int64, bool) {
	if seconds <= 0 {
		return 0, true
	}
	switch billingMode {
	case BillingModeVideo:
		return microsRepresentable(math.Round(unitPrice*microsPerYuan) * float64(seconds))
	case BillingModeVideoToken:
		pixels, ok := tierCeilingPixels[resolutionTier]
		if !ok {
			return 0, true
		}
		// The product is computed in 64-bit integers before the conversion —
		// a 32-bit int would overflow the wide tiers — and dividing by 1024
		// is exact in binary floating point, so the floor never wobbles on
		// rounding.
		tokens := math.Floor(float64(int64(pixels)*int64(seconds)*tokenBillingFrameRate) / 1024)
		return microsRepresentable(math.Round(tokens * unitPrice * tokenReserveMargin))
	}
	return 0, true
}

// microsRepresentable converts an amount of micros into the integer the
// money columns hold. An amount the column cannot hold — negative, NaN,
// infinite, or at or past the int64 ceiling — reports false instead of
// converting: Go leaves an out-of-range float-to-integer conversion
// undefined, and what it produces differs by platform (amd64 yields the
// most negative value, arm64 saturates), so no caller may read the
// conversion's own result as the overflow signal.
func microsRepresentable(amount float64) (int64, bool) {
	if !(amount >= 0 && amount < maxRepresentableMicros) {
		return 0, false
	}
	return int64(amount), true
}

// VideoTaskTerminal reports whether a status is one the state machine
// never moves out of; only terminal rows may settle.
func VideoTaskTerminal(status string) bool {
	switch status {
	case VideoTaskCompleted, VideoTaskFailed, VideoTaskCancelled, VideoTaskExpired:
		return true
	}
	return false
}

// MarshalVideoPricingTiers writes the stored declaration; empty tiers
// marshal to the empty string, which parses back as no table.
func MarshalVideoPricingTiers(t *VideoPricingTiers) (string, error) {
	if t == nil || len(t.Tiers) == 0 {
		return "", nil
	}
	b, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// MarshalImagePricingTiers writes the stored declaration.
func MarshalImagePricingTiers(t *ImagePricingTiers) (string, error) {
	if t == nil || len(t.Tiers) == 0 && t.DefaultPrice == nil {
		return "", nil
	}
	b, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

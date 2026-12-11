// Package videotask owns the video task state machine: who may flip a
// task's status, when a poll is due, and what a provider change does to
// tasks still in flight. The submit path creates a row and returns; every
// later observation — the caller's poll, the reaper's sweep — goes through
// here, so the one-way rules have one home.
package videotask

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/pkg/logger"

	"go.uber.org/zap"
)

// Querier is how the service asks an upstream about one task. The real
// implementation speaks the provider's native task dialect (submit-then-
// poll); the interface exists so the state machine is testable and
// dialect-agnostic. A Querier receives the task's own snapshots — its
// provider, its destination version, its upstream task id — and answers
// in the normalized vocabulary; mapping vendor spellings (including a
// vendor's "unknown task" onto expiry) is the implementation's job.
type Querier interface {
	QueryTask(ctx context.Context, task rows.VideoTask) (QueryResult, error)
}

// Canceler is the optional second face a querier may carry: the dialects
// that document a cancel route answer it, and the state machine leans on
// it only when a caller asks for a cancellation. CancelsTask answers
// whether the task's own upstream speaks such a dialect at all — a false
// is a local verdict, reached without dialling anything. CancelTask asks
// the upstream to cancel the task; a returned error means the upstream
// did not confirm the cancellation, never that the task failed.
type Canceler interface {
	CancelsTask(ctx context.Context, task rows.VideoTask) bool
	CancelTask(ctx context.Context, task rows.VideoTask) error
}

// Extender is the optional third face a querier may carry: the submit
// half of an extension, driven by the caller that holds the source task's
// own dialect and credentials. SubmitExtension sends the extension ask to
// the source task's own upstream — the pinned candidate's dialect, the
// source film's result URL riding as that dialect's extension input —
// and answers what the submit earned: the new upstream task id and the
// destination that issued it. A returned error means the submit did not
// happen; the caller answers the transport failure it is.
type Extender interface {
	SubmitExtension(ctx context.Context, source rows.VideoTask, ask ExtensionAsk, totalSeconds int) (ExtensionSubmission, error)
}

// CancelVerdict is what one Cancel call did, the answer the caller maps
// onto its own status vocabulary.
type CancelVerdict int

const (
	// CancelVerdictNone rides every error return: no verdict was reached,
	// the error says why.
	CancelVerdictNone CancelVerdict = iota
	// CancelVerdictCancelled: the upstream accepted the cancellation and
	// the row now stands cancelled, unbilled.
	CancelVerdictCancelled
	// CancelVerdictUpstreamTerminal: the upstream had already finished the
	// task when it was asked. The fresh answer landed on the row through
	// the ordinary poll write — a completion settling, a failure recorded
	// — and the caller is told the task can no longer be cancelled.
	CancelVerdictUpstreamTerminal
	// CancelVerdictUpstreamRunning: the upstream is already rendering the
	// task. Nothing was dialled to it and nothing changed; the task runs
	// on and settles as any render would.
	CancelVerdictUpstreamRunning
	// CancelVerdictUpstreamUnknown: the upstream could not be asked, or
	// would not confirm the cancellation. Nothing changed, nothing was
	// accelerated; the next poll round speaks for the row.
	CancelVerdictUpstreamUnknown
)

// ErrVideoTaskTerminal says the task the caller asked to cancel already
// stands in a state the machine never leaves. It is a request-shaped
// refusal: the caller's ask arrived too late to mean anything.
var ErrVideoTaskTerminal = errors.New("video task is already terminal")

// ErrCancelUnsupported says the task's own upstream speaks a dialect
// that documents no cancel route. Refused locally, before any upstream
// is dialled, so the caller is told the boundary instead of watching a
// request hang on a route that does not exist.
var ErrCancelUnsupported = errors.New("the upstream for this task does not support cancellation")

// QueryResult is one upstream observation, normalized. Status is a
// rows.VideoTask* spelling; the URL and usage fields are only read when
// it is completed.
type QueryResult struct {
	Status       string
	ResultURL    string
	CoverURL     string
	UsageSeconds int
	// UsageMs and UsageTokens are the observed usage the querier read off
	// the upstream — the duration the vendor reported a completed job by,
	// at the precision it reported, and the token count a token-priced
	// completion stated.
	// Nil means unobserved; completion writes what is there to the row's
	// usage_ms and usage_tokens columns and leaves the rest NULL.
	UsageMs     *int64
	UsageTokens *int64
	// InputImageCount is the input-picture count one family's completion
	// answers with — every picture the task took, first, last, and
	// reference frames summed — the figure the settlement's input-image
	// overage prices past the row's free quota. Nil means the answer
	// named no count; completion writes what is there to the row's
	// usage_input_images column and leaves the rest NULL.
	InputImageCount *int64
	// ServedModel is the model the upstream named as the one that actually
	// rendered the task — the vendor's own account of a downgrade it made
	// and billed by. Nil means the answer named none; completion writes
	// what is there to the row's served_model column and the settlement
	// reads that column for its repricing. Only the DashScope dialect
	// defines the field, and only its querier fills it.
	ServedModel  *string
	ErrorCode    string
	ErrorMessage string
}

// Store is every database touch this domain makes, behind one port. A
// deployment implements it against its own storage, converting rows to
// the rows-leaf vocabulary; the domain never sees a query.
type Store interface {
	FindModelByName(ctx context.Context, name string) (*rows.Model, error)
	ListModelCandidatesByModelID(ctx context.Context, modelID uint) ([]rows.ModelCandidate, error)
	FindModelCandidateByID(ctx context.Context, id uint) (*rows.ModelCandidate, error)
	FindAPIKeyByID(ctx context.Context, id uint) (*rows.APIKey, error)
	CreateVideoTask(ctx context.Context, task *rows.VideoTask) error
	FindVideoTaskForOwner(ctx context.Context, apiKeyID uint, id string) (*rows.VideoTask, error)
	SaveVideoTaskPollResult(ctx context.Context, id string, result map[string]any, now time.Time) (bool, error)
	ClaimVideoTaskPoll(ctx context.Context, apiKeyID uint, id string, prev, next time.Time) (bool, error)
	FindModelCandidateByProviderAndModelName(ctx context.Context, providerID uint, providerModelName string) (*rows.ModelCandidate, error)
	ChargeVideoTask(ctx context.Context, id string, micros int64, servedModelPriceFallback bool, now time.Time) (bool, error)
	// UpdateRequestLogVideoSettlement projects the settlement digest onto
	// the request row the submit wrote: the cost and whether it is known,
	// the usage in the billing unit the row settled in (seconds and
	// milliseconds for a per-second bill, the output token count for a
	// per-million-tokens one), and the pricing snapshot that decided it.
	UpdateRequestLogVideoSettlement(ctx context.Context, requestID string, micros int64, costKnown bool, seconds int, usageMs *int64, outputTokens int, snapshot string) error
	// The active sweep's port: the due-task read proposes, the key-less
	// claim decides, the query-confirmed expiry buries, and the provider
	// scoped read serves the change/delete paths' query round. Both
	// expiry writes answer the rows they actually buried, so the caller
	// can notify each buried row's callback endpoint exactly once.
	ListVideoTasksDueForPoll(ctx context.Context, olderThan time.Time, limit int) ([]rows.VideoTask, error)
	ClaimVideoTaskPollForSweep(ctx context.Context, id string, prev, next time.Time) (bool, error)
	ExpireConfirmedVideoTasks(ctx context.Context, ids []string, now time.Time) ([]rows.VideoTask, error)
	ListProviderInFlightVideoTasks(ctx context.Context, providerID uint) ([]rows.VideoTask, error)
	ExpireProviderInFlightVideoTasks(ctx context.Context, providerID uint, newDestinationVersion int, now time.Time) ([]rows.VideoTask, error)
	SumInFlightVideoEstimated(ctx context.Context, apiKeyID uint) (int64, error)
	ListUnbilledCompletedVideoTasks(ctx context.Context) ([]rows.VideoTask, error)
	// RecordVideoCallbackAudit writes the audit row one callback
	// notification leaves — the request-log row naming the task, the
	// target host, and the one attempt's outcome. Best-effort on the
	// notifier's side: a failed audit write is logged and never
	// resurrects the POST it recorded.
	RecordVideoCallbackAudit(ctx context.Context, entry rows.VideoCallbackAudit) error
}

// microsPerYuan is the micro-yuan per yuan fixed point this package
// prices in — the same 1:1,000,000 the gateway's cost ledger uses (its
// microsPerUnit); restated locally because the ledger's constant lives
// across a package boundary this service does not import.
const microsPerYuan = 1_000_000

// DefaultPollInterval paces polling: one upstream query per task per
// interval, no matter how eagerly the caller polls. Two seconds is the SDK
// create_and_poll rhythm made safe — an answer newer than the interval is
// served from the row.
const DefaultPollInterval = 2 * time.Second

// ZombieHorizon is how long a non-terminal task may live before the sweep
// retires it — and since the sweep asks before it buries, the horizon
// marks when a row's own query, not mere silence, has to say "still
// running" for the expiry to fire. Seven days covers the longest upstream
// task-record window in the supported vendor set; a task older than that
// cannot be asked about anywhere, terminal or not.
const ZombieHorizon = 7 * 24 * time.Hour

// ErrQuerierUnavailable is what a nil querier answers: the task domain is
// wired before any dialect can query upstreams, and a poll arriving in
// that window is told so rather than pretending the upstream was asked.
var ErrQuerierUnavailable = errors.New("no video task querier is wired")

// Service is the task state machine over the store. Stateless between
// calls except for the in-process poll single-flight, which exists so
// concurrent GETs of one hot task cost one upstream query, not N.
type Service struct {
	store    Store
	querier  Querier
	canceler Canceler
	extender Extender
	// callbacks is the outbound face terminal tasks with a callback URL
	// notify through; nil (tests, bare assemblies) means no task ever
	// notifies. Firing is fire-and-forget: spawnDelivery runs the
	// delivery off the observation's critical path, and the terminal
	// compare-and-set is what keeps it once per task.
	callbacks CallbackSink
	// spawnDelivery schedules one fire-and-forget delivery. Production
	// answers `go f()`; tests swap the seam to run deliveries inline, so
	// a terminal observation's notification is observable before the
	// observation call returns.
	spawnDelivery func(func())
	interval      time.Duration

	mu      sync.Mutex
	flights map[string]*sync.Mutex
}

// Option is one wiring choice NewService takes at construction time.
type Option func(*Service)

// WithCallbackSink wires the outbound face a terminal task's callback
// notification fires through. Without it (and on a nil answer) a task
// with a callback URL still lands, settles, and polls exactly as before
// — the notification is the only thing that never happens, the same
// zero-notice shape every task without a callback URL already rides.
func WithCallbackSink(sink CallbackSink) Option {
	return func(s *Service) { s.callbacks = sink }
}

// ReplaceCallbackDeliveryForTest swaps a service's callback sink and
// makes its deliveries run inline (not on their own goroutine), and
// returns the restore that puts the previous wiring back. Exported for
// the CROSS-package end-to-end tests (the gateway's, which drive the
// whole relay from fixtures that build the domain the router assembly
// does), whose polls must observe the notification before the poll call
// returns; production callers never touch it. Tests must defer the
// restore.
func ReplaceCallbackDeliveryForTest(s *Service, sink CallbackSink) (restore func()) {
	prevSink, prevSpawn := s.callbacks, s.spawnDelivery
	s.callbacks = sink
	s.spawnDelivery = func(f func()) { f() }
	return func() { s.callbacks, s.spawnDelivery = prevSink, prevSpawn }
}

// NewService builds the state machine. querier may be nil until a dialect
// is wired: everything that does not ask an upstream (create, read, the
// settlement reconciliation) still works, and the sweep's query round and
// the query-confirmed expiry skip — nothing can be confirmed, so nothing
// is expired — until a querier arrives. A querier that also speaks the
// Canceler face is discovered here, so a deployment wires one poller and
// the cancel route rides the same dialer; one that speaks the Extender
// face likewise, so the extension route submits through the same dialer.
// The remaining options wire the outbound faces that are not a querier's
// to own — the callback sink among them.
func NewService(store Store, querier Querier, opts ...Option) *Service {
	s := &Service{store: store, querier: querier, interval: DefaultPollInterval, flights: map[string]*sync.Mutex{}}
	if canceler, ok := any(querier).(Canceler); ok {
		s.canceler = canceler
	}
	if extender, ok := any(querier).(Extender); ok {
		s.extender = extender
	}
	s.spawnDelivery = func(f func()) { go f() }
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// NewTaskID mints a caller-facing job id: vid_ plus 128 random bits in
// hex. Unguessable by construction, so the ownership check can answer a
// foreign id with 404 without leaking even existence.
func NewTaskID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand refusing means the platform's entropy source is
		// broken; a predictable id would be worse than no service.
		panic("videotask: entropy source failed: " + err.Error())
	}
	return "vid_" + hex.EncodeToString(raw[:])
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
// the money column: the unit price times the asked seconds (per second),
// or the tier-ceiling token estimate (per million tokens), lands past
// what int64 micros can represent. The submit is refused instead of
// reserving nothing for a bill it could never represent — a zero hold
// would pass the budget gate and let an unrepresentable render run
// unbilled.
type PricingOverflowError struct {
	UnitPrice float64
	Seconds   int
}

func (e *PricingOverflowError) Error() string {
	return fmt.Sprintf("video pricing overflow: the price this task carries (unit price %g over %d seconds) is beyond the largest amount the money column can hold", e.UnitPrice, e.Seconds)
}

// pricingSnapshot is the price a task was priced with when it was
// submitted: the candidate's billing mode, the resolution tier the size
// folded to, and the tier's sell price in that mode's unit (yuan per
// second, or yuan per million tokens). The row stores the JSON spelling;
// settlement reads only this, so a later price edit can never re-price a
// task already in flight.
type pricingSnapshot struct {
	BillingMode string  `json:"billing_mode"`
	Resolution  string  `json:"resolution"`
	UnitPrice   float64 `json:"unit_price"`
	// InputVideo records that this task priced on the tier's input-video
	// column — the request carried a reference video, or extended one.
	// Absent on every row stored before the column, which priced on the
	// base rung; readers ignore the key they do not know.
	InputVideo bool `json:"input_video,omitempty"`
}

// pricingFor reads one candidate's {billing mode, resolution tier, unit
// sell price} for one size — the pricing hunk the create-time snapshot is
// serialized from. Only the two video modes price here: a candidate that
// bills some other quantity would settle the request on numbers that mean
// something else, so it reads as unpriced. Unpriced (ok=false) also covers
// a size that folds to no tier and a table with no row for the resolution —
// the row then carries an empty snapshot, reserves nothing, and its
// eventual cost is unknown, the same "unpriced is not free" reading the
// image settlement takes.
func pricingFor(cand *rows.ModelCandidate, size string, inputVideo bool) (pricingSnapshot, bool) {
	mode := rows.NormalizeBillingMode(cand.BillingMode)
	if mode != rows.BillingModeVideo && mode != rows.BillingModeVideoToken {
		return pricingSnapshot{}, false
	}
	resolution, ok := videos.TierForSize(size)
	if !ok {
		return pricingSnapshot{}, false
	}
	// A request that carries an input video prices on the tier's
	// input-video column — the vendor's own table bills those requests
	// on a column of their own; a tier without one falls back to the
	// base rung, so a table stored before the column prices unchanged.
	table := rows.ParseVideoPricingTiers(cand.VideoPricingTiers)
	var price float64
	if inputVideo {
		price, ok = table.ResolveSellPriceForInput(resolution)
	} else {
		price, ok = table.ResolveSellPrice(resolution)
	}
	if !ok || price < 0 || math.IsNaN(price) {
		return pricingSnapshot{}, false
	}
	return pricingSnapshot{BillingMode: mode, Resolution: resolution, UnitPrice: price, InputVideo: inputVideo}, true
}

// reserveMicros is a task's submit-time upper bound, in the mode its
// snapshot names — the one formula rows.ReserveMicros judges, which the
// gateway's own walk reads for the same verdict, so the walk and the
// gates can never disagree about what fits. The answer reports whether
// the estimate fits the money column at all: one that does not reserves
// nothing — a zero hold, not a wrapped negative — and the submit-time
// gates refuse the task outright rather than running a render whose bill
// can never be represented. Only the estimate is bounded here; what the
// task is billed is settled from what is observed, under the same guard.
func reserveMicros(snap pricingSnapshot, seconds int) (int64, bool) {
	return rows.ReserveMicros(snap.BillingMode, snap.Resolution, snap.UnitPrice, seconds)
}

// reserveBasisSeconds answers the seconds a task's reservation prices at:
// the ask verbatim, except the smart-duration sentinel — a length the
// upstream decides, which no bill can price — where the reservation runs
// at the routed row's longest documented clip, the upper bound a smart
// clip cannot pass. The routed task's committed provider model name is
// the identity here: routing already picked the dialect the walk judged,
// and the vendor name prefixes never overlap between the tables. A
// sentinel ask on a name no table lists prices at the sentinel itself —
// the zero hold an unpriceable ask always carried; the routing walk
// refuses such a submit before any task exists, so this arm is the
// defensive one, never the billed path.
func reserveBasisSeconds(task *rows.VideoTask) int {
	if task.Seconds != videos.SmartSeconds {
		return task.Seconds
	}
	if capability, listed := videos.ModelCapabilityByName(task.ProviderModelName); listed {
		return capability.ReserveSeconds(task.Seconds)
	}
	return task.Seconds
}

// marshalPricingSnapshot writes the snapshot's stored spelling; the field
// order it emits is the one the raw JSON column keeps.
func marshalPricingSnapshot(snap pricingSnapshot) (string, error) {
	b, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// priceSnapshot resolves what one accepted task bills by: the routed
// candidate's own mode and tier table, read at the resolution tier the
// size folds to. Unpriced returns ok=false and the row then carries an
// empty snapshot: it reserves nothing and settles as cost-unknown, never
// as a known free bill.
func (s *Service) priceSnapshot(ctx context.Context, task *rows.VideoTask) (pricingSnapshot, bool, error) {
	cand, err := s.store.FindModelCandidateByID(ctx, task.CandidateID)
	if err != nil {
		if errors.Is(err, rows.ErrNotFound) {
			// The candidate row vanished between routing and this create —
			// deleted mid-flight, or a fixture with no pricing surface.
			// Read as unpriced rather than failed: the task still exists,
			// it simply prices nothing.
			return pricingSnapshot{}, false, nil
		}
		return pricingSnapshot{}, false, err
	}
	snap, ok := pricingFor(cand, task.Size, carriesInputVideo(task))
	return snap, ok, nil
}

// Create records one accepted task: priced from the routed candidate's own
// table at submit time — the pricing snapshot serialized onto the row,
// which every later settlement charges against — budget-checked against
// the key's limit with every unfinished task's reservation counted,
// pending, and on the clock. ID and horizon are filled here when empty so
// a caller cannot mint its own. The reservation prices the task's own
// seconds (the smart-duration sentinel at its row's longest clip); an
// extension overrides the basis with its input-plus-output bound, because
// its page bills the source film beside the output it renders.
func (s *Service) Create(ctx context.Context, task *rows.VideoTask, now time.Time) error {
	return s.createWithBasis(ctx, task, reserveBasisSeconds(task), now)
}

// createWithBasis is Create with the reserve basis already decided: the
// extension path hands in the input-plus-output bound its page bills,
// every other path prices the task's own seconds.
func (s *Service) createWithBasis(ctx context.Context, task *rows.VideoTask, basis int, now time.Time) error {
	now = now.UTC()
	if task.ID == "" {
		task.ID = NewTaskID()
	}
	if task.Status == "" {
		task.Status = rows.VideoTaskPending
	}
	if task.ExpiresAt == nil {
		horizon := now.Add(ZombieHorizon)
		task.ExpiresAt = &horizon
	}
	task.UpstreamSubmittedAt = now
	// The creation second is the answer's own: the submit answer renders
	// this stamp, so it carries the job's start rather than the zero time
	// the store's own clock never writes back.
	task.CreatedAt = now

	if snap, priced, err := s.priceSnapshot(ctx, task); err != nil {
		return err
	} else if priced {
		raw, err := marshalPricingSnapshot(snap)
		if err != nil {
			return err
		}
		task.PricingSnapshot = raw
		ask, fits := reserveMicros(snap, basis)
		if !fits {
			// The reservation cannot be held by the money column: the
			// submit is refused instead of reserving nothing for a render
			// whose bill can never be represented.
			return &PricingOverflowError{UnitPrice: snap.UnitPrice, Seconds: basis}
		}
		task.EstimatedMicros = ask
		if err := s.checkBudget(ctx, task.APIKeyID, ask); err != nil {
			return err
		}
	}
	return s.store.CreateVideoTask(ctx, task)
}

// CreateProbeTask records one probe-originated task row: the row a
// background probe's accepted submit earns. A probe is a real render the
// vendor bills for, so it lands in the same table a routed submit does —
// but it belongs to no key (source 'probe', APIKeyID zero, which the
// store writes as NULL and every key-scoped read therefore never
// matches), it runs no budget gate (there is no key to hold it against —
// a probe is deliberately not anyone's reservation), and it prices from
// the probed candidate's PURCHASE side when that candidate row exists: a
// probe is a cost the gateway paid, not a sale. A probe of a mapping not
// stored yet (a preview, a test-and-create) carries no candidate and so
// no snapshot — its eventual cost reads unknown, the honest record, not a
// known zero.
//
// ID, status, and horizon are filled here when empty, the same defaults
// Create applies, so a probe row sits on the same clock a relay row does.
func (s *Service) CreateProbeTask(ctx context.Context, task *rows.VideoTask, now time.Time) error {
	now = now.UTC()
	if task.ID == "" {
		task.ID = NewTaskID()
	}
	if task.Status == "" {
		task.Status = rows.VideoTaskPending
	}
	if task.ExpiresAt == nil {
		horizon := now.Add(ZombieHorizon)
		task.ExpiresAt = &horizon
	}
	task.UpstreamSubmittedAt = now
	// The same creation stamp the relay path sets: one rule for every row
	// the domain mints.
	task.CreatedAt = now
	task.Source = rows.VideoTaskSourceProbe
	task.APIKeyID = 0
	// The probe submit path passes no callback URL — a probe is the
	// gateway's own render, announced to nobody — and this drop makes the
	// rule structural: whatever a caller of this recorder stuffed into
	// the row, the stored probe row carries no endpoint to notify.
	task.CallbackURL = ""

	if snap, priced, err := s.probePriceSnapshot(ctx, task); err != nil {
		return err
	} else if priced {
		raw, err := marshalPricingSnapshot(snap)
		if err != nil {
			return err
		}
		task.PricingSnapshot = raw
		// The estimate records the probe's cost bound — the same
		// seconds-times-unit shape a relay row reserves, at the purchase
		// unit — and nothing holds it against anyone. A probe row runs no
		// budget gate, so an estimate the column cannot hold stays a zero
		// hold here: the probe's cost is what the settlement records.
		ask, _ := reserveMicros(snap, task.Seconds)
		task.EstimatedMicros = ask
	}
	return s.store.CreateVideoTask(ctx, task)
}

// probePriceSnapshot resolves what a probe row settles by: the probed
// candidate's own table at the resolution the probe asked for, read on
// the purchase side. A row with no candidate — nothing stored to probe —
// is unpriced, the same reading priceSnapshot gives a vanished candidate.
func (s *Service) probePriceSnapshot(ctx context.Context, task *rows.VideoTask) (pricingSnapshot, bool, error) {
	if task.CandidateID == 0 {
		return pricingSnapshot{}, false, nil
	}
	cand, err := s.store.FindModelCandidateByID(ctx, task.CandidateID)
	if err != nil {
		if errors.Is(err, rows.ErrNotFound) {
			return pricingSnapshot{}, false, nil
		}
		return pricingSnapshot{}, false, err
	}
	snap, ok := probePricingFor(cand, task.Size)
	return snap, ok, nil
}

// probePricingFor reads one candidate's {billing mode, resolution tier,
// purchase unit price} for one probe ask — the purchase-side twin of
// pricingFor. The resolution axis arrives as the probe's own word
// ("480p", "768P", "720P") rather than a routed request's WIDTHxHEIGHT
// size, so it folds through the tier word ladder instead of the size
// parse, and a vendor's own wire word prices at the tier it means. A
// word no tier names prices nothing: the wildcard rung is the routed
// request's "resolution matching no named tier" reading, and a probe's
// unasked-for word is not that — its row settles as cost unknown.
func probePricingFor(cand *rows.ModelCandidate, resolution string) (pricingSnapshot, bool) {
	mode := rows.NormalizeBillingMode(cand.BillingMode)
	if mode != rows.BillingModeVideo && mode != rows.BillingModeVideoToken {
		return pricingSnapshot{}, false
	}
	tier := tierForResolutionWord(resolution)
	if tier == "" {
		return pricingSnapshot{}, false
	}
	price, ok := rows.ParseVideoPricingTiers(cand.VideoPricingTiers).ResolvePurchasePrice(tier)
	if !ok || price < 0 || math.IsNaN(price) {
		return pricingSnapshot{}, false
	}
	return pricingSnapshot{BillingMode: mode, Resolution: tier, UnitPrice: price}, true
}

// tierForResolutionWord folds a probe's resolution word onto the pricing
// tier ladder — the tier names are a closed set, the dialects submit them
// in their own case, and the fold is the same trim-and-uppercase the
// tier tables' own matching uses. The vendors' own wire words that name
// another tier price at that tier: the MiniMax capability table spells
// its 720P tier "768P" and its 1080P tier "2K", so a probe that asks the
// vendor's own word settles at the price table's rung for the tier the
// ask actually renders.
func tierForResolutionWord(resolution string) string {
	folded := strings.ToUpper(strings.TrimSpace(resolution))
	switch folded {
	case videos.Tier480P, videos.Tier720P, videos.Tier1080P, videos.Tier4K:
		return folded
	case "768P":
		return videos.Tier720P
	case "2K":
		return videos.Tier1080P
	}
	return ""
}

// rangeCapability resolves the documented generation range one candidate
// speaks, from the vendor host its provider names, through the videos
// package's own host predicates. listed=false covers a base no task
// dialect names and a model name no row lists: either way the range is
// unread, and the caller judges nothing about it. The host read here is
// the base stored on the mapping; a provider that declares a separate URL
// for its task protocol dials through a different face than this
// resolution sees, and such a candidate passes unjudged — the exact gate
// in Create is the backstop that keeps that lean safe.
func rangeCapability(baseURL, providerModel string) (capability videos.ModelCapability, listed bool) {
	switch {
	case videos.IsArkBase(baseURL):
		return videos.ArkModelCapability(providerModel)
	case videos.IsDashScopeBase(baseURL):
		return videos.DashScopeModelCapability(providerModel)
	case videos.IsKlingBase(baseURL):
		return videos.KlingModelCapability(providerModel)
	case videos.IsMiniMaxBase(baseURL):
		return videos.MiniMaxModelCapability(providerModel)
	}
	return videos.ModelCapability{}, false
}

// PrecheckBudget answers whether a create call could pass the budget gate
// at all, asked before anything is submitted upstream: the cheapest
// estimate across the candidates routing could still submit is held
// against the key's limit with the same arithmetic Create's gate later
// holds the routed candidate's exact one. A refusal here is certain —
// every candidate the range gates admit breaks the ceiling — so the
// caller is turned away before an upstream render exists that nobody
// would be billed for. Any other outcome is advisory: the authoritative
// gate stays in Create, where the winning candidate's own price decides,
// so a model whose candidates price differently (or a race between two
// submits) is still caught there rather than slipping through this
// coarser read.
func (s *Service) PrecheckBudget(ctx context.Context, apiKeyID uint, modelName, size string, seconds int, hasReference bool) error {
	m, err := s.store.FindModelByName(ctx, modelName)
	if err != nil {
		if errors.Is(err, rows.ErrNotFound) {
			// Routing will answer a name it cannot resolve; a precheck
			// cannot price a model that does not exist, and refusing here
			// would shadow that answer with a budget-shaped one.
			return nil
		}
		return err
	}
	cands, err := s.store.ListModelCandidatesByModelID(ctx, m.ID)
	if err != nil {
		return err
	}
	minAsk := int64(-1)
	// An enabled candidate the range gates admit but this resolution does
	// not price, if routed, skips Create's gate entirely (unpriced bills
	// and reserves nothing) — so while one exists the refusal is not
	// certain, and the door stays silent rather than refusing a call that
	// might have been free.
	unpricedEnabled := false
	// An enabled candidate whose reservation cannot be held by the money
	// column: a submit routed to it is refused outright. When every priced
	// candidate overflows and none is unpriced, that refusal is certain.
	overflowEnabled := false
	var overflowUnitPrice float64
	overflowSeconds := seconds
	// The request's own fold onto the resolution tier: one judgment per
	// request, not one per candidate.
	tier, _ := videos.TierForSize(size)
	for i := range cands {
		cand := &cands[i]
		if cand.ManagementStatus != rows.ModelCandidateStatusEnabled {
			continue
		}
		// Only the two video billings price a video request; a mapping that
		// bills any other quantity would settle it on numbers that mean
		// something else, and routing skips it for the same reason.
		switch rows.NormalizeBillingMode(cand.BillingMode) {
		case rows.BillingModeVideo, rows.BillingModeVideoToken:
		default:
			continue
		}
		// The range gates — reference image, resolution tier, clip length —
		// are the same judgment the gateway's walk makes, reading the same
		// tables and quoting the same verdicts: a candidate they refuse is
		// never a price this call could be charged at, however cheap its
		// table. They are the only gates mirrored here: the walk also
		// answers the dialect and model gates, and it reaches only
		// candidates that passed verification screening this precheck does
		// not run, so the set counted here bounds what routing could submit
		// from above — the bias is toward counting a candidate routing
		// would skip, never toward refusing one it could serve. A base no
		// dialect names, or a model no row lists, leaves the range unread:
		// such a candidate stays counted too, the same lean.
		base := ""
		if cand.Provider != nil {
			base = cand.Provider.BaseURL
		}
		// The reservation prices the ask — or, on the smart-duration
		// sentinel, the row's longest documented clip, the bound a smart
		// clip cannot pass — the same basis the routed create prices at.
		askSeconds := seconds
		if capability, listed := rangeCapability(base, cand.ProviderModelName); listed {
			if _, ok := capability.RangeRefusal(cand.ProviderModelName, tier, seconds, hasReference); !ok {
				continue
			}
			askSeconds = capability.ReserveSeconds(seconds)
		}
		// The routing walk prices the base rung: it judges a plain ask's
		// upper bound, before any request body exists to carry a video.
		snap, priced := pricingFor(cand, size, false)
		if !priced {
			unpricedEnabled = true
			continue
		}
		ask, fits := reserveMicros(snap, askSeconds)
		if !fits {
			// This candidate's reservation cannot be held: a submit routed
			// to it would be refused outright, so its ask is beyond any
			// limit and counts toward a certain overflow. The first such
			// candidate's ask is what the refusal quotes.
			overflowEnabled = true
			if overflowUnitPrice == 0 {
				overflowUnitPrice = snap.UnitPrice
				overflowSeconds = askSeconds
			}
			continue
		}
		if minAsk < 0 || ask < minAsk {
			minAsk = ask
		}
	}
	if minAsk < 0 && overflowEnabled && !unpricedEnabled {
		// Every priced candidate the gates admit overflows, and none is
		// unpriced: whichever one routes, the reservation cannot be held —
		// the certain overflow, refused before the budget arithmetic runs.
		return &PricingOverflowError{UnitPrice: overflowUnitPrice, Seconds: overflowSeconds}
	}
	if minAsk < 0 || unpricedEnabled {
		// No candidate the gates admit prices this resolution — or one does
		// not, so nothing is certain: either way there is no number to hold
		// the caller to, the same leniency Create's gate takes. An
		// unpriced candidate might route free, which also un-clarifies an
		// overflowing one — Create's exact gate catches whichever routes.
		return nil
	}
	return s.checkBudget(ctx, apiKeyID, minAsk)
}

// checkBudget is the submit-time bound: what the key has spent, plus what
// its unfinished tasks have reserved, plus this task's own reservation,
// against the limit. The ask is exact for a per-second task and the token
// estimate's upper bound for a per-million-tokens one — the ceiling the
// eventual bill is promised not to pass by much, never a floor. Unpriced
// tasks skip the gate: there is no number to hold.
func (s *Service) checkBudget(ctx context.Context, apiKeyID uint, ask int64) error {
	key, err := s.store.FindAPIKeyByID(ctx, apiKeyID)
	if err != nil {
		return err
	}
	if key.BudgetLimitMicros == nil || *key.BudgetLimitMicros <= 0 {
		return nil
	}
	inFlight, err := s.store.SumInFlightVideoEstimated(ctx, apiKeyID)
	if err != nil {
		return err
	}
	// The boundary matches the kernel's own admission gate: reaching the
	// limit exactly is allowed and the NEXT ask is refused — its
	// spent >= limit check and this spent+inFlight+ask > limit check are
	// the same rule stated at the two places a budget can be touched.
	if key.BudgetSpentMicros+inFlight+ask > *key.BudgetLimitMicros {
		return &BudgetExceededError{Limit: *key.BudgetLimitMicros, Spent: key.BudgetSpentMicros, InFlight: inFlight, Ask: ask}
	}
	return nil
}

// Get returns one task for its owner, refreshing it from upstream if the
// poll interval has elapsed. A foreign or unknown id is the same miss —
// ErrNotFound — so the caller can answer 404 without confirming which.
func (s *Service) Get(ctx context.Context, apiKeyID uint, id string, now time.Time) (*rows.VideoTask, error) {
	now = now.UTC()
	task, err := s.store.FindVideoTaskForOwner(ctx, apiKeyID, id)
	if err != nil {
		return nil, err
	}
	if rows.VideoTaskTerminal(task.Status) {
		// The settlement backstop: a task whose completion was recorded
		// but whose charge never landed — a crash between the two writes,
		// or a settle that errored — is settled here, on read, from the
		// same snapshot. The billed compare-and-set keeps it once-only.
		if task.Status == rows.VideoTaskCompleted && !task.Billed {
			s.settle(ctx, task, now)
		}
		return task, nil
	}
	if task.ExpiresAt != nil && now.After(*task.ExpiresAt) {
		// The horizon passed. With a querier wired, the row is asked about
		// once before anything buries it — the same refresh the poll path
		// runs, so a completion the vendor already finished lands and
		// settles, and "expired" is written only when the row's own query
		// answered still non-terminal. A query that failed confirms
		// nothing and the row keeps its state for the next round. Without
		// a querier nothing can be asked, and the on-sight expiry stays
		// the blind-but-only-option it is there.
		if s.querier == nil {
			s.blindExpire(ctx, task, now)
			return task, nil
		}
		observed := false
		if s.pollDue(task, now) {
			observed = s.refresh(ctx, task, now)
		}
		if rows.VideoTaskTerminal(task.Status) {
			return task, nil
		}
		if observed {
			s.blindExpire(ctx, task, now)
			return task, nil
		}
		// The claim was lost, the query failed, or the stamp was fresh
		// enough that this read did not query at all: nothing was
		// confirmed, nothing is accelerated, and the caller sees the row
		// as it stands until a later round answers it.
		return task, nil
	}
	if !s.pollDue(task, now) {
		return task, nil
	}
	s.refresh(ctx, task, now)
	return task, nil
}

// pollDue reports whether the interval has elapsed since the last poll.
// A never-polled task is always due.
func (s *Service) pollDue(task *rows.VideoTask, now time.Time) bool {
	return task.LastPolledAt == nil || now.Sub(*task.LastPolledAt) >= s.interval
}

// blindExpire buries one past-horizon row without asking anything — the
// expiry both querier-less reads and query-confirmed-but-still-running
// reads run — and notifies the task's callback endpoint when the bury
// actually landed. The notification renders the STORED row (re-read
// after the write), so the payload names the state any later GET would
// answer with, not this call's in-memory copy whose error text the
// caller-facing answer has always kept stale. The re-read is the
// notification's, not the bury's: a task that asked for no callback (or
// a deployment with no sink) pays the write and nothing more.
func (s *Service) blindExpire(ctx context.Context, task *rows.VideoTask, now time.Time) {
	applied, _ := s.store.SaveVideoTaskPollResult(ctx, task.ID, terminalUpdate(rows.VideoTaskExpired, "task_expired", now), now)
	task.Status = rows.VideoTaskExpired
	task.ErrorCode = "task_expired"
	if !applied {
		// The row turned terminal under another writer's landing — that
		// landing owns the notification, and the bury changed nothing.
		return
	}
	if s.callbacks == nil || task.CallbackURL == "" {
		return
	}
	if fresh, err := s.store.FindVideoTaskForOwner(ctx, task.APIKeyID, task.ID); err == nil {
		s.notifyCallback(fresh)
	} else {
		// The bury landed but its stored row could not be read back, so
		// the notification never fires and nothing retries: one logged
		// line is the trace an operator reconciles the silence against —
		// the caller still holds the poll as the fallback.
		logger.Warn("video callback: the expired row could not be re-read after the bury; no notification follows (the job resource stays readable at its GET endpoint)",
			zap.String("task_id", task.ID), zap.Error(err))
	}
}

// refresh performs one lazy upstream observation under the task's
// single-flight lock: concurrent GETs of the same task serialize here,
// and the stamp claim inside decides whether the winner still owes the
// upstream a query. A lost race, an unavailable querier, or an upstream
// error leaves the task as it was — a poll failure is not a task failure.
// The answer reports whether an observation actually landed: the claim
// alone is not that (the stamp precedes the query), and the caller that
// decides a row's fate on the horizon needs the difference.
func (s *Service) refresh(ctx context.Context, task *rows.VideoTask, now time.Time) bool {
	s.mu.Lock()
	flight, ok := s.flights[task.ID]
	if !ok {
		flight = &sync.Mutex{}
		s.flights[task.ID] = flight
	}
	s.mu.Unlock()

	flight.Lock()
	defer flight.Unlock()

	var prev time.Time
	if task.LastPolledAt != nil {
		prev = *task.LastPolledAt
	}
	claimed, err := s.store.ClaimVideoTaskPoll(ctx, task.APIKeyID, task.ID, prev, now)
	if err != nil || !claimed {
		return false
	}
	if s.querier == nil {
		return false
	}
	result, err := s.querier.QueryTask(ctx, *task)
	if err != nil {
		return false
	}
	// The one-way guard lives in the store's WHERE clause: if the task
	// became terminal while the query was in flight, this update matches
	// zero rows and the terminal state stands.
	return s.landTask(ctx, task, result, now)
}

// landTask lands one upstream observation on a task row: the field set
// the answer writes, under the state machine's one-way guard, with the
// completion's usage merged in and the charge settled once when the
// answer is a completion. It is the one writer of an accepted
// observation, shared by the routed poll, the sweep, and the cancel
// path's fresh check, so a task row can never learn two spellings of
// "what an answer changes". The answer reports whether the row was
// actually updated — a write that lost a terminal race changed nothing.
func (s *Service) landTask(ctx context.Context, task *rows.VideoTask, result QueryResult, now time.Time) bool {
	updates, ok := queryUpdates(result, now)
	if !ok {
		return false
	}
	applied, err := s.store.SaveVideoTaskPollResult(ctx, task.ID, updates, now)
	if err != nil || !applied {
		return false
	}
	task.Status = result.Status
	task.ErrorCode = result.ErrorCode
	task.ErrorMessage = result.ErrorMessage
	if result.Status == rows.VideoTaskCompleted {
		task.ResultURL = result.ResultURL
		task.CoverURL = result.CoverURL
		task.UsageSeconds = result.UsageSeconds
		task.UsageMs = result.UsageMs
		task.UsageTokens = result.UsageTokens
		task.UsageInputImages = result.InputImageCount
		task.ServedModel = result.ServedModel
		task.UpstreamCompletedAt = &now
		s.settle(ctx, task, now)
	}
	if rows.VideoTaskTerminal(result.Status) {
		// The landing whose write won owns the task's one notification:
		// it fires here, after the state and (for a completion) the
		// settlement have landed. A later observation of the same row is
		// a no-op read — this branch never runs again for it.
		s.notifyCallback(task)
	}
	return true
}

// observeFresh asks the upstream about one task regardless of the poll
// interval — the fresh state a consequential decision (a cancel about to
// dial, an expiry about to bury) must rest on — and lands the answer
// through landTask. The stamp claim is deliberately not taken: a cancel
// is caller-initiated and rare, and reading state a stamp-aged snapshot
// would be the one thing it must not do. A failed query or a lost
// terminal race answers false: the caller learns nothing was confirmed.
func (s *Service) observeFresh(ctx context.Context, task *rows.VideoTask, now time.Time) bool {
	if s.querier == nil {
		return false
	}
	result, err := s.querier.QueryTask(ctx, *task)
	if err != nil {
		return false
	}
	return s.landTask(ctx, task, result, now)
}

// Cancel cancels one owned, non-terminal task at its upstream. The rule
// the order encodes: ownership first (a foreign or unknown id is the
// same miss), then the state machine (a terminal task is a 400-shaped
// refusal), then the dialect (a vendor without a cancel route is
// refused before anything is dialled), then the race guard — the fresh
// upstream state decides what a cancellation may still mean here:
//
//   - the upstream already finished the task: the fresh answer lands on
//     the row through the ordinary poll write, a completion settling
//     exactly once, and the caller is told the task can no longer be
//     cancelled. Sending the dialect's cancel verb now would DELETE a
//     finished task's record on the two vendors that read DELETE that
//     way — losing the result the vendor still bills for — so a cancel
//     verb is never sent on this arm;
//   - the upstream is rendering: a cancel verb would be refused anyway,
//     so it is not sent; the task runs on and settles as any render;
//   - the upstream is still queued: the cancel verb goes out, and the
//     row moves to cancelled under the same one-way guard every
//     transition takes — settled at nothing, because nothing was
//     delivered;
//   - the upstream could not be asked or would not confirm: nothing
//     changed and nothing accelerated; the row keeps its state and the
//     next poll round speaks for it.
//
// Concurrent callers of one task serialize on the same per-task lock the
// polls take, so two racing cancels cost one query-and-dial, and the
// loser reads the winner's terminal state.
func (s *Service) Cancel(ctx context.Context, apiKeyID uint, id string, now time.Time) (*rows.VideoTask, CancelVerdict, error) {
	now = now.UTC()
	task, err := s.store.FindVideoTaskForOwner(ctx, apiKeyID, id)
	if err != nil {
		return nil, CancelVerdictNone, err
	}
	if rows.VideoTaskTerminal(task.Status) {
		return task, CancelVerdictNone, ErrVideoTaskTerminal
	}
	if s.canceler == nil || !s.canceler.CancelsTask(ctx, *task) {
		return task, CancelVerdictNone, ErrCancelUnsupported
	}

	s.mu.Lock()
	flight, ok := s.flights[task.ID]
	if !ok {
		flight = &sync.Mutex{}
		s.flights[task.ID] = flight
	}
	s.mu.Unlock()
	flight.Lock()
	defer flight.Unlock()

	if !s.observeFresh(ctx, task, now) {
		return task, CancelVerdictUpstreamUnknown, nil
	}
	if rows.VideoTaskTerminal(task.Status) {
		return task, CancelVerdictUpstreamTerminal, nil
	}
	if task.Status == rows.VideoTaskProcessing {
		return task, CancelVerdictUpstreamRunning, nil
	}
	if err := s.canceler.CancelTask(ctx, *task); err != nil {
		return task, CancelVerdictUpstreamUnknown, nil
	}
	// The row's cancelled spelling is the one the vendor-side CANCELED
	// answers already land through: the same status, the same
	// task_cancelled code, the same wire rendering.
	updates := map[string]any{"status": rows.VideoTaskCancelled, "error_code": videos.ErrCodeTaskCancelled,
		"error_message": "the job was cancelled at the caller's request", "updated_at": now}
	applied, err := s.store.SaveVideoTaskPollResult(ctx, task.ID, updates, now)
	if err != nil {
		return task, CancelVerdictUpstreamUnknown, nil
	}
	if !applied {
		// The row turned terminal while the cancel dial ran — the write's
		// one-way guard refused it. Re-read so the verdict names the state
		// that actually stands; the caller's 409 speaks for it either way.
		fresh, rerr := s.store.FindVideoTaskForOwner(ctx, apiKeyID, id)
		if rerr == nil {
			*task = *fresh
			if rows.VideoTaskTerminal(task.Status) {
				return task, CancelVerdictUpstreamTerminal, nil
			}
		}
		return task, CancelVerdictUpstreamUnknown, nil
	}
	task.Status = rows.VideoTaskCancelled
	task.ErrorCode = videos.ErrCodeTaskCancelled
	task.ErrorMessage = "the job was cancelled at the caller's request"
	// The cancelled landing owns the notification like any terminal
	// landing: the compare-and-set above is the once-guard.
	s.notifyCallback(task)
	return task, CancelVerdictCancelled, nil
}

// queryUpdates is the field set one accepted upstream observation writes
// to a task row: the status and its error text, plus (completion only)
// the result and usage columns. ok=false is an observation answering
// outside the state machine's vocabulary — a dialect bug; recording it
// verbatim would poison the one-way transitions, so the caller drops it
// and the task keeps its last known state. Both writers of an
// observation — the routed poll's refresh and the probe's first query —
// go through this one shape, so a task row can never learn two spellings
// of "what a poll answer writes".
func queryUpdates(result QueryResult, now time.Time) (map[string]any, bool) {
	updates := map[string]any{"status": result.Status, "error_code": result.ErrorCode, "error_message": result.ErrorMessage, "updated_at": now}
	switch result.Status {
	case rows.VideoTaskCompleted:
		updates["result_url"] = result.ResultURL
		updates["cover_url"] = result.CoverURL
		updates["usage_seconds"] = result.UsageSeconds
		if result.UsageMs != nil {
			updates["usage_ms"] = *result.UsageMs
		}
		if result.UsageTokens != nil {
			updates["usage_tokens"] = *result.UsageTokens
		}
		if result.InputImageCount != nil {
			updates["usage_input_images"] = *result.InputImageCount
		}
		if result.ServedModel != nil && *result.ServedModel != "" {
			updates["served_model"] = *result.ServedModel
		}
		updates["upstream_completed_at"] = now
	case rows.VideoTaskPending, rows.VideoTaskProcessing, rows.VideoTaskFailed, rows.VideoTaskCancelled, rows.VideoTaskExpired:
		// No result fields beyond the status and its error text.
	default:
		return nil, false
	}
	return updates, true
}

// RecordProbeQueryResult lands the probe's one task query on the probe
// row its submit created — the same field set, the same one-way guard,
// and the same vocabulary a routed task's poll writes, so a first query
// that already answers terminal (the upstream refused the task it
// accepted) retires the row right there instead of leaving it to the
// zombie horizon. Nothing settles here: the row's settlement rides the
// completed-unbilled reconciliation, and a probe row belongs to no key to
// charge. An observation outside the vocabulary is dropped, the same
// reading refresh gives one.
func (s *Service) RecordProbeQueryResult(ctx context.Context, taskID string, result QueryResult, now time.Time) error {
	now = now.UTC()
	updates, ok := queryUpdates(result, now)
	if !ok {
		return nil
	}
	_, err := s.store.SaveVideoTaskPollResult(ctx, taskID, updates, now)
	return err
}

// videoBill is what one completed task settles into: the charge, and the
// usage projection that lands beside it on the request row. The snapshot
// that decided the bill rides on the task row itself; settle passes it
// through separately.
type videoBill struct {
	costMicros   int64
	costKnown    bool
	usageSeconds int
	usageMs      *int64
	outputTokens int
}

// settle charges a freshly completed task exactly once, from the pricing
// snapshot its submit stored on the row — unless the upstream named a
// different model as the one that actually served the task and that
// model prices the row's tier on the same provider, in which case the
// served model's own price decides (taskBill) and no annotation rides.
// A downgrade whose served model priced nothing usable settles at the
// snapshot and the fallback annotation rides the same billed
// compare-and-set instead. A crash between the observation and
// this call loses nothing: the next poll of a completed task is a no-op
// read, and the billed compare-and-set in the store is what makes the
// once-only. A settlement that finds no usable price or no usable usage
// still claims the row (billed, zero micros) — the request row is what
// records that the cost was unknown, not a known free bill — and a
// downgrade whose served model priced nothing usable settles at the
// snapshot and says so on the row, never stopping for the missing price.
func (s *Service) settle(ctx context.Context, task *rows.VideoTask, now time.Time) {
	bill, priceFallback, snapshot, err := s.taskBill(ctx, task)
	if err != nil {
		// A settlement that cannot read its pricing aborts: the row stays
		// completed-unbilled, and the next observation re-runs it — the
		// CAS is the retry, the same rule a failed charge follows.
		// Falling back to the snapshot is for missing prices; a store
		// error would settle the row at a price nothing vouched for.
		return
	}
	applied, err := s.store.ChargeVideoTask(ctx, task.ID, bill.costMicros, priceFallback, now)
	if err != nil {
		// A settlement failure is logged by nobody on purpose: the row is
		// still unbilled, and the next poll's completion re-runs this —
		// the CAS is the retry. A sweeper-side reconciliation pass can be
		// added if a deployment ever shows unbilled completed rows.
		return
	}
	if !applied {
		return
	}
	task.Billed = true
	task.BilledMicros = bill.costMicros
	task.ServedModelPriceFallback = priceFallback
	// The charge decided; project the settlement digest — cost plus the
	// usage figures in the billing unit the row settled in, and the
	// snapshot that decided it (the served model's own, when it re-priced
	// the row) — onto the request row the submit wrote, so video bills
	// reach the analytics per-request bills already feed. Best-effort on
	// purpose: the projection failing must never roll back or re-run the
	// charge itself, and the next completion observation does not come —
	// billed rows are settled for good.
	_ = s.store.UpdateRequestLogVideoSettlement(ctx, task.RequestID,
		bill.costMicros, bill.costKnown, bill.usageSeconds, bill.usageMs, bill.outputTokens, snapshot)
}

// taskBill prices one completed row and reports what priced it: the
// snapshot its submit froze, unless the upstream named a different model
// as the one that actually rendered the task and that model prices the
// row's tier on the same provider — the served model's own price then
// decides both the amount charged and the pricing the request row
// records, priced on the side the row bills on (a relay row charges its
// caller the served sell price; a probe row records the served purchase
// cost), and the answer reports no fallback. A store error aborts the
// settlement for its retry; every other miss — no served candidate, no
// price at the row's tier, a billing mode the snapshot does not speak —
// falls back to the snapshot price and reports the fallback, the row's
// annotation for "downgraded, but the served model priced nothing
// usable". An empty served-model word is no account at all and prices
// nothing.
func (s *Service) taskBill(ctx context.Context, task *rows.VideoTask) (videoBill, bool, string, error) {
	bill := settleBill(task)
	if task.ServedModel == nil || *task.ServedModel == "" || *task.ServedModel == task.ProviderModelName || task.ProviderID == 0 {
		return bill, false, task.PricingSnapshot, nil
	}
	// The row's own pricing reads first: an unpriced or legacy row has no
	// snapshot pricing to move off, and the lookup below costs a query
	// those rows never need.
	snap, priceUsable := pricedSnapshot(task.PricingSnapshot)
	if snap.BillingMode == "" || !priceUsable {
		return bill, true, task.PricingSnapshot, nil
	}
	cand, err := s.store.FindModelCandidateByProviderAndModelName(ctx, task.ProviderID, *task.ServedModel)
	if err != nil {
		if errors.Is(err, rows.ErrNotFound) {
			// The downgrade is recorded; nothing on this provider prices
			// the served model — the snapshot stands in.
			return bill, true, task.PricingSnapshot, nil
		}
		return videoBill{}, false, "", err
	}
	if rows.NormalizeBillingMode(cand.BillingMode) != snap.BillingMode {
		// A served model that bills a different quantity would settle the
		// row on numbers that mean something else — the snapshot stands
		// in.
		return bill, true, task.PricingSnapshot, nil
	}
	table := rows.ParseVideoPricingTiers(cand.VideoPricingTiers)
	inputVideo := carriesInputVideo(task)
	var unitPrice float64
	var priced bool
	if inputVideo {
		unitPrice, priced = table.ResolveSellPriceForInput(snap.Resolution)
	} else {
		unitPrice, priced = table.ResolveSellPrice(snap.Resolution)
	}
	if task.Source == rows.VideoTaskSourceProbe {
		// A probe row records what the task cost the gateway: the served
		// model's purchase side, always the base rung — a probe submits
		// the cheapest legal text-only ask and never carries a video.
		unitPrice, priced = table.ResolvePurchasePrice(snap.Resolution)
	}
	if !priced || unitPrice < 0 || math.IsNaN(unitPrice) {
		return bill, true, task.PricingSnapshot, nil
	}
	raw, err := marshalPricingSnapshot(pricingSnapshot{BillingMode: snap.BillingMode, Resolution: snap.Resolution, UnitPrice: unitPrice, InputVideo: inputVideo})
	if err != nil {
		return videoBill{}, false, "", err
	}
	repriced := *task
	repriced.PricingSnapshot = raw
	return settleBill(&repriced), false, raw, nil
}

// settleBill prices one completed task by the pricing snapshot its submit
// stored. The snapshot is the judge — not the millisecond column: a row
// created before the snapshot column existed still carries a priced
// estimate, and its completion (whenever it lands) writes the observed
// duration into the new column. Keying the legacy formula on an empty
// millisecond column would re-price those rows from a zero unit price and
// book a delivered clip at nothing. A row that names a billing mode but
// carries no usable price — a hand-edited row can hold a missing or
// negative one — prices nothing and reads as cost unknown, never as a
// known zero or a negative credit; a per-million-tokens row in that state
// writes no usage figures at all, its own shape's rule.
func settleBill(task *rows.VideoTask) videoBill {
	snap, priceUsable := pricedSnapshot(task.PricingSnapshot)
	var bill videoBill
	switch {
	case snap.BillingMode == rows.BillingModeVideoToken && priceUsable:
		bill = tokenBill(task, snap.UnitPrice)
	case snap.BillingMode == rows.BillingModeVideoToken:
		bill = videoBill{}
	case snap.BillingMode == rows.BillingModeVideo && priceUsable:
		bill = perSecondBill(task, snap.UnitPrice)
	case snap.BillingMode == rows.BillingModeVideo:
		bill = unknownBill(task)
	default:
		bill = legacyBill(task)
	}
	return withInputImageOverage(task, bill)
}

// withInputImageOverage adds the input-picture surcharge one family's
// pricing page documents onto a settled bill: the pictures a task took
// past its row's free quota price per image at the row's own constant,
// and the one amount the bill carries is both sides at once — the
// caller's charge and the gateway's recorded cost rise by the same
// micros, the same-amount rule the page's own pricing states. A bill
// whose base cost is unknown stays unknown: an input surcharge on a
// bill that cannot be priced would book a partial cost as if the whole
// task were understood, and an unknown is what an unpriceable render
// settles as today. A row whose answer named no count, and a model no
// pricing row terms, adds nothing.
func withInputImageOverage(task *rows.VideoTask, bill videoBill) videoBill {
	if !bill.costKnown || task.UsageInputImages == nil || *task.UsageInputImages <= 0 {
		return bill
	}
	overage, ok := inputImageOverageMicros(task.ProviderModelName, *task.UsageInputImages)
	if !ok {
		return bill
	}
	bill.costMicros += overage
	return bill
}

// inputImageOverageMicros prices the pictures a task carried past its
// row's free quota at the row's per-image constant, read off the dialect
// layer's table of the vendor's published prices. The unit converts to
// integer micros first and the product is bounded before it multiplies —
// the same guards the token bill takes — so an amount the money column
// cannot hold is no bill at all rather than a wrapped one.
func inputImageOverageMicros(providerModel string, count int64) (int64, bool) {
	quota, price, ok := videos.MiniMaxInputImagePricing(providerModel)
	if !ok {
		return 0, false
	}
	excess := count - int64(quota)
	if excess <= 0 {
		return 0, false
	}
	unit, ok := microUnit(price)
	if !ok {
		return 0, false
	}
	if unit > 0 && excess > math.MaxInt64/unit {
		return 0, false
	}
	return excess * unit, true
}

// pricedSnapshot reads the pricing snapshot a submit stored on the row —
// the billing mode, the resolution tier, and the unit price, the three
// facts every later reader (the settlement's own billing, the
// served-model repricing's tier match) needs, read in one pass. An empty
// mode — an empty field, one that does not parse, or a mode this
// settlement does not read — is the legacy reading: the row predates the
// snapshot or was never priced, and bills the way rows always did. A mode
// with no usable price beside it (absent, negative — only hand-edited
// rows can carry either, the writer guards its own) is reported with
// ok=false so the caller reads the cost as unknown instead of billing a
// number that means nothing.
func pricedSnapshot(raw string) (pricingSnapshot, bool) {
	if raw == "" {
		return pricingSnapshot{}, false
	}
	var snap struct {
		BillingMode string   `json:"billing_mode"`
		Resolution  string   `json:"resolution"`
		UnitPrice   *float64 `json:"unit_price"`
	}
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return pricingSnapshot{}, false
	}
	switch snap.BillingMode {
	case rows.BillingModeVideo, rows.BillingModeVideoToken:
	default:
		return pricingSnapshot{}, false
	}
	if snap.UnitPrice == nil || *snap.UnitPrice < 0 || math.IsNaN(*snap.UnitPrice) {
		return pricingSnapshot{BillingMode: snap.BillingMode, Resolution: snap.Resolution}, false
	}
	return pricingSnapshot{BillingMode: snap.BillingMode, Resolution: snap.Resolution, UnitPrice: *snap.UnitPrice}, true
}

// unknownBill is the nothing-to-bill-on reading: the observed usage still
// lands on the request row, the charge stays zero, and the cost is
// unknown — never a known free bill.
func unknownBill(task *rows.VideoTask) videoBill {
	return videoBill{usageSeconds: task.UsageSeconds, usageMs: task.UsageMs}
}

// billableDurationMs is the duration a per-second bill prices on: the
// millisecond observation when the upstream reported one, otherwise the
// whole-second column raised to milliseconds — the same input the legacy
// formula reads, so a row the millisecond column missed can never
// undercharge. Zero means neither column saw a duration.
func billableDurationMs(task *rows.VideoTask) int64 {
	if task.UsageMs != nil && *task.UsageMs > 0 {
		return *task.UsageMs
	}
	if task.UsageSeconds > 0 {
		return int64(task.UsageSeconds) * 1000
	}
	return 0
}

// perSecondBill prices a snapshot-priced per-second row at the millisecond
// observation: the unit is the snapshot's own per-second price in micros,
// and the bill is that unit pro-rated over the observed milliseconds,
// rounded once at the end. The whole-second column is the projection the
// statistics and the CSV read, rounded from the same duration the money
// was computed from; the request row's millisecond figure is that same
// value, so the row always documents the exact basis of its own bill.
// No duration anywhere means the job's duration is unknown: the cost
// stays unknown, not a known zero.
func perSecondBill(task *rows.VideoTask, unitPrice float64) videoBill {
	ms := billableDurationMs(task)
	if ms <= 0 {
		return unknownBill(task)
	}
	unit, ok := microUnit(unitPrice)
	if !ok {
		return unknownBill(task)
	}
	seconds := int(math.Round(float64(ms) / 1000))
	// The product is converted through the same guard: a unit that converts
	// cleanly can still price past what the column holds once the observed
	// milliseconds multiply it.
	cost, ok := microsOf(math.Round(float64(unit) * float64(ms) / 1000))
	if !ok {
		return unknownBill(task)
	}
	return videoBill{
		costMicros:   cost,
		costKnown:    true,
		usageSeconds: seconds,
		usageMs:      &ms,
	}
}

// maxMicros is the first whole amount of micros an int64 cannot hold. Every
// float below it converts the same way on every platform.
var maxMicros = float64(uint64(1) << 63)

// microsOf converts an amount of micros into the integer the money columns
// hold. An amount the column cannot hold — negative, NaN, infinite, or at
// or past the int64 ceiling — reports false instead of converting: Go
// leaves an out-of-range float-to-integer conversion undefined, and what
// it produces differs by platform (amd64 yields the most negative value,
// arm64 saturates), so no caller may read the conversion's own result as
// the overflow signal. Such an amount always means no representable money
// is here: it bills nothing, reads as cost unknown, and never moves a
// key's spend in either direction.
func microsOf(amount float64) (micros int64, ok bool) {
	if !(amount >= 0 && amount < maxMicros) {
		return 0, false
	}
	return int64(amount), true
}

// microUnit converts a snapshot's unit price into integer micros. A price
// so large the conversion itself cannot be held is not a usable unit: such
// a price bills nothing and reads as cost unknown, never a negative that
// would credit the key's spend.
func microUnit(unitPrice float64) (unit int64, ok bool) {
	return microsOf(math.Round(unitPrice * microsPerYuan))
}

// tokenBill prices a per-million-tokens row from the token count the
// completion reported. The unit price converts to integer micros first,
// and the product divides by a million with the half going up, so a
// product landing exactly on a half-micro bills the micro above it
// instead of drifting a float below the point; the product is bounded
// before it multiplies so a huge-but-representable unit price cannot
// overflow the counter. A completion that never stated a usable count
// (missing, zero, negative — the wire layer's own gate) has no number to
// bill: the charge stays zero and the cost unknown — and the row, its
// shape's rule, writes no usage figures at all, observed duration
// included.
func tokenBill(task *rows.VideoTask, unitPrice float64) videoBill {
	if task.UsageTokens == nil || *task.UsageTokens <= 0 {
		return videoBill{}
	}
	unit, ok := microUnit(unitPrice)
	if !ok {
		return videoBill{}
	}
	tokens := *task.UsageTokens
	if unit > 0 && tokens > (math.MaxInt64-microsPerYuan/2)/unit {
		// No representable bill exists at this price; reading the cost as
		// unknown is the honest degradation, not a zero or a wrapped one.
		return videoBill{}
	}
	return videoBill{
		costMicros:   (tokens*unit + microsPerYuan/2) / microsPerYuan,
		costKnown:    true,
		outputTokens: int(tokens),
	}
}

// legacyBill is the pre-snapshot formula, to the micro: the observed whole
// seconds at the rate the submit-time estimate implies (estimate ÷ seconds
// asked). A row whose submit resolved no price reserves nothing, so the
// formula has no rate to read — that is the unpriced row. And a row the
// estimate did price still bills nothing when no duration was observed:
// without a length there is nothing to bill on, and the cost reads
// unknown — the same honesty a snapshot-priced row gets — rather than a
// known zero booked against a delivered clip.
func legacyBill(task *rows.VideoTask) videoBill {
	bill := videoBill{usageSeconds: task.UsageSeconds, usageMs: task.UsageMs}
	if task.EstimatedMicros > 0 && task.Seconds > 0 {
		bill.costMicros = int64(task.UsageSeconds) * (task.EstimatedMicros / int64(task.Seconds))
		bill.costKnown = bill.costMicros > 0
	}
	return bill
}

// terminalUpdate is the service-side spelling of a terminal transition's
// field set, mirroring the repository's terminalVideoTaskUpdate so the
// retire-a-task triples have one wording per layer rather than three per
// codebase.
func terminalUpdate(status, code string, now time.Time) map[string]any {
	return map[string]any{"status": status, "error_code": code,
		"error_message": "the upstream task window closed before completion", "updated_at": now}
}

// activeSweepCap bounds one sweep round's upstream queries: a backlog of
// due tasks that outgrows the cap rotates across rounds — the oldest rows
// go first, so nothing starves and no single round hammers the upstreams
// with every row at once.
const activeSweepCap = 50

// SweepExpired is the reaper's tick. Three passes in one round:
//
//  1. the active sweep: non-terminal tasks whose poll stamp is due —
//     nobody asked the upstream within the poll interval, however they
//     came to be unpolled — are claimed and queried, capped per round.
//     Completions settle through the same settle the request path uses;
//     terminal answers land through the same one-way write; a query that
//     fails changes nothing and the row retries next round;
//  2. the expiry: a row past its zombie horizon whose OWN query this
//     round answered still non-terminal moves to expired — the
//     query-confirmed conclusion, no longer the nobody-looked default.
//     A soft-failed query confirms nothing, accelerates nothing, and the
//     row waits for the next round;
//  3. the reconciliation: every completed-but-unsettled row gets its
//     charge — the settlement backstop the once-only settle leans on, so
//     a task nobody polls again still bills.
//
// Without a wired querier the first two passes have no upstream to ask:
// nothing can be confirmed, so nothing expires, and the round is the
// reconciliation alone. Rows are never deleted here or anywhere — the row
// is the billing evidence.
func (s *Service) SweepExpired(ctx context.Context, now time.Time) (int64, error) {
	now = now.UTC()
	moved, err := s.sweepDueTasks(ctx, now)
	if err != nil {
		return 0, err
	}
	unbilled, err := s.store.ListUnbilledCompletedVideoTasks(ctx)
	if err != nil {
		return moved, err
	}
	for i := range unbilled {
		s.settle(ctx, &unbilled[i], now)
	}
	return moved, nil
}

// sweepDueTasks runs the active sweep and the query-confirmed expiry, and
// answers with the rows it expired. The claim is the throttle and the
// mutual exclusion at once: the key-less claim variant interlocks with
// the client path's through the same last_polled_at CAS, so a task a
// client polled this instant is not queried again here, and a task this
// round claimed is not re-polled by a client for the interval.
func (s *Service) sweepDueTasks(ctx context.Context, now time.Time) (int64, error) {
	if s.querier == nil {
		return 0, nil
	}
	due, err := s.store.ListVideoTasksDueForPoll(ctx, now.Add(-s.interval), activeSweepCap)
	if err != nil {
		return 0, err
	}
	// A row this round's own query confirmed still non-terminal past its
	// horizon: the only rows the expiry pass may bury.
	confirmed := make([]string, 0)
	queried, unconfirmed := 0, 0
	for i := range due {
		if !s.claimTaskForSweep(ctx, &due[i], now) {
			// A lost claim is the interlock working — the client path owns
			// this round for the row — not a query that failed, and it
			// counts toward nothing.
			continue
		}
		queried++
		status, ok := s.queryAndLandTask(ctx, &due[i], now)
		if !ok {
			unconfirmed++
			continue
		}
		if !rows.VideoTaskTerminal(status) && due[i].ExpiresAt != nil && due[i].ExpiresAt.Before(now) {
			confirmed = append(confirmed, due[i].ID)
		}
	}
	if unconfirmed > 0 {
		// One line per round, only when it happened: the failed queries
		// are the round's operational fact — the rows involved stay
		// non-terminal and retry — not an incident worth a line each.
		logger.Warn("video sweep: upstream queries left rows unconfirmed; they stay non-terminal and retry next round",
			zap.Int("queried", queried), zap.Int("unconfirmed", unconfirmed))
	}
	if len(confirmed) == 0 {
		return 0, nil
	}
	expired, err := s.store.ExpireConfirmedVideoTasks(ctx, confirmed, now)
	if err != nil {
		return 0, err
	}
	for i := range expired {
		// Each buried row's own notification — the write's read-back is
		// exactly the set the expiry landed on, so no row hears of its
		// expiry twice and no raced row (buried by nobody) hears of it
		// at all.
		s.notifyCallback(&expired[i])
	}
	return int64(len(expired)), nil
}

// claimTaskForSweep stamps one task for the sweep's round: the key-less
// claim interlocks with the client path's through the same CAS, so a task
// a client polled this instant is not queried again here. A lost claim is
// not a failure — someone else owns this round for the row.
func (s *Service) claimTaskForSweep(ctx context.Context, task *rows.VideoTask, now time.Time) bool {
	var prev time.Time
	if task.LastPolledAt != nil {
		prev = *task.LastPolledAt
	}
	claimed, err := s.store.ClaimVideoTaskPollForSweep(ctx, task.ID, prev, now)
	return err == nil && claimed
}

// queryAndLandTask asks the upstream about one claimed task — the same
// query the routed poll runs, over the task's own snapshots — and lands
// the answer through the same field set and the same one-way guard a poll
// writes; a completion settles exactly once from the row's own snapshot
// with the observed usage merged in. ok=false covers the unconfirmed
// span — a query error, a querier answering outside the vocabulary, a
// write that lost a terminal race — and the caller reads it as "this row
// learned nothing this round".
func (s *Service) queryAndLandTask(ctx context.Context, task *rows.VideoTask, now time.Time) (string, bool) {
	result, err := s.querier.QueryTask(ctx, *task)
	if err != nil {
		return "", false
	}
	if !s.landTask(ctx, task, result, now) {
		return "", false
	}
	return result.Status, true
}

// SweepProviderTasks runs the active sweep's query over every in-flight
// task one provider owns — the best-effort round the provider-change and
// last-key-deleted paths run BEFORE their expiry, so a completion the
// vendor already finished settles instead of being buried unbilled, a
// terminal answer lands on the row, and the expiry that follows buries
// only what the answers left non-terminal. Best effort by design: the
// caller decides what a failure here means (it should not block the
// change — the expiry still runs, and the next sweep retries), and each
// task's own soft failures are the sweep's to swallow.
func (s *Service) SweepProviderTasks(ctx context.Context, providerID uint, now time.Time) error {
	now = now.UTC()
	if s.querier == nil {
		return nil
	}
	tasks, err := s.store.ListProviderInFlightVideoTasks(ctx, providerID)
	if err != nil {
		return err
	}
	for i := range tasks {
		if !s.claimTaskForSweep(ctx, &tasks[i], now) {
			continue
		}
		s.queryAndLandTask(ctx, &tasks[i], now)
	}
	return nil
}

// ExpireProviderTasks is the provider-change hook: after a provider's
// destination version moves, every in-flight task issued by an older
// destination is expired — its upstream task id is unqueryable at the new
// destination, and pretending otherwise would strand it until the
// horizon anyway. Each row this buried notifies its callback endpoint
// exactly once, like any other expired landing.
func (s *Service) ExpireProviderTasks(ctx context.Context, providerID uint, newDestinationVersion int, now time.Time) (int64, error) {
	now = now.UTC()
	expired, err := s.store.ExpireProviderInFlightVideoTasks(ctx, providerID, newDestinationVersion, now)
	if err != nil {
		return 0, err
	}
	for i := range expired {
		s.notifyCallback(&expired[i])
	}
	return int64(len(expired)), nil
}

// notifyCallback hands one terminal landing's notification to the sink,
// fire-and-forget: the delivery runs on its own goroutine (or inline,
// under the test seam), the observation that landed the terminal state
// never waits for the POST, and a sink that is absent or a task that
// asked for no callback costs nothing at all — not a goroutine, not a
// read, not a line. The task row is copied: the caller keeps mutating
// its own copy after this returns.
func (s *Service) notifyCallback(task *rows.VideoTask) {
	if s.callbacks == nil || task.CallbackURL == "" {
		return
	}
	snapshot := *task
	s.spawnDelivery(func() { s.deliverCallback(snapshot) })
}

// deliverCallback runs one notification with the panic guard the
// fire-and-forget contract needs: a sink that panics must not take a
// poll request (inline deliveries) or a whole goroutine (asynchronous
// ones) down with it — one logged line, nothing retried, the task's
// state unaffected.
func (s *Service) deliverCallback(task rows.VideoTask) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("video callback: delivery panicked; nothing retries and the task's state stands",
				zap.String("task_id", task.ID), zap.Any("panic", r))
		}
	}()
	s.callbacks.DeliverCallback(context.Background(), task)
}

// NotifyExpiredTasks is the notification seam for the rows OTHER paths
// buried without passing through this state machine — the provider
// destination-change and last-key-deleted expiries, which run inside
// their own transactions against the repository directly and hand over
// only the rows their own writes actually buried. Each row notifies
// once, through the same sink and the same fire-and-forget guard a
// landing here runs; a callback-less row and an unwired sink notify
// nothing. The caller's context is deliberately not carried: the
// delivery is fire-and-forget, detached from the request whose bury
// produced the rows.
func (s *Service) NotifyExpiredTasks(tasks []rows.VideoTask) {
	for i := range tasks {
		s.notifyCallback(&tasks[i])
	}
}

// StartReaper runs SweepExpired on a ticker until the context is
// cancelled. Started by serve assembly, not by NewService, so tests and
// short-lived commands decide for themselves whether a sweeper runs.
func (s *Service) StartReaper(ctx context.Context, every time.Duration) {
	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				// The ticker's stamps carry the process's local zone; the
				// sweep's writes and comparisons are UTC, so the zone is
				// normalized at the boundary — a mixed-zone stamp would
				// compare wrong in the store's text-sorted timestamps.
				if _, err := s.SweepExpired(ctx, now.UTC()); err != nil {
					// Logged by nothing here on purpose: the next tick
					// retries, and a sweeper that spammed the log every
					// minute during a transient database hiccup would be
					// its own incident.
					continue
				}
			}
		}
	}()
}

package videotask

// The extension conversation: continuing one completed job's film with a
// new segment. The state machine owns the source checks and the new row;
// the submit itself is the Extender face's, like the cancel verb is the
// Canceler's — the caller that holds the source task's dialect and
// credentials dials it.
//
// The rule the order encodes, each check its own refusal:
//
//  1. ownership — a foreign or unknown id is the same miss;
//  2. the source is completed — freshened from upstream first, since a
//     caller that never polled would otherwise be refused for a completion
//     the vendor already finished;
//  3. the source's result link still stands inside the vendors' 24-hour
//     window — the extension feeds the finished film back as the dialect's
//     own extension input, and a link past the window is one no upstream
//     serves anymore;
//  4. the source's row documents an extension channel — a job on a row
//     whose page has none (and a name no page covers) cannot ride one;
//  5. the source's observed length sits inside the channel's documented
//     source bounds.
//
// Then the routing: the extension is pinned to the source task's own
// candidate — it does not walk the candidate chain, because a continuation
// that answered from a different model would not be a continuation — and
// a candidate deleted or disabled since the source submitted is refused,
// not re-routed. The new row is priced like any submit: the reservation
// runs at the total seconds the dialect submits (the source's observed
// length plus the segment, capped at the row's longest documented clip —
// the figure the vendors bill the extension by), settled afterwards from
// what is observed. The row names its source, and the wire renders that
// name where the API's remixed_from_video_id always read null before.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
)

// ExtensionAsk is one extension call as the state machine reads it: the
// prompt that continues the film, the segment seconds the caller asked
// for, and the request id the action's audit row rides under.
type ExtensionAsk struct {
	Prompt    string
	Seconds   int
	RequestID string
}

// ExtensionSubmission is what one extension submit earned: the upstream's
// task id for the new job, and the destination that issued it.
type ExtensionSubmission struct {
	ProviderTaskID     string
	DestinationVersion int
}

// ExtensionRefusal says the source task cannot be extended, and why — the
// sentence the caller's 400 carries.
type ExtensionRefusal struct {
	Message string
}

func (e *ExtensionRefusal) Error() string { return e.Message }

// ErrExtenderUnavailable is what an extension answers when no submitter
// is wired: the task domain cannot dial the dialect it pinned, so the ask
// cannot be served. The kernel vocabulary carries the same word behind
// its own port.
var ErrExtenderUnavailable = rows.ErrExtenderUnavailable

// extensionSourceSeconds answers the length an extension starts from: the
// source's observed duration when its completion reported one, the
// seconds the source itself asked for when it did not — the best
// knowledge the row holds. The vendors' source bounds are whole-second
// figures, so the row's whole-second projection is the reading.
func extensionSourceSeconds(source *rows.VideoTask) int {
	if source.UsageSeconds > 0 {
		return source.UsageSeconds
	}
	return source.Seconds
}

// marshalExtensionSnapshot writes the row's request snapshot for an
// extension: the ask itself, the same routing-relevant view the parser
// read — the caller's own fields and nothing the gateway added.
func marshalExtensionSnapshot(ask ExtensionAsk) (string, error) {
	b, err := json.Marshal(struct {
		Prompt  string `json:"prompt"`
		Seconds int    `json:"seconds"`
	}{Prompt: ask.Prompt, Seconds: ask.Seconds})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Extend continues one owned, completed job's film: the source checks,
// the pinned submit, the new row — priced, budget-checked, and named
// after its source — in that order, each refusal its own sentence. The
// returned row is the NEW task on success; on a refusal it is the source
// row the refusal was judged against (nil when even that never loaded),
// so the caller's audit can say which job the ask named.
func (s *Service) Extend(ctx context.Context, apiKeyID uint, id string, ask ExtensionAsk, now time.Time) (*rows.VideoTask, error) {
	now = now.UTC()
	source, err := s.store.FindVideoTaskForOwner(ctx, apiKeyID, id)
	if err != nil {
		return nil, err
	}
	// The completed reading is freshened, not trusted: a caller that
	// never polled may be asking about a completion the upstream already
	// finished, and a refusal on the row's own stale state would answer
	// the wrong fact. Terminal rows cannot change, so only the two
	// non-terminal states owe the query — the same race-guard rule the
	// cancel conversation runs before its own consequential dial.
	if source.Status == rows.VideoTaskPending || source.Status == rows.VideoTaskProcessing {
		s.observeFresh(ctx, source, now)
	}
	if source.Status != rows.VideoTaskCompleted {
		return source, &ExtensionRefusal{Message: fmt.Sprintf(
			"this video job is not completed (status: %s); only a completed job can be extended", source.Status)}
	}
	// The result link's own clock: the completion observation plus the
	// window the wire's expires_at reports. A source whose link has
	// passed it is named as such — the one refusal whose fix (re-submit a
	// fresh job and extend that) is a different ask entirely.
	if source.UpstreamCompletedAt == nil || now.After(source.UpstreamCompletedAt.Add(videos.ResultURLWindow)) {
		return source, &ExtensionRefusal{Message: "the source film's result link has expired; extensions must start from a result still inside its 24-hour window"}
	}
	// The row's own channel: whether its page documents an extension at
	// all, and whether the source's observed length stands inside that
	// channel's bounds. An unlisted name is the same refusal as a row
	// whose page documents none — neither has a channel to ride.
	capability, _ := videos.ModelCapabilityByName(source.ProviderModelName)
	observed := extensionSourceSeconds(source)
	if reason, ok := capability.ExtendRefusal(source.ProviderModelName, observed); !ok {
		return source, &ExtensionRefusal{Message: reason}
	}
	// The pinned mapping: the extension submits to the source task's own
	// candidate, never a re-route. A candidate deleted or disabled since
	// the source submitted — or one whose billing mode drifted off the
	// video modes, which would settle the extension on numbers that mean
	// something else — is refused, not re-routed.
	cand, err := s.store.FindModelCandidateByID(ctx, source.CandidateID)
	if err != nil {
		if errors.Is(err, rows.ErrNotFound) {
			return source, &ExtensionRefusal{Message: "the source job's model mapping is no longer available"}
		}
		return nil, err
	}
	if cand.ManagementStatus != rows.ModelCandidateStatusEnabled {
		return source, &ExtensionRefusal{Message: "the source job's model mapping is no longer available"}
	}
	switch mode := rows.NormalizeBillingMode(cand.BillingMode); mode {
	case rows.BillingModeVideo, rows.BillingModeVideoToken:
	default:
		return source, &ExtensionRefusal{Message: "the source job's model mapping is no longer available"}
	}
	if s.extender == nil {
		return source, ErrExtenderUnavailable
	}
	total := capability.ExtensionDuration(observed, ask.Seconds)
	submission, err := s.extender.SubmitExtension(ctx, *source, ask, total)
	if err != nil {
		return source, err
	}
	snapshot, err := marshalExtensionSnapshot(ask)
	if err != nil {
		return source, err
	}
	task := &rows.VideoTask{
		APIKeyID: source.APIKeyID,
		ModelID:  source.ModelID, ModelName: source.ModelName,
		CandidateID: source.CandidateID, ProviderID: source.ProviderID,
		ProviderModelName:  source.ProviderModelName,
		ProviderTaskID:     submission.ProviderTaskID,
		DestinationVersion: submission.DestinationVersion,
		RequestID:          ask.RequestID,
		RequestSnapshot:    snapshot,
		Size:               source.Size,
		Seconds:            total,
		RemixedFromVideoID: source.ID,
	}
	// The pricing, the budget gate, and the row all ride the ordinary
	// submit path: the reservation prices the total seconds the dialect
	// submits, and settlement later bills what is observed — the same
	// reserve-as-upper-bound shape every render takes.
	if err := s.Create(ctx, task, now); err != nil {
		return source, err
	}
	return task, nil
}

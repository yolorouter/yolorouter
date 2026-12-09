package repository

// The video task store. Deliberately thin: the state machine's rules
// (one-way transitions, who may flip what) live in the videotask service
// so there is one place that knows them; these are the reads and writes
// it is built from, each a single statement a transaction can compose.

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/yolorouter/yolorouter/internal/model"
)

// videoTaskNonTerminal lists the statuses the state machine may still
// leave. Named once because it is the identity of the one-way rule —
// every guarded write matches against this list, and a second spelling
// would be a second rule.
var videoTaskNonTerminal = []string{model.VideoTaskPending, model.VideoTaskProcessing}

// ErrVideoTaskNotFound is the store's one miss: the caller asked for a
// task that does not exist — or exists under another key, which the
// ownership-filtered reads make indistinguishable on purpose.
var ErrVideoTaskNotFound = errors.New("video task not found")

// CreateVideoTask inserts one accepted task.
func CreateVideoTask(db *gorm.DB, task *model.VideoTask) error {
	return db.Create(task).Error
}

// FindVideoTaskForOwner reads one task under the owning key's filter.
func FindVideoTaskForOwner(db *gorm.DB, apiKeyID uint, id string) (*model.VideoTask, error) {
	var task model.VideoTask
	err := db.Where("api_key_id = ? AND id = ?", apiKeyID, id).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrVideoTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// FindVideoTaskByRequestID reads the task whose submit wrote the named
// request_logs row — the join the console's video playback route uses to
// resolve a finished column's clip from its audit id. The caller owns the
// ownership check (task → key → account): this read is by the globally
// unique request id alone.
func FindVideoTaskByRequestID(db *gorm.DB, requestID string) (*model.VideoTask, error) {
	var task model.VideoTask
	err := db.Where("request_id = ?", requestID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrVideoTaskNotFound
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

// ClaimVideoTaskPoll compare-and-sets last_polled_at for a task that is
// due a poll: the update matches only while the stored stamp is still the
// one the caller read (nil meaning never polled), so two racing pollers
// cannot both believe they won — the loser's update affects zero rows and
// reports not-ok. The stamp is claimed BEFORE the upstream query: a query
// that never returns still costs the next poller its interval, which is
// the throttle working, and a lost claim leaves the winner's stamp in
// place rather than doubling the upstream traffic.
func ClaimVideoTaskPoll(db *gorm.DB, apiKeyID uint, id string, prev, next time.Time) (bool, error) {
	return claimVideoTaskPoll(db.Model(&model.VideoTask{}).
		Where("api_key_id = ? AND id = ?", apiKeyID, id), prev, next)
}

// ClaimVideoTaskPollForSweep is the claim the background sweep uses: the
// same compare-and-set with the same stamp semantics, minus the owning
// key's filter — the sweep sweeps tasks from every owner, and the probe
// rows (whose api_key_id is NULL by design and can never match a key's
// claim) are exactly the rows it exists to retire. One stamp, two
// claimants: the client path's claim and this one interlock through the
// same CAS, so a task a client polled this instant is not queried again
// by the sweep in the same breath.
func ClaimVideoTaskPollForSweep(db *gorm.DB, id string, prev, next time.Time) (bool, error) {
	return claimVideoTaskPoll(db.Model(&model.VideoTask{}).
		Where("id = ?", id), prev, next)
}

// claimVideoTaskPoll is the compare-and-set both claim variants share —
// one spelling of the stamp rule, so the throttle can never mean two
// things on the two paths that lean on it.
func claimVideoTaskPoll(scope *gorm.DB, prev, next time.Time) (bool, error) {
	q := scope.Where("status IN ?", videoTaskNonTerminal)
	if prev.IsZero() {
		q = q.Where("last_polled_at IS NULL")
	} else {
		q = q.Where("last_polled_at = ?", prev)
	}
	tx := q.Updates(map[string]any{"last_polled_at": next, "updated_at": next})
	if tx.Error != nil {
		return false, tx.Error
	}
	return tx.RowsAffected > 0, nil
}

// ListVideoTasksDueForPoll reads the non-terminal tasks whose poll stamp
// is due — never polled, or last polled before the given floor — ordered
// longest-unpolled first: rows nothing has ever asked precede rows with a
// stamp, and among stamped rows the oldest stamp leads, with creation
// time as the tiebreak. A backlog that outgrows one sweep's cap therefore
// rotates across rounds by staleness — a row whose queries keep failing
// falls behind whatever was asked longer ago instead of pinning the head
// of the queue and starving everything behind it. The read proposes; the
// claim decides.
func ListVideoTasksDueForPoll(db *gorm.DB, olderThan time.Time, limit int) ([]model.VideoTask, error) {
	var tasks []model.VideoTask
	err := db.
		Where("status IN ? AND (last_polled_at IS NULL OR last_polled_at < ?)", videoTaskNonTerminal, olderThan).
		Order("CASE WHEN last_polled_at IS NULL THEN 0 ELSE 1 END ASC, last_polled_at ASC, created_at ASC").
		Limit(limit).
		Find(&tasks).Error
	return tasks, err
}

// ListProviderInFlightVideoTasks reads every non-terminal task one
// provider owns, whatever destination issued it — the set the
// provider-change and last-key-deleted paths query best-effort before
// their expiry, and the set whose already-stranded rows the querier
// answers for in band.
func ListProviderInFlightVideoTasks(db *gorm.DB, providerID uint) ([]model.VideoTask, error) {
	var tasks []model.VideoTask
	err := db.Where("provider_id = ? AND status IN ?", providerID, videoTaskNonTerminal).
		Order("created_at ASC").
		Find(&tasks).Error
	return tasks, err
}

// SaveVideoTaskPollResult writes a poll's outcome under the state
// machine's one-way rule: the update matches only when the status is
// still non-terminal, so a transition that lost a race to a terminal
// write is discarded rather than resurrecting a finished task.
func SaveVideoTaskPollResult(db *gorm.DB, id string, result map[string]any, now time.Time) (bool, error) {
	tx := db.Model(&model.VideoTask{}).
		Where("id = ? AND status IN ?", id, videoTaskNonTerminal).
		Updates(result)
	if tx.Error != nil {
		return false, tx.Error
	}
	return tx.RowsAffected > 0, nil
}

// terminalVideoTaskUpdate is the one writer of a terminal transition's
// field set, so the status, its code, and its message cannot drift into
// three spellings across the paths that retire tasks.
func terminalVideoTaskUpdate(status, code, message string, now time.Time) map[string]any {
	return map[string]any{"status": status, "error_code": code, "error_message": message, "updated_at": now}
}

// ExpireConfirmedVideoTasks expires exactly the rows the caller's own
// queries confirmed still non-terminal past their horizon: the sweep
// names the ids its queries answered this round, and the WHERE re-asserts
// both facts — non-terminal, past the horizon — so a row that turned
// terminal between the query and this write is left standing, and a row
// whose completion settled is never buried unbilled. Terminal rows
// are never touched and never deleted — expiry is a state transition,
// not cleanup, and "expired" reads as a query-confirmed conclusion.
// The rows the write actually expired are returned (read back under the
// write's own updated-at stamp, exact because an expired row is
// write-stable from here on), so the caller can say — per row, not per
// count — what this round buried and owes its caller a notification.
func ExpireConfirmedVideoTasks(db *gorm.DB, ids []string, now time.Time) ([]model.VideoTask, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	tx := db.Model(&model.VideoTask{}).
		Where("id IN ? AND status IN ? AND expires_at IS NOT NULL AND expires_at < ?", ids, videoTaskNonTerminal, now).
		Updates(terminalVideoTaskUpdate(model.VideoTaskExpired, "task_expired",
			"the upstream task window closed before completion", now))
	if tx.Error != nil || tx.RowsAffected == 0 {
		return nil, tx.Error
	}
	return readRowsExpiredBy(db, ids, now)
}

// readRowsExpiredBy reads back the rows one bulk expiry write just
// buried: the write's own WHERE facts re-asserted against the stamp the
// write itself stored, which no other writer of these rows can be
// holding (a terminal row is never updated again except by the
// completed-billed CAS, a different status). Exact under the
// one-writer-per-stamp rule the expiry writes already run on.
func readRowsExpiredBy(db *gorm.DB, ids []string, now time.Time) ([]model.VideoTask, error) {
	var rows []model.VideoTask
	err := db.Where("id IN ? AND status = ? AND updated_at = ?", ids, model.VideoTaskExpired, now).
		Find(&rows).Error
	return rows, err
}

// ExpireProviderInFlightVideoTasks is the provider-change hook: when a
// provider's destination changes (base URL, protocol), every task id that
// destination issued is unqueryable at the new one, so its non-terminal
// tasks are expired rather than left to poll a destination that cannot
// know them. The rows the write actually expired are returned, the same
// read-back the confirmed expiry does, so the caller knows exactly which
// rows changed.
func ExpireProviderInFlightVideoTasks(db *gorm.DB, providerID uint, exceptDestinationVersion int, now time.Time) ([]model.VideoTask, error) {
	tx := db.Model(&model.VideoTask{}).
		Where("provider_id = ? AND destination_version != ? AND status IN ?", providerID, exceptDestinationVersion, videoTaskNonTerminal).
		Updates(terminalVideoTaskUpdate(model.VideoTaskExpired, "provider_destination_changed",
			"the provider address changed after this task was submitted", now))
	if tx.Error != nil || tx.RowsAffected == 0 {
		return nil, tx.Error
	}
	var rows []model.VideoTask
	err := db.Where("provider_id = ? AND destination_version != ? AND status = ? AND updated_at = ?",
		providerID, exceptDestinationVersion, model.VideoTaskExpired, now).Find(&rows).Error
	return rows, err
}

// CreateVideoCallbackAudit writes the request_logs row one callback
// notification leaves — the gateway's own outbound POST's outcome, under
// the callback source word: which task, which target host, what the one
// delivery attempt came to. Best-effort by the caller's contract, like
// every other video action audit row.
func CreateVideoCallbackAudit(db *gorm.DB, requestID string, apiKeyID uint, modelName string,
	statusCode int, path, failReason, detail string) error {
	row := &model.RequestLog{
		RequestID:   requestID,
		APIKeyID:    &apiKeyID,
		ModelName:   modelName,
		StatusCode:  statusCode,
		RequestPath: path,
		Source:      model.RequestLogSourceVideoCallback,
		// The delivery's own sentence: which task was announced where, and
		// how the one attempt ended — the field the request-log views
		// render as the row's explanation.
		AttemptsDetail: &detail,
	}
	if failReason != "" {
		row.FailReason = &failReason
	}
	return CreateRequestLog(db, row)
}

// ListVideoTasksFilter is the admin list's query shape. Every field is
// optional; zero values mean "no filter on this axis".
type ListVideoTasksFilter struct {
	APIKeyID uint
	ModelID  uint
	Status   string
	Page     int
	PageSize int
}

// ListVideoTasks reads one page of tasks, newest first.
func ListVideoTasks(db *gorm.DB, f ListVideoTasksFilter) ([]model.VideoTask, int64, error) {
	q := db.Model(&model.VideoTask{})
	if f.APIKeyID != 0 {
		q = q.Where("api_key_id = ?", f.APIKeyID)
	}
	if f.ModelID != 0 {
		q = q.Where("model_id = ?", f.ModelID)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	pageSize := f.PageSize
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 50
	}
	page := f.Page
	if page <= 0 {
		page = 1
	}
	var tasks []model.VideoTask
	err := q.Order("created_at DESC").Limit(pageSize).Offset((page - 1) * pageSize).Find(&tasks).Error
	return tasks, total, err
}

// SumInFlightVideoEstimated totals the submit-time cost bounds of one
// key's unfinished tasks: what the budget gate must reserve against, on
// top of what has already been spent. A completed-but-unsettled row
// counts too — its charge is coming, exactly once, and the window
// between the observation and the settle must not be a hole the next
// submit slips through. Unpriced tasks contribute nothing — there is no
// number to reserve.
func SumInFlightVideoEstimated(db *gorm.DB, apiKeyID uint) (int64, error) {
	var sum struct{ Total int64 }
	err := db.Model(&model.VideoTask{}).
		Select("COALESCE(SUM(estimated_micros), 0) AS total").
		Where("api_key_id = ? AND billed = ? AND (status IN ? OR status = ?)",
			apiKeyID, false, videoTaskNonTerminal, model.VideoTaskCompleted).
		Scan(&sum).Error
	return sum.Total, err
}

// ListUnbilledCompletedVideoTasks returns the rows the reaper's
// reconciliation pass settles: completed, never charged, in no
// particular order — the billed compare-and-set decides the winner, not
// the walk.
func ListUnbilledCompletedVideoTasks(db *gorm.DB) ([]model.VideoTask, error) {
	var tasks []model.VideoTask
	err := db.Where("status = ? AND billed = ?", model.VideoTaskCompleted, false).
		Limit(500).Find(&tasks).Error
	return tasks, err
}

// ChargeVideoTask settles one completed task exactly once: the billed
// compare-and-set claims the row, and only the claimer books the charge
// on the owning key's spend. Both writes share a transaction so a task
// can never read billed while its charge is missing. Returns false when
// the row was already settled — the caller treats that as idempotent
// success, not a race lost.
func ChargeVideoTask(db *gorm.DB, taskID string, micros int64, servedModelPriceFallback bool, now time.Time) (bool, error) {
	var applied bool
	err := db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.VideoTask{}).
			Where("id = ? AND billed = ? AND status = ?", taskID, false, model.VideoTaskCompleted).
			Updates(map[string]any{"billed": true, "billed_micros": micros, "served_model_price_fallback": servedModelPriceFallback, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		applied = res.RowsAffected > 0
		if !applied {
			return nil
		}
		if micros == 0 {
			return nil
		}
		return tx.Model(&model.APIKey{}).
			Where("id = (SELECT api_key_id FROM video_tasks WHERE id = ?)", taskID).
			Update("budget_spent_micros", gorm.Expr("budget_spent_micros + ?", micros)).Error
	})
	return applied, err
}

// FindModelCandidateByProviderAndModelName reads the candidate that maps
// one provider model name on one provider — the served-model lookup: the
// upstream names the model that actually rendered a task, and that
// model's own candidate prices it, whichever gateway model the candidate
// lives under (the (model_id, provider_id) unique key puts prime and
// standard on different rows, so the search crosses models). Several
// gateway mappings may name the same provider model; the first stored
// candidate speaks for its price, an operator prices a vendor model once.
func FindModelCandidateByProviderAndModelName(db *gorm.DB, providerID uint, providerModelName string) (*model.ModelCandidate, error) {
	var c model.ModelCandidate
	if err := db.Where("provider_id = ? AND provider_model_name = ?", providerID, providerModelName).
		Order("id ASC").First(&c).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// UpdateRequestLogVideoSettlement back-fills the request_logs row a video
// submit wrote with the settlement digest — the cost the charge decided,
// the usage in the billing unit the row settled in, and the pricing
// snapshot that decided it — minutes or days after the request itself
// ended. The projection that puts video bills into the same analytics
// every per-request bill already feeds, one billing unit per row: a
// per-second bill carries its seconds and the exact milliseconds the
// money was computed from, a per-million-tokens bill carries its output
// token count and no duration at all. cost_known rides with the cost, so
// a settlement that observed no usable usage (or found no price to read)
// records cost_micros=0 with cost_known=false rather than reading as a
// known free bill. A miss (no row, or a task created before the linking
// column existed, whose request_id is empty) is not an error: the charge
// itself already landed, and the projection is best-effort by design.
func UpdateRequestLogVideoSettlement(db *gorm.DB, requestID string, micros int64, costKnown bool, seconds int, usageMs *int64, outputTokens int, snapshot string) error {
	if requestID == "" {
		return nil
	}
	return db.Model(&model.RequestLog{}).
		Where("request_id = ?", requestID).
		Updates(map[string]any{
			"cost_micros":            micros,
			"cost_known":             costKnown,
			"usage_seconds":          seconds,
			"usage_ms":               usageMs,
			"output_tokens":          outputTokens,
			"video_pricing_snapshot": snapshot,
		}).Error
}

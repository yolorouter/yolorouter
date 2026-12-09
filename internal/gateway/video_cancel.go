package gateway

// The cancel route: POST /v1/videos/{id}/cancel. Like the resource and
// content routes it is a task-domain read-style request, not a relay —
// nothing routes to a provider here except the cancellation itself,
// which the task domain drives after checking the upstream's fresh
// state. The caller's answers: 200 with the cancelled job resource, 404
// for a foreign or unknown id (the same miss every job route answers
// with), 400 for a job already terminal or a vendor with no cancel
// route, and 409 when the upstream's actual state forbids the
// cancellation — already finished, already rendering, or unconfirmed.
// Every answered cancel that reaches the video domain leaves one audit
// row beside the task's own submit row, so the action is visible in the
// same trail every other caller action lands in; the 404 (nothing was
// acted on) and a store failure (nothing was decided) write none.

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yolorouter/yolorouter/pkg/logger"
	"go.uber.org/zap"
)

// Stable audit outcome words for the answers that are not a
// cancellation. A success row carries none — its 200 status says it.
const (
	auditCancelTerminal    = "video_cancel_terminal"
	auditCancelUnsupported = "video_cancel_unsupported"
	auditCancelRunning     = "video_cancel_running"
	auditCancelUnconfirmed = "video_cancel_unconfirmed"
)

// CancelVideoResource handles POST /v1/videos/{id}/cancel: the caller's
// ask to stop a queued job, judged against the upstream's fresh state
// before any cancellation verb is sent. A foreign or unknown id is the
// same 404, so existence is not confirmed across keys.
func CancelVideoResource(svc *Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		proto := IngressProtocolForContext(c)
		rid := requestIDFor(c)
		apiKey, ok := gatewayAPIKeyFromContext(c)
		if !ok {
			WriteIngressError(c, proto, http.StatusInternalServerError, errTypeServer, "missing gateway auth context", rid)
			return
		}
		if rejectInvalidKey(c, proto, apiKey, rid) {
			return
		}
		task, verdict, err := svc.videoTasks.Cancel(c.Request.Context(), apiKey.ID, c.Param("id"), time.Now().UTC())
		if errors.Is(err, ErrVideoTaskNotFound) {
			WriteIngressError(c, proto, http.StatusNotFound, errTypeInvalidRequest, "no such video job", rid)
			return
		}
		if errors.Is(err, ErrVideoTaskTerminal) {
			// The row's own terminal state is the fact to answer with: the
			// ask arrived after the task had finished, whatever way it
			// finished. The refusal carries the row when one was loaded;
			// the guard keeps a sparser adapter honest rather than
			// panicking on the state name.
			state := "finished"
			if task != nil {
				state = task.Status
			}
			svc.recordVideoCancelAudit(c, apiKey.ID, taskModelName(task), http.StatusBadRequest, auditCancelTerminal,
				fmt.Sprintf("cancel refused for video job %s: already %s", taskIDOr(task), state))
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest,
				fmt.Sprintf("this video job is already finished (status: %s) and cannot be cancelled", state), rid)
			return
		}
		if errors.Is(err, ErrCancelUnsupported) {
			// A local verdict, reached without dialling anything: the
			// vendor behind this job documents no cancel route.
			svc.recordVideoCancelAudit(c, apiKey.ID, taskModelName(task), http.StatusBadRequest, auditCancelUnsupported,
				fmt.Sprintf("cancel refused for video job %s: its upstream does not support cancellation", taskIDOr(task)))
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest,
				"the upstream for this job does not support cancellation", rid)
			return
		}
		if err != nil {
			// A store failure: nothing was decided, so there is nothing to
			// audit — the caller's 500 is the outage, not a verdict.
			WriteIngressError(c, proto, http.StatusInternalServerError, errTypeServer, "internal error", rid)
			return
		}
		switch verdict {
		case VideoCancelVerdictCancelled:
			svc.recordVideoCancelAudit(c, apiKey.ID, task.ModelName, http.StatusOK, "",
				fmt.Sprintf("cancelled video job %s at the caller's request; nothing was billed", task.ID))
			c.JSON(http.StatusOK, renderVideoResource(task))
		case VideoCancelVerdictUpstreamTerminal:
			// The fresh answer already landed on the row — a completion
			// settled, a failure recorded. The caller's answer names the
			// state that beat the cancellation there.
			svc.recordVideoCancelAudit(c, apiKey.ID, task.ModelName, http.StatusConflict, auditCancelTerminal,
				fmt.Sprintf("cancel refused for video job %s: the upstream already finished it (%s); the answer was recorded and settled", task.ID, task.Status))
			WriteIngressError(c, proto, http.StatusConflict, errTypeInvalidRequest,
				fmt.Sprintf("the upstream already finished this job (status: %s); nothing was cancelled", task.Status), rid)
		case VideoCancelVerdictUpstreamRunning:
			svc.recordVideoCancelAudit(c, apiKey.ID, task.ModelName, http.StatusConflict, auditCancelRunning,
				fmt.Sprintf("cancel refused for video job %s: the upstream is already rendering it; the job continues", task.ID))
			WriteIngressError(c, proto, http.StatusConflict, errTypeInvalidRequest,
				"the upstream is already rendering this job; it can no longer be cancelled and will settle as usual", rid)
		case VideoCancelVerdictUpstreamUnknown:
			// Two corners wear this verdict — an upstream that could not
			// be asked at all, and one that took the verb but would not
			// confirm it — so the answer speaks of the confirmation, not
			// of the asking.
			svc.recordVideoCancelAudit(c, apiKey.ID, task.ModelName, http.StatusConflict, auditCancelUnconfirmed,
				fmt.Sprintf("cancel not confirmed for video job %s: the upstream would not confirm the cancellation; the job continues unchanged", task.ID))
			WriteIngressError(c, proto, http.StatusConflict, errTypeInvalidRequest,
				"the cancellation could not be confirmed with the upstream; nothing was cancelled and the job continues", rid)
		default:
			WriteIngressError(c, proto, http.StatusInternalServerError, errTypeServer, "internal error", rid)
		}
	}
}

// taskModelName reads the model a refused cancel's row renders, empty
// when no row rode the refusal.
func taskModelName(task *VideoTask) string {
	if task == nil {
		return ""
	}
	return task.ModelName
}

// taskIDOr reads the id a refused cancel's row carries, a placeholder
// when no row rode the refusal.
func taskIDOr(task *VideoTask) string {
	if task == nil {
		return "(unknown)"
	}
	return task.ID
}

// recordVideoCancelAudit writes the one audit row a cancel answer leaves
// and logs a failure to write it: the audit is best-effort by design —
// a row that cannot land must never reshape the HTTP answer the caller
// already earned.
func (s *Service) recordVideoCancelAudit(c *gin.Context, apiKeyID uint, modelName string, status int, failReason, detail string) {
	entry := VideoCancelAudit{
		RequestID: requestIDFor(c), APIKeyID: apiKeyID, ModelName: modelName,
		StatusCode: status, Path: c.Request.URL.Path, FailReason: failReason, Detail: detail,
	}
	if err := s.store.RecordVideoCancelAudit(c.Request.Context(), entry); err != nil {
		logger.Warn("video cancel: audit row write failed; the HTTP answer stands",
			zap.String("request_id", entry.RequestID), zap.Error(err))
	}
}

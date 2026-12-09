package gateway

// The extension route: POST /v1/videos/{id}/extensions. Like the cancel
// route it is a task-domain conversation, not a relay — nothing routes to
// a provider here except the pinned extension submit itself, which the
// task domain drives after judging the source. The caller's answers:
// 200 with the new job resource (named after its source on the wire's
// remixed_from_video_id), 404 for a foreign or unknown source id (the
// same miss every job route answers with), 400 for a source the checks
// refuse — each with its own reason — and for a source mapping no longer
// available, 429 when the extension's reservation prices past the key's
// ceiling, and 502 when the pinned submit itself fails. Every answered
// extension that reaches the video domain leaves one audit row beside
// the task's own submit rows; the new task's row names the same request
// id, so its settlement projects onto that audit row like any submit's
// projects onto its request-log row. The 404 (nothing was acted on) and
// a store failure (nothing was decided) write none, while the door's own
// refusals — an unparseable body, a missing prompt or segment — write
// theirs, the model name they never learned left empty.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/pkg/logger"
	"go.uber.org/zap"
)

// Stable audit outcome words for the answers that are not a new extension
// job. A success row carries none — its 200 status says it — and the
// budget refusal carries the create path's own word, so analytics keeps
// one spelling however a caller hit the ceiling.
const (
	auditExtensionRefused = "video_extension_refused"
	auditExtensionFailed  = "video_extension_submit_failed"
)

// videoExtensionBodyCap bounds the request body the route reads. An
// extension carries two fields and no upload — its source is the finished
// film's own result URL — so a body past this is not an extension this
// route could serve; the ingress body cap already bounds it larger.
const videoExtensionBodyCap = 1 << 20

// ExtendVideoResource handles POST /v1/videos/{id}/extensions: the
// caller's ask to continue a finished film. A foreign or unknown id is
// the same 404, so existence is not confirmed across keys.
func ExtendVideoResource(svc *Service) gin.HandlerFunc {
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
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, videoExtensionBodyCap+1))
		if err != nil || len(body) > videoExtensionBodyCap {
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest, "invalid request body", rid)
			return
		}
		req, perr := videos.ParseExtensionRequest(c.Request.Header.Get("Content-Type"), body)
		if perr != nil {
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest, "invalid request body", rid)
			return
		}
		// The door judges the ask's own vocabulary: a promptless extension
		// has nothing to continue the film with, and a segment outside the
		// one-to-thirty range — zero with it, which is also how a missing
		// field reads — is a length the API does not define for this call.
		// The smart-duration sentinel is not this call's vocabulary: an
		// extension's segment is a definite length.
		if req.Prompt == "" {
			svc.recordVideoExtensionAudit(c, apiKey.ID, "", http.StatusBadRequest, auditExtensionRefused,
				fmt.Sprintf("extension refused for video job %s: the request carries no prompt", c.Param("id")))
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest, "prompt is required", rid)
			return
		}
		if req.Seconds < 1 || req.Seconds > 30 {
			svc.recordVideoExtensionAudit(c, apiKey.ID, "", http.StatusBadRequest, auditExtensionRefused,
				fmt.Sprintf("extension refused for video job %s: the segment seconds are missing or outside 1 to 30", c.Param("id")))
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest,
				"seconds must be an integer from 1 to 30", rid)
			return
		}
		task, err := svc.videoTasks.Extend(c.Request.Context(), apiKey.ID, c.Param("id"), ExtensionAsk{
			Prompt: req.Prompt, Seconds: req.Seconds, RequestID: rid,
		}, time.Now().UTC())
		if errors.Is(err, ErrVideoTaskNotFound) {
			WriteIngressError(c, proto, http.StatusNotFound, errTypeInvalidRequest, "no such video job", rid)
			return
		}
		var refusal *ExtensionRefusal
		if errors.As(err, &refusal) {
			// A source the checks refuse: the sentence is the whole answer,
			// and the audit row names the source job the ask carried.
			svc.recordVideoExtensionAudit(c, apiKey.ID, taskModelName(task), http.StatusBadRequest, auditExtensionRefused,
				fmt.Sprintf("extension refused for video job %s: %s", taskIDOr(task), refusal.Message))
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest, refusal.Message, rid)
			return
		}
		var budget *BudgetExceededError
		if errors.As(err, &budget) {
			// The caller's own ceiling, not any upstream's health: the same
			// refusal the create call answers, at the same stable word.
			svc.recordVideoExtensionAudit(c, apiKey.ID, taskModelName(task), http.StatusTooManyRequests, failVideoBudgetExceeded,
				fmt.Sprintf("extension refused for video job %s: %s", taskIDOr(task), budget.Error()))
			WriteIngressError(c, proto, http.StatusTooManyRequests, errTypeInsufficientQuota, budget.Error(), rid)
			return
		}
		var overflow *PricingOverflowError
		if errors.As(err, &overflow) {
			svc.recordVideoExtensionAudit(c, apiKey.ID, taskModelName(task), http.StatusBadRequest, failVideoPricingOverflow,
				fmt.Sprintf("extension refused for video job %s: %s", taskIDOr(task), overflow.Error()))
			WriteIngressError(c, proto, http.StatusBadRequest, errTypeInvalidRequest, overflow.Error(), rid)
			return
		}
		if errors.Is(err, ErrExtenderUnavailable) {
			// A wiring gap, not a caller fact: the task domain has no
			// submitter to dial the pinned dialect through, so nothing was
			// decided and nothing is audited.
			WriteIngressError(c, proto, http.StatusInternalServerError, errTypeServer, "internal error", rid)
			return
		}
		if errors.Is(err, ErrExtensionSubmitFailed) {
			// The pinned submit did not happen: a transport failure, a
			// non-200 refusal, or a business refusal inside a 200 — the
			// upstream-facing failures the create call answers 502 through
			// the kernel, answered here directly. Nothing was billed: no
			// task row exists to settle.
			svc.recordVideoExtensionAudit(c, apiKey.ID, taskModelName(task), http.StatusBadGateway, auditExtensionFailed,
				fmt.Sprintf("extension failed for video job %s: %s", taskIDOr(task), err.Error()))
			WriteIngressError(c, proto, http.StatusBadGateway, errTypeUpstream, "the extension could not be submitted to the upstream", rid)
			return
		}
		if err != nil {
			// A store failure: nothing the domain decided stands — the row
			// this ask would have produced does not exist — so the caller's
			// 500 is the outage, not a verdict, and there is nothing to
			// audit.
			WriteIngressError(c, proto, http.StatusInternalServerError, errTypeServer, "internal error", rid)
			return
		}
		svc.recordVideoExtensionAudit(c, apiKey.ID, task.ModelName, http.StatusOK, "",
			fmt.Sprintf("extended video job %s from its film; the extension job is %s", task.RemixedFromVideoID, task.ID))
		rendered := videos.NewResource(task.ID, task.ModelName, req.Prompt, task.Size, task.Seconds, task.CreatedAt.Unix())
		if task.RemixedFromVideoID != "" {
			rendered.RemixedFromVideoID = &task.RemixedFromVideoID
		}
		c.JSON(http.StatusOK, rendered)
	}
}

// recordVideoExtensionAudit writes the one audit row an extension answer
// leaves and logs a failure to write it: the audit is best-effort by
// design — a row that cannot land must never reshape the HTTP answer the
// caller already earned.
func (s *Service) recordVideoExtensionAudit(c *gin.Context, apiKeyID uint, modelName string, status int, failReason, detail string) {
	entry := VideoExtensionAudit{
		RequestID: requestIDFor(c), APIKeyID: apiKeyID, ModelName: modelName,
		StatusCode: status, Path: c.Request.URL.Path, FailReason: failReason, Detail: detail,
	}
	if err := s.store.RecordVideoExtensionAudit(c.Request.Context(), entry); err != nil {
		logger.Warn("video extension: audit row write failed; the HTTP answer stands",
			zap.String("request_id", entry.RequestID), zap.Error(err))
	}
}

package videos

// The cancel half of the video task dialects: the route each vendor
// answers a cancellation on and the parse of its answer. Three of the
// four supported vendors carry a cancel endpoint — DashScope's POST
// (PENDING only), Ark's DELETE (queued only; a terminal id DELETES the
// task record instead) and MiniMax's DELETE (queued only; a terminal id
// deletes the record there too) — and Kling documents none, which the
// gateway refuses locally rather than dials. This file is the pure
// dialect (routes and shapes); the gateway-side canceler that carries
// credentials lives outside the protocols tree, like every other
// transport half.

import (
	"encoding/json"
	"fmt"
)

// DashScopeCancelRoute builds the cancel route for one task id: the
// task tree's cancel verb, POSTed from the provider's ORIGIN like the
// poll route beside it. Only a PENDING task is cancellable; the vendor
// answers anything else with UnsupportedOperation.
func DashScopeCancelRoute(taskID string) string {
	return DashScopeTaskPathPrefix + taskID + "/cancel"
}

// ArkCancelRoute builds the route a queued Ark task is cancelled on:
// the task resource itself, DELETEd. The same route serves the poll —
// the method is the whole difference, and it is the method that decides
// what the call does: GET asks, DELETE cancels a queued task or DELETES
// a finished task's record. No caller of this route builder may skip
// the fresh-state check that keeps DELETE off a finished task.
func ArkCancelRoute(taskID string) string {
	return ArkTaskPathPrefix + taskID
}

// MiniMaxCancelRoute builds the route a queued MiniMax task is
// cancelled on: the task resource itself, DELETEd. The vendor reads the
// task's CURRENT status to pick the action — queued cancels, a terminal
// status deletes the record — so the same fresh-state rule Ark's route
// carries applies here: no DELETE without a just-confirmed queued
// answer.
func MiniMaxCancelRoute(taskID string) string {
	return MiniMaxSubmitPath + "/" + taskID
}

// The actions a MiniMax delete answer names. cancelled is the only one
// that means the caller's intent landed; deleted means the record the
// task's result lived in is gone.
const (
	MiniMaxCancelActionCancelled = "cancelled"
	MiniMaxCancelActionDeleted   = "deleted"
)

// ParseDashScopeCancelResponse reads a cancel answer: a business
// refusal to carry back to the caller, or a success the request_id
// stamps. The vendor answers a non-PENDING task with an error shaped
// like every other DashScope refusal, whatever HTTP status rides it.
func ParseDashScopeCancelResponse(body []byte) *DashScopeBizError {
	var resp struct {
		RequestID string `json:"request_id"`
		Code      string `json:"code"`
		Message   string `json:"message"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return &DashScopeBizError{Code: "InvalidResponse", Message: fmt.Sprintf("dashscope cancel response is not JSON: %v", err)}
	}
	if resp.Code != "" {
		return &DashScopeBizError{Code: resp.Code, Message: resp.Message}
	}
	if resp.RequestID == "" {
		return &DashScopeBizError{Code: "InvalidResponse", Message: "dashscope cancel response carries no request_id"}
	}
	return nil
}

// ParseArkCancelResponse reads an Ark cancel answer: a success is the
// bare acknowledgment object the DELETE answers with. The vendor's
// refusals arrive as real HTTP statuses, which the transport layer
// answers before a parse runs.
func ParseArkCancelResponse(body []byte) error {
	var ack map[string]json.RawMessage
	if err := json.Unmarshal(body, &ack); err != nil {
		return fmt.Errorf("ark cancel response is not a JSON object: %w", err)
	}
	return nil
}

// ParseMiniMaxCancelResponse reads a MiniMax delete answer and reports
// the action the vendor actually took. cancelled is the caller's intent
// landed; deleted means the upstream record was REMOVED — the arm the
// gateway's fresh-state check exists to keep unreachable, and one the
// caller must never read as a cancellation.
func ParseMiniMaxCancelResponse(body []byte) (action string, err error) {
	var resp struct {
		TaskID string `json:"task_id"`
		Action string `json:"action"`
		Status string `json:"status"`
	}
	if jerr := json.Unmarshal(body, &resp); jerr != nil {
		return "", fmt.Errorf("minimax cancel response is not JSON: %w", jerr)
	}
	switch resp.Action {
	case MiniMaxCancelActionCancelled, MiniMaxCancelActionDeleted:
		return resp.Action, nil
	case "":
		return "", fmt.Errorf("minimax cancel response carries no action")
	default:
		return "", fmt.Errorf("minimax cancel action %q is outside the documented vocabulary", resp.Action)
	}
}

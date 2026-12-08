// Package videoprobe holds the adapter between the probe client's
// recorder port and the video task domain: the one piece of wiring both
// probe callers (the provider service's key verification, the model
// service's mapping probes) need. It is its own package because of the
// import graph — it must see the probe client's port and the video task
// domain together, and neither caller can: the provider service already
// sits above this package, and the store adapters sit below the probe
// client through the middleware loop.
//
// An accepted probe submit is a real render the vendor bills for, so it
// earns a first-class video_tasks row — source 'probe', owning key NULL,
// priced at the probed candidate's purchase price when the candidate row
// exists to price from — and the probe's one query lands on that row
// through the same one-way write a routed task's poll uses. Recording is
// best-effort by design: a ledger write that fails must never turn a
// healthy mapping red, and the probe's verdict is the admin's answer, not
// the bookkeeping's.
package videoprobe

import (
	"context"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/osswire"
	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/service/providerclient"
	"github.com/yolorouter/yolorouter/internal/service/videotask"

	"gorm.io/gorm"
)

// ProbeTaskRecorder records one probe's task row. scope names what the
// probe is probing — which provider row (if one exists yet), which stored
// model and candidate it is aimed at, which destination version the
// submit answered to, and the display suffix of the credential the probe
// submits with. Zero ids mean the probed thing is not stored yet (a
// preview, a test-and-create): the row then records the probe by its own
// arguments alone, with no candidate to price from and no provider to
// re-point under it.
type ProbeTaskRecorder struct {
	tasks *videotask.Service
	scope providerclient.VideoProbeScope
	// rows bridges the two reports the probe makes, which speak different
	// ids: the submit report names the id the UPSTREAM earned, the result
	// report names it again, and the row update must match the row id the
	// domain minted. One probe walks one submit-then-query in sequence on
	// one goroutine, and a verification round walks its targets
	// sequentially — so a per-call map is the whole state, and a result
	// report naming an unknown id (a submit that never got recorded) has
	// no row to land on and writes none.
	rows map[string]string
}

// NewProbeTaskRecorder wires the recorder to the deployment's video task
// domain over the given database.
func NewProbeTaskRecorder(db *gorm.DB, scope providerclient.VideoProbeScope) *ProbeTaskRecorder {
	return &ProbeTaskRecorder{tasks: videotask.NewService(osswire.NewVideoStore(db), nil), scope: scope, rows: map[string]string{}}
}

// recordContext detaches the caller's cancellation while keeping the
// call's values: the row outlives the probe's own request, and an admin
// hanging up mid-verification must not cost an accepted, billable render
// its row — the same stance the routed task's create takes toward its
// caller's context.
func recordContext(ctx context.Context) context.Context {
	return context.WithoutCancel(ctx)
}

// RecordVideoProbeSubmit writes the task row one accepted submit earned.
// The probed model name is recorded on both sides of the row (ModelName
// and ProviderModelName): a probe has no caller-facing mapping to route
// through, so both spellings are the name that was actually submitted.
// Size carries the probe's resolution word and Seconds its duration —
// the two axes the render bills at. The credential's identity rides the
// scope as its display suffix, derived by the caller through the same
// rule the provider key rows write; no plaintext ever crosses here.
func (r *ProbeTaskRecorder) RecordVideoProbeSubmit(ctx context.Context, submit providerclient.VideoProbeSubmit) {
	task := rows.VideoTask{
		ProviderID:         r.scope.ProviderID,
		ModelID:            r.scope.ModelID,
		CandidateID:        r.scope.CandidateID,
		DestinationVersion: r.scope.DestinationVersion,
		ModelName:          submit.Model,
		ProviderModelName:  submit.Model,
		ProviderTaskID:     submit.ProviderTaskID,
		Size:               submit.Resolution,
		Seconds:            submit.Seconds,
		ProviderKeyID:      r.scope.ProviderKeyID,
	}
	if err := r.tasks.CreateProbeTask(recordContext(ctx), &task, time.Now().UTC()); err != nil {
		return
	}
	r.rows[submit.ProviderTaskID] = task.ID
}

// RecordVideoProbeResult lands the probe's one task query on the row the
// submit created. A first query that already answers terminal retires the
// row right there; anything still running stays pending for the
// reconciliation pass to settle or expire. A result naming an id no
// submit recorded has no row to land on and writes none.
func (r *ProbeTaskRecorder) RecordVideoProbeResult(ctx context.Context, taskID string, answer providerclient.VideoProbeTaskAnswer) {
	rowID, ok := r.rows[taskID]
	if !ok {
		return
	}
	var served *string
	if answer.ServedModel != "" {
		served = &answer.ServedModel
	}
	_ = r.tasks.RecordProbeQueryResult(recordContext(ctx), rowID, videotask.QueryResult{
		Status:       answer.Status,
		ResultURL:    answer.ResultURL,
		UsageSeconds: answer.UsageSeconds,
		UsageMs:      answer.UsageMs,
		UsageTokens:  answer.UsageTokens,
		ServedModel:  served,
		ErrorCode:    answer.ErrorCode,
		ErrorMessage: answer.ErrorMessage,
	}, time.Now().UTC())
}

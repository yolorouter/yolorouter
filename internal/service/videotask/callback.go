package videotask

// The callback notification: the one signed POST the gateway owes the
// endpoint a submit named, fired when the task first lands in a terminal
// state. Three pieces live here —
//
//   - RenderResource, the job resource rendering the notification's
//     payload carries: the same shape GET /v1/videos/{id} answers with,
//     the same function the resource route delegates to, so a caller
//     verifying its callback against a poll of the same job sees one
//     shape, not two;
//   - the CallbackSink port the state machine fires terminal landings
//     through, so "who gets told" stays a wiring decision and the state
//     machine itself never dials;
//   - the CallbackNotifier, the deployment's sink: render, sign, POST
//     once, write the audit row. The signature scheme is the Standard
//     Webhooks header shape (webhook-id / webhook-timestamp /
//     webhook-signature v1,<base64(HMAC-SHA256(secret, "{id}.{ts}.{rawBody}"))>)
//     with the caller's own API key as the secret — no separate webhook
//     secret to mint, store, or rotate: the key the caller authenticated
//     with is the key the POST verifies against. One best-effort attempt:
//     a failure (transport error, non-2xx answer, an unsignable task) is
//     one audit row and one log line, and nothing retries — the job
//     resource stays readable at the GET endpoint whatever the POST's
//     fate. The target is never screened against private or loopback
//     addresses: this gateway's callers are self-hosted and the endpoint
//     they name may well be inside their own network; screening it is
//     the deployment's own call, not the gateway's.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/yolorouter/yolorouter/internal/gateway/rows"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
	"github.com/yolorouter/yolorouter/pkg/crypto"
	"github.com/yolorouter/yolorouter/pkg/logger"

	"go.uber.org/zap"
)

// callbackMaxResponseBytes bounds the receiver answer body the notifier
// reads before discarding it: the POST's answer means nothing (success
// is the status alone), and a bound keeps a slow or hostile receiver
// from pinning the delivery goroutine with an endless body.
const callbackMaxResponseBytes = 64 << 10

// callbackTimeout is the one attempt's whole budget — dial, send, and
// read the bounded answer. A receiver slower than this fails the attempt
// the same way any transport failure does.
const callbackTimeout = 10 * time.Second

// webhookIDPrefix names every notification id the notifier mints. The id
// is the receiver's idempotency key — unique per notification, so a
// receiver that saw the id has seen exactly this POST.
const webhookIDPrefix = "evt_"

// callbackDeliveryFailed is the audit row's stable outcome word for a
// delivery that did not end in a 2xx answer; the detail sentence names
// the specifics.
const callbackDeliveryFailed = "callback_delivery_failed"

// RenderResource maps a task row onto the wire's job shape — the exact
// rendering GET /v1/videos/{id} answers with, moved here because two
// readers must never fork it: the resource route delegates to this
// function, and the callback notification marshals it as its payload, so
// "payload equals the poll answer" is true by construction rather than
// by a test that could rot. The status vocabulary is the four the SDK's
// strict typing accepts; the internal cancelled and expired states
// travel as failed plus the error channel, which is how the caller
// learns which one it was.
func RenderResource(task *rows.VideoTask) videos.Resource {
	wire, wireErrCode := videos.MapWireStatus(task.Status)
	res := videos.Resource{
		ID: task.ID, Object: "video", Model: task.ModelName,
		Status: wire, Progress: 0,
		CreatedAt: task.CreatedAt.Unix(),
		Size:      task.Size, Seconds: strconv.Itoa(task.Seconds),
	}
	if task.RemixedFromVideoID != "" {
		res.RemixedFromVideoID = &task.RemixedFromVideoID
	}
	if task.UpstreamCompletedAt != nil {
		unix := task.UpstreamCompletedAt.Unix()
		res.CompletedAt = &unix
		if task.Status == rows.VideoTaskCompleted {
			expires := task.UpstreamCompletedAt.Add(videos.ResultURLWindow).Unix()
			res.ExpiresAt = &expires
		}
	}
	if task.Status == rows.VideoTaskFailed || wireErrCode != "" {
		code := task.ErrorCode
		if code == "" {
			code = wireErrCode
		}
		res.Error = &videos.ResourceError{Code: code, Message: task.ErrorMessage}
	}
	return res
}

// CallbackSink is the outbound face one terminal task's notification
// goes through. The state machine calls it exactly once per task — at
// the landing whose compare-and-set won the terminal write, after the
// settlement — and never again: a repeated observation of an already
// terminal row is a no-op read, not a second notification. Implementations
// own everything after the call: rendering, signing, dialling, the audit
// row. A sink that returns does not mean the receiver answered.
type CallbackSink interface {
	DeliverCallback(ctx context.Context, task rows.VideoTask)
}

// CallbackNotifier is the deployment's sink: it renders the job
// resource, signs it with the owning API key's own plaintext, POSTs it
// once, and writes the audit row. Built with the deployment's own
// master-key box (the plaintext lives encrypted at rest exactly so this
// signature can be recomputed) and its own HTTP client — the callback
// dials the CALLER's endpoint, not an upstream, so the upstream
// transport's private-address screening never applies here.
type CallbackNotifier struct {
	store   Store
	secrets crypto.SecretBox
	client  *http.Client
}

// NewCallbackNotifier wires the notifier. A nil client installs the
// production one: the 10-second whole-attempt timeout, redirects left
// standing (the client reports the 3xx itself instead of following it —
// a callback that silently POSTs to a redirect target is a POST the
// caller did not name).
func NewCallbackNotifier(store Store, secrets crypto.SecretBox, client *http.Client) *CallbackNotifier {
	if client == nil {
		client = &http.Client{
			Timeout: callbackTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &CallbackNotifier{store: store, secrets: secrets, client: client}
}

// DeliverCallback renders, signs, and POSTs once, then writes the audit
// row and — on a failure — the one log line the no-retry contract runs
// on. Every failure short of the POST answers nothing to retry on: the
// sink returns, the goroutine that fired it is done, and the receiver
// hears nothing until a caller polls.
func (n *CallbackNotifier) DeliverCallback(ctx context.Context, task rows.VideoTask) {
	host := callbackTargetHost(task.CallbackURL)
	detail, statusCode, delivered := n.post(ctx, task)
	failReason := ""
	if !delivered {
		failReason = callbackDeliveryFailed
	}
	entry := rows.VideoCallbackAudit{
		RequestID:  newCallbackAuditRequestID(),
		APIKeyID:   task.APIKeyID,
		ModelName:  task.ModelName,
		StatusCode: statusCode,
		Path:       host,
		FailReason: failReason,
		Detail:     detail,
	}
	if err := n.store.RecordVideoCallbackAudit(ctx, entry); err != nil {
		// The audit row's own failure is logged and nothing else: the
		// delivery already happened (or already failed), and a missing
		// audit row must not invent a retry for it.
		logger.Warn("video callback: audit row write failed; the delivery result stands",
			zap.String("task_id", task.ID), zap.String("host", host), zap.Error(err))
	}
	if !delivered {
		// The no-retry contract's one line: what failed, for whom, and
		// the fact that nothing follows — the poll stays the fallback.
		logger.Warn("video callback: the one delivery attempt failed; no retry follows (the job resource stays readable at its GET endpoint)",
			zap.String("task_id", task.ID), zap.String("host", host), zap.String("reason", detail))
	}
}

// post runs the attempt: the secret's recovery, the render, the
// signature, the POST, the bounded read-and-discard. The answer carries
// the audit detail sentence and the receiver's status (zero when none
// arrived); delivered=true means a 2xx.
func (n *CallbackNotifier) post(ctx context.Context, task rows.VideoTask) (string, int, bool) {
	if task.APIKeyID == 0 {
		return fmt.Sprintf("callback for video job %s to %s not sent: the task belongs to no key, so there is no secret to sign with", task.ID, callbackTargetHost(task.CallbackURL)), 0, false
	}
	key, err := n.store.FindAPIKeyByID(ctx, task.APIKeyID)
	if err != nil {
		return fmt.Sprintf("callback for video job %s to %s not sent: the owning key could not be read (%v)", task.ID, callbackTargetHost(task.CallbackURL), err), 0, false
	}
	if key.EncryptedKey == "" {
		return fmt.Sprintf("callback for video job %s to %s not sent: the owning key predates the encrypted-plaintext storage, so there is no secret to sign with", task.ID, callbackTargetHost(task.CallbackURL)), 0, false
	}
	secret, err := n.secrets.Decrypt(key.EncryptedKey)
	if err != nil {
		return fmt.Sprintf("callback for video job %s to %s not sent: the owning key's plaintext could not be recovered (%v)", task.ID, callbackTargetHost(task.CallbackURL), err), 0, false
	}
	body, err := json.Marshal(RenderResource(&task))
	if err != nil {
		return fmt.Sprintf("callback for video job %s to %s not sent: the job resource could not be rendered (%v)", task.ID, callbackTargetHost(task.CallbackURL), err), 0, false
	}
	id := newWebhookID()
	now := time.Now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, task.CallbackURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Sprintf("callback for video job %s to %s not sent: the stored URL does not build a request (%v)", task.ID, callbackTargetHost(task.CallbackURL), err), 0, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", callbackSignature(secret, id, now.Unix(), body))

	resp, err := n.client.Do(req)
	if err != nil {
		return fmt.Sprintf("callback for video job %s to %s failed: %v", task.ID, callbackTargetHost(task.CallbackURL), err), 0, false
	}
	defer func() { _ = resp.Body.Close() }()
	// The answer body means nothing — read it only to release the
	// connection, bounded, and discard it.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, callbackMaxResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Sprintf("callback for video job %s to %s failed: the receiver answered HTTP %d", task.ID, callbackTargetHost(task.CallbackURL), resp.StatusCode), resp.StatusCode, false
	}
	return fmt.Sprintf("delivered the terminal callback for video job %s to %s (HTTP %d)", task.ID, callbackTargetHost(task.CallbackURL), resp.StatusCode), resp.StatusCode, true
}

// callbackSignature computes the Standard Webhooks v1 signature: HMAC-
// SHA256 under the secret (the caller's API key, plaintext — no prefix,
// no base64 decode step: this gateway's secret is the key the caller
// already holds, not a platform-minted one), over the id, the timestamp,
// and the exact bytes the POST carries.
func callbackSignature(secret, id string, timestamp int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	// A hash's Write never fails, so the Fprintf error cannot fire; the
	// blank assignment is the honest form for a write that cannot fail.
	_, _ = fmt.Fprintf(mac, "%s.%d.", id, timestamp)
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// newWebhookID mints one notification id: the prefix plus 128 random
// bits in hex. Unguessable and unique per notification, the idempotency
// key a receiver deduplicates on.
func newWebhookID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand refusing means the platform's entropy source is
		// broken; a predictable id would be worse than none.
		panic("videotask: entropy source failed: " + err.Error())
	}
	return webhookIDPrefix + hex.EncodeToString(raw[:])
}

// newCallbackAuditRequestID mints the audit row's own request id: the
// callback has no inbound request behind it, and reusing the task
// submit's id would blur two actions into one lookup. The "vcb_" prefix
// keeps the row's origin legible in the audit view.
func newCallbackAuditRequestID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("vcb_%x", time.Now().UnixNano())
	}
	return "vcb_" + hex.EncodeToString(raw[:])
}

// callbackTargetHost reads the host:port a callback URL aims at — the
// one fact the audit row and the failure lines name the target by. A
// URL that will not parse (a hand-edited row can carry one) reads as
// the raw value; there is nothing to redact.
func callbackTargetHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Host
}

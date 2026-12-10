package gateway

// Door-level tests for the video modality: the create call's parse and
// the refusals no candidate could have changed. Everything past the door
// (delivery, settlement) belongs to the provider-adaptor ticket; here the
// contract is what the caller is told before any upstream exists.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yolorouter/yolorouter/internal/fact"
	"github.com/yolorouter/yolorouter/internal/protocols/videos"
)

func admitVideo(t *testing.T, contentType string, body []byte) (Payload, *Rejection) {
	t.Helper()
	return videoModality{}.Admit(t.Context(), Ingress{
		Protocol:    "videos",
		Path:        videos.CreatePath,
		ContentType: contentType,
		Body:        body,
	})
}

func videoJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func TestVideoAdmitJSONParsesAndDefaults(t *testing.T) {
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "sora-2", "prompt": "a calico cat at a piano",
	}))
	if rej != nil {
		t.Fatalf("valid create refused: %+v", rej)
	}
	routing := payload.Routing()
	if routing.Model != "sora-2" || routing.Stream {
		t.Fatalf("routing not read from the parsed request: %+v", routing)
	}
}

func TestVideoAdmitMultipartParses(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "sora-2")
	_ = mw.WriteField("prompt", "piano cat")
	_ = mw.WriteField("seconds", "8")
	fw, _ := mw.CreateFormFile("input_reference", "cat.png")
	_, _ = fw.Write([]byte("png-bytes"))
	_ = mw.Close()

	payload, rej := admitVideo(t, mw.FormDataContentType(), buf.Bytes())
	if rej != nil {
		t.Fatalf("valid multipart create refused: %+v", rej)
	}
	if payload.Routing().Model != "sora-2" {
		t.Fatalf("model not routed: %+v", payload.Routing())
	}
}

func TestVideoAdmitDoorRefusals(t *testing.T) {
	cases := []struct {
		name, failReason string
		contentType      string
		body             []byte
	}{
		{
			name:        "missing model",
			failReason:  "empty_model",
			contentType: "application/json",
			body:        videoJSON(t, map[string]any{"prompt": "p"}),
		},
		{
			name:        "missing prompt",
			failReason:  "empty_prompt",
			contentType: "application/json",
			body:        videoJSON(t, map[string]any{"model": "m"}),
		},
		{
			name:        "seconds outside the vocabulary",
			failReason:  "invalid_seconds",
			contentType: "application/json",
			body:        videoJSON(t, map[string]any{"model": "m", "prompt": "p", "seconds": 31}),
		},
		{
			name:        "size outside the vocabulary",
			failReason:  "invalid_size",
			contentType: "application/json",
			body:        videoJSON(t, map[string]any{"model": "m", "prompt": "p", "size": "1280X720"}),
		},
		{
			name:        "file_id reference",
			failReason:  "input_reference_file_id_unsupported",
			contentType: "application/json",
			body:        videoJSON(t, map[string]any{"model": "m", "prompt": "p", "input_reference": map[string]any{"file_id": "file-123"}}),
		},
		{
			name:        "unparseable body",
			failReason:  "parse:",
			contentType: "application/json",
			body:        []byte("{not json"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rej := admitVideo(t, tc.contentType, tc.body)
			if rej == nil {
				t.Fatal("expected a door refusal")
			}
			if rej.Status != http.StatusBadRequest {
				t.Fatalf("door refusals are 400s, got %d", rej.Status)
			}
			if !strings.HasPrefix(rej.FailReason, tc.failReason) {
				t.Fatalf("fail reason %q does not start with %q", rej.FailReason, tc.failReason)
			}
		})
	}
}

func TestVideoAdmitAcceptsVocabularyEdges(t *testing.T) {
	// The vocabulary's edges clear the door along with the long-standing
	// spellings: the door judges the vocabulary, it does not narrow it.
	for _, seconds := range []int{1, 4, 12, 30} {
		_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "seconds": seconds,
		}))
		if rej != nil {
			t.Fatalf("seconds %d refused: %+v", seconds, rej)
		}
	}
	for _, size := range []string{"720x1280", "1280x720", "1024x1792", "1792x1024", "854x480", "3840x2160", "1080x1920"} {
		_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "size": size,
		}))
		if rej != nil {
			t.Fatalf("size %s refused: %+v", size, rej)
		}
	}
	_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "p", "input_reference": map[string]any{"image_url": "https://example.test/cat.png"},
	}))
	if rej != nil {
		t.Fatalf("image_url reference refused: %+v", rej)
	}
}

// The seconds axis is one to thirty, whole seconds only: omitted and
// explicit zero both mean the dialect's default, the edges pass, one step
// outside either edge is a door refusal with its exact wording, and a
// fractional ask never gets as far as the vocabulary — the parse refuses
// it first.
func TestVideoSecondsVocabulary(t *testing.T) {
	for _, seconds := range []int{1, 4, 20, 30} {
		payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "seconds": seconds,
		}))
		if rej != nil {
			t.Fatalf("seconds %d refused: %+v", seconds, rej)
		}
		if got := payload.(*videoPayload).effectiveSeconds(); got != seconds {
			t.Fatalf("seconds %d rode as %d", seconds, got)
		}
	}
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{"model": "m", "prompt": "p"}))
	if rej != nil {
		t.Fatalf("omitted seconds refused: %+v", rej)
	}
	if got := payload.(*videoPayload).effectiveSeconds(); got != videos.DefaultSeconds {
		t.Fatalf("omitted seconds must mean the default, got %d", got)
	}
	payload, rej = admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "p", "seconds": 0,
	}))
	if rej != nil {
		t.Fatalf("explicit zero refused: %+v", rej)
	}
	if got := payload.(*videoPayload).effectiveSeconds(); got != videos.DefaultSeconds {
		t.Fatalf("explicit zero must mean the default, got %d", got)
	}
	for _, seconds := range []int{31} {
		_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "seconds": seconds,
		}))
		if rej == nil || rej.Status != http.StatusBadRequest || rej.ErrorType != errTypeInvalidRequest {
			t.Fatalf("seconds %d: got %+v, want a 400 invalid_request_error", seconds, rej)
		}
		if rej.FailReason != "invalid_seconds" || rej.Message != "seconds must be -1 or an integer from 1 to 30" {
			t.Fatalf("seconds %d: fail reason %q message %q", seconds, rej.FailReason, rej.Message)
		}
	}
	// The smart-duration sentinel is vocabulary the door carries now: it
	// rides past this gate with the value the caller wrote, and which
	// model may be asked for it is the per-model judgment the candidate
	// walk makes.
	payload, rej = admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "p", "seconds": -1,
	}))
	if rej != nil {
		t.Fatalf("the smart-duration sentinel refused at the door: %+v", rej)
	}
	if got := payload.(*videoPayload).effectiveSeconds(); got != videos.SmartSeconds {
		t.Fatalf("the sentinel must ride verbatim, got %d", got)
	}
	_, rej = admitVideo(t, "application/json", []byte(`{"model":"m","prompt":"p","seconds":4.5}`))
	if rej == nil || rej.Status != http.StatusBadRequest || !strings.HasPrefix(rej.FailReason, "parse:") {
		t.Fatalf("a fractional seconds must be a parse refusal, got %+v", rej)
	}
}

// The size axis is any WIDTHxHEIGHT of two integers up to five digits
// each, lowercase x, no leading zeros: omitted and empty mean the
// dialect's default, legal spellings ride verbatim, and everything else
// is a door refusal with its exact wording.
func TestVideoSizeVocabulary(t *testing.T) {
	for _, size := range []string{"1280x720", "1920x1080", "1x1", "99999x99999"} {
		payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "size": size,
		}))
		if rej != nil {
			t.Fatalf("size %s refused: %+v", size, rej)
		}
		if got := payload.(*videoPayload).effectiveSize(); got != size {
			t.Fatalf("size %s rode as %q", size, got)
		}
	}
	for _, ask := range []string{
		`{"model":"m","prompt":"p"}`,
		`{"model":"m","prompt":"p","size":""}`,
	} {
		payload, rej := admitVideo(t, "application/json", []byte(ask))
		if rej != nil {
			t.Fatalf("size-less ask refused (%s): %+v", ask, rej)
		}
		if got := payload.(*videoPayload).effectiveSize(); got != videos.DefaultSize {
			t.Fatalf("an unset size must mean the default, got %q (%s)", got, ask)
		}
	}
	for _, size := range []string{"1280X720", "0x720", "01280x720", "100000x720", "1280", "1280*720", "x1280x720", "1280x720junk"} {
		_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "size": size,
		}))
		if rej == nil || rej.Status != http.StatusBadRequest || rej.ErrorType != errTypeInvalidRequest {
			t.Fatalf("size %q: got %+v, want a 400 invalid_request_error", size, rej)
		}
		if rej.FailReason != "invalid_size" || rej.Message != "size must be WIDTHxHEIGHT, for example 1280x720" {
			t.Fatalf("size %q: fail reason %q message %q", size, rej.FailReason, rej.Message)
		}
	}
}

func TestVideoPayloadSupportsVerdicts(t *testing.T) {
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{"model": "m", "prompt": "p"}))
	if rej != nil {
		t.Fatalf("admit refused: %+v", rej)
	}
	// An OpenAI-dialect candidate is refused: this build wires the wan
	// task dialect only.
	if v := payload.Supports(Candidate{ProviderModelName: "sora-2", BillingMode: BillingModeVideo, BaseURL: "https://api.openai.com/v1"}); v.OK {
		t.Fatalf("openai-dialect candidate must be refused, got %+v", v)
	}
	// A DashScope candidate of a family the dialect does not encode is
	// refused per candidate — locally, which is what the terminal 400 keys
	// on when every candidate is refused this way.
	prev := isDashScopeBase
	isDashScopeBase = func(string) bool { return true }
	t.Cleanup(func() { isDashScopeBase = prev })
	if v := payload.Supports(Candidate{ProviderModelName: "qwen-video-9", BillingMode: BillingModeVideo, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"}); v.OK || !v.LocalRefusal {
		t.Fatalf("non-wan family must be refused locally, got %+v", v)
	}
	// The frameless ask is served by every wan family except the
	// first-frame model, whose gate refuses it.
	for _, name := range []string{"wan2.7-t2v", "wan3.0-video", "wan2.6-t2v", "wan2.1-t2v-plus"} {
		if v := payload.Supports(Candidate{ProviderModelName: name, BillingMode: BillingModeVideo, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"}); !v.OK {
			t.Fatalf("wan family %q must be supported, got %+v", name, v)
		}
	}
	if v := payload.Supports(Candidate{ProviderModelName: "wan2.7-i2v", BillingMode: BillingModeVideo, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"}); v.OK || !strings.Contains(v.Reason, "generates video from a first frame image") {
		t.Fatalf("a first-frame model must refuse a frameless ask, got %+v", v)
	}
	// The same model serves the ask once it carries the frame it renders
	// from.
	referenced, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "p",
		"input_reference": map[string]any{"image_url": "https://example.test/first.png"},
	}))
	if rej != nil {
		t.Fatalf("admit refused: %+v", rej)
	}
	if v := referenced.Supports(Candidate{ProviderModelName: "wan2.7-i2v", BillingMode: BillingModeVideo, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1"}); !v.OK {
		t.Fatalf("a first-frame model must serve a carried frame, got %+v", v)
	}
}

func TestVideoSanitizeForLogRedactsReferencePixels(t *testing.T) {
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "piano cat",
		"input_reference": map[string]any{
			"image_url": "data:image/png;base64," + strings.Repeat("A", 40),
		},
	}))
	if rej != nil {
		t.Fatalf("admit refused: %+v", rej)
	}
	rendered := payload.SanitizeForLog(BodyClientRequest, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "piano cat",
		"input_reference": map[string]any{
			"image_url": "data:image/png;base64," + strings.Repeat("A", 40),
		},
	}))
	if strings.Contains(rendered, strings.Repeat("A", 40)) {
		t.Fatalf("reference pixels must not survive rendering: %s", rendered)
	}
	if !strings.Contains(rendered, "piano cat") {
		t.Fatalf("the prompt is diagnostics and must survive: %s", rendered)
	}
	if !strings.Contains(rendered, "[base64 image omitted:") {
		t.Fatalf("omission note missing: %s", rendered)
	}
}

func TestVideoSanitizeForLogRendersMultipartShape(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", "m")
	_ = mw.WriteField("prompt", "piano cat")
	fw, _ := mw.CreateFormFile("input_reference", "cat.png")
	_, _ = fw.Write([]byte("png-bytes-pixel-payload"))
	_ = mw.Close()

	payload, rej := admitVideo(t, mw.FormDataContentType(), buf.Bytes())
	if rej != nil {
		t.Fatalf("multipart with only a prompt must still admit: %+v", rej)
	}
	rendered := payload.SanitizeForLog(BodyClientRequest, mw.FormDataContentType(), buf.Bytes())
	if strings.Contains(rendered, "png-bytes-pixel-payload") {
		t.Fatalf("uploaded pixels must not survive rendering: %s", rendered)
	}
	if !strings.Contains(rendered, "piano cat") || !strings.Contains(rendered, "[BINARY:") {
		t.Fatalf("shape must survive rendering: %s", rendered)
	}
}

// TestVideoAdmitNilContextSafety pins the SA1012 lesson from the images
// round: Admit must tolerate a context it never uses, and callers that
// pass a live one must see the same answers.
func TestVideoAdmitNilContextSafety(t *testing.T) {
	_, rej := videoModality{}.Admit(context.Background(), Ingress{
		ContentType: "application/json",
		Body:        videoJSON(t, map[string]any{"model": "m", "prompt": "p"}),
	})
	if rej != nil {
		t.Fatalf("valid create refused: %+v", rej)
	}
}

// stubVideoStore scripts PrecheckBudget's answer so the door's budget
// hook can be exercised without a whole task service.
type stubVideoStore struct {
	precheckErr error
	createErr   error
}

func (s *stubVideoStore) Create(context.Context, *VideoTask, time.Time) error {
	return s.createErr
}

func (s *stubVideoStore) PrecheckBudget(context.Context, uint, string, string, int, bool) error {
	return s.precheckErr
}

// recordingVideoStore scripts the precheck's answer beside the reference
// flag the door asked it with, so a test can pin what Admit tells the
// task domain about the request's shape.
type recordingVideoStore struct {
	stubVideoStore
	asked []bool
}

func (s *recordingVideoStore) PrecheckBudget(ctx context.Context, apiKeyID uint, modelName, size string, seconds int, hasReference bool) error {
	s.asked = append(s.asked, hasReference)
	return s.stubVideoStore.PrecheckBudget(ctx, apiKeyID, modelName, size, seconds, hasReference)
}

// TestVideoAdmitPassesTheReferenceToThePrecheck: the precheck skips
// candidates by whether the request carries a reference image, so the
// flag the door hands it decides which tables get counted. A carried
// reference travels as true; an absent one, and one that arrived present
// but empty — the same content reading the submit's wire form makes —
// travel as false.
func TestVideoAdmitPassesTheReferenceToThePrecheck(t *testing.T) {
	store := &recordingVideoStore{}
	withVideoStore(t, store)

	_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model":           "m",
		"prompt":          "p",
		"input_reference": map[string]any{"image_url": "https://example.test/first.png"},
	}))
	if rej != nil || len(store.asked) != 1 || !store.asked[0] {
		t.Fatalf("a carried reference must reach the precheck as true, asked=%v rej=%+v", store.asked, rej)
	}

	store.asked = nil
	_, rej = admitVideo(t, "application/json", videoJSON(t, map[string]any{"model": "m", "prompt": "p"}))
	if rej != nil || len(store.asked) != 1 || store.asked[0] {
		t.Fatalf("a request without a reference must reach the precheck as false, asked=%v rej=%+v", store.asked, rej)
	}

	store.asked = nil
	_, rej = admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model":           "m",
		"prompt":          "p",
		"input_reference": map[string]any{},
	}))
	if rej != nil || len(store.asked) != 1 || store.asked[0] {
		t.Fatalf("a present-but-empty reference must reach the precheck as false, asked=%v rej=%+v", store.asked, rej)
	}
}

func withVideoStore(t *testing.T, store videoTaskStore) {
	t.Helper()
	prev := videoTasks
	videoTasks = store
	t.Cleanup(func() { videoTasks = prev })
}

// The Create-stage fallback: the walk approved a representable
// candidate, but by the time the delivery persists the row the pricing
// reads as overflow (a mid-flight price edit is the shape) — the
// delivery answers the request-shaped 400 with the pricing-overflow fail
// reason, and nothing is persisted behind the caller's back.
func TestVideoCreatePricingOverflowRefuses(t *testing.T) {
	withVideoStore(t, &stubVideoStore{createErr: &PricingOverflowError{
		UnitPrice: 5e12, Seconds: 6,
	}})
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "m", "prompt": "p",
	}))
	if rej != nil {
		t.Fatalf("admit must pass the representable candidate: %+v", rej)
	}
	prev := isDashScopeBase
	isDashScopeBase = func(string) bool { return true }
	t.Cleanup(func() { isDashScopeBase = prev })
	cand := Candidate{
		ProviderModelName: "wan2.7-t2v", BillingMode: BillingModeVideo,
		BaseURL:           "https://dashscope.aliyuncs.com/compatible-mode/v1",
		VideoPricingTiers: `{"tiers":[{"resolution":"720P","purchase_price":0.3,"sell_price":0.5}]}`,
	}
	if v := payload.Supports(cand); !v.OK {
		t.Fatalf("the walk must approve the representable candidate, got %+v", v)
	}
	if _, err := payload.PrepareUpstream(cand); err != nil {
		t.Fatalf("prepare: %v", err)
	}

	client := &stubClient{}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"output":{"task_id":"t-1","task_status":"PENDING"},"request_id":"r"}`)),
	}
	d := payload.Deliver(DeliveryTools{
		Client:    client,
		Limits:    TransferLimits{MaxResponseBytes: 4096},
		RequestID: "req-overflow-deliver",
	}, resp)
	if d.BillingStatus != http.StatusBadRequest || d.Fault != fact.FaultClient {
		t.Fatalf("the delivery must refuse the overflow with a request-shaped 400, got %+v", d)
	}
	if d.FailReason != "video_pricing_overflow" {
		t.Fatalf("the delivery must carry the pricing-overflow fail reason, got %q", d.FailReason)
	}
	if !client.Committed() || client.CommittedStatus() != http.StatusBadRequest {
		t.Fatalf("the caller's answer must be the request-shaped 400, got committed=%v status=%d",
			client.Committed(), client.CommittedStatus())
	}
}

func TestVideoAdmitBudgetPrecheckRefuses(t *testing.T) {
	withVideoStore(t, &stubVideoStore{precheckErr: &BudgetExceededError{
		Limit: 1_000_000, Spent: 0, InFlight: 0, Ask: 2_800_000,
	}})
	_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "sora-2", "prompt": "a calico cat at a piano",
	}))
	if rej == nil {
		t.Fatalf("a certain budget overflow must be refused at the door")
	}
	if rej.Status != http.StatusTooManyRequests || rej.ErrorType != errTypeInsufficientQuota {
		t.Fatalf("the refusal must be a quota-shaped 429, got %+v", rej)
	}
	if rej.FailReason != "video_budget_exceeded" {
		t.Fatalf("the refusal must keep the budget fail reason, got %q", rej.FailReason)
	}
	if !strings.Contains(rej.Message, "limit 1000000") || !strings.Contains(rej.Message, "this task 2800000") {
		t.Fatalf("the refusal must carry the arithmetic, got %q", rej.Message)
	}
}

func TestVideoAdmitPricingOverflowPrecheckRefuses(t *testing.T) {
	withVideoStore(t, &stubVideoStore{precheckErr: &PricingOverflowError{
		UnitPrice: 1e13, Seconds: 5,
	}})
	_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "sora-2", "prompt": "a calico cat at a piano",
	}))
	if rej == nil {
		t.Fatalf("a certain pricing overflow must be refused at the door")
	}
	if rej.Status != http.StatusBadRequest || rej.ErrorType != errTypeInvalidRequest {
		t.Fatalf("the refusal must be a request-shaped 400, got %+v", rej)
	}
	if rej.FailReason != "video_pricing_overflow" {
		t.Fatalf("the refusal must keep the pricing-overflow fail reason, got %q", rej.FailReason)
	}
	if !strings.Contains(rej.Message, "unit price 1e+13") || !strings.Contains(rej.Message, "beyond the largest amount the money column can hold") {
		t.Fatalf("the refusal must say the price is beyond the representable range, got %q", rej.Message)
	}
}

func TestVideoAdmitBudgetPrecheckStaysSilentWhenUnsure(t *testing.T) {
	// A precheck that cannot say — any error that is not a budget
	// refusal — must not refuse the call: the exact gate still runs in
	// Create, and turning an unsure read into a refusal would trade
	// certain orphan renders for possible ones.
	withVideoStore(t, &stubVideoStore{precheckErr: errors.New("transient read")})
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
		"model": "sora-2", "prompt": "a calico cat at a piano",
	}))
	if rej != nil {
		t.Fatalf("an unsure precheck must not refuse, got %+v", rej)
	}
	if payload == nil {
		t.Fatalf("the payload must be admitted")
	}
}

func TestVideoPayloadKlingWhitelistVerdicts(t *testing.T) {
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{"model": "m", "prompt": "p"}))
	if rej != nil {
		t.Fatalf("admit refused: %+v", rej)
	}
	prev := isKlingBase
	isKlingBase = func(string) bool { return true }
	t.Cleanup(func() { isKlingBase = prev })
	// The model name rides in the submit path, so a name without an
	// endpoint would dial a route that does not exist — refused per
	// candidate, locally, with its own reason: the same shape the wan
	// family gate takes. The near-miss spellings of listed names stay
	// outside too — a shorter prefix of one, or a listed name with a
	// suffix bolted on.
	v := payload.Supports(Candidate{ProviderModelName: "kling-2.6", BillingMode: BillingModeVideo, BaseURL: "https://api-beijing.klingai.com"})
	if v.OK || v.Reason != klingModelUnsupported || !v.LocalRefusal {
		t.Fatalf("a model off the endpoint list must be refused locally with its own reason, got %+v", v)
	}
	for _, name := range []string{"kling-4", "kling-4.0-flash-pro"} {
		if v := payload.Supports(Candidate{ProviderModelName: name, BillingMode: BillingModeVideo, BaseURL: "https://api-beijing.klingai.com"}); v.OK || v.Reason != klingModelUnsupported || !v.LocalRefusal {
			t.Fatalf("near-miss model %q must be refused locally with the endpoint-list reason, got %+v", name, v)
		}
	}
	for _, name := range []string{"kling-3.0", "kling-3.0-turbo", "kling-4.0", "kling-4.0-flash"} {
		if v := payload.Supports(Candidate{ProviderModelName: name, BillingMode: BillingModeVideo, BaseURL: "https://api-beijing.klingai.com"}); !v.OK {
			t.Fatalf("endpoint-listed model %q must be supported, got %+v", name, v)
		}
	}
}

// The MiniMax name gate takes the shape the wan family and Kling endpoint
// gates do: a model name outside the dialect's enum is refused locally —
// nothing is sent upstream — and the listed names pass it on to the gates
// after it.
func TestVideoPayloadMiniMaxNameVerdict(t *testing.T) {
	// An eight-second ask: inside every listed model's range, so what the
	// verdict reports below is the name gate alone.
	payload, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{"model": "m", "prompt": "p", "seconds": 8}))
	if rej != nil {
		t.Fatalf("admit refused: %+v", rej)
	}
	prev := isMiniMaxBase
	isMiniMaxBase = func(string) bool { return true }
	t.Cleanup(func() { isMiniMaxBase = prev })
	const base = "https://api.minimax.io"
	v := payload.Supports(Candidate{ProviderModelName: "MiniMax-Hailuo-2.3", BillingMode: BillingModeVideo, BaseURL: base})
	if v.OK || v.Reason != minimaxModelUnsupported || !v.LocalRefusal {
		t.Fatalf("a model outside the enum must be refused locally with its own reason, got %+v", v)
	}
	for _, name := range []string{"MiniMax-H3", "MiniMax-H3-Max", "MiniMax-H3-Highspeed", "MiniMax-H3-Lite"} {
		if v := payload.Supports(Candidate{ProviderModelName: name, BillingMode: BillingModeVideo, BaseURL: base}); !v.OK {
			t.Fatalf("enum model %q must pass the name gate, got %+v", name, v)
		}
	}
	// A near-miss extension of a listed spelling stays outside too: the
	// enum is exact, and no longer name rides in on a listed prefix.
	if v := payload.Supports(Candidate{ProviderModelName: "MiniMax-H3-Lite-Pro", BillingMode: BillingModeVideo, BaseURL: base}); v.OK || v.Reason != minimaxModelUnsupported || !v.LocalRefusal {
		t.Fatalf("a near-miss name must be refused locally with the enum reason, got %+v", v)
	}
}

// The gates judge in order, and a candidate that breaks several reports the
// outermost one: dialect before billing, reference before tier, tier before
// seconds. An empty billing mode reads as the token billing it would settle
// with, and an empty reference object is the text generation it is.
func TestVideoGateOrder(t *testing.T) {
	dashScopeCandidate := func(name, billingMode string) Candidate {
		return Candidate{
			ProviderModelName: name, BillingMode: billingMode,
			BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
		}
	}
	admit := func(t *testing.T, fields map[string]any) Payload {
		t.Helper()
		payload, rej := admitVideo(t, "application/json", videoJSON(t, fields))
		if rej != nil {
			t.Fatalf("admit refused: %+v", rej)
		}
		return payload
	}

	t.Run("the dialect gate precedes the billing gate", func(t *testing.T) {
		payload := admit(t, map[string]any{"model": "m", "prompt": "p"})
		v := payload.Supports(Candidate{ProviderModelName: "sora-2", BillingMode: BillingModeToken, BaseURL: "https://api.openai.com/v1"})
		if v.OK || v.Reason != openAIVideoUnsupported {
			t.Fatalf("a base no dialect speaks must refuse at the first gate, got %+v", v)
		}
	})

	t.Run("the reference gate precedes the tier gate", func(t *testing.T) {
		// The first-frame model with a 480P ask — a tier its row lacks — and
		// no frame: the reference refusal is the one reported.
		prev := isDashScopeBase
		isDashScopeBase = func(string) bool { return true }
		t.Cleanup(func() { isDashScopeBase = prev })
		payload := admit(t, map[string]any{"model": "m", "prompt": "p", "size": "640x640"})
		v := payload.Supports(dashScopeCandidate("wan2.7-i2v", BillingModeVideo))
		if v.OK || !strings.Contains(v.Reason, "generates video from a first frame image") {
			t.Fatalf("the reference gate must fire before the tier gate, got %+v", v)
		}
	})

	t.Run("the tier gate precedes the seconds gate", func(t *testing.T) {
		// A flash row with a 4K ask — a tier it does not generate — for three
		// seconds, below its documented minimum: the tier refusal is the one
		// reported.
		prev := isArkBase
		isArkBase = func(string) bool { return true }
		t.Cleanup(func() { isArkBase = prev })
		payload := admit(t, map[string]any{"model": "m", "prompt": "p", "seconds": 3, "size": "3840x2160"})
		if v := payload.Supports(Candidate{ProviderModelName: "doubao-seedance-2-5-flash-260128", BillingMode: BillingModeVideo, BaseURL: "https://ark.cn-beijing.volces.com/api/v3"}); v.OK || !strings.Contains(v.Reason, "does not generate 4K video") {
			t.Fatalf("the tier gate must fire before the seconds gate, got %+v", v)
		}
	})

	t.Run("the billing gate precedes the capability gates", func(t *testing.T) {
		// A listed model billed token with an ask its range would also
		// refuse: the billing refusal is the one reported, because whether
		// the mapping even prices this request is the outermost question.
		prev := isDashScopeBase
		isDashScopeBase = func(string) bool { return true }
		t.Cleanup(func() { isDashScopeBase = prev })
		payload := admit(t, map[string]any{"model": "m", "prompt": "p", "seconds": 20})
		v := payload.Supports(dashScopeCandidate("wan2.7-t2v", BillingModeToken))
		if v.OK || !strings.Contains(v.Reason, "candidate bills token") {
			t.Fatalf("the billing gate must fire before the capability gates, got %+v", v)
		}
	})

	t.Run("an empty billing mode reads as token", func(t *testing.T) {
		prev := isDashScopeBase
		isDashScopeBase = func(string) bool { return true }
		t.Cleanup(func() { isDashScopeBase = prev })
		payload := admit(t, map[string]any{"model": "m", "prompt": "p"})
		v := payload.Supports(dashScopeCandidate("wan2.7-t2v", ""))
		want := "candidate bills token; a video model's candidate must bill per second or per million tokens of video"
		if v.OK || v.Reason != want {
			t.Fatalf("an empty billing mode must be refused as token, got %+v", v)
		}
	})

	t.Run("an empty reference object is no reference", func(t *testing.T) {
		prev := isDashScopeBase
		isDashScopeBase = func(string) bool { return true }
		t.Cleanup(func() { isDashScopeBase = prev })
		payload := admit(t, map[string]any{
			"model": "m", "prompt": "p", "input_reference": map[string]any{},
		})
		v := payload.Supports(dashScopeCandidate("wan2.7-i2v", BillingModeVideo))
		if v.OK || !strings.Contains(v.Reason, "generates video from a first frame image") {
			t.Fatalf("a present-but-empty reference must count as none, got %+v", v)
		}
	})
}

// dashScopeCandidateForTest builds a dashscope candidate the walk's
// dialect gate accepts: the base detector override lives in each test.
func dashScopeCandidateForTest(name string) Candidate {
	return Candidate{
		ProviderModelName: name, BillingMode: BillingModeVideo,
		BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
	}
}

// TestVideoGateSlots walks the slot gates through the payload: a slot the
// row declares passes, an unsupported one and a passed cap refuse the
// candidate with the capability's own sentence, and the slots this
// vocabulary added refuse the candidates of rows that never declared a
// slot range — nothing rides silently into a construction layer that
// cannot spell it.
func TestVideoGateSlots(t *testing.T) {
	prev := isDashScopeBase
	isDashScopeBase = func(string) bool { return true }
	t.Cleanup(func() { isDashScopeBase = prev })

	admit := func(t *testing.T, fields map[string]any) Payload {
		t.Helper()
		payload, rej := admitVideo(t, "application/json", videoJSON(t, fields))
		if rej != nil {
			t.Fatalf("admit refused: %+v", rej)
		}
		return payload
	}

	t.Run("a declared slot inside its cap passes", func(t *testing.T) {
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"last_frame": map[string]any{"image_url": "https://example.test/last.png"},
		})
		if v := payload.Supports(dashScopeCandidateForTest("wan3.0-video")); !v.OK {
			t.Fatalf("wan3.0 takes a last frame, got %+v", v)
		}
		payload = admit(t, map[string]any{"model": "m", "prompt": "p",
			"reference_audios": []map[string]any{{"audio_url": "https://example.test/a.wav"}}})
		if v := payload.Supports(dashScopeCandidateForTest("wan3.0-video")); !v.OK {
			t.Fatalf("wan3.0 takes reference audios, got %+v", v)
		}
	})

	t.Run("an unsupported slot refuses the candidate", func(t *testing.T) {
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"last_frame": map[string]any{"image_url": "https://example.test/last.png"}})
		v := payload.Supports(dashScopeCandidateForTest("wan2.7-t2v"))
		if v.OK || !v.LocalRefusal || v.Reason != "wan2.7-t2v takes no last_frame slot" {
			t.Fatalf("got %+v, want the slot refusal", v)
		}
		payload = admit(t, map[string]any{"model": "m", "prompt": "p",
			"middle_frames": []map[string]any{{"image_url": "https://example.test/m.png"}}})
		if v := payload.Supports(dashScopeCandidateForTest("wan3.0-video")); v.OK ||
			v.Reason != "wan3.0-video takes no middle_frames slot" {
			t.Fatalf("got %+v, want the middle-frame refusal", v)
		}
	})

	t.Run("a passed cap refuses the candidate", func(t *testing.T) {
		refs := make([]map[string]any, 11)
		for i := range refs {
			refs[i] = map[string]any{"image_url": "https://example.test/r.png"}
		}
		payload := admit(t, map[string]any{"model": "m", "prompt": "p", "reference_images": refs})
		v := payload.Supports(dashScopeCandidateForTest("wan3.0-video"))
		if v.OK || !v.LocalRefusal ||
			v.Reason != "wan3.0-video takes at most 10 reference_images; the request carries 11" {
			t.Fatalf("got %+v, want the cap refusal", v)
		}
		payload = admit(t, map[string]any{"model": "m", "prompt": "p",
			"reference_audios": []map[string]any{{"audio_url": "https://example.test/1.wav"}, {"audio_url": "https://example.test/2.wav"}}})
		if v := payload.Supports(dashScopeCandidateForTest("wan2.7-t2v")); v.OK ||
			v.Reason != "wan2.7-t2v takes at most 1 reference_audios; the request carries 2" {
			t.Fatalf("got %+v, want the one-audio cap refusal", v)
		}
	})

	t.Run("a row without a declared slot range refuses the new slots", func(t *testing.T) {
		// The unlisted name is the undeclared reading: every table row
		// declares the vocabulary now, and a name no table carries has no
		// slot set to judge with.
		name := "wan2.6-t2v"
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"last_frame": map[string]any{"image_url": "https://example.test/last.png"}})
		prev := isDashScopeBase
		isDashScopeBase = func(string) bool { return true }
		t.Cleanup(func() { isDashScopeBase = prev })
		v := payload.Supports(dashScopeCandidateForTest(name))
		if v.OK || !v.LocalRefusal ||
			v.Reason != name+" has no documented last_frame slot this gateway can carry" {
			t.Fatalf("%s: got %+v, want the undeclared-slot refusal", name, v)
		}
	})

	t.Run("an ark row judges its declared slots", func(t *testing.T) {
		prev := isArkBase
		isArkBase = func(string) bool { return true }
		t.Cleanup(func() { isArkBase = prev })
		ark := Candidate{ProviderModelName: "doubao-seedance-2-0-260128", BillingMode: BillingModeVideo, BaseURL: "https://ark.cn-beijing.volces.com/api/v3"}
		// The 2.0 row declares the frame slots, so a last frame passes
		// the walk where its undeclared past refused it.
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"last_frame": map[string]any{"image_url": "https://example.test/last.png"}})
		if v := payload.Supports(ark); !v.OK {
			t.Fatalf("the ark row takes a last frame, got %+v", v)
		}
		// And its own caps answer at the walk: one past nine reference
		// images is the row's documented number, not a generic refusal.
		refs := make([]map[string]any, 10)
		for i := range refs {
			refs[i] = map[string]any{"image_url": "https://example.test/r.png"}
		}
		payload = admit(t, map[string]any{"model": "m", "prompt": "p", "reference_images": refs})
		if v := payload.Supports(ark); v.OK || !v.LocalRefusal ||
			v.Reason != "doubao-seedance-2-0-260128 takes at most 9 reference_images; the request carries 10" {
			t.Fatalf("got %+v, want the ark cap refusal", v)
		}
	})

	t.Run("the kling 4.0 row counts its keyframes together", func(t *testing.T) {
		prevKling, prevDS := isKlingBase, isDashScopeBase
		isKlingBase = func(string) bool { return true }
		isDashScopeBase = func(string) bool { return false }
		t.Cleanup(func() { isKlingBase, isDashScopeBase = prevKling, prevDS })
		// One first frame, ten middle frames, and one last frame: every
		// per-kind cap passes and the pictures together pass the page's
		// own ten-picture cap, the one bound the page actually states.
		middles := make([]map[string]any, 10)
		for i := range middles {
			middles[i] = map[string]any{"image_url": "https://example.test/m.png"}
		}
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"first_frame":   map[string]any{"image_url": "https://example.test/f.png"},
			"middle_frames": middles,
			"last_frame":    map[string]any{"image_url": "https://example.test/last.png"}})
		v := payload.Supports(Candidate{ProviderModelName: "kling-4.0", BillingMode: BillingModeVideo, BaseURL: "https://api-beijing.klingai.com"})
		if v.OK || !v.LocalRefusal ||
			v.Reason != "kling-4.0 takes at most 10 keyframes in one submit, first, middle, and last frames together; the request carries 12" {
			t.Fatalf("got %+v, want the keyframe-total refusal", v)
		}
		// Ten pictures in one submit ride: the combined cap is the count
		// the page states, not one fewer.
		payload = admit(t, map[string]any{"model": "m", "prompt": "p",
			"first_frame":   map[string]any{"image_url": "https://example.test/f.png"},
			"middle_frames": middles[:9]})
		if v := payload.Supports(Candidate{ProviderModelName: "kling-4.0", BillingMode: BillingModeVideo, BaseURL: "https://api-beijing.klingai.com"}); !v.OK {
			t.Fatalf("ten frame pictures must pass the walk, got %+v", v)
		}
	})

	t.Run("a present-but-empty slot is no slot", func(t *testing.T) {
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"last_frame": map[string]any{}, "reference_images": []map[string]any{{}}})
		if v := payload.Supports(dashScopeCandidateForTest("wan3.0-video")); !v.OK {
			t.Fatalf("empty slot objects must ride as none, got %+v", v)
		}
	})
}

// TestVideoGateMutex walks the frame-versus-reference exclusivity through
// the payload: the wan3.0 row refuses a submit naming both kinds, its own
// frame pair composes, and the wan2.7 image-to-video row — whose page
// documents the driving audio beside its frames — composes audio and
// frames freely.
func TestVideoGateMutex(t *testing.T) {
	prev := isDashScopeBase
	isDashScopeBase = func(string) bool { return true }
	t.Cleanup(func() { isDashScopeBase = prev })

	admit := func(t *testing.T, fields map[string]any) Payload {
		t.Helper()
		payload, rej := admitVideo(t, "application/json", videoJSON(t, fields))
		if rej != nil {
			t.Fatalf("admit refused: %+v", rej)
		}
		return payload
	}

	t.Run("frames and references refuse together", func(t *testing.T) {
		for _, fields := range []map[string]any{
			{"model": "m", "prompt": "p",
				"input_reference":  map[string]any{"image_url": "https://example.test/first.png"},
				"reference_images": []map[string]any{{"image_url": "https://example.test/ref.png"}}},
			{"model": "m", "prompt": "p",
				"last_frame":       map[string]any{"image_url": "https://example.test/last.png"},
				"reference_audios": []map[string]any{{"audio_url": "https://example.test/a.wav"}}},
			{"model": "m", "prompt": "p",
				"last_frame":       map[string]any{"image_url": "https://example.test/last.png"},
				"reference_videos": []map[string]any{{"video_url": "https://example.test/v.mp4"}}},
		} {
			payload := admit(t, fields)
			v := payload.Supports(dashScopeCandidateForTest("wan3.0-video"))
			if v.OK || !v.LocalRefusal ||
				v.Reason != "wan3.0-video takes first or last frames or reference media, not both in one submit" {
				t.Fatalf("got %+v, want the exclusivity refusal", v)
			}
		}
	})

	t.Run("the frame pair composes, references compose with references", func(t *testing.T) {
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"first_frame": map[string]any{"image_url": "https://example.test/first.png"},
			"last_frame":  map[string]any{"image_url": "https://example.test/last.png"}})
		if v := payload.Supports(dashScopeCandidateForTest("wan3.0-video")); !v.OK {
			t.Fatalf("wan3.0 takes first and last together, got %+v", v)
		}
		payload = admit(t, map[string]any{"model": "m", "prompt": "p",
			"reference_videos": []map[string]any{{"video_url": "https://example.test/v.mp4"}},
			"reference_audios": []map[string]any{{"audio_url": "https://example.test/a.wav"}}})
		if v := payload.Supports(dashScopeCandidateForTest("wan3.0-video")); !v.OK {
			t.Fatalf("references compose freely with references, got %+v", v)
		}
	})

	t.Run("the driving shape composes audio with frames", func(t *testing.T) {
		payload := admit(t, map[string]any{"model": "m", "prompt": "p",
			"first_frame":      map[string]any{"image_url": "https://example.test/first.png"},
			"reference_audios": []map[string]any{{"audio_url": "https://example.test/a.wav"}}})
		if v := payload.Supports(dashScopeCandidateForTest("wan2.7-i2v")); !v.OK {
			t.Fatalf("wan2.7-i2v composes frames with its driving audio, got %+v", v)
		}
	})
}

// TestVideoGateParamRefusal walks the parameter gates through the payload:
// a non-default value on a knob the row lacks refuses the candidate with
// the capability's own sentence — on a declared row because its page does
// not document the knob, on an undeclared one because no capability range
// is registered to carry it at all — while an explicit default and a
// request carrying none of the new vocabulary ride exactly as they always
// have.
func TestVideoGateParamRefusal(t *testing.T) {
	prev := isDashScopeBase
	isDashScopeBase = func(string) bool { return true }
	t.Cleanup(func() { isDashScopeBase = prev })

	admit := func(t *testing.T, fields map[string]any) Payload {
		t.Helper()
		payload, rej := admitVideo(t, "application/json", videoJSON(t, fields))
		if rej != nil {
			t.Fatalf("admit refused: %+v", rej)
		}
		return payload
	}

	cases := []struct {
		name    string
		fields  map[string]any
		cand    string
		wantOK  bool
		wantVer string
	}{
		{
			name:   "generate_audio false on wan2.7 refuses",
			fields: map[string]any{"model": "m", "prompt": "p", "generate_audio": false},
			cand:   "wan2.7-t2v", wantVer: "wan2.7-t2v takes no generate_audio parameter",
		},
		{
			name:   "generate_audio true on wan2.7 rides as the default",
			fields: map[string]any{"model": "m", "prompt": "p", "generate_audio": true},
			cand:   "wan2.7-t2v", wantOK: true,
		},
		{
			name:   "generate_audio false on wan3.0 is its knob",
			fields: map[string]any{"model": "m", "prompt": "p", "generate_audio": false},
			cand:   "wan3.0-video", wantOK: true,
		},
		{
			name:   "seed on wan2.7 is its knob",
			fields: map[string]any{"model": "m", "prompt": "p", "seed": 42},
			cand:   "wan2.7-t2v", wantOK: true,
		},
		{
			// The 2.7 pages document no -1 pick; the gate is knob-blind to
			// seed values, so the sentinel rides for the vendor to answer.
			name:   "seed values on wan2.7 ride for the vendor to answer",
			fields: map[string]any{"model": "m", "prompt": "p", "seed": -1},
			cand:   "wan2.7-t2v", wantOK: true,
		},
		{
			name:   "smart duration still refuses on wan2.7-t2v",
			fields: map[string]any{"model": "m", "prompt": "p", "seconds": -1},
			cand:   "wan2.7-t2v", wantVer: "wan2.7-t2v does not support the smart duration; seconds -1 is not a length it can make",
		},
		{
			name:   "the seed sentinel on wan3.0 is its knob",
			fields: map[string]any{"model": "m", "prompt": "p", "seed": -1},
			cand:   "wan3.0-video", wantOK: true,
		},
		{
			name:   "negative_prompt on wan3.0 refuses",
			fields: map[string]any{"model": "m", "prompt": "p", "negative_prompt": "blurry"},
			cand:   "wan3.0-video", wantVer: "wan3.0-video takes no negative_prompt parameter",
		},
		{
			name:   "negative_prompt on wan2.7 is its knob",
			fields: map[string]any{"model": "m", "prompt": "p", "negative_prompt": "blurry"},
			cand:   "wan2.7-t2v", wantOK: true,
		},
		{
			name:   "hdr refuses on every wan row",
			fields: map[string]any{"model": "m", "prompt": "p", "hdr": true},
			cand:   "wan3.0-video", wantVer: "wan3.0-video takes no hdr parameter",
		},
		{
			name:   "a non-default knob on an undeclared row refuses",
			fields: map[string]any{"model": "m", "prompt": "p", "generate_audio": false},
			cand:   "wan2.6-t2v", wantVer: "wan2.6-t2v has no documented generate_audio parameter this gateway can carry",
		},
		{
			name:   "watermark true on wan2.2 refuses",
			fields: map[string]any{"model": "m", "prompt": "p", "watermark": true},
			cand:   "wan2.2-t2v-plus", wantVer: "wan2.2-t2v-plus has no documented watermark parameter this gateway can carry",
		},
		{
			name:   "default-equal values ride silent on an undeclared row",
			fields: map[string]any{"model": "m", "prompt": "p", "watermark": false, "generate_audio": true, "hdr": false},
			cand:   "wan2.2-t2v-plus", wantOK: true,
		},
		{
			name: "the old five fields ride as they always have",
			fields: map[string]any{"model": "m", "prompt": "p", "seconds": 8, "size": "1280x720",
				"input_reference": map[string]any{"image_url": "https://example.test/first.png"}},
			cand: "wan2.2-t2v-plus", wantOK: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload := admit(t, tc.fields)
			v := payload.Supports(dashScopeCandidateForTest(tc.cand))
			if tc.wantOK {
				if !v.OK {
					t.Fatalf("got %+v, want the candidate approved", v)
				}
				return
			}
			if v.OK || !v.LocalRefusal || v.Reason != tc.wantVer {
				t.Fatalf("got %+v, want %q", v, tc.wantVer)
			}
		})
	}
}

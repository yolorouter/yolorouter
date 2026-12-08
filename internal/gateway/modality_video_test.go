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
	for _, seconds := range []int{-1, 31} {
		_, rej := admitVideo(t, "application/json", videoJSON(t, map[string]any{
			"model": "m", "prompt": "p", "seconds": seconds,
		}))
		if rej == nil || rej.Status != http.StatusBadRequest || rej.ErrorType != errTypeInvalidRequest {
			t.Fatalf("seconds %d: got %+v, want a 400 invalid_request_error", seconds, rej)
		}
		if rej.FailReason != "invalid_seconds" || rej.Message != "seconds must be an integer from 1 to 30" {
			t.Fatalf("seconds %d: fail reason %q message %q", seconds, rej.FailReason, rej.Message)
		}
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

package handler

// The video enable rule through the wire: the console keys its message off
// the 12114 envelope, so the sentinel must be registered in the service error
// table with the verbatim flag — an unregistered or plain-registered sentinel
// would collapse to the registered sentence or to a generic 500, and the two
// parts (the rule statement plus which candidate bills what) would never
// reach the admin.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/yolorouter/yolorouter/pkg/errcode"
)

func TestVideoBillingMismatchAnswers400(t *testing.T) {
	providerRouter, db := newProviderTestRouter(t)
	providerID := createProviderAndKeyForModelTest(t, providerRouter)
	r := newModelTestRouterSharingProviderDB(t, db, &alwaysSuccessClient{})

	w, env := doJSON(t, r, http.MethodPost, "/api/admin/models", map[string]interface{}{
		"name": "video-bill-400", "output_modalities": []string{"video"},
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("create video model: expected 200, got %d, body: %s", w.Code, w.Body.String())
	}
	var created struct {
		ID uint `json:"id"`
	}
	if err := json.Unmarshal(env.Data, &created); err != nil {
		t.Fatalf("unmarshal model: %v", err)
	}

	w, env = doJSON(t, r, http.MethodPost,
		fmt.Sprintf("/api/admin/models/%d/candidates/test-and-create", created.ID),
		map[string]interface{}{
			"provider_id": providerID, "provider_model_name": "video-bill-400-real",
			"billing_mode": "token", "management_status": 1,
		}, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d, body: %s", w.Code, w.Body.String())
	}
	if env.Code != errcode.ModelVideoBillingMismatch {
		t.Fatalf("code = %d, want %d (body: %s)", env.Code, errcode.ModelVideoBillingMismatch, w.Body.String())
	}
	want := fmt.Sprintf("%s: enabled candidate of provider %d bills %q",
		errcode.GetMessage(errcode.ModelVideoBillingMismatch), providerID, "token")
	if env.Message != want {
		t.Fatalf("message = %q, want the two-part reason verbatim: %q", env.Message, want)
	}
}

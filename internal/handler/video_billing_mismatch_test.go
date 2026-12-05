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
	// Pinned as a literal, not read back through the constant: the console
	// looks the number up in its own dictionary, so the VALUE is the wire
	// contract — renumbering the constant would turn every refusal in the
	// console into a bare "error <code>".
	if env.Code != 12114 {
		t.Fatalf("code = %d, want 12114 (body: %s)", env.Code, w.Body.String())
	}
	if errcode.ModelVideoBillingMismatch != 12114 {
		t.Fatalf("ModelVideoBillingMismatch = %d, want the wire value 12114", errcode.ModelVideoBillingMismatch)
	}
	want := fmt.Sprintf("%s: enabled candidate of provider %d bills %q",
		errcode.GetMessage(errcode.ModelVideoBillingMismatch), providerID, "token")
	if env.Message != want {
		t.Fatalf("message = %q, want the two-part reason verbatim: %q", env.Message, want)
	}
}

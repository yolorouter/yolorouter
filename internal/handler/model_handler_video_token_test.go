package handler

// The video billing declarations through the plain create endpoint: a
// valid declaration must land on the stored row exactly as submitted,
// and every refusal — no table, an upstream that cannot settle the
// per-million-tokens mode, a tier name outside the standard vocabulary
// (judged on either video mode alike) — answers the billing field's own
// 400 with its error code and stores nothing. The HTTP face carries the
// generic billing message by design; the specific reason sentences are
// asserted at the service boundary.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/yolorouter/yolorouter/internal/model"
	"github.com/yolorouter/yolorouter/pkg/errcode"
)

// arkProviderBaseURL is a base_url whose host the billing rules accept for
// the per-million-tokens video mode.
const arkProviderBaseURL = "https://ark.cn-beijing.volces.com/api/v3"

func TestCreateVideoTokenCandidate(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		body    map[string]interface{}
		// wantCode is the expected HTTP status; wantErrCode the envelope's
		// error code on the refusal cases (0 on the success case).
		wantCode    int
		wantErrCode int
		// check inspects the stored row on the success case.
		check func(t *testing.T, row model.ModelCandidate)
	}{
		{
			name:    "an ark upstream with a table stores the declaration verbatim",
			baseURL: arkProviderBaseURL,
			body: map[string]interface{}{
				"billing_mode": "video_token",
				"video_pricing_tiers": map[string]interface{}{
					"tiers": []map[string]interface{}{
						{"resolution": "720P", "purchase_price": 40, "sell_price": 70},
						{"resolution": "", "purchase_price": 30, "sell_price": 46},
					},
				},
			},
			wantCode: http.StatusOK,
			check: func(t *testing.T, row model.ModelCandidate) {
				if row.BillingMode != model.BillingModeVideoToken {
					t.Fatalf("stored billing mode = %q, want video_token", row.BillingMode)
				}
				tiers := model.ParseVideoPricingTiers(row.VideoPricingTiers)
				if tiers == nil || len(tiers.Tiers) != 2 {
					t.Fatalf("stored video tiers = %q, want two tiers", row.VideoPricingTiers)
				}
				if tiers.Tiers[0].Resolution != "720P" || tiers.Tiers[0].PurchasePrice != 40 || tiers.Tiers[0].SellPrice != 70 {
					t.Fatalf("stored tier = %+v, want 720P/40/70", tiers.Tiers[0])
				}
				if tiers.Tiers[1].Resolution != "" || tiers.Tiers[1].SellPrice != 46 {
					t.Fatalf("stored generic tier = %+v, want empty/46", tiers.Tiers[1])
				}
			},
		},
		{
			name:        "no table is refused with the billing code",
			baseURL:     arkProviderBaseURL,
			body:        map[string]interface{}{"billing_mode": "video_token"},
			wantCode:    http.StatusBadRequest,
			wantErrCode: errcode.ModelBillingInvalid,
		},
		{
			name:        "a non-ark upstream is refused with the billing code",
			baseURL:     "https://api.example.com/v1",
			body:        map[string]interface{}{"billing_mode": "video_token", "video_pricing_tiers": map[string]interface{}{"tiers": []map[string]interface{}{{"resolution": "720P", "purchase_price": 40, "sell_price": 70}}}},
			wantCode:    http.StatusBadRequest,
			wantErrCode: errcode.ModelBillingInvalid,
		},
		{
			name:        "a non-standard tier name is refused in video mode",
			baseURL:     "https://api.example.com/v1",
			body:        map[string]interface{}{"billing_mode": "video", "video_pricing_tiers": map[string]interface{}{"tiers": []map[string]interface{}{{"resolution": "768P", "purchase_price": 1, "sell_price": 2}}}},
			wantCode:    http.StatusBadRequest,
			wantErrCode: errcode.ModelBillingInvalid,
		},
		{
			name:        "a non-standard tier name is refused in the per-million-tokens mode",
			baseURL:     arkProviderBaseURL,
			body:        map[string]interface{}{"billing_mode": "video_token", "video_pricing_tiers": map[string]interface{}{"tiers": []map[string]interface{}{{"resolution": "768P", "purchase_price": 1, "sell_price": 2}}}},
			wantCode:    http.StatusBadRequest,
			wantErrCode: errcode.ModelBillingInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providerRouter, db := newProviderTestRouter(t)
			providerBody := map[string]interface{}{
				"name": "provider-video-token", "base_url": tc.baseURL,
				"key_label": "primary", "key_plaintext": "sk-abcdefghijklmnopqrstuvwxyz1234", "test_model": "gpt-4o-mini",
				"management_status": 1,
			}
			w, env := doJSON(t, providerRouter, http.MethodPost, "/api/admin/providers", providerBody, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("setup: create provider failed: %d, body: %s", w.Code, w.Body.String())
			}
			var provider struct {
				ID uint `json:"id"`
			}
			if err := json.Unmarshal(env.Data, &provider); err != nil {
				t.Fatalf("unmarshal provider view: %v", err)
			}
			r := newModelTestRouterSharingProviderDB(t, db, &alwaysSuccessClient{})
			id := createModelForTest(t, r, "seedance")

			body := map[string]interface{}{
				"provider_id": provider.ID, "provider_model_name": "doubao-seedance-2-5", "input_price": 1, "output_price": 2,
			}
			for k, v := range tc.body {
				body[k] = v
			}
			w, env = doJSON(t, r, http.MethodPost, fmt.Sprintf("/api/admin/models/%d/candidates", id), body, nil)
			if w.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d, body: %s", tc.wantCode, w.Code, w.Body.String())
			}
			if tc.wantErrCode != 0 {
				if env.Code != tc.wantErrCode {
					t.Fatalf("expected error code %d, got %d", tc.wantErrCode, env.Code)
				}
				var count int64
				if err := db.Model(&model.ModelCandidate{}).Where("model_id = ?", id).Count(&count).Error; err != nil {
					t.Fatalf("count candidates: %v", err)
				}
				if count != 0 {
					t.Fatalf("the refused declaration stored %d candidates", count)
				}
				return
			}
			var resp struct {
				ID uint `json:"id"`
			}
			if err := json.Unmarshal(env.Data, &resp); err != nil {
				t.Fatalf("unmarshal candidate response: %v, %s", err, env.Data)
			}
			var row model.ModelCandidate
			if err := db.First(&row, "id = ?", resp.ID).Error; err != nil {
				t.Fatalf("load stored candidate: %v", err)
			}
			tc.check(t, row)
		})
	}
}

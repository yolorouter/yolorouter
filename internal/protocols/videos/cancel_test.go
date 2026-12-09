package videos

import (
	"strings"
	"testing"
)

func TestDashScopeCancelRouteAppendsTheVerb(t *testing.T) {
	if got, want := DashScopeCancelRoute("t-1"), "/api/v1/tasks/t-1/cancel"; got != want {
		t.Fatalf("route = %q, want %q", got, want)
	}
}

func TestArkCancelRouteIsTheTaskResource(t *testing.T) {
	if got, want := ArkCancelRoute("t-1"), "/api/v3/contents/generations/tasks/t-1"; got != want {
		t.Fatalf("route = %q, want %q (the poll route's spelling; DELETE is the difference)", got, want)
	}
}

func TestMiniMaxCancelRouteIsTheTaskResource(t *testing.T) {
	if got, want := MiniMaxCancelRoute("t-1"), "/v2/video_generation/t-1"; got != want {
		t.Fatalf("route = %q, want %q", got, want)
	}
}

func TestParseDashScopeCancelResponse(t *testing.T) {
	t.Run("a success carries the request id and no error", func(t *testing.T) {
		if biz := ParseDashScopeCancelResponse([]byte(`{"request_id":"45ac7f13"}`)); biz != nil {
			t.Fatalf("a request_id answer must read as success, got %v", biz)
		}
	})
	t.Run("a refusal carries the vendor's code and message", func(t *testing.T) {
		biz := ParseDashScopeCancelResponse([]byte(`{"code":"UnsupportedOperation","message":"task is not PENDING"}`))
		if biz == nil || biz.Code != "UnsupportedOperation" || biz.Message != "task is not PENDING" {
			t.Fatalf("the refusal must carry the vendor's own words, got %+v", biz)
		}
	})
	t.Run("a body without a request id is not a success", func(t *testing.T) {
		if biz := ParseDashScopeCancelResponse([]byte(`{"unexpected":true}`)); biz == nil {
			t.Fatal("an answer with no request_id and no code must not read as success")
		}
	})
	t.Run("a non-JSON body is a refusal, not a panic", func(t *testing.T) {
		if biz := ParseDashScopeCancelResponse([]byte(`<html>`)); biz == nil || !strings.Contains(biz.Message, "not JSON") {
			t.Fatalf("the shape error must say what was wrong, got %+v", biz)
		}
	})
}

func TestParseArkCancelResponse(t *testing.T) {
	if err := ParseArkCancelResponse([]byte(`{}`)); err != nil {
		t.Fatalf("the bare acknowledgment object is the success shape, got %v", err)
	}
	if err := ParseArkCancelResponse([]byte(``)); err == nil {
		t.Fatal("an empty body is not the acknowledgment shape")
	}
}

func TestParseMiniMaxCancelResponse(t *testing.T) {
	t.Run("the cancelled action reads back verbatim", func(t *testing.T) {
		action, err := ParseMiniMaxCancelResponse([]byte(`{"task_id":"424010985738629","action":"cancelled","status":"cancelled"}`))
		if err != nil || action != MiniMaxCancelActionCancelled {
			t.Fatalf("action = %q, err = %v; want cancelled and none", action, err)
		}
	})
	t.Run("the deleted action is reported, never read as a cancellation", func(t *testing.T) {
		action, err := ParseMiniMaxCancelResponse([]byte(`{"task_id":"424010985738629","action":"deleted","status":"deleted"}`))
		if err != nil || action != MiniMaxCancelActionDeleted {
			t.Fatalf("action = %q, err = %v; want deleted and none", action, err)
		}
	})
	t.Run("an answer without an action is a shape error", func(t *testing.T) {
		if _, err := ParseMiniMaxCancelResponse([]byte(`{"task_id":"1"}`)); err == nil {
			t.Fatal("a body with no action must not parse")
		}
	})
	t.Run("an unknown action is a shape error", func(t *testing.T) {
		if _, err := ParseMiniMaxCancelResponse([]byte(`{"task_id":"1","action":"exploded"}`)); err == nil {
			t.Fatal("an action outside the documented pair must not parse")
		}
	})
}

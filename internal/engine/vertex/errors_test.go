package vertex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
)

// ── NormalizeError 内核兼容性 ──

func TestNormalizeError_NonVertexError_Defaults(t *testing.T) {
	err := NormalizeError(fmt.Errorf("plain error"))
	var ve *VertexError
	if !errors.As(err, &ve) {
		t.Fatalf("NormalizeError 应返回 *VertexError，实际 %T", err)
	}
	if ve.Kind != "internal" {
		t.Errorf("普通错误应归一为 internal，实际 %q", ve.Kind)
	}
	if ve.Code != 500 {
		t.Errorf("普通错误应归一为 500，实际 %d", ve.Code)
	}
}

func TestNormalizeError_Nil(t *testing.T) {
	if err := NormalizeError(nil); err != nil {
		t.Errorf("nil 应透传 nil，实际 %v", err)
	}
}

// ── FriendlyErrorMessage 截断后缀 ──

func TestFriendlyErrorMessage_TruncatedSuffix(t *testing.T) {
	err := NewNetworkError(errors.New("stream idle timeout")).WithTruncated()
	msg := FriendlyErrorMessage(err)
	if msg == "" {
		t.Fatal("FriendlyErrorMessage 不应为空")
	}
	if !strings.Contains(msg, "（内容已截断）") {
		t.Errorf("截断错误应带后缀，实际 %q", msg)
	}

	plain := FriendlyErrorMessage(NewNetworkError(fmt.Errorf("tcp reset")))
	if strings.Contains(plain, "（内容已截断）") {
		t.Errorf("非截断错误不应带后缀，实际 %q", plain)
	}
}

// parseErrorResponse 安全拦截识别

func TestParseErrorResponse_SafetyDetection(t *testing.T) {
	cases := []struct {
		name       string
		payload    string
		wantSafety bool
		wantStatus string
	}{
		{
			name:       "gRPC error.message = RECITATION",
			payload:    `{"error":{"message":"RECITATION","code":400}}`,
			wantSafety: true,
			wantStatus: "RECITATION",
		},
		{
			name:       "扁平 finishReason = IMAGE_SAFETY",
			payload:    `{"finishReason":"IMAGE_SAFETY","message":"blocked"}`,
			wantSafety: true,
			wantStatus: "IMAGE_SAFETY",
		},
		{
			name:       "扁平 blockReason = BLOCKED_REASON_IMAGE_SAFETY",
			payload:    `{"blockReason":"BLOCKED_REASON_IMAGE_SAFETY","message":"blocked"}`,
			wantSafety: true,
			wantStatus: "BLOCKED_REASON_IMAGE_SAFETY",
		},
		{
			name:       "扁平 blockReason = OTHER",
			payload:    `{"blockReason":"OTHER","message":"blocked"}`,
			wantSafety: true,
			wantStatus: "OTHER",
		},
		{
			name:       "blockReason = BLOCKED_REASON_UNSPECIFIED 非拦截",
			payload:    `{"blockReason":"BLOCKED_REASON_UNSPECIFIED","message":"whatever","code":400}`,
			wantSafety: false,
		},
		{
			name:       "promptFeedback.blockReason = SAFETY",
			payload:    `{"promptFeedback":{"blockReason":"SAFETY","blockReasonMessage":"blocked"}}`,
			wantSafety: true,
			wantStatus: "SAFETY",
		},
		{
			name:       "error.message = PROHIBITED_CONTENT（分支 f）",
			payload:    `{"message":"PROHIBITED_CONTENT"}`,
			wantSafety: true,
			wantStatus: "PROHIBITED_CONTENT",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := parseErrorResponse(c.payload)
			if c.wantSafety {
				if e == nil {
					t.Fatalf("payload %s 应解析出错误，实际 nil", c.payload)
				}
				if e.Kind != "safety" {
					t.Errorf("Kind=%q, want safety", e.Kind)
				}
				if e.Status != c.wantStatus {
					t.Errorf("Status=%q, want %q", e.Status, c.wantStatus)
				}
			} else if e != nil && e.Kind == "safety" {
				t.Errorf("payload %s 不应判为 safety，实际 Kind=%q Status=%q", c.payload, e.Kind, e.Status)
			}
		})
	}
}

// TestParseErrorResponse_DetailsExtraction 验证 Details 结构化透传提取：google.rpc.Status
// 规范为 Any 数组（单元素为原始对象），同时兼容裸 map 形态。
func TestParseErrorResponse_DetailsExtraction(t *testing.T) {
	cases := []struct {
		name       string
		payload    string
		wantDetail string
	}{
		{
			name:       "details 数组形态（google.rpc.Status 规范）",
			payload:    `{"error":{"code":400,"message":"blocked","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RECITATION","domain":"model"}]}}`,
			wantDetail: "RECITATION",
		},
		{
			name:       "details 裸 map 形态",
			payload:    `{"error":{"code":400,"message":"blocked","status":"INVALID_ARGUMENT","details":{"reason":"API_KEY_INVALID"}}}`,
			wantDetail: "API_KEY_INVALID",
		},
		{
			name:       "details 空数组不提取",
			payload:    `{"error":{"code":400,"message":"blocked","status":"INVALID_ARGUMENT","details":[]}}`,
			wantDetail: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := parseErrorResponse(c.payload)
			if e == nil {
				t.Fatalf("payload %s 应解析出错误", c.payload)
			}
			if c.wantDetail == "" {
				if len(e.Details) != 0 {
					t.Errorf("不应提取 details，实际 %v", e.Details)
				}
				return
			}
			if len(e.Details) == 0 {
				t.Fatalf("应提取 details 数组单元素，实际为空")
			}
			if got, _ := e.Details["reason"].(string); got != c.wantDetail {
				t.Errorf("details.reason=%q, want %q", got, c.wantDetail)
			}
		})
	}
}

func TestParseErrorResponse_PreservesFullDetailsList(t *testing.T) {
	payload := `{"error":{"code":400,"message":"bad request","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID"},{"@type":"type.googleapis.com/google.rpc.Help","links":[{"url":"https://example.com"}]}]}}`
	ve := parseErrorResponse(payload)
	if ve == nil {
		t.Fatal("expected *VertexError")
	}
	if len(ve.DetailsList) != 2 {
		t.Fatalf("DetailsList len=%d, want 2: %#v", len(ve.DetailsList), ve.DetailsList)
	}
	if got, _ := ve.Details["reason"].(string); got != "API_KEY_INVALID" {
		t.Errorf("Details first item mismatch: %#v", ve.Details)
	}
	second, ok := ve.DetailsList[1].(map[string]any)
	if !ok || second["@type"] != "type.googleapis.com/google.rpc.Help" {
		t.Errorf("DetailsList[1] mismatch: %#v", ve.DetailsList[1])
	}
}

func TestRaiseForStatus_GRPCNotFoundAndPayloadTooLarge(t *testing.T) {
	nf := raiseForStatus(5, "", "not found", nil, "")
	if nf.Code != 404 || nf.Status != StatusNotFound || nf.Kind != "notfound" {
		t.Fatalf("gRPC code 5 should map to 404 notfound, got %#v", nf)
	}
	unavail := raiseForStatus(14, "", "unavailable", nil, "")
	if unavail.Code != 503 || unavail.Status != StatusUnavailable || unavail.Kind != "unavailable" {
		t.Fatalf("gRPC code 14 should map to 503 unavailable, got %#v", unavail)
	}
	ptl := NewPayloadTooLargeError("too large", errors.New("limit"))
	if ptl.Code != 413 || ptl.Status != StatusInvalidArgument || ptl.Kind != "payload_too_large" || ptl.Unwrap() == nil {
		t.Fatalf("NewPayloadTooLargeError mismatch: %#v", ptl)
	}
	ptlParsed := raiseForStatus(413, StatusInvalidArgument, "payload too large", nil, "")
	if ptlParsed.Code != 413 || ptlParsed.Kind != "payload_too_large" {
		t.Fatalf("raiseForStatus(413) mismatch: %#v", ptlParsed)
	}
}

func TestPublicRaceError_PropagatesRetryAfterAndDetailsList(t *testing.T) {
	body := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota","details":[{"reason":"RATE_LIMIT_EXCEEDED"},{"reason":"EXTRA"}]}}`)
	ve := publicRaceError(&express.UpstreamError{Status: 429, Body: body, RetryAfter: 25})
	if ve.Code != 429 || ve.RetryAfter != 25 || len(ve.DetailsList) != 2 {
		t.Fatalf("publicRaceError mismatch: code=%d retryAfter=%d detailsList=%d", ve.Code, ve.RetryAfter, len(ve.DetailsList))
	}
}

func TestNormalizeError_ErrNoNodesAndRetryContextError(t *testing.T) {
	noNodes := NormalizeError(express.ErrNoNodes)
	if noNodes.Code != 503 || noNodes.Kind != "unavailable" || noNodes.Message != "当前无可用出口线路" || !errors.Is(noNodes, express.ErrNoNodes) {
		t.Fatalf("NormalizeError(ErrNoNodes) mismatch: %#v", noNodes)
	}

	retryVE := (&VertexError{
		Code:               504,
		Status:             "DEADLINE_EXCEEDED",
		Kind:               "timeout",
		Message:            context.DeadlineExceeded.Error(),
		RetryCount:         3,
		LastUpstreamStatus: 429,
		LastUpstreamError:  "RESOURCE_EXHAUSTED: quota",
	}).WithCause(context.DeadlineExceeded)
	got := NormalizeError(retryVE)
	if got != retryVE || got.RetryCount != 3 || got.LastUpstreamStatus != 429 || got.LastUpstreamError != "RESOURCE_EXHAUSTED: quota" || !errors.Is(got, context.DeadlineExceeded) {
		t.Fatalf("NormalizeError swallowed retry context VertexError: %#v", got)
	}
}

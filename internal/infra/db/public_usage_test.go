package db

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPublicAllowedHistoryFields_GracefulTimeoutAndLocalIntercept(t *testing.T) {
	store, err := NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	defer store.db.Close()

	now := time.Now().Unix()
	records := []UsageRecord{
		{
			TS: now - 1, ReqID: "r-intercept", Model: "gemini-3-flash-preview",
			Success: false, StatusCode: 403, LocalIntercept: true,
			FinishReason: "", ErrorReason: "HTTP 403 | 请求触发拦截规则 | 请修改输入后重试",
		},
		{
			TS: now - 2, ReqID: "r-timeout-reason", Model: "gemini-3-flash-preview",
			Success: true, StatusCode: 200,
			FinishReason: "TIMEOUT_STOP", ErrorReason: "已达到服务端设定的最大处理时长（60 秒）",
		},
		{
			TS: now - 3, ReqID: "r-timeout-audit", Model: "gemini-3-flash-preview",
			Success: true, StatusCode: 200,
			FinishReason: "STOP", ToolTransportAudit: `{"graceful_timeout":true,"graceful_timeout_seconds":60}`,
		},
		{
			TS: now - 4, ReqID: "r-timeout-failed-not-graceful", Model: "gemini-3-flash-preview",
			Success: false, StatusCode: 504,
			FinishReason: "TIMEOUT_STOP", ToolTransportAudit: `{"graceful_timeout":true}`,
		},
		{
			TS: now - 5, ReqID: "r-canceled-after-output", Model: "gemini-3-flash-preview",
			Success: false, StatusCode: 499,
			ToolTransportAudit: `{"canceled_after_output":true}`,
		},
		{
			TS: now - 6, ReqID: "r-canceled", Model: "gemini-3-flash-preview",
			Success: false, StatusCode: 499,
		},
		{
			TS: now - 7, ReqID: "r-ok-malformed-audit", Model: "gemini-3-flash-preview",
			Success: true, StatusCode: 200, FinishReason: "STOP",
			ToolTransportAudit: `{not-valid-json`,
		},
		{
			TS: now - 8, ReqID: "r-fail", Model: "gemini-3-flash-preview",
			Success: false, StatusCode: 502, ErrorReason: "upstream failed",
		},
	}
	for _, r := range records {
		if err := store.Insert(r); err != nil {
			t.Fatalf("Insert %s: %v", r.ReqID, err)
		}
	}

	rows, err := store.PublicRecent([]string{"request_id", "raw_status", "finish_reason", "local_intercept"})
	if err != nil {
		t.Fatalf("PublicRecent: %v", err)
	}
	byID := make(map[string]map[string]any, len(rows))
	for _, row := range rows {
		id, _ := row["request_id"].(string)
		byID[id] = row
	}

	type finishPayload struct {
		Reason              string `json:"reason"`
		Status              int    `json:"status"`
		Error               string `json:"error"`
		ReviewTruncated     bool   `json:"review_truncated"`
		CanceledAfterOutput bool   `json:"canceled_after_output"`
		GracefulTimeout     bool   `json:"graceful_timeout"`
		LocalIntercept      bool   `json:"local_intercept"`
	}

	cases := []struct {
		id              string
		wantRawStatus   string
		wantGraceful    bool
		wantIntercept   bool
		wantCanceledOut bool
	}{
		{"r-intercept", "请求非法", false, true, false},
		{"r-timeout-reason", "超时收尾", true, false, false},
		{"r-timeout-audit", "超时收尾", true, false, false},
		{"r-timeout-failed-not-graceful", "失败", false, false, false},
		{"r-canceled-after-output", "取消出字", false, false, true},
		{"r-canceled", "已取消", false, false, false},
		{"r-ok-malformed-audit", "成功", false, false, false},
		{"r-fail", "失败", false, false, false},
	}
	for _, tc := range cases {
		row, ok := byID[tc.id]
		if !ok {
			t.Fatalf("missing row %s", tc.id)
		}
		if got, _ := row["raw_status"].(string); got != tc.wantRawStatus {
			t.Errorf("%s raw_status=%q, want %q", tc.id, got, tc.wantRawStatus)
		}
		rawFR, ok := row["finish_reason"].(string)
		if !ok || rawFR == "" {
			t.Fatalf("%s finish_reason missing or non-string: %#v", tc.id, row["finish_reason"])
		}
		var fp finishPayload
		if err := json.Unmarshal([]byte(rawFR), &fp); err != nil {
			t.Fatalf("%s finish_reason unmarshal failed (%q): %v", tc.id, rawFR, err)
		}
		if fp.GracefulTimeout != tc.wantGraceful {
			t.Errorf("%s finish_reason.graceful_timeout=%v, want %v (raw=%s)", tc.id, fp.GracefulTimeout, tc.wantGraceful, rawFR)
		}
		if fp.LocalIntercept != tc.wantIntercept {
			t.Errorf("%s finish_reason.local_intercept=%v, want %v (raw=%s)", tc.id, fp.LocalIntercept, tc.wantIntercept, rawFR)
		}
		if fp.CanceledAfterOutput != tc.wantCanceledOut {
			t.Errorf("%s finish_reason.canceled_after_output=%v, want %v (raw=%s)", tc.id, fp.CanceledAfterOutput, tc.wantCanceledOut, rawFR)
		}
	}
}

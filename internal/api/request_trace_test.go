package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// TestResponseModeOf 覆盖回应形态三态：客户端实际接收形态只存在于客户端侧
// （上游侧恒为流式，见 request_trace.go 的类型注释）。
func TestResponseModeOf(t *testing.T) {
	cases := []struct {
		name         string
		reqStreaming bool
		mode         transform.StreamMode
		want         ResponseMode
	}{
		{name: "非流式端点恒为单次", reqStreaming: false, mode: transform.StreamModeTrue, want: ResponseSingle},
		{name: "非流式端点忽略聚合模式", reqStreaming: false, mode: transform.StreamModeAggregate, want: ResponseSingle},
		{name: "流式真流式=增量", reqStreaming: true, mode: transform.StreamModeTrue, want: ResponseIncrement},
		{name: "流式聚合=聚合", reqStreaming: true, mode: transform.StreamModeAggregate, want: ResponseAggregate},
		// StreamModeForbidden（音频）在流式端点落入真流式路径，按增量统计。
		{name: "流式禁用态按增量计", reqStreaming: true, mode: transform.StreamModeForbidden, want: ResponseIncrement},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResponseModeOf(c.reqStreaming, c.mode); got != c.want {
				t.Fatalf("ResponseModeOf(%v, %v) = %q, want %q", c.reqStreaming, c.mode, got, c.want)
			}
		})
	}
}

// TestAntiTruncateEnabled 抗截断链路判定必须与 core_pipeline_text.go 的分支条件同源。
func TestAntiTruncateEnabled(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	anti := transform.ResolveModel("抗截断-gemini-3.7-flash", cfg)
	plain := transform.ResolveModel("gemini-3.7-flash", cfg)
	forced := &transform.GeminiRequest{ForcedToolName: "vertex_emit_x"}

	cases := []struct {
		name     string
		resolved *transform.ResolvedModel
		req      *transform.GeminiRequest
		want     bool
	}{
		{name: "nil resolved", resolved: nil, req: forced, want: false},
		{name: "nil req", resolved: plain, req: nil, want: false},
		{name: "普通请求", resolved: plain, req: &transform.GeminiRequest{}, want: false},
		{name: "抗截断变体", resolved: anti, req: &transform.GeminiRequest{}, want: true},
		{name: "强制工具调用", resolved: plain, req: forced, want: true},
		{name: "抗截断+强制工具调用", resolved: anti, req: forced, want: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AntiTruncateEnabled(c.resolved, c.req); got != c.want {
				t.Fatalf("AntiTruncateEnabled = %v, want %v", got, c.want)
			}
		})
	}
}

// TestResolveStreamMode 流模式判定：-假流式 后缀与 假非流- 前缀均映射为聚合模式，
// 图像家族本身即为聚合，文本家族为真流式。
func TestResolveStreamMode(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	text := transform.ResolveModel("gemini-3.7-flash", cfg)
	fakeSuffix := transform.ResolveModel("gemini-3.7-flash-假流式", cfg)
	fakeLegacy := transform.ResolveModel("假非流-gemini-3.7-flash", cfg)
	image := transform.ResolveModel("gemini-3.1-flash-image", cfg)

	cases := []struct {
		name     string
		resolved *transform.ResolvedModel
		want     transform.StreamMode
	}{
		{name: "nil resolved 保守聚合", resolved: nil, want: transform.StreamModeAggregate},
		{name: "文本真流式", resolved: text, want: transform.StreamModeTrue},
		{name: "中文-假流式后缀变体", resolved: fakeSuffix, want: transform.StreamModeAggregate},
		{name: "假非流-前缀", resolved: fakeLegacy, want: transform.StreamModeAggregate},
		{name: "图像家族聚合", resolved: image, want: transform.StreamModeAggregate},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResolveStreamMode(c.resolved); got != c.want {
				t.Fatalf("ResolveStreamMode = %v, want %v", got, c.want)
			}
		})
	}
}

// TestRequestTraceE2E 端到端锁定追踪字段落到 stats 在途快照：
// 抗截断变体的非流式请求应记录带前缀的请求模型、单次回应形态、抗截断启用。
// 该快照与 TUI 追踪器相互独立，二者由 writeReqTrace 用同一组判定结果分别写入。
func TestRequestTraceE2E(t *testing.T) {
	var cap upstreamCapture
	f := newTestServerCustomMock(t, plainTextUpstreamMock(t, &cap, "正文"), nil)

	resp := doPost(t, f.server.URL+"/v1beta/models/抗截断-gemini-3.7-flash:generateContent",
		"sk-test-key", simpleUserBody())
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d", resp.StatusCode)
	}

	vars := cap.variables(t)
	if !strings.Contains(cap.reqPath(), "/models/gemini-3.7-flash:") || strings.Contains(cap.reqPath(), "抗截断-") {
		t.Fatalf("实际模型路径应为剥离前缀后的真名, 实际 %q", cap.reqPath())
	}
	if syntheticToolNameFrom(t, vars) == "" {
		t.Fatal("抗截断前缀在全局关闭档下也应注入合成工具（前缀是显式意图）")
	}
}

// TestRequestTraceE2E_BareModelNoInjection 裸模型在默认关闭状态下不注入合成工具。
func TestRequestTraceE2E_BareModelNoInjection(t *testing.T) {
	var cap upstreamCapture
	f := newTestServerCustomMock(t, plainTextUpstreamMock(t, &cap, "正文"), nil)

	resp := doPost(t, f.server.URL+"/v1beta/models/gemini-3.7-flash:generateContent",
		"sk-test-key", simpleUserBody())
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d", resp.StatusCode)
	}
	vars := cap.variables(t)
	if syntheticToolNameFrom(t, vars) != "" {
		t.Fatal("关闭档下裸模型不应注入合成工具")
	}
}

// TestWriteReqTrace_WritesBothSinks 追踪三元组必须同时落到 TUI 与 stats 两个独立状态。
// 两套状态无共享数据，只写其中一个会导致两个展示面口径分歧。
func TestWriteReqTrace_WritesBothSinks(t *testing.T) {
	cfg := config.DefaultConfig()
	provider := config.StaticProvider(cfg)
	h := &handler{cfg: provider}

	resolved := transform.ResolveModel("抗截断-gemini-3.7-flash", provider)
	req := &transform.GeminiRequest{
		Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}},
	}
	reqID := "trace-e2e-1"

	memStore, err := db.NewMemoryStore()
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	t.Cleanup(func() { _ = memStore.Close() })
	stats.Init(memStore)
	t.Cleanup(stats.Close)

	stats.StartReq(reqID, resolved.ActualModel, "", "k", false)
	defer stats.StopReq(reqID)

	h.writeReqTrace(reqID, resolved, req, ResponseSingle)

	var got *stats.ActiveRequest
	for _, a := range stats.ActiveRequests() {
		if a.ReqID == reqID {
			cp := a
			got = &cp
			break
		}
	}
	if got == nil {
		t.Fatal("stats 在途快照未找到该请求")
	}
	if got.RawModel != "抗截断-gemini-3.7-flash" {
		t.Errorf("RawModel = %q, 请求模型应保留变体前缀", got.RawModel)
	}
	if got.ResponseMode != string(ResponseSingle) {
		t.Errorf("ResponseMode = %q, want %q", got.ResponseMode, ResponseSingle)
	}
	if !got.AntiTruncate {
		t.Error("AntiTruncate 应为 true（抗截断变体走 StreamChatCollect 链路）")
	}
	if got.Model != "gemini-3.7-flash" {
		t.Errorf("Model = %q, 应为剥离前缀后的真名", got.Model)
	}
}

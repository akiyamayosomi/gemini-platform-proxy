package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestNonStreamMode_AllFourModesAndKeepalive(t *testing.T) {
	t.Run("upstream_stream uses SSE upstream with RFC 8259 leading-space keepalive on Gemini and OpenAI", func(t *testing.T) {
		origOverride := jsonKeepaliveIntervalOverride
		jsonKeepaliveIntervalOverride = 25 * time.Millisecond
		defer func() { jsonKeepaliveIntervalOverride = origOverride }()

		var upstreamPaths []string
		server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
			upstreamPaths = append(upstreamPaths, r.URL.Path+"?"+r.URL.RawQuery)
			time.Sleep(90 * time.Millisecond)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello \"}]}}]}\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"world\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":5,\"totalTokenCount\":15}}\n\n")
		})
		if err := config.WriteSettings(map[string]any{"non_stream_mode": config.NonStreamModeUpstreamStream}); err != nil {
			t.Fatal(err)
		}

		// Gemini 非流式
		reqGem := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent", "p1", "k1",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		respGem, err := http.DefaultClient.Do(reqGem)
		if err != nil {
			t.Fatal(err)
		}
		rawGem, _ := io.ReadAll(respGem.Body)
		respGem.Body.Close()
		if respGem.StatusCode != http.StatusOK {
			t.Fatalf("Gemini status=%d body=%s", respGem.StatusCode, rawGem)
		}
		if ct := respGem.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("Gemini Content-Type=%q, want application/json", ct)
		}
		if !bytes.HasPrefix(rawGem, []byte(" ")) {
			t.Fatalf("Gemini 应含 RFC 8259 前导空白保活，实得 %q", string(rawGem))
		}
		var gemParsed transform.GeminiResponse
		if err := json.Unmarshal(rawGem, &gemParsed); err != nil {
			t.Fatalf("带前导空白的 Gemini 响应必须为合法 JSON: %v (raw=%q)", err, string(rawGem))
		}
		if len(gemParsed.Candidates) == 0 || gemParsed.Candidates[0].Content.Parts[0].Text != "hello world" {
			t.Fatalf("Gemini 聚合内容异常: %+v", gemParsed.Candidates)
		}

		// OpenAI 非流式
		reqOAI := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1",
			strings.NewReader(`{"model":"gemini-4-argon","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
		respOAI, err := http.DefaultClient.Do(reqOAI)
		if err != nil {
			t.Fatal(err)
		}
		rawOAI, _ := io.ReadAll(respOAI.Body)
		respOAI.Body.Close()
		if respOAI.StatusCode != http.StatusOK {
			t.Fatalf("OpenAI status=%d body=%s", respOAI.StatusCode, rawOAI)
		}
		if !bytes.HasPrefix(rawOAI, []byte(" ")) {
			t.Fatalf("OpenAI 应含 RFC 8259 前导空白保活，实得 %q", string(rawOAI))
		}
		var oaiParsed transform.OpenAIChatResponse
		if err := json.Unmarshal(rawOAI, &oaiParsed); err != nil {
			t.Fatalf("带前导空白的 OpenAI 响应必须为合法 JSON: %v (raw=%q)", err, string(rawOAI))
		}
		if len(oaiParsed.Choices) == 0 || oaiParsed.Choices[0].Message.Content != "hello world" {
			t.Fatalf("OpenAI 聚合内容异常: %+v", oaiParsed.Choices)
		}

		for _, up := range upstreamPaths {
			if !strings.Contains(up, ":streamGenerateContent") {
				t.Fatalf("upstream_stream 上游应走流式接口，实得 %q", up)
			}
		}
	})

	t.Run("upstream_stream failure before keepalive returns original 4xx; after keepalive returns valid error JSON", func(t *testing.T) {
		origOverride := jsonKeepaliveIntervalOverride
		jsonKeepaliveIntervalOverride = 40 * time.Millisecond
		defer func() { jsonKeepaliveIntervalOverride = origOverride }()

		var delayFailure atomic.Bool
		server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
			if delayFailure.Load() {
				time.Sleep(110 * time.Millisecond)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":400,"message":"invalid argument from upstream","status":"INVALID_ARGUMENT"}}`)
		})
		if err := config.WriteSettings(map[string]any{"non_stream_mode": config.NonStreamModeUpstreamStream}); err != nil {
			t.Fatal(err)
		}

		// 1. 保活触发前快速失败 -> 返回原始 400 状态码，无前导空白
		delayFailure.Store(false)
		reqFast := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent", "p1", "k1",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		respFast, err := http.DefaultClient.Do(reqFast)
		if err != nil {
			t.Fatal(err)
		}
		rawFast, _ := io.ReadAll(respFast.Body)
		respFast.Body.Close()
		if respFast.StatusCode != http.StatusBadRequest {
			t.Fatalf("保活前失败应返回原始 400，实得 %d (%s)", respFast.StatusCode, rawFast)
		}
		if bytes.HasPrefix(rawFast, []byte(" ")) {
			t.Fatalf("保活前失败不应带前导空白: %q", string(rawFast))
		}

		// 2. 保活触发后延迟失败 -> 200 + 前导空白 + 合法协议错误 JSON（Gemini & OpenAI）
		delayFailure.Store(true)
		reqSlowGem := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent", "p1", "k1",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		respSlowGem, err := http.DefaultClient.Do(reqSlowGem)
		if err != nil {
			t.Fatal(err)
		}
		rawSlowGem, _ := io.ReadAll(respSlowGem.Body)
		respSlowGem.Body.Close()
		if respSlowGem.StatusCode != http.StatusOK || !bytes.HasPrefix(rawSlowGem, []byte(" ")) {
			t.Fatalf("保活后失败应为 200 + 前导空白，实得 status=%d raw=%q", respSlowGem.StatusCode, string(rawSlowGem))
		}
		var errObj map[string]any
		if err := json.Unmarshal(rawSlowGem, &errObj); err != nil || errObj["error"] == nil {
			t.Fatalf("保活后 Gemini 失败必须返回合法错误 JSON: err=%v raw=%q", err, string(rawSlowGem))
		}

		reqSlowOAI := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1",
			strings.NewReader(`{"model":"gemini-4-argon","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
		respSlowOAI, err := http.DefaultClient.Do(reqSlowOAI)
		if err != nil {
			t.Fatal(err)
		}
		rawSlowOAI, _ := io.ReadAll(respSlowOAI.Body)
		respSlowOAI.Body.Close()
		if respSlowOAI.StatusCode != http.StatusOK || !bytes.HasPrefix(rawSlowOAI, []byte(" ")) {
			t.Fatalf("保活后 OpenAI 失败应为 200 + 前导空白，实得 status=%d raw=%q", respSlowOAI.StatusCode, string(rawSlowOAI))
		}
		var oaiErr transform.OpenAIErrorResponse
		if err := json.Unmarshal(rawSlowOAI, &oaiErr); err != nil || oaiErr.Error.Message == "" {
			t.Fatalf("保活后 OpenAI 失败必须返回合法错误 JSON: err=%v raw=%q", err, string(rawSlowOAI))
		}
	})

	t.Run("fake_stream and stream convert non-stream text requests to SSE and skip image/audio models", func(t *testing.T) {
		server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "gemini-3.1-flash-image") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8AAAwAB/wFbVwAAAAAASUVORK5CYII="}}]},"finishReason":"STOP"}]}`)
				return
			}
			if strings.Contains(r.URL.Path, "gemini-3.1-flash-tts-preview") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"inlineData":{"mimeType":"audio/wav","data":"UklGRg=="}}]},"finishReason":"STOP"}]}`)
				return
			}
			if strings.Contains(r.URL.Path, ":streamGenerateContent") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"part1-\"}]}}]}\n\n")
				_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"part2\"}]},\"finishReason\":\"STOP\"}]}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"aggregated"}]},"finishReason":"STOP"}]}`)
		})

		// fake_stream: 单帧聚合 SSE + OpenAI [DONE]
		if err := config.WriteSettings(map[string]any{"non_stream_mode": config.NonStreamModeFakeStream}); err != nil {
			t.Fatal(err)
		}
		respFake, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1",
			strings.NewReader(`{"model":"gemini-4-argon","stream":false,"messages":[{"role":"user","content":"hi"}]}`)))
		if err != nil {
			t.Fatal(err)
		}
		bodyFake, _ := io.ReadAll(respFake.Body)
		respFake.Body.Close()
		if !strings.Contains(respFake.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("fake_stream 应返回 text/event-stream，实得 %q", respFake.Header.Get("Content-Type"))
		}
		if !strings.Contains(string(bodyFake), "aggregated") || !strings.Contains(string(bodyFake), "data: [DONE]") {
			t.Fatalf("fake_stream OpenAI 响应异常: %s", bodyFake)
		}

		// stream: 逐帧真流式 SSE + OpenAI [DONE]
		if err := config.WriteSettings(map[string]any{"non_stream_mode": config.NonStreamModeStream}); err != nil {
			t.Fatal(err)
		}
		respStream, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1",
			strings.NewReader(`{"model":"gemini-4-argon","stream":false,"messages":[{"role":"user","content":"hi"}]}`)))
		if err != nil {
			t.Fatal(err)
		}
		bodyStream, _ := io.ReadAll(respStream.Body)
		respStream.Body.Close()
		if !strings.Contains(respStream.Header.Get("Content-Type"), "text/event-stream") ||
			!strings.Contains(string(bodyStream), "part1-") ||
			!strings.Contains(string(bodyStream), "part2") ||
			!strings.Contains(string(bodyStream), "data: [DONE]") {
			t.Fatalf("stream 强转真流式响应异常: ct=%q body=%s", respStream.Header.Get("Content-Type"), bodyStream)
		}

		// 图像与音频模型自动跳过 non_stream_mode，仍返回 application/json
		for _, model := range []string{"gemini-3.1-flash-image", "gemini-3.1-flash-tts-preview"} {
			respNonText, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+model+":generateContent", "p1", "k1",
				strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
			if err != nil {
				t.Fatal(err)
			}
			respNonText.Body.Close()
			if respNonText.StatusCode != http.StatusOK || !strings.Contains(respNonText.Header.Get("Content-Type"), "application/json") {
				t.Fatalf("非文本模型 %s 不应被 non_stream_mode 强转流式: status=%d ct=%q", model, respNonText.StatusCode, respNonText.Header.Get("Content-Type"))
			}
		}
	})
}

func TestUnsupportedThinkingPolicy_URLPriorityAndOpenAI(t *testing.T) {
	var lastThinkingLevel string
	var hasThinkingConfig bool
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			GenerationConfig struct {
				ThinkingConfig *struct {
					ThinkingLevel   string `json:"thinkingLevel"`
					IncludeThoughts *bool  `json:"includeThoughts"`
				} `json:"thinkingConfig"`
			} `json:"generationConfig"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		hasThinkingConfig = payload.GenerationConfig.ThinkingConfig != nil
		if hasThinkingConfig {
			lastThinkingLevel = payload.GenerationConfig.ThinkingConfig.ThinkingLevel
		} else {
			lastThinkingLevel = ""
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})

	// 1. OpenAI: URL HIGH 优先级高于 body 中模型不支持的 reasoning_effort=xhigh（在 error 策略下依然成功）
	if err := config.WriteSettings(map[string]any{
		"unsupported_thinking_policy": config.UnsupportedThinkingError,
		"default_thinking_level":      "低",
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/HIGH/v1/chat/completions", "p1", "k1",
		strings.NewReader(`{"model":"gemini-4-argon","reasoning_effort":"xhigh","messages":[{"role":"user","content":"hi"}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || lastThinkingLevel != "HIGH" {
		t.Fatalf("URL HIGH 应优先覆盖 body xhigh: status=%d level=%q body=%s", resp.StatusCode, lastThinkingLevel, body)
	}

	// 2. URL XHIGH 不被 gemini-4-argon 支持 -> default 策略回退为默认档位 LOW
	if err := config.WriteSettings(map[string]any{
		"unsupported_thinking_policy": config.UnsupportedThinkingDefault,
		"default_thinking_level":      "低",
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/XHIGH/v1beta/models/gemini-4-argon:generateContent", "p1", "k1",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || lastThinkingLevel != "LOW" {
		t.Fatalf("URL XHIGH + default 策略应回退 LOW: status=%d level=%q", resp.StatusCode, lastThinkingLevel)
	}

	// 3. URL XHIGH 不被 gemini-4-argon 支持 -> remove 策略彻底移除 thinkingConfig（不回落默认也不回落 body）
	if err := config.WriteSettings(map[string]any{
		"unsupported_thinking_policy": config.UnsupportedThinkingRemove,
		"default_thinking_level":      "高",
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/XHIGH/v1beta/models/gemini-4-argon:generateContent", "p1", "k1",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}}`)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hasThinkingConfig {
		t.Fatalf("URL XHIGH + remove 策略应移除 thinkingConfig: status=%d hasTC=%v level=%q", resp.StatusCode, hasThinkingConfig, lastThinkingLevel)
	}
}

func TestAntiTruncateOtherToolsAndMixedTools_E2E(t *testing.T) {
	var lastReq transform.GeminiRequest
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		lastReq = transform.GeminiRequest{}
		_ = json.NewDecoder(r.Body).Decode(&lastReq)
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"plain-reply\"}]},\"finishReason\":\"STOP\"}]}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"plain-reply"}]},"finishReason":"STOP"}]}`)
	})

	bodyWithFn := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"get_weather","description":"weather"}]}]}`
	antiSearchModel := url.PathEscape("gemini-4-argon-抗截断与搜索")
	antiModel := url.PathEscape("gemini-4-argon-抗截断")

	// 1. -抗截断与搜索 + skip_inject 遇其它工具：必须依然由 preparePublicSearch 报 400 搜索冲突！
	if err := config.WriteSettings(map[string]any{
		"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsSkipInject,
		"mixed_tools_policy":               config.MixedToolsDisableStreamArgs,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":generateContent", "p1", "k1", strings.NewReader(bodyWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	bodyConflict, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(bodyConflict), "-搜索") {
		t.Fatalf("-抗截断与搜索 选 skip_inject 遇其它工具应仍报搜索冲突 400: status=%d body=%s", resp.StatusCode, bodyConflict)
	}

	// 2. -抗截断与搜索 + strip_other 遇其它工具：先移除外部函数、保留 googleSearch，正常通过 preparePublicSearch 并注入抗截断工具
	if err := config.WriteSettings(map[string]any{
		"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsStripOther,
		"mixed_tools_policy":               config.MixedToolsDisableStreamArgs,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":generateContent", "p1", "k1", strings.NewReader(bodyWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("-抗截断与搜索 + strip_other 应成功，实得 %d", resp.StatusCode)
	}
	if !transform.HasBuiltinTool(lastReq.Tools) || !transform.HasExternalTool(lastReq.Tools) {
		t.Fatalf("应同时包含 googleSearch 与抗截断合成工具: %+v", lastReq.Tools)
	}
	if names := transform.CollectToolNames(lastReq.Tools); names["get_weather"] {
		t.Fatalf("get_weather 应已被 strip_other 移除: %+v", names)
	}
	if lastReq.ToolConfig != nil && lastReq.ToolConfig.FunctionCallingConfig != nil && lastReq.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatal("disable_stream_args 下混合工具必须关闭 streamFunctionCallArguments")
	}

	// 3. -抗截断 + skip_inject 遇客户端函数声明：跳过注入抗截断合成工具、不追加提示词、保留客户端工具
	if err := config.WriteSettings(map[string]any{
		"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsSkipInject,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiModel+":generateContent", "p1", "k1", strings.NewReader(bodyWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("-抗截断 + skip_inject status=%d", resp.StatusCode)
	}
	if len(lastReq.Contents) != 1 || len(transform.CollectToolNames(lastReq.Tools)) != 1 || !transform.CollectToolNames(lastReq.Tools)["get_weather"] {
		t.Fatalf("skip_inject 不应追加抗截断提示词或合成工具: contents=%d tools=%+v", len(lastReq.Contents), lastReq.Tools)
	}

	// 4. 混合工具 4 档：-抗截断与搜索（googleSearch + 抗截断合成工具）
	plainBody := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	// 4a. error -> 400
	if err := config.WriteSettings(map[string]any{
		"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsCoexist,
		"mixed_tools_policy":               config.MixedToolsError,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":generateContent", "p1", "k1", strings.NewReader(plainBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("mixed_tools_policy=error 应返回 400，实得 %d", resp.StatusCode)
	}

	// 4b. strip_builtin -> 移除 googleSearch，仅剩抗截断合成工具并恢复 streamFunctionCallArguments=true
	if err := config.WriteSettings(map[string]any{
		"mixed_tools_policy": config.MixedToolsStripBuiltin,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(plainBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("strip_builtin status=%d", resp.StatusCode)
	}
	if transform.HasBuiltinTool(lastReq.Tools) {
		t.Fatalf("strip_builtin 应移除全部内置工具: %+v", lastReq.Tools)
	}
	if lastReq.ToolConfig == nil || lastReq.ToolConfig.FunctionCallingConfig == nil || !lastReq.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatalf("strip_builtin 仅剩抗截断合成工具时应恢复 streamFunctionCallArguments=true: %+v", lastReq.ToolConfig)
	}

	// 4c. strip_external -> 移除抗截断合成工具，不追加提示词，仅保留 googleSearch
	if err := config.WriteSettings(map[string]any{
		"mixed_tools_policy": config.MixedToolsStripExternal,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":generateContent", "p1", "k1", strings.NewReader(plainBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("strip_external status=%d", resp.StatusCode)
	}
	if transform.HasExternalTool(lastReq.Tools) || !transform.HasBuiltinTool(lastReq.Tools) {
		t.Fatalf("strip_external 应仅保留 googleSearch: %+v", lastReq.Tools)
	}
	if len(lastReq.Contents) != 1 {
		t.Fatalf("strip_external 清除抗截断后不得追加控制提示词: %+v", lastReq.Contents)
	}
}

func TestAntiTruncateOtherToolsPolicy_ErrorMode_E2E(t *testing.T) {
	var upstreamHits atomic.Int32
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})

	if err := config.WriteSettings(map[string]any{
		"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsError,
		"takeover_mode": map[string]any{
			"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsError,
			"force_anti_truncate":              true,
			"strip_external_tools":             false,
			"non_stream_mode":                  config.NonStreamModeOff,
		},
	}); err != nil {
		t.Fatal(err)
	}

	antiModel := url.PathEscape("gemini-4-argon-抗截断")
	antiSearchModel := url.PathEscape("gemini-4-argon-抗截断与搜索")
	gemWithFn := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[{"name":"get_weather","description":"w"}]}]}`
	gemWithSearch := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"googleSearch":{}}]}`
	oaiWithFn := `{"model":"gemini-4-argon-抗截断","stream":false,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`

	// 1. Gemini -抗截断 遇外部工具或 googleSearch -> 400 且不发上游调用
	for _, body := range []string{gemWithFn, gemWithSearch} {
		resp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiModel+":generateContent", "p1", "k1", strings.NewReader(body)))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "抗截断模型") {
			t.Fatalf("Gemini -抗截断 error 策略应返回 400 中文错误: status=%d body=%s", resp.StatusCode, raw)
		}
	}

	// 2. OpenAI -抗截断 遇外部工具 -> 400 且不发上游调用
	respOAI, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1", strings.NewReader(oaiWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	rawOAI, _ := io.ReadAll(respOAI.Body)
	respOAI.Body.Close()
	if respOAI.StatusCode != http.StatusBadRequest || !strings.Contains(string(rawOAI), "抗截断模型") {
		t.Fatalf("OpenAI -抗截断 error 策略应返回 400 中文错误: status=%d body=%s", respOAI.StatusCode, rawOAI)
	}

	// 3. Gemini -抗截断与搜索 遇外部函数 -> 400 且不发上游调用
	respAS, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":generateContent", "p1", "k1", strings.NewReader(gemWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	respAS.Body.Close()
	if respAS.StatusCode != http.StatusBadRequest {
		t.Fatalf("Gemini -抗截断与搜索 遇外部函数应返回 400，实得 %d", respAS.StatusCode)
	}

	// 4. 接管模式 force_anti_truncate + error 策略 遇外部函数 -> 400 且不发上游调用
	respTM, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/takeover-mode/v1beta/models/gemini-4-argon:generateContent", "p1", "k1", strings.NewReader(gemWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	respTM.Body.Close()
	if respTM.StatusCode != http.StatusBadRequest {
		t.Fatalf("接管模式 force_anti_truncate + error 遇外部函数应返回 400，实得 %d", respTM.StatusCode)
	}

	if hits := upstreamHits.Load(); hits != 0 {
		t.Fatalf("以上全部被 error 策略拦截的请求均不得发起上游调用，实得 hits=%d", hits)
	}

	// 5. Gemini -抗截断与搜索 仅含 googleSearch -> 正常放行（200）
	respOK, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+antiSearchModel+":generateContent", "p1", "k1", strings.NewReader(gemWithSearch)))
	if err != nil {
		t.Fatal(err)
	}
	respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("-抗截断与搜索 仅含 googleSearch 不应被 error 拦截，实得 %d", respOK.StatusCode)
	}

	// 6. /express/no 完全不介入（忽略接管模式 force_anti_truncate 与 anti_truncate_other_tools_policy=error）
	respNo, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/no/takeover-mode/v1beta/models/gemini-4-argon:generateContent", "p1", "k1", strings.NewReader(gemWithFn)))
	if err != nil {
		t.Fatal(err)
	}
	respNo.Body.Close()
	if respNo.StatusCode != http.StatusOK {
		t.Fatalf("/express/no 绝不应被 anti_truncate_other_tools_policy=error 拦截，实得 %d", respNo.StatusCode)
	}
}

func TestInjectStreamToolArgs_E2E(t *testing.T) {
	var lastReq transform.GeminiRequest
	var lastPath string
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		lastReq = transform.GeminiRequest{}
		_ = json.NewDecoder(r.Body).Decode(&lastReq)
		if strings.Contains(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","id":"c-oai-1","partialArgs":[{"jsonPath":"$.city","stringValue":"北","willContinue":true}],"willContinue":true}}]}}]}`+"\n\n")
			_, _ = io.WriteString(w, `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"partialArgs":[{"stringValue":"京","willContinue":false},{"jsonPath":"$.days","numberValue":2}],"willContinue":true}}]}}]}`+"\n\n")
			_, _ = io.WriteString(w, `data: {"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"args":{"city":"北京","days":2},"willContinue":false}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":6,"totalTokenCount":16}}`+"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"北京","days":2}}}]},"finishReason":"STOP"}]}`)
	})

	gemExtBody := `{"contents":[{"role":"user","parts":[{"text":"查北京天气"}]}],"tools":[{"functionDeclarations":[{"name":"get_weather","description":"w","parameters":{"type":"object"}}]}]}`
	gemMixedBody := `{"contents":[{"role":"user","parts":[{"text":"查北京天气"}]}],"tools":[{"googleSearch":{}},{"functionDeclarations":[{"name":"get_weather","description":"w","parameters":{"type":"object"}}]}]}`
	oaiExtStream := `{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"查北京天气"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`
	oaiExtNonStream := `{"model":"gemini-4-argon","stream":false,"messages":[{"role":"user","content":"查北京天气"}],"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`

	hasStreamArgs := func(r transform.GeminiRequest) bool {
		return r.ToolConfig != nil && r.ToolConfig.FunctionCallingConfig != nil && r.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments
	}

	// 1. 默认关闭：流式纯外部工具不注入 streamFunctionCallArguments
	if err := config.WriteSettings(map[string]any{
		"inject_stream_tool_args": false,
		"non_stream_mode":         config.NonStreamModeOff,
		"mixed_tools_policy":      config.MixedToolsDisableStreamArgs,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(gemExtBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hasStreamArgs(lastReq) {
		t.Fatalf("默认关闭时流式纯外部工具不应注入 streamFunctionCallArguments: status=%d tc=%+v", resp.StatusCode, lastReq.ToolConfig)
	}

	// 2. 开启常规策略 inject_stream_tool_args=true
	if err := config.WriteSettings(map[string]any{"inject_stream_tool_args": true}); err != nil {
		t.Fatal(err)
	}

	// 2a. Gemini 流式纯外部工具 -> 注入 true
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(gemExtBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !hasStreamArgs(lastReq) {
		t.Fatalf("开启开关后 Gemini 流式纯外部工具应注入 true: status=%d tc=%+v", resp.StatusCode, lastReq.ToolConfig)
	}

	// 2b. Gemini 非流式纯外部工具 -> 绝不注入 true
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:generateContent", "p1", "k1", strings.NewReader(gemExtBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasSuffix(lastPath, ":generateContent") || hasStreamArgs(lastReq) {
		t.Fatalf("非流式 :generateContent 绝不能注入 streamFunctionCallArguments=true: status=%d path=%q tc=%+v", resp.StatusCode, lastPath, lastReq.ToolConfig)
	}

	// 2c. OpenAI 流式纯外部工具 -> 注入 true 且正确将上游 partialArgs 转为 OpenAI 增量 tool_calls[].function.arguments
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1", strings.NewReader(oaiExtStream)))
	if err != nil {
		t.Fatal(err)
	}
	oaiSSE, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !hasStreamArgs(lastReq) {
		t.Fatalf("OpenAI 流式纯外部工具应注入 true: status=%d tc=%+v body=%s", resp.StatusCode, lastReq.ToolConfig, oaiSSE)
	}
	var assembledName string
	var assembledArgs strings.Builder
	deltaChunks := 0
	for _, line := range strings.Split(string(oaiSSE), "\n") {
		if !strings.HasPrefix(line, "data: ") || strings.TrimSpace(line) == "data: [DONE]" {
			continue
		}
		var chunk transform.OpenAIChatResponse
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk); err != nil {
			t.Fatalf("OpenAI SSE 帧反序列化失败: %v (%s)", err, line)
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta != nil {
			for _, tc := range chunk.Choices[0].Delta.ToolCalls {
				if tc.Function.Name != "" {
					assembledName += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					deltaChunks++
					assembledArgs.WriteString(tc.Function.Arguments)
				}
			}
		}
	}
	if assembledName != "get_weather" || deltaChunks < 2 {
		t.Fatalf("OpenAI 流式 partialArgs 增量输出异常: name=%q deltaChunks=%d args=%q sse=%s", assembledName, deltaChunks, assembledArgs.String(), oaiSSE)
	}
	var parsedArgs map[string]any
	if err := json.Unmarshal([]byte(assembledArgs.String()), &parsedArgs); err != nil || parsedArgs["city"] != "北京" || parsedArgs["days"] != float64(2) {
		t.Fatalf("OpenAI 流式 partialArgs 拼接结果不符: err=%v parsed=%+v raw=%q", err, parsedArgs, assembledArgs.String())
	}

	// 2d. OpenAI 非流式纯外部工具 -> 绝不注入 true
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1", strings.NewReader(oaiExtNonStream)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasSuffix(lastPath, ":generateContent") || hasStreamArgs(lastReq) {
		t.Fatalf("OpenAI 非流式绝不能注入 true: status=%d path=%q tc=%+v", resp.StatusCode, lastPath, lastReq.ToolConfig)
	}

	// 2e. 混合工具（googleSearch + 外部工具）与不支持流式参数模型（gemini-2.5-flash）-> 绝不注入 true
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(gemMixedBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hasStreamArgs(lastReq) {
		t.Fatalf("混合工具绝不能注入 streamFunctionCallArguments=true: status=%d tc=%+v", resp.StatusCode, lastReq.ToolConfig)
	}

	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(gemExtBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hasStreamArgs(lastReq) {
		t.Fatalf("不支持流式工具参数的模型绝不能注入 true: status=%d tc=%+v", resp.StatusCode, lastReq.ToolConfig)
	}

	// 3. 接管模式独立生效：常规关闭，接管模式开启
	if err := config.WriteSettings(map[string]any{
		"inject_stream_tool_args": false,
		"takeover_mode": map[string]any{
			"inject_stream_tool_args": true,
			"strip_external_tools":    false,
			"force_anti_truncate":     false,
			"search_grounding_mode":   config.SearchGroundingKeep,
		},
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/takeover-mode/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", "p1", "k1", strings.NewReader(gemExtBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !hasStreamArgs(lastReq) {
		t.Fatalf("接管模式独立开启 inject_stream_tool_args 时流式纯外部工具应注入 true: status=%d tc=%+v", resp.StatusCode, lastReq.ToolConfig)
	}
}

func TestExpressNo_IgnoresAllNewPoliciesAndTakeoverMode(t *testing.T) {
	rawInput := `{"contents":[{"role":"user","parts":[{"text":"raw-only"}]}],"tools":[{"googleSearch":{}},{"functionDeclarations":[{"name":"fn1"}]}],"cachedContent":"cachedContents/raw","generationConfig":{"thinkingConfig":{"thinkingLevel":"XHIGH"}}}`
	var gotRaw string
	var gotPath string
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotRaw = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})

	if err := config.WriteSettings(map[string]any{
		"non_stream_mode":                  config.NonStreamModeStream,
		"unsupported_thinking_policy":      config.UnsupportedThinkingError,
		"mixed_tools_policy":               config.MixedToolsError,
		"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsError,
		"inject_stream_tool_args":          true,
		"takeover_mode": map[string]any{
			"non_stream_mode":                  config.NonStreamModeStream,
			"strip_explicit_cache":             true,
			"strip_external_tools":             true,
			"force_anti_truncate":              true,
			"force_override_thinking":          true,
			"inject_stream_tool_args":          true,
			"anti_truncate_other_tools_policy": config.AntiTruncateOtherToolsError,
		},
	}); err != nil {
		t.Fatal(err)
	}

	req := publicTestRequest(http.MethodPost, server.URL+"/express/no/takeover-mode/v1beta/models/gemini-4-argon:generateContent", "p1", "k1", strings.NewReader(rawInput))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/express/no/takeover-mode 不应触发任何策略或拦截，实得 %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("/express/no 不应被强转流式，Content-Type=%q", resp.Header.Get("Content-Type"))
	}
	if !strings.HasSuffix(gotPath, ":generateContent") {
		t.Fatalf("/express/no 上游应保持非流式，实得 %q", gotPath)
	}
	if gotRaw != rawInput {
		t.Fatalf("/express/no 必须严格原样转发:\ngot:  %s\nwant: %s", gotRaw, rawInput)
	}
}

func TestTakeoverMode_PublicPrivateAndPersonalRoutesAndSwitches(t *testing.T) {
	t.Run("public and private /takeover-mode apply overrides, respect URL precedence, and record audit", func(t *testing.T) {
		store, err := db.NewMemoryStore()
		if err != nil {
			t.Fatal(err)
		}
		stats.Close()
		if err := stats.Init(store); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stats.Close() })

		var captured transform.GeminiRequest
		var sawPriorityHeader string
		var attemptCount atomic.Int32
		server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
			sawPriorityHeader = r.Header.Get("X-Vertex-Ai-Llm-Request-Type")
			b, _ := io.ReadAll(r.Body)
			if strings.Contains(r.URL.Path, "custom-native-nofallback") && attemptCount.Add(1) == 1 && !strings.Contains(string(b), transform.SkipThoughtSentinel) {
				// 验证 force_thought_signature_fallback：对 ThoughtSignatureFallback=false 的原生工具协议模型触发补签重试。
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"code":400,"message":"Function call is missing a thought_signature","status":"INVALID_ARGUMENT"}}`)
				return
			}
			captured = transform.GeminiRequest{}
			_ = json.Unmarshal(b, &captured)
			if strings.Contains(r.URL.Path, ":streamGenerateContent") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"done\"}]},\"finishReason\":\"STOP\"}]}\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`)
		})

		if err := config.WriteSettings(map[string]any{
			"express": map[string]any{
				"enabled":         true,
				"private_enabled": true,
				"private_path":    "mypriv",
				"location":        "global",
				"locations":       []string{"global"},
			},
			"takeover_mode": map[string]any{
				"force_max_output_tokens":          true,
				"force_return_thoughts_gemini":     true,
				"default_thinking_level":           "高",
				"force_override_thinking":          true,
				"non_stream_mode":                  config.NonStreamModeOff,
				"unsupported_thinking_policy":      config.UnsupportedThinkingDefault,
				"ignore_client_sampling_params":    true,
				"strip_explicit_cache":             true,
				"force_anti_truncate":              true,
				"search_grounding_mode":            config.SearchGroundingForceOn,
				"strip_external_tools":             true,
				"strip_structured_output":          true,
				"mixed_tools_policy":               config.MixedToolsDisableStreamArgs,
				"force_thought_signature_fallback": true,
				"force_convert_trailing_prefill":   true,
				"priority_headers_mode":            config.PriorityHeadersForceOff,
				"queue_timeout_seconds":            33,
			},
		}); err != nil {
			t.Fatal(err)
		}

		// 1. 公共 /express/yes/takeover-mode/LOW（顺序任意，且 URL LOW > force_override_thinking）
		body := `{
			"cachedContent":"cachedContents/stale",
			"contents":[
				{"role":"user","parts":[{"text":"hi"}]},
				{"role":"model","parts":[{"text":"prefill"}]}
			],
			"tools":[{"functionDeclarations":[{"name":"client_fn","description":"x"}]}],
			"generationConfig":{
				"temperature":0.1,
				"responseMimeType":"application/json",
				"responseSchema":{"type":"OBJECT"},
				"thinkingConfig":{"thinkingLevel":"MEDIUM"}
			}
		}`
		resp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/LOW/takeover-mode/v1beta/models/gemini-4-argon:generateContent", "p1", "k1", strings.NewReader(body)))
		if err != nil {
			t.Fatal(err)
		}
		respBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("public takeover-mode status=%d body=%s", resp.StatusCode, respBody)
		}
		if captured.CachedContent != "" {
			t.Fatalf("strip_explicit_cache 未生效: %q", captured.CachedContent)
		}
		if captured.GenerationConfig.ResponseSchema != nil || captured.GenerationConfig.ResponseMimeType != "" {
			t.Fatalf("strip_structured_output 未生效: %+v", captured.GenerationConfig)
		}
		if captured.GenerationConfig.ThinkingConfig == nil ||
			captured.GenerationConfig.ThinkingConfig.ThinkingLevel != "LOW" ||
			captured.GenerationConfig.ThinkingConfig.IncludeThoughts == nil ||
			!*captured.GenerationConfig.ThinkingConfig.IncludeThoughts {
			t.Fatalf("URL LOW 应压过 force_override_thinking 且保留 force_return_thoughts_gemini: %+v", captured.GenerationConfig.ThinkingConfig)
		}
		if !transform.HasBuiltinTool(captured.Tools) {
			t.Fatalf("search_grounding_mode=force_on 应注入 googleSearch: %+v", captured.Tools)
		}
		names := transform.CollectToolNames(captured.Tools)
		if names["client_fn"] {
			t.Fatalf("strip_external_tools 应移除客户端工具 client_fn: %+v", names)
		}
		if len(names) == 0 {
			t.Fatalf("force_anti_truncate 应自动注入抗截断合成工具: %+v", captured.Tools)
		}
		if sawPriorityHeader != "" {
			t.Fatalf("priority_headers_mode=force_off 不应发送优先头，实得 %q", sawPriorityHeader)
		}

		// 2. 私用入口 /<private_path>/yes/takeover-mode/... + force_thought_signature_fallback 触发缺签自动补齐重试
		// 先注册 Cleanup 再设 GPP_MODELS（LIFO：退出时先恢复环境变量，再清模型缓存），防止污染工作区与其他用例。
		t.Cleanup(config.InvalidateModelsCache)
		t.Setenv("GPP_MODELS", filepath.Join(t.TempDir(), "models.json"))
		config.InvalidateModelsCache()
		noFallback := false
		if err := config.WriteModelsWithSpecs([]string{"custom-native-nofallback"}, map[string]string{}, map[string]config.ModelSpec{
			"custom-native-nofallback": {
				Family:                   config.ModelFamilyText,
				SupportsTools:            true,
				NativeToolProtocol:       true,
				ThoughtSignatureFallback: &noFallback,
				ThinkingMechanism:        config.ThinkingMechanismLevel,
				AllowedLevels:            []string{"LOW", "MEDIUM", "HIGH"},
			},
		}); err != nil {
			t.Fatal(err)
		}
		sigBody := `{
			"contents":[
				{"role":"user","parts":[{"text":"run"}]},
				{"role":"model","parts":[{"functionCall":{"name":"fn","args":{}}}]},
				{"role":"user","parts":[{"functionResponse":{"name":"fn","response":{"ok":true}}}]}
			]
		}`
		// 2a. 常规入口（ThoughtSignatureFallback=false）：不触发补签直接 400
		attemptCount.Store(0)
		respNormalSig, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/custom-native-nofallback:generateContent", "p1", "k1", strings.NewReader(sigBody)))
		if err != nil {
			t.Fatal(err)
		}
		respNormalSig.Body.Close()
		if respNormalSig.StatusCode != http.StatusBadRequest || attemptCount.Load() != 1 {
			t.Fatalf("常规模式 ThoughtSignatureFallback=false 不应补签: status=%d attempts=%d", respNormalSig.StatusCode, attemptCount.Load())
		}

		// 2b. 私用接管模式（force_thought_signature_fallback=true）：强制自动补签重试成功
		attemptCount.Store(0)
		respPriv, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/mypriv/yes/takeover-mode/v1beta/models/custom-native-nofallback:generateContent", "p1", "k1", strings.NewReader(sigBody)))
		if err != nil {
			t.Fatal(err)
		}
		privData, _ := io.ReadAll(respPriv.Body)
		respPriv.Body.Close()
		if respPriv.StatusCode != http.StatusOK || attemptCount.Load() < 2 {
			t.Fatalf("私用接管模式 force_thought_signature_fallback 应自动补签重试成功: status=%d attempts=%d body=%s",
				respPriv.StatusCode, attemptCount.Load(), privData)
		}

		// 3. 验证历史记录审计写入 takeover_mode=true
		if err := stats.FlushNow(); err != nil {
			t.Fatal(err)
		}
		pg, err := store.History(1, 10)
		if err != nil || len(pg.Items) == 0 {
			t.Fatalf("应写入历史统计记录: err=%v items=%d", err, len(pg.Items))
		}
		var audit map[string]any
		if err := json.Unmarshal([]byte(pg.Items[0].ToolTransportAudit), &audit); err != nil || audit["takeover_mode"] != true {
			t.Fatalf("历史记录 tool_transport_audit 应包含 takeover_mode=true: %s", pg.Items[0].ToolTransportAudit)
		}
	})

	t.Run("personal gateway supports /takeover-mode prefix across all personal endpoints", func(t *testing.T) {
		var lastCaptured transform.GeminiRequest
		fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
			lastCaptured = transform.GeminiRequest{}
			_ = json.NewDecoder(r.Body).Decode(&lastCaptured)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"personal-ok"}]},"finishReason":"STOP"}]}`)
		}, func(c *config.AppConfig) {
			c.PersonalGatewayEnabled = config.BoolPtr(true)
			c.TakeoverMode = config.DefaultTakeoverModeSettings()
			c.TakeoverMode.NonStreamMode = config.NonStreamModeOff
			c.TakeoverMode.ForceOverrideThinking = true
			c.TakeoverMode.DefaultThinkingLevel = "高"
			c.TakeoverMode.StripExplicitCache = true
		})

		// 模型列表 GET
		for _, listPath := range []string{"/takeover-mode/v1/models", "/takeover-mode/v1beta/models"} {
			req, _ := http.NewRequest(http.MethodGet, fx.server.URL+listPath, nil)
			req.Header.Set("Authorization", "Bearer sk-test-key")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status=%d, want 200", listPath, resp.StatusCode)
			}
		}

		// OpenAI /takeover-mode/v1/chat/completions
		reqOAI, _ := http.NewRequest(http.MethodPost, fx.server.URL+"/takeover-mode/v1/chat/completions",
			strings.NewReader(`{"model":"gemini-4-argon","reasoning_effort":"xhigh","messages":[{"role":"user","content":"hi"}]}`))
		reqOAI.Header.Set("Authorization", "Bearer sk-test-key")
		respOAI, err := http.DefaultClient.Do(reqOAI)
		if err != nil {
			t.Fatal(err)
		}
		respOAI.Body.Close()
		if respOAI.StatusCode != http.StatusOK {
			t.Fatalf("POST /takeover-mode/v1/chat/completions status=%d", respOAI.StatusCode)
		}
		if lastCaptured.GenerationConfig == nil || lastCaptured.GenerationConfig.ThinkingConfig == nil ||
			lastCaptured.GenerationConfig.ThinkingConfig.ThinkingLevel != "HIGH" {
			t.Fatalf("个人服务接管模式 force_override_thinking 未覆盖为 HIGH: %+v", lastCaptured.GenerationConfig)
		}

		// 全量 Gemini 版本前缀路径
		for _, gemPath := range []string{
			"/takeover-mode/v1beta/models/gemini-4-argon:generateContent",
			"/takeover-mode/v1beta1/models/gemini-4-argon:generateContent",
			"/takeover-mode/v1alpha/models/gemini-4-argon:generateContent",
			"/takeover-mode/v1/models/gemini-4-argon:generateContent",
			"/takeover-mode/v1beta1/publishers/google/models/gemini-4-argon:generateContent",
		} {
			reqG, _ := http.NewRequest(http.MethodPost, fx.server.URL+gemPath,
				strings.NewReader(`{"cachedContent":"cachedContents/old","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			reqG.Header.Set("X-Goog-Api-Key", "sk-test-key")
			respG, err := http.DefaultClient.Do(reqG)
			if err != nil {
				t.Fatal(err)
			}
			respG.Body.Close()
			if respG.StatusCode != http.StatusOK {
				t.Fatalf("POST %s status=%d, want 200", gemPath, respG.StatusCode)
			}
			if lastCaptured.CachedContent != "" {
				t.Fatalf("POST %s strip_explicit_cache 未生效", gemPath)
			}
		}
	})
}

func TestForceConvertTrailingSystem_E2E(t *testing.T) {
	var captured transform.GeminiRequest
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		captured = transform.GeminiRequest{}
		_ = json.NewDecoder(r.Body).Decode(&captured)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	})

	sysOnlyBody := `{"model":"gemini-4-argon","stream":false,"messages":[{"role":"system","content":"sys-one"},{"role":"system","content":"sys-two"}]}`

	// 1. 默认关闭：返回 400
	resp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1", strings.NewReader(sysOnlyBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("默认关闭时全 system 消息应返回 400，实得 %d", resp.StatusCode)
	}

	// 2. 常规策略开启：/express/yes 返回 200，首条留 systemInstruction，末条转 user
	if err := config.WriteSettings(map[string]any{
		"force_convert_trailing_system": true,
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1", strings.NewReader(sysOnlyBody)))
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("常规开启 force_convert_trailing_system 应返回 200，实得 %d body=%s", resp.StatusCode, bodyBytes)
	}
	if captured.SystemInstruction == nil || len(captured.SystemInstruction.Parts) != 1 || captured.SystemInstruction.Parts[0].Text != "sys-one" {
		t.Fatalf("首条 system 应留在 systemInstruction: %+v", captured.SystemInstruction)
	}
	if len(captured.Contents) != 1 || captured.Contents[0].Role != "user" || captured.Contents[0].Parts[0].Text != "sys-two" {
		t.Fatalf("末条 system 应转为 user 消息: %+v", captured.Contents)
	}

	// 3. 常规关闭、接管模式独立开启：/express/yes 400，/express/yes/takeover-mode 200，/express/no/takeover-mode 400
	if err := config.WriteSettings(map[string]any{
		"force_convert_trailing_system": false,
		"takeover_mode": map[string]any{
			"non_stream_mode":               config.NonStreamModeOff,
			"force_convert_trailing_system": true,
		},
	}); err != nil {
		t.Fatal(err)
	}
	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "p1", "k1", strings.NewReader(sysOnlyBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("常规关闭时 /express/yes 应返回 400，实得 %d", resp.StatusCode)
	}

	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/yes/takeover-mode/v1/chat/completions", "p1", "k1", strings.NewReader(sysOnlyBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("接管模式开启时 /express/yes/takeover-mode 应返回 200，实得 %d", resp.StatusCode)
	}

	resp, err = http.DefaultClient.Do(publicTestRequest(http.MethodPost, server.URL+"/express/no/takeover-mode/v1/chat/completions", "p1", "k1", strings.NewReader(sysOnlyBody)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("/express/no/takeover-mode 绝不应介入，应返回 400，实得 %d", resp.StatusCode)
	}
}

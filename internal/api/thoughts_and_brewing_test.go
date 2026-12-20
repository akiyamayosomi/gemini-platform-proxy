package api

import (
	"bufio"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func fetchActiveRawStatus(t *testing.T, _ string, wantUser string) (rawStatus string, thoughtKeepalive bool) {
	t.Helper()
	active := stats.ActiveRequests()
	for _, item := range active {
		if item.UseID == wantUser {
			return publicPVPStatus(item), item.ThoughtKeepalive
		}
	}
	t.Fatalf("expected active request for %q in stats.ActiveRequests(), got %+v", wantUser, active)
	return "", false
}

func TestThoughtsDeliveryAndBrewingVsStreamingStatusTransitions(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "thoughts_status.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	stats.Init(db.NewUsageStore(database))
	defer stats.Close()

	var stateMu sync.Mutex
	var releaseCh chan struct{}
	var thoughtCh chan struct{}
	var failFirstWith429 atomic.Bool

	resetGates := func() (release func(), waitThought <-chan struct{}) {
		rCh := make(chan struct{})
		tCh := make(chan struct{}, 1)
		stateMu.Lock()
		releaseCh = rCh
		thoughtCh = tCh
		stateMu.Unlock()
		var once sync.Once
		return func() { once.Do(func() { close(rCh) }) }, tCh
	}

	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		if failFirstWith429.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":429,"message":"Resource exhausted"}}`)
			return
		}
		if !strings.Contains(string(rawBody), `"includeThoughts":true`) {
			t.Errorf("upstream request must carry includeThoughts:true, got: %s", rawBody)
		}
		stateMu.Lock()
		rCh := releaseCh
		tCh := thoughtCh
		stateMu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		time.Sleep(2 * time.Millisecond)
		// 第 1 帧：纯思考文本帧
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"正在推演剧情细节…\"}]}}]}\n\n")
		flusher.Flush()
		if tCh != nil {
			select {
			case tCh <- struct{}{}:
			default:
			}
		}
		if rCh != nil {
			select {
			case <-rCh:
			case <-r.Context().Done():
				return
			}
		}
		// 第 2 帧：正文 + STOP
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"最终正文回复。\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":12,\"thoughtsTokenCount\":6,\"totalTokenCount\":28}}\n\n")
		flusher.Flush()
	})
	if err := config.WriteSettings(map[string]any{
		"public_active_fields": []string{"username", "raw_status", "thought_keepalive"},
	}); err != nil {
		t.Fatal(err)
	}

	// 场景 1：客户端以 Gemini snake_case + thinking_budget:-1（自动预算）对 Level 模型请求返回思维链
	t.Run("gemini_snake_case_include_thoughts_with_auto_budget_streams_immediately", func(t *testing.T) {
		release, _ := resetGates()
		defer release()

		req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "st-user", "gkey",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generation_config":{"thinking_config":{"include_thoughts":true,"thinking_budget":-1}}}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		reader := bufio.NewReader(resp.Body)
		firstLine, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read first thought SSE line: %v", err)
		}
		if !strings.Contains(firstLine, "正在推演剧情细节…") || !strings.Contains(firstLine, `"thought":true`) {
			t.Fatalf("expected immediate thought frame delivered to client, got: %s", firstLine)
		}

		st, keepalive := fetchActiveRawStatus(t, server.URL, "st-user")
		if st != "输出中 (ﾉ>ω<)ﾉ" || keepalive {
			t.Fatalf("when client requested thoughts, status must be 输出中 (got %q, keepalive=%v)", st, keepalive)
		}
		release()
		rest, _ := io.ReadAll(reader)
		if !strings.Contains(string(rest), "最终正文回复。") {
			t.Fatalf("missing final answer: %s", rest)
		}
	})

	// 场景 2：OpenAI 协议携带 include_reasoning:true 请求返回思维链
	t.Run("openai_include_reasoning_streams_reasoning_content_immediately", func(t *testing.T) {
		release, _ := resetGates()
		defer release()

		req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "oai-user", "gkey",
			strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"include_reasoning":true,"messages":[{"role":"user","content":"hi"}]}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		reader := bufio.NewReader(resp.Body)
		firstLine, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read first OpenAI reasoning SSE line: %v", err)
		}
		if !strings.Contains(firstLine, `"reasoning_content":"正在推演剧情细节…"`) {
			t.Fatalf("expected immediate reasoning_content delta, got: %s", firstLine)
		}

		st, keepalive := fetchActiveRawStatus(t, server.URL, "oai-user")
		if st != "输出中 (ﾉ>ω<)ﾉ" || keepalive {
			t.Fatalf("OpenAI with include_reasoning=true must show 输出中 (got %q, keepalive=%v)", st, keepalive)
		}
		release()
		_, _ = io.ReadAll(reader)
	})

	// 场景 3：客户端未请求返回思维链（且先经历一次 429 重试后胜出）
	t.Run("unrequested_thoughts_stripped_shows_brewing_even_after_429_retry", func(t *testing.T) {
		release, waitThought := resetGates()
		defer release()
		failFirstWith429.Store(true)

		errCh := make(chan error, 1)
		bodyCh := make(chan string, 1)
		go func() {
			req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "brew-user", "gkey",
				strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			errCh <- err
			bodyCh <- string(raw)
		}()

		<-waitThought
		var st string
		var keepalive bool
		for range 40 {
			st, keepalive = fetchActiveRawStatus(t, server.URL, "brew-user")
			if st == "酝酿中 (･ω･?)" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if st != "酝酿中 (･ω･?)" || !keepalive {
			t.Fatalf("expected 酝酿中 with keepalive=true after 429 retry + stripped thought, got status=%q keepalive=%v", st, keepalive)
		}
		release()
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
		got := <-bodyCh
		if strings.Contains(got, "正在推演剧情细节…") || !strings.Contains(got, "最终正文回复。") {
			t.Fatalf("stripped stream unexpected body: %s", got)
		}
	})

	// 场景 4：开启后台 force_return_thoughts:true（仅对 OpenAI 格式生效，不影响 Gemini 原生格式）
	t.Run("force_return_thoughts_setting_overrides_and_returns_thoughts_to_client", func(t *testing.T) {
		if err := config.WriteSettings(map[string]any{"force_return_thoughts": true}); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = config.WriteSettings(map[string]any{"force_return_thoughts": false}) }()

		// 4a. Gemini 原生格式未开启返回思维链时不受该开关影响，依然走保活剥离（酝酿中）
		releaseGem, waitGemThought := resetGates()
		errCh := make(chan error, 1)
		bodyCh := make(chan string, 1)
		go func() {
			gReq := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "gem-unforced", "gkey",
				strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			gResp, gErr := http.DefaultClient.Do(gReq)
			if gErr != nil {
				errCh <- gErr
				return
			}
			defer gResp.Body.Close()
			raw, rErr := io.ReadAll(gResp.Body)
			errCh <- rErr
			bodyCh <- string(raw)
		}()
		<-waitGemThought
		var gemSt string
		var gemKeepalive bool
		for range 40 {
			gemSt, gemKeepalive = fetchActiveRawStatus(t, server.URL, "gem-unforced")
			if gemSt == "酝酿中 (･ω･?)" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if gemSt != "酝酿中 (･ω･?)" || !gemKeepalive {
			releaseGem()
			t.Fatalf("Gemini request must NOT be forced by force_return_thoughts: status=%q keepalive=%v", gemSt, gemKeepalive)
		}
		releaseGem()
		if gErr := <-errCh; gErr != nil {
			t.Fatal(gErr)
		}
		if gotGem := <-bodyCh; strings.Contains(gotGem, "正在推演剧情细节…") || !strings.Contains(gotGem, "最终正文回复。") {
			t.Fatalf("Gemini stream should strip keepalive thought: %s", gotGem)
		}

		// 4b. OpenAI 兼容格式即使显式传了 include_reasoning:false 或未传，也会被强制请求并返回 reasoning_content
		release, _ := resetGates()
		defer release()

		req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1/chat/completions", "forced-user", "gkey",
			strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"include_reasoning":false,"messages":[{"role":"user","content":"hi"}]}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()

		reader := bufio.NewReader(resp.Body)
		firstLine, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read first forced thought SSE line: %v", err)
		}
		if !strings.Contains(firstLine, `"reasoning_content":"正在推演剧情细节…"`) {
			t.Fatalf("force_return_thoughts=true must stream reasoning_content to OpenAI client, got: %s", firstLine)
		}
		st, keepalive := fetchActiveRawStatus(t, server.URL, "forced-user")
		if st != "输出中 (ﾉ>ω<)ﾉ" || keepalive {
			t.Fatalf("force_return_thoughts=true must show 输出中 & keepalive=false, got status=%q keepalive=%v", st, keepalive)
		}
		release()
		_, _ = io.ReadAll(reader)
	})

	// 场景 5：strip_trailing_thoughts 开关控制是否剥离正文开始后的迟到尾随思考文本（开启时剥离且保留 thoughtSignature，关闭时原样保留）
	t.Run("strip_trailing_thoughts_toggle_controls_late_thought_stripping", func(t *testing.T) {
		lateSrv := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"前置正常思考。\"}]}}]}\n\n")
			flusher.Flush()
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"第一段正文内容。\"}]}}]}\n\n")
			flusher.Flush()
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"thought\":true,\"text\":\"续传或尾随的迟到思考绝不能出现在尾部！\",\"thoughtSignature\":\"sig-tail-kept\"},{\"text\":\"第二段正文结尾。\"}]},\"finishReason\":\"STOP\"}]}\n\n")
			flusher.Flush()
		})

		// 5a. 默认关闭时，尾随思考原样保留
		reqOff := publicTestRequest(http.MethodPost, lateSrv.URL+"/express/yes/v1/chat/completions", "late-oai-off", "gkey",
			strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"include_reasoning":true,"messages":[{"role":"user","content":"hi"}]}`))
		respOff, err := http.DefaultClient.Do(reqOff)
		if err != nil {
			t.Fatal(err)
		}
		rawOff, _ := io.ReadAll(respOff.Body)
		respOff.Body.Close()
		if !strings.Contains(string(rawOff), "迟到思考绝不能出现在尾部") {
			t.Fatalf("when strip_trailing_thoughts=false, late thought should be preserved:\n%s", rawOff)
		}

		// 5b. 开启 strip_trailing_thoughts=true 后，剥离尾随思考文本并完整保留 thoughtSignature
		if err := config.WriteSettings(map[string]any{"strip_trailing_thoughts": true}); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = config.WriteSettings(map[string]any{"strip_trailing_thoughts": false}) }()

		req := publicTestRequest(http.MethodPost, lateSrv.URL+"/express/yes/v1/chat/completions", "late-oai", "gkey",
			strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"include_reasoning":true,"messages":[{"role":"user","content":"hi"}]}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		bodyStr := string(raw)
		if !strings.Contains(bodyStr, "前置正常思考。") || !strings.Contains(bodyStr, "第一段正文内容。") || !strings.Contains(bodyStr, "第二段正文结尾。") {
			t.Fatalf("missing expected prefix thought or body segments:\n%s", bodyStr)
		}
		if strings.Contains(bodyStr, "迟到思考绝不能出现在尾部") {
			t.Fatalf("late trailing thought leaked after body started:\n%s", bodyStr)
		}
		if !strings.Contains(bodyStr, `"thought_signature":"sig-tail-kept"`) {
			t.Fatalf("thoughtSignature on late thought part must still be preserved:\n%s", bodyStr)
		}
	})

	// 场景 6：长解码续传（segment=1）连续遭遇 >3 次 429 重试期间，保持下游 SSE 心跳不断连，前3次复用原节点、后续轮换节点并最终成功
	t.Run("continuation_retries_past_3_attempts_rotating_nodes_and_keeping_sse_heartbeat", func(t *testing.T) {
		var calls atomic.Int32
		contSrv := publicAPIWithNodes(t, 3, func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			if n == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"第一段长文，\"}]}}]}\n\n")
				_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"finishReason\":\"CONTINUATION\",\"continuationToken\":\"cont-hb-tok\"}]}\n\n")
				w.(http.Flusher).Flush()
				return
			}
			if n <= 5 {
				// 连续 4 次续传 429（超过旧版 3 次上限，且跨越 stream_heartbeat_seconds=1s）
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"code":429,"message":"Resource exhausted"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"第五次重试续传成功。\"}]},\"finishReason\":\"STOP\"}]}\n\n")
			w.(http.Flusher).Flush()
		})
		if err := config.WriteSettings(map[string]any{"stream_heartbeat_seconds": 1}); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = config.WriteSettings(map[string]any{"stream_heartbeat_seconds": 0}) }()

		req := publicTestRequest(http.MethodPost, contSrv.URL+"/express/yes/v1/chat/completions", "cont-hb-user", "gkey",
			strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"messages":[{"role":"user","content":"write long"}]}`))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		got := string(raw)
		if !strings.Contains(got, "第一段长文，") || !strings.Contains(got, "第五次重试续传成功。") {
			t.Fatalf("continuation did not complete across 4x 429 retries:\n%s", got)
		}
		if !strings.Contains(got, ": keep-alive") && !strings.Contains(got, ": ping") {
			t.Fatalf("expected SSE heartbeat comment frame during continuation retry waits:\n%s", got)
		}
	})
}

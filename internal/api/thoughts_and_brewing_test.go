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

	// 场景 4：开启后台 force_return_thoughts:true（强制要求并返回思维链）
	t.Run("force_return_thoughts_setting_overrides_and_returns_thoughts_to_client", func(t *testing.T) {
		if err := config.WriteSettings(map[string]any{"force_return_thoughts": true}); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = config.WriteSettings(map[string]any{"force_return_thoughts": false}) }()

		release, _ := resetGates()
		defer release()

		req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/gemini-4-carbon:streamGenerateContent?alt=sse", "forced-user", "gkey",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"includeThoughts":false}}}`))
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
		if !strings.Contains(firstLine, "正在推演剧情细节…") {
			t.Fatalf("force_return_thoughts=true must stream thoughts to client, got: %s", firstLine)
		}
		st, keepalive := fetchActiveRawStatus(t, server.URL, "forced-user")
		if st != "输出中 (ﾉ>ω<)ﾉ" || keepalive {
			t.Fatalf("force_return_thoughts=true must show 输出中 & keepalive=false, got status=%q keepalive=%v", st, keepalive)
		}
		release()
		_, _ = io.ReadAll(reader)
	})
}

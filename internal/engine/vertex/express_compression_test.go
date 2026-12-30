package vertex

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func gunzipVertexTestBody(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}

func newRealExpressVertexClient(t *testing.T, handler http.HandlerFunc, headerMode string) *VertexAIClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	cfg := config.DefaultConfig()
	cfg.Express.Enabled = true
	cfg.Express.UpstreamHeaderMode = headerMode
	cfg.Express.RetryIntervalSeconds = 1
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "acc-1", ProjectID: "test-project", APIKey: "test-google-key"}}

	svc := express.New(express.Options{
		Direct:   true,
		Endpoint: srv.URL + "/v1/publishers/google/models/",
		Settings: func() config.ExpressSettings { return cfg.Express },
	})
	t.Cleanup(svc.Close)

	c := &VertexAIClient{cfg: config.StaticProvider(cfg)}
	c.expressRaceSleep = func(context.Context, time.Duration) error { return nil }
	c.SetExpressRaceOpeners(svc, nil)
	return c
}

func TestVertexExpressLargeBodyGzip429ReplayAndContinuation(t *testing.T) {
	const checkpointToken = "cont_secret_checkpoint_token_12345"
	var calls atomic.Int32
	var mu sync.Mutex
	var wireBodies [][]byte

	c := newRealExpressVertexClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if got := r.Header.Get("Accept-Encoding"); got != "gzip, deflate" {
			t.Errorf("call %d: Accept-Encoding=%q want gzip, deflate", n, got)
		}
		if got := r.Header.Get("Content-Encoding"); got != "gzip" {
			t.Errorf("call %d: Content-Encoding=%q want gzip", n, got)
		}
		rawWire, _ := io.ReadAll(r.Body)
		if r.ContentLength != int64(len(rawWire)) {
			t.Errorf("call %d: Content-Length=%d wire=%d", n, r.ContentLength, len(rawWire))
		}
		decoded := gunzipVertexTestBody(t, rawWire)
		var payload map[string]any
		if err := json.Unmarshal(decoded, &payload); err != nil {
			t.Errorf("call %d: decoded JSON invalid: %v", n, err)
		}
		mu.Lock()
		wireBodies = append(wireBodies, rawWire)
		mu.Unlock()

		switch n {
		case 1, 2:
			// 前 2 次返回 429，触发 vertex 外层重试，复用同一个 *spool.Buffer 的 gzip 缓存。
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":429,"message":"quota exhausted"}}`)
		case 3:
			if _, hasTok := payload["continuationToken"]; hasTok {
				t.Errorf("call 3 should not carry continuationToken yet")
			}
			// 第 3 次返回带 continuationToken 的 gzip 压缩 SSE 响应，触发续传解码并重压缩。
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = io.WriteString(zw, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"part-1 "}]},"finishReason":"CONTINUATION","continuationToken":"`+checkpointToken+`"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13}}`+"\n\n")
			_ = zw.Close()
		case 4:
			if gotTok, _ := payload["continuationToken"].(string); gotTok != checkpointToken {
				t.Errorf("call 4 continuationToken = %q, want %q", gotTok, checkpointToken)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = io.WriteString(zw, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"part-2"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14}}`+"\n\n")
			_ = zw.Close()
		default:
			t.Errorf("unexpected call %d", n)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}, config.ExpressHeadersForward)

	req := &transform.GeminiRequest{
		Contents: []transform.Content{{
			Role:  "user",
			Parts: []transform.Part{{Text: "large prompt: " + strings.Repeat("vertex-continuation-context-", 200)}},
		}},
	}
	strategy := transform.SharedModelFamilyRouter().For("gemini-4-carbon")
	ch := c.expressRaceStream(context.Background(), "gemini-4-carbon", req, strategy)

	var combined strings.Builder
	for chunk := range ch {
		if chunk.Err != nil {
			t.Fatalf("unexpected stream err: %v", chunk.Err)
		}
		if chunk.Data != nil {
			for _, cand := range chunk.Data.Candidates {
				if cand != nil && cand.Content != nil {
					for _, p := range cand.Content.Parts {
						combined.WriteString(p.Text)
					}
				}
			}
		}
	}
	if combined.String() != "part-1 part-2" {
		t.Fatalf("combined text = %q, want %q", combined.String(), "part-1 part-2")
	}
	if calls.Load() != 4 {
		t.Fatalf("calls = %d, want 4", calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	// 第 1、2、3 次共享同一个初始请求体，线缆上的 gzip 字节流逐字节一致。
	if !bytes.Equal(wireBodies[0], wireBodies[1]) || !bytes.Equal(wireBodies[0], wireBodies[2]) {
		t.Fatal("initial 429 retries did not replay identical gzip payload")
	}
	// 第 4 次是注入 continuationToken 后的全新请求体，重新压缩后与前三次不同。
	if bytes.Equal(wireBodies[0], wireBodies[3]) {
		t.Fatal("continuation request body was not recompressed with continuationToken")
	}
}

func TestVertexExpressLargeBodySignatureFallbackRecompresses(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var wireBodies [][]byte

	c := newRealExpressVertexClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if got := r.Header.Get("Content-Encoding"); got != "gzip" {
			t.Errorf("call %d: Content-Encoding=%q want gzip", n, got)
		}
		rawWire, _ := io.ReadAll(r.Body)
		if r.ContentLength != int64(len(rawWire)) {
			t.Errorf("call %d: Content-Length=%d wire=%d", n, r.ContentLength, len(rawWire))
		}
		decoded := string(gunzipVertexTestBody(t, rawWire))
		mu.Lock()
		wireBodies = append(wireBodies, rawWire)
		mu.Unlock()

		if n == 1 {
			if strings.Contains(decoded, transform.SkipThoughtSentinel) {
				t.Error("call 1 unexpectedly already had thought signature sentinel")
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts."}}`)
			return
		}
		if !strings.Contains(decoded, transform.SkipThoughtSentinel) {
			t.Errorf("call %d missing patched thought signature sentinel after fallback", n)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		_, _ = io.WriteString(zw, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"fallback-ok"}]},"finishReason":"STOP"}],"usageMetadata":{"totalTokenCount":5}}`+"\n\n")
		_ = zw.Close()
	}, config.ExpressHeadersNone)

	req := &transform.GeminiRequest{
		Contents: []transform.Content{
			{
				Role:  "user",
				Parts: []transform.Part{{Text: "big history: " + strings.Repeat("signature-fallback-payload-", 200)}},
			},
			{
				Role: "model",
				Parts: []transform.Part{{
					FunctionCall: &transform.FunctionCall{
						Name: "search_docs",
						Args: map[string]any{"q": "vertex gzip"},
					},
				}},
			},
			{
				Role: "user",
				Parts: []transform.Part{{
					FunctionResponse: &transform.FunctionResponse{
						Name:     "search_docs",
						Response: map[string]any{"ok": true},
					},
				}},
			},
		},
	}
	strategy := transform.SharedModelFamilyRouter().For("gemini-4-carbon")
	ch := c.expressRaceStream(context.Background(), "gemini-4-carbon", req, strategy)

	var text strings.Builder
	for chunk := range ch {
		if chunk.Err != nil {
			t.Fatalf("unexpected stream err: %v", chunk.Err)
		}
		if chunk.Data != nil {
			for _, cand := range chunk.Data.Candidates {
				if cand != nil && cand.Content != nil {
					for _, p := range cand.Content.Parts {
						text.WriteString(p.Text)
					}
				}
			}
		}
	}
	if text.String() != "fallback-ok" {
		t.Fatalf("text = %q, want %q", text.String(), "fallback-ok")
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if bytes.Equal(wireBodies[0], wireBodies[1]) {
		t.Fatal("patched fallback body should produce a distinct recompressed gzip payload")
	}
}

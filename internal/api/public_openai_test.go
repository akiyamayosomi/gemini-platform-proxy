package api

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestPublicOpenAIReportsFirstByteBeforeStreamCompletes(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hello\"}]}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		fmt.Fprint(w, "data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n")
	})
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	clearActiveStatsForTest()
	t.Cleanup(func() { clearActiveStatsForTest(); stats.Close() })

	client := server.Client()
	client.Timeout = 5 * time.Second
	body := `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}],"stream":true}`
	response, err := client.Do(publicTestRequest(http.MethodPost, server.URL+"/express/no/v1/chat/completions", "timing-test", "fake-google-key", strings.NewReader(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: {") {
			active := stats.ActiveRequests()
			if len(active) != 1 || active[0].FinishedAt != 0 {
				t.Fatalf("expected one unfinished request, got %+v", active)
			}
			if active[0].UpstreamTTFBMs <= 0 || active[0].AttemptTTFBMs <= 0 {
				t.Fatalf("first-byte timings missing during output: total=%d attempt=%d", active[0].UpstreamTTFBMs, active[0].AttemptTTFBMs)
			}
			return
		}
	}
	t.Fatalf("no OpenAI data frame received: %v", scanner.Err())
}

func TestPublicOpenAIChatCompatibility(t *testing.T) {
	type upstreamCall struct {
		path string
		body transform.GeminiRequest
	}
	calls := make(chan upstreamCall, 8)
	srv := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		var req transform.GeminiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("upstream JSON: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Header.Get("X-Goog-Api-Key") != "fake-google-key" || r.Header.Get("Authorization") != "" || r.URL.Query().Get("key") != "" {
			t.Error("wrong upstream credentials")
		}
		select {
		case calls <- upstreamCall{r.URL.Path, req}:
		default:
			t.Error("too many upstream requests")
		}
		w.Header().Set("Content-Type", "application/json")
		part := `{"text":"hello"}`
		switch {
		case strings.Contains(r.URL.Path, "gemini-3.1-flash-image"):
			part = `{"inlineData":{"mimeType":"image/png","data":"aW1hZ2U="}}`
		case strings.HasSuffix(r.URL.Path, ":streamGenerateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: ")
		}
		fmt.Fprintf(w, `{"candidates":[{"content":{"role":"model","parts":[%s]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}`+"\n\n", part)
	})

	client := srv.Client()
	client.Timeout = 8 * time.Second
	request := func(method, path, body string) (int, string) {
		t.Helper()
		resp, err := client.Do(publicTestRequest(method, srv.URL+path, "example-project", "fake-google-key", strings.NewReader(body)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(data)
	}
	for _, tc := range []struct {
		name, path, expectedThinking string
	}{
		{"URL thinking wins", "/express/yes/cs120/future/high/v1/chat/completions", "HIGH"},
		{"no preserves body thinking", "/express/no/high/cs120/v1/chat/completions", "LOW"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := request(http.MethodPost, tc.path, `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"low"}`)
			if status != 200 || !strings.Contains(body, `"content":"hello"`) {
				t.Fatalf("status=%d body=%s", status, body)
			}
			call := <-calls
			if !strings.Contains(call.path, "/projects/example-project/") {
				t.Fatalf("wrong target: %s", call.path)
			}
			if gc := call.body.GenerationConfig; gc == nil || gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingLevel != tc.expectedThinking {
				t.Fatalf("wrong generation config: %+v", gc)
			}
		})
	}

	status, body := request(http.MethodGet, "/express/yes/high/cs120/v1/models", "")
	var models struct {
		Object string
		Data   []struct{ ID string }
		Models []any
	}
	if status != 200 || json.Unmarshal([]byte(body), &models) != nil || models.Object != "list" || len(models.Data) == 0 || models.Data[0].ID == "" || len(models.Models) == 0 {
		t.Fatalf("invalid model list: status=%d body=%s", status, body)
	}

	status, body = request(http.MethodPost, "/express/yes/high/cs120/v1/chat/completions", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}`)
	if status != 200 || !strings.Contains(body, `"object":"chat.completion.chunk"`) || !strings.Contains(body, `"content":"hello"`) || !strings.Contains(body, "data: [DONE]") || !strings.Contains(body, `"usage":`) {
		t.Fatalf("invalid OpenAI stream: status=%d body=%s", status, body)
	}
	if call := <-calls; !strings.HasSuffix(call.path, ":streamGenerateContent") {
		t.Fatalf("wrong stream target: %s", call.path)
	}

	status, body = request(http.MethodPost, "/express/no/cs120/v1/chat/completions", `{"model":"gemini-3.1-flash-image","size":"1024x1024","messages":[{"role":"user","content":[{"type":"text","text":"edit"},{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,cmVm"}}]}]}`)
	if status != 200 || !strings.Contains(body, "](data:image/png;base64,aW1hZ2U=)") {
		t.Fatalf("invalid Banana response: status=%d body=%s", status, body)
	}
	call := <-calls
	gc := call.body.GenerationConfig
	if gc == nil || gc.ImageConfig == nil || gc.ImageConfig.AspectRatio != "1:1" || gc.ImageConfig.ImageSize != "1K" || len(gc.ResponseModalities) != 1 || gc.ResponseModalities[0] != "IMAGE" {
		t.Fatalf("wrong image config: %+v", gc)
	}
	if image := call.body.Contents[0].Parts[1].InlineData; image == nil || image.MimeType != "image/jpeg" || image.Data != "cmVm" {
		t.Fatalf("wrong reference image: %+v", image)
	}

	options, err := http.NewRequest(http.MethodOptions, srv.URL+"/express/no/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	options.Header.Set("Origin", "https://client.example")
	options.Header.Set("Access-Control-Request-Method", "POST")
	options.Header.Set("Access-Control-Request-Headers", "authorization, content-type")
	preflight, err := client.Do(options)
	if err != nil {
		t.Fatal(err)
	}
	preflight.Body.Close()
	if preflight.StatusCode != 204 || !strings.Contains(preflight.Header.Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight for Bearer credentials failed: %d %v", preflight.StatusCode, preflight.Header)
	}
}

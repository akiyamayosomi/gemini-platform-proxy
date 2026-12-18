package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestPublicSearchAliasModelList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	const catalog = `{"models":["gemini-4-argon","gemini-3.1-flash-image","NanoBanana2","gemini-3.1-flash-lite-image","gemini-3.1-flash-tts-preview"],"alias_map":{"Nano Banana 2":"gemini-3.1-flash-image","Nano Banana 2 (Extra)":"gemini-3.1-flash-image"}}`
	if err := os.WriteFile(path, []byte(catalog), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_MODELS", path)
	config.InvalidateModelsCache()
	t.Cleanup(config.InvalidateModelsCache)
	server := publicAPI(t, func(http.ResponseWriter, *http.Request) {
		t.Error("model listing must not call the upstream")
	})
	for _, mode := range []string{"yes", "no"} {
		address := server.URL + "/express/" + mode + "/v1beta/models"
		resp, err := http.DefaultClient.Do(publicTestRequest("GET", address, "friend", "test-google-key", nil))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("status=%d body=%s err=%v", resp.StatusCode, body, err)
		}
		var list struct {
			Models []struct{ Name string }
		}
		if err := json.Unmarshal(body, &list); err != nil {
			t.Fatal(err)
		}
		names := make(map[string]int, len(list.Models))
		for _, model := range list.Models {
			names[strings.TrimPrefix(model.Name, "models/")]++
		}
		wantSearch := 0
		if mode == "yes" {
			wantSearch = 1
		}
		if names["NanoBanana2"] != 1 || names["gemini-3.1-flash-image"] != 0 || names["NanoBanana2(Extra)"] != 0 ||
			names["NanoBanana2-假流式"] != 0 || names["NanoBanana2-抗截断"] != 0 || names["NanoBanana2-抗截断与搜索"] != 0 ||
			names["gemini-4-argon-假流式"] != 1 ||
			names["gemini-4-argon-抗截断"] != wantSearch || names["gemini-4-argon-搜索"] != wantSearch || names["gemini-4-argon-抗截断与搜索"] != wantSearch ||
			names["NanoBanana2-搜索"] != wantSearch || names["gemini-4-argon-search"] != 0 ||
			names["gemini-3.1-flash-lite-image-搜索"] != 0 || names["gemini-3.1-flash-tts-preview-搜索"] != 0 {
			t.Fatalf("wrong aliases for %s: %v", mode, names)
		}
	}
}

func TestPublicImageSearchGrounding(t *testing.T) {
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []struct {
				GoogleSearch map[string]json.RawMessage `json:"googleSearch"`
			}
			GenerationConfig transform.GenerationConfig
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		} else if len(req.Tools) != 1 || req.Tools[0].GoogleSearch == nil {
			t.Errorf("expected one Google search tool in %s: %+v", r.URL.Path, req.Tools)
		} else {
			image21 := strings.Contains(r.URL.Path, "/gemini-nano-banana-2.1:")
			pro := strings.Contains(r.URL.Path, "/gemini-3-pro-image:")
			types := req.Tools[0].GoogleSearch["searchTypes"]
			if pro && len(types) != 0 || !pro && string(types) != `{"imageSearch":{},"webSearch":{}}` {
				t.Errorf("wrong search types in %s: %s", r.URL.Path, types)
			}
			if image21 && (req.GenerationConfig.Temperature != nil || req.GenerationConfig.TopP != nil) {
				t.Error("Nano Banana 2.1 received unsupported sampling controls")
			}
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["query"]}}]}`)
	})
	for _, model := range []string{"gemini-3.1-flash-image", "gemini-nano-banana-2.1", "gemini-3-pro-image"} {
		t.Run(model, func(t *testing.T) {
			address := server.URL + "/express/yes/v1beta/models/" + model + "-search:generateContent"
			const body = `{"contents":[{"role":"user","parts":[{"text":"draw a picture"}]}],"generationConfig":{"temperature":0.7,"topP":0.9}}`
			req := publicTestRequest("POST", address, "friend", "test-google-key", strings.NewReader(body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != 200 || !strings.Contains(string(raw), `"webSearchQueries":["query"]`) {
				t.Fatalf("status=%d body=%s err=%v", resp.StatusCode, raw, err)
			}
		})
	}
}

func TestPublicSearchAlias(t *testing.T) {
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/models/gemini-4-argon:") {
			t.Error("wrong upstream model", r.URL.Path)
		}
		var req transform.GeminiRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if len(req.Tools) != 1 || req.Tools[0].GoogleSearch == nil || req.Tools[0].GoogleMaps != nil ||
			len(req.Tools[0].FunctionDeclarations) != 0 || req.ToolConfig != nil {
			t.Errorf("unexpected upstream tools: %+v", req.Tools)
		}
		const reply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"result"}]},"groundingMetadata":{"webSearchQueries":["query"]},"finishReason":"STOP"}]}`
		if strings.HasSuffix(r.URL.Path, ":streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\n", reply)
		} else {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, reply)
		}
	})

	const contents = `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
	for _, tc := range []struct {
		name, mode, model, action, body string
		status                          int
	}{
		{"unary chinese suffix", "yes", "gemini-4-argon-搜索", "generateContent", contents, 200},
		{"unary legacy suffix", "yes", "gemini-4-argon-search", "generateContent", contents, 200},
		{"stream with existing search", "yes", "gemini-4-argon-search", "streamGenerateContent", strings.TrimSuffix(contents, "}") + `,"tools":[{"google_search":{}}]}`, 200},
		{"passthrough conflict", "no", "gemini-4-argon-搜索", "generateContent", contents, 400},
		{"unsupported audio search", "yes", "gemini-3.1-flash-tts-preview-搜索", "generateContent", contents, 400},
		{"custom function conflict", "yes", "gemini-4-argon-search", "generateContent", strings.TrimSuffix(contents, "}") + `,"tools":[{"functionDeclarations":[{"name":"external_search"}]}]}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "/express/" + tc.mode + "/v1beta/models/" + url.PathEscape(tc.model) + ":" + tc.action
			resp, err := http.DefaultClient.Do(publicTestRequest("POST", server.URL+path, "friend", "test-google-key", strings.NewReader(tc.body)))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tc.status {
				t.Fatalf("status=%d body=%s err=%v", resp.StatusCode, body, err)
			}
			if tc.status == 200 && !strings.Contains(string(body), `"webSearchQueries":["query"]`) {
				t.Fatalf("search metadata missing: %s", body)
			}
		})
	}
}

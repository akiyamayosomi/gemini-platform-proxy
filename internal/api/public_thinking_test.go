package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestPublicThinkingOverrideAndInheritance(t *testing.T) {
	for _, tc := range []struct {
		prefix, thinking, want string
		raw                    bool
	}{
		{"yes/high", `"thinkingLevel":"LOW","thinkingBudget":8192`, "HIGH", false},
		{"yes/LoW", `"thinkingLevel":"HIGH"`, "LOW", false},
		{"yes", `"includeThoughts":true`, "HIGH", false},
		{"yes", `"includeThoughts":false`, "HIGH", false},
		{"yes", `"thinkingLevel":"LOW","includeThoughts":true`, "LOW", false},
		{"yes/low", `"thinkingBudget":8192,"includeThoughts":true`, "LOW", false},
		{"yes/cs120/low/future/high", `"thinkingLevel":"LOW"`, "HIGH", false},
		{"yes/8192/off", "", "HIGH", false},
		{"yes/0", `"thinkingLevel":"LOW"`, "LOW", false},
		{"yes", `"thinkingLevel":"LOW"`, "LOW", false},
		{"yes/0", "", "HIGH", false},
		{"no/high", `"thinkingLevel":"LOW","thinkingBudget":8192`, "", true},
		{"no/medium", `"includeThoughts":true`, "", true},
		{"no/minimal", `"thinkingLevel":"LOW"`, "", true},
		{"no/0", "", "", true},
	} {
		t.Run(tc.prefix+tc.thinking, func(t *testing.T) {
			body := `{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"generationConfig":{"temperature":0.37,"futureOption":7`
			if tc.thinking != "" {
				body += `,"thinkingConfig":{` + tc.thinking + `}`
			}
			body += "}}"
			calls := 0
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				data, _ := io.ReadAll(r.Body)
				if tc.raw {
					if string(data) != body {
						t.Errorf("no mode changed raw request: %s", data)
					}
				} else {
					var parsed struct {
						GenerationConfig struct {
							ThinkingConfig struct {
								Level           string `json:"thinkingLevel"`
								Budget          *int   `json:"thinkingBudget"`
								IncludeThoughts *bool  `json:"includeThoughts"`
							} `json:"thinkingConfig"`
						} `json:"generationConfig"`
					}
					if err := json.Unmarshal(data, &parsed); err != nil {
						t.Error(err)
					}
					got := parsed.GenerationConfig.ThinkingConfig
					if got.Level != tc.want || got.Budget != nil {
						t.Errorf("wrong thinking config: %+v", got)
					}
					if strings.Contains(tc.thinking, `"includeThoughts":`) &&
						(got.IncludeThoughts == nil || *got.IncludeThoughts != strings.Contains(tc.thinking, `"includeThoughts":true`)) {
						t.Errorf("includeThoughts changed: %s", data)
					}
				}
				io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP"}]}`)
			})
			if err := config.WriteSettings(map[string]any{"default_thinking_level": "高"}); err != nil {
				t.Fatal(err)
			}
			req := publicTestRequest("POST", server.URL+"/express/"+tc.prefix+"/v1beta/models/gemini-4-argon:generateContent", "project-a", "dummy-google-key", strings.NewReader(body))
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			data, _ := io.ReadAll(response.Body)
			if response.StatusCode != 200 || calls != 1 {
				t.Fatalf("status=%d calls=%d response=%s", response.StatusCode, calls, data)
			}
			if config.Load().DefaultThinkingLevel != "高" {
				t.Fatal("request changed global thinking configuration")
			}
		})
	}
}

func TestPublicThinkingRejectsUnsupportedValuesBeforeUpstream(t *testing.T) {
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) { calls++; t.Error("invalid request reached Google") })
	for _, suffix := range []string{
		"yes/minimal/v1beta/models/gemini-4-argon:generateContent",
		"yes/minimal/v1beta/models/gemini-3.8-flash:generateContent",
		"yes/low/v1beta/models/gemini-3-pro-image:generateContent",
		"yes/high/v1beta/models/gemini-3.1-flash-tts-preview:generateContent",
		"yes/high/v1beta/models/gemini-2.5-pro:generateContent",
	} {
		req := publicTestRequest("POST", server.URL+"/express/"+suffix, "project-a", "dummy-google-key", strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}]}`))
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 400 {
			t.Errorf("%s: %d", suffix, response.StatusCode)
		}
	}
	if calls != 0 {
		t.Fatal("invalid thinking consumed upstream attempts")
	}
	for _, path := range []string{"/express/yes/high/v1beta/models", "/express/no/future/cs60/0/v1/publishers/google/models"} {
		response, err := http.DefaultClient.Do(publicTestRequest("GET", server.URL+path, "project-a", "dummy-google-key", nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 200 {
			t.Errorf("model list %s: %d", path, response.StatusCode)
		}
	}
}

func TestPublicXHighReachesUpstream(t *testing.T) {
	// 仅在规格表 allowed_levels 包含 XHIGH 的模型允许透传 XHIGH；
	// 不支持 XHIGH 的模型在默认 error 策略下拒绝显式 XHIGH，默认档位"超高"时平滑折算至模型支持的最高档位 HIGH。
	for _, test := range []struct{ model, mode, thinking, want string }{
		{"gemini-4-hydrogen", "yes/xHigh", `,"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}`, "XHIGH"},
		{"gemini-4-neon", "yes/0", `,"generationConfig":{"thinkingConfig":{"thinkingLevel":"xhigh"}}`, "XHIGH"},
		{"gemini-helium", "yes", "", "XHIGH"},
		{"gemini-4-hydrogen", "yes", "", "XHIGH"},
		{"gemini-4-argon", "yes", "", "HIGH"},
	} {
		t.Run(test.model+"/"+test.mode, func(t *testing.T) {
			server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasSuffix(r.URL.Path, "/"+test.model+":generateContent") {
					t.Errorf("wrong upstream path: %s", r.URL.Path)
				}
				var payload struct {
					GenerationConfig struct {
						ThinkingConfig struct {
							ThinkingLevel string `json:"thinkingLevel"`
						} `json:"thinkingConfig"`
					} `json:"generationConfig"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.GenerationConfig.ThinkingConfig.ThinkingLevel != test.want {
					t.Errorf("incorrect thinking level: got=%+v want=%s (%v)", payload, test.want, err)
				}
				io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP"}]}`)
			})
			if err := config.WriteSettings(map[string]any{"default_thinking_level": "超高"}); err != nil {
				t.Fatal(err)
			}
			body := `{"contents":[{"role":"user","parts":[{"text":"test"}]}]` + test.thinking + "}"
			req := publicTestRequest(http.MethodPost, server.URL+"/express/"+test.mode+"/v1beta/models/"+test.model+":generateContent", "project-a", "dummy-google-key", strings.NewReader(body))
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(data), "answer") {
				t.Fatal(resp.StatusCode, string(data), err)
			}
		})
	}

	t.Run("unsupported models reject explicit XHIGH under error policy", func(t *testing.T) {
		server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unsupported XHIGH reached upstream: %s", r.URL.Path)
		})
		for _, tc := range []struct{ model, mode, body string }{
			{"gemini-4-argon", "yes/xHigh", `{"contents":[{"role":"user","parts":[{"text":"test"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}}`},
			{"gemini-4-carbon", "yes", `{"contents":[{"role":"user","parts":[{"text":"test"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"xhigh"}}}`},
		} {
			req := publicTestRequest(http.MethodPost, server.URL+"/express/"+tc.mode+"/v1beta/models/"+tc.model+":generateContent", "project-a", "dummy-google-key", strings.NewReader(tc.body))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s/%s status=%d, want 400", tc.model, tc.mode, resp.StatusCode)
			}
		}
	})
}
func TestPublicThinkingConcurrentStreamIsolation(t *testing.T) {
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	go func() { <-arrived; <-arrived; close(release) }()
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
			GenerationConfig struct {
				ThinkingConfig struct {
					Level string `json:"thinkingLevel"`
				} `json:"thinkingConfig"`
			} `json:"generationConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		caller := body.Contents[0].Parts[0].Text
		if body.GenerationConfig.ThinkingConfig.Level != strings.ToUpper(caller) {
			t.Errorf("cross-request thinking contamination for %s", caller)
		}
		arrived <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"answer\"}]},\"finishReason\":\"STOP\"}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	})
	done := make(chan error, 2)
	for _, level := range []string{"low", "high"} {
		go func(level string) {
			req := publicTestRequest("POST", server.URL+"/express/yes/"+level+"/v1/publishers/google/models/gemini-4-argon:streamGenerateContent?alt=sse", "same-user", "dummy-google-key", strings.NewReader(`{"contents":[{"parts":[{"text":"`+level+`"}]}]}`))
			ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
			defer cancel()
			response, err := http.DefaultClient.Do(req.WithContext(ctx))
			if err != nil {
				done <- err
				return
			}
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			if err == nil && (response.StatusCode != 200 || !strings.Contains(string(data), "answer")) {
				err = fmt.Errorf("stream status=%d response=%s", response.StatusCode, data)
			}
			done <- err
		}(level)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

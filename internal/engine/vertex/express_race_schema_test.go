package vertex

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// 验证流式与非流式 Express 请求发出的函数参数 Schema 为标准 JSON 对象映射结构。
func TestExpressRaceRESTFunctionSchema(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "stream"}[stream], func(t *testing.T) {
			var calls atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					Tools []struct {
						FunctionDeclarations []struct {
							ParametersJSONSchema struct {
								Properties map[string]json.RawMessage `json:"properties"`
							} `json:"parametersJsonSchema"`
						} `json:"functionDeclarations"`
					} `json:"tools"`
					ToolConfig struct {
						FunctionCallingConfig struct {
							Mode string `json:"mode"`
						} `json:"functionCallingConfig"`
					} `json:"toolConfig"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Tools) != 1 || len(body.Tools[0].FunctionDeclarations) != 1 || len(body.Tools[0].FunctionDeclarations[0].ParametersJSONSchema.Properties["content"]) == 0 || body.ToolConfig.FunctionCallingConfig.Mode != "ANY" {
					t.Error("invalid REST function declaration or forced mode", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				data := officialBody("ok", "STOP")
				if stream {
					data = "data: " + data + "\n\n"
				}
				_, _ = io.WriteString(w, data)
			}))
			defer server.Close()
			c := raceExpressClient()
			c.expressRaceDirect = raceOpenerFunc(func(ctx context.Context, req express.Request) (*http.Response, express.Node, error) {
				httpReq, err := http.NewRequestWithContext(ctx, "POST", server.URL, req.Body.Section(0, req.Body.Len()))
				if err != nil {
					return nil, express.Node{}, err
				}
				resp, err := server.Client().Do(httpReq)
				return resp, express.Node{}, err
			})
			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hello"}}}}, ForcedToolName: "vertex_emit_test", ForcedToolMode: config.ForcedModeRequired}
			strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if stream {
				chunks := 0
				for chunk := range c.expressRaceStream(ctx, "gemini-2.5-flash", req, strategy) {
					if chunk.Err != nil {
						t.Fatal(chunk.Err)
					}
					chunks++
				}
				if chunks != 1 {
					t.Fatalf("chunks=%d", chunks)
				}
			} else if _, err := c.expressRaceComplete(ctx, "gemini-2.5-flash", req, strategy); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("calls=%d", calls.Load())
			}
		})
	}
}

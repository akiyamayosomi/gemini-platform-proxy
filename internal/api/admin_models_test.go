package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// adminModelsRequest 向 /api/admin/models 发起已认证 HTTP 请求（GET 或 PUT）。
func adminModelsRequest(t *testing.T, srvURL, method, cookie string, body any) *http.Response {
	t.Helper()
	var buf io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		buf = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, srvURL+"/api/admin/models", buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(&http.Cookie{Name: adminCookieName, Value: cookie})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	return resp
}

type adminModelsResponse struct {
	Models         []string                    `json:"models"`
	AliasMap       map[string]string           `json:"alias_map"`
	Specs          map[string]config.ModelSpec `json:"specs"`
	BuiltinSpecs   map[string]config.ModelSpec `json:"builtin_specs"`
	EffectiveSpecs map[string]config.ModelSpec `json:"effective_specs"`
	Presets        []config.ModelSpecPreset    `json:"presets"`
}

func getAdminModelsPayload(t *testing.T, srvURL, cookie string) adminModelsResponse {
	t.Helper()
	resp := adminModelsRequest(t, srvURL, http.MethodGet, cookie, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/admin/models status=%d body=%s", resp.StatusCode, raw)
	}
	var payload adminModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode GET /api/admin/models: %v", err)
	}
	return payload
}

func isolateModelsFile(t *testing.T, initialJSON string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.json")
	if initialJSON != "" {
		if err := os.WriteFile(path, []byte(initialJSON), 0o600); err != nil {
			t.Fatalf("write temp models.json: %v", err)
		}
	}
	t.Setenv("GPP_MODELS", path)
	config.InvalidateModelsCache()
	t.Cleanup(config.InvalidateModelsCache)
	return path
}

func TestAdminModels_GetReturnsFullPayload(t *testing.T) {
	isolateModelsFile(t, "")
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})
	cookie := adminLogin(t, fx.server.URL)

	// 先检验原始 JSON 顶层键完整无缺失。
	resp := adminModelsRequest(t, fx.server.URL, http.MethodGet, cookie, nil)
	rawBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/admin/models status=%d err=%v body=%s", resp.StatusCode, err, rawBytes)
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &rawMap); err != nil {
		t.Fatalf("unmarshal raw map: %v", err)
	}
	for _, key := range []string{"models", "alias_map", "specs", "builtin_specs", "effective_specs", "presets"} {
		if _, ok := rawMap[key]; !ok {
			t.Fatalf("GET /api/admin/models 缺少字段 %q, body=%s", key, rawBytes)
		}
	}

	var payload adminModelsResponse
	if err := json.Unmarshal(rawBytes, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if len(payload.Models) == 0 {
		t.Fatal("models 不应为空")
	}
	if payload.AliasMap == nil {
		t.Fatal("alias_map 不应为 nil")
	}
	if payload.Specs == nil || len(payload.Specs) != 0 {
		t.Fatalf("初始自定义 specs 应为空 map, got %v", payload.Specs)
	}
	argon, ok := payload.BuiltinSpecs["gemini-4-argon"]
	if !ok || argon.MaxOutputTokens != 1048576 || argon.InputTokenLimit != 1048576 {
		t.Fatalf("builtin_specs[gemini-4-argon] 异常: %+v", argon)
	}
	flashImg, ok := payload.BuiltinSpecs["gemini-3.1-flash-image"]
	if !ok || !flashImg.SearchWebAndImage || !flashImg.AllowSearch {
		t.Fatalf("builtin_specs[gemini-3.1-flash-image] 异常: %+v", flashImg)
	}
	if _, ok := payload.EffectiveSpecs["gemini-4-argon"]; !ok {
		t.Fatal("effective_specs 应包含内置模型 gemini-4-argon")
	}
	if len(payload.Presets) < 6 {
		t.Fatalf("presets 数量应 >= 6, got %d", len(payload.Presets))
	}
	foundPreset := false
	for _, p := range payload.Presets {
		if p.ID == "gemini4_long_decode" && p.Spec.MaxOutputTokens == 1048576 {
			foundPreset = true
			break
		}
	}
	if !foundPreset {
		t.Fatalf("presets 缺少 gemini4_long_decode 模板: %+v", payload.Presets)
	}
}

func TestAdminModels_PutSpecsLifecycle(t *testing.T) {
	isolateModelsFile(t, "")
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})
	cookie := adminLogin(t, fx.server.URL)

	t.Run("保存自定义新模型与覆写内置规格", func(t *testing.T) {
		resp := adminModelsRequest(t, fx.server.URL, http.MethodPut, cookie, map[string]any{
			"models":    []string{"gemini-4-argon", "gemini-5-custom"},
			"alias_map": map[string]string{"Custom5": "gemini-5-custom"},
			"specs": map[string]any{
				" Models/Gemini-5-Custom ": map[string]any{
					"family":                   "text",
					"input_token_limit":        2097152,
					"max_output_tokens":        262144,
					"thinking_mechanism":       "level",
					"allowed_levels":           []string{"low", "high", "LOW"},
					"allow_search":             true,
					"search_auto_bind_maps":    false,
					"supports_tools":           true,
					"supports_system":          true,
					"native_tool_protocol":     true,
					"supports_argument_stream": true,
				},
				"gemini-4-argon": map[string]any{
					"family":            "text",
					"input_token_limit": 1048576,
					"max_output_tokens": 524288,
					"allow_search":      true,
				},
			},
		})
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT status=%d body=%s", resp.StatusCode, raw)
		}

		got := getAdminModelsPayload(t, fx.server.URL, cookie)
		customSpec, ok := got.Specs["gemini-5-custom"]
		if !ok {
			t.Fatalf("specs 缺少规范化后的 gemini-5-custom: %+v", got.Specs)
		}
		if customSpec.InputTokenLimit != 2097152 || customSpec.MaxOutputTokens != 262144 || !customSpec.AllowSearch || customSpec.SearchAutoBindMaps {
			t.Fatalf("gemini-5-custom 规格未正确保存: %+v", customSpec)
		}
		if len(customSpec.AllowedLevels) != 2 || customSpec.AllowedLevels[0] != "LOW" || customSpec.AllowedLevels[1] != "HIGH" {
			t.Fatalf("allowed_levels 未去重规范化: %+v", customSpec.AllowedLevels)
		}
		if got.EffectiveSpecs["gemini-4-argon"].MaxOutputTokens != 524288 {
			t.Fatalf("effective_specs[gemini-4-argon] 应生效覆写值 524288, got %d", got.EffectiveSpecs["gemini-4-argon"].MaxOutputTokens)
		}
		if got.BuiltinSpecs["gemini-4-argon"].MaxOutputTokens != 1048576 {
			t.Fatalf("builtin_specs[gemini-4-argon] 不应被自定义覆写污染, got %d", got.BuiltinSpecs["gemini-4-argon"].MaxOutputTokens)
		}
	})

	t.Run("非法规格返回 400 且不破坏已有配置", func(t *testing.T) {
		badCases := []struct {
			name  string
			specs map[string]any
		}{
			{
				name: "空规格key",
				specs: map[string]any{
					"   ": map[string]any{"family": "text"},
				},
			},
			{
				name: "仅前缀的空规格key",
				specs: map[string]any{
					"models/": map[string]any{"family": "text"},
				},
			},
			{
				name: "规范化后重复key",
				specs: map[string]any{
					"gemini-5-custom":        map[string]any{"family": "text"},
					"models/gemini-5-custom": map[string]any{"family": "text"},
				},
			},
			{
				name: "非法family",
				specs: map[string]any{
					"gemini-5-bad": map[string]any{"family": "video"},
				},
			},
			{
				name: "负数输出上限",
				specs: map[string]any{
					"gemini-5-bad": map[string]any{"family": "text", "max_output_tokens": -100},
				},
			},
			{
				name: "非法思考机制",
				specs: map[string]any{
					"gemini-5-bad": map[string]any{"family": "text", "thinking_mechanism": "turbo"},
				},
			},
			{
				name: "非法思考档位",
				specs: map[string]any{
					"gemini-5-bad": map[string]any{"family": "text", "thinking_mechanism": "level", "allowed_levels": []string{"ULTRA"}},
				},
			},
			{
				name: "默认温度大于上限",
				specs: map[string]any{
					"gemini-5-bad": map[string]any{
						"family":              "text",
						"allow_temperature":   true,
						"max_temperature":     1.0,
						"default_temperature": 1.5,
					},
				},
			},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				resp := adminModelsRequest(t, fx.server.URL, http.MethodPut, cookie, map[string]any{
					"models": []string{"gemini-4-argon"},
					"specs":  tc.specs,
				})
				raw, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusBadRequest {
					t.Fatalf("%s: status=%d want 400, body=%s", tc.name, resp.StatusCode, raw)
				}
				var errBody struct {
					Error struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				if err := json.Unmarshal(raw, &errBody); err != nil || strings.TrimSpace(errBody.Error.Message) == "" {
					t.Fatalf("%s: 400 响应缺少清晰的错误原因: %s", tc.name, raw)
				}
			})
		}

		// 确认先前合法写入的自定义规格未被非法请求破坏。
		got := getAdminModelsPayload(t, fx.server.URL, cookie)
		if _, ok := got.Specs["gemini-5-custom"]; !ok {
			t.Fatalf("非法 PUT 后原有自定义规格不应丢失: %+v", got.Specs)
		}
	})

	t.Run("不传 specs 时保留已有自定义规格（向后兼容）", func(t *testing.T) {
		resp := adminModelsRequest(t, fx.server.URL, http.MethodPut, cookie, map[string]any{
			"models":    []string{"gemini-4-argon", "gemini-5-custom"},
			"alias_map": map[string]string{"LegacyAlias": "gemini-5-custom"},
		})
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT without specs status=%d body=%s", resp.StatusCode, raw)
		}

		got := getAdminModelsPayload(t, fx.server.URL, cookie)
		if got.AliasMap["LegacyAlias"] != "gemini-5-custom" {
			t.Fatalf("alias_map 未更新: %+v", got.AliasMap)
		}
		if spec, ok := got.Specs["gemini-5-custom"]; !ok || spec.MaxOutputTokens != 262144 {
			t.Fatalf("不传 specs 不应抹除已有自定义规格, got %+v", got.Specs)
		}
		if spec, ok := got.Specs["gemini-4-argon"]; !ok || spec.MaxOutputTokens != 524288 {
			t.Fatalf("不传 specs 不应抹除已有内置覆写, got %+v", got.Specs)
		}
	})

	t.Run("传空 specs {} 恢复全部内置默认", func(t *testing.T) {
		resp := adminModelsRequest(t, fx.server.URL, http.MethodPut, cookie, map[string]any{
			"models":    []string{"gemini-4-argon"},
			"alias_map": map[string]string{},
			"specs":     map[string]any{},
		})
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT empty specs status=%d body=%s", resp.StatusCode, raw)
		}

		got := getAdminModelsPayload(t, fx.server.URL, cookie)
		if len(got.Specs) != 0 {
			t.Fatalf("传空 specs {} 后自定义 specs 应为空, got %+v", got.Specs)
		}
		if got.EffectiveSpecs["gemini-4-argon"].MaxOutputTokens != 1048576 {
			t.Fatalf("恢复默认后 effective_specs[gemini-4-argon].MaxOutputTokens=%d, want 1048576",
				got.EffectiveSpecs["gemini-4-argon"].MaxOutputTokens)
		}
	})
}

func TestAdminModels_CustomModelV1BetaAndSearch(t *testing.T) {
	const catalog = `{
  "models": [
    "gemini-5-custom",
    "custom-art-gen",
    "gemini-5-nosearch",
    "custom-voice"
  ],
  "alias_map": {
    "CustomFive": "gemini-5-custom"
  },
  "specs": {
    "gemini-5-custom": {
      "family": "text",
      "input_token_limit": 2097152,
      "max_output_tokens": 262144,
      "thinking_mechanism": "level",
      "allowed_levels": ["LOW", "MEDIUM", "HIGH"],
      "allow_search": true,
      "search_auto_bind_maps": true,
      "allow_code_execution": true,
      "supports_tools": true,
      "supports_system": true
    },
    "custom-art-gen": {
      "family": "image",
      "input_token_limit": 524288,
      "max_output_tokens": 16384,
      "allow_search": true,
      "search_web_and_image": true,
      "supports_system": true,
      "supported_sizes": ["1K", "2K"],
      "default_size": "1K",
      "default_ratio": "1:1"
    },
    "gemini-5-nosearch": {
      "family": "text",
      "input_token_limit": 1048576,
      "max_output_tokens": 65536,
      "allow_search": false
    },
    "custom-voice": {
      "family": "audio",
      "input_token_limit": 1048576,
      "max_output_tokens": 65536,
      "allow_search": true
    }
  }
}`
	isolateModelsFile(t, catalog)

	// 1. 直接核验 geminiModelInfo（原名、前缀变体、别名、-search 别名）
	for _, modelName := range []string{
		"gemini-5-custom",
		"抗截断-gemini-5-custom",
		"CustomFive",
		"CustomFive-search",
		"gemini-5-custom-search",
	} {
		info := geminiModelInfo(modelName)
		if info["inputTokenLimit"] != 2097152 || info["outputTokenLimit"] != 262144 {
			t.Fatalf("geminiModelInfo(%q) limits = (%v, %v), want (2097152, 262144)",
				modelName, info["inputTokenLimit"], info["outputTokenLimit"])
		}
	}
	if publicSearchModel("-search", nil) != nil {
		t.Fatal("空模型基名的 -search 应返回 nil")
	}

	// 2. 启动公共端点测试 /v1beta/models 列表与 -search 上游路由
	var lastUpstreamPath string
	var lastSearchTool map[string]json.RawMessage
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		lastUpstreamPath = r.URL.Path
		var req struct {
			Tools []struct {
				GoogleSearch map[string]json.RawMessage `json:"googleSearch"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		if len(req.Tools) != 1 || req.Tools[0].GoogleSearch == nil {
			t.Errorf("expected single googleSearch tool in %s, got %+v", r.URL.Path, req.Tools)
		} else {
			lastSearchTool = req.Tools[0].GoogleSearch
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/custom-art-gen:") {
			fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"aGVsbG8="}}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["custom query"]}}]}`)
			return
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP","groundingMetadata":{"webSearchQueries":["custom query"]}}]}`)
	})

	// 2a. GET /express/yes/v1beta/models
	resp, err := http.DefaultClient.Do(publicTestRequest("GET", server.URL+"/express/yes/v1beta/models", "friend", "test-google-key", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET yes/v1beta/models status=%d err=%v body=%s", resp.StatusCode, err, body)
	}
	var list struct {
		Models []struct {
			Name             string `json:"name"`
			InputTokenLimit  int    `json:"inputTokenLimit"`
			OutputTokenLimit int    `json:"outputTokenLimit"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("unmarshal models list: %v", err)
	}
	byName := make(map[string]struct{ in, out int }, len(list.Models))
	for _, m := range list.Models {
		byName[strings.TrimPrefix(m.Name, "models/")] = struct{ in, out int }{m.InputTokenLimit, m.OutputTokenLimit}
	}

	for _, wantName := range []string{"CustomFive", "CustomFive-假流式", "CustomFive-抗截断", "CustomFive-搜索", "CustomFive-抗截断与搜索"} {
		lim, ok := byName[wantName]
		if !ok {
			t.Fatalf("yes/v1beta/models 缺少 %q, got=%v", wantName, byName)
		}
		if lim.in != 2097152 || lim.out != 262144 {
			t.Fatalf("%q token limits = (%d, %d), want (2097152, 262144)", wantName, lim.in, lim.out)
		}
	}
	for _, wantImg := range []string{"custom-art-gen", "custom-art-gen-搜索"} {
		lim, ok := byName[wantImg]
		if !ok {
			t.Fatalf("yes/v1beta/models 缺少 %q, got=%v", wantImg, byName)
		}
		if lim.in != 524288 || lim.out != 16384 {
			t.Fatalf("%q token limits = (%d, %d), want (524288, 16384)", wantImg, lim.in, lim.out)
		}
	}
	if _, forbidden := byName["gemini-5-nosearch-搜索"]; forbidden {
		t.Fatalf("allow_search=false 的模型不应生成 -搜索 变体: %v", byName)
	}
	if _, forbidden := byName["custom-voice-搜索"]; forbidden {
		t.Fatalf("audio 家族模型不应生成 -搜索 变体: %v", byName)
	}

	// 2b. POST /express/yes/v1beta/models/gemini-5-custom-search:generateContent
	reqBody := `{"contents":[{"role":"user","parts":[{"text":"search something"}]}]}`
	resp, err = http.DefaultClient.Do(publicTestRequest("POST", server.URL+"/express/yes/v1beta/models/gemini-5-custom-search:generateContent", "friend", "test-google-key", strings.NewReader(reqBody)))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST gemini-5-custom-search status=%d err=%v body=%s", resp.StatusCode, err, raw)
	}
	if !strings.Contains(lastUpstreamPath, "/models/gemini-5-custom:") {
		t.Fatalf("上游模型路径应为 gemini-5-custom, got %s", lastUpstreamPath)
	}
	if len(lastSearchTool["searchTypes"]) != 0 {
		t.Fatalf("普通文本模型不应注入 imageSearch searchTypes, got %s", lastSearchTool["searchTypes"])
	}

	// 2c. POST /express/yes/v1beta/models/custom-art-gen-search:generateContent（自定义图像模型启用双搜）
	lastUpstreamPath = ""
	lastSearchTool = nil
	resp, err = http.DefaultClient.Do(publicTestRequest("POST", server.URL+"/express/yes/v1beta/models/custom-art-gen-search:generateContent", "friend", "test-google-key", strings.NewReader(reqBody)))
	if err != nil {
		t.Fatal(err)
	}
	raw, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST custom-art-gen-search status=%d err=%v body=%s", resp.StatusCode, err, raw)
	}
	if !strings.Contains(lastUpstreamPath, "/models/custom-art-gen:") {
		t.Fatalf("上游模型路径应为 custom-art-gen, got %s", lastUpstreamPath)
	}
	if string(lastSearchTool["searchTypes"]) != `{"imageSearch":{},"webSearch":{}}` {
		t.Fatalf("search_web_and_image=true 的自定义模型应注入图文双搜, got %s", lastSearchTool["searchTypes"])
	}
}

func TestAdminModels_VariantSwitchesDisableAndEnforce(t *testing.T) {
	isolateModelsFile(t, "")
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(cfg *config.AppConfig) {
		cfg.AdminPassword = "test-admin-pw"
	})
	cookie := adminLogin(t, fx.server.URL)
	apiKey := "sk-test-key"

	// 1. 默认四个后缀开关全开，/v1/models 包含 -抗截断与搜索
	initial := adminModelsRequest(t, fx.server.URL, http.MethodGet, cookie, nil)
	rawInit, _ := io.ReadAll(initial.Body)
	initial.Body.Close()
	if !strings.Contains(string(rawInit), `"anti_truncate_search":true`) {
		t.Fatalf("默认应返回 anti_truncate_search=true: %s", rawInit)
	}

	// 2. 通过 PUT /api/admin/models 关闭 anti_truncate_search，保留其余三个开启
	putResp := adminModelsRequest(t, fx.server.URL, http.MethodPut, cookie, map[string]any{
		"models":    []string{"gemini-4-argon"},
		"alias_map": map[string]string{},
		"specs":     map[string]any{},
		"variant_switches": map[string]any{
			"fake_stream":          true,
			"anti_truncate":        true,
			"search":               true,
			"anti_truncate_search": false,
		},
	})
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT /api/admin/models status=%d", putResp.StatusCode)
	}

	// 3. 验证 /v1/models 不再暴露 -抗截断与搜索，但保留 -假流式、-抗截断、-搜索
	reqList, _ := http.NewRequest(http.MethodGet, fx.server.URL+"/v1/models", nil)
	reqList.Header.Set("Authorization", "Bearer "+apiKey)
	listResp, err := http.DefaultClient.Do(reqList)
	if err != nil {
		t.Fatal(err)
	}
	listBody, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	bodyStr := string(listBody)
	if strings.Contains(bodyStr, "gemini-4-argon-抗截断与搜索") {
		t.Fatalf("关闭 anti_truncate_search 后 /v1/models 不应包含该后缀: %s", bodyStr)
	}
	for _, keep := range []string{"gemini-4-argon-假流式", "gemini-4-argon-抗截断", "gemini-4-argon-搜索"} {
		if !strings.Contains(bodyStr, keep) {
			t.Fatalf("其余已开启后缀 %s 应继续暴露: %s", keep, bodyStr)
		}
	}

	// 4. 验证直接调用被关闭的后缀模型返回 400 明确提示，单模型查询返回 404
	reqInfo, _ := http.NewRequest(http.MethodGet, fx.server.URL+"/v1/models/gemini-4-argon-抗截断与搜索", nil)
	reqInfo.Header.Set("Authorization", "Bearer "+apiKey)
	infoResp, err := http.DefaultClient.Do(reqInfo)
	if err != nil {
		t.Fatal(err)
	}
	infoResp.Body.Close()
	if infoResp.StatusCode != http.StatusNotFound {
		t.Fatalf("关闭后缀后查询单模型详情应返回 404, got %d", infoResp.StatusCode)
	}

	reqChat, _ := http.NewRequest(http.MethodPost, fx.server.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-argon-抗截断与搜索","messages":[{"role":"user","content":"hi"}]}`))
	reqChat.Header.Set("Authorization", "Bearer "+apiKey)
	reqChat.Header.Set("Content-Type", "application/json")
	chatResp, err := http.DefaultClient.Do(reqChat)
	if err != nil {
		t.Fatal(err)
	}
	chatRaw, _ := io.ReadAll(chatResp.Body)
	chatResp.Body.Close()
	if chatResp.StatusCode != http.StatusBadRequest || !strings.Contains(string(chatRaw), "当前已关闭 -抗截断与搜索 后缀模型") {
		t.Fatalf("调用已关闭后缀模型应返回 400 明确提示, status=%d body=%s", chatResp.StatusCode, chatRaw)
	}
}

func TestGeminiModelInfo_OutputTokenLimit(t *testing.T) {
	cases := []struct {
		model     string
		wantLimit int
	}{
		{"gemini-4-argon", 1048576},
		{"gemini-4-carbon", 1048576},
		{"抗截断-gemini-4-neon", 1048576},
		{"gemini-4-hydrogen-search", 1048576},
		{"gemini-3.8-flash", 65536},
		{"gemini-2.5-pro", 65536},
		{"gemini-3.1-flash-image", 32768},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			info := geminiModelInfo(tc.model)
			if got, ok := info["outputTokenLimit"].(int); !ok || got != tc.wantLimit {
				t.Fatalf("geminiModelInfo(%q)[outputTokenLimit] = %v, want %d", tc.model, info["outputTokenLimit"], tc.wantLimit)
			}
		})
	}
}

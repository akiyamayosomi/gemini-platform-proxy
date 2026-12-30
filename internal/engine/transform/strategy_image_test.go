package transform

import (
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestImageStrategy_EnhanceAndValidate(t *testing.T) {
	cfg := &mockConfigProvider{defaultImageSize: "1K", defaultResponseModalities: "默认"}

	t.Run("3.1 flash image - lowercase level normalized and validated", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "high"},
			},
		}
		st.Enhance(req, cfg)
		if err := st.Validate(req); err != nil {
			t.Fatalf("validation failed: %v", err)
		}
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "HIGH" {
			t.Fatalf("expected HIGH, got %v", tc)
		}
	})

	t.Run("unsupported image model - honors unsupported_thinking_policy", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-2.5-flash-image"}
		reqErr := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "high"},
			},
		}
		st.Enhance(reqErr, cfg)
		if err := st.Validate(reqErr); err == nil {
			t.Fatal("default error policy should reject thinkingConfig on unsupported image model")
		}

		for _, pol := range []string{config.UnsupportedThinkingDefault, config.UnsupportedThinkingRemove} {
			polCfg := &mockConfigProvider{
				defaultImageSize:          "1K",
				defaultResponseModalities: "默认",
				defaultThinkingLevel:      "高",
				unsupportedThinkingPolicy: pol,
			}
			req := &GeminiRequest{
				GenerationConfig: &GenerationConfig{
					ThinkingConfig: &ThinkingConfig{ThinkingLevel: "high"},
				},
			}
			st.Enhance(req, polCfg)
			if err := st.Validate(req); err != nil {
				t.Fatalf("policy=%s: validation failed: %v", pol, err)
			}
			if req.GenerationConfig.ThinkingConfig != nil {
				t.Fatalf("policy=%s: expected nil thinkingConfig for unsupported image model, got %v", pol, req.GenerationConfig.ThinkingConfig)
			}
		}
	})

	t.Run("no client thinkingConfig - image strategy injects console default level (aligned with text)", func(t *testing.T) {
		cfgWithThinking := &mockConfigProvider{defaultThinkingLevel: "中", defaultImageSize: "1K", defaultResponseModalities: "默认"}

		// 2.5-flash-image (unsupported thinking) -> 不注入
		st25 := &ImageStrategy{model: "gemini-2.5-flash-image"}
		req25 := &GeminiRequest{}
		st25.Enhance(req25, cfgWithThinking)
		if req25.GenerationConfig.ThinkingConfig != nil {
			t.Fatalf("expected nil thinkingConfig for gemini-2.5-flash-image without client input, got %v", req25.GenerationConfig.ThinkingConfig)
		}
		if err := st25.Validate(req25); err != nil {
			t.Fatalf("validation failed for gemini-2.5-flash-image: %v", err)
		}

		// 3.1-flash-image (supports MINIMAL and HIGH thinking) -> 控制台"中"平滑降级为 MINIMAL
		st31 := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req31 := &GeminiRequest{}
		st31.Enhance(req31, cfgWithThinking)
		tc := req31.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "MINIMAL" {
			t.Fatalf("expected MINIMAL thinkingConfig for gemini-3.1-flash-image without client input (console 中), got %v", tc)
		}
		if err := st31.Validate(req31); err != nil {
			t.Fatalf("validation failed for gemini-3.1-flash-image: %v", err)
		}
	})
}

func TestImageStrategy_All4Models_ThinkingDefaultInjection(t *testing.T) {
	cfgWithThinking := &mockConfigProvider{
		defaultThinkingLevel:      "高",
		defaultImageSize:          "1K",
		defaultResponseModalities: "默认",
	}

	t.Run("supporting models inject console HIGH", func(t *testing.T) {
		for _, model := range []string{"gemini-3.1-flash-image", "gemini-3.1-flash-lite-image", "gemini-3-pro-image"} {
			st := &ImageStrategy{model: model}
			req := &GeminiRequest{}
			st.Enhance(req, cfgWithThinking)
			tc := req.GenerationConfig.ThinkingConfig
			if tc == nil || tc.ThinkingLevel != "HIGH" {
				t.Fatalf("expected HIGH thinkingConfig for %s without client input (console 高), got %v", model, tc)
			}
			if err := st.Validate(req); err != nil {
				t.Fatalf("validation failed for %s: %v", model, err)
			}
		}
	})

	t.Run("unsupported models stay nil", func(t *testing.T) {
		for _, model := range []string{"gemini-2.5-flash-image"} {
			st := &ImageStrategy{model: model}
			req := &GeminiRequest{}
			st.Enhance(req, cfgWithThinking)
			if req.GenerationConfig.ThinkingConfig != nil {
				t.Fatalf("expected nil thinkingConfig for %s without client input, got %v", model, req.GenerationConfig.ThinkingConfig)
			}
			if err := st.Validate(req); err != nil {
				t.Fatalf("validation failed for %s: %v", model, err)
			}
		}
	})
}

func TestImageStrategy_ThinkingPolicyHandling(t *testing.T) {
	st := &ImageStrategy{model: "gemini-3.1-flash-image"} // 仅支持 MINIMAL / HIGH

	t.Run("whitelisted levels pass under error policy", func(t *testing.T) {
		cfg := &mockConfigProvider{defaultImageSize: "1K", defaultResponseModalities: "默认"}
		for _, tc := range []struct{ in, want string }{
			{"high", "HIGH"},
			{"minimal", "MINIMAL"},
		} {
			req := &GeminiRequest{
				GenerationConfig: &GenerationConfig{
					ThinkingConfig: &ThinkingConfig{ThinkingLevel: tc.in},
				},
			}
			st.Enhance(req, cfg)
			if err := st.Validate(req); err != nil {
				t.Fatalf("in=%q validation failed: %v", tc.in, err)
			}
			if got := req.GenerationConfig.ThinkingConfig; got == nil || got.ThinkingLevel != tc.want {
				t.Fatalf("in=%q got %+v, want %s", tc.in, got, tc.want)
			}
		}
	})

	t.Run("unsupported levels rejected under error policy", func(t *testing.T) {
		cfg := &mockConfigProvider{defaultImageSize: "1K", defaultResponseModalities: "默认"}
		for _, lvl := range []string{"low", "medium", "中", "低", "off", "none", "xhigh"} {
			req := &GeminiRequest{
				GenerationConfig: &GenerationConfig{
					ThinkingConfig: &ThinkingConfig{ThinkingLevel: lvl},
				},
			}
			st.Enhance(req, cfg)
			if err := st.Validate(req); err == nil {
				t.Fatalf("level=%q should fail validation under error policy", lvl)
			}
		}
	})

	t.Run("unsupported levels fall back to default under default policy", func(t *testing.T) {
		inc := true
		cfg := &mockConfigProvider{
			defaultImageSize:          "1K",
			defaultResponseModalities: "默认",
			defaultThinkingLevel:      "高",
			unsupportedThinkingPolicy: config.UnsupportedThinkingDefault,
		}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "medium", IncludeThoughts: &inc},
			},
		}
		st.Enhance(req, cfg)
		if err := st.Validate(req); err != nil {
			t.Fatalf("validation failed: %v", err)
		}
		got := req.GenerationConfig.ThinkingConfig
		if got == nil || got.ThinkingLevel != "HIGH" || got.IncludeThoughts == nil || !*got.IncludeThoughts {
			t.Fatalf("expected fallback HIGH with includeThoughts preserved, got %+v", got)
		}
	})

	t.Run("unsupported levels removed under remove policy preserving includeThoughts", func(t *testing.T) {
		inc := true
		cfg := &mockConfigProvider{
			defaultImageSize:          "1K",
			defaultResponseModalities: "默认",
			defaultThinkingLevel:      "高",
			unsupportedThinkingPolicy: config.UnsupportedThinkingRemove,
		}
		reqWithInc := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "medium", IncludeThoughts: &inc},
			},
		}
		st.Enhance(reqWithInc, cfg)
		if err := st.Validate(reqWithInc); err != nil {
			t.Fatalf("validation failed: %v", err)
		}
		got := reqWithInc.GenerationConfig.ThinkingConfig
		if got == nil || got.ThinkingLevel != "" || got.IncludeThoughts == nil || !*got.IncludeThoughts {
			t.Fatalf("expected strength removed and includeThoughts kept, got %+v", got)
		}

		reqWithoutInc := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "medium"},
			},
		}
		st.Enhance(reqWithoutInc, cfg)
		if reqWithoutInc.GenerationConfig.ThinkingConfig != nil {
			t.Fatalf("expected nil thinkingConfig when no includeThoughts, got %+v", reqWithoutInc.GenerationConfig.ThinkingConfig)
		}
	})
}

func TestImageStrategy_BuildRESTRequest_ThinkingPolicyHandling(t *testing.T) {
	t.Run("default policy maps unsupported level via defaultThinkingLevel", func(t *testing.T) {
		cfg := &mockConfigProvider{
			defaultThinkingLevel:      "中",
			unsupportedThinkingPolicy: config.UnsupportedThinkingDefault,
		}
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "MEDIUM"},
			},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		tc := out.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "MINIMAL" {
			t.Fatalf("expected MEDIUM resolved to MINIMAL via default=中, got %v", tc)
		}
	})

	t.Run("remove policy strips unsupported OFF to nil", func(t *testing.T) {
		cfg := &mockConfigProvider{
			unsupportedThinkingPolicy: config.UnsupportedThinkingRemove,
		}
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "OFF"},
			},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		if out.GenerationConfig.ThinkingConfig != nil {
			t.Fatalf("expected OFF dropped to nil, got %v", out.GenerationConfig.ThinkingConfig)
		}
	})
}

func TestImageStrategy_BuildRESTRequest_FixedSafetySettings(t *testing.T) {
	cfg := &mockConfigProvider{}
	st := &ImageStrategy{model: "gemini-3.1-flash-image"}

	// 客户端传入任意类别/threshold 均被覆盖为固定 4×OFF
	req := &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
		SafetySettings: []SafetySetting{
			{Category: "HARM_CATEGORY_CIVIC_INTEGRITY", Threshold: "BLOCK_LOW_AND_ABOVE"},
			{Category: "HARM_CATEGORY_JAILBREAK", Threshold: "OFF"},
			{Category: " custom ", Threshold: "NONE"},
		},
	}
	out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
	assertFixed4OFF(t, out.SafetySettings)
}

func TestImageStrategy_Prepare_Noop(t *testing.T) {
	// Prepare 为空操作，SafetySettings 在 BuildRESTRequest 中统一生成固定 4×OFF 列表。
	st := &ImageStrategy{model: "gemini-3.1-flash-image"}
	req := &GeminiRequest{
		SafetySettings: []SafetySetting{
			{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "BLOCK_NONE"},
			{Category: " harm_category_jailbreak ", Threshold: "BLOCK_MEDIUM_AND_ABOVE"},
			{Category: "Harm_Category_Civic_Integrity", Threshold: "BLOCK_LOW_AND_ABOVE"},
		},
	}
	st.Prepare(req)
	if len(req.SafetySettings) != 3 {
		t.Fatalf("Prepare must not mutate SafetySettings, got %v", req.SafetySettings)
	}
	if req.SafetySettings[0].Category != "HARM_CATEGORY_HATE_SPEECH" {
		t.Fatalf("Prepare must not normalize categories, got %v", req.SafetySettings[0])
	}
}

func TestImageStrategy_IsValidResponse(t *testing.T) {
	st := &ImageStrategy{model: "gemini-3.1-flash-image"}

	// 1. 无图片无 Safety 的纯文本响应 -> 判定为无效 (非流式不能因为纯文本而误判为连通胜出)
	textResp := &GeminiResponse{
		Candidates: []*Candidate{
			{
				Content: &Content{
					Parts: []Part{{Text: "Sorry, I cannot generate an image."}},
				},
			},
		},
	}
	if st.IsValidResponse(textResp) {
		t.Error("textResp without images or safety block should NOT be valid for ImageStrategy")
	}

	// 2. 包含图片 Payload 的响应 -> 判定为有效
	imageResp := &GeminiResponse{
		Candidates: []*Candidate{
			{
				Content: &Content{
					Parts: []Part{
						{InlineData: &InlineData{MimeType: "image/png", Data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="}},
					},
				},
			},
		},
	}
	if !st.IsValidResponse(imageResp) {
		t.Error("imageResp with image payload should be valid for ImageStrategy")
	}

	// 3. 包含 Safety 拦截的响应 -> 判定为有效
	safetyResp := &GeminiResponse{
		Candidates: []*Candidate{
			{FinishReason: "SAFETY"},
		},
	}
	if !st.IsValidResponse(safetyResp) {
		t.Error("safetyResp should be valid for ImageStrategy")
	}
}

func TestImageStrategy_BuildRESTRequest_WhitelistAndTools(t *testing.T) {
	cfg := &mockConfigProvider{
		defaultImageSize:          "1K",
		defaultResponseModalities: "图文",
	}

	t.Run("gemini-3.1-flash-lite-image filters tools and clamps size", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-lite-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw cat"}}}},
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "fn1"}}},
			},
			GenerationConfig: &GenerationConfig{
				ImageConfig: &ImageConfig{
					ImageSize:      "4K", // lite 不支持 4K -> 回退到 1K
					AspectRatio:    "auto",
					OutputMimeType: "image/png",
				},
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "HIGH"},
			},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-lite-image", req, cfg)

		// Tools 必须被清空（lite 不支持 search 也绝不允许 functions）
		if len(outReq.Tools) > 0 {
			t.Fatalf("expected 0 tools for lite-image, got %d", len(outReq.Tools))
		}
		if outReq.GenerationConfig.ImageConfig.ImageSize != "1K" {
			t.Fatalf("expected clamped 1K, got %q", outReq.GenerationConfig.ImageConfig.ImageSize)
		}
		if outReq.GenerationConfig.ThinkingConfig == nil || outReq.GenerationConfig.ThinkingConfig.ThinkingLevel != "HIGH" {
			t.Fatalf("expected HIGH thinkingLevel preserved for lite-image, got %v", outReq.GenerationConfig.ThinkingConfig)
		}
	})

	t.Run("gemini-3.1-flash-image preserves GoogleSearch and removes functions", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw dog"}}}},
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "calc"}}},
			},
			GenerationConfig: &GenerationConfig{
				ImageConfig: &ImageConfig{
					ImageSize:      "4K",
					AspectRatio:    "16:9",
					OutputMimeType: "image/jpeg",
				},
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "HIGH"},
			},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)

		if len(outReq.Tools) != 1 || outReq.Tools[0].GoogleSearch == nil || len(outReq.Tools[0].FunctionDeclarations) > 0 {
			t.Fatalf("expected exactly 1 tool with GoogleSearch only, got %v", outReq.Tools)
		}
		if outReq.GenerationConfig.ImageConfig.ImageSize != "4K" {
			t.Fatalf("expected 4K imageSize, got %q", outReq.GenerationConfig.ImageConfig.ImageSize)
		}
	})

	t.Run("gemini-3-pro-image auto aspect ratio downgraded to 1:1 and preserves HIGH thinking", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3-pro-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw landscape"}}}},
			GenerationConfig: &GenerationConfig{
				ImageConfig: &ImageConfig{
					ImageSize:   "2K",
					AspectRatio: "auto", // pro 不支持 auto -> 回退到 1:1
				},
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "HIGH"}, // pro 仅支持 HIGH
			},
		}
		outReq := st.BuildRESTRequest("gemini-3-pro-image", req, cfg)

		if outReq.GenerationConfig.ImageConfig.AspectRatio != "1:1" {
			t.Fatalf("expected 1:1 aspect ratio fallback for pro-image, got %q", outReq.GenerationConfig.ImageConfig.AspectRatio)
		}
		if outReq.GenerationConfig.ThinkingConfig == nil || outReq.GenerationConfig.ThinkingConfig.ThinkingLevel != "HIGH" {
			t.Fatalf("expected HIGH thinkingConfig for pro-image, got %v", outReq.GenerationConfig.ThinkingConfig)
		}
	})
}

func TestImageStrategy_BuildRESTRequest_DefaultSamplingInjection(t *testing.T) {
	cfg := &mockConfigProvider{}

	t.Run("nil GenerationConfig injects defaults", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		gc := out.GenerationConfig
		if gc == nil {
			t.Fatal("expected non-nil GenerationConfig with default injection")
		}
		if gc.Temperature == nil || *gc.Temperature != 1.0 {
			t.Fatalf("expected temperature 1.0 injected, got %v", gc.Temperature)
		}
		if gc.TopP == nil || *gc.TopP != 0.95 {
			t.Fatalf("expected topP 0.95 injected, got %v", gc.TopP)
		}
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 32768 {
			t.Fatalf("expected maxOutputTokens 32768 injected, got %v", gc.MaxOutputTokens)
		}
	})

	t.Run("lite-image temperature clamped to 1.0", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-lite-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature: f64ptr(1.5),
			},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-lite-image", req, cfg)
		gc := out.GenerationConfig
		if gc.Temperature == nil || *gc.Temperature != 1.0 {
			t.Fatalf("expected lite-image temperature clamped to 1.0, got %v", gc.Temperature)
		}
	})

	t.Run("flash-image temperature 1.5 not over-clamped", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature: f64ptr(1.5),
			},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		gc := out.GenerationConfig
		if gc.Temperature == nil || *gc.Temperature != 1.5 {
			t.Fatalf("expected flash-image temperature 1.5 preserved, got %v", gc.Temperature)
		}
	})

	t.Run("flash-image temperature 2.5 clamped to 2.0", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature: f64ptr(2.5),
			},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		gc := out.GenerationConfig
		if gc.Temperature == nil || *gc.Temperature != 2.0 {
			t.Fatalf("expected flash-image temperature clamped to 2.0, got %v", gc.Temperature)
		}
	})

	t.Run("client maxOutputTokens preserved without clamping", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				MaxOutputTokens: intPtr(100000),
			},
		}
		out := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		gc := out.GenerationConfig
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 100000 {
			t.Fatalf("expected client maxOutputTokens 100000 preserved without clamping, got %v", gc.MaxOutputTokens)
		}
	})

	t.Run("force_max_output_tokens overrides client maxOutputTokens to 32768", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		for _, clientValue := range []int{100, 100000} {
			req := &GeminiRequest{
				Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
				GenerationConfig: &GenerationConfig{
					MaxOutputTokens: intPtr(clientValue),
				},
			}
			out := st.BuildRESTRequest("gemini-3.1-flash-image", req, &mockConfigProvider{forceMax: true})
			gc := out.GenerationConfig
			if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 32768 {
				t.Fatalf("client=%d: expected forced maxOutputTokens 32768, got %v", clientValue, gc.MaxOutputTokens)
			}
			if gc.Temperature == nil || *gc.Temperature != 1.0 {
				t.Fatalf("expected temperature still injected, got %v", gc.Temperature)
			}
		}
	})
}

func TestImageStrategy_BuildRESTRequest_SearchFilter(t *testing.T) {
	cfg := &mockConfigProvider{}

	t.Run("flash-image keeps only googleSearch, strips maps/retrieval/functions", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{GoogleMaps: map[string]any{}},
				{GoogleSearchRetrieval: map[string]any{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}},
			},
			ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "AUTO"}},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		if len(outReq.Tools) != 1 || outReq.Tools[0].GoogleSearch == nil {
			t.Fatalf("expected exactly 1 googleSearch tool, got %v", outReq.Tools)
		}
		if outReq.Tools[0].GoogleMaps != nil || outReq.Tools[0].GoogleSearchRetrieval != nil || len(outReq.Tools[0].FunctionDeclarations) > 0 {
			t.Fatalf("expected stripped tool, got %v", outReq.Tools[0])
		}
		if outReq.ToolConfig != nil {
			t.Fatalf("expected nil ToolConfig for image family, got %v", outReq.ToolConfig)
		}
	})

	t.Run("pro-image keeps only googleSearch", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3-pro-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{GoogleMaps: map[string]any{}},
			},
		}
		outReq := st.BuildRESTRequest("gemini-3-pro-image", req, cfg)
		if len(outReq.Tools) != 1 || outReq.Tools[0].GoogleSearch == nil {
			t.Fatalf("expected exactly 1 googleSearch tool for pro-image, got %v", outReq.Tools)
		}
	})

	t.Run("lite-image (no search) clears all tools and ToolConfig", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-lite-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{GoogleMaps: map[string]any{}},
			},
			ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "AUTO"}},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-lite-image", req, cfg)
		if len(outReq.Tools) != 0 {
			t.Fatalf("expected 0 tools for lite-image, got %v", outReq.Tools)
		}
		if outReq.ToolConfig != nil {
			t.Fatalf("expected nil ToolConfig for lite-image, got %v", outReq.ToolConfig)
		}
	})
}

func TestImageStrategy_BuildRESTRequest_SearchFilter_Pipeline(t *testing.T) {
	cfg := &mockConfigProvider{}

	t.Run("flash-image googleSearch tool preserved, other tools stripped", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			Tools:    []Tool{{GoogleSearch: map[string]any{}}},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		if len(outReq.Tools) != 1 || outReq.Tools[0].GoogleSearch == nil {
			t.Fatalf("expected exactly 1 googleSearch tool, got %v", outReq.Tools)
		}
	})

	t.Run("lite-image googleSearch tool cleared", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-lite-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			Tools:    []Tool{{GoogleSearch: map[string]any{}}},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-lite-image", req, cfg)
		if len(outReq.Tools) != 0 {
			t.Fatalf("expected 0 tools for lite-image, got %v", outReq.Tools)
		}
	})

	t.Run("flash-image empty tool filtered", func(t *testing.T) {
		st := &ImageStrategy{model: "gemini-3.1-flash-image"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			Tools:    []Tool{{}},
		}
		outReq := st.BuildRESTRequest("gemini-3.1-flash-image", req, cfg)
		if len(outReq.Tools) != 0 {
			t.Fatalf("expected 0 tools for empty input, got %v", outReq.Tools)
		}
	})
}

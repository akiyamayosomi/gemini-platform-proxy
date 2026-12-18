package transform

import "testing"

func TestTextStrategy_Enhance(t *testing.T) {
	cfg := &mockConfigProvider{defaultThinkingLevel: "中"}

	t.Run("2.5 pro - lowercase high level converted to budget", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-2.5-pro"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "high"},
			},
		}
		st.Enhance(req, cfg)
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingBudget == nil || *tc.ThinkingBudget != 32768 {
			t.Fatalf("expected 32768 budget, got %v", tc)
		}
		if tc.ThinkingLevel != "" {
			t.Errorf("expected empty thinkingLevel, got %q", tc.ThinkingLevel)
		}
	})

	t.Run("2.5 pro - explicit budget passthrough", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-2.5-pro"}
		budget := 8000
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingBudget: &budget, ThinkingLevel: "high"},
			},
		}
		st.Enhance(req, cfg)
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingBudget == nil || *tc.ThinkingBudget != 8000 {
			t.Fatalf("expected passthrough 8000 budget, got %v", tc)
		}
		if tc.ThinkingLevel != "" {
			t.Errorf("expected empty thinkingLevel, got %q", tc.ThinkingLevel)
		}
	})

	t.Run("3.6 flash - lowercase level to uppercase enum", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-3.6-flash"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "high"},
			},
		}
		st.Enhance(req, cfg)
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "HIGH" {
			t.Fatalf("expected ThinkingLevel HIGH, got %v", tc)
		}
		if tc.ThinkingBudget != nil {
			t.Errorf("expected nil thinkingBudget, got %v", tc.ThinkingBudget)
		}
	})

	t.Run("no client thinkingConfig - fallback to console default", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-3.6-flash"}
		req := &GeminiRequest{}
		st.Enhance(req, cfg)
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "MEDIUM" {
			t.Fatalf("expected console default MEDIUM, got %v", tc)
		}
	})

	t.Run("3.7 flash - console default MINIMAL downgrades to LOW", func(t *testing.T) {
		cfgMinimal := &mockConfigProvider{defaultThinkingLevel: "最低"}
		st := &TextStrategy{model: "gemini-3.7-flash"}
		req := &GeminiRequest{}
		st.Enhance(req, cfgMinimal)
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "LOW" {
			t.Fatalf("expected console default LOW after downgrade for 3.7-flash, got %v", tc)
		}
	})
}

func TestTextStrategy_ValidateAndBuildRESTRequest(t *testing.T) {
	cfg := &mockConfigProvider{defaultThinkingLevel: "中"}

	t.Run("3.7 flash - validate invalid level MINIMAL throws error", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-3.7-flash"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "MINIMAL"},
			},
		}
		if err := st.Validate(req); err == nil {
			t.Fatalf("expected validation error for MINIMAL on gemini-3.7-flash, got nil")
		}
	})

	t.Run("3.7 flash - validate valid level LOW passes", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-3.7-flash"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "LOW"},
			},
		}
		if err := st.Validate(req); err != nil {
			t.Fatalf("expected validation pass for LOW on gemini-3.7-flash, got %v", err)
		}
	})

	t.Run("BuildRESTRequest - parallel tool responses packed in single user turn", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-3.6-flash"}
		req := &GeminiRequest{
			Contents: []Content{
				{Role: "user", Parts: []Part{{Text: "call tool"}}},
				{Role: "user", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "fn1"}}}},
				{Role: "user", Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "fn2"}}}},
			},
		}
		out := st.BuildRESTRequest("gemini-3.6-flash", req, cfg)
		contents := out.Contents
		if len(contents) != 2 {
			t.Fatalf("expected 2 content turns, got %d", len(contents))
		}
		if len(contents[1].Parts) != 2 {
			t.Fatalf("expected 2 packed function responses in turn 2, got %d", len(contents[1].Parts))
		}
	})
}

func TestTextStrategy_BuildRESTRequest_DefaultInjectionWithThinkingConfig(t *testing.T) {
	// 回归：客户端带 thinkingConfig 时（Enhance early-return 场景）采样注入仍须生效
	cfg := &mockConfigProvider{}
	st := &TextStrategy{model: "gemini-2.5-flash"}
	req := &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		GenerationConfig: &GenerationConfig{
			ThinkingConfig: &ThinkingConfig{ThinkingBudget: intPtr(5000)},
		},
	}
	out := st.BuildRESTRequest("gemini-2.5-flash", req, cfg)
	gc := out.GenerationConfig
	if gc == nil || gc.Temperature == nil || *gc.Temperature != 1.0 {
		t.Fatalf("expected temperature 1.0 injected despite thinkingConfig, got %v", gc)
	}
	if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 65536 {
		t.Fatalf("expected maxOutputTokens 65536 injected, got %v", gc)
	}
	if gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingBudget == nil || *gc.ThinkingConfig.ThinkingBudget != 5000 {
		t.Fatalf("expected client thinkingConfig preserved, got %v", gc)
	}
}

func TestTextStrategy_BuildRESTRequest_SamplingByModel(t *testing.T) {
	cfg := &mockConfigProvider{}

	t.Run("3.7-flash forces temperature and topP nil", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-3.7-flash"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature: f64ptr(0.5),
				TopP:        f64ptr(0.7),
			},
		}
		out := st.BuildRESTRequest("gemini-3.7-flash", req, cfg)
		gc := out.GenerationConfig
		if gc.Temperature != nil || gc.TopP != nil {
			t.Fatalf("expected nil Temperature/TopP for gemini-3.7-flash, got %v", gc)
		}
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 65536 {
			t.Fatalf("expected maxOutputTokens 65536, got %v", gc)
		}
	})

	t.Run("3.6-flash and 3.5-flash-lite force nil sampling too", func(t *testing.T) {
		for _, model := range []string{"gemini-3.6-flash", "gemini-3.5-flash-lite"} {
			st := &TextStrategy{model: model}
			req := &GeminiRequest{
				Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
				GenerationConfig: &GenerationConfig{
					Temperature: f64ptr(0.5),
					TopP:        f64ptr(0.7),
				},
			}
			out := st.BuildRESTRequest(model, req, cfg)
			gc := out.GenerationConfig
			if gc.Temperature != nil || gc.TopP != nil {
				t.Fatalf("expected nil Temperature/TopP for %s, got %v", model, gc)
			}
			if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 65536 {
				t.Fatalf("expected maxOutputTokens 65536 for %s, got %v", model, gc)
			}
		}
	})

	t.Run("unknown text model forces nil sampling and injects 65536", func(t *testing.T) {
		st := &TextStrategy{model: "unknown-text-model"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature: f64ptr(0.5),
				TopP:        f64ptr(0.7),
			},
		}
		out := st.BuildRESTRequest("unknown-text-model", req, cfg)
		gc := out.GenerationConfig
		if gc.Temperature != nil || gc.TopP != nil {
			t.Fatalf("expected nil Temperature/TopP for unknown model, got %v", gc)
		}
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 65536 {
			t.Fatalf("expected maxOutputTokens 65536 for unknown model, got %v", gc)
		}
	})

	t.Run("2.5-pro injects defaults and preserves client maxOutputTokens without clamping", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-2.5-pro"}
		req := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature:     f64ptr(2.5),
				TopP:            f64ptr(1.2),
				MaxOutputTokens: intPtr(100000),
			},
		}
		out := st.BuildRESTRequest("gemini-2.5-pro", req, cfg)
		gc := out.GenerationConfig
		if gc.Temperature == nil || *gc.Temperature != 2.0 {
			t.Fatalf("expected temperature clamped 2.0, got %v", gc.Temperature)
		}
		if gc.TopP == nil || *gc.TopP != 1.0 {
			t.Fatalf("expected topP clamped 1.0, got %v", gc.TopP)
		}
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 100000 {
			t.Fatalf("expected client maxOutputTokens 100000 preserved without clamping, got %v", gc.MaxOutputTokens)
		}
	})

	t.Run("force_max_output_tokens overrides client values with model max", func(t *testing.T) {
		forceCfg := &mockConfigProvider{forceMax: true}
		for _, tc := range []struct {
			model       string
			clientValue int
			wantMax     int
			wantTemp    bool
		}{
			{model: "gemini-2.5-pro", clientValue: 1024, wantMax: 65536, wantTemp: true},
			{model: "gemini-2.5-pro", clientValue: 2000000, wantMax: 65536, wantTemp: true},
			{model: "gemini-4-argon", clientValue: 1024, wantMax: 1048576, wantTemp: false},
			{model: "gemini-4-argon", clientValue: 2000000, wantMax: 1048576, wantTemp: false},
			{model: "gemini-4-carbon", clientValue: 1024, wantMax: 1048576, wantTemp: false},
			{model: "gemini-4-neon", clientValue: 1024, wantMax: 1048576, wantTemp: false},
			{model: "gemini-4-hydrogen", clientValue: 2000000, wantMax: 1048576, wantTemp: false},
		} {
			st := &TextStrategy{model: tc.model}
			req := &GeminiRequest{
				Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
				GenerationConfig: &GenerationConfig{
					MaxOutputTokens: intPtr(tc.clientValue),
				},
			}
			out := st.BuildRESTRequest(tc.model, req, forceCfg)
			gc := out.GenerationConfig
			if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != tc.wantMax {
				t.Fatalf("%s (client=%d): expected forced maxOutputTokens %d, got %v", tc.model, tc.clientValue, tc.wantMax, gc.MaxOutputTokens)
			}
			if tc.wantTemp && (gc.Temperature == nil || *gc.Temperature != 1.0) {
				t.Fatalf("%s: expected temperature still injected, got %v", tc.model, gc.Temperature)
			}
			if *req.GenerationConfig.MaxOutputTokens != tc.clientValue {
				t.Fatalf("%s: shared request MaxOutputTokens mutated", tc.model)
			}
		}
	})
}

func TestTextSpecFor_All15Models(t *testing.T) {
	cases := []struct {
		model     string
		wantMax   int
		mechanism ThinkingMechanism
		levels    []string
		maxBudget int
	}{
		{"gemini-2.5-flash-lite", 65536, ThinkingBudget, nil, 24576},
		{"gemini-2.5-flash", 65536, ThinkingBudget, nil, 24576},
		{"gemini-2.5-pro", 65536, ThinkingBudget, nil, 32768},
		{"gemini-3-flash-preview", 65536, ThinkingLevel, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.1-flash-lite", 65536, ThinkingLevel, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.1-pro-preview", 65536, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.5-flash-lite", 65536, ThinkingLevel, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.5-flash", 65536, ThinkingLevel, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.6-flash", 65536, ThinkingLevel, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.7-flash", 65536, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-3.8-flash", 65536, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-4-argon", 1048576, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-4-carbon", 1048576, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
		{"gemini-4-hydrogen", 1048576, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH", "XHIGH"}, 0},
		{"gemini-4-neon", 1048576, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH", "XHIGH"}, 0},
		{"publishers/google/models/gemini-4-carbon@001", 1048576, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
		{"models/gemini-3.8-flash", 65536, ThinkingLevel, []string{"LOW", "MEDIUM", "HIGH"}, 0},
	}

	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			spec := TextSpecFor(tc.model)
			if spec.MaxOutputTokens != tc.wantMax {
				t.Fatalf("MaxOutputTokens = %d, want %d", spec.MaxOutputTokens, tc.wantMax)
			}
			if spec.Mechanism != tc.mechanism {
				t.Fatalf("Mechanism = %v, want %v", spec.Mechanism, tc.mechanism)
			}
			if spec.MaxBudget != tc.maxBudget {
				t.Fatalf("MaxBudget = %d, want %d", spec.MaxBudget, tc.maxBudget)
			}
			if len(spec.AllowedLevels) != len(tc.levels) {
				t.Fatalf("AllowedLevels = %v, want %v", spec.AllowedLevels, tc.levels)
			}
			for _, lvl := range tc.levels {
				if !spec.AllowedLevels[lvl] {
					t.Fatalf("missing allowed level %s in %v", lvl, spec.AllowedLevels)
				}
			}
		})
	}
}

package transform

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestUnsupportedThinkingPolicy_XHighAndModelSpecs(t *testing.T) {
	// 允许 XHIGH 的模型必须通过校验；不含 XHIGH 的模型不得硬跳过校验。
	for _, model := range []string{"gemini-4-hydrogen", "gemini-4-neon", "gemini-helium"} {
		if err := ValidateExplicitThinkingLevel(model, "XHIGH"); err != nil {
			t.Errorf("%s 应支持 URL 思考等级 XHIGH: %v", model, err)
		}
		st := SharedModelFamilyRouter().For(model)
		req := &GeminiRequest{GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{ThinkingLevel: "xhigh"}}}
		st.Enhance(req, &mockConfigProvider{})
		if err := st.Validate(req); err != nil {
			t.Errorf("%s 应支持请求体 XHIGH: %v", model, err)
		}
		if req.GenerationConfig.ThinkingConfig == nil || req.GenerationConfig.ThinkingConfig.ThinkingLevel != "XHIGH" {
			t.Errorf("%s 规范化后应为 XHIGH: %+v", model, req.GenerationConfig.ThinkingConfig)
		}
	}

	for _, model := range []string{"gemini-4-argon", "gemini-4-carbon", "gemini-3.8-flash", "gemini-2.5-pro", "gemini-3.1-flash-image", "gemini-3.1-flash-tts-preview"} {
		if err := ValidateExplicitThinkingLevel(model, "XHIGH"); err == nil {
			t.Errorf("%s 不支持 XHIGH，ValidateExplicitThinkingLevel 应返回错误", model)
		}
		st := SharedModelFamilyRouter().For(model)
		req := &GeminiRequest{GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH"}}}
		st.Enhance(req, &mockConfigProvider{unsupportedThinkingPolicy: config.UnsupportedThinkingError})
		if err := st.Validate(req); err == nil {
			t.Errorf("%s 在 error 策略下应对 XHIGH 报错", model)
		}
	}
}

func TestUnsupportedThinkingPolicy_ThreeModesAndIncludeThoughts(t *testing.T) {
	incTrue := true

	t.Run("default policy recalculates using effective default level and preserves includeThoughts", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-4-argon"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH", IncludeThoughts: &incTrue},
			},
		}
		st.Enhance(req, &mockConfigProvider{
			defaultThinkingLevel:      "中",
			unsupportedThinkingPolicy: config.UnsupportedThinkingDefault,
		})
		if err := st.Validate(req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "MEDIUM" || tc.IncludeThoughts == nil || !*tc.IncludeThoughts {
			t.Fatalf("expected MEDIUM with includeThoughts=true, got %+v", tc)
		}
	})

	t.Run("default policy with auto default strips strength and keeps includeThoughts on level model", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-4-argon"}
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH", IncludeThoughts: &incTrue},
			},
		}
		st.Enhance(req, &mockConfigProvider{
			defaultThinkingLevel:      "自动",
			unsupportedThinkingPolicy: config.UnsupportedThinkingDefault,
		})
		if err := st.Validate(req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "" || tc.ThinkingBudget != nil || tc.IncludeThoughts == nil || !*tc.IncludeThoughts {
			t.Fatalf("expected only includeThoughts=true, got %+v", tc)
		}
	})

	t.Run("remove policy removes strength without re-injecting default", func(t *testing.T) {
		st := &TextStrategy{model: "gemini-4-argon"}
		reqNoInc := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH"},
			},
		}
		st.Enhance(reqNoInc, &mockConfigProvider{
			defaultThinkingLevel:      "高",
			unsupportedThinkingPolicy: config.UnsupportedThinkingRemove,
		})
		if err := st.Validate(reqNoInc); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if reqNoInc.GenerationConfig.ThinkingConfig != nil {
			t.Fatalf("expected nil thinkingConfig when no includeThoughts, got %+v", reqNoInc.GenerationConfig.ThinkingConfig)
		}

		reqWithInc := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH", IncludeThoughts: &incTrue},
			},
		}
		st.Enhance(reqWithInc, &mockConfigProvider{
			defaultThinkingLevel:      "高",
			unsupportedThinkingPolicy: config.UnsupportedThinkingRemove,
		})
		tc := reqWithInc.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingLevel != "" || tc.ThinkingBudget != nil || tc.IncludeThoughts == nil || !*tc.IncludeThoughts {
			t.Fatalf("expected strength stripped and includeThoughts kept, got %+v", tc)
		}
	})

	t.Run("URL thinking has highest priority over body and force_override_thinking", func(t *testing.T) {
		base := &TextStrategy{model: "gemini-4-argon"}
		pol := config.DefaultEffectiveRequestPolicy()
		pol.ForceOverrideThinking = true
		pol.DefaultThinkingLevel = "低"
		pol.UnsupportedThinkingPolicy = config.UnsupportedThinkingError
		cfg := &mockConfigProvider{policyOverride: &pol}

		// URL 合法 HIGH 压过 body 非法 XHIGH 与 force_override_thinking=低
		req := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH", IncludeThoughts: &incTrue},
			},
		}
		s := ThinkingOverrideStrategy{ModelStrategy: base, Level: "HIGH"}
		s.Enhance(req, cfg)
		if err := s.Validate(req); err != nil {
			t.Fatalf("URL HIGH 应覆盖 body XHIGH 并通过校验: %v", err)
		}
		if got := req.GenerationConfig.ThinkingConfig; got == nil || got.ThinkingLevel != "HIGH" || got.IncludeThoughts == nil || !*got.IncludeThoughts {
			t.Fatalf("expected URL HIGH with includeThoughts=true, got %+v", got)
		}

		// URL 非法 XHIGH 压过 body 合法 LOW，再按 remove 策略移除强度（不回落 body LOW 也不填默认）
		pol.UnsupportedThinkingPolicy = config.UnsupportedThinkingRemove
		req2 := &GeminiRequest{
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "LOW", IncludeThoughts: &incTrue},
			},
		}
		s2 := ThinkingOverrideStrategy{ModelStrategy: base, Level: "XHIGH"}
		s2.Enhance(req2, cfg)
		if err := s2.Validate(req2); err != nil {
			t.Fatalf("remove 策略应放行不支持的 URL XHIGH: %v", err)
		}
		if got := req2.GenerationConfig.ThinkingConfig; got == nil || got.ThinkingLevel != "" || got.IncludeThoughts == nil || !*got.IncludeThoughts {
			t.Fatalf("URL XHIGH + remove 应移除强度仅保留 includeThoughts，实得 %+v", got)
		}
	})
}

func TestMixedToolsPolicy_AllFourModes(t *testing.T) {
	makeMixedReq := func() *GeminiRequest {
		return &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "hello"}}}},
			Tools: []Tool{
				{GoogleSearch: GoogleSearch{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "get_weather"}}},
			},
			ToolConfig: &ToolConfig{
				FunctionCallingConfig: &FunctionCallingConfig{
					Mode:                        "AUTO",
					StreamFunctionCallArguments: true,
				},
			},
			ForcedToolName: "vertex_emit_test",
			ForcedToolMode: config.ForcedModeRequired,
			ToolAudit:      &ToolTransportAudit{Enabled: true},
		}
	}

	t.Run("disable_stream_args keeps both and clears streamFunctionCallArguments", func(t *testing.T) {
		req := makeMixedReq()
		if err := ApplyMixedToolsPolicy(req, config.MixedToolsDisableStreamArgs); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !HasBuiltinTool(req.Tools) || !HasExternalTool(req.Tools) {
			t.Fatalf("disable_stream_args 应保留双侧工具: %+v", req.Tools)
		}
		if req.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatal("disable_stream_args 应关闭 streamFunctionCallArguments")
		}
	})

	t.Run("error rejects mixed tools", func(t *testing.T) {
		req := makeMixedReq()
		if err := ApplyMixedToolsPolicy(req, config.MixedToolsError); err == nil {
			t.Fatal("error 策略应拒绝混合工具")
		}
	})

	t.Run("strip_builtin removes builtin and restores streamFunctionCallArguments when only forced tool remains", func(t *testing.T) {
		req := &GeminiRequest{
			Contents:          []Content{{Role: "user", Parts: []Part{{Text: "hello"}}}},
			Tools:             []Tool{{GoogleSearch: GoogleSearch{}}},
			GoogleSearchAlias: true,
			ForcedToolName:    "vertex_emit_test",
			ForcedToolMode:    config.ForcedModeRequired,
			ToolAudit:         &ToolTransportAudit{Enabled: true},
		}
		if err := ApplyMixedToolsPolicy(req, config.MixedToolsStripBuiltin); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if HasBuiltinTool(req.Tools) || req.GoogleSearchAlias {
			t.Fatalf("strip_builtin 应移除内置工具及 GoogleSearchAlias: tools=%+v alias=%v", req.Tools, req.GoogleSearchAlias)
		}
		out := (&TextStrategy{model: "gemini-4-argon"}).BuildRESTRequest("gemini-4-argon", req, &mockConfigProvider{})
		if out.ToolConfig == nil || out.ToolConfig.FunctionCallingConfig == nil || !out.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatalf("仅剩抗截断合成工具时应恢复 streamFunctionCallArguments=true, got %+v", out.ToolConfig)
		}
	})

	t.Run("strip_external removes external tools and disables anti-truncate injection and unwrap", func(t *testing.T) {
		req := makeMixedReq()
		if err := ApplyMixedToolsPolicy(req, config.MixedToolsStripExternal); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if HasExternalTool(req.Tools) || !HasBuiltinTool(req.Tools) {
			t.Fatalf("strip_external 应仅保留内置工具: %+v", req.Tools)
		}
		if req.ToolConfig != nil {
			t.Fatalf("strip_external 应移除冲突 functionCallingConfig: %+v", req.ToolConfig)
		}
		if req.ForcedToolName != "" || req.ForcedToolMode != "" || req.ToolAudit.Enabled {
			t.Fatalf("strip_external 必须清除抗截断合成工具状态: name=%q mode=%q audit=%+v", req.ForcedToolName, req.ForcedToolMode, req.ToolAudit)
		}
		out := (&TextStrategy{model: "gemini-4-argon"}).BuildRESTRequest("gemini-4-argon", req, &mockConfigProvider{})
		if len(out.Contents) != 1 {
			t.Fatalf("抗截断被剥离后不得追加控制提示词，contents=%+v", out.Contents)
		}
		if HasExternalTool(out.Tools) {
			t.Fatalf("抗截断被剥离后不得注入合成工具，tools=%+v", out.Tools)
		}
	})
}

func TestAntiTruncateOtherToolsPolicy_AllFourModes(t *testing.T) {
	t.Run("non-search anti-truncate treats any non-empty tool as other tool", func(t *testing.T) {
		reqCoexist := &GeminiRequest{Tools: []Tool{{GoogleSearch: GoogleSearch{}}}}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqCoexist, false, config.AntiTruncateOtherToolsCoexist); err != nil || skip || len(reqCoexist.Tools) != 1 {
			t.Fatalf("coexist 不应报错、跳过或删工具: skip=%v err=%v tools=%+v", skip, err, reqCoexist.Tools)
		}

		reqSkip := &GeminiRequest{Tools: []Tool{{GoogleSearch: GoogleSearch{}}}}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqSkip, false, config.AntiTruncateOtherToolsSkipInject); err != nil || !skip || len(reqSkip.Tools) != 1 {
			t.Fatalf("skip_inject 应跳过注入并保留原工具: skip=%v err=%v tools=%+v", skip, err, reqSkip.Tools)
		}

		reqStrip := &GeminiRequest{
			Tools:      []Tool{{GoogleSearch: GoogleSearch{}}, {FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}}},
			ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "AUTO"}},
		}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqStrip, false, config.AntiTruncateOtherToolsStripOther); err != nil || skip || len(reqStrip.Tools) != 0 || reqStrip.ToolConfig != nil {
			t.Fatalf("strip_other 对 -抗截断应清空所有工具与冲突 toolConfig: skip=%v err=%v tools=%+v tc=%+v", skip, err, reqStrip.Tools, reqStrip.ToolConfig)
		}

		reqErr := &GeminiRequest{Tools: []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}}}}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqErr, false, config.AntiTruncateOtherToolsError); err == nil || skip {
			t.Fatalf("error 策略遇其它工具应直接报错: skip=%v err=%v", skip, err)
		}

		reqErrNoTool := &GeminiRequest{}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqErrNoTool, false, config.AntiTruncateOtherToolsError); err != nil || skip {
			t.Fatalf("error 策略无其它工具时不应报错: skip=%v err=%v", skip, err)
		}

		reqUnadjusted := &GeminiRequest{Unadjusted: true, Tools: []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}}}}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqUnadjusted, false, config.AntiTruncateOtherToolsError); err != nil || skip {
			t.Fatalf("/express/no 不应被 error 策略拦截: skip=%v err=%v", skip, err)
		}
	})

	t.Run("search anti-truncate ignores googleSearch and strips/rejects only non-search tools", func(t *testing.T) {
		reqOnlySearch := &GeminiRequest{Tools: []Tool{{GoogleSearch: map[string]any{}}}}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqOnlySearch, true, config.AntiTruncateOtherToolsSkipInject); err != nil || skip {
			t.Fatalf("-抗截断与搜索 仅含 googleSearch 时不应视为其它工具: skip=%v err=%v", skip, err)
		}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqOnlySearch, true, config.AntiTruncateOtherToolsError); err != nil || skip {
			t.Fatalf("-抗截断与搜索 仅含 googleSearch 时 error 策略不应报错: skip=%v err=%v", skip, err)
		}

		reqMixedSkip := &GeminiRequest{
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}},
			},
		}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqMixedSkip, true, config.AntiTruncateOtherToolsSkipInject); err != nil || !skip || len(reqMixedSkip.Tools) != 2 {
			t.Fatalf("skip_inject 应跳过注入但保留原工具以便 preparePublicSearch 报冲突: skip=%v err=%v tools=%+v", skip, err, reqMixedSkip.Tools)
		}

		reqMixedErr := &GeminiRequest{
			Tools: []Tool{
				{GoogleSearch: map[string]any{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}},
			},
		}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqMixedErr, true, config.AntiTruncateOtherToolsError); err == nil || skip {
			t.Fatalf("-抗截断与搜索 含其它工具时 error 策略应直接报错: skip=%v err=%v", skip, err)
		}

		reqMixedStrip := &GeminiRequest{
			Tools: []Tool{
				{GoogleSearch: map[string]any{"dynamic": true}, GoogleMaps: GoogleMaps{}},
				{FunctionDeclarations: []FunctionDeclaration{{Name: "fn"}}},
			},
			ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "ANY"}},
		}
		if skip, err := ApplyAntiTruncateOtherToolsPolicy(reqMixedStrip, true, config.AntiTruncateOtherToolsStripOther); err != nil || skip {
			t.Fatalf("strip_other 不应报错或跳过注入: skip=%v err=%v", skip, err)
		}
		if len(reqMixedStrip.Tools) != 1 || reqMixedStrip.Tools[0].GoogleSearch == nil || reqMixedStrip.Tools[0].GoogleMaps != nil || len(reqMixedStrip.Tools[0].FunctionDeclarations) != 0 || reqMixedStrip.ToolConfig != nil {
			t.Fatalf("-抗截断与搜索 strip_other 应仅保留 googleSearch 并清 toolConfig: tools=%+v tc=%+v", reqMixedStrip.Tools, reqMixedStrip.ToolConfig)
		}
	})
}

func TestInjectStreamToolArgs_PolicyMatrix(t *testing.T) {
	externalOnlyReq := func() *GeminiRequest {
		return &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "天气"}}}},
			Tools: []Tool{{
				FunctionDeclarations: []FunctionDeclaration{{
					Name:        "get_weather",
					Description: "获取天气",
					Parameters:  map[string]any{"type": "object"},
				}},
			}},
		}
	}

	t.Run("disabled keeps legacy behavior (external tool off, pure anti-truncate on)", func(t *testing.T) {
		cfg := &mockConfigProvider{injectStreamToolArgs: false}
		st := &TextStrategy{model: "gemini-4-argon"}

		req := externalOnlyReq()
		req.ToolConfig = &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "AUTO", StreamFunctionCallArguments: true}}
		if ShouldStreamToolArguments("gemini-4-argon", req, cfg) {
			t.Fatal("开关关闭时普通外部工具不应启用 ShouldStreamToolArguments")
		}
		out := st.BuildRESTRequest("gemini-4-argon", req, cfg)
		if out.ToolConfig == nil || out.ToolConfig.FunctionCallingConfig == nil || out.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatalf("开关关闭时普通外部工具必须保持 streamFunctionCallArguments=false: %+v", out.ToolConfig)
		}

		antiReq := &GeminiRequest{
			Contents:       []Content{{Role: "user", Parts: []Part{{Text: "你好"}}}},
			ForcedToolName: "vertex_emit_only",
			ForcedToolMode: config.ForcedModeRequired,
		}
		if !ShouldStreamToolArguments("gemini-4-argon", antiReq, cfg) {
			t.Fatal("开关关闭时纯抗截断合成工具仍应启用流式工具参数")
		}
		antiOut := st.BuildRESTRequest("gemini-4-argon", antiReq, cfg)
		if antiOut.ToolConfig == nil || antiOut.ToolConfig.FunctionCallingConfig == nil || !antiOut.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatalf("纯抗截断合成工具应开启 streamFunctionCallArguments=true: %+v", antiOut.ToolConfig)
		}
	})

	t.Run("enabled injects only for pure external tools on supported text models and never mutates input", func(t *testing.T) {
		cfg := &mockConfigProvider{injectStreamToolArgs: true}
		st := &TextStrategy{model: "gemini-4-argon"}

		// 1. 纯外部函数工具 + 支持流式参数模型 -> 注入 true，且不污染输入 req
		req := externalOnlyReq()
		if !ShouldStreamToolArguments("gemini-4-argon", req, cfg) {
			t.Fatal("开启开关且纯外部工具在 gemini-4-argon 上应启用流式工具参数")
		}
		out := st.BuildRESTRequest("gemini-4-argon", req, cfg)
		if out.ToolConfig == nil || out.ToolConfig.FunctionCallingConfig == nil || !out.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatalf("应注入 streamFunctionCallArguments=true: %+v", out.ToolConfig)
		}
		if req.ToolConfig != nil {
			t.Fatal("BuildRESTRequest 不得原地污染输入 req.ToolConfig")
		}

		// 保留客户端既有 FunctionCallingConfig 字段且不污染输入指针
		origTC := &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "ANY", AllowedFunctionNames: []string{"get_weather"}}}
		reqWithTC := externalOnlyReq()
		reqWithTC.ToolConfig = origTC
		outWithTC := st.BuildRESTRequest("gemini-4-argon", reqWithTC, cfg)
		if !outWithTC.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments ||
			outWithTC.ToolConfig.FunctionCallingConfig.Mode != "ANY" ||
			len(outWithTC.ToolConfig.FunctionCallingConfig.AllowedFunctionNames) != 1 {
			t.Fatalf("注入时应保留原 mode 与 allowedFunctionNames: %+v", outWithTC.ToolConfig.FunctionCallingConfig)
		}
		if origTC.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatal("不得修改调用方原始 ToolConfig 指针")
		}

		// 2. 客户端外部函数 + 抗截断合成工具（无 Google 原生工具）-> 注入 true
		antiWithClientFn := externalOnlyReq()
		antiWithClientFn.ForcedToolName = "vertex_emit_coexist"
		antiWithClientFn.ForcedToolMode = config.ForcedModeRequired
		outAntiClient := st.BuildRESTRequest("gemini-4-argon", antiWithClientFn, cfg)
		if !outAntiClient.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Fatalf("纯外部函数 + 抗截断合成工具在开启开关后应注入 streamFunctionCallArguments=true")
		}

		// 3. 无外部工具（无 tools 或仅 googleSearch）-> 绝不注入 true
		for name, r := range map[string]*GeminiRequest{
			"no_tools": {Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}}},
			"only_google_search": {
				Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
				Tools:    []Tool{{GoogleSearch: GoogleSearch{}}},
			},
			"mixed_builtin_and_external": {
				Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
				Tools: []Tool{
					{GoogleSearch: GoogleSearch{}},
					{FunctionDeclarations: []FunctionDeclaration{{Name: "get_weather"}}},
				},
			},
			"google_search_alias": {
				Contents:          []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
				GoogleSearchAlias: true,
				Tools:             []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "get_weather"}}}},
			},
			"unadjusted_express_no": {
				Unadjusted: true,
				Contents:   []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
				Tools:      []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "get_weather"}}}},
			},
		} {
			if ShouldStreamToolArguments("gemini-4-argon", r, cfg) {
				t.Errorf("%s 不应启用 ShouldStreamToolArguments", name)
			}
			res := st.BuildRESTRequest("gemini-4-argon", r, cfg)
			if res.ToolConfig != nil && res.ToolConfig.FunctionCallingConfig != nil && res.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
				t.Errorf("%s 绝不能注入 streamFunctionCallArguments=true: %+v", name, res.ToolConfig)
			}
		}

		// 4. 不支持 supports_argument_stream 的文本模型（gemini-2.5-flash / gemini-3.1-flash-lite）-> 绝不注入 true
		for _, unsupportedModel := range []string{"gemini-2.5-flash", "gemini-3.1-flash-lite"} {
			r := externalOnlyReq()
			if ShouldStreamToolArguments(unsupportedModel, r, cfg) {
				t.Errorf("%s 不支持流式工具参数，不应返回 true", unsupportedModel)
			}
			res := (&TextStrategy{model: unsupportedModel}).BuildRESTRequest(unsupportedModel, r, cfg)
			if res.ToolConfig != nil && res.ToolConfig.FunctionCallingConfig != nil && res.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
				t.Errorf("%s 绝不能注入 streamFunctionCallArguments=true", unsupportedModel)
			}
		}
	})
}

func TestOpenAIStreamChunk_PartialArgsClientTools(t *testing.T) {
	t.Run("streams nested partialArgs increments, ignores trailing snapshot, and closes valid JSON on STOP", func(t *testing.T) {
		reg := NewOpenAIToolCallRegistry()
		frames := []string{
			`{"candidates":[{"content":{"role":"model","parts":[{"thoughtSignature":"sig-tool-1","functionCall":{"name":"get_weather","id":"call-w1","partialArgs":[{"jsonPath":"$.city","stringValue":"San ","willContinue":true}],"willContinue":true}}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"partialArgs":[{"stringValue":"Francisco\"中\n文","willContinue":false},{"jsonPath":"$.days","numberValue":3},{"jsonPath":"$.detailed","boolValue":true},{"jsonPath":"$.note","nullValue":"NULL_VALUE"}],"willContinue":true}}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$.filters.unit","stringValue":"celsius","willContinue":false},{"jsonPath":"$.tags[0]","stringValue":"warm","willContinue":true},{"stringValue":"-day","willContinue":false},{"jsonPath":"$.tags[1]","stringValue":"clear","willContinue":false}],"willContinue":true}}]}}]}`,
			// 尾帧同时附带完整 args 快照，不得重复拼入 arguments。
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"args":{"city":"San Francisco\"中\n文","days":3,"detailed":true,"note":null,"filters":{"unit":"celsius"},"tags":["warm-day","clear"]},"willContinue":false}}]},"finishReason":"STOP"}]}`,
		}

		type accCall struct {
			id   string
			name string
			args strings.Builder
			sig  string
		}
		acc := map[int]*accCall{}
		first := true
		emittedDeltas := 0

		for i, raw := range frames {
			var chunk GeminiChunk
			if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
				t.Fatalf("frame %d unmarshal: %v", i, err)
			}
			out := reg.StreamChunk(&chunk, "gemini-4-argon", "chatcmpl-p1", 100, first)
			if out == nil {
				t.Fatalf("frame %d unexpected nil chunk", i)
			}
			first = false
			for _, tc := range out.Choices[0].Delta.ToolCalls {
				if tc.Index == nil {
					t.Fatalf("frame %d tool_call missing index: %+v", i, tc)
				}
				idx := *tc.Index
				a := acc[idx]
				if a == nil {
					a = &accCall{}
					acc[idx] = a
				}
				if i > 0 && tc.Function.Name != "" {
					t.Fatalf("frame %d 续帧不应重复输出 function.name，避免客户端拼接成双倍函数名: %+v", i, tc)
				}
				if tc.ID != "" {
					a.id += tc.ID
				}
				if tc.Function.Name != "" {
					a.name += tc.Function.Name
				}
				if tc.ExtraContent != nil && tc.ExtraContent.Google != nil {
					a.sig = tc.ExtraContent.Google.ThoughtSignature
				}
				if tc.Function.Arguments != "" {
					emittedDeltas++
					a.args.WriteString(tc.Function.Arguments)
				}
			}
		}

		if emittedDeltas < 3 {
			t.Fatalf("应分多帧增量发送 arguments，实际增量帧数=%d", emittedDeltas)
		}
		call0 := acc[0]
		if call0 == nil || call0.name != "get_weather" || !strings.HasPrefix(call0.id, "vtx4.") || call0.sig != "sig-tool-1" {
			t.Fatalf("工具调用元信息异常: %+v", call0)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(call0.args.String()), &parsed); err != nil {
			t.Fatalf("拼接后的 arguments 必须为合法 JSON: %v (raw=%s)", err, call0.args.String())
		}
		if parsed["city"] != "San Francisco\"中\n文" || parsed["days"] != float64(3) || parsed["detailed"] != true || parsed["note"] != nil {
			t.Fatalf("顶层参数还原不符: %+v", parsed)
		}
		filters, _ := parsed["filters"].(map[string]any)
		tags, _ := parsed["tags"].([]any)
		if filters["unit"] != "celsius" || len(tags) != 2 || tags[0] != "warm-day" || tags[1] != "clear" {
			t.Fatalf("嵌套对象或数组参数还原不符: filters=%+v tags=%+v", filters, tags)
		}
	})

	t.Run("zero-arg streamed tool and consecutive parallel calls produce independent valid JSON", func(t *testing.T) {
		reg := NewOpenAIToolCallRegistry()
		frames := []string{
			// 调用 1：无参数函数，仅发 name + willContinue:true，然后被下一个调用顶替或结束
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_time","id":"c1","willContinue":true}}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"willContinue":false}}]}}]}`,
			// 调用 2 & 3：无原生 ID 的连续同名流式调用，必须获得不同 index 与独立合法 JSON
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","partialArgs":[{"jsonPath":"$.q","stringValue":"alpha","willContinue":false}],"willContinue":false}}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","partialArgs":[{"jsonPath":"$.q","stringValue":"be"}]}}]}}]}`,
			`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"partialArgs":[{"stringValue":"ta"}]}}]},"finishReason":"STOP"}]}`,
		}

		names := map[int]string{}
		ids := map[int]string{}
		args := map[int]*strings.Builder{}
		for i, raw := range frames {
			var chunk GeminiChunk
			if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
				t.Fatal(i, err)
			}
			out := reg.StreamChunk(&chunk, "gemini-4-argon", "chatcmpl-p2", 100, i == 0)
			if out == nil {
				continue
			}
			for _, tc := range out.Choices[0].Delta.ToolCalls {
				idx := *tc.Index
				if tc.ID != "" {
					ids[idx] += tc.ID
				}
				if tc.Function.Name != "" {
					names[idx] += tc.Function.Name
				}
				if args[idx] == nil {
					args[idx] = &strings.Builder{}
				}
				args[idx].WriteString(tc.Function.Arguments)
			}
		}

		if len(args) != 3 {
			t.Fatalf("期望 3 个独立工具调用，实得 %d (names=%+v)", len(args), names)
		}
		if names[0] != "get_time" || args[0].String() != "{}" {
			t.Fatalf("无参流式调用应闭合为 {}，实得 name=%q args=%q", names[0], args[0].String())
		}
		if names[1] != "lookup" || args[1].String() != `{"q":"alpha"}` {
			t.Fatalf("调用 2 异常: name=%q args=%q", names[1], args[1].String())
		}
		if names[2] != "lookup" || args[2].String() != `{"q":"beta"}` || ids[1] == ids[2] {
			t.Fatalf("调用 3 异常或与调用 2 ID 冲突: id1=%q id2=%q name=%q args=%q", ids[1], ids[2], names[2], args[2].String())
		}
	})
}

func TestTakeoverModeTransformSwitches(t *testing.T) {
	t.Run("force_return_thoughts_gemini, ignore_client_sampling_params, strip_explicit_cache, force_convert_trailing_prefill", func(t *testing.T) {
		pol := config.DefaultEffectiveRequestPolicy()
		pol.TakeoverMode = true
		pol.ForceReturnThoughtsGemini = true
		pol.ForceOverrideThinking = true
		pol.DefaultThinkingLevel = "高"
		pol.IgnoreClientSamplingParams = true
		pol.StripExplicitCache = true
		pol.ForceConvertTrailingPrefill = true
		cfg := &mockConfigProvider{policyOverride: &pol}

		topK := 40.0
		freqPen := 0.5
		st := &TextStrategy{model: "gemini-2.5-pro"}
		req := &GeminiRequest{
			CachedContent: "cachedContents/expired-123",
			Contents: []Content{
				{Role: "user", Parts: []Part{{Text: "hi"}}},
				{Role: "model", Parts: []Part{{Text: "prefill"}}},
			},
			GenerationConfig: &GenerationConfig{
				Temperature:      f64ptr(0.1),
				TopP:             f64ptr(0.2),
				TopK:             &topK,
				FrequencyPenalty: &freqPen,
				ThinkingConfig:   &ThinkingConfig{ThinkingLevel: "LOW"},
			},
		}
		st.Enhance(req, cfg)
		if err := st.Validate(req); err != nil {
			t.Fatalf("validate failed: %v", err)
		}
		if req.CachedContent != "" {
			t.Fatalf("strip_explicit_cache 未生效: %q", req.CachedContent)
		}
		tc := req.GenerationConfig.ThinkingConfig
		if tc == nil || tc.ThinkingBudget == nil || *tc.ThinkingBudget != 32768 || tc.IncludeThoughts == nil || !*tc.IncludeThoughts {
			t.Fatalf("force_override_thinking + force_return_thoughts_gemini 未生效: %+v", tc)
		}

		out := st.BuildRESTRequest("gemini-2.5-pro", req, cfg)
		if out.GenerationConfig.Temperature == nil || *out.GenerationConfig.Temperature != 1.0 {
			t.Fatalf("ignore_client_sampling_params 应使用规格默认 temperature=1.0，实得 %v", out.GenerationConfig.Temperature)
		}
		if out.GenerationConfig.TopP == nil || *out.GenerationConfig.TopP != 0.95 {
			t.Fatalf("ignore_client_sampling_params 应使用规格默认 topP=0.95，实得 %v", out.GenerationConfig.TopP)
		}
		if out.GenerationConfig.TopK != nil || out.GenerationConfig.FrequencyPenalty != nil {
			t.Fatalf("ignore_client_sampling_params 应忽略 topK/penalty，实得 %+v", out.GenerationConfig)
		}
		// gemini-2.5-pro 默认不转末尾预填，开启 force_convert_trailing_prefill 后应转为 user 并合并或末尾为 user。
		if len(out.Contents) == 0 || out.Contents[len(out.Contents)-1].Role != "user" {
			t.Fatalf("force_convert_trailing_prefill 应将末尾 model 转为 user: %+v", out.Contents)
		}
	})
}

func TestOpenAIChatToGemini_ForceConvertTrailingSystem(t *testing.T) {
	polOff := config.DefaultEffectiveRequestPolicy()
	cfgOff := &mockConfigProvider{policyOverride: &polOff}

	polOn := config.DefaultEffectiveRequestPolicy()
	polOn.ForceConvertTrailingSystem = true
	cfgOn := &mockConfigProvider{policyOverride: &polOn}

	twoSystems := &OpenAIChatRequest{
		Model: "gemini-4-argon",
		Messages: []OpenAIMessage{
			{Role: "system", Content: "sys-first"},
			{Role: "system", Content: "sys-second"},
		},
	}

	t.Run("default off and nil cfg reject system-only messages with ErrEmptyMessages", func(t *testing.T) {
		if _, _, err := OpenAIChatToGemini(twoSystems, "gemini-4-argon", cfgOff); err != ErrEmptyMessages {
			t.Fatalf("默认关闭时全 system 消息应报 ErrEmptyMessages，实得 %v", err)
		}
		if _, _, err := OpenAIChatToGemini(twoSystems, "gemini-4-argon", nil); err != ErrEmptyMessages {
			t.Fatalf("cfg=nil (/express/no) 时全 system 消息应报 ErrEmptyMessages，实得 %v", err)
		}
	})

	t.Run("enabled converts trailing system to user while preserving leading systemInstruction", func(t *testing.T) {
		got, _, err := OpenAIChatToGemini(twoSystems, "gemini-4-argon", cfgOn)
		if err != nil {
			t.Fatalf("开启后全 system 消息应成功转换，实得 err=%v", err)
		}
		if got.SystemInstruction == nil || len(got.SystemInstruction.Parts) != 1 || got.SystemInstruction.Parts[0].Text != "sys-first" {
			t.Fatalf("首条 system 应保留在 SystemInstruction: %+v", got.SystemInstruction)
		}
		if len(got.Contents) != 1 || got.Contents[0].Role != "user" || len(got.Contents[0].Parts) != 1 || got.Contents[0].Parts[0].Text != "sys-second" {
			t.Fatalf("末尾 system 应转为 user 消息: %+v", got.Contents)
		}
	})

	t.Run("single system message converts to user without duplicating systemInstruction", func(t *testing.T) {
		req := &OpenAIChatRequest{
			Model:    "gemini-4-argon",
			Messages: []OpenAIMessage{{Role: "developer", Content: "only-dev"}},
		}
		got, _, err := OpenAIChatToGemini(req, "gemini-4-argon", cfgOn)
		if err != nil {
			t.Fatalf("单条 developer 转换失败: %v", err)
		}
		if got.SystemInstruction != nil {
			t.Fatalf("单条 system 转为 user 后不应重复写入 SystemInstruction: %+v", got.SystemInstruction)
		}
		if len(got.Contents) != 1 || got.Contents[0].Role != "user" || got.Contents[0].Parts[0].Text != "only-dev" {
			t.Fatalf("单条 developer 应转为 user: %+v", got.Contents)
		}
	})

	t.Run("trailing system after conversation stays at tail as user", func(t *testing.T) {
		req := &OpenAIChatRequest{
			Model: "gemini-4-argon",
			Messages: []OpenAIMessage{
				{Role: "system", Content: "head-sys"},
				{Role: "user", Content: "hello"},
				{Role: "assistant", Content: "hi"},
				{Role: "system", Content: "tail-instruction"},
				{Role: "system", Content: ""},
			},
		}
		got, _, err := OpenAIChatToGemini(req, "gemini-4-argon", cfgOn)
		if err != nil {
			t.Fatalf("转换失败: %v", err)
		}
		if got.SystemInstruction == nil || len(got.SystemInstruction.Parts) != 1 || got.SystemInstruction.Parts[0].Text != "head-sys" {
			t.Fatalf("头部 system 应保留在 SystemInstruction: %+v", got.SystemInstruction)
		}
		if len(got.Contents) != 3 || got.Contents[2].Role != "user" || got.Contents[2].Parts[0].Text != "tail-instruction" {
			t.Fatalf("末尾非空 system 应转为尾部 user: %+v", got.Contents)
		}
	})

	t.Run("trailing empty system after user does not convert leading system", func(t *testing.T) {
		req := &OpenAIChatRequest{
			Model: "gemini-4-argon",
			Messages: []OpenAIMessage{
				{Role: "system", Content: "head-sys"},
				{Role: "user", Content: "hello"},
				{Role: "system", Content: ""},
			},
		}
		got, _, err := OpenAIChatToGemini(req, "gemini-4-argon", cfgOn)
		if err != nil {
			t.Fatalf("转换失败: %v", err)
		}
		if got.SystemInstruction == nil || len(got.SystemInstruction.Parts) != 1 || got.SystemInstruction.Parts[0].Text != "head-sys" {
			t.Fatalf("不应误转前面的 head-sys: %+v", got.SystemInstruction)
		}
		if len(got.Contents) != 1 || got.Contents[0].Parts[0].Text != "hello" {
			t.Fatalf("Contents 应仅含原 user 消息: %+v", got.Contents)
		}
	})
}

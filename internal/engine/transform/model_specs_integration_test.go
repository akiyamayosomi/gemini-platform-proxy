package transform

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func setupTempModelsFile(t *testing.T) string {
	t.Helper()
	modelsPath := filepath.Join(t.TempDir(), "models.json")
	t.Setenv("GPP_MODELS", modelsPath)
	config.InvalidateModelsCache()
	t.Cleanup(func() {
		config.InvalidateModelsCache()
	})
	return modelsPath
}

func TestModelSpecsIntegration_TextHotReloadAndControls(t *testing.T) {
	setupTempModelsFile(t)
	const customModel = "gemini-custom-omega"

	// 1. 初始写入自定义文本模型规格：131072 输出、禁用温度、Level 思考、关闭地图双绑与末尾 prefill 改写、拒绝显式缓存。
	initialSpec := config.ModelSpec{
		Family:                 config.ModelFamilyText,
		InputTokenLimit:        1048576,
		MaxOutputTokens:        131072,
		AllowTemperature:       false,
		AllowTopP:              false,
		AllowTopK:              false,
		AllowPenalty:           false,
		ThinkingMechanism:      config.ThinkingMechanismLevel,
		AllowedLevels:          []string{"LOW", "HIGH"},
		AllowSearch:            true,
		SearchAutoBindMaps:     false,
		AllowCodeExec:          true,
		SupportsTools:          true,
		SupportsSystem:         true,
		NativeToolProtocol:     true,
		SupportsArgumentStream: false,
		ConvertTrailingPrefill: false,
		RejectExplicitCache:    true,
		ExpressAttemptWaitSec:  45,
	}
	if err := config.WriteModelsWithSpecs(
		[]string{"gemini-2.5-flash", customModel},
		map[string]string{},
		map[string]config.ModelSpec{customModel: initialSpec},
	); err != nil {
		t.Fatalf("WriteModelsWithSpecs initial failed: %v", err)
	}

	cfg := &mockConfigProvider{defaultThinkingLevel: "高"}
	st := SharedModelFamilyRouter().For(customModel)
	if st.Family() != FamilyText {
		t.Fatalf("expected FamilyText, got %v", st.Family())
	}

	spec := TextSpecFor(customModel)
	if spec.MaxOutputTokens != 131072 || spec.AllowTemperature || spec.SearchAutoBindMaps || spec.ConvertTrailingPrefill || !spec.RejectExplicitCache || spec.ExpressAttemptWaitSec != 45 || spec.SupportsArgumentStream {
		t.Fatalf("unexpected initial TextModelSpec: %+v", spec)
	}

	// 1a. Validate 拒绝显式 cachedContent（并包含模型名）；拒绝不在 AllowedLevels 里的 MEDIUM。
	if err := st.Validate(&GeminiRequest{CachedContent: "cachedContents/123"}); err == nil || !strings.Contains(err.Error(), customModel) {
		t.Fatalf("expected explicit cachedContent error containing %q, got %v", customModel, err)
	}
	if err := st.Validate(&GeminiRequest{
		GenerationConfig: &GenerationConfig{ThinkingConfig: &ThinkingConfig{ThinkingLevel: "MEDIUM"}},
	}); err == nil {
		t.Fatal("expected invalid thinking level MEDIUM to be rejected")
	}

	// 1b. REST 路径验证：
	// - maxOutputTokens 注入 131072
	// - allow_temperature=false 剥离客户端 temperature，DroppedParamsFor 返回 temperature
	// - search_auto_bind_maps=false 保留 googleSearch 并过滤空工具，不强行追加 googleMaps
	// - convert_trailing_prefill=false 不改写末尾纯文本 model 回合
	// - supports_argument_stream=false 不开启 StreamFunctionCallArguments
	req := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "hello"}}},
			{Role: "model", Parts: []Part{{Text: "prefill tail"}}},
		},
		Tools: []Tool{
			{GoogleSearch: &GoogleSearch{}},
			{},
		},
		GenerationConfig: &GenerationConfig{
			Temperature: f64ptr(0.8),
		},
		ForcedToolName: testForcedName,
		ForcedToolMode: config.ForcedModeRequired,
	}
	dropped := DroppedParamsFor(customModel, req)
	if len(dropped) != 1 || dropped[0] != "temperature" {
		t.Fatalf("expected dropped=[temperature], got %v", dropped)
	}
	restReq := st.BuildRESTRequest(customModel, req, cfg)
	if restReq.GenerationConfig.MaxOutputTokens == nil || *restReq.GenerationConfig.MaxOutputTokens != 131072 {
		t.Fatalf("expected maxOutputTokens=131072, got %v", restReq.GenerationConfig.MaxOutputTokens)
	}
	if restReq.GenerationConfig.Temperature != nil {
		t.Fatalf("expected temperature stripped when allow_temperature=false, got %v", *restReq.GenerationConfig.Temperature)
	}
	// Contents：末尾 prefill 保持 model（ForcedToolName 会追加控制 user 回合，但原 index 1 保持 model）
	if restReq.Contents[1].Role != "model" || restReq.Contents[1].Parts[0].Text != "prefill tail" {
		t.Fatalf("expected trailing prefill kept as model when convert_trailing_prefill=false, got %+v", restReq.Contents)
	}
	// Tools：空工具被过滤、保留 googleSearch 与 forced tool，但绝对不能追加 googleMaps
	hasGS, hasGM := false, false
	for _, tool := range restReq.Tools {
		if tool.GoogleSearch != nil {
			hasGS = true
		}
		if tool.GoogleMaps != nil {
			hasGM = true
		}
	}
	if !hasGS || hasGM {
		t.Fatalf("expected googleSearch kept without auto-bound googleMaps, got %+v", restReq.Tools)
	}
	if restReq.ToolConfig == nil || restReq.ToolConfig.FunctionCallingConfig == nil || restReq.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatalf("expected StreamFunctionCallArguments=false, got %+v", restReq.ToolConfig)
	}

	// 2. 运行时热更新同一自定义模型：
	// - max_output_tokens -> 262144
	// - allow_temperature -> true (max 1.5, default 0.7)
	// - thinking_mechanism -> budget (max 16384)
	// - search_auto_bind_maps -> true
	// - convert_trailing_prefill -> true
	// - supports_argument_stream -> true
	// - reject_explicit_cache -> false
	updatedSpec := initialSpec
	updatedSpec.MaxOutputTokens = 262144
	updatedSpec.AllowTemperature = true
	updatedSpec.MaxTemperature = 1.5
	updatedSpec.DefaultTemperature = f64ptr(0.7)
	updatedSpec.ThinkingMechanism = config.ThinkingMechanismBudget
	updatedSpec.MaxThinkingBudget = 16384
	updatedSpec.AllowedLevels = nil
	updatedSpec.SearchAutoBindMaps = true
	updatedSpec.ConvertTrailingPrefill = true
	updatedSpec.SupportsArgumentStream = true
	updatedSpec.RejectExplicitCache = false

	if err := config.WriteModelsWithSpecs(
		[]string{"gemini-2.5-flash", customModel},
		map[string]string{},
		map[string]config.ModelSpec{customModel: updatedSpec},
	); err != nil {
		t.Fatalf("WriteModelsWithSpecs update failed: %v", err)
	}

	// 验证热更新关闭 RejectExplicitCache 后允许传入 cachedContent
	if err := st.Validate(&GeminiRequest{CachedContent: "cachedContents/123"}); err != nil {
		t.Fatalf("expected cachedContent allowed after hot reload, got %v", err)
	}

	// 验证思考机制热切换为 Budget（高 -> 16384）
	tc := ResolveThinkingConfig("高", customModel)
	if tc == nil || tc.ThinkingBudget == nil || *tc.ThinkingBudget != 16384 || tc.ThinkingLevel != "" {
		t.Fatalf("expected budget=16384 after hot reload, got %+v", tc)
	}

	// 验证 REST 请求热更新生效：maxOutputTokens=262144、temperature clamp 到 1.5、双绑 googleMaps、prefill 转为 user、开启流式参数
	reqHot := &GeminiRequest{
		Contents: []Content{
			{Role: "user", Parts: []Part{{Text: "hello"}}},
			{Role: "model", Parts: []Part{{Text: "prefill tail"}}},
		},
		Tools: []Tool{{GoogleSearch: &GoogleSearch{}}},
		GenerationConfig: &GenerationConfig{
			Temperature: f64ptr(1.9),
		},
	}
	restHot := st.BuildRESTRequest(customModel, reqHot, cfg)
	if restHot.GenerationConfig.MaxOutputTokens == nil || *restHot.GenerationConfig.MaxOutputTokens != 262144 {
		t.Fatalf("expected hot-reloaded maxOutputTokens=262144, got %v", restHot.GenerationConfig.MaxOutputTokens)
	}
	if restHot.GenerationConfig.Temperature == nil || *restHot.GenerationConfig.Temperature != 1.5 {
		t.Fatalf("expected temperature clamped to 1.5, got %v", restHot.GenerationConfig.Temperature)
	}
	if restHot.Contents[len(restHot.Contents)-1].Role != "user" {
		t.Fatalf("expected trailing prefill converted to user after hot reload, got %+v", restHot.Contents)
	}
	hasGS, hasGM = false, false
	for _, tool := range restHot.Tools {
		if tool.GoogleSearch != nil {
			hasGS = true
		}
		if tool.GoogleMaps != nil {
			hasGM = true
		}
	}
	if !hasGS || !hasGM {
		t.Fatalf("expected googleSearch + googleMaps auto-bound after hot reload, got %+v", restHot.Tools)
	}
	// 验证纯合成强制工具下 supports_argument_stream=true 热生效
	forcedOnly := &GeminiRequest{
		Contents:       []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		ForcedToolName: testForcedName,
		ForcedToolMode: config.ForcedModeRequired,
	}
	restForced := st.BuildRESTRequest(customModel, forcedOnly, cfg)
	if restForced.ToolConfig == nil || restForced.ToolConfig.FunctionCallingConfig == nil || !restForced.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
		t.Fatalf("expected StreamFunctionCallArguments=true after hot reload, got %+v", restForced.ToolConfig)
	}

	// 验证内置 gemini-4-argon 显式缓存报错文案保持精确兼容
	argonSt := SharedModelFamilyRouter().For("gemini-4-argon")
	if err := argonSt.Validate(&GeminiRequest{CachedContent: "cachedContents/abc"}); err == nil || err.Error() != "gemini-4-argon does not support explicit cachedContent" {
		t.Fatalf("expected exact argon explicit cache message, got %v", err)
	}
}

func TestModelSpecsIntegration_CustomNonImageNamedImageAndAudioFamilies(t *testing.T) {
	setupTempModelsFile(t)
	const customPainter = "gemini-custom-painter"
	const customVoice = "gemini-custom-voice"

	specs := map[string]config.ModelSpec{
		customPainter: {
			Family:             config.ModelFamilyImage,
			InputTokenLimit:    1048576,
			MaxOutputTokens:    16384,
			AllowTemperature:   true,
			MaxTemperature:     1.5,
			DefaultTemperature: f64ptr(0.8),
			AllowTopP:          true,
			MaxTopP:            1.0,
			DefaultTopP:        f64ptr(0.9),
			ThinkingMechanism:  config.ThinkingMechanismLevel,
			AllowedLevels:      []string{"HIGH"},
			AllowSearch:        true,
			SearchWebAndImage:  true,
			SupportsSystem:     true,
			SupportedSizes:     []string{"1K", "4K"},
			SupportedRatios:    []string{"1:1", "16:9"},
			SupportedMimes:     []string{"image/png"},
			DefaultSize:        "1K",
			DefaultRatio:       "1:1",
			AllowAutoRatio:     false,
			HybridTextImage:    false,
		},
		customVoice: {
			Family:            config.ModelFamilyAudio,
			InputTokenLimit:   1048576,
			MaxOutputTokens:   65536,
			ThinkingMechanism: config.ThinkingMechanismNone,
		},
	}

	if err := config.WriteModelsWithSpecs(
		[]string{customPainter, customVoice},
		map[string]string{},
		specs,
	); err != nil {
		t.Fatalf("WriteModelsWithSpecs failed: %v", err)
	}

	// 非 image 命名模型通过 specs.family="image" 完整识别为图像家族
	if got := FamilyFor(customPainter); got != FamilyImage {
		t.Fatalf("FamilyFor(%q) = %v, want FamilyImage", customPainter, got)
	}
	if !IsImageModel(customPainter) {
		t.Fatalf("IsImageModel(%q) = false, want true", customPainter)
	}
	imgSpec := ImageSpecFor(customPainter)
	if imgSpec.MaxOutputTokens != 16384 || !imgSpec.SearchWebAndImage || imgSpec.HybridTextImage || !imgSpec.SupportsThinking || !imgSpec.SupportedSizes["4K"] || imgSpec.SupportedSizes["2K"] {
		t.Fatalf("unexpected custom ImageModelSpec: %+v", imgSpec)
	}

	// HybridTextImage=false 时，纯文本流式 Chunk 应被 ImageStrategy 拦截
	imgStrategy := SharedModelFamilyRouter().For(customPainter)
	if imgStrategy.Family() != FamilyImage {
		t.Fatalf("expected ImageStrategy, got %v", imgStrategy.Family())
	}
	textChunk := &GeminiChunk{
		Candidates: []*Candidate{{Content: &Content{Parts: []Part{{Text: "plain text"}}}}},
	}
	if imgStrategy.IsValidChunk(textChunk) {
		t.Fatal("expected plain text chunk rejected when hybrid_text_image=false")
	}

	// 热更新 hybrid_text_image=true 后，纯文本流式 Chunk 立即放行
	updatedPainter := specs[customPainter]
	updatedPainter.HybridTextImage = true
	specs[customPainter] = updatedPainter
	if err := config.WriteModelsWithSpecs([]string{customPainter, customVoice}, map[string]string{}, specs); err != nil {
		t.Fatalf("WriteModelsWithSpecs hot update failed: %v", err)
	}
	if !imgStrategy.IsValidChunk(textChunk) {
		t.Fatal("expected plain text chunk accepted after hot-reloading hybrid_text_image=true")
	}

	// 非 tts 命名模型通过 specs.family="audio" 完整识别为音频家族
	if got := FamilyFor(customVoice); got != FamilyAudio {
		t.Fatalf("FamilyFor(%q) = %v, want FamilyAudio", customVoice, got)
	}

	// 清空自定义 specs 后恢复默认推断行为
	if err := config.WriteModelsWithSpecs([]string{"gemini-2.5-flash"}, map[string]string{}, map[string]config.ModelSpec{}); err != nil {
		t.Fatalf("WriteModelsWithSpecs clear failed: %v", err)
	}
	if got := FamilyFor(customPainter); got != FamilyText {
		t.Fatalf("expected fallback FamilyText after clearing custom specs, got %v", got)
	}
	if IsImageModel(customPainter) {
		t.Fatalf("expected IsImageModel(%q)=false after clearing custom specs", customPainter)
	}
}

func TestModelSpecsIntegration_TextMaxTopPAndImageNilDefaults(t *testing.T) {
	setupTempModelsFile(t)
	const textModel = "gemini-custom-topp"
	const imgModel = "gemini-custom-nil-defaults-image"

	if err := config.WriteModelsWithSpecs(
		[]string{textModel, imgModel},
		map[string]string{},
		map[string]config.ModelSpec{
			textModel: {
				Family:            config.ModelFamilyText,
				MaxOutputTokens:   65536,
				AllowTemperature:  true,
				MaxTemperature:    1.5,
				AllowTopP:         true,
				MaxTopP:           0.9,
				DefaultTopP:       f64ptr(0.8),
				ThinkingMechanism: config.ThinkingMechanismNone,
			},
			imgModel: {
				Family:             config.ModelFamilyImage,
				MaxOutputTokens:    32768,
				AllowTemperature:   true,
				MaxTemperature:     1.2,
				DefaultTemperature: nil, // 显式留空：客户端未传时不注入
				AllowTopP:          true,
				MaxTopP:            0.85,
				DefaultTopP:        nil, // 显式留空：客户端未传时不注入
				ThinkingMechanism:  config.ThinkingMechanismNone,
				SupportedSizes:     []string{"1K"},
				SupportedRatios:    []string{"1:1"},
				SupportedMimes:     []string{"image/png"},
				DefaultSize:        "1K",
				DefaultRatio:       "1:1",
				HybridTextImage:    true,
			},
		},
	); err != nil {
		t.Fatalf("WriteModelsWithSpecs failed: %v", err)
	}

	cfg := &mockConfigProvider{}

	// 1. 文本模型 max_top_p=0.9 钳制生效，且客户端未传 temperature（DefaultTemperature==nil）时不注入
	textSpec := TextSpecFor(textModel)
	if textSpec.MaxTopP != 0.9 {
		t.Fatalf("TextSpecFor(%q).MaxTopP = %v, want 0.9", textModel, textSpec.MaxTopP)
	}
	textReq := &GeminiRequest{
		Contents:         []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		GenerationConfig: &GenerationConfig{TopP: f64ptr(0.95)},
	}
	textVars := SharedModelFamilyRouter().For(textModel).BuildRESTRequest(textModel, textReq, cfg)
	if textVars.GenerationConfig.TopP == nil || *textVars.GenerationConfig.TopP != 0.9 {
		t.Fatalf("expected text topP clamped to 0.9, got %v", textVars.GenerationConfig.TopP)
	}
	if textVars.GenerationConfig.Temperature != nil {
		t.Fatalf("expected nil temperature when DefaultTemperature is nil, got %v", *textVars.GenerationConfig.Temperature)
	}

	// 1b. 手工构造 MaxTopP<=0 的 TextModelSpec 时，applyTextSamplingParams 安全回退上限 1.0
	clampedFallback := applyTextSamplingParams(
		&GenerationConfig{TopP: f64ptr(1.2)},
		TextModelSpec{MaxOutputTokens: 65536, AllowTopP: true, MaxTopP: 0},
		cfg,
	)
	if clampedFallback.TopP == nil || *clampedFallback.TopP != 1.0 {
		t.Fatalf("expected topP fallback clamp to 1.0 when MaxTopP<=0, got %v", clampedFallback.TopP)
	}

	// 2. 图像模型开启 AllowTemperature/AllowTopP 但 Default* 为 nil：
	//    客户端未传时必须保持 nil，绝不错误注入 0.0
	imgSpec := ImageSpecFor(imgModel)
	if imgSpec.DefaultTemperature != nil || imgSpec.DefaultTopP != nil {
		t.Fatalf("expected nil image DefaultTemperature/DefaultTopP, got temp=%v topP=%v", imgSpec.DefaultTemperature, imgSpec.DefaultTopP)
	}
	imgSt := SharedModelFamilyRouter().For(imgModel)
	imgVarsNoSampling := imgSt.BuildRESTRequest(imgModel, &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
	}, cfg)
	if imgVarsNoSampling.GenerationConfig.Temperature != nil {
		t.Fatalf("expected nil image temperature when client omitted and DefaultTemperature==nil, got %v", *imgVarsNoSampling.GenerationConfig.Temperature)
	}
	if imgVarsNoSampling.GenerationConfig.TopP != nil {
		t.Fatalf("expected nil image topP when client omitted and DefaultTopP==nil, got %v", *imgVarsNoSampling.GenerationConfig.TopP)
	}

	// 2b. 客户端显式传入越界值时，按自定义 max_temperature=1.2 与 max_top_p=0.85 钳制
	imgVarsWithSampling := imgSt.BuildRESTRequest(imgModel, &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
		GenerationConfig: &GenerationConfig{
			Temperature: f64ptr(1.9),
			TopP:        f64ptr(0.95),
		},
	}, cfg)
	if imgVarsWithSampling.GenerationConfig.Temperature == nil || *imgVarsWithSampling.GenerationConfig.Temperature != 1.2 {
		t.Fatalf("expected image temperature clamped to 1.2, got %v", imgVarsWithSampling.GenerationConfig.Temperature)
	}
	if imgVarsWithSampling.GenerationConfig.TopP == nil || *imgVarsWithSampling.GenerationConfig.TopP != 0.85 {
		t.Fatalf("expected image topP clamped to 0.85, got %v", imgVarsWithSampling.GenerationConfig.TopP)
	}
}

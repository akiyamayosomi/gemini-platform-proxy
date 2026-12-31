package transform

import (
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type mockConfigProvider struct {
	config.ConfigProvider
	defaultThinkingLevel         string
	defaultImageSize             string
	defaultResponseModalities    string
	forceMax                     bool
	forceReturnThoughts          bool
	stripTrailingThoughts        bool
	nonStreamMode                string
	unsupportedThinkingPolicy    string
	mixedToolsPolicy             string
	antiTruncateOtherToolsPolicy string
	injectStreamToolArgs         bool
	safetyMode                   string
	safetySettings               map[string]string
	policyOverride               *config.EffectiveRequestPolicy
}

func (m *mockConfigProvider) DefaultThinkingLevel() string      { return m.defaultThinkingLevel }
func (m *mockConfigProvider) DefaultImageSize() string          { return m.defaultImageSize }
func (m *mockConfigProvider) DefaultResponseModalities() string { return m.defaultResponseModalities }
func (m *mockConfigProvider) ForceMaxOutputTokens() bool        { return m.forceMax }
func (m *mockConfigProvider) ForceReturnThoughts() bool         { return m.forceReturnThoughts }
func (m *mockConfigProvider) StripTrailingThoughts() bool       { return m.stripTrailingThoughts }
func (m *mockConfigProvider) NonStreamMode() string {
	return config.NormalizeNonStreamMode(m.nonStreamMode)
}
func (m *mockConfigProvider) UnsupportedThinkingPolicy() string {
	return config.NormalizeUnsupportedThinkingPolicy(m.unsupportedThinkingPolicy)
}
func (m *mockConfigProvider) MixedToolsPolicy() string {
	return config.NormalizeMixedToolsPolicy(m.mixedToolsPolicy)
}
func (m *mockConfigProvider) AntiTruncateOtherToolsPolicy() string {
	return config.NormalizeAntiTruncateOtherToolsPolicy(m.antiTruncateOtherToolsPolicy)
}
func (m *mockConfigProvider) InjectStreamToolArgs() bool       { return m.injectStreamToolArgs }
func (m *mockConfigProvider) ForceConvertTrailingSystem() bool { return false }
func (m *mockConfigProvider) ErrorResponseMode() string        { return config.DefaultErrorResponseMode }
func (m *mockConfigProvider) KeywordBlockEnabled() bool        { return false }
func (m *mockConfigProvider) KeywordBlockRules() string        { return "" }
func (m *mockConfigProvider) KeywordBlockMode() string         { return config.DefaultInterceptMode }
func (m *mockConfigProvider) KeywordBlockMessage() string      { return "" }
func (m *mockConfigProvider) MaxInputTokens() int              { return 0 }
func (m *mockConfigProvider) MaxInputChars() int               { return 0 }
func (m *mockConfigProvider) MaxInputMode() string             { return config.DefaultInterceptMode }
func (m *mockConfigProvider) MaxInputMessage() string          { return "" }
func (m *mockConfigProvider) MaxDurationSeconds() int          { return 0 }
func (m *mockConfigProvider) MaxDurationMode() string          { return config.DefaultMaxDurationMode }
func (m *mockConfigProvider) MaxDurationNotice() string        { return "" }
func (m *mockConfigProvider) TakeoverModeSettings() config.TakeoverModeSettings {
	return config.DefaultTakeoverModeSettings()
}
func (m *mockConfigProvider) RequestPolicy() config.EffectiveRequestPolicy {
	if m.policyOverride != nil {
		return config.NormalizeEffectiveRequestPolicy(*m.policyOverride)
	}
	return config.RegularRequestPolicy(m)
}
func (m *mockConfigProvider) SafetySettingsMode() string {
	if m.safetyMode == "" {
		return config.SafetyModeReplace
	}
	return m.safetyMode
}
func (m *mockConfigProvider) SafetySettings() map[string]string {
	if m.safetySettings == nil {
		return config.DefaultSafetySettings()
	}
	return m.safetySettings
}
func (m *mockConfigProvider) ForcedToolSettings() config.ForcedToolSettings {
	return config.DefaultForcedToolSettings()
}

func assertFixed4OFF(t *testing.T, settings []SafetySetting) {
	t.Helper()
	want := []struct{ cat, th string }{
		{"HARM_CATEGORY_HATE_SPEECH", "OFF"},
		{"HARM_CATEGORY_DANGEROUS_CONTENT", "OFF"},
		{"HARM_CATEGORY_SEXUALLY_EXPLICIT", "OFF"},
		{"HARM_CATEGORY_HARASSMENT", "OFF"},
	}
	if len(settings) != len(want) {
		t.Fatalf("expected %d fixed safety settings, got %d: %v", len(want), len(settings), settings)
	}
	for i, w := range want {
		if settings[i].Category != w.cat || settings[i].Threshold != w.th {
			t.Errorf("settings[%d] = %v, want %v", i, settings[i], w)
		}
	}
}

func TestStrategies_IsValidChunk(t *testing.T) {
	textSt := &TextStrategy{model: "gemini-2.5-flash"}
	imageSt := &ImageStrategy{model: "gemini-3.1-flash-image"}
	audioSt := &AudioStrategy{model: "gemini-3.1-flash-tts-preview"}

	// 1. Safety Block 帧 -> 所有家族策略均视作有效 Chunk
	safetyChunk := &GeminiChunk{
		Candidates: []*Candidate{
			{FinishReason: "SAFETY"},
		},
	}
	if !textSt.IsValidChunk(safetyChunk) || !imageSt.IsValidChunk(safetyChunk) || !audioSt.IsValidChunk(safetyChunk) {
		t.Error("safetyChunk should be valid for all strategies")
	}

	// 2. 纯文本 Chunk -> Text & Image 放行, Audio 拦截
	textChunk := &GeminiChunk{
		Candidates: []*Candidate{
			{
				Content: &Content{
					Parts: []Part{{Text: "Hello world"}},
				},
			},
		},
	}
	if !textSt.IsValidChunk(textChunk) {
		t.Error("textChunk should be valid for TextStrategy")
	}
	if !imageSt.IsValidChunk(textChunk) {
		t.Error("textChunk should be valid for ImageStrategy in hybrid mode")
	}
	if audioSt.IsValidChunk(textChunk) {
		t.Error("textChunk should NOT be valid for AudioStrategy")
	}

	// 3. 音频 InlineData Chunk -> Audio, Image, Text 均放行
	audioChunk := &GeminiChunk{
		Candidates: []*Candidate{
			{
				Content: &Content{
					Parts: []Part{
						{InlineData: &InlineData{MimeType: "audio/mp3", Data: "YXVkaW8="}},
					},
				},
			},
		},
	}
	if !audioSt.IsValidChunk(audioChunk) {
		t.Error("audioChunk should be valid for AudioStrategy")
	}

	// 4. 图片 InlineData Chunk -> Image 放行
	imageChunk := &GeminiChunk{
		Candidates: []*Candidate{
			{
				Content: &Content{
					Parts: []Part{
						{InlineData: &InlineData{MimeType: "image/png", Data: "aW1hZ2U="}},
					},
				},
			},
		},
	}
	if !imageSt.IsValidChunk(imageChunk) {
		t.Error("imageChunk should be valid for ImageStrategy")
	}

	// 5. 纯生图模型 (imagen) 的纯文本 Chunk -> 拦截
	pureImageSt := &ImageStrategy{model: "imagen-3.0-generate-002"}
	if pureImageSt.IsValidChunk(textChunk) {
		t.Error("textChunk should NOT be valid for pure image strategy (imagen-3.0-generate-002)")
	}
}

func TestBuildSafetySettingsTyped_NilCfg(t *testing.T) {
	// 8.5：cfg 为 nil 亦安全，恒返回固定 4×OFF
	assertFixed4OFF(t, BuildSafetySettingsTyped())
}

// TestStrategies_IsValid_SafetyFinishReasons 验证 RECITATION/PROHIBITED_CONTENT
// 等拦截类 finishReason 与任意非 UNSPECIFIED blockReason（含 IMAGE_SAFETY）在三个家族策略的
// IsValidChunk/IsValidResponse 中均判为有效；STOP 无内容仍判为无效。
func TestStrategies_IsValid_SafetyFinishReasons(t *testing.T) {
	strategies := map[string]ModelStrategy{
		"text":  &TextStrategy{model: "gemini-2.5-flash"},
		"image": &ImageStrategy{model: "gemini-3.1-flash-image"},
		"audio": &AudioStrategy{model: "gemini-3.1-flash-tts-preview"},
	}

	// 表驱动为显式枚举，构造数据避免跨用例共享指针变异。
	chunkCases := []struct {
		name  string
		chunk *GeminiChunk
	}{
		{"chunk finishReason RECITATION", &GeminiChunk{Candidates: []*Candidate{{FinishReason: "RECITATION"}}}},
		{"chunk finishReason PROHIBITED_CONTENT", &GeminiChunk{Candidates: []*Candidate{{FinishReason: "PROHIBITED_CONTENT"}}}},
		{"chunk blockReason IMAGE_SAFETY", &GeminiChunk{PromptFeedback: &PromptFeedback{BlockReason: "IMAGE_SAFETY"}}},
		{"chunk blockReason BLOCKED_REASON_OTHER", &GeminiChunk{PromptFeedback: &PromptFeedback{BlockReason: "BLOCKED_REASON_OTHER"}}},
		{"chunk STOP 无内容", &GeminiChunk{Candidates: []*Candidate{{FinishReason: "STOP"}}}},
	}
	for name, st := range strategies {
		for _, c := range chunkCases {
			got := st.IsValidChunk(c.chunk)
			if c.name == "chunk STOP 无内容" && got {
				t.Errorf("%s: %s 应为 false", name, c.name)
			}
			if c.name != "chunk STOP 无内容" && !got {
				t.Errorf("%s: %s 应为 true", name, c.name)
			}
		}
	}

	respCases := []struct {
		name string
		resp *GeminiResponse
	}{
		{"resp finishReason RECITATION", &GeminiResponse{Candidates: []*Candidate{{FinishReason: "RECITATION"}}}},
		{"resp finishReason PROHIBITED_CONTENT", &GeminiResponse{Candidates: []*Candidate{{FinishReason: "PROHIBITED_CONTENT"}}}},
		{"resp blockReason IMAGE_SAFETY", &GeminiResponse{PromptFeedback: &PromptFeedback{BlockReason: "IMAGE_SAFETY"}}},
		{"resp blockReason BLOCKED_REASON_OTHER", &GeminiResponse{PromptFeedback: &PromptFeedback{BlockReason: "BLOCKED_REASON_OTHER"}}},
		{"resp STOP 无内容", &GeminiResponse{Candidates: []*Candidate{{FinishReason: "STOP"}}}},
	}
	for name, st := range strategies {
		for _, c := range respCases {
			got := st.IsValidResponse(c.resp)
			if c.name == "resp STOP 无内容" && got {
				t.Errorf("%s: %s 应为 false", name, c.name)
			}
			if c.name != "resp STOP 无内容" && !got {
				t.Errorf("%s: %s 应为 true", name, c.name)
			}
		}
	}
}

func TestStrategies_BuildRESTRequest_FixedSafetySettings(t *testing.T) {
	cfg := &mockConfigProvider{}

	textReq := &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}},
		SafetySettings: []SafetySetting{
			{Category: "HARM_CATEGORY_CIVIC_INTEGRITY", Threshold: "BLOCK_LOW_AND_ABOVE"},
			{Category: "HARM_CATEGORY_JAILBREAK", Threshold: "OFF"},
			{Category: "custom-category", Threshold: "BLOCK_NONE"},
		},
	}
	textOut := BuildRESTRequest("gemini-2.5-flash", textReq, cfg)
	assertFixed4OFF(t, textOut.SafetySettings)

	audioReq := &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: []Part{{Text: "speak"}}}},
		SafetySettings: []SafetySetting{
			{Category: "HARM_CATEGORY_JAILBREAK", Threshold: "BLOCK_NONE"},
		},
	}
	audioOut := BuildRESTRequest("gemini-3.1-flash-tts-preview", audioReq, cfg)
	assertFixed4OFF(t, audioOut.SafetySettings)

	emptyReq := &GeminiRequest{Contents: []Content{{Role: "user", Parts: []Part{{Text: "hi"}}}}}
	emptyOut := BuildRESTRequest("gemini-2.5-flash", emptyReq, cfg)
	assertFixed4OFF(t, emptyOut.SafetySettings)
}

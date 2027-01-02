package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRequestPolicy_DefaultsAndNormalization(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	raw := `{
		"non_stream_mode": "invalid_mode",
		"unsupported_thinking_policy": "invalid_thinking",
		"mixed_tools_policy": "invalid_mixed",
		"anti_truncate_other_tools_policy": "invalid_other",
		"error_response_mode": "invalid_err_mode",
		"takeover_mode": {
			"force_max_output_tokens": false,
			"default_thinking_level": "非法档位",
			"non_stream_mode": "STREAM",
			"unsupported_thinking_policy": "REMOVE",
			"mixed_tools_policy": "STRIP_EXTERNAL",
			"anti_truncate_other_tools_policy": "STRIP_OTHER",
			"search_grounding_mode": "FORCE_ON",
			"safety_settings_mode": "MERGE",
			"safety_settings": {},
			"default_image_size": "2k",
			"default_response_modalities": "仅图片",
			"queue_timeout_seconds": -5,
			"priority_headers_mode": "FORCE_OFF",
			"error_response_mode": "CHAT_REPLY"
		}
	}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()

	p := GetProvider()
	if p.NonStreamMode() != DefaultNonStreamMode ||
		p.UnsupportedThinkingPolicy() != DefaultUnsupportedThinkingPolicy ||
		p.MixedToolsPolicy() != DefaultMixedToolsPolicy ||
		p.AntiTruncateOtherToolsPolicy() != DefaultAntiTruncateOtherToolsMode ||
		p.InjectStreamToolArgs() != DefaultInjectStreamToolArgs ||
		p.ErrorResponseMode() != DefaultErrorResponseMode {
		t.Fatalf("无效常规策略未回退默认: non_stream=%q thinking=%q mixed=%q other=%q inject_stream_tool_args=%v error_response_mode=%q",
			p.NonStreamMode(), p.UnsupportedThinkingPolicy(), p.MixedToolsPolicy(), p.AntiTruncateOtherToolsPolicy(), p.InjectStreamToolArgs(), p.ErrorResponseMode())
	}
	if RecommendedTakeoverModeSettings().InjectStreamToolArgs {
		t.Fatal("接管模式推荐预设 inject_stream_tool_args 默认应为 false")
	}
	if RecommendedTakeoverModeSettings().ErrorResponseMode != ErrorResponseModeStandard {
		t.Fatalf("接管模式推荐预设 error_response_mode 默认应为 standard，实际 %q", RecommendedTakeoverModeSettings().ErrorResponseMode)
	}
	if !ValidErrorResponseMode(ErrorResponseModeStandard) ||
		!ValidErrorResponseMode(" AUTH_CHAT_REPLY ") ||
		!ValidErrorResponseMode("chat_reply") ||
		ValidErrorResponseMode("bogus") ||
		NormalizeErrorResponseMode("AUTH_CHAT_REPLY") != ErrorResponseModeAuthChatReply ||
		NormalizeErrorResponseMode("chat_reply") != ErrorResponseModeChatReply ||
		NormalizeErrorResponseMode("bogus") != DefaultErrorResponseMode {
		t.Fatal("ErrorResponseMode 校验或归一化异常")
	}
	if !ValidAntiTruncateOtherToolsPolicy(AntiTruncateOtherToolsError) ||
		NormalizeAntiTruncateOtherToolsPolicy("ERROR") != AntiTruncateOtherToolsError {
		t.Fatal("anti_truncate_other_tools_policy 应支持 error 档")
	}

	tm := p.TakeoverModeSettings()
	if tm.ForceMaxOutputTokens {
		t.Error("显式 false 的 takeover_mode.force_max_output_tokens 被误覆盖")
	}
	if tm.DefaultThinkingLevel != RecommendedTakeoverModeSettings().DefaultThinkingLevel {
		t.Errorf("无效 default_thinking_level 未回退: %q", tm.DefaultThinkingLevel)
	}
	if tm.NonStreamMode != NonStreamModeStream ||
		tm.UnsupportedThinkingPolicy != UnsupportedThinkingRemove ||
		tm.MixedToolsPolicy != MixedToolsStripExternal ||
		tm.AntiTruncateOtherToolsPolicy != AntiTruncateOtherToolsStripOther ||
		tm.SearchGroundingMode != SearchGroundingForceOn ||
		tm.SafetySettingsMode != SafetyModeMerge ||
		len(tm.SafetySettings) != 0 ||
		tm.DefaultImageSize != "2K" ||
		tm.DefaultResponseModalities != "仅图片" ||
		tm.QueueTimeoutSeconds != 0 ||
		tm.PriorityHeadersMode != PriorityHeadersForceOff ||
		tm.ErrorResponseMode != ErrorResponseModeChatReply {
		t.Fatalf("takeover_mode 归一化结果异常: %+v", tm)
	}
}

func TestParseTakeoverModeSettingsInput_PartialMergeAndValidation(t *testing.T) {
	base := DefaultTakeoverModeSettings()
	merged, err := ParseTakeoverModeSettingsInput(map[string]any{
		"force_override_thinking":          true,
		"force_return_thoughts_gemini":     true,
		"non_stream_mode":                  "fake_stream",
		"queue_timeout_seconds":            float64(90),
		"priority_headers_mode":            "force_off",
		"error_response_mode":              "auth_chat_reply",
		"search_grounding_mode":            "force_on",
		"anti_truncate_other_tools_policy": "error",
		"inject_stream_tool_args":          true,
		"force_anti_truncate":              true,
		"strip_external_tools":             true,
		"strip_structured_output":          true,
		"force_thought_signature_fallback": false,
		"force_convert_trailing_prefill":   false,
		"safety_settings":                  map[string]any{"HARM_CATEGORY_HATE_SPEECH": "BLOCK_NONE"},
	}, base)
	if err != nil {
		t.Fatalf("合法增量提交不应报错: %v", err)
	}
	if !merged.ForceOverrideThinking || !merged.ForceReturnThoughtsGemini ||
		merged.NonStreamMode != NonStreamModeFakeStream ||
		merged.QueueTimeoutSeconds != 90 ||
		merged.PriorityHeadersMode != PriorityHeadersForceOff ||
		merged.ErrorResponseMode != ErrorResponseModeAuthChatReply ||
		merged.SearchGroundingMode != SearchGroundingForceOn ||
		merged.AntiTruncateOtherToolsPolicy != AntiTruncateOtherToolsError ||
		!merged.InjectStreamToolArgs ||
		!merged.ForceAntiTruncate || !merged.StripExternalTools || !merged.StripStructuredOutput ||
		merged.ForceThoughtSignatureFallback || merged.ForceConvertTrailingPrefill {
		t.Fatalf("增量字段未正确生效: %+v", merged)
	}
	// 未提交字段应保留 base 值
	if merged.DefaultThinkingLevel != base.DefaultThinkingLevel || merged.DefaultImageSize != base.DefaultImageSize {
		t.Fatalf("未提交字段被意外篡改: %+v", merged)
	}
	if !reflect.DeepEqual(merged.SafetySettings, map[string]string{"HARM_CATEGORY_HATE_SPEECH": "BLOCK_NONE"}) {
		t.Fatalf("safety_settings 覆盖失败: %+v", merged.SafetySettings)
	}

	invalidPayloads := []map[string]any{
		{"non_stream_mode": "bogus"},
		{"unsupported_thinking_policy": "ignore"},
		{"mixed_tools_policy": "drop"},
		{"anti_truncate_other_tools_policy": "reject"},
		{"search_grounding_mode": "auto"},
		{"priority_headers_mode": "always"},
		{"error_response_mode": "always_200"},
		{"error_response_mode": 123},
		{"default_thinking_level": "极高"},
		{"default_image_size": "16K"},
		{"default_response_modalities": "纯文本"},
		{"safety_settings_mode": "append"},
		{"queue_timeout_seconds": float64(-1)},
		{"queue_timeout_seconds": float64(1.5)},
		{"force_override_thinking": "yes"},
		{"inject_stream_tool_args": "true"},
	}
	for _, payload := range invalidPayloads {
		if _, err := ParseTakeoverModeSettingsInput(payload, base); err == nil {
			t.Errorf("非法 takeover_mode 输入 %v 应当返回错误", payload)
		}
	}
}

func TestWithRequestPolicyAndContextIsolation(t *testing.T) {
	cfg := DefaultConfig()
	cfg.DefaultThinkingLevel = "低"
	cfg.ForceMaxOutputTokens = false
	cfg.NonStreamMode = NonStreamModeOff
	cfg.InjectStreamToolArgs = false
	cfg.ErrorResponseMode = ErrorResponseModeAuthChatReply
	cfg.TakeoverMode = DefaultTakeoverModeSettings()
	cfg.TakeoverMode.DefaultThinkingLevel = "高"
	cfg.TakeoverMode.ForceMaxOutputTokens = true
	cfg.TakeoverMode.NonStreamMode = NonStreamModeStream
	cfg.TakeoverMode.ForceOverrideThinking = true
	cfg.TakeoverMode.InjectStreamToolArgs = true
	cfg.TakeoverMode.AntiTruncateOtherToolsPolicy = AntiTruncateOtherToolsError
	cfg.TakeoverMode.QueueTimeoutSeconds = 45
	cfg.TakeoverMode.ErrorResponseMode = ErrorResponseModeChatReply

	base := StaticProvider(cfg)
	if base.DefaultThinkingLevel() != "低" || base.ForceMaxOutputTokens() || base.InjectStreamToolArgs() ||
		base.ErrorResponseMode() != ErrorResponseModeAuthChatReply || base.RequestPolicy().TakeoverMode ||
		base.RequestPolicy().ErrorResponseMode != ErrorResponseModeAuthChatReply {
		t.Fatalf("基础 provider 异常: %+v", base.RequestPolicy())
	}

	takeoverPolicy := TakeoverRequestPolicy(base)
	ctx := WithContextRequestPolicy(context.Background(), takeoverPolicy)
	if !IsTakeoverModeContext(ctx) {
		t.Fatal("IsTakeoverModeContext 应返回 true")
	}
	if IsTakeoverModeContext(context.Background()) {
		t.Fatal("普通 context 不应判定为接管模式")
	}

	eff := ProviderForContext(ctx, base)
	if eff.DefaultThinkingLevel() != "高" || !eff.ForceMaxOutputTokens() || eff.NonStreamMode() != NonStreamModeStream ||
		!eff.InjectStreamToolArgs() || eff.AntiTruncateOtherToolsPolicy() != AntiTruncateOtherToolsError ||
		eff.ErrorResponseMode() != ErrorResponseModeChatReply {
		t.Fatalf("WithRequestPolicy getter 覆写失败: level=%q max=%v non_stream=%q inject_stream=%v anti_other=%q err_mode=%q",
			eff.DefaultThinkingLevel(), eff.ForceMaxOutputTokens(), eff.NonStreamMode(), eff.InjectStreamToolArgs(), eff.AntiTruncateOtherToolsPolicy(), eff.ErrorResponseMode())
	}
	if !eff.RequestPolicy().TakeoverMode || !eff.RequestPolicy().ForceOverrideThinking ||
		!eff.RequestPolicy().InjectStreamToolArgs || eff.RequestPolicy().AntiTruncateOtherToolsPolicy != AntiTruncateOtherToolsError ||
		eff.RequestPolicy().QueueTimeoutSeconds != 45 || eff.RequestPolicy().ErrorResponseMode != ErrorResponseModeChatReply {
		t.Fatalf("EffectiveRequestPolicy 字段未完整透传: %+v", eff.RequestPolicy())
	}
	// 原 base 不受污染
	if base.DefaultThinkingLevel() != "低" || base.ForceMaxOutputTokens() || base.NonStreamMode() != NonStreamModeOff ||
		base.InjectStreamToolArgs() || base.ErrorResponseMode() != ErrorResponseModeAuthChatReply {
		t.Fatal("原 base ConfigProvider 被意外污染")
	}
}

func TestInterceptAndMaxDurationPolicy_HelpersNormalizationAndIsolation(t *testing.T) {
	// 1. 辅助校验与归一化函数
	if !ValidInterceptMode("standard") || !ValidInterceptMode(" CHAT_REPLY ") || ValidInterceptMode("other") {
		t.Fatal("ValidInterceptMode 判定异常")
	}
	if NormalizeInterceptMode(" CHAT_REPLY ") != InterceptModeChatReply ||
		NormalizeInterceptMode("standard") != InterceptModeStandard ||
		NormalizeInterceptMode("bogus") != DefaultInterceptMode {
		t.Fatal("NormalizeInterceptMode 结果异常")
	}
	if NormalizeNonNegativeInt(-5) != 0 || NormalizeNonNegativeInt(0) != 0 || NormalizeNonNegativeInt(42) != 42 {
		t.Fatal("NormalizeNonNegativeInt 结果异常")
	}
	if !ValidMaxDurationSeconds(0) || ValidMaxDurationSeconds(-1) || ValidMaxDurationSeconds(9) ||
		!ValidMaxDurationSeconds(10) || !ValidMaxDurationSeconds(3600) || ValidMaxDurationSeconds(3601) {
		t.Fatal("ValidMaxDurationSeconds 边界判定异常")
	}
	if NormalizeMaxDurationSeconds(-10) != 0 || NormalizeMaxDurationSeconds(0) != 0 ||
		NormalizeMaxDurationSeconds(3) != MinMaxDurationSeconds ||
		NormalizeMaxDurationSeconds(120) != 120 ||
		NormalizeMaxDurationSeconds(9999) != MaxMaxDurationSeconds {
		t.Fatal("NormalizeMaxDurationSeconds 钳位异常")
	}
	if !ValidMaxDurationMode("standard") || !ValidMaxDurationMode(" STANDARD ") ||
		!ValidMaxDurationMode("chat_reply_if_output") || !ValidMaxDurationMode(" CHAT_REPLY_IF_OUTPUT ") ||
		!ValidMaxDurationMode("chat_reply") || !ValidMaxDurationMode(" CHAT_REPLY ") ||
		ValidMaxDurationMode("") || ValidMaxDurationMode("bad") || ValidMaxDurationMode("auth_chat_reply") {
		t.Fatal("ValidMaxDurationMode 判定异常")
	}
	if DefaultMaxDurationMode != MaxDurationModeStandard ||
		NormalizeMaxDurationMode("") != MaxDurationModeStandard ||
		NormalizeMaxDurationMode("   ") != MaxDurationModeStandard ||
		NormalizeMaxDurationMode("bogus") != MaxDurationModeStandard ||
		NormalizeMaxDurationMode(" STANDARD ") != MaxDurationModeStandard ||
		NormalizeMaxDurationMode(" CHAT_REPLY_IF_OUTPUT ") != MaxDurationModeChatReplyIfOutput ||
		NormalizeMaxDurationMode(" CHAT_REPLY ") != MaxDurationModeChatReply {
		t.Fatal("NormalizeMaxDurationMode 结果异常")
	}

	rawRules := "  foo bar \r\n\r\n   \t \r\n baz\rqux  \n\n"
	if got := NormalizeKeywordBlockRules(rawRules); got != "foo bar\nbaz\nqux" {
		t.Fatalf("NormalizeKeywordBlockRules=%q, want %q", got, "foo bar\nbaz\nqux")
	}
	if got := ParseKeywordBlockRules(rawRules); !slices.Equal(got, []string{"foo bar", "baz", "qux"}) {
		t.Fatalf("ParseKeywordBlockRules=%v, want [foo bar baz qux]", got)
	}
	if ParseKeywordBlockRules("  \r\n \t ") != nil || NormalizeKeywordBlockRules(" \n ") != "" {
		t.Fatal("纯空白规则应归空")
	}
	// 超过 200 行时截断至 MaxKeywordBlockRuleLines
	var manyLines strings.Builder
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&manyLines, "rule-%d\n", i)
	}
	if got := ParseKeywordBlockRules(manyLines.String()); len(got) != MaxKeywordBlockRuleLines {
		t.Fatalf("超长规则行数=%d, want %d", len(got), MaxKeywordBlockRuleLines)
	}

	// 2. 推荐预设与默认配置下全部关闭
	rec := RecommendedTakeoverModeSettings()
	if rec.KeywordBlockEnabled || rec.KeywordBlockRules != "" || rec.KeywordBlockMode != DefaultInterceptMode ||
		rec.KeywordBlockMessage != "" || rec.MaxInputTokens != 0 || rec.MaxInputChars != 0 ||
		rec.MaxInputMode != DefaultInterceptMode || rec.MaxInputMessage != "" ||
		rec.MaxDurationSeconds != 0 || rec.MaxDurationMode != DefaultMaxDurationMode || rec.MaxDurationNotice != "" {
		t.Fatalf("推荐接管预设应默认关闭全部拦截与最大时长: %+v", rec)
	}

	// 3. 磁盘配置加载归一化（非法值回退/钳位，常规与接管模式各自独立）
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", path)
	defer InvalidateCache()

	raw := `{
		"keyword_block_enabled": true,
		"keyword_block_rules": " alpha \r\n\r\n beta ",
		"keyword_block_mode": "invalid",
		"keyword_block_message": "常规拦截文案",
		"max_input_tokens": -100,
		"max_input_chars": 5000,
		"max_input_mode": "CHAT_REPLY",
		"max_input_message": "常规超长文案",
		"max_duration_seconds": 5,
		"max_duration_mode": " CHAT_REPLY_IF_OUTPUT ",
		"max_duration_notice": "\n\n[常规超时]",
		"takeover_mode": {
			"keyword_block_enabled": true,
			"keyword_block_rules": " gamma \r\n delta ",
			"keyword_block_mode": "CHAT_REPLY",
			"keyword_block_message": "接管拦截文案",
			"max_input_tokens": 8192,
			"max_input_chars": -20,
			"max_input_mode": "bogus",
			"max_input_message": "接管超长文案",
			"max_duration_seconds": 9999,
			"max_duration_mode": "invalid",
			"max_duration_notice": "\n\n[接管超时]"
		}
	}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()

	p := GetProvider()
	reg := RequestPolicyFrom(p)
	if !reg.KeywordBlockEnabled || reg.KeywordBlockRules != "alpha\nbeta" || reg.KeywordBlockMode != InterceptModeStandard ||
		reg.KeywordBlockMessage != "常规拦截文案" || reg.MaxInputTokens != 0 || reg.MaxInputChars != 5000 ||
		reg.MaxInputMode != InterceptModeChatReply || reg.MaxInputMessage != "常规超长文案" ||
		reg.MaxDurationSeconds != MinMaxDurationSeconds || reg.MaxDurationMode != MaxDurationModeChatReplyIfOutput || reg.MaxDurationNotice != "\n\n[常规超时]" {
		t.Fatalf("常规策略归一化异常: %+v", reg)
	}

	tk := TakeoverRequestPolicy(p)
	if !tk.TakeoverMode || !tk.KeywordBlockEnabled || tk.KeywordBlockRules != "gamma\ndelta" ||
		tk.KeywordBlockMode != InterceptModeChatReply || tk.KeywordBlockMessage != "接管拦截文案" ||
		tk.MaxInputTokens != 8192 || tk.MaxInputChars != 0 || tk.MaxInputMode != InterceptModeStandard ||
		tk.MaxInputMessage != "接管超长文案" || tk.MaxDurationSeconds != MaxMaxDurationSeconds ||
		tk.MaxDurationMode != MaxDurationModeStandard || tk.MaxDurationNotice != "\n\n[接管超时]" {
		t.Fatalf("接管策略归一化异常: %+v", tk)
	}

	// 验证 WithTakeoverPolicy 覆写全部 11 个 getter 且不污染原 provider
	tkProv := WithTakeoverPolicy(p)
	if tkProv.KeywordBlockRules() != "gamma\ndelta" || tkProv.KeywordBlockMode() != InterceptModeChatReply ||
		tkProv.KeywordBlockMessage() != "接管拦截文案" || tkProv.MaxInputTokens() != 8192 ||
		tkProv.MaxInputChars() != 0 || tkProv.MaxInputMode() != InterceptModeStandard ||
		tkProv.MaxInputMessage() != "接管超长文案" || tkProv.MaxDurationSeconds() != MaxMaxDurationSeconds ||
		tkProv.MaxDurationMode() != MaxDurationModeStandard || tkProv.MaxDurationNotice() != "\n\n[接管超时]" {
		t.Fatalf("WithTakeoverPolicy getter 覆写异常: %+v", tkProv.RequestPolicy())
	}
	if p.KeywordBlockRules() != "alpha\nbeta" || p.MaxInputTokens() != 0 || p.MaxDurationSeconds() != MinMaxDurationSeconds || p.MaxDurationMode() != MaxDurationModeChatReplyIfOutput {
		t.Fatal("常规 ConfigProvider 被接管视图污染")
	}

	// 3b. 常规与接管模式独立持久化（3 档枚举完整往返 + 空/非法回退 standard）
	tmSaved := p.TakeoverModeSettings()
	tmSaved.MaxDurationMode = MaxDurationModeChatReply
	if err := WriteSettings(map[string]any{
		"max_duration_mode": MaxDurationModeChatReplyIfOutput,
		"takeover_mode":     tmSaved,
	}); err != nil {
		t.Fatalf("WriteSettings 失败: %v", err)
	}
	if p.MaxDurationMode() != MaxDurationModeChatReplyIfOutput ||
		RequestPolicyFrom(p).MaxDurationMode != MaxDurationModeChatReplyIfOutput ||
		p.TakeoverModeSettings().MaxDurationMode != MaxDurationModeChatReply ||
		TakeoverRequestPolicy(p).MaxDurationMode != MaxDurationModeChatReply {
		t.Fatalf("常规与接管模式独立持久化异常: reg=%q tk=%q", p.MaxDurationMode(), p.TakeoverModeSettings().MaxDurationMode)
	}
	// 空值与非法值加载均回退 standard
	if err := os.WriteFile(path, []byte(`{"max_duration_mode":"","takeover_mode":{"max_duration_mode":"bogus"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	InvalidateCache()
	if p.MaxDurationMode() != MaxDurationModeStandard || p.TakeoverModeSettings().MaxDurationMode != MaxDurationModeStandard {
		t.Fatalf("空值/非法值未回退 standard: reg=%q tk=%q", p.MaxDurationMode(), p.TakeoverModeSettings().MaxDurationMode)
	}

	// 4. ParseTakeoverModeSettingsInput 增量合入与严格边界校验（覆盖全部 3 档枚举）
	merged, err := ParseTakeoverModeSettingsInput(map[string]any{
		"keyword_block_enabled": true,
		"keyword_block_rules":   "k1\r\n\r\nk2",
		"keyword_block_mode":    "chat_reply",
		"keyword_block_message": "已拦截",
		"max_input_tokens":      float64(4096),
		"max_input_chars":       float64(12000),
		"max_input_mode":        "standard",
		"max_input_message":     "超限",
		"max_duration_seconds":  float64(540),
		"max_duration_mode":     "CHAT_REPLY_IF_OUTPUT",
		"max_duration_notice":   "\n\n[已收尾]",
	}, DefaultTakeoverModeSettings())
	if err != nil {
		t.Fatalf("合法新策略输入不应报错: %v", err)
	}
	if !merged.KeywordBlockEnabled || merged.KeywordBlockRules != "k1\nk2" || merged.KeywordBlockMode != InterceptModeChatReply ||
		merged.KeywordBlockMessage != "已拦截" || merged.MaxInputTokens != 4096 || merged.MaxInputChars != 12000 ||
		merged.MaxInputMode != InterceptModeStandard || merged.MaxInputMessage != "超限" ||
		merged.MaxDurationSeconds != 540 || merged.MaxDurationMode != MaxDurationModeChatReplyIfOutput || merged.MaxDurationNotice != "\n\n[已收尾]" {
		t.Fatalf("ParseTakeoverModeSettingsInput 合入结果异常: %+v", merged)
	}
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"standard", MaxDurationModeStandard},
		{" chat_reply_if_output ", MaxDurationModeChatReplyIfOutput},
		{"CHAT_REPLY", MaxDurationModeChatReply},
	} {
		got, err := ParseTakeoverModeSettingsInput(map[string]any{"max_duration_mode": tc.raw}, merged)
		if err != nil || got.MaxDurationMode != tc.want {
			t.Fatalf("ParseTakeoverModeSettingsInput(max_duration_mode=%q) = (%q, %v), want %q", tc.raw, got.MaxDurationMode, err, tc.want)
		}
	}
	if _, err := ParseTakeoverModeSettingsInput(map[string]any{"max_duration_mode": "invalid"}, merged); err == nil ||
		!strings.Contains(err.Error(), "仅支持 standard、chat_reply_if_output 或 chat_reply") {
		t.Fatalf("非法 max_duration_mode 错误文案不符: %v", err)
	}

	badInputs := []map[string]any{
		{"keyword_block_enabled": "yes"},
		{"keyword_block_rules": 123},
		{"keyword_block_mode": "drop"},
		{"keyword_block_message": false},
		{"max_input_tokens": float64(-1)},
		{"max_input_tokens": float64(1.5)},
		{"max_input_tokens": "100"},
		{"max_input_chars": float64(-1)},
		{"max_input_mode": "auth_chat_reply"},
		{"max_input_message": 99},
		{"max_duration_seconds": float64(-1)},
		{"max_duration_seconds": float64(9)},
		{"max_duration_seconds": float64(3601)},
		{"max_duration_seconds": float64(60.5)},
		{"max_duration_mode": "invalid"},
		{"max_duration_mode": 123},
		{"max_duration_notice": 42},
	}
	for _, payload := range badInputs {
		if _, err := ParseTakeoverModeSettingsInput(payload, merged); err == nil {
			t.Errorf("非法新策略输入 %v 应返回错误", payload)
		}
	}
}

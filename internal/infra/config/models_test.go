package config

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDefaultModelsContainsAllExpected(t *testing.T) {
	expected := []string{
		"gemini-2.5-flash-lite", "gemini-2.5-flash", "gemini-2.5-pro",
		"gemini-3-flash-preview", "gemini-3.1-flash-lite", "gemini-3.1-pro-preview",
		"gemini-3.5-flash-lite", "gemini-3.5-flash", "gemini-3.6-flash",
		"gemini-3.7-flash", "gemini-3.8-flash",
		"gemini-4-argon", "gemini-4-carbon", "gemini-4-hydrogen", "gemini-4-neon", "gemini-helium",
		"gemini-2.5-flash-image", "gemini-3-pro-image",
		"gemini-3.1-flash-lite-image", "gemini-3.1-flash-image",
		"gemini-nano-banana-2.1", "gemini-nano-banana-3",
	}
	if !slices.Equal(defaultModels, expected) {
		t.Fatalf("defaultModels 不匹配:\ngot:  %v\nwant: %v", defaultModels, expected)
	}
	for _, excluded := range []string{"gemini-3.8-flash-tts", "gemini-3.8-flash-lite-tts", "gemini-3.1-flash-tts-preview", "gemini-2.5-flash-tts", "gemini-2.5-pro-preview-tts", "gemini-3.1-pro-preview-customtools"} {
		if slices.Contains(defaultModels, excluded) {
			t.Fatalf("defaultModels 不应包含 %q", excluded)
		}
	}
	wantAliases := map[string]string{
		"NanoBanana":      "gemini-2.5-flash-image",
		"NanoBanana2":     "gemini-3.1-flash-image",
		"NanoBanana2Lite": "gemini-3.1-flash-lite-image",
		"NanoBanana2.1":   "gemini-nano-banana-2.1",
		"NanoBananaPro":   "gemini-3-pro-image",
		"NanoBanana3":     "gemini-nano-banana-3",
	}
	if !maps.Equal(defaultAliasMap, wantAliases) {
		t.Fatalf("defaultAliasMap 不匹配:\ngot:  %v\nwant: %v", defaultAliasMap, wantAliases)
	}
}

func TestModelsWithVariants_AndSpacelessUniqueAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	t.Setenv("GPP_MODELS", path)
	InvalidateModelsCache()
	defer InvalidateModelsCache()

	// 含空格与多对一别名的 models.json 归一化验证。
	legacyModelsJSON := `{
		"models": [
			"gemini-3.6-flash",
			"gemini-nano-banana-3",
			"gemini-3-pro-image",
			"gemini-3.1-flash-image",
			"gemini-3.1-flash-tts-preview"
		],
		"alias_map": {
			"Nano Banana 3": "gemini-nano-banana-3",
			"Nano Banana Pro": "gemini-3-pro-image",
			"Nano Banana Pro (Gemini 3 Pro Image)": "gemini-3-pro-image",
			"Nano Banana 2": "gemini-3.1-flash-image"
		}
	}`
	if err := os.WriteFile(path, []byte(legacyModelsJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	aliases := AliasMap()
	if len(aliases) != 3 {
		t.Fatalf("aliases should converge to 3 unique 1:1 entries, got %v", aliases)
	}
	if aliases["NanoBanana3"] != "gemini-nano-banana-3" || aliases["NanoBananaPro"] != "gemini-3-pro-image" || aliases["NanoBanana2"] != "gemini-3.1-flash-image" {
		t.Fatalf("unexpected normalized aliases: %v", aliases)
	}

	variants := ModelsWithVariants()
	for _, want := range []string{
		"gemini-3.6-flash",
		"gemini-3.6-flash-假流式",
		"gemini-3.6-flash-抗截断",
		"gemini-3.6-flash-搜索",
		"gemini-3.6-flash-抗截断与搜索",
		"NanoBanana3",
		"NanoBanana3-搜索",
		"NanoBanana2",
		"NanoBanana2-搜索",
		"gemini-3.1-flash-tts-preview",
	} {
		if !contains(variants, want) {
			t.Errorf("ModelsWithVariants 缺少预期模型/中文后缀变体: %s (all=%v)", want, variants)
		}
	}
	// 配置了唯一别名的模型只输出别名系列；图像与语音模型不输出文本专属变体；不输出前缀变体或英文 -search。
	for _, forbidden := range []string{
		"gemini-nano-banana-3", "gemini-3-pro-image", "gemini-3.1-flash-image",
		"假非流-gemini-3.6-flash", "抗截断-gemini-3.6-flash", "gemini-3.6-flash-search",
		"NanoBanana3-假流式", "NanoBanana3-抗截断", "NanoBanana3-抗截断与搜索", "NanoBanana3-search",
		"gemini-3.1-flash-tts-preview-假流式", "gemini-3.1-flash-tts-preview-抗截断", "gemini-3.1-flash-tts-preview-搜索",
	} {
		if contains(variants, forbidden) {
			t.Errorf("ModelsWithVariants 不应包含模型/变体: %s", forbidden)
		}
	}
	for _, m := range variants {
		if strings.Contains(m, " ") {
			t.Errorf("ModelsWithVariants 产出了含空格名称: %q", m)
		}
	}
}

package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func setupIsolatedModelsFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.json")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GPP_MODELS", path)
	InvalidateModelsCache()
	t.Cleanup(InvalidateModelsCache)
	return path
}

func TestNormalizeModelSpecKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"gemini-4-argon", "gemini-4-argon"},
		{"  GEMINI-4-CARBON  ", "gemini-4-carbon"},
		{"publishers/google/models/gemini-4-carbon@001", "gemini-4-carbon"},
		{"google/gemini-5-future-preview", "gemini-5-future-preview"},
		{"models/gemini-3.8-flash", "gemini-3.8-flash"},
		{"models/gemini-3.5-flash@latest", "gemini-3.5-flash"},
		{"   ", ""},
		{"@001", ""},
	}
	for _, tc := range cases {
		if got := NormalizeModelSpecKey(tc.in); got != tc.want {
			t.Errorf("NormalizeModelSpecKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestBuiltinModelSpecs_AllModelsExactAndIdempotent(t *testing.T) {
	setupIsolatedModelsFile(t, "")
	builtins := BuiltinModelSpecs()

	// 17 文本 + 6 图像 + 5 音频 = 28 个内置模型
	if len(builtins) != 28 {
		t.Fatalf("expected 28 built-in model specs, got %d", len(builtins))
	}

	// 验证所有内置模型均能无错通过 ValidateAndNormalizeModelSpec 且保持幂等。
	for name, spec := range builtins {
		norm, err := ValidateAndNormalizeModelSpec(spec)
		if err != nil {
			t.Fatalf("builtin spec %s failed validation: %v", name, err)
		}
		if !reflect.DeepEqual(norm, spec) {
			t.Fatalf("builtin spec %s is not normalized:\ngot:  %+v\nwant: %+v", name, norm, spec)
		}
	}

	// 核对 17 个文本模型关键能力
	textChecks := []struct {
		name      string
		maxOut    int
		allowTemp bool
		defTemp   float64
		allowTopP bool
		defTopP   float64
		allowTopK bool
		allowPen  bool
		mech      string
		maxBudget int
		levels    []string
		native    bool
		argStream bool
		prefill   bool
		rejCache  bool
	}{
		{"gemini-4-argon", 1048576, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH"}, true, true, true, true},
		{"gemini-4-carbon", 1048576, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH"}, true, true, true, true},
		{"gemini-4-hydrogen", 1048576, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH", "XHIGH"}, true, true, true, true},
		{"gemini-4-neon", 1048576, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH", "XHIGH"}, true, true, true, true},
		{"gemini-helium", 1048576, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH"}, true, true, true, true},
		{"gemini-3.8-flash", 65536, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3.7-flash", 65536, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3.6-flash", 65536, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3.5-flash-lite", 65536, false, 0, false, 0, false, false, ThinkingMechanismLevel, 0, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3.5-flash", 65536, true, 1.0, true, 0.95, false, false, ThinkingMechanismLevel, 0, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3.1-flash-lite", 65536, true, 1.0, true, 0.95, false, true, ThinkingMechanismLevel, 0, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, true, false, true, false},
		{"gemini-3.1-pro-preview", 65536, true, 1.0, true, 0.95, false, true, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3.1-pro-preview-customtools", 65536, true, 1.0, true, 0.95, false, true, ThinkingMechanismLevel, 0, []string{"LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-3-flash-preview", 65536, true, 1.0, true, 0.95, false, true, ThinkingMechanismLevel, 0, []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}, true, true, true, false},
		{"gemini-2.5-flash", 65536, true, 1.0, true, 1.0, true, true, ThinkingMechanismBudget, 24576, nil, false, false, false, false},
		{"gemini-2.5-flash-lite", 65536, true, 1.0, true, 0.95, true, true, ThinkingMechanismBudget, 24576, nil, false, false, false, false},
		{"gemini-2.5-pro", 65536, true, 1.0, true, 0.95, false, true, ThinkingMechanismBudget, 32768, nil, false, false, false, false},
	}

	for _, tc := range textChecks {
		spec, ok := ResolveModelSpec(tc.name)
		if !ok {
			t.Fatalf("ResolveModelSpec(%q) not found", tc.name)
		}
		if spec.Family != ModelFamilyText || spec.InputTokenLimit != 1048576 || spec.MaxOutputTokens != tc.maxOut {
			t.Errorf("%s basic mismatch: %+v", tc.name, spec)
		}
		if spec.AllowTemperature != tc.allowTemp || spec.AllowTopP != tc.allowTopP || spec.AllowTopK != tc.allowTopK || spec.AllowPenalty != tc.allowPen {
			t.Errorf("%s sampling flags mismatch: %+v", tc.name, spec)
		}
		if tc.allowTemp {
			if spec.MaxTemperature != 2.0 || spec.DefaultTemperature == nil || *spec.DefaultTemperature != tc.defTemp {
				t.Errorf("%s temperature bounds mismatch: max=%v def=%v", tc.name, spec.MaxTemperature, spec.DefaultTemperature)
			}
		} else if spec.DefaultTemperature != nil {
			t.Errorf("%s should not have DefaultTemperature", tc.name)
		}
		if tc.allowTopP {
			if spec.MaxTopP != 1.0 || spec.DefaultTopP == nil || *spec.DefaultTopP != tc.defTopP {
				t.Errorf("%s topP bounds mismatch: max=%v def=%v", tc.name, spec.MaxTopP, spec.DefaultTopP)
			}
		} else if spec.DefaultTopP != nil {
			t.Errorf("%s should not have DefaultTopP", tc.name)
		}
		if spec.ThinkingMechanism != tc.mech || spec.MaxThinkingBudget != tc.maxBudget || !reflect.DeepEqual(spec.AllowedLevels, tc.levels) {
			t.Errorf("%s thinking mismatch: mech=%s budget=%d levels=%v", tc.name, spec.ThinkingMechanism, spec.MaxThinkingBudget, spec.AllowedLevels)
		}
		if !spec.AllowSearch || !spec.SearchAutoBindMaps || !spec.AllowCodeExec || !spec.SupportsTools || !spec.SupportsSystem {
			t.Errorf("%s tool/search flags should all be true: %+v", tc.name, spec)
		}
		if spec.NativeToolProtocol != tc.native || spec.SupportsArgumentStream != tc.argStream || spec.ConvertTrailingPrefill != tc.prefill || spec.RejectExplicitCache != tc.rejCache {
			t.Errorf("%s protocol flags mismatch: %+v", tc.name, spec)
		}
		if spec.ExpressAttemptWaitSec != 0 {
			t.Errorf("%s ExpressAttemptWaitSec should default to 0, got %d", tc.name, spec.ExpressAttemptWaitSec)
		}
	}

	// 核对 6 个图像模型（含 gemini-nano-banana-3 独立窗口上限与 GlobalEndpointOnly）
	nb3, ok := ResolveModelSpec("gemini-nano-banana-3")
	if !ok {
		t.Fatal("ResolveModelSpec(\"gemini-nano-banana-3\") not found")
	}
	if nb3.Family != ModelFamilyImage || nb3.InputTokenLimit != 131072 || nb3.MaxOutputTokens != 65536 ||
		nb3.AllowTemperature || nb3.AllowTopP || nb3.AllowTopK || nb3.AllowPenalty ||
		nb3.ThinkingMechanism != ThinkingMechanismLevel || !reflect.DeepEqual(nb3.AllowedLevels, []string{"MINIMAL", "MEDIUM", "HIGH"}) ||
		!nb3.AllowSearch || !nb3.SearchWebAndImage || !nb3.SupportsSystem || !nb3.GlobalEndpointOnly ||
		!reflect.DeepEqual(nb3.SupportedSizes, []string{"1K", "2K", "4K", "8K"}) ||
		nb3.DefaultSize != "1K" || nb3.DefaultRatio != "auto" || !nb3.AllowAutoRatio || !nb3.HybridTextImage {
		t.Fatalf("gemini-nano-banana-3 spec mismatch: %+v", nb3)
	}

	imgChecks := []struct {
		name        string
		inputLimit  int
		maxOut      int
		allowTemp   bool
		maxTemp     float64
		allowSearch bool
		webAndImg   bool
		mech        string
		levels      []string
		sizes       []string
		autoRatio   bool
		defRatio    string
		hybrid      bool
	}{
		{"gemini-nano-banana-2.1", 131072, 32768, false, 0, true, true, ThinkingMechanismLevel, []string{"MINIMAL", "MEDIUM", "HIGH"}, []string{"1K", "2K", "4K"}, false, "1:1", true},
		{"gemini-3.1-flash-lite-image", 65536, 4096, true, 1.0, false, false, ThinkingMechanismLevel, []string{"MINIMAL", "HIGH"}, []string{"1K"}, true, "auto", true},
		{"gemini-3.1-flash-image", 131072, 32768, true, 2.0, true, true, ThinkingMechanismLevel, []string{"MINIMAL", "HIGH"}, []string{"512", "1K", "2K", "4K"}, true, "auto", true},
		{"gemini-3-pro-image", 65536, 32768, true, 2.0, true, false, ThinkingMechanismLevel, []string{"HIGH"}, []string{"1K", "2K", "4K"}, false, "1:1", true},
		{"gemini-2.5-flash-image", 65536, 32768, true, 2.0, false, false, ThinkingMechanismNone, nil, []string{"1K", "2K", "4K"}, false, "1:1", true},
	}
	for _, tc := range imgChecks {
		spec, ok := ResolveModelSpec(tc.name)
		if !ok {
			t.Fatalf("ResolveModelSpec(%q) not found", tc.name)
		}
		if spec.Family != ModelFamilyImage || spec.InputTokenLimit != tc.inputLimit || spec.MaxOutputTokens != tc.maxOut {
			t.Errorf("%s basic image mismatch: %+v", tc.name, spec)
		}
		if spec.AllowTemperature != tc.allowTemp || spec.MaxTemperature != tc.maxTemp || spec.AllowTopP != tc.allowTemp {
			t.Errorf("%s image sampling mismatch: %+v", tc.name, spec)
		}
		if spec.AllowSearch != tc.allowSearch || spec.SearchWebAndImage != tc.webAndImg {
			t.Errorf("%s image search mismatch: allow=%v webImg=%v", tc.name, spec.AllowSearch, spec.SearchWebAndImage)
		}
		if spec.ThinkingMechanism != tc.mech || !reflect.DeepEqual(spec.AllowedLevels, tc.levels) {
			t.Errorf("%s image thinking mismatch: %s %v", tc.name, spec.ThinkingMechanism, spec.AllowedLevels)
		}
		if !reflect.DeepEqual(spec.SupportedSizes, tc.sizes) || spec.AllowAutoRatio != tc.autoRatio || spec.DefaultRatio != tc.defRatio || spec.HybridTextImage != tc.hybrid {
			t.Errorf("%s image params mismatch: sizes=%v auto=%v defRatio=%s hybrid=%v", tc.name, spec.SupportedSizes, spec.AllowAutoRatio, spec.DefaultRatio, spec.HybridTextImage)
		}
	}

	// 核对 5 个音频模型
	audioChecks := []struct {
		name       string
		inputLimit int
		maxOut     int
	}{
		{"gemini-3.8-flash-tts", 8192, 16384},
		{"gemini-3.8-flash-lite-tts", 8192, 16384},
		{"gemini-3.1-flash-tts-preview", 1048576, 65536},
		{"gemini-2.5-flash-tts", 1048576, 65536},
		{"gemini-2.5-pro-preview-tts", 1048576, 65536},
	}
	for _, tc := range audioChecks {
		spec, ok := ResolveModelSpec(tc.name)
		if !ok {
			t.Fatalf("ResolveModelSpec(%q) not found", tc.name)
		}
		if spec.Family != ModelFamilyAudio || spec.InputTokenLimit != tc.inputLimit || spec.MaxOutputTokens != tc.maxOut || spec.ThinkingMechanism != ThinkingMechanismNone {
			t.Errorf("%s audio mismatch: %+v", tc.name, spec)
		}
	}
}

func TestModelSpecPresets(t *testing.T) {
	presets := ModelSpecPresets()
	if len(presets) < 7 {
		t.Fatalf("expected at least 7 presets, got %d", len(presets))
	}
	wantIDs := []string{
		"gemini4_long_decode",
		"gemini4_xhigh",
		"gemini38_flash",
		"gemini35_flash",
		"gemini25_budget",
		"nano_banana_3",
		"image_standard",
		"audio_tts",
	}
	gotIDs := make(map[string]ModelSpecPreset, len(presets))
	for _, p := range presets {
		if p.ID == "" || p.Label == "" || p.Description == "" {
			t.Fatalf("preset missing metadata: %+v", p)
		}
		norm, err := ValidateAndNormalizeModelSpec(p.Spec)
		if err != nil {
			t.Fatalf("preset %s invalid spec: %v", p.ID, err)
		}
		if !reflect.DeepEqual(norm, p.Spec) {
			t.Fatalf("preset %s not normalized", p.ID)
		}
		gotIDs[p.ID] = p
	}
	for _, id := range wantIDs {
		if _, ok := gotIDs[id]; !ok {
			t.Errorf("missing expected preset %q", id)
		}
	}
	for i, id := range wantIDs {
		spec := gotIDs[id].Spec
		if spec.ThoughtSignatureFallback == nil || *spec.ThoughtSignatureFallback != (i < 4) {
			t.Errorf("unexpected thought signature fallback in preset %s", id)
		}
	}

	// 修改返回切片不影响下次获取
	presets[0].Spec.AllowedLevels[0] = "MUTATED"
	fresh := ModelSpecPresets()
	if fresh[0].Spec.AllowedLevels[0] == "MUTATED" {
		t.Fatal("ModelSpecPresets leaked mutable slice reference")
	}
}

func TestModelSpecThoughtSignatureFallbackDefaultsAndOverride(t *testing.T) {
	setupIsolatedModelsFile(t, `{"models":["gemini-4-argon","gemini-3.5-flash"],"specs":{"gemini-4-argon":{"family":"text","supports_tools":true,"thought_signature_fallback":false},"gemini-3.5-flash":{"family":"text","supports_tools":true}}}`)
	for model, want := range map[string]bool{
		"gemini-4-argon": false, "gemini-helium": true, "gemini-3.5-flash": true, "gemini-3.1-flash-lite": true,
		"gemini-5-future": true, "gemini-2.5-flash": false, "gemini-3-pro-image": false, "gemini-3.1-flash-tts-preview": false,
	} {
		spec, _ := ResolveModelSpec(model)
		if spec.ThoughtSignatureFallback == nil || *spec.ThoughtSignatureFallback != want {
			t.Errorf("%s unexpected thought signature fallback setting: %v", model, spec.ThoughtSignatureFallback)
		}
	}
	for model, want := range map[string]bool{"gemini-4-argon": false, "gemini-3.5-flash": true} {
		configured := CustomModelSpecs()[model].ThoughtSignatureFallback
		if configured == nil || *configured != want {
			t.Errorf("%s admin view must include the resolved value", model)
		}
	}
}

func TestCloneModelSpecDeepCopy(t *testing.T) {
	orig := ModelSpec{
		Family:             ModelFamilyImage,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		AllowedLevels:      []string{"MINIMAL", "HIGH"},
		SupportedSizes:     []string{"1K", "2K"},
		SupportedRatios:    []string{"1:1", "16:9"},
		SupportedMimes:     []string{"image/png"},
	}
	cp := CloneModelSpec(orig)
	*cp.DefaultTemperature = 0.2
	*cp.DefaultTopP = 0.3
	cp.AllowedLevels[0] = "LOW"
	cp.SupportedSizes[0] = "4K"
	cp.SupportedRatios[0] = "4:3"
	cp.SupportedMimes[0] = "image/jpeg"

	if *orig.DefaultTemperature != 1.0 || *orig.DefaultTopP != 0.95 ||
		orig.AllowedLevels[0] != "MINIMAL" || orig.SupportedSizes[0] != "1K" ||
		orig.SupportedRatios[0] != "1:1" || orig.SupportedMimes[0] != "image/png" {
		t.Fatalf("CloneModelSpec did not deep copy: orig=%+v", orig)
	}
}

func TestValidateAndNormalizeModelSpec(t *testing.T) {
	t.Run("normalizes and deduplicates slices and defaults", func(t *testing.T) {
		in := ModelSpec{
			Family:             " TEXT ",
			AllowTemperature:   true,
			DefaultTemperature: f64ptr(0.7),
			AllowTopP:          true,
			DefaultTopP:        f64ptr(0.9),
			ThinkingMechanism:  " LEVEL ",
			AllowedLevels:      []string{" low ", "HIGH", "LOW", "", "medium"},
			SupportedSizes:     []string{" 1k ", "2K", "1K"},
			SupportedRatios:    []string{" AUTO ", "1:1", "auto"},
			SupportedMimes:     []string{" Image/PNG ", "image/png", "image/jpeg"},
			DefaultSize:        " 2k ",
			DefaultRatio:       " AUTO ",
		}
		got, err := ValidateAndNormalizeModelSpec(in)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Family != ModelFamilyText || got.InputTokenLimit != 1048576 || got.MaxOutputTokens != 65536 {
			t.Fatalf("defaults not filled: %+v", got)
		}
		if got.MaxTemperature != 2.0 || got.MaxTopP != 1.0 {
			t.Fatalf("sampling max defaults not filled: %+v", got)
		}
		if got.ThinkingMechanism != ThinkingMechanismLevel || !reflect.DeepEqual(got.AllowedLevels, []string{"LOW", "HIGH", "MEDIUM"}) {
			t.Fatalf("thinking levels not normalized: %+v", got)
		}
		if !reflect.DeepEqual(got.SupportedSizes, []string{"1K", "2K"}) ||
			!reflect.DeepEqual(got.SupportedRatios, []string{"auto", "1:1"}) ||
			!reflect.DeepEqual(got.SupportedMimes, []string{"image/png", "image/jpeg"}) ||
			got.DefaultSize != "2K" || got.DefaultRatio != "auto" {
			t.Fatalf("image fields not normalized: %+v", got)
		}
	})

	t.Run("minimal image spec gets conservative defaults", func(t *testing.T) {
		got, err := ValidateAndNormalizeModelSpec(ModelSpec{Family: ModelFamilyImage})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.MaxOutputTokens != 32768 || got.DefaultSize != "1K" || got.DefaultRatio != "1:1" ||
			len(got.SupportedSizes) == 0 || len(got.SupportedRatios) == 0 || len(got.SupportedMimes) == 0 {
			t.Fatalf("image defaults missing: %+v", got)
		}
	})

	t.Run("rejects invalid specs", func(t *testing.T) {
		badCases := []struct {
			name string
			spec ModelSpec
		}{
			{"empty family", ModelSpec{}},
			{"unknown family", ModelSpec{Family: "video"}},
			{"negative input limit", ModelSpec{Family: ModelFamilyText, InputTokenLimit: -1}},
			{"negative output limit", ModelSpec{Family: ModelFamilyText, MaxOutputTokens: -10}},
			{"negative budget", ModelSpec{Family: ModelFamilyText, ThinkingMechanism: ThinkingMechanismBudget, MaxThinkingBudget: -5}},
			{"negative wait sec", ModelSpec{Family: ModelFamilyText, ExpressAttemptWaitSec: -1}},
			{"negative max temp", ModelSpec{Family: ModelFamilyText, AllowTemperature: true, MaxTemperature: -0.1}},
			{"nan max temp", ModelSpec{Family: ModelFamilyText, AllowTemperature: true, MaxTemperature: math.NaN()}},
			{"default temp exceeds max", ModelSpec{Family: ModelFamilyText, AllowTemperature: true, MaxTemperature: 1.0, DefaultTemperature: f64ptr(1.5)}},
			{"negative default temp", ModelSpec{Family: ModelFamilyText, DefaultTemperature: f64ptr(-0.5)}},
			{"topP over 1", ModelSpec{Family: ModelFamilyText, AllowTopP: true, MaxTopP: 1.2}},
			{"default topP exceeds max", ModelSpec{Family: ModelFamilyText, AllowTopP: true, MaxTopP: 0.8, DefaultTopP: f64ptr(0.9)}},
			{"invalid thinking mechanism", ModelSpec{Family: ModelFamilyText, ThinkingMechanism: "magic"}},
			{"invalid allowed level", ModelSpec{Family: ModelFamilyText, ThinkingMechanism: ThinkingMechanismLevel, AllowedLevels: []string{"ULTRA"}}},
		}
		for _, tc := range badCases {
			if _, err := ValidateAndNormalizeModelSpec(tc.spec); err == nil {
				t.Errorf("case %q: expected validation error, got nil", tc.name)
			}
		}
	})
}

func TestResolveModelSpec_Fallbacks(t *testing.T) {
	setupIsolatedModelsFile(t, "")

	t.Run("gemini-5 future text fallback infers native tool protocol", func(t *testing.T) {
		spec, ok := ResolveModelSpec("google/gemini-5-future-preview")
		if ok {
			t.Fatal("expected ok=false for unknown model")
		}
		if spec.Family != ModelFamilyText || spec.MaxOutputTokens != 65536 ||
			!spec.AllowTopK || !spec.AllowPenalty ||
			spec.ThinkingMechanism != ThinkingMechanismLevel ||
			!reflect.DeepEqual(spec.AllowedLevels, []string{"LOW", "MEDIUM", "HIGH"}) ||
			!spec.AllowSearch || !spec.SearchAutoBindMaps || !spec.AllowCodeExec ||
			!spec.SupportsTools || !spec.SupportsSystem ||
			!spec.NativeToolProtocol || !spec.SupportsArgumentStream || !spec.ConvertTrailingPrefill {
			t.Fatalf("unexpected gemini-5 fallback spec: %+v", spec)
		}
	})

	t.Run("gemini-3.1-flash-lite variant disables argument stream", func(t *testing.T) {
		spec, ok := ResolveModelSpec("gemini-3.1-flash-lite-exp")
		if ok {
			t.Fatal("expected ok=false")
		}
		if !spec.NativeToolProtocol || spec.SupportsArgumentStream || !spec.ConvertTrailingPrefill {
			t.Fatalf("unexpected flash-lite fallback: %+v", spec)
		}
	})

	t.Run("gemini-2.0 and non-gemini fallback disables native tool protocol", func(t *testing.T) {
		for _, m := range []string{"gemini-2.0-flash", "unknown-model-12345"} {
			spec, ok := ResolveModelSpec(m)
			if ok {
				t.Fatalf("%s expected ok=false", m)
			}
			if spec.NativeToolProtocol || spec.SupportsArgumentStream || spec.ConvertTrailingPrefill {
				t.Fatalf("%s should not infer native tool protocol: %+v", m, spec)
			}
		}
	})

	t.Run("unknown image fallback matches ImageSpecFor", func(t *testing.T) {
		spec, ok := ResolveModelSpec("gemini-9-future-image")
		if ok {
			t.Fatal("expected ok=false")
		}
		if spec.Family != ModelFamilyImage || spec.MaxOutputTokens != 32768 ||
			!spec.AllowTemperature || spec.MaxTemperature != 2.0 ||
			!reflect.DeepEqual(spec.SupportedSizes, []string{"1K"}) ||
			spec.AllowAutoRatio || spec.AllowSearch || spec.ThinkingMechanism != ThinkingMechanismNone ||
			!spec.HybridTextImage {
			t.Fatalf("unexpected image fallback: %+v", spec)
		}

		proImg, _ := ResolveModelSpec("gemini-9-pro-image")
		if proImg.HybridTextImage {
			t.Fatal("pro-image fallback should have HybridTextImage=false")
		}
	})

	t.Run("unknown tts fallback is audio", func(t *testing.T) {
		spec, ok := ResolveModelSpec("gemini-9-future-tts")
		if ok {
			t.Fatal("expected ok=false")
		}
		if spec.Family != ModelFamilyAudio || spec.MaxOutputTokens != 65536 || spec.ThinkingMechanism != ThinkingMechanismNone {
			t.Fatalf("unexpected audio fallback: %+v", spec)
		}
	})
}

func TestModelsJSON_CustomSpecsLifecycleAndCompatibility(t *testing.T) {
	path := setupIsolatedModelsFile(t, `{"models":["gemini-4-argon","gemini-5-custom"],"alias_map":{"argon":"gemini-4-argon"}}`)

	// 1. 未含 specs 字段的 models.json 正常加载。
	if custom := CustomModelSpecs(); len(custom) != 0 {
		t.Fatalf("expected empty custom specs for legacy models.json, got %+v", custom)
	}
	eff := EffectiveModelSpecs()
	if _, ok := eff["gemini-5-custom"]; !ok {
		t.Fatal("EffectiveModelSpecs should include inferred spec for custom model listed in BaseModels")
	}
	if _, ok := eff["gemini-4-argon"]; !ok {
		t.Fatal("EffectiveModelSpecs should include built-in models")
	}

	// 2. WriteModelsWithSpecs 保存自定义覆写与非关键字命名的图像/音频模型
	customSpecs := map[string]ModelSpec{
		"models/gemini-4-argon@001": {
			Family:                 ModelFamilyText,
			InputTokenLimit:        2097152,
			MaxOutputTokens:        524288,
			ThinkingMechanism:      ThinkingMechanismLevel,
			AllowedLevels:          []string{"LOW", "HIGH"},
			AllowSearch:            true,
			SearchAutoBindMaps:     false,
			ConvertTrailingPrefill: false,
			ExpressAttemptWaitSec:  180,
		},
		"aurora-painter": {
			Family:            ModelFamilyImage,
			AllowSearch:       true,
			SearchWebAndImage: true,
			SupportedSizes:    []string{"1K", "2K"},
			DefaultSize:       "2K",
			HybridTextImage:   true,
		},
		"aurora-voice": {
			Family: ModelFamilyAudio,
		},
	}
	if err := WriteModelsWithSpecs(
		[]string{"gemini-4-argon", "aurora-painter", "aurora-voice"},
		map[string]string{"argon": "gemini-4-argon"},
		customSpecs,
	); err != nil {
		t.Fatalf("WriteModelsWithSpecs failed: %v", err)
	}

	// 验证 ResolveModelSpec 优先命中自定义 specs
	gotArgon, ok := ResolveModelSpec("gemini-4-argon")
	if !ok || gotArgon.InputTokenLimit != 2097152 || gotArgon.MaxOutputTokens != 524288 ||
		gotArgon.SearchAutoBindMaps || gotArgon.ConvertTrailingPrefill || gotArgon.ExpressAttemptWaitSec != 180 {
		t.Fatalf("custom override for gemini-4-argon did not take effect: ok=%v spec=%+v", ok, gotArgon)
	}

	// 验证自定义非 image/tts 命名的家族识别与 ModelsWithVariants
	if !IsImageModelName("aurora-painter") {
		t.Fatal("IsImageModelName should recognize custom image family model without 'image' keyword")
	}
	if isTextModelName("aurora-painter") {
		t.Fatal("isTextModelName should return false for custom image family model")
	}
	if isTextModelName("aurora-voice") {
		t.Fatal("isTextModelName should return false for custom audio family model")
	}
	variants := ModelsWithVariants()
	if contains(variants, "aurora-painter-假流式") || contains(variants, "aurora-painter-抗截断") || contains(variants, "aurora-painter-抗截断与搜索") {
		t.Fatalf("custom image model should not get text variants: %v", variants)
	}
	if contains(variants, "aurora-voice-假流式") || contains(variants, "aurora-voice-抗截断") || contains(variants, "aurora-voice-搜索") {
		t.Fatalf("custom audio model should not get text variants: %v", variants)
	}
	if !contains(variants, "aurora-painter") || !contains(variants, "aurora-voice") {
		t.Fatalf("custom models missing from ModelsWithVariants: %v", variants)
	}
	// customSpecs 中 gemini-4-argon 未开启 SupportsTools，故仅产出原生名、-假流式、-搜索，不产出 -抗截断 / -抗截断与搜索。
	if !contains(variants, "argon") || !contains(variants, "argon-假流式") || !contains(variants, "argon-搜索") ||
		contains(variants, "argon-抗截断") || contains(variants, "argon-抗截断与搜索") || contains(variants, "gemini-4-argon") {
		t.Fatalf("text model alias variants missing: %v", variants)
	}

	// 开启 SupportsTools 后，应同时产出 -抗截断 与 -抗截断与搜索。
	customWithTools := customSpecs["models/gemini-4-argon@001"]
	customWithTools.SupportsTools = true
	customSpecs["models/gemini-4-argon@001"] = customWithTools
	if err := WriteModelsWithSpecs(
		[]string{"gemini-4-argon", "aurora-painter", "aurora-voice"},
		map[string]string{"argon": "gemini-4-argon"},
		customSpecs,
	); err != nil {
		t.Fatalf("WriteModelsWithSpecs with tools failed: %v", err)
	}
	variantsWithTools := ModelsWithVariants()
	if !contains(variantsWithTools, "argon-抗截断") || !contains(variantsWithTools, "argon-抗截断与搜索") {
		t.Fatalf("SupportsTools=true text model missing anti-truncate variants: %v", variantsWithTools)
	}

	// 3. WriteModels（无 specs 参数）必须保留已有 specs
	if err := WriteModels([]string{"gemini-4-argon", "aurora-painter"}, map[string]string{}); err != nil {
		t.Fatalf("WriteModels failed: %v", err)
	}
	kept := CustomModelSpecs()
	if len(kept) != 3 || kept["gemini-4-argon"].ExpressAttemptWaitSec != 180 {
		t.Fatalf("WriteModels wiped existing specs: %+v", kept)
	}

	// 4. WriteModelsWithSpecs 传入非法规格必须拒绝且不污染磁盘
	if err := WriteModelsWithSpecs([]string{"gemini-4-argon"}, nil, map[string]ModelSpec{
		"bad-model": {Family: "invalid"},
	}); err == nil {
		t.Fatal("expected error for invalid spec")
	}
	if err := WriteModelsWithSpecs([]string{"gemini-4-argon"}, nil, map[string]ModelSpec{
		"   ": {Family: ModelFamilyText},
	}); err == nil {
		t.Fatal("expected error for empty spec key")
	}
	if stillKept := CustomModelSpecs(); len(stillKept) != 3 {
		t.Fatalf("failed write mutated existing specs: %+v", stillKept)
	}

	// 5. WriteModelsWithSpecs 传入空 map {} 清空自定义 specs 恢复内置默认
	if err := WriteModelsWithSpecs([]string{"gemini-4-argon"}, nil, map[string]ModelSpec{}); err != nil {
		t.Fatalf("WriteModelsWithSpecs empty map failed: %v", err)
	}
	if cleared := CustomModelSpecs(); len(cleared) != 0 {
		t.Fatalf("expected empty custom specs after reset, got %+v", cleared)
	}
	reverted, ok := ResolveModelSpec("gemini-4-argon")
	if !ok || reverted.MaxOutputTokens != 1048576 || !reverted.SearchAutoBindMaps {
		t.Fatalf("gemini-4-argon did not revert to builtin: %+v", reverted)
	}

	// 核对磁盘 JSON 干净（空 specs 不写出）
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var diskObj map[string]any
	if err := json.Unmarshal(raw, &diskObj); err != nil {
		t.Fatal(err)
	}
	if _, hasSpecs := diskObj["specs"]; hasSpecs {
		t.Fatalf("expected specs key omitted when empty, got %s", string(raw))
	}
}

func TestLoadModelsFile_IgnoresInvalidSingleSpecGracefully(t *testing.T) {
	setupIsolatedModelsFile(t, `{
		"models": ["gemini-4-argon", "custom-ok"],
		"specs": {
			"custom-ok": {"family": "text", "max_output_tokens": 131072, "allow_search": true},
			"custom-bad": {"family": "nonexistent"},
			"   ": {"family": "text"}
		}
	}`)

	custom := CustomModelSpecs()
	if len(custom) != 1 {
		t.Fatalf("expected only 1 valid custom spec, got %+v", custom)
	}
	spec, ok := ResolveModelSpec("custom-ok")
	if !ok || spec.MaxOutputTokens != 131072 || !spec.AllowSearch {
		t.Fatalf("valid custom spec failed to load: ok=%v spec=%+v", ok, spec)
	}
}

func TestModelSpec_JSONRoundTripAndConcurrentReads(t *testing.T) {
	setupIsolatedModelsFile(t, "")
	orig, _ := ResolveModelSpec("gemini-3.1-flash-image")
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	// 验证关键 JSON 键名精确符合契约
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"family", "input_token_limit", "max_output_tokens",
		"allow_temperature", "max_temperature", "default_temperature",
		"allow_top_p", "max_top_p", "default_top_p",
		"allow_top_k", "allow_penalty",
		"thinking_mechanism", "allowed_levels",
		"allow_search", "search_auto_bind_maps", "search_web_and_image",
		"allow_code_execution", "supports_tools", "supports_system",
		"native_tool_protocol", "thought_signature_fallback", "supports_argument_stream",
		"convert_trailing_prefill", "reject_explicit_cache",
		"supported_sizes", "supported_ratios", "supported_mimes",
		"default_size", "default_ratio", "allow_auto_ratio", "hybrid_text_image",
	} {
		if _, exists := m[key]; !exists {
			t.Errorf("JSON output missing expected key %q: %s", key, string(data))
		}
	}

	var decoded ModelSpec
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, orig) {
		t.Fatalf("JSON round trip mismatch:\ngot:  %+v\nwant: %+v", decoded, orig)
	}

	// 并发读写安全验证
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				s, _ := ResolveModelSpec("gemini-4-argon")
				if len(s.AllowedLevels) > 0 {
					s.AllowedLevels[0] = "MUTATED"
				}
				_ = BuiltinModelSpecs()
				_ = CustomModelSpecs()
				_ = EffectiveModelSpecs()
				_ = ModelSpecPresets()
			}
		}()
	}
	wg.Wait()

	check, _ := ResolveModelSpec("gemini-4-argon")
	if check.AllowedLevels[0] != "LOW" {
		t.Fatalf("concurrent mutation leaked into cache: %v", check.AllowedLevels)
	}
}

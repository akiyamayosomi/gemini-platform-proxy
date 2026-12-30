package config

import (
	"encoding/json"
	"math"
	"testing"
)

func TestModelPricesValidationAndUnknownVersusFree(t *testing.T) {
	var value any
	_ = json.Unmarshal([]byte(`[{"model":" model ","input_per_million":0,"output_per_million":2.5,"cached_input_per_million":null}]`), &value)
	prices, err := ParseModelPrices(value)
	if err != nil || len(prices) != 1 || prices[0].Model != "model" || prices[0].InputPerMillion == nil || *prices[0].InputPerMillion != 0 || prices[0].CachedInputPerMillion != nil {
		t.Fatal(prices, err)
	}
	for _, raw := range []string{`{}`, `[{"model":""}]`, `[{"model":"m"},{"model":"m"}]`, `[{"model":"m","input_per_million":-1}]`, `[{"model":"m","output_per_million":"bad"}]`, `[{"model":"m","currency":"CNY"}]`} {
		_ = json.Unmarshal([]byte(raw), &value)
		if _, err := ParseModelPrices(value); err == nil {
			t.Fatal("accepted invalid price", raw)
		}
	}
}

func TestDefaultModelPricesCoverageAndValidity(t *testing.T) {
	prices := DefaultModelPrices()
	builtins := BuiltinModelSpecs()

	if len(prices) != len(builtins) {
		t.Fatalf("DefaultModelPrices count=%d, want %d (must match BuiltinModelSpecs)", len(prices), len(builtins))
	}

	// 验证整个默认表能通过 JSON 往返与 ParseModelPrices 校验（无重复/无负数/无 NaN/Inf）。
	rawBytes, err := json.Marshal(prices)
	if err != nil {
		t.Fatalf("marshal DefaultModelPrices: %v", err)
	}
	var generic any
	if err := json.Unmarshal(rawBytes, &generic); err != nil {
		t.Fatalf("unmarshal generic: %v", err)
	}
	parsed, err := ParseModelPrices(generic)
	if err != nil {
		t.Fatalf("ParseModelPrices rejected DefaultModelPrices: %v", err)
	}
	if len(parsed) != len(prices) {
		t.Fatalf("roundtrip count mismatch: got %d want %d", len(parsed), len(prices))
	}

	byModel := make(map[string]ModelPrice, len(prices))
	for _, p := range prices {
		if _, dup := byModel[p.Model]; dup {
			t.Fatalf("duplicate default price for model %q", p.Model)
		}
		byModel[p.Model] = p
	}

	// 100% 覆盖 defaultModels
	for _, m := range defaultModels {
		if _, ok := byModel[m]; !ok {
			t.Errorf("defaultModels entry %q missing from DefaultModelPrices()", m)
		}
	}

	// 100% 覆盖 builtinModelSpecs 并按模型家族校验字段合法性
	for name, spec := range builtins {
		p, ok := byModel[name]
		if !ok {
			t.Errorf("builtinModelSpecs entry %q missing from DefaultModelPrices()", name)
			continue
		}
		if p.InputPerMillion == nil || *p.InputPerMillion <= 0 || math.IsNaN(*p.InputPerMillion) || math.IsInf(*p.InputPerMillion, 0) {
			t.Errorf("%s invalid InputPerMillion: %v", name, p.InputPerMillion)
		}
		if p.OutputPerMillion == nil || *p.OutputPerMillion <= 0 || math.IsNaN(*p.OutputPerMillion) || math.IsInf(*p.OutputPerMillion, 0) {
			t.Errorf("%s invalid OutputPerMillion: %v", name, p.OutputPerMillion)
		}
		if spec.Family == ModelFamilyText {
			if p.CachedInputPerMillion == nil || *p.CachedInputPerMillion <= 0 || *p.CachedInputPerMillion > *p.InputPerMillion {
				t.Errorf("text model %s invalid CachedInputPerMillion: %v (input=%v)", name, p.CachedInputPerMillion, p.InputPerMillion)
			}
		} else if p.CachedInputPerMillion != nil {
			t.Errorf("non-text model %s (%s) should have nil CachedInputPerMillion, got %v", name, spec.Family, *p.CachedInputPerMillion)
		}
	}

	// 抽核核心代表模型的 2026-12 官方 Standard 价格
	spotChecks := []struct {
		model  string
		in     float64
		out    float64
		cached *float64
	}{
		{"gemini-4-argon", 4, 20, FloatPtr(0.2)},
		{"gemini-4-carbon", 4, 20, FloatPtr(0.2)},
		{"gemini-4-neon", 3, 15, FloatPtr(0.15)},
		{"gemini-4-hydrogen", 1.5, 7.5, FloatPtr(0.075)},
		{"gemini-helium", 1.5, 7.5, FloatPtr(0.075)},
		{"gemini-3.8-flash", 0.75, 3.75, FloatPtr(0.075)},
		{"gemini-3.5-flash", 1.5, 9, FloatPtr(0.15)},
		{"gemini-3.5-flash-lite", 0.3, 2.5, FloatPtr(0.03)},
		{"gemini-3.1-pro-preview", 2, 12, FloatPtr(0.2)},
		{"gemini-3.1-pro-preview-customtools", 2, 12, FloatPtr(0.2)},
		{"gemini-3.1-flash-lite", 0.25, 1.5, FloatPtr(0.025)},
		{"gemini-3-flash-preview", 0.5, 3, FloatPtr(0.05)},
		{"gemini-2.5-pro", 1.25, 10, FloatPtr(0.125)},
		{"gemini-2.5-flash", 0.3, 2.5, FloatPtr(0.03)},
		{"gemini-2.5-flash-lite", 0.1, 0.4, FloatPtr(0.01)},
		{"gemini-nano-banana-3", 1.5, 30, nil},
		{"gemini-nano-banana-2.1", 1.5, 30, nil},
		{"gemini-3.1-flash-image", 0.5, 60, nil},
		{"gemini-3.1-flash-lite-image", 0.25, 30, nil},
		{"gemini-3-pro-image", 2, 120, nil},
		{"gemini-2.5-flash-image", 0.3, 30, nil},
		{"gemini-3.8-flash-tts", 0.5, 9, nil},
		{"gemini-3.8-flash-lite-tts", 0.5, 6, nil},
		{"gemini-3.1-flash-tts-preview", 1, 20, nil},
		{"gemini-2.5-flash-tts", 0.5, 10, nil},
		{"gemini-2.5-pro-preview-tts", 1, 20, nil},
	}
	for _, tc := range spotChecks {
		p, ok := byModel[tc.model]
		if !ok {
			t.Fatalf("missing spot check model %q", tc.model)
		}
		if *p.InputPerMillion != tc.in || *p.OutputPerMillion != tc.out {
			t.Errorf("%s rate mismatch: got in=%v out=%v, want in=%v out=%v", tc.model, *p.InputPerMillion, *p.OutputPerMillion, tc.in, tc.out)
		}
		if tc.cached == nil && p.CachedInputPerMillion != nil {
			t.Errorf("%s cached=%v, want nil", tc.model, *p.CachedInputPerMillion)
		}
		if tc.cached != nil && (p.CachedInputPerMillion == nil || *p.CachedInputPerMillion != *tc.cached) {
			t.Errorf("%s cached=%v, want %v", tc.model, p.CachedInputPerMillion, *tc.cached)
		}
	}
}

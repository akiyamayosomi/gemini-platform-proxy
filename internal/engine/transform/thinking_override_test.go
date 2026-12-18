package transform

import "testing"

func TestExplicitThinkingModelCapabilities(t *testing.T) {
	for _, tc := range []struct {
		model  string
		levels []string
	}{
		{"gemini-4-argon", []string{"LOW", "MEDIUM", "HIGH"}},
		{"gemini-4-carbon", []string{"LOW", "MEDIUM", "HIGH"}},
		{"gemini-4-neon", []string{"LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.8-flash", []string{"LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.7-flash", []string{"LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.6-flash", []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.5-flash", []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.5-flash-lite", []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.1-flash-lite", []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.1-pro-preview", []string{"LOW", "MEDIUM", "HIGH"}},
		{"gemini-3-flash-preview", []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"}},
		{"gemini-3.1-flash-image", []string{"MINIMAL", "HIGH"}},
		{"gemini-3.1-flash-lite-image", []string{"MINIMAL", "HIGH"}},
		{"gemini-3-pro-image", []string{"HIGH"}},
		{"gemini-3.1-flash-tts-preview", nil},
		{"gemini-2.5-pro", nil},
		{"gemini-2.5-flash-image", nil},
	} {
		for _, level := range []string{"MINIMAL", "LOW", "MEDIUM", "HIGH"} {
			allowed := false
			for _, supported := range tc.levels {
				allowed = allowed || level == supported
			}
			if err := ValidateExplicitThinkingLevel(tc.model, level); (err == nil) != allowed {
				t.Errorf("model=%s level=%s allowed=%v error=%v", tc.model, level, allowed, err)
			}
		}
	}
}

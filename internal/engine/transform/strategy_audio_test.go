package transform

import (
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestAudioStrategy_Prepare(t *testing.T) {
	st := &AudioStrategy{model: "gemini-3.1-flash-tts-preview"}
	req := &GeminiRequest{
		Tools: []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "test"}}}},
		GenerationConfig: &GenerationConfig{
			ThinkingConfig: &ThinkingConfig{ThinkingLevel: "HIGH"},
		},
	}
	st.Prepare(req)

	if len(req.Tools) > 0 {
		t.Fatalf("expected tools to be purged in Prepare, got %v", req.Tools)
	}
	if req.GenerationConfig.ThinkingConfig != nil {
		t.Fatalf("expected thinkingConfig to be purged in Prepare, got %v", req.GenerationConfig.ThinkingConfig)
	}
	if len(req.GenerationConfig.ResponseModalities) != 1 || req.GenerationConfig.ResponseModalities[0] != "AUDIO" {
		t.Fatalf("expected responseModalities AUDIO in Prepare, got %v", req.GenerationConfig.ResponseModalities)
	}
}

func TestAudioStrategy_EnhanceAndValidate(t *testing.T) {
	st := &AudioStrategy{model: "gemini-3.1-flash-tts-preview"}

	t.Run("error policy rejects thinkingConfig on audio model", func(t *testing.T) {
		cfg := &mockConfigProvider{}
		req := &GeminiRequest{
			Tools: []Tool{{FunctionDeclarations: []FunctionDeclaration{{Name: "test"}}}},
			GenerationConfig: &GenerationConfig{
				ThinkingConfig: &ThinkingConfig{ThinkingLevel: "HIGH"},
			},
		}
		st.Enhance(req, cfg)
		if len(req.Tools) > 0 {
			t.Fatalf("expected tools to be purged for TTS model, got %v", req.Tools)
		}
		if len(req.GenerationConfig.ResponseModalities) != 1 || req.GenerationConfig.ResponseModalities[0] != "AUDIO" {
			t.Fatalf("expected responseModalities AUDIO, got %v", req.GenerationConfig.ResponseModalities)
		}
		if err := st.Validate(req); err == nil {
			t.Fatalf("expected Validate to fail on audio thinkingConfig under default error policy")
		}
	})

	t.Run("default and remove policies purge thinkingConfig on audio model", func(t *testing.T) {
		for _, pol := range []string{config.UnsupportedThinkingDefault, config.UnsupportedThinkingRemove} {
			cfg := &mockConfigProvider{unsupportedThinkingPolicy: pol, defaultThinkingLevel: "高"}
			req := &GeminiRequest{
				GenerationConfig: &GenerationConfig{
					ThinkingConfig: &ThinkingConfig{ThinkingLevel: "XHIGH"},
				},
			}
			st.Enhance(req, cfg)
			if req.GenerationConfig.ThinkingConfig != nil {
				t.Fatalf("policy=%s: expected thinkingConfig purged on audio model, got %+v", pol, req.GenerationConfig.ThinkingConfig)
			}
			if err := st.Validate(req); err != nil {
				t.Fatalf("policy=%s: expected Validate to pass, got %v", pol, err)
			}
		}
	})
}

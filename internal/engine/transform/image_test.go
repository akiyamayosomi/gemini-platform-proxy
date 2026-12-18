package transform

import "testing"

func TestImageSizeAllowedFor(t *testing.T) {
	cases := []struct {
		name  string
		model string
		tier  string
		want  bool
	}{
		{"lite-2K unsupported", "gemini-3.1-flash-lite-image", "2K", false},
		{"lite-1K supported", "gemini-3.1-flash-lite-image", "1K", true},
		{"flash-4K supported", "gemini-3.1-flash-image", "4K", true},
		{"flash-512 supported", "gemini-3.1-flash-image", "512", true},
		{"pro-512 unsupported", "gemini-3-pro-image", "512", false},
		{"unknown-1K default", "unknown-model", "1K", true},
		{"unknown-4K unsupported default", "unknown-model", "4K", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ImageSizeAllowedFor(c.model, c.tier); got != c.want {
				t.Errorf("ImageSizeAllowedFor(%q,%q)=%v，期望 %v", c.model, c.tier, got, c.want)
			}
		})
	}
}

func TestBuildTypedImageRequest_All4Models(t *testing.T) {
	t.Run("gemini-2.5-flash-image - 1024x1024 generates 1K and 1:1", func(t *testing.T) {
		typedReq := BuildTypedImageRequest("gemini-2.5-flash-image", "A futuristic city", nil, nil, "1024x1024", "", "", "", "")
		if typedReq.GenerationConfig == nil || typedReq.GenerationConfig.ImageConfig == nil {
			t.Fatalf("expected generationConfig.imageConfig in BuildTypedImageRequest result")
		}
		if typedReq.GenerationConfig.ImageConfig.ImageSize != "1K" {
			t.Errorf("expected typedReq imageSize 1K for gemini-2.5-flash-image, got %v", typedReq.GenerationConfig.ImageConfig.ImageSize)
		}
		if typedReq.GenerationConfig.ImageConfig.AspectRatio != "1:1" {
			t.Errorf("expected AspectRatio 1:1, got %q", typedReq.GenerationConfig.ImageConfig.AspectRatio)
		}
	})

	t.Run("gemini-3-pro-image - 2048x2048 generates 2K", func(t *testing.T) {
		typedReq := BuildTypedImageRequest("gemini-3-pro-image", "A portrait", nil, nil, "2048x2048", "", "", "", "")
		ic := typedReq.GenerationConfig.ImageConfig
		if ic == nil || ic.ImageSize != "2K" {
			t.Errorf("expected ImageSize 2K for gemini-3-pro-image, got %v", ic)
		}
	})

	t.Run("gemini-3.1-flash-lite-image - 2048x2048 downgraded to 1K", func(t *testing.T) {
		typedReq := BuildTypedImageRequest("gemini-3.1-flash-lite-image", "A landscape", nil, nil, "2048x2048", "", "", "", "")
		ic := typedReq.GenerationConfig.ImageConfig
		if ic != nil && ic.ImageSize == "2K" {
			t.Errorf("2K should not be accepted for gemini-3.1-flash-lite-image")
		}
		size := ResolveImageSize(ic.ImageSize, "gemini-3.1-flash-lite-image")
		if size != "1K" {
			t.Errorf("expected resolved image size 1K for lite-image, got %q", size)
		}
	})

	t.Run("gemini-3.1-flash-image - 4096x4096 generates 4K", func(t *testing.T) {
		typedReq := BuildTypedImageRequest("gemini-3.1-flash-image", "A wide mountain view", nil, nil, "4096x4096", "", "", "", "")
		ic := typedReq.GenerationConfig.ImageConfig
		if ic == nil || ic.ImageSize != "4K" {
			t.Errorf("expected ImageSize 4K for gemini-3.1-flash-image, got %v", ic)
		}
	})

	t.Run("gemini-nano-banana-3 - 8192x8192 maps to 8K and custom pixel size strips conflicting aspectRatio and unsupported sampling", func(t *testing.T) {
		typedReq := BuildTypedImageRequest("gemini-nano-banana-3", "An 8K mural", nil, nil, "8192x8192", "", "", "", "")
		ic := typedReq.GenerationConfig.ImageConfig
		if ic == nil || ic.ImageSize != "8K" {
			t.Fatalf("expected ImageSize 8K for gemini-nano-banana-3, got %+v", ic)
		}

		st := &ImageStrategy{model: "gemini-nano-banana-3"}
		temp := 0.7
		topP := 0.9
		topK := 40.0
		pen := 0.5
		seed := int64(42)
		rawReq := &GeminiRequest{
			Contents: []Content{{Role: "user", Parts: []Part{{Text: "draw"}}}},
			GenerationConfig: &GenerationConfig{
				Temperature:      &temp,
				TopP:             &topP,
				TopK:             &topK,
				PresencePenalty:  &pen,
				FrequencyPenalty: &pen,
				Seed:             &seed,
				ThinkingConfig:   &ThinkingConfig{ThinkingLevel: "medium"},
				ImageConfig: &ImageConfig{
					AspectRatio: "16:9",
					ImageSize:   "1024x1536",
				},
			},
		}
		out := st.BuildRESTRequest("gemini-nano-banana-3", rawReq, nil)
		gc := out.GenerationConfig
		if gc == nil {
			t.Fatal("expected GenerationConfig")
		}
		if gc.Temperature != nil || gc.TopP != nil || gc.TopK != nil || gc.Seed != nil || gc.PresencePenalty != nil || gc.FrequencyPenalty != nil {
			t.Fatalf("unsupported sampling params were not stripped for gemini-nano-banana-3: %+v", gc)
		}
		if gc.MaxOutputTokens == nil || *gc.MaxOutputTokens != 65536 {
			t.Fatalf("expected maxOutputTokens=65536, got %v", gc.MaxOutputTokens)
		}
		if gc.ThinkingConfig == nil || gc.ThinkingConfig.ThinkingLevel != "MEDIUM" {
			t.Fatalf("expected thinkingLevel=MEDIUM, got %+v", gc.ThinkingConfig)
		}
		if gc.ImageConfig == nil || gc.ImageConfig.ImageSize != "1024x1536" || gc.ImageConfig.AspectRatio != "" {
			t.Fatalf("expected custom pixel size 1024x1536 with cleared AspectRatio, got %+v", gc.ImageConfig)
		}
	})
}

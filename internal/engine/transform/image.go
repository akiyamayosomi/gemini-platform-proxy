package transform

import (
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ImageModelSpec 描述单个生图模型的白名单能力规格。
type ImageModelSpec struct {
	MaxOutputTokens    int      // 输出 token 上限
	AllowTemperature   bool     // 是否支持 temperature
	MaxTemperature     float64  // 温度上限（lite-image=1.0，其余 2.0）
	DefaultTemperature *float64 // 温度缺省注入值；不支持或留空不注入时为 nil
	AllowTopP          bool     // 是否支持 topP
	MaxTopP            float64  // topP 上限（默认 1.0）
	DefaultTopP        *float64 // topP 缺省注入值；不支持或留空不注入时为 nil
	AllowTopK          bool     // 是否支持 topK
	AllowPenalty       bool     // 是否支持采样惩罚参数
	GlobalEndpointOnly bool     // 是否仅支持 locations/global 端点
	SupportedSizes     map[string]bool
	SupportedRatios    map[string]bool
	SupportedMimes     map[string]bool
	DefaultSize        string
	DefaultRatio       string
	AllowAutoRatio     bool
	AllowSearch        bool
	ThinkingLevels     map[string]bool
	SupportsThinking   bool
	HybridTextImage    bool // 是否允许图文混合输出（放行纯文本流式 Chunk）
	SearchWebAndImage  bool // 是否支持网页与图像双搜
}

// unknownModelWarned 避免同一未知图模型重复刷日志。
//
//nolint:gochecknoglobals
var unknownModelWarned sync.Map

func imageSpecFromConfig(spec config.ModelSpec) ImageModelSpec {
	thinkingLevels := stringSliceToSet(spec.AllowedLevels)
	supportsThinking := spec.ThinkingMechanism != "" &&
		spec.ThinkingMechanism != config.ThinkingMechanismNone &&
		len(thinkingLevels) > 0
	return ImageModelSpec{
		MaxOutputTokens:    spec.MaxOutputTokens,
		AllowTemperature:   spec.AllowTemperature,
		MaxTemperature:     spec.MaxTemperature,
		DefaultTemperature: spec.DefaultTemperature,
		AllowTopP:          spec.AllowTopP,
		MaxTopP:            spec.MaxTopP,
		DefaultTopP:        spec.DefaultTopP,
		AllowTopK:          spec.AllowTopK,
		AllowPenalty:       spec.AllowPenalty,
		GlobalEndpointOnly: spec.GlobalEndpointOnly,
		SupportedSizes:     stringSliceToSet(spec.SupportedSizes),
		SupportedRatios:    stringSliceToSet(spec.SupportedRatios),
		SupportedMimes:     stringSliceToSet(spec.SupportedMimes),
		DefaultSize:        spec.DefaultSize,
		DefaultRatio:       spec.DefaultRatio,
		AllowAutoRatio:     spec.AllowAutoRatio,
		AllowSearch:        spec.AllowSearch,
		ThinkingLevels:     thinkingLevels,
		SupportsThinking:   supportsThinking,
		HybridTextImage:    spec.HybridTextImage,
		SearchWebAndImage:  spec.SearchWebAndImage,
	}
}

func defaultFallbackImageSpec(model string) ImageModelSpec {
	lower := strings.ToLower(strings.TrimSpace(model))
	return ImageModelSpec{
		MaxOutputTokens:    32768,
		AllowTemperature:   true,
		MaxTemperature:     2.0,
		DefaultTemperature: f64ptr(1.0),
		AllowTopP:          true,
		MaxTopP:            1.0,
		DefaultTopP:        f64ptr(0.95),
		SupportedSizes:     map[string]bool{"1K": true},
		SupportedRatios:    imageAspectRatioSupported,
		SupportedMimes:     map[string]bool{"image/png": true, "image/jpeg": true},
		DefaultSize:        "1K",
		DefaultRatio:       "1:1",
		AllowAutoRatio:     false,
		AllowSearch:        false,
		ThinkingLevels:     nil,
		SupportsThinking:   false,
		HybridTextImage:    !strings.Contains(lower, "imagen") && !strings.Contains(lower, "pro-image"),
		SearchWebAndImage:  false,
	}
}

// ImageSpecFor 获取指定图模型的白名单规格（遵循 Go 命名规范，无 Get 前缀）。
// 实时委托 config.ResolveModelSpec 解析（支持 models.json specs 热覆盖）。
func ImageSpecFor(model string) ImageModelSpec {
	spec, found := config.ResolveModelSpec(model)
	if !found {
		if _, loaded := unknownModelWarned.LoadOrStore(model, true); !loaded {
			log.Printf("[Image] 未知图模型 %q，按保守默认（sizes={1K}, ratios=全允许, 不支持搜索与思考）处理", model)
		}
	}
	if spec.Family == config.ModelFamilyImage {
		return imageSpecFromConfig(spec)
	}
	return defaultFallbackImageSpec(model)
}

// ImageSizeAllowedFor 模型是否支持某档位。
func ImageSizeAllowedFor(model, tier string) bool {
	spec := ImageSpecFor(model)
	return spec.SupportedSizes[tier]
}

// IsImageModel 判断模型是否为图像模型（与 config.ResolveModelSpec 的 Family 联动）。
func IsImageModel(model string) bool {
	spec, _ := config.ResolveModelSpec(model)
	return spec.Family == config.ModelFamilyImage
}

// ConfigureOpenAIChatImage requests an image and maps the optional WxH to the
// model's nearest supported ratio and size tier.
func ConfigureOpenAIChatImage(req *GeminiRequest, model, size string) error {
	if req.GenerationConfig == nil {
		req.GenerationConfig = &GenerationConfig{}
	}
	req.GenerationConfig.ResponseModalities = []string{"IMAGE"}
	size = strings.ToLower(strings.TrimSpace(size))
	if size == "" || size == "auto" {
		return nil
	}
	w, h, ok := parseWxH(size)
	if !ok || w <= 0 || h <= 0 {
		return fmt.Errorf("invalid image size %q: expected WIDTHxHEIGHT or auto", size)
	}
	spec := ImageSpecFor(model)
	ratio := sizeToAspectRatio(size)
	if !spec.SupportedRatios[ratio] {
		ratio = ""
		best := math.Inf(1)
		for candidate := range spec.SupportedRatios {
			cw, ch, ok := parseWxH(strings.Replace(candidate, ":", "x", 1))
			if !ok || cw <= 0 || ch <= 0 {
				continue
			}
			distance := math.Abs(math.Log((float64(w) / float64(h)) / (float64(cw) / float64(ch))))
			if distance < best || (distance == best && candidate < ratio) {
				best, ratio = distance, candidate
			}
		}
	}
	tier := sizeToImageSize(size)
	if max(w, h) <= 640 && spec.SupportedSizes["512"] {
		tier = "512"
	}
	if !spec.SupportedSizes[tier] {
		tier = spec.DefaultSize
	}
	req.GenerationConfig.ImageConfig = &ImageConfig{AspectRatio: ratio, ImageSize: tier}
	return nil
}

// ResolveImageSize 返回模型可用的 imageSize：优先使用配置值，不合法则回退到 1K。
func ResolveImageSize(defaultSize, model string) string {
	if ImageSizeAllowedFor(model, defaultSize) {
		return defaultSize
	}
	return "1K"
}

// imageAspectRatioSupported 是 Gemini imageConfig.aspectRatio 接受的比例集合。
//
//nolint:gochecknoglobals // Read-only set
var imageAspectRatioSupported = map[string]bool{
	"auto": true, "1:1": true, "3:2": true, "2:3": true, "3:4": true, "4:3": true,
	"4:5": true, "5:4": true, "9:16": true, "16:9": true,
	"1:4": true, "4:1": true, "1:8": true, "8:1": true, "21:9": true,
}

// InlineImage 是一张上传图片的 inlineData 结构（mimeType + base64 data）。
// 内联图片上传的返回结构。
type InlineImage struct {
	MimeType string
	Data     string
}

// BuildTypedImageRequest 构建图片生成/编辑/变体的 Gemini 强类型请求。
//
//   - prompt 经 buildImagePrompt 拼接尺寸/质量/风格/背景等自然语言约束。
//   - images（编辑/变体的输入图）与 mask（编辑遮罩）以 inlineData 追加（base64 规范化）。
//   - generationConfig.responseModalities 预置为 ["IMAGE"]；按 size 推 aspectRatio / imageSize。
func BuildTypedImageRequest(model, prompt string, images []InlineImage, mask *InlineImage, size, quality, style, background, mode string) *GeminiRequest {
	promptText := buildImagePrompt(prompt, size, quality, style, background, mode, mask != nil)

	parts := []Part{{Text: promptText}}
	for _, img := range images {
		if img.Data != "" && img.MimeType != "" {
			parts = append(parts, Part{
				InlineData: &InlineData{
					MimeType: img.MimeType,
					// DTO 层已归一（InlineData.UnmarshalJSON），此处为幂等防御
					Data: NormalizeBase64(img.Data),
				},
			})
		}
	}
	if mask != nil && mask.Data != "" && mask.MimeType != "" {
		parts = append(parts, Part{Text: "Use the following image as the edit mask when applying the requested change."})
		parts = append(parts, Part{
			InlineData: &InlineData{
				MimeType: mask.MimeType,
				// DTO 层已归一（InlineData.UnmarshalJSON），此处为幂等防御
				Data: NormalizeBase64(mask.Data),
			},
		})
	}

	req := &GeminiRequest{
		Contents: []Content{{Role: "user", Parts: parts}},
		GenerationConfig: &GenerationConfig{
			ResponseModalities: []string{"IMAGE"},
		},
	}

	ic := &ImageConfig{}
	if ar := sizeToAspectRatio(size); ar != "" {
		ic.AspectRatio = ar
	}
	if is := sizeToImageSize(size); is != "" && ImageSizeAllowedFor(model, is) {
		ic.ImageSize = is
	}
	if ic.AspectRatio != "" || ic.ImageSize != "" || ic.OutputMimeType != "" {
		req.GenerationConfig.ImageConfig = ic
	}

	return req
}

// buildImagePrompt 把尺寸/质量/风格/背景/模式约束拼进 prompt。
func buildImagePrompt(prompt, size, quality, style, background, mode string, hasMask bool) string {
	lines := []string{strings.TrimSpace(prompt)}
	switch mode {
	case "edit":
		lines = append(lines, "Edit the provided image according to the prompt while preserving unaffected details.")
	case "variation":
		lines = append(lines, "Create a faithful variation of the provided image.")
	}
	if hasMask {
		lines = append(lines, "Respect the provided mask as the editable region.")
	}
	if appendable(size) {
		lines = append(lines, "Target output size/aspect: "+size+".")
	}
	if appendable(quality) {
		lines = append(lines, "Quality preference: "+quality+".")
	}
	if appendable(style) {
		lines = append(lines, "Style preference: "+style+".")
	}
	if appendable(background) {
		lines = append(lines, "Background preference: "+background+".")
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// appendable 判断一个可选参数是否应拼进 prompt（非空且非 "auto"）。
func appendable(v string) bool {
	return v != "" && strings.ToLower(v) != "auto"
}

// sizeToAspectRatio 把分辨率字符串（WxH 或常见预设）映射到 Gemini aspectRatio：
// 先匹配预设，再用约分 GCD 推比例，不在支持集合内返回 ""。
func sizeToAspectRatio(size string) string {
	if size == "" {
		return ""
	}
	value := strings.ToLower(strings.TrimSpace(size))
	if value == "auto" || value == "" {
		return ""
	}
	switch value {
	case "1024x1024", "1536x1536":
		return "1:1"
	case "1536x1024":
		return "3:2"
	case "1792x1024":
		return "16:9"
	case "1024x1536":
		return "2:3"
	case "1024x1792":
		return "9:16"
	}
	w, h, ok := parseWxH(value)
	if !ok || w <= 0 || h <= 0 {
		return ""
	}
	g := gcd(w, h)
	ratio := strconv.Itoa(w/g) + ":" + strconv.Itoa(h/g)
	if imageAspectRatioSupported[ratio] {
		return ratio
	}
	return ""
}

// sizeToImageSize 把 size 的较大边或档位字符串映射到 512/1K/2K/4K/8K。
func sizeToImageSize(size string) string {
	if size == "" {
		return ""
	}
	trimmed := strings.TrimSpace(size)
	upper := strings.ToUpper(trimmed)
	switch upper {
	case "512", "1K", "2K", "4K", "8K":
		return upper
	}
	value := strings.ToLower(trimmed)
	w, h, ok := parseWxH(value)
	if !ok {
		return ""
	}
	maxSide := max(w, h)
	switch {
	case maxSide > 4096:
		return "8K"
	case maxSide >= 3000:
		return "4K"
	case maxSide >= 1500:
		return "2K"
	default:
		return "1K"
	}
}

// parseCustomImagePixelSize 校验自定义像素尺寸（如 "1024x1536"）：
// 宽高均为 512..2048 整数且总像素 <= 4194304。
func parseCustomImagePixelSize(raw string) (string, bool) {
	w, h, ok := parseWxH(strings.ToLower(strings.TrimSpace(raw)))
	if !ok || w < 512 || w > 2048 || h < 512 || h > 2048 {
		return "", false
	}
	if int64(w)*int64(h) > 4194304 {
		return "", false
	}
	return strconv.Itoa(w) + "x" + strconv.Itoa(h), true
}

// parseWxH 解析 "WxH" 字符串，返回 (w, h, ok)。
func parseWxH(value string) (int, int, bool) {
	parts := strings.SplitN(value, "x", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil {
		return 0, 0, false
	}
	return w, h, true
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	if a < 0 {
		return -a
	}
	return a
}

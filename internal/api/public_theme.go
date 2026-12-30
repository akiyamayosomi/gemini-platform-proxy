package api

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

var (
	safeThemeFontSizeRe  = regexp.MustCompile(`^\d{1,2}(?:\.\d{1,2})?px$`)
	safeThemeHex3Or6Re   = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	safeThemeRGBRe       = regexp.MustCompile(`^rgba?\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})(?:\s*,\s*(?:0|1|0?\.\d+))?\s*\)$`)
	safeThemeGradientRe  = regexp.MustCompile(`^(?:linear|radial)-gradient\([0-9a-zA-Z#%,.\s()-]+\)$`)
	gradientHexExtractRe = regexp.MustCompile(`#[0-9a-fA-F]{3,6}`)
)

const (
	maxBackgroundFileBytes      = 16 << 20
	maxBackgroundMultipartBytes = 17 << 20
	maxBackgroundImageWidth     = 8192
	maxBackgroundImageHeight    = 8192
	maxBackgroundImagePixels    = 25_000_000
)

func validateImageDimensions(w, h int) error {
	if w <= 0 || h <= 0 {
		return errors.New("图片尺寸无效")
	}
	if w > maxBackgroundImageWidth || h > maxBackgroundImageHeight || int64(w)*int64(h) > maxBackgroundImagePixels {
		return errors.New("图片分辨率超出限制（单边不超过 8192 像素且总像素不超过 2500 万）")
	}
	return nil
}

func decodeWebPDimensions(data []byte) (int, int, error) {
	if len(data) < 30 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return 0, 0, errors.New("无效的 WebP 文件头")
	}
	chunk := string(data[12:16])
	switch chunk {
	case "VP8X":
		w := 1 + (int(data[24]) | (int(data[25]) << 8) | (int(data[26]) << 16))
		h := 1 + (int(data[27]) | (int(data[28]) << 8) | (int(data[29]) << 16))
		return w, h, nil
	case "VP8 ":
		// VP8 关键帧偏移 23..25 字节为同步码 0x9d 0x01 0x2a。
		if data[23] != 0x9d || data[24] != 0x01 || data[25] != 0x2a {
			return 0, 0, errors.New("无效的 VP8 WebP 帧头")
		}
		w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
		return w, h, nil
	case "VP8L":
		if data[20] != 0x2f {
			return 0, 0, errors.New("无效的 VP8L WebP 帧头")
		}
		bits := binary.LittleEndian.Uint32(data[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h, nil
	default:
		return 0, 0, errors.New("不支持的 WebP 块格式")
	}
}

func detectAndValidateBackgroundImage(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("上传文件为空")
	}
	if len(data) > maxBackgroundFileBytes {
		return "", errors.New("背景图大小不能超过 16MB")
	}
	mimeType := http.DetectContentType(data)
	var ext string
	switch mimeType {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	default:
		if len(data) >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
			ext = ".webp"
		} else {
			return "", errors.New("仅允许上传 JPEG、PNG、GIF 或 WebP 图片")
		}
	}
	if ext == ".webp" {
		w, h, err := decodeWebPDimensions(data)
		if err != nil {
			return "", err
		}
		if err := validateImageDimensions(w, h); err != nil {
			return "", err
		}
		return ext, nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("无法解析图片头信息，文件可能已损坏")
	}
	if err := validateImageDimensions(cfg.Width, cfg.Height); err != nil {
		return "", err
	}
	return ext, nil
}

type cachedThemeRGB struct {
	r, g, b float64
	ok      bool
}

var serverThemeRGBCache = struct {
	mu      sync.RWMutex
	entries map[string]cachedThemeRGB
}{
	entries: make(map[string]cachedThemeRGB),
}

// isSafeBackgroundCSSValue 校验背景样式是否为受控的本地背景地址、纯色或不含外部 URL 的渐变值。
func isSafeBackgroundCSSValue(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" || len(v) > 256 {
		return false
	}
	if isDisplayBackgroundCSS(v) {
		return true
	}
	if safeThemeHex3Or6Re.MatchString(v) || safeThemeRGBRe.MatchString(v) {
		return true
	}
	lower := strings.ToLower(v)
	if strings.Contains(lower, "url(") || strings.Contains(lower, "expression") {
		return false
	}
	return safeThemeGradientRe.MatchString(v)
}

func injectPageThemeStyle(data []byte, cfg config.ConfigProvider) []byte {
	return injectPageThemeStyleFor(data, cfg, "/status")
}

func injectPageThemeStyleFor(data []byte, cfg config.ConfigProvider, bgPrefix string) []byte {
	bg := "none"
	if cfg != nil {
		if candidate := strings.TrimSpace(backgroundCSSForPrefix(cfg, bgPrefix)); isSafeBackgroundCSSValue(candidate) {
			bg = candidate
		}
	}
	themeDecls := serverThemeCSSDecls(cfg)
	mobileCSS := serverMobileBgMediaCSS(cfg)
	stylePlaceholder := []byte("<style>:root{--bg-img:{{PUBLIC_BACKGROUND_CSS}}}</style>")
	if bytes.Contains(data, stylePlaceholder) {
		replacement := "<style>:root{--bg-img:" + bg + "}"
		if themeDecls != "" {
			replacement += ":root{" + themeDecls + "}"
		}
		replacement += "</style>"
		if mobileCSS != "" {
			replacement += `<style id="gppMobileBgOverride">` + mobileCSS + "</style>"
		}
		data = bytes.ReplaceAll(data, stylePlaceholder, []byte(replacement))
		return bytes.ReplaceAll(data, []byte("{{PUBLIC_BACKGROUND_CSS}}"), []byte(bg))
	}
	placeholder := []byte(":root{--bg-img:{{PUBLIC_BACKGROUND_CSS}}}")
	if bytes.Contains(data, placeholder) {
		replacement := ":root{--bg-img:" + bg + "}"
		if themeDecls != "" {
			replacement += ":root{" + themeDecls + "}"
		}
		if mobileCSS != "" {
			replacement += mobileCSS
		}
		data = bytes.ReplaceAll(data, placeholder, []byte(replacement))
		return bytes.ReplaceAll(data, []byte("{{PUBLIC_BACKGROUND_CSS}}"), []byte(bg))
	}
	data = bytes.ReplaceAll(data, []byte("{{PUBLIC_BACKGROUND_CSS}}"), []byte(bg))
	if (themeDecls != "" || mobileCSS != "") && bytes.Contains(data, []byte("</head>")) {
		var styleTag strings.Builder
		if themeDecls != "" {
			styleTag.WriteString("<style>:root{")
			styleTag.WriteString(themeDecls)
			styleTag.WriteString("}</style>")
		}
		if mobileCSS != "" {
			styleTag.WriteString(`<style id="gppMobileBgOverride">`)
			styleTag.WriteString(mobileCSS)
			styleTag.WriteString("</style>")
		}
		styleTag.WriteString("</head>")
		data = bytes.Replace(data, []byte("</head>"), []byte(styleTag.String()), 1)
	}
	return data
}

// formatThemePercent 将外观百分比格式化为简洁字符串（如 50% / 44.3%），消除尾随零与 -0。
func formatThemePercent(v float64) string {
	return strconv.FormatFloat(config.RoundTo1Decimal(v), 'f', -1, 64) + "%"
}

// serverMobileBgMediaCSS 在启用窄屏/移动端独立背景适配时生成 SSR 媒体查询覆写规则。
func serverMobileBgMediaCSS(cfg config.ConfigProvider) string {
	if cfg == nil || !cfg.MobileBgCustom() {
		return ""
	}
	mobSize := "cover"
	if cfg.MobileBgSize() == "contain" {
		mobSize = "contain"
	}
	mobFocusX := formatThemePercent(cfg.MobileBgFocusX())
	mobFocusY := formatThemePercent(cfg.MobileBgFocusY())
	mobOffsetX := formatThemePercent(cfg.MobileBgOffsetX())
	mobOffsetY := formatThemePercent(cfg.MobileBgOffsetY())
	mobZoom := float64(cfg.MobileBgZoom()) / 100.0
	mobScale := mobZoom
	if cfg.BgBlur() > 0 {
		mobScale = mobZoom * 1.03
	}
	decls := fmt.Sprintf(
		"--bg-size:%s;--bg-pos-x:%s;--bg-pos-y:%s;--bg-pos:%s %s;--bg-zoom:%.2f;--bg-scale:%.4f;--bg-offset-x:%s;--bg-offset-y:%s",
		mobSize, mobFocusX, mobFocusY, mobFocusX, mobFocusY, mobZoom, mobScale, mobOffsetX, mobOffsetY,
	)
	// 同时作用于 :root 与 .bg，确保无 !important 条件下即使前端向 :root 写入行内变量也不会覆盖窄屏规则。
	return "@media (max-width: 650px), (max-aspect-ratio: 1/1){:root{" + decls + "}.bg{" + decls + "}}"
}

// appendExtraBgAppearanceFields 向外观视图 map 补充精准焦点与窄屏独立背景参数。
func appendExtraBgAppearanceFields(m map[string]any, cfg config.ConfigProvider) {
	if m == nil || cfg == nil {
		return
	}
	m["bg_focus_x"] = cfg.BgFocusX()
	m["bg_focus_y"] = cfg.BgFocusY()
	m["mobile_bg_custom"] = cfg.MobileBgCustom()
	m["mobile_bg_size"] = cfg.MobileBgSize()
	m["mobile_bg_focus_x"] = cfg.MobileBgFocusX()
	m["mobile_bg_focus_y"] = cfg.MobileBgFocusY()
	m["mobile_bg_zoom"] = cfg.MobileBgZoom()
	m["mobile_bg_offset_x"] = cfg.MobileBgOffsetX()
	m["mobile_bg_offset_y"] = cfg.MobileBgOffsetY()
}

func serverThemeCSSDecls(cfg config.ConfigProvider) string {
	if cfg == nil {
		return ""
	}
	var parts []string
	if fs := strings.TrimSpace(cfg.FontSize()); safeThemeFontSizeRe.MatchString(fs) {
		parts = append(parts, "--base-font-size:"+fs)
	}
	bgSize := "cover"
	if cfg.BgSize() == "contain" {
		bgSize = "contain"
	}
	bgPosX := formatThemePercent(cfg.BgFocusX())
	bgPosY := formatThemePercent(cfg.BgFocusY())
	zoom := float64(cfg.BgZoom()) / 100.0
	scale := zoom
	if cfg.BgBlur() > 0 {
		scale = zoom * 1.03
	}
	parts = append(parts,
		fmt.Sprintf("--veil-alpha:%.2f", float64(cfg.VeilOpacity())/100.0),
		fmt.Sprintf("--card-alpha:%.2f", float64(cfg.CardOpacity())/100.0),
		fmt.Sprintf("--glass-blur:%dpx", cfg.GlassBlur()),
		fmt.Sprintf("--bg-brightness:%.2f", float64(cfg.BgBrightness())/100.0),
		fmt.Sprintf("--bg-saturate:%.2f", float64(cfg.BgSaturate())/100.0),
		fmt.Sprintf("--bg-blur:%dpx", cfg.BgBlur()),
		fmt.Sprintf("--bg-zoom:%.2f", zoom),
		fmt.Sprintf("--bg-scale:%.4f", scale),
		"--bg-offset-x:"+formatThemePercent(cfg.BgOffsetX()),
		"--bg-offset-y:"+formatThemePercent(cfg.BgOffsetY()),
		"--bg-size:"+bgSize,
		"--bg-pos-x:"+bgPosX,
		"--bg-pos-y:"+bgPosY,
		"--bg-pos:"+bgPosX+" "+bgPosY,
		fmt.Sprintf("--radius:%dpx", cfg.CardRadius()),
	)
	bgR, bgG, bgB, bgOK := resolveServerThemeRGB(cfg)
	if cfg.FontColorType() == "specified" {
		if fcR, fcG, fcB, fcOK := parseHexColor(strings.TrimSpace(cfg.FontColor())); fcOK {
			parts = append(parts, buildThemePaletteDecls(float64(fcR), float64(fcG), float64(fcB), bgR, bgG, bgB, bgOK)...)
			parts = append(parts, "--server-theme:1")
		} else if bgOK {
			parts = append(parts, buildThemePaletteDecls(bgR, bgG, bgB, bgR, bgG, bgB, true)...)
			parts = append(parts, "--server-theme:1")
		}
	} else if bgOK {
		parts = append(parts, buildThemePaletteDecls(bgR, bgG, bgB, bgR, bgG, bgB, true)...)
		parts = append(parts, "--server-theme:1")
	}
	return strings.Join(parts, ";")
}

func resolveServerThemeRGB(cfg config.ConfigProvider) (float64, float64, float64, bool) {
	rawBg := strings.TrimSpace(cfg.BackgroundImage())
	if rawBg == "" {
		return 0, 0, 0, false
	}
	cacheKey := ""
	var load func() (float64, float64, float64, bool)

	if match := publicBackgroundURL.FindStringSubmatch(rawBg); len(match) == 2 {
		src := match[1]
		path, version := localPublicBackground(cfg, src)
		if version == "" {
			// 外部 https 图片或未知路径交由前端脚本计算主题色。
			return 0, 0, 0, false
		}
		if src == "background.jpg" {
			cacheKey = "img:default:" + version
			load = func() (float64, float64, float64, bool) {
				return dominantRGBFromImageBytes(defaultPublicBackground().data)
			}
		} else {
			cacheKey = "img:" + path + ":" + version
			load = func() (float64, float64, float64, bool) {
				raw, err := os.ReadFile(path)
				if err != nil {
					return 0, 0, 0, false
				}
				return dominantRGBFromImageBytes(raw)
			}
		}
	} else {
		cacheKey = "css:" + rawBg
		load = func() (float64, float64, float64, bool) {
			return dominantRGBFromCSSValue(rawBg)
		}
	}

	serverThemeRGBCache.mu.RLock()
	if cached, found := serverThemeRGBCache.entries[cacheKey]; found {
		serverThemeRGBCache.mu.RUnlock()
		return cached.r, cached.g, cached.b, cached.ok
	}
	serverThemeRGBCache.mu.RUnlock()

	r, g, b, ok := load()
	serverThemeRGBCache.mu.Lock()
	if len(serverThemeRGBCache.entries) >= 64 {
		serverThemeRGBCache.entries = make(map[string]cachedThemeRGB)
	}
	serverThemeRGBCache.entries[cacheKey] = cachedThemeRGB{r: r, g: g, b: b, ok: ok}
	serverThemeRGBCache.mu.Unlock()
	return r, g, b, ok
}

func dominantRGBFromCSSValue(bgValue string) (float64, float64, float64, bool) {
	v := strings.TrimSpace(bgValue)
	if strings.Contains(strings.ToLower(v), "gradient") {
		matches := gradientHexExtractRe.FindAllString(v, -1)
		var sumR, sumG, sumB float64
		count := 0
		for _, m := range matches {
			r, g, b, ok := parseHexColor(m)
			if !ok {
				continue
			}
			sumR += float64(r)
			sumG += float64(g)
			sumB += float64(b)
			count++
		}
		if count == 0 {
			return 0, 0, 0, false
		}
		return math.Round(sumR / float64(count)), math.Round(sumG / float64(count)), math.Round(sumB / float64(count)), true
	}
	if r, g, b, ok := parseHexColor(v); ok {
		return float64(r), float64(g), float64(b), true
	}
	if m := safeThemeRGBRe.FindStringSubmatch(v); len(m) == 4 {
		r, err1 := strconv.Atoi(m[1])
		g, err2 := strconv.Atoi(m[2])
		b, err3 := strconv.Atoi(m[3])
		if err1 == nil && err2 == nil && err3 == nil && r <= 255 && g <= 255 && b <= 255 {
			return float64(r), float64(g), float64(b), true
		}
	}
	return 0, 0, 0, false
}

func parseHexColor(s string) (uint8, uint8, uint8, bool) {
	if len(s) == 4 && s[0] == '#' {
		r, err1 := strconv.ParseUint(strings.Repeat(string(s[1]), 2), 16, 8)
		g, err2 := strconv.ParseUint(strings.Repeat(string(s[2]), 2), 16, 8)
		b, err3 := strconv.ParseUint(strings.Repeat(string(s[3]), 2), 16, 8)
		if err1 == nil && err2 == nil && err3 == nil {
			return uint8(r), uint8(g), uint8(b), true
		}
		return 0, 0, 0, false
	}
	if len(s) == 7 && s[0] == '#' {
		r, err1 := strconv.ParseUint(s[1:3], 16, 8)
		g, err2 := strconv.ParseUint(s[3:5], 16, 8)
		b, err3 := strconv.ParseUint(s[5:7], 16, 8)
		if err1 == nil && err2 == nil && err3 == nil {
			return uint8(r), uint8(g), uint8(b), true
		}
	}
	return 0, 0, 0, false
}

// dominantRGBFromImageBytes 将图片按网格降采样并计算饱和度与亮度加权主色。
func dominantRGBFromImageBytes(raw []byte) (float64, float64, float64, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || validateImageDimensions(cfg.Width, cfg.Height) != nil {
		return 0, 0, 0, false
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0, 0, 0, false
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return 0, 0, 0, false
	}
	const grid = 64
	var sumR, sumG, sumB, totalWeight float64
	for gy := 0; gy < grid; gy++ {
		y0 := bounds.Min.Y + gy*h/grid
		y1 := bounds.Min.Y + (gy+1)*h/grid
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > bounds.Max.Y {
			y1 = bounds.Max.Y
		}
		for gx := 0; gx < grid; gx += 4 {
			x0 := bounds.Min.X + gx*w/grid
			x1 := bounds.Min.X + (gx+1)*w/grid
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > bounds.Max.X {
				x1 = bounds.Max.X
			}
			var cellR, cellG, cellB float64
			var samples int
			// 在大尺寸网格块内二次抽样以控制计算开销。
			stepY := max(1, (y1-y0)/4)
			stepX := max(1, (x1-x0)/4)
			for y := y0; y < y1; y += stepY {
				for x := x0; x < x1; x += stepX {
					cr, cg, cb, _ := img.At(x, y).RGBA()
					cellR += float64(cr >> 8)
					cellG += float64(cg >> 8)
					cellB += float64(cb >> 8)
					samples++
				}
			}
			if samples == 0 {
				continue
			}
			r := cellR / float64(samples)
			g := cellG / float64(samples)
			b := cellB / float64(samples)
			_, s, l := themeRGBToHSL(r, g, b)
			weight := s * (1 - math.Abs(2*l-1))
			if weight < 0.02 {
				weight = 0.02
			}
			sumR += r * weight
			sumG += g * weight
			sumB += b * weight
			totalWeight += weight
		}
	}
	if totalWeight <= 0 {
		return 0, 0, 0, false
	}
	return sumR / totalWeight, sumG / totalWeight, sumB / totalWeight, true
}

func buildThemePaletteDecls(seedR, seedG, seedB, textBgR, textBgG, textBgB float64, hasTextBg bool) []string {
	h, s, l := themeRGBToHSL(seedR, seedG, seedB)
	if s < 0.25 {
		s = 0.5
	}
	if l < 0.4 {
		l = 0.6
	}
	if l > 0.7 {
		l = 0.55
	}

	c1, rgb1 := themeHSLToColor(h, s, l)
	c2, _ := themeHSLToColor(h, s, math.Max(l-0.18, 0.25))

	blueH := math.Mod(h+0.5, 1.0)
	_, rgbBlue := themeHSLToColor(blueH, s, l)

	_, glassRGB := themeHSLToColor(h, math.Min(s, 0.2), 0.11)
	_, veilRGB := themeHSLToColor(h, math.Min(s, 0.25), 0.06)
	_, veilDarkRGB := themeHSLToColor(h, math.Min(s, 0.25), 0.04)
	_, strokeRGB := themeHSLToColor(h, math.Min(s, 0.4), 0.95)

	decls := []string{
		"--gold:" + c1,
		"--gold-rgb:" + rgb1,
		"--gold-deep:" + c2,
		"--gold-soft:rgba(" + rgb1 + ", 0.15)",
		"--gold-shadow1:rgba(" + rgb1 + ", 0.3)",
		"--gold-shadow2:rgba(" + rgb1 + ", 0.42)",
		"--blue-soft:rgba(" + rgbBlue + ", 0.1)",
		"--card-rgb:" + glassRGB,
		"--veil-rgb:" + veilRGB,
		"--veil-dark-rgb:" + veilDarkRGB,
		"--glass:rgba(" + glassRGB + ", var(--card-alpha, 0.46))",
		"--glass-solid:rgba(" + glassRGB + ", clamp(0.2, calc(var(--card-alpha, 0.46) + 0.16), 0.95))",
		"--veil-light:rgba(" + veilRGB + ", calc(var(--veil-alpha, 0.38) * 0.82))",
		"--veil-dark:rgba(" + veilDarkRGB + ", var(--veil-alpha, 0.38))",
		"--stroke:rgba(" + strokeRGB + ", 0.14)",
	}

	if hasTextBg && (0.299*textBgR+0.587*textBgG+0.114*textBgB) > 140 {
		decls = append(decls, "--text-custom:#2c1d08", "--text-dim-custom:rgba(44, 29, 8, 0.7)")
	} else {
		decls = append(decls, "--text-custom:#f6f1e9", "--text-dim-custom:rgba(246, 241, 233, 0.7)")
	}

	return decls
}

func themeRGBToHSL(r, g, b float64) (float64, float64, float64) {
	rn, gn, bn := r/255.0, g/255.0, b/255.0
	mx := math.Max(rn, math.Max(gn, bn))
	mn := math.Min(rn, math.Min(gn, bn))
	l := (mx + mn) / 2.0
	if mx == mn {
		return 0, 0, l
	}
	d := mx - mn
	var s float64
	if l > 0.5 {
		s = d / (2.0 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	var h float64
	switch mx {
	case rn:
		h = (gn - bn) / d
		if gn < bn {
			h += 6
		}
	case gn:
		h = (bn-rn)/d + 2
	default:
		h = (rn-gn)/d + 4
	}
	return h / 6.0, s, l
}

func themeHSLToColor(h, s, l float64) (string, string) {
	var r, g, b float64
	if s == 0 {
		r, g, b = l, l, l
	} else {
		hue2rgb := func(p, q, t float64) float64 {
			if t < 0 {
				t += 1
			}
			if t > 1 {
				t -= 1
			}
			if t < 1.0/6.0 {
				return p + (q-p)*6*t
			}
			if t < 1.0/2.0 {
				return q
			}
			if t < 2.0/3.0 {
				return p + (q-p)*(2.0/3.0-t)*6
			}
			return p
		}
		var q float64
		if l < 0.5 {
			q = l * (1 + s)
		} else {
			q = l + s - l*s
		}
		p := 2*l - q
		r = hue2rgb(p, q, h+1.0/3.0)
		g = hue2rgb(p, q, h)
		b = hue2rgb(p, q, h-1.0/3.0)
	}
	ri := int(math.Round(r * 255))
	gi := int(math.Round(g * 255))
	bi := int(math.Round(b * 255))
	clamp := func(v int) int {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return v
	}
	ri, gi, bi = clamp(ri), clamp(gi), clamp(bi)
	hex := fmt.Sprintf("#%02x%02x%02x", ri, gi, bi)
	rgb := fmt.Sprintf("%d, %d, %d", ri, gi, bi)
	return hex, rgb
}

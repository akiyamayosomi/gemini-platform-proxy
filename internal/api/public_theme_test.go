package api

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestServerPrecomputedThemeInjectedIntoAllPagesWithoutYellowFlash(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	cfg := config.GetProvider()
	app := NewServer(ServerDeps{Cfg: cfg})

	// Create a solid blue uploaded background image under <configParent>/assets/background999.jpg
	assetsDir := filepath.Join(filepath.Dir(cfg.ConfigDir()), "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 128, 128))
	blue := color.RGBA{R: 0, G: 47, B: 167, A: 255}
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			img.SetRGBA(x, y, blue)
		}
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	bgPath := filepath.Join(assetsDir, "background999.jpg")
	if err := os.WriteFile(bgPath, jpg.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSettings(map[string]any{
		"background_image": "url('/assets/background999.jpg')",
		"font_size":        "15px",
		"font_color_type":  "specified",
		"font_color":       "#abc123",
	}); err != nil {
		t.Fatal(err)
	}

	// Verify all three pages (/status, /credentials, /<adminPath>/) receive precomputed blue palette on first byte.
	for _, route := range []string{"/status", "/credentials", "/" + privateTestName + "/"} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d", route, w.Code)
		}
		if strings.Contains(body, "{{PUBLIC_BACKGROUND_CSS}}") {
			t.Fatalf("%s left unreplaced placeholder", route)
		}
		if !strings.Contains(body, "--server-theme:1") {
			t.Fatalf("%s missing --server-theme:1 in initial HTML", route)
		}
		if !strings.Contains(body, "--base-font-size:15px") || !strings.Contains(body, "--text-custom:#f6f1e9") || strings.Contains(body, "--text-custom:#abc123") {
			t.Fatalf("%s custom color must seed palette without painting text-custom: %s", route, body[:min(len(body), 800)])
		}
		if strings.Contains(body, "--gold:#f0bd5c") {
			t.Fatalf("%s still emitted default yellow gold for a blue background", route)
		}
		wantBgPrefix := ":root{--bg-img:url('/status/background.jpg?v="
		if route == "/"+privateTestName+"/" {
			wantBgPrefix = ":root{--bg-img:url('/" + privateTestName + "/background.jpg?v="
		}
		if !strings.Contains(body, wantBgPrefix) {
			t.Fatalf("%s missing versioned background url %s", route, wantBgPrefix)
		}
	}

	// Solid color & gradient backgrounds also precompute safely and match exact JS formula.
	if err := config.WriteSettings(map[string]any{
		"background_image": "#002fa7",
		"font_color_type":  "adaptive",
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/status", nil))
	solidBody := w.Body.String()
	// Exact JS appearance-theme.js output for RGB(0, 47, 167): #336cff
	if !strings.Contains(solidBody, ":root{--bg-img:#002fa7}:root{") || !strings.Contains(solidBody, "--gold:#336cff") || !strings.Contains(solidBody, "--server-theme:1") {
		t.Fatalf("solid background palette mismatch: %s", solidBody[:min(len(solidBody), 1000)])
	}

	// Malicious CSS values and external URLs must never inject unsafe CSS or fetch external hosts.
	if err := config.WriteSettings(map[string]any{
		"background_image": "#000;background:url(javascript:alert(1))",
		"font_size":        "14px;color:red",
		"font_color_type":  "specified",
		"font_color":       "#fff;position:fixed",
	}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/status", nil))
	badBody := w.Body.String()
	if strings.Contains(badBody, "javascript:") || strings.Contains(badBody, "position:fixed") || strings.Contains(badBody, "--server-theme:1") {
		t.Fatalf("unsafe theme CSS leaked into page")
	}

	// External https URL falls back cleanly to client-side appearance-theme.js without server fetch.
	if err := config.WriteSettings(map[string]any{
		"background_image": "url('https://example.invalid/custom-bg.jpg')",
		"font_size":        "14px",
		"font_color_type":  "adaptive",
	}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/status", nil))
	extBody := w.Body.String()
	if strings.Contains(extBody, "--server-theme:1") {
		t.Fatalf("external background should defer theme extraction to client")
	}
	if !strings.Contains(extBody, ":root{--bg-img:url('/status/background')}") {
		t.Fatalf("external background proxy url missing")
	}
}

func TestServerThemeBgFocusAndMobileOverrideSSR(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	cfg := config.GetProvider()
	app := NewServer(ServerDeps{Cfg: cfg})

	// 0. 验证开箱默认（同步线上精调配置）的 SSR 注入结果（含桌面与窄屏独立参数）
	wDef := httptest.NewRecorder()
	app.Handler().ServeHTTP(wDef, httptest.NewRequest(http.MethodGet, "/status", nil))
	if wDef.Code != http.StatusOK {
		t.Fatalf("/status default status=%d", wDef.Code)
	}
	defBody := wDef.Body.String()
	for _, want := range []string{
		"--bg-size:contain",
		"--bg-zoom:2.00",
		"--bg-offset-x:9%",
		"--bg-offset-y:8%",
		"--bg-pos-x:50%",
		"--bg-pos-y:50%",
		`<style id="gppMobileBgOverride">`,
		"--bg-size:cover;--bg-pos-x:43.8%;--bg-pos-y:44%;--bg-pos:43.8% 44%;--bg-zoom:1.67;--bg-scale:1.6700;--bg-offset-x:0%;--bg-offset-y:0%",
	} {
		if !strings.Contains(defBody, want) {
			t.Fatalf("/status 开箱默认配置缺少期望 SSR 片段 %q", want)
		}
	}

	// 1. 仅配置旧字段 bg_position_x/bg_position（无 bg_focus_x/y）且未开启 mobile_bg_custom：
	//    应自动推导为 0%/100% 连续焦点，且不输出 gppMobileBgOverride 媒体查询。
	if err := config.WriteSettings(map[string]any{
		"bg_size":          "cover",
		"bg_position_x":    "left",
		"bg_position":      "bottom",
		"bg_focus_x":       nil,
		"bg_focus_y":       nil,
		"bg_zoom":          120,
		"bg_blur":          0,
		"mobile_bg_custom": false,
	}); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/status", "/credentials", "/" + privateTestName + "/"} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d", route, w.Code)
		}
		for _, want := range []string{"--bg-size:cover", "--bg-pos-x:0%", "--bg-pos-y:100%", "--bg-pos:0% 100%"} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s 缺少推导焦点变量 %q", route, want)
			}
		}
		if strings.Contains(body, `id="gppMobileBgOverride"`) || strings.Contains(body, "@media (max-width: 650px), (max-aspect-ratio: 1/1)") {
			t.Fatalf("%s 未开启 mobile_bg_custom 时不应注入移动端背景媒体查询", route)
		}
	}

	// 2. 开启 mobile_bg_custom 且配置桌面精准小数焦点 + 扩宽后的缩放/偏移/0px圆角 + bg_blur > 0（含 1.03 防黑边缩放系数）：
	if err := config.WriteSettings(map[string]any{
		"card_radius":        0,
		"bg_zoom":            500,
		"bg_offset_x":        -99.5,
		"bg_offset_y":        88.2,
		"bg_focus_x":         28.4,
		"bg_focus_y":         72.0,
		"bg_blur":            4,
		"mobile_bg_custom":   true,
		"mobile_bg_size":     "cover",
		"mobile_bg_focus_x":  64.3,
		"mobile_bg_focus_y":  18,
		"mobile_bg_zoom":     140,
		"mobile_bg_offset_x": -8.5,
		"mobile_bg_offset_y": 12.1,
	}); err != nil {
		t.Fatal(err)
	}
	wantMediaDecls := "--bg-size:cover;--bg-pos-x:64.3%;--bg-pos-y:18%;--bg-pos:64.3% 18%;--bg-zoom:1.40;--bg-scale:1.4420;--bg-offset-x:-8.5%;--bg-offset-y:12.1%"
	wantMediaPrefix := `@media (max-width: 650px), (max-aspect-ratio: 1/1){:root{` + wantMediaDecls + `}`
	for _, route := range []string{"/status", "/credentials", "/" + privateTestName + "/"} {
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
		body := w.Body.String()
		if w.Code != http.StatusOK {
			t.Fatalf("%s status=%d", route, w.Code)
		}
		for _, want := range []string{
			"--radius:0px",
			"--bg-zoom:5.00",
			"--bg-offset-x:-99.5%",
			"--bg-offset-y:88.2%",
			"--bg-pos-x:28.4%",
			"--bg-pos-y:72%",
			"--bg-pos:28.4% 72%",
			`<style id="gppMobileBgOverride">`,
			wantMediaPrefix,
			`.bg{` + wantMediaDecls + `}`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s 缺少期望 SSR 焦点/移动端覆写 %q", route, want)
			}
		}
		if strings.Contains(body, "72.000000%") || strings.Contains(body, "18.000000%") {
			t.Fatalf("%s 百分比不应出现多余零后缀", route)
		}
	}

	// 3. 当未显式设置 mobile_bg_focus_x/y 时，StaticProvider 默认继承桌面 BgFocusX/Y（支持 0.1% 精度）。
	staticCfg := config.StaticProvider(config.AppConfig{
		BgFocusX:       config.Float64Ptr(33.5),
		BgFocusY:       config.Float64Ptr(66),
		MobileBgCustom: config.BoolPtr(true),
		MobileBgZoom:   config.IntPtr(10),
	})
	mediaCSS := serverMobileBgMediaCSS(staticCfg)
	if !strings.Contains(mediaCSS, "--bg-pos-x:33.5%;--bg-pos-y:66%;--bg-pos:33.5% 66%;--bg-zoom:0.10") {
		t.Fatalf("mobile_bg_focus 未默认继承桌面焦点或下界缩放异常: %s", mediaCSS)
	}
}

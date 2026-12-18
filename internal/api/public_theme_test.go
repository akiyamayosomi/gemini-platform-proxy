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

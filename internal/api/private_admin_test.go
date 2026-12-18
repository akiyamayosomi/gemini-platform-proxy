package api

import (
	"bytes"
	"encoding/json"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const privateTestName = "AbCd0123EfGh4567"

func TestPrivateAdminNamespaceMovesAPIAssetsAndScopesCookie(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService.Enabled = config.BoolPtr(true)
	})
	server := httptest.NewServer(NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: config.GetProvider()}).Handler())
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	base := server.URL + "/" + privateTestName
	get := func(address string) (int, string) {
		t.Helper()
		resp, err := client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, _ := get(base + "/api/settings"); code != 401 {
		t.Fatal("private API lost authentication", code)
	}
	if code, html := get(base + "/"); code != 200 || !strings.Contains(html, "api.js") {
		t.Fatal("management page unavailable", code)
	}
	if code, js := get(base + "/api.js"); code != 200 || !strings.Contains(js, "/"+privateTestName+"/api/login") || strings.Contains(js, "/api/admin/") {
		t.Fatal("API URLs were not relocated", code)
	}
	resp, err := client.Post(base+"/api/login", "application/json", strings.NewReader(`{"password":"test-admin-pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		t.Fatal(resp.StatusCode, string(body))
	}
	found := false
	for _, cookie := range resp.Cookies() {
		if cookie.Name == adminCookieName {
			found = true
			if cookie.Path != "/"+privateTestName+"/" || !cookie.HttpOnly {
				t.Fatal("admin cookie is not scoped")
			}
		}
	}
	resp.Body.Close()
	if !found {
		t.Fatal("login did not set a session")
	}
	if code, body := get(base + "/api/settings"); code != 200 {
		t.Fatal(code, body)
	}
	for _, path := range []string{"/admin", "/admin/", "/admin/api.js", "/api/admin/settings", "/assets/background.jpg", "/favicon.ico", "/other", "/" + privateTestName + "//api/settings", "/" + privateTestName + "/%2e%2e/admin/"} {
		if code, body := get(server.URL + path); code != 404 || strings.Contains(body, privateTestName) {
			t.Fatal("old or invalid route accepted/leaked path", path, code)
		}
	}
	response, err := client.Get(server.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var snapshot map[string]any
	if json.NewDecoder(response.Body).Decode(&snapshot) != nil || response.StatusCode != 200 {
		t.Fatal("public status unavailable")
	}
	resp, err = client.Post(base+"/api/logout", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if code, _ := get(base + "/api/settings"); code != 401 {
		t.Fatal("logout did not revoke session")
	}
}

func TestPrivateAdminBackgroundPublicAndCacheableBeforeLogin(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
		c.PublicService.Enabled = config.BoolPtr(false)
	})
	cfg := config.GetProvider()
	assetsDir := filepath.Join(filepath.Dir(cfg.ConfigDir()), "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bgName := "background1796000000000.jpg"
	bgBytes := []byte("fake-jpeg-payload-for-cdn-cache-test")
	if err := os.WriteFile(filepath.Join(assetsDir, bgName), bgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	rawBg := "url('/assets/" + bgName + "')"
	if err := config.WriteSettings(map[string]any{"background_image": rawBg, "custom_bg_presets": []string{"#002fa7"}}); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: cfg}).Handler())
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	base := server.URL + "/" + privateTestName

	// 1. Unauthenticated admin HTML embeds public versioned background URL directly.
	resp, err := client.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	html := string(htmlBytes)
	if resp.StatusCode != 200 || strings.Contains(html, "{{PUBLIC_BACKGROUND_CSS}}") || strings.Contains(html, "/"+privateTestName+"/assets/") {
		t.Fatalf("unexpected admin HTML status=%d", resp.StatusCode)
	}
	re := regexp.MustCompile(`:root\{--bg-img:(url\('(/` + privateTestName + `/background\.jpg\?v=[a-f0-9]{32})'\))\}`)
	match := re.FindStringSubmatch(html)
	if len(match) != 3 {
		t.Fatalf("public versioned background CSS missing from admin HTML")
	}
	bgCSS, bgPath := match[1], match[2]

	// 2. Unauthenticated check-auth returns public background URL without exposing presets.
	resp, err = client.Get(base + "/api/check-auth")
	if err != nil {
		t.Fatal(err)
	}
	var authBody struct {
		Authenticated     bool     `json:"authenticated"`
		BackgroundImage   string   `json:"background_image"`
		BackgroundDisplay string   `json:"background_display"`
		CustomBgPresets   []string `json:"custom_bg_presets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&authBody); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || authBody.Authenticated || authBody.BackgroundDisplay != bgCSS || authBody.BackgroundImage != bgCSS || len(authBody.CustomBgPresets) != 0 {
		t.Fatalf("unexpected check-auth response: %+v", authBody)
	}

	// 3. Versioned /status/background.jpg is public, CDN-cacheable and cookie-free.
	resp, err = client.Get(server.URL + bgPath)
	if err != nil {
		t.Fatal(err)
	}
	gotBg, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Equal(gotBg, bgBytes) || resp.Header.Get("Cache-Control") != versionedPublicCache || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("public background fetch failed: status=%d cache=%q cookie=%q", resp.StatusCode, resp.Header.Get("Cache-Control"), resp.Header.Get("Set-Cookie"))
	}

	// 4. Private /<admin>/assets/* endpoint remains strictly authenticated.
	resp, err = client.Get(base + "/assets/" + bgName)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("private asset exposed without auth: %d", resp.StatusCode)
	}

	// 5. Logged-in settings preserve raw private background for management UI while providing CDN display URL, and ignore accidental writeback of display URL.
	resp, err = client.Post(base+"/api/login", "application/json", strings.NewReader(`{"password":"test-admin-pw"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("login failed: %d", resp.StatusCode)
	}

	resp, err = client.Get(base + "/api/settings")
	if err != nil {
		t.Fatal(err)
	}
	var settingsResp struct {
		Settings struct {
			BackgroundImage   string `json:"background_image"`
			BackgroundDisplay string `json:"background_display"`
		} `json:"settings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&settingsResp); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	wantPrivateBg := "url('/" + privateTestName + "/assets/" + bgName + "')"
	if resp.StatusCode != 200 || settingsResp.Settings.BackgroundImage != wantPrivateBg || settingsResp.Settings.BackgroundDisplay != bgCSS {
		t.Fatalf("unexpected settings response: status=%d %+v", resp.StatusCode, settingsResp.Settings)
	}

	req, err := http.NewRequest(http.MethodPut, base+"/api/settings", strings.NewReader(`{"background_image":`+mustJSON(bgCSS)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("PUT settings failed: %d", resp.StatusCode)
	}
	if got := cfg.BackgroundImage(); got != rawBg {
		t.Fatalf("display URL overwrote configured background_image: got %q, want %q", got, rawBg)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

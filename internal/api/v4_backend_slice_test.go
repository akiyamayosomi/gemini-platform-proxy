package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestV4TerminologyCrossChannel403AndMaskedServiceKeyAPI(t *testing.T) {
	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`))
	}, nil)

	pubKey := config.GetProvider().PublicService().PublicKey
	bundle, err := sealCredentialBundle(pubKey, []credentialAccount{{ProjectID: "user-proj", Key: "user-gkey"}})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 公共凭据访问个人服务入口 -> 403 且提示「个人服务入口仅支持服务密钥」
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+bundle)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(raw), "个人服务入口仅支持服务密钥") {
		t.Fatalf("personal gateway cross-channel 403 mismatch: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. 服务密钥访问公共代理入口 -> 403 且提示「服务密钥不能用于公共代理入口」
	reqPub, _ := http.NewRequest(http.MethodGet, ts.URL+"/express/yes/v1beta/models", nil)
	reqPub.Header.Set("Authorization", "Bearer sk-personal-key")
	respPub, err := http.DefaultClient.Do(reqPub)
	if err != nil {
		t.Fatal(err)
	}
	rawPub, _ := io.ReadAll(respPub.Body)
	respPub.Body.Close()
	if respPub.StatusCode != http.StatusForbidden || !strings.Contains(string(rawPub), "服务密钥不能用于公共代理入口") {
		t.Fatalf("public race cross-channel 403 mismatch: status=%d body=%s", respPub.StatusCode, rawPub)
	}

	// 3. 服务密钥访问公共昵称绑定 -> 403 且提示「服务密钥不能用于公共昵称绑定」
	nickBody, _ := json.Marshal(map[string]string{"bundle": "sk-personal-key", "nickname": "nick"})
	respNick, err := http.Post(ts.URL+"/credentials", "application/json", bytes.NewReader(nickBody))
	if err != nil {
		t.Fatal(err)
	}
	rawNick, _ := io.ReadAll(respNick.Body)
	respNick.Body.Close()
	if respNick.StatusCode != http.StatusForbidden || !strings.Contains(string(rawNick), "服务密钥不能用于公共昵称绑定") {
		t.Fatalf("nickname bind cross-channel 403 mismatch: status=%d body=%s", respNick.StatusCode, rawNick)
	}

	// 4. GET /api/keys 返回 20 实心圆点首尾露位掩码
	keysReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/"+privateTestName+"/api/keys", nil)
	keysReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	keysResp, err := http.DefaultClient.Do(keysReq)
	if err != nil {
		t.Fatal(err)
	}
	var keysData struct {
		Keys []struct {
			Name      string `json:"name"`
			KeyMasked string `json:"key_masked"`
		} `json:"keys"`
	}
	_ = json.NewDecoder(keysResp.Body).Decode(&keysData)
	keysResp.Body.Close()
	wantMask := "sk-per" + strings.Repeat("•", 20) + "-key"
	if len(keysData.Keys) != 1 || keysData.Keys[0].KeyMasked != wantMask {
		t.Fatalf("GET /api/keys masked=%+v, want %q", keysData.Keys, wantMask)
	}
}

func TestV4ProjectRotationSettingsAndEndToEndPublicSequential(t *testing.T) {
	var mu sync.Mutex
	var publicSeenKeys []string
	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		publicSeenKeys = append(publicSeenKeys, r.Header.Get("X-Goog-Api-Key"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]},"finishReason":"STOP"}]}`))
	}, func(c *config.AppConfig) {
		c.PublicService.Mode = "direct"
		c.PublicService.NicknameBindingEnabled = config.BoolPtr(true)
	})

	putSettings := func(settings map[string]any) int {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"settings": settings})
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// 非法轮询方式必须返回 400
	if got := putSettings(map[string]any{"personal_project_rotation": "round_robin"}); got != http.StatusBadRequest {
		t.Fatalf("invalid personal_project_rotation got %d, want 400", got)
	}
	if got := putSettings(map[string]any{"public_service.project_rotation": "round_robin"}); got != http.StatusBadRequest {
		t.Fatalf("invalid flat public_service.project_rotation got %d, want 400", got)
	}
	if got := putSettings(map[string]any{"public_service": map[string]any{"project_rotation": "bad"}}); got != http.StatusBadRequest {
		t.Fatalf("invalid nested public_service.project_rotation got %d, want 400", got)
	}

	// 支持扁平键与嵌套键保存轮询方式
	if got := putSettings(map[string]any{
		"personal_project_rotation":       "random",
		"public_service.project_rotation": "sequential",
	}); got != http.StatusOK {
		t.Fatalf("valid rotation settings got %d, want 200", got)
	}
	if config.GetProvider().PersonalProjectRotation() != "random" ||
		config.GetProvider().PublicService().ProjectRotation != "sequential" {
		t.Fatalf("saved rotation mismatch: personal=%s public=%s",
			config.GetProvider().PersonalProjectRotation(),
			config.GetProvider().PublicService().ProjectRotation)
	}

	// 端到端验证公共服务 sequential 模式：单次调用按顺序依次命中 Key1 -> Key2 -> Key3 -> Key1
	pubKey := config.GetProvider().PublicService().PublicKey
	bundle, err := sealCredentialBundle(pubKey, []credentialAccount{
		{ProjectID: "e2e-seq-p1", Key: "gkey-seq-1"},
		{ProjectID: "e2e-seq-p2", Key: "gkey-seq-2"},
		{ProjectID: "e2e-seq-p3", Key: "gkey-seq-3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/express/no/v1beta/models/gemini-2.5-flash:generateContent",
			strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		req.Header.Set("Authorization", "Bearer "+bundle)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("public generateContent status=%d", resp.StatusCode)
		}
	}
	mu.Lock()
	gotKeys := strings.Join(publicSeenKeys, ",")
	mu.Unlock()
	if gotKeys != "gkey-seq-1,gkey-seq-2,gkey-seq-3,gkey-seq-1" {
		t.Fatalf("public sequential keys=%q, want gkey-seq-1,gkey-seq-2,gkey-seq-3,gkey-seq-1", gotKeys)
	}
}

func TestV4BgZoomAndOffsetsEndToEndAndBoundsValidation(t *testing.T) {
	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, nil)

	putSettings := func(settings map[string]any) int {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"settings": settings})
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// 越界值返回 400（缩放 10..500、偏移 -100..100、卡片圆角 0..32）
	for _, invalid := range []map[string]any{
		{"bg_zoom": 9},
		{"bg_zoom": 501},
		{"bg_offset_x": -100.1},
		{"bg_offset_x": 100.1},
		{"bg_offset_y": -100.1},
		{"bg_offset_y": 100.1},
		{"card_radius": -1},
		{"card_radius": 33},
	} {
		if code := putSettings(invalid); code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %v, got %d", invalid, code)
		}
	}

	// 1) bg_blur = 0, bg_zoom = 150, bg_offset_x = -25.5, bg_offset_y = 35.2, card_radius = 0
	if code := putSettings(map[string]any{
		"card_radius": 0,
		"bg_blur":     0,
		"bg_zoom":     150,
		"bg_offset_x": -25.5,
		"bg_offset_y": 35.2,
	}); code != http.StatusOK {
		t.Fatalf("PUT bg transform (blur=0) got %d", code)
	}
	for _, route := range []string{"/status", "/credentials", "/" + privateTestName + "/"} {
		resp, err := http.Get(ts.URL + route)
		if err != nil {
			t.Fatal(err)
		}
		htmlBytes, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		html := string(htmlBytes)
		for _, want := range []string{
			"--radius:0px",
			"--bg-zoom:1.50",
			"--bg-scale:1.5000",
			"--bg-offset-x:-25.5%",
			"--bg-offset-y:35.2%",
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("route %s missing %q in HTML", route, want)
			}
		}
	}

	// 2) bg_blur = 8 (>0), bg_zoom = 500 -> scale = 5.00 * 1.03 = 5.1500
	if code := putSettings(map[string]any{
		"bg_blur":     8,
		"bg_zoom":     500,
		"bg_offset_x": 82.4,
		"bg_offset_y": -98.6,
	}); code != http.StatusOK {
		t.Fatalf("PUT bg transform (blur=8) got %d", code)
	}
	statusHTMLResp, err := http.Get(ts.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	statusHTML, _ := io.ReadAll(statusHTMLResp.Body)
	statusHTMLResp.Body.Close()
	for _, want := range []string{
		"--bg-zoom:5.00",
		"--bg-scale:5.1500",
		"--bg-offset-x:82.4%",
		"--bg-offset-y:-98.6%",
	} {
		if !strings.Contains(string(statusHTML), want) {
			t.Fatalf("/status with blur=8 missing %q", want)
		}
	}

	// 3) 验证 check-auth 与 /status/data appearance 同步返回新字段（含 0.1% 小数偏移）
	caReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/"+privateTestName+"/api/check-auth", nil)
	caReq.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
	caResp, err := http.DefaultClient.Do(caReq)
	if err != nil {
		t.Fatal(err)
	}
	var caData map[string]any
	_ = json.NewDecoder(caResp.Body).Decode(&caData)
	caResp.Body.Close()
	if caData["bg_zoom"] != float64(500) || caData["bg_offset_x"] != float64(82.4) || caData["bg_offset_y"] != float64(-98.6) {
		t.Fatalf("check-auth bg transform mismatch: %+v", caData)
	}

	sdResp, err := http.Get(ts.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	var sdData struct {
		Appearance map[string]any `json:"appearance"`
	}
	_ = json.NewDecoder(sdResp.Body).Decode(&sdData)
	sdResp.Body.Close()
	if sdData.Appearance["bg_zoom"] != float64(500) ||
		sdData.Appearance["bg_offset_x"] != float64(82.4) ||
		sdData.Appearance["bg_offset_y"] != float64(-98.6) {
		t.Fatalf("/status/data appearance mismatch: %+v", sdData.Appearance)
	}
}

func TestV4ExternalPublicPagesHotOverrideAndSingleFileFallback(t *testing.T) {
	ts, _ := newDynamicFullServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, nil)

	builtinStatusCSS := publicAssets()["/status.css"]
	builtinStatusJS := publicAssets()["/status.js"]

	// 1. 默认无外部目录：走内置缓存快路径
	resp0, err := http.Get(ts.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	html0, _ := io.ReadAll(resp0.Body)
	resp0.Body.Close()
	if !strings.Contains(string(html0), "/status.css?v="+builtinStatusCSS.version) ||
		!strings.Contains(string(html0), "/status.js?v="+builtinStatusJS.version) {
		t.Fatalf("builtin asset versions missing when no external dir exists")
	}

	// 2. 在默认 config/public_pages/ 下仅放入单个覆盖文件 public-status.css
	cfgDirPages := filepath.Join(config.ConfigDir(), "public_pages")
	if err := os.MkdirAll(cfgDirPages, 0o755); err != nil {
		t.Fatal(err)
	}
	customCSSv1 := []byte("/* external-override-v1 */ .ext-banner { display: flex; }\n")
	if err := os.WriteFile(filepath.Join(cfgDirPages, "public-status.css"), customCSSv1, 0o600); err != nil {
		t.Fatal(err)
	}

	resp1, err := http.Get(ts.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	html1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	// 未覆盖的 status.js 版本保持内置版本，覆盖的 status.css 版本动态改变
	if !strings.Contains(string(html1), "/status.js?v="+builtinStatusJS.version) {
		t.Fatalf("unoverridden /status.js should fall back to builtin version")
	}
	if strings.Contains(string(html1), "/status.css?v="+builtinStatusCSS.version) {
		t.Fatalf("overridden /status.css still used builtin version hash")
	}

	cssResp1, err := http.Get(ts.URL + "/status.css")
	if err != nil {
		t.Fatal(err)
	}
	cssBody1, _ := io.ReadAll(cssResp1.Body)
	cssResp1.Body.Close()
	wantVer1 := assetVersion(cssBody1)
	if !strings.Contains(string(cssBody1), "/* external-override-v1 */") ||
		!strings.Contains(string(cssBody1), "--bg-scale") || // 来自回退的内置 base.css
		!strings.Contains(string(html1), "/status.css?v="+wantVer1) {
		t.Fatalf("merged /status.css content or version mismatch")
	}

	// 3. 热修改外部文件无需重启，刷新立即生效
	customCSSv2 := []byte("/* external-override-v2 */ .ext-banner { display: grid; }\n")
	if err := os.WriteFile(filepath.Join(cfgDirPages, "public-status.css"), customCSSv2, 0o600); err != nil {
		t.Fatal(err)
	}
	cssResp2, err := http.Get(ts.URL + "/status.css")
	if err != nil {
		t.Fatal(err)
	}
	cssBody2, _ := io.ReadAll(cssResp2.Body)
	cssResp2.Body.Close()
	wantVer2 := assetVersion(cssBody2)
	if wantVer2 == wantVer1 || !strings.Contains(string(cssBody2), "/* external-override-v2 */") {
		t.Fatalf("hot edit to external public-status.css did not take effect immediately")
	}

	// 4. GPP_PUBLIC_PAGES_DIR 优先级高于 config/public_pages，且支持 HTML 模板热覆盖 + 主题与 {{PUBLIC_APPEARANCE}} 注入
	envDir := t.TempDir()
	t.Setenv("GPP_PUBLIC_PAGES_DIR", envDir)
	customCredHTML := []byte(`<!doctype html><html><head><style>:root{--bg-img:{{PUBLIC_BACKGROUND_CSS}}}</style><link rel="stylesheet" href="/credentials.css?v={{ASSET_VERSION}}"><script src="/credentials.js?v={{ASSET_VERSION}}"></script></head><body data-custom="env-cred"><script id="ap" type="application/json">{{PUBLIC_APPEARANCE}}</script></body></html>`)
	customCredJS := []byte("window.__CUSTOM_CRED_JS__ = 42;\n")
	if err := os.WriteFile(filepath.Join(envDir, "credential-builder.html"), customCredHTML, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envDir, "credential-builder.js"), customCredJS, 0o600); err != nil {
		t.Fatal(err)
	}

	credResp, err := http.Get(ts.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	credHTML, _ := io.ReadAll(credResp.Body)
	credResp.Body.Close()
	credHTMLStr := string(credHTML)
	if !strings.Contains(credHTMLStr, `data-custom="env-cred"`) ||
		strings.Contains(credHTMLStr, "{{ASSET_VERSION}}") ||
		strings.Contains(credHTMLStr, "{{PUBLIC_APPEARANCE}}") ||
		strings.Contains(credHTMLStr, "{{PUBLIC_BACKGROUND_CSS}}") ||
		!strings.Contains(credHTMLStr, "/credentials.js?v="+assetVersion(customCredJS)) ||
		!strings.Contains(credHTMLStr, "--bg-zoom:") ||
		!strings.Contains(credHTMLStr, `"public_key":"vpub1.`) {
		t.Fatalf("custom credential-builder.html injection failed: %s", credHTMLStr)
	}

	// envDir 未放 public-status.css，应忽略 config/public_pages 并回退内置版本！
	cssEnvResp, err := http.Get(ts.URL + "/status.css")
	if err != nil {
		t.Fatal(err)
	}
	cssEnvBody, _ := io.ReadAll(cssEnvResp.Body)
	cssEnvResp.Body.Close()
	if assetVersion(cssEnvBody) != builtinStatusCSS.version {
		t.Fatalf("GPP_PUBLIC_PAGES_DIR missing file should fall back to builtin admin.Assets, not config/public_pages")
	}
}

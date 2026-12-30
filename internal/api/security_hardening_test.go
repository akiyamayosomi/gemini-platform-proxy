package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/importer"
)

func TestSubscriptionSSRFAndRedirectAndSizeGuards(t *testing.T) {
	// 确保默认生产模式（allowLoopbackSubscriptionForTest=false）严格拦截所有内网/回环/云元数据/映射地址。
	allowLoopbackSubscriptionForTest = false
	for _, rawIP := range []string{
		"127.0.0.1",
		"::1",
		"169.254.169.254",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"100.64.0.1",
		"0.0.0.0",
		"fe80::1",
		"fc00::1",
		"224.0.0.1",
	} {
		ip, err := netip.ParseAddr(rawIP)
		if err != nil {
			t.Fatalf("parse %q: %v", rawIP, err)
		}
		if err := validateSubscriptionTargetIP(ip); err == nil {
			t.Fatalf("SSRF IP %q was allowed", rawIP)
		}
	}

	// 公网 IP 应放行
	for _, pubIP := range []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111"} {
		ip := netip.MustParseAddr(pubIP)
		if err := validateSubscriptionTargetIP(ip); err != nil {
			t.Fatalf("public IP %q unexpectedly rejected: %v", pubIP, err)
		}
	}

	adm := &AdminHandler{handler: handler{deps: ServerDeps{Imports: importer.NewService()}}}
	for _, badURL := range []string{
		"http://127.0.0.1:8080/sub",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::ffff:127.0.0.1]:8080/sub",
		"http://10.0.0.1/sub",
		"http://localhost/sub",
		"file:///etc/passwd",
	} {
		if _, err := adm.fetchSubscriptionNodes(context.Background(), badURL); err == nil {
			t.Fatalf("SSRF URL %q was not rejected", badURL)
		}
	}

	// 验证 302 跳转到云元数据内网 IP 必须被 CheckRedirect 拦截！
	allowLoopbackSubscriptionForTest = true
	t.Cleanup(func() { allowLoopbackSubscriptionForTest = false })

	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/to-meta" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
			return
		}
		if r.URL.Path == "/loop" {
			http.Redirect(w, r, "/loop", http.StatusFound)
			return
		}
		if r.URL.Path == "/huge" {
			w.WriteHeader(http.StatusOK)
			chunk := bytes.Repeat([]byte("a"), 1<<20)
			for i := 0; i < 11; i++ {
				_, _ = w.Write(chunk)
			}
			return
		}
	}))
	defer redirSrv.Close()

	if _, err := adm.fetchSubscriptionNodes(context.Background(), redirSrv.URL+"/to-meta"); err == nil {
		t.Fatal("302 redirect to 169.254.169.254 was not blocked")
	}
	if _, err := adm.fetchSubscriptionNodes(context.Background(), redirSrv.URL+"/loop"); err == nil {
		t.Fatal("redirect loop (>3 hops) was not blocked")
	}
	if _, err := adm.fetchSubscriptionNodes(context.Background(), redirSrv.URL+"/huge"); err == nil {
		t.Fatal(">10MiB subscription response was not blocked")
	}
}

func TestAdminCSRF_CORS_Methods_Cookie_LoginRateLimit_AndHeaders(t *testing.T) {
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
	})
	cfg := config.GetProvider()
	srv := NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: cfg})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	adminBase := ts.URL + "/" + privateTestName

	// 1. 管理路径不得设置 Access-Control-Allow-Origin: *，且 OPTIONS 被拒绝（405）
	optReq, _ := http.NewRequest(http.MethodOptions, adminBase+"/api/settings", nil)
	optReq.Header.Set("Origin", "https://evil.example")
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatal(err)
	}
	optResp.Body.Close()
	if optResp.StatusCode != http.StatusMethodNotAllowed || optResp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("admin OPTIONS/CORS not blocked: status=%d acao=%q", optResp.StatusCode, optResp.Header.Get("Access-Control-Allow-Origin"))
	}

	// 2. 管理页面包含安全头
	pageResp, err := http.Get(adminBase + "/")
	if err != nil {
		t.Fatal(err)
	}
	pageResp.Body.Close()
	if pageResp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		pageResp.Header.Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(pageResp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("admin page missing security headers: %+v", pageResp.Header)
	}

	// 3. 登录 Cookie 为 SameSite=Strict，HTTPS 代理头触发 Secure=true
	loginReq, _ := http.NewRequest(http.MethodPost, adminBase+"/api/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	var cookie *http.Cookie
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName {
			cookie = c
		}
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || cookie == nil || cookie.SameSite != http.SameSiteStrictMode || !cookie.Secure || !cookie.HttpOnly {
		t.Fatalf("admin cookie not Strict+Secure+HttpOnly: %+v", cookie)
	}

	// 4. CSRF 跨站拦截：带跨站 Origin 或 Sec-Fetch-Site=cross-site 的写操作返回 403
	for _, tc := range []struct {
		name, header, val string
	}{
		{"evil_origin", "Origin", "https://evil.example"},
		{"cross_site_fetch", "Sec-Fetch-Site", "cross-site"},
		{"same_site_fetch", "Sec-Fetch-Site", "same-site"},
	} {
		req, _ := http.NewRequest(http.MethodPut, adminBase+"/api/settings", strings.NewReader(`{"settings":{"debug_mode":true}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(tc.header, tc.val)
		req.AddCookie(cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CSRF %s not rejected: status=%d", tc.name, resp.StatusCode)
		}
	}

	// 同源 Origin + Sec-Fetch-Site=same-origin 正常 200
	sameReq, _ := http.NewRequest(http.MethodPut, adminBase+"/api/settings", strings.NewReader(`{"settings":{"debug_mode":false}}`))
	sameReq.Header.Set("Content-Type", "application/json")
	sameReq.Header.Set("Origin", ts.URL)
	sameReq.Header.Set("Sec-Fetch-Site", "same-origin")
	sameReq.AddCookie(cookie)
	sameResp, err := http.DefaultClient.Do(sameReq)
	if err != nil {
		t.Fatal(err)
	}
	sameResp.Body.Close()
	if sameResp.StatusCode != http.StatusOK {
		t.Fatalf("same-origin admin PUT rejected: status=%d", sameResp.StatusCode)
	}

	// 5. GET 触发写操作必须全部 405 Method Not Allowed
	for _, writePath := range []string{
		"/api/stats/reset", "/api/nodes/deduplicate", "/api/nodes/disabled",
		"/api/nodes/sort", "/api/nodes/lock", "/api/nodes/lock-healthy",
		"/api/nodes/unlock-all", "/api/proxy-nodes/import", "/api/proxy-nodes/toggle",
		"/api/proxy-nodes/batch-delete", "/api/proxy-nodes/delete-disabled",
		"/api/proxy-nodes/dedup", "/api/proxy-nodes/lock", "/api/proxy-nodes/unlock-all",
		"/api/logout", "/api/exchange-rate/refresh",
	} {
		req, _ := http.NewRequest(http.MethodGet, adminBase+writePath, nil)
		req.AddCookie(cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s status=%d, want 405", writePath, resp.StatusCode)
		}
	}

	// 6. /assets/ 目录访问返回 404
	dirReq, _ := http.NewRequest(http.MethodGet, adminBase+"/assets/", nil)
	dirReq.AddCookie(cookie)
	dirResp, err := http.DefaultClient.Do(dirReq)
	if err != nil {
		t.Fatal(err)
	}
	dirResp.Body.Close()
	if dirResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /assets/ directory status=%d, want 404", dirResp.StatusCode)
	}

	// 7. 登录防爆破限流：同一 IP 连续 5 次错密码 -> 第 6 次即使密码正确也返回 429
	resetAdminLoginLimiter()
	t.Cleanup(resetAdminLoginLimiter)
	for i := 0; i < adminLoginMaxFailures; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"wrong"}`))
		r.RemoteAddr = "203.0.113.55:12345"
		srv.admin.adminLogin(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status=%d, want 401", i+1, w.Code)
		}
	}
	lockedW := httptest.NewRecorder()
	lockedR := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	lockedR.RemoteAddr = "203.0.113.55:54321"
	srv.admin.adminLogin(lockedW, lockedR)
	if lockedW.Code != http.StatusTooManyRequests || lockedW.Header().Get("Retry-After") == "" {
		t.Fatalf("6th login should be rate limited 429 with Retry-After, got status=%d headers=%v", lockedW.Code, lockedW.Header())
	}
	// 其他 IP 仍可正常登录
	otherW := httptest.NewRecorder()
	otherR := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	otherR.RemoteAddr = "203.0.113.99:9999"
	srv.admin.adminLogin(otherW, otherR)
	if otherW.Code != http.StatusOK {
		t.Fatalf("unrelated IP blocked: status=%d", otherW.Code)
	}
}

func TestAPIKeysInjectionRedactionAndConstantTimeAuth(t *testing.T) {
	dir := t.TempDir()
	keysPath := filepath.Join(dir, "api_keys.txt")
	t.Setenv("GPP_API_KEYS", keysPath)
	km := NewAPIKeyManager()
	if err := km.Add("alice", "sk-secret-alice-12345678", "normal"); err != nil {
		t.Fatal(err)
	}
	// 恒定时间 Authenticate
	if name, ok := km.Authenticate("sk-secret-alice-12345678"); !ok || name != "alice" {
		t.Fatalf("Authenticate failed: name=%q ok=%v", name, ok)
	}
	if _, ok := km.Authenticate("sk-wrong"); ok {
		t.Fatal("Authenticate accepted wrong key")
	}
	// 换行/控制字符注入必须被 Add 拒绝
	for _, tc := range [][3]string{
		{"bad\nname", "sk-valid-key-123456", "desc"},
		{"okname", "sk-bad\r\nkey-123456", "desc"},
		{"okname", "sk-valid-key-123456", "desc\ninjected:sk-evil:pwn"},
		{"okname", "sk-valid-key-123456", "desc\x00null"},
	} {
		if err := km.Add(tc[0], tc[1], tc[2]); err == nil {
			t.Fatalf("control-char injection accepted: %+v", tc)
		}
	}

	adm := &AdminHandler{handler: handler{keys: km}}
	// POST /api/admin/keys 拒绝换行注入
	w := httptest.NewRecorder()
	adm.adminAddKey(w, httptest.NewRequest(http.MethodPost, "/api/admin/keys", strings.NewReader(`{"name":"bob","key":"sk-ok-1234567890","description":"line1\nline2"}`)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("adminAddKey accepted newline in description: %d", w.Code)
	}
	// GET /api/admin/keys 绝不返回明文 key
	w = httptest.NewRecorder()
	adm.adminGetKeys(w, httptest.NewRequest(http.MethodGet, "/api/admin/keys", nil))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "sk-secret-alice-12345678") {
		t.Fatalf("adminGetKeys leaked plaintext key: status=%d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Keys []map[string]any `json:"keys"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	wantMasked := "sk-sec" + strings.Repeat("•", 20) + "5678"
	if len(resp.Keys) != 1 || resp.Keys[0]["key"] != nil || resp.Keys[0]["key_masked"] != wantMasked {
		t.Fatalf("unexpected keys list payload: %+v", resp.Keys)
	}
}

func makeSyntheticPNGHeaderBomb(width, height uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a})
	var ihdr bytes.Buffer
	ihdr.WriteString("IHDR")
	_ = binary.Write(&ihdr, binary.BigEndian, width)
	_ = binary.Write(&ihdr, binary.BigEndian, height)
	ihdr.Write([]byte{8, 2, 0, 0, 0}) // 8-bit RGB
	_ = binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.Write(ihdr.Bytes())
	_ = binary.Write(&buf, binary.BigEndian, crc32.ChecksumIEEE(ihdr.Bytes()))
	return buf.Bytes()
}

func TestBackgroundUploadValidationAndPixelBombDefense(t *testing.T) {
	_ = newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
	})
	cfg := config.GetProvider()
	adm := &AdminHandler{handler: handler{cfg: cfg}}

	upload := func(filename string, payload []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("file", filename)
		_, _ = part.Write(payload)
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, "/api/admin/upload-bg", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		adm.adminUploadBg(w, req)
		return w
	}

	// 1. 伪装成 .jpg 的 HTML/文本必须被拒
	if w := upload("evil.jpg", []byte("<html><script>alert(1)</script></html>")); w.Code != http.StatusBadRequest {
		t.Fatalf("HTML disguised as jpg accepted: status=%d", w.Code)
	}

	// 2. 像素炸弹（9000x9000 PNG 头）必须被 adminUploadBg 和 dominantRGBFromImageBytes 双重拦截
	bomb := makeSyntheticPNGHeaderBomb(9000, 9000)
	if w := upload("bomb.png", bomb); w.Code != http.StatusBadRequest {
		t.Fatalf("pixel bomb accepted by adminUploadBg: status=%d", w.Code)
	}
	if _, _, _, ok := dominantRGBFromImageBytes(bomb); ok {
		t.Fatal("dominantRGBFromImageBytes did not reject pixel bomb")
	}

	// 3. 合法 PNG 上传成功，以 .png 落盘并能正确提供
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 12, G: 98, B: 210, A: 255})
		}
	}
	var goodPNG bytes.Buffer
	_ = png.Encode(&goodPNG, img)
	w := upload("bg.jpg", goodPNG.Bytes())
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), ".png") {
		t.Fatalf("valid PNG upload failed or wrong ext: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestMiscHardening_VX1Redaction_LoopbackStrict_InitialPW_AndConcurrentStatus(t *testing.T) {
	// 1. vxe1. / vx1. / vpriv1. 凭据脱敏（vpub1. 公开公钥无需遮蔽）
	raw := "upstream leaked b1=vxe1.eyJ2IjoxLCJhY2NvdW50cyI6W119 b2=vx1.eyJ2IjoxLCJhY2Nlc3Nfa2V5Ijoic2VjcmV0In0 priv=vpriv1.SuperSecretScalar123456 pub=vpub1.PublicPointMaterial123456"
	gotSanitized := fmt.Sprint(sanitizePublicValue("error_reason", raw))
	for _, secretPrefix := range []string{"vxe1.", "vx1.", "vpriv1."} {
		if strings.Contains(gotSanitized, secretPrefix) {
			t.Fatalf("%s secret was not redacted: %q", secretPrefix, gotSanitized)
		}
	}
	if !strings.Contains(gotSanitized, "[已隐藏凭据]") || !strings.Contains(gotSanitized, "vpub1.PublicPointMaterial123456") {
		t.Fatalf("unexpected redaction result: %q", gotSanitized)
	}

	// 2. peer_bridge validateLoopbackURL 拒绝 localhost，仅放行字面回环 IP
	for _, bad := range []string{"http://localhost:2156", "http://10.0.0.1:2156", "https://127.0.0.1:2156"} {
		if _, err := validateLoopbackURL(bad); err == nil {
			t.Fatalf("validateLoopbackURL accepted %q", bad)
		}
	}
	for _, good := range []string{"http://127.0.0.1:2156", "http://[::1]:2156"} {
		if _, err := validateLoopbackURL(good); err != nil {
			t.Fatalf("validateLoopbackURL rejected valid loopback %q: %v", good, err)
		}
	}

	// 3. EnsureAdminPassword 生成 16 字节(>=22字符)随机初始密码并写入 state/.initial_admin_password
	dir := t.TempDir()
	t.Setenv("GPP_CONFIG", filepath.Join(dir, "config.json"))
	config.InvalidateCache()
	EnsureAdminPassword()
	pw := config.Load().AdminPassword
	if len(pw) < 22 {
		t.Fatalf("generated admin password too short: len=%d", len(pw))
	}
	fileBytes, err := os.ReadFile(filepath.Join(dir, "state", initialAdminPWFile))
	if err != nil || strings.TrimSpace(string(fileBytes)) != pw {
		t.Fatalf("initial password file mismatch: err=%v content=%q", err, string(fileBytes))
	}

	// 4. public_status singleflight + atomic.Pointer 并发读压测 & 单次 audit 解析校验
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	auditJSON := `{"successful_express_project":"proj-win","last_express_project":"proj-last","credential_projects":["proj-a","proj-b"],"node_visits":3,"pvp_attempts":5,"rate_limits":2,"request_adjusted":true}`
	rows := []map[string]any{{
		"express_project":     auditJSON,
		"express_group":       auditJSON,
		"credential_projects": auditJSON,
		"tried_nodes":         auditJSON,
		"pvp_attempts":        auditJSON,
		"rate_limits":         auditJSON,
		"request_adjusted":    auditJSON,
	}}
	formatPublicHistoryRows(rows, "", nil)
	if rows[0]["express_project"] != "proj-win" ||
		rows[0]["express_group"] != "proj-last" ||
		rows[0]["credential_projects"] != "proj-a / proj-b" ||
		rows[0]["tried_nodes"] != float64(3) ||
		rows[0]["pvp_attempts"] != float64(5) ||
		rows[0]["rate_limits"] != float64(2) ||
		*(rows[0]["request_adjusted"].(*bool)) != true {
		t.Fatalf("single-pass audit extraction mismatch: %#v", rows[0])
	}

	cfg := config.DefaultConfig()
	cfg.PublicService.Enabled = config.BoolPtr(true)
	srv := NewServer(ServerDeps{Cfg: config.StaticProvider(cfg), Stats: store})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			raw := srv.publicStatusPageJSON(true, 1, 20)
			if !bytes.Contains(raw, []byte(`"active"`)) {
				t.Errorf("bad active payload: %s", raw)
			}
		}()
		go func() {
			defer wg.Done()
			raw := srv.publicStatusPageJSON(false, 1, 20)
			if !bytes.Contains(raw, []byte(`"features"`)) {
				t.Errorf("bad full payload: %s", raw)
			}
		}()
	}
	wg.Wait()
}

func TestAdminClientIP_LoopbackTrustAndSpoofDefense(t *testing.T) {
	// 1. 回环地址信任合法 X-Real-IP（去除空白、方括号与端口），非法值安全回退。
	cases := []struct {
		name       string
		remoteAddr string
		xRealIP    string
		want       string
	}{
		{"loopback_v4_trust_v4", "127.0.0.1:12345", "198.51.100.7", "198.51.100.7"},
		{"loopback_v4_trust_v4_with_port_and_spaces", "127.0.0.1:12345", "  198.51.100.8:443  ", "198.51.100.8"},
		{"loopback_v6_trust_v6_with_port", "[::1]:54321", " [2001:db8::9]:8443 ", "2001:db8::9"},
		{"loopback_v6_trust_plain_v6", "[::1]:54321", "2001:db8::a", "2001:db8::a"},
		{"loopback_v4mapped_trust", "[::ffff:127.0.0.1]:8080", "198.51.100.9", "198.51.100.9"},
		{"loopback_invalid_header_fallback", "127.0.0.1:12345", "not-an-ip", "127.0.0.1"},
		{"loopback_multi_value_header_fallback", "127.0.0.1:12345", "198.51.100.7, 198.51.100.8", "127.0.0.1"},
		{"loopback_empty_header_fallback", "[::1]:54321", "   ", "::1"},
		{"non_loopback_v4_reject_spoof", "203.0.113.55:12345", "198.51.100.7", "203.0.113.55"},
		{"non_loopback_v6_reject_spoof", "[2001:db8::5]:12345", "198.51.100.7", "2001:db8::5"},
		{"private_lan_reject_spoof", "10.0.0.5:9000", "198.51.100.7", "10.0.0.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/admin/api/check-auth", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.xRealIP != "" {
				req.Header.Set("X-Real-IP", tc.xRealIP)
			}
			if got := adminClientIP(req); got != tc.want {
				t.Fatalf("adminClientIP(remote=%q, xRealIP=%q) = %q, want %q", tc.remoteAddr, tc.xRealIP, got, tc.want)
			}
		})
	}

	// 2. peer_bridge 内部对等校验不受影响：即使来自回环，携带 X-Real-IP 仍必须被 isDirectLoopback 拒绝。
	peerReq := httptest.NewRequest(http.MethodGet, internalPeerHealthPath, nil)
	peerReq.RemoteAddr = "127.0.0.1:54321"
	peerReq.Header.Set("X-Real-IP", "198.51.100.7")
	if isDirectLoopback(peerReq) {
		t.Fatal("isDirectLoopback must still reject requests carrying X-Real-IP")
	}

	// 3. 登录限流与日志输出在回环反代下使用真实 IP，在非回环直连下拒绝伪造头绕过。
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, func(c *config.AppConfig) {
		c.AdminPath = privateTestName
	})
	srv := NewServer(ServerDeps{VC: fx.vc, Keys: fx.keys, Cfg: config.GetProvider()})
	resetAdminLoginLimiter()
	t.Cleanup(resetAdminLoginLimiter)

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	// 经回环反代传入真实 IP 198.51.100.10 连续失败 5 次 -> 锁定，而另一个真实 IP 198.51.100.20 仍可正常登录。
	for i := 0; i < adminLoginMaxFailures; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"wrong"}`))
		r.RemoteAddr = "127.0.0.1:40001"
		r.Header.Set("X-Real-IP", "198.51.100.10")
		srv.admin.adminLogin(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("loopback proxy attempt %d status=%d, want 401", i+1, w.Code)
		}
	}
	wLocked := httptest.NewRecorder()
	rLocked := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	rLocked.RemoteAddr = "127.0.0.1:40002"
	rLocked.Header.Set("X-Real-IP", "198.51.100.10")
	srv.admin.adminLogin(wLocked, rLocked)
	if wLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 198.51.100.10 locked with 429, got %d", wLocked.Code)
	}

	wOther := httptest.NewRecorder()
	rOther := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	rOther.RemoteAddr = "127.0.0.1:40003"
	rOther.Header.Set("X-Real-IP", "198.51.100.20")
	srv.admin.adminLogin(wOther, rOther)
	if wOther.Code != http.StatusOK {
		t.Fatalf("expected distinct real IP 198.51.100.20 allowed, got %d", wOther.Code)
	}

	// 非回环攻击者每次更换伪造 X-Real-IP，仍按真实 RemoteAddr 被锁定。
	for i := 0; i < adminLoginMaxFailures; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"wrong"}`))
		r.RemoteAddr = "203.0.113.88:50000"
		r.Header.Set("X-Real-IP", fmt.Sprintf("198.51.100.%d", 100+i))
		srv.admin.adminLogin(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("spoof attempt %d status=%d, want 401", i+1, w.Code)
		}
	}
	wSpoofLocked := httptest.NewRecorder()
	rSpoofLocked := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader(`{"password":"test-admin-pw"}`))
	rSpoofLocked.RemoteAddr = "203.0.113.88:50009"
	rSpoofLocked.Header.Set("X-Real-IP", "198.51.100.200")
	srv.admin.adminLogin(wSpoofLocked, rSpoofLocked)
	if wSpoofLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("non-loopback spoofing X-Real-IP must still be locked 429, got %d", wSpoofLocked.Code)
	}

	// 改密码日志也应记录 adminClientIP(r)。
	wChg := httptest.NewRecorder()
	rChg := httptest.NewRequest(http.MethodPost, "/api/admin/change-password", strings.NewReader(`{"old_password":"test-admin-pw","new_password":"new-strong-pw"}`))
	rChg.RemoteAddr = "127.0.0.1:40099"
	rChg.Header.Set("X-Real-IP", "198.51.100.30")
	srv.admin.adminChangePassword(wChg, rChg)
	if wChg.Code != http.StatusOK {
		t.Fatalf("adminChangePassword failed: %d %s", wChg.Code, wChg.Body.String())
	}

	logs := logBuf.String()
	for _, wantLog := range []string{
		"来源 IP: 198.51.100.10",
		"来源 IP: 198.51.100.20",
		"来源 IP: 203.0.113.88",
		"来源 IP: 198.51.100.30",
	} {
		if !strings.Contains(logs, wantLog) {
			t.Fatalf("expected admin auth log to contain %q, got:\n%s", wantLog, logs)
		}
	}
	if strings.Contains(logs, "127.0.0.1:400") || strings.Contains(logs, "203.0.113.88:500") {
		t.Fatalf("admin auth logs must print adminClientIP(r) instead of raw r.RemoteAddr:\n%s", logs)
	}
}

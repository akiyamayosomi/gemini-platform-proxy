package api

import (
	"crypto/hmac"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

const (
	adminCookieName   = "admin_token"
	adminSessionTTL   = 24 * time.Hour
	sessionSecretFile = ".session_secret"
	initialAdminPWFile = ".initial_admin_password"

	adminLoginMaxFailures  = 5
	adminLoginWindow       = 5 * time.Minute
	adminLoginLockDuration = 3 * time.Minute
	adminLoginMaxTrackedIP = 4096
)

var (
	//nolint:gochecknoglobals // 管理员会话吊销状态
	adminSessionsMu sync.Mutex
	//nolint:gochecknoglobals // 已登出但尚未过期的会话令牌
	revokedTokens = map[string]time.Time{}

	//nolint:gochecknoglobals // 共享会话密钥缓存
	sessionSecretMu    sync.Mutex
	sessionSecretPath  string
	sessionSecretMtime time.Time
	sessionSecretBytes []byte

	derivedKeyPath   string
	derivedKeyMtime  time.Time
	derivedKeyPWHash [32]byte
	derivedKeyBytes  []byte

	//nolint:gochecknoglobals // 按客户端 IP 统计登录失败次数
	adminLoginLimiter = newLoginRateLimiter()
)

type loginFailureBucket struct {
	failures    []time.Time
	lockedUntil time.Time
	lastSeen    time.Time
}

type loginRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*loginFailureBucket
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{buckets: make(map[string]*loginFailureBucket)}
}

func (l *loginRateLimiter) allow(ip string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[ip]
	if !ok {
		return true, 0
	}
	if now.Before(b.lockedUntil) {
		retry := int(b.lockedUntil.Sub(now).Seconds()) + 1
		if retry < 1 {
			retry = 1
		}
		return false, retry
	}
	return true, 0
}

func (l *loginRateLimiter) recordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) >= adminLoginMaxTrackedIP {
		cutoff := now.Add(-adminLoginWindow)
		for k, v := range l.buckets {
			if now.After(v.lockedUntil) && v.lastSeen.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
		if len(l.buckets) >= adminLoginMaxTrackedIP {
			l.buckets = make(map[string]*loginFailureBucket)
		}
	}
	b := l.buckets[ip]
	if b == nil {
		b = &loginFailureBucket{}
		l.buckets[ip] = b
	}
	b.lastSeen = now
	cutoff := now.Add(-adminLoginWindow)
	kept := b.failures[:0]
	for _, ts := range b.failures {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	b.failures = kept
	if len(b.failures) >= adminLoginMaxFailures {
		b.lockedUntil = now.Add(adminLoginLockDuration)
		b.failures = b.failures[:0]
	}
}

func (l *loginRateLimiter) reset(ip string) {
	l.mu.Lock()
	delete(l.buckets, ip)
	l.mu.Unlock()
}

// parseHeaderClientIP 从反向代理转发头（如 X-Real-IP）提取合法的纯 IP 字符串，自动去除空白、方括号与端口。
func parseHeaderClientIP(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	candidate := trimmed
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		candidate = host
	}
	candidate = strings.Trim(strings.TrimSpace(candidate), "[]")
	if ip := net.ParseIP(candidate); ip != nil {
		return ip.String()
	}
	return ""
}

// splitRemoteHost 解析 r.RemoteAddr 中的主机部分及对应 IP（若可解析）。
func splitRemoteHost(remoteAddr string) (string, net.IP) {
	remote := strings.TrimSpace(remoteAddr)
	if remote == "" {
		return "unknown", nil
	}
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return "unknown", nil
	}
	return host, net.ParseIP(host)
}

// adminClientIP 返回管理端请求的真实客户端 IP：
// 仅当 r.RemoteAddr 解析为回环地址（127.0.0.1 / ::1 / ::ffff:127.0.0.1 等）时，
// 信任并提取合法的 X-Real-IP 请求头，否则直接回退到 r.RemoteAddr 的主机部分，防止公网直连伪造转发头。
func adminClientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	host, remoteIP := splitRemoteHost(r.RemoteAddr)
	if remoteIP != nil && remoteIP.IsLoopback() {
		if realIP := parseHeaderClientIP(r.Header.Get("X-Real-IP")); realIP != "" {
			return realIP
		}
	}
	return host
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func setAdminSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     adminCookieName,
		Value:    value,
		Path:     adminCookiePath(r),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   isHTTPSRequest(r),
		MaxAge:   maxAge,
	})
}

// checkAdminSameOrigin 对管理端写请求校验浏览器同源标识。
func checkAdminSameOrigin(r *http.Request) bool {
	if r == nil {
		return false
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
	default:
		return true
	}
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" {
		if !strings.EqualFold(sfs, "same-origin") && !strings.EqualFold(sfs, "none") {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

// ensureStateSecret 原子读取或创建 <configDir>/state/<filename>（32 字节随机 hex，权限 0600）。
func ensureStateSecret(configDir, filename string) (string, error) {
	if strings.TrimSpace(configDir) == "" {
		configDir = config.ConfigDir()
	}
	dir := filepath.Join(configDir, "state")
	target := filepath.Join(dir, filename)

	readExisting := func() (string, bool) {
		data, err := os.ReadFile(target)
		if err != nil {
			return "", false
		}
		val := strings.TrimSpace(string(data))
		if len(val) < 32 {
			return "", false
		}
		if _, err := hex.DecodeString(val); err != nil {
			return "", false
		}
		return val, true
	}

	if val, ok := readExisting(); ok {
		return val, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := cryptorand.Read(raw); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(raw)

	tmp, err := os.CreateTemp(dir, "."+filename+".*.tmp")
	if err == nil {
		tmpName := tmp.Name()
		writeErr := func() error {
			if _, werr := tmp.WriteString(secret); werr != nil {
				return werr
			}
			_ = tmp.Chmod(0o600)
			if serr := tmp.Sync(); serr != nil {
				return serr
			}
			return tmp.Close()
		}()
		if writeErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		} else {
			linkErr := os.Link(tmpName, target)
			_ = os.Remove(tmpName)
			if linkErr == nil {
				_ = os.Chmod(target, 0o600)
				return secret, nil
			}
			if errors.Is(linkErr, os.ErrExist) {
				if val, ok := readExisting(); ok {
					return val, nil
				}
			}
		}
	}

	// 文件系统不支持硬链接时，使用 O_CREATE|O_EXCL 独占创建。
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, werr := f.WriteString(secret)
		_ = f.Sync()
		cerr := f.Close()
		if werr == nil && cerr == nil {
			return secret, nil
		}
		_ = os.Remove(target)
		if werr != nil {
			return "", werr
		}
		return "", cerr
	}
	if errors.Is(err, os.ErrExist) {
		for range 5 {
			if val, ok := readExisting(); ok {
				return val, nil
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return "", err
}

// EnsureAdminSessionSecret 确保共享会话密钥文件 config/state/.session_secret 已就绪。
func EnsureAdminSessionSecret() error {
	_, err := loadAdminSessionSecret()
	return err
}

func loadAdminSessionSecret() ([]byte, error) {
	cfgDir := config.ConfigDir()
	path := filepath.Join(cfgDir, "state", sessionSecretFile)

	sessionSecretMu.Lock()
	defer sessionSecretMu.Unlock()

	if sessionSecretPath == path && len(sessionSecretBytes) > 0 {
		if info, err := os.Stat(path); err == nil && info.ModTime().Equal(sessionSecretMtime) {
			cp := make([]byte, len(sessionSecretBytes))
			copy(cp, sessionSecretBytes)
			return cp, nil
		}
	}

	secretHex, err := ensureStateSecret(cfgDir, sessionSecretFile)
	if err != nil {
		return nil, err
	}
	secretBytes, err := hex.DecodeString(secretHex)
	if err != nil || len(secretBytes) == 0 {
		secretBytes = []byte(secretHex)
	}
	var mtime time.Time
	if info, serr := os.Stat(path); serr == nil {
		mtime = info.ModTime()
	}
	sessionSecretPath = path
	sessionSecretMtime = mtime
	sessionSecretBytes = make([]byte, len(secretBytes))
	copy(sessionSecretBytes, secretBytes)
	return secretBytes, nil
}

func deriveAdminSessionKey() []byte {
	pwHash := sha256.Sum256([]byte(strings.TrimSpace(config.Load().AdminPassword)))
	secret, err := loadAdminSessionSecret()
	if err != nil {
		log.Printf("[Admin] 读取共享会话密钥失败，改用进程内临时密钥: %v", err)
		sessionSecretMu.Lock()
		if len(sessionSecretBytes) == 0 {
			tmp := make([]byte, 32)
			_, _ = cryptorand.Read(tmp)
			sessionSecretBytes = tmp
		}
		secret = make([]byte, len(sessionSecretBytes))
		copy(secret, sessionSecretBytes)
		sessionSecretMu.Unlock()
	}

	sessionSecretMu.Lock()
	defer sessionSecretMu.Unlock()
	if len(derivedKeyBytes) == sha256.Size &&
		derivedKeyPath == sessionSecretPath &&
		derivedKeyMtime.Equal(sessionSecretMtime) &&
		derivedKeyPWHash == pwHash {
		cp := make([]byte, len(derivedKeyBytes))
		copy(cp, derivedKeyBytes)
		return cp
	}
	h := sha256.New()
	_, _ = h.Write(secret)
	_, _ = h.Write([]byte(":"))
	_, _ = h.Write(pwHash[:])
	sum := h.Sum(nil)
	derivedKeyPath = sessionSecretPath
	derivedKeyMtime = sessionSecretMtime
	derivedKeyPWHash = pwHash
	derivedKeyBytes = make([]byte, len(sum))
	copy(derivedKeyBytes, sum)
	return sum
}

func computeAdminTokenSig(key []byte, payload string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func issueAdminTokenAt(now time.Time, ttl time.Duration) string {
	exp := now.Add(ttl).Unix()
	expHex := fmt.Sprintf("%016x", exp)
	nonce := make([]byte, 16)
	_, _ = cryptorand.Read(nonce)
	nonceHex := hex.EncodeToString(nonce)
	payload := expHex + "." + nonceHex
	sigHex := hex.EncodeToString(computeAdminTokenSig(deriveAdminSessionKey(), payload))
	return payload + "." + sigHex
}

func issueAdminToken() string {
	return issueAdminTokenAt(time.Now(), adminSessionTTL)
}

func parseAdminToken(tok string) (expUnix int64, payload string, sig []byte, ok bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return 0, "", nil, false
	}
	expHex, nonceHex, sigHex := parts[0], parts[1], parts[2]
	if expHex == "" || len(nonceHex) < 16 || len(sigHex) != sha256.Size*2 {
		return 0, "", nil, false
	}
	expUnix, err := strconv.ParseInt(expHex, 16, 64)
	if err != nil || expUnix <= 0 {
		return 0, "", nil, false
	}
	if _, err := hex.DecodeString(nonceHex); err != nil {
		return 0, "", nil, false
	}
	sig, err = hex.DecodeString(sigHex)
	if err != nil || len(sig) != sha256.Size {
		return 0, "", nil, false
	}
	return expUnix, expHex + "." + nonceHex, sig, true
}

func checkAdminToken(tok string) bool {
	if tok == "" {
		return false
	}
	expUnix, payload, sig, ok := parseAdminToken(tok)
	if !ok {
		return false
	}
	now := time.Now()
	if now.After(time.Unix(expUnix, 0)) {
		adminSessionsMu.Lock()
		delete(revokedTokens, tok)
		adminSessionsMu.Unlock()
		return false
	}
	adminSessionsMu.Lock()
	if exp, revoked := revokedTokens[tok]; revoked {
		if now.After(exp) {
			delete(revokedTokens, tok)
		}
		adminSessionsMu.Unlock()
		return false
	}
	adminSessionsMu.Unlock()

	expected := computeAdminTokenSig(deriveAdminSessionKey(), payload)
	return hmac.Equal(sig, expected)
}

func dropAdminToken(tok string) {
	if tok == "" {
		return
	}
	exp := time.Now().Add(adminSessionTTL)
	if expUnix, _, _, ok := parseAdminToken(tok); ok {
		exp = time.Unix(expUnix, 0)
	}
	adminSessionsMu.Lock()
	revokedTokens[tok] = exp
	adminSessionsMu.Unlock()
}

func cleanupAdminSessions() int {
	now := time.Now()
	adminSessionsMu.Lock()
	defer adminSessionsMu.Unlock()
	n := 0
	for tok, exp := range revokedTokens {
		if now.After(exp) {
			delete(revokedTokens, tok)
			n++
		}
	}
	return n
}

func adminTokenFromRequest(r *http.Request) string {
	if c, err := r.Cookie(adminCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func requireAdmin(r *http.Request) bool {
	return checkAdminToken(adminTokenFromRequest(r))
}

func StartAdminSessionCleanup(interval time.Duration) func() {
	if interval <= 0 {
		interval = time.Hour
	}
	stopCh := make(chan struct{})
	var once sync.Once
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				if n := cleanupAdminSessions(); n > 0 {
					log.Printf("[Admin] 已清理 %d 个过期会话令牌", n)
				}
			case <-stopCh:
				return
			}
		}
	}()
	return func() {
		once.Do(func() {
			close(stopCh)
		})
	}
}

// EnsureAdminPasswordTracked 确保 config.json 中已设置管理员密码；仅在首次生成时返回明文初始密码。
func EnsureAdminPasswordTracked() (string, bool) {
	if strings.TrimSpace(config.Load().AdminPassword) != "" {
		return "", false
	}
	b := make([]byte, 16)
	if _, err := cryptorand.Read(b); err != nil {
		log.Printf("[Admin] 生成管理员密码失败：%v", err)
		return "", false
	}
	pw := base64.RawURLEncoding.EncodeToString(b)
	if err := config.WriteSettings(map[string]any{"admin_password": pw}); err != nil {
		log.Printf("[Admin] 写入管理员密码到 config.json 失败：%v", err)
		return "", false
	}
	stateDir := filepath.Join(config.ConfigDir(), "state")
	pwPath := filepath.Join(stateDir, initialAdminPWFile)
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		log.Printf("[Admin] 创建初始密码目录失败：%v", err)
	} else if err := os.WriteFile(pwPath, []byte(pw+"\n"), 0o600); err != nil {
		log.Printf("[Admin] 写入初始密码文件失败：%v", err)
	}
	return pw, true
}

func EnsureAdminPassword() {
	_, _ = EnsureAdminPasswordTracked()
}

// AdminConsoleURL 根据监听地址与管理路径拼接管理控制台完整访问地址。
func AdminConsoleURL(listenAddr, adminPath string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		host = "127.0.0.1"
		port = "2156"
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	hostPort := host + ":" + port
	if strings.Contains(host, ":") {
		hostPort = "[" + host + "]:" + port
	}
	adminPath = strings.Trim(strings.TrimSpace(adminPath), "/")
	return "http://" + hostPort + "/" + adminPath + "/"
}

// FormatAdminStartupBanner 生成管理控制台启动提示文本；仅在首次生成密码时输出初始密码。
func FormatAdminStartupBanner(listenAddr, adminPath, initialPassword string, pathCreated bool) string {
	consoleURL := AdminConsoleURL(listenAddr, adminPath)
	if initialPassword == "" && !pathCreated {
		return fmt.Sprintf("[Admin] 管理控制台地址: %s", consoleURL)
	}
	var sb strings.Builder
	sb.WriteString("\n--------------------------------------------------------------------\n")
	sb.WriteString("  管理控制台访问信息\n")
	sb.WriteString("--------------------------------------------------------------------\n")
	sb.WriteString("  访问地址: ")
	sb.WriteString(consoleURL)
	sb.WriteByte('\n')
	if initialPassword != "" {
		sb.WriteString("  初始密码: ")
		sb.WriteString(initialPassword)
		sb.WriteByte('\n')
		sb.WriteString("  修改路径: 登录后台 -> 外观与安全 -> 安全设置 -> 修改密码（初始密码仅首次启动显示）\n")
	}
	sb.WriteString("--------------------------------------------------------------------\n")
	return sb.String()
}

// EmitAdminStartupBanner 向终端与运行日志输出管理控制台访问信息。
func EmitAdminStartupBanner(stderr io.Writer, listenAddr, adminPath, initialPassword string, pathCreated bool) {
	banner := FormatAdminStartupBanner(listenAddr, adminPath, initialPassword, pathCreated)
	if initialPassword != "" || pathCreated {
		if stderr != nil {
			_, _ = fmt.Fprintln(stderr, banner)
		}
		consoleURL := AdminConsoleURL(listenAddr, adminPath)
		if initialPassword != "" {
			log.Printf("[Admin] 首次启动，管理控制台地址: %s，初始密码: %s", consoleURL, initialPassword)
		} else {
			log.Printf("[Admin] 已生成管理后台路径，访问地址: %s", consoleURL)
		}
		return
	}
	log.Print(banner)
}

func (adm *AdminHandler) adminLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	now := time.Now()
	clientIP := adminClientIP(r)
	if allowed, retryAfter := adminLoginLimiter.allow(clientIP, now); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeJSON(w, http.StatusTooManyRequests, adminErr("登录失败次数过多，请稍后再试"))
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	expected := strings.TrimSpace(config.Load().AdminPassword)
	if expected == "" {
		writeJSON(w, http.StatusInternalServerError, adminErr("管理员密码未初始化"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(body.Password)), []byte(expected)) != 1 {
		adminLoginLimiter.recordFailure(clientIP, now)
		log.Printf("[Security] 管理后台登录失败：密码错误（来源 IP: %s）", clientIP)
		writeJSON(w, http.StatusUnauthorized, adminErr("密码错误"))
		return
	}
	adminLoginLimiter.reset(clientIP)
	log.Printf("[Admin] 管理后台登录成功（来源 IP: %s）", clientIP)
	cleanupAdminSessions()
	tok := issueAdminToken()
	setAdminSessionCookie(w, r, tok, int(adminSessionTTL/time.Second))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminLogout(w http.ResponseWriter, r *http.Request) {
	dropAdminToken(adminTokenFromRequest(r))
	setAdminSessionCookie(w, r, "", -1)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminCheckAuth(w http.ResponseWriter, r *http.Request) {
	authenticated := requireAdmin(r)
	bgDisplay := adminBackgroundCSS(adm.cfg, r)
	bgValue := bgDisplay
	presets := []string{}
	if authenticated {
		bgValue = privateBackground(r, adm.cfg.BackgroundImage())
		presets = privateBackgrounds(r, adm.cfg.CustomBgPresets())
	}
	resp := map[string]any{
		"authenticated":      authenticated,
		"timezone":           tz.Name(),
		"timezone_label":     tz.OffsetLabel(tz.Now()),
		"background_image":   bgValue,
		"background_display": bgDisplay,
		"font_size":          adm.cfg.FontSize(),
		"font_color_type":    adm.cfg.FontColorType(),
		"font_color":         adm.cfg.FontColor(),
		"custom_bg_presets":  presets,
		"veil_opacity":       adm.cfg.VeilOpacity(),
		"card_opacity":       adm.cfg.CardOpacity(),
		"glass_blur":         adm.cfg.GlassBlur(),
		"bg_brightness":      adm.cfg.BgBrightness(),
		"bg_saturate":        adm.cfg.BgSaturate(),
		"bg_blur":            adm.cfg.BgBlur(),
		"bg_zoom":            adm.cfg.BgZoom(),
		"bg_offset_x":        adm.cfg.BgOffsetX(),
		"bg_offset_y":        adm.cfg.BgOffsetY(),
		"bg_size":            adm.cfg.BgSize(),
		"bg_position_x":      adm.cfg.BgPositionX(),
		"bg_position":        adm.cfg.BgPosition(),
		"card_radius":        adm.cfg.CardRadius(),
	}
	appendExtraBgAppearanceFields(resp, adm.cfg)
	writeJSON(w, http.StatusOK, resp)
}

func (adm *AdminHandler) adminChangePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	expected := strings.TrimSpace(config.Load().AdminPassword)
	if expected == "" {
		writeJSON(w, http.StatusInternalServerError, adminErr("管理员密码未初始化"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(body.OldPassword)), []byte(expected)) != 1 {
		writeJSON(w, http.StatusBadRequest, adminErr("原密码错误"))
		return
	}
	newPw := strings.TrimSpace(body.NewPassword)
	if len(newPw) < 6 {
		writeJSON(w, http.StatusBadRequest, adminErr("新密码不能少于 6 个字符"))
		return
	}
	if err := config.WriteSettings(map[string]any{"admin_password": newPw}); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存新密码失败"))
		return
	}
	cleanupAdminSessions()

	setAdminSessionCookie(w, r, "", -1)
	log.Printf("[Security] 管理员密码已修改，已有登录会话已失效（来源 IP: %s）", adminClientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

package api

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// resetAdminLoginLimiter 清空登录失败限流表（测试专用辅助）。
func resetAdminLoginLimiter() {
	adminLoginLimiter.mu.Lock()
	adminLoginLimiter.buckets = make(map[string]*loginFailureBucket)
	adminLoginLimiter.mu.Unlock()
}

// resetAdminSessions 清空包级吊销表与会话密钥缓存，避免用例间互相污染。
func resetAdminSessions() {
	adminSessionsMu.Lock()
	revokedTokens = map[string]time.Time{}
	adminSessionsMu.Unlock()

	sessionSecretMu.Lock()
	sessionSecretPath = ""
	sessionSecretMtime = time.Time{}
	sessionSecretBytes = nil
	derivedKeyPath = ""
	derivedKeyMtime = time.Time{}
	derivedKeyPWHash = [32]byte{}
	derivedKeyBytes = nil
	sessionSecretMu.Unlock()

	resetAdminLoginLimiter()
}

func useTempConfigForSessionTest(t *testing.T) {
	t.Helper()
	t.Setenv("GPP_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	config.InvalidateCache()
	resetAdminSessions()
}

// ---- session token：生成 / 校验 / 过期 / 登出 ----

func TestAdminSessionLifecycle(t *testing.T) {
	useTempConfigForSessionTest(t)

	tok := issueAdminToken()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || len(parts[0]) != 16 || len(parts[1]) != 32 || len(parts[2]) != 64 {
		t.Fatalf("token 应为 <expHex>.<nonceHex>.<sigHex> 格式，实际 %q", tok)
	}
	if !checkAdminToken(tok) {
		t.Fatalf("刚签发的 token 应有效")
	}
	// 两次签发不应相同（crypto/rand nonce）。
	if tok2 := issueAdminToken(); tok2 == tok {
		t.Fatalf("两次签发的 token 不应相同")
	}

	// 空 token / 未知 token / 篡改签名均无效。
	if checkAdminToken("") || checkAdminToken("deadbeef") || checkAdminToken(parts[0]+"."+parts[1]+"."+strings.Repeat("0", 64)) {
		t.Fatalf("空/未知/篡改 token 应无效")
	}

	// 登出后失效。
	dropAdminToken(tok)
	if checkAdminToken(tok) {
		t.Fatalf("dropAdminToken 后 token 应失效")
	}
}

func TestAdminSessionExpiry(t *testing.T) {
	useTempConfigForSessionTest(t)

	tok := issueAdminTokenAt(time.Now().Add(-2*time.Minute), time.Minute)
	if checkAdminToken(tok) {
		t.Fatalf("过期 token 应无效")
	}
	// 若吊销表中存在已过期 token，校验时应顺手删除它。
	adminSessionsMu.Lock()
	revokedTokens[tok] = time.Now().Add(-time.Minute)
	adminSessionsMu.Unlock()
	if checkAdminToken(tok) {
		t.Fatalf("过期 token 应无效")
	}
	adminSessionsMu.Lock()
	_, stillThere := revokedTokens[tok]
	adminSessionsMu.Unlock()
	if stillThere {
		t.Fatalf("校验时应顺手清理过期吊销记录")
	}
}

func TestCleanupAdminSessions(t *testing.T) {
	useTempConfigForSessionTest(t)

	now := time.Now()
	adminSessionsMu.Lock()
	revokedTokens["live1"] = now.Add(time.Hour)
	revokedTokens["live2"] = now.Add(time.Hour)
	revokedTokens["dead1"] = now.Add(-time.Hour)
	revokedTokens["dead2"] = now.Add(-time.Second)
	adminSessionsMu.Unlock()

	if n := cleanupAdminSessions(); n != 2 {
		t.Fatalf("应清理 2 个过期吊销记录，实际 %d", n)
	}
	adminSessionsMu.Lock()
	left := len(revokedTokens)
	adminSessionsMu.Unlock()
	if left != 2 {
		t.Fatalf("清理后应剩 2 个未过期吊销记录，实际 %d", left)
	}
}

func TestStartAdminSessionCleanup(t *testing.T) {
	useTempConfigForSessionTest(t)
	now := time.Now()
	adminSessionsMu.Lock()
	revokedTokens["dead"] = now.Add(-time.Hour)
	adminSessionsMu.Unlock()

	stop := StartAdminSessionCleanup(10 * time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	stop()

	adminSessionsMu.Lock()
	left := len(revokedTokens)
	adminSessionsMu.Unlock()
	if left != 0 {
		t.Fatalf("StartAdminSessionCleanup 应定期清理过期吊销记录，实际剩余 %d", left)
	}
}

// ---- key 脱敏 ----

func TestMaskKey(t *testing.T) {
	dots := strings.Repeat("•", 20)
	cases := []struct{ in, want string }{
		{"sk-a1b2c3d49f0e", "sk-a1b" + dots + "9f0e"},
		{"sk-abcdef123", "sk-abc" + dots + "f123"},
		{"sk-12345", "sk" + dots + "45"},
		{"abcdef", "ab" + dots + "ef"},
		{"abcde", dots},
		{"sk-1", dots},
		{"", ""},
		{"   ", ""},
	}
	for _, c := range cases {
		if got := maskKey(c.in); got != c.want {
			t.Errorf("maskKey(%q)=%q，期望 %q", c.in, got, c.want)
		}
	}
}

// ---- generateAPIKey ----

func TestGenerateAPIKey(t *testing.T) {
	k1 := generateAPIKey()
	k2 := generateAPIKey()
	if !strings.HasPrefix(k1, "sk-") {
		t.Fatalf("生成的 key 应以 sk- 开头，实际 %q", k1)
	}
	if len(k1) != 3+48 { // "sk-" + 24 字节 hex(48 字符)
		t.Fatalf("生成的 key 长度应为 51，实际 %d", len(k1))
	}
	if k1 == k2 {
		t.Fatalf("两次生成的 key 不应相同")
	}
}

// ---- EnsureAdminPassword：空密码时生成并写回 config.json ----

func TestEnsureAdminPasswordGenerates(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("GPP_CONFIG", cfgPath)
	t.Setenv("PROXY_URL", "") // 确保不被环境覆盖干扰
	config.InvalidateCache()

	// 初始无配置文件 → admin_password 为空 → 应生成。
	EnsureAdminPassword()

	cfg := config.Load()
	if strings.TrimSpace(cfg.AdminPassword) == "" {
		t.Fatalf("EnsureAdminPassword 后 admin_password 不应为空")
	}
	generated := cfg.AdminPassword

	// 第二次调用应保留已有密码（不覆盖）。
	config.InvalidateCache()
	EnsureAdminPassword()
	if got := config.Load().AdminPassword; got != generated {
		t.Fatalf("已有密码不应被覆盖：原 %q，现 %q", generated, got)
	}
}

package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

const (
	discordAuthSecretFile   = ".discord_auth_secret"
	discordSessionCookie    = "gpp_discord_session"
	discordStateCookie      = "gpp_discord_state"
	discordNoticeCookie     = "gpp_discord_notice"
	discordPassPrefix       = "dp1."
	discordSessionPrefix    = "ds1."
	discordStatePrefix      = "st1."
	discordNoticePrefix     = "dn1."
	discordStateTTL         = 10 * time.Minute
	discordNoticeTTL        = 5 * time.Minute
	discordUnverifiedTTL    = 10 * time.Minute
	discordStateCacheTTL    = 15 * time.Second
	discordStateCacheCap    = 8192
	discordActivityThrottle = 30 * time.Second
	discordAPIBaseDefault         = "https://discord.com/api/v10"
	discordOAuthAuthURL           = "https://discord.com/oauth2/authorize"
	discordHTTPTimeout            = 12 * time.Second
	discordMaxRespBytes           = 2 << 20
	discordActivityMaxAsync       = 64
	discordOAuthEncDomain            = "gpp-discord-oauth-token-aes256gcm-v1:"
	discordOAuthAccessSkewSec        = 60
	discordRefreshDefaultIntervalMs  = 2000
	discordRefreshMinIntervalMs      = 500
	discordRefreshMaxIntervalMs      = 30000
	discordRefreshDefaultThrottle    = time.Duration(discordRefreshDefaultIntervalMs) * time.Millisecond
	discordRefreshIntraUserDelay     = 250 * time.Millisecond
	discordRefreshMaxRetryAfter      = 15 * time.Second
	discordRefreshConsecutive429Abort = 3

	discordAuthRateLimitWindow       = time.Minute
	discordAuthRateLimitMax          = 20
	discordAuthRateLimitBurstWindow  = 10 * time.Second
	discordAuthRateLimitBurstMax     = 8
	discordAuthRateLimitMaxTrackedIP = 4096

	discordRefreshOutcomeUpdated           = "updated"
	discordRefreshOutcomeDemoted           = "demoted"
	discordRefreshOutcomeRecoveredEligible = "recovered_eligible"
	discordRefreshOutcomeNoToken           = "no_token"
	discordRefreshOutcomeRevokedGrant      = "revoked_grant"
	discordRefreshOutcomeFailed            = "failed"
)

type reqDiscordUserIDKey struct{}

func withDiscordUserID(ctx context.Context, discordUserID string) context.Context {
	if discordUserID == "" {
		return ctx
	}
	return context.WithValue(ctx, reqDiscordUserIDKey{}, discordUserID)
}

func discordUserIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(reqDiscordUserIDKey{}).(string)
	return v
}

// discordPassPayload 是写入 vxe1. 凭据包中 dp 字段的紧凑通行证载荷。
type discordPassPayload struct {
	UserID       string `json:"u"`
	TokenVersion int    `json:"v"`
	PassEpoch    int    `json:"e"`
	IssuedAt     int64  `json:"iat"`
	ExpiresAt    int64  `json:"exp"` // 0 表示永不过期
}

// discordSessionPayload 是浏览器会话 Cookie (gpp_discord_session) 的载荷。
type discordSessionPayload struct {
	UserID       string `json:"u"`
	TokenVersion int    `json:"v"`
	PassEpoch    int    `json:"e"`
	Username     string `json:"un,omitempty"`
	GlobalName   string `json:"gn,omitempty"`
	GuildNick    string `json:"nk,omitempty"`
	AvatarHash   string `json:"av,omitempty"`
	Verified     bool   `json:"ok"`
	ReasonCode   string `json:"rc,omitempty"`
	Reason       string `json:"rs,omitempty"`
	IssuedAt     int64  `json:"iat"`
	ExpiresAt    int64  `json:"exp"`
}

type discordStatePayload struct {
	Nonce       string `json:"n"`
	ReturnTo    string `json:"rt"`
	RedirectURI string `json:"ru,omitempty"`
	IssuedAt    int64  `json:"iat"`
	ExpiresAt   int64  `json:"exp"`
}

type discordNoticePayload struct {
	ReasonCode string `json:"rc"`
	Reason     string `json:"rs"`
	IssuedAt   int64  `json:"iat"`
	ExpiresAt  int64  `json:"exp"`
}

type discordPublicUserView struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	GlobalName   string `json:"global_name"`
	GuildNick    string `json:"guild_nick"`
	DisplayName  string `json:"display_name"`
	AvatarURL    string `json:"avatar_url"`
	VerifiedAt   int64  `json:"verified_at"`
	PassIssuedAt int64  `json:"pass_issued_at"`
	ExpiresAt    int64  `json:"expires_at"`
	TokenVersion int    `json:"token_version"`
}

type discordAuthPageState struct {
	Enabled                       bool                   `json:"enabled"`
	Required                      *bool                  `json:"required,omitempty"`
	Authenticated                 bool                   `json:"authenticated"`
	Verified                      bool                   `json:"verified"`
	Reason                        string                 `json:"reason"`
	ReasonCode                    string                 `json:"reason_code"`
	CustomNotice                  string                 `json:"custom_notice"`
	LoginURL                      string                 `json:"login_url"`
	RequireOnNicknameBinding      bool                   `json:"require_on_nickname_binding"`
	ShowHeaderWhenUnauthenticated bool                   `json:"show_header_when_unauthenticated"`
	Pass                          *string                `json:"pass,omitempty"`
	User                          *discordPublicUserView `json:"user"`
	Timezone                      string                 `json:"timezone,omitempty"`
	TimezoneLabel                 string                 `json:"timezone_label,omitempty"`
}

type discordAuthRateBucket struct {
	timestamps  []time.Time
	lastSeen    time.Time
	lastAuditAt time.Time
}

// discordAuthRateLimiter 为 /auth/discord/login 与 /auth/discord/callback 提供按真实 IP 的内存双层滑动窗口限流器，
// 兼顾短时突发防护与每分钟总量控制，并对同 IP 窗口内的 rate_limited 审计事件做节流去重与定期清理防内存泄漏。
type discordAuthRateLimiter struct {
	mu           sync.Mutex
	window       time.Duration
	limit        int
	burstWindow  time.Duration
	burstLimit   int
	maxTrackedIP int
	lastCleanup  time.Time
	buckets      map[string]*discordAuthRateBucket
}

func newDiscordAuthRateLimiter(window time.Duration, limit int, burstWindow time.Duration, burstLimit int) *discordAuthRateLimiter {
	return &discordAuthRateLimiter{
		window:       window,
		limit:        limit,
		burstWindow:  burstWindow,
		burstLimit:   burstLimit,
		maxTrackedIP: discordAuthRateLimitMaxTrackedIP,
		buckets:      make(map[string]*discordAuthRateBucket, 64),
	}
}

func (l *discordAuthRateLimiter) cleanupLocked(now time.Time) {
	if l == nil || len(l.buckets) == 0 {
		return
	}
	for ip, b := range l.buckets {
		seenExpired := now.Sub(b.lastSeen) >= l.window
		auditExpired := b.lastAuditAt.IsZero() || now.Sub(b.lastAuditAt) >= l.window
		if seenExpired && auditExpired {
			delete(l.buckets, ip)
		}
	}
	if l.maxTrackedIP > 0 && len(l.buckets) >= l.maxTrackedIP {
		// 仍超过容量上限时重建映射，确保内存绝对有界。
		l.buckets = make(map[string]*discordAuthRateBucket, 64)
	}
	l.lastCleanup = now
}

func (l *discordAuthRateLimiter) allow(ip string, now time.Time) (allowed bool, retryAfterSec int, shouldAudit bool) {
	if l == nil || l.limit <= 0 || l.window <= 0 {
		return true, 0, false
	}
	key := strings.TrimSpace(ip)
	if key == "" {
		key = "unknown"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.buckets == nil {
		l.buckets = make(map[string]*discordAuthRateBucket, 64)
	}
	if l.lastCleanup.IsZero() || now.Sub(l.lastCleanup) >= l.window || (l.maxTrackedIP > 0 && len(l.buckets) >= l.maxTrackedIP) {
		l.cleanupLocked(now)
	}

	b := l.buckets[key]
	if b == nil {
		b = &discordAuthRateBucket{}
		l.buckets[key] = b
	}
	b.lastSeen = now

	mainCutoff := now.Add(-l.window)
	kept := b.timestamps[:0]
	for _, ts := range b.timestamps {
		if ts.After(mainCutoff) {
			kept = append(kept, ts)
		}
	}
	b.timestamps = kept

	var wait time.Duration
	exceeded := false
	if len(b.timestamps) >= l.limit {
		exceeded = true
		if w := b.timestamps[0].Add(l.window).Sub(now); w > wait {
			wait = w
		}
	}
	if l.burstWindow > 0 && l.burstLimit > 0 {
		burstCutoff := now.Add(-l.burstWindow)
		burstCount := 0
		var earliestBurst time.Time
		for _, ts := range b.timestamps {
			if ts.After(burstCutoff) {
				if burstCount == 0 {
					earliestBurst = ts
				}
				burstCount++
			}
		}
		if burstCount >= l.burstLimit {
			exceeded = true
			if w := earliestBurst.Add(l.burstWindow).Sub(now); w > wait {
				wait = w
			}
		}
	}

	if exceeded {
		retry := int((wait + time.Second - 1) / time.Second)
		if retry < 1 {
			retry = 1
		}
		if b.lastAuditAt.IsZero() || now.Sub(b.lastAuditAt) >= l.window {
			b.lastAuditAt = now
			shouldAudit = true
		}
		return false, retry, shouldAudit
	}

	b.timestamps = append(b.timestamps, now)
	return true, 0, false
}

func (l *discordAuthRateLimiter) reset() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.buckets = make(map[string]*discordAuthRateBucket, 64)
	l.lastCleanup = time.Time{}
	l.mu.Unlock()
}

func (l *discordAuthRateLimiter) trackedCount() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

type cachedDiscordUserState struct {
	exists       bool
	user         db.DiscordUser
	projects     map[string]struct{}
	projectsLoad bool
	fetchedAt    time.Time
}

type verifiedDiscordPass struct {
	UserID       string
	TokenVersion int
	ExpiresAt    int64
}

type discordPassCheckError struct {
	ReasonCode string
	Message    string
	HTTPStatus int
}

func (e *discordPassCheckError) Error() string { return e.Message }

type discordAuthService struct {
	cfg    config.ConfigProvider
	store  *db.UsageStore
	vc     interface{ Net() *transport.NetworkClient }
	exit   *exitpool.Manager
	dialer transport.ProxyDialer

	// 测试可替换钩子（生产环境保持默认）
	apiBaseURL            string
	oauthAuthURL          string
	httpClient            *http.Client
	nowFn                 func() time.Time
	refreshThrottle       time.Duration
	refreshIntraUserDelay time.Duration
	refreshSleepFn        func(ctx context.Context, d time.Duration) error
	authRateLimiter       *discordAuthRateLimiter

	refreshAllRunning atomic.Bool

	secretMu       sync.Mutex
	secretPath     string
	secretMtime    time.Time
	secretBytes    []byte
	ephemeralKey   []byte

	cacheMu sync.RWMutex
	cache   map[string]*cachedDiscordUserState

	inflightMu        sync.Mutex
	inflight          map[string]int
	inflightCancels   map[string]map[uint64]context.CancelFunc
	inflightCancelSeq uint64

	activityMu    sync.Mutex
	lastTouchAt   map[string]time.Time
	activitySem   chan struct{}
	activityWG    sync.WaitGroup
}

func newDiscordAuthService(deps ServerDeps) *discordAuthService {
	svc := &discordAuthService{
		cfg:                   deps.Cfg,
		store:                 deps.Stats,
		exit:                  deps.Exit,
		dialer:                deps.Dialer,
		apiBaseURL:            discordAPIBaseDefault,
		oauthAuthURL:          discordOAuthAuthURL,
		refreshThrottle:       discordRefreshDefaultThrottle,
		refreshIntraUserDelay: discordRefreshIntraUserDelay,
		authRateLimiter: newDiscordAuthRateLimiter(
			discordAuthRateLimitWindow,
			discordAuthRateLimitMax,
			discordAuthRateLimitBurstWindow,
			discordAuthRateLimitBurstMax,
		),
		cache:           make(map[string]*cachedDiscordUserState, 64),
		inflight:        make(map[string]int, 32),
		inflightCancels: make(map[string]map[uint64]context.CancelFunc, 32),
		lastTouchAt:     make(map[string]time.Time, 64),
		activitySem:     make(chan struct{}, discordActivityMaxAsync),
	}
	if deps.VC != nil {
		svc.vc = deps.VC
	}
	return svc
}

func (d *discordAuthService) now() time.Time {
	if d != nil && d.nowFn != nil {
		return d.nowFn()
	}
	return time.Now()
}

func (d *discordAuthService) apiBase() string {
	if d != nil && strings.TrimSpace(d.apiBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(d.apiBaseURL), "/")
	}
	return discordAPIBaseDefault
}

func (d *discordAuthService) authURL() string {
	if d != nil && strings.TrimSpace(d.oauthAuthURL) != "" {
		return strings.TrimSpace(d.oauthAuthURL)
	}
	return discordOAuthAuthURL
}

func (d *discordAuthService) configDir() string {
	if d != nil && d.cfg != nil {
		if dir := strings.TrimSpace(d.cfg.ConfigDir()); dir != "" {
			return dir
		}
	}
	return config.ConfigDir()
}

// signingSecret 从 <configDir>/state/.discord_auth_secret 加载共享签名密钥（0600 权限，支持蓝绿双槽位共享）。
func (d *discordAuthService) signingSecret() []byte {
	cfgDir := d.configDir()
	path := filepath.Join(cfgDir, "state", discordAuthSecretFile)

	d.secretMu.Lock()
	defer d.secretMu.Unlock()

	if d.secretPath == path && len(d.secretBytes) > 0 {
		if info, err := os.Stat(path); err == nil && info.ModTime().Equal(d.secretMtime) {
			cp := make([]byte, len(d.secretBytes))
			copy(cp, d.secretBytes)
			return cp
		}
	}

	secretHex, err := ensureStateSecret(cfgDir, discordAuthSecretFile)
	if err != nil {
		log.Printf("[DiscordAuth] 读取或创建共享签名密钥失败，改用进程内临时密钥: %v", err)
		if len(d.ephemeralKey) == 0 {
			tmp := make([]byte, 32)
			_, _ = cryptorand.Read(tmp)
			d.ephemeralKey = tmp
		}
		cp := make([]byte, len(d.ephemeralKey))
		copy(cp, d.ephemeralKey)
		return cp
	}
	secretBytes, decErr := hex.DecodeString(secretHex)
	if decErr != nil || len(secretBytes) == 0 {
		secretBytes = []byte(secretHex)
	}
	var mtime time.Time
	if info, serr := os.Stat(path); serr == nil {
		mtime = info.ModTime()
	}
	d.secretPath = path
	d.secretMtime = mtime
	d.secretBytes = make([]byte, len(secretBytes))
	copy(d.secretBytes, secretBytes)
	cp := make([]byte, len(secretBytes))
	copy(cp, secretBytes)
	return cp
}

// oauthTokenCipherKey 从共享签名密钥经带域分离前缀的 SHA-256 派生固定 32 字节 AES-256 密钥。
func (d *discordAuthService) oauthTokenCipherKey() []byte {
	h := sha256.New()
	_, _ = h.Write([]byte(discordOAuthEncDomain))
	_, _ = h.Write(d.signingSecret())
	return h.Sum(nil)
}

// encryptOAuthToken 使用 AES-256-GCM 与随机 12 字节 nonce 加密 OAuth2 令牌，返回 base64url 密文。
func (d *discordAuthService) encryptOAuthToken(plain string) (string, error) {
	trimmed := strings.TrimSpace(plain)
	if trimmed == "" {
		return "", nil
	}
	block, err := aes.NewCipher(d.oauthTokenCipherKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := cryptorand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(trimmed), []byte(discordOAuthEncDomain))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

// decryptOAuthToken 解密 encryptOAuthToken 生成的 base64url AES-256-GCM 密文。
func (d *discordAuthService) decryptOAuthToken(encoded string) (string, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return "", errors.New("invalid oauth token encoding")
	}
	block, err := aes.NewCipher(d.oauthTokenCipherKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize+gcm.Overhead() {
		return "", errors.New("oauth token ciphertext too short")
	}
	plain, err := gcm.Open(nil, raw[:nonceSize], raw[nonceSize:], []byte(discordOAuthEncDomain))
	if err != nil {
		return "", errors.New("oauth token decrypt failed")
	}
	return string(plain), nil
}

func (d *discordAuthService) encryptOAuthTokenPair(accessToken, refreshToken string) (string, string, error) {
	accessEnc, err := d.encryptOAuthToken(accessToken)
	if err != nil {
		return "", "", err
	}
	refreshEnc, err := d.encryptOAuthToken(refreshToken)
	if err != nil {
		return "", "", err
	}
	return accessEnc, refreshEnc, nil
}

func (d *discordAuthService) signToken(prefix string, payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, d.signingSecret())
	_, _ = mac.Write([]byte(prefix))
	_, _ = mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return prefix + encoded + "." + sig, nil
}

func (d *discordAuthService) verifyToken(prefix, token string, dst any) error {
	if !strings.HasPrefix(token, prefix) {
		return errors.New("invalid token prefix")
	}
	rest := strings.TrimPrefix(token, prefix)
	encoded, sigB64, ok := strings.Cut(rest, ".")
	if !ok || encoded == "" || sigB64 == "" || strings.Contains(sigB64, ".") {
		return errors.New("invalid token format")
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(sigB64)
	if err != nil || len(sig) != sha256.Size {
		return errors.New("invalid token signature encoding")
	}
	mac := hmac.New(sha256.New, d.signingSecret())
	_, _ = mac.Write([]byte(prefix))
	_, _ = mac.Write([]byte(encoded))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return errors.New("token signature mismatch")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return errors.New("invalid token payload encoding")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("invalid token payload json")
	}
	return nil
}

func (d *discordAuthService) issuePass(userID string, tokenVersion, passEpoch int, nowUnix, expiresAt int64) (string, error) {
	if tokenVersion < 1 {
		tokenVersion = 1
	}
	if passEpoch < config.DefaultDiscordPassEpoch {
		passEpoch = config.DefaultDiscordPassEpoch
	}
	if expiresAt < 0 {
		expiresAt = 0
	}
	return d.signToken(discordPassPrefix, discordPassPayload{
		UserID:       strings.TrimSpace(userID),
		TokenVersion: tokenVersion,
		PassEpoch:    passEpoch,
		IssuedAt:     nowUnix,
		ExpiresAt:    expiresAt,
	})
}

func (d *discordAuthService) parsePass(token string) (discordPassPayload, error) {
	var p discordPassPayload
	if err := d.verifyToken(discordPassPrefix, strings.TrimSpace(token), &p); err != nil {
		return discordPassPayload{}, err
	}
	p.UserID = strings.TrimSpace(p.UserID)
	if p.UserID == "" || p.TokenVersion < 1 || p.PassEpoch < 1 || p.IssuedAt < 0 || p.ExpiresAt < 0 {
		return discordPassPayload{}, errors.New("invalid pass claims")
	}
	return p, nil
}

func (d *discordAuthService) issueSession(p discordSessionPayload) (string, error) {
	return d.signToken(discordSessionPrefix, p)
}

func (d *discordAuthService) parseSession(token string) (discordSessionPayload, bool) {
	var p discordSessionPayload
	if err := d.verifyToken(discordSessionPrefix, strings.TrimSpace(token), &p); err != nil {
		return discordSessionPayload{}, false
	}
	p.UserID = strings.TrimSpace(p.UserID)
	if p.UserID == "" || p.ExpiresAt <= 0 || d.now().Unix() >= p.ExpiresAt {
		return discordSessionPayload{}, false
	}
	return p, true
}

func (d *discordAuthService) issueState(returnTo, redirectURI string) (token string, nonce string, err error) {
	raw := make([]byte, 16)
	if _, err := cryptorand.Read(raw); err != nil {
		return "", "", err
	}
	nonce = hex.EncodeToString(raw)
	now := d.now()
	tok, err := d.signToken(discordStatePrefix, discordStatePayload{
		Nonce:       nonce,
		ReturnTo:    sanitizeDiscordReturnTo(returnTo),
		RedirectURI: strings.TrimSpace(redirectURI),
		IssuedAt:    now.Unix(),
		ExpiresAt:   now.Add(discordStateTTL).Unix(),
	})
	return tok, nonce, err
}

func (d *discordAuthService) parseState(token string) (discordStatePayload, bool) {
	var p discordStatePayload
	if err := d.verifyToken(discordStatePrefix, strings.TrimSpace(token), &p); err != nil {
		return discordStatePayload{}, false
	}
	if p.Nonce == "" || p.ExpiresAt <= 0 || d.now().Unix() >= p.ExpiresAt {
		return discordStatePayload{}, false
	}
	p.ReturnTo = sanitizeDiscordReturnTo(p.ReturnTo)
	return p, true
}

func (d *discordAuthService) issueNotice(reasonCode, reason string) (string, error) {
	now := d.now()
	return d.signToken(discordNoticePrefix, discordNoticePayload{
		ReasonCode: strings.TrimSpace(reasonCode),
		Reason:     strings.TrimSpace(reason),
		IssuedAt:   now.Unix(),
		ExpiresAt:  now.Add(discordNoticeTTL).Unix(),
	})
}

func (d *discordAuthService) parseNotice(token string) (discordNoticePayload, bool) {
	var p discordNoticePayload
	if err := d.verifyToken(discordNoticePrefix, strings.TrimSpace(token), &p); err != nil {
		return discordNoticePayload{}, false
	}
	if p.ExpiresAt <= 0 || d.now().Unix() >= p.ExpiresAt {
		return discordNoticePayload{}, false
	}
	return p, true
}

func sanitizeDiscordReturnTo(raw string) string {
	switch strings.TrimSpace(raw) {
	case "/status":
		return "/status"
	default:
		return "/credentials"
	}
}

func discordDisplayName(username, globalName, guildNick, userID string) string {
	for _, candidate := range []string{guildNick, globalName, username, userID} {
		if s := strings.TrimSpace(candidate); s != "" {
			return s
		}
	}
	return ""
}

func isSafeDiscordHash(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func discordAvatarURL(userID, avatarHash string) string {
	uid := strings.TrimSpace(userID)
	hash := strings.TrimSpace(avatarHash)
	if uid != "" && isSafeDiscordHash(uid) && isSafeDiscordHash(hash) {
		ext := "png"
		if strings.HasPrefix(hash, "a_") {
			ext = "gif"
		}
		return fmt.Sprintf("https://cdn.discordapp.com/avatars/%s/%s.%s?size=128", uid, hash, ext)
	}
	if n, err := strconv.ParseUint(uid, 10, 64); err == nil && uid != "" {
		idx := (n >> 22) % 6
		return fmt.Sprintf("https://cdn.discordapp.com/embed/avatars/%d.png", idx)
	}
	return ""
}

// publicDiscordReasonCode 对外返回给浏览器/客户端的拒绝原因码做统一脱敏，
// 将未入群与缺身份组合并为 identity_not_met，防止抓包反推社区/身份组门槛细节；
// 数据库与管理后台审计日志仍保留原始细项（not_in_guild / missing_role）。
func publicDiscordReasonCode(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "not_in_guild", "missing_role":
		return "identity_not_met"
	default:
		return strings.TrimSpace(code)
	}
}

func discordReasonText(code string) string {
	switch code {
	case "":
		return ""
	case "not_configured":
		return "管理员尚未完成 Discord OAuth2 配置（缺少 Client ID 或 Client Secret）"
	case "not_logged_in":
		return "请先使用 Discord 账号登录并完成社区身份验证"
	case "banned":
		return "当前 Discord 账号已被管理员禁用，无法使用此服务"
	case "revoked":
		return "当前代理密码已失效或被要求重验，请重新登录 Discord 完成验证"
	case "revoked_all":
		return "管理员已执行全员代理密码失效，请重新登录 Discord 并重新生成代理密码"
	case "expired":
		return "代理密码有效期已过，请点击下方按钮重新验证以续期，续期后原有代理密码将继续生效。"
	case "identity_not_met", "not_in_guild", "missing_role":
		return "不符合身份要求"
	case "oauth_denied":
		return "已取消 Discord 授权登录，请重试"
	case "invalid_state":
		return "登录验证状态已过期或无效，请重新点击登录"
	case "oauth_failed":
		return "连接 Discord 认证服务失败，请稍后重试"
	case "missing_pass":
		return "当前代理密码未包含 Discord 社区通行证"
	case "invalid_pass":
		return "当前代理密码中的 Discord 社区通行证无效或已损坏"
	default:
		return "Discord 社区身份验证未通过，请重新登录验证"
	}
}

func discordUserViewFromDB(u db.DiscordUser) *discordPublicUserView {
	passIssuedAt := u.PassIssuedAt
	if passIssuedAt <= 0 && u.Status == db.DiscordUserStatusActive {
		passIssuedAt = u.VerifiedAt
	}
	return &discordPublicUserView{
		ID:           u.DiscordUserID,
		Username:     u.Username,
		GlobalName:   u.GlobalName,
		GuildNick:    u.GuildNick,
		DisplayName:  discordDisplayName(u.Username, u.GlobalName, u.GuildNick, u.DiscordUserID),
		AvatarURL:    discordAvatarURL(u.DiscordUserID, u.AvatarHash),
		VerifiedAt:   u.VerifiedAt,
		PassIssuedAt: passIssuedAt,
		ExpiresAt:    u.ExpiresAt,
		TokenVersion: u.TokenVersion,
	}
}

func discordUserViewFromSession(s discordSessionPayload) *discordPublicUserView {
	return &discordPublicUserView{
		ID:           s.UserID,
		Username:     s.Username,
		GlobalName:   s.GlobalName,
		GuildNick:    s.GuildNick,
		DisplayName:  discordDisplayName(s.Username, s.GlobalName, s.GuildNick, s.UserID),
		AvatarURL:    discordAvatarURL(s.UserID, s.AvatarHash),
		VerifiedAt:   s.IssuedAt,
		ExpiresAt:    0,
		TokenVersion: s.TokenVersion,
	}
}

func (d *discordAuthService) evictUser(discordUserID string) {
	if d == nil {
		return
	}
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return
	}
	d.cacheMu.Lock()
	delete(d.cache, uid)
	d.cacheMu.Unlock()
}

func (d *discordAuthService) evictAll() {
	if d == nil {
		return
	}
	d.cacheMu.Lock()
	d.cache = make(map[string]*cachedDiscordUserState, 64)
	d.cacheMu.Unlock()
}

// loadUserState 读取用户的内存状态缓存（15 秒 TTL），未命中时回源 SQLite。
// 绝不调用任何外部 Discord API。
func (d *discordAuthService) loadUserState(ctx context.Context, discordUserID string, needProjects bool) (*cachedDiscordUserState, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return &cachedDiscordUserState{exists: false}, nil
	}
	now := d.now()

	d.cacheMu.RLock()
	if entry, ok := d.cache[uid]; ok && now.Sub(entry.fetchedAt) < discordStateCacheTTL {
		if !needProjects || entry.projectsLoad {
			cp := cloneCachedUserState(entry)
			d.cacheMu.RUnlock()
			return cp, nil
		}
	}
	d.cacheMu.RUnlock()

	if d.store == nil {
		return nil, errors.New("discord auth store unavailable")
	}
	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	user, exists, err := d.store.GetDiscordUser(qCtx, uid)
	if err != nil {
		return nil, err
	}
	entry := &cachedDiscordUserState{
		exists:    exists,
		user:      user,
		fetchedAt: now,
	}
	if needProjects && exists {
		projs, err := d.store.ListDiscordUserProjects(qCtx, uid)
		if err != nil {
			return nil, err
		}
		pset := make(map[string]struct{}, len(projs))
		for _, p := range projs {
			if p.ProjectID != "" {
				pset[p.ProjectID] = struct{}{}
			}
		}
		entry.projects = pset
		entry.projectsLoad = true
	}

	d.cacheMu.Lock()
	if d.cache == nil || len(d.cache) >= discordStateCacheCap {
		d.cache = make(map[string]*cachedDiscordUserState, 64)
	}
	// 保留并发期间已合并的新项目集合，避免刷新用户状态时丢失内存已记录项目。
	if old, ok := d.cache[uid]; ok && old.projectsLoad && !entry.projectsLoad && now.Sub(old.fetchedAt) < discordStateCacheTTL {
		entry.projects = cloneStringSet(old.projects)
		entry.projectsLoad = true
	}
	d.cache[uid] = cloneCachedUserState(entry)
	d.cacheMu.Unlock()

	return entry, nil
}

func cloneStringSet(src map[string]struct{}) map[string]struct{} {
	if src == nil {
		return nil
	}
	out := make(map[string]struct{}, len(src))
	for k := range src {
		out[k] = struct{}{}
	}
	return out
}

func cloneCachedUserState(src *cachedDiscordUserState) *cachedDiscordUserState {
	if src == nil {
		return nil
	}
	cp := *src
	cp.projects = cloneStringSet(src.projects)
	return &cp
}

// verifyPassLocal 对 vxe1. 解包出的通行证执行本地 HMAC + pass_epoch + 过期 + 缓存/DB 状态校验。
// 热路径全程不调任何外部 Discord API。
func (d *discordAuthService) verifyPassLocal(ctx context.Context, rawPass string, da config.EffectiveDiscordAuth) (verifiedDiscordPass, *discordPassCheckError) {
	trimmed := strings.TrimSpace(rawPass)
	if trimmed == "" {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "missing_pass",
			Message:    discordReasonText("missing_pass"),
			HTTPStatus: http.StatusUnauthorized,
		}
	}
	claims, err := d.parsePass(trimmed)
	if err != nil {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "invalid_pass",
			Message:    discordReasonText("invalid_pass"),
			HTTPStatus: http.StatusUnauthorized,
		}
	}
	if claims.PassEpoch != da.PassEpoch {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "revoked_all",
			Message:    discordReasonText("revoked_all"),
			HTTPStatus: http.StatusUnauthorized,
		}
	}
	nowUnix := d.now().Unix()

	state, err := d.loadUserState(ctx, claims.UserID, false)
	if err != nil {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "oauth_failed",
			Message:    "服务端身份状态暂不可用，请稍后重试",
			HTTPStatus: http.StatusServiceUnavailable,
		}
	}
	if !state.exists {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "revoked",
			Message:    discordReasonText("revoked"),
			HTTPStatus: http.StatusUnauthorized,
		}
	}
	if state.user.Status == db.DiscordUserStatusBanned {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "banned",
			Message:    discordReasonText("banned"),
			HTTPStatus: http.StatusForbidden,
		}
	}
	if state.user.Status == db.DiscordUserStatusDenied {
		rc := publicDiscordReasonCode(state.user.DenyReason)
		if rc == "" {
			rc = "identity_not_met"
		}
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: rc,
			Message:    discordReasonText(rc),
			HTTPStatus: http.StatusForbidden,
		}
	}
	if state.user.Status != db.DiscordUserStatusActive || claims.TokenVersion != state.user.TokenVersion {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "revoked",
			Message:    discordReasonText("revoked"),
			HTTPStatus: http.StatusUnauthorized,
		}
	}
	// 无缝续命：以服务端最新的 expires_at 为准，而不被旧票据静态 exp 锁死。
	if state.user.ExpiresAt > 0 && nowUnix >= state.user.ExpiresAt {
		return verifiedDiscordPass{}, &discordPassCheckError{
			ReasonCode: "expired",
			Message:    discordReasonText("expired"),
			HTTPStatus: http.StatusUnauthorized,
		}
	}
	return verifiedDiscordPass{
		UserID:       claims.UserID,
		TokenVersion: state.user.TokenVersion,
		ExpiresAt:    state.user.ExpiresAt,
	}, nil
}

// acquireConcurrent 原子占槽统计单个 Discord 用户在途并发数；limit > 0 且超限时返回 ok=false。
func (d *discordAuthService) acquireConcurrent(discordUserID string, limit int) (func(), bool) {
	if d == nil || discordUserID == "" {
		return func() {}, true
	}
	d.inflightMu.Lock()
	cur := d.inflight[discordUserID]
	if limit > 0 && cur >= limit {
		d.inflightMu.Unlock()
		return nil, false
	}
	d.inflight[discordUserID] = cur + 1
	d.inflightMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			d.inflightMu.Lock()
			if n := d.inflight[discordUserID]; n <= 1 {
				delete(d.inflight, discordUserID)
			} else {
				d.inflight[discordUserID] = n - 1
			}
			d.inflightMu.Unlock()
		})
	}, true
}

func (d *discordAuthService) activeConcurrent(discordUserID string) int {
	if d == nil || discordUserID == "" {
		return 0
	}
	d.inflightMu.Lock()
	n := d.inflight[discordUserID]
	d.inflightMu.Unlock()
	return n
}

func (d *discordAuthService) snapshotActiveConcurrent() map[string]int {
	if d == nil {
		return nil
	}
	d.inflightMu.Lock()
	defer d.inflightMu.Unlock()
	if len(d.inflight) == 0 {
		return nil
	}
	out := make(map[string]int, len(d.inflight))
	for uid, n := range d.inflight {
		if uid != "" && n > 0 {
			out[uid] = n
		}
	}
	return out
}

// registerInflightCancel 登记单条在途请求的上下文取消句柄（兜底覆盖尚在读请求体、未进入 stats.SetReqCancel 的早期窗口）。
func (d *discordAuthService) registerInflightCancel(discordUserID string, cancel context.CancelFunc) func() {
	if d == nil || discordUserID == "" || cancel == nil {
		return func() {}
	}
	d.inflightMu.Lock()
	d.inflightCancelSeq++
	id := d.inflightCancelSeq
	if d.inflightCancels == nil {
		d.inflightCancels = make(map[string]map[uint64]context.CancelFunc, 32)
	}
	bucket := d.inflightCancels[discordUserID]
	if bucket == nil {
		bucket = make(map[uint64]context.CancelFunc, 4)
		d.inflightCancels[discordUserID] = bucket
	}
	bucket[id] = cancel
	d.inflightMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			d.inflightMu.Lock()
			if b := d.inflightCancels[discordUserID]; b != nil {
				delete(b, id)
				if len(b) == 0 {
					delete(d.inflightCancels, discordUserID)
				}
			}
			d.inflightMu.Unlock()
		})
	}
}

func (d *discordAuthService) cancelInflightContexts(discordUserID string) int {
	if d == nil || discordUserID == "" {
		return 0
	}
	var cancels []context.CancelFunc
	d.inflightMu.Lock()
	if b := d.inflightCancels[discordUserID]; len(b) > 0 {
		cancels = make([]context.CancelFunc, 0, len(b))
		for _, fn := range b {
			if fn != nil {
				cancels = append(cancels, fn)
			}
		}
		delete(d.inflightCancels, discordUserID)
	}
	d.inflightMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return len(cancels)
}

func (d *discordAuthService) cancelAllInflightContexts() int {
	if d == nil {
		return 0
	}
	var cancels []context.CancelFunc
	d.inflightMu.Lock()
	for uid, b := range d.inflightCancels {
		for _, fn := range b {
			if fn != nil {
				cancels = append(cancels, fn)
			}
		}
		delete(d.inflightCancels, uid)
	}
	d.inflightMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return len(cancels)
}

func uniqueBundleProjectIDs(accounts []credentialAccount) []string {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]string, 0, len(accounts))
	seen := make(map[string]struct{}, len(accounts))
	for _, a := range accounts {
		pid := strings.TrimSpace(a.ProjectID)
		if pid == "" {
			continue
		}
		if _, dup := seen[pid]; dup {
			continue
		}
		seen[pid] = struct{}{}
		out = append(out, pid)
	}
	return out
}

// checkProjectsAllowed 检查单个 Discord 用户关联项目数是否超出 maxProjects 上限，
// 返回 allowed 以及本次请求中是否出现了尚未记录过的新项目。
func (d *discordAuthService) checkProjectsAllowed(ctx context.Context, discordUserID string, projectIDs []string, maxProjects int, reserve bool) (allowed bool, hasNew bool, err error) {
	if d == nil || discordUserID == "" || len(projectIDs) == 0 {
		return true, false, nil
	}
	state, err := d.loadUserState(ctx, discordUserID, true)
	if err != nil {
		return false, false, err
	}

	d.cacheMu.Lock()
	defer d.cacheMu.Unlock()

	entry := d.cache[discordUserID]
	if entry == nil || !entry.projectsLoad {
		entry = state
		if entry.projects == nil {
			entry.projects = make(map[string]struct{})
		}
		entry.projectsLoad = true
		d.cache[discordUserID] = entry
	}
	if entry.projects == nil {
		entry.projects = make(map[string]struct{})
	}

	newProjects := make([]string, 0, len(projectIDs))
	for _, pid := range projectIDs {
		if _, exists := entry.projects[pid]; !exists {
			newProjects = append(newProjects, pid)
		}
	}
	if maxProjects > 0 && len(entry.projects)+len(newProjects) > maxProjects {
		return false, len(newProjects) > 0, nil
	}
	if reserve {
		for _, pid := range newProjects {
			entry.projects[pid] = struct{}{}
		}
	}
	return true, len(newProjects) > 0, nil
}

// recordActivityAsync 节流异步写入用户活跃时间与关联项目计数；
// 当发现新项目（forceNow=true）或距上次写入超过 30 秒时立即异步落库，避免高并发打爆 SQLite。
func (d *discordAuthService) recordActivityAsync(discordUserID string, projectIDs []string, forceNow bool) {
	if d == nil || d.store == nil || discordUserID == "" {
		return
	}
	now := d.now()
	d.activityMu.Lock()
	if !forceNow {
		if last, ok := d.lastTouchAt[discordUserID]; ok && now.Sub(last) < discordActivityThrottle {
			d.activityMu.Unlock()
			return
		}
	}
	if len(d.lastTouchAt) >= discordStateCacheCap {
		d.lastTouchAt = make(map[string]time.Time, 64)
	}
	d.lastTouchAt[discordUserID] = now
	d.activityMu.Unlock()

	select {
	case d.activitySem <- struct{}{}:
	default:
		// 后台写入已满，跳过本次非关键活跃打点（避免堆积 goroutine）
		return
	}

	copied := append([]string(nil), projectIDs...)
	ts := now.Unix()
	d.activityWG.Add(1)
	go func() {
		defer d.activityWG.Done()
		defer func() { <-d.activitySem }()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = d.store.TouchDiscordUserActivity(ctx, discordUserID, copied, ts)
	}()
}

// flushActivity 等待所有在途的异步活跃打点落库（供测试使用）。
func (d *discordAuthService) flushActivity() {
	if d == nil {
		return
	}
	d.activityWG.Wait()
}

func (d *discordAuthService) recordEvent(ctx context.Context, ev db.DiscordAuthEvent) {
	if d == nil || d.store == nil {
		return
	}
	if ev.TS <= 0 {
		ev.TS = d.now().Unix()
	}
	wCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = d.store.RecordDiscordAuthEvent(wCtx, ev)
}

func (d *discordAuthService) allowAuthRequest(ip string) (allowed bool, retryAfter int, shouldAudit bool) {
	if d == nil || d.authRateLimiter == nil {
		return true, 0, false
	}
	return d.authRateLimiter.allow(ip, d.now())
}

func (d *discordAuthService) resetAuthRateLimiter() {
	if d != nil && d.authRateLimiter != nil {
		d.authRateLimiter.reset()
	}
}

func (d *discordAuthService) setAuthRateLimiter(window time.Duration, limit int, burstWindow time.Duration, burstLimit int) {
	if d == nil {
		return
	}
	d.authRateLimiter = newDiscordAuthRateLimiter(window, limit, burstWindow, burstLimit)
}

// discordClientIP 返回 Discord 认证与限流场景使用的真实客户端 IP：
// 仅当 r.RemoteAddr 为回环地址时信任 X-Real-IP（优先）或 X-Forwarded-For 首项，否则回退 r.RemoteAddr 的主机部分。
func discordClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, remoteIP := splitRemoteHost(r.RemoteAddr)
	if remoteIP != nil && remoteIP.IsLoopback() {
		if realIP := parseHeaderClientIP(r.Header.Get("X-Real-IP")); realIP != "" {
			return realIP
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if ip := parseHeaderClientIP(first); ip != "" {
				return ip
			}
		}
	}
	return host
}

func setDiscordCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		MaxAge:   maxAge,
	})
}

func clearDiscordCookie(w http.ResponseWriter, r *http.Request, name string) {
	setDiscordCookie(w, r, name, "", -1)
}

// resolveBrowserState 计算当前浏览器请求在 /credentials、/status 或 /auth/discord/me 下的认证状态。
// 当 consumeNotice=true 且请求确实携带 gpp_discord_notice Cookie 时才顺手清除该一次性提示 Cookie，
// 保证未携带 Cookie 的普通请求不输出任何 Set-Cookie 头。
func (d *discordAuthService) resolveBrowserState(
	w http.ResponseWriter,
	r *http.Request,
	ps config.EffectivePublicService,
	returnTo string,
	includePass bool,
	includeRequired bool,
	consumeNotice bool,
) discordAuthPageState {
	da := ps.DiscordAuth
	target := sanitizeDiscordReturnTo(returnTo)
	loginURL := "/auth/discord/login?return_to=" + target
	if target == "/credentials" {
		loginURL = "/auth/discord/login?return_to=%2Fcredentials"
	} else if target == "/status" {
		loginURL = "/auth/discord/login?return_to=%2Fstatus"
	}

	state := discordAuthPageState{
		Enabled:                       da.Enabled,
		Authenticated:                 false,
		Verified:                      false,
		Reason:                        "",
		ReasonCode:                    "",
		CustomNotice:                  da.CustomNotice,
		LoginURL:                      loginURL,
		RequireOnNicknameBinding:      da.RequireOnNicknameBinding,
		ShowHeaderWhenUnauthenticated: da.ShowHeaderWhenUnauthenticated,
		User:                          nil,
		Timezone:                      tz.Name(),
		TimezoneLabel:                 tz.OffsetLabel(tz.Now()),
	}
	if includeRequired {
		req := da.Enabled && da.RequireOnStatusPage
		state.Required = &req
	}
	if includePass {
		empty := ""
		state.Pass = &empty
	}
	if !da.Enabled {
		return state
	}

	// 读取可选的一次性错误闪存 Cookie（仅当存在时才按需清除）。
	var flash discordNoticePayload
	hasFlash := false
	if c, err := r.Cookie(discordNoticeCookie); err == nil && c.Value != "" {
		if parsed, ok := d.parseNotice(c.Value); ok {
			flash = parsed
			hasFlash = true
		}
		if consumeNotice && w != nil {
			clearDiscordCookie(w, r, discordNoticeCookie)
		}
	}

	if !da.IsConfigured() || d.store == nil {
		state.ReasonCode = "not_configured"
		state.Reason = discordReasonText("not_configured")
		return state
	}

	applyFlash := func(st discordAuthPageState) discordAuthPageState {
		if !st.Verified && hasFlash && (flash.ReasonCode != "" || flash.Reason != "") {
			st.ReasonCode = publicDiscordReasonCode(flash.ReasonCode)
			st.Reason = flash.Reason
			if st.Reason == "" || st.ReasonCode == "identity_not_met" {
				st.Reason = discordReasonText(st.ReasonCode)
			}
		}
		return st
	}

	var sess discordSessionPayload
	hasSess := false
	if c, err := r.Cookie(discordSessionCookie); err == nil && c.Value != "" {
		if parsed, ok := d.parseSession(c.Value); ok {
			sess = parsed
			hasSess = true
		}
	}

	if !hasSess {
		state.ReasonCode = "not_logged_in"
		state.Reason = discordReasonText("not_logged_in")
		return applyFlash(state)
	}

	// 浏览器已携带短期未验证会话（例如已授权但未在群 / 缺身份组 / 被拉黑）。
	if !sess.Verified {
		state.Authenticated = true
		state.Verified = false
		rc := publicDiscordReasonCode(sess.ReasonCode)
		if rc == "" {
			rc = "not_logged_in"
		}
		userView := discordUserViewFromSession(sess)
		if rc == "identity_not_met" && userView != nil {
			userView.GuildNick = ""
			userView.DisplayName = discordDisplayName(userView.Username, userView.GlobalName, "", userView.ID)
		}
		state.User = userView
		state.ReasonCode = rc
		state.Reason = sess.Reason
		if state.Reason == "" || rc == "identity_not_met" {
			state.Reason = discordReasonText(rc)
		}
		return applyFlash(state)
	}

	// 已登录会话：回查本地内存缓存/SQLite 校验实时状态（绝不调外部 Discord API）。
	state.Authenticated = true
	userState, err := d.loadUserState(r.Context(), sess.UserID, false)
	if err != nil {
		state.User = discordUserViewFromSession(sess)
		state.ReasonCode = "oauth_failed"
		state.Reason = "服务端身份状态暂不可用，请稍后重试"
		return applyFlash(state)
	}
	if !userState.exists {
		state.User = discordUserViewFromSession(sess)
		state.ReasonCode = "revoked"
		state.Reason = discordReasonText("revoked")
		return applyFlash(state)
	}

	u := userState.user
	state.User = discordUserViewFromDB(u)
	if u.Status == db.DiscordUserStatusBanned {
		state.ReasonCode = "banned"
		state.Reason = discordReasonText("banned")
		return applyFlash(state)
	}
	if u.Status == db.DiscordUserStatusDenied {
		rc := publicDiscordReasonCode(u.DenyReason)
		if rc == "" {
			rc = "identity_not_met"
		}
		if state.User != nil {
			state.User.GuildNick = ""
			state.User.DisplayName = discordDisplayName(u.Username, u.GlobalName, "", u.DiscordUserID)
		}
		state.ReasonCode = rc
		state.Reason = discordReasonText(rc)
		return applyFlash(state)
	}
	if sess.PassEpoch != da.PassEpoch {
		state.ReasonCode = "revoked_all"
		state.Reason = discordReasonText("revoked_all")
		return applyFlash(state)
	}
	if u.Status != db.DiscordUserStatusActive || sess.TokenVersion != u.TokenVersion {
		state.ReasonCode = "revoked"
		state.Reason = discordReasonText("revoked")
		return applyFlash(state)
	}
	nowUnix := d.now().Unix()
	if u.ExpiresAt > 0 && nowUnix >= u.ExpiresAt {
		state.ReasonCode = "expired"
		state.Reason = discordReasonText("expired")
		return applyFlash(state)
	}

	state.Verified = true
	state.ReasonCode = ""
	state.Reason = ""
	if includePass {
		pass, err := d.issuePass(u.DiscordUserID, u.TokenVersion, da.PassEpoch, nowUnix, u.ExpiresAt)
		if err == nil {
			state.Pass = &pass
		}
	}
	return state
}

// doDiscordHTTP 按配置出站方式（直连或代理节点池）请求 Discord API。
func (d *discordAuthService) doDiscordHTTP(
	ctx context.Context,
	outboundMode string,
	method, endpointURL string,
	headers map[string]string,
	body []byte,
) (status int, respBody []byte, via string, err error) {
	status, respBody, _, via, err = d.doDiscordHTTPWithHeaders(ctx, outboundMode, method, endpointURL, headers, body)
	return status, respBody, via, err
}

// doDiscordHTTPWithHeaders 请求 Discord API 并同时返回响应头（供 429 Retry-After 解析使用）。
func (d *discordAuthService) doDiscordHTTPWithHeaders(
	ctx context.Context,
	outboundMode string,
	method, endpointURL string,
	headers map[string]string,
	body []byte,
) (status int, respBody []byte, respHeaders http.Header, via string, err error) {
	// 测试注入自定义 HTTPClient 时优先走测试客户端（避免单元测试访问真实代理或外网）。
	if d.httpClient != nil {
		var bodyReader io.Reader
		if len(body) > 0 {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpointURL, bodyReader)
		if err != nil {
			return 0, nil, nil, "custom", err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := d.httpClient.Do(req)
		if err != nil {
			return 0, nil, nil, "custom", err
		}
		defer resp.Body.Close()
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, discordMaxRespBytes))
		return resp.StatusCode, data, resp.Header.Clone(), "custom", readErr
	}

	if config.NormalizeDiscordOutboundMode(outboundMode) == config.DiscordOutboundProxy {
		return d.doDiscordHTTPViaProxyWithHeaders(ctx, method, endpointURL, headers, body)
	}

	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpointURL, bodyReader)
	if err != nil {
		return 0, nil, nil, "direct", err
	}
	req.Header.Set("User-Agent", "GeminiPlatformProxy/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: discordHTTPTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, "direct", err
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, discordMaxRespBytes))
	return resp.StatusCode, data, resp.Header.Clone(), "direct", readErr
}

func (d *discordAuthService) doDiscordHTTPViaProxyWithHeaders(
	ctx context.Context,
	method, endpointURL string,
	headers map[string]string,
	body []byte,
) (int, []byte, http.Header, string, error) {
	if d.vc == nil || d.vc.Net() == nil {
		return 0, nil, nil, "proxy", errors.New("代理出站网络组件未就绪")
	}
	netClient := d.vc.Net()
	timeoutSec := int(discordHTTPTimeout.Seconds())
	if dl, ok := ctx.Deadline(); ok {
		if rem := int(time.Until(dl).Seconds()); rem > 0 && rem < timeoutSec {
			timeoutSec = rem
		}
	}
	if timeoutSec < 2 {
		timeoutSec = 2
	}

	hdr := transport.Header{
		"user-agent": {"GeminiPlatformProxy/1.0"},
	}
	for k, v := range headers {
		hdr.Set(k, v)
	}

	readSessionResp := func(sess *transport.Session, reqHdr transport.Header) (int, []byte, http.Header, error) {
		var bodyReader io.Reader
		if len(body) > 0 {
			bodyReader = bytes.NewReader(body)
		}
		resp, err := sess.Do(ctx, method, endpointURL, reqHdr, bodyReader)
		if err != nil {
			return 0, nil, nil, err
		}
		defer resp.Body.Close()
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, discordMaxRespBytes))
		stdHdr := make(http.Header, len(resp.Header))
		for k, vals := range resp.Header {
			if strings.HasPrefix(k, ":") {
				continue
			}
			for _, v := range vals {
				stdHdr.Add(k, v)
			}
		}
		return resp.StatusCode, data, stdHdr, readErr
	}

	var candidateURIs []string
	if d.exit != nil {
		for _, n := range d.exit.LoadNodes() {
			if n.Disabled || strings.TrimSpace(n.RawURI) == "" {
				continue
			}
			candidateURIs = append(candidateURIs, n.RawURI)
			if len(candidateURIs) >= 3 {
				break
			}
		}
	}

	if len(candidateURIs) > 0 {
		var lastErr error
		for i, uri := range candidateURIs {
			sess, err := netClient.CreateSession(timeoutSec, uri, fmt.Sprintf("discord-oauth-%d", i+1))
			if err != nil {
				lastErr = err
				continue
			}
			status, data, respHdr, doErr := readSessionResp(sess, hdr.Clone())
			sess.Close()
			if doErr == nil {
				return status, data, respHdr, "proxy", nil
			}
			lastErr = doErr
		}
		if lastErr != nil {
			return 0, nil, nil, "proxy", fmt.Errorf("代理节点请求 Discord 失败: %w", lastErr)
		}
	}

	if d.dialer != nil && d.dialer.GetNextEntrySocksAddr() != "" {
		sess, err := netClient.CreateSession(timeoutSec, "", "discord-oauth-entry")
		if err != nil {
			return 0, nil, nil, "proxy", fmt.Errorf("前置代理会话创建失败: %w", err)
		}
		defer sess.Close()
		status, data, respHdr, doErr := readSessionResp(sess, hdr)
		return status, data, respHdr, "proxy", doErr
	}

	return 0, nil, nil, "proxy", errors.New("当前没有可用的代理节点，请先启用出口/前置节点或切回直连模式")
}

func (d *discordAuthService) sleepCtx(ctx context.Context, dur time.Duration) error {
	if dur <= 0 {
		return ctx.Err()
	}
	if d != nil && d.refreshSleepFn != nil {
		return d.refreshSleepFn(ctx, dur)
	}
	timer := time.NewTimer(dur)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func parseDiscordRetryAfter(respHeaders http.Header, respBody []byte, now time.Time) time.Duration {
	var wait time.Duration
	if respHeaders != nil {
		if raw := strings.TrimSpace(respHeaders.Get("Retry-After")); raw != "" {
			if sec, err := strconv.ParseFloat(raw, 64); err == nil && sec > 0 {
				wait = time.Duration(sec * float64(time.Second))
			} else if t, err := http.ParseTime(raw); err == nil {
				if diff := t.Sub(now); diff > 0 {
					wait = diff
				}
			}
		}
	}
	if wait <= 0 && len(respBody) > 0 {
		var rl struct {
			RetryAfter float64 `json:"retry_after"`
		}
		if err := json.Unmarshal(respBody, &rl); err == nil && rl.RetryAfter > 0 {
			wait = time.Duration(rl.RetryAfter * float64(time.Second))
		}
	}
	if wait <= 0 {
		wait = time.Second
	}
	if wait > discordRefreshMaxRetryAfter {
		wait = discordRefreshMaxRetryAfter
	}
	return wait
}

// parseDiscordRateLimitResetAfter 检查 Discord 速率限制桶是否已耗尽（X-RateLimit-Remaining == "0"），
// 若响应给出正向 X-RateLimit-Reset-After，则返回受 discordRefreshMaxRetryAfter 约束的礼让休眠时长。
func parseDiscordRateLimitResetAfter(respHeaders http.Header) time.Duration {
	if respHeaders == nil {
		return 0
	}
	if strings.TrimSpace(respHeaders.Get("X-RateLimit-Remaining")) != "0" {
		return 0
	}
	raw := strings.TrimSpace(respHeaders.Get("X-RateLimit-Reset-After"))
	if raw == "" {
		return 0
	}
	sec, err := strconv.ParseFloat(raw, 64)
	if err != nil || sec <= 0 {
		return 0
	}
	wait := time.Duration(sec * float64(time.Second))
	if wait > discordRefreshMaxRetryAfter {
		wait = discordRefreshMaxRetryAfter
	}
	return wait
}

// doDiscordHTTPWithRetry429 调用 Discord API：
// 1) 若遇 HTTP 429，标记 hit429=true 并按 Retry-After 退避重试一次；
// 2) 若最终响应头 X-RateLimit-Remaining == "0" 且 X-RateLimit-Reset-After > 0，主动礼让休眠（上限受 discordRefreshMaxRetryAfter 约束），
// 避免连续刷新把出口 IP 打入 Discord 冷却。
func (d *discordAuthService) doDiscordHTTPWithRetry429(
	ctx context.Context,
	outboundMode string,
	method, endpointURL string,
	headers map[string]string,
	body []byte,
) (status int, data []byte, respHdr http.Header, via string, hit429 bool, err error) {
	status, data, respHdr, via, err = d.doDiscordHTTPWithHeaders(ctx, outboundMode, method, endpointURL, headers, body)
	if err != nil {
		return status, data, respHdr, via, false, err
	}
	if status == http.StatusTooManyRequests {
		hit429 = true
		wait := parseDiscordRetryAfter(respHdr, data, d.now())
		if sleepErr := d.sleepCtx(ctx, wait); sleepErr != nil {
			return status, data, respHdr, via, hit429, sleepErr
		}
		status, data, respHdr, via, err = d.doDiscordHTTPWithHeaders(ctx, outboundMode, method, endpointURL, headers, body)
		if err != nil {
			return status, data, respHdr, via, hit429, err
		}
	}
	if status != http.StatusTooManyRequests {
		if resetWait := parseDiscordRateLimitResetAfter(respHdr); resetWait > 0 {
			if sleepErr := d.sleepCtx(ctx, resetWait); sleepErr != nil {
				return status, data, respHdr, via, hit429, sleepErr
			}
		}
	}
	return status, data, respHdr, via, hit429, nil
}

type discordUserRefreshOutcome struct {
	DiscordUserID     string `json:"discord_user_id"`
	Username          string `json:"username,omitempty"`
	Outcome           string `json:"outcome"`
	Updated           bool   `json:"updated"`
	Demoted           bool   `json:"demoted"`
	RecoveredEligible bool   `json:"recovered_eligible"`
	StoppedInflight   int    `json:"stopped_inflight"`
	DenyReason        string `json:"deny_reason,omitempty"`
	Message           string `json:"message"`
	Hit429            bool   `json:"hit_429,omitempty"`
	UsedDiscordAPI    bool   `json:"-"`
}

// refreshDiscordUser 使用加密保存的 OAuth2 令牌向 Discord 复查单个用户的最新资料与社区/身份组资格，
// 供单用户刷新与全员刷新接口共同复用。
func (d *discordAuthService) refreshDiscordUser(
	ctx context.Context,
	da config.EffectiveDiscordAuth,
	discordUserID string,
	stopInflight func(string) int,
	recordAudit bool,
	clientIP string,
) (discordUserRefreshOutcome, error) {
	uid := strings.TrimSpace(discordUserID)
	if uid == "" {
		return discordUserRefreshOutcome{}, db.ErrDiscordUserNotFound
	}
	if d == nil || d.store == nil {
		return discordUserRefreshOutcome{}, errors.New("discord auth store unavailable")
	}

	user, found, err := d.store.GetDiscordUserForRefresh(ctx, uid)
	if err != nil {
		return discordUserRefreshOutcome{}, err
	}
	if !found {
		return discordUserRefreshOutcome{}, db.ErrDiscordUserNotFound
	}

	res := discordUserRefreshOutcome{
		DiscordUserID: uid,
		Username:      user.Username,
	}

	if strings.TrimSpace(user.OAuthAccessTokenEnc) == "" && strings.TrimSpace(user.OAuthRefreshTokenEnc) == "" {
		res.Outcome = discordRefreshOutcomeNoToken
		res.Message = "缺少可刷新凭据，需用户重新登录一次"
		return res, nil
	}

	accessPlain, accessDecErr := d.decryptOAuthToken(user.OAuthAccessTokenEnc)
	refreshPlain, refreshDecErr := d.decryptOAuthToken(user.OAuthRefreshTokenEnc)
	if accessDecErr != nil {
		accessPlain = ""
	}
	if refreshDecErr != nil {
		refreshPlain = ""
	}

	nowUnix := d.now().Unix()
	accessValid := accessPlain != "" && (user.OAuthTokenExpiresAt == 0 || nowUnix+discordOAuthAccessSkewSec < user.OAuthTokenExpiresAt)
	if !accessValid && refreshPlain == "" {
		if accessDecErr != nil || refreshDecErr != nil {
			res.Outcome = discordRefreshOutcomeFailed
			res.Message = "已保存的授权凭据解密失败（密钥可能已变更），需用户重新登录一次"
			return res, nil
		}
		res.Outcome = discordRefreshOutcomeNoToken
		res.Message = "缺少可刷新凭据，需用户重新登录一次"
		return res, nil
	}

	allowlisted := slices.Contains(da.AllowUserIDs, uid)
	if !allowlisted && da.GuildID == "" && len(da.AllowedRoleIDs) > 0 {
		res.Outcome = discordRefreshOutcomeFailed
		res.Message = "Discord 配置不完整：已配置身份组但未配置服务器 ID"
		return res, nil
	}

	reqCtx, cancel := context.WithTimeout(ctx, discordHTTPTimeout*3)
	defer cancel()

	// 同用户可能连续发起 /oauth2/token、/users/@me、/users/@me/guilds/.../member 多次请求，
	// 在同用户后续请求前插入温和缓冲（默认 250ms），避免触发单桶突发限流。
	userAPICalls := 0
	waitIntraUserDelay := func() error {
		if userAPICalls > 0 && d.refreshIntraUserDelay > 0 {
			if sleepErr := d.sleepCtx(reqCtx, d.refreshIntraUserDelay); sleepErr != nil {
				return sleepErr
			}
		}
		userAPICalls++
		return nil
	}

	refreshed := false
	refreshTokenOnce := func() (newAccess string, revoked bool, failMsg string) {
		if !da.IsConfigured() {
			return "", false, "尚未配置 Discord OAuth2 Client ID 或 Client Secret，无法刷新凭据"
		}
		res.UsedDiscordAPI = true
		if delayErr := waitIntraUserDelay(); delayErr != nil {
			return "", false, "刷新已取消: " + delayErr.Error()
		}
		form := url.Values{}
		form.Set("client_id", da.ClientID)
		form.Set("client_secret", da.ClientSecret)
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", refreshPlain)

		status, body, _, _, hit429, httpErr := d.doDiscordHTTPWithRetry429(
			reqCtx,
			da.OutboundMode,
			http.MethodPost,
			d.apiBase()+"/oauth2/token",
			map[string]string{
				"Content-Type": "application/x-www-form-urlencoded",
				"Accept":       "application/json",
			},
			[]byte(form.Encode()),
		)
		if hit429 {
			res.Hit429 = true
		}
		if httpErr != nil {
			return "", false, "连接 Discord 刷新授权令牌失败: " + httpErr.Error()
		}
		if status == http.StatusBadRequest || status == http.StatusUnauthorized {
			clearCtx, clearCancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = d.store.ClearDiscordUserOAuthTokens(clearCtx, uid)
			clearCancel()
			d.evictUser(uid)
			return "", true, ""
		}
		if status != http.StatusOK {
			return "", false, fmt.Sprintf("Discord 刷新授权令牌失败 (HTTP %d)", status)
		}
		var tokResp discordTokenResp
		if err := json.Unmarshal(body, &tokResp); err != nil || strings.TrimSpace(tokResp.AccessToken) == "" {
			return "", false, "Discord 返回的刷新令牌载荷无效"
		}
		nextAccess := strings.TrimSpace(tokResp.AccessToken)
		nextRefresh := strings.TrimSpace(tokResp.RefreshToken)
		if nextRefresh == "" {
			nextRefresh = refreshPlain
		}
		var nextExp int64
		if tokResp.ExpiresIn > 0 {
			nextExp = d.now().Unix() + tokResp.ExpiresIn
		}
		nextAccessEnc, nextRefreshEnc, encErr := d.encryptOAuthTokenPair(nextAccess, nextRefresh)
		if encErr != nil {
			return "", false, "加密保存刷新后的 OAuth2 令牌失败: " + encErr.Error()
		}
		// Discord refresh_token 为一次性轮换，拿到新令牌后必须使用独立超时上下文立刻落库，
		// 防止请求恰好取消导致新轮换的 refresh_token 丢失。
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 3*time.Second)
		saveErr := d.store.UpdateDiscordUserOAuthTokens(saveCtx, uid, nextAccessEnc, nextRefreshEnc, nextExp)
		saveCancel()
		if saveErr != nil {
			return "", false, "持久化刷新后的 OAuth2 令牌失败: " + saveErr.Error()
		}
		d.evictUser(uid)
		refreshPlain = nextRefresh
		return nextAccess, false, ""
	}

	markRevokedGrant := func() discordUserRefreshOutcome {
		res.Outcome = discordRefreshOutcomeRevokedGrant
		res.Message = "用户已撤销 Discord 授权，已清除失效凭据，需用户重新登录"
		if recordAudit {
			d.recordEvent(ctx, db.DiscordAuthEvent{
				DiscordUserID: uid,
				Username:      user.Username,
				EventType:     "admin_refresh_user",
				Success:       false,
				ReasonCode:    discordRefreshOutcomeRevokedGrant,
				Detail:        "refresh token revoked or invalid_grant, cleared stored oauth tokens",
				IP:            clientIP,
			})
		}
		return res
	}

	accessToken := accessPlain
	if !accessValid {
		refreshed = true
		nextAccess, revoked, failMsg := refreshTokenOnce()
		if revoked {
			return markRevokedGrant(), nil
		}
		if failMsg != "" {
			res.Outcome = discordRefreshOutcomeFailed
			res.Message = failMsg
			return res, nil
		}
		accessToken = nextAccess
	}

	callAuthedGET := func(endpointURL string) (status int, body []byte, revoked bool, failMsg string) {
		res.UsedDiscordAPI = true
		doReq := func(tok string) (int, []byte, error) {
			if delayErr := waitIntraUserDelay(); delayErr != nil {
				return 0, nil, delayErr
			}
			st, data, _, _, hit429, err := d.doDiscordHTTPWithRetry429(
				reqCtx,
				da.OutboundMode,
				http.MethodGet,
				endpointURL,
				map[string]string{
					"Authorization": "Bearer " + tok,
					"Accept":        "application/json",
				},
				nil,
			)
			if hit429 {
				res.Hit429 = true
			}
			return st, data, err
		}
		st, data, reqErr := doReq(accessToken)
		if reqErr != nil {
			return 0, nil, false, "请求 Discord 接口失败: " + reqErr.Error()
		}
		if st == http.StatusUnauthorized {
			if !refreshed && refreshPlain != "" {
				refreshed = true
				nextAccess, rev, fmsg := refreshTokenOnce()
				if rev {
					return 0, nil, true, ""
				}
				if fmsg != "" {
					return 0, nil, false, fmsg
				}
				accessToken = nextAccess
				st, data, reqErr = doReq(accessToken)
				if reqErr != nil {
					return 0, nil, false, "刷新令牌后重试 Discord 接口失败: " + reqErr.Error()
				}
			} else if refreshPlain == "" {
				_ = d.store.ClearDiscordUserOAuthTokens(reqCtx, uid)
				d.evictUser(uid)
				return 0, nil, true, ""
			}
		}
		return st, data, false, ""
	}

	// 1. 拉取最新基础资料 GET /users/@me
	meStatus, meBody, meRevoked, meFail := callAuthedGET(d.apiBase() + "/users/@me")
	if meRevoked {
		return markRevokedGrant(), nil
	}
	if meFail != "" {
		res.Outcome = discordRefreshOutcomeFailed
		res.Message = meFail
		return res, nil
	}
	if meStatus != http.StatusOK {
		res.Outcome = discordRefreshOutcomeFailed
		res.Message = fmt.Sprintf("获取 Discord 用户资料失败 (HTTP %d)", meStatus)
		return res, nil
	}
	var me discordMeResp
	if err := json.Unmarshal(meBody, &me); err != nil || strings.TrimSpace(me.ID) == "" {
		res.Outcome = discordRefreshOutcomeFailed
		res.Message = "解析 Discord 用户资料响应失败"
		return res, nil
	}
	me.ID = strings.TrimSpace(me.ID)
	if me.ID != uid {
		res.Outcome = discordRefreshOutcomeFailed
		res.Message = "Discord 返回的用户 ID 与当前记录不匹配"
		return res, nil
	}
	me.Username = strings.TrimSpace(me.Username)
	me.GlobalName = strings.TrimSpace(me.GlobalName)
	me.Avatar = strings.TrimSpace(me.Avatar)
	res.Username = me.Username

	// 2. 当配置了 guild_id 时，拉取最新社区成员信息 GET /users/@me/guilds/{guild_id}/member
	var hasGuildInfo bool
	var inGuild bool
	var guildNick string
	var roles []string
	if da.GuildID != "" {
		hasGuildInfo = true
		memberURL := d.apiBase() + "/users/@me/guilds/" + url.PathEscape(da.GuildID) + "/member"
		mStatus, mBody, mRevoked, mFail := callAuthedGET(memberURL)
		if mRevoked {
			return markRevokedGrant(), nil
		}
		if mFail != "" {
			res.Outcome = discordRefreshOutcomeFailed
			res.Message = mFail
			return res, nil
		}
		switch mStatus {
		case http.StatusNotFound:
			inGuild = false
			guildNick = ""
			roles = []string{}
		case http.StatusOK:
			var member discordGuildMemberResp
			if err := json.Unmarshal(mBody, &member); err != nil {
				res.Outcome = discordRefreshOutcomeFailed
				res.Message = "解析 Discord 社区成员信息失败"
				return res, nil
			}
			inGuild = true
			guildNick = strings.TrimSpace(member.Nick)
			roles = member.Roles
		default:
			res.Outcome = discordRefreshOutcomeFailed
			res.Message = fmt.Sprintf("获取 Discord 社区成员状态失败 (HTTP %d)", mStatus)
			return res, nil
		}
	}

	// 3. 综合计算资格并事务内原子落库
	eligible := true
	denyReason := ""
	if hasGuildInfo && !allowlisted {
		if !inGuild {
			eligible = false
			denyReason = "not_in_guild"
		} else if !discordMatchRoles(roles, da.AllowedRoleIDs, da.RoleMatchMode) {
			eligible = false
			denyReason = "missing_role"
		}
	}

	applyRes, err := d.store.ApplyDiscordUserRefresh(reqCtx, db.DiscordUserRefreshInput{
		DiscordUserID: uid,
		Username:      me.Username,
		GlobalName:    me.GlobalName,
		GuildNick:     guildNick,
		AvatarHash:    me.Avatar,
		Roles:         roles,
		HasGuildInfo:  hasGuildInfo,
		Allowlisted:   allowlisted,
		Eligible:      eligible,
		DenyReason:    denyReason,
		At:            d.now().Unix(),
	})
	if err != nil {
		if errors.Is(err, db.ErrDiscordUserNotFound) {
			return discordUserRefreshOutcome{}, err
		}
		res.Outcome = discordRefreshOutcomeFailed
		res.Message = "保存刷新后的用户状态失败: " + err.Error()
		return res, nil
	}

	d.evictUser(uid)

	if applyRes.Demoted {
		stopped := 0
		if stopInflight != nil {
			stopped = stopInflight(uid)
		} else {
			stopped = d.cancelInflightContexts(uid)
		}
		res.Outcome = discordRefreshOutcomeDemoted
		res.Updated = true
		res.Demoted = true
		res.StoppedInflight = stopped
		res.DenyReason = denyReason
		reasonLabel := "不满足社区身份要求"
		if denyReason == "not_in_guild" {
			reasonLabel = "已退出目标社区"
		} else if denyReason == "missing_role" {
			reasonLabel = "已失去所需身份组"
		}
		if stopped > 0 {
			res.Message = fmt.Sprintf("检测到%s，已降级为未通过并作废旧密码，同时中止 %d 个在途请求", reasonLabel, stopped)
		} else {
			res.Message = fmt.Sprintf("检测到%s，已降级为未通过并作废旧密码", reasonLabel)
		}
		d.recordEvent(ctx, db.DiscordAuthEvent{
			DiscordUserID: uid,
			Username:      applyRes.User.Username,
			EventType:     "admin_refresh_demote",
			Success:       true,
			ReasonCode:    denyReason,
			Detail:        fmt.Sprintf("admin refresh demoted user (%s), token_version -> %d, stopped_inflight=%d", denyReason, applyRes.User.TokenVersion, stopped),
			IP:            clientIP,
		})
		return res, nil
	}

	if applyRes.RecoveredEligible {
		res.Outcome = discordRefreshOutcomeRecoveredEligible
		res.Updated = true
		res.RecoveredEligible = true
		res.Message = "该用户现已满足社区与身份组要求，资料已更新；保持未通过状态，等待用户自行重新登录验证"
		if recordAudit {
			d.recordEvent(ctx, db.DiscordAuthEvent{
				DiscordUserID: uid,
				Username:      applyRes.User.Username,
				EventType:     "admin_refresh_user",
				Success:       true,
				ReasonCode:    discordRefreshOutcomeRecoveredEligible,
				Detail:        "refreshed denied user now eligible, kept denied until relogin",
				IP:            clientIP,
			})
		}
		return res, nil
	}

	res.Outcome = discordRefreshOutcomeUpdated
	res.Updated = true
	switch {
	case applyRes.User.Status == db.DiscordUserStatusBanned:
		res.Message = "已刷新最新基础资料（账号仍保持拉黑状态）"
	case allowlisted:
		res.Message = "已刷新白名单用户最新资料与角色"
	default:
		res.Message = "已刷新最新资料与社区状态"
	}
	if recordAudit {
		d.recordEvent(ctx, db.DiscordAuthEvent{
			DiscordUserID: uid,
			Username:      applyRes.User.Username,
			EventType:     "admin_refresh_user",
			Success:       true,
			ReasonCode:    discordRefreshOutcomeUpdated,
			Detail:        fmt.Sprintf("refreshed user profile (status=%s)", applyRes.User.Status),
			IP:            clientIP,
		})
	}
	return res, nil
}

func discordMatchRoles(userRoles, allowedRoles []string, mode string) bool {
	if len(allowedRoles) == 0 {
		return true
	}
	roleSet := make(map[string]struct{}, len(userRoles))
	for _, r := range userRoles {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			roleSet[trimmed] = struct{}{}
		}
	}
	if config.NormalizeDiscordRoleMatchMode(mode) == config.DiscordRoleMatchAll {
		for _, req := range allowedRoles {
			if _, ok := roleSet[req]; !ok {
				return false
			}
		}
		return true
	}
	for _, req := range allowedRoles {
		if _, ok := roleSet[req]; ok {
			return true
		}
	}
	return false
}

func discordCredentialsURL(r *http.Request, ps config.EffectivePublicService) string {
	if base := strings.TrimRight(strings.TrimSpace(ps.DefaultServerURL), "/"); base != "" {
		return base + "/credentials"
	}
	if origin := requestOriginForNotice(r); origin != "" {
		return strings.TrimRight(origin, "/") + "/credentials"
	}
	return "/credentials"
}

func discordExpressNoticeMessage(r *http.Request, ps config.EffectivePublicService, checkErr *discordPassCheckError) string {
	credURL := discordCredentialsURL(r, ps)
	if checkErr == nil {
		return "需要完成 Discord 社区身份验证，请前往 " + credURL + " 登录后重新生成代理密码。"
	}
	switch checkErr.ReasonCode {
	case "banned":
		return "当前 Discord 账号已被管理员禁用，无法继续使用本公共代理服务。"
	case "missing_pass":
		return "本站点已启用 Discord 社区身份验证，当前代理密码尚未绑定社区通行证。请前往 " + credURL + " 使用 Discord 完成验证并重新生成代理密码后重试。"
	case "revoked_all":
		return "管理员已重置全员社区通行证，请前往 " + credURL + " 重新验证 Discord 并生成新的代理密码后重试。"
	case "revoked":
		return "你的社区通行证已被作废或吊销，请前往 " + credURL + " 重新验证并生成新的代理密码后重试。"
	case "expired":
		return "你的 Discord 代理密码已过期，请前往 " + credURL + " 重新登录续期，续期后原有代理密码将继续生效，无需重新生成配置。"
	default:
		return checkErr.Message + "。请前往 " + credURL + " 重新完成验证并生成代理密码后重试。"
	}
}

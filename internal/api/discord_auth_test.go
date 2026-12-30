package api

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

type mockDiscordState struct {
	mu           sync.Mutex
	userID       string
	username     string
	globalName   string
	avatar       string
	inGuild      bool
	guildNick    string
	roles        []string
	apiCalls     atomic.Int64
	memberCalls  atomic.Int64
	lastRedirURI string
}

type discordTestEnv struct {
	t          *testing.T
	dir        string
	store      *db.UsageStore
	database   *sql.DB
	srv        *Server
	ts         *httptest.Server
	discord    *httptest.Server
	discordSt  *mockDiscordState
	upstream   *httptest.Server
	adminBase  string
	adminToken *http.Cookie
	publicPool *express.PublicPool
	holdCh     chan struct{}
	holdActive atomic.Bool
	inReqCh    chan struct{}
}

func newDiscordTestEnv(t *testing.T, mutateCfg func(*config.AppConfig)) *discordTestEnv {
	t.Helper()
	stats.Close()

	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.AdminPath = privateTestName
	cfg.AdminPassword = "discord-admin-pw"
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.PublicService.Mode = "proxy"
	cfg.PublicService.ExpressGatewayEnabled = config.BoolPtr(true)
	cfg.PublicService.StatusPageEnabled = config.BoolPtr(true)
	cfg.PublicService.PersonalStatsEnabled = config.BoolPtr(true)
	cfg.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
	cfg.PublicService.NicknameBindingEnabled = config.BoolPtr(true)
	cfg.PublicService.DiscordAuth = config.DiscordAuthSettings{
		Enabled:                  config.BoolPtr(true),
		ClientID:                 "123456789012345678",
		ClientSecret:             "super-secret-discord-value-9876",
		GuildID:                  "987654321098765432",
		AllowedRoleIDs:           []string{"111111111111111111"},
		RoleMatchMode:            config.DiscordRoleMatchAny,
		RequireOnStatusPage:      config.BoolPtr(false),
		RequireOnNicknameBinding: config.BoolPtr(true),
		PassTTLDays:              config.IntPtr(30),
		SessionTTLDays:           config.IntPtr(7),
		AllowUserIDs:             []string{},
		OutboundMode:             config.DiscordOutboundDirect,
		MaxConcurrentPerUser:     config.IntPtr(0),
		MaxProjectsPerUser:       config.IntPtr(0),
		CustomNotice:             "仅限示例社区成员使用",
		PassEpoch:                1,
	}
	cfg.Express.Enabled = true
	cfg.Express.PrivateEnabled = true
	cfg.Express.PrivatePath = "priv-express"
	cfg.Express.RetryIntervalSeconds = 1
	cfg.Express.SwitchAfter429 = 2
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}

	cfgPath := filepath.Join(dir, "config.json")
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	keysPath := filepath.Join(dir, "api_keys.txt")
	if err := os.WriteFile(keysPath, []byte("owner:sk-owner-discord-test:owner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_API_KEYS", keysPath)
	keys := NewAPIKeyManager()
	keys.LoadKeys()
	resetAdminSessions()

	database, err := db.Open(filepath.Join(dir, "discord_test.db"))
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stats.Close()
		_ = database.Close()
	})

	dState := &mockDiscordState{
		userID:     "222222222222222222",
		username:   "alice",
		globalName: "Alice Global",
		avatar:     "a_avatarhash123",
		inGuild:    true,
		guildNick:  "社区爱丽丝",
		roles:      []string{"111111111111111111"},
	}

	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dState.apiCalls.Add(1)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/gateway":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"url":"wss://gateway.discord.gg"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/oauth2/token":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			dState.mu.Lock()
			dState.lastRedirURI = r.Form.Get("redirect_uri")
			dState.mu.Unlock()
			if r.Form.Get("code") == "bad-code" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"mock-access-token","refresh_token":"mock-refresh-token","expires_in":604800,"token_type":"Bearer","scope":"identify guilds.members.read"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/users/@me":
			if r.Header.Get("Authorization") != "Bearer mock-access-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			dState.mu.Lock()
			resp := map[string]any{
				"id":          dState.userID,
				"username":    dState.username,
				"global_name": dState.globalName,
				"avatar":      dState.avatar,
			}
			dState.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/users/@me/guilds/") && strings.HasSuffix(r.URL.Path, "/member"):
			dState.memberCalls.Add(1)
			dState.mu.Lock()
			inGuild := dState.inGuild
			nick := dState.guildNick
			roles := append([]string(nil), dState.roles...)
			dState.mu.Unlock()
			if !inGuild {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"message":"Unknown Member","code":10007}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nick":  nick,
				"roles": roles,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(discordSrv.Close)

	env := &discordTestEnv{
		t:         t,
		dir:       dir,
		store:     store,
		database:  database,
		discord:   discordSrv,
		discordSt: dState,
		inReqCh:   make(chan struct{}, 8),
	}

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(r.URL.Path, "gemini-3.5-flash-lite") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
			return
		}
		if strings.Contains(string(body), "HOLD_DISCORD_REQ") && env.holdActive.Load() {
			select {
			case env.inReqCh <- struct{}{}:
			default:
			}
			select {
			case <-env.holdCh:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello-verified"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":4,"totalTokenCount":9}}`)
	}))
	t.Cleanup(upSrv.Close)
	env.upstream = upSrv

	provider := config.GetProvider()
	exitMgr, entryMgr, irCache := assembleDomainManagers(database)
	vc := vertex.NewVertexAIClient(provider, transport.NewNetworkClient(nil), exitMgr)
	pubPool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(provider) },
		Endpoint: upSrv.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return []express.Node{{URI: "proxy-a", Name: "NodeA"}} },
	}, "")
	t.Cleanup(pubPool.Close)
	env.publicPool = pubPool

	srv := NewServer(ServerDeps{
		Public: pubPool,
		VC:     vc,
		Keys:   keys,
		Cfg:    provider,
		Exit:   exitMgr,
		Entry:  entryMgr,
		IR:     irCache,
		Stats:  store,
	})
	srv.discordAuth.apiBaseURL = discordSrv.URL
	srv.discordAuth.oauthAuthURL = "https://discord.com/oauth2/authorize"
	srv.discordAuth.httpClient = discordSrv.Client()
	env.srv = srv

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	env.ts = ts
	env.adminBase = ts.URL + "/" + privateTestName

	// 预先登录管理员获取 Cookie
	loginResp, err := http.Post(env.adminBase+"/api/login", "application/json", strings.NewReader(`{"password":"discord-admin-pw"}`))
	if err != nil || loginResp.StatusCode != http.StatusOK {
		t.Fatalf("admin login failed: err=%v resp=%v", err, loginResp)
	}
	for _, c := range loginResp.Cookies() {
		if c.Name == adminCookieName {
			env.adminToken = c
		}
	}
	loginResp.Body.Close()
	if env.adminToken == nil {
		t.Fatal("missing admin cookie")
	}
	return env
}

func noRedirectClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (e *discordTestEnv) completeOAuthLogin(returnTo string) (*http.Cookie, *http.Response) {
	e.t.Helper()
	cli := noRedirectClient()
	loginURL := e.ts.URL + "/auth/discord/login"
	if returnTo != "" {
		loginURL += "?return_to=" + url.QueryEscape(returnTo)
	}
	resp, err := cli.Get(loginURL)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		e.t.Fatalf("login status=%d want 302", resp.StatusCode)
	}
	var stateCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == discordStateCookie {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		e.t.Fatal("missing state cookie on login")
	}
	if !stateCookie.HttpOnly || stateCookie.SameSite != http.SameSiteLaxMode {
		e.t.Fatalf("state cookie must be HttpOnly + SameSite=Lax, got %+v", stateCookie)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	stateNonce := loc.Query().Get("state")
	if stateNonce == "" {
		e.t.Fatal("missing state query param in redirect URL")
	}

	cbReq, _ := http.NewRequest(http.MethodGet, e.ts.URL+"/auth/discord/callback?code=good-code&state="+url.QueryEscape(stateNonce), nil)
	cbReq.AddCookie(stateCookie)
	cbResp, err := cli.Do(cbReq)
	if err != nil {
		e.t.Fatal(err)
	}
	cbResp.Body.Close()
	var sessCookie *http.Cookie
	for _, c := range cbResp.Cookies() {
		if c.Name == discordSessionCookie && c.MaxAge > 0 {
			sessCookie = c
		}
	}
	return sessCookie, cbResp
}

func extractJSONScriptTag(t *testing.T, htmlBody, scriptID string) map[string]any {
	t.Helper()
	marker := `<script id="` + scriptID + `" type="application/json">`
	idx := strings.Index(htmlBody, marker)
	if idx < 0 {
		t.Fatalf("missing script tag %s in HTML", scriptID)
	}
	rest := htmlBody[idx+len(marker):]
	end := strings.Index(rest, "</script>")
	if end < 0 {
		t.Fatalf("unterminated script tag %s", scriptID)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(rest[:end]), &out); err != nil {
		t.Fatalf("decode %s json failed: %v (raw=%s)", scriptID, err, rest[:end])
	}
	return out
}

func (e *discordTestEnv) adminReq(method, suffix string, body any) *http.Response {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.adminBase+"/api"+suffix, rdr)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(e.adminToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp
}

func TestDiscordAuth_SharedSecretPassAndBundleCacheRetention(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfgPath := filepath.Join(dir, "config.json")
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	// 两个独立槽位共享同一个 config/state/.discord_auth_secret
	slotBlue := newDiscordAuthService(ServerDeps{Cfg: config.GetProvider()})
	slotGreen := newDiscordAuthService(ServerDeps{Cfg: config.GetProvider()})

	now := time.Now().Unix()
	pass, err := slotBlue.issuePass("222222222222222222", 3, 2, now, now+3600)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(pass, "dp1.") {
		t.Fatalf("unexpected pass prefix: %q", pass)
	}
	claims, err := slotGreen.parsePass(pass)
	if err != nil {
		t.Fatalf("green slot failed to verify pass issued by blue slot: %v", err)
	}
	if claims.UserID != "222222222222222222" || claims.TokenVersion != 3 || claims.PassEpoch != 2 {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// 篡改签名与载荷必须失败
	parts := strings.Split(pass, ".")
	if _, err := slotGreen.parsePass(parts[0] + "." + parts[1] + ".AAAA" + parts[2][4:]); err == nil {
		t.Fatal("tampered signature accepted")
	}
	if _, err := slotGreen.parsePass("dp2." + parts[1] + "." + parts[2]); err == nil {
		t.Fatal("wrong prefix accepted")
	}

	// 校验凭据包缓存必须保留 DiscordPass（不丢 dp）
	privStr, pubStr, err := config.GeneratePublicServiceKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := sealCredentialBundleWithDiscordPass(pubStr, []credentialAccount{{ProjectID: "proj-dp", Key: "k-dp"}}, pass)
	if err != nil {
		t.Fatal(err)
	}
	first, err := openCredentialBundle(privStr, tok)
	if err != nil || first.DiscordPass != pass {
		t.Fatalf("first open lost dp: %+v err=%v", first, err)
	}
	second, err := openCredentialBundle(privStr, tok)
	if err != nil || second.DiscordPass != pass {
		t.Fatalf("cached open lost dp: %+v err=%v", second, err)
	}
}

func TestDiscordAuth_OAuth2FlowRulesSecurityAndOpenRedirect(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	cli := noRedirectClient()

	// 1. 校验 return_to 开放重定向拦截与 scope/redirect_uri 推导
	resp, err := cli.Get(env.ts.URL + "/auth/discord/login?return_to=https://evil.example/steal")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302, got %d", resp.StatusCode)
	}
	authLoc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if authLoc.Query().Get("scope") != "identify guilds.members.read" {
		t.Fatalf("unexpected scope: %q", authLoc.Query().Get("scope"))
	}
	wantRedir := env.ts.URL + "/auth/discord/callback"
	if authLoc.Query().Get("redirect_uri") != wantRedir {
		t.Fatalf("redirect_uri=%q want %q", authLoc.Query().Get("redirect_uri"), wantRedir)
	}
	var stateCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == discordStateCookie {
			stateCookie = c
		}
	}
	cbReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/callback?code=ok&state="+url.QueryEscape(authLoc.Query().Get("state")), nil)
	cbReq.AddCookie(stateCookie)
	cbResp, err := cli.Do(cbReq)
	if err != nil {
		t.Fatal(err)
	}
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusFound || cbResp.Header.Get("Location") != "/credentials" {
		t.Fatalf("evil return_to was not sanitized to /credentials: status=%d loc=%q", cbResp.StatusCode, cbResp.Header.Get("Location"))
	}

	// 2. state 不匹配防 CSRF
	badStateResp, err := cli.Get(env.ts.URL + "/auth/discord/callback?code=ok&state=forged-state")
	if err != nil {
		t.Fatal(err)
	}
	badStateResp.Body.Close()
	if badStateResp.StatusCode != http.StatusFound || badStateResp.Header.Get("Location") != "/credentials" {
		t.Fatalf("forged state should redirect safely to /credentials: %d %q", badStateResp.StatusCode, badStateResp.Header.Get("Location"))
	}
	var noticeCookie *http.Cookie
	for _, c := range badStateResp.Cookies() {
		if c.Name == discordNoticeCookie {
			noticeCookie = c
		}
	}
	if noticeCookie == nil {
		t.Fatal("expected notice cookie on invalid_state")
	}

	// 3. 不在服务器 -> not_in_guild（短期未验证会话，authenticated=true, verified=false）
	env.discordSt.mu.Lock()
	env.discordSt.inGuild = false
	env.discordSt.mu.Unlock()
	unverifiedSess, cbResp2 := env.completeOAuthLogin("/status")
	if cbResp2.StatusCode != http.StatusFound || cbResp2.Header.Get("Location") != "/status" {
		t.Fatalf("expected redirect to /status, got %d %q", cbResp2.StatusCode, cbResp2.Header.Get("Location"))
	}
	if unverifiedSess == nil {
		t.Fatal("expected short unverified session cookie for not_in_guild")
	}
	meReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/me", nil)
	meReq.AddCookie(unverifiedSess)
	meResp, err := http.DefaultClient.Do(meReq)
	if err != nil {
		t.Fatal(err)
	}
	var meBody map[string]any
	_ = json.NewDecoder(meResp.Body).Decode(&meBody)
	meResp.Body.Close()
	if meBody["authenticated"] != true || meBody["verified"] != false || meBody["reason_code"] != "identity_not_met" || meBody["reason"] != "不符合身份要求" {
		t.Fatalf("unexpected /auth/discord/me for not_in_guild (must mask to identity_not_met): %+v", meBody)
	}
	if uRow, found, _ := env.store.GetDiscordUser(context.Background(), "222222222222222222"); !found || uRow.DenyReason != "not_in_guild" {
		t.Fatalf("DB should still preserve detailed deny_reason=not_in_guild for admin, got %+v", uRow)
	}

	// 4. 在群但缺身份组（all 模式） -> 对外脱敏 identity_not_met 且不泄露群昵称，库内保留 missing_role
	env.discordSt.mu.Lock()
	env.discordSt.inGuild = true
	env.discordSt.roles = []string{"111111111111111111"}
	env.discordSt.mu.Unlock()
	ps := config.Load().PublicService
	ps.DiscordAuth.AllowedRoleIDs = []string{"111111111111111111", "333333333333333333"}
	ps.DiscordAuth.RoleMatchMode = config.DiscordRoleMatchAll
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		t.Fatal(err)
	}
	missingRoleSess, _ := env.completeOAuthLogin("/credentials")
	meReq2, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/me", nil)
	meReq2.AddCookie(missingRoleSess)
	meResp2, _ := http.DefaultClient.Do(meReq2)
	var meBody2 map[string]any
	_ = json.NewDecoder(meResp2.Body).Decode(&meBody2)
	meResp2.Body.Close()
	if meBody2["reason_code"] != "identity_not_met" || meBody2["reason"] != "不符合身份要求" || meBody2["verified"] != false {
		t.Fatalf("expected masked identity_not_met in all mode, got %+v", meBody2)
	}
	if uView2, ok := meBody2["user"].(map[string]any); ok {
		if gn, _ := uView2["guild_nick"].(string); gn != "" {
			t.Fatalf("denied user response must not leak guild_nick, got %q", gn)
		}
	}
	if uRow2, found, _ := env.store.GetDiscordUser(context.Background(), "222222222222222222"); !found || uRow2.DenyReason != "missing_role" {
		t.Fatalf("DB should still preserve detailed deny_reason=missing_role for admin, got %+v", uRow2)
	}

	// 5. 白名单跳过服务器和身份组校验（此前多轮流程共用 127.0.0.1，此处重置限流器专注测业务规则）
	env.srv.discordAuth.resetAuthRateLimiter()
	env.discordSt.mu.Lock()
	env.discordSt.inGuild = false
	env.discordSt.mu.Unlock()
	beforeMemberCalls := env.discordSt.memberCalls.Load()
	ps = config.Load().PublicService
	ps.DiscordAuth.AllowUserIDs = []string{"222222222222222222"}
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		t.Fatal(err)
	}
	allowSess, _ := env.completeOAuthLogin("/credentials")
	if env.discordSt.memberCalls.Load() != beforeMemberCalls {
		t.Fatal("allowlisted user should skip guild member API call")
	}
	if allowSess == nil || !allowSess.HttpOnly || allowSess.SameSite != http.SameSiteLaxMode {
		t.Fatalf("verified session cookie invalid: %+v", allowSess)
	}

	// 6. 已拉黑用户无法通过重新登录绕过拉黑
	if err := env.store.SetDiscordUserBanned(context.Background(), "222222222222222222", true, nil); err != nil {
		t.Fatal(err)
	}
	env.srv.discordAuth.evictUser("222222222222222222")
	bannedSess, _ := env.completeOAuthLogin("/credentials")
	meReq3, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/me", nil)
	meReq3.AddCookie(bannedSess)
	meResp3, _ := http.DefaultClient.Do(meReq3)
	var meBody3 map[string]any
	_ = json.NewDecoder(meResp3.Body).Decode(&meBody3)
	meResp3.Body.Close()
	if meBody3["verified"] != false || meBody3["reason_code"] != "banned" {
		t.Fatalf("banned user should be rejected on re-login: %+v", meBody3)
	}
	u, found, err := env.store.GetDiscordUser(context.Background(), "222222222222222222")
	if err != nil || !found || u.Status != db.DiscordUserStatusBanned {
		t.Fatalf("banned user status was overwritten: %+v err=%v", u, err)
	}
}

func TestDiscordAuth_CredentialsGateStatusGateRotateAndLogout(t *testing.T) {
	env := newDiscordTestEnv(t, func(c *config.AppConfig) {
		c.PublicService.DiscordAuth.RequireOnStatusPage = config.BoolPtr(true)
	})

	// 1. 开启状态页保护时，未登录访问 /credentials 应直接 302 重定向到 /status?return_to=%2Fcredentials（且零 Set-Cookie）
	noRedirectCli := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	credRedirResp, err := noRedirectCli.Get(env.ts.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	credRedirResp.Body.Close()
	if credRedirResp.StatusCode != http.StatusFound ||
		credRedirResp.Header.Get("Location") != "/status?return_to=%2Fcredentials" ||
		credRedirResp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("unauthenticated /credentials under status gate expected 302 -> /status?return_to=%%2Fcredentials with no Set-Cookie, got status=%d loc=%q cookie=%q",
			credRedirResp.StatusCode, credRedirResp.Header.Get("Location"), credRedirResp.Header.Get("Set-Cookie"))
	}

	// 当状态页不要求验证时，未登录访问 /credentials 保留门禁页渲染：public_key 与 pass 必须为空，且零 Set-Cookie
	psTmp := config.Load().PublicService
	psTmp.DiscordAuth.RequireOnStatusPage = config.BoolPtr(false)
	if err := config.WriteSettings(map[string]any{"public_service": psTmp}); err != nil {
		t.Fatal(err)
	}
	credResp, err := http.Get(env.ts.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	credRaw, _ := io.ReadAll(credResp.Body)
	credResp.Body.Close()
	if credResp.StatusCode != http.StatusOK || credResp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("unauthenticated /credentials status=%d set-cookie=%q", credResp.StatusCode, credResp.Header.Get("Set-Cookie"))
	}
	appearance := extractJSONScriptTag(t, string(credRaw), "publicAppearance")
	if appearance["public_key"] != "" {
		t.Fatalf("unverified /credentials leaked public_key: %v", appearance["public_key"])
	}
	daObj := appearance["discord_auth"].(map[string]any)
	if daObj["enabled"] != true || daObj["verified"] != false || daObj["pass"] != "" {
		t.Fatalf("unexpected unverified discord_auth: %+v", daObj)
	}
	psTmp.DiscordAuth.RequireOnStatusPage = config.BoolPtr(true)
	if err := config.WriteSettings(map[string]any{"public_service": psTmp}); err != nil {
		t.Fatal(err)
	}

	// 2. 开启状态页保护时：/status HTML 放行，静态资源放行，/status/data 和 /status/personal 返回 401 discord_auth_required
	stResp, err := http.Get(env.ts.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	stHTML, _ := io.ReadAll(stResp.Body)
	stResp.Body.Close()
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /status should return 200 HTML for gate rendering, got %d", stResp.StatusCode)
	}
	gate := extractJSONScriptTag(t, string(stHTML), "publicStatusGate")
	if gate["required"] != true || gate["verified"] != false {
		t.Fatalf("unexpected publicStatusGate: %+v", gate)
	}
	if _, hasPass := gate["pass"]; hasPass {
		t.Fatalf("publicStatusGate must never contain pass: %+v", gate)
	}

	jsResp, err := http.Get(env.ts.URL + "/status.js")
	if err != nil {
		t.Fatal(err)
	}
	jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK {
		t.Fatalf("/status.js must remain accessible under status gate, got %d", jsResp.StatusCode)
	}

	dataResp, err := http.Get(env.ts.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	dataRaw, _ := io.ReadAll(dataResp.Body)
	dataResp.Body.Close()
	if dataResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(dataRaw), `"discord_auth_required"`) {
		t.Fatalf("unauthenticated /status/data got %d: %s", dataResp.StatusCode, dataRaw)
	}

	persResp, err := http.Post(env.ts.URL+"/status/personal", "application/json", strings.NewReader(`{"queries":["p1"],"range":"today"}`))
	if err != nil {
		t.Fatal(err)
	}
	persRaw, _ := io.ReadAll(persResp.Body)
	persResp.Body.Close()
	if persResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(persRaw), `"discord_auth_required"`) {
		t.Fatalf("unauthenticated /status/personal got %d: %s", persResp.StatusCode, persRaw)
	}

	// 3. 登录成功后：/credentials 下发 public_key 与 dp1. pass，/status/data 和 /status/personal 恢复 200
	sessCookie, _ := env.completeOAuthLogin("/credentials")
	credReq2, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
	credReq2.AddCookie(sessCookie)
	credResp2, err := http.DefaultClient.Do(credReq2)
	if err != nil {
		t.Fatal(err)
	}
	credRaw2, _ := io.ReadAll(credResp2.Body)
	credResp2.Body.Close()
	app2 := extractJSONScriptTag(t, string(credRaw2), "publicAppearance")
	pubKey, _ := app2["public_key"].(string)
	daObj2 := app2["discord_auth"].(map[string]any)
	pass1, _ := daObj2["pass"].(string)
	if pubKey == "" || !strings.HasPrefix(pass1, "dp1.") || daObj2["verified"] != true {
		t.Fatalf("verified /credentials missing public_key or pass: pubKey=%q da=%+v", pubKey, daObj2)
	}
	if strings.Contains(string(credRaw2), "super-secret-discord-value") {
		t.Fatal("/credentials HTML leaked client_secret")
	}

	stDataReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/status/data", nil)
	stDataReq.AddCookie(sessCookie)
	stDataResp, err := http.DefaultClient.Do(stDataReq)
	if err != nil {
		t.Fatal(err)
	}
	stDataResp.Body.Close()
	if stDataResp.StatusCode != http.StatusOK {
		t.Fatalf("verified /status/data got %d, want 200", stDataResp.StatusCode)
	}

	persReq2, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/status/personal", strings.NewReader(`{"queries":["p1"],"range":"today"}`))
	persReq2.Header.Set("Content-Type", "application/json")
	persReq2.AddCookie(sessCookie)
	persResp2, err := http.DefaultClient.Do(persReq2)
	if err != nil {
		t.Fatal(err)
	}
	persResp2.Body.Close()
	if persResp2.StatusCode != http.StatusOK {
		t.Fatalf("verified /status/personal got %d, want 200", persResp2.StatusCode)
	}

	// 4. 自助轮换通行证：跨站拒绝 403，同源成功返回新 pass，旧 vxe1. 立即作废
	badRotReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/auth/discord/rotate-pass", strings.NewReader(`{}`))
	badRotReq.Header.Set("Origin", "https://evil.example")
	badRotReq.AddCookie(sessCookie)
	badRotResp, err := http.DefaultClient.Do(badRotReq)
	if err != nil {
		t.Fatal(err)
	}
	badRotResp.Body.Close()
	if badRotResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin rotate-pass should return 403, got %d", badRotResp.StatusCode)
	}

	oldBundle, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-rot", Key: "k-rot"}}, pass1)
	rotReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/auth/discord/rotate-pass", strings.NewReader(`{}`))
	rotReq.AddCookie(sessCookie)
	rotResp, err := http.DefaultClient.Do(rotReq)
	if err != nil {
		t.Fatal(err)
	}
	var rotBody struct {
		OK           bool   `json:"ok"`
		Pass         string `json:"pass"`
		TokenVersion int    `json:"token_version"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&rotBody)
	rotResp.Body.Close()
	if rotResp.StatusCode != http.StatusOK || !rotBody.OK || rotBody.TokenVersion != 2 || rotBody.Pass == "" || rotBody.Pass == pass1 {
		t.Fatalf("rotate-pass failed: status=%d body=%+v", rotResp.StatusCode, rotBody)
	}

	// 旧 vxe1. 调 /models 必须立即 401，新 vxe1. 立即 200
	staleReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	staleReq.Header.Set("Authorization", "Bearer "+oldBundle)
	staleResp, _ := http.DefaultClient.Do(staleReq)
	staleResp.Body.Close()
	if staleResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("rotated-out pass must be rejected immediately, got %d", staleResp.StatusCode)
	}

	newBundle, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-rot", Key: "k-rot"}}, rotBody.Pass)
	freshReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	freshReq.Header.Set("Authorization", "Bearer "+newBundle)
	freshResp, _ := http.DefaultClient.Do(freshReq)
	freshResp.Body.Close()
	if freshResp.StatusCode != http.StatusOK {
		t.Fatalf("new rotated pass should succeed, got %d", freshResp.StatusCode)
	}

	// 5. 退出登录清 Cookie
	logoutReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/auth/discord/logout", nil)
	logoutReq.AddCookie(sessCookie)
	logoutResp, err := http.DefaultClient.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("logout status=%d", logoutResp.StatusCode)
	}
	cleared := false
	for _, c := range logoutResp.Cookies() {
		if c.Name == discordSessionCookie && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("logout did not clear session cookie")
	}
}

func TestDiscordAuth_ExpressHotPathLimitsFriendlyNoticesUsageAndCompat(t *testing.T) {
	env := newDiscordTestEnv(t, func(c *config.AppConfig) {
		c.PublicService.DiscordAuth.MaxConcurrentPerUser = config.IntPtr(1)
		c.PublicService.DiscordAuth.MaxProjectsPerUser = config.IntPtr(2)
	})
	sessCookie, _ := env.completeOAuthLogin("/credentials")

	// 从 /credentials 获取公钥与有效 dp1.
	credReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
	credReq.AddCookie(sessCookie)
	credResp, _ := http.DefaultClient.Do(credReq)
	credRaw, _ := io.ReadAll(credResp.Body)
	credResp.Body.Close()
	appObj := extractJSONScriptTag(t, string(credRaw), "publicAppearance")
	pubKey := appObj["public_key"].(string)
	pass := appObj["discord_auth"].(map[string]any)["pass"].(string)

	// 确认 /express 热路径全程不调任何外部 Discord API！
	callsBeforeExpress := env.discordSt.apiCalls.Load()

	// 1. 老用户旧 vxe1.（无 dp）：
	// - 非生成接口始终返回 401；
	// - standard 模式及 /express/no 始终返回标准 HTTP 401 三段式（带 /credentials 引导链接）；
	// - auth_chat_reply 模式下 /express/yes 的 POST 生成接口（Gemini/OpenAI 非流式与流式）返回 200 纯聊天回复引导。
	legacyBundle, _ := sealCredentialBundle(pubKey, []credentialAccount{{ProjectID: "legacy-proj", Key: "k-legacy"}})
	mReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	mReq.Header.Set("Authorization", "Bearer "+legacyBundle)
	mResp, _ := http.DefaultClient.Do(mReq)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("legacy vxe1 on /models expected 401, got %d", mResp.StatusCode)
	}

	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"gemini-nonstream", "/express/no/v1beta/models/gemini-4-argon:generateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
		{"gemini-stream", "/express/no/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
		{"openai-nonstream", "/express/no/v1/chat/completions", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`},
		{"openai-stream", "/express/no/v1/chat/completions", `{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"}]}`},
	} {
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+legacyBundle)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(raw), "/credentials") || !strings.Contains(string(raw), "Discord") {
			t.Fatalf("%s on /express/no expected 401 notice with /credentials link, got %d: %s", tc.name, resp.StatusCode, raw)
		}
	}

	// 开启 auth_chat_reply 模式：/express/yes 下 4 种生成形态返 200 聊天回复，/express/no 仍保持 401。
	if err := config.WriteSettings(map[string]any{"error_response_mode": config.ErrorResponseModeAuthChatReply}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"gemini-nonstream", "/express/yes/v1beta/models/gemini-4-argon:generateContent", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
		{"gemini-stream", "/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`},
		{"openai-nonstream", "/express/yes/v1/chat/completions", `{"model":"gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`},
		{"openai-stream", "/express/yes/v1/chat/completions", `{"model":"gemini-4-argon","stream":true,"messages":[{"role":"user","content":"hi"}]}`},
	} {
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+legacyBundle)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "/credentials") || !strings.Contains(string(raw), "Discord") || strings.Contains(string(raw), `"error"`) {
			t.Fatalf("%s under auth_chat_reply expected 200 clean chat reply with /credentials link, got %d: %s", tc.name, resp.StatusCode, raw)
		}
	}
	if err := config.WriteSettings(map[string]any{"error_response_mode": config.ErrorResponseModeStandard}); err != nil {
		t.Fatal(err)
	}

	// 私用入口 /{private_path}/yes/... 不受公开 Discord 验证限制
	privReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/priv-express/yes/v1beta/models", nil)
	privReq.Header.Set("Authorization", "Bearer "+legacyBundle)
	privResp, _ := http.DefaultClient.Do(privReq)
	privResp.Body.Close()
	if privResp.StatusCode != http.StatusOK {
		t.Fatalf("private express path should bypass public Discord auth, got %d", privResp.StatusCode)
	}

	// 2. 携带有效 dp 的 vxe1. 正常生成并记录 usage_log.discord_user_id 与关联项目
	bundle12, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{
		{ProjectID: "proj-1", Key: "k1"},
		{ProjectID: "proj-2", Key: "k2"},
	}, pass)
	okReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	okReq.Header.Set("Authorization", "Bearer "+bundle12)
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil {
		t.Fatal(err)
	}
	okRaw, _ := io.ReadAll(okResp.Body)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK || !strings.Contains(string(okRaw), "hello-verified") {
		t.Fatalf("verified express generate failed: %d %s", okResp.StatusCode, okRaw)
	}
	env.srv.discordAuth.flushActivity()
	if err := stats.FlushNow(); err != nil {
		t.Fatal(err)
	}
	hist, err := env.store.History(1, 10)
	if err != nil || len(hist.Items) == 0 || hist.Items[0].DiscordUserID != "222222222222222222" {
		t.Fatalf("usage_log missing discord_user_id: %+v err=%v", hist.Items, err)
	}

	// 3. 项目数上限风控（已关联 2 个项目，带入第 3 个项目必须 403；重置项目后恢复 200）
	bundle3, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-3", Key: "k3"}}, pass)
	overProjReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	overProjReq.Header.Set("Authorization", "Bearer "+bundle3)
	overProjResp, _ := http.DefaultClient.Do(overProjReq)
	overProjResp.Body.Close()
	if overProjResp.StatusCode != http.StatusForbidden {
		t.Fatalf("exceeding max_projects_per_user expected 403, got %d", overProjResp.StatusCode)
	}

	resetResp := env.adminReq(http.MethodPost, "/discord-auth/users/reset-projects", map[string]any{"discord_user_id": "222222222222222222"})
	resetResp.Body.Close()
	if resetResp.StatusCode != http.StatusOK {
		t.Fatalf("reset-projects status=%d", resetResp.StatusCode)
	}

	afterResetReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
	afterResetReq.Header.Set("Authorization", "Bearer "+bundle3)
	afterResetResp, _ := http.DefaultClient.Do(afterResetReq)
	afterResetResp.Body.Close()
	if afterResetResp.StatusCode != http.StatusOK {
		t.Fatalf("after reset-projects expected 200, got %d", afterResetResp.StatusCode)
	}
	env.srv.discordAuth.flushActivity()

	// 4. 单用户并发上限风控（max_concurrent_per_user = 1）与后台实时 active_concurrent 展示
	env.holdCh = make(chan struct{})
	env.holdActive.Store(true)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"HOLD_DISCORD_REQ"}]}]}`))
		req.Header.Set("Authorization", "Bearer "+bundle3)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
	}()
	select {
	case <-env.inReqCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for held request")
	}

	// 第 2 路并发请求应立即收到 429
	concReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"second"}]}]}`))
	concReq.Header.Set("Authorization", "Bearer "+bundle3)
	concResp, _ := http.DefaultClient.Do(concReq)
	concResp.Body.Close()
	if concResp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("exceeding max_concurrent_per_user expected 429, got %d", concResp.StatusCode)
	}

	// 检查后台用户列表实时返回 active_concurrent == 1
	uListResp := env.adminReq(http.MethodGet, "/discord-auth/users?q=proj-3", nil)
	var uListBody struct {
		OK    bool                   `json:"ok"`
		Users []adminDiscordUserView `json:"users"`
	}
	_ = json.NewDecoder(uListResp.Body).Decode(&uListBody)
	uListResp.Body.Close()
	if !uListBody.OK || len(uListBody.Users) != 1 || uListBody.Users[0].ActiveConcurrent != 1 {
		t.Fatalf("admin users expected active_concurrent=1, got %+v", uListBody)
	}

	// 放行第 1 路并等待释放，确认并发槽归零
	env.holdActive.Store(false)
	close(env.holdCh)
	wg.Wait()
	if got := env.srv.discordAuth.activeConcurrent("222222222222222222"); got != 0 {
		t.Fatalf("activeConcurrent not released after request end: %d", got)
	}

	// 确认整个 /express 热路径阶段零次调用 Discord API！
	if env.discordSt.apiCalls.Load() != callsBeforeExpress {
		t.Fatalf("/express hot path must NEVER call Discord API! before=%d after=%d", callsBeforeExpress, env.discordSt.apiCalls.Load())
	}

	// 5. 双向兼容回退：关闭 Discord 验证后，携带 dp 的新包与不含 dp 的旧包均 200 通过
	ps := config.Load().PublicService
	ps.DiscordAuth.Enabled = config.BoolPtr(false)
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{legacyBundle, bundle3} {
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, _ := http.DefaultClient.Do(req)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("disabled Discord auth should accept both legacy and dp bundles, got %d", resp.StatusCode)
		}
	}
}

func TestDiscordAuth_NicknameBindingPlanA(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	pubKey := config.GetProvider().PublicService().PublicKey
	plainBundle, _ := sealCredentialBundle(pubKey, []credentialAccount{{ProjectID: "nick-proj-1", Key: "k-nick"}})

	// 1. 未登录且无 dp 时绑定昵称 -> 401 拦截
	body1, _ := json.Marshal(map[string]string{"bundle": plainBundle, "nickname": "测试选手"})
	resp1, err := http.Post(env.ts.URL+"/credentials", "application/json", bytes.NewReader(body1))
	if err != nil {
		t.Fatal(err)
	}
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated nickname binding expected 401, got %d", resp1.StatusCode)
	}

	// 2. 登录后携带会话 Cookie 绑定昵称 -> 200 成功并写入 discord_user_id
	sessCookie, _ := env.completeOAuthLogin("/credentials")
	req2, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/credentials", bytes.NewReader(body1))
	req2.Header.Set("Content-Type", "application/json")
	req2.AddCookie(sessCookie)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	raw2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || !strings.Contains(string(raw2), `{"ok":true}`) {
		t.Fatalf("authenticated nickname binding failed: %d %s", resp2.StatusCode, raw2)
	}
	var savedNick, savedUID string
	if err := env.database.QueryRow(`SELECT nickname, discord_user_id FROM project_nicknames WHERE project_id = 'nick-proj-1'`).Scan(&savedNick, &savedUID); err != nil {
		t.Fatal(err)
	}
	if savedNick != "测试选手" || savedUID != "222222222222222222" {
		t.Fatalf("nickname row mismatch: nick=%q uid=%q", savedNick, savedUID)
	}
}

func TestDiscordAuth_AdminSettingsAndManagementAPIs(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	sessCookie, _ := env.completeOAuthLogin("/credentials")

	// 取一个初始通行证和凭据包
	credReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
	credReq.AddCookie(sessCookie)
	credResp, _ := http.DefaultClient.Do(credReq)
	credRaw, _ := io.ReadAll(credResp.Body)
	credResp.Body.Close()
	appObj := extractJSONScriptTag(t, string(credRaw), "publicAppearance")
	pubKey := appObj["public_key"].(string)
	pass := appObj["discord_auth"].(map[string]any)["pass"].(string)
	bundle, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "adm-proj", Key: "k-adm"}}, pass)

	// 1. GET /api/settings 不泄露 client_secret 明文，包含 mask 与 effective_redirect_url
	getResp := env.adminReq(http.MethodGet, "/settings", nil)
	getRaw, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || strings.Contains(string(getRaw), "super-secret-discord-value-9876") {
		t.Fatalf("GET /settings leaked client_secret or failed: %d %s", getResp.StatusCode, getRaw)
	}
	var settingsWrap struct {
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(getRaw, &settingsWrap); err != nil {
		t.Fatal(err)
	}
	psMap := settingsWrap.Settings["public_service"].(map[string]any)
	daMap := psMap["discord_auth"].(map[string]any)
	if daMap["client_secret_configured"] != true || daMap["client_secret_mask"] == "" || daMap["effective_redirect_url"] == "" {
		t.Fatalf("GET /settings discord_auth view incomplete: %+v", daMap)
	}

	// 2. PUT /api/settings：留空 client_secret 保留原值；clear_client_secret 清空；非法 Snowflake 返回 400
	badPut := env.adminReq(http.MethodPut, "/settings", map[string]any{
		"settings": map[string]any{
			"public_service": map[string]any{
				"discord_auth": map[string]any{
					"guild_id": "not-a-snowflake",
				},
			},
		},
	})
	badPut.Body.Close()
	if badPut.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid guild_id expected 400, got %d", badPut.StatusCode)
	}

	keepSecretPut := env.adminReq(http.MethodPut, "/settings", map[string]any{
		"settings": map[string]any{
			"public_service": map[string]any{
				"discord_auth": map[string]any{
					"client_secret": "",
					"custom_notice": "更新后的公告",
				},
			},
		},
	})
	keepSecretPut.Body.Close()
	if keepSecretPut.StatusCode != http.StatusOK {
		t.Fatalf("keepSecretPut status=%d", keepSecretPut.StatusCode)
	}
	if got := config.Load().PublicService.DiscordAuth.ClientSecret; got != "super-secret-discord-value-9876" {
		t.Fatalf("empty client_secret should keep existing value, got %q", got)
	}

	// 3. POST /api/admin/discord-auth/check 探测配置与 mock gateway 连通性
	checkResp := env.adminReq(http.MethodPost, "/discord-auth/check", map[string]any{})
	var checkBody struct {
		OK                   bool                    `json:"ok"`
		EffectiveRedirectURL string                  `json:"effective_redirect_url"`
		Checks               []adminDiscordCheckItem `json:"checks"`
	}
	_ = json.NewDecoder(checkResp.Body).Decode(&checkBody)
	checkResp.Body.Close()
	if checkResp.StatusCode != http.StatusOK || !checkBody.OK || len(checkBody.Checks) != 4 {
		t.Fatalf("discord-auth/check unexpected result: status=%d body=%+v", checkResp.StatusCode, checkBody)
	}

	// 4. 备注、吊销、拉黑、解封、全员失效、事件日志全流程
	noteResp := env.adminReq(http.MethodPost, "/discord-auth/users/note", map[string]any{
		"discord_user_id": "222222222222222222",
		"note":            "VIP 成员",
	})
	noteResp.Body.Close()
	if noteResp.StatusCode != http.StatusOK {
		t.Fatalf("users/note status=%d", noteResp.StatusCode)
	}

	// 吊销后旧包瞬间失效
	revResp := env.adminReq(http.MethodPost, "/discord-auth/users/revoke", map[string]any{
		"discord_user_id": "222222222222222222",
	})
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("users/revoke status=%d", revResp.StatusCode)
	}
	checkStaleReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	checkStaleReq.Header.Set("Authorization", "Bearer "+bundle)
	checkStaleResp, _ := http.DefaultClient.Do(checkStaleReq)
	checkStaleResp.Body.Close()
	if checkStaleResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked user bundle must be rejected immediately, got %d", checkStaleResp.StatusCode)
	}

	// 拉黑与解封
	banResp := env.adminReq(http.MethodPost, "/discord-auth/users/ban", map[string]any{
		"discord_user_id": "222222222222222222",
		"banned":          true,
		"note":            "滥用封禁",
	})
	banResp.Body.Close()
	if banResp.StatusCode != http.StatusOK {
		t.Fatalf("users/ban status=%d", banResp.StatusCode)
	}
	bannedExpressReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	bannedExpressReq.Header.Set("Authorization", "Bearer "+bundle)
	bannedExpressResp, _ := http.DefaultClient.Do(bannedExpressReq)
	bannedExpressResp.Body.Close()
	if bannedExpressResp.StatusCode != http.StatusForbidden {
		t.Fatalf("banned user on /models expected 403, got %d", bannedExpressResp.StatusCode)
	}

	unbanResp := env.adminReq(http.MethodPost, "/discord-auth/users/ban", map[string]any{
		"discord_user_id": "222222222222222222",
		"banned":          false,
	})
	unbanResp.Body.Close()
	if unbanResp.StatusCode != http.StatusOK {
		t.Fatalf("users/unban status=%d", unbanResp.StatusCode)
	}

	// 重新登录后测试全员失效（revoke-all 递增 pass_epoch）
	sessAfterUnban, _ := env.completeOAuthLogin("/credentials")
	credReq3, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
	credReq3.AddCookie(sessAfterUnban)
	credResp3, _ := http.DefaultClient.Do(credReq3)
	credRaw3, _ := io.ReadAll(credResp3.Body)
	credResp3.Body.Close()
	passBeforeAll := extractJSONScriptTag(t, string(credRaw3), "publicAppearance")["discord_auth"].(map[string]any)["pass"].(string)
	bundleBeforeAll, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "adm-proj", Key: "k-adm"}}, passBeforeAll)

	revAllResp := env.adminReq(http.MethodPost, "/discord-auth/revoke-all", map[string]any{})
	var revAllBody struct {
		OK        bool `json:"ok"`
		PassEpoch int  `json:"pass_epoch"`
	}
	_ = json.NewDecoder(revAllResp.Body).Decode(&revAllBody)
	revAllResp.Body.Close()
	if revAllResp.StatusCode != http.StatusOK || !revAllBody.OK || revAllBody.PassEpoch != 2 {
		t.Fatalf("revoke-all unexpected: status=%d body=%+v", revAllResp.StatusCode, revAllBody)
	}
	afterRevAllReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	afterRevAllReq.Header.Set("Authorization", "Bearer "+bundleBeforeAll)
	afterRevAllResp, _ := http.DefaultClient.Do(afterRevAllReq)
	afterRevAllResp.Body.Close()
	if afterRevAllResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("pass from old pass_epoch must be rejected immediately, got %d", afterRevAllResp.StatusCode)
	}

	// 审计事件列表
	evResp := env.adminReq(http.MethodGet, "/discord-auth/events?limit=20", nil)
	var evBody struct {
		OK     bool                  `json:"ok"`
		Events []db.DiscordAuthEvent `json:"events"`
	}
	_ = json.NewDecoder(evResp.Body).Decode(&evBody)
	evResp.Body.Close()
	if evResp.StatusCode != http.StatusOK || !evBody.OK || len(evBody.Events) < 4 {
		t.Fatalf("discord-auth/events unexpected: status=%d len=%d", evResp.StatusCode, len(evBody.Events))
	}

	// 清空 client_secret
	clearSecretPut := env.adminReq(http.MethodPut, "/settings", map[string]any{
		"settings": map[string]any{
			"public_service": map[string]any{
				"discord_auth": map[string]any{
					"clear_client_secret": true,
				},
			},
		},
	})
	clearSecretPut.Body.Close()
	if clearSecretPut.StatusCode != http.StatusOK {
		t.Fatalf("clearSecretPut status=%d", clearSecretPut.StatusCode)
	}
	if config.Load().PublicService.DiscordAuth.ClientSecret != "" {
		t.Fatal("clear_client_secret did not clear stored secret")
	}
}

func TestDiscordAuth_ReviewFixesRegressions(t *testing.T) {
	t.Run("防fail-open: allowed_role_ids非空但guild_id为空时拒绝非白名单用户", func(t *testing.T) {
		env := newDiscordTestEnv(t, func(c *config.AppConfig) {
			c.PublicService.DiscordAuth.GuildID = ""
			c.PublicService.DiscordAuth.AllowedRoleIDs = []string{"111111111111111111"}
			c.PublicService.DiscordAuth.AllowUserIDs = []string{}
		})
		sessCookie, cbResp := env.completeOAuthLogin("/credentials")
		if cbResp.StatusCode != http.StatusFound || cbResp.Header.Get("Location") != "/credentials" {
			t.Fatalf("unexpected callback redirect: %d %q", cbResp.StatusCode, cbResp.Header.Get("Location"))
		}
		if sessCookie != nil {
			t.Fatal("non-allowlisted user must NOT receive verified session when guild_id is empty but allowed_role_ids is set")
		}
		var noticeCookie *http.Cookie
		for _, c := range cbResp.Cookies() {
			if c.Name == discordNoticeCookie && c.MaxAge > 0 {
				noticeCookie = c
			}
		}
		if noticeCookie == nil {
			t.Fatal("expected not_configured notice cookie")
		}
		credReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		credReq.AddCookie(noticeCookie)
		credResp, err := http.DefaultClient.Do(credReq)
		if err != nil {
			t.Fatal(err)
		}
		credRaw, _ := io.ReadAll(credResp.Body)
		credResp.Body.Close()
		appObj := extractJSONScriptTag(t, string(credRaw), "publicAppearance")
		daObj := appObj["discord_auth"].(map[string]any)
		if daObj["verified"] != false || daObj["reason_code"] != "not_configured" || appObj["public_key"] != "" {
			t.Fatalf("expected not_configured gate without public_key, got pubKey=%q da=%+v", appObj["public_key"], daObj)
		}
		events, err := env.store.ListDiscordAuthEvents(context.Background(), 10)
		if err != nil || len(events) == 0 || events[0].EventType != "login_denied" || events[0].ReasonCode != "not_configured" {
			t.Fatalf("expected login_denied/not_configured audit event, got %+v err=%v", events, err)
		}

		// 白名单用户不受 guild_id 缺失影响仍可通过
		ps := config.Load().PublicService
		ps.DiscordAuth.AllowUserIDs = []string{"222222222222222222"}
		if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
			t.Fatal(err)
		}
		allowSess, _ := env.completeOAuthLogin("/credentials")
		if allowSess == nil {
			t.Fatal("allowlisted user should still pass")
		}
	})

	t.Run("错误闪存不被旧未验证或已失效Session吞掉且保留账号信息", func(t *testing.T) {
		env := newDiscordTestEnv(t, nil)
		// 先拿到一个 not_in_guild 的未验证 session Cookie
		env.discordSt.mu.Lock()
		env.discordSt.inGuild = false
		env.discordSt.mu.Unlock()
		oldSess, _ := env.completeOAuthLogin("/credentials")
		if oldSess == nil {
			t.Fatal("missing unverified session cookie")
		}

		// 再次点击登录，但用户在 Discord 页面取消授权 (error=access_denied)
		cli := noRedirectClient()
		denyReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/callback?error=access_denied", nil)
		denyReq.AddCookie(oldSess)
		denyResp, err := cli.Do(denyReq)
		if err != nil {
			t.Fatal(err)
		}
		denyResp.Body.Close()
		var flashCookie *http.Cookie
		for _, c := range denyResp.Cookies() {
			if c.Name == discordNoticeCookie && c.MaxAge > 0 {
				flashCookie = c
			}
		}
		if flashCookie == nil {
			t.Fatal("missing flash notice cookie on access_denied")
		}

		// 带着旧未验证 Session + 新 flash 访问 /credentials，必须展示 oauth_denied 且保留 authenticated/user
		credReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		credReq.AddCookie(oldSess)
		credReq.AddCookie(flashCookie)
		credResp, err := http.DefaultClient.Do(credReq)
		if err != nil {
			t.Fatal(err)
		}
		credRaw, _ := io.ReadAll(credResp.Body)
		credResp.Body.Close()
		daObj := extractJSONScriptTag(t, string(credRaw), "publicAppearance")["discord_auth"].(map[string]any)
		if daObj["authenticated"] != true || daObj["verified"] != false || daObj["reason_code"] != "oauth_denied" || daObj["user"] == nil {
			t.Fatalf("flash was swallowed by old session: %+v", daObj)
		}
	})

	t.Run("rotate-pass遇到并发拉黑返回统一discord_auth_required契约", func(t *testing.T) {
		env := newDiscordTestEnv(t, nil)
		sessCookie, _ := env.completeOAuthLogin("/credentials")

		// 先热一下内存缓存，然后直接绕过缓存写 DB 把用户置为 banned，模拟 15s 缓存窗口内的并发拉黑竞态
		meReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/me", nil)
		meReq.AddCookie(sessCookie)
		meResp, err := http.DefaultClient.Do(meReq)
		if err != nil {
			t.Fatal(err)
		}
		meResp.Body.Close()

		if err := env.store.SetDiscordUserBanned(context.Background(), "222222222222222222", true, nil); err != nil {
			t.Fatal(err)
		}
		// 此时不 evict 缓存，直接调 rotate-pass 触发 RotateDiscordUserTokenVersion 返回 ErrDiscordUserBanned
		rotReq, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/auth/discord/rotate-pass", strings.NewReader(`{}`))
		rotReq.AddCookie(sessCookie)
		rotResp, err := http.DefaultClient.Do(rotReq)
		if err != nil {
			t.Fatal(err)
		}
		var errBody struct {
			Error struct {
				Message    string `json:"message"`
				Code       string `json:"code"`
				ReasonCode string `json:"reason_code"`
			} `json:"error"`
		}
		_ = json.NewDecoder(rotResp.Body).Decode(&errBody)
		rotResp.Body.Close()
		if rotResp.StatusCode != http.StatusForbidden || errBody.Error.Code != "discord_auth_required" || errBody.Error.ReasonCode != "banned" {
			t.Fatalf("rotate-pass banned contract mismatch: status=%d body=%+v", rotResp.StatusCode, errBody)
		}
	})

	t.Run("429并发拒绝与503入口关闭不污染用户关联项目计数", func(t *testing.T) {
		env := newDiscordTestEnv(t, func(c *config.AppConfig) {
			c.PublicService.DiscordAuth.MaxConcurrentPerUser = config.IntPtr(1)
			c.PublicService.DiscordAuth.MaxProjectsPerUser = config.IntPtr(2)
		})
		sessCookie, _ := env.completeOAuthLogin("/credentials")
		credReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		credReq.AddCookie(sessCookie)
		credResp, _ := http.DefaultClient.Do(credReq)
		credRaw, _ := io.ReadAll(credResp.Body)
		credResp.Body.Close()
		appObj := extractJSONScriptTag(t, string(credRaw), "publicAppearance")
		pubKey := appObj["public_key"].(string)
		pass := appObj["discord_auth"].(map[string]any)["pass"].(string)

		// 1. 入口关闭返回 503 时携带新项目 proj-503，绝不计入关联项目
		ps := config.Load().PublicService
		ps.ExpressGatewayEnabled = config.BoolPtr(false)
		if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
			t.Fatal(err)
		}
		bundle503, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-503", Key: "k503"}}, pass)
		req503, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
		req503.Header.Set("Authorization", "Bearer "+bundle503)
		resp503, _ := http.DefaultClient.Do(req503)
		resp503.Body.Close()
		if resp503.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when express gateway disabled, got %d", resp503.StatusCode)
		}
		env.srv.discordAuth.flushActivity()
		if cnt, err := env.store.CountDiscordUserProjects(context.Background(), "222222222222222222"); err != nil || cnt != 0 {
			t.Fatalf("503 request polluted project count: cnt=%d err=%v", cnt, err)
		}

		// 重新打开入口
		ps = config.Load().PublicService
		ps.ExpressGatewayEnabled = config.BoolPtr(true)
		if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
			t.Fatal(err)
		}

		// 2. 用 proj-hold 占满唯一并发槽，此时用 proj-429 发起并发请求触发 429，绝不能把 proj-429 记入内存或 DB！
		bundleHold, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-hold", Key: "kh"}}, pass)
		bundle429, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-429", Key: "k429"}}, pass)
		bundleReal2, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-real-2", Key: "kr2"}}, pass)

		env.holdCh = make(chan struct{})
		env.holdActive.Store(true)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"HOLD_DISCORD_REQ"}]}]}`))
			req.Header.Set("Authorization", "Bearer "+bundleHold)
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				_, _ = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
		}()
		select {
		case <-env.inReqCh:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for held request")
		}

		req429, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"second"}]}]}`))
		req429.Header.Set("Authorization", "Bearer "+bundle429)
		resp429, _ := http.DefaultClient.Do(req429)
		resp429.Body.Close()
		if resp429.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected 429, got %d", resp429.StatusCode)
		}

		env.holdActive.Store(false)
		close(env.holdCh)
		wg.Wait()
		env.srv.discordAuth.flushActivity()

		// 检查 DB 中只有 proj-hold（1 个项目），没有 proj-429 也没有 proj-503；
		// 并且现在使用 proj-real-2（第 2 个真实项目）必须成功 200（证明内存缓存也没被 proj-429 污染占满 2 个额度）！
		projs, err := env.store.ListDiscordUserProjects(context.Background(), "222222222222222222")
		if err != nil || len(projs) != 1 || projs[0].ProjectID != "proj-hold" {
			t.Fatalf("429/503 polluted projects in DB: %+v err=%v", projs, err)
		}
		reqReal2, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ok"}]}]}`))
		reqReal2.Header.Set("Authorization", "Bearer "+bundleReal2)
		respReal2, _ := http.DefaultClient.Do(reqReal2)
		respReal2.Body.Close()
		if respReal2.StatusCode != http.StatusOK {
			t.Fatalf("proj-real-2 should succeed as 2nd project without 429 pollution, got %d", respReal2.StatusCode)
		}
		env.srv.discordAuth.flushActivity()
	})

	t.Run("无缝续命、未通过入库降级作废、SSR零闪烁与身份失败文案脱敏", func(t *testing.T) {
		env := newDiscordTestEnv(t, nil)
		baseNow := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
		curNow := baseNow
		env.srv.discordAuth.nowFn = func() time.Time { return curNow }

		// 1. SSR 防闪烁：未登录 /credentials 输出 hidden 表单；禁用 /credentials 时 /status 直接输出 hidden 导航按钮
		credUnauthResp, err := http.Get(env.ts.URL + "/credentials")
		if err != nil {
			t.Fatal(err)
		}
		credUnauthBody, _ := io.ReadAll(credUnauthResp.Body)
		credUnauthResp.Body.Close()
		if !strings.Contains(string(credUnauthBody), `<form id="builder" hidden`) {
			t.Fatalf("expected SSR hidden #builder on unauthenticated /credentials")
		}

		ps := config.Load().PublicService
		ps.CredentialsPageEnabled = config.BoolPtr(false)
		ps.DiscordAuth.RequireOnStatusPage = config.BoolPtr(true)
		if err := config.WriteSettings(map[string]any{
			"public_service":           ps,
			"public_credential_notice": "自定义全站公告\n详情见 https://example.com/notice",
		}); err != nil {
			t.Fatal(err)
		}
		stResp, err := http.Get(env.ts.URL + "/status")
		if err != nil {
			t.Fatal(err)
		}
		stBody, _ := io.ReadAll(stResp.Body)
		stResp.Body.Close()
		if !strings.Contains(string(stBody), `<a id="navCredentialsLink" hidden`) {
			t.Fatalf("expected SSR hidden #navCredentialsLink when credentials page disabled")
		}
		if !strings.Contains(string(stBody), `<div id="statusContent" hidden>`) {
			t.Fatalf("expected SSR hidden #statusContent when status gate locked")
		}
		gateData := extractJSONScriptTag(t, string(stBody), "publicStatusGate")
		if got, _ := gateData["credential_notice"].(string); got != "自定义全站公告\n详情见 https://example.com/notice" {
			t.Fatalf("expected synced credential_notice in unauthenticated /status publicStatusGate, got %q", got)
		}
		ps.CredentialsPageEnabled = config.BoolPtr(true)
		ps.DiscordAuth.RequireOnStatusPage = config.BoolPtr(false)
		ps.DiscordAuth.PassTTLDays = config.IntPtr(1)
		if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
			t.Fatal(err)
		}

		// 2. 首次登录生成 vxe1.，校验 pass_issued_at 落库；推进时间至过期，验证旧 vxe1. 被拒，
		//    然后点击续期（重新走 OAuth2）后，原旧 vxe1. 无需重新生成即直接无缝续命成功！
		sess1, _ := env.completeOAuthLogin("/credentials")
		reqCred, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		reqCred.AddCookie(sess1)
		respCred, err := http.DefaultClient.Do(reqCred)
		if err != nil {
			t.Fatal(err)
		}
		rawCred, _ := io.ReadAll(respCred.Body)
		respCred.Body.Close()
		app1 := extractJSONScriptTag(t, string(rawCred), "publicAppearance")
		pubKey := app1["public_key"].(string)
		da1 := app1["discord_auth"].(map[string]any)
		pass1 := da1["pass"].(string)
		user1 := da1["user"].(map[string]any)
		issued1 := int64(user1["pass_issued_at"].(float64))
		if issued1 != baseNow.Unix() {
			t.Fatalf("expected initial pass_issued_at=%d, got %d", baseNow.Unix(), issued1)
		}
		oldBundle, err := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-renew", Key: "k1"}}, pass1)
		if err != nil {
			t.Fatal(err)
		}

		// 超过 1 天有效期 -> 旧 vxe1. 被拒
		curNow = baseNow.Add(25 * time.Hour)
		reqExp, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		reqExp.Header.Set("Authorization", "Bearer "+oldBundle)
		respExp, err := http.DefaultClient.Do(reqExp)
		if err != nil {
			t.Fatal(err)
		}
		respExp.Body.Close()
		if respExp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 when expired, got %d", respExp.StatusCode)
		}

		// 续期重新登录 -> pass_issued_at 保持不变，且原 oldBundle 直接无缝恢复 200！
		_, _ = env.completeOAuthLogin("/credentials")
		uAfterRenew, found, err := env.store.GetDiscordUser(context.Background(), "222222222222222222")
		if err != nil || !found || uAfterRenew.PassIssuedAt != issued1 {
			t.Fatalf("renew should preserve pass_issued_at=%d, got %+v err=%v", issued1, uAfterRenew, err)
		}
		reqRenewOK, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		reqRenewOK.Header.Set("Authorization", "Bearer "+oldBundle)
		respRenewOK, err := http.DefaultClient.Do(reqRenewOK)
		if err != nil {
			t.Fatal(err)
		}
		respRenewOK.Body.Close()
		if respRenewOK.StatusCode != http.StatusOK {
			t.Fatalf("expected old vxe1. to seamlessly renew to 200, got %d", respRenewOK.StatusCode)
		}

		// 3. 复查时用户失去身份组 -> 自动入库为 denied、脱敏展示「不符合身份要求」、并立即作废旧代理密码！
		env.discordSt.mu.Lock()
		env.discordSt.roles = []string{}
		env.discordSt.mu.Unlock()
		deniedSess, _ := env.completeOAuthLogin("/credentials")
		reqDeniedMe, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/me", nil)
		reqDeniedMe.AddCookie(deniedSess)
		respDeniedMe, err := http.DefaultClient.Do(reqDeniedMe)
		if err != nil {
			t.Fatal(err)
		}
		var deniedState map[string]any
		_ = json.NewDecoder(respDeniedMe.Body).Decode(&deniedState)
		respDeniedMe.Body.Close()
		if deniedState["verified"] != false || deniedState["reason"] != "不符合身份要求" {
			t.Fatalf("expected unified reason '不符合身份要求', got %+v", deniedState)
		}
		uDenied, found, _ := env.store.GetDiscordUser(context.Background(), "222222222222222222")
		if !found || uDenied.Status != db.DiscordUserStatusDenied || uDenied.DenyReason != "missing_role" || uDenied.TokenVersion < 2 {
			t.Fatalf("active user losing role must become denied and rotate token_version, got %+v", uDenied)
		}
		reqOldAfterDrop, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		reqOldAfterDrop.Header.Set("Authorization", "Bearer "+oldBundle)
		respOldAfterDrop, err := http.DefaultClient.Do(reqOldAfterDrop)
		if err != nil {
			t.Fatal(err)
		}
		respOldAfterDrop.Body.Close()
		if respOldAfterDrop.StatusCode != http.StatusForbidden {
			t.Fatalf("old bundle must be rejected immediately after role drop, got %d", respOldAfterDrop.StatusCode)
		}
	})

	t.Run("即刻生效批量重算有效期、无项目筛选与管理列表排序", func(t *testing.T) {
		env := newDiscordTestEnv(t, nil)
		baseNow := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
		curNow := baseNow
		env.srv.discordAuth.nowFn = func() time.Time { return curNow }

		// 用户完成登录获得 30 天有效期，并构造 vxe1.
		sess, _ := env.completeOAuthLogin("/credentials")
		reqCred, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		reqCred.AddCookie(sess)
		respCred, err := http.DefaultClient.Do(reqCred)
		if err != nil {
			t.Fatal(err)
		}
		rawCred, _ := io.ReadAll(respCred.Body)
		respCred.Body.Close()
		appData := extractJSONScriptTag(t, string(rawCred), "publicAppearance")
		pubKey := appData["public_key"].(string)
		pass := appData["discord_auth"].(map[string]any)["pass"].(string)
		bundle, err := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-ttl", Key: "k1"}}, pass)
		if err != nil {
			t.Fatal(err)
		}

		// 推进 10 天：原 30 天有效期仍可用
		curNow = baseNow.Add(10 * 24 * time.Hour)
		reqOK, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		reqOK.Header.Set("Authorization", "Bearer "+bundle)
		respOK, err := http.DefaultClient.Do(reqOK)
		if err != nil {
			t.Fatal(err)
		}
		respOK.Body.Close()
		if respOK.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 before apply-pass-ttl, got %d", respOK.StatusCode)
		}

		// 管理后台调用「即刻生效」将有效期缩短为 7 天 -> 10 天前验证的用户立刻过期，且网关 401 提示不再要求重新生成配置
		applyResp := env.adminReq(http.MethodPost, "/discord-auth/apply-pass-ttl", map[string]any{"pass_ttl_days": 7})
		var applyBody map[string]any
		_ = json.NewDecoder(applyResp.Body).Decode(&applyBody)
		applyResp.Body.Close()
		if applyResp.StatusCode != http.StatusOK || applyBody["ok"] != true || int(applyBody["expired"].(float64)) != 1 {
			t.Fatalf("apply-pass-ttl(7) failed: status=%d body=%+v", applyResp.StatusCode, applyBody)
		}
		if gotCfgDays := config.Load().PublicService.DiscordAuth.PassTTLDays; gotCfgDays == nil || *gotCfgDays != 7 {
			t.Fatalf("expected config pass_ttl_days persisted to 7, got %v", gotCfgDays)
		}

		reqExp, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		reqExp.Header.Set("Authorization", "Bearer "+bundle)
		respExp, err := http.DefaultClient.Do(reqExp)
		if err != nil {
			t.Fatal(err)
		}
		expBodyBytes, _ := io.ReadAll(respExp.Body)
		respExp.Body.Close()
		if respExp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected immediate 401 after shortening TTL via apply-pass-ttl, got %d", respExp.StatusCode)
		}
		if strings.Contains(string(expBodyBytes), "生成新的代理密码") {
			t.Fatalf("expired 401 notice must not tell user to regenerate proxy password: %s", string(expBodyBytes))
		}

		// 再次「即刻生效」改为 0（永久有效）-> 刚才过期用户立刻自动恢复 200！
		applyPermResp := env.adminReq(http.MethodPost, "/discord-auth/apply-pass-ttl", map[string]any{"pass_ttl_days": 0})
		applyPermResp.Body.Close()
		if applyPermResp.StatusCode != http.StatusOK {
			t.Fatalf("apply-pass-ttl(0) failed: %d", applyPermResp.StatusCode)
		}
		reqRestored, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
		reqRestored.Header.Set("Authorization", "Bearer "+bundle)
		respRestored, err := http.DefaultClient.Do(reqRestored)
		if err != nil {
			t.Fatal(err)
		}
		respRestored.Body.Close()
		if respRestored.StatusCode != http.StatusOK {
			t.Fatalf("expected immediate 200 recovery after apply-pass-ttl(0), got %d", respRestored.StatusCode)
		}

		// 验证管理端无项目筛选与按并发排序接口
		if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
			DiscordUserID: "333333333333333333", Username: "no-proj-user", VerifiedAt: curNow.Unix(), ExpiresAt: 0,
		}); err != nil {
			t.Fatal(err)
		}
		releaseConc, okConc := env.srv.discordAuth.acquireConcurrent("333333333333333333", 0)
		if !okConc {
			t.Fatal("acquireConcurrent failed")
		}
		defer releaseConc()
		usersResp := env.adminReq(http.MethodGet, "/discord-auth/users?status=no_projects&sort_by=active_concurrent&sort_dir=desc", nil)
		var usersPayload struct {
			OK      bool `json:"ok"`
			Total   int  `json:"total"`
			Summary struct {
				NoProjects int `json:"no_projects"`
			} `json:"summary"`
			Users []struct {
				DiscordUserID    string `json:"discord_user_id"`
				ActiveConcurrent int    `json:"active_concurrent"`
			} `json:"users"`
		}
		_ = json.NewDecoder(usersResp.Body).Decode(&usersPayload)
		usersResp.Body.Close()
		if !usersPayload.OK || usersPayload.Total < 1 || usersPayload.Summary.NoProjects < 1 || usersPayload.Users[0].DiscordUserID != "333333333333333333" || usersPayload.Users[0].ActiveConcurrent != 1 {
			t.Fatalf("unexpected no_projects/active_concurrent response: %+v", usersPayload)
		}
	})

	t.Run("要求重验、拉黑与全员失效联动立即中止在途请求", func(t *testing.T) {
		env := newDiscordTestEnv(t, nil)

		// 1. 完成 OAuth2 登录并构造 vxe1. 凭据包
		sess, _ := env.completeOAuthLogin("/credentials")
		reqCred, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		reqCred.AddCookie(sess)
		respCred, err := http.DefaultClient.Do(reqCred)
		if err != nil {
			t.Fatal(err)
		}
		rawCred, _ := io.ReadAll(respCred.Body)
		respCred.Body.Close()
		appData := extractJSONScriptTag(t, string(rawCred), "publicAppearance")
		pubKey := appData["public_key"].(string)
		pass := appData["discord_auth"].(map[string]any)["pass"].(string)
		bundle, err := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-stop-inflight", Key: "k1"}}, pass)
		if err != nil {
			t.Fatal(err)
		}

		// 辅助函数：发起一个被上游阻塞住的在途请求，等待其登记到 stats.activeReqs，然后触发指定动作验证立即中止
		startHeldReq := func(bnd string) (<-chan struct {
			status int
			body   string
			err    error
		}, func()) {
			env.holdCh = make(chan struct{})
			env.holdActive.Store(true)
			resCh := make(chan struct {
				status int
				body   string
				err    error
			}, 1)
			go func() {
				req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"HOLD_DISCORD_REQ"}]}]}`))
				req.Header.Set("Authorization", "Bearer "+bnd)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					resCh <- struct {
						status int
						body   string
						err    error
					}{err: err}
					return
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				resCh <- struct {
					status int
					body   string
					err    error
				}{status: resp.StatusCode, body: string(b)}
			}()
			select {
			case <-env.inReqCh:
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for held request to enter upstream")
			}
			return resCh, func() { env.holdActive.Store(false) }
		}

		// 场景 A：后台「要求重验」立刻中止该用户的在途请求（无需释放 holdCh）
		resCh1, cleanup1 := startHeldReq(bundle)
		defer cleanup1()
		revResp := env.adminReq(http.MethodPost, "/discord-auth/users/revoke", map[string]any{"discord_user_id": "222222222222222222"})
		var revBody map[string]any
		_ = json.NewDecoder(revResp.Body).Decode(&revBody)
		revResp.Body.Close()
		if revResp.StatusCode != http.StatusOK || int(revBody["stopped_inflight"].(float64)) < 1 {
			t.Fatalf("expected revoke to stop >=1 inflight request, got status=%d body=%+v", revResp.StatusCode, revBody)
		}
		select {
		case got := <-resCh1:
			if got.err != nil {
				t.Fatalf("inflight request transport err: %v", got.err)
			}
			if got.status != http.StatusServiceUnavailable || !strings.Contains(got.body, "管理员强制停止") {
				t.Fatalf("expected 503 admin-stopped response, got status=%d body=%s", got.status, got.body)
			}
		case <-time.After(3 * time.Second):
			close(env.holdCh)
			t.Fatal("inflight request was NOT stopped promptly after admin revoke")
		}
		cleanup1()

		// 场景 B：重新登录后发起在途请求，后台「拉黑」同样立刻中止在途请求
		sess2, _ := env.completeOAuthLogin("/credentials")
		reqCred2, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
		reqCred2.AddCookie(sess2)
		respCred2, _ := http.DefaultClient.Do(reqCred2)
		rawCred2, _ := io.ReadAll(respCred2.Body)
		respCred2.Body.Close()
		pass2 := extractJSONScriptTag(t, string(rawCred2), "publicAppearance")["discord_auth"].(map[string]any)["pass"].(string)
		bundle2, _ := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-stop-inflight", Key: "k1"}}, pass2)

		resCh2, cleanup2 := startHeldReq(bundle2)
		defer cleanup2()
		banResp := env.adminReq(http.MethodPost, "/discord-auth/users/ban", map[string]any{"discord_user_id": "222222222222222222", "banned": true})
		var banBody map[string]any
		_ = json.NewDecoder(banResp.Body).Decode(&banBody)
		banResp.Body.Close()
		if banResp.StatusCode != http.StatusOK || int(banBody["stopped_inflight"].(float64)) < 1 {
			t.Fatalf("expected ban to stop >=1 inflight request, got status=%d body=%+v", banResp.StatusCode, banBody)
		}
		select {
		case got := <-resCh2:
			if got.err != nil || got.status != http.StatusServiceUnavailable {
				t.Fatalf("expected 503 after ban, got err=%v status=%d body=%s", got.err, got.status, got.body)
			}
		case <-time.After(3 * time.Second):
			close(env.holdCh)
			t.Fatal("inflight request was NOT stopped promptly after admin ban")
		}
		cleanup2()
	})
}

func TestDiscordAuth_OAuthTokenAESGCMCrypto(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfgPath := filepath.Join(dir, "config.json")
	b, _ := json.Marshal(cfg)
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", cfgPath)
	config.InvalidateCache()
	t.Cleanup(config.InvalidateCache)

	slotA := newDiscordAuthService(ServerDeps{Cfg: config.GetProvider()})
	slotB := newDiscordAuthService(ServerDeps{Cfg: config.GetProvider()})

	// 空明文与空密文原样返回空
	if enc, err := slotA.encryptOAuthToken("   "); err != nil || enc != "" {
		t.Fatalf("empty encrypt mismatch: enc=%q err=%v", enc, err)
	}
	if dec, err := slotA.decryptOAuthToken(""); err != nil || dec != "" {
		t.Fatalf("empty decrypt mismatch: dec=%q err=%v", dec, err)
	}

	// 随机 12 字节 nonce：同一明文两次加密密文不同，且跨槽位均可还原明文
	plain := "discord-oauth2-refresh-secret-token-xyz"
	c1, err := slotA.encryptOAuthToken(plain)
	if err != nil || c1 == "" || strings.Contains(c1, plain) {
		t.Fatalf("encrypt failed or leaked plaintext: c1=%q err=%v", c1, err)
	}
	c2, err := slotA.encryptOAuthToken(plain)
	if err != nil || c2 == "" || c1 == c2 {
		t.Fatalf("expected distinct ciphertexts due to random nonce: c1=%q c2=%q err=%v", c1, c2, err)
	}
	dec1, err := slotB.decryptOAuthToken(c1)
	if err != nil || dec1 != plain {
		t.Fatalf("slotB decrypt c1 failed: got=%q err=%v", dec1, err)
	}
	dec2, err := slotB.decryptOAuthToken(c2)
	if err != nil || dec2 != plain {
		t.Fatalf("slotB decrypt c2 failed: got=%q err=%v", dec2, err)
	}

	// 篡改密文与截断密文均须报错
	tampered := c1[:len(c1)-2] + "AA"
	if tampered == c1 {
		tampered = c1[:len(c1)-2] + "BB"
	}
	if _, err := slotB.decryptOAuthToken(tampered); err == nil {
		t.Fatal("tampered ciphertext should fail decryption")
	}
	if _, err := slotB.decryptOAuthToken("short"); err == nil {
		t.Fatal("truncated ciphertext should fail decryption")
	}

	// 更换不同密钥目录无法解密旧密文
	otherDir := t.TempDir()
	otherCfgPath := filepath.Join(otherDir, "config.json")
	if err := os.WriteFile(otherCfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", otherCfgPath)
	config.InvalidateCache()
	slotOther := newDiscordAuthService(ServerDeps{Cfg: config.GetProvider()})
	if _, err := slotOther.decryptOAuthToken(c1); err == nil {
		t.Fatal("different signing secret must fail decryption")
	}
}

func TestDiscordAuth_AdminUsersNicknamesSearchAndNoTokenLeak(t *testing.T) {
	env := newDiscordTestEnv(t, nil)

	// 完成 OAuth2 登录，自动加密落库 OAuth2 令牌
	sessCookie, _ := env.completeOAuthLogin("/credentials")
	if sessCookie == nil {
		t.Fatal("missing session cookie")
	}
	stored, found, err := env.store.GetDiscordUserForRefresh(context.Background(), "222222222222222222")
	if err != nil || !found || !stored.HasOAuthToken {
		t.Fatalf("expected stored oauth token after login: %+v found=%v err=%v", stored, found, err)
	}
	if stored.OAuthAccessTokenEnc == "" || stored.OAuthRefreshTokenEnc == "" ||
		strings.Contains(stored.OAuthAccessTokenEnc, "mock-access-token") ||
		strings.Contains(stored.OAuthRefreshTokenEnc, "mock-refresh-token") {
		t.Fatalf("stored oauth tokens must be encrypted, got %+v", stored)
	}

	// 绑定两个来源的昵称：proj-used 有使用记录，proj-bound 仅通过 discord_user_id 绑定未调用
	if err := env.store.TouchDiscordUserActivity(context.Background(), "222222222222222222", []string{"proj-used"}, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetProjectNickname(context.Background(), "proj-used", "常用项目昵称"); err != nil {
		t.Fatal(err)
	}
	if err := env.store.SetProjectNicknameWithDiscord(context.Background(), "proj-bound", "新绑未调用昵称", "222222222222222222"); err != nil {
		t.Fatal(err)
	}

	// 分别按两种来源的昵称搜索，并断言 API 响应绝不泄露任何密文或明文 token
	for _, kw := range []string{"常用项目昵称", "新绑未调用昵称"} {
		resp := env.adminReq(http.MethodGet, "/discord-auth/users?q="+url.QueryEscape(kw), nil)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search %q status=%d body=%s", kw, resp.StatusCode, string(raw))
		}
		rawStr := string(raw)
		for _, forbidden := range []string{
			"oauth_access_token_enc",
			"oauth_refresh_token_enc",
			"oauth_token_expires_at",
			"mock-access-token",
			"mock-refresh-token",
			stored.OAuthAccessTokenEnc,
			stored.OAuthRefreshTokenEnc,
		} {
			if strings.Contains(rawStr, forbidden) {
				t.Fatalf("admin users response leaked sensitive token data %q: %s", forbidden, rawStr)
			}
		}
		var body struct {
			OK    bool                   `json:"ok"`
			Total int                    `json:"total"`
			Users []adminDiscordUserView `json:"users"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if !body.OK || body.Total != 1 || len(body.Users) != 1 {
			t.Fatalf("search %q unexpected result: %+v", kw, body)
		}
		u := body.Users[0]
		if !u.HasOAuthToken || !slices.Equal(u.Nicknames, []string{"常用项目昵称", "新绑未调用昵称"}) {
			t.Fatalf("user view mismatch: %+v", u)
		}
		if len(u.Projects) != 1 || u.Projects[0].ProjectID != "proj-used" || u.Projects[0].Nickname != "常用项目昵称" {
			t.Fatalf("project nickname mismatch: %+v", u.Projects)
		}
	}
}

type mockRefreshUserProfile struct {
	userID       string
	username     string
	globalName   string
	avatar       string
	inGuild      bool
	guildNick    string
	roles        []string
	accessToken  string
	refreshToken string
	revokedGrant  bool
	fail429Once   bool
	fail429Always bool
	retryAfter    string
	rlRemaining   string
	rlResetAfter  string
	blockCh       chan struct{}
	enteredCh     chan struct{}
}

func newRefreshMockDiscordServer(t *testing.T, users map[string]*mockRefreshUserProfile) (*httptest.Server, *sync.Mutex, *atomic.Int64) {
	t.Helper()
	var mu sync.Mutex
	var tokenRefreshCalls atomic.Int64
	seq := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oauth2/token":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.Form.Get("grant_type") != "refresh_token" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			tokenRefreshCalls.Add(1)
			rt := r.Form.Get("refresh_token")

			mu.Lock()
			var target *mockRefreshUserProfile
			for _, p := range users {
				if p.refreshToken == rt && rt != "" {
					target = p
					break
				}
			}
			if target == nil || target.revokedGrant {
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
				return
			}
			if target.fail429Once {
				target.fail429Once = false
				ra := target.retryAfter
				if ra == "" {
					ra = "0.5"
				}
				mu.Unlock()
				w.Header().Set("Retry-After", ra)
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"message":"You are being rate limited.","retry_after":0.5}`)
				return
			}
			seq++
			newAT := "rotated-at-" + target.userID + "-" + string(rune('a'+seq%26)) + "-" + time.Now().Format("150405.000000")
			newRT := "rotated-rt-" + target.userID + "-" + string(rune('a'+seq%26)) + "-" + time.Now().Format("150405.000000")
			// 一次性轮换：旧 refresh_token 立刻失效，只有新 refresh_token 可用。
			target.accessToken = newAT
			target.refreshToken = newRT
			mu.Unlock()

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  newAT,
				"refresh_token": newRT,
				"expires_in":    3600,
				"token_type":    "Bearer",
				"scope":         "identify guilds.members.read",
			})

		case r.Method == http.MethodGet && r.URL.Path == "/users/@me":
			bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Lock()
			var target *mockRefreshUserProfile
			for _, p := range users {
				if p.accessToken == bearer && bearer != "" {
					target = p
					break
				}
			}
			if target == nil {
				mu.Unlock()
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			enteredCh := target.enteredCh
			blockCh := target.blockCh
			if target.fail429Always || target.fail429Once {
				if !target.fail429Always {
					target.fail429Once = false
				}
				ra := target.retryAfter
				if ra == "" {
					ra = "0.5"
				}
				mu.Unlock()
				w.Header().Set("Retry-After", ra)
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"message":"rate limited","retry_after":0.5}`)
				return
			}
			rlRem := target.rlRemaining
			rlReset := target.rlResetAfter
			resp := map[string]any{
				"id":          target.userID,
				"username":    target.username,
				"global_name": target.globalName,
				"avatar":      target.avatar,
			}
			mu.Unlock()

			if enteredCh != nil {
				select {
				case enteredCh <- struct{}{}:
				default:
				}
			}
			if blockCh != nil {
				select {
				case <-blockCh:
				case <-r.Context().Done():
					return
				}
			}
			if rlRem != "" {
				w.Header().Set("X-RateLimit-Remaining", rlRem)
			}
			if rlReset != "" {
				w.Header().Set("X-RateLimit-Reset-After", rlReset)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/users/@me/guilds/") && strings.HasSuffix(r.URL.Path, "/member"):
			bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			mu.Lock()
			var target *mockRefreshUserProfile
			for _, p := range users {
				if p.accessToken == bearer && bearer != "" {
					target = p
					break
				}
			}
			if target == nil {
				mu.Unlock()
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			inGuild := target.inGuild
			nick := target.guildNick
			roles := append([]string(nil), target.roles...)
			mu.Unlock()

			if !inGuild {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"message":"Unknown Member","code":10007}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nick":  nick,
				"roles": roles,
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &mu, &tokenRefreshCalls
}

func TestDiscordAuth_SingleUserRefreshAllScenarios(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	baseNow := time.Date(2026, 12, 26, 8, 0, 0, 0, time.UTC)
	curNow := baseNow
	env.srv.discordAuth.nowFn = func() time.Time { return curNow }

	// 先通过 OAuth2 登录拿一个有效 active 用户及其 vxe1. 凭据包（同时验证 denied 登录也会落库 token）
	sess, _ := env.completeOAuthLogin("/credentials")
	credReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials", nil)
	credReq.AddCookie(sess)
	credResp, _ := http.DefaultClient.Do(credReq)
	credRaw, _ := io.ReadAll(credResp.Body)
	credResp.Body.Close()
	appData := extractJSONScriptTag(t, string(credRaw), "publicAppearance")
	pubKey := appData["public_key"].(string)
	pass := appData["discord_auth"].(map[string]any)["pass"].(string)
	activeBundle, err := sealCredentialBundleWithDiscordPass(pubKey, []credentialAccount{{ProjectID: "proj-refresh-active", Key: "k1"}}, pass)
	if err != nil {
		t.Fatal(err)
	}

	// 另验证：denied 用户在 OAuth2 回调时也会加密落库 token；banned 用户重登绝不覆盖/落库 token
	env.discordSt.mu.Lock()
	env.discordSt.userID = "444444444444444444"
	env.discordSt.username = "denied_login_user"
	env.discordSt.inGuild = false
	env.discordSt.mu.Unlock()
	_, _ = env.completeOAuthLogin("/credentials")
	uDeniedLogin, found, _ := env.store.GetDiscordUserForRefresh(context.Background(), "444444444444444444")
	if !found || uDeniedLogin.Status != db.DiscordUserStatusDenied || !uDeniedLogin.HasOAuthToken {
		t.Fatalf("denied user on OAuth callback should persist encrypted token: %+v", uDeniedLogin)
	}

	// 将测试服务的 Discord API 切到多用户可控 mock 服务器，覆盖全部刷新分支
	const (
		uidActive  = "222222222222222222"
		uidDenied  = "444444444444444444"
		uidBanned  = "555555555555555555"
		uidAllow   = "666666666666666666"
		uidNoTok   = "777777777777777777"
		uidRevoked = "888888888888888888"
	)
	profiles := map[string]*mockRefreshUserProfile{
		uidActive: {
			userID: uidActive, username: "alice_v2", globalName: "Alice V2", avatar: "av_v2",
			inGuild: true, guildNick: "最新群昵称", roles: []string{"111111111111111111"},
			accessToken: "mock-access-token", refreshToken: "mock-refresh-token",
		},
		uidDenied: {
			userID: uidDenied, username: "denied_now_ok", globalName: "BackAgain", avatar: "av_back",
			inGuild: true, guildNick: "归队成员", roles: []string{"111111111111111111"},
			accessToken: "denied-at", refreshToken: "denied-rt",
		},
		uidBanned: {
			userID: uidBanned, username: "banned_updated", globalName: "BannedNew", avatar: "av_ban",
			inGuild: true, guildNick: "封禁新昵称", roles: []string{"111111111111111111"},
			accessToken: "ban-at", refreshToken: "ban-rt",
		},
		uidAllow: {
			userID: uidAllow, username: "allow_updated", globalName: "AllowNew", avatar: "av_allow",
			inGuild: false, guildNick: "", roles: nil,
			accessToken: "allow-at", refreshToken: "allow-rt",
		},
		uidRevoked: {
			userID: uidRevoked, username: "revoked_grant_user",
			accessToken: "stale-at", refreshToken: "revoked-rt", revokedGrant: true,
		},
	}
	mockSrv, mockMu, tokenRefCalls := newRefreshMockDiscordServer(t, profiles)
	env.srv.discordAuth.apiBaseURL = mockSrv.URL
	env.srv.discordAuth.httpClient = mockSrv.Client()
	env.srv.discordAuth.refreshThrottle = 0
	env.srv.discordAuth.refreshIntraUserDelay = 0

	seedTokenFor := func(uid, at, rt string, exp int64) {
		aEnc, rEnc, err := env.srv.discordAuth.encryptOAuthTokenPair(at, rt)
		if err != nil {
			t.Fatal(err)
		}
		if err := env.store.UpdateDiscordUserOAuthTokens(context.Background(), uid, aEnc, rEnc, exp); err != nil {
			t.Fatal(err)
		}
	}

	// 补种其他测试用户
	seedTokenFor(uidDenied, "denied-at", "denied-rt", curNow.Unix()+3600)

	if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
		DiscordUserID: uidBanned, Username: "banned_old", VerifiedAt: curNow.Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	seedTokenFor(uidBanned, "ban-at", "ban-rt", curNow.Unix()+3600)
	if err := env.store.SetDiscordUserBanned(context.Background(), uidBanned, true, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
		DiscordUserID: uidAllow, Username: "allow_old", VerifiedAt: curNow.Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	seedTokenFor(uidAllow, "allow-at", "allow-rt", curNow.Unix()+3600)
	ps := config.Load().PublicService
	ps.DiscordAuth.AllowUserIDs = []string{uidAllow}
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		t.Fatal(err)
	}

	if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
		DiscordUserID: uidNoTok, Username: "legacy_no_tok", VerifiedAt: curNow.Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
		DiscordUserID: uidRevoked, Username: "revoked_grant_user", VerifiedAt: curNow.Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	seedTokenFor(uidRevoked, "stale-at", "revoked-rt", curNow.Unix()-10)

	type singleRefreshResp struct {
		OK                bool                  `json:"ok"`
		Outcome           string                `json:"outcome"`
		Updated           bool                  `json:"updated"`
		Demoted           bool                  `json:"demoted"`
		RecoveredEligible bool                  `json:"recovered_eligible"`
		StoppedInflight   int                   `json:"stopped_inflight"`
		DenyReason        string                `json:"deny_reason"`
		Message           string                `json:"message"`
		User              *adminDiscordUserView `json:"user"`
	}
	callRefresh := func(uid string) (int, singleRefreshResp, string) {
		resp := env.adminReq(http.MethodPost, "/discord-auth/users/refresh", map[string]any{"discord_user_id": uid})
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var parsed singleRefreshResp
		_ = json.Unmarshal(raw, &parsed)
		return resp.StatusCode, parsed, string(raw)
	}

	// 场景 1：access_token 未过期（超过 60s 余量），直接复用不调 /oauth2/token，更新最新资料
	st1, r1, raw1 := callRefresh(uidActive)
	if st1 != http.StatusOK || !r1.OK || r1.Outcome != "updated" || !r1.Updated || r1.User == nil ||
		r1.User.Username != "alice_v2" || r1.User.GuildNick != "最新群昵称" || !r1.User.HasOAuthToken {
		t.Fatalf("active valid refresh failed: st=%d res=%+v raw=%s", st1, r1, raw1)
	}
	if tokenRefCalls.Load() != 0 {
		t.Fatalf("valid access token should not call /oauth2/token, calls=%d", tokenRefCalls.Load())
	}
	if strings.Contains(raw1, "mock-access-token") || strings.Contains(raw1, "mock-refresh-token") {
		t.Fatalf("single refresh leaked token: %s", raw1)
	}

	// 场景 2：access_token 失效（401）触发自动 refresh，并立刻把一次性轮换后的新 refresh_token 落库；
	// 随后把时间推进令新 access_token 过期再次刷新，验证新落库的 refresh_token 可继续成功轮换！
	mockMu.Lock()
	profiles[uidActive].accessToken = "server-side-invalidated-at"
	profiles[uidActive].guildNick = "轮换后群昵称1"
	mockMu.Unlock()
	st2, r2, _ := callRefresh(uidActive)
	if st2 != http.StatusOK || r2.Outcome != "updated" || r2.User.GuildNick != "轮换后群昵称1" || tokenRefCalls.Load() != 1 {
		t.Fatalf("401 auto-refresh failed: st=%d res=%+v calls=%d", st2, r2, tokenRefCalls.Load())
	}
	// 推进到新 token 的 60s 余量之内，再刷一次验证已落库的新 refresh_token 生效（而非旧的已被轮换作废的 refresh_token）
	curNow = curNow.Add(3550 * time.Second)
	mockMu.Lock()
	profiles[uidActive].guildNick = "轮换后群昵称2"
	mockMu.Unlock()
	st2b, r2b, _ := callRefresh(uidActive)
	if st2b != http.StatusOK || r2b.Outcome != "updated" || r2b.User.GuildNick != "轮换后群昵称2" || tokenRefCalls.Load() != 2 {
		t.Fatalf("second refresh using persisted rotated refresh_token failed: st=%d res=%+v calls=%d", st2b, r2b, tokenRefCalls.Load())
	}

	// 场景 3：active 用户退群 -> 降级 denied (not_in_guild)、token_version++、清 pass_issued_at/expires_at、立即中止在途请求、旧密码失效并记审计
	env.holdCh = make(chan struct{})
	env.holdActive.Store(true)
	heldResCh := make(chan struct {
		status int
		body   string
		err    error
	}, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, env.ts.URL+"/express/no/v1beta/models/gemini-4-argon:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"HOLD_DISCORD_REQ"}]}]}`))
		req.Header.Set("Authorization", "Bearer "+activeBundle)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			heldResCh <- struct {
				status int
				body   string
				err    error
			}{err: err}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		heldResCh <- struct {
			status int
			body   string
			err    error
		}{status: resp.StatusCode, body: string(b)}
	}()
	select {
	case <-env.inReqCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for held express request")
	}

	mockMu.Lock()
	profiles[uidActive].inGuild = false
	profiles[uidActive].guildNick = ""
	profiles[uidActive].roles = nil
	mockMu.Unlock()

	st3, r3, raw3 := callRefresh(uidActive)
	env.holdActive.Store(false)
	if st3 != http.StatusOK || !r3.OK || r3.Outcome != "demoted" || !r3.Demoted || r3.DenyReason != "not_in_guild" ||
		r3.StoppedInflight < 1 || r3.User == nil || r3.User.Status != db.DiscordUserStatusDenied ||
		r3.User.TokenVersion < 2 || r3.User.PassIssuedAt != 0 || r3.User.ExpiresAt != 0 {
		t.Fatalf("demote refresh mismatch: st=%d res=%+v raw=%s", st3, r3, raw3)
	}
	select {
	case held := <-heldResCh:
		if held.err != nil || held.status != http.StatusServiceUnavailable {
			t.Fatalf("expected held inflight request stopped with 503, got %+v", held)
		}
	case <-time.After(3 * time.Second):
		close(env.holdCh)
		t.Fatal("inflight request was NOT stopped promptly after refresh demote")
	}
	// 旧 vxe1. 立即失效
	afterDemoteReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/express/no/v1beta/models", nil)
	afterDemoteReq.Header.Set("Authorization", "Bearer "+activeBundle)
	afterDemoteResp, _ := http.DefaultClient.Do(afterDemoteReq)
	afterDemoteResp.Body.Close()
	if afterDemoteResp.StatusCode != http.StatusForbidden {
		t.Fatalf("demoted user bundle expected 403, got %d", afterDemoteResp.StatusCode)
	}
	// 审计事件中存在 admin_refresh_demote
	events, _ := env.store.ListDiscordAuthEvents(context.Background(), 20)
	foundDemoteEv := false
	for _, ev := range events {
		if ev.EventType == "admin_refresh_demote" && ev.DiscordUserID == uidActive && ev.ReasonCode == "not_in_guild" {
			foundDemoteEv = true
			break
		}
	}
	if !foundDemoteEv {
		t.Fatalf("missing admin_refresh_demote audit event: %+v", events)
	}

	// 场景 4：denied 用户恢复资格 -> 仅更新资料、guild_nick 与 roles，保持 denied 状态，返回 recovered_eligible=true
	st4, r4, _ := callRefresh(uidDenied)
	if st4 != http.StatusOK || !r4.OK || r4.Outcome != "recovered_eligible" || !r4.RecoveredEligible || r4.Demoted ||
		r4.User == nil || r4.User.Status != db.DiscordUserStatusDenied || r4.User.GuildNick != "归队成员" ||
		!slices.Equal(r4.User.Roles, []string{"111111111111111111"}) {
		t.Fatalf("denied recovered_eligible refresh mismatch: st=%d res=%+v", st4, r4)
	}

	// 场景 5：banned 用户刷新 -> 更新基础资料，绝不解封
	st5, r5, _ := callRefresh(uidBanned)
	if st5 != http.StatusOK || !r5.OK || r5.Outcome != "updated" || r5.User == nil ||
		r5.User.Status != db.DiscordUserStatusBanned || r5.User.Username != "banned_updated" || r5.User.GuildNick != "封禁新昵称" {
		t.Fatalf("banned refresh mismatch: st=%d res=%+v", st5, r5)
	}

	// 场景 6：白名单用户退群刷新 -> 更新资料，绝不降级
	st6, r6, _ := callRefresh(uidAllow)
	if st6 != http.StatusOK || !r6.OK || r6.Outcome != "updated" || r6.Demoted || r6.User == nil ||
		r6.User.Status != db.DiscordUserStatusActive || r6.User.Username != "allow_updated" {
		t.Fatalf("allowlisted refresh mismatch: st=%d res=%+v", st6, r6)
	}

	// 场景 7：无 token 老用户 -> outcome="no_token"
	st7, r7, _ := callRefresh(uidNoTok)
	if st7 != http.StatusOK || r7.OK || r7.Outcome != "no_token" || !strings.Contains(r7.Message, "重新登录") || r7.User == nil || r7.User.HasOAuthToken {
		t.Fatalf("no_token refresh mismatch: st=%d res=%+v", st7, r7)
	}

	// 场景 8：用户撤销授权（refresh 返回 400 invalid_grant）-> 清空密文，返回 revoked_grant，不改动原状态
	st8, r8, _ := callRefresh(uidRevoked)
	if st8 != http.StatusOK || r8.OK || r8.Outcome != "revoked_grant" || r8.User == nil ||
		r8.User.HasOAuthToken || r8.User.Status != db.DiscordUserStatusActive {
		t.Fatalf("revoked_grant refresh mismatch: st=%d res=%+v", st8, r8)
	}
	uRevRow, _, _ := env.store.GetDiscordUserForRefresh(context.Background(), uidRevoked)
	if uRevRow.OAuthAccessTokenEnc != "" || uRevRow.OAuthRefreshTokenEnc != "" || uRevRow.Status != db.DiscordUserStatusActive {
		t.Fatalf("revoked_grant must clear stored tokens without banning: %+v", uRevRow)
	}

	// 场景 9：不存在用户返回 404
	st9, _, _ := callRefresh("999999999999999999")
	if st9 != http.StatusNotFound {
		t.Fatalf("unknown user refresh expected 404, got %d", st9)
	}
}

func TestDiscordAuth_RefreshAllNDJSONThrottle429ConcurrencyAndCancel(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	baseNow := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	env.srv.discordAuth.nowFn = func() time.Time { return baseNow }

	const (
		uidOK      = "110000000000000001"
		uidDemote  = "110000000000000002"
		uidRecover = "110000000000000003"
		uidNoTok   = "110000000000000004"
		uidRevoked = "110000000000000005"
	)

	profiles := map[string]*mockRefreshUserProfile{
		uidOK: {
			userID: uidOK, username: "ok_new", inGuild: true, guildNick: "正常昵称", roles: []string{"111111111111111111"},
			accessToken: "ok-at", refreshToken: "ok-rt", fail429Once: true, retryAfter: "0.5",
		},
		uidDemote: {
			userID: uidDemote, username: "demote_u", inGuild: true, guildNick: "失角色", roles: []string{},
			accessToken: "dem-at", refreshToken: "dem-rt",
		},
		uidRecover: {
			userID: uidRecover, username: "rec_u", inGuild: true, guildNick: "恢复啦", roles: []string{"111111111111111111"},
			accessToken: "rec-at", refreshToken: "rec-rt",
		},
		uidRevoked: {
			userID: uidRevoked, username: "rev_u",
			accessToken: "rev-at", refreshToken: "rev-rt", revokedGrant: true,
		},
	}
	mockSrv, mockMu, _ := newRefreshMockDiscordServer(t, profiles)
	env.srv.discordAuth.apiBaseURL = mockSrv.URL
	env.srv.discordAuth.httpClient = mockSrv.Client()
	env.srv.discordAuth.refreshThrottle = 300 * time.Millisecond

	var sleepMu sync.Mutex
	var recordedSleeps []time.Duration
	env.srv.discordAuth.refreshSleepFn = func(ctx context.Context, d time.Duration) error {
		sleepMu.Lock()
		recordedSleeps = append(recordedSleeps, d)
		sleepMu.Unlock()
		return ctx.Err()
	}

	seedLogin := func(uid, name, at, rt string, exp int64) {
		aEnc, rEnc, err := env.srv.discordAuth.encryptOAuthTokenPair(at, rt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
			DiscordUserID:        uid,
			Username:             name,
			VerifiedAt:           baseNow.Unix(),
			OAuthAccessTokenEnc:  aEnc,
			OAuthRefreshTokenEnc: rEnc,
			OAuthTokenExpiresAt:  exp,
		}); err != nil {
			t.Fatal(err)
		}
	}
	seedLogin(uidOK, "ok_old", "ok-at", "ok-rt", baseNow.Unix()+3600)
	seedLogin(uidDemote, "demote_u", "dem-at", "dem-rt", baseNow.Unix()+3600)
	seedLogin(uidNoTok, "notok_u", "", "", 0)
	seedLogin(uidRevoked, "rev_u", "rev-at", "rev-rt", baseNow.Unix()-10)
	aEncRec, rEncRec, _ := env.srv.discordAuth.encryptOAuthTokenPair("rec-at", "rec-rt")
	if _, err := env.store.UpsertDiscordUserDenied(context.Background(), db.DiscordUserDeniedInput{
		DiscordUserID:        uidRecover,
		Username:             "rec_u",
		DenyReason:           "missing_role",
		At:                   baseNow.Unix(),
		OAuthAccessTokenEnc:  aEncRec,
		OAuthRefreshTokenEnc: rEncRec,
		OAuthTokenExpiresAt:  baseNow.Unix() + 3600,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 全员刷新：验证 NDJSON 流式进度 + 429 Retry-After 退避重试 + 300ms 节流 + 汇总计数
	resp := env.adminReq(http.MethodPost, "/discord-auth/users/refresh-all", map[string]any{})
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "application/x-ndjson") {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("refresh-all unexpected header/status: %d ct=%q body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), string(raw))
	}

	var progressCount int
	var doneSummary *adminDiscordRefreshAllSummary
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Type    string                         `json:"type"`
			Done    int                            `json:"done"`
			Total   int                            `json:"total"`
			Outcome string                         `json:"outcome"`
			Summary *adminDiscordRefreshAllSummary `json:"summary"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("invalid NDJSON line %q: %v", line, err)
		}
		switch ev.Type {
		case "progress":
			progressCount++
			if ev.Done != progressCount || ev.Total != 5 {
				t.Fatalf("unexpected progress sequence: %+v", ev)
			}
		case "done":
			doneSummary = ev.Summary
		default:
			t.Fatalf("unexpected event type: %q", ev.Type)
		}
	}
	resp.Body.Close()
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if progressCount != 5 || doneSummary == nil {
		t.Fatalf("expected 5 progress lines + done summary, got progress=%d summary=%+v", progressCount, doneSummary)
	}
	wantSummary := adminDiscordRefreshAllSummary{
		Total:             5,
		Processed:         5,
		Updated:           1,
		Demoted:           1,
		RecoveredEligible: 1,
		NoToken:           1,
		RevokedGrant:      1,
		Failed:            0,
		StoppedInflight:   0,
		Cancelled:         false,
		AbortedRateLimit:  false,
		IntervalMs:        300,
	}
	if *doneSummary != wantSummary {
		t.Fatalf("refresh-all summary mismatch:\ngot:  %+v\nwant: %+v", *doneSummary, wantSummary)
	}

	// 验证既触发了 500ms 的 429 Retry-After 退避，又触发了 300ms 的用户间节流
	sleepMu.Lock()
	hasRetryAfter := slices.Contains(recordedSleeps, 500*time.Millisecond)
	hasThrottle := slices.Contains(recordedSleeps, 300*time.Millisecond)
	sleepMu.Unlock()
	if !hasRetryAfter || !hasThrottle {
		t.Fatalf("expected both 500ms 429 backoff and 300ms throttle sleeps, got %v", recordedSleeps)
	}

	// 验证审计日志落库了 admin_refresh_all 与 admin_refresh_demote
	events, _ := env.store.ListDiscordAuthEvents(context.Background(), 20)
	var hasAllEv, hasDemoteEv bool
	for _, ev := range events {
		if ev.EventType == "admin_refresh_all" && ev.Success {
			hasAllEv = true
		}
		if ev.EventType == "admin_refresh_demote" && ev.DiscordUserID == uidDemote && ev.ReasonCode == "missing_role" {
			hasDemoteEv = true
		}
	}
	if !hasAllEv || !hasDemoteEv {
		t.Fatalf("missing audit events after refresh-all: all=%v demote=%v events=%+v", hasAllEv, hasDemoteEv, events)
	}

	// 2. 防并发重入（409）与客户端取消释放锁验证
	env.srv.discordAuth.refreshThrottle = 0
	enteredCh := make(chan struct{}, 1)
	blockCh := make(chan struct{})
	mockMu.Lock()
	profiles[uidOK].enteredCh = enteredCh
	profiles[uidOK].blockCh = blockCh
	mockMu.Unlock()

	cancelCtx, cancelReq := context.WithCancel(context.Background())
	req1, _ := http.NewRequestWithContext(cancelCtx, http.MethodPost, env.adminBase+"/api/discord-auth/users/refresh-all", strings.NewReader(`{}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.AddCookie(env.adminToken)

	doneFirst := make(chan struct{})
	go func() {
		defer close(doneFirst)
		r, err := http.DefaultClient.Do(req1)
		if err == nil {
			_, _ = io.ReadAll(r.Body)
			r.Body.Close()
		}
	}()

	select {
	case <-enteredCh:
	case <-time.After(3 * time.Second):
		close(blockCh)
		t.Fatal("timed out waiting for first refresh-all to start")
	}

	// 第二个并发请求必须立即收到 409 Conflict
	conflictResp := env.adminReq(http.MethodPost, "/discord-auth/users/refresh-all", map[string]any{})
	conflictResp.Body.Close()
	if conflictResp.StatusCode != http.StatusConflict {
		close(blockCh)
		t.Fatalf("concurrent refresh-all expected 409, got %d", conflictResp.StatusCode)
	}

	// 取消第一个请求：应及时结束并释放并发锁
	cancelReq()
	select {
	case <-doneFirst:
	case <-time.After(3 * time.Second):
		close(blockCh)
		t.Fatal("cancelled refresh-all did not terminate promptly")
	}
	close(blockCh)

	// 等待服务端 defer 释放锁后，再次调用不再 409
	mockMu.Lock()
	profiles[uidOK].enteredCh = nil
	profiles[uidOK].blockCh = nil
	mockMu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for env.srv.discordAuth.refreshAllRunning.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	retryResp := env.adminReq(http.MethodPost, "/discord-auth/users/refresh-all", map[string]any{})
	_, _ = io.ReadAll(retryResp.Body)
	retryResp.Body.Close()
	if retryResp.StatusCode != http.StatusOK {
		t.Fatalf("refresh-all after cancel should recover to 200, got %d", retryResp.StatusCode)
	}
}

func TestDiscordAuth_RefreshProtectionIntervalRateLimitHeaderAndAutoAbort(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	baseNow := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	env.srv.discordAuth.nowFn = func() time.Time { return baseNow }

	// 校验生产默认节流与同用户缓冲常量。
	if env.srv.discordAuth.refreshThrottle != 2*time.Second {
		t.Fatalf("default refreshThrottle = %v, want 2s", env.srv.discordAuth.refreshThrottle)
	}
	if env.srv.discordAuth.refreshIntraUserDelay != 250*time.Millisecond {
		t.Fatalf("default refreshIntraUserDelay = %v, want 250ms", env.srv.discordAuth.refreshIntraUserDelay)
	}

	const (
		u1    = "510000000000000001"
		uNoTk = "510000000000000002"
		u3    = "510000000000000003"
		u4    = "510000000000000004"
		u5    = "510000000000000005"
	)

	profiles := map[string]*mockRefreshUserProfile{
		u1: {
			userID: u1, username: "u1", inGuild: true, roles: []string{"111111111111111111"},
			accessToken: "at1", refreshToken: "rt1",
			rlRemaining: "0", rlResetAfter: "1.5",
		},
		u3: {
			userID: u3, username: "u3", inGuild: true, roles: []string{"111111111111111111"},
			accessToken: "at3", refreshToken: "rt3",
			rlRemaining: "0", rlResetAfter: "99", // 超出上限应被夹紧到 15s
		},
		u4: {
			userID: u4, username: "u4", inGuild: true, roles: []string{"111111111111111111"},
			accessToken: "at4", refreshToken: "rt4",
		},
		u5: {
			userID: u5, username: "u5", inGuild: true, roles: []string{"111111111111111111"},
			accessToken: "at5", refreshToken: "rt5",
		},
	}
	mockSrv, mockMu, _ := newRefreshMockDiscordServer(t, profiles)
	env.srv.discordAuth.apiBaseURL = mockSrv.URL
	env.srv.discordAuth.httpClient = mockSrv.Client()

	var sleepMu sync.Mutex
	var recordedSleeps []time.Duration
	resetSleeps := func() {
		sleepMu.Lock()
		recordedSleeps = nil
		sleepMu.Unlock()
	}
	env.srv.discordAuth.refreshSleepFn = func(ctx context.Context, d time.Duration) error {
		sleepMu.Lock()
		recordedSleeps = append(recordedSleeps, d)
		sleepMu.Unlock()
		return ctx.Err()
	}

	seedUser := func(uid, name, at, rt string, verifiedAt int64) {
		aEnc, rEnc, err := env.srv.discordAuth.encryptOAuthTokenPair(at, rt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.UpsertDiscordUserLogin(context.Background(), db.DiscordUserLoginInput{
			DiscordUserID:        uid,
			Username:             name,
			Roles:                []string{"111111111111111111"},
			VerifiedAt:           verifiedAt,
			OAuthAccessTokenEnc:  aEnc,
			OAuthRefreshTokenEnc: rEnc,
			OAuthTokenExpiresAt:  baseNow.Unix() + 3600,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 按 VerifiedAt 严格递减，固定 ListAllDiscordUserIDs 顺序：u1 -> uNoTk -> u3 -> u4 -> u5
	seedUser(u1, "u1", "at1", "rt1", baseNow.Unix()-10)
	seedUser(uNoTk, "uNoTk", "", "", baseNow.Unix()-20)
	seedUser(u3, "u3", "at3", "rt3", baseNow.Unix()-30)
	seedUser(u4, "u4", "at4", "rt4", baseNow.Unix()-40)
	seedUser(u5, "u5", "at5", "rt5", baseNow.Unix()-50)

	// 1. /discord-auth/users 返回 summary.has_token_count=4 与顶层 default_refresh_interval_ms=2000
	usersResp := env.adminReq(http.MethodGet, "/discord-auth/users", nil)
	var usersData struct {
		OK                       bool                   `json:"ok"`
		DefaultRefreshIntervalMs int                    `json:"default_refresh_interval_ms"`
		Summary                  db.DiscordUsersSummary `json:"summary"`
	}
	if err := json.NewDecoder(usersResp.Body).Decode(&usersData); err != nil {
		usersResp.Body.Close()
		t.Fatal(err)
	}
	usersResp.Body.Close()
	if !usersData.OK || usersData.DefaultRefreshIntervalMs != 2000 || usersData.Summary.Total != 5 || usersData.Summary.HasTokenCount != 4 {
		t.Fatalf("unexpected /discord-auth/users payload: %+v", usersData)
	}

	// 2. 非法 interval_ms 与非法 JSON 返回 400
	for _, badBody := range []string{
		`{"interval_ms":499}`,
		`{"interval_ms":0}`,
		`{"interval_ms":-100}`,
		`{"interval_ms":30001}`,
		`{not-valid-json`,
	} {
		req, _ := http.NewRequest(http.MethodPost, env.adminBase+"/api/discord-auth/users/refresh-all", strings.NewReader(badBody))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(env.adminToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad body %q expected 400, got %d", badBody, resp.StatusCode)
		}
	}

	readRefreshAllDone := func(resp *http.Response) (int, *adminDiscordRefreshAllSummary) {
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("refresh-all expected 200, got %d: %s", resp.StatusCode, raw)
		}
		var progress int
		var done *adminDiscordRefreshAllSummary
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var ev struct {
				Type    string                         `json:"type"`
				Summary *adminDiscordRefreshAllSummary `json:"summary"`
			}
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("invalid NDJSON %q: %v", line, err)
			}
			if ev.Type == "progress" {
				progress++
			} else if ev.Type == "done" {
				done = ev.Summary
			}
		}
		return progress, done
	}

	// 3. 兼容完全空 body：使用默认 2000ms，验证同用户 250ms 缓冲与 X-RateLimit-Reset-After（1.5s & 99s 夹紧 15s）礼让休眠
	resetSleeps()
	emptyReq, _ := http.NewRequest(http.MethodPost, env.adminBase+"/api/discord-auth/users/refresh-all", nil)
	emptyReq.AddCookie(env.adminToken)
	emptyResp, err := http.DefaultClient.Do(emptyReq)
	if err != nil {
		t.Fatal(err)
	}
	prog1, sum1 := readRefreshAllDone(emptyResp)
	if prog1 != 5 || sum1 == nil || sum1.IntervalMs != 2000 || sum1.AbortedRateLimit || sum1.Updated != 4 || sum1.NoToken != 1 {
		t.Fatalf("empty body refresh-all mismatch: prog=%d sum=%+v", prog1, sum1)
	}
	sleepMu.Lock()
	sleepsCopy := append([]time.Duration(nil), recordedSleeps...)
	sleepMu.Unlock()
	for _, wantDur := range []time.Duration{
		250 * time.Millisecond,  // 同用户多次 HTTP 请求间缓冲
		1500 * time.Millisecond, // X-RateLimit-Reset-After: 1.5
		15 * time.Second,        // X-RateLimit-Reset-After: 99 被夹紧至 discordRefreshMaxRetryAfter
		2 * time.Second,         // 默认 2000ms 用户间间隔
	} {
		if !slices.Contains(sleepsCopy, wantDur) {
			t.Fatalf("expected sleep %v in recordedSleeps=%v", wantDur, sleepsCopy)
		}
	}

	// 4. 自定义合法 interval_ms=1500 生效，并且中间连续 2 个 429 被第 3 个正常用户打断不会误中止
	mockMu.Lock()
	profiles[u1].rlRemaining, profiles[u1].rlResetAfter = "", ""
	profiles[u3].rlRemaining, profiles[u3].rlResetAfter = "", ""
	profiles[u1].fail429Once = true
	profiles[u3].fail429Once = true
	profiles[u4].fail429Once = false
	profiles[u5].fail429Once = true
	mockMu.Unlock()

	resetSleeps()
	customResp := env.adminReq(http.MethodPost, "/discord-auth/users/refresh-all", map[string]any{"interval_ms": 1500})
	prog2, sum2 := readRefreshAllDone(customResp)
	if prog2 != 5 || sum2 == nil || sum2.IntervalMs != 1500 || sum2.AbortedRateLimit {
		t.Fatalf("interrupted 429 streak should not abort: prog=%d sum=%+v", prog2, sum2)
	}
	sleepMu.Lock()
	has1500 := slices.Contains(recordedSleeps, 1500*time.Millisecond)
	sleepMu.Unlock()
	if !has1500 {
		t.Fatalf("expected custom 1500ms interval sleep, got %v", recordedSleeps)
	}

	// 5. 连续 3 个实际请求 Discord API 的用户触发 429（中间夹着无令牌用户 uNoTk）-> 提前安全中止，不再处理 u5！
	mockMu.Lock()
	profiles[u1].fail429Once = true
	profiles[u3].fail429Always = true // 重试仍 429，失败且 Hit429=true
	profiles[u4].fail429Once = true   // 即使重试成功，本次仍触发过 429
	profiles[u5].fail429Once = false
	mockMu.Unlock()

	resetSleeps()
	abortResp := env.adminReq(http.MethodPost, "/discord-auth/users/refresh-all", map[string]any{"interval_ms": 1000})
	prog3, sum3 := readRefreshAllDone(abortResp)
	if prog3 != 4 || sum3 == nil || !sum3.AbortedRateLimit || sum3.Cancelled || sum3.Processed != 4 || sum3.Total != 5 || sum3.IntervalMs != 1000 {
		t.Fatalf("expected safe auto-abort after 3 consecutive 429 users (skipping u5): prog=%d sum=%+v", prog3, sum3)
	}

	events, _ := env.store.ListDiscordAuthEvents(context.Background(), 10)
	foundAbortAudit := false
	for _, ev := range events {
		if ev.EventType == "admin_refresh_all" && !ev.Success && ev.ReasonCode == "rate_limited" &&
			strings.Contains(ev.Detail, "aborted_rate_limit=true") && strings.Contains(ev.Detail, "interval_ms=1000") {
			foundAbortAudit = true
			break
		}
	}
	if !foundAbortAudit {
		t.Fatalf("missing aborted_rate_limit audit event: %+v", events)
	}
}

func TestDiscordAuth_HeaderToggleRedirectAndStatusReturnToFlow(t *testing.T) {
	env := newDiscordTestEnv(t, func(c *config.AppConfig) {
		c.PublicService.StatusPageEnabled = config.BoolPtr(true)
		c.PublicService.CredentialsPageEnabled = config.BoolPtr(true)
		c.PublicService.DiscordAuth.RequireOnStatusPage = config.BoolPtr(true)
		c.PublicService.DiscordAuth.ShowHeaderWhenUnauthenticated = config.BoolPtr(false)
	})

	noRedirectCli := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// 1. 未登录 GET / HEAD /credentials 在状态页保护开启时 302 重定向到 /status?return_to=%2Fcredentials
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req, _ := http.NewRequest(method, env.ts.URL+"/credentials", nil)
		resp, err := noRedirectCli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/status?return_to=%2Fcredentials" {
			t.Fatalf("%s /credentials expected 302 -> /status?return_to=%%2Fcredentials, got %d %q",
				method, resp.StatusCode, resp.Header.Get("Location"))
		}
	}

	// 2. 透传错误 query 参数（过滤无关参数），且保留一次性 gpp_discord_notice Cookie 给 /status 消费展示
	noticeTok, err := env.srv.discordAuth.issueNotice("oauth_denied", "用户取消了授权")
	if err != nil {
		t.Fatal(err)
	}
	errReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/credentials?discord_error=access_denied&discord_reason=cancelled&error=denied&evil=dropme", nil)
	errReq.AddCookie(&http.Cookie{Name: discordNoticeCookie, Value: noticeTok})
	errResp, err := noRedirectCli.Do(errReq)
	if err != nil {
		t.Fatal(err)
	}
	errResp.Body.Close()
	loc := errResp.Header.Get("Location")
	uLoc, parseErr := url.Parse(loc)
	if errResp.StatusCode != http.StatusFound || parseErr != nil || uLoc.Path != "/status" {
		t.Fatalf("expected 302 to /status, got %d %q", errResp.StatusCode, loc)
	}
	locQ := uLoc.Query()
	if locQ.Get("return_to") != "/credentials" || locQ.Get("discord_error") != "access_denied" ||
		locQ.Get("discord_reason") != "cancelled" || locQ.Get("error") != "denied" || locQ.Get("evil") != "" {
		t.Fatalf("unexpected forwarded query params: %q", loc)
	}
	if strings.Contains(errResp.Header.Get("Set-Cookie"), discordNoticeCookie) {
		t.Fatalf("302 redirect from /credentials must not prematurely clear notice cookie: %q", errResp.Header.Get("Set-Cookie"))
	}

	// 跟随重定向访问 /status?return_to=%2Fcredentials 并携带 notice cookie：展示错误且消费 cookie、login_url 指向 /credentials、SSR 隐藏顶部栏并居中
	stReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+loc, nil)
	stReq.AddCookie(&http.Cookie{Name: discordNoticeCookie, Value: noticeTok})
	stResp, err := http.DefaultClient.Do(stReq)
	if err != nil {
		t.Fatal(err)
	}
	stHTMLBytes, _ := io.ReadAll(stResp.Body)
	stResp.Body.Close()
	stHTML := string(stHTMLBytes)
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /status?return_to=%%2Fcredentials status=%d", stResp.StatusCode)
	}
	gate := extractJSONScriptTag(t, stHTML, "publicStatusGate")
	if gate["login_url"] != "/auth/discord/login?return_to=%2Fcredentials" {
		t.Fatalf("expected login_url to preserve /credentials, got %v", gate["login_url"])
	}
	if gate["show_header_when_unauthenticated"] != false {
		t.Fatalf("expected show_header_when_unauthenticated=false, got %v", gate["show_header_when_unauthenticated"])
	}
	if gate["reason_code"] != "oauth_denied" || gate["reason"] != "用户取消了授权" {
		t.Fatalf("notice cookie was not preserved to /status: %+v", gate)
	}
	if !strings.Contains(stHTML, `<header class="public-header glass" hidden>`) ||
		!strings.Contains(stHTML, `<main class="discord-gate-centered">`) ||
		!strings.Contains(stHTML, `href="/auth/discord/login?return_to=%2Fcredentials"`) {
		t.Fatalf("expected SSR hidden header + centered main + return_to link on /status")
	}

	// 3. /status 对非法 return_to 严格回退 /status
	for _, badRT := range []string{"https://evil.example/phish", "//evil.example", "/admin", "javascript:alert(1)"} {
		badResp, err := http.Get(env.ts.URL + "/status?return_to=" + url.QueryEscape(badRT))
		if err != nil {
			t.Fatal(err)
		}
		badBody, _ := io.ReadAll(badResp.Body)
		badResp.Body.Close()
		badGate := extractJSONScriptTag(t, string(badBody), "publicStatusGate")
		if badGate["login_url"] != "/auth/discord/login?return_to=%2Fstatus" {
			t.Fatalf("bad return_to %q was not sanitized to /status: %v", badRT, badGate["login_url"])
		}
	}

	// 4. POST /credentials 昵称绑定接口绝不 302 重定向，仍返回 JSON 401
	pubKey := config.GetProvider().PublicService().PublicKey
	plainBundle, err := sealCredentialBundle(pubKey, []credentialAccount{{ProjectID: "p1", Key: "k1"}})
	if err != nil {
		t.Fatal(err)
	}
	postBodyJSON, _ := json.Marshal(map[string]string{"bundle": plainBundle, "nickname": "nick"})
	postResp, err := noRedirectCli.Post(env.ts.URL+"/credentials", "application/json", bytes.NewReader(postBodyJSON))
	if err != nil {
		t.Fatal(err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusUnauthorized || !strings.Contains(postResp.Header.Get("Content-Type"), "application/json") ||
		!strings.Contains(string(postBody), "Discord") {
		t.Fatalf("POST /credentials must return JSON 401 instead of redirect, got %d ct=%q body=%s",
			postResp.StatusCode, postResp.Header.Get("Content-Type"), postBody)
	}

	// 5. 从 /status?return_to=%2Fcredentials 走完整登录流程，回调自动跳回 /credentials，且登录后不隐藏顶部栏
	sessCookie, cbResp := env.completeOAuthLogin("/credentials")
	if cbResp.StatusCode != http.StatusFound || cbResp.Header.Get("Location") != "/credentials" {
		t.Fatalf("expected callback redirect back to /credentials, got %d %q", cbResp.StatusCode, cbResp.Header.Get("Location"))
	}
	authedStatusReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/status", nil)
	authedStatusReq.AddCookie(sessCookie)
	authedStatusResp, err := http.DefaultClient.Do(authedStatusReq)
	if err != nil {
		t.Fatal(err)
	}
	authedStatusHTML, _ := io.ReadAll(authedStatusResp.Body)
	authedStatusResp.Body.Close()
	if strings.Contains(string(authedStatusHTML), `<header class="public-header glass" hidden`) ||
		strings.Contains(string(authedStatusHTML), `discord-gate-centered`) {
		t.Fatalf("verified /status must NOT hide header or center main")
	}

	// 6. 关闭状态页验证后，未登录访问 /credentials 保留在 /credentials 渲染门禁，且当 ShowHeaderWhenUnauthenticated=false 时 SSR 隐藏顶部栏并居中
	ps := config.Load().PublicService
	ps.DiscordAuth.RequireOnStatusPage = config.BoolPtr(false)
	ps.DiscordAuth.ShowHeaderWhenUnauthenticated = config.BoolPtr(false)
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		t.Fatal(err)
	}
	credGateResp, err := noRedirectCli.Get(env.ts.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	credGateBytes, _ := io.ReadAll(credGateResp.Body)
	credGateResp.Body.Close()
	credGateHTML := string(credGateBytes)
	if credGateResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on /credentials when RequireOnStatusPage=false, got %d", credGateResp.StatusCode)
	}
	if !strings.Contains(credGateHTML, `<header class="public-header glass" hidden>`) ||
		!strings.Contains(credGateHTML, `<main class="discord-gate-centered">`) ||
		!strings.Contains(credGateHTML, `<form id="builder" hidden`) {
		t.Fatalf("expected SSR hidden header, centered main and hidden builder on /credentials gate")
	}
	credApp := extractJSONScriptTag(t, credGateHTML, "publicAppearance")
	if credApp["discord_auth"].(map[string]any)["show_header_when_unauthenticated"] != false {
		t.Fatalf("expected show_header_when_unauthenticated=false in /credentials appearance")
	}

	// 开启 ShowHeaderWhenUnauthenticated=true 时，恢复展示顶部栏且不居中
	ps.DiscordAuth.ShowHeaderWhenUnauthenticated = config.BoolPtr(true)
	if err := config.WriteSettings(map[string]any{"public_service": ps}); err != nil {
		t.Fatal(err)
	}
	credShowHdrResp, err := noRedirectCli.Get(env.ts.URL + "/credentials")
	if err != nil {
		t.Fatal(err)
	}
	credShowHdrBytes, _ := io.ReadAll(credShowHdrResp.Body)
	credShowHdrResp.Body.Close()
	if strings.Contains(string(credShowHdrBytes), `<header class="public-header glass" hidden`) ||
		strings.Contains(string(credShowHdrBytes), `discord-gate-centered`) {
		t.Fatalf("expected header visible when ShowHeaderWhenUnauthenticated=true")
	}
}

func TestDiscordAuth_InvalidStateSubDetailsAndLoginRateLimiter(t *testing.T) {
	env := newDiscordTestEnv(t, nil)
	baseNow := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	curNow := baseNow
	env.srv.discordAuth.nowFn = func() time.Time { return curNow }

	noRedirectCli := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// 1. 细分 invalid_state 三种审计 detail
	// (a) 缺少 code 或 state query 参数 -> missing_query_params
	rMissingParams, err := noRedirectCli.Get(env.ts.URL + "/auth/discord/callback?state=only-state")
	if err != nil {
		t.Fatal(err)
	}
	rMissingParams.Body.Close()

	// (b) 有 code 与 state，但缺少 state cookie（或空 cookie）-> missing_state_cookie
	reqNoCookie, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/callback?code=abc&state=xyz", nil)
	reqNoCookie.AddCookie(&http.Cookie{Name: discordStateCookie, Value: "   "})
	rNoCookie, err := noRedirectCli.Do(reqNoCookie)
	if err != nil {
		t.Fatal(err)
	}
	rNoCookie.Body.Close()

	// (c) 存在 state cookie 但签名损坏或 nonce 不匹配 -> state_mismatch
	stateTok, _, err := env.srv.discordAuth.issueState("/credentials", env.ts.URL+"/auth/discord/callback")
	if err != nil {
		t.Fatal(err)
	}
	reqMismatch, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/callback?code=abc&state=wrong-nonce", nil)
	reqMismatch.AddCookie(&http.Cookie{Name: discordStateCookie, Value: stateTok})
	rMismatch, err := noRedirectCli.Do(reqMismatch)
	if err != nil {
		t.Fatal(err)
	}
	rMismatch.Body.Close()

	events, err := env.store.ListDiscordAuthEvents(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var gotDetails []string
	for _, ev := range events {
		if ev.EventType == "login_denied" && ev.ReasonCode == "invalid_state" {
			gotDetails = append(gotDetails, ev.Detail)
		}
	}
	// ListDiscordAuthEvents 按倒序返回最新事件
	wantDetails := []string{"state_mismatch", "missing_state_cookie", "missing_query_params"}
	if !slices.Equal(gotDetails, wantDetails) {
		t.Fatalf("invalid_state audit details mismatch: got=%v want=%v", gotDetails, wantDetails)
	}

	// 2. 滑动窗口限流器：突发允许 8 次，第 9/10/11 次返回 429 + Retry-After + 中文提示，同 IP 窗口内仅记 1 条 rate_limited 审计事件
	env.srv.discordAuth.resetAuthRateLimiter()
	const attackerIP = "198.51.100.77"
	for i := 0; i < discordAuthRateLimitBurstMax; i++ {
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/login", nil)
		req.Header.Set("X-Real-IP", attackerIP)
		resp, err := noRedirectCli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("burst request %d should pass with 302, got %d", i+1, resp.StatusCode)
		}
	}
	// 第 9、10、11 次（含 login 与 callback）均应返回 429
	for i, path := range []string{"/auth/discord/login", "/auth/discord/callback", "/auth/discord/login"} {
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+path, nil)
		req.Header.Set("X-Real-IP", attackerIP)
		resp, err := noRedirectCli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" ||
			!strings.Contains(string(body), "请求过于频繁") {
			t.Fatalf("rate limited attempt %d (%s) mismatch: status=%d retry=%q body=%s",
				i+1, path, resp.StatusCode, resp.Header.Get("Retry-After"), string(body))
		}
	}

	// 验证窗口内仅记录了 1 条 rate_limited 审计事件
	evAfterBurst, _ := env.store.ListDiscordAuthEvents(context.Background(), 50)
	rlAuditCount := 0
	for _, ev := range evAfterBurst {
		if ev.EventType == "rate_limited" && ev.IP == attackerIP {
			rlAuditCount++
		}
	}
	if rlAuditCount != 1 {
		t.Fatalf("expected exactly 1 rate_limited audit event per window for %s, got %d", attackerIP, rlAuditCount)
	}

	// 3. 另一真实 IP 经回环反代访问不受影响
	otherReq, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/login", nil)
	otherReq.Header.Set("X-Real-IP", "198.51.100.88")
	otherResp, err := noRedirectCli.Do(otherReq)
	if err != nil {
		t.Fatal(err)
	}
	otherResp.Body.Close()
	if otherResp.StatusCode != http.StatusFound {
		t.Fatalf("other real IP should not be rate limited, got %d", otherResp.StatusCode)
	}

	// 4. 非回环直连伪造不同 X-Real-IP 无法绕过限流（直接调 handler 模拟非回环 RemoteAddr）
	env.srv.discordAuth.resetAuthRateLimiter()
	for i := 0; i < discordAuthRateLimitBurstMax; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/auth/discord/login", nil)
		r.RemoteAddr = "203.0.113.66:30000"
		r.Header.Set("X-Real-IP", fmt.Sprintf("198.51.100.%d", 200+i))
		env.srv.handleDiscordAuthLogin(w, r)
		if w.Code != http.StatusFound {
			t.Fatalf("direct non-loopback %d status=%d, want 302", i+1, w.Code)
		}
	}
	wBlocked := httptest.NewRecorder()
	rBlocked := httptest.NewRequest(http.MethodGet, "/auth/discord/login", nil)
	rBlocked.RemoteAddr = "203.0.113.66:30099"
	rBlocked.Header.Set("X-Real-IP", "198.51.100.250")
	env.srv.handleDiscordAuthLogin(wBlocked, rBlocked)
	if wBlocked.Code != http.StatusTooManyRequests {
		t.Fatalf("non-loopback spoofing X-Real-IP must still hit 429, got %d", wBlocked.Code)
	}

	// 5. 推进时钟绕过 10s 突发窗但在 1 分钟主窗口内累计达 20 次 -> 第 21 次返回 429；跨过主窗口后恢复并清理过期桶
	env.srv.discordAuth.resetAuthRateLimiter()
	const slowIP = "198.51.100.99"
	for i := 0; i < discordAuthRateLimitMax; i++ {
		// 每 5 次推进 11 秒（累计 33 秒 < 1 分钟），确保不触碰 10s 突发上限而只触碰 1 分钟 20 次上限
		if i > 0 && i%5 == 0 {
			curNow = curNow.Add(11 * time.Second)
		}
		req, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/login", nil)
		req.Header.Set("X-Real-IP", slowIP)
		resp, err := noRedirectCli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("main window request %d should pass with 302, got %d", i+1, resp.StatusCode)
		}
	}
	req21, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/login", nil)
	req21.Header.Set("X-Real-IP", slowIP)
	resp21, err := noRedirectCli.Do(req21)
	if err != nil {
		t.Fatal(err)
	}
	resp21.Body.Close()
	if resp21.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("21st request within 1m window expected 429, got %d", resp21.StatusCode)
	}

	// 推进时钟 2 分钟后，过期桶在下次请求时自动清理且旧 IP 恢复正常放行
	curNow = curNow.Add(2 * time.Minute)
	reqClean, _ := http.NewRequest(http.MethodGet, env.ts.URL+"/auth/discord/login", nil)
	reqClean.Header.Set("X-Real-IP", "198.51.100.123")
	respClean, err := noRedirectCli.Do(reqClean)
	if err != nil {
		t.Fatal(err)
	}
	respClean.Body.Close()
	if respClean.StatusCode != http.StatusFound {
		t.Fatalf("fresh IP after window expiry should pass, got %d", respClean.StatusCode)
	}
	if tracked := env.srv.discordAuth.authRateLimiter.trackedCount(); tracked != 1 {
		t.Fatalf("expected expired buckets cleaned up (only 1 active IP left), got %d", tracked)
	}
}

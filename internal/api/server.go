// Package api 提供 HTTP 路由、公开服务与管理后台接口。
package api

import (
	"context"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

type Server struct {
	status        *publicStatusCache
	viewers       *publicViewers
	nicknameSlots chan struct{}
	public        *express.PublicPool
	publicDirect  *express.PublicPool
	gemini        *GeminiHandler
	openai        *OpenAIHandler
	admin         *AdminHandler
	mw            *middleware
	update        *updateDrain
	peer          *PeerBridge
	discordAuth   *discordAuthService
	ipBlacklist   *ipBlacklistManager
	gatewayBlocks *gatewayBlockRecorder
}

func NewServer(deps ServerDeps) *Server {
	name := config.AdminPath(deps.Cfg)
	if !config.ValidAdminPath(name) {
		var err error
		name, err = config.GenerateAdminPath()
		if err != nil {
			panic("cannot generate private management path")
		}
	}
	base := "/" + name
	pubDirect := deps.PublicDirect
	if pubDirect == nil && deps.Public != nil {
		pubDirect = deps.Public.DirectPool()
	}
	deps.PublicDirect = pubDirect
	h := handler{vc: deps.VC, keys: deps.Keys, cfg: deps.Cfg, deps: deps}
	update := &updateDrain{}
	viewers := &publicViewers{}
	status := newPublicStatusCache()
	discordAuth := newDiscordAuthService(deps)
	ipBlacklist := newIPBlacklistManager(deps.Stats)
	gatewayBlocks := newGatewayBlockRecorder(deps.Stats)
	peer := newPeerBridge(base, deps.Cfg, update)
	peer.onStateChange = status.invalidate
	onSettingsSaved := func() {
		status.invalidateAll()
		discordAuth.evictAll()
	}
	return &Server{
		status:        status,
		viewers:       viewers,
		nicknameSlots: make(chan struct{}, 2),
		public:        deps.Public,
		publicDirect:  pubDirect,
		gemini:        &GeminiHandler{h},
		openai:        &OpenAIHandler{h},
		admin:         &AdminHandler{handler: h, subscriptions: newSubscriptionCoordinator(), update: update, viewers: viewers, peer: peer, discordAuth: discordAuth, ipBlacklist: ipBlacklist, gatewayBlocks: gatewayBlocks, onSettingsSaved: onSettingsSaved},
		mw:            &middleware{cfg: deps.Cfg, keys: deps.Keys, adminBase: base, gatewayBlocks: gatewayBlocks},
		update:        update,
		peer:          peer,
		discordAuth:   discordAuth,
		ipBlacklist:   ipBlacklist,
		gatewayBlocks: gatewayBlocks,
	}
}

func (s *Server) activePublicPool(ps config.EffectivePublicService) *express.PublicPool {
	if s == nil {
		return nil
	}
	if ps.Mode == "direct" {
		if s.publicDirect != nil {
			return s.publicDirect
		}
		if s.public != nil {
			return s.public.DirectPool()
		}
		return nil
	}
	return s.public
}

// ConfigurePeer 配置蓝绿槽位身份、角色与 promote/handover 回调。
func (s *Server) ConfigurePeer(opts PeerOptions) {
	if s == nil || s.peer == nil {
		return
	}
	s.peer.Configure(opts)
}

// PeerBridge 返回本实例的蓝绿内部协调器。
func (s *Server) PeerBridge() *PeerBridge {
	if s == nil {
		return nil
	}
	return s.peer
}

// EnsurePeerToken 确保共享内部对等密钥文件 config/state/.internal_peer_token 已就绪。
func (s *Server) EnsurePeerToken() (string, error) {
	if s == nil || s.peer == nil {
		return "", nil
	}
	return s.peer.EnsureToken()
}

// CancelActiveNodeTests 立即终止当前可能正在运行的手动批量测速任务（用于 handover 排干止写）。
func (s *Server) CancelActiveNodeTests() {
	if s == nil || s.admin == nil {
		return
	}
	s.admin.cancelActiveNodeTests()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.mw.isManagementPath(r.URL.Path) {
			s.handlePrivateAdmin(w, r)
			return
		}
		if match, ok := publicRaceMatchFrom(r.Context()); ok && match.private {
			s.handlePublicRace(w, r)
			return
		}
		if s.mw.cfg.PersonalGatewayEnabled() && isPersonalGatewayPath(r.URL.Path) {
			s.handlePersonalGateway(w, r)
			return
		}
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "请求路径不存在")
		writeNotFoundError(w, r)
	})
	mux.HandleFunc("/healthz", s.handleHealthz)
	mux.HandleFunc("/express/", s.handlePublicRace)
	mux.HandleFunc("/credentials", s.serveCredentialPage)
	mux.HandleFunc("/credentials.js", s.serveCredentialPage)
	mux.HandleFunc("/credentials.css", s.serveCredentialPage)
	mux.HandleFunc("/credentials-theme.js", s.serveCredentialPage)
	mux.HandleFunc("/status", s.handlePublicStatus)
	mux.HandleFunc("/status.js", s.handlePublicStatus)
	mux.HandleFunc("/status.css", s.handlePublicStatus)
	mux.HandleFunc("/status-theme.js", s.handlePublicStatus)
	mux.HandleFunc("/status/background", s.handlePublicStatus)
	mux.HandleFunc("/status/background.jpg", s.handlePublicStatus)
	mux.HandleFunc("/status/data", s.handlePublicStatus)
	mux.HandleFunc("/status/personal", s.handlePublicPersonalStatusGated)
	mux.HandleFunc("/auth/discord/login", s.handleDiscordAuthLogin)
	mux.HandleFunc("/auth/discord/callback", s.handleDiscordAuthCallback)
	mux.HandleFunc("/auth/discord/logout", s.handleDiscordAuthLogout)
	mux.HandleFunc("/auth/discord/me", s.handleDiscordAuthMe)
	mux.HandleFunc("/auth/discord/rotate-pass", s.handleDiscordAuthRotatePass)

	chain := s.mw.withRecover(s.mw.withCORS(s.mw.withConcurrencyLimit(s.mw.withMetrics(s.mw.withBodyLimit(mux)))))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 在路由分发前校验规范化路径，拒绝含路径穿越或多余斜杠的请求。
		clean := path.Clean(r.URL.Path)
		expected := strings.TrimSuffix(r.URL.Path, "/")
		if expected == "" {
			expected = "/"
		}
		if clean != expected {
			s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "请求路径格式无效")
			writeNotFoundError(w, r)
			return
		}
		ps := s.mw.cfg.PublicService()
		if r.URL.Path == "/healthz" {
			chain.ServeHTTP(w, r)
			return
		}
		clientIP := requestClientIP(r)
		if clientIP != "" {
			r = r.WithContext(withRequestClientIP(r.Context(), clientIP))
		}
		// 入口最外层 IP 黑名单检查：/healthz、内部蓝绿对等路径、管理后台路径绝对豁免防自锁。
		if !s.isIPBlacklistExemptPath(r.URL.Path) && s.ipBlacklist != nil && clientIP != "" {
			if target, blocked := s.ipBlacklist.CheckAndRecord(clientIP); blocked {
				s.recordGatewayBlock(r, db.GatewayBlockCatIPBlacklist, "ip_blocked", http.StatusForbidden, ipBlacklistBlockSummary(target))
				writeIPBlockedResponse(w, r)
				return
			}
		}
		if r.URL.Path == "/" {
			if ps.RootRedirectToStatus && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
				http.Redirect(w, r, "/status", http.StatusFound)
				return
			}
			s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "根路径未开放")
			writeNotFoundError(w, r)
			return
		}
		parts, private := s.publicRacePath(r.URL.Path)
		if parts != nil {
			if !private && !ps.Enabled {
				s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "公共服务未启用")
				writeNotFoundError(w, r)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), publicRaceMatchKey{}, publicRaceMatch{parts: parts, private: private}))
			chain.ServeHTTP(w, r)
			return
		}
		if s.mw.isManagementPath(r.URL.Path) {
			chain.ServeHTTP(w, r)
			return
		}
		if isCredentialPage(r.URL.Path) {
			if r.URL.Path == "/credentials" && r.Method == http.MethodPost {
				if !ps.NicknameBindingEnabled {
					s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "昵称绑定功能未启用")
					writeNotFoundError(w, r)
					return
				}
			} else if !ps.CredentialsPageEnabled {
				s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "凭据生成页未启用")
				writeNotFoundError(w, r)
				return
			}
			chain.ServeHTTP(w, r)
			return
		}
		if isPublicStatusPath(r.URL.Path) {
			switch r.URL.Path {
			case "/status/background", "/status/background.jpg":
				if !ps.StatusPageEnabled && !ps.CredentialsPageEnabled {
					s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "状态页背景未启用")
					writeNotFoundError(w, r)
					return
				}
			case "/status/personal":
				if !ps.PersonalStatsEnabled {
					s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "个人统计未启用")
					writeNotFoundError(w, r)
					return
				}
			default:
				if !ps.StatusPageEnabled {
					s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "状态页未启用")
					writeNotFoundError(w, r)
					return
				}
			}
			chain.ServeHTTP(w, r)
			return
		}
		if isDiscordAuthPath(r.URL.Path) {
			if !ps.Enabled {
				s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "公共服务未启用")
				writeNotFoundError(w, r)
				return
			}
			chain.ServeHTTP(w, r)
			return
		}
		if s.mw.cfg.PersonalGatewayEnabled() && isPersonalGatewayPath(r.URL.Path) {
			chain.ServeHTTP(w, r)
			return
		}
		// 外部探测与查额度路径拦截（仅在全部合法白名单路径放行之后执行，绝不触达上游）。
		if probe := matchProbePath(r.URL.Path, s.mw.cfg.ExpressSettings().PrivatePath); probe.Matched {
			s.recordGatewayBlock(r, db.GatewayBlockCatProbe, "probe_blocked", http.StatusForbidden, probeBlockSummary(probe))
			writeProbeBlockedResponse(w, r, probe)
			return
		}
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "请求路径不存在")
		writeNotFoundError(w, r)
	})
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "健康检查仅允许 GET/HEAD")
		writeMethodNotAllowedError(w, errorProtoGemini, "GET, HEAD")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data: blob: https:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; object-src 'none'; base-uri 'self'")
	if strings.HasSuffix(r.URL.Path, "/") {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/assets/")
	cleanRel := path.Clean("/" + rel)
	cleanRel = strings.TrimPrefix(cleanRel, "/")
	if cleanRel == "" || cleanRel == "." || strings.Contains(cleanRel, "..") {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	assetsDir := filepath.Join(filepath.Dir(s.mw.cfg.ConfigDir()), "assets")
	target := filepath.Join(assetsDir, filepath.FromSlash(cleanRel))
	absDir, err1 := filepath.Abs(assetsDir)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil || (absTarget != absDir && !strings.HasPrefix(absTarget, absDir+string(os.PathSeparator))) {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	info, err := os.Stat(absTarget)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}
	http.ServeFile(w, r, absTarget)
}

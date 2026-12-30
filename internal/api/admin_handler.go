package api

import (
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/admin"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

type adminRouteHandler func(*AdminHandler, http.ResponseWriter, *http.Request)

type adminRoute struct {
	methods map[string]adminRouteHandler
	any     adminRouteHandler // 由 handler 自行校验方法
	task    string            // 非空时需经 rejectNonActiveTask 守卫
}

func routeGET(fn adminRouteHandler) adminRoute {
	return adminRoute{methods: map[string]adminRouteHandler{http.MethodGet: fn}}
}

func routePOST(fn adminRouteHandler) adminRoute {
	return adminRoute{methods: map[string]adminRouteHandler{http.MethodPost: fn}}
}

func routeActivePOST(task string, fn adminRouteHandler) adminRoute {
	return adminRoute{methods: map[string]adminRouteHandler{http.MethodPost: fn}, task: task}
}

func routeMethods(fn adminRouteHandler, methods ...string) adminRoute {
	m := make(map[string]adminRouteHandler, len(methods))
	for _, method := range methods {
		m[method] = fn
	}
	return adminRoute{methods: m}
}

//nolint:gochecknoglobals // 管理端 API 路由表
var adminRoutes = map[string]adminRoute{
	// 出口节点与批量测速
	"/nodes":                {methods: map[string]adminRouteHandler{http.MethodGet: (*AdminHandler).adminGetNodes, http.MethodDelete: (*AdminHandler).adminDeleteNode}},
	"/nodes/test":           routePOST((*AdminHandler).adminTestNode),
	"/nodes/enable":         routePOST((*AdminHandler).adminEnableNode),
	"/nodes/test-all":       routePOST((*AdminHandler).adminTestAll),
	"/nodes/test-progress":  routeGET((*AdminHandler).adminGetTestProgress),
	"/nodes/test-pause":     routePOST((*AdminHandler).adminTestPause),
	"/nodes/test-resume":    routePOST((*AdminHandler).adminTestResume),
	"/nodes/test-terminate": routePOST((*AdminHandler).adminTestTerminate),
	"/nodes/deduplicate":    routePOST((*AdminHandler).adminDedupNodes),
	"/nodes/disabled":       routeMethods((*AdminHandler).adminDeleteDisabledNodes, http.MethodDelete, http.MethodPost),
	"/nodes/import":         routePOST((*AdminHandler).adminImportNodes),
	"/nodes/batch-disable":  routePOST((*AdminHandler).adminBatchDisableNodes),
	"/nodes/batch-enable":   routePOST((*AdminHandler).adminBatchEnableNodes),
	"/nodes/batch-delete":   routePOST((*AdminHandler).adminBatchDeleteNodes),
	"/nodes/stats":          routeGET((*AdminHandler).adminGetNodesStatsByURI),
	"/nodes/sort":           routePOST((*AdminHandler).adminSortNodesByLatency),
	"/nodes/lock":           routePOST((*AdminHandler).adminLockNodes),
	"/nodes/lock-healthy":   routePOST((*AdminHandler).adminLockHealthyNodes),
	"/nodes/unlock-all":     routePOST((*AdminHandler).adminUnlockAllNodes),
	// 订阅源管理
	"/subscriptions":                {any: (*AdminHandler).adminSubscriptions},
	"/subscriptions/run":            routeActivePOST("订阅刷新任务", (*AdminHandler).adminRunSubscriptions),
	"/subscriptions/reset-failures": {any: (*AdminHandler).adminResetProbeCounts},
	// 前置代理池
	"/proxy-nodes":                 routeGET((*AdminHandler).adminGetProxyNodes),
	"/proxy-nodes/import":          routePOST((*AdminHandler).adminImportProxyNode),
	"/proxy-nodes/import-batch":    routePOST((*AdminHandler).adminImportProxyNodesBatch),
	"/proxy-nodes/toggle":          routePOST((*AdminHandler).adminToggleProxyNodes),
	"/proxy-nodes/batch-delete":    routePOST((*AdminHandler).adminBatchDeleteProxyNodes),
	"/proxy-nodes/delete-disabled": routeMethods((*AdminHandler).adminDeleteDisabledProxyNodes, http.MethodPost, http.MethodDelete),
	"/proxy-nodes/dedup":           routePOST((*AdminHandler).adminDedupProxyNodes),
	"/proxy-nodes/test":            routeActivePOST("前置代理探测任务", (*AdminHandler).adminTestProxyNode),
	"/proxy-nodes/lock":            routePOST((*AdminHandler).adminLockProxyNodes),
	"/proxy-nodes/unlock-all":      routePOST((*AdminHandler).adminUnlockAllProxyNodes),
	// 外观背景与会话
	"/upload-bg": {any: (*AdminHandler).adminUploadBg},
	"/delete-bg": {any: (*AdminHandler).adminDeleteBg},
	"/list-bgs":  routeGET((*AdminHandler).adminListBgs),
	"/logout":    routePOST((*AdminHandler).adminLogout),
	"/password":  routePOST((*AdminHandler).adminChangePassword),
	// 配置、汇率、指纹与模型
	"/exchange-rate/refresh":     routeActivePOST("汇率刷新任务", (*AdminHandler).adminRefreshExchange),
	"/settings":                  {methods: map[string]adminRouteHandler{http.MethodGet: (*AdminHandler).adminGetSettings, http.MethodPut: (*AdminHandler).adminPutSettings}},
	"/public-service/rotate-key": routePOST((*AdminHandler).adminRotatePublicServiceKey),
	// Discord 社区身份验证管理
	"/discord-auth/users":                routeGET((*AdminHandler).adminDiscordAuthUsers),
	"/discord-auth/users/revoke":         routePOST((*AdminHandler).adminDiscordAuthRevokeUser),
	"/discord-auth/users/ban":            routePOST((*AdminHandler).adminDiscordAuthBanUser),
	"/discord-auth/users/note":           routePOST((*AdminHandler).adminDiscordAuthSetNote),
	"/discord-auth/users/reset-projects": routePOST((*AdminHandler).adminDiscordAuthResetProjects),
	"/discord-auth/users/refresh":        routePOST((*AdminHandler).adminDiscordAuthRefreshUser),
	"/discord-auth/users/refresh-all":    routePOST((*AdminHandler).adminDiscordAuthRefreshAll),
	"/discord-auth/revoke-all":           routePOST((*AdminHandler).adminDiscordAuthRevokeAll),
	"/discord-auth/apply-pass-ttl":       routePOST((*AdminHandler).adminDiscordAuthApplyPassTTL),
	"/discord-auth/events":               routeGET((*AdminHandler).adminDiscordAuthEvents),
	"/discord-auth/check":                routePOST((*AdminHandler).adminDiscordAuthCheck),
	"/fingerprint":                       routeGET((*AdminHandler).adminGetFingerprint),
	"/fingerprint/verify":        routePOST((*AdminHandler).adminVerifyFingerprint),
	"/keys":                      {methods: map[string]adminRouteHandler{http.MethodGet: (*AdminHandler).adminGetKeys, http.MethodPost: (*AdminHandler).adminAddKey}},
	"/models":                    {methods: map[string]adminRouteHandler{http.MethodGet: (*AdminHandler).adminGetModels, http.MethodPut: (*AdminHandler).adminPutModels}},
	// 统计、在途请求与更新排干
	"/stats":                 routeGET((*AdminHandler).adminGetStats),
	"/stats/live":            routeGET((*AdminHandler).adminGetLiveOverview),
	"/stats/run/reset":       routePOST((*AdminHandler).adminResetRun),
	"/stats/reset":           routePOST((*AdminHandler).adminResetStats),
	"/stats/history":         routeGET((*AdminHandler).adminGetStatsHistory),
	"/stats/active":          routeGET((*AdminHandler).adminGetMergedActiveRequests),
	"/stats/records":         routeGET((*AdminHandler).adminGetHistoryRecords),
	"/records/trace":         routeGET((*AdminHandler).adminTraceRecord),
	"/stats/nodes":           routeGET((*AdminHandler).adminGetNodeStats),
	"/stats/racing":          routeGET((*AdminHandler).adminGetRacingStats),
	"/stats/racing/reset":    routePOST((*AdminHandler).adminResetRacingStats),
	"/requests/stop":         routePOST((*AdminHandler).adminStopRequest),
	"/requests/update-drain": {any: (*AdminHandler).adminUpdateDrain},
	// IP 黑名单运维管理
	"/ip-blacklist": {methods: map[string]adminRouteHandler{
		http.MethodGet:    (*AdminHandler).adminGetIPBlacklist,
		http.MethodPost:   (*AdminHandler).adminAddIPBlacklist,
		http.MethodDelete: (*AdminHandler).adminDeleteIPBlacklist,
	}},
	// 门外未鉴权拦截记录
	"/gateway-blocks": {methods: map[string]adminRouteHandler{
		http.MethodGet:    (*AdminHandler).adminGetGatewayBlocks,
		http.MethodDelete: (*AdminHandler).adminClearGatewayBlocks,
	}},
	// HTTP 日志与运行日志
	"/http-log":                              routeGET((*AdminHandler).adminGetHTTPLog),
	"/http-log/detail":                       routeGET((*AdminHandler).adminGetHTTPLogDetail),
	"/http-log/reset":                        routePOST((*AdminHandler).adminResetHTTPLog),
	"/http-log/export":                       routeGET((*AdminHandler).adminExportHTTPLog),
	"/http-log/import":                       routePOST((*AdminHandler).adminImportHTTPLog),
	"/http-logs/prune-oversized-diagnostics": routePOST((*AdminHandler).adminPruneOversizedDiagnostics),
	"/log":                                   routeGET((*AdminHandler).adminGetLog),
	"/log/reset":                             routePOST((*AdminHandler).adminClearLog),
}

type AdminHandler struct {
	handler
	nodeStats       nodeStatsCache
	subscriptions   *subscriptionCoordinator
	update          *updateDrain
	viewers         *publicViewers
	peer            *PeerBridge
	discordAuth     *discordAuthService
	ipBlacklist     *ipBlacklistManager
	gatewayBlocks   *gatewayBlockRecorder
	onSettingsSaved func()
}

// adminLogSkipPath 列出高频轮询的管理接口路径，跳过请求行日志以减少刷屏。
var adminLogSkipPath = map[string]bool{ //nolint:gochecknoglobals // 跳过日志打印的路径集合
	"/stats/active":          true,
	"/stats/live":            true,
	"/express/status":        true,
	"/requests/update-drain": true,
	"/internal/peer/health":  true,
	"/internal/peer/state":   true,
}

// adminAPILogEnabled 返回管理接口请求日志开关状态。
func (adm *AdminHandler) adminAPILogEnabled() bool {
	return adm.deps.Cfg != nil && adm.deps.Cfg.AdminAPILogEnabled()
}

func (adm *AdminHandler) handleAdminAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/admin")
	if !adminLogSkipPath[path] && adm.adminAPILogEnabled() {
		log.Printf("[Server] [AdminAPI] 收到请求: %s %s", r.Method, path)
	}

	if strings.HasPrefix(path, "/internal/peer/") {
		adm.handleInternalPeer(w, r, path)
		return
	}

	if !checkAdminSameOrigin(r) {
		writeJSON(w, http.StatusForbidden, adminErr("拒绝跨站写请求"))
		return
	}

	if path == "/login" {
		adm.adminLogin(w, r)
		return
	}
	if path == "/check-auth" {
		adm.adminCheckAuth(w, r)
		return
	}

	if !requireAdmin(r) {
		adm.adminUnauthorized(w)
		return
	}

	if strings.HasPrefix(path, "/keys/") {
		adm.adminDeleteKey(w, r, strings.TrimPrefix(path, "/keys/"))
		return
	}
	if strings.HasPrefix(path, "/express/") {
		adm.adminExpress(w, r, path)
		return
	}

	route, ok := adminRoutes[path]
	if !ok {
		writeJSON(w, http.StatusNotFound, adminErr("接口不存在"))
		return
	}
	fn := route.any
	if fn == nil {
		fn = route.methods[r.Method]
	}
	if fn == nil {
		adm.adminMethodNotAllowed(w)
		return
	}
	if route.task != "" && adm.rejectNonActiveTask(w, route.task) {
		return
	}
	fn(adm, w, r)
}

func (adm *AdminHandler) handleAdminPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/admin" {
		http.Redirect(w, r, "/admin/", http.StatusFound)
		return
	}
	if r.URL.Path == "/admin/background" || r.URL.Path == "/admin/background.jpg" {
		serveBackgroundRequest(w, r, adm.cfg, r.URL.Path == "/admin/background.jpg" && r.URL.RawQuery != "")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/admin/")
	if name == "" {
		name = "admin.html"
	}
	data, err := fs.ReadFile(admin.Assets, "assets/"+name)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
		return
	}
	data = rewriteAdminAsset(data, r)
	if name == "admin.html" {
		prefix := adminBaseFrom(r)
		if prefix == "" {
			prefix = "/admin"
		}
		data = injectPageThemeStyleFor(data, adm.cfg, prefix)
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; connect-src 'self'; font-src 'self' data:; frame-ancestors 'none'; object-src 'none'; base-uri 'self'")
	w.Header().Set("Content-Type", contentTypeFor(name))
	// HTML/JS/CSS 禁止缓存，确保版本更新后浏览器加载最新前端资源。
	if strings.HasSuffix(name, ".html") || strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".css") {
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	_, _ = w.Write(data)
}

func contentTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".jpg"), strings.HasSuffix(name, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	case strings.HasSuffix(name, ".gif"):
		return "image/gif"
	case strings.HasSuffix(name, ".webp"):
		return "image/webp"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func (adm *AdminHandler) adminUploadBg(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBackgroundMultipartBytes)
	err := r.ParseMultipartForm(maxBackgroundMultipartBytes)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("解析上传文件失败或文件超过大小限制"))
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("缺少上传文件字段"))
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxBackgroundFileBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("读取上传文件失败"))
		return
	}
	ext, err := detectAndValidateBackgroundImage(data)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr(err.Error()))
		return
	}

	assetsDir := filepath.Join(filepath.Dir(adm.cfg.ConfigDir()), "assets")
	_ = os.MkdirAll(assetsDir, 0o755)

	filename := fmt.Sprintf("background%d%s", time.Now().UnixMilli(), ext)
	targetPath := filepath.Join(assetsDir, filename)

	if err = os.WriteFile(targetPath, data, 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存背景图片失败"))
		return
	}

	bgURL := "url('/assets/" + filename + "')"
	err = config.WriteSettings(map[string]any{"background_image": bgURL})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存背景配置失败"))
		return
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "url": bgURL})
}

func isManagedBackgroundFilename(name string) bool {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return false
	}
	if !strings.HasPrefix(name, "background") {
		return false
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") ||
		strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".gif") || strings.HasSuffix(lower, ".webp")
}

func (adm *AdminHandler) adminDeleteBg(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		adm.adminMethodNotAllowed(w)
		return
	}
	var body struct {
		Filename string `json:"filename"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	if body.Filename == "" || strings.Contains(body.Filename, "/") || strings.Contains(body.Filename, "\\") {
		writeJSON(w, http.StatusBadRequest, adminErr("文件名无效"))
		return
	}
	if !isManagedBackgroundFilename(body.Filename) {
		writeJSON(w, http.StatusForbidden, adminErr("无权删除该文件"))
		return
	}

	assetsDir := filepath.Join(filepath.Dir(adm.cfg.ConfigDir()), "assets")
	targetPath := filepath.Join(assetsDir, body.Filename)
	if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
		writeJSON(w, http.StatusInternalServerError, adminErr("删除文件失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminListBgs(w http.ResponseWriter, _ *http.Request) {
	assetsDir := filepath.Join(filepath.Dir(adm.cfg.ConfigDir()), "assets")
	files, err := os.ReadDir(assetsDir)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "files": []string{}})
		return
	}

	var bgs []string
	for _, f := range files {
		if !f.IsDir() && isManagedBackgroundFilename(f.Name()) {
			bgs = append(bgs, f.Name())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "files": bgs})
}

// logFilePath 返回运行日志文件路径（当 adm.deps.Log 未注入时的回退）：
// 优先使用配置目录同级 logs/gpp-YYYY-MM-DD.log（按统一配置时区当日日期），
// 不存在时依次回退至工作目录 logs/gpp-YYYY-MM-DD.log 与历史遗留 logs_latest.log。
func (adm *AdminHandler) logFilePath() string {
	todayName := fmt.Sprintf("gpp-%s.log", tz.Now().Format("2006-01-02"))
	if adm.cfg != nil && strings.TrimSpace(adm.cfg.ConfigDir()) != "" {
		baseDir := filepath.Join(filepath.Dir(adm.cfg.ConfigDir()), "logs")
		dailyPath := filepath.Join(baseDir, todayName)
		if _, err := os.Stat(dailyPath); err == nil {
			return dailyPath
		}
		legacyPath := filepath.Join(baseDir, "logs_latest.log")
		if _, err := os.Stat(legacyPath); err == nil {
			return legacyPath
		}
		relDaily := filepath.Join("logs", todayName)
		if _, err := os.Stat(relDaily); err == nil {
			return relDaily
		}
		relLegacy := filepath.Join("logs", "logs_latest.log")
		if _, err := os.Stat(relLegacy); err == nil {
			return relLegacy
		}
		return dailyPath
	}
	relDaily := filepath.Join("logs", todayName)
	if _, err := os.Stat(relDaily); err == nil {
		return relDaily
	}
	relLegacy := filepath.Join("logs", "logs_latest.log")
	if _, err := os.Stat(relLegacy); err == nil {
		return relLegacy
	}
	return relDaily
}

func (adm *AdminHandler) adminGetLog(w http.ResponseWriter, _ *http.Request) {
	if tailer, ok := adm.deps.Log.(interface {
		TailLines(maxLines int, maxBytes int64) (string, error)
	}); ok {
		content, err := tailer.TailLines(200, 128<<10)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, adminErr("读取日志文件失败"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": content})
		return
	}

	logPath := adm.logFilePath()
	f, err := os.Open(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": ""})
			return
		}
		writeJSON(w, http.StatusInternalServerError, adminErr("读取日志文件失败"))
		return
	}
	defer func() { _ = f.Close() }()

	const maxTailBytes = 128 << 10
	if st, statErr := f.Stat(); statErr == nil && st.Size() > maxTailBytes {
		_, _ = f.Seek(st.Size()-maxTailBytes, io.SeekStart)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTailBytes))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("读取日志文件失败"))
		return
	}

	lines := strings.Split(string(data), "\n")
	if len(data) == maxTailBytes && len(lines) > 1 {
		lines = lines[1:]
	}
	validLines := make([]string, 0, min(len(lines), 200))
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			validLines = append(validLines, strings.TrimRight(l, "\r"))
		}
	}
	if len(validLines) > 200 {
		validLines = validLines[len(validLines)-200:]
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "content": strings.Join(validLines, "\n")})
}

// adminClearLog 清空运行日志：优先通过注入的日志器加锁截断，未注入时直接截断日志文件。
func (adm *AdminHandler) adminClearLog(w http.ResponseWriter, _ *http.Request) {
	if adm.deps.Log != nil {
		if err := adm.deps.Log.Clear(); err != nil {
			writeJSON(w, http.StatusInternalServerError, adminErr("清空日志失败: "+err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if err := os.Truncate(adm.logFilePath(), 0); err != nil && !os.IsNotExist(err) {
		writeJSON(w, http.StatusInternalServerError, adminErr("清空日志失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

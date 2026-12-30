package api

import (
	"log"
	"net/http"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
)

type probeMatch struct {
	Matched  bool
	Category string
	Protocol errorProtocol
}

// matchProbePath 识别外部探测与查额度路径（覆盖根路径、/takeover-mode/、/express/* 与私用入口变体）。
// 调用前应已排除全部合法白名单路径（/healthz、管理路径、/status*、/credentials*、/auth/discord/*、合法模型与生成端点）。
func matchProbePath(rawPath, privatePath string) probeMatch {
	sub := stripProbeMountPrefixes(rawPath, privatePath)
	if sub == "" || sub == "/" {
		return probeMatch{}
	}
	trimmed := strings.TrimRight(sub, "/")
	if trimmed == "" {
		return probeMatch{}
	}

	if isOpenAIProbeSubpath(trimmed) {
		return probeMatch{
			Matched:  true,
			Category: "openai_billing_or_account_probe",
			Protocol: errorProtoOpenAI,
		}
	}
	if isGoogleMetadataProbeSubpath(trimmed) {
		return probeMatch{
			Matched:  true,
			Category: "google_metadata_probe",
			Protocol: errorProtoGemini,
		}
	}
	return probeMatch{}
}

// stripProbeMountPrefixes 剥离 /takeover-mode/、/express/{yes|no}/、/{privatePath}/ 及公开策略中间段，返回小写规范子路径。
func stripProbeMountPrefixes(rawPath, privatePath string) string {
	p := strings.ToLower(normalizePublicAPIPath(strings.TrimSpace(rawPath)))
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}

	priv := strings.ToLower(strings.Trim(strings.TrimSpace(privatePath), "/"))
	inExpressScope := false

	for {
		before := p
		if strings.HasPrefix(p, personalTakeoverPrefix) {
			p = "/" + p[len(personalTakeoverPrefix):]
			continue
		}
		if p == "/takeover-mode" {
			return "/"
		}
		if strings.HasPrefix(p, "/express/yes/") {
			p = "/" + strings.TrimPrefix(p, "/express/yes/")
			inExpressScope = true
			continue
		}
		if strings.HasPrefix(p, "/express/no/") {
			p = "/" + strings.TrimPrefix(p, "/express/no/")
			inExpressScope = true
			continue
		}
		if strings.HasPrefix(p, "/express/") {
			p = "/" + strings.TrimPrefix(p, "/express/")
			inExpressScope = true
			continue
		}
		if priv != "" {
			for _, prefix := range []string{"/" + priv + "/yes/", "/" + priv + "/no/", "/" + priv + "/"} {
				if strings.HasPrefix(p, prefix) {
					p = "/" + strings.TrimPrefix(p, prefix)
					inExpressScope = true
					break
				}
			}
		}
		if p == before {
			break
		}
	}

	if inExpressScope {
		// 跳过挂在 /express/* 下的策略段（如 priority-yes / priority-no / cs30 / takeover-mode / 思考等级）。
		for {
			rest := strings.TrimPrefix(p, "/")
			seg, after, hasSlash := strings.Cut(rest, "/")
			if !hasSlash || seg == "" {
				break
			}
			if isExpressModifierSegment(seg) {
				p = "/" + after
				continue
			}
			break
		}
	}
	return normalizePublicAPIPath(p)
}

func isExpressModifierSegment(seg string) bool {
	switch seg {
	case "yes", "no", "priority-yes", "priority-no", "takeover-mode":
		return true
	}
	if _, ok := parsePublicQueueTimeout(seg); ok {
		return true
	}
	if parsePublicThinking(seg) != "" {
		return true
	}
	return false
}

func matchPathPrefixOrExact(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

func isOpenAIProbeSubpath(p string) bool {
	// /dashboard/*
	if matchPathPrefixOrExact(p, "/dashboard") {
		return true
	}
	// /v1/... 查额度、组织、密钥、用户信息探测
	exactOrTree := []string{
		"/v1/dashboard",
		"/v1/billing",
		"/billing",
		"/v1/usage",
		"/usage",
		"/v1/credits",
		"/credits",
		"/v1/me",
		"/v1/organization",
		"/organization",
		"/v1/subscription",
		"/v1/user",
		"/v1/users",
	}
	for _, prefix := range exactOrTree {
		if matchPathPrefixOrExact(p, prefix) {
			return true
		}
	}
	// /v1/api_keys*、/v1/api-keys*、/v1/token*
	for _, prefix := range []string{"/v1/api_keys", "/v1/api-keys", "/v1/token"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func isGoogleMetadataProbeSubpath(p string) bool {
	// 先剥离可选 Google/Vertex API 版本前缀。
	candidates := []string{p}
	for _, ver := range []string{"/v1beta1/", "/v1beta/", "/v1alpha/", "/v1/"} {
		if strings.HasPrefix(p, ver) {
			candidates = append(candidates, "/"+strings.TrimPrefix(p, ver))
		}
	}

	metaRoots := []string{
		"/projects",
		"/quotas",
		"/quota",
		"/operations",
		"/locations",
		"/tunedmodels",
		"/cachedcontents",
		"/files",
		"/batches",
		"/corpora",
		"/endpoints",
	}
	for _, cand := range candidates {
		for _, root := range metaRoots {
			if matchPathPrefixOrExact(cand, root) {
				return true
			}
			// 兼容如 /v1beta/tunedModels:list、/v1/batches:cancel 等带冒号动作变体
			if strings.HasPrefix(cand, root+":") {
				return true
			}
		}
	}

	// 检查非白名单子路径中携带的元数据资源段（如 /v1beta/models/xxx/operations 或 /v1/models/xxx/quotas）。
	for seg := range strings.SplitSeq(strings.Trim(p, "/"), "/") {
		base, _, _ := strings.Cut(seg, ":")
		switch base {
		case "projects", "quotas", "quota", "operations", "locations", "tunedmodels", "cachedcontents", "files", "batches":
			return true
		}
	}
	return false
}

func probeBlockSummary(match probeMatch) string {
	switch match.Category {
	case "openai_billing_or_account_probe":
		return "拦截 OpenAI/中继账户与额度探测请求"
	case "google_metadata_probe":
		return "拦截 Google/Vertex 元数据探测请求"
	default:
		if match.Category != "" {
			return "拦截外部探测请求 (" + match.Category + ")"
		}
		return "拦截外部探测请求"
	}
}

func sanitizeProbeLogPath(rawPath string) string {
	cleaned := sanitizeOutboundErrorText(rawPath, true)
	cleaned = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, cleaned)
	return truncateRunes(cleaned, 180)
}

// writeProbeBlockedResponse 拦截外部探测/查额度路径：绝不触达上游，返回统一 HTTP 403 三段式错误并记录轻量脱敏安全日志。
func writeProbeBlockedResponse(w http.ResponseWriter, r *http.Request, match probeMatch) {
	ip := ""
	if r != nil {
		ip = clientIPFromContext(r.Context())
		if ip == "" {
			ip = requestClientIP(r)
		}
	}
	if ip == "" {
		ip = "unknown"
	}
	method := ""
	pathLog := ""
	if r != nil {
		method = r.Method
		if r.URL != nil {
			pathLog = sanitizeProbeLogPath(r.URL.Path)
		}
	}
	log.Printf("[Security] probe blocked category=%s method=%s ip=%s path=%s", match.Category, method, ip, pathLog)

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	spec := proxyError{
		HTTPStatus:   http.StatusForbidden,
		ErrorCode:    "probe_blocked",
		OpenAIType:   transform.OpenAIErrTypePermission,
		GeminiStatus: vertex.StatusPermissionDenied,
		Translation:  "该端点不允许访问，本代理仅开放受支持的对话生成与模型查询接口",
		Suggestion:   "请停止访问账户、额度或元数据探测路径，仅调用受支持的模型与生成端点",
	}
	applyCommonErrorHeaders(w, spec, false)
	if match.Protocol == errorProtoOpenAI {
		_ = writeJSON(w, http.StatusForbidden, spec.openAIPayload())
		return
	}
	_ = writeJSON(w, http.StatusForbidden, spec.geminiPayload())
}

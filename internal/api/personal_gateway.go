package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

const personalTakeoverPrefix = "/takeover-mode/"

// stripPersonalTakeoverPrefix 剥离个人服务路径的 /takeover-mode/ 前缀并返回是否命中接管模式。
func stripPersonalTakeoverPrefix(p string) (string, bool) {
	if len(p) >= len(personalTakeoverPrefix) && strings.EqualFold(p[:len(personalTakeoverPrefix)], personalTakeoverPrefix) {
		return "/" + p[len(personalTakeoverPrefix):], true
	}
	return p, false
}

var personalModelListPaths = map[string]bool{
	"/v1/models":                        true,
	"/v1beta/models":                    true,
	"/v1beta1/models":                   true,
	"/v1alpha/models":                   true,
	"/v1/publishers/google/models":      true,
	"/v1beta1/publishers/google/models": true,
}

var personalModelSubtreePrefixes = []string{
	"/v1/models/",
	"/v1beta/models/",
	"/v1beta1/models/",
	"/v1alpha/models/",
	"/v1/publishers/google/models/",
	"/v1beta1/publishers/google/models/",
}

// isPersonalGatewayPath 判定路径是否属于个人服务标准代理端点（支持 /takeover-mode/... 前缀）。
func isPersonalGatewayPath(p string) bool {
	inner, _ := stripPersonalTakeoverPrefix(p)
	p = normalizePublicAPIPath(inner)
	if p == "/v1/chat/completions" || personalModelListPaths[p] {
		return true
	}
	for _, prefix := range personalModelSubtreePrefixes {
		if strings.HasPrefix(p, prefix) && len(p) > len(prefix) {
			rest := strings.TrimPrefix(p, prefix)
			if !strings.Contains(rest, "/") {
				return true
			}
		}
	}
	return false
}

// preparePersonalModel 为个人服务代理校验模型变体能力边界并准备 -搜索 / -抗截断与搜索 上下文。
// 个人服务绝不挂载 vertex.WithPublicAccounts，始终经个人项目池账号组出站。
func preparePersonalModel(ctx context.Context, model string, cfg config.ConfigProvider) (context.Context, error) {
	resolved := transform.ResolveModel(model, cfg)
	if err := validateResolvedModelVariants(resolved, true); err != nil {
		return ctx, err
	}
	if resolved.IsSearch {
		ctx = context.WithValue(ctx, publicSearchKey{}, resolved)
	}
	return ctx, nil
}

// stripInboundAuth 克隆请求并剥离入站鉴权头与 ?key= 参数，防止凭据流入下游或日志。
func stripInboundAuth(r *http.Request) *http.Request {
	cloned := r.Clone(r.Context())
	q := cloned.URL.Query()
	q.Del("key")
	cloned.URL.RawQuery = q.Encode()
	cloned.RequestURI = cloned.URL.RequestURI()
	cloned.Header.Del("Authorization")
	cloned.Header.Del("X-Goog-Api-Key")
	return cloned
}

func hasPublicCredentialArtifactPrefix(key string) bool {
	return strings.HasPrefix(key, credentialBundlePrefix) ||
		strings.HasPrefix(key, legacyCredentialBundlePrefix) ||
		strings.HasPrefix(key, config.PublicServicePubPrefix) ||
		strings.HasPrefix(key, config.PublicServicePrivPrefix)
}

func writePersonalScopeForbiddenError(w http.ResponseWriter, r *http.Request, msg string) {
	proto := errorProtoGemini
	if r != nil && r.URL != nil {
		proto = errorProtocolForPath(normalizePublicAPIPath(r.URL.Path))
	}
	writeStructuredLocalError(
		w, r, proto, http.StatusForbidden, "insufficient_key_scope", "",
		msg, "请改用有效的个人服务密钥，或切换到对应的公共服务入口", 0, false,
	)
}

func (s *Server) handlePersonalGateway(w http.ResponseWriter, r *http.Request) {
	if !s.mw.cfg.PersonalGatewayEnabled() {
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "个人服务入口未启用")
		writeNotFoundError(w, r)
		return
	}

	reqPath, takeover := stripPersonalTakeoverPrefix(r.URL.Path)
	reqPath = normalizePublicAPIPath(reqPath)

	proto := errorProtocolForPath(reqPath)
	isGenerate := false
	isStream := false
	modelHint := ""
	if reqPath == "/v1/chat/completions" {
		isGenerate = r.Method == http.MethodPost
	} else {
		for _, prefix := range personalModelSubtreePrefixes {
			if strings.HasPrefix(reqPath, prefix) {
				rest := strings.TrimPrefix(reqPath, prefix)
				if !strings.Contains(rest, "/") {
					if idx := strings.LastIndex(rest, ":"); idx != -1 {
						modelHint = rest[:idx]
						method := rest[idx+1:]
						if method == "generateContent" || method == "streamGenerateContent" {
							isGenerate = r.Method == http.MethodPost
							isStream = method == "streamGenerateContent"
						}
					}
				}
				break
			}
		}
	}

	baseCtx := r.Context()
	if vertex.RequestIDFromContext(baseCtx) == "" {
		reqID := reqID24()
		if w.Header().Get("X-Request-Id") == "" {
			w.Header().Set("X-Request-Id", reqID)
		}
		baseCtx = context.WithValue(baseCtx, vertex.RequestIDKey{}, reqID)
	}
	if reqStartFromContext(baseCtx).IsZero() {
		baseCtx = context.WithValue(baseCtx, reqStartKey{}, time.Now())
	}
	baseCtx = withPersonalDirect(withErrorRenderContext(baseCtx, errorRenderContext{
		Proto:        proto,
		IsGenerate:   isGenerate,
		IsStream:     isStream,
		Model:        modelHint,
		NoChatReply:  false,
		TakeoverMode: takeover,
		MaskProjects: true,
		Cfg:          s.mw.cfg,
	}))
	r = r.WithContext(baseCtx)

	key := extractAPIKey(r)
	if key == "" {
		s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "missing_api_key", http.StatusUnauthorized, "缺少 API 密钥")
		writeAuthError(w, r, "缺少 API 密钥")
		return
	}
	if key == "sk-your-key-here" {
		s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "placeholder_api_key", http.StatusUnauthorized, "不能使用示例密钥")
		writeAuthError(w, r, "不能使用示例密钥，请替换为有效的服务密钥")
		return
	}
	if hasPublicCredentialArtifactPrefix(key) {
		s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "insufficient_key_scope", http.StatusForbidden, "个人服务入口仅支持服务密钥，不支持公共服务公钥或代理密码")
		writePersonalScopeForbiddenError(w, r, "个人服务入口仅支持服务密钥，不支持公共服务公钥或代理密码")
		return
	}
	var name string
	var ok bool
	if s.mw.keys != nil {
		name, ok = s.mw.keys.Authenticate(key)
	}
	if !ok {
		s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "invalid_api_key", http.StatusUnauthorized, "API 密钥无效")
		writeAuthError(w, r, "API 密钥无效")
		return
	}

	// 鉴权通过后保留剥离前的原始请求（供失败诊断提取入站 secret 脱敏），并立刻剥离入站鉴权头与 ?key= 参数，防止向下游或日志泄露。
	original := r
	r = stripInboundAuth(r)

	if r.Method == http.MethodPost && isGenerate {
		captured, diagnostic := diagnostics.Attach(original)
		r = r.WithContext(captured.Context())
		writer, ok := w.(*statusWriter)
		if !ok {
			writer = &statusWriter{ResponseWriter: w, status: http.StatusOK}
			w = writer
		}
		defer func() {
			entry, abnormal := diagnostic.Failure(writer.effectiveStatus(), original.Context().Err())
			if abnormal {
				stats.RecordFailureDiagnostic(db.HTTPLogRecord{
					TS:             time.Now().Unix(),
					RequestID:      vertex.RequestIDFromContext(original.Context()),
					FinalURL:       entry.Path,
					RequestHeaders: entry.Headers,
					RequestBody:    entry.Body,
					ResponseBody:   entry.Details,
					StatusCode:     entry.Status,
					ElapsedMs:      time.Since(reqStart(original.Context())).Milliseconds(),
				})
			}
		}()
	}

	ctx := context.WithValue(r.Context(), reqKeyNameKey{}, name)
	priorityEnabled := s.mw.cfg.PersonalSendPriorityHeaders()
	if takeover {
		effPolicy := config.TakeoverRequestPolicy(s.mw.cfg)
		ctx = config.WithContextRequestPolicy(ctx, effPolicy)
		switch effPolicy.PriorityHeadersMode {
		case config.PriorityHeadersForceOn:
			priorityEnabled = true
		case config.PriorityHeadersForceOff:
			priorityEnabled = false
		}
		if effPolicy.QueueTimeoutSeconds > 0 {
			ctx = vertex.WithExpressQueueTimeout(ctx, config.Duration(effPolicy.QueueTimeoutSeconds, time.Second))
		}
	}
	ctx = express.WithPriorityHeaders(ctx, priorityEnabled)
	r = r.WithContext(ctx)

	if reqPath == "/v1/chat/completions" {
		if r.Method != http.MethodPost {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "OpenAI 对话接口仅允许 POST")
			writeMethodNotAllowedError(w, errorProtoOpenAI, http.MethodPost)
			return
		}
		updateCtx, release, admitted := s.update.admit(r.Context())
		if !admitted {
			s.openai.writeVertexErrorWithRequest(w, r.Context(), r, updateDrainError())
			return
		}
		defer release()
		s.openai.handleChatCompletions(w, r.WithContext(updateCtx))
		return
	}

	if personalModelListPaths[reqPath] {
		if r.Method != http.MethodGet {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "模型列表仅允许 GET")
			writeMethodNotAllowedError(w, errorProtoGemini, http.MethodGet)
			return
		}
		writeModelsList(w, s.mw.cfg, true, reqPath == "/v1/models")
		return
	}

	var rest string
	isV1 := false
	for _, prefix := range personalModelSubtreePrefixes {
		if strings.HasPrefix(reqPath, prefix) {
			rest = strings.TrimPrefix(reqPath, prefix)
			isV1 = prefix == "/v1/models/"
			break
		}
	}
	if rest == "" || strings.Contains(rest, "/") {
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "个人服务请求路径不存在")
		writeNotFoundError(w, r)
		return
	}

	model := rest
	method := ""
	if idx := strings.LastIndex(rest, ":"); idx != -1 {
		model = rest[:idx]
		method = rest[idx+1:]
	}

	switch method {
	case "":
		if r.Method != http.MethodGet {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "模型详情仅允许 GET")
			writeMethodNotAllowedError(w, errorProtoGemini, http.MethodGet)
			return
		}
		writeModelInfo(w, s.mw.cfg, model, true, isV1)
	case "countTokens":
		if r.Method != http.MethodPost {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "countTokens 仅允许 POST")
			writeMethodNotAllowedError(w, errorProtoGemini, http.MethodPost)
			return
		}
		if err := validateResolvedModelVariants(transform.ResolveModel(model, s.mw.cfg), true); err != nil {
			writeStructuredLocalError(w, r, errorProtoGemini, http.StatusBadRequest, "invalid_request_error", "", err.Error(), "请核对模型名称后重试", 0, false)
			return
		}
		body, _, ok := s.gemini.readGeminiBody(w, r)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"totalTokens": vertex.EstimateRequestTokens(body)})
	case "generateContent", "streamGenerateContent":
		if r.Method != http.MethodPost {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "生成接口仅允许 POST")
			writeMethodNotAllowedError(w, errorProtoGemini, http.MethodPost)
			return
		}
		updateCtx, release, admitted := s.update.admit(r.Context())
		if !admitted {
			writeGeminiError(w, r.Context(), updateDrainError())
			return
		}
		defer release()
		nextCtx, err := preparePersonalModel(updateCtx, model, s.mw.cfg)
		if err != nil {
			s.gemini.recordLocalIntercept(withAPIProtocol(updateCtx, "Gemini"), model, transform.ResolveModel(model, s.mw.cfg), nil, http.StatusBadRequest, err.Error(), method == "streamGenerateContent", "Gemini")
			writeStructuredLocalError(w, r, errorProtoGemini, http.StatusBadRequest, "invalid_request_error", "", err.Error(), "请核对模型名称与参数后重试", 0, false)
			return
		}
		r = r.WithContext(nextCtx)
		if method == "streamGenerateContent" {
			s.gemini.handleGeminiStreamGenerate(w, r, model)
		} else {
			s.gemini.handleGeminiGenerate(w, r, model)
		}
	default:
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "不支持的模型方法")
		writeStructuredLocalError(w, r, errorProtoGemini, http.StatusNotFound, "not_found", "", "不支持的模型方法: "+truncateRunes(sanitizeOutboundErrorText(method, true), 64), "请改用 generateContent、streamGenerateContent 或 countTokens", 0, false)
	}
}

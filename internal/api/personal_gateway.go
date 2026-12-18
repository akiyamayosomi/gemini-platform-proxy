package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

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

// isPersonalGatewayPath 判定路径是否属于个人服务标准代理端点。
func isPersonalGatewayPath(p string) bool {
	p = normalizePublicAPIPath(p)
	if p == "/v1/chat/completions" || personalModelListPaths[p] {
		return true
	}
	for _, prefix := range personalModelSubtreePrefixes {
		if strings.HasPrefix(p, prefix) && len(p) > len(prefix) {
			return true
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
	if isOpenAIPath(r.URL.Path) {
		writeJSON(w, http.StatusForbidden, transform.OpenAIErrorResponse{
			Error: transform.OpenAIErrorDetail{
				Message: msg,
				Type:    transform.OpenAIErrTypeInvalidRequest,
				Code:    "insufficient_key_scope",
			},
		})
		return
	}
	writeJSON(w, http.StatusForbidden, map[string]any{"error": map[string]any{
		"code": 403, "message": msg, "status": "PERMISSION_DENIED",
	}})
}

func (s *Server) handlePersonalGateway(w http.ResponseWriter, r *http.Request) {
	if !s.mw.cfg.PersonalGatewayEnabled() {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}

	key := extractAPIKey(r)
	if key == "" {
		writeAuthError(w, r, "缺少 API 密钥")
		return
	}
	if key == "sk-your-key-here" {
		writeAuthError(w, r, "不能使用示例密钥，请在管理后台创建新密钥")
		return
	}
	if hasPublicCredentialArtifactPrefix(key) {
		writePersonalScopeForbiddenError(w, r, "个人服务入口仅支持服务密钥，不支持公共服务公钥或代理密码")
		return
	}
	var name string
	var ok bool
	if s.mw.keys != nil {
		name, ok = s.mw.keys.Authenticate(key)
	}
	if !ok {
		writeAuthError(w, r, "API 密钥无效")
		return
	}

	// 鉴权通过后立刻剥离入站鉴权头与 ?key= 参数，防止向下游或日志泄露。
	r = stripInboundAuth(r)

	ctx := context.WithValue(r.Context(), reqKeyNameKey{}, name)
	ctx = withPersonalDirect(ctx)
	ctx = express.WithPriorityHeaders(ctx, s.mw.cfg.PersonalSendPriorityHeaders())
	r = r.WithContext(ctx)
	reqPath := normalizePublicAPIPath(r.URL.Path)

	if reqPath == "/v1/chat/completions" {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.openai.openaiError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求", "", "")
			return
		}
		updateCtx, release, admitted := s.update.admit(r.Context())
		if !admitted {
			s.openai.writeVertexError(w, r.Context(), updateDrainError())
			return
		}
		defer release()
		s.openai.handleChatCompletions(w, r.WithContext(updateCtx))
		return
	}

	if personalModelListPaths[reqPath] {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			s.gemini.geminiError(w, http.StatusMethodNotAllowed, "仅支持 GET 请求", "INVALID_ARGUMENT")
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
		s.gemini.geminiError(w, http.StatusNotFound, "请求路径不存在", "NOT_FOUND")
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
			w.Header().Set("Allow", http.MethodGet)
			s.gemini.geminiError(w, http.StatusMethodNotAllowed, "仅支持 GET 请求", "INVALID_ARGUMENT")
			return
		}
		writeModelInfo(w, s.mw.cfg, model, true, isV1)
	case "countTokens":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.gemini.geminiError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求", "INVALID_ARGUMENT")
			return
		}
		if err := validateResolvedModelVariants(transform.ResolveModel(model, s.mw.cfg), true); err != nil {
			s.gemini.geminiError(w, http.StatusBadRequest, err.Error(), "INVALID_ARGUMENT")
			return
		}
		body, _, ok := s.gemini.readGeminiBody(w, r)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"totalTokens": vertex.EstimateRequestTokens(body)})
	case "generateContent", "streamGenerateContent":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.gemini.geminiError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求", "INVALID_ARGUMENT")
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
			s.gemini.geminiError(w, http.StatusBadRequest, err.Error(), "INVALID_ARGUMENT")
			return
		}
		r = r.WithContext(nextCtx)
		if method == "streamGenerateContent" {
			s.gemini.handleGeminiStreamGenerate(w, r, model)
		} else {
			s.gemini.handleGeminiGenerate(w, r, model)
		}
	default:
		s.gemini.geminiError(w, http.StatusNotFound, "不支持的方法: "+method, "NOT_FOUND")
	}
}

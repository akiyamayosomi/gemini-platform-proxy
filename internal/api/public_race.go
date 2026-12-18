package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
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

var publicPath = regexp.MustCompile(`^/express/(yes|no)/((?:[^/\r\n]+/)*)(?:(?:(?:v1|v1beta1)/publishers/google/models|(?:v1beta|v1beta1|v1alpha|v1)/models)(?:/([^/\r\n:]+)(?::(generateContent|streamGenerateContent|countTokens))?)?|v1/(chat/completions))$`)

type publicRaceMatchKey struct{}

type publicRaceMatch struct {
	parts   []string
	private bool
}

func publicRaceMatchFrom(ctx context.Context) (publicRaceMatch, bool) {
	m, ok := ctx.Value(publicRaceMatchKey{}).(publicRaceMatch)
	return m, ok && m.parts != nil
}

// strippedHeaders 移除逐跳连接头与入站鉴权头。
func strippedHeaders(src http.Header) http.Header {
	dst := src.Clone()
	for _, value := range src.Values("Connection") {
		for _, key := range strings.Split(value, ",") {
			dst.Del(strings.TrimSpace(key))
		}
	}
	for _, key := range []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "TE", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length", "Authorization", "X-Goog-Api-Key", "Cookie", "Host"} {
		dst.Del(key)
	}
	return dst
}

func geminiStatusForHTTP(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusMethodNotAllowed:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	default:
		return "INTERNAL"
	}
}

func requestOriginForNotice(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return ""
	}
	if isHTTPSRequest(r) {
		return "https://" + host
	}
	return "http://" + host
}

func legacyCredentialNoticeMessage(r *http.Request) string {
	return "当前代理密码格式不受支持，请前往 " + requestOriginForNotice(r) + "/credentials 生成新的代理密码后重试。"
}

func extractPublicCredentialToken(r *http.Request, keyMgr *APIKeyManager) (token string, status int, message string, legacy bool) {
	if auth := r.Header.Get("Authorization"); auth != "" {
		if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
			return "", http.StatusUnauthorized, "Authorization 请求头格式无效，应使用 Bearer 凭据", false
		}
		token = strings.TrimSpace(auth[7:])
	}
	var googKey string
	for _, raw := range r.Header.Values("X-Goog-Api-Key") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if googKey != "" {
			return "", http.StatusBadRequest, "x-goog-api-key 请求头不能重复", false
		}
		googKey = trimmed
	}
	if googKey != "" {
		if token != "" && token != googKey {
			return "", http.StatusBadRequest, "Authorization 与 x-goog-api-key 中的代理密码不一致", false
		}
		token = googKey
	}
	keys := r.URL.Query()["key"]
	if len(keys) > 1 {
		return "", http.StatusBadRequest, "key 参数不能重复", false
	}
	if len(keys) == 1 && keys[0] != "" {
		qKey := strings.TrimSpace(keys[0])
		if token != "" && token != qKey {
			return "", http.StatusBadRequest, "请求头与 key 参数中的代理密码不一致", false
		}
		token = qKey
	}
	if token == "" {
		return "", http.StatusUnauthorized, "缺少代理密码，请前往 /credentials 生成后填写", false
	}
	if (keyMgr != nil && keyMgr.ValidateKey(token)) || strings.HasPrefix(token, "sk-") {
		return "", http.StatusForbidden, "服务密钥不能用于公共代理入口", false
	}
	if strings.HasPrefix(token, config.PublicServicePubPrefix) {
		return "", http.StatusUnauthorized, "请填写 /credentials 生成的代理密码，不能直接使用服务公钥", false
	}
	if strings.HasPrefix(token, config.PublicServicePrivPrefix) {
		return "", http.StatusUnauthorized, "请填写 /credentials 生成的代理密码", false
	}
	if !strings.HasPrefix(token, credentialBundlePrefix) {
		return "", http.StatusUnauthorized, legacyCredentialNoticeMessage(r), true
	}
	return token, 0, "", false
}

func writeLegacyCredentialNotice(w http.ResponseWriter, r *http.Request, isOpenAI, isGeminiStream bool, msg string) {
	flush := func() {
		_ = http.NewResponseController(w).Flush()
	}
	writeSSEHeaders := func() {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-transform")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
	}
	writeSSEFrame := func(payload any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n\n"))
		flush()
	}

	if isOpenAI {
		var probe struct {
			Stream bool   `json:"stream"`
			Model  string `json:"model"`
		}
		if r.Body != nil {
			_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&probe)
		}
		if probe.Stream {
			writeSSEHeaders()
			writeSSEFrame(map[string]any{
				"id":     "legacy-cred",
				"object": "chat.completion.chunk",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{"role": "assistant", "content": msg},
				}},
			})
			writeSSEFrame(map[string]any{
				"error": map[string]any{
					"message": msg,
					"type":    "invalid_request_error",
					"code":    "legacy_credential_bundle",
				},
			})
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			flush()
			return
		}
		stop := "stop"
		writeJSON(w, http.StatusOK, transform.OpenAIChatResponse{
			ID:      "legacy-cred",
			Object:  transform.OpenAIObjectComplete,
			Created: time.Now().Unix(),
			Model:   probe.Model,
			Choices: []transform.OpenAIChoice{{
				Index:        0,
				Message:      &transform.OpenAIMessage{Role: "assistant", Content: msg},
				FinishReason: &stop,
			}},
		})
		return
	}

	if isGeminiStream {
		writeSSEHeaders()
		writeSSEFrame(map[string]any{
			"candidates": []map[string]any{{
				"content": map[string]any{
					"role":  "model",
					"parts": []map[string]any{{"text": msg}},
				},
				"index": 0,
			}},
		})
		writeSSEFrame(map[string]any{
			"error": map[string]any{
				"code":    http.StatusUnauthorized,
				"message": msg,
				"status":  "UNAUTHENTICATED",
			},
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"candidates": []map[string]any{{
			"content": map[string]any{
				"role":  "model",
				"parts": []map[string]any{{"text": msg}},
			},
			"finishReason": "STOP",
			"index":        0,
		}},
	})
}
func parsePublicQueueTimeout(value string) (time.Duration, bool) {
	raw, present := strings.CutPrefix(strings.ToLower(value), "cs")
	seconds, err := strconv.ParseUint(raw, 10, 64)
	if !present || err != nil || seconds > uint64(time.Duration(1<<63-1)/time.Second) {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

func (s *Server) handlePublicRace(w http.ResponseWriter, r *http.Request) {
	var parts []string
	var private bool
	if cached, ok := publicRaceMatchFrom(r.Context()); ok {
		parts, private = cached.parts, cached.private
	} else {
		parts, private = s.publicRacePath(r.URL.Path)
	}
	if parts == nil {
		s.gemini.geminiError(w, http.StatusNotFound, "请求路径不受支持，请使用 /express/{yes|no}/.../v1beta/models 或 /express/{yes|no}/.../v1/chat/completions 端点", "NOT_FOUND")
		return
	}
	ps := s.mw.cfg.PublicService()
	if !private && !ps.Enabled {
		writeJSON(w, http.StatusNotFound, adminErr("not found"))
		return
	}

	isOpenAI := parts[5] != ""
	isModelList := parts[3] == "" && !isOpenAI
	isModelInfo := parts[3] != "" && parts[4] == "" && !isOpenAI
	isCountTokens := parts[4] == "countTokens"
	isGenerate := isOpenAI || parts[4] == "generateContent" || parts[4] == "streamGenerateContent"
	fail := func(status int, message string) {
		if isOpenAI {
			if status == http.StatusForbidden {
				writeJSON(w, status, transform.OpenAIErrorResponse{
					Error: transform.OpenAIErrorDetail{
						Message: message,
						Type:    transform.OpenAIErrTypeInvalidRequest,
						Code:    "insufficient_key_scope",
					},
				})
				return
			}
			s.openai.openaiError(w, status, message, "", "")
			return
		}
		s.gemini.geminiError(w, status, message, geminiStatusForHTTP(status))
	}
	token, authStatus, authMessage, isLegacyCred := extractPublicCredentialToken(r, s.mw.keys)
	if authStatus != 0 {
		if isLegacyCred && r.Method == http.MethodPost && isGenerate {
			writeLegacyCredentialNotice(w, r, isOpenAI, parts[4] == "streamGenerateContent", authMessage)
			return
		}
		if authStatus == http.StatusUnauthorized {
			writeAuthError(w, r, authMessage)
		} else {
			fail(authStatus, authMessage)
		}
		return
	}
	// 剥离入站凭据，避免流入下游请求头、URL 或错误日志。
	original := r
	r = stripInboundAuth(r)
	bundle, err := openCredentialBundle(ps.PrivateKey, token)
	if err != nil {
		if errors.Is(err, errCredentialBundleAuth) {
			writeAuthError(w, r, err.Error())
		} else {
			fail(http.StatusBadRequest, err.Error())
		}
		return
	}
	authName := "public-arena"
	if r.Method == http.MethodPost && isGenerate {
		captured, diagnostic := diagnostics.Attach(original)
		r = r.WithContext(captured.Context())
		writer, ok := w.(*statusWriter)
		if !ok {
			writer = &statusWriter{ResponseWriter: w, status: http.StatusOK}
			w = writer
		}
		defer func() {
			entry, abnormal := diagnostic.Failure(writer.status, original.Context().Err())
			if abnormal {
				stats.RecordFailureDiagnostic(db.HTTPLogRecord{
					TS: time.Now().Unix(), RequestID: vertex.RequestIDFromContext(original.Context()),
					FinalURL: entry.Path, RequestHeaders: entry.Headers, RequestBody: entry.Body,
					ResponseBody: entry.Details, StatusCode: entry.Status,
					ElapsedMs: time.Since(reqStart(original.Context())).Milliseconds(),
				})
			}
		}()
	}
	pool := s.activePublicPool(ps)
	if pool == nil || (!private && (!ps.ExpressGatewayEnabled || !s.mw.cfg.ExpressSettings().Enabled)) {
		fail(503, "公共代理入口已关闭")
		return
	}
	adjust := parts[1] != "no"
	var level string
	var queueTimeout time.Duration
	var hasQueueTimeout bool
	priorityEnabled := true
	for segment := range strings.SplitSeq(parts[2], "/") {
		switch strings.ToLower(strings.TrimSpace(segment)) {
		case "":
			continue
		case "priority-yes":
			priorityEnabled = true
			continue
		case "priority-no":
			priorityEnabled = false
			continue
		}
		if thinking := parsePublicThinking(segment); thinking != "" {
			level = thinking
		} else if timeout, ok := parsePublicQueueTimeout(segment); ok {
			queueTimeout, hasQueueTimeout = timeout, true
		}
	}
	normPath := normalizePublicAPIPath(r.URL.Path)
	if isModelList {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			fail(405, "仅支持 GET 请求")
			return
		}
		writeModelsList(w, s.mw.cfg, adjust, strings.HasSuffix(normPath, "/v1/models"))
		return
	}
	if isModelInfo {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			fail(405, "仅支持 GET 请求")
			return
		}
		writeModelInfo(w, s.mw.cfg, parts[3], adjust, strings.Contains(normPath, "/v1/models/"))
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		fail(405, "仅支持 POST 请求")
		return
	}
	if isCountTokens {
		resolvedCount := transform.ResolveModel(parts[3], s.mw.cfg)
		if err := validateResolvedModelVariants(resolvedCount, adjust); err != nil {
			fail(400, err.Error())
			return
		}
		body, _, ok := s.gemini.readGeminiBody(w, r)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"totalTokens": vertex.EstimateRequestTokens(body)})
		return
	}
	updateCtx, release, admitted := s.update.admit(r.Context())
	if !admitted {
		if isOpenAI {
			s.openai.writeVertexError(w, r.Context(), updateDrainError())
		} else {
			writeGeminiError(w, r.Context(), updateDrainError())
		}
		return
	}
	defer release()
	accounts := make([]vertex.PublicAccount, len(bundle.Accounts))
	for i, a := range bundle.Accounts {
		accounts[i] = vertex.PublicAccount{ProjectID: a.ProjectID, Key: a.Key}
	}
	rotCtx := vertex.WithPublicProjectRotation(updateCtx, ps.ProjectRotation)
	ctx, closeAccounts := vertex.WithPublicAccounts(rotCtx, accounts, adjust, pool, s.mw.cfg.ExpressSettings().LocationList())
	defer closeAccounts()
	ctx = express.WithPriorityHeaders(ctx, priorityEnabled)
	if hasQueueTimeout {
		ctx = vertex.WithExpressQueueTimeout(ctx, queueTimeout)
	}
	headers := make(http.Header)
	inbound := strippedHeaders(r.Header)
	for _, name := range []string{"User-Agent", "Sec-CH-UA", "Sec-CH-UA-Mobile", "Sec-CH-UA-Platform", "X-Goog-Api-Client", "Accept", "X-Goog-FieldMask"} {
		for _, value := range inbound.Values(name) {
			headers.Add(name, value)
		}
	}
	vertex.PublicRaceFrom(ctx).ClientHeaders = headers
	if adjust && level != "" {
		ctx = context.WithValue(ctx, publicThinkingKey{}, level)
	}
	ctx = context.WithValue(ctx, reqKeyNameKey{}, authName)
	ctx = context.WithValue(ctx, reqHeaderIDKey{}, accounts[0].ProjectID)
	if isOpenAI {
		s.openai.handleChatCompletions(w, r.WithContext(ctx))
		return
	}
	ctx, err = preparePublicModel(ctx, parts[3], s.mw.cfg)
	if err != nil {
		fail(400, err.Error())
		return
	}
	r = r.WithContext(ctx)
	if parts[4] == "streamGenerateContent" {
		s.gemini.handleGeminiStreamGenerate(w, r, parts[3])
	} else {
		s.gemini.handleGeminiGenerate(w, r, parts[3])
	}
}

func preparePublicModel(ctx context.Context, model string, cfg config.ConfigProvider) (context.Context, error) {
	race := vertex.PublicRaceFrom(ctx)
	resolved := transform.ResolveModel(model, cfg)
	if err := validateResolvedModelVariants(resolved, race.Adjust); err != nil {
		return ctx, err
	}
	if resolved.IsSearch {
		ctx = context.WithValue(ctx, publicSearchKey{}, resolved)
	}
	if level, _ := ctx.Value(publicThinkingKey{}).(string); race.Adjust && level != "" {
		if err := transform.ValidateExplicitThinkingLevel(resolved.ActualModel, level); err != nil {
			return ctx, err
		}
	}
	return ctx, nil
}

func resolveRequestModel(ctx context.Context, model string, cfg config.ConfigProvider) *transform.ResolvedModel {
	resolved, _ := ctx.Value(publicSearchKey{}).(*transform.ResolvedModel)
	if resolved == nil {
		resolved = transform.ResolveModel(model, cfg)
	}
	if p := vertex.PublicRaceFrom(ctx); p != nil && !p.Adjust {
		resolved.Strategy = transform.PassthroughStrategy{ModelStrategy: resolved.Strategy}
	} else if level, _ := ctx.Value(publicThinkingKey{}).(string); level != "" {
		resolved.Strategy = transform.ThinkingOverrideStrategy{ModelStrategy: resolved.Strategy, Level: level}
	}
	return resolved
}

// normalizePublicAPIPath 折叠路径中重复拼接的 API 版本段（如 /v1beta/v1beta/models/...）。
func normalizePublicAPIPath(path string) string {
	p := path
	for {
		prev := p
		p = strings.ReplaceAll(p, "/v1beta1/v1beta1/", "/v1beta1/")
		p = strings.ReplaceAll(p, "/v1beta/v1beta/", "/v1beta/")
		p = strings.ReplaceAll(p, "/v1alpha/v1alpha/", "/v1alpha/")
		p = strings.ReplaceAll(p, "/v1/v1/", "/v1/")
		for _, pair := range [][2]string{
			{"/v1beta1/v1beta1", "/v1beta1"},
			{"/v1beta/v1beta", "/v1beta"},
			{"/v1alpha/v1alpha", "/v1alpha"},
			{"/v1/v1", "/v1"},
		} {
			if strings.HasSuffix(p, pair[0]) {
				p = p[:len(p)-len(pair[0])] + pair[1]
			}
		}
		if p == prev {
			return p
		}
	}
}

// publicRacePath 匹配公开网关路径或后台配置的私用入口路径。
func (s *Server) publicRacePath(path string) ([]string, bool) {
	norm := normalizePublicAPIPath(path)
	if parts := publicPath.FindStringSubmatch(norm); parts != nil {
		return parts, false
	}
	settings := s.mw.cfg.ExpressSettings()
	if !settings.PrivateEnabled {
		return nil, false
	}
	prefix := "/" + settings.PrivatePath + "/yes/"
	if !strings.HasPrefix(norm, prefix) {
		return nil, false
	}
	parts := publicPath.FindStringSubmatch(normalizePublicAPIPath("/express/yes/" + strings.TrimPrefix(norm, prefix)))
	return parts, parts != nil
}

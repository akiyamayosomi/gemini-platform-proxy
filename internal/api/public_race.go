package api

import (
	"context"
	"errors"
	"fmt"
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
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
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

func legacyCredentialSuggestion(r *http.Request) string {
	return "请前往 " + requestOriginForNotice(r) + "/credentials 生成新的代理密码后重试"
}

func discordExpressNoticeParts(r *http.Request, ps config.EffectivePublicService, checkErr *discordPassCheckError) (translation, suggestion string) {
	credURL := discordCredentialsURL(r, ps)
	if checkErr == nil {
		return "需要完成 Discord 社区身份验证", "请前往 " + credURL + " 登录后重新生成代理密码后重试"
	}
	switch checkErr.ReasonCode {
	case "banned":
		return "当前 Discord 账号已被管理员禁用，无法继续使用本公共代理服务", "如有疑问请联系站点管理员处理"
	case "missing_pass":
		return "本站点已启用 Discord 社区身份验证，当前代理密码尚未绑定社区通行证", "请前往 " + credURL + " 使用 Discord 完成验证并重新生成代理密码后重试"
	case "revoked_all":
		return "管理员已重置全员 Discord 社区通行证，当前代理密码已失效", "请前往 " + credURL + " 重新验证 Discord 并生成新的代理密码后重试"
	case "revoked":
		return "当前 Discord 社区通行证已被作废或吊销", "请前往 " + credURL + " 重新验证并生成新的代理密码后重试"
	case "expired":
		return "当前 Discord 代理密码有效期已过", "请前往 " + credURL + " 重新登录续期，续期后原有代理密码将继续生效"
	case "oauth_failed":
		return "服务端身份状态暂不可用", "请稍后重试；如问题持续出现，请联系站点管理员"
	default:
		msg := strings.TrimRight(strings.TrimSpace(checkErr.Message), "。")
		if msg == "" {
			msg = "Discord 社区身份验证未通过"
		}
		return msg, "请前往 " + credURL + " 重新完成验证并生成代理密码后重试"
	}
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
		return "", http.StatusUnauthorized, "缺少代理密码", false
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
		return "", http.StatusUnauthorized, "当前代理密码格式不受支持", true
	}
	return token, 0, "", false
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
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "公共代理路径不受支持")
		writeStructuredLocalError(
			w, r, errorProtoGemini, http.StatusNotFound, "not_found", "",
			"请求路径不受支持",
			"请使用 /express/{yes|no}/.../v1beta/models 或 /express/{yes|no}/.../v1/chat/completions 端点",
			0, false,
		)
		return
	}
	ps := s.mw.cfg.PublicService()
	if !private && !ps.Enabled {
		s.recordGatewayBlockNoise(r, "not_found", http.StatusNotFound, "公共服务未启用")
		writeNotFoundError(w, r)
		return
	}

	isOpenAI := parts[5] != ""
	isModelList := parts[3] == "" && !isOpenAI
	isModelInfo := parts[3] != "" && parts[4] == "" && !isOpenAI
	isCountTokens := parts[4] == "countTokens"
	isGenerate := isOpenAI || parts[4] == "generateContent" || parts[4] == "streamGenerateContent"
	proto := errorProtoGemini
	if isOpenAI {
		proto = errorProtoOpenAI
	}

	adjust := parts[1] != "no"
	var level string
	var queueTimeout time.Duration
	var hasQueueTimeout bool
	var hasPriorityOverride bool
	priorityEnabled := true
	takeoverRequested := false
	for segment := range strings.SplitSeq(parts[2], "/") {
		switch strings.ToLower(strings.TrimSpace(segment)) {
		case "":
			continue
		case "priority-yes":
			priorityEnabled = true
			hasPriorityOverride = true
			continue
		case "priority-no":
			priorityEnabled = false
			hasPriorityOverride = true
			continue
		case "takeover-mode":
			takeoverRequested = true
			continue
		}
		if thinking := parsePublicThinking(segment); thinking != "" {
			level = thinking
		} else if timeout, ok := parsePublicQueueTimeout(segment); ok {
			queueTimeout, hasQueueTimeout = timeout, true
		}
	}
	// /express/no（adjust=false）严格屏蔽接管模式与全部新增策略（含聊天回复改写）。
	takeoverActive := adjust && takeoverRequested

	rc := errorRenderContext{
		Proto:        proto,
		IsGenerate:   r.Method == http.MethodPost && isGenerate,
		IsStream:     !isOpenAI && parts[4] == "streamGenerateContent",
		Model:        parts[3],
		NoChatReply:  !adjust,
		TakeoverMode: takeoverActive,
		MaskProjects: false,
		Cfg:          s.mw.cfg,
	}
	r = r.WithContext(withErrorRenderContext(r.Context(), rc))

	fail := func(status int, errCode, message, suggestion string, retryAfter int) {
		if errCode == "" {
			errCode = defaultErrorCodeForHTTP(status)
		}
		if suggestion == "" {
			_, suggestion = defaultTranslationAndSuggestion(status)
		}
		writeStructuredLocalError(w, r, proto, status, errCode, "", message, suggestion, retryAfter, false)
	}

	token, authStatus, authMessage, isLegacyCred := extractPublicCredentialToken(r, s.mw.keys)
	if authStatus != 0 {
		if isLegacyCred {
			s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "legacy_credential_bundle", http.StatusUnauthorized, "当前代理密码格式不受支持")
			writeStructuredLocalError(
				w, r, proto, http.StatusUnauthorized, "legacy_credential_bundle", "",
				"当前代理密码格式不受支持",
				legacyCredentialSuggestion(r),
				0, true,
			)
			return
		}
		switch authStatus {
		case http.StatusForbidden:
			s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "insufficient_key_scope", http.StatusForbidden, authMessage)
			fail(http.StatusForbidden, "insufficient_key_scope", authMessage, "请前往 /credentials 生成公共代理密码，或改用个人服务入口", 0)
		case http.StatusUnauthorized:
			s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "invalid_api_key", http.StatusUnauthorized, authMessage)
			writeAuthErrorWithOptions(w, r, "invalid_api_key", authMessage, "请前往 "+requestOriginForNotice(r)+"/credentials 生成有效代理密码并在请求头填写", false)
		default:
			s.recordGatewayBlock(r, db.GatewayBlockCatAuth, "invalid_auth_header", authStatus, authMessage)
			fail(authStatus, "invalid_request_error", authMessage, "请仅通过单一鉴权方式传递一致的代理密码", 0)
		}
		return
	}
	// 剥离入站凭据，避免流入下游请求头、URL 或错误日志。
	original := r
	r = stripInboundAuth(r)
	bundle, err := openCredentialBundle(ps.PrivateKey, token)
	if err != nil {
		if errors.Is(err, errCredentialBundleAuth) {
			s.recordGatewayBlock(original, db.GatewayBlockCatAuth, "credential_decrypt_failed", http.StatusUnauthorized, "凭据包解密失败")
			writeStructuredLocalError(
				w, r, proto, http.StatusUnauthorized, "credential_decrypt_failed", "",
				"凭据包解密失败，可能使用了错误的站点公钥或服务端已轮换密钥",
				"请前往 "+requestOriginForNotice(original)+"/credentials 重新生成代理密码后重试",
				0, true,
			)
		} else {
			s.recordGatewayBlock(original, db.GatewayBlockCatAuth, "invalid_credential_bundle", http.StatusBadRequest, err.Error())
			fail(http.StatusBadRequest, "invalid_credential_bundle", err.Error(), "请检查凭据包内容后前往 /credentials 重新生成", 0)
		}
		return
	}
	authName := "public-arena"
	apiProtoLabel := "Gemini"
	if isOpenAI {
		apiProtoLabel = "OpenAI"
	}
	var discordUserID string
	var discordProjectIDs []string
	recordPublicIntercept := func(baseCtx context.Context, rawModel string, status int, reason string) {
		ictx := baseCtx
		if ictx == nil {
			ictx = r.Context()
		}
		if keyNameFromContext(ictx) == "" {
			ictx = context.WithValue(ictx, reqKeyNameKey{}, authName)
		}
		if headerUseIDFromContext(ictx) == "" && len(bundle.Accounts) > 0 {
			ictx = context.WithValue(ictx, reqHeaderIDKey{}, bundle.Accounts[0].ProjectID)
		}
		if discordUserID != "" && discordUserIDFromContext(ictx) == "" {
			ictx = withDiscordUserID(ictx, discordUserID)
		}
		ictx = withAPIProtocol(ictx, apiProtoLabel)
		var resolvedModel *transform.ResolvedModel
		if strings.TrimSpace(rawModel) != "" {
			resolvedModel = transform.ResolveModel(rawModel, s.mw.cfg)
		}
		s.gemini.recordLocalIntercept(ictx, rawModel, resolvedModel, nil, status, reason, !isOpenAI && parts[4] == "streamGenerateContent", apiProtoLabel)
	}
	if !private && ps.DiscordAuth.Enabled && s.discordAuth != nil {
		verified, passErr := s.discordAuth.verifyPassLocal(r.Context(), bundle.DiscordPass, ps.DiscordAuth)
		if passErr != nil {
			httpStatus := passErr.HTTPStatus
			if httpStatus == 0 {
				httpStatus = http.StatusUnauthorized
			}
			errCode := "discord_auth_required"
			if passErr.ReasonCode != "" {
				errCode = "discord_auth_" + passErr.ReasonCode
			}
			tr, sg := discordExpressNoticeParts(original, ps, passErr)
			if httpStatus != http.StatusServiceUnavailable {
				s.recordGatewayBlock(original, db.GatewayBlockCatDiscord, errCode, httpStatus, tr)
			}
			// 服务端 DB 503 故障绝不归入 auth_chat_reply 引导范围。
			authGuide := httpStatus != http.StatusServiceUnavailable
			writeStructuredLocalError(w, r, proto, httpStatus, errCode, "", tr, sg, 0, authGuide)
			return
		}
		discordUserID = verified.UserID
		discordProjectIDs = uniqueBundleProjectIDs(bundle.Accounts)
		// 只读预检项目数上限（reserve=false），避免后续 503/429/非生成请求污染用户关联项目计数。
		allowed, _, projErr := s.discordAuth.checkProjectsAllowed(
			r.Context(),
			discordUserID,
			discordProjectIDs,
			ps.DiscordAuth.MaxProjectsPerUser,
			false,
		)
		if projErr != nil {
			fail(http.StatusServiceUnavailable, "service_unavailable", "服务端身份状态暂不可用", "请稍后重试", 0)
			return
		}
		if !allowed {
			reason := fmt.Sprintf("当前 Discord 账号关联的 Project ID 数量已超过上限（最多 %d 个）", ps.DiscordAuth.MaxProjectsPerUser)
			const suggestion = "请精简凭据包中的项目数量或联系管理员处理"
			recordPublicIntercept(r.Context(), parts[3], http.StatusForbidden, formatStructuredLocalErrorMessage(http.StatusForbidden, reason, suggestion))
			fail(http.StatusForbidden, "discord_project_limit_exceeded",
				reason,
				suggestion, 0)
			return
		}
	}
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
		fail(http.StatusServiceUnavailable, "gateway_disabled", "公共代理入口已关闭", "请稍后再试或联系站点管理员", 0)
		return
	}
	normPath := normalizePublicAPIPath(r.URL.Path)
	if isModelList {
		if r.Method != http.MethodGet {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "模型列表仅允许 GET")
			writeMethodNotAllowedError(w, proto, http.MethodGet)
			return
		}
		writeModelsList(w, s.mw.cfg, adjust, strings.HasSuffix(normPath, "/v1/models"))
		return
	}
	if isModelInfo {
		if r.Method != http.MethodGet {
			s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "模型详情仅允许 GET")
			writeMethodNotAllowedError(w, proto, http.MethodGet)
			return
		}
		writeModelInfo(w, s.mw.cfg, parts[3], adjust, strings.Contains(normPath, "/v1/models/"))
		return
	}
	if r.Method != http.MethodPost {
		s.recordGatewayBlockNoise(r, "method_not_allowed", http.StatusMethodNotAllowed, "生成接口仅允许 POST")
		writeMethodNotAllowedError(w, proto, http.MethodPost)
		return
	}
	if isCountTokens {
		resolvedCount := transform.ResolveModel(parts[3], s.mw.cfg)
		if err := validateResolvedModelVariants(resolvedCount, adjust); err != nil {
			fail(http.StatusBadRequest, "invalid_request_error", err.Error(), "请核对模型名称与当前入口变体支持范围", 0)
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
			s.openai.writeVertexErrorWithRequest(w, r.Context(), r, updateDrainError())
		} else {
			writeGeminiError(w, r.Context(), updateDrainError())
		}
		return
	}
	defer release()
	// 入口可用且排干放行后再占单用户并发槽，占槽成功后原子登记关联项目并异步打点。
	reqBaseCtx := updateCtx
	if !private && ps.DiscordAuth.Enabled && s.discordAuth != nil && discordUserID != "" {
		releaseSlot, ok := s.discordAuth.acquireConcurrent(discordUserID, ps.DiscordAuth.MaxConcurrentPerUser)
		if !ok {
			reason := fmt.Sprintf("当前 Discord 账号并发请求数已达上限（最多 %d 路并发）", ps.DiscordAuth.MaxConcurrentPerUser)
			const suggestion = "请等待已有请求完成后重试"
			recordPublicIntercept(r.Context(), parts[3], http.StatusTooManyRequests, formatStructuredLocalErrorMessage(http.StatusTooManyRequests, reason, suggestion))
			fail(http.StatusTooManyRequests, "discord_concurrent_limit_exceeded",
				reason,
				suggestion, 2)
			return
		}
		defer releaseSlot()
		allowed, hasNewProj, projErr := s.discordAuth.checkProjectsAllowed(
			r.Context(),
			discordUserID,
			discordProjectIDs,
			ps.DiscordAuth.MaxProjectsPerUser,
			true,
		)
		if projErr != nil {
			fail(http.StatusServiceUnavailable, "service_unavailable", "服务端身份状态暂不可用", "请稍后重试", 0)
			return
		}
		if !allowed {
			reason := fmt.Sprintf("当前 Discord 账号关联的 Project ID 数量已超过上限（最多 %d 个）", ps.DiscordAuth.MaxProjectsPerUser)
			const suggestion = "请精简凭据包中的项目数量或联系管理员处理"
			recordPublicIntercept(r.Context(), parts[3], http.StatusForbidden, formatStructuredLocalErrorMessage(http.StatusForbidden, reason, suggestion))
			fail(http.StatusForbidden, "discord_project_limit_exceeded",
				reason,
				suggestion, 0)
			return
		}
		var cancelDiscordReq context.CancelFunc
		reqBaseCtx, cancelDiscordReq = context.WithCancel(updateCtx)
		defer cancelDiscordReq()
		unregisterCancel := s.discordAuth.registerInflightCancel(discordUserID, cancelDiscordReq)
		defer unregisterCancel()
		s.discordAuth.recordActivityAsync(discordUserID, discordProjectIDs, hasNewProj)
	}
	accounts := make([]vertex.PublicAccount, len(bundle.Accounts))
	for i, a := range bundle.Accounts {
		accounts[i] = vertex.PublicAccount{ProjectID: a.ProjectID, Key: a.Key}
	}
	rotCtx := vertex.WithPublicProjectRotation(reqBaseCtx, ps.ProjectRotation)
	ctx, closeAccounts := vertex.WithPublicAccounts(rotCtx, accounts, adjust, pool, s.mw.cfg.ExpressSettings().LocationList())
	defer closeAccounts()
	if takeoverActive {
		effPolicy := config.TakeoverRequestPolicy(s.mw.cfg)
		ctx = config.WithContextRequestPolicy(ctx, effPolicy)
		if !hasPriorityOverride {
			switch effPolicy.PriorityHeadersMode {
			case config.PriorityHeadersForceOn:
				priorityEnabled = true
			case config.PriorityHeadersForceOff:
				priorityEnabled = false
			}
		}
		if !hasQueueTimeout && effPolicy.QueueTimeoutSeconds > 0 {
			queueTimeout = config.Duration(effPolicy.QueueTimeoutSeconds, time.Second)
			hasQueueTimeout = true
		}
	}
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
	ctx = withDiscordUserID(ctx, discordUserID)
	if isOpenAI {
		s.openai.handleChatCompletions(w, r.WithContext(ctx))
		return
	}
	ctx, err = preparePublicModel(ctx, parts[3], s.mw.cfg)
	if err != nil {
		const suggestion = "请核对模型名称与参数配置后重试"
		recordPublicIntercept(ctx, parts[3], http.StatusBadRequest, formatStructuredLocalErrorMessage(http.StatusBadRequest, err.Error(), suggestion))
		fail(http.StatusBadRequest, "invalid_request_error", err.Error(), suggestion, 0)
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
	effCfg := config.ProviderForContext(ctx, cfg)
	race := vertex.PublicRaceFrom(ctx)
	resolved := transform.ResolveModel(model, effCfg)
	if err := validateResolvedModelVariants(resolved, race.Adjust); err != nil {
		return ctx, err
	}
	if resolved.IsSearch {
		ctx = context.WithValue(ctx, publicSearchKey{}, resolved)
	}
	if level, _ := ctx.Value(publicThinkingKey{}).(string); race.Adjust && level != "" {
		if config.RequestPolicyFrom(effCfg).UnsupportedThinkingPolicy == config.UnsupportedThinkingError {
			if err := transform.ValidateExplicitThinkingLevel(resolved.ActualModel, level); err != nil {
				return ctx, err
			}
		}
	}
	return ctx, nil
}

func resolveRequestModel(ctx context.Context, model string, cfg config.ConfigProvider) *transform.ResolvedModel {
	effCfg := config.ProviderForContext(ctx, cfg)
	var resolved *transform.ResolvedModel
	if cached, _ := ctx.Value(publicSearchKey{}).(*transform.ResolvedModel); cached != nil {
		cp := *cached
		resolved = &cp
	} else {
		resolved = transform.ResolveModel(model, effCfg)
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

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
)

const (
	proxyErrorCodeHeader = "X-Proxy-Error-Code"
	maxPassthroughRunes  = 700
	defaultChatReplyName = "gemini-platform-proxy"
)

type errorProtocol uint8

const (
	errorProtoGemini errorProtocol = iota
	errorProtoOpenAI
)

// errorRenderContext 描述当前请求在统一错误渲染时的协议、模式与脱敏边界。
type errorRenderContext struct {
	Proto        errorProtocol
	IsGenerate   bool
	IsStream     bool
	Model        string
	NoChatReply  bool // /express/no 强制标准 HTTP 错误，绝不转为 200 聊天回复
	TakeoverMode bool // /takeover-mode 使用独立的 takeover_mode.error_response_mode
	MaskProjects bool // 个人服务脱敏 projects/<id>；公共服务保留用户提交的 project_id
	Cfg          config.ConfigProvider
}

type errorRenderCtxKey struct{}

func withErrorRenderContext(ctx context.Context, rc errorRenderContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, errorRenderCtxKey{}, rc)
}

func errorRenderContextFrom(ctx context.Context) (errorRenderContext, bool) {
	if ctx == nil {
		return errorRenderContext{}, false
	}
	rc, ok := ctx.Value(errorRenderCtxKey{}).(errorRenderContext)
	return rc, ok
}

// proxyError 是统一错误中心的规范化错误表示。
// 线缆展示文案严格遵守：
// - 有上游原文（四段式）：HTTP <状态码> | <错误信息翻译> | <建议> | <透传内容>
// - 无上游原文（三段式）：HTTP <状态码> | <说明> | <建议>
type proxyError struct {
	HTTPStatus   int
	ErrorCode    string
	OpenAIType   string
	GeminiStatus string
	Param        string
	RetryAfter   int
	Allow        string
	Translation  string
	Suggestion   string
	Passthrough  string
	Details      []any
	AuthGuide    bool // 仅用于 auth_chat_reply 判定（不含服务端 503 DB 故障）
	Truncated    bool
}

func (e proxyError) status() int {
	if e.HTTPStatus >= 400 && e.HTTPStatus <= 599 {
		return e.HTTPStatus
	}
	return http.StatusInternalServerError
}

func (e proxyError) geminiStatus() string {
	if e.GeminiStatus != "" {
		return e.GeminiStatus
	}
	return geminiStatusForHTTP(e.status())
}

func (e proxyError) openAIType() string {
	if e.OpenAIType != "" {
		return e.OpenAIType
	}
	return defaultOpenAITypeForHTTP(e.status())
}

func (e proxyError) errorCode() string {
	if e.ErrorCode != "" {
		return e.ErrorCode
	}
	return defaultErrorCodeForHTTP(e.status())
}

// formattedMessage 输出严格的四段式（有上游原文）或三段式（无上游原文）错误文案。
func (e proxyError) formattedMessage() string {
	status := e.status()
	tr := strings.TrimSpace(e.Translation)
	sg := strings.TrimSpace(e.Suggestion)
	if tr == "" || sg == "" {
		defTr, defSg := defaultTranslationAndSuggestion(status)
		if tr == "" {
			tr = defTr
		}
		if sg == "" {
			sg = defSg
		}
	}
	if e.Truncated && !strings.Contains(tr, "已截断") && !strings.Contains(tr, "中断") {
		tr += "（内容已截断）"
	}
	pt := strings.TrimSpace(e.Passthrough)
	if pt != "" {
		return fmt.Sprintf("HTTP %d | %s | %s | %s", status, tr, sg, pt)
	}
	return fmt.Sprintf("HTTP %d | %s | %s", status, tr, sg)
}

func (e proxyError) geminiPayload() map[string]any {
	errObj := map[string]any{
		"code":    e.status(),
		"message": e.formattedMessage(),
		"status":  e.geminiStatus(),
	}
	if len(e.Details) > 0 {
		errObj["details"] = e.Details
	}
	return map[string]any{"error": errObj}
}

func (e proxyError) openAIPayload() transform.OpenAIErrorResponse {
	return transform.OpenAIErrorResponse{
		Error: transform.OpenAIErrorDetail{
			Message: e.formattedMessage(),
			Type:    e.openAIType(),
			Param:   e.Param,
			Code:    e.errorCode(),
		},
	}
}

func defaultOpenAITypeForHTTP(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return transform.OpenAIErrTypeAuth
	case http.StatusForbidden:
		return transform.OpenAIErrTypePermission
	case http.StatusTooManyRequests:
		return transform.OpenAIErrTypeRateLimit
	case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge:
		return transform.OpenAIErrTypeInvalidRequest
	default:
		return transform.OpenAIErrTypeServer
	}
}

func defaultErrorCodeForHTTP(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_denied"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusRequestEntityTooLarge:
		return "payload_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	case http.StatusBadGateway:
		return "upstream_bad_gateway"
	case http.StatusServiceUnavailable:
		return "service_unavailable"
	case http.StatusGatewayTimeout:
		return "gateway_timeout"
	default:
		return "server_error"
	}
}

func defaultTranslationAndSuggestion(status int) (string, string) {
	switch status {
	case http.StatusBadRequest:
		return "请求参数无效或格式不符合接口规范", "请核对请求路径、模型名称与 JSON 请求体字段后重试"
	case http.StatusUnauthorized:
		return "身份认证失败，凭据缺失、无效或已过期", "请检查请求头中的 API 密钥或代理密码是否正确并处于有效期内"
	case http.StatusForbidden:
		return "访问被拒绝，当前凭据或来源无权执行此操作", "请核对访问权限、密钥作用域及项目配额限制后重试"
	case http.StatusNotFound:
		return "请求的接口路径或资源不存在", "请检查请求 URL 路径、API 版本及模型名称是否正确"
	case http.StatusMethodNotAllowed:
		return "当前端点不支持该 HTTP 请求方法", "请参考响应头 Allow 改用受支持的 HTTP 方法重新请求"
	case http.StatusRequestEntityTooLarge:
		return "请求体大小超出服务端允许上限", "请精简对话上下文或压缩图片、音频等附件体积后重试"
	case http.StatusTooManyRequests:
		return "请求频率或并发量超出限制", "请按 Retry-After 提示稍作等待后重试，或适当降低并发频率"
	case http.StatusBadGateway:
		return "上游服务返回异常或网络连接失败", "请稍后重试；如持续异常可尝试切换其他模型或联系管理员"
	case http.StatusServiceUnavailable:
		return "服务暂时不可用或上游过载", "请稍候片刻后重试"
	case http.StatusGatewayTimeout:
		return "请求等待上游响应超时，处理已结束", "请稍后重新发起请求，或减少预期输出内容以缩短生成耗时"
	default:
		return "服务端处理请求时发生内部异常", "请稍后重试；如问题持续出现，请联系站点管理员并提供请求 ID"
	}
}

// isMaxBytesError 判断错误链中是否包含 *http.MaxBytesError。
func isMaxBytesError(err error) bool {
	if err == nil {
		return false
	}
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

// payloadTooLargeVertexError 构造标准 413 VertexError。
func payloadTooLargeVertexError(err error, cfg config.ConfigProvider) *vertex.VertexError {
	limitMB := 0
	if cfg != nil {
		limitMB = cfg.MaxRequestMB()
	}
	msg := "请求体大小超出服务端允许上限"
	if limitMB > 0 {
		msg = fmt.Sprintf("请求体大小超出服务端限制（最大 %d MB）", limitMB)
	}
	return vertex.NewPayloadTooLargeError(msg, err)
}

// effectiveErrorResponseMode 计算当前请求生效的 error_response_mode。
// 边界规则：
// 1. /express/no 始终强制返回 standard；
// 2. /takeover-mode 独立读取 takeover_mode.error_response_mode；
// 3. 常规路径读取 cfg.ErrorResponseMode()（默认 standard）。
func effectiveErrorResponseMode(ctx context.Context, cfg config.ConfigProvider) string {
	if p := vertex.PublicRaceFrom(ctx); p != nil && !p.Adjust {
		return config.ErrorResponseModeStandard
	}
	if rc, ok := errorRenderContextFrom(ctx); ok {
		if rc.NoChatReply {
			return config.ErrorResponseModeStandard
		}
		if cfg == nil {
			cfg = rc.Cfg
		}
		if rc.TakeoverMode {
			if cfg != nil {
				return config.NormalizeErrorResponseMode(cfg.TakeoverModeSettings().ErrorResponseMode)
			}
			return config.NormalizeErrorResponseMode(config.RequestPolicyFromContext(ctx, nil).ErrorResponseMode)
		}
	}
	if ctx != nil && config.IsTakeoverModeContext(ctx) {
		return config.NormalizeErrorResponseMode(config.RequestPolicyFromContext(ctx, cfg).ErrorResponseMode)
	}
	if cfg != nil {
		return config.NormalizeErrorResponseMode(cfg.ErrorResponseMode())
	}
	return config.DefaultErrorResponseMode
}

func shouldMaskProjectsForContext(ctx context.Context) bool {
	if rc, ok := errorRenderContextFrom(ctx); ok {
		return rc.MaskProjects
	}
	if isPersonalDirectFromContext(ctx) {
		return true
	}
	if vertex.PublicRaceFrom(ctx) != nil {
		return false
	}
	return true
}

func shouldRenderAsChatReply(mode string, isGenerate, noChatReply bool, spec proxyError) bool {
	if !isGenerate || noChatReply {
		return false
	}
	switch config.NormalizeErrorResponseMode(mode) {
	case config.ErrorResponseModeChatReply:
		return true
	case config.ErrorResponseModeAuthChatReply:
		return spec.AuthGuide && spec.status() != http.StatusServiceUnavailable
	default:
		return false
	}
}

// buildProxyErrorFromVertex 将 VertexError 经三层翻译与防泄密清洗转为规范化 proxyError。
func buildProxyErrorFromVertex(ctx context.Context, ve *vertex.VertexError) proxyError {
	if ve == nil {
		ve = vertex.NewInternalError("服务内部异常", nil)
	}
	maskProjects := shouldMaskProjectsForContext(ctx)

	// 1. 管理员强制停止（503，三段式，无上游原文）
	if errors.Is(ve, errStoppedByAdmin) {
		return proxyError{
			HTTPStatus:   http.StatusServiceUnavailable,
			ErrorCode:    "admin_stopped",
			OpenAIType:   transform.OpenAIErrTypeServer,
			GeminiStatus: vertex.StatusUnavailable,
			Translation:  "请求已被管理员强制停止",
			Suggestion:   "如需继续对话请重新发起请求，或联系站点管理员了解原因",
			Truncated:    ve.Truncated,
		}
	}

	// 2. 版本更新排干（503 + Retry-After: 3，三段式）
	if errors.Is(ve, errUpdateDrain) {
		return proxyError{
			HTTPStatus:   http.StatusServiceUnavailable,
			ErrorCode:    "service_updating",
			OpenAIType:   transform.OpenAIErrTypeServer,
			GeminiStatus: vertex.StatusUnavailable,
			RetryAfter:   3,
			Translation:  "(╥﹏╥) 服务正在进行版本更新，本次请求已被临时中断",
			Suggestion:   "预计几秒内即可恢复服务，请稍候片刻后立即重试",
			Truncated:    ve.Truncated,
		}
	}

	// 3. 持续重试撞超时（RetryCount > 0）
	isTimeout := ve.Kind == "timeout" || ve.Code == http.StatusGatewayTimeout || errors.Is(ve, context.DeadlineExceeded)
	if ve.RetryCount > 0 && isTimeout {
		lastSource := strings.TrimSpace(ve.LastUpstreamError)
		if lastSource == "" {
			lastSource = strings.TrimSpace(ve.UpstreamResponse)
		}
		extracted := extractUpstreamErrorInfo(lastSource, ve.DetailsList, ve.Details, maskProjects)
		var tr string
		if ve.LastUpstreamStatus > 0 {
			tr = fmt.Sprintf("多次自动重试后仍未获得上游有效响应，请求已超时（共尝试 %d 次，最近状态 HTTP %d）", ve.RetryCount, ve.LastUpstreamStatus)
		} else {
			tr = fmt.Sprintf("多次自动重试后仍未获得上游有效响应，请求已超时（共尝试 %d 次）", ve.RetryCount)
		}
		sg := suggestionForRetryTimeout(ve.LastUpstreamStatus, extracted.Reasons, extracted.RawText)
		return proxyError{
			HTTPStatus:   http.StatusGatewayTimeout,
			ErrorCode:    "upstream_retry_timeout",
			OpenAIType:   transform.OpenAIErrTypeServer,
			GeminiStatus: "DEADLINE_EXCEEDED",
			Translation:  tr,
			Suggestion:   sg,
			Passthrough:  extracted.Passthrough,
			Details:      extracted.Details,
			Truncated:    ve.Truncated,
		}
	}

	// 4. 普通请求超时/取消（504，不再冠以「服务内部错误」）
	if isTimeout {
		tr := "请求超时取消，处理已结束"
		if errors.Is(ve, context.DeadlineExceeded) {
			tr = "请求等待上游响应超时，处理已结束"
		}
		return proxyError{
			HTTPStatus:   http.StatusGatewayTimeout,
			ErrorCode:    "gateway_timeout",
			OpenAIType:   transform.OpenAIErrTypeServer,
			GeminiStatus: "DEADLINE_EXCEEDED",
			Translation:  tr,
			Suggestion:   "请稍后重新发起请求，或减少预期输出内容以缩短生成耗时",
			Truncated:    ve.Truncated,
		}
	}

	status := resolveHTTPStatusForVertex(ve)
	extracted := extractUpstreamErrorInfo(ve.UpstreamResponse, ve.DetailsList, ve.Details, maskProjects)

	// 合并匹配语料（上游核心消息 + ve.Message + ve.Status）供三层字典匹配。
	matchText := strings.TrimSpace(strings.Join([]string{extracted.RawText, ve.Message, ve.Status}, " "))
	tr, sg, errCode := translateByThreeLayers(status, ve.Kind, extracted.Reasons, matchText, ve.Truncated)

	// 无上游原文的本地 400/404/413 等校验错误，若 ve.Message 为清晰可读的本地中文说明，优先用于第 2 段说明，避免泛化丢失字段提示。
	if extracted.Passthrough == "" && isDirectLocalDescription(ve, status) {
		cleanLocal := sanitizeOutboundErrorText(ve.Message, maskProjects)
		if cleanLocal != "" && !looksLikeRawInternalError(cleanLocal) {
			tr = truncateRunes(cleanLocal, 240)
		}
	}

	gemStatus := strings.TrimSpace(ve.Status)
	if gemStatus == "" || strings.ContainsAny(gemStatus, " \t\r\n") || !isStandardGeminiStatus(gemStatus) {
		gemStatus = geminiStatusForHTTP(status)
	}
	if status == http.StatusGatewayTimeout {
		gemStatus = "DEADLINE_EXCEEDED"
	}

	oaiType := openAITypeForVertex(status, ve.Kind)
	retryAfter := 0
	if (status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable) && ve.RetryAfter > 0 {
		retryAfter = ve.RetryAfter
	}

	return proxyError{
		HTTPStatus:   status,
		ErrorCode:    errCode,
		OpenAIType:   oaiType,
		GeminiStatus: gemStatus,
		Param:        ve.Param,
		RetryAfter:   retryAfter,
		Translation:  tr,
		Suggestion:   sg,
		Passthrough:  extracted.Passthrough,
		Details:      extracted.Details,
		Truncated:    ve.Truncated,
	}
}

func resolveHTTPStatusForVertex(ve *vertex.VertexError) int {
	if ve == nil {
		return http.StatusInternalServerError
	}
	if ve.Kind == "payload_too_large" || ve.Code == http.StatusRequestEntityTooLarge || isMaxBytesError(ve) {
		return http.StatusRequestEntityTooLarge
	}
	if ve.Code >= 400 && ve.Code <= 599 {
		return ve.Code
	}
	switch ve.Kind {
	case "invalid":
		return http.StatusBadRequest
	case "auth":
		return http.StatusBadGateway
	case "permission":
		return http.StatusForbidden
	case "notfound":
		return http.StatusNotFound
	case "ratelimit":
		return http.StatusTooManyRequests
	case "unavailable":
		return http.StatusServiceUnavailable
	case "network", "tool_transport":
		return http.StatusBadGateway
	case "timeout":
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

func openAITypeForVertex(status int, kind string) string {
	switch {
	case status == http.StatusUnauthorized:
		return transform.OpenAIErrTypeAuth
	case status == http.StatusForbidden || kind == "permission":
		return transform.OpenAIErrTypePermission
	case status == http.StatusTooManyRequests || kind == "ratelimit":
		return transform.OpenAIErrTypeRateLimit
	case status == http.StatusBadRequest || status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusRequestEntityTooLarge || kind == "invalid" || kind == "notfound" || kind == "payload_too_large":
		return transform.OpenAIErrTypeInvalidRequest
	default:
		return transform.OpenAIErrTypeServer
	}
}

func isStandardGeminiStatus(s string) bool {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "INVALID_ARGUMENT", "FAILED_PRECONDITION", "OUT_OF_RANGE",
		"UNAUTHENTICATED", "PERMISSION_DENIED", "NOT_FOUND", "ALREADY_EXISTS",
		"ABORTED", "RESOURCE_EXHAUSTED", "CANCELLED", "DATA_LOSS",
		"UNKNOWN", "INTERNAL", "UNIMPLEMENTED", "UNAVAILABLE", "DEADLINE_EXCEEDED":
		return true
	default:
		return false
	}
}

func isDirectLocalDescription(ve *vertex.VertexError, status int) bool {
	if ve == nil || strings.TrimSpace(ve.Message) == "" {
		return false
	}
	if ve.UpstreamResponse != "" || ve.LastUpstreamError != "" {
		return false
	}
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusRequestEntityTooLarge:
		return containsCJK(ve.Message)
	default:
		return false
	}
}

func containsCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

func looksLikeRawInternalError(s string) bool {
	lower := strings.ToLower(s)
	for _, needle := range []string{"runtime error", "panic", "goroutine", "eof", "connection reset", "broken pipe", "internal server error", "context canceled", "context deadline"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func suggestionForRetryTimeout(lastStatus int, reasons []string, rawText string) string {
	for _, reason := range reasons {
		switch strings.ToUpper(reason) {
		case "RATE_LIMIT_EXCEEDED", "QUOTA_EXCEEDED", "RESOURCE_EXHAUSTED":
			return "上游配额持续限流，请稍后再试、降低并发频率或切换其他模型/项目"
		case "SERVICE_DISABLED", "BILLING_DISABLED", "API_KEY_INVALID", "USER_PROJECT_DENIED":
			return "请先修正项目服务、结算或 API Key 配置后再重新发起请求"
		}
	}
	lower := strings.ToLower(rawText)
	switch {
	case lastStatus == http.StatusTooManyRequests || strings.Contains(lower, "resource_exhausted") || strings.Contains(lower, "quota"):
		return "上游配额持续限流，请稍后再试、降低并发频率或切换其他模型/项目"
	case lastStatus == http.StatusServiceUnavailable || lastStatus == http.StatusBadGateway || lastStatus >= 500:
		return "上游服务当前持续波动或过载，请稍后重试或切换其他模型"
	case strings.Contains(lower, "location is not supported"):
		return "可用出口地区持续受限，请稍后重试或联系管理员检查节点地域"
	default:
		return "请稍后重试、精简上下文，或适当调高请求超时设置"
	}
}

// ---- 三层翻译与建议字典（Google ErrorInfo.reason -> 关键词 -> HTTP 状态码） ----

func translateByThreeLayers(status int, kind string, reasons []string, matchText string, truncated bool) (translation, suggestion, errCode string) {
	// 第 1 层：Google ErrorInfo.reason 精确匹配
	for _, rawReason := range reasons {
		switch strings.ToUpper(strings.TrimSpace(rawReason)) {
		case "API_KEY_INVALID", "API_KEY_NOT_FOUND", "CREDENTIALS_MISSING", "ACCESS_TOKEN_EXPIRED", "ACCESS_TOKEN_TYPE_UNSUPPORTED":
			return "上游 API 密钥无效、已过期或缺失", "请检查所填 Google API Key 是否有效、未撤销且与当前项目匹配", "upstream_api_key_invalid"
		case "API_KEY_SERVICE_BLOCKED", "API_KEY_HTTP_REFERRER_BLOCKED", "API_KEY_ANDROID_APP_BLOCKED", "API_KEY_IOS_APP_BLOCKED":
			return "上游 API 密钥受限，当前服务或调用来源被密钥策略拦截", "请在 Google Cloud 控制台检查该 API Key 的应用限制与 API 访问白名单", "upstream_api_key_restricted"
		case "BILLING_DISABLED", "BILLING_ACCOUNT_NOT_FOUND":
			return "Google Cloud 项目未启用结算账号或结算已停用", "请前往 Google Cloud 控制台为该项目关联并启用有效的结算账号", "upstream_billing_disabled"
		case "SERVICE_DISABLED":
			return "该项目尚未启用 Vertex AI / Gemini 相关 API 服务", "请前往 Google Cloud 控制台为该项目启用 Vertex AI API 后稍等数分钟重试", "upstream_service_disabled"
		case "USER_PROJECT_DENIED", "CONSUMER_INVALID", "RESOURCE_PROJECT_INVALID":
			return "无权访问指定的 Google Cloud 项目或项目 ID 无效", "请核对项目 ID 是否正确，并确认当前凭据对该项目具备访问权限", "upstream_project_denied"
		case "CONSUMER_SUSPENDED", "GCP_SUSPENDED", "ACCOUNT_STATE_INVALID", "USER_BLOCKED_BY_ADMIN":
			return "关联的 Google Cloud 账号或项目已被暂停或受限", "请登录 Google Cloud 控制台核查账号状态与通知，或更换其他可用项目", "upstream_account_suspended"
		case "PERMISSION_DENIED", "IAM_PERMISSION_DENIED", "ACCESS_TOKEN_SCOPE_INSUFFICIENT", "RESOURCE_USAGE_RESTRICTION_VIOLATED", "ORG_RESTRICTION_VIOLATION":
			return "上游权限不足，当前凭据被拒绝访问目标资源", "请检查 IAM 权限、组织策略或更换拥有模型调用权限的项目凭据", "upstream_permission_denied"
		case "RATE_LIMIT_EXCEEDED", "QUOTA_EXCEEDED", "RESOURCE_EXHAUSTED":
			return "上游请求配额已耗尽或触发速率限制", "请稍后重试、降低并发频率，或为项目提升配额/轮换其他项目", "rate_limit_exceeded"
		case "MODEL_NOT_FOUND", "NOT_FOUND":
			return "请求的模型或上游资源不存在", "请核对模型名称拼写以及当前项目与地区是否支持该模型", "model_not_found"
		}
	}

	lower := strings.ToLower(matchText)

	// 第 2 层：高特异性错误关键词匹配
	switch {
	case truncated || containsAnySubstr(lower, "stream ended without finish reason", "stream incomplete"):
		return "上游流式连接意外中断（内容已截断）", "请重新发起请求", "upstream_stream_truncated"

	case status == http.StatusTooManyRequests || kind == "ratelimit":
		return "上游请求配额已耗尽或触发速率限制", "请稍后重试、降低并发频率，或为项目提升配额/轮换其他项目", "rate_limit_exceeded"

	case status == http.StatusRequestEntityTooLarge || kind == "payload_too_large" ||
		strings.Contains(lower, "payload too large") || strings.Contains(lower, "request body too large") || strings.Contains(lower, "entity too large"):
		return "请求体大小超出服务端允许上限", "请精简对话上下文或压缩图片、音频等附件体积后重试", "payload_too_large"

	case containsAnySubstr(lower, "api key not valid", "api key is invalid", "api key expired", "api key has expired",
		"api key was reported as leaked", "api key has been revoked", "api key not found", "api key is required",
		"request is missing a valid api key", "invalid api key", "invalid_api_key"):
		return "上游 API 密钥无效、已过期或已被撤销", "请检查所填 Google API Key 是否有效并重新生成或替换有效密钥", "upstream_api_key_invalid"

	case strings.Contains(lower, "billing account") && containsAnySubstr(lower, "disabled", "not enabled", "not found", "delinquent"):
		return "Google Cloud 项目未启用结算账号或结算已停用", "请前往 Google Cloud 控制台为该项目关联并启用有效的结算账号", "upstream_billing_disabled"

	case strings.Contains(lower, "api has not been enabled") || (strings.Contains(lower, "has not been used in project") && strings.Contains(lower, "disabled")):
		return "该项目尚未启用 Vertex AI / Gemini 相关 API 服务", "请前往 Google Cloud 控制台为该项目启用 Vertex AI API 后稍等数分钟重试", "upstream_service_disabled"

	case containsAnySubstr(lower, "user location is not supported", "location is not supported", "not available in your country", "region is not supported", "unsupported region"):
		return "当前出口地区不受 Google API 支持", "请稍后重试以自动切换可用出口地区，或联系管理员检查可用节点地域", "unsupported_location"

	case status < http.StatusInternalServerError && (containsAnySubstr(lower, "exceeds the maximum number of tokens", "input token count", "maximum context length",
		"context length exceeded", "too many tokens", "token limit", "content size limit", "exceeds the allowed token") ||
		(strings.Contains(lower, "max_tokens") && strings.Contains(lower, "exceed"))):
		return "请求上下文或 Token 数量超出模型上限", "请精简历史对话、缩减输入内容或附件体积，或调小输出长度限制后重试", "context_length_exceeded"

	case containsAnySubstr(lower, "thought_signature", "thoughtsignature", "thinking signature"):
		return "对话历史中的思考签名（thought_signature）缺失或无效", "请确保客户端原样回传上一轮回复或工具调用中的 thought_signature，或新开对话重试", "thought_signature_invalid"

	case containsAnySubstr(lower, "contents is required", "contents must not be empty", "contents cannot be empty",
		"at least one content", "messages must not be empty", "messages is required", "messages cannot be empty",
		"messages 不能为空", "contents 不能为空", "缺少有效消息") ||
		(strings.Contains(lower, "contents") && strings.Contains(lower, "empty")) ||
		(strings.Contains(lower, "messages") && strings.Contains(lower, "empty")):
		return "请求缺少有效的对话消息内容（messages/contents 为空）", "请至少提供一条非空对话消息后再重新发送请求", "empty_messages"

	case containsAnySubstr(lower, "function_declarations", "functiondeclaration", "functioncall", "function_call",
		"functionresponse", "function_response", "tool_choice", "tool_call", "tool call", "response_schema",
		"responseschema", "json_schema", "mixed tools", "schema") ||
		(status == http.StatusBadRequest && strings.Contains(matchText, "工具")):
		return "工具定义、调用历史或结构化输出 Schema 参数无效", "请检查 tools/functionCall/functionResponse 配对关系及 JSON Schema 定义是否符合规范", "invalid_tool_or_schema"

	case containsAnySubstr(lower, "mime_type", "mimetype", "mime type", "inline_data", "inlinedata", "file_data",
		"unable to process input image", "invalid image", "unsupported image", "unsupported audio", "unsupported media", "multimodal") ||
		(status == http.StatusBadRequest && containsAnySubstr(matchText, "图片", "音频", "多模态")):
		return "多模态媒体参数无效或格式不受支持", "请检查图片/音频/文件的 MIME 类型、Base64 编码完整性与大小限制后重试", "invalid_multimodal_input"

	case containsAnySubstr(lower, "thinking_budget", "thinkingbudget", "thinking_level", "thinkinglevel", "thinking_config", "thinkingconfig") ||
		(strings.Contains(lower, "thinking") && containsAnySubstr(lower, "not supported", "invalid", "unsupported")) ||
		(status == http.StatusBadRequest && strings.Contains(matchText, "思考")):
		return "思考模式参数不被当前模型支持或取值无效", "请调整思考强度配置、移除不支持的思考参数，或切换到支持思考能力的模型", "invalid_thinking_config"

	case containsAnySubstr(lower, "ending with a model turn", "end with a model turn", "last message must be from user",
		"must end with a user", "cannot end with a model"):
		return "当前模型不支持以 assistant / model 消息结尾（尾条预填充）", "请移除对话末尾的 assistant / model 消息，或开启末尾 prefill 转 user 消息后重试", "unsupported_model_turn_ending"

	case containsAnySubstr(lower, "publisher model", "model not found", "model does not exist") ||
		(strings.Contains(lower, "model") && !strings.Contains(lower, "model turn") && containsAnySubstr(lower, "not found", "does not exist", "is not found", "not supported")) ||
		containsAnySubstr(matchText, "模型不存在", "非文本模型"):
		return "请求的模型不存在或当前端点不支持该模型", "请调用 /models 核对可用模型名称，并确认所选模型与当前接口兼容", "model_not_found"

	case (strings.Contains(lower, "permission '") && strings.Contains(lower, "denied")) ||
		containsAnySubstr(lower, "caller does not have permission", "permission_denied", "permission denied"):
		return "上游权限不足，当前凭据被拒绝访问目标资源", "请检查项目 IAM 权限、API 启用状态或更换有效凭据后重试", "upstream_permission_denied"

	case status == http.StatusBadRequest && (containsAnySubstr(lower, "utf-8", "invalid json", "not valid json", "unexpected end of json") ||
		containsAnySubstr(matchText, "不是有效的 JSON", "JSON 解析", "JSON 格式")):
		return "请求体 JSON 格式无效或包含非法字符编码", "请确认请求体为合法的 UTF-8 编码 JSON 对象并检查字段类型", "invalid_json"

	case containsAnySubstr(lower, "empty response", "空响应"):
		return "上游返回空响应，未能生成有效内容", "请稍后重试，或调整提示词与模型参数后再试", "upstream_empty_response"

	case kind == "auth" && status == http.StatusBadGateway:
		return "上游服务凭据认证失败", "请稍后重试；如问题持续出现，请联系站点管理员检查上游凭据配置", "upstream_auth_failed"

	case containsAnySubstr(lower, "no exit nodes", "no nodes", "无可用出口节点", "当前无可用出口线路", "没有可用的出口代理节点", "节点池"):
		return "当前暂无可用的上游转发节点或出口线路", "请稍后重试，或联系站点管理员检查出口节点健康状态", "no_available_nodes"

	case containsAnySubstr(lower, "暂无可用的上游配置", "无可用上游配置", "no upstream"):
		return "服务端暂无可用的上游凭据或配置", "请联系站点管理员检查上游凭据与接入配置后重试", "upstream_not_configured"
	}

	// 第 3 层：HTTP 状态码兜底字典
	tr, sg := defaultTranslationAndSuggestion(status)
	return tr, sg, defaultErrorCodeForHTTP(status)
}

func containsAnySubstr(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// ---- 上游原文提取与防泄密清洗器 ----

type extractedUpstreamError struct {
	Passthrough string
	RawText     string
	Reasons     []string
	Details     []any
}

func extractUpstreamErrorInfo(rawUpstream string, detailsList []any, detailsMap map[string]any, maskProjects bool) extractedUpstreamError {
	var out extractedUpstreamError
	var rawDetails []any
	if len(detailsList) > 0 {
		rawDetails = detailsList
	}

	trimmed := strings.TrimSpace(rawUpstream)
	if trimmed != "" {
		if parsed, ok := parseUpstreamJSONError(trimmed); ok {
			if len(rawDetails) == 0 && len(parsed.Details) > 0 {
				rawDetails = parsed.Details
			}
			out.Reasons = parsed.Reasons
			out.RawText = parsed.Summary
		} else {
			out.RawText = extractNonJSONUpstreamSummary(trimmed)
		}
	}

	if len(rawDetails) == 0 && len(detailsMap) > 0 {
		rawDetails = []any{detailsMap}
	}
	if len(out.Reasons) == 0 && len(rawDetails) > 0 {
		out.Reasons = collectErrorInfoReasons(rawDetails)
	}
	if len(rawDetails) > 0 {
		out.Details = sanitizeErrorDetailsList(rawDetails, maskProjects)
	}
	if out.RawText != "" {
		cleaned := sanitizeOutboundErrorText(out.RawText, maskProjects)
		if cleaned != "" {
			out.Passthrough = truncateRunes(cleaned, maxPassthroughRunes)
		}
	}
	return out
}

type parsedUpstreamJSON struct {
	Status  string
	Message string
	Reasons []string
	Details []any
	Summary string
}

func parseUpstreamJSONError(raw string) (parsedUpstreamJSON, bool) {
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return parsedUpstreamJSON{}, false
	}
	return extractFromDecodedUpstream(decoded, 0)
}

func extractFromDecodedUpstream(v any, depth int) (parsedUpstreamJSON, bool) {
	if depth > 4 || v == nil {
		return parsedUpstreamJSON{}, false
	}
	switch t := v.(type) {
	case string:
		trimmed := strings.TrimSpace(t)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var nested any
			if json.Unmarshal([]byte(trimmed), &nested) == nil {
				return extractFromDecodedUpstream(nested, depth+1)
			}
		}
		if trimmed == "" {
			return parsedUpstreamJSON{}, false
		}
		return parsedUpstreamJSON{Message: trimmed, Summary: trimmed}, true
	case []any:
		for _, item := range t {
			if res, ok := extractFromDecodedUpstream(item, depth+1); ok {
				return res, true
			}
		}
		return parsedUpstreamJSON{}, false
	case map[string]any:
		errObj := t
		if sub, ok := t["error"].(map[string]any); ok {
			errObj = sub
		} else if subStr, ok := t["error"].(string); ok && strings.TrimSpace(subStr) != "" {
			return extractFromDecodedUpstream(subStr, depth+1)
		}

		status, _ := errObj["status"].(string)
		if status == "" {
			if typ, ok := errObj["type"].(string); ok {
				status = typ
			}
		}
		msg, _ := errObj["message"].(string)
		status = strings.TrimSpace(status)
		msg = strings.TrimSpace(msg)

		// 若 message 本身又套了一层转义 JSON，解包提取内部核心 message，禁止整坨转义 JSON 进入透传。
		if strings.HasPrefix(msg, "{") || strings.HasPrefix(msg, "[") {
			var inner any
			if json.Unmarshal([]byte(msg), &inner) == nil {
				if nested, ok := extractFromDecodedUpstream(inner, depth+1); ok {
					if nested.Message != "" {
						msg = nested.Message
					}
					if status == "" && nested.Status != "" {
						status = nested.Status
					}
				}
			}
		}

		var details []any
		switch d := errObj["details"].(type) {
		case []any:
			details = d
		case map[string]any:
			details = []any{d}
		}

		reasons := collectErrorInfoReasons(details)
		violations := collectFieldViolationSummaries(details, msg)

		if status == "" && msg == "" && len(reasons) == 0 && len(violations) == 0 {
			return parsedUpstreamJSON{}, false
		}

		var sb strings.Builder
		if status != "" && msg != "" {
			if strings.HasPrefix(strings.ToUpper(msg), strings.ToUpper(status)+":") {
				sb.WriteString(msg)
			} else {
				sb.WriteString(status)
				sb.WriteString(": ")
				sb.WriteString(msg)
			}
		} else if msg != "" {
			sb.WriteString(msg)
		} else {
			sb.WriteString(status)
		}

		if len(violations) > 0 {
			if sb.Len() > 0 {
				sb.WriteString("; ")
			}
			sb.WriteString(strings.Join(violations, "; "))
		}

		if len(reasons) > 0 {
			var extraReasons []string
			upperNow := strings.ToUpper(sb.String())
			for _, r := range reasons {
				if r != "" && !strings.EqualFold(r, status) && !strings.Contains(upperNow, "["+strings.ToUpper(r)+"]") {
					extraReasons = append(extraReasons, r)
				}
			}
			if len(extraReasons) > 0 {
				if sb.Len() > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteByte('[')
				sb.WriteString(strings.Join(extraReasons, ", "))
				sb.WriteByte(']')
			}
		}

		return parsedUpstreamJSON{
			Status:  status,
			Message: msg,
			Reasons: reasons,
			Details: details,
			Summary: sb.String(),
		}, true
	default:
		return parsedUpstreamJSON{}, false
	}
}

func collectErrorInfoReasons(details []any) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, item := range details {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["@type"].(string)
		reason, _ := m["reason"].(string)
		reason = strings.TrimSpace(reason)
		if reason == "" {
			continue
		}
		if typ != "" && !strings.Contains(typ, "ErrorInfo") {
			continue
		}
		if _, dup := seen[reason]; !dup {
			seen[reason] = struct{}{}
			out = append(out, reason)
		}
	}
	return out
}

func collectFieldViolationSummaries(details []any, msg string) []string {
	lowerMsg := strings.ToLower(msg)
	var out []string
	for _, item := range details {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fvs, ok := m["fieldViolations"].([]any)
		if !ok {
			continue
		}
		for _, fv := range fvs {
			fm, ok := fv.(map[string]any)
			if !ok {
				continue
			}
			field, _ := fm["field"].(string)
			desc, _ := fm["description"].(string)
			field = strings.TrimSpace(field)
			desc = strings.TrimSpace(desc)
			if field == "" && desc == "" {
				continue
			}
			if desc != "" && strings.Contains(lowerMsg, strings.ToLower(desc)) {
				continue
			}
			if field != "" && desc != "" {
				out = append(out, field+": "+desc)
			} else if desc != "" {
				out = append(out, desc)
			} else {
				out = append(out, field)
			}
			if len(out) >= 3 {
				return out
			}
		}
	}
	return out
}

var (
	htmlTitlePattern = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	htmlTagPattern   = regexp.MustCompile(`(?is)<(?:script|style)[^>]*>.*?</(?:script|style)>|<[^>]+>`)
)

func extractNonJSONUpstreamSummary(raw string) string {
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") || strings.Contains(lower, "<body") {
		if m := htmlTitlePattern.FindStringSubmatch(raw); len(m) > 1 {
			if title := collapseSpaces(m[1]); title != "" {
				return title
			}
		}
		stripped := collapseSpaces(htmlTagPattern.ReplaceAllString(raw, " "))
		return stripped
	}
	return collapseSpaces(raw)
}

var (
	errCredSecretPattern     = regexp.MustCompile(`(?i)\b(?:(?:vxe1|vx1|vpriv1)\.[A-Za-z0-9_-]{8,}|(?:dp1|ds1|st1|dn1)\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}|AIza[A-Za-z0-9_-]{16,}|AQ\.[A-Za-z0-9._-]{12,}|ya29\.[A-Za-z0-9._-]{12,}|sk-[A-Za-z0-9_-]{8,})`)
	errBearerPattern         = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{6,}`)
	errQuerySecretPattern    = regexp.MustCompile(`(?i)([?&](?:key|api[-_]?key|apikey|token|access_token|secret|password|auth|continuationToken)=)[^&\s"'<>]+`)
	errKVSecretPattern       = regexp.MustCompile(`(?i)("?(?:continuationToken|continuation_token|(?:x-goog-)?api[-_]?key|client_?secret|refresh_?token|access_?token|private_?key|password)"?\s*[:=]\s*"?)[^"\s,&}\]]+`)
	errProxyURIPattern       = regexp.MustCompile(`(?i)\b(?:socks5h?|socks4a?|ss|ssr|vmess|vless|trojan|hysteria2?|tuic|wireguard|wg)://[^\s"'<>]+`)
	errAuthURLPattern        = regexp.MustCompile(`(?i)\bhttps?://[^\s/@"'<>]+:[^\s/@"'<>]*@[^\s"'<>]+`)
	errInternalURLPattern    = regexp.MustCompile(`(?i)\bhttps?://(?:localhost|127\.\d+\.\d+\.\d+|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+|169\.254\.\d+\.\d+|\[::1\]|0\.0\.0\.0)(?::\d+)?(?:/[^\s"'<>]*)?`)
	errNetDialPattern        = regexp.MustCompile(`(?i)\b(?:proxyconnect|dial|read|write)\s+(?:tcp[46]?|udp[46]?)\s+[^\s,;]+(?:\s*->\s*[^\s,;]+)?\s*:?`)
	errInternalIPPattern     = regexp.MustCompile(`(?i)(?:\b(?:127\.\d+\.\d+\.\d+|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+|169\.254\.\d+\.\d+|0\.0\.0\.0|localhost)|\[::1\])(?::\d+)?`)
	errGoroutineStackPattern = regexp.MustCompile(`(?s)goroutine\s+\d+\s+\[.*`)
	errGoModulePattern       = regexp.MustCompile(`(?i)github\.com/akiyamayosomi/[^\s"'<>]+`)
	errGoFileLinePattern     = regexp.MustCompile(`\b[A-Za-z0-9_./\\-]+\.go:\d+(?:\s+\+0x[0-9a-fA-F]+)?`)
	errAbsFilePathPattern    = regexp.MustCompile(`(?:[A-Za-z]:\\|/(?:home|root|var|etc|opt|srv|app|usr|tmp)/)[^\s"'<>]+`)
	errSQLitePattern         = regexp.MustCompile(`(?i)(?:sqlite(?:3)?[_:\s-][^\n;|]*|database is locked|no such table:?\s*\S*|sql:\s*[^\n;|]+)`)
	errAdminPathPattern      = regexp.MustCompile(`(?i)(?:/api/admin(?:/[^\s"'<>]*)?|/[A-Za-z0-9_-]{16}/api(?:/[^\s"'<>]*)?|/admin(?:/[^\s"'<>]*)?)`)
	errNodeTagPattern        = regexp.MustCompile(`(?i)\[(?:Express|Node|Exit|Entry|Arena|Race)\]\s*[^\s,;|]+`)
	errNodeKVPattern         = regexp.MustCompile(`(?i)\b(?:exit_node|proxy_node|entry_node|node_name|node_uri|upstream_node)\s*=\s*[^\s,;|]+`)
	errExpressPrefixPattern  = regexp.MustCompile(`(?i)\bExpress\s+(?:returned(?:\s+HTTP\s+\d+)?|upstream\s+failed)\s*:?\s*`)
	errInternalTermPattern   = regexp.MustCompile(`(?i)\b(?:streamScan(?:ner)?|PublicRace|ExpressRace|VertexAIClient|RaceEngine|exitpool|entrypool)\b`)
	errArenaWordPattern      = regexp.MustCompile(`(?i)\bArena\b`)
	errPersonalProjPathPat   = regexp.MustCompile(`(?i)\bprojects/[A-Za-z0-9._-]+`)
	errPersonalInProjPat     = regexp.MustCompile(`(?i)\b(in\s+project\s+['"]?)[A-Za-z0-9][A-Za-z0-9._-]{2,}(['"]?)`)
	errPersonalQuotedProjPat = regexp.MustCompile(`(?i)\b(project\s+['"])[A-Za-z0-9][A-Za-z0-9._-]{2,}(['"])`)
)

// sanitizeOutboundErrorText 对外输出前执行全量防泄密清洗。
// maskProjects=true（个人服务）额外执行 projects/<id> -> projects/[REDACTED] 兜底脱敏；
// maskProjects=false（公共服务）保留用户自己提交的 project_id。
func sanitizeOutboundErrorText(raw string, maskProjects bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = errGoroutineStackPattern.ReplaceAllString(s, "")
	s = errCredSecretPattern.ReplaceAllString(s, "[REDACTED]")
	s = errBearerPattern.ReplaceAllString(s, "Bearer [REDACTED]")
	s = errQuerySecretPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = errKVSecretPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = errProxyURIPattern.ReplaceAllString(s, "[REDACTED_URI]")
	s = errAuthURLPattern.ReplaceAllString(s, "[REDACTED_URI]")
	s = errInternalURLPattern.ReplaceAllString(s, "[REDACTED_URI]")
	s = errNetDialPattern.ReplaceAllString(s, "上游网络连接异常:")
	s = errInternalIPPattern.ReplaceAllString(s, "[REDACTED_ADDR]")
	s = errGoModulePattern.ReplaceAllString(s, "")
	s = errGoFileLinePattern.ReplaceAllString(s, "")
	s = errAbsFilePathPattern.ReplaceAllString(s, "[REDACTED_PATH]")
	s = errSQLitePattern.ReplaceAllString(s, "服务端存储访问异常")
	s = errAdminPathPattern.ReplaceAllString(s, "[REDACTED_PATH]")
	s = errNodeTagPattern.ReplaceAllString(s, "")
	s = errNodeKVPattern.ReplaceAllString(s, "")
	s = errExpressPrefixPattern.ReplaceAllString(s, "")
	s = errInternalTermPattern.ReplaceAllString(s, "upstream")
	s = errArenaWordPattern.ReplaceAllString(s, "代理服务")
	if maskProjects {
		s = errPersonalProjPathPat.ReplaceAllString(s, "projects/[REDACTED]")
		s = errPersonalInProjPat.ReplaceAllString(s, "${1}[REDACTED]${2}")
		s = errPersonalQuotedProjPat.ReplaceAllString(s, "${1}[REDACTED]${2}")
	}
	// 防止透传原文内的 " | " 破坏统一四段式分隔结构。
	s = strings.ReplaceAll(s, " | ", " / ")
	s = collapseSpaces(s)
	s = strings.Trim(s, ":;,- ")
	return s
}

func sanitizeErrorDetailsList(list []any, maskProjects bool) []any {
	if len(list) == 0 {
		return nil
	}
	out := make([]any, 0, len(list))
	for _, item := range list {
		out = append(out, sanitizeErrorDetailValue("", item, maskProjects, 0))
	}
	return out
}

func isSensitiveDetailKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "api_key", "apikey", "key", "token", "access_token", "refresh_token", "client_secret",
		"private_key", "password", "authorization", "continuationtoken", "continuation_token",
		"node_uri", "node_name", "exit_node", "entry_node", "proxy_uri":
		return true
	default:
		return false
	}
}

func isProjectDetailKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "consumer", "project", "project_id", "projectid", "resource_project":
		return true
	default:
		return false
	}
}

func sanitizeErrorDetailValue(key string, v any, maskProjects bool, depth int) any {
	if depth > 8 || v == nil {
		return v
	}
	switch t := v.(type) {
	case string:
		if isSensitiveDetailKey(key) {
			return "[REDACTED]"
		}
		if maskProjects && isProjectDetailKey(key) {
			if errPersonalProjPathPat.MatchString(t) {
				return errPersonalProjPathPat.ReplaceAllString(t, "projects/[REDACTED]")
			}
			return "[REDACTED]"
		}
		return sanitizeOutboundErrorText(t, maskProjects)
	case []any:
		res := make([]any, len(t))
		for i, item := range t {
			res[i] = sanitizeErrorDetailValue(key, item, maskProjects, depth+1)
		}
		return res
	case map[string]any:
		res := make(map[string]any, len(t))
		for k, val := range t {
			res[k] = sanitizeErrorDetailValue(k, val, maskProjects, depth+1)
		}
		return res
	default:
		return v
	}
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes])) + "..."
}

// ---- 统一错误输出与三档响应形式落地 ----

func applyCommonErrorHeaders(w http.ResponseWriter, spec proxyError, asChatReply bool) {
	if code := spec.errorCode(); code != "" {
		w.Header().Set(proxyErrorCodeHeader, code)
	}
	if asChatReply {
		return
	}
	if spec.Allow != "" {
		w.Header().Set("Allow", spec.Allow)
	}
	if spec.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(spec.RetryAfter))
	}
}

// markLogicalErrorStatus 记录统计/失败诊断用的真实逻辑失败状态码，
// 即使对下游因 chat_reply 模式输出 HTTP 200，后台状态仍保真。
func markLogicalErrorStatus(w http.ResponseWriter, status int) {
	if sw, ok := w.(*statusWriter); ok && status >= 400 {
		sw.logicalStatus = status
	}
}

// writeProxyError 按协议与生效的 error_response_mode 写出错误响应（标准 HTTP 错误或 HTTP 200 聊天回复）。
// 返回逻辑失败的真实 HTTP 状态码（供统计记账保真）。
func writeProxyError(w http.ResponseWriter, ctx context.Context, r *http.Request, proto errorProtocol, spec proxyError) int {
	logicalStatus := spec.status()
	markLogicalErrorStatus(w, logicalStatus)

	rc, hasRC := errorRenderContextFrom(ctx)
	if !hasRC && r != nil {
		rc = inferErrorRenderContext(r, nil)
	}
	mode := effectiveErrorResponseMode(ctx, rc.Cfg)

	if shouldRenderAsChatReply(mode, rc.IsGenerate, rc.NoChatReply, spec) {
		isStream := rc.IsStream
		model := rc.Model
		if proto == errorProtoOpenAI && r != nil && model == "" && !isStream {
			if probedStream, probedModel, ok := probeOpenAIStreamAndModel(r); ok {
				isStream = probedStream
				if probedModel != "" {
					model = probedModel
				}
			}
		}
		writeChatReplyError(w, proto, isStream, model, spec)
		return logicalStatus
	}

	applyCommonErrorHeaders(w, spec, false)
	if proto == errorProtoOpenAI {
		_ = writeJSON(w, logicalStatus, spec.openAIPayload())
	} else {
		_ = writeJSON(w, logicalStatus, spec.geminiPayload())
	}
	return logicalStatus
}

// writeChatReplyError 在 POST 生成接口且未写响应头前，以 HTTP 200 标准 assistant/model 聊天回复承载统一错误文案。
// 流式推完正文后正常收尾（OpenAI 补 [DONE]），绝不追加易导致前端清空消息的 error 帧。
func writeChatReplyError(w http.ResponseWriter, proto errorProtocol, isStream bool, model string, spec proxyError) {
	applyCommonErrorHeaders(w, spec, true)
	msg := spec.formattedMessage()
	if strings.TrimSpace(model) == "" {
		model = defaultChatReplyName
	}

	if proto == errorProtoOpenAI {
		respID := transform.NewOpenAIRequestID()
		created := time.Now().Unix()
		stop := "stop"
		if isStream {
			sw := newSSEWriter(w, "text/event-stream; charset=utf-8")
			_ = sw.writeJSON(transform.OpenAIChatResponse{
				ID:      respID,
				Object:  transform.OpenAIObjectChunk,
				Created: created,
				Model:   model,
				Choices: []transform.OpenAIChoice{{
					Index:        0,
					Delta:        &transform.OpenAIDelta{Role: "assistant", Content: msg},
					FinishReason: nil,
				}},
			})
			_ = sw.writeJSON(transform.OpenAIChatResponse{
				ID:      respID,
				Object:  transform.OpenAIObjectChunk,
				Created: created,
				Model:   model,
				Choices: []transform.OpenAIChoice{{
					Index:        0,
					Delta:        &transform.OpenAIDelta{},
					FinishReason: &stop,
				}},
			})
			_ = sw.writeBytes(openAIStreamDoneBytes)
			return
		}
		_ = writeJSON(w, http.StatusOK, transform.OpenAIChatResponse{
			ID:      respID,
			Object:  transform.OpenAIObjectComplete,
			Created: created,
			Model:   model,
			Choices: []transform.OpenAIChoice{{
				Index:        0,
				Message:      &transform.OpenAIMessage{Role: "assistant", Content: msg},
				FinishReason: &stop,
			}},
			Usage: &transform.OpenAIUsage{},
		})
		return
	}

	// Gemini 协议
	if isStream {
		sw := newSSEWriter(w, "text/event-stream; charset=utf-8")
		_ = sw.writeJSON(map[string]any{
			"candidates": []map[string]any{{
				"content": map[string]any{
					"role":  "model",
					"parts": []map[string]any{{"text": msg}},
				},
				"finishReason": "STOP",
				"index":        0,
			}},
		})
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{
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

func probeOpenAIStreamAndModel(r *http.Request) (stream bool, model string, ok bool) {
	if r == nil || r.Body == nil || r.Method != http.MethodPost {
		return false, "", false
	}
	var probe struct {
		Stream bool   `json:"stream"`
		Model  string `json:"model"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&probe); err != nil {
		return false, "", false
	}
	return probe.Stream, strings.TrimSpace(probe.Model), true
}

// inferErrorRenderContext 从原始请求路径推断错误渲染上下文（用于尚未进入业务 handler 的中间件如 429/500/404）。
func inferErrorRenderContext(r *http.Request, cfg config.ConfigProvider) errorRenderContext {
	if r == nil {
		return errorRenderContext{Cfg: cfg, MaskProjects: true}
	}
	if rc, ok := errorRenderContextFrom(r.Context()); ok {
		if rc.Cfg == nil {
			rc.Cfg = cfg
		}
		return rc
	}
	norm := normalizePublicAPIPath(r.URL.Path)
	rc := errorRenderContext{
		Proto:        errorProtocolForPath(norm),
		Cfg:          cfg,
		MaskProjects: true,
	}
	lower := strings.ToLower(norm)
	if strings.HasPrefix(lower, "/express/no/") {
		rc.NoChatReply = true
		rc.MaskProjects = false
	} else if strings.HasPrefix(lower, "/express/yes/") {
		rc.MaskProjects = false
		if strings.Contains(lower, "/takeover-mode/") {
			rc.TakeoverMode = true
		}
	} else if strings.HasPrefix(lower, personalTakeoverPrefix) {
		rc.TakeoverMode = true
	} else if cfg != nil {
		settings := cfg.ExpressSettings()
		if settings.PrivateEnabled && settings.PrivatePath != "" && strings.HasPrefix(norm, "/"+settings.PrivatePath+"/yes/") {
			rc.MaskProjects = false
			if strings.Contains(lower, "/takeover-mode/") {
				rc.TakeoverMode = true
			}
		}
	}
	if r.Method == http.MethodPost {
		switch {
		case isOpenAIPath(norm):
			rc.Proto = errorProtoOpenAI
			rc.IsGenerate = true
		case strings.HasSuffix(norm, ":streamGenerateContent"):
			rc.Proto = errorProtoGemini
			rc.IsGenerate = true
			rc.IsStream = true
		case strings.HasSuffix(norm, ":generateContent"):
			rc.Proto = errorProtoGemini
			rc.IsGenerate = true
			rc.IsStream = false
		}
	}
	return rc
}

func errorProtocolForPath(p string) errorProtocol {
	if isOpenAIPath(p) {
		return errorProtoOpenAI
	}
	return errorProtoGemini
}

// writeNotFoundError 为公开/API 未命中路径输出统一三段式 404 错误（消灭裸 adminErr）。
func writeNotFoundError(w http.ResponseWriter, r *http.Request) {
	proto := errorProtoGemini
	if r != nil && r.URL != nil {
		proto = errorProtocolForPath(normalizePublicAPIPath(r.URL.Path))
	}
	spec := proxyError{
		HTTPStatus:   http.StatusNotFound,
		ErrorCode:    "not_found",
		OpenAIType:   transform.OpenAIErrTypeInvalidRequest,
		GeminiStatus: vertex.StatusNotFound,
		Translation:  "请求的接口路径或资源不存在",
		Suggestion:   "请检查请求 URL 路径、API 版本及端点配置是否正确",
	}
	applyCommonErrorHeaders(w, spec, false)
	if proto == errorProtoOpenAI {
		_ = writeJSON(w, http.StatusNotFound, spec.openAIPayload())
		return
	}
	_ = writeJSON(w, http.StatusNotFound, spec.geminiPayload())
}

// writeMethodNotAllowedError 输出统一三段式 405 错误并强制附带 Allow 响应头。
func writeMethodNotAllowedError(w http.ResponseWriter, proto errorProtocol, allow string) {
	spec := proxyError{
		HTTPStatus:   http.StatusMethodNotAllowed,
		ErrorCode:    "method_not_allowed",
		OpenAIType:   transform.OpenAIErrTypeInvalidRequest,
		GeminiStatus: vertex.StatusInvalidArgument,
		Allow:        allow,
		Translation:  fmt.Sprintf("当前端点不支持该 HTTP 请求方法（仅允许 %s）", allow),
		Suggestion:   "请参考响应头 Allow 改用受支持的 HTTP 方法重新请求",
	}
	applyCommonErrorHeaders(w, spec, false)
	if proto == errorProtoOpenAI {
		_ = writeJSON(w, http.StatusMethodNotAllowed, spec.openAIPayload())
		return
	}
	_ = writeJSON(w, http.StatusMethodNotAllowed, spec.geminiPayload())
}

// writeStructuredLocalError 输出统一三段式本地错误（支持根据上下文生效的 error_response_mode）。
func writeStructuredLocalError(w http.ResponseWriter, r *http.Request, proto errorProtocol, status int, errCode, param, translation, suggestion string, retryAfter int, authGuide bool) int {
	spec := proxyError{
		HTTPStatus:   status,
		ErrorCode:    errCode,
		OpenAIType:   defaultOpenAITypeForHTTP(status),
		GeminiStatus: geminiStatusForHTTP(status),
		Param:        param,
		RetryAfter:   retryAfter,
		Translation:  translation,
		Suggestion:   suggestion,
		AuthGuide:    authGuide,
	}
	var ctx context.Context
	if r != nil {
		ctx = r.Context()
	}
	return writeProxyError(w, ctx, r, proto, spec)
}

// writeSSEErrorFrame 在 SSE 响应头已发送后写出协议匹配的错误事件帧（并在 OpenAI 协议下补 [DONE]）。
func writeSSEErrorFrame(w http.ResponseWriter, proto errorProtocol, spec proxyError) {
	var payload any
	if proto == errorProtoOpenAI {
		payload = spec.openAIPayload()
	} else {
		payload = spec.geminiPayload()
	}
	data, err := jsonx.MarshalSSEData(payload)
	if err != nil {
		return
	}
	releaseDeadline, _ := applyWriteDeadline(w, sseWriteTimeout)
	_, writeErr := w.Write(data)
	if writeErr == nil && proto == errorProtoOpenAI {
		_, writeErr = w.Write(openAIStreamDoneBytes)
	}
	if writeErr == nil {
		_ = http.NewResponseController(w).Flush()
	}
	releaseDeadline(writeErr == nil)
}

// formatRetryTimeoutAuditDetail 生成记入 usage_log.error_reason 的持续重试超时摘要（含最后一次上游失败信息）。
func formatRetryTimeoutAuditDetail(ctx context.Context, ve *vertex.VertexError) string {
	if ve == nil || ve.RetryCount <= 0 {
		return ""
	}
	maskProjects := shouldMaskProjectsForContext(ctx)
	lastSource := strings.TrimSpace(ve.LastUpstreamError)
	if lastSource == "" {
		lastSource = strings.TrimSpace(ve.UpstreamResponse)
	}
	extracted := extractUpstreamErrorInfo(lastSource, ve.DetailsList, ve.Details, maskProjects)
	var b strings.Builder
	fmt.Fprintf(&b, "request deadline exceeded after %d attempts", ve.RetryCount)
	if ve.LastUpstreamStatus > 0 {
		fmt.Fprintf(&b, " (last HTTP %d)", ve.LastUpstreamStatus)
	}
	if extracted.Passthrough != "" {
		b.WriteString(": ")
		b.WriteString(truncateRunes(extracted.Passthrough, 300))
	}
	return b.String()
}

const maxPublicStatusPassthroughRunes = 320

var (
	formattedProxyErrorPattern = regexp.MustCompile(`^HTTP\s+(\d{3})\s*\|\s*(.+)$`)
	retryTimeoutAuditPattern   = regexp.MustCompile(`(?i)^request deadline exceeded after (\d+) attempts(?:\s*\(last HTTP (\d{3})\))?(?::\s*(.*))?$`)
)

// isFormattedProxyError 判断文本是否已符合标准三段式或四段式错误格式（HTTP <code> | ... | ...）。
func isFormattedProxyError(raw string) bool {
	s := strings.TrimSpace(raw)
	if !formattedProxyErrorPattern.MatchString(s) {
		return false
	}
	return len(strings.Split(s, " | ")) >= 3
}

// formatStructuredLocalErrorMessage 生成标准三段式本地错误文案（与 writeStructuredLocalError 输出一致）。
func formatStructuredLocalErrorMessage(status int, translation, suggestion string) string {
	return (proxyError{
		HTTPStatus:  status,
		Translation: translation,
		Suggestion:  suggestion,
	}).formattedMessage()
}

// errorReasonForUsageLog 在保留既有哨兵判断的前提下，尽量将精确的四段式/三段式错误文案留存给 usage_log.error_reason。
func errorReasonForUsageLog(ctx context.Context, ve *vertex.VertexError, terminalDetail string) string {
	trimmed := strings.TrimSpace(terminalDetail)
	if trimmed == downstreamWriteFailed ||
		trimmed == errUpdateDrain.Error() ||
		trimmed == errStoppedByAdmin.Error() ||
		trimmed == "client canceled request" ||
		strings.HasPrefix(trimmed, upstreamCanceledDetailPrefix) ||
		strings.HasPrefix(strings.ToLower(trimmed), "safety block:") {
		return terminalDetail
	}
	if ve == nil {
		return terminalDetail
	}
	if errors.Is(ve, errUpdateDrain) {
		return errUpdateDrain.Error()
	}
	if errors.Is(ve, errStoppedByAdmin) {
		return errStoppedByAdmin.Error()
	}
	if ctx != nil && ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return "client canceled request"
	}
	if isSafetyBlock(ve) {
		return "safety block: " + ve.Message
	}
	return buildProxyErrorFromVertex(ctx, ve).formattedMessage()
}

// cleanPublicStatusSegment 对公开状态页单段报错文案执行严格脱敏（保留公共 project_id，屏蔽密钥/内部地址/堆栈/SQLite）。
// extraStrict=true 用于请求非法场景，额外屏蔽公网 IP、长 JSON 片段并替换遗留词。
func cleanPublicStatusSegment(raw string, extraStrict bool) string {
	s := sanitizeOutboundErrorText(raw, false)
	if extraStrict {
		s = publicJSONBlobPat.ReplaceAllString(s, "[已省略请求体片段]")
		s = publicIPv4Pattern.ReplaceAllString(s, "[REDACTED_IP]")
		s = publicIPv6Pattern.ReplaceAllString(s, "[REDACTED_IP]")
		s = strings.ReplaceAll(s, "本地拦截", "请求非法")
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	return collapseSpaces(s)
}

// sanitizePublicStatusPlainText 对非四段式的简短状态说明执行严格脱敏（保留公共 project_id）。
func sanitizePublicStatusPlainText(raw string) string {
	s := cleanPublicStatusSegment(raw, false)
	return truncateRunes(s, maxPublicStatusPassthroughRunes)
}

// formatPublicStatusUnifiedError 将新老记录中的失败原因规范化为一行标准四段式（有上游原文）或三段式（无上游原文）。
// 公共状态页不脱敏 project_id（maskProjects=false），但严格脱敏所有密钥、内网/节点地址、代理 URI、管理路径、堆栈与 SQLite 报错，
// 并将透传原文控制在 ~320 字符以内防止撑爆详情弹窗。
func formatPublicStatusUnifiedError(status int, reason, rawDetail string, isLocalIntercept bool) string {
	trimmed := strings.TrimSpace(rawDetail)

	// 1. 已是标准四段式/三段式的新记录：分段严格脱敏并控制透传长度后直接返回。
	if isFormattedProxyError(trimmed) {
		parts := strings.Split(trimmed, " | ")
		head := collapseSpaces(parts[0])
		code := status
		if m := formattedProxyErrorPattern.FindStringSubmatch(head); len(m) > 1 {
			if parsed, err := strconv.Atoi(m[1]); err == nil && parsed >= 400 && parsed <= 599 {
				code = parsed
			}
		}
		if code < 400 || code > 599 {
			code = http.StatusInternalServerError
			if isLocalIntercept {
				code = http.StatusBadRequest
			}
		}
		tr := cleanPublicStatusSegment(parts[1], isLocalIntercept)
		sg := cleanPublicStatusSegment(parts[2], isLocalIntercept)
		defTr, defSg := defaultTranslationAndSuggestion(code)
		if tr == "" {
			tr = defTr
		}
		if sg == "" {
			sg = defSg
		}
		if len(parts) >= 4 {
			rest := strings.TrimSpace(strings.Join(parts[3:], "; "))
			pt := cleanPublicStatusSegment(rest, isLocalIntercept)
			pt = truncateRunes(pt, maxPublicStatusPassthroughRunes)
			if pt != "" {
				return fmt.Sprintf("HTTP %d | %s | %s | %s", code, tr, sg, pt)
			}
		}
		return fmt.Sprintf("HTTP %d | %s | %s", code, tr, sg)
	}

	// 2. 兼容老记录：管理员强制停止 / 版本更新 / 重试超时 / 流式意外中断 / 请求非法 / 原始上游报错。
	pubCtx := withErrorRenderContext(context.Background(), errorRenderContext{MaskProjects: false})
	if trimmed == errUpdateDrain.Error() {
		return buildProxyErrorFromVertex(pubCtx, updateDrainError()).formattedMessage()
	}
	if trimmed == errStoppedByAdmin.Error() {
		return buildProxyErrorFromVertex(pubCtx, vertex.NewUnavailableError("请求已被管理员强制停止", errStoppedByAdmin)).formattedMessage()
	}

	if isLocalIntercept {
		code := status
		lower := strings.ToLower(trimmed)
		if code < 400 || code > 599 {
			if strings.Contains(lower, "too large") || strings.Contains(lower, "413") {
				code = http.StatusRequestEntityTooLarge
			} else {
				code = http.StatusBadRequest
			}
		}
		clean := cleanPublicStatusSegment(trimmed, true)
		lowerClean := strings.ToLower(clean)
		switch {
		case lowerClean == "invalid request body":
			return formatStructuredLocalErrorMessage(code, "请求体 JSON 格式无效或包含非法字符编码", "请确认请求体为合法的 UTF-8 编码 JSON 对象并检查字段类型")
		case lowerClean == "request body too large":
			return formatStructuredLocalErrorMessage(http.StatusRequestEntityTooLarge, "请求体大小超出服务端允许上限", "请精简对话上下文或压缩图片、音频等附件体积后重试")
		}
		tr, sg, _ := translateByThreeLayers(code, "", nil, clean, false)
		if clean != "" && containsCJK(clean) && !looksLikeRawInternalError(clean) {
			tr = truncateRunes(clean, 240)
		}
		return formatStructuredLocalErrorMessage(code, tr, sg)
	}

	// 老记录持续重试撞超时："request deadline exceeded after N attempts (last HTTP M): <raw>"
	if m := retryTimeoutAuditPattern.FindStringSubmatch(trimmed); len(m) > 1 {
		attempts, _ := strconv.Atoi(m[1])
		lastHTTP, _ := strconv.Atoi(m[2])
		rawUpstream := strings.TrimSpace(m[3])
		ve := &vertex.VertexError{
			Code:               http.StatusGatewayTimeout,
			Status:             "DEADLINE_EXCEEDED",
			Kind:               "timeout",
			RetryCount:         attempts,
			LastUpstreamStatus: lastHTTP,
			LastUpstreamError:  rawUpstream,
		}
		spec := buildProxyErrorFromVertex(pubCtx, ve)
		spec.Passthrough = truncateRunes(spec.Passthrough, maxPublicStatusPassthroughRunes)
		return spec.formattedMessage()
	}

	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "stream ended without finish reason") ||
		strings.Contains(lower, "stream incomplete") ||
		strings.Contains(trimmed, "上游流式连接意外中断") {
		code := status
		if code < 400 || code > 599 {
			code = http.StatusBadGateway
		}
		return formatStructuredLocalErrorMessage(code, "上游流式连接意外中断（内容已截断）", "请重新发起请求")
	}

	code := status
	if code < 400 || code > 599 {
		if strings.HasPrefix(lower, "request deadline exceeded") {
			code = http.StatusGatewayTimeout
		} else {
			code = http.StatusInternalServerError
		}
	}

	if code == http.StatusGatewayTimeout && (trimmed == "" || lower == "request deadline exceeded" || trimmed == cancellationMessage) {
		defTr, defSg := defaultTranslationAndSuggestion(http.StatusGatewayTimeout)
		return formatStructuredLocalErrorMessage(http.StatusGatewayTimeout, defTr, defSg)
	}

	// 其余老记录：用 extractUpstreamErrorInfo + translateByThreeLayers 动态转为四段式/三段式。
	rawForExtract := trimmed
	if strings.HasPrefix(lower, "request deadline exceeded:") {
		rawForExtract = strings.TrimSpace(trimmed[len("request deadline exceeded:"):])
	}
	extracted := extractUpstreamErrorInfo(rawForExtract, nil, nil, false)
	matchText := strings.TrimSpace(strings.Join([]string{extracted.RawText, rawForExtract, reason}, " "))
	tr, sg, _ := translateByThreeLayers(code, "", extracted.Reasons, matchText, false)
	pt := truncateRunes(extracted.Passthrough, maxPublicStatusPassthroughRunes)
	if pt != "" {
		return fmt.Sprintf("HTTP %d | %s | %s | %s", code, tr, sg, pt)
	}
	return fmt.Sprintf("HTTP %d | %s | %s", code, tr, sg)
}

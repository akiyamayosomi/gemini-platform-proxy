// Package vertex 实现与 Google Vertex Express REST/SSE 端点交互的核心请求循环。
package vertex

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

// gRPC 错误状态字符串。
const (
	StatusInvalidArgument   = "INVALID_ARGUMENT"
	StatusNotFound          = "NOT_FOUND"
	StatusPermissionDenied  = "PERMISSION_DENIED"
	StatusResourceExhausted = "RESOURCE_EXHAUSTED"
	StatusInternal          = "INTERNAL"
	StatusUnavailable       = "UNAVAILABLE"
	StatusUnauthenticated   = "UNAUTHENTICATED"
)

// VertexError 是统一错误类型，兼容 Gemini API 错误格式。
//
// Kind 用于区分语义（auth/ratelimit/invalid/...），便于对外错误映射。
// 认证错误默认映射为 502（Express 上游凭据错误在 publicRaceError 中保留真实 HTTP 状态码），
// 避免下游聚合网关误判客户端密钥失效。
type VertexError struct { //nolint:govet
	PublicTerminal     bool
	Message            string
	Code               int
	Status             string
	Kind               string
	Param              string // 错误关联参数名，空值不输出
	Details            map[string]any
	DetailsList        []any
	UpstreamResponse   string
	RetryAfter         int    // 仅 ratelimit/503 用，0 表示未设
	RetryCount         int    // 持续重试次数（>0 表示经历重试）
	LastUpstreamStatus int    // 最近一次上游失败状态码
	LastUpstreamError  string // 最近一次上游失败脱敏摘要
	Truncated          bool   // 流式首帧已交付后断流标记：已向客户端输出内容，绝不重试
	cause              error  // 供 errors.Is 穿透底层 cause；所有构造器通过参数或 WithCause 设置
}

// Error 实现 error 接口。
func (e *VertexError) Error() string { return e.Message }

// Unwrap 让 errors.Is(err, context.DeadlineExceeded) 能穿透 VertexError。
func (e *VertexError) Unwrap() error { return e.cause }

// WithCause 设置 cause 并返回自身，用于构造器链式保留原始错误。
func (e *VertexError) WithCause(cause error) *VertexError {
	e.cause = cause
	return e
}

// WithTruncated 标记流式首帧已交付后断流的错误（Committed 语义：绝不重试）。
func (e *VertexError) WithTruncated() *VertexError {
	e.Truncated = true
	return e
}

// ---- 构造器（默认 code/status 对应各错误类）----

// NewAuthenticationError 认证错误（上游凭据/鉴权失败）。code=502（见类型注释）。
func NewAuthenticationError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 502, Status: StatusUnauthenticated, Kind: "auth", cause: cause} //nolint:exhaustruct
}

// NewPermissionDeniedError 权限拒绝（403）。
func NewPermissionDeniedError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 403, Status: StatusPermissionDenied, Kind: "permission", cause: cause} //nolint:exhaustruct
}

// NewInvalidArgumentError 参数错误（400）。
func NewInvalidArgumentError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 400, Status: StatusInvalidArgument, Kind: "invalid", cause: cause}
}

// NewInvalidParamError 带参数字段名的参数错误（400）。
func NewInvalidParamError(msg, param string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 400, Status: StatusInvalidArgument, Kind: "invalid", Param: param, cause: cause}
}

// NewPayloadTooLargeError 请求体过大（413）。
func NewPayloadTooLargeError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 413, Status: StatusInvalidArgument, Kind: "payload_too_large", cause: cause} //nolint:exhaustruct
}

// NewNotFoundError 资源不存在（404）。
func NewNotFoundError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 404, Status: StatusNotFound, Kind: "notfound", cause: cause}
}

// NewRateLimitError 限流/资源耗尽（429）。
func NewRateLimitError(msg string, retryAfter int, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 429, Status: StatusResourceExhausted, Kind: "ratelimit", RetryAfter: retryAfter, cause: cause}
}

// NewInternalError 内部错误（500）。
func NewInternalError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 500, Status: StatusInternal, Kind: "internal", cause: cause}
}

// NewContextError 包装 context.Canceled/DeadlineExceeded，保留 cause 以供 errors.Is 透传。
// 对外表现与 NewInternalError 一致（Code=500, Kind="internal"），仅多了 cause 链。
func NewContextError(err error) *VertexError {
	return &VertexError{Message: err.Error(), Code: 500, Status: StatusInternal, Kind: "internal", cause: err} //nolint:exhaustruct
}

// NewEmptyResponseError 上游空响应（502）。
func NewEmptyResponseError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 502, Status: StatusInternal, Kind: "network", cause: cause}
}

// NewNetworkError 包装网络抖动错误（连接超时、DNS 失败、TCP Reset 等）。
// Code=502 避免上游网关误判；Kind="network" 使窗口引擎视作可补位的候选失败。
func NewNetworkError(err error) *VertexError {
	return &VertexError{Message: err.Error(), Code: 502, Status: StatusUnavailable, Kind: "network", cause: err}
}

func newToolTransportError(err error) *VertexError {
	return &VertexError{Message: err.Error(), Code: 502, Status: StatusUnavailable, Kind: "tool_transport", cause: err}
}

// NewSafetyError 包装 Google 安全审查拦截响应。
// Code=400，Status 为安全相关状态（如 "SAFETY"），Kind="safety"。
func NewSafetyError(msg, status string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 400, Status: status, Kind: "safety", cause: cause}
}

// NewUnavailableError 服务不可用（503）。
func NewUnavailableError(msg string, cause error) *VertexError {
	return &VertexError{Message: msg, Code: 503, Status: StatusUnavailable, Kind: "unavailable", cause: cause}
}

// raiseForStatus 根据 HTTP/gRPC 状态创建对应错误。
func raiseForStatus(code int, status, message string, details map[string]any, upstream string) *VertexError {
	var e *VertexError
	switch {
	case code == 413:
		e = NewPayloadTooLargeError(message, nil)
	case status == StatusResourceExhausted || code == 8 || code == 429:
		e = NewRateLimitError(message, 0, nil)
	case status == StatusUnauthenticated || code == 16 || code == 401:
		e = NewAuthenticationError(message, nil)
	case status == StatusPermissionDenied || code == 7 || code == 403:
		e = NewPermissionDeniedError(message, nil)
	case status == StatusInvalidArgument || code == 3 || code == 400:
		e = NewInvalidArgumentError(message, nil)
	case status == StatusNotFound || code == 5 || code == 404:
		e = NewNotFoundError(message, nil)
	case status == StatusUnavailable || code == 14 || code == 503:
		e = NewUnavailableError(message, nil)
	case code >= 400 && code < 500:
		e = &VertexError{Message: message, Code: code, Status: status, Kind: "client"}
	default:
		c := code
		if c == 0 {
			c = 500
		}
		e = &VertexError{Message: message, Code: c, Status: status, Kind: "server"}
	}
	if details != nil {
		e.Details = details
	}
	if upstream != "" {
		e.UpstreamResponse = upstream
	}
	return e
}

func raiseForStatusWithDetails(code int, status, message string, rawDetails any, upstream string) *VertexError {
	e := raiseForStatus(code, status, message, toMap(rawDetails), upstream)
	if list := toDetailsList(rawDetails); len(list) > 0 {
		e.DetailsList = list
	}
	return e
}

// parseErrorResponse 从上游响应中解析错误（支持 string/数组/对象 三态、gRPC 风格）。
// 解析上游错误响应，无错误返回 nil。
func parseErrorResponse(data any) *VertexError {
	switch v := data.(type) {
	case string:
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		var parsed any
		if err := json.Unmarshal([]byte(v), &parsed); err != nil {
			// 非 JSON 错误文本（如 HTML 网关错误页）转换为 502 错误返回。
			e := raiseForStatus(502, "", "Upstream non-JSON response: "+truncateStr(v, 200), nil, v)
			return e
		}
		return parseErrorResponse(parsed)
	case []any:
		for _, item := range v {
			if e := parseErrorResponse(item); e != nil {
				return e
			}
		}
		return nil
	case map[string]any:
		// 1. 嵌套 error 字段（标准 Google API）
		if errObj, ok := v["error"].(map[string]any); ok {
			// 安全审查拦截：error.message 为拦截类 finishReason（SAFETY/RECITATION/PROHIBITED_CONTENT 等）
			if msg, _ := errObj["message"].(string); transform.IsSafetyFinishReason(msg) {
				return NewSafetyError(msg, strings.ToUpper(strings.TrimSpace(msg)), nil)
			}
			return raiseForStatusWithDetails(
				toInt(errObj["code"], 500), toStr(errObj["status"]),
				toStrOr(errObj["message"], "Unknown error"), errObj["details"], marshalStr(v),
			)
		}
		// 2. 扁平格式
		// 安全审查拦截：finishReason、blockReason、promptFeedback.blockReason
		if fr := toStr(v["finishReason"]); transform.IsSafetyFinishReason(fr) {
			return NewSafetyError(toStrOr(v["message"], "Blocked by safety"), strings.ToUpper(fr), nil)
		}
		// blockReason 采用排除法：非空且非 BLOCKED_REASON_UNSPECIFIED 即拦截（IMAGE_SAFETY/OTHER 等均命中）。
		if br := toStr(v["blockReason"]); transform.IsBlockReason(br) {
			return NewSafetyError(toStrOr(v["message"], "Blocked by safety"), strings.ToUpper(br), nil)
		}
		if pf, ok := v["promptFeedback"].(map[string]any); ok {
			if br := toStr(pf["blockReason"]); transform.IsBlockReason(br) {
				return NewSafetyError(toStrOr(pf["blockReasonMessage"], "Blocked by safety"), strings.ToUpper(br), nil)
			}
		}
		if _, hasCode := v["code"]; hasCode {
			return raiseForStatusWithDetails(toInt(v["code"], 500), toStr(v["status"]), toStrOr(v["message"], "Unknown error"), v["details"], marshalStr(v))
		}
		if _, hasStatus := v["status"]; hasStatus {
			return raiseForStatusWithDetails(toInt(v["code"], 500), toStr(v["status"]), toStrOr(v["message"], "Unknown error"), v["details"], marshalStr(v))
		}
		if _, hasMsg := v["message"]; hasMsg {
			msg := toStr(v["message"])
			if transform.IsSafetyFinishReason(msg) {
				return NewSafetyError(msg, strings.ToUpper(strings.TrimSpace(msg)), nil)
			}
			return raiseForStatusWithDetails(toInt(v["code"], 500), toStr(v["status"]), msg, v["details"], marshalStr(v))
		}
		return nil
	default:
		return nil
	}
}

// FriendlyErrorMessage 将 VertexError 转为客户端可读的中文错误提示。
func FriendlyErrorMessage(e *VertexError) string {
	msg := friendlyErrorMessageBase(e)
	if e.Truncated {
		msg += "（内容已截断）"
	}
	return msg
}

func friendlyErrorMessageBase(e *VertexError) string {
	switch {
	case e.Kind == "ratelimit" || e.Code == 429:
		return "请求过于频繁，请稍后重试"
	case e.Kind == "auth" || e.Code == 401:
		return "上游凭据认证失败，请检查配置或稍后重试"
	case e.Kind == "permission" || e.Code == 403:
		return "权限不足，访问被拒绝"
	case e.Kind == "notfound" || e.Code == 404:
		return "模型不存在，请检查模型名称"
	case e.Kind == "payload_too_large" || e.Code == 413:
		return "请求内容过大，请精简后重试"
	case e.Kind == "invalid" || e.Code == 400:
		if strings.Contains(strings.ToLower(e.Message), "json") {
			return "请求格式错误，JSON 解析失败"
		}
		return "请求参数无效，请检查请求内容"
	case e.Kind == "timeout" || e.Code == 504:
		return "请求处理超时，请稍后重试"
	case e.Kind == "unavailable" || e.Code == 503:
		return "服务暂时不可用，请稍后重试"
	case e.Code == 502:
		return "上游服务异常，请稍后重试"
	case e.Kind == "server" || e.Kind == "internal" || e.Code >= 500:
		return "服务内部错误，请稍后重试"
	}
	return "请求失败: " + e.Message
}

// ---- 小工具 ----

func toInt(v any, def int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		// 偶有字符串码，尽力转
		if x, err := strconv.Atoi(n); err == nil {
			return x
		}
	}
	return def
}

func toStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func toStrOr(v any, def string) string {
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return def
}

// toMap 提取上游 details：google.rpc.Status 规范中 details 为 Any 数组（单元素为原始
// 对象），同时兼容裸 map 形态。
func toMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case []any:
		if len(t) > 0 {
			if m, ok := t[0].(map[string]any); ok {
				return m
			}
		}
	}
	return nil
}

// toDetailsList 完整保留上游 error.details 数组全部元素，同时兼容裸 map 形态。
func toDetailsList(v any) []any {
	switch t := v.(type) {
	case []any:
		if len(t) == 0 {
			return nil
		}
		out := make([]any, len(t))
		copy(out, t)
		return out
	case map[string]any:
		if len(t) == 0 {
			return nil
		}
		return []any{t}
	default:
		return nil
	}
}

func marshalStr(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

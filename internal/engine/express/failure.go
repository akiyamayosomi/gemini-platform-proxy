package express

import (
	"encoding/json"
	"net/http"
	"strings"
)

type failureAction uint8

const (
	returnFailure failureAction = iota
	retryFailure
	switchFailure
)

// classifyFailure 按 HTTP 状态码与 Google ErrorInfo 错误原因决定直接返回、重试或切换出口。
func classifyFailure(status int, body []byte) failureAction {
	if status == http.StatusTooManyRequests || status == http.StatusNotFound {
		return retryFailure
	}
	if status == http.StatusForbidden || status == http.StatusBadRequest {
		if permanentGoogleFailure(body) {
			return returnFailure
		}
		if status == http.StatusForbidden || locationFailure(body) {
			return switchFailure
		}
	}
	if status == http.StatusRequestTimeout || status == http.StatusProxyAuthRequired || status == http.StatusTooEarly || status >= 500 {
		return switchFailure
	}
	return returnFailure
}

// ResponseFailure 封装上游 HTTP 错误响应或流内错误帧，并对不可重试错误包装为终止错误。
func ResponseFailure(status int, body []byte, secret string, extraSecrets ...string) error {
	up := upstreamFailure(status, body, secret, extraSecrets...)
	if classifyFailure(up.Status, up.Body) == returnFailure {
		return &PublicTerminalError{up}
	}
	return up
}

type googleFailure struct {
	Error struct {
		Message string `json:"message"`
		Details []struct {
			Type   string `json:"@type"`
			Domain string `json:"domain"`
			Reason string `json:"reason"`
		} `json:"details"`
	} `json:"error"`
}

func permanentGoogleFailure(body []byte) bool {
	var value googleFailure
	if json.Unmarshal(body, &value) != nil {
		return false
	}
	for _, detail := range value.Error.Details {
		if detail.Type != "type.googleapis.com/google.rpc.ErrorInfo" || (detail.Domain != "googleapis.com" && !strings.HasSuffix(detail.Domain, ".googleapis.com")) {
			continue
		}
		switch detail.Reason {
		// Google Service Infrastructure's documented ErrorInfo reason names.
		case "API_KEY_INVALID", "API_KEY_SERVICE_BLOCKED", "API_KEY_HTTP_REFERRER_BLOCKED", "API_KEY_ANDROID_APP_BLOCKED", "API_KEY_IOS_APP_BLOCKED",
			"SERVICE_DISABLED", "BILLING_DISABLED", "USER_PROJECT_DENIED", "CONSUMER_SUSPENDED", "CONSUMER_INVALID", "RESOURCE_PROJECT_INVALID",
			"ACCESS_TOKEN_EXPIRED", "ACCESS_TOKEN_SCOPE_INSUFFICIENT", "ACCOUNT_STATE_INVALID", "ACCESS_TOKEN_TYPE_UNSUPPORTED", "CREDENTIALS_MISSING",
			"USER_BLOCKED_BY_ADMIN", "RESOURCE_USAGE_RESTRICTION_VIOLATED", "ORG_RESTRICTION_VIOLATION", "GCP_SUSPENDED":
			return true
		}
	}
	message := strings.ToLower(value.Error.Message)
	for _, phrase := range []string{"api key not valid", "api key is invalid", "api key has expired", "api key expired", "api key was reported as leaked", "api key has been revoked", "api key not found", "api key is required", "request is missing a valid api key", "api has not been enabled"} {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return (strings.Contains(message, "has not been used in project") && strings.Contains(message, "disabled")) ||
		(strings.Contains(message, "permission '") && strings.Contains(message, "denied on resource")) ||
		(strings.Contains(message, "billing account") && (strings.Contains(message, "disabled") || strings.Contains(message, "not enabled")))
}
func locationFailure(body []byte) bool {
	var value googleFailure
	if json.Unmarshal(body, &value) != nil {
		return false
	}
	text := strings.ToLower(value.Error.Message)
	return strings.Contains(text, "user location is not supported") || strings.Contains(text, "location is not supported for the api use")
}

// upstreamFailure 对响应体脱敏并保留结构化 Google 错误；非 JSON 响应转换为标准错误信封。
func upstreamFailure(status int, body []byte, secret string, extraSecrets ...string) *UpstreamError {
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	body = redactBody(body, secret, extraSecrets...)
	if json.Unmarshal(body, &envelope) == nil && len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return &UpstreamError{Status: status, Body: append([]byte(nil), body...)}
	}
	code := "UPSTREAM_ERROR"
	switch status {
	case 400, 413:
		code = "INVALID_ARGUMENT"
	case 401:
		code = "UNAUTHENTICATED"
	case 403:
		code = "PERMISSION_DENIED"
	case 404:
		code = "NOT_FOUND"
	case 408, 504:
		code = "DEADLINE_EXCEEDED"
	case 429:
		code = "RESOURCE_EXHAUSTED"
	case 500:
		code = "INTERNAL"
	case 502, 503:
		code = "UNAVAILABLE"
	}
	result, _ := json.Marshal(map[string]any{"error": map[string]any{"code": status, "status": code, "message": errorSummary(status, body, nil, secret, extraSecrets...)}})
	return &UpstreamError{Status: status, Body: result}
}

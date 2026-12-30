package vertex

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
)

func continuationTokenDigest(token string) string {
	if token == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(token))
	return fmt.Sprintf("%x", digest[:8])
}

const (
	maxContinuationSegments            = 32
	continuationPreferOriginalAttempts = 3
)

var (
	continuationTokenFieldPattern        = regexp.MustCompile(`"(continuationToken|continuation_token)"\s*:\s*"(?:\\.|[^"\\])*"`)
	continuationTokenEscapedFieldPattern = regexp.MustCompile(`\\"(continuationToken|continuation_token)\\"\s*:\s*\\"(?:\\\\.|[^"\\])*\\"`)
)

// extractContinuationToken 从单帧上游原始 JSON 中提取续传令牌，不将其挂载到下游 DTO。
func extractContinuationToken(raw []byte) string {
	if !bytes.Contains(raw, []byte(`"continuationToken"`)) && !bytes.Contains(raw, []byte(`"continuation_token"`)) {
		return ""
	}
	type tokenFields struct {
		Token      json.RawMessage `json:"continuationToken"`
		SnakeToken json.RawMessage `json:"continuation_token"`
	}
	var frame struct {
		tokenFields
		Candidates []tokenFields `json:"candidates"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return ""
	}
	readToken := func(fields tokenFields) string {
		if token := readJSONString(fields.Token); token != "" {
			return token
		}
		return readJSONString(fields.SnakeToken)
	}
	for _, candidate := range frame.Candidates {
		if token := readToken(candidate); token != "" {
			return token
		}
	}
	return readToken(frame.tokenFields)
}

func expressContinuationBody(original express.Body, token string) (*spool.Buffer, error) {
	var fields map[string]json.RawMessage
	if err := json.NewDecoder(original.Section(0, original.Len())).Decode(&fields); err != nil || fields == nil {
		return nil, errors.New("Express continuation could not read the original request")
	}
	delete(fields, "continuation_token")
	fields["continuationToken"], _ = json.Marshal(token)
	body := spool.NewLimited(1 << 20)
	enc := json.NewEncoder(body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		_ = body.Close()
		return nil, errors.New("Express continuation could not encode the request")
	}
	return body, nil
}

func redactContinuationTokenFields(value string) string {
	if !strings.Contains(value, "continuationToken") && !strings.Contains(value, "continuation_token") {
		return value
	}
	value = continuationTokenFieldPattern.ReplaceAllString(value, `"$1":"[REDACTED]"`)
	value = continuationTokenEscapedFieldPattern.ReplaceAllString(value, `\"$1\":\"[REDACTED]\"`)
	return value
}

func redactContinuationString(value string, secrets ...string) string {
	if value == "" {
		return value
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		value = strings.ReplaceAll(value, secret, "[REDACTED]")
		if encoded, err := json.Marshal(secret); err == nil && len(encoded) >= 2 {
			if escaped := string(encoded[1 : len(encoded)-1]); escaped != "" && escaped != secret {
				value = strings.ReplaceAll(value, escaped, "[REDACTED]")
			}
		}
		if escaped := url.QueryEscape(secret); escaped != "" && escaped != secret {
			value = strings.ReplaceAll(value, escaped, "[REDACTED]")
		}
	}
	return redactContinuationTokenFields(value)
}

// redactContinuationError 对错误对象中的续传令牌与密钥进行脱敏，保留状态码与结构化错误详情。
func redactContinuationError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	redact := func(s string) string {
		return redactContinuationString(s, secrets...)
	}
	err = express.RedactPublicFailure(err, redact)
	var ve *VertexError
	if errors.As(err, &ve) {
		cloned := *ve
		cloned.Message = redact(cloned.Message)
		cloned.UpstreamResponse = redact(cloned.UpstreamResponse)
		if cloned.Details != nil {
			cloned.Details = redactDetailsMap(cloned.Details, redact)
		}
		if len(cloned.DetailsList) > 0 {
			cloned.DetailsList = redactDetailsList(cloned.DetailsList, redact)
		}
		return &cloned
	}
	return err
}

// redactDetailsMap 递归脱敏错误详情映射树。
func redactDetailsMap(m map[string]any, redact func(string) string) map[string]any {
	if m == nil {
		return nil
	}
	return redactMapRecursive(m, redact, 0)
}

// redactDetailsList 递归脱敏错误详情列表。
func redactDetailsList(list []any, redact func(string) string) []any {
	if len(list) == 0 {
		return nil
	}
	out := make([]any, len(list))
	for i, item := range list {
		out[i] = redactAnyRecursive(item, redact, 0)
	}
	return out
}

func redactMapRecursive(m map[string]any, redact func(string) string, depth int) map[string]any {
	if depth > 32 {
		return m
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		rk := redact(k)
		if k == "continuationToken" || k == "continuation_token" {
			if _, ok := v.(string); ok {
				out[rk] = "[REDACTED]"
				continue
			}
		}
		out[rk] = redactAnyRecursive(v, redact, depth+1)
	}
	return out
}

func redactAnyRecursive(v any, redact func(string) string, depth int) any {
	if depth > 32 {
		return v
	}
	switch x := v.(type) {
	case string:
		return redact(x)
	case map[string]any:
		return redactMapRecursive(x, redact, depth)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactAnyRecursive(item, redact, depth+1)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(x))
		for k, val := range x {
			rk := redact(k)
			if k == "continuationToken" || k == "continuation_token" {
				out[rk] = "[REDACTED]"
			} else {
				out[rk] = redact(val)
			}
		}
		return out
	case []string:
		out := make([]string, len(x))
		for i, item := range x {
			out[i] = redact(item)
		}
		return out
	default:
		return v
	}
}

func expressCanResume(stream bool, finish string, err error) bool {
	if finish == "CONTINUATION" {
		return err == nil
	}
	if finish == "MALFORMED_FUNCTION_CALL" {
		return stream && err == nil
	}
	if finish != "" {
		return false
	}
	if !stream {
		return false
	}
	if err == nil || errors.Is(err, express.ErrIdleTimeout) || errors.Is(err, ErrStreamRead) {
		return true
	}
	var envelope *express.UpstreamError
	if errors.As(err, &envelope) {
		return !express.IsPublicTerminal(err) && envelope.Status == http.StatusServiceUnavailable
	}
	var upstream *VertexError
	return errors.As(err, &upstream) && upstream.Code == http.StatusServiceUnavailable
}

func isContinuationTerminalError(err error) bool {
	if err == nil {
		return false
	}
	if express.IsPublicTerminal(err) || errors.Is(err, express.ErrNoNodes) {
		return true
	}
	status := 0
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		status = upstream.Status
	} else {
		var ve *VertexError
		if errors.As(err, &ve) {
			status = ve.Code
		}
	}
	if status >= 400 && status < 500 {
		switch status {
		case http.StatusTooManyRequests, http.StatusRequestTimeout, http.StatusProxyAuthRequired, http.StatusTooEarly:
			return false
		default:
			return true
		}
	}
	return false
}

func sumExpressContinuationUsage(previous, segment *transform.UsageMetadata) *transform.UsageMetadata {
	if previous == nil {
		return segment
	}
	if segment == nil {
		return previous
	}
	prompt := previous.PromptTokenCount + segment.PromptTokenCount
	candidates := previous.CandidatesTokenCount + segment.CandidatesTokenCount
	cached := previous.CachedContentTokenCount + segment.CachedContentTokenCount
	thoughts := previous.ThoughtsTokenCount + segment.ThoughtsTokenCount
	toolUse := previous.ToolUsePromptTokenCount + segment.ToolUsePromptTokenCount
	total := previous.TotalTokenCount + segment.TotalTokenCount
	if previous.TotalTokenCount == 0 || segment.TotalTokenCount == 0 {
		total = prompt + candidates + thoughts + toolUse
	}
	traffic := segment.TrafficType
	if traffic == "" {
		traffic = previous.TrafficType
	}
	return &transform.UsageMetadata{
		PromptTokenCount:        prompt,
		CandidatesTokenCount:    candidates,
		TotalTokenCount:         total,
		CachedContentTokenCount: cached,
		ThoughtsTokenCount:      thoughts,
		ToolUsePromptTokenCount: toolUse,
		TrafficType:             traffic,
	}
}

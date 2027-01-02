package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

var expressFinishGraceTimeout = 3 * time.Second

var (
	rePersonalProjectResource  = regexp.MustCompile(`(?i)\bprojects/[A-Za-z0-9_.-]+`)
	reRetrySummaryURL          = regexp.MustCompile(`(?i)\b(?:https?|socks5h?|socks5|socks4a?|socks4|vless|vmess|trojan|ssr?|hy2|hysteria2|tuic|express-race)://[^\s"'<>]+`)
	reRetryDetailProxyURI      = regexp.MustCompile(`(?i)\b(?:(?:socks5h?|socks5|socks4a?|socks4|vless|vmess|trojan|ssr?|hy2|hysteria2|tuic|express-race)://[^\s"'<>]+|https?://[^\s/@"'<>]+:[^\s/@"'<>]*@[^\s"'<>]+)`)
	reRetrySummaryQuerySecret  = regexp.MustCompile(`(?i)([?&](?:key|access_token|api[-_]?key|continuation_?token)=)[^&\s"']+`)
	reRetrySummaryHeaderSecret = regexp.MustCompile(`(?i)(\b(?:x-goog-api-key|api[-_]?key)\s*[:=]\s*)[^\s"',;]+`)
	reRetrySummaryBearer       = regexp.MustCompile(`(?i)Bearer\s+[^\s"']+`)
	reRetrySummaryTokenPrefix  = regexp.MustCompile(`(?:AQ\.|sk-|vx1\.|vxe1\.|dp1\.|ya29\.|AIza)[A-Za-z0-9_.-]+`)
	reRetrySummaryTCPAddr      = regexp.MustCompile(`(?i)\b(?:dial|read|write|connect|proxyconnect)\s+(?:tcp[46]?|udp[46]?|unix)\s+(?:\[[^\s\]]+\](?::\d+)?|[0-9a-fA-F]*:[0-9a-fA-F:]*[0-9a-fA-F](?::\d+)?|[^\s:]+(?::\d+)?|:\d+)(?:\s*->\s*(?:\[[^\s\]]+\](?::\d+)?|[0-9a-fA-F]*:[0-9a-fA-F:]*[0-9a-fA-F](?::\d+)?|[^\s:]+(?::\d+)?|:\d+))?:?`)
)

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

func redactPersonalString(value, projectID, apiKey string) string {
	if value == "" {
		return value
	}
	value = rePersonalProjectResource.ReplaceAllString(value, "projects/[REDACTED]")
	value = redactContinuationString(value, projectID, apiKey)
	return value
}

func sanitizeRetryErrorSummary(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = redactContinuationTokenFields(s)
	s = reRetrySummaryURL.ReplaceAllString(s, "[REDACTED]")
	s = reRetrySummaryQuerySecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reRetrySummaryHeaderSecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reRetrySummaryBearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reRetrySummaryTokenPrefix.ReplaceAllString(s, "[REDACTED]")
	s = reRetrySummaryTCPAddr.ReplaceAllString(s, "network connection")
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > 300 {
		s = string(runes[:300]) + "…"
	}
	return s
}

func sanitizeRetryDetailText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = redactContinuationTokenFields(s)
	s = reRetryDetailProxyURI.ReplaceAllString(s, "[REDACTED]")
	s = reRetrySummaryQuerySecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reRetrySummaryHeaderSecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reRetrySummaryBearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reRetrySummaryTokenPrefix.ReplaceAllString(s, "[REDACTED]")
	s = reRetrySummaryTCPAddr.ReplaceAllString(s, "network connection")
	return s
}

type expressRetryState struct {
	count              int
	lastUpstreamStatus int
	lastUpstreamError  string
	lastDetails        map[string]any
	lastDetailsList    []any
}

func (r *expressRetryState) setDetails(details map[string]any, detailsList []any) {
	if len(details) > 0 {
		r.lastDetails = redactDetailsMap(details, sanitizeRetryDetailText)
	} else {
		r.lastDetails = nil
	}
	if len(detailsList) > 0 {
		r.lastDetailsList = redactDetailsList(detailsList, sanitizeRetryDetailText)
	} else {
		r.lastDetailsList = nil
	}
}

func isUpstreamRetryableError(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		return true
	}
	if ve := asVertexError(err); ve != nil {
		return !errors.Is(ve, context.Canceled) && !errors.Is(ve, context.DeadlineExceeded)
	}
	return ctx.Err() == nil
}

func recordExpressRetryFailure(err error, retry *expressRetryState) {
	if err == nil || retry == nil {
		return
	}
	retry.count++
	retry.lastDetails = nil
	retry.lastDetailsList = nil
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		retry.lastUpstreamStatus = upstream.Status
		if ve := parseErrorResponse(string(upstream.Body)); ve != nil && (ve.Message != "" || ve.Status != "") {
			summary := ve.Message
			if ve.Status != "" && summary != "" && !strings.HasPrefix(strings.ToUpper(summary), strings.ToUpper(ve.Status)) {
				summary = ve.Status + ": " + summary
			} else if summary == "" {
				summary = ve.Status
			}
			retry.lastUpstreamError = sanitizeRetryErrorSummary(summary)
			retry.setDetails(ve.Details, ve.DetailsList)
			return
		}
		retry.lastUpstreamError = sanitizeRetryErrorSummary(upstream.Error())
		return
	}
	if ve := asVertexError(err); ve != nil {
		retry.lastUpstreamStatus = ve.Code
		summary := ve.Message
		if ve.Status != "" && summary != "" && !strings.HasPrefix(strings.ToUpper(summary), strings.ToUpper(ve.Status)) {
			summary = ve.Status + ": " + summary
		} else if summary == "" {
			summary = ve.Status
		}
		retry.lastUpstreamError = sanitizeRetryErrorSummary(summary)
		retry.setDetails(ve.Details, ve.DetailsList)
		return
	}
	switch {
	case errors.Is(err, express.ErrAttemptWaitTimeout), errors.Is(err, errCandidateRaceTimeout):
		retry.lastUpstreamStatus = http.StatusGatewayTimeout
		retry.lastUpstreamError = "上游首包等待超时"
	case errors.Is(err, express.ErrIdleTimeout):
		retry.lastUpstreamStatus = http.StatusGatewayTimeout
		retry.lastUpstreamError = "上游响应空闲超时"
	default:
		var netErr net.Error
		if errors.As(err, &netErr) {
			retry.lastUpstreamStatus = http.StatusBadGateway
			if netErr.Timeout() {
				retry.lastUpstreamError = "上游网络连接超时"
			} else {
				retry.lastUpstreamError = sanitizeRetryErrorSummary(err.Error())
			}
			return
		}
		retry.lastUpstreamStatus = NormalizeError(err).Code
		retry.lastUpstreamError = sanitizeRetryErrorSummary(err.Error())
	}
}

func newRetryContextError(ctx context.Context, retry expressRetryState) *VertexError {
	ctxErr := ctx.Err()
	cause := context.Cause(ctx)
	if cause == nil {
		cause = ctxErr
	}
	var wrappedCause error
	switch {
	case ctxErr == nil:
		wrappedCause = cause
	case cause == nil || errors.Is(cause, ctxErr):
		wrappedCause = cause
	default:
		// WithDeadlineCause(parent, deadline, customErr) 下同时保留 context.DeadlineExceeded
		// 与自定义 cause，确保下游 StreamParallel/RunRace 仍可按超时路径透传重试元数据。
		wrappedCause = errors.Join(ctxErr, cause)
	}
	ve := NewContextError(wrappedCause)
	if cause != nil {
		ve.Message = cause.Error()
	}
	if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(cause, context.DeadlineExceeded) {
		ve.Code = http.StatusGatewayTimeout
		ve.Status = "DEADLINE_EXCEEDED"
		ve.Kind = "timeout"
	}
	ve.RetryCount = retry.count
	ve.LastUpstreamStatus = retry.lastUpstreamStatus
	ve.LastUpstreamError = retry.lastUpstreamError
	if len(retry.lastDetails) > 0 {
		ve.Details = retry.lastDetails
	}
	if len(retry.lastDetailsList) > 0 {
		ve.DetailsList = retry.lastDetailsList
	}
	return ve
}

const expressRaceDirectURI = "express-race://direct"
const expressRaceProxyURI = "express-race://proxy"

type skipExpressQueueTimeoutKey struct{}
type expressQueueTimeoutKey struct{}

// WithExpressQueueTimeout 为当前请求覆盖首包等待超时时间；设为 0 表示禁用等待超时。
func WithExpressQueueTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, expressQueueTimeoutKey{}, timeout)
}

// WithoutExpressQueueTimeout 标记下游为非流式请求，跳过流式首包排队等待限时。
func WithoutExpressQueueTimeout(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipExpressQueueTimeoutKey{}, true)
}

// ExpressQueueTimeoutFrom 读取上下文中显式设置的首包等待超时覆盖值。
func ExpressQueueTimeoutFrom(ctx context.Context) (time.Duration, bool) {
	if ctx == nil {
		return 0, false
	}
	d, ok := ctx.Value(expressQueueTimeoutKey{}).(time.Duration)
	return d, ok
}

// IsWithoutExpressQueueTimeout 返回上下文是否标记为跳过首包等待超时。
func IsWithoutExpressQueueTimeout(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	skip, _ := ctx.Value(skipExpressQueueTimeoutKey{}).(bool)
	return skip
}

type raceResponseBody struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (b *raceResponseBody) Close() error {
	b.once.Do(func() { b.err = b.ReadCloser.Close() })
	return b.err
}

type ExpressRaceOpener interface {
	Open(context.Context, express.Request) (*http.Response, express.Node, error)
}

// SetExpressRaceOpeners 注入直连与代理池两种模式的 Express 请求打开器。
func (c *VertexAIClient) SetExpressRaceOpeners(direct, proxy ExpressRaceOpener) {
	c.expressRaceDirect = direct
	c.expressRaceProxy = proxy
}

func (c *VertexAIClient) expressRaceURI(contexts ...context.Context) string {
	if len(contexts) > 0 {
		if p := PublicRaceFrom(contexts[0]); p != nil {
			if p.IsDirect() {
				return expressRaceDirectURI
			}
			return expressRaceProxyURI
		}
	}
	if c.cfg == nil || !c.cfg.PersonalGatewayEnabled() {
		return ""
	}
	if len(c.expressRaceAccounts()) == 0 {
		log.Printf("[Express] configuration unavailable: no enabled key/project group")
		return ""
	}
	r := c.cfg.ExpressRaceSettings()
	if r.Mode == "proxy" && c.expressRaceProxy != nil {
		return expressRaceProxyURI
	}
	if r.Mode == "direct" && c.expressRaceDirect != nil {
		return expressRaceDirectURI
	}
	return ""
}

func (c *VertexAIClient) expressRaceBody(ctx context.Context, model string, req *transform.GeminiRequest, strategy transform.ModelStrategy, argumentStream ...bool) (*spool.Buffer, error) {
	body, _, err := c.expressRaceBodyWithOptions(ctx, model, req, strategy, false, argumentStream...)
	return body, err
}

func (c *VertexAIClient) expressRaceBodyWithOptions(ctx context.Context, model string, req *transform.GeminiRequest, strategy transform.ModelStrategy, injectThoughts bool, argumentStream ...bool) (*spool.Buffer, bool, error) {
	body := spool.NewLimited(1 << 20)
	if req.Unadjusted && len(req.RawRequest) > 0 {
		_, err := body.Write(req.RawRequest)
		if err == nil {
			recordExpressThinking(ctx, req.GenerationConfig)
			stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
				a.ThoughtKeepalive = false
			})
		}
		return body, false, err
	}
	effectiveReq := req
	stripThoughts := false
	if injectThoughts {
		effectiveReq, stripThoughts = transform.InjectUpstreamThoughts(model, req)
	}
	stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
		a.ThoughtKeepalive = stripThoughts
	})
	effCfg := config.ProviderForContext(ctx, c.cfg)
	payload := strategy.BuildRESTRequest(model, effectiveReq, effCfg)
	// 按实际发往上游的流式或非流式动作决定是否保留 streamFunctionCallArguments，绝不在非流式请求中误注入。
	if len(argumentStream) > 0 && !argumentStream[0] && payload.ToolConfig != nil && payload.ToolConfig.FunctionCallingConfig != nil {
		toolCopy := *payload.ToolConfig
		functionCopy := *payload.ToolConfig.FunctionCallingConfig
		functionCopy.StreamFunctionCallArguments = false
		if effectiveReq.ForcedToolName == "" &&
			(effectiveReq.ToolConfig == nil || effectiveReq.ToolConfig.FunctionCallingConfig == nil) &&
			functionCopy.Mode == "" && len(functionCopy.AllowedFunctionNames) == 0 {
			toolCopy.FunctionCallingConfig = nil
			if toolCopy.RetrievalConfig == nil {
				payload.ToolConfig = nil
			} else {
				payload.ToolConfig = &toolCopy
			}
		} else {
			toolCopy.FunctionCallingConfig = &functionCopy
			payload.ToolConfig = &toolCopy
		}
	}

	if err := json.NewEncoder(body).Encode(payload); err != nil {
		_ = body.Close()
		return nil, false, err
	}
	recordExpressThinking(ctx, payload.GenerationConfig)
	return body, stripThoughts, nil
}

func recordExpressThinking(ctx context.Context, generation *transform.GenerationConfig) {
	strength := "未指定"
	if generation != nil && generation.ThinkingConfig != nil {
		thinking := generation.ThinkingConfig
		switch level := strings.ToUpper(strings.TrimSpace(thinking.ThinkingLevel)); level {
		case "OFF", "MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH":
			strength = level
		default:
			if thinking.ThinkingBudget != nil {
				strength = strconv.Itoa(*thinking.ThinkingBudget) + " tokens"
			} else if level != "" {
				strength = ""
			}
		}
	}
	stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
		a.ThinkingStrength = strength
	})
}

// expressEnvelopeFailure 解析流内或响应体中的 Google 错误信封并保留其原始 HTTP 状态码。
func expressEnvelopeFailure(raw []byte, key string, secrets ...string) error {
	parsed := parseErrorResponse(string(raw))
	status := http.StatusInternalServerError
	if parsed != nil {
		status = parsed.Code
		if parsed.Status == StatusUnauthenticated {
			status = http.StatusUnauthorized
		}
	}
	var envelope struct {
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Error.Code >= 400 && envelope.Error.Code <= 599 {
		status = envelope.Error.Code
	}
	return express.ResponseFailure(status, raw, key, secrets...)
}

// expressRaceTerminalError 判定错误是否属于无需继续重试的不可恢复 400 错误。
func expressRaceTerminalError(err error) *VertexError {
	if express.IsPublicTerminal(err) {
		return publicRaceError(err)
	}
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		if upstream.Status != http.StatusBadRequest {
			return nil
		}
		classified := express.ResponseFailure(upstream.Status, upstream.Body, "")
		if !express.IsPublicTerminal(classified) {
			return nil
		}
		err = classified
	} else {
		var parsed *VertexError
		if !errors.As(err, &parsed) || parsed.Code != http.StatusBadRequest {
			return nil
		}
		if parsed.UpstreamResponse != "" && !express.IsPublicTerminal(express.ResponseFailure(parsed.Code, []byte(parsed.UpstreamResponse), "")) {
			return nil
		}
	}
	terminal := *publicRaceError(err)
	terminal.PublicTerminal = true
	return &terminal
}

func (c *VertexAIClient) expressRaceWait(ctx context.Context, attempt int, err error) error {
	ve := NormalizeError(err)
	status := ve.Code
	var upstream *express.UpstreamError
	if errors.As(err, &upstream) {
		status = upstream.Status
	}
	log.Printf("[Express] request=%s attempt=%d status=%d retrying", RequestIDFromContext(ctx), attempt, status)
	delay := config.Duration(c.cfg.ExpressSettings().RetryIntervalSeconds, time.Second)
	if c.expressRaceSleep != nil {
		return c.expressRaceSleep(ctx, delay)
	}
	return sleepCtx(ctx, delay)
}

// retryWithToolSignaturesForPolicy 在默认缺签补齐基础上支持接管模式的 force_thought_signature_fallback 强制开关。
func (c *VertexAIClient) retryWithToolSignaturesForPolicy(ctx context.Context, model string, req *transform.GeminiRequest, body *spool.Buffer, err error) (context.Context, *spool.Buffer) {
	if expressSignatureFallbackApplied(ctx) || !missingExpressToolSignature(err) {
		return ctx, nil
	}
	policy := config.RequestPolicyFromContext(ctx, c.cfg)
	if req == nil || req.Unadjusted || !policy.ForceThoughtSignatureFallback {
		return c.retryWithToolSignatures(ctx, model, req, body, err)
	}
	var trailer string
	if req.ForcedToolName != "" && !req.Unadjusted {
		settings := req.ForcedToolSettings
		if settings == nil {
			effCfg := config.ProviderForContext(ctx, c.cfg)
			configured := config.DefaultForcedToolSettings()
			if effCfg != nil {
				configured = effCfg.ForcedToolSettings()
			}
			settings = &configured
		}
		if instruction, ok := transform.BuildConfiguredControlMessage(req.ForcedToolName, req.Continuation, *settings); ok {
			trailer = instruction.Parts[0].Text
		}
	}
	replacement, count, patchErr := patchExpressToolSignatures(body, trailer)
	if patchErr != nil {
		log.Printf("[ExpressRace] request=%s thought_signature_fallback=build_failed", RequestIDFromContext(ctx))
		return ctx, nil
	}
	if count == 0 {
		return ctx, nil
	}
	diagnostics.RecordThoughtSignatureFallback(ctx, transform.SkipThoughtSentinel, count)
	stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
		a.SignatureFallback = true
	})
	log.Printf("[ExpressRace] request=%s thought_signature_fallback=%s patched_calls=%d forced=true",
		RequestIDFromContext(ctx), transform.SkipThoughtSentinel, count)
	return context.WithValue(ctx, expressSignatureFallbackKey{}, &signatureFallbackState{}), replacement
}

func (c *VertexAIClient) expressRaceStream(ctx context.Context, model string, req *transform.GeminiRequest, strategy transform.ModelStrategy) <-chan StreamChunk {
	ch := make(chan StreamChunk, 64)
	go func() {
		defer close(ch)
		body, stripThoughts, err := c.expressRaceBodyWithOptions(ctx, model, req, strategy, true, true)
		if err != nil {
			select {
			case ch <- StreamChunk{Err: NormalizeError(err)}:
			case <-ctx.Done():
			}
			return
		}
		defer func() { _ = body.Close() }()
		argumentStreaming := transform.ShouldStreamToolArguments(model, req, config.ProviderForContext(ctx, c.cfg))
		if argumentStreaming {
			log.Printf("[ToolTransport] request=%s model=%s streamFunctionCallArguments=requested", RequestIDFromContext(ctx), model)
		}
		if PublicRaceFrom(ctx) == nil {
			ctx = c.withPersonalAccountRotation(ctx)
		}
		var retry expressRetryState
		emitRetryContextErr := func() {
			if retry.count > 0 && ctx.Err() != nil {
				select {
				case ch <- StreamChunk{Err: newRetryContextError(ctx, retry)}:
				default:
				}
			}
		}
		for attempt := 1; ctx.Err() == nil; attempt++ {
			if PublicRaceFrom(ctx) == nil && !c.cfg.PersonalGatewayEnabled() {
				return
			}
			committed := false
			err = c.expressRaceAttempt(ctx, model, body, true, strategy, func(chunk *transform.GeminiChunk, segmentStart bool) bool {
				if strategy.IsValidChunk(chunk) {
					committed = true
				}
				select {
				case ch <- StreamChunk{Data: chunk, SegmentStart: segmentStart, StripThoughts: stripThoughts}:
					return true
				case <-ctx.Done():
					return false
				}
			}, req.ForcedToolName)
			if ctx.Err() != nil {
				if !committed {
					if isUpstreamRetryableError(ctx, err) {
						recordExpressRetryFailure(err, &retry)
					}
					emitRetryContextErr()
				}
				return
			}
			if !committed {
				// An explicit Google content block ends the incoming request; do
				// not rotate credentials/exits or enter parameter fallback retries.
				if ve := asVertexError(err); ve != nil && ve.Kind == "safety" {
					select {
					case ch <- StreamChunk{Err: ve}:
					case <-ctx.Done():
					}
					return
				}
				if nextCtx, replacement := c.retryWithToolSignaturesForPolicy(ctx, model, req, body, err); replacement != nil {
					_ = body.Close()
					ctx, body = nextCtx, replacement
					continue
				}
				if err == nil {
					err = NewEmptyResponseError("Express returned no valid content", nil)
				}
				if terminal := signatureFallbackTerminal(ctx, err); terminal != nil {
					select {
					case ch <- StreamChunk{Err: terminal}:
					case <-ctx.Done():
					}
					return
				}
			}
			if !committed && argumentStreaming && unsupportedArgumentStreaming(err) {
				replacement, nextStripThoughts, buildErr := c.expressRaceBodyWithOptions(ctx, model, req, strategy, true, false)
				if buildErr != nil {
					select {
					case ch <- StreamChunk{Err: NormalizeError(buildErr)}:
					case <-ctx.Done():
					}
					return
				}
				_ = body.Close()
				body = replacement
				stripThoughts = nextStripThoughts
				argumentStreaming = false
				log.Printf("[ToolTransport] request=%s model=%s streamFunctionCallArguments=disabled fallback=unsupported_parameter attempt=%d", RequestIDFromContext(ctx), model, attempt)
				continue
			}
			if express.IsPublicImmediateRetry(err) {
				recordExpressRetryFailure(err, &retry)
				continue
			}
			if committed {
				if err != nil {
					ve := NormalizeError(err)
					var upstream *express.UpstreamError
					if errors.As(err, &upstream) {
						ve = publicRaceError(err)
					}
					select {
					case ch <- StreamChunk{Err: ve.WithTruncated()}:
					case <-ctx.Done():
					}
				}
				return
			}
			if terminal := expressRaceTerminalError(err); terminal != nil {
				select {
				case ch <- StreamChunk{Err: terminal}:
				case <-ctx.Done():
				}
				return
			}
			if errors.Is(err, errNoExpressRaceAccounts) || errors.Is(err, express.ErrNoNodes) {
				select {
				case ch <- StreamChunk{Err: NormalizeError(err)}:
				case <-ctx.Done():
				}
				return
			}
			recordExpressRetryFailure(err, &retry)
			if c.expressRaceWait(ctx, attempt, err) != nil {
				emitRetryContextErr()
				return
			}
		}
		emitRetryContextErr()
	}()
	return ch
}

func (c *VertexAIClient) expressRaceComplete(ctx context.Context, model string, req *transform.GeminiRequest, strategy transform.ModelStrategy) (*transform.GeminiResponse, error) {
	body, err := c.expressRaceBody(ctx, model, req, strategy, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	if PublicRaceFrom(ctx) == nil {
		ctx = c.withPersonalAccountRotation(ctx)
	}
	var retry expressRetryState
	for attempt := 1; ctx.Err() == nil; attempt++ {
		if PublicRaceFrom(ctx) == nil && !c.cfg.PersonalGatewayEnabled() {
			return nil, context.Canceled
		}
		var segments []*transform.GeminiChunk
		err = c.expressRaceAttempt(ctx, model, body, false, strategy, func(chunk *transform.GeminiChunk, _ bool) bool {
			segments = append(segments, chunk)
			return true
		})
		if ctx.Err() != nil {
			if isUpstreamRetryableError(ctx, err) {
				recordExpressRetryFailure(err, &retry)
			}
			if retry.count > 0 {
				return nil, newRetryContextError(ctx, retry)
			}
			return nil, context.Cause(ctx)
		}
		if ve := asVertexError(err); ve != nil && ve.Kind == "safety" {
			return nil, ve
		}
		if nextCtx, replacement := c.retryWithToolSignaturesForPolicy(ctx, model, req, body, err); replacement != nil {
			_ = body.Close()
			ctx, body = nextCtx, replacement
			continue
		}
		if terminal := signatureFallbackTerminal(ctx, err); terminal != nil {
			return nil, terminal
		}
		if express.IsPublicImmediateRetry(err) {
			recordExpressRetryFailure(err, &retry)
			continue
		}
		if terminal := expressRaceTerminalError(err); terminal != nil {
			return nil, terminal
		}
		if errors.Is(err, errNoExpressRaceAccounts) || errors.Is(err, express.ErrNoNodes) {
			return nil, NormalizeError(err)
		}
		hadAttemptErr := err != nil
		var response *transform.GeminiResponse
		if err == nil {
			if len(segments) == 1 {
				response = segments[0]
			} else if len(segments) > 1 {
				response, err = c.buildCompleteResponseTyped(collectChunksToParseResultTyped(segments))
			}
		}
		if err == nil && response != nil && candidateFinishTyped(response) == "STOP" && strategy.IsValidResponse(response) {
			return response, nil
		}
		if err == nil {
			err = NewEmptyResponseError("Express returned no complete STOP result", nil)
		}
		if !hadAttemptErr {
			if terminal := signatureFallbackTerminal(ctx, err); terminal != nil {
				return nil, terminal
			}
		}
		recordExpressRetryFailure(err, &retry)
		if err = c.expressRaceWait(ctx, attempt, err); err != nil {
			if ctx.Err() != nil && retry.count > 0 {
				return nil, newRetryContextError(ctx, retry)
			}
			return nil, err
		}
	}
	if ctx.Err() != nil && retry.count > 0 {
		return nil, newRetryContextError(ctx, retry)
	}
	return nil, context.Cause(ctx)
}

func (c *VertexAIClient) expressRaceAttempt(ctx context.Context, model string, body *spool.Buffer, stream bool, strategy transform.ModelStrategy, emit func(*transform.GeminiChunk, bool) bool, forcedNames ...string) (resultErr error) {
	model = config.ResolveModelName(model)
	mode := c.cfg.ExpressRaceSettings().Mode
	opener := c.expressRaceDirect
	if mode == "proxy" {
		opener = c.expressRaceProxy
	}
	exSettings := c.cfg.ExpressSettings()
	public := PublicRaceFrom(ctx)
	var account config.ExpressRaceAccount
	if public != nil {
		defer func() {
			if resultErr == nil {
				return
			}
			resultErr = express.RedactPublicFailure(resultErr, public.redact)
			var ve *VertexError
			if errors.As(resultErr, &ve) {
				copy := *ve
				copy.Message = public.redact(copy.Message)
				copy.UpstreamResponse = public.redact(copy.UpstreamResponse)
				if copy.Details != nil {
					copy.Details = redactDetailsMap(copy.Details, public.redact)
				}
				if len(copy.DetailsList) > 0 {
					copy.DetailsList = redactDetailsList(copy.DetailsList, public.redact)
				}
				resultErr = &copy
			}
		}()
		mode = "proxy"
		if public.IsDirect() {
			mode = "direct"
		}
	} else {
		defer func() {
			if resultErr == nil {
				return
			}
			redact := func(s string) string {
				return redactPersonalString(s, account.ProjectID, account.APIKey)
			}
			resultErr = express.RedactPublicFailure(resultErr, redact)
			var ve *VertexError
			if errors.As(resultErr, &ve) {
				copied := *ve
				copied.Message = redact(copied.Message)
				copied.UpstreamResponse = redact(copied.UpstreamResponse)
				if copied.Details != nil {
					copied.Details = redactDetailsMap(copied.Details, redact)
				}
				if len(copied.DetailsList) > 0 {
					copied.DetailsList = redactDetailsList(copied.DetailsList, redact)
				}
				resultErr = &copied
				return
			}
			var up *express.UpstreamError
			if !errors.As(resultErr, &up) {
				if msg := redact(resultErr.Error()); msg != resultErr.Error() {
					resultErr = &redactedError{msg: msg, cause: resultErr}
				}
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	location := exSettings.Location
	var err error
	if public != nil {
		var selectedLocation string
		account, opener, selectedLocation, err = public.nextAccount()
		if selectedLocation != "" {
			location = selectedLocation
		}
	} else {
		account, err = c.selectExpressRaceAccount(ctx)
	}
	if err != nil {
		return err
	}
	if opener == nil {
		return fmt.Errorf("express transport unavailable")
	}
	spec, _ := config.ResolveModelSpec(model)
	if spec.GlobalEndpointOnly {
		location = "global"
	}
	log.Printf("[Express] request=%s credential=%s project=%s location=%s attempt=selected", RequestIDFromContext(ctx), account.ID, account.ProjectID, location)
	action := "generateContent"
	query := url.Values{}
	if stream {
		action = "streamGenerateContent"
		query.Set("alt", "sse")
	}
	attemptWait := config.Duration(exSettings.AttemptWaitTimeoutSeconds, time.Second)
	var transportWaitOverride time.Duration
	if spec.ExpressAttemptWaitSec > 0 {
		attemptWait = config.Duration(spec.ExpressAttemptWaitSec, time.Second)
		transportWaitOverride = attemptWait
	}
	withoutQueue, _ := ctx.Value(skipExpressQueueTimeoutKey{}).(bool)
	skipAttemptWait := withoutQueue
	if override, ok := ctx.Value(expressQueueTimeoutKey{}).(time.Duration); ok {
		attemptWait, transportWaitOverride = override, override
		skipAttemptWait = skipAttemptWait || override == 0
	}
	if skipAttemptWait {
		attemptWait = 0
		transportWaitOverride = 0
	}
	effQueueSec := -1
	if !withoutQueue {
		if attemptWait <= 0 {
			effQueueSec = 0
		} else {
			effQueueSec = int(attemptWait / time.Second)
		}
	}
	reqIDForStats := RequestIDFromContext(ctx)
	stats.UpdateReq(reqIDForStats, func(a *stats.ActiveRequest) {
		if location != "" {
			a.ExpressLocation = location
		}
		a.QueueTimeoutSec = effQueueSec
		a.QueueTimeoutSet = true
	})
	outerLifetime := candidateLifetimeFrom(ctx)
	lifetime := newCandidateLifetime(ctx, attemptWait)
	defer lifetime.close()
	valid, finished := false, false
	var segment int
	selected := express.Node{}
	timing := NewUpstreamTiming()
	timing.ObserveExpressUsage(nil)
	defer func() {
		var upstream *express.UpstreamError
		if ve := asVertexError(resultErr); ve != nil && ve.Kind == "safety" {
			return // A rejected request does not indicate a faulty exit.
		}
		// Open already handles HTTP failures with the route generation guard.
		// Handle outer race deadlines and initial body/decoding failures here;
		// client cancellation, losing the race, and post-win continuation errors
		// must not rotate a healthy exit.
		if resultErr != nil && ctx.Err() == nil && segment == 0 && !valid && mode == "proxy" && selected.URI != "" && !errors.As(resultErr, &upstream) && NormalizeError(resultErr).Code != http.StatusTooManyRequests {
			if rotator, ok := opener.(interface{ SwitchIfCurrent(string, string) error }); ok {
				_ = rotator.SwitchIfCurrent(account.ProjectID, selected.URI)
			}
		}
	}()
	count429 := sync.OnceFunc(func() { stats.RecordRequest429(RequestIDFromContext(ctx)) })
	reportStatus := func(code int) {
		if code == 429 {
			count429()
		}
	}
	defer func() {
		if resultErr != nil && NormalizeError(resultErr).Code == 429 {
			count429()
		}
	}()
	var attemptStartedAt time.Time
	request := express.Request{AttemptWaitTimeout: transportWaitOverride, SkipAttemptWait: skipAttemptWait, OnHTTPStatus: reportStatus, SingleAttempt: true, UpstreamAPIKey: account.APIKey, UpstreamLocation: location, ProgressRequestID: RequestIDFromContext(ctx), OnSend: func(at time.Time) {
		attemptStartedAt = at
	}, OnStart: func(node express.Node) {
		selected = node
		if public != nil {
			project := account.ProjectID
			if session, ok := opener.(*express.PublicSession); ok {
				project = session.EffectiveProject()
			}
			public.progress(RequestIDFromContext(ctx), account.ID, 0, project, node.Name)
		}
	}, OnAttempt: func(_ express.Node, code, streak int) {
		reportStatus(code)
		if public != nil {
			public.progress(RequestIDFromContext(ctx), account.ID, code)
		}
	}, OnFirstByte: func(at time.Time) { timing.MarkFirstByte(at.UnixNano()) }, RequestID: RequestIDFromContext(ctx) + "/race", Path: fmt.Sprintf("v1beta1/projects/%s/locations/%s/publishers/google/models/%s:%s", account.ProjectID, location, model, action), Model: model, Action: action, Query: query, Body: body, Headers: http.Header{"Content-Type": {"application/json"}}}
	if public != nil {
		request.ClientHeaders = public.ClientHeaders
	}
	var metadata []*transform.GeminiChunk
	var forcedName string
	if len(forcedNames) > 0 {
		forcedName = forcedNames[0]
	}
	toolStream := transform.NewNativeToolStream(forcedName)
	var combinedUsage *transform.UsageMetadata
	var lastUsedToken string
	var activeToken string
	var resumeCheckpointAt time.Time
	var resumeCheckpointSeq int
	var resumeBody *spool.Buffer
	defer func() {
		if resumeBody != nil {
			_ = resumeBody.Close()
		}
	}()
	defer func() {
		if resultErr != nil && (lastUsedToken != "" || activeToken != "") {
			resultErr = redactContinuationError(resultErr, lastUsedToken, activeToken, account.APIKey)
		}
	}()
	openSegment := func() (*http.Response, error) {
		if segment > 0 {
			log.Printf("[ExpressContinuation] request=%s model=%s segment=%d sending=true source_segment=%d checkpoint_seq=%d checkpoint_age_ms=%d sent_token_sha256=%s",
				RequestIDFromContext(ctx), model, segment, segment-1, resumeCheckpointSeq, time.Since(resumeCheckpointAt).Milliseconds(), continuationTokenDigest(lastUsedToken))
		}
		resp, node, err := opener.Open(lifetime.ctx, request)
		if node.URI != "" {
			selected = node
		}
		return resp, err
	}
	openCurrentSegment := func() (*http.Response, error) {
		if segment == 0 {
			return openSegment()
		}
		outerLifetime.renewWinner(true)
		preferredExit := request.ResumeOn
		var queueDeadline time.Time
		if attemptWait > 0 {
			queueDeadline = time.Now().Add(attemptWait)
		}
		baseAttemptWait := request.AttemptWaitTimeout
		for openTry := 1; ; openTry++ {
			if !queueDeadline.IsZero() {
				remaining := time.Until(queueDeadline)
				if remaining <= 0 {
					return nil, errCandidateRaceTimeout
				}
				request.AttemptWaitTimeout = remaining
			} else {
				request.AttemptWaitTimeout = baseAttemptWait
			}
			if openTry <= continuationPreferOriginalAttempts && preferredExit.URI != "" {
				request.ResumeOn = preferredExit
			} else {
				request.ResumeOn = express.Node{}
			}
			resp, err := openSegment()
			if err == nil {
				return resp, nil
			}
			if lifetime.ctx.Err() != nil || isContinuationTerminalError(err) ||
				stopAfterSignatureFallback(ctx, err) {
				return nil, err
			}
			if !queueDeadline.IsZero() && !time.Now().Before(queueDeadline) {
				return nil, errCandidateRaceTimeout
			}
			if openTry >= continuationPreferOriginalAttempts && mode == "proxy" && selected.URI != "" {
				if rotator, ok := opener.(interface{ SwitchIfCurrent(string, string) error }); ok {
					_ = rotator.SwitchIfCurrent(account.ProjectID, selected.URI)
				}
			}
			status := NormalizeError(err).Code
			var upstream *express.UpstreamError
			if errors.As(err, &upstream) {
				status = upstream.Status
			}
			log.Printf("[ExpressContinuation] request=%s model=%s segment=%d attempt=%d status=%d retrying",
				RequestIDFromContext(ctx), model, segment, openTry, status)
			delay := config.Duration(c.cfg.ExpressSettings().RetryIntervalSeconds, time.Second)
			if !queueDeadline.IsZero() {
				remaining := time.Until(queueDeadline)
				if remaining <= 0 {
					return nil, errCandidateRaceTimeout
				}
				if delay > remaining {
					delay = remaining
				}
			}
			var sleepErr error
			if c.expressRaceSleep != nil {
				sleepErr = c.expressRaceSleep(lifetime.ctx, delay)
			} else {
				sleepErr = sleepCtx(lifetime.ctx, delay)
			}
			if sleepErr != nil {
				return nil, sleepErr
			}
			if !queueDeadline.IsZero() && !time.Now().Before(queueDeadline) {
				return nil, errCandidateRaceTimeout
			}
			outerLifetime.renewWinner(true)
		}
	}
	for {
		resp, err := openCurrentSegment()
		if cause := context.Cause(lifetime.ctx); cause != nil {
			if resp != nil {
				_ = resp.Body.Close()
			}
			return cause
		}
		if err != nil {
			return err
		}
		// A public session can have resolved a different project or location.
		// Pin the actual Google resource once the first segment is open.
		if resp.Request != nil && resp.Request.URL != nil {
			request.Path = strings.TrimPrefix(resp.Request.URL.Path, "/")
		}
		var segmentUsage *transform.UsageMetadata
		var segmentFinish, checkpoint string
		segmentStartTime := time.Now()
		segmentCheckpoints := 0
		var checkpointAt time.Time
		segmentStartPending := segment > 0
		finished = false
		err = func() error {
			resp.Body = &raceResponseBody{ReadCloser: resp.Body}
			defer resp.Body.Close()
			stopClose := context.AfterFunc(lifetime.ctx, func() { _ = resp.Body.Close() })
			defer stopClose()

			var (
				finishGraceMu        sync.Mutex
				finishGraceTimer     *time.Timer
				finishGraceTriggered atomic.Bool
			)
			defer func() {
				finishGraceMu.Lock()
				if finishGraceTimer != nil {
					finishGraceTimer.Stop()
				}
				finishGraceMu.Unlock()
			}()

			scanErr := scanStreamRaw(lifetime.ctx, resp.Body, func(raw []byte) (bool, error) {
				decoded, err := decodeExpressFrame(raw, true)
				if err != nil {
					return false, err
				}
				if token := decoded.ContinuationToken; token != "" {
					checkpoint = token
					activeToken = token
					segmentCheckpoints++
					checkpointAt = time.Now()
					outerLifetime.renewWinner(false)
					log.Printf("[ExpressContinuation] request=%s model=%s segment=%d node=%q checkpoint_seen=true checkpoint_seq=%d token_sha256=%s token_bytes=%d elapsed_ms=%d",
						RequestIDFromContext(ctx), model, segment, selected.Name, segmentCheckpoints, continuationTokenDigest(token), len(token), time.Since(segmentStartTime).Milliseconds())
				}
				if decoded.HasError {
					failure := expressEnvelopeFailure(raw, account.APIKey, request.RedactSecrets...)
					status := expressErrorStatus(failure)
					reportStatus(status)
					elapsed := time.Duration(0)
					if !attemptStartedAt.IsZero() {
						elapsed = time.Since(attemptStartedAt)
					}
					_ = resp.Body.Close()
					if observer, ok := opener.(interface {
						ObserveResponseFailure(express.Request, express.Node, *http.Response, error, time.Duration, bool) error
					}); ok {
						failure = observer.ObserveResponseFailure(request, selected, resp, failure, elapsed, !valid && segment == 0)
					} else {
						if observer, ok := opener.(interface {
							ObserveUpstreamStatus(express.Node, int, time.Duration)
						}); ok {
							observer.ObserveUpstreamStatus(selected, status, elapsed)
						}
						streak := 0
						if status == http.StatusTooManyRequests {
							if observer, ok := opener.(interface{ ObserveBody429(string) int }); ok {
								streak = observer.ObserveBody429(selected.URI)
							}
						} else if rotator, ok := opener.(interface{ SwitchIfCurrent(string, string) error }); ok {
							_ = rotator.SwitchIfCurrent(account.ProjectID, selected.URI)
						}
						if request.OnAttempt != nil {
							request.OnAttempt(selected, status, streak)
						}
					}
					return false, failure
				}
				chunk := decoded.Chunk
				if chunk == nil {
					return false, nil
				}
				if chunk.UsageMetadata != nil {
					segmentUsage = transform.MergeUsageMetadata(segmentUsage, chunk.UsageMetadata)
					effectiveUsage := segmentUsage
					if segment > 0 {
						effectiveUsage = sumExpressContinuationUsage(combinedUsage, segmentUsage)
					}
					chunk.UsageMetadata = effectiveUsage
					if segment > 0 {
						timing.SetExpressUsage(effectiveUsage)
					} else {
						timing.ObserveExpressUsage(effectiveUsage)
					}
				}
				finish := chunkFinishReasonTyped(chunk)
				if finish != "" && finish != finishReasonUnspecified {
					segmentFinish = finish
					canResumeMalformed := finish == "MALFORMED_FUNCTION_CALL" && stream && checkpoint != "" &&
						checkpoint != lastUsedToken && segment < maxContinuationSegments && !expressSignatureFallbackApplied(ctx)
					if finish == "CONTINUATION" {
						if checkpoint == "" {
							return false, NewNetworkError(errors.New("Express continuation ended without a checkpoint"))
						}
						for _, candidate := range chunk.Candidates {
							if candidate != nil && candidate.FinishReason == "CONTINUATION" {
								candidate.FinishReason = ""
							}
						}
					} else if canResumeMalformed {
						for _, candidate := range chunk.Candidates {
							if candidate != nil && candidate.FinishReason == "MALFORMED_FUNCTION_CALL" {
								candidate.FinishReason = ""
							}
						}
					} else {
						finished = true
						// Terminal finish reasons invalidate any earlier checkpoint.
						checkpoint = ""
					}
				}
				if err := toolStream.Rewrite(chunk); err != nil {
					return false, newToolTransportError(err)
				}
				if chunk.PromptFeedback != nil && chunk.PromptFeedback.BlockReason != "" && chunk.PromptFeedback.BlockReason != "BLOCK_REASON_UNSPECIFIED" && chunk.PromptFeedback.BlockReason != "BLOCKED_REASON_UNSPECIFIED" {
					checkpoint = ""
					msg := strings.TrimSpace(chunk.PromptFeedback.BlockReasonMessage)
					if msg == "" {
						msg = "Express prompt blocked"
					}
					return false, NewSafetyError(msg, chunk.PromptFeedback.BlockReason, nil)
				}
				if transform.IsSafetyFinishReason(finish) {
					checkpoint = ""
					return false, NewSafetyError("Express response blocked", finish, nil)
				}
				if !stream && finish != "CONTINUATION" && (finish != "STOP" || !strategy.IsValidResponse(chunk)) {
					return false, NewEmptyResponseError("Express returned no complete STOP result", nil)
				}
				meaningful := strategy.IsValidChunk(chunk)
				if meaningful {
					outerLifetime.renewWinner(false)
				}
				if meaningful && !valid {
					if !lifetime.win(0) {
						return false, context.Cause(lifetime.ctx)
					}
					valid = true
					if observer, ok := opener.(interface{ ConfirmSuccess(string) }); ok {
						observer.ConfirmSuccess(selected.URI)
						stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) { a.ExpressNode429 = 0 })
					}
					winProto := transport.SafeProtocolOf(selected.URI, nil)
					stats.UpdateReq(reqIDForStats, func(a *stats.ActiveRequest) {
						a.Status = "Express 接收上游输出"
						a.ExpressHTTPStatus = 0
						if location != "" {
							a.ExpressLocation = location
						}
						if winProto != "" {
							a.NodeProtocol = winProto
						}
					})
					observeCandidate(ctx, timing, selected.Name, selected.URI)
					if stream {
						TimingFromContext(ctx).MarkWinner(timing)
					}
					if segment > 0 {
						stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
							a.ContinuationTriggered = true
							a.ContinuationSegments = segment
						})
					}
					for _, previous := range metadata {
						startFlag := segmentStartPending
						segmentStartPending = false
						if !emit(previous, startFlag) {
							return true, context.Canceled
						}
					}
					metadata = nil
				}
				if valid {
					startFlag := segmentStartPending
					segmentStartPending = false
					if !emit(chunk, startFlag) {
						return true, context.Canceled
					}
				} else {
					metadata = append(metadata, chunk)
				}
				endExpected := finished || ((segmentFinish == "CONTINUATION" || segmentFinish == "MALFORMED_FUNCTION_CALL") && checkpoint != "")
				if endExpected {
					if chunk.UsageMetadata != nil {
						return true, nil
					}
					finishGraceMu.Lock()
					if finishGraceTimer == nil && expressFinishGraceTimeout > 0 {
						finishGraceTimer = time.AfterFunc(expressFinishGraceTimeout, func() {
							finishGraceTriggered.Store(true)
							_ = resp.Body.Close()
						})
					}
					finishGraceMu.Unlock()
				}
				return false, nil
			}, func() { timing.MarkFirstByte(time.Now().UnixNano()) })
			if scanErr != nil && finishGraceTriggered.Load() && lifetime.ctx.Err() == nil && (finished || checkpoint != "") {
				return nil
			}
			return scanErr
		}()
		logEnded := func() {
			if segmentCheckpoints > 0 || segment > 0 || (segmentFinish != "" && segmentFinish != "STOP") || err != nil || time.Since(segmentStartTime) >= 5*time.Minute {
				log.Printf("[ExpressContinuation] request=%s model=%s segment=%d node=%q ended=true finish_reason=%q checkpoints=%d had_checkpoint=%t elapsed_ms=%d has_err=%t",
					RequestIDFromContext(ctx), model, segment, selected.Name, segmentFinish, segmentCheckpoints, checkpoint != "", time.Since(segmentStartTime).Milliseconds(), err != nil)
			}
		}
		if cause := context.Cause(lifetime.ctx); cause != nil {
			return cause
		}
		if checkpoint == "" || !expressCanResume(stream, segmentFinish, err) || stopAfterSignatureFallback(ctx, err) {
			logEnded()
			if err != nil {
				return err
			}
			break
		}
		if checkpoint == lastUsedToken {
			logEnded()
			return NewNetworkError(errors.New("Express continuation returned a previously used checkpoint"))
		}
		if segment >= maxContinuationSegments {
			logEnded()
			return NewNetworkError(errors.New("Express continuation exceeded maximum segments"))
		}
		lastUsedToken = checkpoint
		resumeCheckpointAt = checkpointAt
		resumeCheckpointSeq = segmentCheckpoints
		logEnded()
		combinedUsage = sumExpressContinuationUsage(combinedUsage, segmentUsage)
		resumedBody, err := expressContinuationBody(body, checkpoint)
		if err != nil {
			return err
		}
		if resumeBody != nil {
			_ = resumeBody.Close()
		}
		resumeBody = resumedBody
		request.Body = resumedBody
		request.ResumeOn = selected
		request.RedactSecrets = []string{checkpoint}
		if !request.SkipAttemptWait {
			continuationWait := 300 * time.Second
			if c.cfg != nil {
				continuationWait = config.Duration(c.cfg.ExpressSettings().ResponseIdleTimeoutSeconds, time.Second)
			}
			if attemptWait > continuationWait {
				continuationWait = attemptWait
			}
			request.AttemptWaitTimeout = continuationWait
		}
		if !valid {
			lifetime.disarm()
		}
		segment++
		request.ContinuationSegment = segment
		toolStream.BeginContinuationSegment()
		timing.ObserveContinuation(segment)
		if valid {
			stats.UpdateReq(RequestIDFromContext(ctx), func(a *stats.ActiveRequest) {
				a.ContinuationTriggered = true
				a.ContinuationSegments = segment
			})
		}
		log.Printf("[ExpressContinuation] request=%s model=%s segment=%d node=%q resuming=true finish_reason=%q source_segment=%d checkpoints=%d checkpoint_seq=%d checkpoint_age_ms=%d latest_token_sha256=%s",
			RequestIDFromContext(ctx), model, segment, selected.Name, segmentFinish, segment-1, segmentCheckpoints, resumeCheckpointSeq, time.Since(resumeCheckpointAt).Milliseconds(), continuationTokenDigest(checkpoint))
	}
	if cause := context.Cause(lifetime.ctx); cause != nil {
		return cause
	}
	if !valid {
		return NewEmptyResponseError("Express returned no valid content", nil)
	}
	if err := toolStream.Finish(); err != nil {
		return newToolTransportError(err)
	}
	if !finished {
		return ErrStreamIncomplete
	}
	return nil
}

// Keep the Body contract explicit without retaining another payload copy.
var _ express.Body = (*spool.Buffer)(nil)

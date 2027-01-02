package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

const (
	defaultKeywordBlockMessage = "请求触发拦截规则，已终止处理"
	defaultMaxDurationNotice   = "\n\n[提示：请求已达到服务端最大处理时长，已自动结束输出]"
)

// errGracefulMaxDuration 标记请求触发了服务端最大处理时长主动收尾（超时收尾）。
var errGracefulMaxDuration = errors.New("graceful max duration reached")

// inputGuardResult 描述一次请求输入拦截（最大输入限制 / 关键词拦截）的判定结果。
// 注意：严禁将命中的关键词原文写入任何对外或公开状态字段。
type inputGuardResult struct {
	Blocked    bool
	StatusCode int
	ErrorCode  string
	Mode       string
	Message    string
	Suggestion string
	ThreePart  string
}

// checkRequestInputGuard 对已解码的 GeminiRequest 执行最大输入限制与关键词拦截判定。
// /express/no（unadjusted=true）调用方应跳过本函数。
func checkRequestInputGuard(policy config.EffectiveRequestPolicy, req *transform.GeminiRequest, promptTok int) inputGuardResult {
	if req == nil {
		return inputGuardResult{}
	}
	checkLimit := policy.MaxInputTokens > 0 || policy.MaxInputChars > 0
	var rules []string
	if policy.KeywordBlockEnabled {
		rules = config.ParseKeywordBlockRules(policy.KeywordBlockRules)
	}
	checkKeyword := len(rules) > 0
	if !checkLimit && !checkKeyword {
		return inputGuardResult{}
	}

	var inspection vertex.RequestInputInspection
	if policy.MaxInputChars > 0 || checkKeyword {
		inspection = vertex.InspectRequestInput(req, rules)
	}

	// 1. 最大输入限制（Token + 纯字符数）
	if checkLimit {
		overTok := policy.MaxInputTokens > 0 && promptTok > policy.MaxInputTokens
		overChar := policy.MaxInputChars > 0 && inspection.RuneCount > policy.MaxInputChars
		if overTok || overChar {
			msg := strings.TrimSpace(policy.MaxInputMessage)
			if msg == "" {
				switch {
				case overTok && overChar:
					msg = fmt.Sprintf("请求输入约 %d Token（%d 字符），已超过服务端限制", promptTok, inspection.RuneCount)
				case overTok:
					msg = fmt.Sprintf("请求输入约 %d Token，已超过服务端限制（最大 %d Token）", promptTok, policy.MaxInputTokens)
				default:
					msg = fmt.Sprintf("请求输入共 %d 字符，已超过服务端限制（最大 %d 字符）", inspection.RuneCount, policy.MaxInputChars)
				}
			}
			const suggestion = "请精简历史对话或缩减输入内容后重试"
			return inputGuardResult{
				Blocked:    true,
				StatusCode: http.StatusBadRequest,
				ErrorCode:  "input_limit_exceeded",
				Mode:       config.NormalizeInterceptMode(policy.MaxInputMode),
				Message:    msg,
				Suggestion: suggestion,
				ThreePart:  formatStructuredLocalErrorMessage(http.StatusBadRequest, msg, suggestion),
			}
		}
	}

	// 2. 关键词拦截（绝不将命中的关键词原文写入报错文案或公开状态字段）
	if checkKeyword && inspection.MatchedKeyword != "" {
		msg := strings.TrimSpace(policy.KeywordBlockMessage)
		if msg == "" {
			msg = defaultKeywordBlockMessage
		}
		const suggestion = "请调整输入内容后重新发起请求"
		return inputGuardResult{
			Blocked:    true,
			StatusCode: http.StatusForbidden,
			ErrorCode:  "keyword_blocked",
			Mode:       config.NormalizeInterceptMode(policy.KeywordBlockMode),
			Message:    msg,
			Suggestion: suggestion,
			ThreePart:  formatStructuredLocalErrorMessage(http.StatusForbidden, msg, suggestion),
		}
	}

	return inputGuardResult{}
}

type openAICompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

type openAIUsageWithDetails struct {
	PromptTokens            int                            `json:"prompt_tokens"`
	CompletionTokens        int                            `json:"completion_tokens"`
	TotalTokens             int                            `json:"total_tokens"`
	CompletionTokensDetails *openAICompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

type openAIChatResponseWithDetails struct {
	ID      string                   `json:"id"`
	Object  string                   `json:"object"`
	Created int64                    `json:"created"`
	Model   string                   `json:"model"`
	Choices []transform.OpenAIChoice `json:"choices"`
	Usage   *openAIUsageWithDetails  `json:"usage,omitempty"`
}

func buildOpenAIUsageWithDetails(promptTok, completionTok, thoughtTok int) *openAIUsageWithDetails {
	if promptTok < 0 {
		promptTok = 0
	}
	if completionTok < 0 {
		completionTok = 0
	}
	if thoughtTok < 0 {
		thoughtTok = 0
	}
	u := &openAIUsageWithDetails{
		PromptTokens:     promptTok,
		CompletionTokens: completionTok,
		TotalTokens:      promptTok + completionTok,
	}
	if thoughtTok > 0 {
		u.CompletionTokensDetails = &openAICompletionTokensDetails{
			ReasoningTokens: thoughtTok,
		}
	}
	return u
}

func buildEstimatedGeminiUsageMetadata(promptTok, contentTok, thoughtTok int) *transform.UsageMetadata {
	if promptTok < 0 {
		promptTok = 0
	}
	if contentTok < 0 {
		contentTok = 0
	}
	if thoughtTok < 0 {
		thoughtTok = 0
	}
	return &transform.UsageMetadata{
		PromptTokenCount:     promptTok,
		CandidatesTokenCount: contentTok,
		ThoughtsTokenCount:   thoughtTok,
		TotalTokenCount:      promptTok + contentTok + thoughtTok,
	}
}

// writeInputGuardResponse 按配置的拦截响应模式（standard / chat_reply）向客户端写出拦截结果。
// standard 模式始终返回标准 HTTP 400/403 三段式错误；chat_reply 模式返回 HTTP 200 正常聊天回复与估算 usage。
func writeInputGuardResponse(w http.ResponseWriter, proto errorProtocol, isStream bool, model, respID string, created int64, promptTok int, res inputGuardResult) {
	markLogicalErrorStatus(w, res.StatusCode)
	spec := proxyError{
		HTTPStatus:   res.StatusCode,
		ErrorCode:    res.ErrorCode,
		OpenAIType:   defaultOpenAITypeForHTTP(res.StatusCode),
		GeminiStatus: geminiStatusForHTTP(res.StatusCode),
		Translation:  res.Message,
		Suggestion:   res.Suggestion,
	}

	if res.Mode != config.InterceptModeChatReply {
		applyCommonErrorHeaders(w, spec, false)
		if proto == errorProtoOpenAI {
			_ = writeJSON(w, spec.status(), spec.openAIPayload())
		} else {
			_ = writeJSON(w, spec.status(), spec.geminiPayload())
		}
		return
	}

	applyCommonErrorHeaders(w, spec, true)
	msg := res.Message
	compTok := vertex.EstimateTextTokens(msg)
	if strings.TrimSpace(model) == "" {
		model = defaultChatReplyName
	}

	if proto == errorProtoOpenAI {
		if respID == "" {
			respID = transform.NewOpenAIRequestID()
		}
		if created <= 0 {
			created = time.Now().Unix()
		}
		stop := "stop"
		usage := buildOpenAIUsageWithDetails(promptTok, compTok, 0)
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
			_ = sw.writeJSON(openAIChatResponseWithDetails{
				ID:      respID,
				Object:  transform.OpenAIObjectChunk,
				Created: created,
				Model:   model,
				Choices: []transform.OpenAIChoice{},
				Usage:   usage,
			})
			_ = sw.writeBytes(openAIStreamDoneBytes)
			return
		}
		_ = writeJSON(w, http.StatusOK, openAIChatResponseWithDetails{
			ID:      respID,
			Object:  transform.OpenAIObjectComplete,
			Created: created,
			Model:   model,
			Choices: []transform.OpenAIChoice{{
				Index:        0,
				Message:      &transform.OpenAIMessage{Role: "assistant", Content: msg},
				FinishReason: &stop,
			}},
			Usage: usage,
		})
		return
	}

	// Gemini 协议 chat_reply：输出 HTTP 200 正常回复 + finishReason=STOP + 估算 usageMetadata。
	usageMeta := buildEstimatedGeminiUsageMetadata(promptTok, compTok, 0)
	payload := map[string]any{
		"candidates": []map[string]any{{
			"content": map[string]any{
				"role":  "model",
				"parts": []map[string]any{{"text": msg}},
			},
			"finishReason": "STOP",
			"index":        0,
		}},
		"usageMetadata": usageMeta,
	}
	if isStream {
		sw := newSSEWriter(w, "text/event-stream; charset=utf-8")
		_ = sw.writeJSON(payload)
		return
	}
	_ = writeJSON(w, http.StatusOK, payload)
}

// withGracefulMaxDuration 基于请求进入代理的总时刻 start 派生最大处理时长主动收尾子上下文。
// /express/no（unadjusted=true）或 max_duration_seconds<=0 时直接返回原上下文。
func withGracefulMaxDuration(parent context.Context, start time.Time, policy config.EffectiveRequestPolicy, unadjusted bool) (context.Context, context.CancelFunc, int) {
	if unadjusted || policy.MaxDurationSeconds <= 0 {
		return parent, func() {}, 0
	}
	limitSec := policy.MaxDurationSeconds
	if start.IsZero() {
		start = time.Now()
	}
	deadline := start.Add(time.Duration(limitSec) * time.Second)
	genCtx, cancelGen := context.WithDeadlineCause(parent, deadline, errGracefulMaxDuration)
	return genCtx, cancelGen, limitSec
}

// isGracefulMaxDurationTriggered 准确判断是否因服务端最大处理时长到期触发主动收尾。
// 当下游客户端已取消、管理员强制停止或服务进入版本更新排干时返回 false，绝不误判为超时收尾。
func isGracefulMaxDurationTriggered(clientCtx, genCtx context.Context, reqID string) bool {
	if genCtx == nil {
		return false
	}
	if clientCtx != nil && clientCtx.Err() != nil {
		return false
	}
	if reqID != "" && stats.ReqStoppedByAdmin(reqID) {
		return false
	}
	if errors.Is(context.Cause(genCtx), errUpdateDrain) {
		return false
	}
	return errors.Is(context.Cause(genCtx), errGracefulMaxDuration)
}

// buildGracefulTimeoutNotice 返回超时收尾附加提示文本；若尚未向客户端写出任何内容，去除开头多余空行。
func buildGracefulTimeoutNotice(policy config.EffectiveRequestPolicy, hasOutput bool) string {
	notice := policy.MaxDurationNotice
	if strings.TrimSpace(notice) == "" {
		notice = defaultMaxDurationNotice
	}
	if !hasOutput {
		notice = strings.TrimLeft(notice, "\r\n")
	}
	return notice
}

func formatGracefulTimeoutReason(maxDurSec int) string {
	return fmt.Sprintf("已达到服务端设定的最大处理时长（%d 秒），已主动结束并附加提示", maxDurSec)
}

// shouldUseGracefulTimeoutReply 按 3 档 max_duration_mode 决定超时到期时是否走 HTTP 200 超时收尾：
// - standard（默认）：始终返回标准错误（绝不走 200 超时收尾）
// - chat_reply_if_output：仅在曾经输出过实质内容（hasOutput=true）时走 200 超时收尾，否则返回应有错误
// - chat_reply：无论是否曾输出均走 200 超时收尾并附加提示
func shouldUseGracefulTimeoutReply(policy config.EffectiveRequestPolicy, hasOutput bool) bool {
	switch config.NormalizeMaxDurationMode(policy.MaxDurationMode) {
	case config.MaxDurationModeChatReply:
		return true
	case config.MaxDurationModeChatReplyIfOutput:
		return hasOutput
	default:
		return false
	}
}

// buildMaxDurationStandardError 构造最大处理时长到期时的标准 HTTP 504 三段式错误对象。
func buildMaxDurationStandardError(maxDurSec int) proxyError {
	return proxyError{
		HTTPStatus:   http.StatusGatewayTimeout,
		ErrorCode:    "max_duration_exceeded",
		OpenAIType:   defaultOpenAITypeForHTTP(http.StatusGatewayTimeout),
		GeminiStatus: "DEADLINE_EXCEEDED",
		Translation:  fmt.Sprintf("请求已达到服务端设定的最大处理时长（%d 秒），处理已终止", maxDurSec),
		Suggestion:   "请稍后重新发起请求，或减少预期输出内容以缩短生成耗时",
	}
}

// buildMaxDurationErrorSpec 构造最大处理时长到期走「返回应有错误」路径的规范化 504 proxyError：
// 若上游经历连续重试未果（ve != nil && ve.RetryCount > 0），复用 buildProxyErrorFromVertex 生成
// 持续重试撞超时四段式 504 报错；否则返回标准 HTTP 504 三段式最大处理时长报错。
func buildMaxDurationErrorSpec(ctx context.Context, maxDurSec int, ve *vertex.VertexError) proxyError {
	if ve != nil && ve.RetryCount > 0 {
		timeoutVE := (&vertex.VertexError{
			Code:    http.StatusGatewayTimeout,
			Status:  "DEADLINE_EXCEEDED",
			Kind:    "timeout",
			Message: cancellationMessage,
		}).WithCause(context.DeadlineExceeded)
		inheritRetryContext(timeoutVE, ve)
		return buildProxyErrorFromVertex(ctx, timeoutVE)
	}
	return buildMaxDurationStandardError(maxDurSec)
}

// writeMaxDurationStandardUnaryError 在非流式路径下以标准 HTTP 504 错误响应（始终绕过全局 error_response_mode）。
func writeMaxDurationStandardUnaryError(ctx context.Context, w http.ResponseWriter, keepalive *jsonKeepaliveWriter, proto errorProtocol, maxDurSec int, ve *vertex.VertexError) (int, string, error) {
	spec := buildMaxDurationErrorSpec(ctx, maxDurSec, ve)
	markLogicalErrorStatus(w, spec.status())
	var payload any
	if proto == errorProtoOpenAI {
		payload = spec.openAIPayload()
	} else {
		payload = spec.geminiPayload()
	}
	var writeErr error
	if keepalive != nil {
		if !keepalive.hasStarted() {
			applyCommonErrorHeaders(w, spec, false)
		}
		writeErr = keepalive.writeFinalJSON(spec.status(), payload)
	} else {
		applyCommonErrorHeaders(w, spec, false)
		writeErr = writeJSON(w, spec.status(), payload)
	}
	return spec.status(), spec.formattedMessage(), writeErr
}

// writeMaxDurationStandardStreamError 在流式路径下以标准 HTTP 504 错误响应（始终绕过全局 error_response_mode）：
// 未写响应头时返回标准 504 JSON，已写 SSE 响应头时输出 504 错误帧（OpenAI 协议补 [DONE]，绝不发 stop/STOP）。
func writeMaxDurationStandardStreamError(ctx context.Context, w http.ResponseWriter, sw *sseWriter, proto errorProtocol, maxDurSec int, ve *vertex.VertexError) (int, string, bool) {
	spec := buildMaxDurationErrorSpec(ctx, maxDurSec, ve)
	markLogicalErrorStatus(w, spec.status())
	var payload any
	if proto == errorProtoOpenAI {
		payload = spec.openAIPayload()
	} else {
		payload = spec.geminiPayload()
	}
	if sw == nil || !sw.hasWritten() {
		applyCommonErrorHeaders(w, spec, false)
		if err := writeJSON(w, spec.status(), payload); err != nil {
			return spec.status(), spec.formattedMessage(), false
		}
		return spec.status(), spec.formattedMessage(), true
	}
	if !sw.writeJSON(payload) {
		return spec.status(), spec.formattedMessage(), false
	}
	if proto == errorProtoOpenAI && !sw.writeBytes(openAIStreamDoneBytes) {
		return spec.status(), spec.formattedMessage(), false
	}
	return spec.status(), spec.formattedMessage(), true
}

// writeOpenAIStreamGracefulTimeout 按 OpenAI 流式规范输出附加提示、finish_reason="stop"、可选估算 usage 与 [DONE]。
func writeOpenAIStreamGracefulTimeout(
	sw *sseWriter,
	model, respID string,
	created int64,
	first bool,
	notice string,
	includeUsage bool,
	promptTok int,
	tokEst *vertex.StreamTokenEstimator,
) bool {
	delta := &transform.OpenAIDelta{Content: notice}
	if first {
		delta.Role = "assistant"
	}
	if !sw.writeJSON(transform.OpenAIChatResponse{
		ID:      respID,
		Object:  transform.OpenAIObjectChunk,
		Created: created,
		Model:   model,
		Choices: []transform.OpenAIChoice{{
			Index:        0,
			Delta:        delta,
			FinishReason: nil,
		}},
	}) {
		return false
	}
	stop := "stop"
	if !sw.writeJSON(transform.OpenAIChatResponse{
		ID:      respID,
		Object:  transform.OpenAIObjectChunk,
		Created: created,
		Model:   model,
		Choices: []transform.OpenAIChoice{{
			Index:        0,
			Delta:        &transform.OpenAIDelta{},
			FinishReason: &stop,
		}},
	}) {
		return false
	}
	if includeUsage {
		usage := buildOpenAIUsageWithDetails(promptTok, tokEst.CandidatesTokens(), tokEst.ThoughtTokens())
		if !sw.writeJSON(openAIChatResponseWithDetails{
			ID:      respID,
			Object:  transform.OpenAIObjectChunk,
			Created: created,
			Model:   model,
			Choices: []transform.OpenAIChoice{},
			Usage:   usage,
		}) {
			return false
		}
	}
	return sw.writeBytes(openAIStreamDoneBytes)
}

// buildGeminiGracefulTimeoutPayload 构造 Gemini 超时收尾的标准 HTTP 200 载荷（流式帧与非流式响应共用）。
func buildGeminiGracefulTimeoutPayload(notice string, promptTok int, tokEst *vertex.StreamTokenEstimator) map[string]any {
	return map[string]any{
		"candidates": []map[string]any{{
			"content": map[string]any{
				"role":  "model",
				"parts": []map[string]any{{"text": notice}},
			},
			"finishReason": "STOP",
			"index":        0,
		}},
		"usageMetadata": buildEstimatedGeminiUsageMetadata(promptTok, tokEst.ContentTokens(), tokEst.ThoughtTokens()),
	}
}

// shouldGracefulTimeoutAfterCollect 判断聚合/非流式路径在 executePipelineChat 返回后是否必须进入超时收尾。
// 当 genCtx 因最大时长到期触发时，若上游报错或 StreamChatCollect 返回的部分响应不含自然 finishReason，均须超时收尾。
func shouldGracefulTimeoutAfterCollect(clientCtx, genCtx context.Context, reqID string, resp *transform.GeminiResponse, ve *vertex.VertexError) bool {
	if !isGracefulMaxDurationTriggered(clientCtx, genCtx, reqID) {
		return false
	}
	if ve != nil || resp == nil {
		return true
	}
	fr := strings.TrimSpace(firstCandidateFinishReason(resp))
	return fr == "" || fr == transform.FinishReasonUnspecified
}

// resolveGracefulPromptTokens 在超时收尾时优先采用上游已回报的精确 promptTokenCount（若 >0），否则沿用本地估算。
func resolveGracefulPromptTokens(ctx context.Context, fallback int) int {
	if u, ok := vertex.TimingFromContext(ctx).WinnerUsage(); ok && u != nil && u.PromptTokenCount > 0 {
		return u.PromptTokenCount
	}
	return fallback
}

// collectPartialResponseTokens 将聚合路径在超时前已收集到的响应 parts 累加进 tokEst，并返回是否存在可交付内容。
func collectPartialResponseTokens(resp *transform.GeminiResponse, tokEst *vertex.StreamTokenEstimator) bool {
	if resp == nil || len(resp.Candidates) == 0 {
		return false
	}
	hasDeliverable := chunkHasDeliverableParts(&transform.GeminiChunk{Candidates: resp.Candidates})
	if tokEst != nil {
		for _, cand := range resp.Candidates {
			if cand == nil || cand.Content == nil {
				continue
			}
			tokEst.ObserveParts(cand.Content.Parts)
		}
	}
	return hasDeliverable
}

// buildGeminiPartialGracefulTimeoutResponse 将超时收尾提示追加到已收集的 GeminiResponse（若无部分内容则新建），
// 并写入 finishReason="STOP" 与基于 tokEst 的估算 usageMetadata。
func buildGeminiPartialGracefulTimeoutResponse(resp *transform.GeminiResponse, notice string, promptTok int, tokEst *vertex.StreamTokenEstimator) any {
	if resp == nil || len(resp.Candidates) == 0 {
		return buildGeminiGracefulTimeoutPayload(notice, promptTok, tokEst)
	}
	firstCand := resp.Candidates[0]
	if firstCand == nil {
		firstCand = &transform.Candidate{Index: 0}
		resp.Candidates[0] = firstCand
	}
	if firstCand.Content == nil {
		firstCand.Content = &transform.Content{Role: "model"}
	} else if firstCand.Content.Role == "" {
		firstCand.Content.Role = "model"
	}
	firstCand.Content.Parts = append(firstCand.Content.Parts, transform.Part{Text: notice})
	firstCand.FinishReason = "STOP"
	resp.UsageMetadata = buildEstimatedGeminiUsageMetadata(promptTok, tokEst.ContentTokens(), tokEst.ThoughtTokens())
	return resp
}

// buildOpenAIUnaryGracefulTimeoutResponse 构造 OpenAI 非流式超时收尾响应（完整保留已收集部分内容并追加提示 + 估算 usage）。
func buildOpenAIUnaryGracefulTimeoutResponse(
	resp *transform.GeminiResponse,
	hasPartial bool,
	model, respID string,
	created int64,
	notice string,
	promptTok int,
	tokEst *vertex.StreamTokenEstimator,
) openAIChatResponseWithDetails {
	stop := "stop"
	usage := buildOpenAIUsageWithDetails(promptTok, tokEst.CandidatesTokens(), tokEst.ThoughtTokens())
	if !hasPartial || resp == nil || len(resp.Candidates) == 0 {
		return openAIChatResponseWithDetails{
			ID:      respID,
			Object:  transform.OpenAIObjectComplete,
			Created: created,
			Model:   model,
			Choices: []transform.OpenAIChoice{{
				Index:        0,
				Message:      &transform.OpenAIMessage{Role: "assistant", Content: notice},
				FinishReason: &stop,
			}},
			Usage: usage,
		}
	}
	firstCand := resp.Candidates[0]
	if firstCand == nil {
		firstCand = &transform.Candidate{Index: 0}
		resp.Candidates[0] = firstCand
	}
	if firstCand.Content == nil {
		firstCand.Content = &transform.Content{Role: "model"}
	} else if firstCand.Content.Role == "" {
		firstCand.Content.Role = "model"
	}
	firstCand.Content.Parts = append(firstCand.Content.Parts, transform.Part{Text: notice})
	firstCand.FinishReason = "STOP"
	converted := transform.OpenAICompleteResponse(resp, model, respID, created, promptTok, tokEst.CandidatesTokens())
	for i := range converted.Choices {
		fr := "stop"
		converted.Choices[i].FinishReason = &fr
	}
	return openAIChatResponseWithDetails{
		ID:      converted.ID,
		Object:  converted.Object,
		Created: converted.Created,
		Model:   converted.Model,
		Choices: converted.Choices,
		Usage:   usage,
	}
}

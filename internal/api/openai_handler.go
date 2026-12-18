package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

var (
	openAIStreamDoneBytes = []byte(transform.OpenAIStreamDone)
)

// OpenAIHandler 处理 /v1/chat/completions 请求，完成协议转换，并在流式输出中补充 [DONE] 终止帧与空闲保活心跳。
type OpenAIHandler struct {
	handler
}

// handleChatCompletions 处理 /v1/chat/completions 请求。
func (o *OpenAIHandler) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		o.openaiError(w, http.StatusMethodNotAllowed, "仅支持 POST 请求", transform.OpenAIErrTypeInvalidRequest, "")
		return
	}
	r = r.WithContext(withAPIProtocol(r.Context(), "OpenAI"))

	start := reqStart(r.Context())
	reqID := vertex.RequestIDFromContext(r.Context())
	created := start.Unix()
	if created == 0 {
		created = time.Now().Unix()
	}
	respID := transform.NewOpenAIRequestID()

	var in transform.OpenAIChatRequest
	if err := decodeOpenAIInput(r, &in); err != nil {
		o.openaiError(w, http.StatusBadRequest, "请求体不是有效的 JSON", transform.OpenAIErrTypeInvalidRequest, "")
		return
	}
	if strings.TrimSpace(in.Model) == "" {
		o.openaiError(w, http.StatusBadRequest, "缺少 model 字段", transform.OpenAIErrTypeInvalidRequest, "model")
		return
	}

	ctx := r.Context()
	public := vertex.PublicRaceFrom(ctx) != nil
	if public {
		var err error
		ctx, err = preparePublicModel(ctx, in.Model, o.cfg)
		if err != nil {
			o.openaiError(w, http.StatusBadRequest, err.Error(), transform.OpenAIErrTypeInvalidRequest, "model")
			return
		}
		r = r.WithContext(ctx)
	} else {
		var err error
		ctx, err = preparePersonalModel(ctx, in.Model, o.cfg)
		if err != nil {
			o.openaiError(w, http.StatusBadRequest, err.Error(), transform.OpenAIErrTypeInvalidRequest, "model")
			return
		}
		r = r.WithContext(ctx)
	}
	resolved := resolveRequestModel(ctx, in.Model, o.cfg)
	image := public && resolved.Family == transform.FamilyImage
	if resolved.Family != transform.FamilyText && !image {
		o.openaiError(w, http.StatusBadRequest,
			"模型 "+resolved.ActualModel+" 为非文本模型，不支持该对话接口",
			transform.OpenAIErrTypeInvalidRequest, "model")
		return
	}
	if image && in.Stream {
		o.openaiError(w, http.StatusBadRequest, "图片模型在对话接口中仅支持非流式请求（stream=false）", transform.OpenAIErrTypeInvalidRequest, "stream")
		return
	}

	gemReq, _, err := transform.OpenAIChatToGemini(&in, resolved.ActualModel, o.cfg)
	if err != nil {
		status := http.StatusBadRequest
		o.openaiError(w, status, err.Error(), transform.OpenAIErrTypeInvalidRequest, "")
		total := time.Since(start)
		o.recordUsageSimple(r.Context(), resolved, nil, false, status, err.Error(), 0, 0, 0, total, 0, total, false, transform.StreamModeAggregate, "", "")
		return
	}
	if p := vertex.PublicRaceFrom(ctx); p != nil && !p.Adjust {
		gemReq.Unadjusted = true
	}
	if search, _ := ctx.Value(publicSearchKey{}).(*transform.ResolvedModel); search != nil {
		if err := preparePublicSearch(gemReq, search.ActualModel); err != nil {
			o.openaiError(w, http.StatusBadRequest, err.Error(), transform.OpenAIErrTypeInvalidRequest, "tools")
			return
		}
	}
	if image {
		if err := transform.ConfigureOpenAIChatImage(gemReq, resolved.ActualModel, in.Size); err != nil {
			o.openaiError(w, http.StatusBadRequest, err.Error(), transform.OpenAIErrTypeInvalidRequest, "size")
			return
		}
	}
	gemReq.Continuation = gemReq.Continuation || strings.EqualFold(r.Header.Get("X-Vertex-Continuation"), "suffix")

	promptTok := vertex.EstimateRequestTokens(gemReq)
	o.logOpenAIRequest("ChatCompletions", in.Model, resolved.ActualModel)
	if in.Stream {
		o.streamGenerate(w, r, resolved, gemReq, &in, reqID, respID, created, start, promptTok)
		return
	}
	o.completeGenerate(w, r.WithContext(vertex.WithoutExpressQueueTimeout(r.Context())), resolved, gemReq, in.Model, reqID, respID, created, start, promptTok)
}

func decodeOpenAIInput(r *http.Request, in *transform.OpenAIChatRequest) error {
	decoder := json.NewDecoder(r.Body)
	if !diagnostics.Enabled(r.Context()) {
		return decoder.Decode(in)
	}
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		diagnostics.InboundReader(r.Context(), decoder.Buffered())
		return err
	}
	diagnostics.InboundBody(r.Context(), raw)
	return json.Unmarshal(raw, in)
}

// completeGenerate 走非流式链路：上游收完再聚合，最后一次性写出 OpenAI 响应。
func (o *OpenAIHandler) completeGenerate(w http.ResponseWriter, r *http.Request,
	resolved *transform.ResolvedModel, gemReq *transform.GeminiRequest,
	modelName, reqID, respID string, created int64, start time.Time, promptTok int) {

	statusCode := http.StatusInternalServerError
	errorReason := ""
	success := false
	finishReason := ""
	candTok := 0
	totalTok := promptTok
	streamMode := transform.StreamModeAggregate
	// 响应完整性根因分类（错误路径保持空串=未跟踪）。
	integrityOutcome := ""

	upstreamTiming := vertex.NewUpstreamTiming()
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), o.cfg)
	defer cancel()
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, "", keyNameFromContext(requestCtx), false)
	o.initActiveReqExtras(requestCtx, reqID, resolved, false)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) { a.UseID = resolveUseID(requestCtx) })
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		total := time.Since(start)
		o.recordUsageSimple(requestCtx, resolved, gemReq, success, statusCode, errorReason,
			promptTok, candTok, totalTok, total, 0, total, false, streamMode, finishReason, integrityOutcome)
		stats.StopReq(reqID)
	}()

	// 强制工具调用上下文必须在任何上游尝试之前固化（与 Gemini 端点同一约束）。
	o.prepareForcedTool(resolved, gemReq)
	// 回显将被剥离的不支持参数（OpenAI 端点恒为文本家族）。
	applyDroppedParamsHeader(w, resolved, gemReq)
	// 记录请求追踪字段。
	o.writeReqTrace(reqID, resolved, gemReq, ResponseSingle)

	resp, ve := o.executePipelineChat(requestCtx, resolved, gemReq)
	if ve == nil && !claimUpdateOutput(requestCtx) {
		ve = updateDrainError()
	}
	ve, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)
	pushUpstreamTTFB(reqID, requestCtx)
	if ve != nil {
		if isSafetyBlock(ve) {
			safetyFR := safetyFinishReason(ve)
			finishReason = safetyFR
			var integrityGuard transform.StreamIntegrityGuard
			integrityGuard.MarkSafety(safetyFR)
			integrityOutcome = integrityGuard.Finalize().Outcome
		}
		statusCode, _ = o.writeVertexError(w, r.Context(), ve)
		errorReason = terminalDetail
		return
	}

	finishReason = CaptureFinishReason(reqID, resp)
	// 响应完整性标注：只记录不改写。
	var integrityGuard transform.StreamIntegrityGuard
	integrityGuard.ObserveResponse(resp)
	integrityOutcome = integrityGuard.Finalize().Outcome
	promptTok, candTok, totalTok = settleResponseTokens(requestCtx, resp, promptTok)

	out := transform.OpenAICompleteResponse(resp, modelName, respID, created, promptTok, candTok)
	if resolved.Family == transform.FamilyImage && !transform.AddOpenAIChatImages(out, resp) {
		statusCode = http.StatusBadGateway
		errorReason = "图片模型未返回图片"
		o.openaiError(w, statusCode, errorReason, transform.OpenAIErrTypeServer, "")
		return
	}
	if writeErr := writeJSON(w, http.StatusOK, out); writeErr != nil {
		cancel()
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.OutputStarted = true
		a.TTFBMs = time.Since(start).Milliseconds()
		a.PromptTok = promptTok
		a.CandTok = candTok
		a.TotalTok = totalTok
	})
	modelOutputMarker(reqID)(chunkHasDeliverableParts(&transform.GeminiChunk{Candidates: resp.Candidates}))
	statusCode = http.StatusOK
	success = true
}

// streamGenerate 走真流式链路：逐帧转 OpenAI chunk，流尾补 [DONE]，可选心跳。
func (o *OpenAIHandler) streamGenerate(w http.ResponseWriter, r *http.Request,
	resolved *transform.ResolvedModel, gemReq *transform.GeminiRequest,
	in *transform.OpenAIChatRequest, reqID, respID string, created int64,
	start time.Time, promptTok int) {

	statusCode := http.StatusInternalServerError
	errorReason := ""
	success := false
	finishReason := ""
	candTok := 0
	totalTok := promptTok
	streamMode := transform.StreamModeTrue
	var firstWrite time.Time
	// 响应完整性状态：chunk 循环内累积，流结束后产出根因分类。
	var integrityGuard transform.StreamIntegrityGuard
	integrityOutcome := ""

	upstreamTiming := vertex.NewUpstreamTiming()
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), o.cfg)
	defer cancel()
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, "", keyNameFromContext(requestCtx), true)
	o.initActiveReqExtras(requestCtx, reqID, resolved, true)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) { a.UseID = resolveUseID(requestCtx) })
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		ttfb, output, total := streamTimings(start, firstWrite)
		o.recordUsageSimple(requestCtx, resolved, gemReq, success, statusCode, errorReason,
			promptTok, candTok, totalTok, ttfb, output, total, true, streamMode, finishReason, integrityOutcome)
		stats.StopReq(reqID)
	}()

	o.prepareForcedTool(resolved, gemReq)
	// 回显将被剥离的不支持参数（OpenAI 端点恒为文本家族）。
	applyDroppedParamsHeader(w, resolved, gemReq)

	// 聚合模式（-假流式后缀变体）：上游收完再单帧交付，仍需补 [DONE]。
	streamMode = ResolveStreamMode(resolved)
	// 记录请求追踪字段。
	o.writeReqTrace(reqID, resolved, gemReq, ResponseModeOf(true, streamMode))

	// 统一 SSE 写出器：空闲保活心跳与 chunk 并发写，内部加锁避免帧撕裂。
	sw := newSSEWriter(w, "text/event-stream")
	stopHeartbeat := func() {}
	if hb := o.cfg.StreamHeartbeatSeconds(); hb > 0 {
		stopHeartbeat = sw.idleHeartbeat(requestCtx, config.Duration(hb, time.Second), cancel)
	}
	defer stopHeartbeat()

	modelName := in.Model
	writeStreamError := func(err *vertex.VertexError, detail string) {
		stopHeartbeat()
		errorReason = detail
		if !sw.hasWritten() {
			statusCode, _ = o.writeVertexError(w, r.Context(), err)
			return
		}
		wireStatus, out := openAIErrorPayload(err)
		statusCode = wireStatus
		// 已写出 SSE 响应头或保活帧后，HTTP 状态码不可再更改，改由事件帧输出错误。
		if !sw.writeJSON(out) || !sw.writeBytes(openAIStreamDoneBytes) {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
		}
	}
	claimOutput := func() bool {
		if !claimUpdateOutput(requestCtx) {
			err := updateDrainError()
			writeStreamError(err, err.Message)
			return false
		}
		return true
	}
	markModelOutput := modelOutputMarker(reqID)
	markFirst := func() {
		if firstWrite.IsZero() {
			firstWrite = time.Now()
			stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
				a.OutputStarted = true
				a.TTFBMs = firstWrite.Sub(start).Milliseconds()
			})
			pushUpstreamTTFB(reqID, requestCtx)
		}
	}
	// 同一逻辑工具调用跨帧稳定 ID/index：OpenAI 客户端按 index 聚合 arguments、
	// 按 ID 识别同一调用，每帧新 ID 会被解析成 N 个独立调用。
	toolCallIDs := transform.NewOpenAIToolCallRegistry()

	if streamMode == transform.StreamModeAggregate {
		resp, ve := o.executePipelineChat(requestCtx, resolved, gemReq)
		ve, detail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)
		stopHeartbeat()
		if ve != nil {
			// 安全拦截：按 OpenAI 语义以 200 + content_filter 交付，而非报错。
			if isSafetyBlock(ve) {
				if !claimOutput() {
					return
				}
				safetyFR := safetyFinishReason(ve)
				out := transform.OpenAIStreamChunk(&transform.GeminiChunk{Candidates: []*transform.Candidate{{FinishReason: safetyFR}}}, modelName, respID, created, true, toolCallIDs.Resolve)
				if !sw.writeJSON(out) || !sw.writeBytes(openAIStreamDoneBytes) {
					cancel()
					statusCode, errorReason = downstreamFailureStatus(r.Context())
					return
				}
				finishReason = safetyFR
				integrityGuard.MarkSafety(safetyFR)
				integrityOutcome = integrityGuard.Finalize().Outcome
				markFirst()
				statusCode, success, errorReason = http.StatusOK, true, "safety block: "+ve.Message
				return
			}
			writeStreamError(ve, detail)
			return
		}
		finishReason = CaptureFinishReason(reqID, resp)
		integrityGuard.ObserveResponse(resp)
		integrityOutcome = integrityGuard.Finalize().Outcome
		promptTok, candTok, totalTok = settleResponseTokens(requestCtx, resp, promptTok)
		if !claimOutput() {
			return
		}
		out := transform.OpenAIStreamChunk(&transform.GeminiChunk{Candidates: resp.Candidates}, modelName, respID, created, true, toolCallIDs.Resolve)
		if !sw.writeJSON(out) {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		markModelOutput(openAIHasOutput(out))
		markFirst()
		if (in.StreamOptions != nil && in.StreamOptions.IncludeUsage &&
			!sw.writeJSON(transform.OpenAIUsageChunk(modelName, respID, created, promptTok, candTok))) || !sw.writeBytes(openAIStreamDoneBytes) {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		statusCode, success = http.StatusOK, true
		return
	}

	hasFinish := false
	streamErrWritten := false
	var lastUsage *transform.UsageMetadata
	first := true

	o.ExecuteTextStream(requestCtx, resolved, gemReq, func(chunk *transform.GeminiChunk, err *vertex.VertexError) bool {
		if err != nil {
			err, detail := geminiTerminalResult(r.Context(), requestCtx, reqID, err)
			stopHeartbeat()
			if isSafetyBlock(err) {
				if !claimOutput() {
					streamErrWritten = true
					return false
				}
				// 已向客户端输出内容：以 content_filter 收尾，保持 200 语义。
				safetyFR := safetyFinishReason(err)
				out := transform.OpenAIStreamChunk(&transform.GeminiChunk{
					Candidates: []*transform.Candidate{{Index: 0, FinishReason: safetyFR}},
				}, modelName, respID, created, first, toolCallIDs.Resolve)
				if !sw.writeJSON(out) || !sw.writeBytes(openAIStreamDoneBytes) {
					cancel()
					statusCode, errorReason = downstreamFailureStatus(r.Context())
					streamErrWritten = true
					return false
				}
				finishReason = safetyFR
				integrityGuard.MarkSafety(safetyFR)
				statusCode, success = http.StatusOK, true
				errorReason = "safety block: " + err.Message
				streamErrWritten = true
				markFirst()
				return false
			}
			writeStreamError(err, detail)
			streamErrWritten = true
			return false
		}
		if chunk == nil {
			return true
		}
		if chunk.UsageMetadata != nil {
			lastUsage = chunk.UsageMetadata
			updateExpressLiveUsage(requestCtx)
		}
		if !hasFinish {
			if fr := firstCandidateFinishReason(chunk); fr != "" && fr != transform.FinishReasonUnspecified {
				hasFinish = true
				finishReason = fr
			}
		}

		out := transform.OpenAIStreamChunk(chunk, modelName, respID, created, first, toolCallIDs.Resolve)
		if out == nil {
			return true // 无实质内容帧（纯元数据），跳过
		}
		hasDeliverable := openAIHasDeliverableDelta(out)
		if !hasDeliverable && !hasFinish {
			return true // 空壳角色帧（如缓冲正文或纯元数据帧），保持 first=true 待实质内容帧写出
		}
		if firstWrite.IsZero() && !claimOutput() {
			streamErrWritten = true
			return false
		}
		if !sw.writeJSON(out) {
			cancel()
			return false
		}
		markModelOutput(openAIHasOutput(out))
		first = false
		markFirst()
		if n := estimateResponseTokens(chunk); n > 0 && !isExpressUsage(requestCtx) {
			candTok += n
			totalTok = promptTok + candTok
		}
		// 完整性观察在写出之后状态等价：chunk 已是解包后的最终形态。
		integrityGuard.Observe(chunk)
		return true
	})
	stopHeartbeat()

	// 流已收尾：产出完整性根因分类（与 Gemini 端点同口径）。
	integrityOutcome = integrityGuard.Finalize().Outcome

	if streamErrWritten {
		return
	}
	if sw.hasFailed() {
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	if requestCtx.Err() != nil {
		err, detail := geminiTerminalResult(r.Context(), requestCtx, reqID, nil)
		writeStreamError(err, detail)
		return
	}
	if !hasFinish {
		// 流未收到上游终止原因（截断或异常断开）时以 length 收尾，不伪造 stop，便于客户端识别未完整结束。
		out := transform.OpenAIStreamChunk(&transform.GeminiChunk{
			Candidates: []*transform.Candidate{{Index: 0, FinishReason: transform.FinishReasonMaxTokens}},
		}, modelName, respID, created, first, toolCallIDs.Resolve)
		if firstWrite.IsZero() && !claimOutput() {
			return
		}
		if !sw.writeJSON(out) {
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		statusCode = http.StatusOK
		errorReason = vertex.ErrStreamIncomplete.Error()
		markFirst()
		// include_usage 在异常收尾同样补 usage 帧：截断场景恰恰最需要 token 计数
		// （计费对账 / 客户端估算上下文余量），缺失会让客户端只能按 0 处理。
		if in.StreamOptions != nil && in.StreamOptions.IncludeUsage {
			_ = sw.writeJSON(transform.OpenAIUsageChunk(modelName, respID, created, promptTok, candTok))
		}
		_ = sw.writeBytes(openAIStreamDoneBytes)
		return
	}

	promptTok, candTok, totalTok = settleStreamTokens(requestCtx, lastUsage, promptTok, candTok)
	// stream_options.include_usage：终帧前补一帧纯 usage（OpenAI 规范）。
	if in.StreamOptions != nil && in.StreamOptions.IncludeUsage {
		if !sw.writeJSON(transform.OpenAIUsageChunk(modelName, respID, created, promptTok, candTok)) {
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
	}
	if !sw.writeBytes(openAIStreamDoneBytes) {
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	statusCode, success = http.StatusOK, true
}

func openAIHasOutput(out *transform.OpenAIChatResponse) bool {
	for _, choice := range out.Choices {
		if d := choice.Delta; d != nil && (d.Content != "" || d.ReasoningContent != "" || len(d.ToolCalls) > 0) {
			return true
		}
	}
	return false
}

func openAIHasDeliverableDelta(out *transform.OpenAIChatResponse) bool {
	if openAIHasOutput(out) {
		return true
	}
	for _, choice := range out.Choices {
		if d := choice.Delta; d != nil && d.ExtraContent != nil {
			return true
		}
	}
	return false
}

// writeVertexError 把 VertexError 渲染为 OpenAI 规范错误响应，返回所用 HTTP 状态码。
// 客户端已断开（ctx 取消）时不写入，返回预期状态码供统计使用。
func (o *OpenAIHandler) writeVertexError(w http.ResponseWriter, clientCtx context.Context, ve *vertex.VertexError) (int, bool) {
	if ve == nil {
		ve = vertex.NewInternalError("internal server error", nil)
	}
	status, payload := openAIErrorPayload(ve)

	// 429 透传 Retry-After（与 writeGeminiError 同口径）。
	if ve.Code == http.StatusTooManyRequests && ve.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(ve.RetryAfter))
	}
	if clientCtx != nil && clientCtx.Err() != nil && !errors.Is(ve, errUpdateDrain) {
		return status, false
	}
	defer terminalWriteBudget(w, ve)()
	writeJSON(w, status, payload)
	return status, true
}

func openAIErrorPayload(ve *vertex.VertexError) (int, transform.OpenAIErrorResponse) {
	status := httpStatusFor(ve.Code)
	kind, msg := transform.OpenAIErrorOf(ve.Code, ve.Kind, ve.Message, vertex.FriendlyErrorMessage(ve), ve.Param)
	var errType, code string
	var errStatus int
	switch kind {
	case transform.OpenAIErrKindInvalid:
		errType, code, errStatus = transform.OpenAIErrTypeInvalidRequest, "invalid_request_error", http.StatusBadRequest
	case transform.OpenAIErrKindNotFound:
		errType, code, errStatus = transform.OpenAIErrTypeInvalidRequest, "model_not_found", http.StatusNotFound
	case transform.OpenAIErrKindPermission:
		errType, code, errStatus = transform.OpenAIErrTypeInvalidRequest, "permission_denied", http.StatusForbidden
	case transform.OpenAIErrKindRateLimit:
		errType, code, errStatus = transform.OpenAIErrTypeRateLimit, "rate_limit_exceeded", http.StatusTooManyRequests
	default:
		errType, code, errStatus = transform.OpenAIErrTypeServer, "server_error", status
		if errStatus == 0 || errStatus < 400 {
			errStatus = http.StatusInternalServerError
		}
	}
	return errStatus, transform.OpenAIErrorResponse{Error: transform.OpenAIErrorDetail{
		Message: msg,
		Type:    errType,
		Code:    code,
		Param:   ve.Param,
	}}
}

// openaiError 直接写出 OpenAI 规范错误（用于入参校验等不涉及上游的场景）。
func (o *OpenAIHandler) openaiError(w http.ResponseWriter, status int, msg, errType, param string) {
	if errType == "" {
		errType = transform.OpenAIErrTypeInvalidRequest
	}
	writeJSON(w, status, transform.OpenAIErrorResponse{Error: transform.OpenAIErrorDetail{
		Message: msg,
		Type:    errType,
		Param:   param,
	}})
}

// logOpenAIRequest 记录 OpenAI 接口入站请求日志。
func (o *OpenAIHandler) logOpenAIRequest(action, model, actual string) {
	log.Printf("[Server] [OpenAI] %s: 模型=%s, 实际模型=%s", action, model, actual)
}

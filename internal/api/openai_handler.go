package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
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

func (o *OpenAIHandler) ensureErrorRenderCtx(ctx context.Context, model string, isStream bool) context.Context {
	rc, ok := errorRenderContextFrom(ctx)
	if !ok {
		rc = errorRenderContext{
			MaskProjects: shouldMaskProjectsForContext(ctx),
			TakeoverMode: config.IsTakeoverModeContext(ctx),
		}
	}
	rc.Proto = errorProtoOpenAI
	rc.IsGenerate = true
	rc.IsStream = isStream
	if model != "" {
		rc.Model = model
	}
	if p := vertex.PublicRaceFrom(ctx); p != nil {
		rc.MaskProjects = false
		if !p.Adjust {
			rc.NoChatReply = true
		}
	}
	if rc.Cfg == nil {
		rc.Cfg = o.cfg
	}
	return withErrorRenderContext(ctx, rc)
}

func (o *OpenAIHandler) writeOpenAILocalError(w http.ResponseWriter, r *http.Request, status int, errCode, param, msg string) int {
	st, _ := o.writeOpenAILocalErrorWithReason(w, r, status, errCode, param, msg)
	return st
}

func (o *OpenAIHandler) writeOpenAILocalErrorWithReason(w http.ResponseWriter, r *http.Request, status int, errCode, param, msg string) (int, string) {
	_, sg := defaultTranslationAndSuggestion(status)
	if status == http.StatusRequestEntityTooLarge {
		errCode = "payload_too_large"
	} else if errCode == "" {
		errCode = defaultErrorCodeForHTTP(status)
	}
	st := writeStructuredLocalError(w, r, errorProtoOpenAI, status, errCode, param, msg, sg, 0, false)
	return st, formatStructuredLocalErrorMessage(status, msg, sg)
}

// handleChatCompletions 处理 /v1/chat/completions 请求。
func (o *OpenAIHandler) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowedError(w, errorProtoOpenAI, http.MethodPost)
		return
	}
	r = r.WithContext(o.ensureErrorRenderCtx(withAPIProtocol(r.Context(), "OpenAI"), "", false))

	start := reqStart(r.Context())
	reqID := vertex.RequestIDFromContext(r.Context())
	created := start.Unix()
	if created == 0 {
		created = time.Now().Unix()
	}
	respID := transform.NewOpenAIRequestID()

	var in transform.OpenAIChatRequest
	if err := decodeOpenAIInput(r, &in); err != nil {
		if isMaxBytesError(err) {
			ve := payloadTooLargeVertexError(err, o.cfg)
			o.writeVertexError(w, r.Context(), ve)
			o.recordLocalIntercept(r.Context(), "", nil, nil, http.StatusRequestEntityTooLarge, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false, "OpenAI")
			return
		}
		_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_json", "", "请求体不是有效的 JSON")
		o.recordLocalIntercept(r.Context(), "", nil, nil, http.StatusBadRequest, errLine, false, "OpenAI")
		return
	}
	r = r.WithContext(o.ensureErrorRenderCtx(r.Context(), in.Model, in.Stream))
	if strings.TrimSpace(in.Model) == "" {
		_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_request_error", "model", "缺少 model 字段")
		o.recordLocalIntercept(r.Context(), "", nil, nil, http.StatusBadRequest, errLine, in.Stream, "OpenAI")
		return
	}

	ctx := r.Context()
	effCfg := o.effectiveCfg(ctx)
	policy := config.RequestPolicyFrom(effCfg)
	public := vertex.PublicRaceFrom(ctx) != nil
	if public {
		var err error
		ctx, err = preparePublicModel(ctx, in.Model, effCfg)
		if err != nil {
			_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_request_error", "model", err.Error())
			o.recordLocalIntercept(ctx, in.Model, transform.ResolveModel(in.Model, effCfg), nil, http.StatusBadRequest, errLine, in.Stream, "OpenAI")
			return
		}
		r = r.WithContext(ctx)
	} else {
		var err error
		ctx, err = preparePersonalModel(ctx, in.Model, effCfg)
		if err != nil {
			_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_request_error", "model", err.Error())
			o.recordLocalIntercept(ctx, in.Model, transform.ResolveModel(in.Model, effCfg), nil, http.StatusBadRequest, errLine, in.Stream, "OpenAI")
			return
		}
		r = r.WithContext(ctx)
	}
	resolved := resolveRequestModel(ctx, in.Model, effCfg)
	image := public && resolved.Family == transform.FamilyImage
	if resolved.Family != transform.FamilyText && !image {
		msg := "模型 " + resolved.ActualModel + " 为非文本模型，不支持该对话接口"
		_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "model_not_found", "model", msg)
		o.recordLocalIntercept(ctx, in.Model, resolved, nil, http.StatusBadRequest, errLine, in.Stream, "OpenAI")
		return
	}
	if image && in.Stream {
		msg := "图片模型在对话接口中仅支持非流式请求（stream=false）"
		_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_request_error", "stream", msg)
		o.recordLocalIntercept(ctx, in.Model, resolved, nil, http.StatusBadRequest, errLine, true, "OpenAI")
		return
	}

	unadjusted := false
	if p := vertex.PublicRaceFrom(ctx); p != nil && !p.Adjust {
		unadjusted = true
	}
	inForConvert := &in
	convertCfg := effCfg
	if unadjusted {
		convertCfg = nil
	} else {
		urlThinking, _ := ctx.Value(publicThinkingKey{}).(string)
		if urlThinking != "" || policy.ForceOverrideThinking {
			inForConvert = stripOpenAIThinkingStrengthForOverride(&in)
		}
	}

	gemReq, _, err := transform.OpenAIChatToGemini(inForConvert, resolved.ActualModel, convertCfg)
	if err != nil {
		status := http.StatusBadRequest
		_, errLine := o.writeOpenAILocalErrorWithReason(w, r, status, "invalid_request_error", "", err.Error())
		o.recordLocalIntercept(r.Context(), in.Model, resolved, nil, status, errLine, in.Stream, "OpenAI")
		return
	}
	if unadjusted {
		gemReq.Unadjusted = true
	}
	if image {
		if err := transform.ConfigureOpenAIChatImage(gemReq, resolved.ActualModel, in.Size); err != nil {
			_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_request_error", "size", err.Error())
			o.recordLocalIntercept(ctx, in.Model, resolved, gemReq, http.StatusBadRequest, errLine, in.Stream, "OpenAI")
			return
		}
	}
	gemReq.Continuation = gemReq.Continuation || strings.EqualFold(r.Header.Get("X-Vertex-Continuation"), "suffix")
	if err := o.prepareRequestToolsAndPolicy(ctx, resolved, gemReq); err != nil {
		_, errLine := o.writeOpenAILocalErrorWithReason(w, r, http.StatusBadRequest, "invalid_tool_or_schema", "tools", err.Error())
		o.recordLocalIntercept(ctx, in.Model, resolved, gemReq, http.StatusBadRequest, errLine, in.Stream, "OpenAI")
		return
	}

	promptTok := vertex.EstimateRequestTokens(gemReq)
	effectiveStream := in.Stream
	if !effectiveStream && !gemReq.Unadjusted && resolved.Family == transform.FamilyText &&
		(policy.NonStreamMode == config.NonStreamModeFakeStream || policy.NonStreamMode == config.NonStreamModeStream) {
		effectiveStream = true
	}
	if !gemReq.Unadjusted {
		if guardRes := checkRequestInputGuard(policy, gemReq, promptTok); guardRes.Blocked {
			writeInputGuardResponse(w, errorProtoOpenAI, effectiveStream, in.Model, respID, created, promptTok, guardRes)
			o.recordLocalIntercept(ctx, in.Model, resolved, gemReq, guardRes.StatusCode, guardRes.ThreePart, effectiveStream, "OpenAI")
			return
		}
	}
	o.logOpenAIRequest("ChatCompletions", in.Model, resolved.ActualModel)
	if in.Stream {
		o.streamGenerate(w, r, resolved, gemReq, &in, reqID, respID, created, start, promptTok)
		return
	}
	if !gemReq.Unadjusted && resolved.Family == transform.FamilyText {
		switch policy.NonStreamMode {
		case config.NonStreamModeFakeStream:
			o.streamGenerate(w, r.WithContext(o.ensureErrorRenderCtx(withForcedStreamMode(r.Context(), transform.StreamModeAggregate), in.Model, true)), resolved, gemReq, &in, reqID, respID, created, start, promptTok)
			return
		case config.NonStreamModeStream:
			o.streamGenerate(w, r.WithContext(o.ensureErrorRenderCtx(withForcedStreamMode(r.Context(), transform.StreamModeTrue), in.Model, true)), resolved, gemReq, &in, reqID, respID, created, start, promptTok)
			return
		}
	}
	o.completeGenerate(w, r.WithContext(vertex.WithoutExpressQueueTimeout(r.Context())), resolved, gemReq, in.Model, reqID, respID, created, start, promptTok)
}

func stripOpenAIThinkingStrengthForOverride(in *transform.OpenAIChatRequest) *transform.OpenAIChatRequest {
	if in == nil {
		return nil
	}
	cp := *in
	cp.ReasoningEffort = ""
	if in.Reasoning != nil {
		rc := *in.Reasoning
		if rc.Exclude == nil && rc.Enabled == nil && (strings.TrimSpace(rc.Effort) != "" || rc.MaxTokens != nil) {
			tr := true
			rc.Enabled = &tr
		}
		rc.Effort = ""
		rc.MaxTokens = nil
		cp.Reasoning = &rc
	}
	if in.Thinking != nil {
		tc := *in.Thinking
		tc.BudgetTokens = nil
		cp.Thinking = &tc
	}
	if in.Google != nil {
		gc := *in.Google
		if gc.ThinkingConfig != nil {
			tcc := *gc.ThinkingConfig
			tcc.ThinkingLevel = ""
			tcc.ThinkingBudget = nil
			gc.ThinkingConfig = &tcc
		}
		cp.Google = &gc
	}
	if in.ExtraBody != nil {
		eb := *in.ExtraBody
		if eb.Reasoning != nil {
			rc := *eb.Reasoning
			if rc.Exclude == nil && rc.Enabled == nil && (strings.TrimSpace(rc.Effort) != "" || rc.MaxTokens != nil) {
				tr := true
				rc.Enabled = &tr
			}
			rc.Effort = ""
			rc.MaxTokens = nil
			eb.Reasoning = &rc
		}
		if eb.Thinking != nil {
			tc := *eb.Thinking
			tc.BudgetTokens = nil
			eb.Thinking = &tc
		}
		if eb.Google != nil {
			gc := *eb.Google
			if gc.ThinkingConfig != nil {
				tcc := *gc.ThinkingConfig
				tcc.ThinkingLevel = ""
				tcc.ThinkingBudget = nil
				gc.ThinkingConfig = &tcc
			}
			eb.Google = &gc
		}
		cp.ExtraBody = &eb
	}
	return &cp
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
	localIntercept := false
	finishReason := ""
	candTok := 0
	totalTok := promptTok
	streamMode := transform.StreamModeAggregate
	// 响应完整性根因分类（错误路径保持空串=未跟踪）。
	integrityOutcome := ""

	effCfg := o.effectiveCfg(r.Context())
	policy := config.RequestPolicyFrom(effCfg)
	upstreamTiming := vertex.NewUpstreamTiming()
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), effCfg)
	defer cancel()
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, "", keyNameFromContext(requestCtx), false)
	o.initActiveReqExtras(requestCtx, reqID, resolved, false)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) { a.UseID = resolveUseID(requestCtx) })
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		total := time.Since(start)
		o.recordUsageSimpleWithIntercept(requestCtx, resolved, gemReq, success, statusCode, errorReason,
			promptTok, candTok, totalTok, total, 0, total, false, streamMode, finishReason, integrityOutcome, localIntercept)
		stats.StopReq(reqID)
	}()

	// 回显将被剥离的不支持参数（OpenAI 端点恒为文本家族）。
	applyDroppedParamsHeader(w, resolved, gemReq)
	// 记录请求追踪字段。
	o.writeReqTrace(reqID, resolved, gemReq, ResponseSingle)

	genCtx, cancelGen, maxDurSec := withGracefulMaxDuration(requestCtx, start, policy, gemReq.Unadjusted)
	defer cancelGen()

	var keepalive *jsonKeepaliveWriter
	if !gemReq.Unadjusted && resolved.Family == transform.FamilyText && policy.NonStreamMode == config.NonStreamModeUpstreamStream {
		keepalive = newJSONKeepaliveWriter(w)
		initialDelay, interval := resolveJSONKeepaliveTiming(effCfg)
		keepalive.start(requestCtx, initialDelay, interval, cancel)
		defer keepalive.stop()
	}

	finishGracefulTimeout := func(partialResp *transform.GeminiResponse, timeoutVE *vertex.VertexError) {
		if keepalive != nil {
			keepalive.stop()
			if keepalive.hasFailed() {
				cancel()
				statusCode, errorReason = downstreamFailureStatus(r.Context())
				return
			}
		}
		hasPartial := collectPartialResponseTokens(partialResp, nil)
		if !shouldUseGracefulTimeoutReply(policy, hasPartial) {
			code, reason, writeErr := writeMaxDurationStandardUnaryError(r.Context(), w, keepalive, errorProtoOpenAI, maxDurSec, timeoutVE)
			if writeErr != nil {
				cancel()
				statusCode, errorReason = downstreamFailureStatus(r.Context())
				return
			}
			statusCode = code
			success = false
			errorReason = reason
			return
		}
		if !claimUpdateOutput(requestCtx) {
			drainErr := updateDrainError()
			statusCode, _ = o.writeVertexError(w, r.Context(), drainErr)
			errorReason = errUpdateDrain.Error()
			return
		}
		promptTok = resolveGracefulPromptTokens(requestCtx, promptTok)
		tokEst := vertex.NewStreamTokenEstimator()
		hasPartial = collectPartialResponseTokens(partialResp, tokEst)
		notice := buildGracefulTimeoutNotice(policy, hasPartial)
		tokEst.ObserveText(notice)
		out := buildOpenAIUnaryGracefulTimeoutResponse(partialResp, hasPartial, modelName, respID, created, notice, promptTok, tokEst)
		var writeErr error
		if keepalive != nil {
			writeErr = keepalive.writeFinalJSON(http.StatusOK, out)
		} else {
			writeErr = writeJSON(w, http.StatusOK, out)
		}
		if writeErr != nil {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		estContentTok := tokEst.ContentTokens()
		estThoughtTok := tokEst.ThoughtTokens()
		candTok = estContentTok
		totalTok = promptTok + estContentTok + estThoughtTok
		stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
			a.Status = "超时收尾"
			a.OutputStarted = true
			a.TTFBMs = time.Since(start).Milliseconds()
			a.PromptTok = promptTok
			a.CandTok = candTok
			a.TotalTok = totalTok
			a.ThoughtTokens = estThoughtTok
		})
		modelOutputMarker(reqID)(true)
		statusCode = http.StatusOK
		success = true
		finishReason = "TIMEOUT_STOP"
		errorReason = formatGracefulTimeoutReason(maxDurSec)
		requestCtx = withGracefulTimeoutAudit(requestCtx, maxDurSec, estThoughtTok)
	}

	if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
		finishGracefulTimeout(nil, nil)
		return
	}

	resp, ve := o.executePipelineChat(genCtx, resolved, gemReq)
	if keepalive != nil {
		keepalive.stop()
	}
	if shouldGracefulTimeoutAfterCollect(r.Context(), genCtx, reqID, resp, ve) {
		finishGracefulTimeout(resp, ve)
		return
	}
	if (ve == nil || isSafetyBlock(ve)) && !claimUpdateOutput(requestCtx) {
		ve = updateDrainError()
	}
	ve, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)
	pushUpstreamTTFB(reqID, requestCtx)
	if keepalive != nil && keepalive.hasFailed() {
		cancel()
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	if ve != nil {
		if errors.Is(ve, errLocalStrategyValidation) {
			localIntercept = true
		}
		if isSafetyBlock(ve) {
			// 非流式安全拦截与流式及 Gemini 口径统一：返回 HTTP 200 + finish_reason: "content_filter"。
			fr := "content_filter"
			out := &transform.OpenAIChatResponse{
				ID:      respID,
				Object:  transform.OpenAIObjectComplete,
				Created: created,
				Model:   modelName,
				Choices: []transform.OpenAIChoice{{
					Index:        0,
					Message:      &transform.OpenAIMessage{Role: "assistant", Content: ""},
					FinishReason: &fr,
				}},
				Usage: &transform.OpenAIUsage{
					PromptTokens:     promptTok,
					CompletionTokens: 0,
					TotalTokens:      promptTok,
				},
			}
			var writeErr error
			if keepalive != nil {
				writeErr = keepalive.writeFinalJSON(http.StatusOK, out)
			} else {
				writeErr = writeJSON(w, http.StatusOK, out)
			}
			if writeErr != nil {
				cancel()
				statusCode, errorReason = downstreamFailureStatus(r.Context())
				return
			}
			safetyFR := safetyFinishReason(ve)
			finishReason = safetyFR
			var integrityGuard transform.StreamIntegrityGuard
			integrityGuard.MarkSafety(safetyFR)
			integrityOutcome = integrityGuard.Finalize().Outcome
			stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
				a.OutputStarted = true
				a.TTFBMs = time.Since(start).Milliseconds()
			})
			statusCode = http.StatusOK
			success = true
			errorReason = "safety block: " + ve.Message
			return
		}
		if keepalive != nil && keepalive.hasStarted() {
			wireStatus, payload := openAIErrorPayloadForContext(r.Context(), ve)
			if writeErr := keepalive.writeFinalJSON(wireStatus, payload); writeErr != nil {
				cancel()
				statusCode, errorReason = downstreamFailureStatus(r.Context())
				return
			}
			statusCode = wireStatus
			errorReason = errorReasonForUsageLog(r.Context(), ve, terminalDetail)
			return
		}
		statusCode, _ = o.writeVertexError(w, r.Context(), ve)
		errorReason = errorReasonForUsageLog(r.Context(), ve, terminalDetail)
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
		_, errorReason = o.writeOpenAILocalErrorWithReason(w, r, statusCode, "upstream_empty_response", "", "图片模型未返回图片")
		return
	}
	var writeErr error
	if keepalive != nil {
		writeErr = keepalive.writeFinalJSON(http.StatusOK, out)
	} else {
		writeErr = writeJSON(w, http.StatusOK, out)
	}
	if writeErr != nil {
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
	localIntercept := false
	finishReason := ""
	candTok := 0
	totalTok := promptTok
	streamMode := transform.StreamModeTrue
	var firstWrite time.Time
	// 响应完整性状态：chunk 循环内累积，流结束后产出根因分类。
	var integrityGuard transform.StreamIntegrityGuard
	integrityOutcome := ""

	effCfg := o.effectiveCfg(r.Context())
	policy := config.RequestPolicyFrom(effCfg)
	upstreamTiming := vertex.NewUpstreamTiming()
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), effCfg)
	defer cancel()
	genCtx, cancelGen, maxDurSec := withGracefulMaxDuration(requestCtx, start, policy, gemReq.Unadjusted)
	defer cancelGen()
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, "", keyNameFromContext(requestCtx), true)
	o.initActiveReqExtras(requestCtx, reqID, resolved, true)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) { a.UseID = resolveUseID(requestCtx) })
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		ttfb, output, total := streamTimings(start, firstWrite)
		o.recordUsageSimpleWithIntercept(requestCtx, resolved, gemReq, success, statusCode, errorReason,
			promptTok, candTok, totalTok, ttfb, output, total, true, streamMode, finishReason, integrityOutcome, localIntercept)
		stats.StopReq(reqID)
	}()

	// 回显将被剥离的不支持参数（OpenAI 端点恒为文本家族）。
	applyDroppedParamsHeader(w, resolved, gemReq)

	// 聚合模式（-假流式后缀变体或非流式强转假流式）：上游收完再单帧交付，仍需补 [DONE]。
	streamMode = ResolveStreamModeForContext(r.Context(), resolved)
	// 记录请求追踪字段。
	o.writeReqTrace(reqID, resolved, gemReq, ResponseModeOf(true, streamMode))

	// 统一 SSE 写出器：空闲保活心跳与 chunk 并发写，内部加锁避免帧撕裂。
	sw := newSSEWriter(w, "text/event-stream")
	stopHeartbeat := func() {}
	if hb := effCfg.StreamHeartbeatSeconds(); hb > 0 {
		stopHeartbeat = sw.idleHeartbeat(requestCtx, config.Duration(hb, time.Second), cancel)
	}
	defer stopHeartbeat()

	modelName := in.Model
	includeUsage := in.StreamOptions != nil && in.StreamOptions.IncludeUsage
	writeStreamError := func(err *vertex.VertexError, detail string) {
		stopHeartbeat()
		errorReason = errorReasonForUsageLog(r.Context(), err, detail)
		if !sw.hasWritten() {
			statusCode, _ = o.writeVertexError(w, r.Context(), err)
			return
		}
		wireStatus, out := openAIErrorPayloadForContext(r.Context(), err)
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
			writeStreamError(err, errUpdateDrain.Error())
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

	finishStreamGracefulTimeout := func(tokEst *vertex.StreamTokenEstimator, isFirstFrame bool, partialResp *transform.GeminiResponse, timeoutVE *vertex.VertexError) {
		stopHeartbeat()
		hasPartial := collectPartialResponseTokens(partialResp, nil)
		hasOutput := !firstWrite.IsZero() || hasPartial
		if !shouldUseGracefulTimeoutReply(policy, hasOutput) {
			code, reason, ok := writeMaxDurationStandardStreamError(r.Context(), w, sw, errorProtoOpenAI, maxDurSec, timeoutVE)
			if !ok {
				cancel()
				statusCode, errorReason = downstreamFailureStatus(r.Context())
				return
			}
			statusCode = code
			success = false
			errorReason = reason
			return
		}
		if firstWrite.IsZero() && !claimOutput() {
			return
		}
		promptTok = resolveGracefulPromptTokens(requestCtx, promptTok)
		if tokEst == nil {
			tokEst = vertex.NewStreamTokenEstimator()
		}
		hasPriorOutput := !firstWrite.IsZero()
		if partialResp != nil && collectPartialResponseTokens(partialResp, tokEst) {
			for _, cand := range partialResp.Candidates {
				if cand != nil {
					cand.FinishReason = ""
				}
			}
			if partialOut := transform.OpenAIStreamChunk(&transform.GeminiChunk{Candidates: partialResp.Candidates}, modelName, respID, created, isFirstFrame, toolCallIDs.Resolve); partialOut != nil && openAIHasDeliverableDelta(partialOut) {
				if !sw.writeJSON(partialOut) {
					cancel()
					statusCode, errorReason = downstreamFailureStatus(r.Context())
					return
				}
				markModelOutput(openAIHasOutput(partialOut))
				markFirst()
				isFirstFrame = false
				hasPriorOutput = true
			}
		}
		notice := buildGracefulTimeoutNotice(policy, hasPriorOutput)
		tokEst.ObserveText(notice)
		if !writeOpenAIStreamGracefulTimeout(sw, modelName, respID, created, isFirstFrame, notice, includeUsage, promptTok, tokEst) {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		markModelOutput(true)
		markFirst()
		estContentTok := tokEst.ContentTokens()
		estThoughtTok := tokEst.ThoughtTokens()
		candTok = estContentTok
		totalTok = promptTok + estContentTok + estThoughtTok
		stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
			a.Status = "超时收尾"
			a.PromptTok = promptTok
			a.CandTok = candTok
			a.TotalTok = totalTok
			a.ThoughtTokens = estThoughtTok
		})
		statusCode = http.StatusOK
		success = true
		finishReason = "TIMEOUT_STOP"
		errorReason = formatGracefulTimeoutReason(maxDurSec)
		requestCtx = withGracefulTimeoutAudit(requestCtx, maxDurSec, estThoughtTok)
	}

	if streamMode == transform.StreamModeAggregate {
		if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
			finishStreamGracefulTimeout(nil, true, nil, nil)
			return
		}
		resp, ve := o.executePipelineChat(genCtx, resolved, gemReq)
		if shouldGracefulTimeoutAfterCollect(r.Context(), genCtx, reqID, resp, ve) {
			finishStreamGracefulTimeout(nil, true, resp, ve)
			return
		}
		ve, detail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)
		stopHeartbeat()
		if ve != nil {
			if errors.Is(ve, errLocalStrategyValidation) {
				localIntercept = true
			}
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
		if (includeUsage &&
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
	tokEst := vertex.NewStreamTokenEstimator()

	if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
		finishStreamGracefulTimeout(tokEst, first, nil, nil)
		return
	}

	o.ExecuteTextStream(genCtx, resolved, gemReq, func(chunk *transform.GeminiChunk, err *vertex.VertexError) bool {
		if err != nil {
			if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
				finishStreamGracefulTimeout(tokEst, first, nil, err)
				first = false
				streamErrWritten = true
				return false
			}
			if errors.Is(err, errLocalStrategyValidation) {
				localIntercept = true
			}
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

		out := toolCallIDs.StreamChunk(chunk, modelName, respID, created, first)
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
		tokEst.ObserveChunk(chunk)
		if !isExpressUsage(requestCtx) {
			candTok = tokEst.CandidatesTokens()
			totalTok = promptTok + candTok
		}
		// 完整性观察在写出之后状态等价：chunk 已是解包后的最终形态。
		integrityGuard.Observe(chunk)
		return true
	})
	stopHeartbeat()

	if streamErrWritten {
		if finishReason != "TIMEOUT_STOP" {
			integrityOutcome = integrityGuard.Finalize().Outcome
		}
		return
	}
	if sw.hasFailed() {
		integrityOutcome = integrityGuard.Finalize().Outcome
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
		finishStreamGracefulTimeout(tokEst, first, nil, nil)
		return
	}

	// 流已收尾：产出完整性根因分类（与 Gemini 端点同口径）。
	integrityOutcome = integrityGuard.Finalize().Outcome

	if requestCtx.Err() != nil {
		err, detail := geminiTerminalResult(r.Context(), requestCtx, reqID, nil)
		writeStreamError(err, detail)
		return
	}
	if !hasFinish {
		// 流未收到上游终止原因（截断或异常断开）时以 length 收尾，不伪造 stop，便于客户端识别未完整结束。
		out := toolCallIDs.StreamChunk(&transform.GeminiChunk{
			Candidates: []*transform.Candidate{{Index: 0, FinishReason: transform.FinishReasonMaxTokens}},
		}, modelName, respID, created, first)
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
		if includeUsage {
			_ = sw.writeJSON(transform.OpenAIUsageChunk(modelName, respID, created, promptTok, candTok))
		}
		_ = sw.writeBytes(openAIStreamDoneBytes)
		return
	}

	promptTok, candTok, totalTok = settleStreamTokens(requestCtx, lastUsage, promptTok, candTok)
	// stream_options.include_usage：终帧前补一帧纯 usage（OpenAI 规范）。
	if includeUsage {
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

// writeVertexError 通过统一错误中心渲染 OpenAI 规范错误（或生效的聊天回复模式），
// 始终返回真实逻辑失败 HTTP 状态码供统计保真。
// 客户端已断开（ctx 取消）且非更新排干时不写入，返回预期状态码供统计使用。
func (o *OpenAIHandler) writeVertexError(w http.ResponseWriter, clientCtx context.Context, ve *vertex.VertexError) (int, bool) {
	return o.writeVertexErrorWithRequest(w, clientCtx, nil, ve)
}

// writeVertexErrorWithRequest 在请求体尚未解码（如排干拒绝阶段）时，允许按需轻探测 OpenAI stream/model，
// 确保 chat_reply 模式下流式请求也能返回 SSE 聊天回复 + [DONE]。
func (o *OpenAIHandler) writeVertexErrorWithRequest(w http.ResponseWriter, clientCtx context.Context, r *http.Request, ve *vertex.VertexError) (int, bool) {
	ve = normalizeDownstreamError(clientCtx, ve)
	if ve == nil {
		ve = vertex.NewInternalError("服务内部异常", nil)
	}
	spec := buildProxyErrorFromVertex(clientCtx, ve)
	status := spec.status()
	markLogicalErrorStatus(w, status)

	if clientCtx != nil && clientCtx.Err() != nil && !errors.Is(ve, errUpdateDrain) {
		return status, false
	}
	defer terminalWriteBudget(w, ve)()

	rc, _ := errorRenderContextFrom(clientCtx)
	if rc.Cfg == nil {
		rc.Cfg = o.cfg
	}
	mode := effectiveErrorResponseMode(clientCtx, rc.Cfg)
	if shouldRenderAsChatReply(mode, rc.IsGenerate, rc.NoChatReply, spec) {
		isStream := rc.IsStream
		model := rc.Model
		if r != nil && model == "" && !isStream {
			if probedStream, probedModel, ok := probeOpenAIStreamAndModel(r); ok {
				isStream = probedStream
				if probedModel != "" {
					model = probedModel
				}
			}
		}
		writeChatReplyError(w, errorProtoOpenAI, isStream, model, spec)
		return status, true
	}

	applyCommonErrorHeaders(w, spec, false)
	_ = writeJSON(w, status, spec.openAIPayload())
	if errors.Is(ve, errUpdateDrain) {
		_ = http.NewResponseController(w).Flush()
	}
	return status, true
}

func openAIErrorPayload(ve *vertex.VertexError) (int, transform.OpenAIErrorResponse) {
	return openAIErrorPayloadForContext(context.Background(), ve)
}

func openAIErrorPayloadForContext(ctx context.Context, ve *vertex.VertexError) (int, transform.OpenAIErrorResponse) {
	ve = normalizeDownstreamError(ctx, ve)
	spec := buildProxyErrorFromVertex(ctx, ve)
	return spec.status(), spec.openAIPayload()
}

// openaiError 直接写出统一三段式 OpenAI 规范错误（用于无上下文的入参校验等场景）。
func (o *OpenAIHandler) openaiError(w http.ResponseWriter, status int, msg, errType, param string) {
	_, sg := defaultTranslationAndSuggestion(status)
	if errType == "" {
		errType = defaultOpenAITypeForHTTP(status)
	}
	spec := proxyError{
		HTTPStatus:   status,
		ErrorCode:    defaultErrorCodeForHTTP(status),
		OpenAIType:   errType,
		GeminiStatus: geminiStatusForHTTP(status),
		Param:        param,
		Translation:  msg,
		Suggestion:   sg,
	}
	applyCommonErrorHeaders(w, spec, false)
	_ = writeJSON(w, spec.status(), spec.openAIPayload())
}

// logOpenAIRequest 记录 OpenAI 接口入站请求日志。
func (o *OpenAIHandler) logOpenAIRequest(action, model, actual string) {
	log.Printf("[Server] [OpenAI] %s: 模型=%s, 实际模型=%s", action, model, actual)
}

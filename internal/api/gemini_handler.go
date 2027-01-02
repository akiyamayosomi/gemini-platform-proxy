package api

import (
	"bytes"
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

// usagePushInterval 是流式输出 token 更新到在途快照的最小间隔。
const usagePushInterval = 250 * time.Millisecond

// GeminiHandler 处理 Gemini 原生 REST 请求，解析请求体并按模型家族分发执行。
type GeminiHandler struct {
	handler
}

func (g *GeminiHandler) readGeminiBody(w http.ResponseWriter, r *http.Request) (*transform.GeminiRequest, string, bool) {
	req, uid, _, _, ok := g.readGeminiBodyWithStatus(w, r)
	return req, uid, ok
}

func (g *GeminiHandler) readGeminiBodyWithStatus(w http.ResponseWriter, r *http.Request) (*transform.GeminiRequest, string, int, string, bool) {
	// 读取首个顶层 JSON 值，区分请求体过大（413）、非 UTF-8 编码错误与 JSON 语法错误。
	var raw json.RawMessage
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&raw); err != nil {
		diagnostics.InboundReader(r.Context(), decoder.Buffered())
		if isMaxBytesError(err) {
			ve := payloadTooLargeVertexError(err, g.cfg)
			writeGeminiError(w, r.Context(), ve)
			return nil, "", http.StatusRequestEntityTooLarge, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
		}
		if _, ok := err.(*json.SyntaxError); ok && strings.Contains(err.Error(), "invalid UTF-8") {
			ve := vertex.NewInvalidParamError("请求体必须使用 UTF-8 编码", "", nil)
			writeGeminiError(w, r.Context(), ve)
			return nil, "", http.StatusBadRequest, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
		}
		ve := vertex.NewInvalidParamError("请求体不是有效的 JSON", "", nil)
		writeGeminiError(w, r.Context(), ve)
		return nil, "", http.StatusBadRequest, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
	}
	diagnostics.InboundBody(r.Context(), raw)
	trimmed := bytes.TrimSpace(raw)
	var req transform.GeminiRequest
	var uid string
	var continuation bool
	var requestType string
	payload := trimmed

	switch {
	case bytes.Equal(trimmed, []byte("null")):
		// 顶层 null 视为空请求。
	case len(trimmed) == 0 || trimmed[0] != '{':
		ve := vertex.NewInvalidParamError("请求体不是有效的 JSON", "", nil)
		writeGeminiError(w, r.Context(), ve)
		return nil, "", http.StatusBadRequest, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
	default:
		// 单次反序列化顶层请求与辅助字段。
		type plainGeminiRequest transform.GeminiRequest
		var env struct {
			plainGeminiRequest
			GenerateContentRequest json.RawMessage `json:"generateContentRequest"`
			UserID                 json.RawMessage `json:"userId"`
			ClientInfo             json.RawMessage `json:"clientInfo"`
			Continuation           json.RawMessage `json:"continuation"`
			Type                   json.RawMessage `json:"type"`
		}
		if err := json.Unmarshal(trimmed, &env); err != nil {
			ve := vertex.NewInvalidParamError("请求参数格式错误: "+err.Error(), "", nil)
			writeGeminiError(w, r.Context(), ve)
			return nil, "", http.StatusBadRequest, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
		}
		uid = bodyUserID(env.UserID, env.ClientInfo)
		if len(env.Continuation) > 0 {
			_ = json.Unmarshal(env.Continuation, &continuation)
		}
		if len(env.Type) > 0 {
			_ = json.Unmarshal(env.Type, &requestType)
		}
		// generateContentRequest 解包（仅当值为对象，null/标量不 unwrap）。
		if unwrapped := bytes.TrimSpace(env.GenerateContentRequest); len(unwrapped) > 0 && unwrapped[0] == '{' {
			payload = unwrapped
			if err := json.Unmarshal(payload, &req); err != nil {
				ve := vertex.NewInvalidParamError("请求参数格式错误: "+err.Error(), "", nil)
				writeGeminiError(w, r.Context(), ve)
				return nil, "", http.StatusBadRequest, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
			}
		} else if bytes.IndexByte(trimmed, '_') >= 0 {
			if err := json.Unmarshal(trimmed, &req); err != nil {
				ve := vertex.NewInvalidParamError("请求参数格式错误: "+err.Error(), "", nil)
				writeGeminiError(w, r.Context(), ve)
				return nil, "", http.StatusBadRequest, buildProxyErrorFromVertex(r.Context(), ve).formattedMessage(), false
			}
		} else {
			req = transform.GeminiRequest(env.plainGeminiRequest)
		}
	}
	if p := vertex.PublicRaceFrom(r.Context()); p != nil && !p.Adjust {
		req.Unadjusted = true
		req.RawRequest = append(json.RawMessage(nil), payload...)
	}
	req.Continuation = continuation || requestType == "continue" || strings.EqualFold(r.Header.Get("X-Vertex-Continuation"), "suffix")
	return &req, uid, 0, "", true
}

// bodyUserID 从请求体顶层的 userId 或 clientInfo.userId 提取用户标识。
func bodyUserID(rawUserID, rawClientInfo json.RawMessage) string {
	if len(rawUserID) > 0 {
		var s string
		if err := json.Unmarshal(rawUserID, &s); err == nil && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if trimmed := bytes.TrimSpace(rawClientInfo); len(trimmed) > 0 && trimmed[0] == '{' {
		var ci struct {
			UserID string `json:"userId"`
		}
		if err := json.Unmarshal(trimmed, &ci); err == nil && strings.TrimSpace(ci.UserID) != "" {
			return strings.TrimSpace(ci.UserID)
		}
	}
	return ""
}

func geminiErrorBodyForKeepalive(clientCtx context.Context, e *vertex.VertexError) (int, any) {
	e = normalizeDownstreamError(clientCtx, e)
	if e == nil {
		e = vertex.NewInternalError("服务内部异常", nil)
	}
	spec := buildProxyErrorFromVertex(clientCtx, e)
	return spec.status(), spec.geminiPayload()
}

func (g *GeminiHandler) ensureErrorRenderCtx(ctx context.Context, rawModel string, isStream bool) context.Context {
	rc, ok := errorRenderContextFrom(ctx)
	if !ok {
		rc = errorRenderContext{
			MaskProjects: shouldMaskProjectsForContext(ctx),
			TakeoverMode: config.IsTakeoverModeContext(ctx),
		}
	}
	rc.Proto = errorProtoGemini
	rc.IsGenerate = true
	rc.IsStream = isStream
	if rawModel != "" {
		rc.Model = rawModel
	}
	if p := vertex.PublicRaceFrom(ctx); p != nil {
		rc.MaskProjects = false
		if !p.Adjust {
			rc.NoChatReply = true
		}
	}
	if rc.Cfg == nil {
		rc.Cfg = g.cfg
	}
	return withErrorRenderContext(ctx, rc)
}

func (g *GeminiHandler) handleGeminiGenerate(w http.ResponseWriter, r *http.Request, rawModel string) {
	effCfg := g.effectiveCfg(r.Context())
	policy := config.RequestPolicyFrom(effCfg)
	unadjusted := false
	if p := vertex.PublicRaceFrom(r.Context()); p != nil && !p.Adjust {
		unadjusted = true
	}
	resolved := resolveRequestModel(r.Context(), rawModel, effCfg)
	// 非流式返回方式（仅文本模型生效，绝不对 /express/no 生效）：强转假流式/真流式直接走流式管线。
	if !unadjusted && resolved.Family == transform.FamilyText {
		switch policy.NonStreamMode {
		case config.NonStreamModeFakeStream:
			g.handleGeminiStreamGenerate(w, r.WithContext(withForcedStreamMode(r.Context(), transform.StreamModeAggregate)), rawModel)
			return
		case config.NonStreamModeStream:
			g.handleGeminiStreamGenerate(w, r.WithContext(withForcedStreamMode(r.Context(), transform.StreamModeTrue)), rawModel)
			return
		}
	}

	r = r.WithContext(g.ensureErrorRenderCtx(withAPIProtocol(vertex.WithoutExpressQueueTimeout(r.Context()), "Gemini"), rawModel, false))
	start := reqStart(r.Context())
	success := false
	localIntercept := false
	statusCode := http.StatusInternalServerError
	errorReason := ""
	var promptTok, candTok, totalTok int
	// 外层保存请求体与流模式，供 defer 记录统计时读取。
	var req *transform.GeminiRequest
	var streamMode transform.StreamMode = transform.StreamModeAggregate
	var bodyUID string
	var ok bool
	// 上游终止原因（MAX_TOKENS / MALFORMED_FUNCTION_CALL 等），仅用于统计与展示标注，
	// 不改动交付给客户端的内容。countTokens 不涉及生成，保持空串。
	var finishReason string
	// 响应完整性根因分类（错误路径保持空串=未跟踪）。
	integrityOutcome := ""
	// 上游首字节采集器：上游侧恒为流式（executeStreamingAttempt 是唯一通路），
	// 故非流式端点同样能测出"上游首字"，与客户端侧首字（写出首个 SSE 帧）区分开。
	upstreamTiming := vertex.NewUpstreamTiming()

	// 可取消的请求上下文：管理页"强制停止"据此中断本次请求（含上游流）。
	// 取消的是派生 ctx 而非 r.Context()，所以被停止后仍能用 r.Context() 写回响应。
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), effCfg)
	defer cancel()
	reqID := vertex.RequestIDFromContext(requestCtx)
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, resolveUseID(requestCtx), keyNameFromContext(requestCtx), false)
	g.initActiveReqExtras(requestCtx, reqID, resolved, false)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	// 收到上游首字节时立即更新在途首字耗时，避免非流式请求在整包接收完成前一直显示 "-"。
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		total := time.Since(start)
		g.recordUsageSimpleWithIntercept(requestCtx, resolved, req, success, statusCode, errorReason,
			promptTok, candTok, totalTok, total, 0, total, false, streamMode, finishReason, integrityOutcome, localIntercept)
		stats.StopReq(reqID)
	}()

	var failStatus int
	var failReason string
	req, bodyUID, failStatus, failReason, ok = g.readGeminiBodyWithStatus(w, r)
	if !ok {
		localIntercept = true
		statusCode = failStatus
		if statusCode == 0 {
			statusCode = http.StatusBadRequest
		}
		errorReason = failReason
		return
	}
	requestCtx = withBodyUseID(requestCtx, bodyUID)
	// 工具与容错策略（含抗截断遇其它工具、搜索冲突校验、合成工具注入与混合工具策略）统一在任何上游尝试前固化。
	if err := g.prepareRequestToolsAndPolicy(requestCtx, resolved, req); err != nil {
		localIntercept = true
		ve := vertex.NewInvalidArgumentError(err.Error(), nil)
		writeGeminiError(w, r.Context(), ve)
		statusCode = http.StatusBadRequest
		errorReason = buildProxyErrorFromVertex(r.Context(), ve).formattedMessage()
		return
	}
	// 回显将被剥离的不支持参数（文本家族）。
	applyDroppedParamsHeader(w, resolved, req)
	// 追踪三元组在此刻才全部可知：强制工具调用上下文刚固化（决定抗截断链路）。
	// 非流式端点的回应形态恒为单次。
	g.writeReqTrace(reqID, resolved, req, ResponseSingle)

	// 根据 contents、systemInstruction 与 tools 估算输入 token 数。
	promptTok = vertex.EstimateRequestTokens(req)
	totalTok = promptTok

	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.UseID = resolveUseID(requestCtx)
	})

	if !req.Unadjusted {
		if guardRes := checkRequestInputGuard(policy, req, promptTok); guardRes.Blocked {
			writeInputGuardResponse(w, errorProtoGemini, false, rawModel, "", start.Unix(), promptTok, guardRes)
			localIntercept = true
			statusCode = guardRes.StatusCode
			errorReason = guardRes.ThreePart
			return
		}
	}

	log.Printf("[Server] [GeminiGenerate] 收到请求: 模型=%s, 实际模型=%s, 家族=%v", rawModel, resolved.ActualModel, resolved.Family)

	genCtx, cancelGen, maxDurSec := withGracefulMaxDuration(requestCtx, start, policy, req.Unadjusted)
	defer cancelGen()

	var keepalive *jsonKeepaliveWriter
	if !req.Unadjusted && resolved.Family == transform.FamilyText && policy.NonStreamMode == config.NonStreamModeUpstreamStream {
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
			code, reason, writeErr := writeMaxDurationStandardUnaryError(r.Context(), w, keepalive, errorProtoGemini, maxDurSec, timeoutVE)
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
			statusCode = writeGeminiError(w, r.Context(), drainErr)
			errorReason = errUpdateDrain.Error()
			return
		}
		promptTok = resolveGracefulPromptTokens(requestCtx, promptTok)
		tokEst := vertex.NewStreamTokenEstimator()
		hasPartial = collectPartialResponseTokens(partialResp, tokEst)
		notice := buildGracefulTimeoutNotice(policy, hasPartial)
		tokEst.ObserveText(notice)
		payload := buildGeminiPartialGracefulTimeoutResponse(partialResp, notice, promptTok, tokEst)
		var writeErr error
		if keepalive != nil {
			writeErr = keepalive.writeFinalJSON(http.StatusOK, payload)
		} else {
			writeErr = writeJSON(w, http.StatusOK, payload)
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
			a.ModelOutputWritten = true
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

	if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
		finishGracefulTimeout(nil, nil)
		return
	}

	resp, ve := g.executePipelineChat(genCtx, resolved, req)
	if keepalive != nil {
		keepalive.stop()
	}
	if shouldGracefulTimeoutAfterCollect(r.Context(), genCtx, reqID, resp, ve) {
		finishGracefulTimeout(resp, ve)
		return
	}

	if ve == nil || isSafetyBlock(ve) {
		claimUpdateOutput(requestCtx)
	}
	ve, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)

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
			var writeErr error
			if keepalive != nil {
				writeErr = keepalive.writeFinalJSON(http.StatusOK, geminiSafetyResponse(ve))
			} else {
				writeErr = writeJSON(w, http.StatusOK, geminiSafetyResponse(ve))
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
		// 管理员强制停止优先判定：替换为可区分的明确错误（503），
		// 使状态码、错误文案与统计口径三者一致。
		ve = substituteAdminStop(reqID, ve)
		if keepalive != nil && keepalive.hasStarted() {
			wireStatus, payload := geminiErrorBodyForKeepalive(r.Context(), ve)
			if writeErr := keepalive.writeFinalJSON(wireStatus, payload); writeErr != nil {
				cancel()
				statusCode, errorReason = downstreamFailureStatus(r.Context())
				return
			}
			statusCode = wireStatus
			errorReason = errorReasonForUsageLog(r.Context(), ve, terminalDetail)
			return
		}
		statusCode = writeGeminiError(w, r.Context(), ve)
		errorReason = errorReasonForUsageLog(r.Context(), ve, terminalDetail)
		return
	}
	// 上游终止原因：MAX_TOKENS（撞输出上限）/ MALFORMED_FUNCTION_CALL（工具调用畸形）
	// 等由上游明确给出。此处只做记录与标注，不动已写出的响应体。
	finishReason = CaptureFinishReason(reqID, resp)
	// 响应完整性标注：只记录不改写，供面板排查截断根因（空回复 / 工具参数非法等）。
	var integrityGuard transform.StreamIntegrityGuard
	integrityGuard.ObserveResponse(resp)
	integrityOutcome = integrityGuard.Finalize().Outcome
	promptTok, candTok, totalTok = settleResponseTokens(requestCtx, resp, promptTok)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.UpstreamTTFBMs = upstreamTTFBMs(requestCtx)
		a.PromptTok = promptTok
		a.CandTok = candTok
		a.TotalTok = totalTok
	})
	var writeErr error
	if keepalive != nil {
		writeErr = keepalive.writeFinalJSON(http.StatusOK, resp)
	} else {
		writeErr = writeJSON(w, http.StatusOK, resp)
	}
	if writeErr != nil {
		cancel()
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.OutputStarted = true
		a.TTFBMs = time.Since(start).Milliseconds()
		a.ModelOutputWritten = chunkHasDeliverableParts(&transform.GeminiChunk{Candidates: resp.Candidates})
	})
	statusCode = http.StatusOK
	success = true
}

func (g *GeminiHandler) handleGeminiStreamGenerate(w http.ResponseWriter, r *http.Request, rawModel string) {
	effCfg := g.effectiveCfg(r.Context())
	policy := config.RequestPolicyFrom(effCfg)
	r = r.WithContext(g.ensureErrorRenderCtx(withAPIProtocol(r.Context(), "Gemini"), rawModel, true))
	start := reqStart(r.Context())
	resolved := resolveRequestModel(r.Context(), rawModel, effCfg)
	success := false
	localIntercept := false
	statusCode := http.StatusInternalServerError
	errorReason := ""
	var promptTok, candTok, totalTok int
	var firstWrite time.Time
	var lastUsagePush time.Time
	var sw *sseWriter
	// 外层保存请求体与流模式，供 defer 记录统计时读取。
	var req *transform.GeminiRequest
	var streamMode transform.StreamMode = transform.StreamModeTrue
	var bodyUID string
	// 上游终止原因（MAX_TOKENS / MALFORMED_FUNCTION_CALL 等），仅用于统计与展示标注。
	var finishReason string
	// 响应完整性状态：chunk 循环内累积，流结束后产出根因分类（错误路径保持空串）。
	var integrityGuard transform.StreamIntegrityGuard
	integrityOutcome := ""
	// 同非流式：上游侧恒为流式，故此处同样采集上游首字节。
	upstreamTiming := vertex.NewUpstreamTiming()

	// 可取消的请求上下文：管理页"强制停止"据此中断本次请求（含上游流）。
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), effCfg)
	defer cancel()
	reqID := vertex.RequestIDFromContext(requestCtx)
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, resolveUseID(requestCtx), keyNameFromContext(requestCtx), true)
	g.initActiveReqExtras(requestCtx, reqID, resolved, true)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	// 上游首字节一到就推首字（聚合模式下同样受益，不必等到整包收完）。
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		ttfb, output, total := streamTimings(start, firstWrite)
		if sw != nil && sw.hasFailed() {
			statusCode, errorReason = downstreamFailureStatus(r.Context())
		}
		g.recordUsageSimpleWithIntercept(requestCtx, resolved, req, success, statusCode, errorReason,
			promptTok, candTok, totalTok, ttfb, output, total, true, streamMode, finishReason, integrityOutcome, localIntercept)
		stats.StopReq(reqID)
	}()

	var ok bool
	var failStatus int
	var failReason string
	req, bodyUID, failStatus, failReason, ok = g.readGeminiBodyWithStatus(w, r)
	if !ok {
		localIntercept = true
		statusCode = failStatus
		if statusCode == 0 {
			statusCode = http.StatusBadRequest
		}
		errorReason = failReason
		return
	}
	requestCtx = withBodyUseID(requestCtx, bodyUID)
	// 统一执行工具与容错策略（含抗截断遇其它工具、搜索冲突校验、合成工具注入与混合工具策略）。
	if err := g.prepareRequestToolsAndPolicy(requestCtx, resolved, req); err != nil {
		localIntercept = true
		ve := vertex.NewInvalidArgumentError(err.Error(), nil)
		writeGeminiError(w, r.Context(), ve)
		statusCode = http.StatusBadRequest
		errorReason = buildProxyErrorFromVertex(r.Context(), ve).formattedMessage()
		return
	}
	// 回显将被剥离的不支持参数（文本家族）。
	applyDroppedParamsHeader(w, resolved, req)

	// 根据 contents、systemInstruction 与 tools 估算输入 token 数。
	promptTok = vertex.EstimateRequestTokens(req)
	totalTok = promptTok

	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.UseID = resolveUseID(requestCtx)
	})

	if !req.Unadjusted {
		if guardRes := checkRequestInputGuard(policy, req, promptTok); guardRes.Blocked {
			writeInputGuardResponse(w, errorProtoGemini, true, rawModel, "", start.Unix(), promptTok, guardRes)
			localIntercept = true
			statusCode = guardRes.StatusCode
			errorReason = guardRes.ThreePart
			return
		}
	}

	streamMode = ResolveStreamModeForContext(r.Context(), resolved)
	// 追踪三元组在流模式算出后才全部可知（回应形态取决于 streamMode）。
	g.writeReqTrace(reqID, resolved, req, ResponseModeOf(true, streamMode))

	log.Printf("[Server] [GeminiStreamGenerate] 收到请求: 模型=%s, 实际模型=%s, 家族=%v, 流模式=%s", rawModel, resolved.ActualModel, resolved.Family, streamMode)

	genCtx, cancelGen, maxDurSec := withGracefulMaxDuration(requestCtx, start, policy, req.Unadjusted)
	defer cancelGen()

	sw = newSSEWriter(w, "text/event-stream")
	stopHeartbeat := func() {}
	if hb := effCfg.StreamHeartbeatSeconds(); hb > 0 {
		stopHeartbeat = sw.idleHeartbeat(requestCtx, config.Duration(hb, time.Second), cancel)
	}
	defer stopHeartbeat()

	// markFirst 记录首个字节写出时刻（客户端侧 TTFB 锚点），并同步到在途请求快照。
	markModelOutput := modelOutputMarker(reqID)
	markFirst := func() {
		if firstWrite.IsZero() {
			firstWrite = time.Now()
			stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
				a.OutputStarted = true
				a.TTFBMs = int64(time.Since(start).Milliseconds())
			})
		}
	}

	// markUpstreamFirst 在上游首字节耗时就绪后将其同步到在途请求快照。
	upstreamMarked := false
	markUpstreamFirst := func() {
		if upstreamMarked || upstreamTTFBMs(requestCtx) <= 0 {
			return
		}
		upstreamMarked = true
		pushUpstreamTTFB(reqID, requestCtx)
	}

	finishStreamGracefulTimeout := func(tokEst *vertex.StreamTokenEstimator, partialResp *transform.GeminiResponse, timeoutVE *vertex.VertexError) {
		stopHeartbeat()
		hasPartial := collectPartialResponseTokens(partialResp, nil)
		hasOutput := !firstWrite.IsZero() || hasPartial
		if !shouldUseGracefulTimeoutReply(policy, hasOutput) {
			code, reason, ok := writeMaxDurationStandardStreamError(r.Context(), w, sw, errorProtoGemini, maxDurSec, timeoutVE)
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
		if firstWrite.IsZero() && !claimUpdateOutput(requestCtx) {
			drainErr := updateDrainError()
			if !sw.hasWritten() {
				statusCode = writeGeminiError(w, r.Context(), drainErr)
			} else {
				statusCode, _ = writeGeminiStreamError(sw, r.Context(), drainErr)
			}
			errorReason = errUpdateDrain.Error()
			return
		}
		promptTok = resolveGracefulPromptTokens(requestCtx, promptTok)
		if tokEst == nil {
			tokEst = vertex.NewStreamTokenEstimator()
		}
		hasPartial = collectPartialResponseTokens(partialResp, tokEst)
		notice := buildGracefulTimeoutNotice(policy, !firstWrite.IsZero() || hasPartial)
		tokEst.ObserveText(notice)
		payload := buildGeminiPartialGracefulTimeoutResponse(partialResp, notice, promptTok, tokEst)
		if !sw.writeJSON(payload) {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		markModelOutput(true)
		markFirst()
		markUpstreamFirst()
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
			finishStreamGracefulTimeout(nil, nil, nil)
			return
		}
		resp, ve := g.executePipelineChat(genCtx, resolved, req)
		if shouldGracefulTimeoutAfterCollect(r.Context(), genCtx, reqID, resp, ve) {
			finishStreamGracefulTimeout(nil, resp, ve)
			return
		}

		stopHeartbeat()
		if ve == nil || isSafetyBlock(ve) {
			claimUpdateOutput(requestCtx)
		}
		ve, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)
		if ve != nil {
			if errors.Is(ve, errLocalStrategyValidation) {
				localIntercept = true
			}
			if isSafetyBlock(ve) {
				if !sw.writeJSON(geminiSafetyChunk(ve)) {
					cancel()
					statusCode, errorReason = downstreamFailureStatus(r.Context())
					return
				}
				safetyFR := safetyFinishReason(ve)
				finishReason = safetyFR
				if resolved.Family == transform.FamilyText {
					integrityGuard.MarkSafety(safetyFR)
					integrityOutcome = integrityGuard.Finalize().Outcome
				}
				statusCode = http.StatusOK
				success = true
				errorReason = "safety block: " + ve.Message
				markFirst()
				return
			}
			if !sw.hasWritten() {
				statusCode = writeGeminiError(w, r.Context(), ve)
				errorReason = errorReasonForUsageLog(r.Context(), ve, terminalDetail)
				return
			}
			statusCode, _ = writeGeminiStreamError(sw, r.Context(), ve)
			errorReason = errorReasonForUsageLog(r.Context(), ve, terminalDetail)
			return
		}
		// 聚合模式不进 chunk 循环，故在此单独记录上游首字、终止原因与完整性。
		markUpstreamFirst()
		finishReason = CaptureFinishReason(reqID, resp)
		if resolved.Family == transform.FamilyText {
			integrityGuard.ObserveResponse(resp)
			integrityOutcome = integrityGuard.Finalize().Outcome
		}
		promptTok, candTok, totalTok = settleResponseTokens(requestCtx, resp, promptTok)
		stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
			a.PromptTok = promptTok
			a.CandTok = candTok
			a.TotalTok = totalTok
		})
		if !sw.writeJSON(resp) {
			cancel()
			statusCode, errorReason = downstreamFailureStatus(r.Context())
			return
		}
		markModelOutput(chunkHasDeliverableParts(&transform.GeminiChunk{Candidates: resp.Candidates}))
		statusCode = http.StatusOK
		success = true
		markFirst()
		return
	}

	hasFinish := false
	streamErrWritten := false
	var lastUsage *transform.UsageMetadata
	tokEst := vertex.NewStreamTokenEstimator()

	if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
		finishStreamGracefulTimeout(tokEst, nil, nil)
		return
	}

	g.ExecuteTextStream(genCtx, resolved, req, func(chunk *transform.GeminiChunk, err *vertex.VertexError) bool {
		if err != nil {
			if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
				finishStreamGracefulTimeout(tokEst, nil, err)
				streamErrWritten = true
				return false
			}
			stopHeartbeat()
			if errors.Is(err, errLocalStrategyValidation) {
				localIntercept = true
			}
			if isSafetyBlock(err) {
				claimUpdateOutput(requestCtx)
			}
			// 管理员强制停止优先判定：给出可区分的明确错误（未输出过内容 → 503 状态码；
			// 已输出过内容 → 错误帧），避免与真实上游故障混为一谈。
			err, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, err)
			if isSafetyBlock(err) {
				if !sw.writeJSON(geminiSafetyChunk(err)) {
					cancel()
					statusCode, errorReason = downstreamFailureStatus(r.Context())
					streamErrWritten = true
					return false
				}
				// 安全拦截帧不经解包链路，直接登记完整性（→ content_filter）。
				safetyFR := safetyFinishReason(err)
				finishReason = safetyFR
				integrityGuard.MarkSafety(safetyFR)
				statusCode = http.StatusOK
				success = true
				errorReason = "safety block: " + err.Message
				markFirst()
			} else if !sw.hasWritten() {
				statusCode = writeGeminiError(w, r.Context(), err)
				errorReason = errorReasonForUsageLog(r.Context(), err, terminalDetail)
			} else {
				// 已输出部分内容后断流时写出错误帧，使客户端能区分网络中断与安全拦截。
				statusCode, _ = writeGeminiStreamError(sw, r.Context(), err)
				errorReason = errorReasonForUsageLog(r.Context(), err, terminalDetail)
			}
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

		if len(chunk.Candidates) == 0 {
			// 如果没有 candidates，但包含元数据（例如 usageMetadata），补齐 Gemini 官方 SDK 规范的 candidates 骨架包
			if chunk.UsageMetadata != nil || chunk.PromptFeedback != nil || chunk.ModelVersion != "" {
				emptyCand := &transform.Candidate{
					Index: 0,
					Content: &transform.Content{
						Role:  "model",
						Parts: []transform.Part{},
					},
				}
				if hasFinish {
					emptyCand.FinishReason = "STOP"
				}
				chunk.Candidates = []*transform.Candidate{emptyCand}
			} else {
				return true
			}
		}

		for _, cand := range chunk.Candidates {
			if cand == nil {
				continue
			}
			if cand.Content == nil {
				cand.Content = &transform.Content{Role: "model", Parts: []transform.Part{}}
			} else if cand.Content.Role == "" {
				cand.Content.Role = "model"
			}
			if cand.Content.Parts == nil {
				cand.Content.Parts = []transform.Part{}
			}
		}

		chunkHasFinish := false
		if fr := firstCandidateFinishReason(chunk); fr != "" && fr != transform.FinishReasonUnspecified {
			chunkHasFinish = true
			if !hasFinish {
				hasFinish = true
				// 留存真实终止原因（MAX_TOKENS / MALFORMED_FUNCTION_CALL 等），
				// 供收尾时写入统计；不改动本帧已写出的内容。
				finishReason = fr
			}
		}

		deliverable := chunkHasDeliverableParts(chunk)
		if !deliverable && !chunkHasFinish && !chunkHasCandidateMetadata(chunk) && chunk.UsageMetadata == nil && chunk.PromptFeedback == nil {
			return true
		}

		shouldMarkFirst := deliverable || hasFinish
		if firstWrite.IsZero() && shouldMarkFirst && !claimUpdateOutput(requestCtx) {
			return false
		}
		if !sw.writeJSON(chunk) {
			cancel()
			return false
		}
		markModelOutput(deliverable)
		if shouldMarkFirst {
			markFirst()
		}
		// 首个 chunk 交付客户端时上游首字节早已到达，此刻记录即为最终值。
		// 幂等：重复写入同值无害，且不引入额外状态。
		markUpstreamFirst()
		// 流式过程中使用无损累加器累计输出 token，并在非 Express 场景按固定间隔刷新在途快照。
		tokEst.ObserveChunk(chunk)
		if !isExpressUsage(requestCtx) {
			candTok = tokEst.CandidatesTokens()
			totalTok = promptTok + candTok
			if candTok > 0 && time.Since(lastUsagePush) >= usagePushInterval {
				lastUsagePush = time.Now()
				stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
					a.PromptTok = promptTok
					a.CandTok = candTok
					a.TotalTok = totalTok
				})
			}
		}
		// 完整性观察在写出之前：看到的即本次交付的内容形态（解包后的最终帧）。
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
	if sw != nil && sw.hasFailed() {
		integrityOutcome = integrityGuard.Finalize().Outcome
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	if isGracefulMaxDurationTriggered(r.Context(), genCtx, reqID) {
		finishStreamGracefulTimeout(tokEst, nil, nil)
		return
	}

	// 汇总流式响应的完整性分类。
	integrityOutcome = integrityGuard.Finalize().Outcome

	if requestCtx.Err() != nil {
		if e := finishCanceledGeminiStream(w, sw, r.Context(), requestCtx, reqID); e != nil {
			statusCode = e.Code
			errorReason = errorReasonForUsageLog(r.Context(), e, e.Message)
		}
		return
	}
	if !hasFinish {
		// 流结束仍未收到有效 finishReason 视为异常中断，写出错误帧而不伪造 STOP。
		e := vertex.NewNetworkError(vertex.ErrStreamIncomplete)
		if !firstWrite.IsZero() {
			e = e.WithTruncated()
		}
		statusCode, _ = writeGeminiStreamError(sw, r.Context(), e)
		errorReason = buildProxyErrorFromVertex(r.Context(), e).formattedMessage()
		return
	}
	// 若上游返回了 usageMetadata，以其精确计数为准。
	promptTok, candTok, totalTok = settleStreamTokens(requestCtx, lastUsage, promptTok, candTok)
	statusCode = http.StatusOK
	success = true
}

func (g *GeminiHandler) geminiError(w http.ResponseWriter, status int, msg, geminiStatus string) {
	_, sg := defaultTranslationAndSuggestion(status)
	spec := proxyError{
		HTTPStatus:   status,
		ErrorCode:    defaultErrorCodeForHTTP(status),
		OpenAIType:   defaultOpenAITypeForHTTP(status),
		GeminiStatus: geminiStatus,
		Translation:  msg,
		Suggestion:   sg,
	}
	applyCommonErrorHeaders(w, spec, false)
	_ = writeJSON(w, spec.status(), spec.geminiPayload())
}

func vertexErrorToGemini(e *vertex.VertexError) map[string]any {
	return buildProxyErrorFromVertex(context.Background(), e).geminiPayload()
}

func geminiStatusOf(e *vertex.VertexError) string {
	if e != nil && e.Status != "" {
		return e.Status
	}
	return "INTERNAL"
}

func geminiSafetyResponse(e *vertex.VertexError) map[string]any {
	blockReason := e.Status
	if !transform.IsBlockReason(blockReason) {
		blockReason = "SAFETY"
	}
	return map[string]any{
		"candidates": []any{},
		"promptFeedback": map[string]any{
			"blockReason":        blockReason,
			"safetyRatings":      []any{},
			"blockReasonMessage": e.Message,
		},
	}
}

func geminiSafetyChunk(e *vertex.VertexError) map[string]any {
	blockReason := e.Status
	if !transform.IsBlockReason(blockReason) {
		blockReason = "SAFETY"
	}
	finishReason := e.Status
	if !transform.IsSafetyFinishReason(finishReason) {
		finishReason = "SAFETY"
	}
	return map[string]any{
		"candidates": []any{map[string]any{
			"content":       map[string]any{"parts": []any{}, "role": "model"},
			"finishReason":  finishReason,
			"safetyRatings": []any{},
			"index":         0,
		}},
		"promptFeedback": map[string]any{
			"blockReason":        blockReason,
			"safetyRatings":      []any{},
			"blockReasonMessage": e.Message,
		},
	}
}

// firstCandidateFinishReason 读取首候选 finishReason（原始未清洗）。
func firstCandidateFinishReason(chunk *transform.GeminiResponse) string {
	if chunk == nil {
		return ""
	}
	for _, c := range chunk.Candidates {
		if c != nil {
			return c.FinishReason
		}
	}
	return ""
}

func downstreamFailureStatus(clientCtx context.Context) (int, string) {
	if clientCtx != nil && clientCtx.Err() != nil {
		return 499, "client canceled request"
	}
	return http.StatusBadGateway, downstreamWriteFailed
}

func chunkHasDeliverableParts(chunk *transform.GeminiChunk) bool {
	if chunk == nil {
		return false
	}
	for _, cand := range chunk.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		for _, p := range cand.Content.Parts {
			if p.Text != "" || p.ThoughtSignature != "" ||
				p.FunctionCall != nil || p.FunctionResponse != nil ||
				p.InlineData != nil || p.FileData != nil ||
				p.ExecutableCode != nil || p.CodeExecutionResult != nil {
				return true
			}
		}
	}
	return false
}

func chunkHasCandidateMetadata(chunk *transform.GeminiChunk) bool {
	if chunk == nil {
		return false
	}
	for _, cand := range chunk.Candidates {
		if cand == nil {
			continue
		}
		if cand.GroundingMetadata != nil || cand.CitationMetadata != nil {
			return true
		}
	}
	return false
}

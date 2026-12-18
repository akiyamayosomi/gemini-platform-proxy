package api

import (
	"bytes"
	"context"
	"encoding/json"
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
	// 读取首个顶层 JSON 值，区分非 UTF-8 编码错误与 JSON 语法错误。
	var raw json.RawMessage
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&raw); err != nil {
		diagnostics.InboundReader(r.Context(), decoder.Buffered())
		if _, ok := err.(*json.SyntaxError); ok && strings.Contains(err.Error(), "invalid UTF-8") {
			writeGeminiError(w, r.Context(), vertex.NewInvalidParamError("请求体必须使用 UTF-8 编码", "", nil))
			return nil, "", false
		}
		writeGeminiError(w, r.Context(), vertex.NewInvalidParamError("请求体不是有效的 JSON", "", nil))
		return nil, "", false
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
		writeGeminiError(w, r.Context(), vertex.NewInvalidParamError("请求体不是有效的 JSON", "", nil))
		return nil, "", false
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
			writeGeminiError(w, r.Context(), vertex.NewInvalidParamError("请求参数格式错误: "+err.Error(), "", nil))
			return nil, "", false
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
				writeGeminiError(w, r.Context(), vertex.NewInvalidParamError("请求参数格式错误: "+err.Error(), "", nil))
				return nil, "", false
			}
		} else if bytes.IndexByte(trimmed, '_') >= 0 {
			if err := json.Unmarshal(trimmed, &req); err != nil {
				writeGeminiError(w, r.Context(), vertex.NewInvalidParamError("请求参数格式错误: "+err.Error(), "", nil))
				return nil, "", false
			}
		} else {
			req = transform.GeminiRequest(env.plainGeminiRequest)
		}
	}
	if search, _ := r.Context().Value(publicSearchKey{}).(*transform.ResolvedModel); search != nil {
		if err := preparePublicSearch(&req, search.ActualModel); err != nil {
			writeGeminiError(w, r.Context(), vertex.NewInvalidArgumentError(err.Error(), nil))
			return nil, "", false
		}
	}
	if p := vertex.PublicRaceFrom(r.Context()); p != nil && !p.Adjust {
		req.Unadjusted = true
		req.RawRequest = append(json.RawMessage(nil), payload...)
	}
	req.Continuation = continuation || requestType == "continue" || strings.EqualFold(r.Header.Get("X-Vertex-Continuation"), "suffix")
	return &req, uid, true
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

func (g *GeminiHandler) handleGeminiGenerate(w http.ResponseWriter, r *http.Request, rawModel string) {
	r = r.WithContext(withAPIProtocol(vertex.WithoutExpressQueueTimeout(r.Context()), "Gemini"))
	start := reqStart(r.Context())
	resolved := resolveRequestModel(r.Context(), rawModel, g.cfg)
	success := false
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
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), g.cfg)
	defer cancel()
	reqID := vertex.RequestIDFromContext(requestCtx)
	startTrackedReq(requestCtx, reqID, resolved.ActualModel, resolveUseID(requestCtx), keyNameFromContext(requestCtx), false)
	g.initActiveReqExtras(requestCtx, reqID, resolved, false)
	stats.SetReqCancel(reqID, requestCtx, cancel)
	// 收到上游首字节时立即更新在途首字耗时，避免非流式请求在整包接收完成前一直显示 "-"。
	upstreamTiming.SetOnWinner(func() { pushUpstreamTTFB(reqID, requestCtx) })
	defer func() {
		total := time.Since(start)
		g.recordUsageSimple(requestCtx, resolved, req, success, statusCode, errorReason,
			promptTok, candTok, totalTok, total, 0, total, false, streamMode, finishReason, integrityOutcome)
		stats.StopReq(reqID)
	}()

	req, bodyUID, ok = g.readGeminiBody(w, r)
	if !ok {
		statusCode = http.StatusBadRequest
		errorReason = "invalid request body"
		return
	}
	requestCtx = withBodyUseID(requestCtx, bodyUID)
	// 强制工具调用上下文必须在任何上游尝试之前固化（竞速并发 + RT 补偿双发均依赖名字稳定）。
	g.prepareForcedTool(resolved, req)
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

	log.Printf("[Server] [GeminiGenerate] 收到请求: 模型=%s, 实际模型=%s, 家族=%v", rawModel, resolved.ActualModel, resolved.Family)

	resp, ve := g.executePipelineChat(requestCtx, resolved, req)

	if ve == nil || isSafetyBlock(ve) {
		claimUpdateOutput(requestCtx)
	}
	ve, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)

	if ve != nil {
		if isSafetyBlock(ve) {
			if writeErr := writeJSON(w, http.StatusOK, geminiSafetyResponse(ve)); writeErr != nil {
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
		writeGeminiError(w, r.Context(), ve)
		statusCode = httpStatusFor(ve.Code)
		errorReason = terminalDetail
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
	if writeErr := writeJSON(w, http.StatusOK, resp); writeErr != nil {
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
	r = r.WithContext(withAPIProtocol(r.Context(), "Gemini"))
	start := reqStart(r.Context())
	resolved := resolveRequestModel(r.Context(), rawModel, g.cfg)
	success := false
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
	requestCtx, cancel := withTotalTimeout(vertex.WithUpstreamTiming(r.Context(), upstreamTiming), g.cfg)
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
		g.recordUsageSimple(requestCtx, resolved, req, success, statusCode, errorReason,
			promptTok, candTok, totalTok, ttfb, output, total, true, streamMode, finishReason, integrityOutcome)
		stats.StopReq(reqID)
	}()

	var ok bool
	req, bodyUID, ok = g.readGeminiBody(w, r)
	if !ok {
		statusCode = http.StatusBadRequest
		errorReason = "invalid request body"
		return
	}
	requestCtx = withBodyUseID(requestCtx, bodyUID)
	// 强制工具调用上下文必须在任何上游尝试之前固化（竞速并发 + RT 补偿双发均依赖名字稳定）。
	g.prepareForcedTool(resolved, req)
	// 回显将被剥离的不支持参数（文本家族）。
	applyDroppedParamsHeader(w, resolved, req)

	// 根据 contents、systemInstruction 与 tools 估算输入 token 数。
	promptTok = vertex.EstimateRequestTokens(req)
	totalTok = promptTok

	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.UseID = resolveUseID(requestCtx)
	})

	streamMode = ResolveStreamMode(resolved)
	// 追踪三元组在流模式算出后才全部可知（回应形态取决于 streamMode）。
	g.writeReqTrace(reqID, resolved, req, ResponseModeOf(true, streamMode))

	log.Printf("[Server] [GeminiStreamGenerate] 收到请求: 模型=%s, 实际模型=%s, 家族=%v, 流模式=%s", rawModel, resolved.ActualModel, resolved.Family, streamMode)

	sw = newSSEWriter(w, "text/event-stream")
	stopHeartbeat := func() {}
	if hb := g.cfg.StreamHeartbeatSeconds(); hb > 0 {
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

	if streamMode == transform.StreamModeAggregate {
		resp, ve := g.executePipelineChat(requestCtx, resolved, req)

		stopHeartbeat()
		if ve == nil || isSafetyBlock(ve) {
			claimUpdateOutput(requestCtx)
		}
		ve, terminalDetail := geminiTerminalResult(r.Context(), requestCtx, reqID, ve)
		if ve != nil {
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
				writeGeminiError(w, r.Context(), ve)
				statusCode = httpStatusFor(ve.Code)
				errorReason = terminalDetail
				return
			}
			_ = writeGeminiStreamError(sw, r.Context(), ve)
			statusCode = httpStatusFor(ve.Code)
			errorReason = terminalDetail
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

	g.ExecuteTextStream(requestCtx, resolved, req, func(chunk *transform.GeminiChunk, err *vertex.VertexError) bool {
		if err != nil {
			stopHeartbeat()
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
				writeGeminiError(w, r.Context(), err)
				statusCode = httpStatusFor(err.Code)
				errorReason = terminalDetail
			} else {
				// 已输出部分内容后断流时写出错误帧，使客户端能区分网络中断与安全拦截。
				_ = writeGeminiStreamError(sw, r.Context(), err)
				statusCode = httpStatusFor(err.Code)
				errorReason = terminalDetail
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
		// 流式过程中按本地估算累加输出 token，并按固定间隔刷新在途快照。
		if n := estimateResponseTokens(chunk); n > 0 && !isExpressUsage(requestCtx) {
			candTok += n
			totalTok = promptTok + candTok
			if time.Since(lastUsagePush) >= usagePushInterval {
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

	// 汇总流式响应的完整性分类。
	integrityOutcome = integrityGuard.Finalize().Outcome

	if streamErrWritten {
		return
	}
	if sw != nil && sw.hasFailed() {
		statusCode, errorReason = downstreamFailureStatus(r.Context())
		return
	}
	if requestCtx.Err() != nil {
		if e := finishCanceledGeminiStream(w, sw, r.Context(), requestCtx, reqID); e != nil {
			statusCode = e.Code
			errorReason = e.Message
		}
		return
	}
	if !hasFinish {
		// 流结束仍未收到有效 finishReason 视为异常中断，写出错误帧而不伪造 STOP。
		e := vertex.NewNetworkError(vertex.ErrStreamIncomplete)
		if !firstWrite.IsZero() {
			e = e.WithTruncated()
		}
		_ = writeGeminiStreamError(sw, r.Context(), e)
		statusCode = httpStatusFor(e.Code)
		errorReason = e.Message
		return
	}
	// 若上游返回了 usageMetadata，以其精确计数为准。
	promptTok, candTok, totalTok = settleStreamTokens(requestCtx, lastUsage, promptTok, candTok)
	statusCode = http.StatusOK
	success = true
}

func (g *GeminiHandler) geminiError(w http.ResponseWriter, status int, msg, geminiStatus string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code": status, "message": msg, "status": geminiStatus,
	}})
}

func vertexErrorToGemini(e *vertex.VertexError) map[string]any {
	msg := vertex.FriendlyErrorMessage(e)
	if e.Message != "" {
		msg += " | Raw: " + e.Message
	}
	if e.UpstreamResponse != "" {
		msg += " | Upstream: " + e.UpstreamResponse
	}
	errObj := map[string]any{
		"code": e.Code, "message": msg, "status": geminiStatusOf(e),
	}
	// 透传上游结构化 details（Gemini/google.rpc.Status 规范：details 为数组，单元素为原始对象）。
	if len(e.Details) > 0 {
		errObj["details"] = []any{e.Details}
	}
	return map[string]any{"error": errObj}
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

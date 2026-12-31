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
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

func modelOutputMarker(reqID string) func(bool) {
	written := false
	return func(hasOutput bool) {
		if hasOutput && !written {
			written = true
			stats.UpdateReq(reqID, func(a *stats.ActiveRequest) { a.ModelOutputWritten = true })
		}
	}
}

// familyName 将 ModelFamily 映射为可读字符串。
func familyName(f transform.ModelFamily) string {
	switch f {
	case transform.FamilyImage:
		return "image"
	case transform.FamilyAudio:
		return "audio"
	default:
		return "text"
	}
}

// sanitizeLocalInterceptReason 对已鉴权本地业务层拦截原因进行规范化脱敏，
// 保留标准三段式错误格式并避免落库敏感凭据、原始请求体或内部堆栈细节。
func sanitizeLocalInterceptReason(ctx context.Context, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "请求参数或策略校验未通过"
	}
	maskProjects := shouldMaskProjectsForContext(ctx)
	cleanSeg := func(seg string) string {
		c := sanitizeOutboundErrorText(seg, maskProjects)
		c = publicJSONBlobPat.ReplaceAllString(c, "[已省略请求体片段]")
		c = publicIPv4Pattern.ReplaceAllString(c, "[REDACTED_IP]")
		c = publicIPv6Pattern.ReplaceAllString(c, "[REDACTED_IP]")
		c = strings.ReplaceAll(c, "本地拦截", "请求非法")
		c = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, c)
		return collapseSpaces(c)
	}
	if isFormattedProxyError(s) {
		parts := strings.Split(s, " | ")
		cleaned := make([]string, 0, min(len(parts), 4))
		cleaned = append(cleaned, collapseSpaces(parts[0]))
		for i := 1; i < len(parts) && i < 4; i++ {
			seg := cleanSeg(parts[i])
			if i == 3 {
				seg = truncateRunes(seg, maxPublicStatusPassthroughRunes)
			} else {
				seg = truncateRunes(seg, 240)
			}
			if seg != "" || i < 3 {
				cleaned = append(cleaned, seg)
			}
		}
		return strings.Join(cleaned, " | ")
	}
	s = cleanSeg(s)
	if s == "" {
		return "请求参数或策略校验未通过"
	}
	return truncateRunes(s, 240)
}

type gracefulTimeoutAuditKey struct{}

type gracefulTimeoutAuditInfo struct {
	Seconds       int
	ThoughtTokens int
}

// withGracefulTimeoutAudit 在请求上下文中标记触发了最大处理时长主动收尾及其阈值与估算思考 token，
// 供 usage_recorder 写入 audit JSON 并保留估算用量。
func withGracefulTimeoutAudit(ctx context.Context, seconds, thoughtTokens int) context.Context {
	if ctx == nil || seconds <= 0 {
		return ctx
	}
	return context.WithValue(ctx, gracefulTimeoutAuditKey{}, gracefulTimeoutAuditInfo{
		Seconds:       seconds,
		ThoughtTokens: max(0, thoughtTokens),
	})
}

func gracefulTimeoutAuditFrom(ctx context.Context) gracefulTimeoutAuditInfo {
	if ctx == nil {
		return gracefulTimeoutAuditInfo{}
	}
	v, _ := ctx.Value(gracefulTimeoutAuditKey{}).(gracefulTimeoutAuditInfo)
	return v
}

// recordUsage 汇总单次请求的指标、用量与审计信息并异步写入统计存储。
func (h *handler) recordUsage(ctx context.Context, resolved *transform.ResolvedModel,
	req *transform.GeminiRequest, success bool, statusCode int, errorReason string,
	promptTok, candTok, totalTok int, ttfb, output, total time.Duration,
	reqStreaming bool, mode ResponseMode, finishReason, integrity string) {
	h.recordUsageWithIntercept(ctx, resolved, req, success, statusCode, errorReason,
		promptTok, candTok, totalTok, ttfb, output, total, reqStreaming, mode, finishReason, integrity, false)
}

func (h *handler) recordUsageWithIntercept(ctx context.Context, resolved *transform.ResolvedModel,
	req *transform.GeminiRequest, success bool, statusCode int, errorReason string,
	promptTok, candTok, totalTok int, ttfb, output, total time.Duration,
	reqStreaming bool, mode ResponseMode, finishReason, integrity string, localIntercept bool) {
	if resolved == nil {
		return
	}
	reqID := vertex.RequestIDFromContext(ctx)
	gracefulAudit := gracefulTimeoutAuditFrom(ctx)
	gracefulTimeoutSec := gracefulAudit.Seconds
	isGracefulTimeout := !localIntercept && success && (finishReason == "TIMEOUT_STOP" || gracefulTimeoutSec > 0)
	if localIntercept {
		success = false
		errorReason = sanitizeLocalInterceptReason(ctx, errorReason)
	} else if errorReason == downstreamWriteFailed {
		success = false
		statusCode = http.StatusBadGateway
		integrity = "incomplete"
	} else if isGracefulTimeout {
		// 最大处理时长主动收尾已按 HTTP 200 成功交付，绝不被随后客户端断连（context.Canceled）、
		// 排干信号或总超时竞态覆写为 499/503/504 失败。
		success = true
		statusCode = http.StatusOK
		if finishReason == "" {
			finishReason = "TIMEOUT_STOP"
		}
	} else if errors.Is(context.Cause(ctx), errUpdateDrain) {
		success = false
		statusCode = http.StatusServiceUnavailable
		errorReason = errUpdateDrain.Error()
		integrity = "canceled"
	} else if errors.Is(ctx.Err(), context.Canceled) {
		success = false
		statusCode = 499
		errorReason = "client canceled request"
		integrity = "canceled"
		if stats.ReqStoppedByAdmin(reqID) {
			errorReason = "request stopped by administrator"
		}
	} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		success = false
		statusCode = http.StatusGatewayTimeout
		if errorReason == "" || errorReason == cancellationMessage {
			errorReason = "request deadline exceeded"
		} else if !isFormattedProxyError(errorReason) && !strings.HasPrefix(errorReason, "request deadline exceeded") {
			errorReason = "request deadline exceeded: " + errorReason
		}
		integrity = "incomplete"
	}
	outputWritten, recordID := stats.RequestOutput(reqID)
	diagnostics.Finalize(ctx, success, statusCode, finishReason, integrity, recordID,
		strings.HasPrefix(errorReason, "safety block:") || integrity == "content_filter" || integrity == "incomplete")
	if fallback := diagnostics.ThoughtSignatureFallback(ctx); fallback != "" && (!success || errorReason != "" || integrity == "incomplete") {
		note := "代理曾自动补签 " + fallback
		if errorReason != "" {
			note = errorReason + " | " + note
		}
		errorReason = note
	}
	activeSnap, hasSnap := stats.RequestSnapshot(reqID)
	nodeName, nodeURI := stats.TakeNodeInfo(reqID)
	lastExpressNode := false
	if nodeName == "" {
		nodeName = vertex.PublicLastAttemptNode(ctx)
		lastExpressNode = nodeName != ""
	}
	audit := ""
	if req != nil {
		audit = req.ToolAudit.JSON()
	}
	discoveries := vertex.PublicRoutingAudit(ctx)
	projects := vertex.PublicCredentialProjects(ctx)
	canceledAfterOutput := !success && outputWritten && (statusCode == 499 ||
		strings.HasPrefix(errorReason, upstreamCanceledDetailPrefix) ||
		stats.ReqStoppedByAdmin(reqID))

	apiProto := apiProtocolFromContext(ctx)
	if hasSnap && activeSnap.APIProtocol != "" {
		apiProto = activeSnap.APIProtocol
	}
	prioHeaders := express.PriorityHeadersEnabled(ctx)
	if hasSnap && activeSnap.PriorityHeaders != nil {
		prioHeaders = *activeSnap.PriorityHeaders
	}
	searchGrounding := (hasSnap && activeSnap.SearchGrounding) || hasSearchGrounding(resolved, req)
	takeoverMode := (hasSnap && activeSnap.TakeoverMode) || config.IsTakeoverModeContext(ctx)
	thoughtKeepalive := hasSnap && activeSnap.ThoughtKeepalive
	sigFallback := (hasSnap && activeSnap.SignatureFallback) || diagnostics.ThoughtSignatureFallback(ctx) != ""
	queueSec := resolveEffectiveQueueTimeoutSec(ctx, resolved, h.cfg, reqStreaming)
	if hasSnap && activeSnap.QueueTimeoutSet {
		queueSec = activeSnap.QueueTimeoutSec
	}
	expressLocation := ""
	if hasSnap && activeSnap.ExpressLocation != "" {
		expressLocation = activeSnap.ExpressLocation
	} else if h.cfg != nil {
		expressLocation = h.cfg.ExpressSettings().Location
		if spec, _ := config.ResolveModelSpec(resolved.ActualModel); spec.GlobalEndpointOnly {
			expressLocation = "global"
		}
	}
	credCount := 0
	if hasSnap && activeSnap.CredentialCount > 0 {
		credCount = activeSnap.CredentialCount
	} else if len(projects) > 0 {
		credCount = len(projects)
	} else if h.vc != nil {
		credCount = h.vc.ExpressRaceAccountCount()
	}
	outboundMode := resolveRequestOutboundMode(ctx, h.cfg)
	if hasSnap && activeSnap.OutboundMode != "" {
		outboundMode = activeSnap.OutboundMode
	}
	nodeProto := transport.SafeProtocolOf(nodeURI, h.deps.IR)
	if nodeProto == "" && hasSnap && activeSnap.NodeProtocol != "" {
		nodeProto = transport.SafeProtocolOf(activeSnap.NodeProtocol, nil)
	}
	if nodeProto == "" && outboundMode == "直连" {
		nodeProto = "direct"
	}

	var fields map[string]any
	if audit != "" {
		_ = json.Unmarshal([]byte(audit), &fields)
	}
	if fields == nil {
		fields = make(map[string]any, 20)
	}
	fields["api_protocol"] = apiProto
	fields["priority_headers"] = prioHeaders
	fields["search_grounding"] = searchGrounding
	fields["takeover_mode"] = takeoverMode
	fields["thought_keepalive"] = thoughtKeepalive
	fields["signature_fallback"] = sigFallback
	fields["queue_timeout_sec"] = queueSec
	if expressLocation != "" {
		fields["express_location"] = expressLocation
	}
	if credCount > 0 {
		fields["credential_count"] = credCount
	}
	fields["outbound_mode"] = outboundMode
	if nodeProto != "" {
		fields["node_protocol"] = nodeProto
	}
	if discoveries != nil {
		fields["project_discoveries"] = discoveries
	}
	if len(projects) > 0 {
		progress := stats.UpstreamProgressFor(reqID)
		fields["rate_limits"] = progress.RateLimits
		fields["pvp_attempts"] = progress.Attempts
		fields["tried_nodes"] = progress.TriedNodes
		fields["node_visits"] = progress.TriedNodes
		fields["credential_projects"] = projects
		if p := vertex.PublicRaceFrom(ctx); p != nil {
			fields["request_adjusted"] = p.Adjust
		}
		if strength := stats.RequestThinkingStrength(reqID); strength != "" {
			fields["thinking_strength"] = strength
		}
		lastProject, lastGroup := vertex.PublicCredentialAttempt(ctx)
		if success {
			if _, isExpress := vertex.TimingFromContext(ctx).WinnerUsage(); isExpress {
				fields["successful_express_project"] = lastProject
			}
		}
		fields["last_express_project"], fields["last_express_group"] = lastProject, lastGroup
	}
	if canceledAfterOutput {
		fields["canceled_after_output"] = true
	}
	if isGracefulTimeout {
		fields["graceful_timeout"] = true
		if gracefulTimeoutSec > 0 {
			fields["graceful_timeout_seconds"] = gracefulTimeoutSec
		}
	}
	if b, err := json.Marshal(fields); err == nil {
		audit = string(b)
	}
	if req != nil && req.ForcedToolName != "" {
		log.Printf("[ToolTransport] request=%s status=%d audit=%s", reqID, statusCode, audit)
	}
	usage, express := vertex.TimingFromContext(ctx).WinnerUsage()
	if express && !isGracefulTimeout {
		promptTok, candTok, totalTok = expressUsageTokens(usage)
	}
	if !stats.Enabled() {
		return
	}
	contTriggered, contSegments := vertex.TimingFromContext(ctx).WinnerContinuation()
	clientIP := clientIPFromContext(ctx)
	if clientIP == "" && hasSnap {
		clientIP = activeSnap.ClientIP
	}
	rec := db.UsageRecord{
		TS:             time.Now().Unix(),
		ReqID:          reqID,
		Model:          resolved.ActualModel,
		RequestedModel: resolved.RawModel,
		Family:         familyName(resolved.Family),
		APIKeyName:     keyNameFromContext(ctx),
		UseID:          resolveUseID(ctx),
		NodeName:       nodeName,
		NodeURI:        nodeURI,
		Streaming:      reqStreaming,
		ResponseMode:   string(mode),
		AntiTruncate:   AntiTruncateEnabled(resolved, req),
		// 仅在实际注入了抗截断合成工具时标记为 tool-transport。
		AntiTruncateTransport: antiTruncateTransportOf(req),
		ToolTransportAudit:    audit,
		Integrity:             integrity,
		// 原样保存上游返回的 finishReason，由展示层按需映射文案。
		FinishReason:          finishReason,
		ContinuationTriggered: contTriggered,
		ContinuationSegments:  contSegments,
		Success:               success,
		StatusCode:            statusCode,
		ErrorReason:           errorReason,
		LocalIntercept:        localIntercept,
		PromptTokens:          promptTok,
		CandidatesTokens:      candTok,
		TotalTokens:           totalTok,
		TotalMs:               total.Milliseconds(),
		TTFBMs:                ttfb.Milliseconds(),
		// 总首字从竞速开始计时；首字仅包含胜出尝试的上游等待。
		UpstreamTTFBMs: upstreamTTFBMs(ctx),
		AttemptTTFBMs:  vertex.TimingFromContext(ctx).AttemptTTFB().Milliseconds(),
		OutputMs:       output.Milliseconds(),
		PersonalDirect: isPersonalDirectFromContext(ctx),
		DiscordUserID:  discordUserIDFromContext(ctx),
		ClientIP:       clientIP,
	}
	if localIntercept {
		if rec.Channel == "" && !rec.PersonalDirect {
			rec.Channel = "express"
		}
	} else if isGracefulTimeout {
		// 超时收尾由服务端主动截停并附加了本地提示文本，输出与思考 token 始终采用 tokEst 估算值，
		// 不被上游中间 chunk 提前携带的局部/归零 usageMetadata 覆盖；若上游已回报精确 promptTokenCount 则可复用。
		if express || lastExpressNode || nodeName != "" || vertex.PublicRaceFrom(ctx) != nil {
			rec.Channel = "express"
		}
		rec.UsageSource = "estimated"
		estPrompt := max(0, promptTok)
		if express && usage != nil && usage.PromptTokenCount > 0 {
			estPrompt = usage.PromptTokenCount
			if usage.CachedContentTokenCount > 0 && usage.CachedContentTokenCount <= estPrompt {
				rec.CachedTokens = usage.CachedContentTokenCount
			}
		}
		estContent := max(0, candTok)
		estThought := max(0, gracefulAudit.ThoughtTokens)
		rec.PromptTokens = estPrompt
		rec.CandidatesTokens = estContent
		rec.ThoughtTokens = estThought
		rec.TotalTokens = estPrompt + estContent + estThought
	} else if express {
		applyExpressAccounting(&rec, h.cfg, usage)
	} else if lastExpressNode || nodeName != "" {
		rec.Channel, rec.UsageSource = "express", "unavailable"
		rec.PromptTokens, rec.CandidatesTokens, rec.TotalTokens = 0, 0, 0
	}
	if p := vertex.PublicRaceFrom(ctx); p != nil {
		if success && express {
			p.RecordExitSuccess(nodeURI, rec.TS)
		}
		adjust := p.Adjust
		stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
			a.RequestAdjusted = &adjust
			a.SignatureFallback = sigFallback
			a.ThoughtKeepalive = thoughtKeepalive
			if expressLocation != "" {
				a.ExpressLocation = expressLocation
			}
			if nodeProto != "" {
				a.NodeProtocol = nodeProto
			}
		})
	}
	stats.Record(rec)
}

// antiTruncateTransportOf 推导合成工具传输的审计形态：注入了合成工具 →
// tool-transport；否则空串（未启用 / 仅改道竞速链路）。
func antiTruncateTransportOf(req *transform.GeminiRequest) string {
	if req == nil || req.ForcedToolName == "" {
		return ""
	}
	return "tool-transport"
}

// pushUpstreamTTFB 把当前已就绪的上游首字同步给在途快照。
// 流式胜出后即可显示；单候选模式还可提前预览当前尝试。
// 也同步 0：单候选失败后清除当前尝试预览，为下一次重试留出显示空间。
func pushUpstreamTTFB(reqID string, ctx context.Context) {
	up := upstreamTTFBMs(ctx)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.UpstreamTTFBMs = up
		a.AttemptTTFBMs = vertex.TimingFromContext(ctx).AttemptTTFB().Milliseconds()
	})
	updateExpressLiveUsage(ctx)
}

// upstreamTTFBMs 计算自竞速开始至胜出尝试首字节的毫秒数；未采集到返回 0。
// 时序由 vertex 层在读到上游首个网络字节时写入 context（取胜出候选，非全候选最早）。
func upstreamTTFBMs(ctx context.Context) int64 {
	timing := vertex.TimingFromContext(ctx)
	if timing == nil {
		return 0
	}
	start := reqStartFromContext(ctx)
	if start.IsZero() {
		return 0
	}
	d := timing.UpstreamTTFB(start)
	if d <= 0 {
		return 0
	}
	return max(1, d.Milliseconds())
}

// recordUsageSimple 是流式/非流式端点共用的收尾入口，按端点语义推导回应形态。
// 流式端点在聚合模式下恒为聚合，否则为增量；非流式端点恒为单次。
func (h *handler) recordUsageSimple(ctx context.Context, resolved *transform.ResolvedModel,
	req *transform.GeminiRequest, success bool, statusCode int, errorReason string,
	promptTok, candTok, totalTok int, ttfb, output, total time.Duration,
	reqStreaming bool, streamMode transform.StreamMode, finishReason, integrity string) {
	h.recordUsageSimpleWithIntercept(ctx, resolved, req, success, statusCode, errorReason,
		promptTok, candTok, totalTok, ttfb, output, total, reqStreaming, streamMode, finishReason, integrity, false)
}

func (h *handler) recordUsageSimpleWithIntercept(ctx context.Context, resolved *transform.ResolvedModel,
	req *transform.GeminiRequest, success bool, statusCode int, errorReason string,
	promptTok, candTok, totalTok int, ttfb, output, total time.Duration,
	reqStreaming bool, streamMode transform.StreamMode, finishReason, integrity string, localIntercept bool) {
	h.recordUsageWithIntercept(ctx, resolved, req, success, statusCode, errorReason, promptTok, candTok, totalTok,
		ttfb, output, total, reqStreaming, ResponseModeOf(reqStreaming, streamMode), finishReason, integrity, localIntercept)
}

// recordLocalIntercept 记录已通过鉴权、但在发起上游尝试前被项目业务层拦截的请求（LocalIntercept=true, Success=false）。
func (h *handler) recordLocalIntercept(ctx context.Context, rawModel string, resolved *transform.ResolvedModel,
	req *transform.GeminiRequest, statusCode int, errorReason string, reqStreaming bool, apiProto string) {
	if !stats.Enabled() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if apiProto != "" && apiProtocolFromContext(ctx) == "" {
		ctx = withAPIProtocol(ctx, apiProto)
	}
	if vertex.RequestIDFromContext(ctx) == "" {
		ctx = context.WithValue(ctx, vertex.RequestIDKey{}, reqID24())
	}
	if resolved == nil {
		cleanModel := strings.TrimSpace(rawModel)
		if cleanModel != "" {
			resolved = transform.ResolveModel(cleanModel, h.effectiveCfg(ctx))
		} else {
			resolved = &transform.ResolvedModel{Family: transform.FamilyText}
		}
	}
	total := max(time.Duration(0), time.Since(reqStart(ctx)))
	streamMode := transform.StreamModeAggregate
	if reqStreaming {
		streamMode = transform.StreamModeTrue
	}
	h.recordUsageSimpleWithIntercept(ctx, resolved, req, false, statusCode, errorReason,
		0, 0, 0, total, 0, total, reqStreaming, streamMode, "", "", true)
}

// streamTimings 计算流式请求的客户端侧 TTFB、输出耗时与总耗时。
func streamTimings(start, firstWrite time.Time) (ttfb, output, total time.Duration) {
	total = time.Since(start)
	ttfb = total
	if !firstWrite.IsZero() {
		ttfb = max(0, firstWrite.Sub(start))
		output = max(0, total-ttfb)
	}
	return ttfb, output, total
}

// settleResponseTokens 为非流式或聚合响应结算最终 Token 计数：优先上游精确值，否则本地估算。
func settleResponseTokens(ctx context.Context, resp *transform.GeminiResponse, promptTok int) (prompt, cand, total int) {
	if p, c, t, ok := upstreamTokens(resp.UsageMetadata, ctx); ok {
		if p > 0 || isExpressUsage(ctx) {
			prompt = p
		} else {
			prompt = promptTok
		}
		cand = c
		if t > 0 {
			total = t
		} else {
			total = prompt + cand
		}
		return prompt, cand, total
	}
	cand = estimateResponseTokens(resp)
	return promptTok, cand, promptTok + cand
}

// settleStreamTokens 为真流式响应结算最终 Token 计数：上游 usageMetadata 优先覆盖本地累加估算。
func settleStreamTokens(ctx context.Context, lastUsage *transform.UsageMetadata, promptTok, candTok int) (prompt, cand, total int) {
	if p, c, t, ok := upstreamTokens(lastUsage, ctx); ok {
		if p > 0 || isExpressUsage(ctx) {
			prompt = p
		} else {
			prompt = promptTok
		}
		cand = c
		if t > 0 {
			total = t
		} else {
			total = prompt + cand
		}
		return prompt, cand, total
	}
	return promptTok, candTok, promptTok + candTok
}

// withBodyUseID 将请求体提取的用户标识写入 context（仅在非空时写入）。
func withBodyUseID(ctx context.Context, uid string) context.Context {
	if uid == "" {
		return ctx
	}
	return context.WithValue(ctx, reqBodyIDKey{}, uid)
}

// estimateResponseTokens 按响应内容部分本地估算输出 token 数。
func estimateResponseTokens(resp *transform.GeminiResponse) int {
	if resp == nil {
		return 0
	}
	total := 0
	for _, cand := range resp.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		total += vertex.EstimatePartsTokens(cand.Content.Parts)
	}
	return total
}

// upstreamTokens 提取上游返回的精确 token 计数；未提供有效计数时返回 ok=false，由调用方使用本地估算值。
func upstreamTokens(um *transform.UsageMetadata, contexts ...context.Context) (prompt, cand, total int, ok bool) {
	if len(contexts) > 0 {
		if reported, express := vertex.TimingFromContext(contexts[0]).WinnerUsage(); express {
			if reported != nil {
				um = reported
			}
			p, c, t := expressUsageTokens(um)
			return p, c, t, true
		}
	}
	if um == nil {
		return 0, 0, 0, false
	}
	p := um.PromptTokenCount
	c := um.CandidatesTokenCount
	t := um.TotalTokenCount
	if p == 0 && c == 0 && t == 0 {
		return 0, 0, 0, false
	}
	if t == 0 {
		t = p + c
	}
	return p, c, t, true
}

// reqStart 返回请求开始时刻；context 未注入时退回当前时刻。
func reqStart(ctx context.Context) time.Time {
	if s := reqStartFromContext(ctx); !s.IsZero() {
		return s
	}
	return time.Now()
}

// httpStatusFor 返回给定错误响应的 HTTP 状态码；0 视为 500。
func httpStatusFor(code int) int {
	if code == 0 {
		return http.StatusInternalServerError
	}
	return code
}

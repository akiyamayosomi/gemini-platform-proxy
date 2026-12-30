package api

import (
	"context"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

type reqAPIProtocolKey struct{}

func withAPIProtocol(ctx context.Context, protocol string) context.Context {
	return context.WithValue(ctx, reqAPIProtocolKey{}, protocol)
}

func apiProtocolFromContext(ctx context.Context) string {
	if ctx != nil {
		if v, ok := ctx.Value(reqAPIProtocolKey{}).(string); ok && v != "" {
			return v
		}
	}
	return "Gemini"
}

func hasSearchGrounding(resolved *transform.ResolvedModel, req *transform.GeminiRequest) bool {
	if resolved != nil && resolved.IsSearch {
		return true
	}
	if req == nil {
		return false
	}
	if req.GoogleSearchAlias {
		return true
	}
	for _, t := range req.Tools {
		if t.GoogleSearch != nil || t.GoogleSearchRetrieval != nil {
			return true
		}
	}
	return false
}

func resolveEffectiveQueueTimeoutSec(ctx context.Context, resolved *transform.ResolvedModel, cfg config.ConfigProvider, streaming bool) int {
	if !streaming || vertex.IsWithoutExpressQueueTimeout(ctx) {
		return -1
	}
	sec := 30
	if cfg != nil {
		sec = cfg.ExpressSettings().AttemptWaitTimeoutSeconds
	}
	if resolved != nil {
		if spec, _ := config.ResolveModelSpec(resolved.ActualModel); spec.ExpressAttemptWaitSec > 0 {
			sec = spec.ExpressAttemptWaitSec
		}
	}
	if override, ok := vertex.ExpressQueueTimeoutFrom(ctx); ok {
		sec = int(override / time.Second)
	}
	if sec < 0 {
		sec = 0
	}
	return sec
}

func resolveRequestOutboundMode(ctx context.Context, cfg config.ConfigProvider) string {
	if p := vertex.PublicRaceFrom(ctx); p != nil {
		if p.IsDirect() {
			return "直连"
		}
		return "代理池"
	}
	if cfg != nil && cfg.ExpressRaceSettings().Mode == "proxy" {
		return "代理池"
	}
	return "直连"
}

func (h *handler) initActiveReqExtras(ctx context.Context, reqID string, resolved *transform.ResolvedModel, streaming bool) {
	effCfg := h.effectiveCfg(ctx)
	apiProto := apiProtocolFromContext(ctx)
	prio := express.PriorityHeadersEnabled(ctx)
	family := "text"
	if resolved != nil {
		family = familyName(resolved.Family)
	}
	credCount := 0
	if p := vertex.PublicRaceFrom(ctx); p != nil {
		credCount = p.CredentialCount()
	} else if h.vc != nil {
		credCount = h.vc.ExpressRaceAccountCount()
	}
	outbound := resolveRequestOutboundMode(ctx, effCfg)
	nodeProto := ""
	if outbound == "直连" {
		nodeProto = "direct"
	}
	location := ""
	if effCfg != nil {
		location = effCfg.ExpressSettings().Location
	}
	if resolved != nil {
		if spec, _ := config.ResolveModelSpec(resolved.ActualModel); spec.GlobalEndpointOnly {
			location = "global"
		}
	}
	queueSec := resolveEffectiveQueueTimeoutSec(ctx, resolved, effCfg, streaming)
	search := resolved != nil && resolved.IsSearch
	takeover := config.IsTakeoverModeContext(ctx)
	clientIP := clientIPFromContext(ctx)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.Family = family
		a.APIProtocol = apiProto
		p := prio
		a.PriorityHeaders = &p
		a.SearchGrounding = search
		a.TakeoverMode = takeover
		a.QueueTimeoutSec = queueSec
		a.QueueTimeoutSet = true
		if clientIP != "" && a.ClientIP == "" {
			a.ClientIP = clientIP
		}
		if location != "" && a.ExpressLocation == "" {
			a.ExpressLocation = location
		}
		if credCount > 0 {
			a.CredentialCount = credCount
		}
		a.OutboundMode = outbound
		if nodeProto != "" && a.NodeProtocol == "" {
			a.NodeProtocol = nodeProto
		}
	})
}

// ResponseMode 表示客户端接收响应的方式。
type ResponseMode string

const (
	// ResponseIncrement 流式端点增量交付：客户端逐帧收到 SSE。
	ResponseIncrement ResponseMode = "增量"
	// ResponseAggregate 流式端点聚合交付：完整生成后以单个 SSE 帧返回。
	ResponseAggregate ResponseMode = "聚合"
	// ResponseSingle 非流式端点：客户端收到单个完整 JSON。
	ResponseSingle ResponseMode = "单次"
)

// ResolveStreamMode 返回流式请求实际采用的交付模式。
func ResolveStreamMode(resolved *transform.ResolvedModel) transform.StreamMode {
	if resolved == nil || resolved.Strategy == nil {
		return transform.StreamModeAggregate
	}
	if resolved.IsFake {
		return transform.StreamModeAggregate
	}
	return resolved.Strategy.FamilyStreamMode()
}

// ResolveStreamModeForContext 结合非流式强转覆盖标记返回实际流模式。
func ResolveStreamModeForContext(ctx context.Context, resolved *transform.ResolvedModel) transform.StreamMode {
	if forced, ok := forcedStreamModeFrom(ctx); ok {
		return forced
	}
	return ResolveStreamMode(resolved)
}

// ResponseModeOf 根据是否为流式端点及流模式推导客户端响应形态。
func ResponseModeOf(reqStreaming bool, mode transform.StreamMode) ResponseMode {
	if !reqStreaming {
		return ResponseSingle
	}
	if mode == transform.StreamModeAggregate {
		return ResponseAggregate
	}
	return ResponseIncrement
}

// writeReqTrace 把追踪三元组写入 stats 在途请求快照。
func (h *handler) writeReqTrace(reqID string, resolved *transform.ResolvedModel,
	req *transform.GeminiRequest, mode ResponseMode) {
	rawModel := ""
	family := ""
	if resolved != nil {
		rawModel = resolved.RawModel
		family = familyName(resolved.Family)
	}
	anti := AntiTruncateEnabled(resolved, req)
	search := hasSearchGrounding(resolved, req)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		adjusted := req != nil && !req.Unadjusted
		a.RequestAdjusted = &adjusted
		a.RawModel = rawModel
		if family != "" {
			a.Family = family
		}
		a.ResponseMode = string(mode)
		a.AntiTruncate = anti
		a.SearchGrounding = search
	})
}

// CaptureFinishReason 从完整响应中提取首候选的原始 finishReason，供统计记录使用。
func CaptureFinishReason(_ string, resp *transform.GeminiResponse) string {
	return firstCandidateFinishReason(resp)
}

// AntiTruncateEnabled 判断非流式请求是否走流式收集路径。
func AntiTruncateEnabled(resolved *transform.ResolvedModel, req *transform.GeminiRequest) bool {
	if resolved == nil {
		return false
	}
	return resolved.IsAntiTruncate || (req != nil && req.ForcedToolName != "")
}

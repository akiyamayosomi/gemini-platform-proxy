package vertex

import (
	"context"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func (c *VertexAIClient) CompleteChat(ctx context.Context, model string, req *transform.GeminiRequest, strategy transform.ModelStrategy) (*transform.GeminiResponse, error) {
	if strategy == nil {
		strategy = transform.SharedModelFamilyRouter().For(config.ResolveModelName(model))
	}
	uri := c.expressRaceURI(ctx)
	if uri == "" {
		if c.cfg != nil && c.cfg.PersonalGatewayEnabled() && len(c.expressRaceAccounts()) == 0 {
			return nil, NewUnavailableError(errNoExpressRaceAccounts.Error(), errNoExpressRaceAccounts)
		}
		return nil, NewUnavailableError("未配置可用的项目凭据，请在管理控制台添加项目 ID 与 API Key", nil)
	}
	resp, err := RunRace(ctx, c.nodePool(), c.cfg, uri, func(runCtx context.Context) (*transform.GeminiResponse, error) {
		return c.expressRaceComplete(runCtx, model, req, strategy)
	},
		WithWinningCheck(func(resp *transform.GeminiResponse) bool {
			return candidateFinishTyped(resp) == "STOP" && strategy.IsValidResponse(resp)
		}),
		WithLatencyLabel[*transform.GeminiResponse]("总耗时"),
	)
	if err != nil {
		return nil, NormalizeError(err)
	}
	return resp, nil
}

// firstNonNilCandidateTyped 取首个非 nil 候选。typed 解码路径与 collectChunks
// 均会过滤 nil，但在热路径中保持防御，与 transform.firstCandidateTyped 一致。
func firstNonNilCandidateTyped(resp *transform.GeminiResponse) *transform.Candidate {
	if resp == nil {
		return nil
	}
	for _, c := range resp.Candidates {
		if c != nil {
			return c
		}
	}
	return nil
}

func candidateFinishTyped(resp *transform.GeminiResponse) string {
	c := firstNonNilCandidateTyped(resp)
	if c == nil {
		return ""
	}
	return c.FinishReason
}

package api

import (
	"context"
	"encoding/json"
	"math"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func expressUsageTokens(u *transform.UsageMetadata) (prompt, output, total int) {
	if u == nil {
		return 0, 0, 0
	}
	prompt, output, total = max(0, u.PromptTokenCount), max(0, u.CandidatesTokenCount), max(0, u.TotalTokenCount)
	if total == 0 {
		total = prompt + output + max(0, u.ThoughtsTokenCount) + max(0, u.ToolUsePromptTokenCount)
	}
	return
}

// applyExpressAccounting 记录 Express 请求的精确用量与费用明细；上游未返回用量时标记为 unavailable。
func applyExpressAccounting(rec *db.UsageRecord, cfg config.ConfigProvider, u *transform.UsageMetadata) {
	rec.Channel, rec.UsageSource = "express", "unavailable"
	rec.PromptTokens, rec.CandidatesTokens, rec.TotalTokens = expressUsageTokens(u)
	if !u.Reported() {
		return
	}
	rec.UsageSource = "upstream"
	rec.CachedTokens, rec.ThoughtTokens, rec.ToolInputTokens = max(0, u.CachedContentTokenCount), max(0, u.ThoughtsTokenCount), max(0, u.ToolUsePromptTokenCount)
	if data, err := json.Marshal(u); err == nil {
		rec.UsageMetadata = string(data)
	}
	if u.PromptTokenCount < 0 || u.CandidatesTokenCount < 0 || u.CachedContentTokenCount < 0 || u.CachedContentTokenCount > u.PromptTokenCount || u.ThoughtsTokenCount < 0 || u.ToolUsePromptTokenCount < 0 {
		return
	}
	for _, price := range config.ModelPrices(cfg) {
		if price.Model != rec.Model {
			continue
		}
		if price.InputPerMillion == nil && price.OutputPerMillion == nil && price.CachedInputPerMillion == nil {
			return
		}
		knownTotal := rec.PromptTokens + rec.CandidatesTokens + rec.ThoughtTokens + rec.ToolInputTokens
		if u.TotalTokenCount != 0 && u.TotalTokenCount != knownTotal {
			return
		}
		input := rec.PromptTokens - rec.CachedTokens + rec.ToolInputTokens
		output := rec.CandidatesTokens + rec.ThoughtTokens
		charge := func(tokens int, rate *float64) (float64, bool) {
			if tokens == 0 {
				return 0, true
			}
			if rate == nil || *rate < 0 || math.IsNaN(*rate) || math.IsInf(*rate, 0) {
				return 0, false
			}
			amount := float64(tokens) / 1_000_000 * *rate
			return amount, !math.IsInf(amount, 0) && !math.IsNaN(amount)
		}
		inputCost, knownInput := charge(input, price.InputPerMillion)
		outputCost, knownOutput := charge(output, price.OutputPerMillion)
		cacheCost, knownCache := charge(rec.CachedTokens, price.CachedInputPerMillion)
		if !knownInput || !knownOutput || !knownCache {
			return
		}
		total := inputCost + outputCost + cacheCost
		if math.IsInf(total, 0) || math.IsNaN(total) {
			return
		}
		rec.CostUSD = &total
		rate := config.Exchange(cfg).USDToCNY
		if rate != nil && *rate > 0 && !math.IsInf(*rate, 0) && !math.IsNaN(*rate) {
			converted := total * *rate
			if !math.IsInf(converted, 0) && !math.IsNaN(converted) {
				rateSnapshot := *rate
				rec.ExchangeRate = &rateSnapshot
				rec.CostCNY = &converted
			}
		}
		details, _ := json.Marshal(map[string]any{"currency": "USD", "price": price, "input_tokens": input, "output_including_thoughts": output, "cached_tokens": rec.CachedTokens, "input_usd": inputCost, "output_usd": outputCost, "cache_usd": cacheCost, "total_usd": total, "exchange_rate": rec.ExchangeRate, "total_cny": rec.CostCNY})
		rec.CostDetails = string(details)
		return
	}
}

func isExpressUsage(ctx context.Context) bool {
	_, ok := vertex.TimingFromContext(ctx).WinnerUsage()
	return ok
}

// updateExpressLiveUsage 在收到上游用量帧时刷新在途请求的实时 token 统计。
func updateExpressLiveUsage(ctx context.Context) {
	u, express := vertex.TimingFromContext(ctx).WinnerUsage()
	if !express {
		return
	}
	p, c, total := expressUsageTokens(u)
	reqID := vertex.RequestIDFromContext(ctx)
	stats.UpdateReq(reqID, func(a *stats.ActiveRequest) {
		a.PromptTok, a.CandTok, a.TotalTok = p, c, total
		a.Channel, a.UsageSource = "express", "unavailable"
		if u.Reported() {
			a.UsageSource = "upstream"
			a.CachedTokens, a.ThoughtTokens, a.ToolInputTokens = max(0, u.CachedContentTokenCount), max(0, u.ThoughtsTokenCount), max(0, u.ToolUsePromptTokenCount)
		}
	})
}

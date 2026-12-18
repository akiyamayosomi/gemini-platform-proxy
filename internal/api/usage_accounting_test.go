package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func TestModelPriceAndManualRateSettingsPersistAndRejectedWriteCannotMutateCache(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }, func(c *config.AppConfig) {
		c.AdminPassword = "test-admin-pw"
		c.USDToCNY = priceNumber(7)
		c.ModelPrices = []config.ModelPrice{{Model: "model", InputPerMillion: priceNumber(1)}}
	})
	cookie := adminLogin(t, fx.server.URL)
	bad := map[string]any{"settings": map[string]any{"usd_to_cny": 9, "model_prices": []map[string]any{{"model": "model", "input_per_million": 8}}, "express_race_mode": "invalid"}}
	resp := adminRequest(t, fx.server.URL, "/settings", cookie, bad)
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatal("expected rejected incomplete Express configuration", resp.StatusCode)
	}
	if cfg := config.Load(); cfg.USDToCNY == nil || *cfg.USDToCNY != 7 || *cfg.ModelPrices[0].InputPerMillion != 1 {
		t.Fatal("rejected write changed cached price/rate", cfg.USDToCNY, cfg.ModelPrices)
	}
	good := map[string]any{"settings": map[string]any{"usd_to_cny": 7.2, "model_prices": []map[string]any{{"model": "model", "input_per_million": 0, "output_per_million": 2.5}}, "exchange_rate_auto_update": true, "exchange_rate_source": "forged"}}
	resp = adminRequest(t, fx.server.URL, "/settings", cookie, good)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	cfg := config.Load()
	if cfg.USDToCNY == nil || *cfg.USDToCNY != 7.2 || cfg.ExchangeRateSource != "manual" || !cfg.ExchangeRateAutoUpdate || *cfg.ModelPrices[0].InputPerMillion != 0 || cfg.ModelPrices[0].CachedInputPerMillion != nil {
		t.Fatal("settings lost nullable rates or accepted forged metadata", cfg.ModelPrices, cfg.USDToCNY, cfg.ExchangeRateSource)
	}
}

func priceNumber(v float64) *float64 { return &v }
func testPriceConfig() config.AppConfig {
	cfg := config.DefaultConfig()
	cfg.USDToCNY = priceNumber(7)
	cfg.ModelPrices = []config.ModelPrice{{Model: "model", InputPerMillion: priceNumber(2), OutputPerMillion: priceNumber(10), CachedInputPerMillion: priceNumber(.5)}}
	return cfg
}
func reportedUsage(t *testing.T) *transform.UsageMetadata {
	t.Helper()
	var u transform.UsageMetadata
	if err := json.Unmarshal([]byte(`{"promptTokenCount":1000,"candidatesTokenCount":100,"cachedContentTokenCount":400,"thoughtsTokenCount":200,"toolUsePromptTokenCount":50,"totalTokenCount":1350,"cacheTokensDetails":[{"modality":"TEXT","tokenCount":400}],"trafficType":"ON_DEMAND","futureCounter":42}`), &u); err != nil {
		t.Fatal(err)
	}
	return &u
}
func TestExpressPriceAvoidsCacheDoubleChargeAndIncludesThoughtsAndTools(t *testing.T) {
	record := db.UsageRecord{Model: "model", PromptTokens: 999999, CandidatesTokens: 999999}
	applyExpressAccounting(&record, config.StaticProvider(testPriceConfig()), reportedUsage(t))
	if record.PromptTokens != 1000 || record.CandidatesTokens != 100 || record.TotalTokens != 1350 || record.CachedTokens != 400 || record.ThoughtTokens != 200 || record.ToolInputTokens != 50 {
		t.Fatalf("wrong upstream counters: %+v", record)
	}
	if record.CostUSD == nil || math.Abs(*record.CostUSD-.0045) > 1e-12 || record.CostCNY == nil || math.Abs(*record.CostCNY-.0315) > 1e-12 {
		t.Fatalf("wrong charge or conversion: %+v", record)
	}
	if !strings.Contains(record.UsageMetadata, `"futureCounter":42`) || !strings.Contains(record.CostDetails, `"input_tokens":650`) {
		t.Fatal(record.UsageMetadata, record.CostDetails)
	}
}
func TestExpressPriceUnknownIsNotZeroAndUnusedRatesNeedNotBeFilled(t *testing.T) {
	for _, kind := range []string{"no_usage", "empty_usage", "no_model", "blank_prices", "missing_cache", "missing_output", "unknown_tokens", "no_fx", "free", "unused_cache"} {
		t.Run(kind, func(t *testing.T) {
			cfg := testPriceConfig()
			u := reportedUsage(t)
			switch kind {
			case "no_usage":
				u = nil
			case "empty_usage":
				u = &transform.UsageMetadata{}
			case "no_model":
				cfg.ModelPrices = nil
			case "blank_prices":
				cfg.ModelPrices = []config.ModelPrice{{Model: "model"}}
			case "missing_cache":
				cfg.ModelPrices[0].CachedInputPerMillion = nil
			case "missing_output":
				cfg.ModelPrices[0].OutputPerMillion = nil
			case "unknown_tokens":
				u.TotalTokenCount++
			case "no_fx":
				cfg.USDToCNY = nil
			case "free":
				cfg.ModelPrices[0].InputPerMillion = priceNumber(0)
				cfg.ModelPrices[0].OutputPerMillion = priceNumber(0)
				cfg.ModelPrices[0].CachedInputPerMillion = priceNumber(0)
			case "unused_cache":
				u.CachedContentTokenCount = 0
				cfg.ModelPrices[0].CachedInputPerMillion = nil
			}
			rec := db.UsageRecord{Model: "model"}
			applyExpressAccounting(&rec, config.StaticProvider(cfg), u)
			known := kind == "no_fx" || kind == "free" || kind == "unused_cache"
			if (rec.CostUSD != nil) != known {
				t.Fatal(kind, rec.CostUSD)
			}
			if kind == "free" && (*rec.CostUSD != 0 || rec.CostCNY == nil || *rec.CostCNY != 0) {
				t.Fatal("explicit free price lost")
			}
			if kind == "no_fx" && rec.CostCNY != nil {
				t.Fatal("invented exchange rate")
			}
		})
	}
}
func TestExpressMissingUsageNeverFallsBackToAnonymousEstimate(t *testing.T) {
	request, candidate := vertex.NewUpstreamTiming(), vertex.NewUpstreamTiming()
	candidate.ObserveExpressUsage(nil)
	candidate.MarkFirstByte(time.Now().UnixNano())
	request.MarkWinner(candidate)
	ctx := vertex.WithUpstreamTiming(context.Background(), request)
	if p, c, total, ok := upstreamTokens(nil, ctx); !ok || p != 0 || c != 0 || total != 0 {
		t.Fatal(p, c, total, ok)
	}
	if _, _, _, ok := upstreamTokens(nil, context.Background()); ok {
		t.Fatal("changed anonymous missing-usage behavior")
	}
	candidate.ObserveExpressUsage(reportedUsage(t))
	if p, c, total, ok := upstreamTokens(nil, ctx); !ok || p != 1000 || c != 100 || total != 1350 {
		t.Fatal(p, c, total, ok)
	}
}

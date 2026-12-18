package api

import (
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestPrepareForcedToolUsesDefaultSettingsOnlyForAntiTruncatePrefix(t *testing.T) {
	cfg := config.DefaultConfig()
	h := handler{cfg: config.StaticProvider(cfg)}

	// 1. 裸模型不注入合成工具
	bareReq := &transform.GeminiRequest{}
	bareResolved := transform.ResolveModel("gemini-4-argon", h.cfg)
	h.prepareForcedTool(bareResolved, bareReq)
	if bareReq.ForcedToolName != "" {
		t.Fatalf("bare model should not receive synthetic forced tool, got %q", bareReq.ForcedToolName)
	}

	// 2. 抗截断- 前缀自动使用 DefaultForcedToolSettings 注入合成工具
	antiReq := &transform.GeminiRequest{}
	antiResolved := transform.ResolveModel("抗截断-gemini-4-argon", h.cfg)
	h.prepareForcedTool(antiResolved, antiReq)
	if antiReq.ForcedToolSettings == nil || !strings.HasPrefix(antiReq.ForcedToolName, config.DefaultForcedToolName) || len(antiReq.ForcedToolName) != len(config.DefaultForcedToolName)+config.ForcedToolRandomSuffixLength {
		t.Fatalf("unexpected anti-truncate forced tool setup: name=%q settings=%+v", antiReq.ForcedToolName, antiReq.ForcedToolSettings)
	}
}

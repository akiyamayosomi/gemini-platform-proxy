package config

import (
	"encoding/json"
	"testing"
	"time"
)

func TestExpressExitDispatchPolicyDefaultsAndNormalization(t *testing.T) {
	def := DefaultExpressSettings()
	if def.ExitExplorationIntervalVal() != DefaultExpressExitExplorationInterval ||
		def.ExitSuccessWindowHoursVal() != DefaultExpressExitSuccessWindowHours ||
		def.ExitSuccessWindowDuration() != 168*time.Hour ||
		!def.ExitAllowBorrowCoolingVal() {
		t.Fatalf("unexpected default express exit dispatch policy: %+v", def)
	}
	r2, r3 := def.ExitRankThresholds()
	if r2 != DefaultExpressExitRank2Threshold || r3 != DefaultExpressExitRank3Threshold {
		t.Fatalf("default rank thresholds = (%d, %d), want (%d, %d)", r2, r3, DefaultExpressExitRank2Threshold, DefaultExpressExitRank3Threshold)
	}

	// 探索间隔：0 允许（关闭探索），负数回退默认，大于 1000 钳位 1000。
	if got := (ExpressSettings{ExitExplorationInterval: IntPtr(0)}).ExitExplorationIntervalVal(); got != 0 {
		t.Fatalf("exploration interval 0 should stay 0, got %d", got)
	}
	if got := (ExpressSettings{ExitExplorationInterval: IntPtr(-3)}).ExitExplorationIntervalVal(); got != DefaultExpressExitExplorationInterval {
		t.Fatalf("negative exploration interval should fall back to default, got %d", got)
	}
	if got := (ExpressSettings{ExitExplorationInterval: IntPtr(2500)}).ExitExplorationIntervalVal(); got != 1000 {
		t.Fatalf("oversized exploration interval should clamp to 1000, got %d", got)
	}

	// 成功窗口：1..720，<1 回退 168，>720 钳位 720。
	if got := (ExpressSettings{ExitSuccessWindowHours: IntPtr(0)}).ExitSuccessWindowHoursVal(); got != DefaultExpressExitSuccessWindowHours {
		t.Fatalf("zero window hours should fall back to default, got %d", got)
	}
	if got := (ExpressSettings{ExitSuccessWindowHours: IntPtr(24)}).ExitSuccessWindowDuration(); got != 24*time.Hour {
		t.Fatalf("24h window duration = %v, want 24h", got)
	}
	if got := (ExpressSettings{ExitSuccessWindowHours: IntPtr(999)}).ExitSuccessWindowHoursVal(); got != 720 {
		t.Fatalf("oversized window hours should clamp to 720, got %d", got)
	}

	// 晋升门槛：rank2 1..1000，rank3 rank2..10000，始终保证 rank3 >= rank2。
	if g2, g3 := (ExpressSettings{ExitRank2Threshold: IntPtr(20)}).ExitRankThresholds(); g2 != 20 || g3 != 20 {
		t.Fatalf("rank2=20 with nil rank3 = (%d, %d), want (20, 20)", g2, g3)
	}
	if g2, g3 := (ExpressSettings{ExitRank2Threshold: IntPtr(8), ExitRank3Threshold: IntPtr(4)}).ExitRankThresholds(); g2 != 8 || g3 != 8 {
		t.Fatalf("rank3 < rank2 should lift to rank2, got (%d, %d)", g2, g3)
	}
	if g2, g3 := (ExpressSettings{ExitRank2Threshold: IntPtr(2000), ExitRank3Threshold: IntPtr(50000)}).ExitRankThresholds(); g2 != 1000 || g3 != 10000 {
		t.Fatalf("oversized rank thresholds should clamp to (1000, 10000), got (%d, %d)", g2, g3)
	}

	// 允许借用冷却节点：nil 默认 true，false 保持 false。
	if !(ExpressSettings{}).ExitAllowBorrowCoolingVal() {
		t.Fatal("nil ExitAllowBorrowCooling should default to true")
	}
	if (ExpressSettings{ExitAllowBorrowCooling: BoolPtr(false)}).ExitAllowBorrowCoolingVal() {
		t.Fatal("explicit false ExitAllowBorrowCooling should stay false")
	}

	// NormalizeExpressSettings 统一归一化并写入指针。
	norm := NormalizeExpressSettings(ExpressSettings{
		ExitExplorationInterval: IntPtr(0),
		ExitSuccessWindowHours:  IntPtr(900),
		ExitRank2Threshold:      IntPtr(15),
		ExitRank3Threshold:      IntPtr(5),
		ExitAllowBorrowCooling:  BoolPtr(false),
	})
	if norm.ExitExplorationInterval == nil || *norm.ExitExplorationInterval != 0 ||
		norm.ExitSuccessWindowHours == nil || *norm.ExitSuccessWindowHours != 720 ||
		norm.ExitRank2Threshold == nil || *norm.ExitRank2Threshold != 15 ||
		norm.ExitRank3Threshold == nil || *norm.ExitRank3Threshold != 15 ||
		norm.ExitAllowBorrowCooling == nil || *norm.ExitAllowBorrowCooling {
		t.Fatalf("NormalizeExpressSettings unexpected result: %+v", norm)
	}
}

func TestPublicService_StatusSuccessRateIncludeCanceled(t *testing.T) {
	// 默认开启（含未开启公开服务及 nil provider）。
	if !StaticProvider(DefaultConfig()).PublicService().StatusSuccessRateIncludeCanceled {
		t.Fatal("DefaultConfig should enable status_success_rate_include_canceled by default")
	}
	if !PublicServiceOf(nil).StatusSuccessRateIncludeCanceled {
		t.Fatal("PublicServiceOf(nil) should default status_success_rate_include_canceled to true")
	}
	if !StaticProvider(AppConfig{}).PublicService().StatusSuccessRateIncludeCanceled {
		t.Fatal("zero AppConfig should default status_success_rate_include_canceled to true")
	}

	// 显式关闭时无论 public_service.enabled 是否开启均保持 false，且 JSON 正确导出。
	offDisabled := StaticProvider(AppConfig{
		PublicService: PublicServiceSettings{
			Enabled:                          BoolPtr(false),
			StatusSuccessRateIncludeCanceled: BoolPtr(false),
		},
	}).PublicService()
	if offDisabled.StatusSuccessRateIncludeCanceled {
		t.Fatal("explicit false should be preserved when public_service is disabled")
	}
	offEnabled := StaticProvider(AppConfig{
		PublicService: PublicServiceSettings{
			Enabled:                          BoolPtr(true),
			StatusSuccessRateIncludeCanceled: BoolPtr(false),
		},
	}).PublicService()
	if offEnabled.StatusSuccessRateIncludeCanceled {
		t.Fatal("explicit false should be preserved when public_service is enabled")
	}
	b, err := json.Marshal(offEnabled)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["status_success_rate_include_canceled"].(bool); !ok || v {
		t.Fatalf("expected status_success_rate_include_canceled=false in JSON, got %s", string(b))
	}
}

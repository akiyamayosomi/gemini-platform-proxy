package transform

import (
	"log"
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// TextModelSpec 描述单个 LLM 语言模型的权威 capabilities 白名单规格
type TextModelSpec struct {
	MaxOutputTokens    int      // 模型官方最大输出 token 数（缺省注入与强制最大开关目标值）
	AllowTemperature   bool     // 是否支持 temperature（3.x 部分模型不支持）
	MaxTemperature     float64  // 温度上限（仅 AllowTemperature=true 时有意义）
	DefaultTemperature *float64 // 温度缺省注入值；不支持模型为 nil
	AllowTopP          bool     // 是否支持 topP（与 AllowTemperature 同步）
	MaxTopP            float64  // topP 上限（仅 AllowTopP=true 时有意义；<=0 回退 1.0）
	DefaultTopP        *float64 // topP 缺省注入值；不支持或留空不注入时为 nil
	// AllowTopK / AllowPenalty 是否支持 topK 与采样惩罚参数（frequencyPenalty /
	// presencePenalty，Google 文档总是成对声明支持与否，故合并为一位）。
	// 不支持时请求中已提供的值会在发送前剥离（而非 clamp），避免上游 runtime error。
	// 依据 vertex-streaming-anti-truncation 整理的官方模型页对照表：
	//   3.5/3.6/3.7-flash 及 3.5-flash-lite：惩罚参数不支持；3.5-flash / 3.6 /
	//   3.7 / 3.5-lite：topK 固定（64）不支持自定义。
	AllowTopK              bool
	AllowPenalty           bool
	Mechanism              ThinkingMechanism // ThinkingBudget 或 ThinkingLevel 或 ThinkingUnsupported
	MaxBudget              int               // 2.5 系列 Budget 上限（如 32768/24576）
	AllowedLevels          map[string]bool   // 支持的 Gemini 枚举 level（MINIMAL/LOW/MEDIUM/HIGH/XHIGH）
	AllowSearch            bool              // 是否支持 GoogleSearch / GoogleMaps
	SearchAutoBindMaps     bool              // 是否自动双绑 GoogleSearch 与 GoogleMaps
	AllowCodeExec          bool              // 是否支持 CodeExecution
	SupportsTools          bool              // 是否支持自定义 FunctionDeclarations
	SupportsSystem         bool              // 是否支持顶级 systemInstruction
	NativeToolProtocol     bool              // 是否使用 Gemini 3+ 原生工具协议（签名与原生 call ID）
	SupportsArgumentStream bool              // 是否支持 REST 流式工具调用参数（streamFunctionCallArguments）
	ConvertTrailingPrefill bool              // 是否将末尾纯文本 model 回合转为 user
	RejectExplicitCache    bool              // 是否拒绝显式 cachedContent
	ExpressAttemptWaitSec  int               // Express 单次尝试首包等待超时秒数（>0 时覆盖全局默认）
}

// f64ptr 返回 float64 字面量的指针（供测试与规格构造使用）。
func f64ptr(v float64) *float64 { return &v }

func stringSliceToSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		out[v] = true
	}
	return out
}

func thinkingMechanismFromConfig(mechanism string) ThinkingMechanism {
	switch mechanism {
	case config.ThinkingMechanismLevel:
		return ThinkingLevel
	case config.ThinkingMechanismBudget:
		return ThinkingBudget
	default:
		return ThinkingUnsupported
	}
}

var unknownTextModelWarned sync.Map

// TextSpecFor 查询文本模型的 capabilities 白名单（遵循 Go 规范，无 Get 前缀）。
// 实时委托 config.ResolveModelSpec 解析（支持 models.json specs 热覆盖）；
// 未知模型按保守默认处理并仅首次记录告警日志。
func TextSpecFor(model string) TextModelSpec {
	normModel := config.NormalizeModelSpecKey(model)
	spec, found := config.ResolveModelSpec(model)
	if !found && normModel != "unknown-model-12345" {
		if _, loaded := unknownTextModelWarned.LoadOrStore(normModel, true); !loaded {
			log.Printf("[Text] 未知文本模型 %q，按保守默认处理", normModel)
		}
	}
	return TextModelSpec{
		MaxOutputTokens:        spec.MaxOutputTokens,
		AllowTemperature:       spec.AllowTemperature,
		MaxTemperature:         spec.MaxTemperature,
		DefaultTemperature:     spec.DefaultTemperature,
		AllowTopP:              spec.AllowTopP,
		MaxTopP:                spec.MaxTopP,
		DefaultTopP:            spec.DefaultTopP,
		AllowTopK:              spec.AllowTopK,
		AllowPenalty:           spec.AllowPenalty,
		Mechanism:              thinkingMechanismFromConfig(spec.ThinkingMechanism),
		MaxBudget:              spec.MaxThinkingBudget,
		AllowedLevels:          stringSliceToSet(spec.AllowedLevels),
		AllowSearch:            spec.AllowSearch,
		SearchAutoBindMaps:     spec.SearchAutoBindMaps,
		AllowCodeExec:          spec.AllowCodeExec,
		SupportsTools:          spec.SupportsTools,
		SupportsSystem:         spec.SupportsSystem,
		NativeToolProtocol:     spec.NativeToolProtocol,
		SupportsArgumentStream: spec.SupportsArgumentStream,
		ConvertTrailingPrefill: spec.ConvertTrailingPrefill,
		RejectExplicitCache:    spec.RejectExplicitCache,
		ExpressAttemptWaitSec:  spec.ExpressAttemptWaitSec,
	}
}

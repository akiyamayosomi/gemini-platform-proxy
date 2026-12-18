package transform

import (
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// ModelStrategy 是单个模型家族的载荷增强与响应断言策略：
// 每个家族独占实施自己上行与下行两端的家族特化逻辑，结构上杜绝跨家族污染。
type ModelStrategy interface {
	// ── 上行请求侧 ──
	// Family 返回家族枚举。
	Family() ModelFamily
	// Enhance 按家族注入 imageConfig / responseModalities / thinkingConfig 等。
	Enhance(req *GeminiRequest, cfg config.ConfigProvider)
	// Validate 校验请求：禁止图载荷含不准许的 thinking、禁止语音载荷含 tools 等。
	Validate(req *GeminiRequest) error
	// Prepare 在通过校验后做出口前的家族特化数据清洗与整理。
	Prepare(req *GeminiRequest)

	// ── 传输模式管控与上行 REST 载荷构建 ──
	// FamilyStreamMode 返回家族支持的流式传输模式。
	FamilyStreamMode() StreamMode
	// BuildRESTRequest 独立构建家族特化的上行 Vertex REST 请求载荷。
	BuildRESTRequest(model string, req *GeminiRequest, cfg config.ConfigProvider) *GeminiRequest

	// ── 下行响应侧 ──
	// IsValidChunk 判定单个流式分片是否包含该模型家族的有效内容或安全拦截标记。
	IsValidChunk(chunk *GeminiChunk) bool

	// IsValidResponse 判定非流式完整响应是否包含该模型家族的有效交付内容或安全拦截标记。
	IsValidResponse(resp *GeminiResponse) bool
}

// FamilyFor 按权威模型规格归一模型家族。
//
// 优先采用 models.json 自定义 specs 与内置规格表中的 Family；
// 未登记模型按名称推断（TTS → 音频；image/imagen → 图像；其余文本）。
func FamilyFor(model string) ModelFamily {
	spec, _ := config.ResolveModelSpec(model)
	switch spec.Family {
	case config.ModelFamilyAudio:
		return FamilyAudio
	case config.ModelFamilyImage:
		return FamilyImage
	default:
		return FamilyText
	}
}

// ModelFamilyRouter 是汇聚点的家族路由表：按实际模型名取出对应策略。
type ModelFamilyRouter struct{}

// NewModelFamilyRouter 装配路由表（策略按模型动态构造以携带 model 上下文）。
func NewModelFamilyRouter() *ModelFamilyRouter {
	return &ModelFamilyRouter{}
}

// sharedRouter 是进程级路由表单例的惰性初始化钩子（路由表无状态，可安全共享）。
var sharedRouter = sync.OnceValue(NewModelFamilyRouter) //nolint:gochecknoglobals

// SharedModelFamilyRouter 返回进程级共享路由表单例（零分配、消除逐请求构造）。
func SharedModelFamilyRouter() *ModelFamilyRouter {
	return sharedRouter()
}

// For 按模型名取策略（未知模型按文本家族处理）。
func (r *ModelFamilyRouter) For(model string) ModelStrategy {
	switch FamilyFor(model) {
	case FamilyImage:
		return &ImageStrategy{model: model}
	case FamilyAudio:
		return &AudioStrategy{model: model}
	default:
		return &TextStrategy{model: model}
	}
}

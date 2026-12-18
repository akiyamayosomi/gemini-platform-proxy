package transform

import (
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// StreamMode 标识模型家族支持的流式传输模式。
type StreamMode string

const (
	StreamModeTrue      StreamMode = "true_stream"      // 原生真流式 (Text 家族)
	StreamModeAggregate StreamMode = "aggregate_stream" // 聚合单包 SSE (Image 家族降级保护)
	StreamModeForbidden StreamMode = "forbidden"        // 禁用流式 / Unary 专用 (Audio 家族)
)

// ResolvedModel 存储 ModelResolver 解析后的模型元数据与家族策略绑定。
type ResolvedModel struct {
	RawModel              string        // 原始请求模型名 (例: "models/gemini-4-argon-抗截断与搜索")
	ActualModel           string        // 剥离归一后的 Gemini 真正模型名 (例: "gemini-4-argon")
	IsFake                bool          // 是否带有 -假流式 修饰（客户端流式、代理聚合成单帧返回）
	IsAntiTruncate        bool          // 是否带有 -抗截断 修饰（文本家族生效）
	IsSearch              bool          // 是否带有 -搜索 修饰（注入 Google 原生搜索接地）
	RequestedAntiTruncate bool          // 原始模型名是否显式携带了抗截断修饰（供请求边界 400 校验）
	Family                ModelFamily   // FamilyText / FamilyImage / FamilyAudio
	Strategy              ModelStrategy // 绑定的家族策略
}

// trimGeminiPathPrefix 清理 GCP 规范前缀 (models/ 与 publishers/*/models/)，不区分大小写。
func trimGeminiPathPrefix(model string) string {
	m := strings.TrimSpace(model)
	lower := strings.ToLower(m)
	if strings.HasPrefix(lower, "models/") {
		return m[len("models/"):]
	}
	if idx := strings.Index(lower, "/models/"); idx != -1 {
		return m[idx+len("/models/"):]
	}
	return m
}

// stripPrefix 从前缀列表中剥离命中的首个前缀。
func stripPrefix(model string, prefixes []string) (string, bool) {
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(model, p) {
			if rest := model[len(p):]; strings.TrimSpace(rest) != "" {
				return rest, true
			}
		}
	}
	return model, false
}

func stripNonEmptySuffix(model, suffix string) (string, bool) {
	if suffix == "" {
		return model, false
	}
	if rest, ok := strings.CutSuffix(model, suffix); ok && strings.TrimSpace(rest) != "" {
		return rest, true
	}
	return model, false
}

// stripModelVariants 循环剥离模型名称上的变体后缀（`-假流式`、`-抗截断`、`-搜索`、`-抗截断与搜索`、`-search`）及可识别变体前缀。
func stripModelVariants(model string, fakePrefixes, antiTruncatePrefixes []string) (base string, isFake, isAnti, isSearch bool) {
	m := model
	for {
		changed := false
		if s, ok := stripNonEmptySuffix(m, config.VariantSuffixAntiTruncateSearch); ok {
			m, isAnti, isSearch, changed = s, true, true, true
			continue
		}
		if s, ok := stripNonEmptySuffix(m, config.VariantSuffixAntiTruncate); ok {
			m, isAnti, changed = s, true, true
			continue
		}
		if s, ok := stripNonEmptySuffix(m, config.VariantSuffixFakeStream); ok {
			m, isFake, changed = s, true, true
			continue
		}
		if s, ok := stripNonEmptySuffix(m, config.VariantSuffixSearch); ok {
			m, isSearch, changed = s, true, true
			continue
		}
		if s, ok := stripNonEmptySuffix(m, config.LegacyVariantSuffixSearch); ok {
			m, isSearch, changed = s, true, true
			continue
		}
		if !isFake {
			if s, ok := stripPrefix(m, fakePrefixes); ok {
				m, isFake, changed = s, true, true
			}
		}
		if !isAnti {
			if s, ok := stripPrefix(m, antiTruncatePrefixes); ok {
				m, isAnti, changed = s, true, true
			}
		}
		if !changed {
			return m, isFake, isAnti, isSearch
		}
	}
}

// ResolveModel 解析模型名称，剥离资源路径前缀与变体修饰符，映射别名并绑定对应模型家族策略。
func ResolveModel(rawModel string, cfg config.ConfigProvider) *ResolvedModel {
	m := trimGeminiPathPrefix(rawModel)

	var isFake, isAnti, isSearch bool
	if cfg != nil {
		m, isFake, isAnti, isSearch = stripModelVariants(m, cfg.FakePrefixes(), cfg.AntiTruncatePrefixes())
		m = cfg.ResolveModelName(m)
	} else {
		m, isFake, isAnti, isSearch = stripModelVariants(m, config.FakePrefixes(), config.AntiTruncatePrefixes())
		m = config.ResolveModelName(m)
	}

	requestedAnti := isAnti
	family := FamilyFor(m)
	// 假流式与抗截断修饰仅对文本家族有意义：图像家族本就降级为聚合流，音频家族为 unary。
	if family != FamilyText {
		isFake = false
		isAnti = false
	}
	router := SharedModelFamilyRouter()
	strategy := router.For(m)

	return &ResolvedModel{
		RawModel:              rawModel,
		ActualModel:           m,
		IsFake:                isFake,
		IsAntiTruncate:        isAnti,
		IsSearch:              isSearch,
		RequestedAntiTruncate: requestedAnti,
		Family:                family,
		Strategy:              strategy,
	}
}

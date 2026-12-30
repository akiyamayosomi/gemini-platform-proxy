// 本文件负责加载和保存 models.json 中的模型列表、别名映射与自定义规格。
package config

import (
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// 模型变体后缀常量。
const (
	VariantSuffixFakeStream         = "-假流式"
	VariantSuffixAntiTruncate       = "-抗截断"
	VariantSuffixSearch             = "-搜索"
	VariantSuffixAntiTruncateSearch = "-抗截断与搜索"
	LegacyVariantSuffixSearch       = "-search"
)

//nolint:gochecknoglobals // Read-only prefix list
var fakePrefixes = []string{"假非流-"}

//nolint:gochecknoglobals // Read-only prefix list
var antiTruncatePrefixes = []string{"抗截断-"}

// FakePrefixes 返回假流式变体的可识别前缀列表。
func FakePrefixes() []string { return fakePrefixes }

// AntiTruncatePrefixes 返回抗截断变体的可识别前缀列表。
func AntiTruncatePrefixes() []string { return antiTruncatePrefixes }

//nolint:gochecknoglobals // Read-only default list
var defaultModels = []string{
	"gemini-2.5-flash-lite", "gemini-2.5-flash", "gemini-2.5-pro",
	"gemini-3-flash-preview", "gemini-3.1-flash-lite", "gemini-3.1-pro-preview",
	"gemini-3.5-flash-lite", "gemini-3.5-flash", "gemini-3.6-flash",
	"gemini-3.7-flash", "gemini-3.8-flash",
	"gemini-4-argon", "gemini-4-carbon", "gemini-4-hydrogen", "gemini-4-neon", "gemini-helium",
	"gemini-2.5-flash-image", "gemini-3-pro-image",
	"gemini-3.1-flash-lite-image", "gemini-3.1-flash-image",
	"gemini-nano-banana-2.1", "gemini-nano-banana-3",
}

//nolint:gochecknoglobals // Read-only default map
var defaultAliasMap = map[string]string{
	"NanoBanana":      "gemini-2.5-flash-image",
	"NanoBanana2":     "gemini-3.1-flash-image",
	"NanoBanana2Lite": "gemini-3.1-flash-lite-image",
	"NanoBanana2.1":   "gemini-nano-banana-2.1",
	"NanoBananaPro":   "gemini-3-pro-image",
	"NanoBanana3":     "gemini-nano-banana-3",
}

// VariantSwitches 控制四类功能后缀变体模型的全局开关；字段为 nil 时默认开启。
type VariantSwitches struct {
	FakeStream         *bool `json:"fake_stream,omitempty"`
	AntiTruncate       *bool `json:"anti_truncate,omitempty"`
	Search             *bool `json:"search,omitempty"`
	AntiTruncateSearch *bool `json:"anti_truncate_search,omitempty"`
}

// EffectiveVariantSwitches 表示归一化后的四类功能后缀开关状态。
type EffectiveVariantSwitches struct {
	FakeStream         bool `json:"fake_stream"`
	AntiTruncate       bool `json:"anti_truncate"`
	Search             bool `json:"search"`
	AntiTruncateSearch bool `json:"anti_truncate_search"`
}

func resolveVariantSwitches(vs *VariantSwitches) EffectiveVariantSwitches {
	if vs == nil {
		return EffectiveVariantSwitches{
			FakeStream:         true,
			AntiTruncate:       true,
			Search:             true,
			AntiTruncateSearch: true,
		}
	}
	return EffectiveVariantSwitches{
		FakeStream:         boolOr(vs.FakeStream, true),
		AntiTruncate:       boolOr(vs.AntiTruncate, true),
		Search:             boolOr(vs.Search, true),
		AntiTruncateSearch: boolOr(vs.AntiTruncateSearch, true),
	}
}

func cloneVariantSwitches(vs *VariantSwitches) *VariantSwitches {
	if vs == nil {
		return nil
	}
	eff := resolveVariantSwitches(vs)
	return &VariantSwitches{
		FakeStream:         BoolPtr(eff.FakeStream),
		AntiTruncate:       BoolPtr(eff.AntiTruncate),
		Search:             BoolPtr(eff.Search),
		AntiTruncateSearch: BoolPtr(eff.AntiTruncateSearch),
	}
}

type modelsFile struct { //nolint:govet
	Models          []string             `json:"models"`
	AliasMap        map[string]string    `json:"alias_map"`
	Specs           map[string]ModelSpec `json:"specs,omitempty"`
	VariantSwitches *VariantSwitches     `json:"variant_switches,omitempty"`
}

var (
	//nolint:gochecknoglobals // Global model cache
	modelsMu sync.Mutex
	//nolint:gochecknoglobals // Global model cache
	cachedModels *modelsFile
	//nolint:gochecknoglobals // Global model cache
	modelsCacheTime time.Time
)

// InvalidateModelsCache 清空 models.json 内存缓存。
func InvalidateModelsCache() {
	modelsMu.Lock()
	defer modelsMu.Unlock()
	cachedModels = nil
	modelsCacheTime = time.Time{}
}

func modelsPath() string {
	if p := os.Getenv("GPP_MODELS"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "config", "models.json")
		if _, errStat := os.Stat(p); errStat == nil { //nolint:govet
			return p
		}
	}
	return filepath.Join("config", "models.json")
}

// normalizeLoadedSpecs 校验并规范化自定义模型规格，忽略无效项并记录日志。
func normalizeLoadedSpecs(raw map[string]ModelSpec) map[string]ModelSpec {
	out := make(map[string]ModelSpec, len(raw))
	if len(raw) == 0 {
		return out
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, rawKey := range keys {
		normKey := NormalizeModelSpecKey(rawKey)
		if normKey == "" {
			log.Printf("[Config] models.json 忽略空模型名的自定义规格 %q", rawKey)
			continue
		}
		normSpec, err := ValidateAndNormalizeModelSpec(raw[rawKey])
		if err != nil {
			log.Printf("[Config] models.json 忽略无效自定义规格 %q: %v", rawKey, err)
			continue
		}
		out[normKey] = normSpec
	}
	return out
}

// normalizeLoadedAliasMap 去除别名中的空白字符，并为每个目标模型保留字典序最靠前的唯一别名。
func normalizeLoadedAliasMap(raw map[string]string) map[string]string {
	out := make(map[string]string, len(raw))
	if len(raw) == 0 {
		return out
	}
	type pair struct {
		alias  string
		target string
	}
	candidates := make([]pair, 0, len(raw))
	for rawAlias, rawTarget := range raw {
		cleanAlias := strings.Join(strings.Fields(rawAlias), "")
		target := strings.TrimSpace(rawTarget)
		if cleanAlias == "" || target == "" || cleanAlias == target {
			continue
		}
		candidates = append(candidates, pair{alias: cleanAlias, target: target})
	}
	slices.SortFunc(candidates, func(a, b pair) int {
		if a.alias != b.alias {
			return strings.Compare(a.alias, b.alias)
		}
		return strings.Compare(a.target, b.target)
	})
	usedTargets := make(map[string]bool, len(candidates))
	usedAliases := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		if usedAliases[c.alias] || usedTargets[c.target] {
			continue
		}
		usedAliases[c.alias] = true
		usedTargets[c.target] = true
		out[c.alias] = c.target
	}
	return out
}

// loadModelsFile 读取并缓存 models.json（60 秒有效）；缺失或损坏时使用内置默认值。
func loadModelsFile() *modelsFile {
	modelsMu.Lock()
	defer modelsMu.Unlock()

	if cachedModels != nil && time.Since(modelsCacheTime) < cacheTTL {
		return cachedModels
	}

	mf := &modelsFile{
		Models:   defaultModels,
		AliasMap: maps.Clone(defaultAliasMap),
		Specs:    map[string]ModelSpec{},
	}
	if data, err := os.ReadFile(modelsPath()); err == nil {
		var parsed modelsFile
		if errUnm := json.Unmarshal(data, &parsed); errUnm != nil { //nolint:govet
			log.Printf("[Config] 解析 models.json 失败: %v", errUnm)
		} else {
			if len(parsed.Models) > 0 {
				mf.Models = parsed.Models
				mf.AliasMap = normalizeLoadedAliasMap(parsed.AliasMap)
				log.Printf("[Config] 已加载 models.json（模型数: %d）", len(mf.Models))
			}
			if len(parsed.Specs) > 0 {
				mf.Specs = normalizeLoadedSpecs(parsed.Specs)
			}
			if parsed.VariantSwitches != nil {
				mf.VariantSwitches = cloneVariantSwitches(parsed.VariantSwitches)
			}
		}
	} else if !os.IsNotExist(err) {
		log.Printf("[Config] 读取 models.json 失败: %v", err)
	}
	cachedModels = mf
	modelsCacheTime = time.Now()
	return mf
}

// CurrentVariantSwitches 返回当前生效的四类功能后缀模型开关。
func CurrentVariantSwitches() EffectiveVariantSwitches {
	return resolveVariantSwitches(loadModelsFile().VariantSwitches)
}

// BaseModels 返回基础模型列表（不含变体后缀）。
func BaseModels() []string {
	return slices.Clone(loadModelsFile().Models)
}

// AliasMap 返回模型别名映射副本。
func AliasMap() map[string]string {
	return maps.Clone(loadModelsFile().AliasMap)
}

func customModelFamily(model string) (string, bool) {
	key := NormalizeModelSpecKey(model)
	if key == "" {
		return "", false
	}
	mf := loadModelsFile()
	if spec, ok := mf.Specs[key]; ok && spec.Family != "" {
		return spec.Family, true
	}
	return "", false
}

// isTextModelName 判断是否为文本模型；若自定义规格指定了 Family，优先按自定义规格判断。
func isTextModelName(model string) bool {
	if fam, ok := customModelFamily(model); ok {
		return fam == ModelFamilyText
	}
	lower := strings.ToLower(strings.TrimSpace(model))
	return !IsImageModelName(lower) && !strings.Contains(lower, "tts")
}

// IsImageModelName 判断是否为图像生成模型；若自定义规格指定了 Family，优先按自定义规格判断。
func IsImageModelName(model string) bool {
	if fam, ok := customModelFamily(model); ok {
		return fam == ModelFamilyImage
	}
	key := NormalizeModelSpecKey(model)
	return strings.Contains(key, "image") || strings.HasPrefix(key, "gemini-nano-banana")
}

// PreferredAliasByTarget 构建目标模型 ID 到唯一对外别名的映射。
func PreferredAliasByTarget(aliasMap map[string]string) map[string]string {
	preferred := make(map[string]string, len(aliasMap))
	for alias, id := range aliasMap {
		if alias == "" || alias == id || id == "" {
			continue
		}
		current := preferred[id]
		if current == "" || len(alias) < len(current) || (len(alias) == len(current) && alias < current) {
			preferred[id] = alias
		}
	}
	return preferred
}

// ModelsWithVariants 返回启用请求调整时的完整模型列表（含后缀变体）。
func ModelsWithVariants() []string {
	return ModelsWithVariantsFor(true)
}

// ModelsWithVariantsFor 按模型能力与请求调整开关生成模型列表及对应的 `-假流式`、`-抗截断`、`-搜索`、`-抗截断与搜索` 后缀变体。
func ModelsWithVariantsFor(adjust bool) []string {
	mf := loadModelsFile()
	switches := resolveVariantSwitches(mf.VariantSwitches)
	preferred := PreferredAliasByTarget(mf.AliasMap)
	result := make([]string, 0, len(mf.Models)*5)
	seen := make(map[string]bool, len(mf.Models))
	for _, id := range mf.Models {
		if mapped := mf.AliasMap[id]; mapped != "" {
			id = mapped
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		baseName := preferred[id]
		if baseName == "" {
			baseName = id
		}
		spec, _ := ResolveModelSpec(id)
		isText := isTextModelName(id)
		isAudio := spec.Family == ModelFamilyAudio

		result = append(result, baseName)
		if isText && switches.FakeStream {
			result = append(result, baseName+VariantSuffixFakeStream)
		}
		if adjust {
			if switches.AntiTruncate && isText && spec.SupportsTools {
				result = append(result, baseName+VariantSuffixAntiTruncate)
			}
			if switches.Search && !isAudio && spec.AllowSearch {
				result = append(result, baseName+VariantSuffixSearch)
			}
			if switches.AntiTruncateSearch && isText && spec.SupportsTools && spec.AllowSearch {
				result = append(result, baseName+VariantSuffixAntiTruncateSearch)
			}
		}
	}
	return result
}

// ResolveModelName 将别名解析为真实模型 ID，未命中时原样返回。
func ResolveModelName(model string) string {
	if real, ok := loadModelsFile().AliasMap[model]; ok {
		return real
	}
	return model
}

func readExistingSpecs(path string) map[string]ModelSpec {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var parsed modelsFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil
	}
	if len(parsed.Specs) == 0 {
		return nil
	}
	clean := normalizeLoadedSpecs(parsed.Specs)
	if len(clean) == 0 {
		return nil
	}
	return clean
}

func readExistingVariantSwitches(path string) *VariantSwitches {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var parsed modelsFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil
	}
	return cloneVariantSwitches(parsed.VariantSwitches)
}

// WriteModels 保存模型列表与别名映射，保留磁盘已有的自定义规格并清空缓存。
func WriteModels(models []string, aliasMap map[string]string) error {
	return WriteModelsFull(models, aliasMap, nil, nil)
}

// WriteModelsWithSpecs 保存模型列表、别名映射与自定义规格并清空缓存；specs 为 nil 时保留磁盘已有规格。
func WriteModelsWithSpecs(models []string, aliasMap map[string]string, specs map[string]ModelSpec) error {
	return WriteModelsFull(models, aliasMap, specs, nil)
}

// WriteModelsFull 保存模型列表、别名映射、自定义规格与后缀模型开关并清空缓存；nil 参数保留磁盘已有配置。
func WriteModelsFull(models []string, aliasMap map[string]string, specs map[string]ModelSpec, variantSwitches *VariantSwitches) error {
	cleanAlias := normalizeLoadedAliasMap(aliasMap)
	path := modelsPath()
	var cleanSpecs map[string]ModelSpec
	if specs == nil {
		cleanSpecs = readExistingSpecs(path)
	} else if len(specs) > 0 {
		cleanSpecs = make(map[string]ModelSpec, len(specs))
		keys := make([]string, 0, len(specs))
		for k := range specs {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, rawKey := range keys {
			normKey := NormalizeModelSpecKey(rawKey)
			if normKey == "" {
				return fmt.Errorf("模型规格包含空模型名 %q", rawKey)
			}
			normSpec, err := ValidateAndNormalizeModelSpec(specs[rawKey])
			if err != nil {
				return fmt.Errorf("模型 %s 的规格配置无效: %w", normKey, err)
			}
			cleanSpecs[normKey] = normSpec
		}
	}
	var cleanSwitches *VariantSwitches
	if variantSwitches == nil {
		cleanSwitches = readExistingVariantSwitches(path)
	} else {
		cleanSwitches = cloneVariantSwitches(variantSwitches)
	}
	if err := writeJSONFile(path, modelsFile{
		Models:          models,
		AliasMap:        cleanAlias,
		Specs:           cleanSpecs,
		VariantSwitches: cleanSwitches,
	}); err != nil {
		return err
	}
	InvalidateModelsCache()
	return nil
}

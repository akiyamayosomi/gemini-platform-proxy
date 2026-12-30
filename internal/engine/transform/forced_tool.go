package transform

import (
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
)

// ForcedToolNamePrefix 是合成工具名称的默认前缀。
const ForcedToolNamePrefix = config.DefaultForcedToolName

// forcedContentKey 是合成工具的入参字段名，也是回程解包取正文的字段。
const forcedContentKey = "content"

// forcedToolNameAttempts limits collision retries for the random suffix.
const forcedToolNameAttempts = 100

// forcedControlText 生成追加在对话尾部的控制指令正文。
func forcedControlText(name string) string {
	return "请只通过工具 " + name + " 回复：把你需要对用户说的全部内容完整放进它的 content 参数，" +
		"不要在工具调用之外输出任何文字。"
}

// CollectToolNames 收集请求中已声明的全部函数名，供合成工具名避让。
func CollectToolNames(tools []Tool) map[string]bool {
	names := map[string]bool{}
	for _, t := range tools {
		for _, d := range t.FunctionDeclarations {
			if n := strings.TrimSpace(d.Name); n != "" {
				names[n] = true
			}
		}
	}
	return names
}

// GenerateForcedToolName 按配置生成与客户端现有工具不重名的合成工具名称。
func GenerateForcedToolName(existing map[string]bool, configured ...config.ForcedToolSettings) (string, error) {
	settings := config.DefaultForcedToolSettings()
	if len(configured) > 0 {
		settings = configured[0]
	}
	if err := config.ValidateForcedToolSettings(settings); err != nil {
		return "", err
	}
	if !settings.RandomSuffix {
		if existing[settings.Name] {
			return "", fmt.Errorf("configured forced tool name %q conflicts with a client tool", settings.Name)
		}
		return settings.Name, nil
	}
	for range forcedToolNameAttempts {
		b := make([]byte, config.ForcedToolRandomSuffixLength/2)
		if _, err := cryptorand.Read(b); err != nil {
			return "", fmt.Errorf("generate forced tool name: %w", err)
		}
		name := settings.Name + hex.EncodeToString(b)
		if !existing[name] {
			return name, nil
		}
	}
	return "", fmt.Errorf("generate forced tool name: exhausted %d attempts", forcedToolNameAttempts)
}

// IsForcedToolName 判断名称是否带有默认合成工具前缀。
func IsForcedToolName(name string) bool {
	return strings.HasPrefix(name, ForcedToolNamePrefix)
}

// BuildForcedTool 构造合成工具声明。
// parameters 保持标准 JSON Schema 形态，REST 注入路径将其移入 ParametersJSONSchema
// 原样透传给上游（或经 prepareTools → toTransportSchema 规范化为 REST properties 对象）。
func BuildForcedTool(name string) Tool {
	return Tool{FunctionDeclarations: []FunctionDeclaration{{
		Name:        name,
		Description: config.DefaultForcedToolDescription,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				forcedContentKey: map[string]any{"type": "string"},
			},
			"required": []string{forcedContentKey},
		},
	}}}
}

// BuildControlMessage 构造追加在对话尾部的控制指令回合（user 角色）。
func BuildControlMessage(name string) Content {
	return BuildControlMessageFor(name, false)
}

func BuildControlMessageFor(name string, continuation bool) Content {
	text := forcedControlText(name)
	if continuation {
		text = "请通过工具 " + name + " 的 content 参数仅返回从原文结尾继续追加的新内容。不要重复、改写或重新开始已有内容，保持原文语言、格式和未完成的句子；不要添加续写标签或说明。"
	}
	return Content{Role: "user", Parts: []Part{{Text: text}}}
}

func BuildConfiguredControlMessage(name string, continuation bool, settings config.ForcedToolSettings) (Content, bool) {
	if !settings.PromptEnabled || strings.TrimSpace(settings.Prompt) == "" {
		return Content{}, false
	}
	// Preserve the existing continuation wording for the built-in template.
	// A custom template is used as entered for both normal and continuation requests.
	if continuation && settings.Prompt == config.DefaultForcedToolPrompt {
		return BuildControlMessageFor(name, true), true
	}
	text := strings.ReplaceAll(settings.Prompt, "{{tool_name}}", name)
	return Content{Role: "user", Parts: []Part{{Text: text}}}, true
}

// ForcedToolConfig 构造强制调用配置。
//
// 刻意不填 allowedFunctionNames：mode=ANY 的语义是"必须调用某个已声明函数"，
// 客户端无自带工具时合成工具是唯一候选，即已锁定；填该字段依赖上游支持，未验证前不引入。
func ForcedToolConfig() *ToolConfig {
	return &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "ANY"}}
}

// ForcedValidatedToolConfig 构造同场携带内置工具（如 GoogleSearch / GoogleMaps）与抗截断合成工具时的工具配置。
// 遵循 Google 官方组合工具规范使用 VALIDATED：既允许模型先执行联网搜索接地，又严格校验工具调用 Schema。
func ForcedValidatedToolConfig() *ToolConfig {
	return &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "VALIDATED"}}
}

// ForcedModeForAntiTruncate 是 -抗截断 / -抗截断与搜索 变体的强制工具判定。
//
// 内置 GoogleSearch / GoogleMaps 允许与抗截断合成工具同场共存（通过 VALIDATED 模式协同）；
// 仅当模型不支持工具、含其他不兼容内置工具、非纯文本结构化输出、客户端强制指定命名函数或显式 mode=NONE 时关闭。
func ForcedModeForAntiTruncate(model string, req *GeminiRequest) string {
	if req == nil {
		return config.ForcedModeOff
	}
	if !TextSpecFor(model).SupportsTools {
		return config.ForcedModeOff
	}
	if hasIncompatibleBuiltinTool(req.Tools) || !forcedTextTransportCompatible(req) {
		return config.ForcedModeOff
	}
	if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil &&
		strings.EqualFold(strings.TrimSpace(req.ToolConfig.FunctionCallingConfig.Mode), "NONE") {
		return config.ForcedModeOff
	}
	return config.ForcedModeRequired
}

func ForcedToolSkipReason(model string, req *GeminiRequest) string {
	if !TextSpecFor(model).SupportsTools {
		return "unsupported_model"
	}
	if hasIncompatibleBuiltinTool(req.Tools) {
		return "builtin_tools"
	}
	if gc := req.GenerationConfig; gc != nil && (gc.ResponseSchema != nil || (gc.ResponseMimeType != "" && gc.ResponseMimeType != "text/plain")) {
		return "structured_output"
	}
	if tc := req.ToolConfig; tc != nil && tc.FunctionCallingConfig != nil {
		if strings.EqualFold(tc.FunctionCallingConfig.Mode, "NONE") {
			return "explicit_none"
		}
		if len(tc.FunctionCallingConfig.AllowedFunctionNames) > 0 {
			return "named_function"
		}
	}
	return "model_filter"
}

// forcedTextTransportCompatible 判断请求是否未指定非纯文本结构化输出或固定客户端函数名。
func forcedTextTransportCompatible(req *GeminiRequest) bool {
	if gc := req.GenerationConfig; gc != nil {
		mime := strings.ToLower(strings.TrimSpace(gc.ResponseMimeType))
		if gc.ResponseSchema != nil || (mime != "" && mime != "text/plain") {
			return false
		}
	}
	if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil && len(req.ToolConfig.FunctionCallingConfig.AllowedFunctionNames) > 0 {
		return false
	}
	return true
}

// HasBuiltinTool 判定工具列表中是否含任意谷歌原生/托管内置工具（包含 GoogleSearch / GoogleMaps / MCPTool 等）。
func HasBuiltinTool(tools []Tool) bool {
	return hasBuiltinTool(tools)
}

// HasExternalTool 判定工具列表中是否含任意外部注入函数声明（functionDeclarations）。
func HasExternalTool(tools []Tool) bool {
	for _, t := range tools {
		if len(t.FunctionDeclarations) > 0 {
			return true
		}
	}
	return false
}

// StripBuiltinTools 移除工具列表中的所有谷歌原生/托管内置工具，仅保留外部 functionDeclarations。
func StripBuiltinTools(tools []Tool) []Tool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		if len(t.FunctionDeclarations) == 0 {
			continue
		}
		out = append(out, Tool{FunctionDeclarations: t.FunctionDeclarations})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// StripExternalTools 移除工具列表中的所有外部 functionDeclarations，保留谷歌原生/托管内置工具。
func StripExternalTools(tools []Tool) []Tool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		cp := t
		cp.FunctionDeclarations = nil
		if !IsToolEmpty(cp) {
			out = append(out, cp)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// StripSearchAndMapsTools 移除工具列表中的 googleSearch 与 googleMaps（保留其它工具）。
func StripSearchAndMapsTools(tools []Tool) []Tool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]Tool, 0, len(tools))
	for _, t := range tools {
		cp := t
		cp.GoogleSearch = nil
		cp.GoogleMaps = nil
		if !IsToolEmpty(cp) {
			out = append(out, cp)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ClearFunctionCallingConfig 移除请求中的 toolConfig.functionCallingConfig；若无 retrievalConfig 则清空整个 toolConfig。
func ClearFunctionCallingConfig(req *GeminiRequest) {
	if req == nil || req.ToolConfig == nil {
		return
	}
	if req.ToolConfig.RetrievalConfig == nil {
		req.ToolConfig = nil
		return
	}
	cp := *req.ToolConfig
	cp.FunctionCallingConfig = nil
	req.ToolConfig = &cp
}

// ClearRetrievalConfig 移除请求中的 toolConfig.retrievalConfig；若无 functionCallingConfig 则清空整个 toolConfig。
func ClearRetrievalConfig(req *GeminiRequest) {
	if req == nil || req.ToolConfig == nil {
		return
	}
	if req.ToolConfig.FunctionCallingConfig == nil {
		req.ToolConfig = nil
		return
	}
	cp := *req.ToolConfig
	cp.RetrievalConfig = nil
	req.ToolConfig = &cp
}

// HasAntiTruncateOtherTools 判定抗截断模型请求中是否存在「其它工具」：
//   - 对 -抗截断（isSearchVariant=false）：客户端传入任意非空工具均为「其它工具」；
//   - 对 -抗截断与搜索（isSearchVariant=true）：除 googleSearch 之外的任何工具均为「其它工具」。
func HasAntiTruncateOtherTools(req *GeminiRequest, isSearchVariant bool) bool {
	if req == nil {
		return false
	}
	if !isSearchVariant {
		return len(FilterEmptyTools(req.Tools)) > 0
	}
	for _, t := range req.Tools {
		other := t
		other.GoogleSearch = nil
		if !IsToolEmpty(other) {
			return true
		}
	}
	return false
}

// ApplyAntiTruncateOtherToolsPolicy 在抗截断注入与 preparePublicSearch 之前处理「其它工具」：
//   - coexist：保持原样，返回 skipInject=false, err=nil；
//   - skip_inject：存在其它工具时返回 skipInject=true, err=nil（不删工具，-抗截断与搜索 后续仍由 preparePublicSearch 报搜索冲突）；
//   - strip_other：移除「其它工具」及冲突的 toolConfig（-抗截断 清空全部客户端工具；-抗截断与搜索 仅保留 googleSearch），返回 skipInject=false, err=nil；
//   - error：存在其它工具时直接返回明确中文错误，拒绝继续请求。
func ApplyAntiTruncateOtherToolsPolicy(req *GeminiRequest, isSearchVariant bool, policy string) (skipInject bool, err error) {
	if req == nil || req.Unadjusted {
		return false, nil
	}
	hasOther := HasAntiTruncateOtherTools(req, isSearchVariant)
	switch config.NormalizeAntiTruncateOtherToolsPolicy(policy) {
	case config.AntiTruncateOtherToolsError:
		if hasOther {
			return false, fmt.Errorf("当前请求使用了抗截断模型且包含其它工具，已按策略拒绝，请移除其它工具或切换普通模型")
		}
		return false, nil
	case config.AntiTruncateOtherToolsSkipInject:
		return hasOther, nil
	case config.AntiTruncateOtherToolsStripOther:
		if !isSearchVariant {
			if hasOther {
				req.Tools = nil
				req.ToolConfig = nil
			}
			return false, nil
		}
		// -抗截断与搜索：仅保留 googleSearch，剥离其它工具及与搜索冲突的 toolConfig。
		if hasOther || (req.ToolConfig != nil && (req.ToolConfig.FunctionCallingConfig != nil || req.ToolConfig.RetrievalConfig != nil)) {
			var kept []Tool
			for _, t := range req.Tools {
				if t.GoogleSearch != nil {
					kept = append(kept, Tool{GoogleSearch: t.GoogleSearch})
				}
			}
			req.Tools = kept
			req.ToolConfig = nil
		}
		return false, nil
	default:
		return false, nil
	}
}

// ApplyMixedToolsPolicy 在抗截断工具处理完成后的最终上行工具列表中判定并执行混合工具策略：
// 同时存在谷歌原生/托管工具与外部注入工具（含客户端 functionDeclarations 与抗截断合成工具）时：
//   - disable_stream_args：允许共存，确保 streamFunctionCallArguments = false；
//   - error：返回 400 Invalid Argument 错误；
//   - strip_builtin：移除所有谷歌原生/托管工具（并清除 GoogleSearchAlias，若仅剩抗截断工具可恢复流式工具参数）；
//   - strip_external：移除所有外部 functionDeclarations 与冲突的 functionCallingConfig；
//     若抗截断合成工具也因此被移除，同步清除 ForcedToolName/ForcedToolMode/ForcedToolSettings，不追加提示词也不触发回程解包。
func ApplyMixedToolsPolicy(req *GeminiRequest, policy string) error {
	if req == nil || req.Unadjusted {
		return nil
	}
	hasBuiltin := HasBuiltinTool(req.Tools)
	hasExternal := HasExternalTool(req.Tools) || req.ForcedToolName != ""
	if !(hasBuiltin && hasExternal) {
		return nil
	}
	switch config.NormalizeMixedToolsPolicy(policy) {
	case config.MixedToolsError:
		return fmt.Errorf("当前请求同时包含 Google 原生工具与外部函数工具，已按混合工具策略拒绝，请仅保留一类工具或调整策略")
	case config.MixedToolsStripBuiltin:
		req.Tools = StripBuiltinTools(req.Tools)
		req.GoogleSearchAlias = false
		ClearRetrievalConfig(req)
		return nil
	case config.MixedToolsStripExternal:
		req.Tools = StripExternalTools(req.Tools)
		ClearFunctionCallingConfig(req)
		if req.ForcedToolName != "" {
			req.ForcedToolName = ""
			req.ForcedToolMode = ""
			req.ForcedToolSettings = nil
			if req.ToolAudit != nil {
				req.ToolAudit.Enabled = false
				req.ToolAudit.SkipReason = "mixed_tools_strip_external"
			}
		}
		return nil
	default: // disable_stream_args
		if req.ToolConfig != nil && req.ToolConfig.FunctionCallingConfig != nil {
			cp := *req.ToolConfig
			fcc := *req.ToolConfig.FunctionCallingConfig
			fcc.StreamFunctionCallArguments = false
			cp.FunctionCallingConfig = &fcc
			req.ToolConfig = &cp
		}
		return nil
	}
}

// hasBuiltinTool 判定请求是否含任意内置工具标记（包含 GoogleSearch / GoogleMaps）。
func hasBuiltinTool(tools []Tool) bool {
	for _, t := range tools {
		if t.GoogleSearch != nil || t.GoogleSearchRetrieval != nil || t.GoogleMaps != nil ||
			t.CodeExecution != nil || t.Retrieval != nil || t.URLContext != nil ||
			t.ComputerUse != nil || t.MCPTool != nil || t.FileSearch != nil {
			return true
		}
	}
	return false
}

// hasIncompatibleBuiltinTool 判定是否含有与抗截断合成工具流式解包互斥的内置工具
// （GoogleSearch 与 GoogleMaps 支持通过 VALIDATED 模式同场组合，不在此列）。
func hasIncompatibleBuiltinTool(tools []Tool) bool {
	for _, t := range tools {
		if t.GoogleSearchRetrieval != nil || t.CodeExecution != nil || t.Retrieval != nil ||
			t.URLContext != nil || t.ComputerUse != nil || t.MCPTool != nil || t.FileSearch != nil {
			return true
		}
	}
	return false
}

// ---- 回程解包 ----

// forcedContentRegex 在 JSON 整段解析失败时提取 "content" 字段的首个字符串字面量。
//
//nolint:gochecknoglobals // Read-only compiled regex
var forcedContentRegex = regexp.MustCompile(`(?s)"content"\s*:\s*"((?:[^"\\]|\\.)*)"`)

var bareControlEscaper = strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`)

// forcedArgsText 把 functionCall.args 归一为待解析文本。
// 对象/数组/标量一律 JSON 序列化；字符串直接使用（其内容可能是被围栏包裹或截断的 JSON）。
func forcedArgsText(args any) string {
	switch a := args.(type) {
	case nil:
		return ""
	case string:
		return a
	default:
		b, err := jsonx.Marshal(a)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// extractForcedContent 从合成工具的 args 原文中取回答正文。
// 优先结构化解析（content 为 string 直取，非 string 则 JSON 序列化）；
// 失败则退化为正则扫描 content 的字符串字面量，并以 JSON 反转义还原。
func extractForcedContent(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err == nil {
		if v, ok := obj[forcedContentKey]; ok {
			switch s := v.(type) {
			case string:
				return s, true
			case nil:
				return "", false
			default:
				if b, err := jsonx.Marshal(s); err == nil {
					return string(b), true
				}
			}
		}
	}
	m := forcedContentRegex.FindStringSubmatch(raw)
	if m == nil {
		return "", false
	}
	var s string
	// 用 JSON 反转义而非 strconv.Unquote：JSON 允许 \/ 等 Go 字面量不接受的转义。
	if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &s); err == nil {
		return s, true
	}
	if err := json.Unmarshal([]byte(`"`+bareControlEscaper.Replace(m[1])+`"`), &s); err == nil {
		return s, true
	}
	return m[1], true
}

// isPlainTextPart 判断 part 是否为非思考的纯文本分片。
func isPlainTextPart(p Part) bool {
	return p.Text != "" && !p.Thought &&
		p.FunctionCall == nil && p.FunctionResponse == nil &&
		p.InlineData == nil && p.FileData == nil &&
		p.ExecutableCode == nil && p.CodeExecutionResult == nil
}

type forcedArgsEntry struct {
	text   string
	native bool
}

// forcedSplit 是一次 parts 拆解的结果。
type forcedSplit struct {
	kept  []Part // 保留部分；首个合成调用的位置留空占位（下标 slot）
	slot  int    // 首个合成调用在 kept 中的占位下标；found 为 false 时无意义
	plain string // 收集到的普通文本（按原顺序拼接）
	// argsTexts 是本帧内各合成调用的 args 原文，按出现顺序；
	// 交由 forcedArgsAccumulator 按"快照覆盖 / 分片拼接"规则合并。
	argsTexts   []string
	argsEntries []forcedArgsEntry
	found       bool
	plainFirst  bool
}

// forcedArgsAccumulator 累积合成工具调用的 args 文本：完整快照对象覆盖前值，分片文本与原生增量片段按序追加。
type forcedArgsAccumulator struct {
	buf      strings.Builder
	snapshot bool
	borrowed string // complete snapshots already have owned immutable storage
}

// Add 追加一段非原生 args 原文，返回累积后的完整原文。
func (a *forcedArgsAccumulator) Add(next string) string {
	return a.AddFragment(next, false)
}

// AddFragment 按是否源自原生参数流追加一段 args 原文，返回累积后的完整原文。
func (a *forcedArgsAccumulator) AddFragment(next string, native bool) string {
	a.snapshot = false
	if next == "" {
		return a.Text()
	}
	hasExisting := a.buf.Len() > 0 || a.borrowed != ""
	a.snapshot = !native && isForcedSnapshotObject(next, hasExisting)
	if a.snapshot {
		a.buf.Reset()
		a.borrowed = next
		return next
	}
	if a.borrowed != "" {
		a.buf.WriteString(a.borrowed)
		a.borrowed = ""
	}
	a.buf.WriteString(next)
	return a.buf.String()
}

func (a *forcedArgsAccumulator) Text() string {
	if a.borrowed != "" {
		return a.borrowed
	}
	return a.buf.String()
}

// isCompleteJSONObject 判定文本能否独立解析为 JSON 对象。
func isCompleteJSONObject(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || s[0] != '{' {
		return false
	}
	var obj map[string]any
	return json.Unmarshal([]byte(s), &obj) == nil
}

// isForcedSnapshotObject 判定文本是否为可安全覆盖已有累积的全量快照对象。
// 已有内容时，只有明确携带 "content" 键的完整 JSON 对象才视为新快照，避免正文中的 "{}" 误清前文。
func isForcedSnapshotObject(s string, hasExisting bool) bool {
	s = strings.TrimSpace(s)
	if s == "" || s[0] != '{' {
		return false
	}
	var obj map[string]any
	if json.Unmarshal([]byte(s), &obj) != nil {
		return false
	}
	if !hasExisting {
		return true
	}
	_, hasContent := obj[forcedContentKey]
	return hasContent
}

func hasForcedContentKey(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || s[0] != '{' {
		return false
	}
	var obj map[string]any
	if json.Unmarshal([]byte(s), &obj) != nil {
		return false
	}
	_, hasContent := obj[forcedContentKey]
	return hasContent
}

// extractForcedArgsContent 合并同一候选内多个合成工具片段并提取正文及结构完整性。
// 原生流出现多段各自闭合的完整 JSON（例如跨段续传聚合）时逐段提取并拼接，避免后者覆盖前者。
func extractForcedArgsContent(entries []forcedArgsEntry) (text string, ok bool, complete bool) {
	var acc forcedArgsAccumulator
	var segments []string
	for _, entry := range entries {
		hasExisting := acc.buf.Len() > 0 || acc.borrowed != ""
		if entry.native && hasExisting && isCompleteJSONObject(acc.Text()) && hasForcedContentKey(entry.text) {
			if seg, segOK := extractForcedContent(acc.Text()); segOK {
				segments = append(segments, seg)
			}
			acc = forcedArgsAccumulator{}
		}
		acc.AddFragment(entry.text, entry.native)
	}
	tail, tailOK := extractForcedContent(acc.Text())
	complete = isCompleteJSONObject(acc.Text())
	if len(segments) > 0 {
		if tailOK {
			segments = append(segments, tail)
		}
		return strings.Join(segments, ""), true, complete
	}
	return tail, tailOK, complete
}

// splitForcedParts 拆解候选的 parts：剥离合成调用（保留其位置作为回填槽）、
// 收集普通文本、原样保留 thought 与真实 functionCall/functionResponse 等。
// 同帧出现多个合成调用时，仅首个保留回填槽，其余被消费但不占位。
func splitForcedParts(parts []Part, name string) forcedSplit {
	sp := forcedSplit{kept: make([]Part, 0, len(parts))}
	var plain strings.Builder
	for i := range parts {
		p := parts[i]
		if p.FunctionCall != nil && p.FunctionCall.Name == name {
			text := forcedArgsText(p.FunctionCall.Args)
			sp.argsTexts = append(sp.argsTexts, text)
			sp.argsEntries = append(sp.argsEntries, forcedArgsEntry{text: text, native: p.FunctionCall.NativeTransport})
			if !sp.found {
				sp.found = true
				sp.slot = len(sp.kept)
				sp.kept = append(sp.kept, Part{}) // 占位：由调用方回填正文或删除
			}
			continue
		}
		if isPlainTextPart(p) {
			if plain.Len() == 0 {
				sp.plainFirst = !sp.found
			}
			plain.WriteString(p.Text)
			continue
		}
		sp.kept = append(sp.kept, p)
	}
	sp.plain = plain.String()
	return sp
}

// isTerminalFinish 判定是否为真实终帧（非空且非 UNSPECIFIED）。
func isTerminalFinish(fr string) bool {
	return fr != "" && fr != FinishReasonUnspecified
}

// UnwrapForcedToolCall 将非流式响应中的合成工具调用解包还原为纯文本分片，保留思考与客户端真实工具调用。
func UnwrapForcedToolCall(resp *GeminiResponse, name string) {
	if resp == nil || name == "" {
		return
	}
	for _, cand := range resp.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		sp := splitForcedParts(cand.Content.Parts, name)
		if !sp.found {
			continue // 未出现合成调用：原样保留
		}
		if text, ok, _ := extractForcedArgsContent(sp.argsEntries); ok {
			sp.kept[sp.slot] = Part{Text: text}
			if sp.plain != "" {
				log.Printf("[ForcedTool] 合成调用与普通文本并存，按单一真源丢弃普通文本 %d 字符", len(sp.plain))
			}
			cand.Content.Parts = sp.kept
			continue
		}
		kept := append(sp.kept[:sp.slot], sp.kept[sp.slot+1:]...)
		if sp.plain != "" {
			log.Printf("[ForcedTool] 合成调用 args 无法解析，回退普通文本 %d 字符", len(sp.plain))
			kept = append(kept, Part{Text: sp.plain})
		} else {
			log.Printf("[ForcedTool] 合成调用 args 无法解析且无普通文本可回退")
		}
		cand.Content.Parts = kept
	}
}

// ForcedToolUnwrapper 在流式响应中将合成工具调用增量解包改写为纯文本分片，并保留帧上的全部元数据。
type ForcedToolUnwrapper struct {
	audit       ToolTransportAudit
	name        string
	bufferPlain bool
	args        map[int]*forcedArgsAccumulator
	// dec 按候选下标维护字符级增量解码器；遇到非标准格式时回退到 args 累加器提取。
	dec   map[int]*forcedContentDecoder
	plain map[int]*strings.Builder
	// emittedText 记录每个候选已发出的正文（而非布尔闩锁）：
	// 上游快照式增量下发时，后续帧相对已发内容是前缀扩展，只应补发增量；
	// 用布尔闩锁会在首帧就锁死，导致正文只剩前半。
	emittedText map[int]string
	monotonic   map[int]bool
	channel     map[int]forcedTextChannel
	resumed     map[int]bool
}

type forcedTextChannel uint8

const (
	forcedChannelUnset forcedTextChannel = iota
	forcedChannelPlain
	forcedChannelTool
)

// NewForcedToolUnwrapper 构造流式解包器；name 为空（未启用）时返回 nil，各方法对 nil 接收者安全。
func NewForcedToolUnwrapper(name string, bufferPlain bool) *ForcedToolUnwrapper {
	if name == "" {
		return nil
	}
	return &ForcedToolUnwrapper{
		name:        name,
		bufferPlain: bufferPlain,
		args:        map[int]*forcedArgsAccumulator{},
		dec:         map[int]*forcedContentDecoder{},
		plain:       map[int]*strings.Builder{},
		emittedText: map[int]string{},
		monotonic:   map[int]bool{},
		channel:     map[int]forcedTextChannel{},
		resumed:     map[int]bool{},
	}
}

// BeginContinuationSegment 标记进入长解码续传新段，仅在首条新段内容到达时放宽跨段衔接约束。
func (u *ForcedToolUnwrapper) BeginContinuationSegment() {
	if u == nil {
		return
	}
	if u.resumed == nil {
		u.resumed = map[int]bool{}
	}
	for idx := range u.channel {
		u.resumed[idx] = true
	}
	for idx := range u.args {
		u.resumed[idx] = true
	}
	for idx := range u.plain {
		u.resumed[idx] = true
	}
}

// argsAccFor 取（或创建）指定候选的 args 累加器。
func (u *ForcedToolUnwrapper) argsAccFor(idx int) *forcedArgsAccumulator {
	if a, ok := u.args[idx]; ok {
		return a
	}
	a := &forcedArgsAccumulator{}
	u.args[idx] = a
	return a
}

// tryEmitArgs 在 args 已可解析时把正文的**新增部分**追加进 out。
//
// 只补发增量：上游快照式下发时，第二帧的正文是"第一段+第二段"，
// 已发过第一段则此处只发"第二段"；若整段重发会让客户端看到重复内容。
func (u *ForcedToolUnwrapper) tryEmitArgs(idx int, out []Part) []Part {
	if u.channel[idx] == forcedChannelPlain {
		return out
	}
	text, ok := u.resolvedForcedText(idx)
	if !ok {
		return out
	}
	prev := u.emittedText[idx]
	delta := text
	if u.monotonic[idx] {
		if len(text) == len(prev) {
			return out
		}
		if len(text) >= len(prev) {
			delta = text[len(prev):]
		} else {
			u.monotonic[idx] = false
		}
	}
	if !u.monotonic[idx] {
		if text == prev {
			return out
		}
		if strings.HasPrefix(text, prev) {
			delta = text[len(prev):]
		} else {
			log.Printf("[ForcedTool] 合成调用正文非前缀扩展（已发 %d 字节，新 %d 字节），按原兼容规则交付", len(prev), len(text))
		}
	}
	d := u.dec[idx]
	u.monotonic[idx] = d != nil && !d.invalid && d.found
	if delta != "" {
		u.channel[idx] = forcedChannelTool
		u.audit.Restored = true
	}

	u.emittedText[idx] = text
	if pb, ok := u.plain[idx]; ok && pb.Len() > 0 {
		log.Printf("[ForcedTool] 合成调用与普通文本并存，按单一真源丢弃普通文本 %d 字符", pb.Len())
		pb.Reset()
	}
	if delta == "" {
		return out
	}
	return append(out, Part{Text: delta})
}

// resolvedForcedText 返回候选当前已解出的合成正文：优先读取字符级增量解码器，否则从累积文本提取。
func (u *ForcedToolUnwrapper) resolvedForcedText(idx int) (string, bool) {
	if d := u.dec[idx]; d != nil && !d.invalid && d.found {
		return d.Content(), true
	}
	acc, ok := u.args[idx]
	if !ok {
		return "", false
	}
	return extractForcedContent(acc.Text())
}

// feedArgsDecoder 将当前帧的 args 文本送入增量解码器；快照帧会先重置解码器状态。
func (u *ForcedToolUnwrapper) feedArgsDecoder(idx int, text string, snapshot bool) {
	if text == "" {
		return
	}
	d, ok := u.dec[idx]
	if !ok {
		d = &forcedContentDecoder{}
		u.dec[idx] = d
	}
	if snapshot {
		u.monotonic[idx] = false
		d.Reset()
	} else if d.invalid {
		return // 解码器已标记无效，由整段提取逻辑处理
	}
	if !d.Feed(text) {
		u.monotonic[idx] = false
	}
}

// Rewrite 就地改写单个 chunk。对 nil 接收者与 nil chunk 均安全。
func (u *ForcedToolUnwrapper) Rewrite(chunk *GeminiChunk) {
	if u == nil || chunk == nil {
		return
	}
	for _, cand := range chunk.Candidates {
		if cand == nil {
			continue
		}
		idx := cand.Index
		wasNative := u.audit.NativeArguments
		frameNative := false
		if cand.Content != nil {
			for _, p := range cand.Content.Parts {
				if p.FunctionCall != nil && p.FunctionCall.Name == u.name {
					u.audit.CallReceived = true
					if p.FunctionCall.NativeTransport {
						frameNative = true
						u.audit.NativeArguments = true
					}
				}
			}
		}
		if cand.Content == nil {
			b := u.plain[idx]
			if !isTerminalFinish(cand.FinishReason) || b == nil || b.Len() == 0 || u.emittedText[idx] != "" {
				continue
			}
			cand.Content = &Content{Role: "model"}
		}
		sp := splitForcedParts(cand.Content.Parts, u.name)
		if u.resumed[idx] && (sp.found || sp.plain != "") {
			delete(u.resumed, idx)
			switch {
			case u.channel[idx] == forcedChannelTool && !sp.found && sp.plain != "":
				if u.emittedText[idx] != "" {
					u.audit.Restored = true
				}
				u.channel[idx] = forcedChannelPlain
				u.audit.PlainFallback = true
				delete(u.args, idx)
				delete(u.dec, idx)
				delete(u.monotonic, idx)
			case u.channel[idx] == forcedChannelPlain && sp.found:
				u.audit.PlainFallback = true
				u.channel[idx] = forcedChannelUnset
				delete(u.args, idx)
				delete(u.dec, idx)
				delete(u.monotonic, idx)
				u.emittedText[idx] = ""
			case sp.found:
				d := u.dec[idx]
				if (d != nil && d.complete) || wasNative != frameNative {
					if u.emittedText[idx] != "" {
						u.audit.Restored = true
					}
					delete(u.args, idx)
					delete(u.dec, idx)
					delete(u.monotonic, idx)
					u.emittedText[idx] = ""
				}
			}
		}
		out := sp.kept
		if sp.found && u.channel[idx] != forcedChannelPlain {
			acc := u.argsAccFor(idx)
			for _, entry := range sp.argsEntries {
				if entry.native && u.dec[idx] != nil && u.dec[idx].complete && strings.HasPrefix(strings.TrimSpace(entry.text), "{") {
					acc = &forcedArgsAccumulator{}
					u.args[idx] = acc
					u.dec[idx].Reset()
					u.monotonic[idx] = false
					u.emittedText[idx] = ""
				}
				acc.AddFragment(entry.text, entry.native)
				u.feedArgsDecoder(idx, entry.text, acc.snapshot)
			}
		}
		if sp.found {
			out = append(out[:sp.slot], out[sp.slot+1:]...)
		}
		// Keep the first visible text channel. A late alternate representation must
		// not duplicate a reply that the client has already received.
		if !u.bufferPlain && !sp.plainFirst {
			out = u.tryEmitArgs(idx, out)
		}
		if sp.plain != "" && u.channel[idx] != forcedChannelTool {
			if u.bufferPlain && u.channel[idx] != forcedChannelPlain {
				builderFor(u.plain, idx).WriteString(sp.plain)
			} else {
				u.channel[idx] = forcedChannelPlain
				u.audit.PlainFallback = true
				delete(u.args, idx)
				delete(u.dec, idx)
				delete(u.monotonic, idx)
				out = append(out, Part{Text: sp.plain})
			}
		}
		out = u.tryEmitArgs(idx, out)
		// Flush fallback text before the terminal marker, including when a
		// malformed/empty synthetic call never produced any visible text.
		if isTerminalFinish(cand.FinishReason) {
			if u.emittedText[idx] == "" {
				if b, ok := u.plain[idx]; ok && b.Len() > 0 {
					out = append(out, Part{Text: b.String()})
					u.emittedText[idx] = b.String()
					u.channel[idx] = forcedChannelPlain
					u.audit.PlainFallback = true
					b.Reset()
				}
			}
		}
		cand.Content.Parts = out
	}
}

// Flush 在流未收到终止原因即结束时输出已缓冲但尚未发送的普通文本分片。
func (u *ForcedToolUnwrapper) Flush() *GeminiChunk {
	if u == nil {
		return nil
	}
	var cands []*Candidate
	for idx, b := range u.plain {
		if b.Len() == 0 || u.emittedText[idx] != "" {
			continue
		}
		text := b.String()
		u.emittedText[idx] = text
		u.audit.PlainFallback = true
		b.Reset()
		cands = append(cands, &Candidate{
			Index:   idx,
			Content: &Content{Role: "model", Parts: []Part{{Text: text}}},
		})
	}
	if len(cands) == 0 {
		return nil
	}
	// map 迭代无序，按候选下标排序保证输出确定。
	sort.Slice(cands, func(i, j int) bool { return cands[i].Index < cands[j].Index })
	return &GeminiChunk{Candidates: cands}
}

// builderFor 取（或创建）指定候选的累积缓冲。
func builderFor(m map[int]*strings.Builder, idx int) *strings.Builder {
	if b, ok := m[idx]; ok {
		return b
	}
	b := &strings.Builder{}
	m[idx] = b
	return b
}

package transform

import (
	"bytes"
	"encoding/json"
	"strings"
)

// 本文件是 DTO 反序列化契约层：别名兼容（snake_case / 大小写折叠）与
// inlineData.data Base64 自动规范化（宽进严出，业务层消费纯净模型）。
//
// 性能契约：
//  1. 所有别名表提升为包级只读变量，零逐次 map 分配；
//  2. 零分配快路径：标准 camelCase 请求与 Google Vertex 上游响应通常不含 '_' 且不含
//     特殊非下划线别名，直接交由 encoding/json 原生反序列化，跳过 map 与二次 marshal；
//  3. 慢路径按 mutated 精确门控：仅当确实发生别名键迁移时才重编码，避免白白重编码数 MB
//     的 inlineData / text 载荷；
//  4. PartialArg 单次解析同时完成别名迁移、字段解包与 willContinue/nullValue 存在性标记。
//
// 注意：Part / InlineData 为请求/响应共用 DTO，响应侧反序列化
// （media_typed.go ExtractImagesTyped / ExtractAudioTyped）同样会触发归一。
// NormalizeBase64 幂等且上游输出本就是标准 base64，响应侧归一无害。

// 结构体字段别名表：canonical → 别名候选（可多个）。
// 声明式维护，杜绝逐字段手写 if/else 链（custom unmarshaler drift）。
//
//nolint:gochecknoglobals // Read-only alias tables
var (
	functionDeclarationAliases = map[string][]string{
		"parametersJsonSchema": {"parameters_json_schema"},
		"responseJsonSchema":   {"response_json_schema"},
	}
	geminiRequestAliases = map[string][]string{
		"systemInstruction": {"system_instruction"},
		"toolConfig":        {"tool_config"},
		"safetySettings":    {"safety_settings"},
		"generationConfig":  {"generation_config"},
		"cachedContent":     {"cached_content"},
		"serviceTier":       {"service_tier"},
	}
	generationConfigAliases = map[string][]string{
		"stopSequences":      {"stop_sequences"},
		"maxOutputTokens":    {"max_output_tokens"},
		"topP":               {"top_p"},
		"topK":               {"top_k"},
		"presencePenalty":    {"presence_penalty"},
		"frequencyPenalty":   {"frequency_penalty"},
		"responseLogprobs":   {"response_logprobs"},
		"responseMimeType":   {"response_mime_type"},
		"responseSchema":     {"response_schema"},
		"responseJsonSchema": {"response_json_schema"},
		"responseModalities": {"response_modalities"},
		"thinkingConfig":     {"thinking_config"},
		"imageConfig":        {"image_config"},
		"mediaResolution":    {"media_resolution"},
		"speechConfig":       {"speech_config"},
		"audioTimestamp":     {"audio_timestamp"},
		"routingConfig":      {"routing_config"},
	}
	thinkingConfigAliases = map[string][]string{
		"thinkingBudget":  {"thinking_budget"},
		"thinkingLevel":   {"thinking_level"},
		"includeThoughts": {"include_thoughts"},
	}
	imageConfigAliases = map[string][]string{
		"aspectRatio":    {"aspect_ratio"},
		"imageSize":      {"image_size"},
		"outputMimeType": {"output_mime_type"},
	}
	functionCallAliases = map[string][]string{
		"partialArgs":  {"partial_args"},
		"willContinue": {"will_continue"},
	}
	partialArgAliases = map[string][]string{
		"jsonPath":     {"json_path"},
		"stringValue":  {"string_value"},
		"numberValue":  {"number_value"},
		"boolValue":    {"bool_value"},
		"nullValue":    {"null_value"},
		"willContinue": {"will_continue"},
	}
	functionCallingConfigAliases = map[string][]string{
		"allowedFunctionNames":        {"allowed_function_names"},
		"streamFunctionCallArguments": {"stream_function_call_arguments"},
	}
	inlineDataAliases = map[string][]string{
		"mimeType": {"mime_type"},
	}
	fileDataAliases = map[string][]string{
		"fileUri":  {"file_uri"},
		"mimeType": {"mime_type"},
	}
	partAliases = map[string][]string{
		"inlineData":          {"inline_data"},
		"fileData":            {"file_data"},
		"thoughtSignature":    {"thought_signature"},
		"mediaResolution":     {"media_resolution"},
		"functionCall":        {"function_call"},
		"functionResponse":    {"function_response"},
		"executableCode":      {"executable_code"},
		"codeExecutionResult": {"code_execution_result"},
		"videoMetadata":       {"video_metadata"},
	}
	toolAliases = map[string][]string{
		"functionDeclarations":  {"function_declarations"},
		"googleSearch":          {"google_search"},
		"googleSearchRetrieval": {"google_search_retrieval"},
		"codeExecution":         {"code_execution"},
		"googleMaps":            {"google_maps"},
		"urlContext":            {"url_context"},
		"computerUse":           {"computer_use"},
		"mcpServer":             {"mcp_server", "mcpTool", "mcp_tool"},
		"fileSearch":            {"file_search"},
	}

	// toolNonSnakeAliases 列出 toolAliases 中不含 '_' 的非 canonical 别名（小写），
	// 供零分配快路径守卫使用，避免 {"mcpTool":{}} 被误放行到原生反序列化。
	toolNonSnakeAliases = []string{"mcptool"}

	// partialArgFastBlockers 列出必须检测键存在性的 camelCase 字段名（小写）：
	// 只要原文中可能出现这两个键，就走单次 fields 解析精确记录 willContinueSet / nullValueSet。
	partialArgFastBlockers = []string{"willcontinue", "nullvalue"}
)

// containsASCIIFold 零分配判断 haystack 是否包含 ASCII 大小写不敏感的 lowerNeedle（须为全小写 ASCII）。
func containsASCIIFold(haystack []byte, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 || len(haystack) < n {
		return false
	}
	first := lowerNeedle[0]
	firstUpper := first
	if first >= 'a' && first <= 'z' {
		firstUpper = first - ('a' - 'A')
	}
	limit := len(haystack) - n
	for i := 0; i <= limit; i++ {
		b := haystack[i]
		if b != first && b != firstUpper {
			continue
		}
		matched := true
		for j := 1; j < n; j++ {
			c := haystack[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// canFastUnmarshal 判定 data 是否可安全走 encoding/json 零分配快路径：
// 当 data 不含 '_' 且不命中任何无下划线的特殊别名特征时，所有合法 canonical 键
// 均可由标准库原生（含大小写折叠）直接解出，无需 map 拆解与二次序列化。
func canFastUnmarshal(data []byte, nonSnakeAliases []string) bool {
	if bytes.IndexByte(data, '_') >= 0 {
		return false
	}
	for _, needle := range nonSnakeAliases {
		if containsASCIIFold(data, needle) {
			return false
		}
	}
	return true
}

// hasFoldKey 判断 m 中是否存在与 key 精确或大小写折叠匹配的键。
func hasFoldKey(m map[string]json.RawMessage, key string) bool {
	if _, ok := m[key]; ok {
		return true
	}
	for k := range m {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// findAliasKey 按精确优先、大小写折叠次之的顺序在 m 中查找命中的别名键。
func findAliasKey(m map[string]json.RawMessage, alts []string) (string, json.RawMessage, bool) {
	for _, alt := range alts {
		if v, ok := m[alt]; ok {
			return alt, v, true
		}
	}
	for k, v := range m {
		for _, alt := range alts {
			if strings.EqualFold(k, alt) {
				return k, v, true
			}
		}
	}
	return "", nil, false
}

// findCanonicalRaw 按精确优先、大小写折叠次之从 fields 取回 canonical 对应的原始 JSON 值。
func findCanonicalRaw(fields map[string]json.RawMessage, canonical string) (json.RawMessage, bool) {
	if raw, ok := fields[canonical]; ok {
		return raw, true
	}
	for k, v := range fields {
		if strings.EqualFold(k, canonical) {
			return v, true
		}
	}
	return nil, false
}

// normalizeAliasMap 将 m 中命中的别名键原地迁移到 canonical 键，返回是否发生任何变更。
// 优先级：精确 canonical > 大小写折叠 canonical > 精确别名 > 大小写折叠别名。
func normalizeAliasMap(m map[string]json.RawMessage, aliases map[string][]string) bool {
	if len(m) == 0 {
		return false
	}
	mutated := false
	for canonical, alts := range aliases {
		if _, ok := m[canonical]; ok {
			continue
		}
		if hasFoldKey(m, canonical) {
			continue
		}
		if key, val, ok := findAliasKey(m, alts); ok {
			delete(m, key)
			m[canonical] = val
			mutated = true
		}
	}
	return mutated
}

// unmarshalWithAliases 执行字段别名归一化后反序列化至强类型结构体；无别名特征时直接调用标准库反序列化。
func unmarshalWithAliases(data []byte, aliases map[string][]string, dst any, nonSnakeAliases ...string) error {
	if canFastUnmarshal(data, nonSnakeAliases) {
		return json.Unmarshal(data, dst)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if !normalizeAliasMap(m, aliases) {
		return json.Unmarshal(data, dst)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func (d *FunctionDeclaration) UnmarshalJSON(data []byte) error {
	type alias FunctionDeclaration
	var out alias
	if err := unmarshalWithAliases(data, functionDeclarationAliases, &out); err != nil {
		return err
	}
	*d = FunctionDeclaration(out)
	return nil
}

func (r *GeminiRequest) UnmarshalJSON(data []byte) error {
	type alias GeminiRequest
	var out alias
	if err := unmarshalWithAliases(data, geminiRequestAliases, &out); err != nil {
		return err
	}
	*r = GeminiRequest(out)
	return nil
}

func (g *GenerationConfig) UnmarshalJSON(data []byte) error {
	type alias GenerationConfig
	var out alias
	if err := unmarshalWithAliases(data, generationConfigAliases, &out); err != nil {
		return err
	}
	*g = GenerationConfig(out)
	return nil
}

func (tc *ThinkingConfig) UnmarshalJSON(data []byte) error {
	type alias ThinkingConfig
	var out alias
	if err := unmarshalWithAliases(data, thinkingConfigAliases, &out); err != nil {
		return err
	}
	*tc = ThinkingConfig(out)
	return nil
}

func (ic *ImageConfig) UnmarshalJSON(data []byte) error {
	type alias ImageConfig
	var out alias
	if err := unmarshalWithAliases(data, imageConfigAliases, &out); err != nil {
		return err
	}
	*ic = ImageConfig(out)
	return nil
}

func (fc *FunctionCall) UnmarshalJSON(data []byte) error {
	type alias FunctionCall
	var out alias
	if err := unmarshalWithAliases(data, functionCallAliases, &out); err != nil {
		return err
	}
	*fc = FunctionCall(out)
	return nil
}

// UnmarshalJSON 一次解析同时处理 PartialArg 全部字段别名与 willContinue / nullValue 存在性检测，
// 无二次整包解析与 json.Marshal 重编码开销。
func (a *PartialArg) UnmarshalJSON(data []byte) error {
	if canFastUnmarshal(data, partialArgFastBlockers) {
		type alias PartialArg
		var out alias
		if err := json.Unmarshal(data, &out); err != nil {
			return err
		}
		*a = PartialArg(out)
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		*a = PartialArg{}
		return nil
	}
	normalizeAliasMap(fields, partialArgAliases)

	var out PartialArg
	if raw, ok := findCanonicalRaw(fields, "jsonPath"); ok {
		if err := json.Unmarshal(raw, &out.JSONPath); err != nil {
			return err
		}
	}
	if raw, ok := findCanonicalRaw(fields, "stringValue"); ok {
		if err := json.Unmarshal(raw, &out.StringValue); err != nil {
			return err
		}
	}
	if raw, ok := findCanonicalRaw(fields, "numberValue"); ok {
		if err := json.Unmarshal(raw, &out.NumberValue); err != nil {
			return err
		}
	}
	if raw, ok := findCanonicalRaw(fields, "boolValue"); ok {
		if err := json.Unmarshal(raw, &out.BoolValue); err != nil {
			return err
		}
	}
	if raw, ok := findCanonicalRaw(fields, "nullValue"); ok {
		out.nullValueSet = true
		if err := json.Unmarshal(raw, &out.NullValue); err != nil {
			return err
		}
	}
	if raw, ok := findCanonicalRaw(fields, "willContinue"); ok {
		out.willContinueSet = true
		if err := json.Unmarshal(raw, &out.WillContinue); err != nil {
			return err
		}
	}
	*a = out
	return nil
}

func (fc *FunctionCallingConfig) UnmarshalJSON(data []byte) error {
	type alias FunctionCallingConfig
	var out alias
	if err := unmarshalWithAliases(data, functionCallingConfigAliases, &out); err != nil {
		return err
	}
	*fc = FunctionCallingConfig(out)
	return nil
}

// UnmarshalJSON 兼容 mimeType / mime_type 双键名反序列化，并对 data 自动执行
// NormalizeBase64 清洗（Data URI 前缀剥离 / URL-safe 还原 / padding 补齐 / 空白剥离）。
func (d *InlineData) UnmarshalJSON(data []byte) error {
	type alias InlineData
	var out alias
	if err := unmarshalWithAliases(data, inlineDataAliases, &out); err != nil {
		return err
	}
	out.Data = NormalizeBase64(out.Data)
	*d = InlineData(out)
	return nil
}

// UnmarshalJSON 兼容 fileUri / file_uri、mimeType / mime_type 双键名反序列化。
func (d *FileData) UnmarshalJSON(data []byte) error {
	type alias FileData
	var out alias
	if err := unmarshalWithAliases(data, fileDataAliases, &out); err != nil {
		return err
	}
	*d = FileData(out)
	return nil
}

// UnmarshalJSON 兼容 Part 全部可变体字段的 snake_case 别名反序列化：
// inlineData / inline_data、fileData / file_data、thoughtSignature / thought_signature、
// mediaResolution / media_resolution、functionCall / function_call、
// functionResponse / function_response、executableCode / executable_code、
// codeExecutionResult / code_execution_result、videoMetadata / video_metadata。
// 通过 alias 全量透传 Part 全部 11 个字段（text / thought / thoughtSignature / inlineData /
// fileData / functionCall / functionResponse / executableCode / codeExecutionResult /
// videoMetadata / mediaResolution），杜绝手写分支静默丢弃字段（custom unmarshaler drift）。
func (p *Part) UnmarshalJSON(data []byte) error {
	type alias Part
	var out alias
	if err := unmarshalWithAliases(data, partAliases, &out); err != nil {
		return err
	}
	*p = Part(out)
	return nil
}

// UnmarshalJSON 兼容 Tool 全部可变体字段的 snake_case 别名反序列化：
// googleSearch / google_search、googleMaps / google_maps、
// functionDeclarations / function_declarations、codeExecution / code_execution、
// retrieval / retrieval、googleSearchRetrieval / google_search_retrieval、
// urlContext / url_context、computerUse / computer_use、
// mcpServer / mcp_server / mcpTool、fileSearch / file_search。
func (t *Tool) UnmarshalJSON(data []byte) error {
	type alias Tool
	var out alias
	if err := unmarshalWithAliases(data, toolAliases, &out, toolNonSnakeAliases...); err != nil {
		return err
	}
	*t = Tool(out)
	return nil
}

package transform

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

// 本文件实现 OpenAI Chat Completions 请求到 Gemini 原生请求结构的转换。

// ErrUnsupportedN 是 n>1 的拒绝哨兵：本代理 GenerationConfig 无 candidateCount 字段，
// 上游不支持一次返回多条候选。
var ErrUnsupportedN = errors.New("n>1 is not supported (upstream has no candidateCount)")

// ErrEmptyMessages 是空消息列表的拒绝哨兵。
var ErrEmptyMessages = errors.New("messages must not be empty")

// toolIDMap 是 OpenAI tool_call.id → Gemini 函数名的映射。
//
// 原生 ID / 签名通过不透明的 OpenAI ID 往返；此映射另供工具结果反查名称。
type toolIDMap struct {
	idToName map[string]string
	seq      int
}

func newToolIDMap() *toolIDMap {
	return &toolIDMap{idToName: map[string]string{}}
}

// nameOf 反查 id 对应的函数名；未命中返回空串。
func (m *toolIDMap) nameOf(id string) string {
	if m == nil {
		return ""
	}
	return m.idToName[id]
}

// remember 登记 id → 函数名映射。
func (m *toolIDMap) remember(id, name string) {
	if m == nil || id == "" {
		return
	}
	m.idToName[id] = name
}

// generate 生成一个 OpenAI 风格的 tool_call id（call_ 前缀 + 序号），保证同一次请求内唯一。
func (m *toolIDMap) generate() string {
	m.seq++
	return fmt.Sprintf("call_%s", randomHex8(m.seq))
}

// randomHex8 生成短标识：优先用自增序号保持确定性（便于测试），避免引入全局随机源。
func randomHex8(seq int) string {
	return fmt.Sprintf("%08x", seq)
}

// OpenAIChatToGemini 将 OpenAI 聊天请求转换为独立的 GeminiRequest 实例及工具调用 ID 映射表。
func OpenAIChatToGemini(in *OpenAIChatRequest, actualModel string, cfg config.ConfigProvider) (*GeminiRequest, *toolIDMap, error) {
	if in == nil {
		return nil, nil, ErrEmptyMessages
	}
	if len(in.Messages) == 0 {
		return nil, nil, ErrEmptyMessages
	}
	if in.N != nil && *in.N > 1 {
		return nil, nil, ErrUnsupportedN
	}

	ids := newToolIDMap()
	out := &GeminiRequest{FromOpenAI: true}
	out.Continuation = in.Continuation || strings.EqualFold(in.Type, "continue")
	for _, message := range in.Messages {
		for _, call := range message.ToolCalls {
			if _, err := decodeNativeToolID(call.ID); err != nil {
				return nil, nil, err
			}
		}
		if _, err := decodeNativeToolID(message.ToolCallID); err != nil {
			return nil, nil, err
		}
	}
	var systemParts []Part
	trailingSystemIdx := -1
	if config.RequestPolicyFrom(cfg).ForceConvertTrailingSystem {
		trailingSystemIdx = findTrailingSystemMessageIndex(in.Messages)
	}

	for i, msg := range in.Messages {
		switch strings.ToLower(strings.TrimSpace(msg.Role)) {
		case "system", "developer":
			// OpenAI 允许多条 system 消息；Gemini 只有一个 systemInstruction，故合并。
			// 开启「强制末尾 System 转 User」且命中末尾非空 system/developer 时，改作 user 回合留在对话末尾。
			if text := messageText(msg.Content); text != "" {
				if i == trailingSystemIdx {
					out.Contents = append(out.Contents, Content{Role: "user", Parts: []Part{{Text: text}}})
				} else {
					systemParts = append(systemParts, Part{Text: text})
				}
			}
		case "user":
			parts, err := contentToParts(msg.Content)
			if err != nil {
				return nil, nil, err
			}
			if len(parts) > 0 {
				out.Contents = append(out.Contents, Content{Role: "user", Parts: parts})
			}
		case "assistant":
			parts := assistantToParts(msg, ids)
			if len(parts) > 0 {
				out.Contents = append(out.Contents, Content{Role: "model", Parts: parts})
			}
		case "tool":
			parts := toolResultToParts(msg, ids)
			if len(parts) > 0 {
				// Gemini 约定工具结果由 user 回合承载。
				out.Contents = append(out.Contents, Content{Role: "user", Parts: parts})
			}
		default:
			// 未知角色：按 user 处理，避免静默丢消息（OpenAI 客户端偶发自定义角色）。
			parts, err := contentToParts(msg.Content)
			if err != nil {
				return nil, nil, err
			}
			if len(parts) > 0 {
				out.Contents = append(out.Contents, Content{Role: "user", Parts: parts})
			}
		}
	}

	if len(systemParts) > 0 {
		out.SystemInstruction = &Content{Role: "user", Parts: systemParts}
	}
	if len(out.Contents) == 0 {
		return nil, nil, ErrEmptyMessages
	}

	if err := applyGenerationConfig(out, in, actualModel, cfg); err != nil {
		return nil, nil, err
	}
	if err := applyTools(out, in, ids); err != nil {
		return nil, nil, err
	}
	return out, ids, nil
}

// findTrailingSystemMessageIndex 从末尾向前定位最后一条非空消息：
// 若其角色为 system/developer（即后面不存在任何非空对话消息），返回该下标以便转为 user 消息；否则返回 -1。
func findTrailingSystemMessageIndex(messages []OpenAIMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		role := strings.ToLower(strings.TrimSpace(messages[i].Role))
		if role == "system" || role == "developer" {
			if messageText(messages[i].Content) != "" {
				return i
			}
			continue
		}
		return -1
	}
	return -1
}

// messageText 抽取消息的纯文本内容（content 为 string 时直取；为数组时拼接 text 段）。
// 用于 system/developer 这类不接受多模态的角色。
func messageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var sb strings.Builder
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	case []OpenAIContentPart:
		var sb strings.Builder
		for _, p := range v {
			if strings.EqualFold(p.Type, "text") {
				sb.WriteString(p.Text)
			}
		}
		return sb.String()
	default:
		return ""
	}
}

// contentToParts 把 user 消息的 content 转为 Gemini parts（支持多模态）。
func contentToParts(content any) ([]Part, error) {
	switch v := content.(type) {
	case nil:
		return nil, nil
	case string:
		if v == "" {
			return nil, nil
		}
		return []Part{{Text: v}}, nil
	case []any:
		var out []Part
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			p, err := contentPartMapToPart(m)
			if err != nil {
				return nil, err
			}
			if p != nil {
				out = append(out, *p)
			}
		}
		return out, nil
	case []OpenAIContentPart:
		var out []Part
		for i := range v {
			p, err := contentPartTypedToPart(&v[i])
			if err != nil {
				return nil, err
			}
			if p != nil {
				out = append(out, *p)
			}
		}
		return out, nil
	default:
		// 标量或其他类型转换为字符串保留。
		return []Part{{Text: fmt.Sprintf("%v", v)}}, nil
	}
}

func contentPartMapToPart(m map[string]any) (*Part, error) {
	typ, _ := m["type"].(string)
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "text":
		t, _ := m["text"].(string)
		if t == "" {
			return nil, nil
		}
		return &Part{Text: t}, nil
	case "image_url":
		urlObj, _ := m["image_url"].(map[string]any)
		raw, _ := urlObj["url"].(string)
		if raw == "" {
			return nil, nil
		}
		data, mime, err := parseDataURI(raw)
		if err != nil {
			return nil, err
		}
		if data == "" {
			return nil, nil // http(s) URL：Gemini 侧应走 fileData，本代理暂不支持远端拉取
		}
		return &Part{InlineData: &InlineData{MimeType: mime, Data: data}}, nil
	case "input_audio":
		audioObj, _ := m["input_audio"].(map[string]any)
		dataB64, _ := audioObj["data"].(string)
		if dataB64 == "" {
			return nil, nil
		}
		format, _ := audioObj["format"].(string)
		return &Part{InlineData: &InlineData{MimeType: audioMimeOf(format), Data: dataB64}}, nil
	default:
		return nil, nil
	}
}

func contentPartTypedToPart(p *OpenAIContentPart) (*Part, error) {
	switch strings.ToLower(strings.TrimSpace(p.Type)) {
	case "text":
		if p.Text == "" {
			return nil, nil
		}
		return &Part{Text: p.Text}, nil
	case "image_url":
		if p.ImageURL == nil || p.ImageURL.URL == "" {
			return nil, nil
		}
		data, mime, err := parseDataURI(p.ImageURL.URL)
		if err != nil {
			return nil, err
		}
		if data == "" {
			return nil, nil
		}
		return &Part{InlineData: &InlineData{MimeType: mime, Data: data}}, nil
	case "input_audio":
		if p.InputAudio == nil || p.InputAudio.Data == "" {
			return nil, nil
		}
		return &Part{InlineData: &InlineData{MimeType: audioMimeOf(p.InputAudio.Format), Data: p.InputAudio.Data}}, nil
	default:
		return nil, nil
	}
}

// parseDataURI 解析 data: URI 并返回 base64 数据与 MIME 类型；非 data: 前缀返回空字符串。
func parseDataURI(raw string) (data, mime string, err error) {
	if !strings.HasPrefix(raw, "data:") {
		return "", "", nil
	}
	rest := raw[len("data:"):]
	idx := strings.Index(rest, ",")
	if idx < 0 {
		return "", "", errors.New("malformed data URI: missing comma")
	}
	meta := rest[:idx]
	payload := rest[idx+1:]
	if strings.HasSuffix(meta, ";base64") {
		mime = strings.TrimSuffix(meta, ";base64")
		// 校验确实是合法 base64，避免把脏数据带给上游。
		if _, decErr := base64.StdEncoding.DecodeString(payload); decErr != nil {
			return "", "", errors.New("malformed data URI: invalid base64 payload")
		}
		return payload, mime, nil
	}
	// 非 base64 的 data URI（如 data:text/plain,hello）：自行编码后透传。
	if mime == "" {
		mime = meta
	}
	return base64.StdEncoding.EncodeToString([]byte(payload)), mime, nil
}

// audioMimeOf 把 OpenAI 的音频格式名映射为 mime。未识别时回退 wav。
func audioMimeOf(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "mp3":
		return "audio/mp3"
	case "wav":
		return "audio/wav"
	case "flac":
		return "audio/flac"
	case "ogg":
		return "audio/ogg"
	case "aac":
		return "audio/aac"
	default:
		return "audio/wav"
	}
}

// assistantToParts 把 assistant 消息（含 tool_calls）转为 Gemini parts。
// 每个 tool_call 都会登记 id → 函数名映射，供后续 role=tool 的消息反查。
func assistantToParts(msg OpenAIMessage, ids *toolIDMap) []Part {
	var out []Part
	if text := messageText(msg.Content); text != "" {
		out = append(out, Part{Text: text})
	}
	hasToolCall := false
	for i := range msg.ToolCalls {
		tc := &msg.ToolCalls[i]
		name := tc.Function.Name
		if name == "" {
			continue
		}
		hasToolCall = true
		id := tc.ID
		if id == "" {
			id = ids.generate()
		}
		ids.remember(id, name)
		metadata, _ := decodeNativeToolID(id)
		sig := tc.ExtraContent.thoughtSignature()
		if sig == "" {
			sig = metadata.Signature
		}
		out = append(out, Part{ThoughtSignature: sig, FunctionCall: &FunctionCall{
			Name: name,
			Args: parseToolArgs(tc.Function.Arguments),
			ID:   metadata.ID,
		}})
	}
	if !hasToolCall {
		if sig := msg.ExtraContent.thoughtSignature(); sig != "" {
			if len(out) > 0 {
				out[len(out)-1].ThoughtSignature = sig
			} else {
				out = append(out, Part{ThoughtSignature: sig})
			}
		}
	}
	return out
}

// parseToolArgs 解析工具调用参数：仅当合法 JSON 顶层为对象（map[string]any）时直接返回；
// 非 JSON、数组、标量或 null 统一包成 {"value": ...}，满足上游 google.protobuf.Struct 要求。
func parseToolArgs(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return map[string]any{"value": raw}
	}
	if m, ok := v.(map[string]any); ok && m != nil {
		return m
	}
	return map[string]any{"value": v}
}

func parseToolResponseString(v string) map[string]any {
	if v == "" {
		return map[string]any{"result": ""}
	}
	var parsed any
	if err := json.Unmarshal([]byte(v), &parsed); err == nil {
		if m, ok := parsed.(map[string]any); ok && m != nil {
			return m
		}
		return map[string]any{"result": parsed}
	}
	return map[string]any{"result": v}
}

func extractToolTextParts(content any) (string, bool) {
	switch v := content.(type) {
	case []any:
		if len(v) == 0 {
			return "", true
		}
		var sb strings.Builder
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return "", false
			}
			typ, _ := m["type"].(string)
			if !strings.EqualFold(strings.TrimSpace(typ), "text") {
				return "", false
			}
			t, ok := m["text"].(string)
			if !ok {
				return "", false
			}
			sb.WriteString(t)
		}
		return sb.String(), true
	case []OpenAIContentPart:
		if len(v) == 0 {
			return "", true
		}
		var sb strings.Builder
		for i := range v {
			if !strings.EqualFold(strings.TrimSpace(v[i].Type), "text") {
				return "", false
			}
			sb.WriteString(v[i].Text)
		}
		return sb.String(), true
	default:
		return "", false
	}
}

// toolResultToParts 把 role=tool 的结果消息转为 Gemini FunctionResponse。
// 函数名优先用 tool_call_id 反查；未命中时回退消息自带的 name 字段。
// 上游 FunctionResponse.response 类型为 google.protobuf.Struct，顶层必须为 JSON 对象。
func toolResultToParts(msg OpenAIMessage, ids *toolIDMap) []Part {
	name := ids.nameOf(msg.ToolCallID)
	if name == "" {
		name = strings.TrimSpace(msg.Name)
	}
	if name == "" {
		// 既查不到 id 映射也无 name：无法构造合法 FunctionResponse，丢弃该回合
		// （Gemini 上游对无名 FunctionResponse 会返 400）。
		return nil
	}
	var resp map[string]any
	switch v := msg.Content.(type) {
	case nil:
		resp = map[string]any{"result": ""}
	case string:
		resp = parseToolResponseString(v)
	case map[string]any:
		if v != nil {
			resp = v
		} else {
			resp = map[string]any{"result": ""}
		}
	default:
		if text, ok := extractToolTextParts(v); ok {
			resp = parseToolResponseString(text)
		} else {
			resp = map[string]any{"result": v}
		}
	}
	metadata, _ := decodeNativeToolID(msg.ToolCallID)
	return []Part{{FunctionResponse: &FunctionResponse{Name: name, Response: resp, ID: metadata.ID}}}
}

// applyGenerationConfig 映射采样参数、停止序列、思考档位与结构化输出。
func applyGenerationConfig(out *GeminiRequest, in *OpenAIChatRequest, actualModel string, cfg config.ConfigProvider) error {
	gc := &GenerationConfig{}
	used := false

	if in.Temperature != nil {
		gc.Temperature = in.Temperature
		used = true
	}
	if in.TopP != nil {
		gc.TopP = in.TopP
		used = true
	}
	if mt := in.MaxCompletionTokens; mt != nil {
		gc.MaxOutputTokens = mt
		used = true
	} else if in.MaxTokens != nil {
		gc.MaxOutputTokens = in.MaxTokens
		used = true
	}

	switch v := in.Stop.(type) {
	case string:
		if v != "" {
			gc.StopSequences = []string{v}
			used = true
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				gc.StopSequences = append(gc.StopSequences, s)
			}
		}
		if len(gc.StopSequences) > 0 {
			used = true
		}
	case []string:
		for _, s := range v {
			if s != "" {
				gc.StopSequences = append(gc.StopSequences, s)
			}
		}
		if len(gc.StopSequences) > 0 {
			used = true
		}
	}

	if rf := in.ResponseFormat; rf != nil {
		switch strings.ToLower(strings.TrimSpace(rf.Type)) {
		case "json_object":
			gc.ResponseMimeType = "application/json"
			used = true
		case "json_schema":
			if rf.JSONSchema != nil && rf.JSONSchema.Schema != nil {
				gc.ResponseMimeType = "application/json"
				// Schema 交给上行清洗层：cleanFunctionParameters 会剥离上游不支持的关键字，
				// 但那是针对 functionDeclarations 的；此处直接透传原生 schema，
				// 由 BuildRESTRequest 决定最终形态。
				gc.ResponseSchema = rf.JSONSchema.Schema
				used = true
			}
		}
	}

	if tc, skipDefault, err := resolveOpenAIThinkingConfig(in, actualModel, cfg); err != nil {
		return err
	} else {
		if tc != nil {
			gc.ThinkingConfig = tc
			used = true
		}
		if skipDefault {
			out.SkipDefaultThinking = true
		}
	}

	if used {
		out.GenerationConfig = gc
	}
	return nil
}

func resolveOpenAIIncludeThoughts(in *OpenAIChatRequest) *bool {
	if in == nil {
		return nil
	}
	for _, ptr := range []*bool{
		in.IncludeThoughts,
		in.IncludeReasoning,
	} {
		if ptr != nil {
			v := *ptr
			return &v
		}
	}
	if in.Google != nil && in.Google.ThinkingConfig != nil && in.Google.ThinkingConfig.IncludeThoughts != nil {
		v := *in.Google.ThinkingConfig.IncludeThoughts
		return &v
	}
	if in.ExtraBody != nil {
		for _, ptr := range []*bool{
			in.ExtraBody.IncludeThoughts,
			in.ExtraBody.IncludeReasoning,
		} {
			if ptr != nil {
				v := *ptr
				return &v
			}
		}
		if in.ExtraBody.Google != nil && in.ExtraBody.Google.ThinkingConfig != nil && in.ExtraBody.Google.ThinkingConfig.IncludeThoughts != nil {
			v := *in.ExtraBody.Google.ThinkingConfig.IncludeThoughts
			return &v
		}
	}
	thinkOpt := in.Thinking
	if thinkOpt == nil && in.ExtraBody != nil {
		thinkOpt = in.ExtraBody.Thinking
	}
	if thinkOpt != nil {
		switch strings.ToLower(strings.TrimSpace(thinkOpt.Type)) {
		case "enabled":
			tr := true
			return &tr
		case "disabled":
			fa := false
			return &fa
		}
	}
	reasonOpt := in.Reasoning
	if reasonOpt == nil && in.ExtraBody != nil {
		reasonOpt = in.ExtraBody.Reasoning
	}
	if reasonOpt != nil {
		if reasonOpt.Exclude != nil {
			v := !*reasonOpt.Exclude
			return &v
		}
		if reasonOpt.Enabled != nil {
			v := *reasonOpt.Enabled
			return &v
		}
		if strings.TrimSpace(reasonOpt.Effort) != "" || reasonOpt.MaxTokens != nil {
			tr := true
			return &tr
		}
	}
	return nil
}

func resolveOpenAIThinkingConfig(in *OpenAIChatRequest, actualModel string, cfg config.ConfigProvider) (*ThinkingConfig, bool, error) {
	if in == nil {
		return nil, false, nil
	}
	policy := config.RequestPolicyFrom(cfg)
	capInfo, capOK := thinkingCapabilityFor(actualModel)
	supportsThinking := capOK && capInfo.mechanism != ThinkingUnsupported
	inc := resolveOpenAIIncludeThoughts(in)

	var googleTC *ThinkingConfig
	if in.Google != nil && in.Google.ThinkingConfig != nil {
		googleTC = in.Google.ThinkingConfig
	} else if in.ExtraBody != nil && in.ExtraBody.Google != nil && in.ExtraBody.Google.ThinkingConfig != nil {
		googleTC = in.ExtraBody.Google.ThinkingConfig
	}

	effort := strings.TrimSpace(in.ReasoningEffort)
	if effort == "" && in.Reasoning != nil {
		effort = strings.TrimSpace(in.Reasoning.Effort)
	}
	if effort == "" && in.ExtraBody != nil && in.ExtraBody.Reasoning != nil {
		effort = strings.TrimSpace(in.ExtraBody.Reasoning.Effort)
	}
	if effort == "" && googleTC != nil && strings.TrimSpace(googleTC.ThinkingLevel) != "" {
		effort = strings.TrimSpace(googleTC.ThinkingLevel)
	}

	var explicitBudget *int
	if googleTC != nil && googleTC.ThinkingBudget != nil {
		b := *googleTC.ThinkingBudget
		explicitBudget = &b
	} else if in.Thinking != nil && in.Thinking.BudgetTokens != nil {
		b := *in.Thinking.BudgetTokens
		explicitBudget = &b
	} else if in.ExtraBody != nil && in.ExtraBody.Thinking != nil && in.ExtraBody.Thinking.BudgetTokens != nil {
		b := *in.ExtraBody.Thinking.BudgetTokens
		explicitBudget = &b
	} else if in.Reasoning != nil && in.Reasoning.MaxTokens != nil {
		b := *in.Reasoning.MaxTokens
		explicitBudget = &b
	} else if in.ExtraBody != nil && in.ExtraBody.Reasoning != nil && in.ExtraBody.Reasoning.MaxTokens != nil {
		b := *in.ExtraBody.Reasoning.MaxTokens
		explicitBudget = &b
	}

	handleUnsupported := func(errMsg string) (*ThinkingConfig, bool, error) {
		switch policy.UnsupportedThinkingPolicy {
		case config.UnsupportedThinkingDefault:
			return resolveFallbackThinkingForDefault(policy.DefaultThinkingLevel, actualModel, inc, supportsThinking), false, nil
		case config.UnsupportedThinkingRemove:
			return resolveRemovedThinkingStrength(inc, supportsThinking), true, nil
		default:
			return nil, false, errors.New(errMsg)
		}
	}

	// 1. 优先处理字符串思考强度（reasoning_effort / reasoning.effort / google.thinking_config.thinkingLevel）。
	if effort != "" {
		lower := strings.ToLower(effort)
		if lower == "none" {
			// reasoning_effort="none" 不注入思考强度，交给策略层处理。
			if inc != nil && supportsThinking {
				return &ThinkingConfig{IncludeThoughts: inc}, false, nil
			}
			return nil, false, nil
		}
		if lower == "auto" || lower == "automatic" || effort == "自动" {
			if inc != nil && supportsThinking {
				return &ThinkingConfig{IncludeThoughts: inc}, false, nil
			}
			return nil, false, nil
		}
		enum := normalizeThinkingLevelEnum(effort)
		knownEffort := enum == "MINIMAL" || enum == "LOW" || enum == "MEDIUM" || enum == "HIGH" || enum == "XHIGH"
		if !knownEffort {
			return handleUnsupported(fmt.Sprintf("unsupported reasoning_effort %q", effort))
		}
		norm, errMsg := checkThinkingStrengthSupport(&ThinkingConfig{ThinkingLevel: enum, IncludeThoughts: inc}, actualModel)
		if errMsg != "" {
			return handleUnsupported(errMsg)
		}
		return norm, false, nil
	}

	// 2. 其次处理显式预算（thinking.budget_tokens / reasoning.max_tokens / google.thinking_config.thinkingBudget）。
	if explicitBudget != nil {
		norm, errMsg := checkThinkingStrengthSupport(&ThinkingConfig{ThinkingBudget: explicitBudget, IncludeThoughts: inc}, actualModel)
		if errMsg != "" {
			return handleUnsupported(errMsg)
		}
		return norm, false, nil
	}

	// 3. 仅携带 include_thoughts：对支持思考的模型保留，不支持思考的模型忽略。
	if inc != nil && supportsThinking {
		return &ThinkingConfig{IncludeThoughts: inc}, false, nil
	}
	return nil, false, nil
}

// applyTools 映射工具声明与 tool_choice。
func applyTools(out *GeminiRequest, in *OpenAIChatRequest, _ *toolIDMap) error {
	if len(in.Tools) == 0 {
		return nil
	}
	var decls []FunctionDeclaration
	for i := range in.Tools {
		t := &in.Tools[i]
		if !strings.EqualFold(t.Type, "function") {
			continue
		}
		if t.Function.Name == "" {
			return errors.New("tool name must not be empty")
		}
		decls = append(decls, FunctionDeclaration{
			Name:                 t.Function.Name,
			Description:          t.Function.Description,
			ParametersJSONSchema: t.Function.Parameters,
		})
	}
	if len(decls) == 0 {
		return nil
	}
	out.Tools = []Tool{{FunctionDeclarations: decls}}

	// tool_choice：string（none/auto/required）或 object（指定函数）。
	switch v := in.ToolChoice.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "none":
			out.ToolConfig = &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "NONE"}}
		case "required":
			out.ToolConfig = &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: "ANY"}}
		case "auto", "":
			// AUTO 是上游默认值，不显式设置（避免覆盖家族策略的既有注入）。
		default:
			return fmt.Errorf("unsupported tool_choice %q", v)
		}
	case map[string]any:
		if fn, ok := v["function"].(map[string]any); ok {
			name, _ := fn["name"].(string)
			if name == "" {
				return errors.New("tool_choice.function.name must not be empty")
			}
			out.ToolConfig = &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{
				Mode:                 "ANY",
				AllowedFunctionNames: []string{name},
			}}
		}
	}
	return nil
}

package vertex

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

const (
	// 细粒度字符分类定点数权重（单位：百分之一 token，100 = 1 token）。
	weightASCIILetterOrSpace int64 = 25
	weightASCIIDigit         int64 = 95
	weightASCIIPunctOrSymbol int64 = 60
	weightCJKHan             int64 = 68
	weightFullwidthOrKana    int64 = 85
	weightFourByteOrEmoji    int64 = 200
	weightOtherNonASCII      int64 = 75

	turnTemplateTokens    = 4
	builtinToolBaseTokens = 32
)

// EstimateTextTokens 按细粒度字符分类定点数权重估算纯文本的 token 数。
// 总权重按 (w + 50) / 100 四舍五入，非空且权重 > 0 时保底返回 1。
func EstimateTextTokens(text string) int {
	return weightToTokens(textTokenWeight(text))
}

// EstimatePartsTokens 对 parts 做本地 token 估算（导出给 api 层统计输出用量）。
// 同一批 parts 先累加百分位权重再折算，避免短分片逐段舍入误差。
func EstimatePartsTokens(parts []transform.Part) int {
	w, fixed := partsTokenWeightAndFixed(parts)
	return weightToTokens(w) + fixed
}

// EstimateRequestTokens 估算一次请求的输入 token：
// contents（每条 +4 轮次模板开销）+ 非空 systemInstruction（+4）+ tools + generationConfig schema + 多模态分级。
func EstimateRequestTokens(req *transform.GeminiRequest) int {
	if req == nil {
		return 0
	}
	var totalWeight int64
	totalFixed := 0

	for _, cm := range req.Contents {
		totalFixed += turnTemplateTokens
		w, f := partsTokenWeightAndFixed(cm.Parts)
		totalWeight += w
		totalFixed += f
	}
	if req.SystemInstruction != nil {
		w, f := partsTokenWeightAndFixed(req.SystemInstruction.Parts)
		if w > 0 || f > 0 {
			totalWeight += w
			totalFixed += turnTemplateTokens + f
		}
	}
	for _, t := range req.Tools {
		w, f := toolTokenWeightAndFixed(t)
		totalWeight += w
		totalFixed += f
	}
	if req.GenerationConfig != nil {
		totalWeight += jsonTokenWeight(req.GenerationConfig.ResponseSchema)
		totalWeight += jsonTokenWeight(req.GenerationConfig.ResponseJSONSchema)
	}
	return weightToTokens(totalWeight) + totalFixed
}

// RequestInputInspection 汇总一次请求输入文本扫描得到的纯字符数与首个命中关键词。
type RequestInputInspection struct {
	RuneCount      int
	MatchedKeyword string
}

// InspectRequestInput 一次遍历检查 SystemInstruction、Contents 与 Tools（名称/描述），
// 累计纯字符数 RuneCount（utf8.RuneCountInString），并在提供非空 keywords 时按规则顺序记录首个命中的关键词。
// 扫描直接基于反序列化后的实际文本，不受 JSON \uXXXX 转义绕过影响，并防同一 Content 内相邻文本 part 拆分绕过。
func InspectRequestInput(req *transform.GeminiRequest, keywords []string) RequestInputInspection {
	if req == nil {
		return RequestInputInspection{}
	}

	type activeKW struct {
		text string
	}
	active := make([]activeKW, 0, len(keywords))
	maxKWBytes := 0
	for _, kw := range keywords {
		if kw == "" {
			continue
		}
		active = append(active, activeKW{text: kw})
		if len(kw) > maxKWBytes {
			maxKWBytes = len(kw)
		}
	}

	runeCount := 0
	matchedIdx := len(active)

	matchOnly := func(s string) {
		if s == "" || matchedIdx == 0 {
			return
		}
		for i := 0; i < matchedIdx; i++ {
			if strings.Contains(s, active[i].text) {
				matchedIdx = i
				return
			}
		}
	}

	visit := func(s string) {
		if s == "" {
			return
		}
		runeCount += utf8.RuneCountInString(s)
		matchOnly(s)
	}

	var inspectParts func(parts []transform.Part)
	inspectParts = func(parts []transform.Part) {
		// 对同一 Content 中相邻文本 part 维护边界尾部，防止将违禁词拆到多个相邻 text part 绕过。
		prevTail := ""
		for _, p := range parts {
			if p.Text != "" {
				visit(p.Text)
				if maxKWBytes > 1 && matchedIdx > 0 {
					if prevTail != "" {
						headLen := min(len(p.Text), maxKWBytes-1)
						matchOnly(prevTail + p.Text[:headLen])
					}
					if len(p.Text) >= maxKWBytes-1 {
						prevTail = p.Text[len(p.Text)-(maxKWBytes-1):]
					} else {
						combined := prevTail + p.Text
						if len(combined) > maxKWBytes-1 {
							combined = combined[len(combined)-(maxKWBytes-1):]
						}
						prevTail = combined
					}
				}
			} else {
				prevTail = ""
			}
			if p.FunctionCall != nil {
				visit(p.FunctionCall.Name)
				visitAnyText(p.FunctionCall.Args, visit)
			}
			if p.FunctionResponse != nil {
				visit(p.FunctionResponse.Name)
				visitAnyText(p.FunctionResponse.Response, visit)
				if len(p.FunctionResponse.Parts) > 0 {
					inspectParts(p.FunctionResponse.Parts)
				}
			}
			if p.ExecutableCode != nil {
				visit(p.ExecutableCode.Code)
			}
			if p.CodeExecutionResult != nil {
				visit(p.CodeExecutionResult.Output)
			}
		}
	}

	if req.SystemInstruction != nil {
		inspectParts(req.SystemInstruction.Parts)
	}
	for _, cm := range req.Contents {
		inspectParts(cm.Parts)
	}
	for _, t := range req.Tools {
		for _, fd := range t.FunctionDeclarations {
			visit(fd.Name)
			visit(fd.Description)
		}
	}

	res := RequestInputInspection{RuneCount: runeCount}
	if matchedIdx < len(active) {
		res.MatchedKeyword = active[matchedIdx].text
	}
	return res
}

// StreamTokenEstimator 是流式无损定点数 token 累加器。
// 全程按百分之一 token 累加正文/工具权重与思考权重，避免逐 chunk 整除截断归零。
//
// 口径说明（与 expressUsageTokens 及既有 estimateResponseTokens 对齐）：
//   - ContentTokens(): 仅非思考输出（正文、工具调用、代码执行、媒体等），对应 Gemini usageMetadata.candidatesTokenCount。
//   - ThoughtTokens(): 仅思考输出（part.Thought == true），对应 Gemini usageMetadata.thoughtsTokenCount 与 OpenAI reasoning_tokens。
//   - CandidatesTokens(): ContentTokens() + ThoughtTokens()，对应总输出估算（与原 estimateResponseTokens 及 OpenAI completion_tokens 口径一致）。
type StreamTokenEstimator struct {
	contentWeight int64
	contentFixed  int
	thoughtWeight int64
	thoughtFixed  int
}

// NewStreamTokenEstimator 创建一个空的流式 token 累加器。
func NewStreamTokenEstimator() *StreamTokenEstimator {
	return &StreamTokenEstimator{}
}

// ObserveChunk 将单个流式响应帧中的所有 candidate parts 累加到定点数权重中。
func (e *StreamTokenEstimator) ObserveChunk(chunk *transform.GeminiChunk) {
	if e == nil || chunk == nil {
		return
	}
	for _, cand := range chunk.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		e.ObserveParts(cand.Content.Parts)
	}
}

// ObserveParts 将一组 parts 按是否思考分别累加到 contentWeight 与 thoughtWeight 中。
func (e *StreamTokenEstimator) ObserveParts(parts []transform.Part) {
	if e == nil || len(parts) == 0 {
		return
	}
	for _, p := range parts {
		w, f := singlePartTokenWeightAndFixed(p)
		if p.Thought {
			e.thoughtWeight += w
			e.thoughtFixed += f
		} else {
			e.contentWeight += w
			e.contentFixed += f
		}
	}
}

// ObserveText 将附加文本（例如超时收尾提示文本）累加到非思考输出权重中。
func (e *StreamTokenEstimator) ObserveText(text string) {
	if e == nil || text == "" {
		return
	}
	e.contentWeight += textTokenWeight(text)
}

// ContentTokens 返回非思考输出（正文、工具调用、代码、媒体等）的估算 token 数。
// 构造 Gemini usageMetadata 时可将其填入 candidatesTokenCount（配合 thoughtsTokenCount）。
func (e *StreamTokenEstimator) ContentTokens() int {
	if e == nil {
		return 0
	}
	return weightToTokens(e.contentWeight) + e.contentFixed
}

// ThoughtTokens 返回思考内容（part.Thought == true）的估算 token 数。
// 构造 Gemini usageMetadata 时填入 thoughtsTokenCount，OpenAI 时填入 completion_tokens_details.reasoning_tokens。
func (e *StreamTokenEstimator) ThoughtTokens() int {
	if e == nil {
		return 0
	}
	return weightToTokens(e.thoughtWeight) + e.thoughtFixed
}

// CandidatesTokens 返回总输出估算 token 数（ContentTokens() + ThoughtTokens()）。
// 与原 estimateResponseTokens 及 OpenAI completion_tokens / 本地 candTok 累加口径完全一致。
func (e *StreamTokenEstimator) CandidatesTokens() int {
	if e == nil {
		return 0
	}
	return e.ContentTokens() + e.ThoughtTokens()
}

// toolTokenWeightAndFixed 估算单个工具声明的权重与固定开销。
func toolTokenWeightAndFixed(t transform.Tool) (int64, int) {
	var weight int64
	fixed := 0
	for _, fd := range t.FunctionDeclarations {
		weight += textTokenWeight(fd.Name)
		weight += textTokenWeight(fd.Description)
		weight += jsonTokenWeight(fd.Parameters)
		weight += jsonTokenWeight(fd.ParametersJSONSchema)
		weight += jsonTokenWeight(fd.Response)
		weight += jsonTokenWeight(fd.ResponseJSONSchema)
	}
	// 内置工具（googleSearch / codeExecution 等）无显式声明体，按固定开销估算。
	if t.GoogleSearch != nil || t.GoogleSearchRetrieval != nil || t.CodeExecution != nil ||
		t.Retrieval != nil || t.URLContext != nil || t.ComputerUse != nil ||
		t.MCPTool != nil || t.FileSearch != nil || t.GoogleMaps != nil {
		fixed += builtinToolBaseTokens
	}
	return weight, fixed
}

// estimateTokensTyped 对强类型 contents 进行纯本地 token 估算（含每条 Content 的 +4 轮次模板开销）。
func estimateTokensTyped(contents []transform.Content) int {
	var totalWeight int64
	totalFixed := 0
	for _, cm := range contents {
		totalFixed += turnTemplateTokens
		w, f := partsTokenWeightAndFixed(cm.Parts)
		totalWeight += w
		totalFixed += f
	}
	return weightToTokens(totalWeight) + totalFixed
}

// partsTokenWeightAndFixed 统计一组 parts 的百分位文本权重与多模态固定 token。
func partsTokenWeightAndFixed(parts []transform.Part) (int64, int) {
	var weight int64
	fixed := 0
	for _, p := range parts {
		w, f := singlePartTokenWeightAndFixed(p)
		weight += w
		fixed += f
	}
	return weight, fixed
}

// singlePartTokenWeightAndFixed 统计单个 part 的文本定点数权重与多模态固定 token。
func singlePartTokenWeightAndFixed(p transform.Part) (int64, int) {
	var weight int64
	fixed := 0
	if p.Text != "" {
		weight += textTokenWeight(p.Text)
	}
	if p.InlineData != nil || p.FileData != nil {
		fixed += estimateMediaTokens(p.InlineData, p.FileData)
	}
	if p.FunctionCall != nil {
		weight += textTokenWeight(p.FunctionCall.Name)
		weight += jsonTokenWeight(p.FunctionCall.Args)
	}
	if p.FunctionResponse != nil {
		weight += textTokenWeight(p.FunctionResponse.Name)
		weight += jsonTokenWeight(p.FunctionResponse.Response)
		if len(p.FunctionResponse.Parts) > 0 {
			w, f := partsTokenWeightAndFixed(p.FunctionResponse.Parts)
			weight += w
			fixed += f
		}
	}
	if p.ExecutableCode != nil {
		weight += textTokenWeight(p.ExecutableCode.Code)
		weight += textTokenWeight(p.ExecutableCode.CodeLanguage)
	}
	if p.CodeExecutionResult != nil {
		weight += textTokenWeight(p.CodeExecutionResult.Output)
	}
	return weight, fixed
}

// estimateMediaTokens 按 MIME 类型与估算解码字节数对内联或文件媒体进行分级 token 估算。
func estimateMediaTokens(inline *transform.InlineData, file *transform.FileData) int {
	var mime string
	var decodedBytes int64
	hasInlineData := false

	if inline != nil {
		mime = normalizeMediaMIME(inline.MimeType)
		if len(inline.Data) > 0 {
			hasInlineData = true
			decodedBytes = int64(len(inline.Data)) * 3 / 4
		}
	} else if file != nil {
		mime = normalizeMediaMIME(file.MimeType)
	}

	switch {
	case strings.HasPrefix(mime, "image/"):
		if !hasInlineData {
			return 258
		}
		switch {
		case decodedBytes <= 128*1024:
			return 258
		case decodedBytes <= 512*1024:
			return 516
		case decodedBytes <= 1536*1024:
			return 774
		default:
			return 1032
		}
	case mime == "application/pdf":
		if !hasInlineData {
			return 258
		}
		pages := int(decodedBytes/(60*1024) + 1)
		if pages < 1 {
			pages = 1
		}
		if pages > 200 {
			pages = 200
		}
		return pages * 258
	case strings.HasPrefix(mime, "audio/"):
		if !hasInlineData {
			return 256
		}
		// 约 16KB ≈ 1s，每秒 32 token（等价 decodedBytes / 512），保底 256。
		tok := int(decodedBytes * 32 / (16 * 1024))
		if tok < 256 {
			return 256
		}
		return tok
	case strings.HasPrefix(mime, "video/"):
		return 512
	default:
		return 258
	}
}

func normalizeMediaMIME(raw string) string {
	mime := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(mime, ';'); idx >= 0 {
		mime = strings.TrimSpace(mime[:idx])
	}
	return mime
}

// jsonTokenWeight 计算任意值序列化后的百分位定点数权重；nil 返回 0，字符串直接按文本计权。
func jsonTokenWeight(v any) int64 {
	if v == nil {
		return 0
	}
	if s, ok := v.(string); ok {
		return textTokenWeight(s)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return textTokenWeight(string(b))
}

// textTokenWeight 计算文本的百分位定点数 token 权重（100 = 1 token）。
func textTokenWeight(text string) int64 {
	var total int64
	for _, r := range text {
		switch {
		case r <= 127:
			switch {
			case (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == ' ' || r == '\t' || r == '\n' || r == '\r':
				total += weightASCIILetterOrSpace
			case r >= '0' && r <= '9':
				total += weightASCIIDigit
			default:
				total += weightASCIIPunctOrSymbol
			}
		case r > 0xFFFF:
			total += weightFourByteOrEmoji
		case unicode.Is(unicode.Han, r):
			total += weightCJKHan
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) ||
			(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF):
			total += weightFullwidthOrKana
		default:
			total += weightOtherNonASCII
		}
	}
	return total
}

func weightToTokens(w int64) int {
	if w <= 0 {
		return 0
	}
	tok := int((w + 50) / 100)
	if tok < 1 {
		return 1
	}
	return tok
}

// visitAnyText 递归提取任意 JSON 解码值中的真实文本段（保留反序列化后的原始字符，避免 JSON HTML 转义绕过）。
func visitAnyText(v any, visit func(string)) {
	if v == nil {
		return
	}
	switch x := v.(type) {
	case string:
		visit(x)
	case []any:
		for _, elem := range x {
			visitAnyText(elem, visit)
		}
	case map[string]any:
		if len(x) == 0 {
			return
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			visit(k)
			visitAnyText(x[k], visit)
		}
	case json.RawMessage:
		if len(x) == 0 {
			return
		}
		var decoded any
		if json.Unmarshal(x, &decoded) == nil {
			visitAnyText(decoded, visit)
		} else {
			visit(string(x))
		}
	default:
		if s := marshalNoEscapeHTML(x); s != "" {
			visit(s)
		}
	}
}

func marshalNoEscapeHTML(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

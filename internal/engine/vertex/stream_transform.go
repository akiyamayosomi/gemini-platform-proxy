package vertex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

// finishReasonUnspecified 是部分流式增量帧携带的 protobuf 默认值（无意义）。
// 绝不能据此提前结束流；只有 finishReason 非空且 != FINISH_REASON_UNSPECIFIED 才视为终帧。
const finishReasonUnspecified = "FINISH_REASON_UNSPECIFIED"

var jsonNullBytes = []byte("null")

// expressCandidateFrame 在单趟解码中同时捕获标准 Candidate 与候选级续传令牌，
// 值嵌入 transform.Candidate 以消除额外堆分配并保持空对象 `{}` 解出非 nil 候选。
type expressCandidateFrame struct {
	transform.Candidate
	ContinuationToken      json.RawMessage `json:"continuationToken"`
	ContinuationTokenSnake json.RawMessage `json:"continuation_token"`
}

// expressStreamFrame 合并 Express SSE 单帧的错误探测、续传令牌提取、元数据真值过滤
// 与候选内容解码为一次 json.Unmarshal，彻底消除每帧多次重复扫描解析。
type expressStreamFrame struct {
	Error                  json.RawMessage          `json:"error"`
	Candidates             []*expressCandidateFrame `json:"candidates"`
	PromptFeedbackRaw      json.RawMessage          `json:"promptFeedback"`
	UsageMetadataRaw       json.RawMessage          `json:"usageMetadata"`
	ModelVersion           string                   `json:"modelVersion"`
	CreateTime             string                   `json:"createTime"`
	ResponseID             string                   `json:"responseId"`
	ModelStatus            string                   `json:"modelStatus"`
	ContinuationToken      json.RawMessage          `json:"continuationToken"`
	ContinuationTokenSnake json.RawMessage          `json:"continuation_token"`
}

type expressDecodedFrame struct {
	Chunk             *transform.GeminiChunk
	ContinuationToken string
	HasError          bool
}

// decodeExpressFrame 对单条 Vertex Express JSON 帧执行单趟解码：
//   - 合法常规帧仅做 1 次 json.Unmarshal（有 usageMetadata/promptFeedback 时再解对应小对象）；
//   - 语法非法的畸形帧在冷路径返回脱敏协议错误（仅含 raw_len，绝不回显原始负载与令牌）；
//   - 语法合法但结构畸形（如 text 为嵌套数组）在冷路径安全回退 decodeChunkLegacy。
func decodeExpressFrame(raw []byte, preserveToolMarkers bool) (*expressDecodedFrame, error) {
	var frame expressStreamFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		if !json.Valid(raw) {
			return nil, NewNetworkError(fmt.Errorf("streamScan: invalid JSON object from upstream (protocol error), raw_len=%d",
				len(raw)))
		}
		token := extractContinuationToken(raw)
		var errProbe struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &errProbe) == nil && isJSONNonNull(errProbe.Error) {
			return &expressDecodedFrame{ContinuationToken: token, HasError: true}, nil
		}
		return &expressDecodedFrame{
			Chunk:             decodeChunkLegacy(raw),
			ContinuationToken: token,
		}, nil
	}

	token := frame.continuationToken()
	if isJSONNonNull(frame.Error) {
		return &expressDecodedFrame{ContinuationToken: token, HasError: true}, nil
	}

	chunk, ok := frame.toGeminiChunk(preserveToolMarkers)
	if !ok {
		return &expressDecodedFrame{
			Chunk:             decodeChunkLegacy(raw),
			ContinuationToken: token,
		}, nil
	}
	return &expressDecodedFrame{
		Chunk:             chunk,
		ContinuationToken: token,
	}, nil
}

func (f *expressStreamFrame) continuationToken() string {
	for _, cf := range f.Candidates {
		if cf == nil {
			continue
		}
		if tok := readJSONString(cf.ContinuationToken); tok != "" {
			return tok
		}
		if tok := readJSONString(cf.ContinuationTokenSnake); tok != "" {
			return tok
		}
	}
	if tok := readJSONString(f.ContinuationToken); tok != "" {
		return tok
	}
	return readJSONString(f.ContinuationTokenSnake)
}

func (f *expressStreamFrame) toGeminiChunk(preserveToolMarkers bool) (*transform.GeminiChunk, bool) {
	chunk := transform.GeminiChunk{
		ModelVersion: f.ModelVersion,
		CreateTime:   f.CreateTime,
		ResponseID:   f.ResponseID,
		ModelStatus:  f.ModelStatus,
	}
	if rawTruthy(f.UsageMetadataRaw) {
		if err := json.Unmarshal(f.UsageMetadataRaw, &chunk.UsageMetadata); err != nil {
			return nil, false
		}
	}
	if rawTruthy(f.PromptFeedbackRaw) {
		if err := json.Unmarshal(f.PromptFeedbackRaw, &chunk.PromptFeedback); err != nil {
			return nil, false
		}
	}
	if f.Candidates != nil {
		cands := make([]*transform.Candidate, 0, len(f.Candidates))
		for _, cf := range f.Candidates {
			if cf == nil {
				continue
			}
			cand := &cf.Candidate
			cleanCandidateParts(cand, preserveToolMarkers)
			cands = append(cands, cand)
		}
		chunk.Candidates = cands
	}
	if chunkEmpty(&chunk) {
		return nil, true
	}
	return &chunk, true
}

func cleanCandidateParts(cand *transform.Candidate, preserveToolMarkers bool) {
	if cand.Content == nil || cand.Content.Parts == nil {
		return
	}
	parts := cand.Content.Parts[:0]
	for i := range cand.Content.Parts {
		fc := cand.Content.Parts[i].FunctionCall
		if preserveToolMarkers && fc != nil && fc.Name == "" && fc.Args == nil && fc.PartialArgs == nil && fc.WillContinue == nil {
			fc.TransportPending = true
			parts = append(parts, cand.Content.Parts[i])
			continue
		}
		if cleanTypedPart(&cand.Content.Parts[i]) {
			parts = append(parts, cand.Content.Parts[i])
		}
	}
	cand.Content.Parts = parts
	if cand.Content.Role == "" {
		cand.Content.Role = "model"
	}
}

// decodeChunkTyped 把上游 chunk 载荷单趟解码为强类型 GeminiChunk（快路径）。
//
// 结构不匹配（畸形嵌套：text 非字符串、args 为数字等）时自动回退 legacy map 路径
// （parseJSONObject → extractChunk → mapToGeminiChunk），完整保留清洗语义。
// 返回 nil 表示空帧（等价 extractChunk 返回 nil）。
func decodeChunkTyped(payload []byte, preserveToolMarkers ...bool) *transform.GeminiChunk {
	var frame expressStreamFrame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return decodeChunkLegacy(payload)
	}
	preserve := len(preserveToolMarkers) > 0 && preserveToolMarkers[0]
	chunk, ok := frame.toGeminiChunk(preserve)
	if !ok {
		return decodeChunkLegacy(payload)
	}
	return chunk
}

// decodeChunkLegacy 使用通用 map 解析并提取非标准嵌套结构的流式分片。
func decodeChunkLegacy(payload []byte) *transform.GeminiChunk {
	obj := parseJSONObject(payload)
	if obj == nil {
		return nil
	}
	chunk := extractChunk(obj)
	if chunk == nil {
		return nil
	}
	return mapToGeminiChunk(chunk)
}

// chunkEmpty 判定 chunk 是否为空帧（等价 extractChunk 返回 nil 的情形）。
// 注意：非 nil 空 candidates 列表（上游发 []）不算空帧，必须保留。
func chunkEmpty(ch *transform.GeminiChunk) bool {
	if ch == nil {
		return true
	}
	return ch.Candidates == nil && ch.UsageMetadata == nil && ch.PromptFeedback == nil &&
		ch.ModelVersion == "" && ch.ResponseID == "" && ch.CreateTime == ""
}

// trimJSONSpace 去除字节切片首尾的 RFC 8259 空白字符（零分配）。
func trimJSONSpace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\n' || b[start] == '\r') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\n' || b[end-1] == '\r') {
		end--
	}
	return b[start:end]
}

// isJSONNonNull 判定 RawMessage 非空且非 JSON null（零分配）。
func isJSONNonNull(raw json.RawMessage) bool {
	b := trimJSONSpace(raw)
	return len(b) > 0 && !bytes.Equal(b, jsonNullBytes)
}

// readJSONString 从 RawMessage 提取非空 JSON 字符串；无转义符时直接切片转串免一次 json.Unmarshal。
func readJSONString(raw json.RawMessage) string {
	if len(raw) <= 2 {
		return ""
	}
	b := trimJSONSpace(raw)
	if len(b) <= 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return ""
	}
	inner := b[1 : len(b)-1]
	if bytes.IndexByte(inner, '\\') == -1 {
		return string(inner)
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		return s
	}
	return ""
}

// rawTruthy 纯字节快判 RawMessage 真值（零反射零分配），语义与 jsonx.Truthy 完全一致：
// 空字节 / null / false / 数值 0（含 -0、0.0、0e0 等）/ 空对象 / 空数组 / 空串 / 非法字面量为假，其余为真。
func rawTruthy(raw json.RawMessage) bool {
	b := trimJSONSpace(raw)
	if len(b) == 0 {
		return false
	}
	switch b[0] {
	case 'n', 'f':
		return false
	case 't':
		return len(b) == 4 && b[1] == 'r' && b[2] == 'u' && b[3] == 'e'
	case '"':
		return len(b) > 2 && b[len(b)-1] == '"'
	case '{':
		if len(b) < 2 || b[len(b)-1] != '}' {
			return false
		}
		inner := trimJSONSpace(b[1 : len(b)-1])
		return len(inner) > 0 && inner[0] == '"'
	case '[':
		if len(b) < 2 || b[len(b)-1] != ']' {
			return false
		}
		return len(trimJSONSpace(b[1:len(b)-1])) > 0
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return jsonNumberNonZero(b)
	default:
		return false
	}
}

// jsonNumberNonZero 严格按 RFC 8259 校验 JSON 数字并判断其值是否非零（零分配）。
func jsonNumberNonZero(b []byte) bool {
	i := 0
	if b[i] == '-' {
		i++
		if i >= len(b) {
			return false
		}
	}
	if b[i] < '0' || b[i] > '9' {
		return false
	}
	nonZero := false
	if b[i] == '0' {
		i++
		if i < len(b) && b[i] >= '0' && b[i] <= '9' {
			return false
		}
	} else {
		nonZero = true
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	if i < len(b) && b[i] == '.' {
		i++
		if i >= len(b) || b[i] < '0' || b[i] > '9' {
			return false
		}
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			if b[i] != '0' {
				nonZero = true
			}
			i++
		}
	}
	if i < len(b) && (b[i] == 'e' || b[i] == 'E') {
		i++
		if i < len(b) && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if i >= len(b) || b[i] < '0' || b[i] > '9' {
			return false
		}
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	}
	return i == len(b) && nonZero
}

// cleanTypedPart 清洗单个 typed part，严格镜像 cleanPart 的删除规则。
// 返回 false 表示该 part 应被丢弃（等价 cleanPart 返回 nil）。
func cleanTypedPart(p *transform.Part) bool {
	// fileData：仅在 uri 与 mimeType 均为空时移除。
	if p.FileData != nil && p.FileData.FileURI == "" && p.FileData.MimeType == "" {
		p.FileData = nil
	}

	// functionCall：name 和 args 都为空/无意义时移除；否则规范化 args。
	if p.FunctionCall != nil {
		hasName := p.FunctionCall.Name != ""
		hasArgs := false
		switch a := p.FunctionCall.Args.(type) {
		case map[string]any:
			hasArgs = len(a) > 0
		case string:
			// 非空字符串 args（含未闭合分片 JSON）视为有效载荷保留。
			hasArgs = a != ""
		}
		if !hasName && !hasArgs && p.FunctionCall.PartialArgs == nil && p.FunctionCall.WillContinue == nil {
			p.FunctionCall = nil
		} else if hasName {
			switch a := p.FunctionCall.Args.(type) {
			case nil:
				if p.FunctionCall.PartialArgs == nil && p.FunctionCall.WillContinue == nil {
					p.FunctionCall.Args = map[string]any{}
				}
			case string:
				if a != "" {
					var parsed any
					if err := json.Unmarshal([]byte(a), &parsed); err == nil {
						if m, ok := parsed.(map[string]any); ok && m != nil {
							p.FunctionCall.Args = m
						} else if parsed == nil {
							p.FunctionCall.Args = map[string]any{}
						} else {
							p.FunctionCall.Args = map[string]any{"value": parsed}
						}
					} else {
						// 解析失败的 args 一律保留原文：上游（含普通工具）会以增量分片
						// 下发半截 JSON，清洗层无上下文拼不出完整对象，清成 {} 会让分片
						// 在源头就不可恢复。非流式由聚合层按"快照覆盖/分片追加"归并，
						// 真流式由客户端按标准契约自行拼接。
						p.FunctionCall.Args = a
					}
				} else {
					p.FunctionCall.Args = map[string]any{}
				}
			}
		}
	}

	// functionResponse：name 和 response 都为空时移除；否则规范化 response。
	if p.FunctionResponse != nil {
		hasName := p.FunctionResponse.Name != ""
		hasResp := false
		switch r := p.FunctionResponse.Response.(type) {
		case map[string]any:
			hasResp = len(r) > 0
		case string:
			hasResp = r != ""
		case nil:
		default:
			hasResp = true
		}
		if !hasName && !hasResp {
			p.FunctionResponse = nil
		} else if m, ok := p.FunctionResponse.Response.(map[string]any); !ok || m == nil {
			if p.FunctionResponse.Response == nil {
				p.FunctionResponse.Response = map[string]any{}
			} else {
				p.FunctionResponse.Response = map[string]any{"result": p.FunctionResponse.Response}
			}
		}
	}

	// inlineData：data 为空时移除。
	if p.InlineData != nil && p.InlineData.Data == "" {
		p.InlineData = nil
	}

	// 全零判定：任一字段非零值即保留（等价 len(cleaned) == 0 判 nil）。
	if p.Text != "" || p.Thought || p.ThoughtSignature != "" || p.InlineData != nil ||
		p.FileData != nil || p.FunctionCall != nil || p.FunctionResponse != nil ||
		p.ExecutableCode != nil || p.CodeExecutionResult != nil || p.VideoMetadata != nil ||
		(p.MediaResolution != nil && p.MediaResolution != "") {
		return true
	}
	return false
}

// chunkFinishReasonTyped 取 chunk 的 candidates[0].finishReason。
// Candidates[0] 可能为 nil（legacy map 回退对 candidates:[null] 的原样透传），必须防御。
func chunkFinishReasonTyped(chunk *transform.GeminiChunk) string {
	if chunk == nil || len(chunk.Candidates) == 0 || chunk.Candidates[0] == nil {
		return ""
	}
	return chunk.Candidates[0].FinishReason
}

// isValidContentChunkTyped 检查强类型 chunk 是否包含有效生成内容或真实 finishReason。
// 接收可选 model 参数，若未传 model 则默认按文本家族处理。
func isValidContentChunkTyped(chunk *transform.GeminiChunk, model ...string) bool {
	m := ""
	if len(model) > 0 {
		m = model[0]
	}
	return transform.SharedModelFamilyRouter().For(m).IsValidChunk(chunk)
}

// extractTextRecursive 从嵌套结构中递归提取纯文本，防止无限递归（depth>20 截断）。
func extractTextRecursive(val any, depth int) string {
	if depth > 20 {
		s := toStr(val)
		if len(s) > 500 {
			return s[:500]
		}
		return s
	}
	switch v := val.(type) {
	case string:
		return v
	case map[string]any:
		if t, ok := v["text"]; ok {
			return extractTextRecursive(t, depth+1)
		}
		return ""
	case []any:
		var sb strings.Builder
		for _, item := range v {
			if t := extractTextRecursive(item, depth+1); t != "" {
				sb.WriteString(t)
			}
		}
		return sb.String()
	default:
		return ""
	}
}

package vertex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

func TestEstimateTextTokens_FineGrainedWeights(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{name: "empty", text: "", want: 0},
		// 单个 ASCII 字母权重 25 -> 非空保底 1
		{name: "single ascii letter floor 1", text: "a", want: 1},
		// "hello world" = 11 * 25 = 275 -> (275+50)/100 = 3
		{name: "ascii letters and space", text: "hello world", want: 3},
		// "0123456789" = 10 * 95 = 950 -> (950+50)/100 = 10
		{name: "ascii digits", text: "0123456789", want: 10},
		// "{}[]():;," = 9 * 60 = 540 -> (540+50)/100 = 5
		{name: "ascii code punctuation", text: "{}[]():;,", want: 5},
		// "你好世界" = 4 * 68 = 272 -> (272+50)/100 = 3
		{name: "cjk han", text: "你好世界", want: 3},
		// "，。！？" (CJK 标点 + 全角标点) = 4 * 85 = 340 -> (340+50)/100 = 3
		{name: "fullwidth punctuation", text: "，。！？", want: 3},
		// "こんにちはカタカナ한글" = 11 * 85 = 935 -> (935+50)/100 = 9
		{name: "kana and hangul", text: "こんにちはカタカナ한글", want: 9},
		// "😀🚀" = 2 * 200 = 400 -> 4
		{name: "emoji 4-byte utf8", text: "😀🚀", want: 4},
		// "αβγδ" (希腊字母，其他非 ASCII) = 4 * 75 = 300 -> 3
		{name: "other non-ascii", text: "αβγδ", want: 3},
		// 混合代码片段: `{"id":123}` => 4 个标点(240) + 2 个字母(50) + 3 个数字(285) + 1 个冒号(60) = 635 -> 6
		{name: "json snippet", text: `{"id":123}`, want: 6},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EstimateTextTokens(c.text); got != c.want {
				t.Errorf("EstimateTextTokens(%q)=%d, want %d", c.text, got, c.want)
			}
		})
	}
}

func TestEstimateRequestTokens_StructureAndMultimodal(t *testing.T) {
	if got := EstimateRequestTokens(nil); got != 0 {
		t.Fatalf("nil req=%d, want 0", got)
	}
	if got := EstimateRequestTokens(&transform.GeminiRequest{}); got != 0 {
		t.Fatalf("empty req=%d, want 0", got)
	}

	// 单条 content (+4) + 非空 systemInstruction (+4) + 文本权重合并
	// system "你好" = 136; user "hi" = 50; total weight = 186 -> 2; fixed = 4 + 4 = 8 => 10
	reqBasic := &transform.GeminiRequest{
		SystemInstruction: &transform.Content{Parts: []transform.Part{{Text: "你好"}}},
		Contents:          []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}},
	}
	if got := EstimateRequestTokens(reqBasic); got != 10 {
		t.Fatalf("basic req=%d, want 10", got)
	}

	// 空 systemInstruction 不加 +4
	reqEmptySys := &transform.GeminiRequest{
		SystemInstruction: &transform.Content{Parts: []transform.Part{{Text: ""}}},
		Contents:          []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hello world"}}}},
	}
	// weight = 275 -> 3; fixed = 4 => 7
	if got := EstimateRequestTokens(reqEmptySys); got != 7 {
		t.Fatalf("empty system req=%d, want 7", got)
	}

	// Tools + GenerationConfig.ResponseSchema & ResponseJSONSchema 均应计入
	baseReq := &transform.GeminiRequest{
		Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "go"}}}},
	}
	withSchemaAndTools := &transform.GeminiRequest{
		Contents: baseReq.Contents,
		Tools: []transform.Tool{{
			FunctionDeclarations: []transform.FunctionDeclaration{{
				Name:        "get_weather",
				Description: "查询指定城市的天气情况",
				Parameters:  map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}},
			}},
			GoogleSearch: &transform.GoogleSearch{},
		}},
		GenerationConfig: &transform.GenerationConfig{
			ResponseSchema:     map[string]any{"type": "object", "properties": map[string]any{"temp": map[string]any{"type": "number"}}},
			ResponseJSONSchema: map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
	}
	baseTok := EstimateRequestTokens(baseReq)
	richTok := EstimateRequestTokens(withSchemaAndTools)
	if richTok <= baseTok+32 {
		t.Fatalf("expected tools+schema to significantly increase tokens: base=%d rich=%d", baseTok, richTok)
	}

	// 多模态分级验证
	b64ForBytes := func(rawBytes int) string {
		// decodedBytes = len(data) * 3 / 4 => len(data) = ceil(rawBytes * 4 / 3)
		n := (rawBytes*4 + 2) / 3
		return strings.Repeat("A", n)
	}
	mediaCases := []struct {
		name   string
		inline *transform.InlineData
		file   *transform.FileData
		want   int
	}{
		{name: "image fileData no inline", file: &transform.FileData{MimeType: "image/jpeg", FileURI: "gs://a/b.jpg"}, want: 258},
		{name: "image inline empty data", inline: &transform.InlineData{MimeType: "image/png", Data: ""}, want: 258},
		{name: "image <=128KB", inline: &transform.InlineData{MimeType: "image/png", Data: b64ForBytes(100 * 1024)}, want: 258},
		{name: "image <=512KB", inline: &transform.InlineData{MimeType: "image/webp", Data: b64ForBytes(300 * 1024)}, want: 516},
		{name: "image <=1.5MB", inline: &transform.InlineData{MimeType: "image/png; charset=binary", Data: b64ForBytes(1024 * 1024)}, want: 774},
		{name: "image >1.5MB", inline: &transform.InlineData{MimeType: "image/png", Data: b64ForBytes(2 * 1024 * 1024)}, want: 1032},
		{name: "pdf no data", file: &transform.FileData{MimeType: "application/pdf", FileURI: "gs://a/doc.pdf"}, want: 258},
		{name: "pdf ~120KB -> 3 pages", inline: &transform.InlineData{MimeType: "application/pdf", Data: b64ForBytes(120 * 1024)}, want: 3 * 258},
		{name: "pdf huge clamped 200 pages", inline: &transform.InlineData{MimeType: "application/pdf", Data: b64ForBytes(20 * 1024 * 1024)}, want: 200 * 258},
		{name: "audio no data floor 256", file: &transform.FileData{MimeType: "audio/mpeg", FileURI: "gs://a/s.mp3"}, want: 256},
		{name: "audio small floor 256", inline: &transform.InlineData{MimeType: "audio/wav", Data: b64ForBytes(32 * 1024)}, want: 256},
		{name: "audio 10s (160KB) -> 320", inline: &transform.InlineData{MimeType: "audio/mp3", Data: b64ForBytes(160 * 1024)}, want: 320},
		{name: "video floor 512", file: &transform.FileData{MimeType: "video/mp4", FileURI: "gs://a/v.mp4"}, want: 512},
		{name: "unknown mime 258", inline: &transform.InlineData{MimeType: "application/octet-stream", Data: "AAAA"}, want: 258},
	}
	for _, mc := range mediaCases {
		t.Run(mc.name, func(t *testing.T) {
			got := EstimatePartsTokens([]transform.Part{{InlineData: mc.inline, FileData: mc.file}})
			if got != mc.want {
				t.Errorf("EstimatePartsTokens(%s)=%d, want %d", mc.name, got, mc.want)
			}
		})
	}

	// inlineData 与 fileData 同时存在时互斥按 inlineData 估算
	gotBoth := EstimatePartsTokens([]transform.Part{{
		InlineData: &transform.InlineData{MimeType: "image/png", Data: b64ForBytes(300 * 1024)},
		FileData:   &transform.FileData{MimeType: "video/mp4", FileURI: "gs://a/b.mp4"},
	}})
	if gotBoth != 516 {
		t.Fatalf("inlineData should take precedence over fileData, got %d, want 516", gotBoth)
	}
}

func TestInspectRequestInput_RuneCountAndKeywords(t *testing.T) {
	if got := InspectRequestInput(nil, []string{"a"}); got != (RequestInputInspection{}) {
		t.Fatalf("nil req=%+v, want zero", got)
	}

	// 1. 模拟客户端通过 JSON \uXXXX 转义绕过：反序列化后仍准确命中违禁词
	rawJSON := `{"systemInstruction":{"parts":[{"text":"你是助手"}]},"contents":[{"role":"user","parts":[{"text":"请输出\u8fdd\u7981\u8bcd并解释"}]}]}`
	var reqEscaped transform.GeminiRequest
	if err := json.Unmarshal([]byte(rawJSON), &reqEscaped); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	insp := InspectRequestInput(&reqEscaped, []string{"", "安全词", "违禁词"})
	if insp.MatchedKeyword != "违禁词" {
		t.Fatalf("Unicode 转义后应命中违禁词, got %q", insp.MatchedKeyword)
	}
	// "你是助手"(4) + "请输出违禁词并解释"(9) = 13 runes
	if insp.RuneCount != 13 {
		t.Fatalf("RuneCount=%d, want 13", insp.RuneCount)
	}

	// 2. 跨相邻 text part 拆分绕过拦截，且 RuneCount 不重复计入
	reqSplit := &transform.GeminiRequest{
		Contents: []transform.Content{{
			Role: "user",
			Parts: []transform.Part{
				{Text: "不要说违"},
				{Text: "禁词好吗"},
			},
		}},
	}
	inspSplit := InspectRequestInput(reqSplit, []string{"违禁词"})
	if inspSplit.MatchedKeyword != "违禁词" {
		t.Fatalf("跨相邻 part 拆分应仍命中违禁词, got %q", inspSplit.MatchedKeyword)
	}
	if inspSplit.RuneCount != 8 {
		t.Fatalf("RuneCount=%d, want 8", inspSplit.RuneCount)
	}

	// 3. 覆盖 FunctionCall、FunctionResponse（含嵌套 Parts）、ExecutableCode、CodeExecutionResult、Tools 名称/描述，
	// 并验证按 keywords 顺序返回最靠前的命中项（即使靠后的关键词先出现在文本中）。
	reqFull := &transform.GeminiRequest{
		Contents: []transform.Content{
			{
				Role: "model",
				Parts: []transform.Part{
					{FunctionCall: &transform.FunctionCall{
						Name: "run_query",
						Args: map[string]any{"sql": "SELECT <tag> FROM second_kw"},
					}},
					{ExecutableCode: &transform.ExecutableCode{Code: "print('code_body')"}},
				},
			},
			{
				Role: "function",
				Parts: []transform.Part{
					{FunctionResponse: &transform.FunctionResponse{
						Name:     "run_query",
						Response: map[string]any{"result": "ok"},
						Parts:    []transform.Part{{Text: "nested_part"}},
					}},
					{CodeExecutionResult: &transform.CodeExecutionResult{Output: "exec_out"}},
				},
			},
		},
		Tools: []transform.Tool{{
			FunctionDeclarations: []transform.FunctionDeclaration{{
				Name:        "special_tool",
				Description: "触发 first_kw 的工具说明",
			}},
		}},
	}
	inspOrder := InspectRequestInput(reqFull, []string{"first_kw", "second_kw", "<tag>"})
	if inspOrder.MatchedKeyword != "first_kw" {
		t.Fatalf("应按规则顺序优先返回 first_kw, got %q", inspOrder.MatchedKeyword)
	}
	if inspOrder.RuneCount <= 0 {
		t.Fatalf("RuneCount 应大于 0, got %d", inspOrder.RuneCount)
	}
	// 验证 HTML 特殊字符 <tag> 不会被 JSON 转义漏检
	inspHTML := InspectRequestInput(reqFull, []string{"<tag>"})
	if inspHTML.MatchedKeyword != "<tag>" {
		t.Fatalf("Args 中的 <tag> 不应因 HTML 转义漏检, got %q", inspHTML.MatchedKeyword)
	}
}

func TestStreamTokenEstimator_LosslessAccumulation(t *testing.T) {
	// nil 安全
	var nilEst *StreamTokenEstimator
	nilEst.ObserveChunk(&transform.GeminiChunk{})
	nilEst.ObserveText("abc")
	if nilEst.ContentTokens() != 0 || nilEst.ThoughtTokens() != 0 || nilEst.CandidatesTokens() != 0 {
		t.Fatal("nil StreamTokenEstimator 应返回 0")
	}

	// 1. 100 个极短 ASCII chunk（每帧仅 1 个字母 "a"），绝不逐 chunk 整除归零！
	est := NewStreamTokenEstimator()
	for i := 0; i < 100; i++ {
		est.ObserveChunk(&transform.GeminiChunk{
			Candidates: []*transform.Candidate{{
				Content: &transform.Content{
					Parts: []transform.Part{{Text: "a"}},
				},
			}},
		})
	}
	// 100 * 25 = 2500 -> (2500+50)/100 = 25 tokens
	if got := est.ContentTokens(); got != 25 {
		t.Fatalf("100 short ASCII chunks ContentTokens=%d, want 25", got)
	}
	if got := est.ThoughtTokens(); got != 0 {
		t.Fatalf("ThoughtTokens=%d, want 0", got)
	}
	if got := est.CandidatesTokens(); got != 25 {
		t.Fatalf("CandidatesTokens=%d, want 25", got)
	}

	// 2. 思考与正文分离累加 + ObserveText 追加超时提示文本
	est2 := NewStreamTokenEstimator()
	for _, r := range []string{"思", "考", "过", "程"} {
		est2.ObserveChunk(&transform.GeminiChunk{
			Candidates: []*transform.Candidate{{
				Content: &transform.Content{
					Parts: []transform.Part{{Text: r, Thought: true}},
				},
			}},
		})
	}
	// 4 个汉字: 4 * 68 = 272 -> 3
	if got := est2.ThoughtTokens(); got != 3 {
		t.Fatalf("ThoughtTokens=%d, want 3", got)
	}
	if got := est2.ContentTokens(); got != 0 {
		t.Fatalf("ContentTokens=%d, want 0", got)
	}
	if got := est2.CandidatesTokens(); got != 3 {
		t.Fatalf("CandidatesTokens=%d, want 3", got)
	}

	// 追加正文 chunk + ObserveText
	est2.ObserveChunk(&transform.GeminiChunk{
		Candidates: []*transform.Candidate{{
			Content: &transform.Content{
				Parts: []transform.Part{{Text: "你好"}},
			},
		}},
	})
	est2.ObserveText("世界")
	// 正文共 4 个汉字: 4 * 68 = 272 -> 3
	if got := est2.ContentTokens(); got != 3 {
		t.Fatalf("ContentTokens after ObserveText=%d, want 3", got)
	}
	if got := est2.ThoughtTokens(); got != 3 {
		t.Fatalf("ThoughtTokens=%d, want 3", got)
	}
	if got := est2.CandidatesTokens(); got != est2.ContentTokens()+est2.ThoughtTokens() || got != 6 {
		t.Fatalf("CandidatesTokens=%d, want 6 (content 3 + thought 3)", got)
	}
}

package transform

import "encoding/base64"

// 本文件负责为缺少签名的历史 functionCall / thought 分片补齐并规范化 base64 格式的 thoughtSignature。

// SkipThoughtSentinel 是缺失思维签名时注入的占位哨兵明文。
const SkipThoughtSentinel = "skip_thought_signature_validator"

// SignatureResolver 是 typed part 的 thoughtSignature 决策器（无状态）。
type SignatureResolver struct{}

// NewSignatureResolver 构造解析器。
func NewSignatureResolver() *SignatureResolver { return &SignatureResolver{} }

// EnsureBase64Sig 把所有形态规范为合法 base64：
//
//   - 哨兵明文 → base64 编码
//   - 已是合法 base64 → 规范化保留
//   - 明文 → base64 编码降级
func (r *SignatureResolver) EnsureBase64Sig(sig string) string {
	if sig == SkipThoughtSentinel {
		return base64.StdEncoding.EncodeToString([]byte(sig))
	}
	normSig := NormalizeBase64(sig)
	if decoded, err := base64.StdEncoding.DecodeString(normSig); err == nil &&
		base64.StdEncoding.EncodeToString(decoded) == normSig {
		return normSig
	}
	return base64.StdEncoding.EncodeToString([]byte(sig))
}

// ApplyPart 按分片类型补齐或清理 thoughtSignature：
// functionCall 与 thought 分片在缺失签名时补入哨兵值，纯文本分片移除签名。
func (r *SignatureResolver) ApplyPart(p *Part) {
	if p.FunctionResponse != nil {
		p.Thought = false
		p.ThoughtSignature = ""
		return
	}
	if p.FunctionCall != nil {
		// 复制 FunctionCall 后再清空 ID，避免修改调用方共享指针。
		fc := *p.FunctionCall
		fc.ID = ""
		p.FunctionCall = &fc
	}
	hasFC := p.FunctionCall != nil
	hasThought := p.Thought
	if (hasFC || hasThought) && p.ThoughtSignature == "" {
		p.ThoughtSignature = SkipThoughtSentinel
	}
	if p.Text != "" && !hasThought && !hasFC {
		p.Thought = false
		p.ThoughtSignature = ""
	}
}

// ApplyContents 对 contents 中的每个分片执行签名处理并统一规范化为标准 base64。
func (r *SignatureResolver) ApplyContents(contents []Content) {
	for i := range contents {
		parts := contents[i].Parts
		for j := range parts {
			r.ApplyPart(&parts[j])
			if parts[j].ThoughtSignature != "" {
				parts[j].ThoughtSignature = r.EnsureBase64Sig(parts[j].ThoughtSignature)
			}
		}
	}
}

package transform

import "encoding/json"

// ToolTransportAudit 记录单次请求的抗截断合成工具传输状态元数据（不含提示词、参数内容或密钥）。
type ToolTransportAudit struct {
	Enabled           bool   `json:"enabled"`
	SkipReason        string `json:"skip_reason,omitempty"`
	Continuation      bool   `json:"continuation,omitempty"`
	CallReceived      bool   `json:"call_received"`
	Restored          bool   `json:"restored"`
	NativeArguments   bool   `json:"native_arguments"`
	ArgumentsComplete *bool  `json:"arguments_complete,omitempty"`
	PlainFallback     bool   `json:"plain_fallback"`
}

func (a *ToolTransportAudit) Capture(u *ForcedToolUnwrapper) {
	if a == nil || u == nil {
		return
	}
	a.CallReceived = a.CallReceived || u.audit.CallReceived
	a.NativeArguments = a.NativeArguments || u.audit.NativeArguments
	a.Restored = a.Restored || u.audit.Restored
	a.PlainFallback = a.PlainFallback || u.audit.PlainFallback
	complete := true
	for idx := range u.args {
		d := u.dec[idx]
		if d == nil || d.invalid || !d.complete {
			complete = false
		}
	}
	if a.CallReceived {
		a.ArgumentsComplete = &complete
	}
	for idx, text := range u.emittedText {
		if text != "" {
			if u.channel[idx] == forcedChannelTool {
				a.Restored = true
			} else {
				a.PlainFallback = true
			}
		}
	}
}

func (a *ToolTransportAudit) JSON() string {
	if a == nil {
		return ""
	}
	b, _ := json.Marshal(a)
	return string(b)
}

func (a *ToolTransportAudit) CaptureResponse(resp *GeminiResponse, name string) {
	if a == nil || resp == nil || name == "" {
		return
	}
	complete := true
	for _, cand := range resp.Candidates {
		if cand == nil || cand.Content == nil {
			continue
		}
		split := splitForcedParts(cand.Content.Parts, name)
		a.CallReceived = a.CallReceived || split.found
		text, ok, segComplete := extractForcedArgsContent(split.argsEntries)
		if split.found && !segComplete {
			complete = false
		}
		if ok && text != "" {
			a.Restored = true
		} else if split.plain != "" {
			a.PlainFallback = true
		}
	}
	if a.CallReceived {
		a.ArgumentsComplete = &complete
	}
}

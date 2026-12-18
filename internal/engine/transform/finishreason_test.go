package transform

import "testing"

func TestCleanFinishReasonUnspecified(t *testing.T) {
	cases := []struct {
		name string
		resp *GeminiResponse
		want string
	}{
		{
			name: "nil response",
			resp: nil,
			want: "",
		},
		{
			name: "all unspecified cleared",
			resp: &GeminiResponse{Candidates: []*Candidate{
				{FinishReason: FinishReasonUnspecified},
				{FinishReason: FinishReasonUnspecified},
			}},
			want: "",
		},
		{
			name: "first real finish reason returned",
			resp: &GeminiResponse{Candidates: []*Candidate{
				{FinishReason: FinishReasonUnspecified},
				{FinishReason: "STOP"},
				{FinishReason: "MAX_TOKENS"},
			}},
			want: "STOP",
		},
		{
			name: "unspecified mutated to empty",
			resp: &GeminiResponse{Candidates: []*Candidate{
				{FinishReason: FinishReasonUnspecified},
				{FinishReason: "STOP"},
			}},
			want: "STOP",
		},
		{
			name: "empty candidate list",
			resp: &GeminiResponse{Candidates: []*Candidate{}},
			want: "",
		},
		{
			name: "nil candidate skipped",
			resp: &GeminiResponse{Candidates: []*Candidate{nil, {FinishReason: "SAFETY"}}},
			want: "SAFETY",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CleanFinishReasonUnspecified(c.resp)
			if got != c.want {
				t.Errorf("CleanFinishReasonUnspecified=%q, want %q", got, c.want)
			}
		})
	}

	// 就地变异断言：UNSPECIFIED 必须被清空为 ""。
	resp := &GeminiResponse{Candidates: []*Candidate{
		{FinishReason: FinishReasonUnspecified},
		{FinishReason: "STOP"},
	}}
	CleanFinishReasonUnspecified(resp)
	if resp.Candidates[0].FinishReason != "" {
		t.Errorf("UNSPECIFIED 候选应被清空为 \"\", got %q", resp.Candidates[0].FinishReason)
	}
	if resp.Candidates[1].FinishReason != "STOP" {
		t.Errorf("真实 finishReason 不应被改动, got %q", resp.Candidates[1].FinishReason)
	}
}

func TestIsSafetyFinishReason(t *testing.T) {
	for _, fr := range []string{"SAFETY", "RECITATION", "PROHIBITED_CONTENT", "SPII", "BLOCKLIST", "IMAGE_SAFETY"} {
		if !IsSafetyFinishReason(fr) {
			t.Errorf("IsSafetyFinishReason(%q) 应为 true", fr)
		}
	}
	for _, fr := range []string{" recitation ", "prohibited_content"} {
		if !IsSafetyFinishReason(fr) {
			t.Errorf("IsSafetyFinishReason(%q) 大小写/空白归一后应为 true", fr)
		}
	}
	for _, fr := range []string{"", "STOP", "OTHER", "MAX_TOKENS", "TOOL_CALLS", "UNKNOWN_XYZ"} {
		if IsSafetyFinishReason(fr) {
			t.Errorf("IsSafetyFinishReason(%q) 应为 false", fr)
		}
	}
}

func TestIsBlockReason(t *testing.T) {
	for _, br := range []string{"SAFETY", "BLOCKED_REASON_PROHIBITED_CONTENT", "BLOCKED_REASON_IMAGE_SAFETY", "BLOCKED_REASON_OTHER", "IMAGE_SAFETY", "OTHER", "BLOCKLIST", "SPII"} {
		if !IsBlockReason(br) {
			t.Errorf("IsBlockReason(%q) 应为 true", br)
		}
	}
	for _, br := range []string{"", "BLOCKED_REASON_UNSPECIFIED", "blocked_reason_unspecified", " BLOCKED_REASON_UNSPECIFIED "} {
		if IsBlockReason(br) {
			t.Errorf("IsBlockReason(%q) 应为 false", br)
		}
	}
}

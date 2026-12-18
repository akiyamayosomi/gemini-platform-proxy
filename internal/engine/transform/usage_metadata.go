package transform

import "encoding/json"

func MergeUsageMetadata(previous, next *UsageMetadata) *UsageMetadata {
	if next == nil {
		return previous
	}
	if previous == nil {
		return next
	}
	fields := map[string]json.RawMessage{}
	data, _ := json.Marshal(previous)
	_ = json.Unmarshal(data, &fields)
	data, _ = json.Marshal(next)
	var newer map[string]json.RawMessage
	_ = json.Unmarshal(data, &newer)
	for key, value := range newer {
		fields[key] = value
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return next
	}
	var result UsageMetadata
	if json.Unmarshal(data, &result) != nil {
		return next
	}
	return &result
}

func (u *UsageMetadata) Reported() bool {
	if u == nil {
		return false
	}
	if u.PromptTokenCount != 0 || u.CandidatesTokenCount != 0 || u.CachedContentTokenCount != 0 || u.ThoughtsTokenCount != 0 || u.ToolUsePromptTokenCount != 0 || u.TotalTokenCount != 0 {
		return true
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(u.Raw, &fields) != nil {
		return false
	}
	for _, key := range []string{"promptTokenCount", "candidatesTokenCount", "totalTokenCount", "cachedContentTokenCount", "thoughtsTokenCount", "toolUsePromptTokenCount"} {
		if _, ok := fields[key]; ok {
			return true
		}
	}
	return false
}

// UnmarshalJSON 解析已知计数字段并保留完整的原始 JSON 对象以便无损透传扩展字段。
func (u *UsageMetadata) UnmarshalJSON(data []byte) error {
	type plain UsageMetadata
	var value plain
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*u = UsageMetadata(value)
	u.Raw = append(json.RawMessage(nil), data...)
	return nil
}

func (u UsageMetadata) MarshalJSON() ([]byte, error) {
	type plain UsageMetadata
	if len(u.Raw) == 0 {
		return json.Marshal(plain(u))
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(u.Raw, &fields); err != nil {
		return nil, err
	}
	known, err := json.Marshal(plain(u))
	if err != nil {
		return nil, err
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(known, &values); err != nil {
		return nil, err
	}
	for key, value := range values {
		fields[key] = value
	}
	return json.Marshal(fields)
}

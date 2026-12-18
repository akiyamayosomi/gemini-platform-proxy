package transform

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUsageMetadataMergesCumulativeFramesAndRetainsUnknownFields(t *testing.T) {
	var first, last UsageMetadata
	if err := json.Unmarshal([]byte(`{"promptTokenCount":100,"cachedContentTokenCount":20,"futureCounter":7,"cacheTokensDetails":[{"modality":"TEXT","tokenCount":20}]}`), &first); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"candidatesTokenCount":30,"thoughtsTokenCount":5,"totalTokenCount":135,"cachedContentTokenCount":0}`), &last); err != nil {
		t.Fatal(err)
	}
	merged := MergeUsageMetadata(&first, &last)
	if merged.PromptTokenCount != 100 || merged.CandidatesTokenCount != 30 || merged.ThoughtsTokenCount != 5 || merged.TotalTokenCount != 135 || merged.CachedContentTokenCount != 0 {
		t.Fatal(merged)
	}
	data, err := json.Marshal(merged)
	if err != nil || !strings.Contains(string(data), `"futureCounter":7`) || !strings.Contains(string(data), `"cacheTokensDetails"`) {
		t.Fatal(string(data), err)
	}
	if first.CachedContentTokenCount != 20 || first.CandidatesTokenCount != 0 {
		t.Fatal("modified earlier immutable snapshot")
	}
	if (&UsageMetadata{}).Reported() {
		t.Fatal("empty metadata is not a measured zero")
	}
	var zero UsageMetadata
	_ = json.Unmarshal([]byte(`{"totalTokenCount":0}`), &zero)
	if !zero.Reported() {
		t.Fatal("explicit zero counter lost")
	}
}

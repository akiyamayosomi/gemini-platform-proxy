package transform

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestCustomForcedToolNameAndCollision(t *testing.T) {
	settings := config.DefaultForcedToolSettings()
	settings.Name = "Deliver.Content"
	settings.RandomSuffix = false
	name, err := GenerateForcedToolName(nil, settings)
	if err != nil || name != settings.Name {
		t.Fatal(name, err)
	}
	if _, err := GenerateForcedToolName(map[string]bool{name: true}, settings); err == nil {
		t.Fatal("fixed name collision must not silently rename the tool")
	}
	settings.RandomSuffix = true
	name, err = GenerateForcedToolName(nil, settings)
	if err != nil || !regexp.MustCompile(`^Deliver\.Content[0-9a-f]{16}$`).MatchString(name) {
		t.Fatal(name, err)
	}
}

func TestConfiguredControlPromptInREST(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		settings := config.DefaultForcedToolSettings()
		settings.Name = "Deliver.Content"
		settings.RandomSuffix = false
		settings.PromptEnabled = enabled
		settings.Prompt = "custom line 1\nuse {{tool_name}} twice {{tool_name}}"
		req := &GeminiRequest{
			Contents:       []Content{{Role: "user", Parts: []Part{{Text: "question"}}}, {Role: "model", Parts: []Part{{Text: "prefill"}}}},
			ForcedToolName: settings.Name, ForcedToolMode: config.ForcedModeRequired, ForcedToolSettings: &settings,
		}
		cfg := config.DefaultConfig()
		strategy := &TextStrategy{}
		out := strategy.BuildRESTRequest("gemini-4-argon", req, config.StaticProvider(cfg))
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		wire := string(data)
		if strings.Contains(wire, "请只通过工具") || strings.Contains(wire, "forced_tool_prompt") {
			t.Fatalf("enabled=%t leaked wrong prompt: %s", enabled, wire)
		}
		want := "custom line 1\nuse Deliver.Content twice Deliver.Content"
		found := false
		for _, turn := range out.Contents {
			for _, part := range turn.Parts {
				found = found || strings.Contains(part.Text, want)
			}
		}
		if found != enabled {
			t.Fatalf("enabled=%t payload=%s", enabled, wire)
		}
		if !strings.Contains(wire, settings.Name) || out.ToolConfig == nil || out.ToolConfig.FunctionCallingConfig.Mode != "ANY" {
			t.Fatal("prompt switch changed the tool declaration or forcing mode", wire)
		}
		if enabled && len(out.Contents) > 1 && out.Contents[len(out.Contents)-1].Role != "user" {
			t.Fatal("REST custom prompt lost its tail position")
		}
	}
}

func TestCustomForcedToolUnwrapMatchesOnlyRequestName(t *testing.T) {
	resp := &GeminiResponse{Candidates: []*Candidate{{Content: &Content{Parts: []Part{
		{FunctionCall: &FunctionCall{Name: "vertex_emit_real_tool", Args: map[string]any{"query": "keep"}}},
		{FunctionCall: &FunctionCall{Name: "Deliver.Content", Args: map[string]any{"content": "answer"}}},
	}}}}}
	UnwrapForcedToolCall(resp, "Deliver.Content")
	parts := resp.Candidates[0].Content.Parts
	if len(parts) != 2 || parts[0].FunctionCall == nil || parts[0].FunctionCall.Name != "vertex_emit_real_tool" || parts[1].Text != "answer" || parts[1].FunctionCall != nil {
		t.Fatal(parts)
	}
}

func TestConfiguredPromptEmptyAndContinuation(t *testing.T) {
	settings := config.DefaultForcedToolSettings()
	settings.Prompt = ""
	if _, enabled := BuildConfiguredControlMessage("tool", false, settings); enabled {
		t.Fatal("empty custom prompt must not create an extra user turn")
	}
	settings = config.DefaultForcedToolSettings()
	got, _ := BuildConfiguredControlMessage("tool", true, settings)
	want := BuildControlMessageFor("tool", true)
	if got.Parts[0].Text != want.Parts[0].Text {
		t.Fatal("default continuation instructions changed")
	}
	settings.Prompt = "custom continuation {{tool_name}}"
	got, _ = BuildConfiguredControlMessage("tool", true, settings)
	if got.Parts[0].Text != "custom continuation tool" {
		t.Fatal(got)
	}
}

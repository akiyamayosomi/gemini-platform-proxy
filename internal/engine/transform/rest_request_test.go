package transform

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestRESTToolSchemaNormalizationAndConcurrency(t *testing.T) {
	var req GeminiRequest
	if err := json.Unmarshal([]byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"tools":[{"functionDeclarations":[{"name":"records","parameters":{"type":"object","properties":{"records":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"}}}},"choice":{"anyOf":[{"type":"string"},{"type":"integer"}]}},"required":["records"]}}]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	req.ForcedToolName = "vertex_emit_test"
	req.ForcedToolMode = config.ForcedModeRequired
	before, _ := json.Marshal(req)
	s := SharedModelFamilyRouter().For("gemini-2.5-flash")
	cfg := config.StaticProvider(config.DefaultConfig())
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			rest := s.BuildRESTRequest("gemini-2.5-flash", &req, cfg)
			params := rest.Tools[0].FunctionDeclarations[0].Parameters.(map[string]any)
			props, ok := params["properties"].(map[string]any)
			if !ok {
				t.Error("REST properties must be an object")
				return
			}
			items := props["records"].(map[string]any)["items"].(map[string]any)
			if _, ok := items["properties"].(map[string]any); !ok {
				t.Error("nested REST properties must be an object")
			}
			choice := props["choice"].(map[string]any)["anyOf"].([]any)
			if choice[0].(map[string]any)["type"] != "STRING" {
				t.Error("REST anyOf schema not normalized")
			}
			forced := rest.Tools[1].FunctionDeclarations[0]
			if forced.Name != req.ForcedToolName || rest.ToolConfig.FunctionCallingConfig.Mode != "ANY" {
				t.Error("forced tool policy lost")
			}
			fp := forced.ParametersJSONSchema.(map[string]any)
			if forced.Parameters != nil || fp["additionalProperties"] != nil ||
				!reflect.DeepEqual(fp["required"], []string{"content"}) ||
				fp["properties"].(map[string]any)["content"].(map[string]any)["type"] != "string" {
				t.Error("synthetic REST schema malformed")
			}
		})
	}
	wg.Wait()
	after, _ := json.Marshal(req)
	if string(before) != string(after) {
		t.Fatal("wire builders mutated shared request")
	}
}

func TestRESTToolCallingModesAndFamilyPolicies(t *testing.T) {
	cfg := config.StaticProvider(config.DefaultConfig())
	for _, mode := range []string{config.ForcedModeOff, config.ForcedModePrefer, config.ForcedModeRequired} {
		t.Run(mode, func(t *testing.T) {
			req := &GeminiRequest{ForcedToolMode: mode}
			if mode != config.ForcedModeOff {
				req.ForcedToolName = "vertex_emit_test"
			}
			s := SharedModelFamilyRouter().For("gemini-2.5-flash")
			r := s.BuildRESTRequest("gemini-2.5-flash", req, cfg)
			if mode == config.ForcedModeOff && len(r.Tools) != 0 {
				t.Fatal("off injected a tool")
			}
			if mode == config.ForcedModePrefer && (len(r.Tools) != 1 || r.ToolConfig != nil) {
				t.Fatal("prefer must not force ANY")
			}
			if mode == config.ForcedModeRequired && r.ToolConfig.FunctionCallingConfig.Mode != "ANY" {
				t.Fatal("required did not force ANY")
			}
		})
	}
	for _, tc := range []struct {
		model        string
		mode         string
		wantToolConf bool
		wantMode     string
	}{
		{model: "gemini-2.5-flash", mode: "ANY", wantToolConf: true, wantMode: "ANY"},
		{model: "gemini-4-carbon", mode: "validated", wantToolConf: true, wantMode: "VALIDATED"},
		{model: "gemini-2.5-flash", mode: "unknown", wantToolConf: true, wantMode: "AUTO"},
		{model: "gemini-3.1-flash-image", mode: "ANY", wantToolConf: false},
		{model: "gemini-2.5-flash-tts", mode: "ANY", wantToolConf: false},
	} {
		s := SharedModelFamilyRouter().For(tc.model)
		req := &GeminiRequest{ToolConfig: &ToolConfig{FunctionCallingConfig: &FunctionCallingConfig{Mode: tc.mode, AllowedFunctionNames: []string{"client_tool"}}}}
		rest := s.BuildRESTRequest(tc.model, req, cfg)
		if !tc.wantToolConf {
			if rest.ToolConfig != nil {
				t.Fatalf("%s must strip ToolConfig, got %+v", tc.model, rest.ToolConfig)
			}
			continue
		}
		if rest.ToolConfig == nil || rest.ToolConfig.FunctionCallingConfig == nil || rest.ToolConfig.FunctionCallingConfig.Mode != tc.wantMode {
			t.Fatalf("%s mode=%q: got %+v, want %q", tc.model, tc.mode, rest.ToolConfig, tc.wantMode)
		}
	}
}

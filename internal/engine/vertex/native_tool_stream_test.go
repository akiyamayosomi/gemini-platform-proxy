package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExpressNativeToolTextArrivesBeforeCallEnd(t *testing.T) {
	prefix := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(prefix) }) }
	defer release()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"streamFunctionCallArguments":true`) {
			t.Error("REST native argument streaming not requested")
		}
		if strings.Contains(string(b), `"properties":[`) {
			t.Error("expected REST object map for properties, got array")
		}
		send := func(fc map[string]any, finish string) {
			candidate := map[string]any{"content": map[string]any{"parts": []any{map[string]any{"functionCall": fc}}}}
			if finish != "" {
				candidate["finishReason"] = finish
			}
			data, _ := json.Marshal(map[string]any{"candidates": []any{candidate}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			w.(http.Flusher).Flush()
		}
		send(map[string]any{"name": "vertex_emit_native", "willContinue": true}, "")
		send(map[string]any{"partialArgs": []any{map[string]any{"jsonPath": "$.content", "stringValue": "first 中文", "willContinue": true}}, "willContinue": true}, "")
		select {
		case <-prefix:
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
			t.Error("no prefix delivered before call ended")
			return
		}
		send(map[string]any{"partialArgs": []any{map[string]any{"jsonPath": "$.content", "stringValue": " end"}}, "willContinue": true}, "")
		send(map[string]any{}, "STOP")
	}))
	defer server.Close()
	client := raceExpressClient()
	client.expressRaceDirect = raceOpenerFunc(func(ctx context.Context, req express.Request) (*http.Response, express.Node, error) {
		outbound, _ := http.NewRequestWithContext(ctx, "POST", server.URL, req.Body.Section(0, req.Body.Len()))
		response, err := server.Client().Do(outbound)
		return response, express.Node{}, err
	})
	req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}, ForcedToolName: "vertex_emit_native", ForcedToolMode: config.ForcedModeRequired}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var text strings.Builder
	unwrap := transform.NewForcedToolUnwrapper(req.ForcedToolName, true)
	for chunk := range client.expressRaceStream(ctx, "gemini-4-argon", req, transform.SharedModelFamilyRouter().For("gemini-4-argon")) {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		unwrap.Rewrite(chunk.Data)
		for _, cand := range chunk.Data.Candidates {
			if cand != nil && cand.Content != nil {
				for _, part := range cand.Content.Parts {
					text.WriteString(part.Text)
				}
			}
		}
		if strings.Contains(text.String(), "first 中文") {
			release()
		}
	}
	if text.String() != "first 中文 end" {
		t.Fatal(text.String())
	}
	audit := &transform.ToolTransportAudit{}
	audit.Capture(unwrap)
	if !audit.Restored || !audit.NativeArguments || audit.ArgumentsComplete == nil || !*audit.ArgumentsComplete {
		t.Fatal(audit.JSON())
	}
}

func TestToolTransportProtocolErrorFields(t *testing.T) {
	err := newToolTransportError(errors.New("tool argument stream: incomplete content"))
	if err.Code != 502 || err.Kind != "tool_transport" {
		t.Fatalf("unexpected tool transport error: %+v", err)
	}
}

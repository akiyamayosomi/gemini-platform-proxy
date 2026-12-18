package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPublicCarbonUnsupportedArgumentStreamFallback(t *testing.T) {
	calls := 0
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		var request transform.GeminiRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if request.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments != (calls == 1) {
			t.Errorf("attempt %d has wrong argument-stream flag", calls)
		}
		if calls == 1 {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"streamFunctionCallArguments is not supported"}}`)
			return
		}
		name := request.Tools[0].FunctionDeclarations[0].Name
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":%q,\"args\":{\"content\":\"restored answer\"}}}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"totalTokenCount\":5}}\n\n", name)
	})
	req := publicTestRequest("POST", server.URL+"/express/yes/v1beta/models/"+url.PathEscape("抗截断-gemini-4-carbon")+":streamGenerateContent", "project-a", "dummy-google-key", strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}]}`))
	ctx, cancel := context.WithTimeout(req.Context(), 4*time.Second)
	defer cancel()
	response, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || response.StatusCode != 200 || !strings.Contains(string(body), "restored answer") {
		t.Fatalf("calls=%d status=%d body=%s", calls, response.StatusCode, body)
	}
}

func TestPublicCarbonNativeFragmentsAndSchema(t *testing.T) {
	firstSeen := make(chan struct{})
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		var request transform.GeminiRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		decl := request.Tools[0].FunctionDeclarations[0]
		if decl.Parameters != nil || decl.ParametersJSONSchema == nil {
			t.Error("synthetic tool must use native JSON Schema")
		}
		if !request.ToolConfig.FunctionCallingConfig.StreamFunctionCallArguments {
			t.Error("Carbon stream arguments disabled")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":%q,\"id\":\"native\",\"willContinue\":true}}]}}]}\n\n", decl.Name)
		io.WriteString(w, `data: {"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"jsonPath":"$['content']","stringValue":"第一段"}]}}]}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-firstSeen:
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
			t.Error("first fragment buffered until tool completion")
			return
		}
		io.WriteString(w, `data: {"candidates":[{"content":{"parts":[{"functionCall":{"partialArgs":[{"stringValue":"第二段"}],"args":{"content":"第一段第二段"}}}]}}]}`+"\n\n")
		io.WriteString(w, `data: {"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"totalTokenCount":8}}`+"\n\n")
	})
	req := publicTestRequest("POST", server.URL+"/express/yes/v1beta/models/"+url.PathEscape("抗截断-gemini-4-carbon")+":streamGenerateContent", "project-a", "dummy-google-key", strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}]}`))
	ctx, cancel := context.WithTimeout(req.Context(), 4*time.Second)
	defer cancel()
	response, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var collected strings.Builder
	scanner := bufio.NewScanner(response.Body)
	seen := false
	for scanner.Scan() {
		line := scanner.Text()
		collected.WriteString(line)
		collected.WriteByte('\n')
		if !seen && strings.Contains(line, "第一段") {
			close(firstSeen)
			seen = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	body := []byte(collected.String())
	if response.StatusCode != 200 || strings.Count(string(body), "第一段") != 1 || strings.Count(string(body), "第二段") != 1 || strings.Contains(string(body), "partialArgs") {
		t.Fatalf("status=%d body=%s", response.StatusCode, body)
	}
}

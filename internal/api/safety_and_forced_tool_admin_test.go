package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

func TestAdminForcedToolSettingsAndDualModeSafetySettings(t *testing.T) {
	var mu sync.Mutex
	var captured []map[string]any

	ts, adminCookie := newDynamicFullServer(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		captured = append(captured, payload)
		mu.Unlock()

		toolName := ""
		if tools, ok := payload["tools"].([]any); ok {
			for _, item := range tools {
				tm, _ := item.(map[string]any)
				for _, decl := range tm["functionDeclarations"].([]any) {
					dm, _ := decl.(map[string]any)
					if s, _ := dm["name"].(string); s != "" {
						toolName = s
					}
				}
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if toolName != "" {
			fmt.Fprintf(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"functionCall\":{\"name\":%q,\"args\":{\"content\":\"自定义抗截断成功\"}}}]},\"finishReason\":\"STOP\"}]}\n\n", toolName)
		} else {
			_, _ = io.WriteString(w, "data: {\"candidates\":[{\"index\":0,\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}\n\n")
		}
	}, nil)

	putAdminSettings := func(settings map[string]any) *http.Response {
		b, _ := json.Marshal(map[string]any{"settings": settings})
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/"+privateTestName+"/api/settings", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: adminCookieName, Value: adminCookie})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT /admin/api/settings: %v", err)
		}
		return resp
	}

	// 1. 校验非法工具名与非法 safety_settings 类别被 400 拒绝
	badResp1 := putAdminSettings(map[string]any{"forced_tool_name": "999-bad"})
	badResp1.Body.Close()
	if badResp1.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid forced_tool_name, got %d", badResp1.StatusCode)
	}
	badResp2 := putAdminSettings(map[string]any{
		"safety_settings": map[string]any{"HARM_CATEGORY_CIVIC_INTEGRITY": "OFF"},
	})
	badResp2.Body.Close()
	if badResp2.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on deprecated HARM_CATEGORY_CIVIC_INTEGRITY in admin settings, got %d", badResp2.StatusCode)
	}

	// 2. 配置 replace 模式（仅注入 HATE_SPEECH + HARASSMENT）与自定义抗截断工具参数（无随机后缀）
	okResp := putAdminSettings(map[string]any{
		"safety_settings_mode": "replace",
		"safety_settings": map[string]any{
			"HARM_CATEGORY_HATE_SPEECH": "OFF",
			"HARM_CATEGORY_HARASSMENT":  "BLOCK_NONE",
		},
		"forced_tool_name":           "custom_reply_box",
		"forced_tool_random_suffix":  false,
		"forced_tool_prompt_enabled": true,
		"forced_tool_description":    "自定义描述ABC",
		"forced_tool_prompt":         "请务必调用 {{tool_name}} 输出全文",
	})
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 saving custom policy settings, got %d", okResp.StatusCode)
	}

	// 客户端传入带废弃 CIVIC_INTEGRITY、IMAGE_HATE 和 JAILBREAK 的 safetySettings：
	// replace 模式下应被完全删除并仅注入配置的 2 条，且使用自定义合成工具 custom_reply_box！
	clientBody := `{
		"contents":[{"role":"user","parts":[{"text":"测试"}]}],
		"safetySettings":[
			{"category":"HARM_CATEGORY_CIVIC_INTEGRITY","threshold":"OFF"},
			{"category":"HARM_CATEGORY_IMAGE_HATE","threshold":"OFF"},
			{"category":"HARM_CATEGORY_JAILBREAK","threshold":"BLOCK_ONLY_HIGH"},
			{"category":"HARM_CATEGORY_HATE_SPEECH","threshold":"BLOCK_LOW_AND_ABOVE"}
		]
	}`
	streamURL := ts.URL + "/express/yes/v1beta/models/" + url.PathEscape("gemini-4-argon-抗截断") + ":streamGenerateContent?alt=sse"
	sResp, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, streamURL, "safety-u1", "gkey", strings.NewReader(clientBody)))
	if err != nil {
		t.Fatal(err)
	}
	sRaw, _ := io.ReadAll(sResp.Body)
	sResp.Body.Close()
	if !strings.Contains(string(sRaw), "自定义抗截断成功") {
		t.Fatalf("expected unwrapped custom forced tool output, got: %s", sRaw)
	}

	mu.Lock()
	p1 := captured[len(captured)-1]
	mu.Unlock()
	rawP1, _ := json.Marshal(p1)
	strP1 := string(rawP1)
	if !strings.Contains(strP1, `"name":"custom_reply_box"`) || !strings.Contains(strP1, "自定义描述ABC") || !strings.Contains(strP1, "请务必调用 custom_reply_box 输出全文") {
		t.Fatalf("custom forced tool settings not applied to upstream payload:\n%s", strP1)
	}

	var gotSafety1 []transform.SafetySetting
	ssBytes1, _ := json.Marshal(p1["safetySettings"])
	_ = json.Unmarshal(ssBytes1, &gotSafety1)
	wantSafety1 := []transform.SafetySetting{
		{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"},
	}
	if !reflect.DeepEqual(gotSafety1, wantSafety1) {
		t.Fatalf("replace mode safetySettings = %+v, want %+v", gotSafety1, wantSafety1)
	}

	// 3. 切换为 merge（覆盖或追加）模式（不剔除客户端旧条目）：
	//    - 客户端自带的 CIVIC_INTEGRITY、IMAGE_HATE、JAILBREAK 全部原样保留；
	//    - 客户端的 HATE_SPEECH=BLOCK_LOW_AND_ABOVE 被后台的 OFF 覆盖；
	//    - 客户端未传的 HARASSMENT=BLOCK_NONE 被后台追加！
	mResp := putAdminSettings(map[string]any{"safety_settings_mode": "merge"})
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 switching to merge mode, got %d", mResp.StatusCode)
	}

	plainURL := ts.URL + "/express/yes/v1beta/models/gemini-4-argon:streamGenerateContent?alt=sse"
	sResp2, err := http.DefaultClient.Do(publicTestRequest(http.MethodPost, plainURL, "safety-u2", "gkey", strings.NewReader(clientBody)))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(sResp2.Body)
	sResp2.Body.Close()

	mu.Lock()
	p2 := captured[len(captured)-1]
	mu.Unlock()
	var gotSafety2 []transform.SafetySetting
	ssBytes2, _ := json.Marshal(p2["safetySettings"])
	_ = json.Unmarshal(ssBytes2, &gotSafety2)
	wantSafety2 := []transform.SafetySetting{
		{Category: "HARM_CATEGORY_CIVIC_INTEGRITY", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_IMAGE_HATE", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_JAILBREAK", Threshold: "BLOCK_ONLY_HIGH"},
		{Category: "HARM_CATEGORY_HATE_SPEECH", Threshold: "OFF"},
		{Category: "HARM_CATEGORY_HARASSMENT", Threshold: "BLOCK_NONE"},
	}
	if !reflect.DeepEqual(gotSafety2, wantSafety2) {
		t.Fatalf("merge mode safetySettings = %+v, want %+v", gotSafety2, wantSafety2)
	}
}

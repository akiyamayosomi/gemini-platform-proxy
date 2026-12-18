package api

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestPublicDiagnosticOnlyPersistsAbnormalRequest(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "diagnostics.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := db.NewHTTPLogStore(database)
	stats.InitHTTPLog(store)
	defer stats.CloseHTTPLog()
	server := publicAPI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("X-Goog-Api-Key") == "fixture-failing-key" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Function call is missing a thought_signature in functionCall parts with key fixture-failing-key"}}`)
			return
		}
		fmt.Fprint(w, `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}]}`)
	})
	client := server.Client()
	client.Timeout = 8 * time.Second

	send := func(key string, status int) string {
		t.Helper()
		url := server.URL + "/express/no/cs120/v1/chat/completions?key=" + publicTestToken("fixture-project", key)
		request, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"model":"gemini-4-argon","messages":[{"role":"user","content":"fixture-private-prompt"}]}`))
		resp, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != status {
			t.Fatalf("got HTTP %d, want %d", resp.StatusCode, status)
		}
		return resp.Header.Get("X-Request-Id")
	}

	send("fixture-working-key", http.StatusOK)
	id := send("fixture-failing-key", http.StatusBadRequest)
	stats.CloseHTTPLog()
	page, err := store.History(1, 10, db.HTTPLogFilter{Scope: db.FailureDiagnosticScope})
	if err != nil || page.Total != 1 || page.Items[0].RequestID != id {
		t.Fatalf("failure entry count=%d, request ID=%q, error=%v", page.Total, id, err)
	}
	entry := page.Items[0]
	combined := entry.FinalURL + entry.RequestHeaders + entry.RequestBody + entry.ResponseBody
	if entry.StatusCode != http.StatusBadRequest || !strings.Contains(combined, `"attempt_count":1`) ||
		!strings.Contains(entry.RequestBody, `"content":"[聊天内容已脱敏]"`) ||
		!strings.Contains(entry.RequestHeaders, `"key":"[已脱敏]"`) ||
		!strings.Contains(entry.ResponseBody, `"Function call is missing a thought_signature`) {
		t.Fatalf("incomplete diagnostic: %+v", entry)
	}
	for _, s := range []string{"fixture-private-prompt", "fixture-failing-key", publicTestToken("fixture-project", "fixture-failing-key")} {
		if strings.Contains(combined, s) {
			t.Fatal("sensitive value in persisted diagnostics")
		}
	}
}

package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func TestFirstDataMonitorBeforeJSONCompletionAndAdminStop(t *testing.T) {
	stats.Close()
	clearActive := func() {
		for _, a := range stats.ActiveRequests() {
			stats.StopReq(a.ReqID)
		}
	}
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	stats.Init(store)
	clearActive()
	t.Cleanup(func() { clearActive(); stats.Close(); _ = store.Close() })
	started, ended := make(chan struct{}), make(chan struct{})
	var once sync.Once
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(200)
		_, _ = io.WriteString(w, `{"candidates":[`)
		w.(http.Flusher).Flush()
		once.Do(func() { close(started) })
		<-r.Context().Done()
		close(ended)
	}, func(c *config.AppConfig) { c.StreamHeartbeatSeconds = 0 })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	request, _ := http.NewRequestWithContext(ctx, "POST", fx.server.URL+"/v1/chat/completions", strings.NewReader(`{"model":"抗截断-gemini-4-argon","messages":[{"role":"user","content":"test"}],"stream":true}`))
	request.Header.Set("Authorization", "Bearer sk-test-key")
	request.Header.Set("Content-Type", "application/json")
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		r, _ := http.DefaultClient.Do(request)
		if r != nil {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not start")
	}
	var active stats.ActiveRequest
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows := stats.ActiveRequests()
		if len(rows) == 1 && rows[0].UpstreamProgress.FirstData == 1 {
			active = rows[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if active.ReqID == "" || active.UpstreamProgress.ExpressFirstData != 1 || active.TTFBMs != 0 {
		t.Fatal("first bytes must count before complete JSON or client text", stats.ActiveRequests())
	}
	adm := &AdminHandler{}
	for _, path := range []string{"live", "active"} {
		r := httptest.NewRecorder()
		if path == "live" {
			adm.adminGetLiveOverview(r, httptest.NewRequest("GET", "/api/admin/stats/live?monitor=1", nil))
		} else {
			adm.adminGetMergedActiveRequests(r, httptest.NewRequest("GET", "/api/admin/stats/active", nil))
		}
		var body struct {
			Active []stats.ActiveRequest `json:"active"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || len(body.Active) != 1 || body.Active[0].UpstreamProgress.FirstData != 1 {
			t.Fatal(err, r.Body.String())
		}
	}
	if !stats.CancelReq(active.ReqID) {
		t.Fatal("admin stop did not find the request")
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream not canceled")
	}
	select {
	case <-clientDone:
	case <-time.After(2 * time.Second):
		t.Fatal("client not finished")
	}
	if p := stats.UpstreamProgressFor(active.ReqID); p.Active != 0 || p.FirstData != 0 {
		t.Fatal("counts survived stop", p)
	}
	deadline = time.Now().Add(2 * time.Second)
	for stats.UpstreamProgressFor(active.ReqID).Tracking && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if stats.UpstreamProgressFor(active.ReqID).Tracking {
		t.Fatal("request entry survived cancellation")
	}
}

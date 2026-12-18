package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func newPublicContinuationServer(t *testing.T, up http.HandlerFunc, locations ...string) (*Server, *httptest.Server, *db.UsageStore) {
	t.Helper()
	stats.Close()
	database, err := db.Open(filepath.Join(t.TempDir(), "continuation.db"))
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewUsageStore(database)
	if err := stats.Init(store); err != nil {
		_ = database.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stats.Close()
		_ = database.Close()
	})

	activeFields := []string{"id", "model", "state", "continuation_triggered", "continuation_segments"}
	historyFields := []string{"id", "model", "continuation_triggered", "continuation_segments", "total_tokens"}
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("unexpected call to private fallback upstream")
		w.WriteHeader(http.StatusInternalServerError)
	}, func(c *config.AppConfig) {
		c.PublicService.Enabled = config.BoolPtr(true)
		c.Express.Enabled = true
		c.Express.Locations = append([]string(nil), locations...)
		c.Express.RetryIntervalSeconds = 1
		c.Express.SwitchAfter429 = 2
		c.PublicActiveFields = &activeFields
		c.PublicHistoryFields = &historyFields
	})

	target := httptest.NewServer(up)
	t.Cleanup(target.Close)
	nodes := []express.Node{
		{URI: "proxy-a", Name: "A"},
		{URI: "proxy-b", Name: "B"},
	}
	pool := express.NewPublicPool(express.Options{
		Settings: func() config.ExpressSettings { return config.PublicExpressSettings(config.GetProvider()) },
		Endpoint: target.URL + "/v1/publishers/google/models/",
		Dialer:   publicTestDialer{},
		Nodes:    func() []express.Node { return nodes },
	}, "")
	app := NewServer(ServerDeps{
		VC:     fx.vc,
		Keys:   fx.keys,
		Cfg:    config.GetProvider(),
		Public: pool,
		Stats:  store,
	})
	server := httptest.NewServer(app.Handler())
	t.Cleanup(server.Close)
	return app, server, store
}

func TestPublicAPIContinuationMultiSegmentSSEAndStats(t *testing.T) {
	const contToken = "secret-cont-token-seg1"
	var calls atomic.Int32
	var seg1Req map[string]any
	var mu sync.Mutex
	seg2Entered := make(chan struct{})
	releaseSeg2 := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseSeg2) }) }
	defer release()

	app, server, store := newPublicContinuationServer(t, func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		const wantPath = "/v1beta1/projects/cont-user/locations/global/publishers/google/models/gemini-4-argon:streamGenerateContent"
		if r.URL.Path != wantPath || r.URL.Query().Get("alt") != "sse" {
			t.Errorf("call %d unexpected target: %s", call, r.URL.RequestURI())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("call %d decode body: %v", call, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		toolName := syntheticToolNameFrom(t, payload)
		if call == 1 {
			if _, exists := payload["continuationToken"]; exists {
				t.Error("first segment must not carry continuationToken")
			}
			mu.Lock()
			seg1Req = payload
			mu.Unlock()
			_, _ = io.WriteString(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"`+toolName+`","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"第一段正文","willContinue":true}],"willContinue":true}}]}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			_, _ = fmt.Fprintf(w, "data: {\"candidates\":[{\"finishReason\":\"CONTINUATION\",\"continuationToken\":%q}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":4,\"totalTokenCount\":14}}\n\n", contToken)
			w.(http.Flusher).Flush()
			return
		}
		if call != 2 {
			t.Errorf("unexpected extra segment call %d", call)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if payload["continuationToken"] != contToken {
			t.Errorf("segment 2 continuationToken = %v, want %q", payload["continuationToken"], contToken)
		}
		mu.Lock()
		expected := make(map[string]any, len(seg1Req)+1)
		for k, v := range seg1Req {
			expected[k] = v
		}
		mu.Unlock()
		expected["continuationToken"] = contToken
		if !reflect.DeepEqual(payload, expected) {
			t.Errorf("segment 2 payload drifted from original request")
		}

		close(seg2Entered)
		select {
		case <-releaseSeg2:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"`+toolName+`","id":"call-2","partialArgs":[{"jsonPath":"$.content","stringValue":"，第二段正文"}],"willContinue":false}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":6,"totalTokenCount":16}}`+"\n\n")
		w.(http.Flusher).Flush()
	})

	req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+url.PathEscape("抗截断-gemini-4-argon")+":streamGenerateContent?alt=sse",
		"cont-user", "dummy-google-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"请写一段长文"}]}]}`))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}

	var rawAll strings.Builder
	var text strings.Builder
	var finishes []string
	sawSeg1 := false
	sawInterSegmentHeartbeat := false
	sawActiveContinuation := false

	reader := bufio.NewReader(resp.Body)
	for {
		line, readErr := reader.ReadString('\n')
		if line != "" {
			rawAll.WriteString(line)
			if line == ": keep-alive\n" && sawSeg1 && !sawInterSegmentHeartbeat {
				sawInterSegmentHeartbeat = true
				select {
				case <-seg2Entered:
				case <-time.After(2 * time.Second):
					t.Error("segment 2 was not entered before inter-segment heartbeat")
				}
				// Verify live public status exposes continuation fields while segment 2 is in flight.
				app.status.invalidate()
				var activePayload struct {
					Active []map[string]any `json:"active"`
				}
				if err := json.Unmarshal(app.publicStatusJSON(true), &activePayload); err != nil {
					t.Errorf("decode active status: %v", err)
				}
				for _, row := range activePayload.Active {
					if row["continuation_triggered"] == true && row["continuation_segments"] == float64(1) {
						sawActiveContinuation = true
						break
					}
				}
				release()
			}
			if dataLine, ok := strings.CutPrefix(line, "data: "); ok {
				var chunk struct {
					Candidates []struct {
						FinishReason string `json:"finishReason"`
						Content      struct {
							Parts []struct {
								Text string `json:"text"`
							} `json:"parts"`
						} `json:"content"`
					} `json:"candidates"`
				}
				if json.Unmarshal([]byte(strings.TrimSpace(dataLine)), &chunk) == nil {
					for _, cand := range chunk.Candidates {
						if cand.FinishReason != "" {
							finishes = append(finishes, cand.FinishReason)
						}
						for _, part := range cand.Content.Parts {
							text.WriteString(part.Text)
							if strings.Contains(part.Text, "第一段正文") {
								sawSeg1 = true
							}
						}
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			t.Fatal(readErr)
		}
	}

	raw := rawAll.String()
	if calls.Load() != 2 {
		t.Fatalf("expected 2 upstream calls, got %d", calls.Load())
	}
	if !sawInterSegmentHeartbeat {
		t.Fatal("missing SSE keep-alive heartbeat between continuation segments")
	}
	if !sawActiveContinuation {
		t.Fatal("public active status did not report continuation_triggered=true and continuation_segments=1")
	}
	if text.String() != "第一段正文，第二段正文" {
		t.Fatalf("unexpected combined SSE text: %q", text.String())
	}
	if !reflect.DeepEqual(finishes, []string{"STOP"}) {
		t.Fatalf("unexpected finish reasons: %v", finishes)
	}
	for _, forbidden := range []string{"[触发长解码续传]", contToken, forcedE2EToolPrefix} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("SSE output leaked forbidden string %q: %s", forbidden, raw)
		}
	}

	// Wait for asynchronous usage_log persistence.
	deadline := time.Now().Add(4 * time.Second)
	var historyItem db.UsageHistoryItem
	found := false
	for time.Now().Before(deadline) {
		page, err := store.History(1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 0 {
			historyItem = page.Items[0]
			found = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !found {
		t.Fatal("usage_log record did not arrive")
	}
	if !historyItem.Success || !historyItem.ContinuationTriggered || historyItem.ContinuationSegments != 1 {
		t.Fatalf("unexpected usage_log record: %+v", historyItem)
	}
	if historyItem.TotalTokens != 30 {
		t.Fatalf("expected summed total tokens 30, got %d", historyItem.TotalTokens)
	}

	// Verify /status/data history returns continuation fields.
	app.status.invalidateAll()
	statusResp, err := http.Get(server.URL + "/status/data")
	if err != nil {
		t.Fatal(err)
	}
	defer statusResp.Body.Close()
	var publicData struct {
		History []map[string]any `json:"history"`
	}
	if err := json.NewDecoder(statusResp.Body).Decode(&publicData); err != nil {
		t.Fatal(err)
	}
	if len(publicData.History) != 1 || publicData.History[0]["continuation_triggered"] != true || publicData.History[0]["continuation_segments"] != float64(1) {
		t.Fatalf("unexpected public history payload: %+v", publicData.History)
	}

	// Verify admin history API returns continuation fields.
	rec := httptest.NewRecorder()
	app.admin.adminGetHistoryRecords(rec, httptest.NewRequest(http.MethodGet, "/api/admin/stats/history", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("admin history status=%d body=%s", rec.Code, rec.Body.String())
	}
	var adminData struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &adminData); err != nil {
		t.Fatal(err)
	}
	if len(adminData.Items) != 1 || adminData.Items[0]["continuation_triggered"] != true || adminData.Items[0]["continuation_segments"] != float64(1) {
		t.Fatalf("unexpected admin history payload: %+v", adminData.Items)
	}
}

func TestPublicAPIContinuationClientCancelBetweenSegments(t *testing.T) {
	var calls atomic.Int32
	seg2Started := make(chan struct{})
	seg2Canceled := make(chan struct{})

	_, server, store := newPublicContinuationServer(t, func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		toolName := syntheticToolNameFrom(t, variablesOf(t, bodyBytes))
		call := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if call == 1 {
			_, _ = io.WriteString(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"`+toolName+`","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"段1内容","willContinue":true}],"willContinue":true}}]}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, `data: {"candidates":[{"finishReason":"CONTINUATION","continuationToken":"tok-cancel-seg1"}]}`+"\n\n")
			w.(http.Flusher).Flush()
			return
		}
		if call == 2 {
			close(seg2Started)
			<-r.Context().Done()
			close(seg2Canceled)
			return
		}
		t.Errorf("canceled request must not start segment %d", call)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := publicTestRequest(http.MethodPost, server.URL+"/express/yes/v1beta/models/"+url.PathEscape("抗截断-gemini-4-argon")+":streamGenerateContent?alt=sse",
		"cancel-user", "dummy-google-key", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"cancel me"}]}]}`))
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	for {
		line, readErr := reader.ReadString('\n')
		if strings.Contains(line, "段1内容") {
			break
		}
		if readErr != nil {
			t.Fatalf("expected segment 1 text before cancel, err=%v", readErr)
		}
	}

	select {
	case <-seg2Started:
	case <-time.After(3 * time.Second):
		t.Fatal("segment 2 did not start")
	}

	cancel()
	_ = resp.Body.Close()

	select {
	case <-seg2Canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("segment 2 upstream request was not canceled after client disconnect")
	}

	if calls.Load() != 2 {
		t.Fatalf("expected exactly 2 calls, got %d", calls.Load())
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		page, err := store.History(1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 0 {
			row := page.Items[0]
			if row.Success || (row.StatusCode != 499 && row.StatusCode != http.StatusBadGateway) || (row.Integrity != "canceled" && row.Integrity != "incomplete") {
				t.Fatalf("unexpected canceled record: %+v", row)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("canceled continuation record did not arrive")
}

package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

type deadlineStallingResponseWriter struct {
	mu           sync.Mutex
	header       http.Header
	status       int
	deadline     time.Time
	stallWriteAt int
	writes       int
	failWrite    bool
	buf          bytes.Buffer
}

func newDeadlineStallingWriter(stallWriteAt int) *deadlineStallingResponseWriter {
	return &deadlineStallingResponseWriter{
		header:       make(http.Header),
		stallWriteAt: stallWriteAt,
	}
}

func (w *deadlineStallingResponseWriter) Header() http.Header { return w.header }

func (w *deadlineStallingResponseWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = code
	}
}

func (w *deadlineStallingResponseWriter) SetWriteDeadline(d time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline = d
	return nil
}

func (w *deadlineStallingResponseWriter) Flush() {}

func (w *deadlineStallingResponseWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.writes++
	n := w.writes
	dl := w.deadline
	fail := w.failWrite
	stall := w.stallWriteAt > 0 && n >= w.stallWriteAt
	w.mu.Unlock()

	if fail {
		return 0, errors.New("simulated downstream write error")
	}
	if stall {
		if !dl.IsZero() {
			if wait := time.Until(dl); wait > 0 {
				time.Sleep(wait)
			}
			return 0, os.ErrDeadlineExceeded
		}
		return 0, errors.New("unexpected unbounded write")
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestSSEWriteTimeoutUnblocksStalledPeerAndReleasesHeartbeatLock(t *testing.T) {
	origTimeout := sseWriteTimeout
	sseWriteTimeout = 30 * time.Millisecond
	defer func() { sseWriteTimeout = origTimeout }()

	w := newDeadlineStallingWriter(1)
	sw := newSSEWriter(w, "text/event-stream")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopHB := sw.idleHeartbeat(ctx, 10*time.Millisecond, cancel)

	start := time.Now()
	ok := sw.write("data: stalled\n\n")
	elapsed := time.Since(start)
	if ok || !sw.writeFailed {
		t.Fatalf("expected write timeout failure, got ok=%v writeFailed=%v", ok, sw.writeFailed)
	}
	if elapsed > time.Second {
		t.Fatalf("write timed out too slowly: %v", elapsed)
	}

	hbDone := make(chan struct{})
	go func() {
		stopHB()
		close(hbDone)
	}()
	select {
	case <-hbDone:
	case <-time.After(time.Second):
		t.Fatal("idleHeartbeat deadlocked after stalled write timeout")
	}
}

func TestStreamWriteFailureCancelsRequestContext(t *testing.T) {
	upstreamCanceled := make(chan struct{})
	upstreamFrameSent := make(chan struct{})
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		frame := `{"candidates":[{"content":{"parts":[{"text":"chunk-1"}],"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`
		_, _ = w.Write([]byte(frame))
		if flusher != nil {
			flusher.Flush()
		}
		close(upstreamFrameSent)
		<-r.Context().Done()
		close(upstreamCanceled)
	}, nil)

	g := &GeminiHandler{handler: handler{vc: fx.vc, cfg: config.GetProvider()}}
	badW := &deadlineStallingResponseWriter{header: make(http.Header), failWrite: true}
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))

	done := make(chan struct{})
	go func() {
		g.handleGeminiStreamGenerate(badW, req, "gemini-2.5-flash")
		close(done)
	}()

	<-upstreamFrameSent
	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("downstream write failure did not cancel upstream context")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not return after write failure")
	}
}

func clearActiveStatsForTest() {
	for _, a := range stats.ActiveRequests() {
		stats.StopReq(a.ReqID)
	}
}

func TestNonStreamWriteJSONFailureRecordsFailure(t *testing.T) {
	stats.Close()
	clearActiveStatsForTest()

	memDB, err := db.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer memDB.Close()
	store := db.NewUsageStore(memDB)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	clearActiveStatsForTest()
	defer func() {
		clearActiveStatsForTest()
		stats.Close()
	}()

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, geminiNonStreamFrame(`{"text":"complete reply"}`))
	}, nil)

	g := &GeminiHandler{handler: handler{vc: fx.vc, cfg: config.GetProvider()}}
	badW := &deadlineStallingResponseWriter{header: make(http.Header), failWrite: true}
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent",
		strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))

	g.handleGeminiGenerate(badW, req, "gemini-2.5-flash")
	stats.Close()

	page, err := store.History(1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("expected 1 history item, got %d", len(page.Items))
	}
	item := page.Items[0]
	if item.Success || item.StatusCode != http.StatusBadGateway || item.ErrorReason != downstreamWriteFailed {
		t.Fatalf("expected failed 502 accounting on writeJSON error, got: %+v", item)
	}
}

func TestForcedToolRequiredPlainTextDoesNotEmitEmptyShellOrMarkOutputStarted(t *testing.T) {
	stats.Close()
	clearActiveStatsForTest()

	memDB, err := db.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	store := db.NewUsageStore(memDB)
	if err := stats.Init(store); err != nil {
		t.Fatal(err)
	}
	clearActiveStatsForTest()

	firstPlainSent := make(chan struct{})
	allowFinish := make(chan struct{})
	var finishOnce sync.Once
	releaseFinish := func() {
		finishOnce.Do(func() { close(allowFinish) })
	}
	t.Cleanup(func() {
		releaseFinish()
		clearActiveStatsForTest()
		stats.Close()
		_ = memDB.Close()
	})

	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		plainFrame := `{"candidates":[{"content":{"parts":[{"text":"buffered plain chunk"}],"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`
		_, _ = w.Write([]byte(plainFrame))
		if flusher != nil {
			flusher.Flush()
		}
		close(firstPlainSent)

		select {
		case <-allowFinish:
		case <-r.Context().Done():
			return
		}
		stopFrame := `{"candidates":[{"content":{"parts":[],"role":"model"},"finishReason":"STOP"}]}`
		_, _ = w.Write([]byte(stopFrame))
		if flusher != nil {
			flusher.Flush()
		}
	}, nil)

	respCh := make(chan *http.Response, 1)
	go func() {
		resp := doPost(t, fx.server.URL+"/v1beta/models/"+vertexAntiModel()+":streamGenerateContent",
			"sk-test-key", simpleUserBody())
		respCh <- resp
	}()

	<-firstPlainSent
	time.Sleep(80 * time.Millisecond)

	var matched []stats.ActiveRequest
	for _, item := range stats.ActiveRequests() {
		if item.Model == "gemini-3.7-flash" {
			matched = append(matched, item)
		}
	}
	if len(matched) != 1 {
		releaseFinish()
		<-respCh
		t.Fatalf("expected 1 active anti-truncate request, got %d (all=%+v)", len(matched), stats.ActiveRequests())
	}
	if matched[0].OutputStarted || matched[0].TTFBMs != 0 {
		releaseFinish()
		<-respCh
		t.Fatalf("empty shell after bufferPlain must not mark OutputStarted or TTFB: %+v", matched[0])
	}

	releaseFinish()
	resp := <-respCh
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "buffered plain chunk") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, string(raw))
	}
}

func vertexAntiModel() string { return "抗截断-gemini-3.7-flash" }

func TestNonStreamAntiTruncateUnparseableArgsReturns502InsteadOfEmpty200(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		name := syntheticToolNameFrom(t, variablesOf(t, body))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, geminiNonStreamFrame(fmt.Sprintf(
			`{"text":"thinking...","thought":true},{"functionCall":{"name":%q,"args":"not json at all without content"}}`, name)))
	}, nil)

	resp := doPost(t, fx.server.URL+"/v1beta/models/"+vertexAntiModel()+":generateContent",
		"sk-test-key", simpleUserBody())
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 error when forced unwrap fails with empty visible content, got status=%d body=%s",
			resp.StatusCode, string(raw))
	}
}

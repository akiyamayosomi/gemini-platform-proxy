package api

import (
	"bufio"
	"context"
	"errors"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWaitingStreamFlushesOnlyCommentsThenSendsCancellation(t *testing.T) {
	finish := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		sw := newSSEWriter(w, "text/event-stream")
		stop := sw.idleHeartbeat(ctx, 5*time.Millisecond, cancel)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		stop()
		cancel()
		finishCanceledGeminiStream(w, sw, r.Context(), ctx, "")
	}))
	defer server.Close()
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal(resp.StatusCode, resp.Header)
	}
	stream := bufio.NewReader(resp.Body)
	for range 2 {
		first, err := stream.ReadString('\n')
		separator, sepErr := stream.ReadString('\n')
		if first != ": keep-alive\n" || separator != "\n" || err != nil || sepErr != nil {
			t.Fatal(first, separator, err, sepErr)
		}
	}
	close(finish)
	tail, err := io.ReadAll(stream)
	if err != nil || strings.Count(string(tail), "data: ") != 1 || !strings.Contains(string(tail), "DEADLINE_EXCEEDED") {
		t.Fatal(string(tail), err)
	}
}

func TestIdleHeartbeatContinuesAfterData(t *testing.T) {
	firstWritten := make(chan time.Time, 1)
	finish := make(chan struct{})
	const interval = 40 * time.Millisecond
	const firstFrame = "data: {\"text\":\"first\"}\n\n"
	const lastFrame = "data: {\"text\":\"last\"}\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		sw := newSSEWriter(w, "text/event-stream")
		stop := sw.idleHeartbeat(ctx, interval, cancel)
		firstWritten <- time.Now()
		sw.write(firstFrame)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		stop()
		sw.write(lastFrame)
	}))
	defer server.Close()
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	stream := bufio.NewReader(resp.Body)
	frame := make([]byte, len(firstFrame))
	if _, err := io.ReadFull(stream, frame); err != nil || string(frame) != firstFrame {
		t.Fatal(string(frame), err)
	}
	const comment = ": keep-alive\n\n"
	frame = make([]byte, len(comment))
	if _, err := io.ReadFull(stream, frame); err != nil || string(frame) != comment {
		t.Fatal(string(frame), err)
	}
	if elapsed := time.Since(<-firstWritten); elapsed < interval {
		t.Fatalf("heartbeat sent after %v, before %v of inactivity", elapsed, interval)
	}
	close(finish)
	tail, err := io.ReadAll(stream)
	if err != nil || !strings.HasSuffix(string(tail), lastFrame) {
		t.Fatal(string(tail), err)
	}
}

func TestCanceledRequestGetsTimeoutJSONInsteadOfSilentEmpty200(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	writeGeminiError(w, ctx, vertex.NewContextError(context.Canceled))
	if w.Code != 504 || !strings.Contains(w.Body.String(), "DEADLINE_EXCEEDED") || !strings.Contains(w.Body.String(), "请求超时取消") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestCanceledStreamFallbackBeforeAndAfterOutput(t *testing.T) {
	for _, partial := range []bool{false, true} {
		w := httptest.NewRecorder()
		sw := newSSEWriter(w, "text/event-stream")
		if partial {
			if !sw.write("data: {\"text\":\"already sent\"}\n\n") {
				t.Fatal("write failed")
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		e := finishCanceledGeminiStream(w, sw, context.Background(), ctx, "")
		if e == nil || e.Code != 504 {
			t.Fatal(e)
		}
		want := 504
		if partial {
			want = 200
		}
		if w.Code != want {
			t.Fatal(w.Code)
		}
		body := w.Body.String()
		if strings.Count(body, "DEADLINE_EXCEEDED") != 1 || !strings.Contains(body, "请求超时取消") {
			t.Fatal(body)
		}
		if partial && (!strings.Contains(body, "already sent") || strings.Contains(body, "finishReason")) {
			t.Fatal("partial output lost or fake success appended", body)
		}
	}
}
func TestWritableHTTPClientReceivesCancellationAndEOF(t *testing.T) {
	for _, stream := range []bool{false, true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithCancel(r.Context())
			sw := newSSEWriter(w, "text/event-stream")
			if stream {
				_ = sw.write("data: {\"text\":\"partial\"}\n\n")
			}
			cancel()
			_ = finishCanceledGeminiStream(w, sw, r.Context(), ctx, "")
		}))
		client := &http.Client{Timeout: time.Second}
		resp, err := client.Get(srv.URL)
		if err != nil {
			srv.Close()
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		srv.Close()
		if err != nil || !strings.Contains(string(body), "DEADLINE_EXCEEDED") {
			t.Fatal(string(body), err)
		}
	}
}
func TestDeadlineAndAdminCancellationAreDistinct(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	e := requestTerminalError(context.Background(), ctx, "", nil)
	if e == nil || e.Code != 504 || !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	admin := vertex.NewUnavailableError("request stopped by admin", errors.Join(errStoppedByAdmin, context.Canceled))
	c, stop := context.WithCancel(context.Background())
	stop()
	if normalizeDownstreamError(c, admin) != admin {
		t.Fatal("admin stop must not become timeout")
	}
	ordinary := vertex.NewRateLimitError("quota exhausted", 3, nil)
	if normalizeDownstreamError(context.Background(), ordinary) != ordinary {
		t.Fatal("normal upstream error changed")
	}
}

func TestFinishReasonDistinguishesCancellationSources(t *testing.T) {
	live := context.Background()
	upstream := &vertex.VertexError{Code: 499, Status: "CANCELLED", Message: "upstream closed the request", UpstreamResponse: `{"error":{"status":"CANCELLED"}}`}
	wire, detail := geminiTerminalResult(live, live, "", upstream)
	got := publicFinishReason("", wire.Code, detail, false, false).(map[string]any)
	if got["label"] != "上游取消" || got["detail"] != upstream.Message {
		t.Fatal(got)
	}
	for detail, want := range map[string]string{
		"client canceled request":          "用户取消",
		"request stopped by administrator": "管理员取消",
	} {
		got := publicFinishReason("", 499, detail, false, false).(map[string]any)
		if got["label"] != want {
			t.Fatal(got)
		}
	}
	afterOutput := publicFinishReason("", 499, upstreamCanceledDetailPrefix+upstream.Message, false, true).(map[string]any)
	if afterOutput["label"] != "出字取消" || afterOutput["detail"] != upstream.Message {
		t.Fatal(afterOutput)
	}
}

type flushFailureWriter struct{ *httptest.ResponseRecorder }

func (w *flushFailureWriter) FlushError() error { return errors.New("test transport flush failure") }
func TestSSEDetectsFlushFailure(t *testing.T) {
	w := &flushFailureWriter{httptest.NewRecorder()}
	sw := newSSEWriter(w, "text/event-stream")
	if sw.write("data: {}\n\n") {
		t.Fatal("flush failure ignored")
	}
	if !sw.writeFailed {
		t.Fatal("flush failure was not retained for accounting")
	}
	if got := publicFinishReason("STOP", 502, downstreamWriteFailed, false, false).(map[string]any); got["label"] != "客户端断连" {
		t.Fatal(got)
	}
}

func TestCanceledGeminiHandlersDoNotReturnEmptySuccess(t *testing.T) {
	for _, mode := range []string{"nonstream", "stream", "aggregate"} {
		t.Run(mode, func(t *testing.T) {
			fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {
				t.Error("canceled request must not send upstream")
				w.WriteHeader(500)
			}, nil)
			g := &GeminiHandler{handler: handler{vc: fx.vc, cfg: config.GetProvider()}}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			r := httptest.NewRequest("POST", "/v1beta/models/gemini-2.5-flash:streamGenerateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"test cancellation"}]}]}`)).WithContext(ctx)
			w := httptest.NewRecorder()
			if mode == "nonstream" {
				g.handleGeminiGenerate(w, r, "gemini-2.5-flash")
			} else if mode == "aggregate" {
				g.handleGeminiStreamGenerate(w, r, "gemini-2.5-flash-假流式")
			} else {
				g.handleGeminiStreamGenerate(w, r, "gemini-2.5-flash")
			}
			if w.Code != 504 || !strings.Contains(w.Body.String(), "DEADLINE_EXCEEDED") {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}

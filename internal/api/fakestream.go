package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
)

const downstreamWriteFailed = "downstream SSE write or flush failed"

const sseHeartbeatWriteTimeout = 5 * time.Second

var (
	sseWriteTimeout    = 30 * time.Second
	sseEmptyDataFrame  = []byte("data: {}\n\n")
	sseKeepAliveFrame  = []byte(": keep-alive\n\n")

	// RFC 8259 JSON 前导空白保活参数（可在测试中覆写）。
	jsonKeepaliveSpace            = []byte(" ")
	jsonKeepaliveMinDelay         = 5 * time.Second
	jsonKeepaliveMaxDelay         = 15 * time.Second
	jsonKeepaliveIntervalOverride time.Duration
)

// sseWriter 是带刷新的 SSE 响应写出器；write 返回 false 表示客户端断开或写超时。
// 首次写入数据或注释时提交 HTTP 200 和 SSE 响应头。
type sseWriter struct {
	mu          sync.Mutex
	w           http.ResponseWriter
	flush       func() error
	wroteHeader bool
	writeFailed bool
	contentType string
	lastWrite   time.Time
}

// ensureHeader 在首次写入时延迟发送 200 OK 和 Content-Type 等 SSE headers。
func (sw *sseWriter) ensureHeader() {
	if sw.wroteHeader {
		return
	}
	sw.w.Header().Set("Content-Type", sw.contentType)
	sw.w.Header().Set("Cache-Control", "no-cache, no-transform")
	sw.w.Header().Set("Connection", "keep-alive")
	sw.w.Header().Set("Transfer-Encoding", "chunked")
	sw.w.Header().Set("X-Accel-Buffering", "no")
	sw.w.WriteHeader(http.StatusOK)
	sw.wroteHeader = true
}

// hasWritten 返回 HTTP 状态码与 SSE 响应头是否已发送。
func (sw *sseWriter) hasWritten() bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.wroteHeader
}

// hasFailed 返回向下游写入或刷新是否已发生错误。
func (sw *sseWriter) hasFailed() bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.writeFailed
}

func applyWriteDeadline(w http.ResponseWriter, timeout time.Duration) (func(ok bool), bool) {
	if timeout <= 0 {
		return func(bool) {}, false
	}
	controller := http.NewResponseController(w)
	if controller.SetWriteDeadline(time.Now().Add(timeout)) != nil {
		return func(bool) {}, false
	}
	return func(ok bool) {
		if ok {
			_ = controller.SetWriteDeadline(time.Time{})
		}
	}, true
}

// write 写一条原始字符串并 flush。返回 false 表示客户端断开或写超时。
func (sw *sseWriter) write(line string) bool {
	return sw.writeBytes([]byte(line))
}

// writeBytes 写一条原始字节帧并 flush。返回 false 表示客户端断开或写超时。
func (sw *sseWriter) writeBytes(b []byte) bool {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.writeBytesLocked(b, sseWriteTimeout)
}

// writeJSON 使用 jsonx.MarshalSSEData 复用池化缓冲区编码并写出单条 SSE data 帧。
func (sw *sseWriter) writeJSON(obj any) bool {
	data, err := jsonx.MarshalSSEData(obj)
	if err != nil {
		return sw.writeBytes(sseEmptyDataFrame)
	}
	return sw.writeBytes(data)
}

func (sw *sseWriter) writeBytesLocked(b []byte, timeout time.Duration) bool {
	if sw.writeFailed {
		return false
	}
	sw.ensureHeader()
	releaseDeadline, _ := applyWriteDeadline(sw.w, timeout)
	if n, err := sw.w.Write(b); err != nil || n != len(b) {
		sw.writeFailed = true
		releaseDeadline(false)
		return false
	}
	if sw.flush != nil {
		if sw.flush() != nil {
			sw.writeFailed = true
			releaseDeadline(false)
			return false
		}
	}
	releaseDeadline(true)
	sw.lastWrite = time.Now()
	return true
}

// idleHeartbeat 在下游持续无写入满 interval 时发送保活帧，与正文写入互斥加锁。
func (sw *sseWriter) idleHeartbeat(ctx context.Context, interval time.Duration, onFailure context.CancelFunc) func() {
	if sw == nil || sw.flush == nil || interval <= 0 {
		return func() {}
	}
	keepAlivePayload := sseKeepAliveFrame
	if sw.contentType != "" && sw.contentType != "text/event-stream" {
		keepAlivePayload = []byte("\n")
	}
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				sw.mu.Lock()
				if ctx.Err() != nil {
					sw.mu.Unlock()
					return
				}
				if sw.writeFailed {
					sw.mu.Unlock()
					return
				}
				if remaining := time.Until(sw.lastWrite.Add(interval)); remaining > 0 {
					sw.mu.Unlock()
					timer.Reset(remaining)
					continue
				}
				ok := sw.writeBytesLocked(keepAlivePayload, sseHeartbeatWriteTimeout)
				sw.mu.Unlock()
				if !ok {
					if onFailure != nil {
						onFailure()
					}
					return
				}
				timer.Reset(interval)
			}
		}
	}()
	return func() {
		once.Do(stop)
		<-done
	}
}

// resolveJSONKeepaliveTiming 计算非流式 upstream_stream 模式下的前导空白保活启动延迟与周期。
// 延迟阈值取 min(15s, max(stream_heartbeat_seconds, 5s))；若心跳秒数为 0 则默认每 15s 保活一次，
// 确保快速请求及早期 4xx/5xx 失败仍正常返回原始 HTTP 状态码，而长耗时请求不会触发 100s 524 超时。
func resolveJSONKeepaliveTiming(cfg config.ConfigProvider) (initialDelay, interval time.Duration) {
	if jsonKeepaliveIntervalOverride > 0 {
		return jsonKeepaliveIntervalOverride, jsonKeepaliveIntervalOverride
	}
	hbSec := 0
	if cfg != nil {
		hbSec = cfg.StreamHeartbeatSeconds()
	}
	if hbSec <= 0 {
		return jsonKeepaliveMaxDelay, jsonKeepaliveMaxDelay
	}
	interval = config.Duration(hbSec, time.Second)
	initialDelay = interval
	if initialDelay < jsonKeepaliveMinDelay {
		initialDelay = jsonKeepaliveMinDelay
	}
	if initialDelay > jsonKeepaliveMaxDelay {
		initialDelay = jsonKeepaliveMaxDelay
	}
	return initialDelay, interval
}

// jsonKeepaliveWriter 为非流式 application/json 响应提供 RFC 8259 合法前导空白保活。
// 未触发保活前仍保持响应头未提交，失败可正常写出原始 HTTP 4xx/5xx；一旦到达延迟阈值，
// 提交 HTTP 200 application/json 并周期写出单字节空格并 Flush，结束时先彻底停止保活协程再写出完整合法 JSON。
type jsonKeepaliveWriter struct {
	mu          sync.Mutex
	w           http.ResponseWriter
	flush       func() error
	wroteHeader bool
	writeFailed bool
	stopped     bool
	stopCh      chan struct{}
	doneCh      chan struct{}
	stopOnce    sync.Once
}

func newJSONKeepaliveWriter(w http.ResponseWriter) *jsonKeepaliveWriter {
	_, canFlush := w.(http.Flusher)
	jw := &jsonKeepaliveWriter{
		w:      w,
		stopCh: make(chan struct{}),
	}
	if canFlush {
		jw.flush = http.NewResponseController(w).Flush
	}
	return jw
}

func (jw *jsonKeepaliveWriter) start(ctx context.Context, initialDelay, interval time.Duration, onFailure context.CancelFunc) {
	if jw == nil || jw.flush == nil || initialDelay <= 0 || interval <= 0 {
		return
	}
	jw.doneCh = make(chan struct{})
	go func() {
		defer close(jw.doneCh)
		timer := time.NewTimer(initialDelay)
		defer timer.Stop()
		for {
			select {
			case <-jw.stopCh:
				return
			case <-ctx.Done():
				return
			case <-timer.C:
				jw.mu.Lock()
				if jw.stopped || jw.writeFailed || ctx.Err() != nil {
					jw.mu.Unlock()
					return
				}
				if !jw.wroteHeader {
					jw.w.Header().Set("Content-Type", "application/json; charset=utf-8")
					jw.w.Header().Set("Cache-Control", "no-cache, no-transform")
					jw.w.Header().Set("X-Accel-Buffering", "no")
					jw.w.WriteHeader(http.StatusOK)
					jw.wroteHeader = true
				}
				releaseDeadline, _ := applyWriteDeadline(jw.w, sseHeartbeatWriteTimeout)
				n, err := jw.w.Write(jsonKeepaliveSpace)
				ok := err == nil && n == len(jsonKeepaliveSpace)
				if ok && jw.flush != nil {
					if jw.flush() != nil {
						ok = false
					}
				}
				releaseDeadline(ok)
				if !ok {
					jw.writeFailed = true
					jw.mu.Unlock()
					if onFailure != nil {
						onFailure()
					}
					return
				}
				jw.mu.Unlock()
				timer.Reset(interval)
			}
		}
	}()
}

func (jw *jsonKeepaliveWriter) stop() {
	if jw == nil {
		return
	}
	jw.stopOnce.Do(func() {
		jw.mu.Lock()
		jw.stopped = true
		jw.mu.Unlock()
		close(jw.stopCh)
	})
	if jw.doneCh != nil {
		<-jw.doneCh
	}
}

func (jw *jsonKeepaliveWriter) hasStarted() bool {
	if jw == nil {
		return false
	}
	jw.mu.Lock()
	defer jw.mu.Unlock()
	return jw.wroteHeader
}

func (jw *jsonKeepaliveWriter) hasFailed() bool {
	if jw == nil {
		return false
	}
	jw.mu.Lock()
	defer jw.mu.Unlock()
	return jw.writeFailed
}

// writeFinalJSON 停止保活并写出最终完整合法 JSON。
// 若未发过前导空白则按 status 正常写出；若已发过 200 头与前导空白则直接紧接写出完整 JSON 并 Flush。
func (jw *jsonKeepaliveWriter) writeFinalJSON(status int, body any) error {
	if jw == nil {
		return errors.New("nil jsonKeepaliveWriter")
	}
	jw.stop()
	jw.mu.Lock()
	defer jw.mu.Unlock()
	if jw.writeFailed {
		return errors.New(downstreamWriteFailed)
	}
	if !jw.wroteHeader {
		return writeJSON(jw.w, status, body)
	}
	data, err := jsonx.Marshal(body)
	if err != nil {
		data = []byte(`{"error":{"message":"响应序列化失败","type":"server_error","code":500}}`)
	}
	releaseDeadline, _ := applyWriteDeadline(jw.w, sseWriteTimeout)
	n, writeErr := jw.w.Write(data)
	if writeErr != nil {
		jw.writeFailed = true
		releaseDeadline(false)
		return writeErr
	}
	if n != len(data) {
		jw.writeFailed = true
		releaseDeadline(false)
		return io.ErrShortWrite
	}
	if jw.flush != nil {
		if fErr := jw.flush(); fErr != nil && !errors.Is(fErr, http.ErrNotSupported) {
			jw.writeFailed = true
			releaseDeadline(false)
			return fErr
		}
	}
	releaseDeadline(true)
	return err
}

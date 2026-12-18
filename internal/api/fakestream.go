package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
)

const downstreamWriteFailed = "downstream SSE write or flush failed"

const sseHeartbeatWriteTimeout = 5 * time.Second

var (
	sseWriteTimeout    = 30 * time.Second
	sseEmptyDataFrame  = []byte("data: {}\n\n")
	sseKeepAliveFrame  = []byte(": keep-alive\n\n")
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

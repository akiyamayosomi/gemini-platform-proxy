package vertex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
)

func firstPartText(ch *transform.GeminiChunk) string {
	if ch == nil || len(ch.Candidates) == 0 || ch.Candidates[0] == nil || ch.Candidates[0].Content == nil || len(ch.Candidates[0].Content.Parts) == 0 {
		return ""
	}
	return ch.Candidates[0].Content.Parts[0].Text
}

func TestScanStream_BufferHardLimit(t *testing.T) {
	const hardLimit = 64 * 1024 * 1024

	data := make([]byte, hardLimit+1024*1024)
	data[0] = '{'
	for i := 1; i < len(data); i++ {
		data[i] = 'x'
	}

	done := make(chan error, 1)
	go func() {
		done <- scanStream(context.Background(), bytes.NewReader(data), func(raw []byte) (bool, error) {
			return false, nil
		}, nil)
	}()

	select {
	case err := <-done:
		if err == nil {
			t.Error("expected error for oversized buffer, got nil")
		} else if !strings.Contains(err.Error(), "hard buffer limit") {
			t.Errorf("error should contain 'hard buffer limit', got: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("test timed out (possible OOM or hang)")
	}
}

// collectExpressStream 通过 scanStreamRaw + decodeExpressFrame 端到端扫描并解码 Express SSE 帧。
func collectExpressStream(t *testing.T, raw string) (emitted []*transform.GeminiChunk, finished bool, scanErr error) {
	t.Helper()
	scanErr = scanStreamRaw(context.Background(), strings.NewReader(raw), func(frame []byte) (bool, error) {
		decoded, err := decodeExpressFrame(frame, true)
		if err != nil {
			return false, err
		}
		if decoded.Chunk == nil {
			return false, nil
		}
		emitted = append(emitted, decoded.Chunk)
		fr := chunkFinishReasonTyped(decoded.Chunk)
		if fr != "" && fr != finishReasonUnspecified {
			finished = true
			if decoded.Chunk.UsageMetadata != nil {
				return true, nil
			}
		}
		return false, nil
	}, nil)
	return
}

func TestScanStream_MultiChunkBraceScan(t *testing.T) {
	raw := `data: {"candidates":[{"content":{"parts":[{"text":"Hello"}],"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED","index":0}]}` + "\n\n" +
		`data: {"candidates":[{"content":{"parts":[{"text":" world"}],"role":"model"},"finishReason":"STOP","index":0}]}` + "\n\n"
	emitted, stopped, err := collectExpressStream(t, raw)
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if len(emitted) != 2 {
		t.Fatalf("emitted=%d, want 2", len(emitted))
	}
	if got := firstPartText(emitted[0]); got != "Hello" {
		t.Errorf("chunk0 text=%q, want Hello", got)
	}
	if got := firstPartText(emitted[1]); got != " world" {
		t.Errorf("chunk1 text=%q, want ' world'", got)
	}
	if !stopped {
		t.Error("收到真实 STOP 应触发 finished")
	}
}

// 首帧 FINISH_REASON_UNSPECIFIED 绝不能截断。
func TestScanStream_UnspecifiedDoesNotTruncate(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 5; i++ {
		sb.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"x\"}],\"role\":\"model\"},\"finishReason\":\"FINISH_REASON_UNSPECIFIED\"}]}\n\n")
	}
	sb.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"end\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}]}\n\n")
	emitted, stopped, err := collectExpressStream(t, sb.String())
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if len(emitted) != 6 {
		t.Fatalf("emitted=%d, want 6", len(emitted))
	}
	if !stopped {
		t.Error("末帧 STOP 应触发 finished")
	}
}

// 真实 finishReason 与末段文本同帧到达：该帧仍要 emit（内容不丢）。
func TestScanStream_FinishWithContentSameFrame(t *testing.T) {
	raw := `data: {"candidates":[{"content":{"parts":[{"text":"final text"}],"role":"model"},"finishReason":"MAX_TOKENS"}]}` + "\n\n"
	emitted, stopped, err := collectExpressStream(t, raw)
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if len(emitted) != 1 {
		t.Fatalf("emitted=%d, want 1", len(emitted))
	}
	if got := firstPartText(emitted[0]); got != "final text" {
		t.Errorf("text=%q, want 'final text'", got)
	}
	if !stopped {
		t.Error("MAX_TOKENS 应触发 finished")
	}
}

// 增量扫描跨网络 chunk：逐字节投喂，验证 O(n) 续扫状态机正确性。
func TestScanStream_SplitAcrossReads(t *testing.T) {
	raw := `data: {"candidates":[{"content":{"parts":[{"text":"split me"}],"role":"model"},"finishReason":"STOP"}]}` + "\n\n"
	var emitted []*transform.GeminiChunk
	err := scanStreamRaw(context.Background(), &splitReader{data: []byte(raw), chunk: 1}, func(frame []byte) (bool, error) {
		decoded, err := decodeExpressFrame(frame, true)
		if err != nil {
			return false, err
		}
		if decoded.Chunk != nil {
			emitted = append(emitted, decoded.Chunk)
		}
		return false, nil
	}, nil)
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if len(emitted) != 1 {
		t.Fatalf("emitted=%d, want 1", len(emitted))
	}
	if got := firstPartText(emitted[0]); got != "split me" {
		t.Errorf("text=%q", got)
	}
}

// 字符串里含花括号 / 转义引号，不能被误判为对象边界。
func TestScanStream_BracesInsideString(t *testing.T) {
	raw := `data: {"candidates":[{"content":{"parts":[{"text":"a {nested} \"quote\" } brace"}],"role":"model"},"finishReason":"STOP"}]}` + "\n\n"
	emitted, _, err := collectExpressStream(t, raw)
	if err != nil {
		t.Fatalf("scan error: %v", err)
	}
	if len(emitted) != 1 {
		t.Fatalf("emitted=%d, want 1", len(emitted))
	}
	if got := firstPartText(emitted[0]); got != `a {nested} "quote" } brace` {
		t.Errorf("text=%q", got)
	}
}

// 验证长流多帧压实：单次读入含大量连续帧 + 尾部半帧时，头部压实不丢失数据也不错位。
func TestScanStream_CompactsHeaderOnLongBurst(t *testing.T) {
	frame := `data: {"candidates":[{"content":{"parts":[{"text":"` + strings.Repeat("a", 500) + `"}],"role":"model"}}]}` + "\n\n"
	const totalFrames = 80
	var sb strings.Builder
	for range totalFrames {
		sb.WriteString(frame)
	}
	data := []byte(sb.String())

	// 使用 12KB 分片，使单次 Read 包含多个完整帧加尾部残缺半帧，触发 head > 8192 头部压实路径。
	count := 0
	err := scanStreamRaw(context.Background(), &splitReader{data: data, chunk: 12 * 1024}, func(raw []byte) (bool, error) {
		decoded, err := decodeExpressFrame(raw, true)
		if err != nil {
			return false, err
		}
		if decoded.Chunk == nil || len(firstPartText(decoded.Chunk)) != 500 {
			return false, fmt.Errorf("corrupted frame %d", count)
		}
		count++
		return false, nil
	}, nil)
	if err != nil {
		t.Fatalf("scanStreamRaw error: %v", err)
	}
	if count != totalFrames {
		t.Fatalf("frames=%d, want %d", count, totalFrames)
	}
}

// 验证 scanStreamRaw + decodeExpressFrame 对语法非法帧返回脱敏协议错误，不泄漏续传令牌。
func TestScanStreamRaw_MalformedFrameDoesNotLeakToken(t *testing.T) {
	malformed := `{"candidates":[{"continuationToken":"secret-raw-token",}]}`
	err := scanStreamRaw(context.Background(), strings.NewReader(malformed), func(raw []byte) (bool, error) {
		_, err := decodeExpressFrame(raw, true)
		return false, err
	}, nil)
	if err == nil {
		t.Fatal("expected protocol error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "protocol error") || !strings.Contains(msg, "raw_len=") {
		t.Fatalf("unexpected error format: %q", msg)
	}
	if strings.Contains(msg, "secret-raw-token") {
		t.Fatalf("error leaked secret token: %q", msg)
	}
}

func BenchmarkScanStream(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 100; i++ {
		sb.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hello world\"}],\"role\":\"model\"},\"finishReason\":\"STOP\"}]}\n\n")
	}
	input := sb.String()

	b.ReportAllocs()
	b.ResetTimer()

	for b.Loop() {
		_ = scanStreamRaw(context.Background(), strings.NewReader(input), func(raw []byte) (bool, error) {
			_, err := decodeExpressFrame(raw, true)
			return false, err
		}, nil)
	}
}

// TestScanStream_TouchActivity 验证 scanStream 在读取到数据时调用 touchActivity。
func TestScanStream_TouchActivity(t *testing.T) {
	var callCount atomic.Int32
	touchActivity := func() {
		callCount.Add(1)
	}
	data := `{"candidates":[{"content":{"parts":[{"text":"hello"}],"role":"model"},"finishReason":"STOP"}]}`

	err := scanStream(context.Background(), strings.NewReader(data), func(raw []byte) (bool, error) {
		return true, nil
	}, touchActivity)

	if err != nil {
		t.Fatalf("scanStream error: %v", err)
	}
	if callCount.Load() == 0 {
		t.Error("touchActivity should be called at least once")
	}
}

// TestIdleWatcher_TriggersOnTimeout 验证原子时间戳空闲 watcher 模式。
func TestIdleWatcher_TriggersOnTimeout(t *testing.T) {
	pr, pw := io.Pipe()

	var (
		lastActiveUnixNano atomic.Int64
		idleTriggered      atomic.Bool
	)
	lastActiveUnixNano.Store(time.Now().UnixNano())
	done := make(chan struct{})

	idleTimeout := 200 * time.Millisecond

	touchActivity := func() {
		lastActiveUnixNano.Store(time.Now().UnixNano())
	}

	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				last := time.Unix(0, lastActiveUnixNano.Load())
				elapsed := time.Since(last)
				if elapsed > idleTimeout {
					if idleTriggered.CompareAndSwap(false, true) {
						pr.Close()
					}
					return
				}
			case <-done:
				return
			}
		}
	}()

	errCh := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		errCh <- scanStream(ctx, pr, func(raw []byte) (bool, error) {
			return false, nil
		}, touchActivity)
	}()

	initialData := `{"candidates":[{"content":{"parts":[{"text":"ping"}],"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`
	_, writeErr := pw.Write([]byte(initialData))
	if writeErr != nil {
		t.Fatalf("write initial data: %v", writeErr)
	}

	select {
	case err := <-errCh:
		pw.Close()
		close(done)
		if err == nil {
			t.Error("scanStream 对非 EOF 读错误应返回包装错误, 得到 nil")
		} else if !strings.Contains(err.Error(), "stream read") {
			t.Errorf("scanStream 错误应含 'stream read' 前缀, 得到: %v", err)
		}
		if !idleTriggered.Load() {
			t.Error("idle watcher 应触发 idleTriggered")
		}
	case <-time.After(3 * time.Second):
		pw.Close()
		close(done)
		t.Fatal("超时：idle watcher 未能在预期时间内触发")
	}
}

// TestScanStream_MalformedCompleteFrame_ReturnsProtocolError 验证花括号配平但
// JSON 语法非法的完整帧 → 可重试协议错误，回调不被调用。
func TestScanStream_MalformedCompleteFrame_ReturnsProtocolError(t *testing.T) {
	called := 0
	err := scanStream(context.Background(), strings.NewReader(`{"a":}`), func(raw []byte) (bool, error) {
		called++
		return false, nil
	}, nil)
	if err == nil {
		t.Fatal("expected protocol error")
	}
	if !strings.Contains(err.Error(), "protocol error") {
		t.Errorf("err should contain 'protocol error', got: %v", err)
	}
	if called != 0 {
		t.Errorf("callback should not be called for malformed frame, got %d calls", called)
	}
}

// 超长畸形帧：错误信息必须截断且携带 raw_len，不得泄漏完整 payload。
func TestScanStream_MalformedFrame_TruncatesPayloadInError(t *testing.T) {
	long := strings.Repeat("x", 10000)
	err := scanStream(context.Background(), strings.NewReader(`{"a":`+long+`}`), func(raw []byte) (bool, error) {
		return false, nil
	}, nil)
	if err == nil {
		t.Fatal("expected protocol error")
	}
	if len(err.Error()) > 500 {
		t.Errorf("error 应截断 payload, len=%d: %v", len(err.Error()), err)
	}
	if !strings.Contains(err.Error(), fmt.Sprintf("raw_len=%d", len(long)+6)) {
		t.Errorf("err should carry raw_len, got: %v", err)
	}
}

// splitReader 按固定 chunk 大小逐块投喂数据，模拟网络流分片（测增量续扫）。
type splitReader struct {
	data  []byte
	chunk int
	pos   int
}

func (r *splitReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	end := r.pos + r.chunk
	if end > len(r.data) {
		end = len(r.data)
	}
	n := copy(p, r.data[r.pos:end])
	r.pos += n
	return n, nil
}

// unexpectedEOFReader 先投喂一帧有效数据，随后以 io.ErrUnexpectedEOF 中断（模拟半路断流）。
type unexpectedEOFReader struct {
	data []byte
	pos  int
	done bool
}

func (r *unexpectedEOFReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.ErrUnexpectedEOF
	}
	if r.pos >= len(r.data) {
		r.done = true
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

// TestScanStream_NonEOFReadError_ReturnsNetworkError 验证非 EOF 读错误以 network 错误上抛且透传 cause。
func TestScanStream_NonEOFReadError_ReturnsNetworkError(t *testing.T) {
	emitted := 0
	reader := &unexpectedEOFReader{data: []byte(`{"candidates":[{"content":{"parts":[{"text":"partial"}],"role":"model"},"finishReason":"FINISH_REASON_UNSPECIFIED"}]}`)}
	err := scanStream(context.Background(), reader, func(raw []byte) (bool, error) {
		emitted++
		return false, nil
	}, nil)

	if err == nil {
		t.Fatal("非 EOF 读错误应返回错误，实际 nil")
	}
	if !strings.Contains(err.Error(), "stream read") {
		t.Errorf("错误应含 'stream read' 前缀，实际: %v", err)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("errors.Is 应穿透到 io.ErrUnexpectedEOF，实际: %v", err)
	}
	if emitted != 1 {
		t.Errorf("有效帧应回调 1 次，实际 %d", emitted)
	}
}

// TestScanStream_CleanEOF_ReturnsNil 验证干净 EOF 返回 nil。
func TestScanStream_CleanEOF_ReturnsNil(t *testing.T) {
	err := scanStream(context.Background(), strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"ok"}],"role":"model"},"finishReason":"STOP"}]}`), func(raw []byte) (bool, error) {
		return true, nil
	}, nil)
	if err != nil {
		t.Fatalf("干净 EOF 应返回 nil，实际 %v", err)
	}
}

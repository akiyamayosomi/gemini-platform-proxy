package vertex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
)

// scanStream 跨 chunk 增量扫描花括号配对，逐个完整 JSON 对象回调 onObject（O(n)）。
//
// 增量扫描：
// 跨网络 chunk 维护 head/scanPos/braceCount/inString/escape 状态，下个 chunk 从上次扫到的位置
// 续扫；每次消费完对象后按需原地复位或前移压实，保持缓冲区锚定在底层数组索引 0，
// 防止切片右移导致底层数组反复扩容与回收容量缩水。
//
// onObject 返回 (stop, err)：stop=true 即正常结束扫描；客户端断开由 ctx.Err() 路径处理；
// err 非 nil 即中断并上抛（上游错误）。
//
// raw 生命周期契约：onObject 收到的 raw 指向内部复用缓冲区的切片，仅在回调执行期间有效，
// 禁止逃逸（不得存储、不得启动 goroutine 使用）；下游若需保留须自行 copy。
const maxRecycleBufferSize = 256 * 1024 // 256KB 累积缓冲池最大复用阈值，防止单次超大包导致常驻内存泄漏

// ErrStreamRead 标记上游响应体读取阶段发生的非 EOF 传输中断（如 RST、UnexpectedEOF），
// 供上层通过 errors.Is 判定可恢复断流而非依赖错误文案前缀。
var ErrStreamRead = errors.New("stream read")

var accumBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 0, 32*1024)
		return &buf
	},
}

var scanBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 16*1024)
		return &buf
	},
}

// scanStream 在回调 onObject 前执行 JSON 语法校验，保证畸形完整帧不会进入下游回调。
func scanStream(ctx context.Context, body io.Reader, onObject func(raw []byte) (bool, error), touchActivity func()) error {
	return scanStreamCore(ctx, body, true, onObject, touchActivity)
}

// scanStreamRaw 跳过前置 json.Valid 全量预扫，直接把花括号配平的原始对象交给下游
// 单趟解码器（decodeExpressFrame）在反序列化时一次性完成语法检验与字段提取，
// 避免热路径对每条 SSE 帧做重复 JSON 扫描。
func scanStreamRaw(ctx context.Context, body io.Reader, onObject func(raw []byte) (bool, error), touchActivity func()) error {
	return scanStreamCore(ctx, body, false, onObject, touchActivity)
}

func scanStreamCore(ctx context.Context, body io.Reader, validateJSON bool, onObject func(raw []byte) (bool, error), touchActivity func()) error {
	bufPtr := scanBufferPool.Get().(*[]byte)
	defer scanBufferPool.Put(bufPtr)
	readBuf := *bufPtr

	accumBufPtr := accumBufferPool.Get().(*[]byte)
	buf := (*accumBufPtr)[:0]
	defer func() {
		if cap(buf) <= maxRecycleBufferSize {
			*accumBufPtr = buf[:0]
			accumBufferPool.Put(accumBufPtr)
		}
	}()

	head := 0    // buf 中未消费数据的起始偏移（始终 <= scanPos <= len(buf)）。
	scanPos := 0 // 已扫到的位置（buf 内），下个网络 chunk 从这里续扫。
	startIdx := 0
	braceCount := 0
	inString := false
	escape := false

	const (
		maxBufferSize     = 4 * 1024 * 1024
		hardMaxBufferSize = 64 * 1024 * 1024
		compactThreshold  = 8192
	)

	for {
		n, readErr := body.Read(readBuf)
		if n > 0 {
			if touchActivity != nil {
				touchActivity()
			}
			buf = append(buf, readBuf[:n]...)

			if len(buf)-head > hardMaxBufferSize {
				return fmt.Errorf("scanStream: single object exceeds hard buffer limit of %d bytes", hardMaxBufferSize)
			}

			if len(buf)-head > maxBufferSize && braceCount == 0 {
				log.Printf("[DEBUG-scan] buffer exceeded %d bytes, resetting from scanPos=%d", maxBufferSize, scanPos)
				remaining := copy(buf, buf[scanPos:])
				buf = buf[:remaining]
				head = 0
				scanPos = 0
				startIdx = 0
			}

			for {
				if scanPos == head {
					// 找下一个对象的起始 '{'。
					rel := bytes.IndexByte(buf[head:], '{')
					if rel == -1 {
						buf = buf[:0]
						head = 0
						scanPos = 0
						break
					}
					startIdx = head + rel
					scanPos = startIdx
					braceCount = 0
					inString = false
					escape = false
				}

				endIdx := -1
				for i := scanPos; i < len(buf); i++ {
					ch := buf[i]
					if inString {
						if escape {
							escape = false
							continue
						}
						if ch == '\\' {
							escape = true
							continue
						}
						if ch == '"' {
							inString = false
						}
						continue
					}
					switch ch {
					case '"':
						inString = true
					case '{':
						braceCount++
					case '}':
						braceCount--
						if braceCount == 0 {
							endIdx = i
						}
					}
					if endIdx != -1 {
						break
					}
				}

				if endIdx != -1 {
					jsonStr := buf[startIdx : endIdx+1]
					head = endIdx + 1
					scanPos = head

					if validateJSON && !json.Valid(jsonStr) {
						// 畸形完整帧：花括号配平但 JSON 语法非法 → 可补位的上游协议错误
						// （不能静默跳过，否则流末尾会误报空响应）。仅记录错误类别与帧长度，
						// 不携带原始预览文本，防止含令牌的畸形帧在提取前被回显。
						return NewNetworkError(fmt.Errorf("streamScan: invalid JSON object from upstream (protocol error), raw_len=%d",
							len(jsonStr)))
					}

					stop, err := onObject(jsonStr)
					if err != nil {
						return err
					}
					if stop {
						return nil
					}

					// 消费完本帧且 onObject 返回后，原地复位或压实头部，
					// 保持 buf 锚定在底层数组索引 0，避免右移导致反复扩容。
					if head == len(buf) {
						buf = buf[:0]
						head = 0
						scanPos = 0
						break
					}
					if head > compactThreshold && len(buf)-head < cap(buf)/2 {
						remaining := copy(buf, buf[head:])
						buf = buf[:remaining]
						head = 0
						scanPos = 0
					}
				} else {
					// 未扫到完整对象：记下已扫位置，下个 chunk 续扫，不重扫前缀。
					scanPos = len(buf)
					break
				}
			}
		}

		if readErr != nil {
			if ctx.Err() != nil {
				return context.Canceled
			}
			if errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) {
				return readErr
			}
			// 仅干净 EOF 视为流正常结束（上层按 got_content 判定空响应）。
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			// 其余读错误（TCP 断连/RST/ErrUnexpectedEOF/ErrClosedPipe 等）：真实中断，
			// 不得伪装成干净 EOF，否则上层会把半路断流当作正常收尾并在客户端补发假 STOP。
			// 归为 network 类（可重试）：与畸形完整帧协议错误的既有处理保持一致。
			return NewNetworkError(fmt.Errorf("%w: %w", ErrStreamRead, readErr))
		}
	}
}

// parseJSONObject 将单个 JSON 对象字节切片解析为 map，解析失败返回 nil。
func parseJSONObject(b []byte) map[string]any {
	b = bytes.TrimSpace(b)
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil
	}
	return obj
}

// truncateStr 截断字符串到 max 长度，用于日志输出避免巨型 payload 刷屏。
func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

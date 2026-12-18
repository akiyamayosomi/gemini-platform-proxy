// Package jsonx 提供关闭 HTML 转义的 JSON 序列化。
package jsonx

import (
	"bytes"
	"encoding/json"
	"sync"
)

const (
	// maxPooledBufferCap 限制归还 sync.Pool 的 buffer 容量上限，防止偶发超大响应永久占用堆内存。
	maxPooledBufferCap = 1 << 20
)

var sseBufPool = sync.Pool{
	New: func() any {
		buf := new(bytes.Buffer)
		buf.Grow(512)
		return buf
	},
}

// Marshal 序列化为 JSON，不做 HTML 转义、不转义非 ASCII。
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// json.Encoder.Encode 会在末尾追加一个换行符，去掉以与 json.Marshal 输出一致。
	b := buf.Bytes()
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
	}
	return b, nil
}

// MarshalSSEData 使用 sync.Pool 复用缓冲区，将 v 直接编码为单帧 SSE 数据
// （"data: <compact-json>\n\n"，关闭 HTML 转义），并返回独立拥有的字节切片。
func MarshalSSEData(v any) ([]byte, error) {
	buf := sseBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer func() {
		if buf.Cap() <= maxPooledBufferCap {
			buf.Reset()
			sseBufPool.Put(buf)
		}
	}()

	buf.WriteString("data: ")
	enc := json.NewEncoder(buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	// json.Encoder.Encode 已在末尾写入一个 '\n'，再补一个 '\n' 凑齐 SSE 帧尾 "\n\n"。
	b := buf.Bytes()
	if len(b) == 0 || b[len(b)-1] != '\n' {
		buf.WriteString("\n\n")
	} else {
		buf.WriteByte('\n')
	}
	return bytes.Clone(buf.Bytes()), nil
}

// Truthy 判断解析出的 JSON 值是否为真（nil、false、空串、0、空切片、空对象为假，其余为真）。
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	default:
		return true
	}
}

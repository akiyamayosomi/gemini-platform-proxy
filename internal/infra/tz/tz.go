package tz

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata"
)

// DefaultTimezone 是系统默认使用的标准 IANA 时区名。
const DefaultTimezone = "Asia/Shanghai"

type state struct {
	loc  *time.Location
	name string
}

var current atomic.Pointer[state]

func init() {
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		loc = time.FixedZone(DefaultTimezone, 8*3600)
	}
	current.Store(&state{loc: loc, name: DefaultTimezone})
}

func loadState() *state {
	if s := current.Load(); s != nil && s.loc != nil {
		return s
	}
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		loc = time.FixedZone(DefaultTimezone, 8*3600)
	}
	s := &state{loc: loc, name: DefaultTimezone}
	current.Store(s)
	return s
}

// Validate 校验并归一化 IANA 时区名称：
// 空字符串归一化为 DefaultTimezone；拒绝宿主机本地时区 "Local"；
// 其余交由 time.LoadLocation 验证并返回对应的 *time.Location 与规范名称。
func Validate(name string) (*time.Location, string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = DefaultTimezone
	}
	if strings.EqualFold(trimmed, "Local") {
		return nil, "", fmt.Errorf("不允许使用宿主本地时区 Local，请指定标准 IANA 时区名（如 %s）", DefaultTimezone)
	}
	loc, err := time.LoadLocation(trimmed)
	if err != nil {
		return nil, "", fmt.Errorf("无效的 IANA 时区名 %q: %w", trimmed, err)
	}
	return loc, trimmed, nil
}

// Set 校验并原子切换全局运行态时区，不修改 Go 标准库全局 time.Local，无数据竞争。
func Set(name string) (*time.Location, string, error) {
	loc, canonical, err := Validate(name)
	if err != nil {
		return nil, "", err
	}
	current.Store(&state{loc: loc, name: canonical})
	return loc, canonical, nil
}

// Location 返回当前生效的 *time.Location。
func Location() *time.Location {
	return loadState().loc
}

// Name 返回当前生效的标准 IANA 时区名。
func Name() string {
	return loadState().name
}

// Now 返回当前生效时区的当前时刻。
func Now() time.Time {
	return time.Now().In(Location())
}

// In 将给定时间转换为当前生效时区。
func In(t time.Time) time.Time {
	return t.In(Location())
}

// Unix 将 Unix 秒时间戳转换为当前生效时区的 time.Time。
func Unix(sec int64) time.Time {
	return time.Unix(sec, 0).In(Location())
}

// Format 将给定时间按当前生效时区以指定 layout 格式化。
func Format(t time.Time, layout string) string {
	return t.In(Location()).Format(layout)
}

// OffsetLabel 返回给定时刻在当前生效时区下的偏移标签（例如 UTC、UTC+8、UTC+5:30、UTC-4）。
// 若传入零值时间，则使用当前时刻计算偏移。
func OffsetLabel(t time.Time) string {
	if t.IsZero() {
		t = Now()
	} else {
		t = t.In(Location())
	}
	_, offset := t.Zone()
	if offset == 0 {
		return "UTC"
	}
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	hours := offset / 3600
	mins := (offset % 3600) / 60
	secs := offset % 60
	if secs != 0 {
		return fmt.Sprintf("UTC%s%d:%02d:%02d", sign, hours, mins, secs)
	}
	if mins != 0 {
		return fmt.Sprintf("UTC%s%d:%02d", sign, hours, mins)
	}
	return fmt.Sprintf("UTC%s%d", sign, hours)
}

type logWriter struct {
	mu          sync.Mutex
	dst         io.Writer
	atLineStart bool
	buf         bytes.Buffer
}

// NewLogWriter 包装目标 Writer，供 main.go 配合 log.SetFlags(0) 使用：
// 对每行日志实时按当前配置时区写入 "2006/01/02 15:04:05 " 时间戳前缀，
// 并发安全且热切换时区后立即对下一条日志生效。
func NewLogWriter(dst io.Writer) io.Writer {
	return &logWriter{
		dst:         dst,
		atLineStart: true,
	}
}

func (w *logWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dst == nil {
		return len(p), nil
	}
	prefix := Now().Format("2006/01/02 15:04:05 ")
	w.buf.Reset()
	w.buf.Grow(len(p) + len(prefix))

	rest := p
	for len(rest) > 0 {
		if w.atLineStart {
			w.buf.WriteString(prefix)
			w.atLineStart = false
		}
		if idx := bytes.IndexByte(rest, '\n'); idx >= 0 {
			w.buf.Write(rest[:idx+1])
			rest = rest[idx+1:]
			w.atLineStart = true
		} else {
			w.buf.Write(rest)
			break
		}
	}
	if _, err := w.dst.Write(w.buf.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}

package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

func TestDailyLoggerDirectDailyWriteAndSafeClose(t *testing.T) {
	_, _, _ = tz.Set(tz.DefaultTimezone)
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })

	logDir := filepath.Join(t.TempDir(), "logs")
	l := NewDailyLogger(logDir)

	msg := []byte("hello world\n")
	n, err := l.Write(msg)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != len(msg) {
		t.Fatalf("wrote %d bytes, want %d", n, len(msg))
	}

	// 不再生成 logs_latest.log，直接写入配置时区当日 gpp-YYYY-MM-DD.log。
	if _, err := os.Stat(filepath.Join(logDir, legacyLatestLogFileName)); !os.IsNotExist(err) {
		t.Fatalf("不应再创建 logs_latest.log, stat err=%v", err)
	}
	todayPath := filepath.Join(logDir, dailyLogFileName(tz.Now().Format("2006-01-02")))
	content, err := os.ReadFile(todayPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", todayPath, err)
	}
	if !strings.Contains(string(content), "STARTUP:") || !strings.Contains(string(content), "hello world") {
		t.Fatalf("unexpected content: %q", string(content))
	}

	// Close 仅关闭 fd，不删除也不搬移当日文件。
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	afterClose, err := os.ReadFile(todayPath)
	if err != nil {
		t.Fatalf("当日日志文件在 Close 后不应消失: %v", err)
	}
	if !strings.Contains(string(afterClose), "hello world") {
		t.Fatalf("Close 后内容丢失: %q", string(afterClose))
	}
	if _, err := l.Write([]byte("after close\n")); err == nil {
		t.Fatal("Close 后继续 Write 应返回错误")
	}
}

func TestDailyLoggerBlueGreenDualInstanceCloseIsolation(t *testing.T) {
	_, _, _ = tz.Set(tz.DefaultTimezone)
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })

	logDir := filepath.Join(t.TempDir(), "logs")
	blue := NewDailyLogger(logDir)
	green := NewDailyLogger(logDir)
	defer func() { _ = green.Close() }()

	// 两个槽位并发写入同一按日日志文件。
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 20 {
			_, _ = blue.Write([]byte(fmt.Sprintf("blue-line-%d\n", i)))
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 20 {
			_, _ = green.Write([]byte(fmt.Sprintf("green-line-%d\n", i)))
		}
	}()
	wg.Wait()

	// 模拟旧槽位 blue 下线 Close：绝不能删除日志文件或破坏 green 的句柄与 TailLines。
	if err := blue.Close(); err != nil {
		t.Fatalf("blue.Close: %v", err)
	}

	if _, err := green.Write([]byte("green-after-blue-close\n")); err != nil {
		t.Fatalf("green.Write after blue.Close: %v", err)
	}
	tail, err := green.TailLines(50, 1<<20)
	if err != nil {
		t.Fatalf("green.TailLines: %v", err)
	}
	if !strings.Contains(tail, "green-after-blue-close") {
		t.Fatalf("green 续写内容未出现在 TailLines 中: %q", tail)
	}
	if !strings.Contains(tail, "blue-line-0") || !strings.Contains(tail, "green-line-0") {
		t.Fatalf("双槽并发写入日志缺失: %q", tail)
	}
}

func TestDailyLoggerMidnightRotationAndTimezoneCrossDay(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	honolulu, err := time.LoadLocation("Pacific/Honolulu")
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	// 2026-12-30 23:59:50 +08:00
	cur := time.Date(2026, 12, 30, 23, 59, 50, 0, shanghai)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}

	logDir := filepath.Join(t.TempDir(), "logs")
	l := newDailyLoggerWithClock(logDir, clock)
	defer func() { _ = l.Close() }()

	if _, err := l.Write([]byte("before-midnight\n")); err != nil {
		t.Fatalf("Write before midnight: %v", err)
	}

	// 1. 跨午夜到 2026-12-31 00:00:05 +08:00：自动轮转到 gpp-2026-12-31.log。
	mu.Lock()
	cur = time.Date(2026, 12, 31, 0, 0, 5, 0, shanghai)
	mu.Unlock()
	if _, err := l.Write([]byte("after-midnight\n")); err != nil {
		t.Fatalf("Write after midnight: %v", err)
	}

	day1, err := os.ReadFile(filepath.Join(logDir, "gpp-2026-12-30.log"))
	if err != nil || !strings.Contains(string(day1), "before-midnight") || strings.Contains(string(day1), "after-midnight") {
		t.Fatalf("gpp-2026-12-30.log content mismatch: err=%v body=%q", err, string(day1))
	}
	day2, err := os.ReadFile(filepath.Join(logDir, "gpp-2026-12-31.log"))
	if err != nil || !strings.Contains(string(day2), "after-midnight") || strings.Contains(string(day2), "before-midnight") {
		t.Fatalf("gpp-2026-12-31.log content mismatch: err=%v body=%q", err, string(day2))
	}

	// 2. 模拟热改时区至 Pacific/Honolulu (UTC-10)：同一瞬间回到 2026-12-30，应切回写入 gpp-2026-12-30.log。
	mu.Lock()
	cur = cur.In(honolulu)
	mu.Unlock()
	if _, err := l.Write([]byte("after-tz-switch\n")); err != nil {
		t.Fatalf("Write after tz switch: %v", err)
	}
	day1Again, err := os.ReadFile(filepath.Join(logDir, "gpp-2026-12-30.log"))
	if err != nil || !strings.Contains(string(day1Again), "after-tz-switch") {
		t.Fatalf("热改时区跨日未切回 gpp-2026-12-30.log: err=%v body=%q", err, string(day1Again))
	}
}

func TestDailyLoggerTailLinesCrossDayAndLegacyFallback(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	var mu sync.Mutex
	cur := time.Date(2026, 12, 31, 0, 1, 0, 0, shanghai)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}

	logDir := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 写入前两天历史按日日志与遗留 logs_latest.log。
	if err := os.WriteFile(filepath.Join(logDir, "gpp-2026-12-29.log"), []byte("d29-1\nd29-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "gpp-2026-12-30.log"), []byte("d30-1\nd30-2\nd30-3\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	l := newDailyLoggerWithClock(logDir, clock)
	defer func() { _ = l.Close() }()
	// 当日仅有 STARTUP 1 行 + 本行共 2 行。
	if _, err := l.Write([]byte("d31-1\n")); err != nil {
		t.Fatal(err)
	}

	// 请求 6 行：当日 2 行（STARTUP + d31-1）+ 昨日 3 行（d30-1..3）+ 前日尾部 1 行（d29-2）。
	tail, err := l.TailLines(6, 1<<20)
	if err != nil {
		t.Fatalf("TailLines cross day: %v", err)
	}
	lines := strings.Split(tail, "\n")
	if len(lines) != 6 {
		t.Fatalf("expected 6 lines, got %d: %q", len(lines), lines)
	}
	if lines[0] != "d29-2" || lines[1] != "d30-1" || lines[2] != "d30-2" || lines[3] != "d30-3" || !strings.Contains(lines[4], "STARTUP:") || lines[5] != "d31-1" {
		t.Fatalf("cross-day TailLines order mismatch: %#v", lines)
	}

	// 兼容场景：目录仅有历史 logs_latest.log，当日文件被清空为空。
	legacyDir := filepath.Join(t.TempDir(), "legacy")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, legacyLatestLogFileName), []byte("legacy-1\nlegacy-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyLogger := &DailyLogger{logDir: legacyDir, nowFn: clock, done: make(chan struct{})}
	legacyTail, err := legacyLogger.TailLines(10, 1<<20)
	if err != nil {
		t.Fatalf("TailLines legacy: %v", err)
	}
	if legacyTail != "legacy-1\nlegacy-2" {
		t.Fatalf("legacy TailLines = %q, want legacy-1\\nlegacy-2", legacyTail)
	}
}

func TestDailyLoggerClearOnlyClearsToday(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	cur := time.Date(2026, 12, 31, 10, 0, 0, 0, shanghai)

	logDir := filepath.Join(t.TempDir(), "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	yesterdayPath := filepath.Join(logDir, "gpp-2026-12-30.log")
	if err := os.WriteFile(yesterdayPath, []byte("yesterday-archive\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	l := newDailyLoggerWithClock(logDir, func() time.Time { return cur })
	defer func() { _ = l.Close() }()

	if _, err := l.Write([]byte("hello today line\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := l.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	todayPath := filepath.Join(logDir, "gpp-2026-12-31.log")
	b, err := os.ReadFile(todayPath)
	if err != nil {
		t.Fatalf("ReadFile today: %v", err)
	}
	if strings.Contains(string(b), "hello today line") {
		t.Fatalf("当日日志清空后不应残留旧内容: %q", string(b))
	}
	if !strings.Contains(string(b), "LOG CLEARED: 2026-12-31 10:00:00") {
		t.Fatalf("清空标记缺失或时区不对: %q", string(b))
	}

	// 历史按日归档必须保留。
	yb, err := os.ReadFile(yesterdayPath)
	if err != nil || string(yb) != "yesterday-archive\n" {
		t.Fatalf("Clear 不应影响历史按日文件: err=%v body=%q", err, string(yb))
	}

	// 截断后重新打开的追加句柄可正常继续写入。
	if _, err := l.Write([]byte("after clear\n")); err != nil {
		t.Fatalf("Write after clear: %v", err)
	}
	b2, _ := os.ReadFile(todayPath)
	if !strings.Contains(string(b2), "after clear") {
		t.Fatalf("清空后续写内容丢失: %q", string(b2))
	}
}

func TestDailyLoggerConfigurableRetentionCleanup(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, shanghai)

	logDir := filepath.Join(t.TempDir(), "logs")
	l := newDailyLoggerWithClock(logDir, func() time.Time { return now })
	defer func() { _ = l.Close() }()

	if l.RetentionDays() != DefaultRetentionDays {
		t.Fatalf("default RetentionDays = %d, want %d", l.RetentionDays(), DefaultRetentionDays)
	}
	l.SetRetentionDays(3)
	if l.RetentionDays() != 3 {
		t.Fatalf("RetentionDays = %d, want 3", l.RetentionDays())
	}
	l.SetRetentionDays(0)
	if l.RetentionDays() != 3 {
		t.Fatalf("SetRetentionDays(0) should be ignored, got %d", l.RetentionDays())
	}
	l.SetRetentionDays(999)
	if l.RetentionDays() != 365 {
		t.Fatalf("SetRetentionDays(999) should clamp to 365, got %d", l.RetentionDays())
	}
	l.SetRetentionDays(3)

	// 4 天前 -> 过期删除；2 天前 -> 保留；遗留过期 logs_latest.log -> 删除。
	expiredDaily := filepath.Join(logDir, "gpp-2026-12-26.log")
	keptDaily := filepath.Join(logDir, "gpp-2026-12-28.log")
	expiredLegacy := filepath.Join(logDir, legacyLatestLogFileName)
	for _, p := range []string{expiredDaily, keptDaily, expiredLegacy} {
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldMod := now.Add(-4 * 24 * time.Hour)
	_ = os.Chtimes(expiredLegacy, oldMod, oldMod)

	l.cleanup()

	if _, err := os.Stat(expiredDaily); !os.IsNotExist(err) {
		t.Fatalf("过期按日日志应被清理: %s", expiredDaily)
	}
	if _, err := os.Stat(expiredLegacy); !os.IsNotExist(err) {
		t.Fatalf("过期遗留 logs_latest.log 应被清理: %s", expiredLegacy)
	}
	if _, err := os.Stat(keptDaily); err != nil {
		t.Fatalf("保留期内的按日日志不应被误删: %v", err)
	}
	todayFile := filepath.Join(logDir, "gpp-2026-12-30.log")
	if _, err := os.Stat(todayFile); err != nil {
		t.Fatalf("当日日志不应被清理: %v", err)
	}
}

func TestDailyLoggerTailLines(t *testing.T) {
	_, _, _ = tz.Set(tz.DefaultTimezone)
	t.Cleanup(func() { _, _, _ = tz.Set(tz.DefaultTimezone) })

	logDir := filepath.Join(t.TempDir(), "logs")
	l := NewDailyLogger(logDir)
	defer func() { _ = l.Close() }()

	// 覆盖多块读取（> 64KB）并混入空行。
	var b strings.Builder
	for i := 1; i <= 2500; i++ {
		fmt.Fprintf(&b, "line-%04d %s\n\n", i, strings.Repeat("x", 32))
	}
	if _, err := l.Write([]byte(b.String())); err != nil {
		t.Fatalf("Write: %v", err)
	}

	tail, err := l.TailLines(5, 1<<20)
	if err != nil {
		t.Fatalf("TailLines: %v", err)
	}
	lines := strings.Split(tail, "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines, got %d: %q", len(lines), tail)
	}
	for i, wantIdx := range []int{2496, 2497, 2498, 2499, 2500} {
		wantPrefix := fmt.Sprintf("line-%04d ", wantIdx)
		if !strings.HasPrefix(lines[i], wantPrefix) {
			t.Fatalf("line[%d]=%q, want prefix %q", i, lines[i], wantPrefix)
		}
	}

	// 验证 maxBytes 上限生效且不返回截断半行。
	bounded, err := l.TailLines(1000, 1024)
	if err != nil {
		t.Fatalf("TailLines bounded: %v", err)
	}
	if int64(len(bounded)) > 1024 {
		t.Fatalf("TailLines exceeded maxBytes: got %d bytes", len(bounded))
	}
	boundedLines := strings.Split(bounded, "\n")
	if len(boundedLines) == 0 || !strings.HasPrefix(boundedLines[0], "line-") {
		t.Fatalf("bounded first line looks truncated: %q", boundedLines)
	}
	if !strings.HasPrefix(boundedLines[len(boundedLines)-1], "line-2500 ") {
		t.Fatalf("bounded last line mismatch: %q", boundedLines[len(boundedLines)-1])
	}

	// 验证并发写与 TailLines 并发安全。
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range 50 {
			_, _ = l.Write([]byte(fmt.Sprintf("concurrent-%d\n", i)))
		}
	}()
	go func() {
		defer wg.Done()
		for range 50 {
			if _, err := l.TailLines(20, 64*1024); err != nil {
				t.Errorf("concurrent TailLines: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}

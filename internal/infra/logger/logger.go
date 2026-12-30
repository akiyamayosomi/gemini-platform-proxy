package logger

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/tz"
)

const (
	// DefaultRetentionDays 是按日运行日志的默认保留天数。
	DefaultRetentionDays = 7

	legacyLatestLogFileName = "logs_latest.log"
	dailyLogPrefix          = "gpp-"
	dailyLogSuffix          = ".log"
	defaultTailLines        = 200
	defaultTailBytes        = int64(1 << 20)
	tailReadChunkBytes      = int64(32 * 1024)
)

// DailyLogger 按统一配置时区直接追加写入 gpp-YYYY-MM-DD.log：
// 跨午夜或热改时区跨日时自动轮转至新日期文件；Close 仅释放自身句柄，绝不搬移或删除任何日志文件。
type DailyLogger struct {
	mu            sync.Mutex
	logDir        string
	currentDate   string
	currentFd     *os.File
	closed        bool
	retentionDays atomic.Int64
	nowFn         func() time.Time
	done          chan struct{}
	closeOnce     sync.Once
}

func dailyLogFileName(date string) string {
	return dailyLogPrefix + date + dailyLogSuffix
}

func parseDailyLogDate(name string) (string, time.Time, bool) {
	if !strings.HasPrefix(name, dailyLogPrefix) || !strings.HasSuffix(name, dailyLogSuffix) {
		return "", time.Time{}, false
	}
	dateStr := name[len(dailyLogPrefix) : len(name)-len(dailyLogSuffix)]
	if len(dateStr) != len("2006-01-02") {
		return "", time.Time{}, false
	}
	parsed, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return "", time.Time{}, false
	}
	return dateStr, parsed, true
}

// NewDailyLogger 在指定目录下创建按日运行日志记录器并启动过期清理协程。
func NewDailyLogger(dir string) *DailyLogger {
	return newDailyLoggerWithClock(dir, tz.Now)
}

func newDailyLoggerWithClock(dir string, nowFn func() time.Time) *DailyLogger {
	if nowFn == nil {
		nowFn = tz.Now
	}
	_ = os.MkdirAll(dir, 0o700)

	dl := &DailyLogger{
		logDir: dir,
		nowFn:  nowFn,
		done:   make(chan struct{}),
	}
	dl.retentionDays.Store(DefaultRetentionDays)

	now := dl.now()
	if f, err := dl.ensureFileLocked(now); err == nil && f != nil {
		startupMsg := fmt.Sprintf("\n========== STARTUP: %s (Timestamp: %d) ==========\n", now.Format("2006-01-02 15:04:05"), now.Unix())
		_, _ = f.WriteString(startupMsg)
	}

	go dl.cleanupRoutine()
	return dl
}

func (l *DailyLogger) now() time.Time {
	if l != nil && l.nowFn != nil {
		return l.nowFn()
	}
	return tz.Now()
}

// SetRetentionDays 动态设置按日运行日志保留天数（范围 1..365，<=0 忽略）。
func (l *DailyLogger) SetRetentionDays(days int) {
	if l == nil || days < 1 {
		return
	}
	if days > 365 {
		days = 365
	}
	l.retentionDays.Store(int64(days))
}

// RetentionDays 返回当前运行日志保留天数（默认 7 天）。
func (l *DailyLogger) RetentionDays() int {
	if l == nil {
		return DefaultRetentionDays
	}
	d := l.retentionDays.Load()
	if d < 1 {
		return DefaultRetentionDays
	}
	if d > 365 {
		return 365
	}
	return int(d)
}

func (l *DailyLogger) ensureFileLocked(now time.Time) (*os.File, error) {
	if l.closed {
		return nil, fmt.Errorf("logger closed")
	}
	date := now.Format("2006-01-02")
	if l.currentFd != nil && l.currentDate == date {
		return l.currentFd, nil
	}
	if l.currentFd != nil {
		_ = l.currentFd.Close()
		l.currentFd = nil
	}
	targetPath := filepath.Join(l.logDir, dailyLogFileName(date))
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(targetPath, 0o600)
	l.currentFd = f
	l.currentDate = date
	return f, nil
}

func (l *DailyLogger) Write(p []byte) (n int, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := l.ensureFileLocked(l.now())
	if err != nil {
		return 0, err
	}
	return f.Write(p)
}

// Clear 仅截断清空当日 gpp-YYYY-MM-DD.log 并写入按配置时区格式化的清空标记，
// 截断后重新打开当日追加句柄，保留更早的历史按日归档文件。
func (l *DailyLogger) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return fmt.Errorf("logger closed")
	}
	now := l.now()
	date := now.Format("2006-01-02")
	targetPath := filepath.Join(l.logDir, dailyLogFileName(date))

	if l.currentFd != nil {
		_ = l.currentFd.Close()
		l.currentFd = nil
	}

	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_ = os.Chmod(targetPath, 0o600)
	_, werr := f.WriteString(fmt.Sprintf("\n========== LOG CLEARED: %s ==========\n", now.Format("2006-01-02 15:04:05")))
	cerr := f.Close()

	reopened, rerr := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if rerr == nil {
		l.currentFd = reopened
		l.currentDate = date
	}
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return rerr
}

// TailLines 优先读取当日 gpp-YYYY-MM-DD.log 尾部最后 maxLines 行非空日志；
// 若刚过零点当日文件为空或不足 maxLines 行，自动按日期倒序往前续读更早的按日日志文件补足，
// 若目录中仍存在历史 logs_latest.log 亦作为最后兜底补齐。最多扫描总计 maxBytes 字节。
func (l *DailyLogger) TailLines(maxLines int, maxBytes int64) (string, error) {
	if l == nil {
		return "", fmt.Errorf("logger is nil")
	}
	if maxLines <= 0 {
		maxLines = defaultTailLines
	}
	if maxBytes <= 0 {
		maxBytes = defaultTailBytes
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	candidates, err := l.tailCandidateFilesLocked(l.now())
	if err != nil {
		return "", err
	}
	if len(candidates) == 0 {
		return "", nil
	}

	revLines := make([]string, 0, min(maxLines, 256))
	remainingBytes := maxBytes

	for _, path := range candidates {
		if len(revLines) >= maxLines || remainingBytes <= 0 {
			break
		}
		need := maxLines - len(revLines)
		fileRev, usedBytes, hitBudget, err := tailFileReverse(path, need, remainingBytes)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		revLines = append(revLines, fileRev...)
		remainingBytes -= usedBytes
		if hitBudget {
			break
		}
	}

	slices.Reverse(revLines)
	return strings.Join(revLines, "\n"), nil
}

func (l *DailyLogger) tailCandidateFilesLocked(now time.Time) ([]string, error) {
	entries, err := os.ReadDir(l.logDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	todayDate := now.Format("2006-01-02")
	var hasToday bool
	var olderDates []string
	var futureDates []string
	var hasLegacy bool

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == legacyLatestLogFileName {
			hasLegacy = true
			continue
		}
		dateStr, _, ok := parseDailyLogDate(name)
		if !ok {
			continue
		}
		switch {
		case dateStr == todayDate:
			hasToday = true
		case dateStr < todayDate:
			olderDates = append(olderDates, dateStr)
		default:
			futureDates = append(futureDates, dateStr)
		}
	}

	slices.Sort(olderDates)
	slices.Reverse(olderDates)
	slices.Sort(futureDates)
	slices.Reverse(futureDates)

	paths := make([]string, 0, 1+len(olderDates)+len(futureDates)+1)
	if hasToday {
		paths = append(paths, filepath.Join(l.logDir, dailyLogFileName(todayDate)))
	}
	for _, d := range olderDates {
		paths = append(paths, filepath.Join(l.logDir, dailyLogFileName(d)))
	}
	for _, d := range futureDates {
		paths = append(paths, filepath.Join(l.logDir, dailyLogFileName(d)))
	}
	if hasLegacy {
		paths = append(paths, filepath.Join(l.logDir, legacyLatestLogFileName))
	}
	return paths, nil
}

// tailFileReverse 从单个文件尾部逆向分块读取最多 maxLines 行非空日志，最多扫描 maxBytes 字节。
// 返回逆序行列表、消耗的字节预算与是否触发 maxBytes 预算上限。
func tailFileReverse(path string, maxLines int, maxBytes int64) ([]string, int64, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, 0, false, err
	}
	size := info.Size()
	if size <= 0 {
		return nil, 0, false, nil
	}

	floorOffset := max(int64(0), size-maxBytes)
	scannedBytes := size - floorOffset
	hitBudget := floorOffset > 0
	offset := size
	var carry []byte
	chunkBuf := make([]byte, min(tailReadChunkBytes, scannedBytes))
	var workBuf []byte
	revLines := make([]string, 0, min(maxLines, 256))

	for offset > floorOffset && len(revLines) < maxLines {
		readLen := min(tailReadChunkBytes, offset-floorOffset)
		start := offset - readLen
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, 0, false, err
		}
		chunk := chunkBuf[:readLen]
		if _, err := io.ReadFull(f, chunk); err != nil {
			return nil, 0, false, err
		}
		data := chunk
		if len(carry) > 0 {
			workBuf = append(workBuf[:0], chunk...)
			workBuf = append(workBuf, carry...)
			data = workBuf
		}
		end := len(data)
		for len(revLines) < maxLines {
			idx := bytes.LastIndexByte(data[:end], '\n')
			if idx < 0 {
				break
			}
			line := string(data[idx+1 : end])
			if strings.TrimSpace(line) != "" {
				revLines = append(revLines, line)
			}
			end = idx
		}
		if len(revLines) >= maxLines {
			carry = nil
			break
		}
		carry = append(carry[:0], data[:end]...)
		offset = start
	}

	if len(revLines) < maxLines && len(carry) > 0 {
		includeCarry := floorOffset == 0
		if !includeCarry && floorOffset > 0 {
			// 若截断边界前一字节恰好是换行符，则 carry 仍是完整行；否则仅当未收集到任何完整行时保留。
			var prev [1]byte
			if _, err := f.ReadAt(prev[:], floorOffset-1); err == nil && prev[0] == '\n' {
				includeCarry = true
			} else if len(revLines) == 0 {
				includeCarry = true
				// 跳过可能从多字节 UTF-8 字符中间截断的续字节（10xxxxxx）。
				for len(carry) > 0 && (carry[0]&0xC0) == 0x80 {
					carry = carry[1:]
				}
			}
		}
		if includeCarry {
			line := string(carry)
			if strings.TrimSpace(line) != "" {
				revLines = append(revLines, line)
			}
		}
	}

	// 计算本次实际输出占用的字节（含行间换行符），确保跨文件续读总字节不超 maxBytes。
	var outBytes int64
	for _, line := range revLines {
		outBytes += int64(len(line)) + 1
	}
	usedBytes := max(scannedBytes, outBytes)
	return revLines, usedBytes, hitBudget, nil
}

// Close 仅停止清理协程并关闭自身持有的文件句柄，绝不搬移或删除任何日志文件。
func (l *DailyLogger) Close() error {
	l.closeOnce.Do(func() {
		close(l.done)
	})

	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.currentFd != nil {
		err := l.currentFd.Close()
		l.currentFd = nil
		return err
	}
	return nil
}

func (l *DailyLogger) cleanupRoutine() {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			l.cleanup()
		case <-l.done:
			return
		}
	}
}

func (l *DailyLogger) cleanup() {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries, err := os.ReadDir(l.logDir)
	if err != nil {
		return
	}
	now := l.now()
	loc := now.Location()
	days := l.RetentionDays()
	todayDate := now.Format("2006-01-02")
	cutoffTime := now.Add(-time.Duration(days) * 24 * time.Hour)

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), dailyLogSuffix) {
			continue
		}
		name := entry.Name()
		if dateStr, parsed, ok := parseDailyLogDate(name); ok {
			if dateStr == todayDate {
				continue
			}
			// 该按日日志在配置时区中的结束时刻（次日零点）早于保留截止时刻则视为过期。
			dayEnd := time.Date(parsed.Year(), parsed.Month(), parsed.Day()+1, 0, 0, 0, 0, loc)
			if dayEnd.Before(cutoffTime) {
				_ = os.Remove(filepath.Join(l.logDir, name))
			}
			continue
		}
		// 兼容历史遗留 logs_latest.log 或其他旧 .log 文件：按修改时间超过保留天数后清理。
		if info, infoErr := entry.Info(); infoErr == nil && info.ModTime().In(loc).Before(cutoffTime) {
			_ = os.Remove(filepath.Join(l.logDir, name))
		}
	}
}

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
	"time"
)

const (
	latestLogFileName  = "logs_latest.log"
	defaultTailLines   = 200
	defaultTailBytes   = int64(1 << 20)
	tailReadChunkBytes = int64(32 * 1024)
)

// DailyLogger 将运行日志追加写入 logs_latest.log，并在关闭时归档至按日命名的日志文件。
type DailyLogger struct {
	mu        sync.Mutex
	logDir    string
	latestFd  *os.File
	done      chan struct{}
	closeOnce sync.Once
}

// NewDailyLogger 在指定目录下创建按日归档日志记录器并启动过期清理协程。
func NewDailyLogger(dir string) *DailyLogger {
	_ = os.MkdirAll(dir, 0o700)

	latestPath := filepath.Join(dir, latestLogFileName)
	f, _ := os.OpenFile(latestPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if f != nil {
		_ = os.Chmod(latestPath, 0o600)
	}

	if f != nil {
		now := time.Now()
		startupMsg := fmt.Sprintf("\n========== STARTUP: %s (Timestamp: %d) ==========\n", now.Format("2006-01-02 15:04:05"), now.Unix())
		_, _ = f.WriteString(startupMsg)
	}

	dl := &DailyLogger{
		logDir:   dir,
		latestFd: f,
		done:     make(chan struct{}),
	}
	go dl.cleanupRoutine()
	return dl
}

func (l *DailyLogger) Write(p []byte) (n int, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.latestFd == nil {
		return 0, fmt.Errorf("logger closed")
	}
	return l.latestFd.Write(p)
}

// Clear 截断清空 logs_latest.log 并写入清空时间标记。
// Windows 下常开的 O_APPEND 句柄无截断权限，因此单独以 O_WRONLY|O_TRUNC 打开完成截断。
func (l *DailyLogger) Clear() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.latestFd == nil {
		return fmt.Errorf("logger closed")
	}
	f, err := os.OpenFile(filepath.Join(l.logDir, latestLogFileName), os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(fmt.Sprintf("\n========== LOG CLEARED: %s ==========\n", time.Now().Format("2006-01-02 15:04:05")))
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

// TailLines 从 logs_latest.log 尾部 Seek 分块读取最后 maxLines 行非空日志，
// 最多扫描尾部 maxBytes 字节，避免对大日志文件整文件 os.ReadFile 引发 OOM。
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

	latestPath := filepath.Join(l.logDir, latestLogFileName)
	f, err := os.Open(latestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	if size <= 0 {
		return "", nil
	}

	floorOffset := max(int64(0), size-maxBytes)
	offset := size
	var carry []byte
	chunkBuf := make([]byte, min(tailReadChunkBytes, size-floorOffset))
	var workBuf []byte
	revLines := make([]string, 0, min(maxLines, 256))

	for offset > floorOffset && len(revLines) < maxLines {
		readLen := min(tailReadChunkBytes, offset-floorOffset)
		start := offset - readLen
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return "", err
		}
		chunk := chunkBuf[:readLen]
		if _, err := io.ReadFull(f, chunk); err != nil {
			return "", err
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

	slices.Reverse(revLines)
	return strings.Join(revLines, "\n"), nil
}

func (l *DailyLogger) Close() error {
	l.closeOnce.Do(func() {
		close(l.done)
	})

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.latestFd != nil {
		_ = l.latestFd.Close()
		l.latestFd = nil
	}

	latestPath := filepath.Join(l.logDir, latestLogFileName)
	nowDate := time.Now().Format("2006-01-02")
	targetPath := filepath.Join(l.logDir, fmt.Sprintf("gpp-%s.log", nowDate))

	// Create or open the target file regardless of whether there's data
	dst, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		if src, srcErr := os.Open(latestPath); srcErr == nil {
			_, _ = io.Copy(dst, src)
			_ = src.Close()
		}
		_ = dst.Close()
	}

	// Always remove logs_latest.log
	_ = os.Remove(latestPath)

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
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") || entry.Name() == latestLogFileName {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(l.logDir, entry.Name()))
		}
	}
}

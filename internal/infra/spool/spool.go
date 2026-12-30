// Package spool 提供支持超阈值自动溢出至临时文件的先写后读字节缓冲。
package spool

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
)

var (
	//nolint:gochecknoglobals // Internal spool state
	maxMemSize atomic.Int64 // 0 = unlimited（永不落盘）
	//nolint:gochecknoglobals // Internal spool state
	spilledBytes atomic.Int64
	//nolint:gochecknoglobals // Internal gzip writer pool
	gzipWriterPool = sync.Pool{
		New: func() any {
			return gzip.NewWriter(io.Discard)
		},
	}
)

// SetMaxSpillBytes 原子更新全局内存缓冲溢出阈值（字节；<=0 表示不限制）。
func SetMaxSpillBytes(limit int64) {
	maxMemSize.Store(limit)
}

// SpilledBytes 返回进程启动以来写入临时文件的累计字节数。
func SpilledBytes() int64 { return spilledBytes.Load() }

// Buffer 是支持自动磁盘溢出的先写后读字节缓冲，供单次请求内串行写入后读取。
type Buffer struct { //nolint:govet
	mem          []byte
	file         *os.File
	filePath     string
	totalWritten int64
	spilled      bool
	memoryLimit  int64

	gzMu    sync.Mutex
	gzBuf   *Buffer
	gzDone  bool
	gzReady atomic.Bool
	gzCount int
}

// New 构造一个空 Buffer。
func New() *Buffer { return &Buffer{} } //nolint:exhaustruct

// NewLimited 构造带单实例内存上限的 Buffer；实际阈值取全局配置与 limit 中的较小正值。
func NewLimited(limit int64) *Buffer { return &Buffer{memoryLimit: limit} }

// Write 实现 io.Writer：优先写入内存，超出 maxMemSize 后溢出到临时文件。
func (b *Buffer) Write(p []byte) (int, error) {
	if b.gzReady.Load() {
		b.invalidateGzip()
	}
	if b.spilled {
		n, err := b.file.Write(p)
		if n > 0 {
			b.totalWritten += int64(n)
			spilledBytes.Add(int64(n))
		}
		return n, err
	}

	limit := maxMemSize.Load()
	if b.memoryLimit > 0 && (limit <= 0 || b.memoryLimit < limit) {
		limit = b.memoryLimit
	}
	if limit > 0 && int64(len(b.mem)+len(p)) > limit {
		tmp, err := os.CreateTemp("", "spool-*")
		if err != nil {
			return 0, fmt.Errorf("spool create temp: %w", err)
		}
		_ = tmp.Chmod(0o600)
		b.file = tmp
		b.filePath = tmp.Name()
		b.spilled = true

		if len(b.mem) > 0 {
			if _, err := b.file.Write(b.mem); err != nil {
				return 0, fmt.Errorf("spool flush mem: %w", err)
			}
		}
		n, err := b.file.Write(p)
		if n > 0 {
			b.totalWritten = int64(len(b.mem)) + int64(n)
		}
		b.mem = nil
		spilledBytes.Add(b.totalWritten)
		return n, err

	}

	b.mem = append(b.mem, p...)
	b.totalWritten += int64(len(p))
	return len(p), nil
}

// Len 返回已写入的总字节数（含溢出到磁盘的部分）。
func (b *Buffer) Len() int64 {
	if b.spilled {
		return b.totalWritten
	}
	return int64(len(b.mem))
}

// Reader 返回从头读取已写内容的 io.Reader。
// 已溢出时 seek 到文件开头返回 *os.File，否则返回 bytes.Reader。
func (b *Buffer) Reader() (io.Reader, error) {
	if b.spilled {
		return io.NewSectionReader(b.file, 0, b.totalWritten), nil
	}
	return bytes.NewReader(b.mem), nil
}

// Section 返回指定区间的独立只读游标；写入完成后可供多个读取方并发读取。
func (b *Buffer) Section(offset, length int64) io.Reader {
	if b.spilled {
		return io.NewSectionReader(b.file, offset, length)
	}
	return bytes.NewReader(b.mem[offset : offset+length])
}

// Gzip 懒加载并缓存当前内容的 Gzip 压缩缓冲（仅在首次满足条件时压缩一次，并发安全）。
// 仅当原始内容长度 >= minBytes 且压缩后体积严格小于原始内容长度时返回缓存缓冲与 true；
// 否则返回 (nil, false)。压缩缓冲继承当前 Buffer 的内存溢出阈值，并随 Close 一并释放。
func (b *Buffer) Gzip(minBytes int64) (*Buffer, bool) {
	if b == nil {
		return nil, false
	}
	rawLen := b.Len()
	if rawLen <= 0 || rawLen < minBytes {
		return nil, false
	}
	b.gzMu.Lock()
	defer b.gzMu.Unlock()
	if b.gzDone {
		if b.gzBuf != nil {
			return b.gzBuf, true
		}
		return nil, false
	}

	gz := NewLimited(b.memoryLimit)
	zw := gzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(gz)
	_, copyErr := io.Copy(zw, b.Section(0, rawLen))
	closeErr := zw.Close()
	zw.Reset(io.Discard)
	gzipWriterPool.Put(zw)

	b.gzCount++
	b.gzDone = true
	b.gzReady.Store(true)
	if copyErr != nil || closeErr != nil || gz.Len() >= rawLen {
		_ = gz.Close()
		return nil, false
	}
	b.gzBuf = gz
	return gz, true
}

func (b *Buffer) invalidateGzip() {
	b.gzMu.Lock()
	gz := b.gzBuf
	b.gzBuf = nil
	b.gzDone = false
	b.gzReady.Store(false)
	b.gzMu.Unlock()
	if gz != nil {
		_ = gz.Close()
	}
}

// Close 释放内存，关闭并删除临时文件（幂等），同时释放懒加载的 Gzip 压缩缓冲。
func (b *Buffer) Close() error {
	if b == nil {
		return nil
	}
	b.invalidateGzip()
	b.mem = nil
	if b.file != nil {
		_ = b.file.Close()
		if b.filePath != "" {
			_ = os.Remove(b.filePath)
		}
		b.file = nil
		b.filePath = ""
		b.spilled = false
	}
	b.totalWritten = 0
	return nil
}

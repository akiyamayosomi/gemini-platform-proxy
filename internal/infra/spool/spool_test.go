package spool

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"io"
	"os"
	"sync"
	"testing"
)

// TestBufferMemOnly 验证内存缓冲：写入、读回完整、Len 正确、不落盘。
func TestBufferMemOnly(t *testing.T) {
	if SpilledBytes() != 0 {
		t.Fatal("SpilledBytes 应为 0")
	}
	SetMaxSpillBytes(123) // 不溢出磁盘，调用不应改变行为

	b := New()
	if _, err := b.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	if b.Len() != 15 {
		t.Fatalf("Len 应为 15，got %d", b.Len())
	}
	r, err := b.Reader()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	if string(got) != "hello0123456789" {
		t.Fatalf("读回内容错: %q", got)
	}
	if SpilledBytes() != 0 {
		t.Fatal("写入后 SpilledBytes 仍应为 0（不落盘）")
	}
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// TestWrite_SpillToDisk 验证小阈值下写入超限数据会落盘、读回一致、Close 清理临时文件。
func TestWrite_SpillToDisk(t *testing.T) {
	prev := maxMemSize.Load()
	t.Cleanup(func() { SetMaxSpillBytes(prev) })
	SetMaxSpillBytes(1024)

	b := New()
	payload := bytes.Repeat([]byte("0123456789"), 1024) // 10KB
	if _, err := b.Write(payload); err != nil {
		t.Fatal(err)
	}
	if b.Len() != int64(len(payload)) {
		t.Fatalf("Len 应为 %d，got %d", len(payload), b.Len())
	}
	r, err := b.Reader()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	if !bytes.Equal(got, payload) {
		t.Fatal("落盘后读回内容不一致")
	}
	if SpilledBytes() == 0 {
		t.Fatal("SpilledBytes 应 > 0（已落盘）")
	}
	filePath := b.filePath
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Fatalf("临时文件 %q 应已被删除", filePath)
	}
}

// TestSpillConcurrent 并发溢出验证：多个 Buffer 并行写入超限数据，SpilledBytes
// 基于前后增量断言（不假设全局计数从零开始）；配合 -race 验证无数据竞争。
func TestSpillConcurrent(t *testing.T) {
	prev := maxMemSize.Load()
	t.Cleanup(func() { SetMaxSpillBytes(prev) })
	SetMaxSpillBytes(512)

	before := SpilledBytes()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := New()
			payload := bytes.Repeat([]byte("x"), 4096)
			if _, err := b.Write(payload); err != nil {
				t.Errorf("Write: %v", err)
			}
			_ = b.Close()
		}()
	}
	wg.Wait()
	if delta := SpilledBytes() - before; delta <= 0 {
		t.Fatalf("并发写后 SpilledBytes 增量应为正，got %d", delta)
	}
}

// TestWrite_SpillFollowupWritesCounted 验证溢出后继续写入也会计入 SpilledBytes。
func TestWrite_SpillFollowupWritesCounted(t *testing.T) {
	prev := maxMemSize.Load()
	t.Cleanup(func() { SetMaxSpillBytes(prev) })
	SetMaxSpillBytes(64)

	before := SpilledBytes()
	b := New()
	defer b.Close()
	if _, err := b.Write(bytes.Repeat([]byte("a"), 100)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write(bytes.Repeat([]byte("b"), 50)); err != nil {
		t.Fatal(err)
	}
	if got := SpilledBytes() - before; got != 150 {
		t.Fatalf("SpilledBytes 增量 = %d, want 150", got)
	}
}

func TestBufferGzipThresholdLazyOnceAndConcurrentReplay(t *testing.T) {
	// < 2048 字节不压缩，且不触发构建计数。
	small := New()
	defer small.Close()
	if _, err := small.Write(bytes.Repeat([]byte("a"), 2047)); err != nil {
		t.Fatal(err)
	}
	if gz, ok := small.Gzip(2048); ok || gz != nil {
		t.Fatalf("2047 bytes should not be gzipped, got ok=%v gz=%v", ok, gz)
	}
	if small.gzCount != 0 {
		t.Fatalf("small buffer gzCount = %d, want 0", small.gzCount)
	}

	// >= 2048 字节高可压缩 JSON：多协程并发读取仅压缩 1 次并复用同一缓冲，且原缓冲仍为明文。
	raw := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + string(bytes.Repeat([]byte("hello-gemini-"), 300)) + `"}]}]}`)
	b := New()
	defer b.Close()
	if _, err := b.Write(raw); err != nil {
		t.Fatal(err)
	}

	const workers = 16
	results := make([]*Buffer, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			gz, ok := b.Gzip(2048)
			if !ok || gz == nil {
				t.Errorf("worker %d: expected gzipped buffer", idx)
				return
			}
			if gz.Len() >= b.Len() {
				t.Errorf("worker %d: gzip len %d >= raw len %d", idx, gz.Len(), b.Len())
			}
			zr, err := gzip.NewReader(gz.Section(0, gz.Len()))
			if err != nil {
				t.Errorf("worker %d: gzip.NewReader: %v", idx, err)
				return
			}
			decoded, err := io.ReadAll(zr)
			_ = zr.Close()
			if err != nil || !bytes.Equal(decoded, raw) {
				t.Errorf("worker %d: decoded mismatch err=%v", idx, err)
			}
			results[idx] = gz
		}(i)
	}
	wg.Wait()

	if b.gzCount != 1 {
		t.Fatalf("gzCount = %d, want 1", b.gzCount)
	}
	for i := 1; i < workers; i++ {
		if results[i] != results[0] {
			t.Fatalf("worker %d received distinct gzip buffer instance", i)
		}
	}
	plain, err := io.ReadAll(b.Section(0, b.Len()))
	if err != nil || !bytes.Equal(plain, raw) {
		t.Fatalf("original buffer corrupted after Gzip: err=%v", err)
	}
}

func TestBufferGzipIncompressibleSkipsAndCachesNegativeResult(t *testing.T) {
	incompressible := make([]byte, 4096)
	if _, err := io.ReadFull(rand.Reader, incompressible); err != nil {
		t.Fatal(err)
	}
	b := New()
	defer b.Close()
	if _, err := b.Write(incompressible); err != nil {
		t.Fatal(err)
	}
	if gz, ok := b.Gzip(2048); ok || gz != nil {
		t.Fatalf("incompressible payload should not use gzip: ok=%v gzLen=%d rawLen=%d", ok, gz.Len(), b.Len())
	}
	if gz, ok := b.Gzip(2048); ok || gz != nil {
		t.Fatalf("second Gzip call should also skip: ok=%v", ok)
	}
	if b.gzCount != 1 {
		t.Fatalf("negative gzip result should be cached; gzCount = %d, want 1", b.gzCount)
	}
}

func TestBufferGzipSpillAndCloseCleanup(t *testing.T) {
	// 构造压缩后依然 > 512 字节但严格小于原体积的缓冲，验证 gz 缓冲也受 memoryLimit 保护并在 Close 时删除临时文件。
	var payload bytes.Buffer
	chunk := make([]byte, 1200)
	if _, err := io.ReadFull(rand.Reader, chunk); err != nil {
		t.Fatal(err)
	}
	payload.Write(chunk)
	payload.Write(bytes.Repeat([]byte("A"), 4096))

	b := NewLimited(512)
	if _, err := b.Write(payload.Bytes()); err != nil {
		t.Fatal(err)
	}
	if !b.spilled || b.filePath == "" {
		t.Fatal("expected original buffer to spill to temp file")
	}
	origPath := b.filePath

	gz, ok := b.Gzip(2048)
	if !ok || gz == nil {
		t.Fatal("expected gzip to succeed")
	}
	if !gz.spilled || gz.filePath == "" {
		t.Fatalf("expected gzip buffer (%d bytes) to spill under 512-byte limit", gz.Len())
	}
	gzPath := gz.filePath

	zr, err := gzip.NewReader(gz.Section(0, gz.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	_ = zr.Close()
	if err != nil || !bytes.Equal(got, payload.Bytes()) {
		t.Fatalf("spilled gzip content mismatch: err=%v", err)
	}

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(origPath); !os.IsNotExist(err) {
		t.Fatalf("original temp file %q not removed on Close", origPath)
	}
	if _, err := os.Stat(gzPath); !os.IsNotExist(err) {
		t.Fatalf("gzip temp file %q not removed on Close", gzPath)
	}
}

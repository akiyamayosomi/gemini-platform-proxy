package spool

import (
	"bytes"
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

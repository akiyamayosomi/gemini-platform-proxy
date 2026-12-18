package api

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

const nodeStatsTTL = 30 * time.Second

type nodeStatsKey struct {
	store           *db.UsageStore
	days, retention int64
	revision, scope uint64
	current         bool
}
type nodeStatsEntry struct {
	ready         chan struct{}
	data          []byte
	err           error
	expires, used time.Time
}
type nodeStatsCache struct {
	mu      sync.Mutex
	entries map[nodeStatsKey]*nodeStatsEntry
}

// get 合并相同查询键的并发刷新；失败结果不缓存，仅淘汰已完成的缓存项。
func (c *nodeStatsCache) get(ctx context.Context, key nodeStatsKey, load func(context.Context) ([]byte, error)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[nodeStatsKey]*nodeStatsEntry)
	}
	now := time.Now()
	if e := c.entries[key]; e != nil {
		if e.ready != nil {
			ready := e.ready
			c.mu.Unlock()
			waitCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			select {
			case <-waitCtx.Done():
				return nil, waitCtx.Err()
			case <-ready:
				return e.data, e.err
			}
		}
		if now.Before(e.expires) {
			e.used = now
			c.mu.Unlock()
			return e.data, nil
		}
		delete(c.entries, key)
	}
	for len(c.entries) >= 8 {
		if !c.evictLocked(nil) {
			c.mu.Unlock()
			return nil, errors.New("节点统计查询繁忙，请稍后重试")
		}
	}
	e := &nodeStatsEntry{ready: make(chan struct{}), used: now}
	c.entries[key] = e
	ready := e.ready
	c.mu.Unlock()
	// 单个查询在独立上下文中执行，等待方提前断开不会中断正在运行的数据库聚合。
	go func() {
		queryCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		data, err := load(queryCtx)
		cancel()
		c.mu.Lock()
		e.data, e.err = data, err
		e.expires = time.Now().Add(nodeStatsTTL)
		e.ready = nil
		if err != nil {
			delete(c.entries, key)
		}
		close(ready)
		for c.bytesLocked() > 16<<20 {
			if !c.evictLocked(e) {
				delete(c.entries, key)
				break
			}
		}
		c.mu.Unlock()
	}()
	waitCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	select {
	case <-waitCtx.Done():
		return nil, waitCtx.Err()
	case <-ready:
		return e.data, e.err
	}
}

func (c *nodeStatsCache) bytesLocked() int {
	n := 0
	for _, e := range c.entries {
		n += len(e.data)
	}
	return n
}
func (c *nodeStatsCache) evictLocked(keep *nodeStatsEntry) bool {
	var oldest *nodeStatsEntry
	var key nodeStatsKey
	for k, e := range c.entries {
		if e.ready == nil && e != keep && (oldest == nil || e.used.Before(oldest.used)) {
			oldest = e
			key = k
		}
	}
	if oldest == nil {
		return false
	}
	delete(c.entries, key)
	return true
}

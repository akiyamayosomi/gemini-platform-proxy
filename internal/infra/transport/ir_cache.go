package transport

import (
	"reflect"
	"runtime"
	"sync"
)

// IRCache 缓存代理节点的 ParsedNode 解析结果与连接身份指纹，须通过 NewIRCache 创建。
type IRCache struct {
	mu         sync.RWMutex
	m          map[string]*ParsedNode
	generation uint64
	identities map[string]cachedConnectionIdentity
}

type cachedConnectionIdentity struct {
	node *ParsedNode
	key  string
}

// NewIRCache 创建空缓存实例。
func NewIRCache() *IRCache {
	return &IRCache{m: make(map[string]*ParsedNode)}
}

// Warm 导入时预热单条；n 为 nil 时不缓存。
func (c *IRCache) Warm(n *ParsedNode) {
	if n == nil {
		return
	}
	c.mu.Lock()
	if previous := c.m[n.RawURI]; previous != nil {
		if reflect.DeepEqual(previous, n) {
			c.mu.Unlock()
			return
		}
		c.generation++
	}
	delete(c.identities, n.RawURI)
	c.m[n.RawURI] = n
	c.mu.Unlock()
}

// Clear 全量清空解析缓存（幂等），供全量重置/测试隔离使用。
func (c *IRCache) Clear() {
	c.mu.Lock()
	c.m = make(map[string]*ParsedNode)
	c.identities = nil
	c.generation++
	c.mu.Unlock()
}

// InvalidateOne 节点删除时清理单条缓存。
func (c *IRCache) InvalidateOne(uri string) {
	c.mu.Lock()
	delete(c.m, uri)
	delete(c.identities, uri)
	c.generation++
	c.mu.Unlock()
}

// InvalidateBatch 批量失效解析缓存（单次写锁内完成全部删除）。
func (c *IRCache) InvalidateBatch(uris []string) {
	if len(uris) == 0 {
		return
	}
	c.mu.Lock()
	for _, u := range uris {
		delete(c.m, u)
		delete(c.identities, u)
	}
	c.generation++
	c.mu.Unlock()
}

// Generation 返回缓存代数，供出站连接缓存感知节点删除或变更。
func (c *IRCache) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generation
}

// Prewarm 并发预热解析缓存：两阶段查漏（单次读锁）→ Worker Pool 无锁并发
// ParseURI → 单次写锁批量提交，避免持有锁时执行 CPU 密集解析。
func (c *IRCache) Prewarm(uris []string) {
	if len(uris) == 0 {
		return
	}
	c.mu.RLock()
	missing := make([]string, 0, len(uris))
	for _, u := range uris {
		if c.m[u] == nil {
			missing = append(missing, u)
		}
	}
	c.mu.RUnlock()
	if len(missing) == 0 {
		return
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > len(missing) {
		workers = len(missing)
	}
	results := make(chan *ParsedNode)
	var collected []*ParsedNode
	collectDone := make(chan struct{})
	go func() {
		for n := range results {
			collected = append(collected, n)
		}
		close(collectDone)
	}()

	var wg sync.WaitGroup
	jobs := make(chan string)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for u := range jobs {
				parsed, err := ParseURI(u)
				if err == nil && parsed != nil {
					results <- parsed
				}
			}
		}()
	}
	for _, u := range missing {
		jobs <- u
	}
	close(jobs)
	wg.Wait()
	close(results)
	<-collectDone

	// 仅补齐缺失项，不覆盖并发写入的节点定义。
	c.mu.Lock()
	for _, n := range collected {
		if c.m[n.RawURI] == nil {
			c.m[n.RawURI] = n
		}
	}
	c.mu.Unlock()
}

// CheckSupportedBatch 批量查询节点 URI 是否受支持，未命中缓存的条目自动解析并写入缓存。
func (c *IRCache) CheckSupportedBatch(uris []string) map[string]bool {
	out := make(map[string]bool, len(uris))
	if len(uris) == 0 {
		return out
	}
	c.mu.RLock()
	var missing []string
	for _, u := range uris {
		if n := c.m[u]; n != nil {
			out[u] = n.Supported
		} else {
			missing = append(missing, u)
		}
	}
	c.mu.RUnlock()
	for _, u := range missing {
		n, err := c.GetOrParse(u)
		out[u] = err == nil && n != nil && n.Supported
	}
	return out
}

// GetOrParse 优先读缓存，未命中则解析并缓存。只缓存成功结果，失败每次重试。
func (c *IRCache) GetOrParse(uri string) (*ParsedNode, error) {
	c.mu.RLock()
	n := c.m[uri]
	c.mu.RUnlock()
	if n != nil {
		return n, nil
	}
	parsed, err := ParseURI(uri)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if existing := c.m[uri]; existing != nil {
		parsed = existing
	} else {
		c.m[uri] = parsed
	}
	c.mu.Unlock()
	return parsed, nil
}

// peek 测试辅助：同包读取缓存（不导出）。
func (c *IRCache) peek(uri string) *ParsedNode {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.m[uri]
}

// irIdentityResolver 基于 IRCache 的节点身份解析器，
// 满足 node 域（nodes/entrynodes）的 IdentityResolver 消费方接口。
type irIdentityResolver struct {
	cache *IRCache
}

// NewIdentityResolver 构造基于给定缓存的节点身份解析器。
func NewIdentityResolver(cache *IRCache) *irIdentityResolver {
	return &irIdentityResolver{cache: cache}
}

// Identity 计算受支持节点的连接配置身份摘要；不支持或无效节点返回原始 URI 与 false。
func (r *irIdentityResolver) Identity(rawURI string) (string, bool) {
	r.cache.mu.RLock()
	cached, hit := r.cache.identities[rawURI]
	current := r.cache.m[rawURI]
	r.cache.mu.RUnlock()
	if hit && cached.node == current {
		return cached.key, true
	}

	n, err := r.cache.GetOrParse(rawURI)
	if err != nil || n == nil || !n.Supported || n.Server == "" || n.Port < 1 || n.Port > 65535 {
		return rawURI, false
	}
	key, err := connectionIdentity(n)
	if err != nil {
		return rawURI, false
	}
	r.cache.mu.Lock()
	if r.cache.m[rawURI] == n {
		if r.cache.identities == nil {
			r.cache.identities = map[string]cachedConnectionIdentity{}
		}
		r.cache.identities[rawURI] = cachedConnectionIdentity{n, key}
	}
	r.cache.mu.Unlock()
	return key, true
}

// Supported 查询 URI 的能力标注（解析失败视为不支持）。
func (r *irIdentityResolver) Supported(rawURI string) bool {
	n, err := r.cache.GetOrParse(rawURI)
	return err == nil && n != nil && n.Supported
}

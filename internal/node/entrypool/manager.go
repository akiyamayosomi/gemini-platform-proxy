// Package entrypool 管理前置代理节点池，持久化至独立的 entry_nodes 与 entry_node_health 表。
package entrypool

import (
	"database/sql"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

// Node 是前置代理节点的内存表示，字段与 entry_nodes 表一一对应。
type Node struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	RawURI   string `json:"raw_uri"`
	Disabled bool   `json:"disabled"`
	// Locked 为防删锁：置位后该节点不会被删除、去重移除或批量手动禁用。
	// 健康触发的自动禁用不受保护（节点实际连不通时仍会被摘出轮换，可手动启用恢复）。
	Locked bool `json:"locked"`
}

// NodeHealth 是前置代理节点的健康度快照，字段与 entry_node_health 表一一对应。
type NodeHealth struct { //nolint:govet
	NetworkFailureStreak int     `json:"network_failure_streak"`
	SuccessCount         int     `json:"success_count"`
	FailCount            int     `json:"fail_count"`
	ConsecutiveFailures  int     `json:"consecutive_failures"`
	LastTestMs           float64 `json:"last_test_ms"`
	LastTestError        string  `json:"last_test_error"`
	LastSuccessAt        int64   `json:"last_success_at"`
	LastFailAt           int64   `json:"last_fail_at"`
	CooldownUntil        int64   `json:"cooldown_until"`
	// DisabledByHealth 标记 Disabled 由健康判定触发（内存态，重启归零）：
	// RecordTest 成功路径据此自动解除禁用；人工禁用（BatchUpdateNodesDisabled 会清本标记）
	// 永远不会被自动放开。与出口池（exitpool）语义对齐。
	DisabledByHealth bool `json:"-"`
}

// IdentityResolver 提供节点连接身份摘要与协议支持判定。
type IdentityResolver interface {
	Identity(rawURI string) (key string, ok bool)
	Supported(rawURI string) bool
}

// EntryHooks 定义前置节点删除时的外部缓存失效回调。
type EntryHooks struct {
	InvalidateParsed func(uri string)
}

// EntryManager 封装前置节点池的全部内存状态与持久化编排。
type EntryManager struct {
	mu             sync.RWMutex
	entryList      []Node
	entryHealthMap map[string]*NodeHealth
	entryLoaded    bool

	// entryDirty / loadRetryAfter：加载失败时置位（内存态），语义与出口池
	// （exitpool.Manager.loadDirty）对齐：脏态期间拒绝全量覆盖保存，避免把库里的
	// 存量前置节点整表抹掉；loadRetryAfter 限制延迟重试节奏。
	entryDirty     bool
	loadRetryAfter time.Time

	database *sql.DB          // 进程级 SQLite 句柄（nil=无库内存模式）
	identity IdentityResolver
	hooks    EntryHooks

	// healthThreshold 返回连续网络类失败触发自动禁用的次数阈值；为 nil 时使用默认值。
	healthThreshold func() int
}

// NewEntryManager 构造前置节点池管理器；database 为 nil 时运行于纯内存模式。
func NewEntryManager(database *sql.DB, identity IdentityResolver, hooks EntryHooks, healthThreshold func() int) *EntryManager {
	return &EntryManager{
		entryHealthMap:  make(map[string]*NodeHealth),
		database:        database,
		identity:        identity,
		hooks:           hooks,
		healthThreshold: healthThreshold,
	}
}

// threshold 返回当前生效的健康禁用连败阈值。
func (m *EntryManager) threshold() int {
	if m.healthThreshold != nil {
		return m.healthThreshold()
	}
	return nodestore.DefaultHealthDisableThreshold
}

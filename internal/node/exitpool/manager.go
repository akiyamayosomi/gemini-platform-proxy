package exitpool

import (
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/nodestore"
)

// IdentityResolver 提供节点连接身份摘要与协议支持判定。
type IdentityResolver interface {
	Identity(rawURI string) (key string, ok bool)
	Supported(rawURI string) bool
}

// Hooks 定义出口节点删除时的外部缓存失效回调。
type Hooks struct {
	InvalidateParsed func(uris []string)
}

// Manager 封装出口节点池的全部内存状态、持久化编排与健康度调度。
type Manager struct {
	mu                     sync.RWMutex
	nodeList               []Node
	healthMap              map[string]*NodeHealth
	nodeNameMap            map[string]string
	nodePositions          map[string]int
	subscriptionIdentities map[string]bool
	loaded                 bool

	// loadDirty / loadRetryAfter：加载失败时置位（内存态）。加载失败意味着内存列表
	// 不可信（可能为空），此间拒绝全量覆盖保存（saveNodesUnsafe），避免把库里的存量
	// 节点整表抹掉；loadRetryAfter 限制 ensureLoaded 的延迟重试节奏，防止 DB 持续
	// 故障时逐请求重试风暴。
	loadDirty      bool
	loadRetryAfter time.Time

	database           *sql.DB          // 进程级 SQLite 句柄（nil=无库内存模式）
	identity           IdentityResolver
	googleBlocked      map[string]bool
	expressQuarantined map[string]int64
	expressTLSFailures map[string]int
	hooks              Hooks

	// healthThreshold 返回连续网络类失败触发自动禁用的次数阈值；为 nil 时使用默认值。
	healthThreshold func() int

	healthWake         chan struct{}
	healthDirty        map[string]healthEvent
	healthWriteBatches uint64

	// 健康写 worker 生命周期：StartHealthWorker 幂等启动；StopHealthWorker 触发
	// healthStop 并等待排空（须在 database.Close 之前调用，否则丢最后一批落库）。
	// 两个守卫必须独立：共用一个 Once 会让"先 Start 后 Stop"时 close 永不执行、
	// Wait 永久阻塞。
	healthStop     chan struct{}
	workerStarted  atomic.Bool
	workerStopOnce sync.Once
	healthWG       sync.WaitGroup

	progressMu  sync.RWMutex
	progress    TestProgress
	testControl *sync.Cond
}

// NewManager 构造出口节点池管理器；database 为 nil 时运行于纯内存模式。
func NewManager(database *sql.DB, identity IdentityResolver, hooks Hooks, healthThreshold func() int) *Manager {
	m := &Manager{
		healthMap:   make(map[string]*NodeHealth),
		nodeNameMap: make(map[string]string),
		database:    database,
		identity:    identity,
		hooks:       hooks,
		healthWake:  make(chan struct{}, 1),
		healthDirty: make(map[string]healthEvent),
		healthStop:  make(chan struct{}),
	}
	m.healthThreshold = healthThreshold
	m.testControl = sync.NewCond(&m.progressMu)
	return m
}

// threshold 返回当前生效的健康禁用连败阈值。
func (m *Manager) threshold() int {
	if m.healthThreshold != nil {
		return m.healthThreshold()
	}
	return nodestore.DefaultHealthDisableThreshold
}

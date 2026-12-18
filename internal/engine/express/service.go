// Package express 提供基于项目级粘性出口节点的 Vertex AI Express 请求转发服务。
package express

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

const Endpoint = "https://aiplatform.googleapis.com/v1/publishers/google/models/"

var ErrNoNodes = errors.New("express: no enabled proxy nodes; direct fallback is disabled")

type priorityHeadersKey struct{}

// WithPriorityHeaders 在上下文中设置出站请求是否携带 Vertex 共享优先路由头。
func WithPriorityHeaders(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, priorityHeadersKey{}, enabled)
}

// PriorityHeadersEnabled 返回出站请求是否携带共享优先路由头（未显式设置时默认为 true）。
func PriorityHeadersEnabled(ctx context.Context) bool {
	if ctx == nil {
		return true
	}
	if enabled, ok := ctx.Value(priorityHeadersKey{}).(bool); ok {
		return enabled
	}
	return true
}

type Node struct{ URI, Name string }
type Body interface {
	Len() int64
	Section(int64, int64) io.Reader
}
type Request struct {
	SingleAttempt       bool     // Internal channel owns the retry loop.
	ResumeOn            Node     // Internal continuation of an open generation; prefers its original exit when still available.
	ContinuationSegment int      // 0 for initial segment, >=1 for continuation segments.
	RedactSecrets       []string `json:"-"` // Opaque secrets (e.g. continuationToken) scrubbed from logs and upstream errors.
	RequestID, Path     string
	ProgressRequestID   string        // Parent request for the internal /race channel; not sent upstream.
	UpstreamAPIKey      string        `json:"-"` // Internal credential snapshot; never accepted from public JSON.
	UpstreamLocation    string        `json:"-"` // Region selected for this attempt, also frozen across continuation segments.
	AttemptWaitTimeout  time.Duration // Optional override for the upstream transport.
	SkipAttemptWait     bool          // The downstream client requested a non-streaming response.
	Model, Action       string
	Query               url.Values
	Headers             http.Header
	ClientHeaders       http.Header
	Body                Body
	OnAttempt           func(Node, int, int)
	OnStart             func(Node)
	OnSend              func(time.Time) // Actual transport start, after selecting and acquiring the exit.
	OnHTTPStatus        func(int)       // Called as soon as response headers arrive, before error-body reads.
	OnFirstByte         func(time.Time) // First successful response-body byte, before buffering/parsing.
}
type Options struct {
	ExitAllowed        func(string) bool
	BlockExit          func(string)
	DisableExit        func(string)
	RecordTLSHandshake func(string, bool)
	Endpoint           string // Assembly/test injection only; never taken from an incoming request.
	Direct             bool   // Dedicated direct service; bypass system and configured proxies.
	DefaultAPIKey      string // Test-only fallback credential when Request.UpstreamAPIKey is omitted.
	InsecureSkipVerify bool   // Loopback fingerprint verification only; never enabled in production services.
	Settings           func() config.ExpressSettings
	Nodes              func() []Node
	Dialer             transport.ProxyDialer
	Coordinator        ExitCoordinator
	CoordinatorOwner   string
}
type ProjectState struct {
	ProjectID      string `json:"project_id"`
	NodeName       string `json:"node_name"`
	Consecutive429 int    `json:"consecutive_429"`
	LastActive     int64  `json:"last_active"`
	LastStatus     int    `json:"last_status"`
	LastError      string `json:"last_error"`
	UpstreamPath   string `json:"upstream_path"`
	Attempts       uint64 `json:"attempts"`
	Switches       uint64 `json:"switches"`
}
type projectRoute struct {
	state                ProjectState
	node                 Node
	generation, activity uint64
}
type Service struct {
	mu             sync.Mutex
	opts           Options
	projects       map[string]*projectRoute
	pool           *routePool
	ownsPool       bool
	aliases        map[string]string
	activity       uint64
	nextNode       int
	closed         bool
	endpointOrigin string
	endpointErr    error
	wait           func(context.Context, time.Duration) error
	// Tests can use short durations without changing production configuration.
	timeoutDurations func(config.ExpressSettings) (time.Duration, time.Duration, time.Duration)
}

func New(opts Options) *Service {
	return newServiceWithPool(opts, newRoutePool(defaultMaxRoutePoolSize), true)
}

func newServiceWithPool(opts Options, pool *routePool, ownsPool bool) *Service {
	endpoint := opts.Endpoint
	if endpoint == "" {
		endpoint = Endpoint
	}
	if pool == nil {
		pool = newRoutePool(defaultMaxRoutePoolSize)
		ownsPool = true
	}
	var origin string
	parsed, err := url.Parse(endpoint)
	if err == nil {
		origin = parsed.Scheme + "://" + parsed.Host
	}
	return &Service{
		opts:           opts,
		projects:       make(map[string]*projectRoute),
		pool:           pool,
		ownsPool:       ownsPool,
		aliases:        make(map[string]string),
		endpointOrigin: origin,
		endpointErr:    err,
		wait:           waitContext,
		timeoutDurations: func(c config.ExpressSettings) (time.Duration, time.Duration, time.Duration) {
			return config.Duration(c.AttemptWaitTimeoutSeconds, time.Second), config.Duration(c.StreamIdleTimeoutSeconds, time.Second), config.Duration(c.ResponseIdleTimeoutSeconds, time.Second)
		},
	}
}

func (s *Service) nodes() []Node {
	if s.opts.Direct {
		return []Node{{URI: directNodeURI, Name: "直连"}}
	}
	if s.opts.Nodes == nil {
		return nil
	}
	return s.opts.Nodes()
}

func waitContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func closePooledRoute(r *pooledRoute) {
	if r == nil {
		return
	}
	if r.idleCloser != nil {
		r.idleCloser.CloseIdleConnections()
	}
	if r.cleanup != nil {
		r.cleanup()
	}
}

func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	ownsPool := s.ownsPool
	pool := s.pool
	s.mu.Unlock()
	if ownsPool && pool != nil {
		pool.close()
	}
}

func (s *Service) evictRoute(uri string) {
	if !s.opts.Direct && uri != "" && s.pool != nil {
		s.pool.evict(uri)
	}
}

type leasedBody struct {
	io.ReadCloser
	once    sync.Once
	cleanup func()
}

func (b *leasedBody) Close() error { err := b.ReadCloser.Close(); b.once.Do(b.cleanup); return err }

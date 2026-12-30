package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

const (
	gatewayBlockQueueCap       = 1024
	gatewayBlockFoldWindowSec  = 60
	gatewayBlockMaxPathRunes   = 180
	gatewayBlockMaxSummaryRune = 240
)

// gatewayBlockRecorder 使用内存有界异步队列与按需单协程写库，
// 在绝不阻塞请求热路径的前提下记录并按 60 秒窗口折叠门外未鉴权拦截事件。
type gatewayBlockRecorder struct {
	store     *db.UsageStore
	nowFn     func() time.Time
	foldSec   int64
	queueCap  int
	dropped   atomic.Int64

	mu           sync.Mutex
	queue        []db.GatewayBlockEvent
	running      bool
	flushWaiters []chan struct{}
}

func newGatewayBlockRecorder(store *db.UsageStore) *gatewayBlockRecorder {
	return &gatewayBlockRecorder{
		store:    store,
		nowFn:    time.Now,
		foldSec:  gatewayBlockFoldWindowSec,
		queueCap: gatewayBlockQueueCap,
	}
}

func (r *gatewayBlockRecorder) nowUnix() int64 {
	if r != nil && r.nowFn != nil {
		return r.nowFn().Unix()
	}
	return time.Now().Unix()
}

func (r *gatewayBlockRecorder) foldWindowSec() int64 {
	if r != nil && r.foldSec > 0 {
		return r.foldSec
	}
	return gatewayBlockFoldWindowSec
}

func (r *gatewayBlockRecorder) maxQueue() int {
	if r != nil && r.queueCap > 0 {
		return r.queueCap
	}
	return gatewayBlockQueueCap
}

// Record 非阻塞写入一条门外未鉴权拦截事件；队列满时静默丢弃并计数，绝不阻塞热路径。
func (r *gatewayBlockRecorder) Record(req *http.Request, category, errorCode string, statusCode int, summary string) {
	if r == nil || r.store == nil || !isValidGatewayBlockCategory(category) {
		return
	}
	var method, rawPath, clientIP string
	if req != nil {
		method = strings.ToUpper(strings.TrimSpace(req.Method))
		if len(method) > 16 {
			method = method[:16]
		}
		if req.URL != nil {
			rawPath = req.URL.Path
		}
		clientIP = clientIPFromContext(req.Context())
		if clientIP == "" {
			clientIP = requestClientIP(req)
		}
	}
	now := r.nowUnix()
	ev := db.GatewayBlockEvent{
		TS:         now,
		LastTS:     now,
		Category:   category,
		ErrorCode:  sanitizeGatewayBlockCode(errorCode),
		StatusCode: statusCode,
		Method:     method,
		Path:       sanitizeGatewayBlockPath(rawPath),
		ClientIP:   strings.TrimSpace(clientIP),
		Summary:    sanitizeGatewayBlockSummary(summary),
		HitCount:   1,
	}

	r.mu.Lock()
	if len(r.queue) >= r.maxQueue() {
		r.mu.Unlock()
		r.dropped.Add(1)
		return
	}
	r.queue = append(r.queue, ev)
	if !r.running {
		r.running = true
		go r.drainLoop()
	}
	r.mu.Unlock()
}

func (r *gatewayBlockRecorder) drainLoop() {
	for {
		r.mu.Lock()
		if len(r.queue) == 0 {
			r.running = false
			waiters := r.flushWaiters
			r.flushWaiters = nil
			r.mu.Unlock()
			for _, ch := range waiters {
				close(ch)
			}
			return
		}
		batch := r.queue
		r.queue = nil
		r.mu.Unlock()

		foldSec := r.foldWindowSec()
		for _, ev := range batch {
			writeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = r.store.UpsertGatewayBlockEvent(writeCtx, ev, foldSec)
			cancel()
		}
	}
}

// Flush 等待当前已入队的全部拦截事件完成写库，供管理接口实时查询与单元测试使用。
func (r *gatewayBlockRecorder) Flush(ctx context.Context) error {
	if r == nil || r.store == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.Lock()
	if !r.running && len(r.queue) == 0 {
		r.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	r.flushWaiters = append(r.flushWaiters, done)
	if !r.running && len(r.queue) > 0 {
		r.running = true
		go r.drainLoop()
	}
	r.mu.Unlock()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isValidGatewayBlockCategory(cat string) bool {
	switch cat {
	case db.GatewayBlockCatAuth,
		db.GatewayBlockCatDiscord,
		db.GatewayBlockCatIPBlacklist,
		db.GatewayBlockCatProbe,
		db.GatewayBlockCatRateLimit,
		db.GatewayBlockCatNoise:
		return true
	default:
		return false
	}
}

func sanitizeGatewayBlockCode(code string) string {
	s := strings.TrimSpace(code)
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, s)
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func sanitizeGatewayBlockPath(rawPath string) string {
	if idx := strings.IndexAny(rawPath, "?#"); idx >= 0 {
		rawPath = rawPath[:idx]
	}
	cleaned := sanitizeOutboundErrorText(rawPath, true)
	cleaned = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '_'
		}
		return r
	}, cleaned)
	return truncateRunes(cleaned, gatewayBlockMaxPathRunes)
}

func sanitizeGatewayBlockSummary(raw string) string {
	cleaned := sanitizeOutboundErrorText(raw, true)
	cleaned = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, cleaned)
	cleaned = collapseSpaces(cleaned)
	return truncateRunes(cleaned, gatewayBlockMaxSummaryRune)
}

var (
	publicIPv4Pattern = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`)
	publicIPv6Pattern = regexp.MustCompile(`(?i)(?:\[[0-9a-f:]{2,}\](?::\d+)?|\b(?:[0-9a-f]{1,4}:){2,7}[0-9a-f]{0,4}\b)`)
	publicJSONBlobPat = regexp.MustCompile(`\{[^{}]{40,}\}|\[[^\[\]]{40,}\]`)
)

// sanitizePublicLocalInterceptReason 清洗公开明细中的「请求非法」原因摘要：
// 绝不泄露请求体原文、客户端/公网 IP、密钥或内部实现信息，且统一杜绝「本地拦截」字样。
func sanitizePublicLocalInterceptReason(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = sanitizeOutboundErrorText(s, true)
	s = publicJSONBlobPat.ReplaceAllString(s, "[已省略请求体片段]")
	s = publicIPv4Pattern.ReplaceAllString(s, "[REDACTED_IP]")
	s = publicIPv6Pattern.ReplaceAllString(s, "[REDACTED_IP]")
	s = strings.ReplaceAll(s, "本地拦截", "请求非法")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = collapseSpaces(s)
	return truncateRunes(s, 160)
}

// recordGatewayBlock 安全记录门外未鉴权拦截事件（自动跳过管理后台与内部对等路径）。
func (s *Server) recordGatewayBlock(r *http.Request, category, errorCode string, statusCode int, summary string) {
	if s == nil || s.gatewayBlocks == nil {
		return
	}
	if r != nil && r.URL != nil {
		p := r.URL.Path
		if isInternalPeerRoute(p) || (s.mw != nil && s.mw.isManagementPath(p)) {
			return
		}
	}
	s.gatewayBlocks.Record(r, category, errorCode, statusCode, summary)
}

// recordGatewayBlockNoise 记录普通 404/405 噪音事件。
func (s *Server) recordGatewayBlockNoise(r *http.Request, errorCode string, statusCode int, summary string) {
	s.recordGatewayBlock(r, db.GatewayBlockCatNoise, errorCode, statusCode, summary)
}

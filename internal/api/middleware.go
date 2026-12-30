package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

type middleware struct {
	adminBase     string
	cfg           config.ConfigProvider
	keys          *APIKeyManager
	gatewayBlocks *gatewayBlockRecorder

	// sem 是全局最大并发信号量；cfg.MaxConcurrent()<=0 时保持 nil（不限制）。
	// 懒初始化并在配置热重载时重建（仅当并发上限变化）。
	mu      sync.Mutex
	sem     chan struct{}
	semSize int
}

// withConcurrencyLimit 限制入站并发请求数：超过 max_concurrent 的请求
// 等待 2s 后仍无空位则返回 429 与 Retry-After。
// 获取到的信号量引用随 defer 持有，配置热重载重建 sem 时旧持有者仍从旧通道释放。
func (m *middleware) withConcurrencyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || m.isManagementPath(r.URL.Path) || isCredentialPage(r.URL.Path) || isPublicStatusPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		limit := m.cfg.MaxConcurrent()
		if limit <= 0 {
			next.ServeHTTP(w, r)
			return
		}
		m.mu.Lock()
		if m.sem == nil || m.semSize != limit {
			m.sem = make(chan struct{}, limit)
			m.semSize = limit
		}
		sem := m.sem
		m.mu.Unlock()

		acquired := false
		t := time.NewTimer(2 * time.Second)
		select {
		case sem <- struct{}{}:
			acquired = true
		case <-r.Context().Done():
		case <-t.C:
		}
		t.Stop()
		if !acquired {
			if m.gatewayBlocks != nil && r.Context().Err() == nil {
				m.gatewayBlocks.Record(
					r,
					db.GatewayBlockCatRateLimit,
					"concurrency_limit_exceeded",
					http.StatusTooManyRequests,
					fmt.Sprintf("全局并发超限（上限 %d）", limit),
				)
			}
			rc := inferErrorRenderContext(r, m.cfg)
			errCtx := withErrorRenderContext(r.Context(), rc)
			writeStructuredLocalError(
				w,
				r.WithContext(errCtx),
				rc.Proto,
				http.StatusTooManyRequests,
				"concurrency_limit_exceeded",
				"",
				"当前服务并发请求过多，暂时无法接入新请求",
				"请按 Retry-After 提示稍作等待后重试，或适当降低并发请求数",
				1,
				false,
			)
			return
		}
		defer func() { <-sem }()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status        int
	logicalStatus int
	wroteHeader   bool
}

func (w *statusWriter) effectiveStatus() int {
	if w.logicalStatus >= 400 {
		return w.logicalStatus
	}
	return w.status
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	_ = w.FlushError()
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *statusWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

type recoverTrackingWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *recoverTrackingWriter) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *recoverTrackingWriter) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *recoverTrackingWriter) Flush() {
	_ = w.FlushError()
}

func (w *recoverTrackingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *recoverTrackingWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (m *middleware) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &recoverTrackingWriter{ResponseWriter: w}
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[Server] panic recovered: %v\n%s", rec, debug.Stack())
				if m.isManagementPath(r.URL.Path) {
					if !rw.wroteHeader {
						_ = writeJSON(rw, http.StatusInternalServerError, adminErr("服务内部错误，请稍后重试"))
					}
					return
				}
				rc := inferErrorRenderContext(r, m.cfg)
				spec := proxyError{
					HTTPStatus:   http.StatusInternalServerError,
					ErrorCode:    "internal_error",
					OpenAIType:   transform.OpenAIErrTypeServer,
					GeminiStatus: vertex.StatusInternal,
					Translation:  "服务端处理请求时发生内部异常",
					Suggestion:   "请稍后重试；如问题持续出现，请联系站点管理员并提供请求 ID",
				}
				if !rw.wroteHeader {
					errCtx := withErrorRenderContext(r.Context(), rc)
					writeProxyError(rw, errCtx, r.WithContext(errCtx), rc.Proto, spec)
					return
				}
				if strings.Contains(strings.ToLower(rw.Header().Get("Content-Type")), "text/event-stream") {
					writeSSEErrorFrame(rw, rc.Proto, spec)
				}
			}
		}()
		next.ServeHTTP(rw, r)
	})
}

func (m *middleware) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.isManagementPath(r.URL.Path) {
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		if r.Method == http.MethodOptions {
			if isOpenAIPath(r.URL.Path) || strings.HasSuffix(r.URL.Path, "/v1/models") {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, X-Goog-Api-Key, Content-Type, Accept, X-Vertex-Continuation")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *middleware) withBodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := config.BytesMB(m.cfg.MaxRequestMB())
		if strings.HasSuffix(r.URL.Path, "/api/upload-bg") || strings.HasSuffix(r.URL.Path, "/api/admin/upload-bg") {
			if limit > 0 && limit < maxBackgroundMultipartBytes {
				limit = maxBackgroundMultipartBytes
			}
		}
		if limit > 0 && r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func (m *middleware) withMetrics(next http.Handler) http.Handler {
	skip := map[string]bool{"/": true, "/healthz": true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skip[r.URL.Path] || m.isManagementPath(r.URL.Path) || isPublicStatusPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		reqID := reqID24()
		w.Header().Set("X-Request-Id", reqID)
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		rawKey := extractAPIKey(r)
		ctx := context.WithValue(r.Context(), vertex.RequestIDKey{}, reqID)
		ctx = context.WithValue(ctx, reqStartKey{}, time.Now())
		ctx = context.WithValue(ctx, reqKeyNameKey{}, m.keyNameFor(rawKey))
		ctx = context.WithValue(ctx, reqHeaderIDKey{}, strings.TrimSpace(r.Header.Get("X-User-Id")))
		if clientIPFromContext(ctx) == "" {
			if clientIP := requestClientIP(r); clientIP != "" {
				ctx = withRequestClientIP(ctx, clientIP)
			}
		}
		start := time.Now()
		next.ServeHTTP(sw, r.WithContext(ctx))
		elapsed := time.Since(start)
		log.Printf("[Server] %s %s - %d (%.3fs) 请求ID=%s", r.Method, r.URL.Path, sw.status, elapsed.Seconds(), reqID)
	})
}

// keyNameFor 根据已提取的 API key 返回其名称（未知/缺省返回空串）。
func (m *middleware) keyNameFor(key string) string {
	if key == "" || m.keys == nil || hasPublicCredentialArtifactPrefix(key) {
		return ""
	}
	if name, ok := m.keys.Authenticate(key); ok {
		return name
	}
	return ""
}

// writeAuthError 按请求路径所属协议（OpenAI 或 Gemini）与生效错误模式返回统一 401 响应。
func writeAuthError(w http.ResponseWriter, r *http.Request, msg string) {
	writeAuthErrorWithOptions(w, r, "invalid_api_key", msg, "请检查请求头中的 API 密钥或代理密码是否正确并重新提交", false)
}

func writeAuthErrorWithOptions(w http.ResponseWriter, r *http.Request, errCode, translation, suggestion string, authGuide bool) {
	proto := errorProtoGemini
	if r != nil && r.URL != nil {
		proto = errorProtocolForPath(normalizePublicAPIPath(r.URL.Path))
	}
	writeStructuredLocalError(w, r, proto, http.StatusUnauthorized, errCode, "", translation, suggestion, 0, authGuide)
}

// isOpenAIPath 判断路径是否为 OpenAI Chat Completions 端点。
// /v1/models 同时服务 Gemini 与 OpenAI 客户端，鉴权错误保持数字状态码格式。
func isOpenAIPath(path string) bool {
	return strings.HasSuffix(path, "/v1/chat/completions")
}

func isAdminPath(path string) bool {
	return path == "/admin" || strings.HasPrefix(path, "/admin/") || strings.HasPrefix(path, "/api/admin/") || strings.HasPrefix(path, "/assets/")
}

func (m *middleware) currentAdminBase() string {
	if m != nil && m.cfg != nil {
		if name := config.AdminPath(m.cfg); config.ValidAdminPath(name) {
			return "/" + name
		}
	}
	if m == nil {
		return ""
	}
	return m.adminBase
}

func (m *middleware) isManagementPath(value string) bool {
	base := m.currentAdminBase()
	if base == "" {
		return isAdminPath(value)
	}
	return value == base || strings.HasPrefix(value, base+"/")
}

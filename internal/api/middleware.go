package api

import (
	"context"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

type middleware struct {
	adminBase string
	cfg       config.ConfigProvider
	keys      *APIKeyManager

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
			w.Header().Set("Retry-After", "1")
			// 按请求路径返回对应协议格式的 429 响应。
			if isOpenAIPath(r.URL.Path) {
				writeJSON(w, http.StatusTooManyRequests, transform.OpenAIErrorResponse{
					Error: transform.OpenAIErrorDetail{
						Message: "并发请求过多，请稍后重试",
						Type:    transform.OpenAIErrTypeRateLimit,
						Code:    "rate_limit_exceeded",
					},
				})
				return
			}
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": map[string]any{
				"code": 429, "message": "并发请求过多，请稍后重试",
				"status": "RESOURCE_EXHAUSTED",
			}})
			return
		}
		defer func() { <-sem }()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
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

func (m *middleware) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[Server] panic recovered: %v\n%s", rec, debug.Stack())
				writeGeminiError(w, r.Context(), vertex.NewInternalError("服务内部错误，请稍后重试", nil))
			}
		}()
		next.ServeHTTP(w, r)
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

// writeAuthError 按请求路径所属协议（OpenAI 或 Gemini）返回对应格式的 401 响应。
func writeAuthError(w http.ResponseWriter, r *http.Request, msg string) {
	if isOpenAIPath(r.URL.Path) {
		writeJSON(w, http.StatusUnauthorized, transform.OpenAIErrorResponse{
			Error: transform.OpenAIErrorDetail{
				Message: msg,
				Type:    transform.OpenAIErrTypeInvalidRequest,
				Code:    "invalid_api_key",
			},
		})
		return
	}
	writeJSON(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{
		"code": 401, "message": msg, "status": "UNAUTHENTICATED",
	}})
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

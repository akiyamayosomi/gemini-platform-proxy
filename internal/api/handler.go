package api

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/entrypool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

// ImportParser 解析多格式节点文本并返回出口节点列表。
type ImportParser interface {
	Parse(text string) []exitpool.Node
}

// LogClearer 加锁清空当前运行日志文件。
type LogClearer interface {
	Clear() error
}

// ServerDeps 汇总 Server 所需的运行依赖。
type ServerDeps struct {
	Public            *express.PublicPool
	PublicDirect      *express.PublicPool
	VC                *vertex.VertexAIClient  // Gemini 三管道上游客户端
	Keys              *APIKeyManager          // API Key 管理
	Cfg               config.ConfigProvider   // 配置消费口
	Exit              *exitpool.Manager       // 出口节点池（admin CRUD/测速/去重）
	Entry             *entrypool.EntryManager // 前置代理节点池（admin 管理）
	Dialer            transport.ProxyDialer   // admin 前置连通性测试用拨号器
	Imports           ImportParser            // 多格式节点导入引擎
	ConnectivityProbe func(context.Context, *transport.Session) error // 节点连通性探针（测试注入；nil 时默认探测 Google generate_204）
	NodeDownload      func(context.Context, *transport.Session, int64) (float64, error)
	IR                *transport.IRCache // IR 解析缓存（admin 能力标注与导入预热）
	Stats             *db.UsageStore     // 请求统计仓储（admin 统计查询/重置）
	HTTPLog           *db.HTTPLogStore   // HTTP 请求级日志仓储（admin http-log 查询）
	Log               LogClearer         // 运行日志清空（admin 日志页）
}

type handler struct {
	vc   *vertex.VertexAIClient
	keys *APIKeyManager
	cfg  config.ConfigProvider
	deps ServerDeps
}

func (h *handler) dialer() transport.ProxyDialer {
	return h.deps.Dialer
}

// effectiveCfg 返回当前请求上下文对应的配置视图（接管模式时自动覆写策略 getter，常规请求返回原配置）。
func (h *handler) effectiveCfg(ctx context.Context) config.ConfigProvider {
	return config.ProviderForContext(ctx, h.cfg)
}

type forcedStreamModeKey struct{}

func withForcedStreamMode(ctx context.Context, mode transform.StreamMode) context.Context {
	return context.WithValue(ctx, forcedStreamModeKey{}, mode)
}

func forcedStreamModeFrom(ctx context.Context) (transform.StreamMode, bool) {
	if ctx == nil {
		return "", false
	}
	m, ok := ctx.Value(forcedStreamModeKey{}).(transform.StreamMode)
	return m, ok && m != ""
}

// checkNodeSupport 解析并检查节点是否受支持；若不支持或解析失败，返回对应的错误描述。
func (h *handler) checkNodeSupport(rawURI string) (supported bool, reason string, pn *transport.ParsedNode) {
	pn, perr := h.deps.IR.GetOrParse(rawURI)
	if perr != nil || pn == nil || !pn.Supported {
		reason = "parse failed"
		if perr != nil {
			reason = "parse failed: " + perr.Error()
		} else if pn != nil {
			reason = "unsupported: " + pn.UnsupportedReason
		}
		return false, reason, pn
	}
	return true, "", pn
}

func (h *handler) decodeAdminBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		writeJSON(w, http.StatusBadRequest, adminErr("请求体不能为空"))
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
		return false
	}
	return true
}

func (h *handler) adminUnauthorized(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, adminErr("请先登录管理控制台"))
}

func (h *handler) adminMethodNotAllowed(w http.ResponseWriter) {
	writeJSON(w, http.StatusMethodNotAllowed, adminErr("不支持该请求方法"))
}

func writeJSON(w http.ResponseWriter, status int, body any) error {
	if status < 100 || status > 599 {
		status = http.StatusInternalServerError
	}
	data, err := jsonx.Marshal(body)
	if err != nil {
		releaseDeadline, _ := applyWriteDeadline(w, sseWriteTimeout)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"响应序列化失败","type":"server_error","code":500}}`))
		releaseDeadline(true)
		return err
	}
	releaseDeadline, _ := applyWriteDeadline(w, sseWriteTimeout)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	n, writeErr := w.Write(data)
	if writeErr != nil {
		releaseDeadline(false)
		return writeErr
	}
	if n != len(data) {
		releaseDeadline(false)
		return io.ErrShortWrite
	}
	releaseDeadline(true)
	return nil
}

// writeGeminiError 通过统一错误中心按 Gemini 错误格式（或生效的聊天回复模式）写出响应，
// 并返回真实逻辑失败的 HTTP 状态码（供统计保真）。
func writeGeminiError(w http.ResponseWriter, clientCtx context.Context, e *vertex.VertexError) int {
	e = normalizeDownstreamError(clientCtx, e)
	if e == nil {
		e = vertex.NewInternalError("服务内部异常", nil)
	}
	spec := buildProxyErrorFromVertex(clientCtx, e)
	logicalStatus := spec.status()
	if e.Kind == "timeout" || errors.Is(e, errUpdateDrain) {
		defer terminalWriteBudget(w, e)()
	}
	rc, _ := errorRenderContextFrom(clientCtx)
	mode := effectiveErrorResponseMode(clientCtx, rc.Cfg)
	markLogicalErrorStatus(w, logicalStatus)

	if shouldRenderAsChatReply(mode, rc.IsGenerate, rc.NoChatReply, spec) {
		writeChatReplyError(w, errorProtoGemini, rc.IsStream, rc.Model, spec)
		if e.Kind == "timeout" {
			logCancellationWrite(clientCtx, nil)
		}
		return logicalStatus
	}

	if e.Kind == "timeout" {
		writeCancellationJSON(w, clientCtx, e)
		return logicalStatus
	}

	applyCommonErrorHeaders(w, spec, false)
	_ = writeJSON(w, logicalStatus, spec.geminiPayload())
	if errors.Is(e, errUpdateDrain) {
		_ = http.NewResponseController(w).Flush()
	}
	return logicalStatus
}

func newSSEWriter(w http.ResponseWriter, contentType string) *sseWriter {
	_, canFlush := w.(http.Flusher)
	sw := &sseWriter{w: w, contentType: contentType}
	if canFlush {
		sw.flush = http.NewResponseController(w).Flush
	}
	return sw
}

// applyDroppedParamsHeader 通过 X-Gemini-Dropped-Params 响应头列出被移除的不支持参数。
func applyDroppedParamsHeader(w http.ResponseWriter, resolved *transform.ResolvedModel, req *transform.GeminiRequest) {
	if req != nil && req.Unadjusted {
		return
	}
	if resolved == nil || req == nil || resolved.Family != transform.FamilyText {
		return
	}
	dropped := transform.DroppedParamsFor(resolved.ActualModel, req)
	if len(dropped) == 0 {
		return
	}
	w.Header().Set("X-Gemini-Dropped-Params", strings.Join(dropped, ","))
}

// withTotalTimeout 按 request_total_timeout_seconds 为整个请求设置总超时（0 表示不限）。
func withTotalTimeout(parent context.Context, cfg config.ConfigProvider) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	if cfg == nil {
		return ctx, cancel
	}
	if secs := cfg.RequestTotalTimeoutSeconds(); secs > 0 {
		var cancelTotal context.CancelFunc
		ctx, cancelTotal = context.WithTimeout(ctx, config.Duration(secs, time.Second))
		return ctx, func() { cancel(); cancelTotal() }
	}
	return ctx, cancel
}

var (
	reqIDFallback atomic.Bool
	reqIDCounter  atomic.Uint64
)

// 请求统计上下文键（middleware 注入，handler 消费）。
type (
	reqStartKey          struct{}
	reqKeyNameKey        struct{}
	reqHeaderIDKey       struct{}
	reqBodyIDKey         struct{}
	reqPersonalDirectKey struct{}
	reqClientIPKey       struct{}
)

func withRequestClientIP(ctx context.Context, clientIP string) context.Context {
	if clientIP == "" {
		return ctx
	}
	return context.WithValue(ctx, reqClientIPKey{}, clientIP)
}

func clientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(reqClientIPKey{}).(string)
	return v
}

func withPersonalDirect(ctx context.Context) context.Context {
	return context.WithValue(ctx, reqPersonalDirectKey{}, true)
}

func isPersonalDirectFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(reqPersonalDirectKey{}).(bool)
	return v
}

func startTrackedReq(ctx context.Context, reqID, model, useid, apiKeyName string, streaming bool) {
	if isPersonalDirectFromContext(ctx) {
		stats.StartPersonalReq(reqID, model, useid, apiKeyName, streaming)
	} else {
		stats.StartReq(reqID, model, useid, apiKeyName, streaming)
		if uid := discordUserIDFromContext(ctx); uid != "" {
			stats.SetReqDiscordUser(reqID, uid)
		}
	}
	if ip := clientIPFromContext(ctx); ip != "" {
		stats.SetReqClientIP(reqID, ip)
	}
}

// reqStartFromContext 返回请求开始时刻；缺省返回零值。
func reqStartFromContext(ctx context.Context) time.Time {
	if v, ok := ctx.Value(reqStartKey{}).(time.Time); ok {
		return v
	}
	return time.Time{}
}

// keyNameFromContext 返回请求所用 API key 的名称；缺省返回空串。
func keyNameFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(reqKeyNameKey{}).(string); ok {
		return v
	}
	return ""
}

// headerUseIDFromContext 返回请求头 X-User-Id 携带的用户标识（可能为空）。
func headerUseIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(reqHeaderIDKey{}).(string); ok {
		return v
	}
	return ""
}

// bodyUseIDFromContext 返回请求体 userId 字段携带的用户标识（可能为空）。
func bodyUseIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(reqBodyIDKey{}).(string); ok {
		return v
	}
	return ""
}

// resolveUseID 按 header > body > api_key_name 优先级解析用户标识。
func resolveUseID(ctx context.Context) string {
	if p := vertex.PublicRaceFrom(ctx); p != nil {
		return p.Project
	}
	if v := headerUseIDFromContext(ctx); v != "" {
		return v
	}
	if v := bodyUseIDFromContext(ctx); v != "" {
		return v
	}
	return keyNameFromContext(ctx)
}

// reqID24 生成 24 位十六进制 ID（高并发优先使用 crypto/rand 避免 GC 压力，
// 失败时降级为 UnixNano + 原子计数器组合）。
func reqID24() string {
	if !reqIDFallback.Load() {
		b := make([]byte, 12)
		if _, err := cryptorand.Read(b); err == nil {
			return hex.EncodeToString(b)
		}
		reqIDFallback.Store(true)
	}
	return fmt.Sprintf("%016x%08x", uint64(time.Now().UnixNano()), reqIDCounter.Add(1))
}

func toVertexError(err error) *vertex.VertexError {
	return vertex.NormalizeError(err)
}

func isSafetyBlock(e *vertex.VertexError) bool {
	if e == nil {
		return false
	}
	if e.Kind == "safety" {
		return true
	}
	// Status 可能承载两类内容：真实拦截原因（finishReason 枚举 / blockReason 枚举）
	// 或普通 gRPC status（如 INVALID_ARGUMENT/UNAVAILABLE）。排除法 IsBlockReason 不能
	// 直接用于 Status（"UNAVAILABLE" 等任意非空值都会被误判为拦截），此处限定为
	// blockReason 取值域：BLOCKED_REASON_* 前缀（非 UNSPECIFIED）、裸枚举 OTHER，
	// 以及由 SafetyFinishReasons 覆盖的裸枚举（SAFETY/PROHIBITED_CONTENT/IMAGE_SAFETY 等）。
	return transform.IsSafetyFinishReason(e.Status) ||
		(strings.HasPrefix(e.Status, "BLOCKED_REASON_") && e.Status != "BLOCKED_REASON_UNSPECIFIED") ||
		e.Status == "OTHER"
}

func safetyFinishReason(e *vertex.VertexError) string {
	if e == nil {
		return "SAFETY"
	}
	fr := strings.ToUpper(strings.TrimSpace(e.Status))
	if transform.IsSafetyFinishReason(fr) {
		return fr
	}
	return "SAFETY"
}

func adminErr(msg string) map[string]any {
	return map[string]any{"error": map[string]any{"message": msg}}
}

func generateAPIKey() string {
	b := make([]byte, 24)
	_, _ = cryptorand.Read(b)
	return "sk-" + hex.EncodeToString(b)
}

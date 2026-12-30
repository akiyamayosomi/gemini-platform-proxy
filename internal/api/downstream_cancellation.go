package api

import (
	"context"
	"errors"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/vertex"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/jsonx"
	"log"
	"net/http"
	"time"
)

const cancellationMessage = "请求超时取消，处理已结束，请重新发起请求"
const upstreamCanceledDetailPrefix = "[upstream canceled] "

// inheritRetryContext 将上游连续重试元数据与详情继承到包装后的超时错误，避免撞超时时丢失重试摘要。
func inheritRetryContext(dst, src *vertex.VertexError) {
	if dst == nil || src == nil {
		return
	}
	if dst.RetryCount == 0 && src.RetryCount > 0 {
		dst.RetryCount = src.RetryCount
	}
	if dst.LastUpstreamStatus == 0 && src.LastUpstreamStatus > 0 {
		dst.LastUpstreamStatus = src.LastUpstreamStatus
	}
	if dst.LastUpstreamError == "" && src.LastUpstreamError != "" {
		dst.LastUpstreamError = src.LastUpstreamError
	}
	if dst.UpstreamResponse == "" && src.UpstreamResponse != "" {
		dst.UpstreamResponse = src.UpstreamResponse
	}
	if len(dst.DetailsList) == 0 && len(src.DetailsList) > 0 {
		dst.DetailsList = src.DetailsList
	}
	if len(dst.Details) == 0 && len(src.Details) > 0 {
		dst.Details = src.Details
	}
	if src.Truncated {
		dst.Truncated = true
	}
}

// 请求被取消时下游连接可能仍然可写，需明确返回超时错误而非写出空 200 响应。
func normalizeDownstreamError(clientCtx context.Context, e *vertex.VertexError) *vertex.VertexError {
	if e != nil && (errors.Is(e, errStoppedByAdmin) || errors.Is(e, errUpdateDrain)) {
		return e
	}
	var cause error
	if clientCtx != nil {
		cause = clientCtx.Err()
	}
	if cause == nil && e != nil && (errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) || e.Code == 499 || e.Code == http.StatusGatewayTimeout || e.Kind == "timeout") {
		cause = e
	}
	if cause == nil {
		return e
	}
	out := (&vertex.VertexError{Code: http.StatusGatewayTimeout, Status: "DEADLINE_EXCEEDED", Kind: "timeout", Message: cancellationMessage}).WithCause(cause)
	inheritRetryContext(out, e)
	return out
}
func requestTerminalError(clientCtx, requestCtx context.Context, reqID string, e *vertex.VertexError) *vertex.VertexError {
	if errors.Is(context.Cause(requestCtx), errUpdateDrain) {
		return updateDrainError()
	}
	if requestCtx.Err() != nil {
		prev := e
		ce := vertex.NewContextError(requestCtx.Err())
		inheritRetryContext(ce, prev)
		e = ce
	}
	return substituteAdminStop(reqID, normalizeDownstreamError(clientCtx, e))
}

// 本地上下文未取消时，为统计记录保留上游显式返回的取消原因，以及持续重试撞超时时的最后一次上游失败摘要。
func geminiTerminalResult(clientCtx, requestCtx context.Context, reqID string, upstream *vertex.VertexError) (*vertex.VertexError, string) {
	e := requestTerminalError(clientCtx, requestCtx, reqID, upstream)
	if e == nil {
		return nil, ""
	}
	if upstream != nil && upstream.UpstreamResponse != "" &&
		(upstream.Status == "CANCELLED" || upstream.Status == "CANCELED") &&
		clientCtx.Err() == nil && requestCtx.Err() == nil && !errors.Is(e, errStoppedByAdmin) {
		return e, upstreamCanceledDetailPrefix + upstream.Message
	}
	if e.RetryCount > 0 && (e.Kind == "timeout" || e.Code == http.StatusGatewayTimeout) {
		if audit := formatRetryTimeoutAuditDetail(clientCtx, e); audit != "" {
			return e, audit
		}
	}
	return e, e.Message
}
func terminalWriteBudget(w http.ResponseWriter, e *vertex.VertexError) func() {
	if e == nil || (e.Kind != "timeout" && !errors.Is(e, errUpdateDrain)) {
		return func() {}
	}
	rc := http.NewResponseController(w)
	if rc.SetWriteDeadline(time.Now().Add(2*time.Second)) != nil {
		return func() {}
	}
	return func() { _ = rc.SetWriteDeadline(time.Time{}) }
}
func logCancellationWrite(ctx context.Context, err error) {
	id := ""
	if ctx != nil {
		id = vertex.RequestIDFromContext(ctx)
	}
	if err != nil {
		log.Printf("[Downstream] request=%s timeout cancellation response write failed: %v", id, err)
	} else {
		log.Printf("[Downstream] request=%s timeout cancellation response written and flushed; peer receipt is not guaranteed", id)
	}
}
func writeCancellationJSON(w http.ResponseWriter, ctx context.Context, e *vertex.VertexError) {
	defer terminalWriteBudget(w, e)()
	spec := buildProxyErrorFromVertex(ctx, e)
	body, err := jsonx.Marshal(spec.geminiPayload())
	if err != nil {
		logCancellationWrite(ctx, err)
		return
	}
	applyCommonErrorHeaders(w, spec, false)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(spec.status())
	_, err = w.Write(body)
	if err == nil {
		err = http.NewResponseController(w).Flush()
		if errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	logCancellationWrite(ctx, err)
}
func writeGeminiStreamError(sw *sseWriter, clientCtx context.Context, e *vertex.VertexError) (int, bool) {
	e = normalizeDownstreamError(clientCtx, e)
	defer terminalWriteBudget(sw.w, e)()
	spec := buildProxyErrorFromVertex(clientCtx, e)
	ok := sw.writeJSON(spec.geminiPayload())
	if e != nil && e.Kind == "timeout" {
		var err error
		if !ok {
			err = errors.New("downstream stream write/flush failed")
		}
		logCancellationWrite(clientCtx, err)
	}
	return spec.status(), ok
}

// 处理在取消后未触发错误回调即返回的流式请求。
func finishCanceledGeminiStream(w http.ResponseWriter, sw *sseWriter, clientCtx, requestCtx context.Context, reqID string) *vertex.VertexError {
	e := requestTerminalError(clientCtx, requestCtx, reqID, nil)
	if e == nil {
		return nil
	}
	if sw.hasWritten() {
		_, _ = writeGeminiStreamError(sw, clientCtx, e)
	} else {
		_ = writeGeminiError(w, clientCtx, e)
	}
	return e
}

package express

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

const (
	expressHTTPLogScope = "express"
	expressTruncMarker  = "\n...[truncated]"
)

// canonicalExpressLogReqID 归一化 Express 上游 HTTP 日志的 request_id：
// 优先使用 req.ProgressRequestID，否则去掉 req.RequestID 末尾的 "/race" 后缀，
// 以便与 usage_log.req_id 及 ListByReqID 精确对齐。
func canonicalExpressLogReqID(req Request) string {
	if id := strings.TrimSpace(req.ProgressRequestID); id != "" {
		return id
	}
	id := strings.TrimSpace(req.RequestID)
	return strings.TrimSuffix(id, "/race")
}

func collectExpressLogSecrets(apiKey string, extra []string) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		out = append(out, s)
	}
	add(apiKey)
	for _, s := range extra {
		add(s)
	}
	return out
}

func trimIncompleteUTF8Tail(b []byte) []byte {
	n := len(b)
	for n > 0 && n > len(b)-utf8.UTFMax {
		if utf8.Valid(b[:n]) {
			return b[:n]
		}
		n--
	}
	return b
}

func capturePlainExpressReqBody(body Body, bodyCap int) string {
	if body == nil {
		return ""
	}
	total := body.Len()
	if total <= 0 {
		return ""
	}
	if bodyCap <= 0 || total <= int64(bodyCap) {
		raw, err := io.ReadAll(body.Section(0, total))
		if err != nil {
			return ""
		}
		return string(raw)
	}
	raw, err := io.ReadAll(body.Section(0, int64(bodyCap)))
	if err != nil {
		return ""
	}
	raw = trimIncompleteUTF8Tail(raw)
	return string(raw) + expressTruncMarker
}

func marshalExpressHeaders(h http.Header) string {
	if h == nil {
		return ""
	}
	b, err := json.Marshal(h)
	if err != nil {
		return ""
	}
	return string(b)
}

func expressHTTPVersionOf(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	if resp.Proto != "" {
		return resp.Proto
	}
	switch resp.ProtoMajor {
	case 2:
		return "HTTP/2"
	case 3:
		return "HTTP/3"
	default:
		return "HTTP/1.1"
	}
}

type expressCappedBuffer struct {
	buf   bytes.Buffer
	cap   int
	trunc bool
}

func (cb *expressCappedBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	if cb.cap <= 0 {
		_, _ = cb.buf.Write(p)
		return
	}
	room := cb.cap - cb.buf.Len()
	if room > 0 {
		if len(p) <= room {
			_, _ = cb.buf.Write(p)
		} else {
			_, _ = cb.buf.Write(p[:room])
			cb.trunc = true
		}
	} else {
		cb.trunc = true
	}
}

func (cb *expressCappedBuffer) rawString() string {
	if cb == nil {
		return ""
	}
	if cb.trunc {
		return string(trimIncompleteUTF8Tail(cb.buf.Bytes()))
	}
	return cb.buf.String()
}

func (cb *expressCappedBuffer) loggedString() string {
	if cb == nil {
		return ""
	}
	s := cb.rawString()
	if cb.trunc {
		s += expressTruncMarker
	}
	return s
}

type expressConnInfo struct {
	mu      sync.Mutex
	peerIP  string
	reused  bool
	hasInfo bool
}

func (ci *expressConnInfo) record(info httptrace.GotConnInfo) {
	ci.mu.Lock()
	defer ci.mu.Unlock()
	ci.hasInfo = true
	ci.reused = info.Reused
	if info.Conn != nil {
		if ra := info.Conn.RemoteAddr(); ra != nil {
			ci.peerIP = ra.String()
		}
	}
}

func (ci *expressConnInfo) snapshot() (peerIP string, reused bool, hasInfo bool) {
	ci.mu.Lock()
	defer ci.mu.Unlock()
	return ci.peerIP, ci.reused, ci.hasInfo
}

type expressHTTPCapture struct {
	ts         int64
	reqID      string
	node       Node
	rawURL     string
	reqHeaders http.Header
	reqBody    string
	secrets    []string
	start      time.Time
	bodyCap    int
	conn       expressConnInfo
}

func startExpressHTTPCapture(req Request, node Node, rawURL string, httpReq *http.Request, apiKey string) *expressHTTPCapture {
	bodyCap := stats.HTTPLogBodyCapBytes()
	var reqHeaders http.Header
	if httpReq != nil && httpReq.Header != nil {
		reqHeaders = httpReq.Header.Clone()
	}
	now := time.Now()
	return &expressHTTPCapture{
		ts:         now.Unix(),
		reqID:      canonicalExpressLogReqID(req),
		node:       node,
		rawURL:     rawURL,
		reqHeaders: reqHeaders,
		reqBody:    capturePlainExpressReqBody(req.Body, bodyCap),
		secrets:    collectExpressLogSecrets(apiKey, req.RedactSecrets),
		start:      now,
		bodyCap:    bodyCap,
	}
}

// wrapRequest 在既有 Context 上叠加 httptrace.ClientTrace（不覆盖 diagnostics.StartAttempt 注入的 trace）。
func (c *expressHTTPCapture) wrapRequest(req *http.Request) *http.Request {
	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			c.conn.record(info)
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (c *expressHTTPCapture) emit(
	statusCode int,
	httpVersion string,
	respHeaders http.Header,
	rawRespBody string,
	loggedRespBody string,
	success bool,
	errMsg string,
) {
	respCode, respResult, respErrType, respErrMsg := extractExpressResponseMeta(rawRespBody, statusCode)

	finalURL := c.rawURL
	reqHdr := c.reqHeaders
	respHdr := respHeaders
	reqBody := c.reqBody
	respBody := loggedRespBody

	if stats.HTTPLogRedactSensitive() {
		finalURL = diagnostics.RedactURL(finalURL, c.secrets)
		reqHdr = diagnostics.RedactHeaderMap(reqHdr, c.secrets)
		respHdr = diagnostics.RedactHeaderMap(respHdr, c.secrets)
		reqBody = diagnostics.RedactTextWithSecrets(reqBody, c.secrets)
		respBody = diagnostics.RedactTextWithSecrets(respBody, c.secrets)
		errMsg = diagnostics.RedactTextWithSecrets(errMsg, c.secrets)
		respResult = diagnostics.RedactTextWithSecrets(respResult, c.secrets)
		respErrType = diagnostics.RedactTextWithSecrets(respErrType, c.secrets)
		respErrMsg = diagnostics.RedactTextWithSecrets(respErrMsg, c.secrets)
	}

	peerIP, reused, _ := c.conn.snapshot()
	stats.RecordHTTPLog(transport.HTTPLogRecord{
		TS:                   c.ts,
		RequestID:            c.reqID,
		Scope:                expressHTTPLogScope,
		NodeURI:              c.node.URI,
		NodeName:             c.node.Name,
		PeerIP:               peerIP,
		TCPReused:            reused,
		HTTPVersion:          httpVersion,
		FinalURL:             finalURL,
		RequestHeaders:       marshalExpressHeaders(reqHdr),
		RequestBody:          reqBody,
		ResponseHeaders:      marshalExpressHeaders(respHdr),
		ResponseBody:         respBody,
		StatusCode:           statusCode,
		Success:              success,
		Error:                errMsg,
		ResponseCode:         respCode,
		ResponseResult:       respResult,
		ResponseErrorType:    respErrType,
		ResponseErrorMessage: respErrMsg,
		ElapsedMs:            time.Since(c.start).Milliseconds(),
	})
}

func (c *expressHTTPCapture) recordFailure(statusCode int, httpVersion string, respHeaders http.Header, err error) {
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	c.emit(statusCode, httpVersion, respHeaders, "", "", false, errMsg)
}

func (c *expressHTTPCapture) wrapResponseBody(ctx context.Context, resp *http.Response, origRespHeaders http.Header) io.ReadCloser {
	if resp == nil || resp.Body == nil {
		return nil
	}
	return &expressLoggedBody{
		r:           resp.Body,
		ctx:         ctx,
		cap:         c,
		statusCode:  resp.StatusCode,
		httpVersion: expressHTTPVersionOf(resp),
		respHeaders: origRespHeaders,
		buf:         expressCappedBuffer{cap: c.bodyCap},
	}
}

// expressLoggedBody 是挂在解压后明文响应流上的零阻塞旁路读取器，
// 同时兼容非流式 JSON 与流式 SSE，在 EOF / 读错 / Close 时幂等提交完整记录。
type expressLoggedBody struct {
	r           io.ReadCloser
	ctx         context.Context
	cap         *expressHTTPCapture
	statusCode  int
	httpVersion string
	respHeaders http.Header

	mu      sync.Mutex
	buf     expressCappedBuffer
	gotEOF  bool
	aborted bool
	readErr error
	once    sync.Once
}

func (b *expressLoggedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 || err != nil {
		b.mu.Lock()
		if n > 0 {
			b.buf.Write(p[:n])
		}
		if err == io.EOF {
			b.gotEOF = true
		} else if err != nil && b.readErr == nil {
			b.readErr = err
		}
		b.mu.Unlock()
	}
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *expressLoggedBody) Close() error {
	b.mu.Lock()
	if !b.gotEOF {
		b.aborted = true
	}
	b.mu.Unlock()
	b.finish()
	return b.r.Close()
}

func (b *expressLoggedBody) finish() {
	b.once.Do(func() {
		b.mu.Lock()
		rawBody := b.buf.rawString()
		loggedBody := b.buf.loggedString()
		gotEOF := b.gotEOF
		aborted := b.aborted
		readErr := b.readErr
		b.mu.Unlock()

		success := gotEOF && !aborted && readErr == nil && b.statusCode > 0 && b.statusCode < 400
		errMsg := ""
		if !success {
			switch {
			case readErr != nil:
				errMsg = readErr.Error()
			case b.ctx != nil && context.Cause(b.ctx) != nil:
				errMsg = context.Cause(b.ctx).Error()
			case b.statusCode >= 400:
				errMsg = fmt.Sprintf("http status %d", b.statusCode)
			case aborted:
				errMsg = "stream aborted (incomplete)"
			}
		}
		b.cap.emit(b.statusCode, b.httpVersion, b.respHeaders, rawBody, loggedBody, success, errMsg)
	})
}

func truncateExpressMetaStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return string(trimIncompleteUTF8Tail([]byte(s[:maxLen]))) + "..."
}

func parseExpressJSONMeta(raw []byte) (code int, result string, errType string, errMsg string, ok bool) {
	var top struct {
		Error *struct {
			Code    int    `json:"code"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"error"`
		Candidates []struct {
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &top); err != nil {
		return 0, "", "", "", false
	}
	if top.Error != nil {
		res := top.Error.Status
		if res == "" {
			res = truncateExpressMetaStr(top.Error.Message, 120)
		}
		return top.Error.Code, res, res, truncateExpressMetaStr(top.Error.Message, 120), true
	}
	if len(top.Candidates) > 0 {
		for _, c := range top.Candidates {
			if c.FinishReason != "" {
				return 0, c.FinishReason, "", "", true
			}
		}
		return 0, "OK", "", "", true
	}
	if len(top.Data) > 0 && top.Data[0] == '{' {
		return 0, "OK", "", "", true
	}
	return 0, "", "", "", false
}

// extractExpressResponseMeta 解析上游响应的业务元数据（同时支持非流式 JSON 与 SSE 帧流）。
func extractExpressResponseMeta(body string, statusCode int) (int, string, string, string) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		if statusCode > 0 {
			return statusCode, "", "", ""
		}
		return 0, "", "", ""
	}

	// 1. 尝试整段 JSON 对象解析（覆盖非流式 200 JSON 与 4xx/5xx Google 错误 JSON）。
	if trimmed[0] == '{' && len(trimmed) <= 2<<20 {
		if code, res, errType, errMsg, ok := parseExpressJSONMeta([]byte(trimmed)); ok {
			return code, res, errType, errMsg
		}
	}

	// 2. 尝试 SSE 帧解析：扫描所有 data: 帧，优先捕获 error，否则保留最后一个非空 finishReason。
	if strings.Contains(trimmed, "data:") {
		var (
			sawFrame       bool
			lastFinish     string
			hasErr         bool
			errCode        int
			errRes         string
			errType        string
			errMsg         string
		)
		for line := range strings.SplitSeq(trimmed, "\n") {
			line = strings.TrimSpace(line)
			rest, ok := strings.CutPrefix(line, "data:")
			if !ok {
				continue
			}
			rest = strings.TrimSpace(rest)
			if rest == "" || rest == "[DONE]" || rest[0] != '{' {
				continue
			}
			code, res, eType, eMsg, parsed := parseExpressJSONMeta([]byte(rest))
			if !parsed {
				continue
			}
			sawFrame = true
			if eType != "" || code != 0 {
				hasErr = true
				errCode, errRes, errType, errMsg = code, res, eType, eMsg
			} else if res != "" && res != "OK" {
				lastFinish = res
			}
		}
		if hasErr {
			return errCode, errRes, errType, errMsg
		}
		if lastFinish != "" {
			return 0, lastFinish, "", ""
		}
		if sawFrame && statusCode > 0 && statusCode < 400 {
			return 0, "OK", "", ""
		}
	}

	// 3. 非 JSON/SSE 或截断文本回退。
	if statusCode > 0 && statusCode < 400 {
		return 0, "OK", "", ""
	}
	return statusCode, truncateExpressMetaStr(trimmed, 120), "", truncateExpressMetaStr(trimmed, 120)
}

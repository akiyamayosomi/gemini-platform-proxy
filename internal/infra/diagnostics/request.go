package diagnostics

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	maxDiagnosticBodyBytes  = 4 << 20
	maxDiagnosticErrorBytes = 64 << 10
)

type requestKey struct{}

type rawInbound struct {
	method           string
	path             string
	rawQuery         string
	headers          http.Header
	proto            string
	contentLength    int64
	transferEncoding []string
	tls              bool
}

type Request struct {
	mu                       sync.Mutex
	rawInbound               rawInbound
	rawBody                  []byte
	hasRawBody               bool
	lastAttempt              *Attempt
	capturedShapes           map[int]bool
	rawShapes                map[int][]byte
	extraSecrets             []string
	count                    int
	outcome                  *outcome
	thoughtSignatureFallback string
	patchedToolCalls         int
}

type outcome struct {
	Status    int    `json:"status"`
	Success   bool   `json:"success"`
	Finish    string `json:"finish_reason,omitempty"`
	Integrity string `json:"integrity,omitempty"`
	RecordID  int64  `json:"record_id,omitempty"`
}

func extractInboundSecrets(r *http.Request) []string {
	var secrets []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if !slices.Contains(secrets, v) {
			secrets = append(secrets, v)
		}
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			add(auth[7:])
		} else {
			add(auth)
		}
	}
	for _, v := range r.Header.Values("X-Goog-Api-Key") {
		add(v)
	}
	for _, v := range r.Header.Values("Cookie") {
		add(v)
	}
	if r.URL != nil && r.URL.RawQuery != "" {
		if q, err := url.ParseQuery(r.URL.RawQuery); err == nil {
			for k, vals := range q {
				if sensitiveQueryKeys[normalizeFieldKey(k)] {
					for _, val := range vals {
						add(val)
					}
				}
			}
		}
	}
	return secrets
}

func Attach(r *http.Request) (*http.Request, *Request) {
	var path, rawQuery string
	if r.URL != nil {
		path = r.URL.Path
		rawQuery = r.URL.RawQuery
	}
	d := &Request{
		rawInbound: rawInbound{
			method:           r.Method,
			path:             path,
			rawQuery:         rawQuery,
			headers:          r.Header.Clone(),
			proto:            r.Proto,
			contentLength:    r.ContentLength,
			transferEncoding: slices.Clone(r.TransferEncoding),
			tls:              r.TLS != nil,
		},
		capturedShapes: make(map[int]bool),
		rawShapes:      make(map[int][]byte),
		extraSecrets:   extractInboundSecrets(r),
	}
	return r.WithContext(context.WithValue(r.Context(), requestKey{}, d)), d
}

func current(ctx context.Context) *Request {
	d, _ := ctx.Value(requestKey{}).(*Request)
	return d
}

func (d *Request) rememberSecretLocked(v string) {
	v = strings.TrimSpace(v)
	if v == "" || len(d.extraSecrets) >= 32 {
		return
	}
	if !slices.Contains(d.extraSecrets, v) {
		d.extraSecrets = append(d.extraSecrets, v)
	}
}

func InboundBody(ctx context.Context, raw []byte) {
	d := current(ctx)
	if d == nil {
		return
	}
	n := min(len(raw), maxDiagnosticBodyBytes)
	snap := make([]byte, n)
	copy(snap, raw[:n])
	d.mu.Lock()
	d.rawBody = snap
	d.hasRawBody = true
	d.mu.Unlock()
}

func InboundReader(ctx context.Context, r io.Reader) {
	d := current(ctx)
	if d == nil || r == nil {
		return
	}
	snap, _ := io.ReadAll(io.LimitReader(r, maxDiagnosticBodyBytes))
	d.mu.Lock()
	d.rawBody = snap
	d.hasRawBody = true
	d.mu.Unlock()
}

func Enabled(ctx context.Context) bool { return current(ctx) != nil }

func RecordThoughtSignatureFallback(ctx context.Context, placeholder string, count int) {
	if d := current(ctx); d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.thoughtSignatureFallback, d.patchedToolCalls = RedactText(placeholder), count
		delete(d.capturedShapes, 0)
		delete(d.rawShapes, 0)
	}
}

func ThoughtSignatureFallback(ctx context.Context) string {
	d := current(ctx)
	if d == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.thoughtSignatureFallback
}

func Finalize(ctx context.Context, success bool, status int, finish, integrity string, recordID int64, blocked bool) {
	d := current(ctx)
	if d == nil {
		return
	}
	success = success && !blocked
	switch finish {
	case "", "STOP", "MAX_TOKENS", "FINISH_REASON_UNSPECIFIED":
	default:
		success = false
		finish = RedactText(finish)
	}
	d.mu.Lock()
	secrets := slices.Clone(d.extraSecrets)
	d.outcome = &outcome{Status: status, Success: success, Finish: finish, Integrity: redactTextWithSecrets(integrity, secrets), RecordID: recordID}
	d.mu.Unlock()
}

type Entry struct {
	Path    string
	Headers string
	Body    string
	Details string
	Status  int
}

func (d *Request) Failure(wireStatus int, ctxErr error) (Entry, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.outcome == nil {
		if wireStatus < 400 && ctxErr == nil {
			return Entry{}, false
		}
		status := wireStatus
		if status < 400 {
			status = 499
		}
		d.outcome = &outcome{Status: status}
	} else if d.outcome.Success && wireStatus < 400 {
		return Entry{}, false
	}
	secrets := slices.Clone(d.extraSecrets)
	attempts := []attemptData{}
	if last := d.lastAttempt; last != nil {
		attempts = append(attempts, last.materialize(secrets))
	}
	encode := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			return `"[无法序列化诊断]"`
		}
		return string(raw)
	}
	inboundPath := safePath(d.rawInbound.path, secrets)
	inbound := map[string]any{
		"method":         d.rawInbound.method,
		"path":           inboundPath,
		"query":          queryShape(d.rawInbound.rawQuery, secrets),
		"headers":        headersShape(d.rawInbound.headers, secrets),
		"protocol":       d.rawInbound.proto,
		"content_length": d.rawInbound.contentLength,
		"body_encoding":  append([]string(nil), d.rawInbound.transferEncoding...),
		"tls":            d.rawInbound.tls,
	}
	var body any = "[没有可解析的请求体]"
	if d.hasRawBody {
		body = diagnosticBodyShape(d.rawBody, secrets)
	}
	shapes := make(map[int]any, len(d.capturedShapes))
	for seg := range d.capturedShapes {
		if raw, ok := d.rawShapes[seg]; ok {
			shapes[seg] = diagnosticBodyShape(raw, secrets)
		} else {
			shapes[seg] = "[没有可解析的上游请求体]"
		}
	}
	details := map[string]any{
		"outcome": d.outcome, "wire_status": wireStatus, "attempt_count": d.count,
		"attempts_omitted": d.count - len(attempts),
	}
	if d.thoughtSignatureFallback != "" {
		details["thought_signature_fallback"] = d.thoughtSignatureFallback
		details["patched_tool_calls"] = d.patchedToolCalls
	}
	return applyDiagnosticSizeLimit(inboundPath, encode(inbound), body, shapes, attempts, details, d.outcome.Status, encode), true
}

func diagnosticBodyShape(raw []byte, secrets []string) any {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		if zr, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
			defer func() { _ = zr.Close() }()
			decoded, readErr := io.ReadAll(io.LimitReader(zr, maxDiagnosticBodyBytes))
			if readErr == nil || (errors.Is(readErr, io.ErrUnexpectedEOF) && len(decoded) > 0) {
				return bodyShapeWithSecrets(bytes.NewReader(decoded), secrets)
			}
		}
	}
	return bodyShapeWithSecrets(bytes.NewReader(raw), secrets)
}

type attemptData struct {
	Number          int            `json:"number"`
	Channel         string         `json:"channel"`
	Node            string         `json:"node_fingerprint,omitempty"`
	Path            string         `json:"path"`
	Query           map[string]any `json:"query,omitempty"`
	Headers         map[string]any `json:"headers,omitempty"`
	ResponseHeaders map[string]any `json:"response_headers,omitempty"`
	ResponseBody    any            `json:"response_body,omitempty"`
	Segment         int            `json:"segment"`
	Size            int64          `json:"content_length"`
	StartedAt       time.Time      `json:"started_at"`
	ConnectedMs     *int64         `json:"got_connection_ms,omitempty"`
	SentMs          *int64         `json:"sent_ms,omitempty"`
	HeaderMs        *int64         `json:"response_headers_ms,omitempty"`
	FirstByteMs     *int64         `json:"body_first_byte_ms,omitempty"`
	EndMs           *int64         `json:"end_ms,omitempty"`
	Reused          bool           `json:"connection_reused"`
	Status          int            `json:"status,omitempty"`
	Protocol        string         `json:"protocol,omitempty"`
	TLS             uint16         `json:"tls_version,omitempty"`
	Bytes           int64          `json:"body_bytes"`
	Error           string         `json:"network_error,omitempty"`
}

type Attempt struct {
	mu          sync.Mutex
	data        attemptData
	rawPath     string
	rawQuery    string
	reqHeaders  http.Header
	respHeaders http.Header
	errBodyBuf  bytes.Buffer
	captureErr  bool
	nodeURI     string
}

func (a *Attempt) materialize(extraSecrets []string) attemptData {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := a.data
	if a.nodeURI != "" {
		digest := sha256.Sum256([]byte(a.nodeURI))
		cp.Node = cp.Channel + ":" + hex.EncodeToString(digest[:8])
	}
	cp.Path = safePath(a.rawPath, extraSecrets)
	cp.Query = queryShape(a.rawQuery, extraSecrets)
	cp.Headers = headersShape(a.reqHeaders, extraSecrets)
	if a.respHeaders != nil {
		cp.ResponseHeaders = headersShape(a.respHeaders, extraSecrets)
	}
	if a.errBodyBuf.Len() > 0 {
		cp.ResponseBody = responseBodyShape(a.errBodyBuf.Bytes(), extraSecrets)
	}
	return cp
}

func StartAttempt(ctx context.Context, r *http.Request, channel, nodeURI string, segment int) (*http.Request, *Attempt) {
	d := current(ctx)
	if d == nil {
		return r, nil
	}
	var rawPath, rawQuery string
	if r.URL != nil {
		rawPath = r.URL.Path
		rawQuery = r.URL.RawQuery
	}
	a := &Attempt{
		data: attemptData{
			Channel:   channel,
			Segment:   segment,
			Size:      r.ContentLength,
			StartedAt: time.Now(),
		},
		rawPath:    rawPath,
		rawQuery:   rawQuery,
		reqHeaders: r.Header.Clone(),
		nodeURI:    nodeURI,
	}
	d.mu.Lock()
	d.count++
	a.data.Number = d.count
	d.lastAttempt = a
	for _, k := range r.Header.Values("X-Goog-Api-Key") {
		d.rememberSecretLocked(k)
	}
	captured := d.capturedShapes[segment]
	capture := !captured && segment < 4 && r.GetBody != nil
	if capture {
		d.capturedShapes[segment] = true
	}
	d.mu.Unlock()
	if capture {
		if body, err := r.GetBody(); err == nil {
			snap, _ := io.ReadAll(io.LimitReader(body, maxDiagnosticBodyBytes))
			_ = body.Close()
			d.mu.Lock()
			if d.capturedShapes[segment] {
				d.rawShapes[segment] = snap
			}
			d.mu.Unlock()
		}
	}
	a.mu.Lock()
	a.data.StartedAt = time.Now()
	a.mu.Unlock()
	trace := &httptrace.ClientTrace{
		GotConn:      func(info httptrace.GotConnInfo) { a.Connected(info.Reused) },
		WroteRequest: func(info httptrace.WroteRequestInfo) { a.Sent(info.Err) },
	}
	return r.WithContext(httptrace.WithClientTrace(r.Context(), trace)), a
}

func (a *Attempt) Connected(reused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.data.Reused, a.data.ConnectedMs = reused, a.elapsed()
}

func (a *Attempt) Sent(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.data.SentMs = a.elapsed()
	a.data.Error = networkError(err)
}

func (a *Attempt) elapsed() *int64 {
	ms := time.Since(a.data.StartedAt).Milliseconds()
	return &ms
}

func (a *Attempt) Response(r *http.Response, err error) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r == nil {
		a.data.EndMs, a.data.Error = a.elapsed(), networkError(err)
		return
	}
	a.data.Status, a.data.Protocol, a.data.HeaderMs = r.StatusCode, r.Proto, a.elapsed()
	a.captureErr = r.StatusCode >= 400
	if r.Header != nil {
		a.respHeaders = r.Header.Clone()
	}
	if r.TLS != nil {
		a.data.TLS = r.TLS.Version
	}
}

func (a *Attempt) appendErrorSample(chunk []byte) {
	if a == nil || len(chunk) == 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.captureErr {
		return
	}
	room := maxDiagnosticErrorBytes - a.errBodyBuf.Len()
	if room <= 0 {
		return
	}
	if len(chunk) > room {
		chunk = chunk[:room]
	}
	_, _ = a.errBodyBuf.Write(chunk)
}

// Body 在单次上游尝试结束时记录响应字节数、首字节耗时与网络错误。
func (a *Attempt) Body(size int64, first time.Time, err error) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.data.Bytes, a.data.EndMs = size, a.elapsed()
	if !first.IsZero() {
		ms := first.Sub(a.data.StartedAt).Milliseconds()
		a.data.FirstByteMs = &ms
	}
	if err != nil {
		a.data.Error = networkError(err)
	}
}

type observedBody struct {
	io.ReadCloser
	attempt   *Attempt
	ctx       context.Context
	firstNano atomic.Int64
	bytes     atomic.Int64
	endOnce   sync.Once
}

func (a *Attempt) WatchBody(ctx context.Context, body io.ReadCloser) io.ReadCloser {
	if a == nil || body == nil {
		return body
	}
	return &observedBody{ReadCloser: body, attempt: a, ctx: ctx}
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		if b.firstNano.Load() == 0 {
			b.firstNano.CompareAndSwap(0, time.Now().UnixNano())
		}
		b.bytes.Add(int64(n))
		b.attempt.appendErrorSample(p[:n])
	}
	if err != nil {
		b.end(err)
	}
	return n, err
}

func (b *observedBody) Close() error {
	err := b.ReadCloser.Close()
	b.end(err)
	return err
}

func (b *observedBody) end(err error) {
	b.endOnce.Do(func() {
		if cause := context.Cause(b.ctx); cause != nil {
			err = cause
		}
		var first time.Time
		if fn := b.firstNano.Load(); fn != 0 {
			first = time.Unix(0, fn)
		}
		b.attempt.Body(b.bytes.Load(), first, err)
	})
}

func networkError(err error) string {
	switch {
	case err == nil, errors.Is(err, io.EOF):
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected_eof"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	}
	msg := strings.ToLower(err.Error())
	for _, item := range []struct{ fragment, category string }{
		{"unexpected eof", "unexpected_eof"}, {"502 bad gateway", "proxy_502"},
		{"connection reset", "connection_reset"}, {"bad record mac", "bad_record_mac"},
		{"tls handshake", "tls_handshake"}, {"first byte timed out", "first_byte_timeout"},
		{"idle timeout", "idle_timeout"},
	} {
		if strings.Contains(msg, item.fragment) {
			return item.category
		}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "network_timeout"
	}
	return "other_network_error"
}

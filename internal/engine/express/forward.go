package express

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

type dshHeaderProfile struct {
	sdk string
	dsh string
}

var dshHeaderProfiles = [...]dshHeaderProfile{
	{
		sdk: "google-genai-sdk/3.6.1 gl-node/v24.22.3",
		dsh: "deepseek-harness/0.3.0-rc.1 (+https://github.com/deepseek-ai/deepseek-harness)",
	},
	{
		sdk: "google-genai-sdk/3.6.1 gl-node/v24.22.3",
		dsh: "deepseek-harness/0.3.0-alpha.1 (+https://github.com/deepseek-ai/deepseek-harness)",
	},
	{
		sdk: "google-genai-sdk/2.21.0 gl-node/v24.22.2",
		dsh: "deepseek-harness/0.2.2-rc.5 (+https://github.com/deepseek-ai/deepseek-harness)",
	},
}

func activeBrowserBundle() fingerprint.Bundle {
	if b := fingerprint.Active(); b != nil {
		return *b
	}
	return fingerprint.PresetByName(fingerprint.DefaultPreset)
}

type UpstreamError struct {
	Status     int
	Body       []byte
	RetryAfter int
}

func (e *UpstreamError) Error() string {
	return errorSummary(e.Status, e.Body, nil, "")
}

// parseRetryAfter 解析上游 429/503 HTTP 响应头 Retry-After（支持整数秒与 HTTP-date），钳位至 1..300 秒。
func parseRetryAfter(status int, h http.Header) int {
	if h == nil || (status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable) {
		return 0
	}
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0
		}
		return clampRetryAfter(secs)
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := time.Until(t)
		if d <= 0 {
			return 0
		}
		secs := int(math.Ceil(d.Seconds()))
		if secs <= 0 {
			return 0
		}
		return clampRetryAfter(secs)
	}
	return 0
}

func clampRetryAfter(secs int) int {
	if secs < 1 {
		return 1
	}
	if secs > 300 {
		return 300
	}
	return secs
}

var longStreamQuarantineGrace = 60 * time.Second

func modelNotFound(body []byte, model, secret string, extraSecrets ...string) *UpstreamError {
	var value map[string]any
	if json.Unmarshal(body, &value) != nil || value == nil {
		value = map[string]any{}
	}
	detail, ok := value["error"].(map[string]any)
	if !ok {
		detail = map[string]any{}
		value["error"] = detail
	}
	message := "请求的模型不存在: " + model
	if original, ok := detail["message"].(string); ok && original != "" {
		message += ". " + original
	}
	detail["message"] = message
	detail["code"] = 404
	detail["status"] = "NOT_FOUND"
	result, _ := json.Marshal(value)
	return upstreamFailure(404, result, secret, extraSecrets...)
}

type prefixedBody struct {
	io.Reader
	io.Closer
}

// prepareAttempt 在下一次尝试前清空项目的展示错误信息，保留最近状态码与限流计数。
func (s *Service) prepareAttempt(project string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	project = s.projectLocked(project)
	if p := s.projects[project]; p != nil {
		p.state.LastError = ""
	}
}

func (s *Service) attemptStarted(project string, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.projects[project]; p != nil {
		p.state.UpstreamPath = path
	}
}

func (s *Service) result(req Request, project string, generation uint64, node Node, path string, attempt, status int, attemptErr error, summary string, rotateHTTP bool) {
	streak := 0
	needRotate := false
	s.mu.Lock()
	project = s.projectLocked(project)
	if p := s.projects[project]; p != nil && p.generation == generation && p.node.URI == node.URI {
		p.state.LastStatus = status
		p.state.LastError = summary
		s.touchLocked(p)
		if status == 429 && attemptErr == nil {
			p.state.Consecutive429++
		} else {
			p.state.Consecutive429 = 0
		}
		streak = p.state.Consecutive429
		needRotate = attemptErr != nil || rotateHTTP || streak >= config.NormalizeExpressSettings(s.opts.Settings()).SwitchAfter429
	}
	s.mu.Unlock()
	if needRotate {
		if nodes := s.nodes(); len(nodes) > 0 {
			var staleURI string
			s.mu.Lock()
			if p := s.projects[project]; p != nil && p.generation == generation && p.node.URI == node.URI {
				_, staleURI = s.rotateLocked(p, nodes)
			}
			s.mu.Unlock()
			if staleURI != "" {
				s.pool.evictIfIdle(staleURI)
			}
		}
	}
	attemptLog(req, project, node, path, status, attempt, streak, summary)
	if req.OnAttempt != nil {
		req.OnAttempt(node, status, streak)
	}
}

func (s *Service) retry(ctx context.Context) error {
	delay := config.Duration(config.NormalizeExpressSettings(s.opts.Settings()).RetryIntervalSeconds, time.Second)
	return s.wait(ctx, delay)
}

func (s *Service) resolveAPIKey(req Request) string {
	if key := strings.TrimSpace(req.UpstreamAPIKey); key != "" {
		return key
	}
	return strings.TrimSpace(s.opts.DefaultAPIKey)
}

// Open 向 Vertex Express 上游发起请求并在收到有效响应体前按策略自动重试与切换节点。
func (s *Service) Open(ctx context.Context, req Request) (*http.Response, Node, error) {
	path := req.Path
	if path == "" {
		path = "v1/publishers/google/models/" + req.Model + ":" + req.Action
	}
	original, err := ResolveTarget(path, "")
	if err != nil {
		return nil, Node{}, err
	}
	project := original.ProjectID
	after404 := ""
	fallbackTried := false
	bootstrap := Node{}
	isContinuation := req.ResumeOn.URI != "" || req.ContinuationSegment > 0
	resumeOn := req.ResumeOn
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, Node{}, err
		}
		settings := config.NormalizeExpressSettings(s.opts.Settings())
		if !settings.Enabled {
			return nil, Node{}, errors.New("express endpoint is disabled")
		}
		apiKey := s.resolveAPIKey(req)
		if apiKey == "" {
			return nil, Node{}, errors.New("express API key is not configured")
		}
		target, err := resolveRouting(path, after404)
		if err != nil {
			return nil, Node{}, err
		}
		tlsProfile := ""
		if settings.HeaderMode() == config.ExpressHeadersBrowser {
			tlsProfile = activeBrowserBundle().PickName()
		}
		s.prepareAttempt(project)
		var r *route
		var canonical string
		var generation uint64
		var acquireErr error
		if resumeOn.URI != "" {
			bootstrap = resumeOn
			resumeOn = Node{}
			r, canonical, generation, acquireErr = s.acquireContinuationWithMode(project, bootstrap, tlsProfile)
		} else {
			r, canonical, generation, acquireErr = s.acquireWithMode(project, bootstrap, tlsProfile)
		}
		project = canonical
		if errors.Is(acquireErr, ErrNoNodes) {
			return nil, Node{}, acquireErr
		}
		if r == nil {
			return nil, Node{}, acquireErr
		}
		node := r.node
		bootstrap = node
		s.attemptStarted(project, target.Path)
		if req.OnStart != nil {
			req.OnStart(node)
		}
		if acquireErr != nil {
			s.observeAcquireFailure(node, acquireErr)
			s.result(req, project, generation, node, target.Path, attempt, 0, acquireErr, errorSummary(0, nil, acquireErr, apiKey, req.RedactSecrets...), false)
			if project == "" {
				nodes := s.nodes()
				s.mu.Lock()
				if len(nodes) > 0 {
					bootstrap = s.chooseLocked(nodes, bootstrap.URI)
				}
				s.mu.Unlock()
			}
			if req.SingleAttempt {
				return nil, node, acquireErr
			}
			if err := s.retry(ctx); err != nil {
				return nil, Node{}, err
			}
			continue
		}
		attemptWait, streamIdle, responseIdle := s.timeoutDurations(settings)
		initialCause := ErrAttemptWaitTimeout
		if req.SkipAttemptWait {
			attemptWait = max(responseIdle, streamIdle)
			initialCause = ErrIdleTimeout
		} else if req.AttemptWaitTimeout > 0 {
			attemptWait = req.AttemptWaitTimeout
		}
		stream := target.Action == "streamGenerateContent"
		bodyIdle := responseIdle
		if stream {
			bodyIdle = streamIdle
		}
		attemptCtx, watch := newIdleWatchWithCause(ctx, attemptWait, bodyIdle, initialCause)
		progressID := req.ProgressRequestID
		if progressID == "" {
			progressID = req.RequestID
		}
		if proto := transport.SafeProtocolOf(node.URI, nil); proto != "" {
			stats.UpdateReq(progressID, func(a *stats.ActiveRequest) {
				a.NodeProtocol = proto
			})
		}
		progress := stats.BeginUpstreamAttempt(progressID, stats.UpstreamExpress, node.URI)
		startedAt := time.Now()
		onSend := req.OnSend
		req.OnSend = func(at time.Time) {
			startedAt = at
			if onSend != nil {
				onSend(at)
			}
		}
		reqWithKey := req
		reqWithKey.UpstreamAPIKey = apiKey
		response, attemptErr := s.send(attemptCtx, r, reqWithKey, target, settings)
		req.OnSend = onSend
		failureElapsed := time.Since(startedAt)
		status := 0
		if response != nil {
			status = response.StatusCode
			if !s.opts.Direct && response.TLS != nil && s.opts.RecordTLSHandshake != nil {
				s.opts.RecordTLSHandshake(node.URI, true)
			}
			if req.OnHTTPStatus != nil {
				req.OnHTTPStatus(status)
			}
		}
		if attemptErr != nil || status < 200 || status >= 300 {
			progress.Close()
		}
		var observed *watchedBody
		if response != nil {
			observed = &watchedBody{ReadCloser: response.Body, ctx: attemptCtx, watch: watch, progress: progress}
			if attemptErr == nil && status >= 200 && status < 300 {
				observed.onFirstByte = req.OnFirstByte
			}
			response.Body = observed
		}
		var staged *spool.Buffer
		if attemptErr == nil && status >= 200 && status < 300 {
			if stream {
				var first [1]byte
				n, readErr := response.Body.Read(first[:])
				if n > 0 && (readErr == nil || readErr == io.EOF) {
					response.Body = &prefixedBody{Reader: io.MultiReader(bytes.NewReader(first[:n]), response.Body), Closer: response.Body}
				} else {
					failureElapsed = time.Since(startedAt)
					if readErr == nil {
						readErr = io.ErrNoProgress
					}
					attemptErr = fmt.Errorf("read upstream response: %w", readErr)
				}
			} else {
				staged = spool.NewLimited(1 << 20)
				_, attemptErr = io.Copy(staged, response.Body)
				failureElapsed = time.Since(startedAt)
				if attemptErr == nil && staged.Len() == 0 {
					attemptErr = errors.New("upstream returned an empty response body")
				}
			}
		}
		if attemptErr == nil && status >= 200 && status < 300 {
			s.result(req, project, generation, node, target.Path, attempt, status, nil, "", false)
			if staged != nil {
				watch.close()
				_ = response.Body.Close()
				s.release(r)
				response.Body = &prefixedBody{Reader: staged.Section(0, staged.Len()), Closer: staged}
			} else {
				observed.onError = func(readErr error) {
					if ctx.Err() == nil {
						skipExitQuarantine := stream && !observed.firstByteAt.IsZero() && (time.Since(observed.firstByteAt) >= longStreamQuarantineGrace || req.ContinuationSegment > 0)
						s.observeStreamExitFailure(node, readErr, time.Since(startedAt), skipExitQuarantine)
						s.result(req, project, generation, node, target.Path, attempt, status, readErr, errorSummary(status, nil, readErr, apiKey, req.RedactSecrets...), false)
					}
				}
				response.Body = &leasedBody{ReadCloser: response.Body, cleanup: func() { watch.close(); s.release(r) }}
			}
			return response, node, nil
		}
		if staged != nil {
			_ = staged.Close()
		}
		var failureBody []byte
		if response != nil {
			stop := time.AfterFunc(250*time.Millisecond, func() { watch.cancel(context.DeadlineExceeded) })
			failureBody, _ = io.ReadAll(io.LimitReader(response.Body, 32<<10))
			stop.Stop()
			_ = response.Body.Close()
		}
		cause := context.Cause(attemptCtx)
		watch.close()
		if ctx.Err() != nil {
			s.release(r)
			return nil, Node{}, ctx.Err()
		}
		if attemptErr != nil && cause != nil {
			attemptErr = cause
		}
		s.observeExitFailure(node, response, failureBody, attemptErr, failureElapsed)
		summary := errorSummary(status, failureBody, attemptErr, apiKey, req.RedactSecrets...)
		action := classifyFailure(status, failureBody)
		rotateHTTP := attemptErr == nil && status != http.StatusTooManyRequests && (req.SingleAttempt || action != returnFailure)
		wasUnknown := project == ""
		if wasUnknown && rotateHTTP {
			nodes := s.nodes()
			s.mu.Lock()
			if len(nodes) > 0 {
				bootstrap = s.chooseLocked(nodes, bootstrap.URI)
			}
			s.mu.Unlock()
		}
		s.result(req, project, generation, node, target.Path, attempt, status, attemptErr, summary, rotateHTTP)
		if !isContinuation && (project == "" || status == 404) && attemptErr == nil {
			if discovered := ExtractProjectID(failureBody); discovered != "" {
				seed := node
				if wasUnknown && rotateHTTP {
					seed = bootstrap
				}
				project = s.learn(project, discovered, seed)
			}
		}
		s.release(r)
		if req.SingleAttempt {
			if attemptErr != nil {
				return nil, node, attemptErr
			}
			failure := ResponseFailure(status, failureBody, apiKey, req.RedactSecrets...)
			if response != nil {
				var up *UpstreamError
				if errors.As(failure, &up) {
					up.RetryAfter = parseRetryAfter(status, response.Header)
				}
			}
			return nil, node, failure
		}
		if status == 404 && attemptErr == nil {
			if fallbackTried || project == "" {
				return nil, node, modelNotFound(failureBody, target.Model, apiKey, req.RedactSecrets...)
			}
			fallbackTried = true
			after404 = project
			log.Printf("[Express] request=%s project=%q retry=immediate reason=404_global_fallback", req.RequestID, project)
			continue
		}
		if attemptErr == nil && action == returnFailure {
			up := upstreamFailure(status, failureBody, apiKey, req.RedactSecrets...)
			if response != nil {
				up.RetryAfter = parseRetryAfter(status, response.Header)
			}
			return nil, node, up
		}
		if project == "" && attemptErr != nil {
			nodes := s.nodes()
			s.mu.Lock()
			if len(nodes) > 0 {
				bootstrap = s.chooseLocked(nodes, bootstrap.URI)
			}
			s.mu.Unlock()
		}
		if err := s.retry(ctx); err != nil {
			return nil, Node{}, err
		}
	}
}

const minGzipRequestBytes = 2048

type gzipCapableBody interface {
	Gzip(minBytes int64) (*spool.Buffer, bool)
}

func hasNonIdentityContentEncoding(h http.Header) bool {
	if h == nil {
		return false
	}
	for _, raw := range h.Values("Content-Encoding") {
		for _, part := range strings.Split(raw, ",") {
			enc := strings.ToLower(strings.TrimSpace(part))
			if enc != "" && enc != "identity" {
				return true
			}
		}
	}
	return false
}

func (s *Service) send(ctx context.Context, r *route, req Request, target Target, settings config.ExpressSettings) (*http.Response, error) {
	if s.endpointErr != nil {
		return nil, s.endpointErr
	}
	query := url.Values{}
	for k, v := range req.Query {
		if !strings.EqualFold(k, "key") && !strings.EqualFold(k, "access_token") {
			query[k] = append([]string(nil), v...)
		}
	}
	u := s.endpointOrigin + target.Path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	outboundBody := req.Body
	compressed := false
	if req.Body != nil && req.Body.Len() >= minGzipRequestBytes && !hasNonIdentityContentEncoding(req.Headers) {
		if gzCapable, ok := req.Body.(gzipCapableBody); ok {
			if gzBuf, ok := gzCapable.Gzip(minGzipRequestBytes); ok {
				outboundBody = gzBuf
				compressed = true
			}
		}
	}
	replay := func() io.ReadCloser { return io.NopCloser(outboundBody.Section(0, outboundBody.Len())) }
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, u, replay())
	if err != nil {
		return nil, err
	}
	request.ContentLength = outboundBody.Len()
	request.GetBody = func() (io.ReadCloser, error) { return replay(), nil }
	apiKey := s.resolveAPIKey(req)
	request.Header.Set("X-Goog-Api-Key", apiKey)
	if target.Action == "generateContent" || target.Action == "streamGenerateContent" {
		request.Header.Set("X-Server-Timeout", "3600")
	}
	mode := settings.HeaderMode()
	switch mode {
	case config.ExpressHeadersDeepSeek:
		prof := dshHeaderProfiles[rand.IntN(len(dshHeaderProfiles))]
		request.Header.Set("User-Agent", prof.sdk+", "+prof.dsh)
		request.Header.Set("X-Goog-Api-Client", prof.sdk)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "*/*")
		request.Header.Set("Accept-Language", "*")
		request.Header.Set("Sec-Fetch-Mode", "cors")
		request.Header.Set("Accept-Encoding", "gzip, deflate")
	case config.ExpressHeadersBrowser:
		b := activeBrowserBundle()
		request.Header.Set("User-Agent", b.UA)
		if b.SecCHUA != "" {
			request.Header.Set("Sec-CH-UA", b.SecCHUA)
		}
		if b.SecCHUAMobile != "" {
			request.Header.Set("Sec-CH-UA-Mobile", b.SecCHUAMobile)
		}
		if b.SecCHUAPlatform != "" {
			request.Header.Set("Sec-CH-UA-Platform", b.SecCHUAPlatform)
		}
		request.Header.Set("Accept", "*/*")
		if b.AcceptLanguage != "" {
			request.Header.Set("Accept-Language", b.AcceptLanguage)
		} else {
			request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		}
		request.Header.Set("Sec-Fetch-Site", "cross-site")
		request.Header.Set("Sec-Fetch-Mode", "cors")
		request.Header.Set("Sec-Fetch-Dest", "empty")
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept-Encoding", "gzip, deflate")
	default:
		names := []string{"Content-Type", "Content-Encoding", "Accept", "X-Goog-FieldMask"}
		if mode == config.ExpressHeadersForward {
			request.Header.Set("User-Agent", "")
			clientHeaders := req.ClientHeaders
			if clientHeaders == nil {
				clientHeaders = req.Headers
			}
			for _, name := range []string{"User-Agent", "Sec-CH-UA", "Sec-CH-UA-Mobile", "Sec-CH-UA-Platform", "X-Goog-Api-Client", "Accept", "X-Goog-FieldMask"} {
				if values := clientHeaders.Values(name); len(values) > 0 {
					request.Header[http.CanonicalHeaderKey(name)] = append([]string(nil), values...)
				}
			}
			names = []string{"Content-Type", "Content-Encoding"}
		} else {
			names = append(names, "X-Goog-User-Project")
		}
		for _, name := range names {
			for _, value := range req.Headers.Values(name) {
				request.Header.Add(name, value)
			}
		}
		request.Header.Set("Accept-Encoding", "gzip, deflate")
	}
	if compressed {
		request.Header.Set("Content-Encoding", "gzip")
	}
	// 统一附加共享优先路由请求头，覆盖重试与续传分段。
	if PriorityHeadersEnabled(ctx) {
		request.Header.Set("X-Vertex-AI-LLM-Request-Type", "shared")
		request.Header.Set("X-Vertex-AI-LLM-Shared-Request-Type", "priority")
	}
	request, diagnostic := diagnostics.StartAttempt(ctx, request, "express", r.node.URI, req.ContinuationSegment)
	var httpCap *expressHTTPCapture
	if stats.HTTPLogEnabled() {
		httpCap = startExpressHTTPCapture(req, r.node, u, request, apiKey)
		request = httpCap.wrapRequest(request)
	}
	if req.OnSend != nil {
		req.OnSend(time.Now())
	}
	resp, err := r.client.Do(request)
	diagnostic.Response(resp, err)
	if err != nil {
		if httpCap != nil {
			httpCap.recordFailure(0, "", nil, err)
		}
		return nil, err
	}
	var origRespHeaders http.Header
	if httpCap != nil && resp.Header != nil {
		origRespHeaders = resp.Header.Clone()
	}
	if err := decodeExpressResponse(resp); err != nil {
		diagnostic.Body(0, time.Time{}, err)
		if httpCap != nil {
			httpCap.recordFailure(resp.StatusCode, expressHTTPVersionOf(resp), origRespHeaders, err)
		}
		return nil, err
	}
	resp.Body = diagnostic.WatchBody(request.Context(), resp.Body)
	if httpCap != nil {
		resp.Body = httpCap.wrapResponseBody(request.Context(), resp, origRespHeaders)
	}
	return resp, nil
}

type decodedExpressBody struct {
	io.ReadCloser
	raw io.ReadCloser
}

func (b decodedExpressBody) Close() error {
	return errors.Join(b.ReadCloser.Close(), b.raw.Close())
}

func decodeExpressResponse(resp *http.Response) error {
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	var decoded io.ReadCloser
	var err error
	switch encoding {
	case "", "identity":
		return nil
	case "gzip":
		decoded, err = gzip.NewReader(resp.Body)
	case "deflate":
		decoded, err = zlib.NewReader(resp.Body)
	default:
		_ = resp.Body.Close()
		return fmt.Errorf("unsupported Express response encoding %q", encoding)
	}
	if err != nil {
		_ = resp.Body.Close()
		return fmt.Errorf("decode Express response (%s): %w", encoding, err)
	}
	resp.Body = decodedExpressBody{ReadCloser: decoded, raw: resp.Body}
	resp.Header.Del("Content-Encoding")
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Uncompressed = true
	return nil
}

package express

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"
)

func (s *Service) observeExitFailure(node Node, resp *http.Response, body []byte, err error, elapsed time.Duration) {
	if s.opts.Direct || node.URI == "" || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrIdleTimeout) || errors.Is(err, ErrAttemptWaitTimeout) {
		return
	}
	if resp != nil && resp.StatusCode == http.StatusForbidden &&
		resp.Request != nil && resp.Request.URL.Hostname() == "aiplatform.googleapis.com" &&
		resp.TLS != nil && len(resp.TLS.VerifiedChains) != 0 &&
		bytes.Contains(body, []byte("Your client does not have permission to get URL")) {
		s.evictRoute(node.URI)
		if s.opts.BlockExit != nil {
			s.opts.BlockExit(node.URI)
		}
		return
	}
	if isExitTLSHandshakeFailure(err) || isExitProxyUnreachableFailure(resp, err) {
		s.evictRoute(node.URI)
		if s.opts.RecordTLSHandshake != nil {
			s.opts.RecordTLSHandshake(node.URI, false)
		}
		return
	}
	if isExitConnectionFailure(err) {
		s.blockExit(node)
		return
	}
	if withinFiveMinuteWindow(elapsed) && (isUnexpectedExitEOF(err) || isGateway502(resp, err)) {
		s.blockExit(node)
	} else if isUnexpectedExitEOF(err) {
		s.QuarantineExit(node)
	}
}

func (s *Service) observeAcquireFailure(node Node, err error) {
	if s.opts.Direct || node.URI == "" || !errors.Is(err, errProxyInit) {
		return
	}
	s.evictRoute(node.URI)
	if s.opts.RecordTLSHandshake != nil {
		s.opts.RecordTLSHandshake(node.URI, false)
	}
}

func (s *Service) observeStreamExitFailure(node Node, err error, elapsed time.Duration, tailGrace bool) {
	if !tailGrace || (withinFiveMinuteWindow(elapsed) && (isUnexpectedExitEOF(err) || isGateway502(nil, err))) {
		// 流式读取发生在收到 HTTP 2xx 响应头之后，传入非空响应标记以区分传输中途超时与建连超时。
		s.observeExitFailure(node, &http.Response{StatusCode: http.StatusOK}, nil, err, elapsed)
	}
}

func withinFiveMinuteWindow(elapsed time.Duration) bool {
	return elapsed >= 299*time.Second && elapsed <= 305*time.Second
}

func isGateway502(resp *http.Response, err error) bool {
	if resp != nil && resp.StatusCode == http.StatusBadGateway {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "502 bad gateway") {
		return true
	}
	if _, rest, found := strings.Cut(msg, "unexpected status: 502"); found {
		return rest == "" || rest[0] == ' ' || rest[0] == ':'
	}
	return strings.HasSuffix(msg, ": bad gateway") && strings.Contains(msg, "proxyconnect")
}

func isUnexpectedExitEOF(err error) bool {
	return err != nil && (errors.Is(err, io.ErrUnexpectedEOF) || strings.HasSuffix(strings.ToLower(err.Error()), "unexpected eof"))
}

// ObserveUpstreamStatus 根据上游 HTTP 或流内错误帧状态码触发节点封锁判定。
func (s *Service) ObserveUpstreamStatus(node Node, status int, elapsed time.Duration) {
	if status == http.StatusBadGateway && withinFiveMinuteWindow(elapsed) {
		s.blockExit(node)
	}
}

func (s *Service) blockExit(node Node) {
	if !s.opts.Direct && node.URI != "" {
		s.evictRoute(node.URI)
		if s.opts.BlockExit != nil {
			s.opts.BlockExit(node.URI)
		}
	}
}

func (s *Service) QuarantineExit(node Node) {
	if !s.opts.Direct && node.URI != "" {
		s.evictRoute(node.URI)
		if s.opts.DisableExit != nil {
			s.opts.DisableExit(node.URI)
		}
	}
}

func isExitTLSHandshakeFailure(err error) bool {
	if err == nil {
		return false
	}
	var tlsHeader tls.RecordHeaderError
	msg := strings.ToLower(err.Error())
	return errors.As(err, &tlsHeader) || strings.Contains(msg, "tls handshake") ||
		strings.Contains(msg, "tls: handshake failure")
}

func isExitProxyUnreachableFailure(resp *http.Response, err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrIdleTimeout) || errors.Is(err, ErrAttemptWaitTimeout) {
		return false
	}
	if resp != nil && resp.StatusCode == http.StatusProxyAuthRequired {
		return true
	}
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "context canceled") || strings.Contains(msg, "context cancelled") ||
		strings.Contains(msg, "context deadline exceeded") {
		return false
	}
	for _, token := range []string{
		"authentication required",
		"proxy authentication required",
		"username/password authentication failed",
		"no recent network activity",
		"connection refused",
		"no such host",
		"network is unreachable",
		"no route to host",
		"general socks server failure",
		"host unreachable",
		"failed to process outbound traffic",
		"failed to find an available destination",
	} {
		if strings.Contains(msg, token) {
			return true
		}
	}
	return resp == nil && strings.Contains(msg, "i/o timeout")
}

func isExitConnectionFailure(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrIdleTimeout) {
		return false
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "tls: bad record mac") || strings.Contains(msg, "connection reset")
}

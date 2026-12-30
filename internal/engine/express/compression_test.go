package express

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	cryptorand "crypto/rand"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/diagnostics"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
)

type trackingGzipBody struct {
	*spool.Buffer
	mu       sync.Mutex
	calls    int
	firstPtr *spool.Buffer
	samePtr  bool
}

func (b *trackingGzipBody) Gzip(minBytes int64) (*spool.Buffer, bool) {
	gz, ok := b.Buffer.Gzip(minBytes)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if ok {
		if b.firstPtr == nil {
			b.firstPtr = gz
			b.samePtr = true
		} else if b.firstPtr != gz {
			b.samePtr = false
		}
	}
	return gz, ok
}

func makeLargeJSON(minBytes int) string {
	const prefix = `{"contents":[{"role":"user","parts":[{"text":"`
	const suffix = `"}]}],"generationConfig":{"temperature":0.5}}`
	padLen := minBytes - len(prefix) - len(suffix)
	if padLen < 0 {
		padLen = 0
	}
	return prefix + strings.Repeat("gemini-payload-", padLen/len("gemini-payload-")+1)[:padLen] + suffix
}

func gunzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip read: %v", err)
	}
	return out
}

func TestAllHeaderModesSendAcceptEncodingAndDecodeResponses(t *testing.T) {
	// 注意：browser 模式走 uTLS 会尝试 HTTPS；这里使用标准 httptest.NewServer 对 deepseek/forward/none 做全面 HTTP 测试，
	// browser 模式的真机 TLS + HTTP/2 回环在 TestBrowserUTLSLargeBodyGzipAndLoopbackHandshakeAllModes 中覆盖。
	for _, mode := range []string{
		config.ExpressHeadersDeepSeek,
		config.ExpressHeadersForward,
		config.ExpressHeadersNone,
	} {
		for _, respEnc := range []string{"gzip", "deflate", "identity", ""} {
			t.Run(mode+"/resp_"+respEnc, func(t *testing.T) {
				wantBody := `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok-` + mode + `-` + respEnc + `"}]},"finishReason":"STOP"}]}`
				s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
					if got := r.Header.Get("Accept-Encoding"); got != "gzip, deflate" {
						t.Errorf("mode=%s Accept-Encoding = %q, want %q", mode, got, "gzip, deflate")
					}
					w.Header().Set("Content-Type", "application/json")
					switch respEnc {
					case "gzip":
						w.Header().Set("Content-Encoding", "gzip")
						zw := gzip.NewWriter(w)
						_, _ = io.WriteString(zw, wantBody)
						_ = zw.Close()
					case "deflate":
						w.Header().Set("Content-Encoding", "deflate")
						zw := zlib.NewWriter(w)
						_, _ = io.WriteString(zw, wantBody)
						_ = zw.Close()
					case "identity":
						w.Header().Set("Content-Encoding", "identity")
						_, _ = io.WriteString(w, wantBody)
					default:
						_, _ = io.WriteString(w, wantBody)
					}
				})
				settings.UpstreamHeaderMode = mode

				resp, _, err := s.Open(context.Background(), Request{
					SingleAttempt: true,
					Path:          "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:generateContent",
					Model:         "gemini-test",
					Action:        "generateContent",
					Body:          payload(t, `{"contents":[]}`),
					Headers:       http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json"}},
				})
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				got, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if err != nil {
					t.Fatalf("read body: %v", err)
				}
				if string(got) != wantBody {
					t.Fatalf("body = %q, want %q", string(got), wantBody)
				}
				if (respEnc == "gzip" || respEnc == "deflate") && resp.Header.Get("Content-Encoding") != "" {
					t.Fatalf("Content-Encoding should be stripped after decode, got %q", resp.Header.Get("Content-Encoding"))
				}
			})
		}
	}
}

func TestRequestGzipThresholdAndModes(t *testing.T) {
	smallJSON := makeLargeJSON(2047)
	if len(smallJSON) != 2047 {
		t.Fatalf("smallJSON len = %d, want 2047", len(smallJSON))
	}
	exactThresholdJSON := makeLargeJSON(2048)
	if len(exactThresholdJSON) != 2048 {
		t.Fatalf("exactThresholdJSON len = %d, want 2048", len(exactThresholdJSON))
	}
	largeJSON := makeLargeJSON(8192)

	for _, mode := range []string{
		config.ExpressHeadersDeepSeek,
		config.ExpressHeadersForward,
		config.ExpressHeadersNone,
	} {
		t.Run(mode, func(t *testing.T) {
			type capturedReq struct {
				contentEncoding string
				contentLength   int64
				rawBody         []byte
			}
			var mu sync.Mutex
			var last capturedReq
			s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				last = capturedReq{
					contentEncoding: r.Header.Get("Content-Encoding"),
					contentLength:   r.ContentLength,
					rawBody:         raw,
				}
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"candidates":[]}`)
			})
			settings.UpstreamHeaderMode = mode

			// 1. 2047 字节（< 2048）：不压缩。
			resp, _, err := s.Open(context.Background(), Request{
				SingleAttempt: true,
				Path:          "v1/projects/p/locations/global/publishers/google/models/m:generateContent",
				Body:          payload(t, smallJSON),
				Headers:       http.Header{"Content-Type": {"application/json"}},
			})
			if err != nil {
				t.Fatalf("small Open: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if last.contentEncoding != "" {
				t.Fatalf("small body got Content-Encoding=%q, want empty", last.contentEncoding)
			}
			if last.contentLength != int64(len(smallJSON)) || string(last.rawBody) != smallJSON {
				t.Fatalf("small body mismatch: contentLength=%d rawLen=%d", last.contentLength, len(last.rawBody))
			}

			// 2. 2048 字节与 8192 字节（>= 2048）：自动 Gzip 预压缩并带真实压缩长度。
			for _, rawText := range []string{exactThresholdJSON, largeJSON} {
				buf := payload(t, rawText)
				resp, _, err = s.Open(context.Background(), Request{
					SingleAttempt: true,
					Path:          "v1/projects/p/locations/global/publishers/google/models/m:generateContent",
					Body:          buf,
					Headers:       http.Header{"Content-Type": {"application/json"}},
				})
				if err != nil {
					t.Fatalf("large(%d) Open: %v", len(rawText), err)
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()

				if last.contentEncoding != "gzip" {
					t.Fatalf("large(%d) Content-Encoding=%q, want gzip", len(rawText), last.contentEncoding)
				}
				if last.contentLength != int64(len(last.rawBody)) || last.contentLength >= int64(len(rawText)) {
					t.Fatalf("large(%d) Content-Length=%d wire=%d, want < %d", len(rawText), last.contentLength, len(last.rawBody), len(rawText))
				}
				decoded := gunzipBytes(t, last.rawBody)
				if string(decoded) != rawText {
					t.Fatalf("large(%d) gunzipped content mismatch", len(rawText))
				}
				// 原 *spool.Buffer 仍保留未压缩明文。
				plain, _ := io.ReadAll(buf.Section(0, buf.Len()))
				if string(plain) != rawText {
					t.Fatalf("large(%d) original spool.Buffer was mutated", len(rawText))
				}
			}

			// 3. 不可压缩大请求体（>= 2048 随机字节）：回退发明文且不带 Content-Encoding。
			randomBytes := make([]byte, 4096)
			if _, err := io.ReadFull(cryptorand.Reader, randomBytes); err != nil {
				t.Fatal(err)
			}
			randBuf := spool.New()
			defer randBuf.Close()
			if _, err := randBuf.Write(randomBytes); err != nil {
				t.Fatal(err)
			}
			resp, _, err = s.Open(context.Background(), Request{
				SingleAttempt: true,
				Path:          "v1/projects/p/locations/global/publishers/google/models/m:generateContent",
				Body:          randBuf,
				Headers:       http.Header{"Content-Type": {"application/octet-stream"}},
			})
			if err != nil {
				t.Fatalf("random Open: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if last.contentEncoding != "" {
				t.Fatalf("incompressible body should not set Content-Encoding, got %q", last.contentEncoding)
			}
			if last.contentLength != int64(len(randomBytes)) || !bytes.Equal(last.rawBody, randomBytes) {
				t.Fatalf("incompressible body mutated: contentLength=%d got=%d", last.contentLength, len(last.rawBody))
			}
		})
	}
}

func TestRequestGzipSingleCompressAndReuseAcross429Retries(t *testing.T) {
	largeJSON := makeLargeJSON(6144)
	base := payload(t, largeJSON)
	tracked := &trackingGzipBody{Buffer: base}

	var attempts atomic.Int32
	var mu sync.Mutex
	var wireBodies [][]byte
	var contentLengths []int64

	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("attempt %d: Content-Encoding = %q, want gzip", n, r.Header.Get("Content-Encoding"))
		}
		if r.ContentLength != int64(len(raw)) {
			t.Errorf("attempt %d: Content-Length=%d wire=%d", n, r.ContentLength, len(raw))
		}
		mu.Lock()
		wireBodies = append(wireBodies, raw)
		contentLengths = append(contentLengths, r.ContentLength)
		mu.Unlock()
		if n <= 5 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":429,"message":"quota"}}`)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		zw := gzip.NewWriter(w)
		_, _ = io.WriteString(zw, `{"candidates":[{"finishReason":"STOP"}]}`)
		_ = zw.Close()
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward
	settings.SwitchAfter429 = 3

	resp, _, err := s.Open(context.Background(), Request{
		Path:    "v1/projects/test-project/locations/global/publishers/google/models/gemini-test:generateContent",
		Model:   "gemini-test",
		Action:  "generateContent",
		Body:    tracked,
		Headers: http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	gotResp, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(gotResp), `"STOP"`) {
		t.Fatalf("unexpected decoded response: %s", gotResp)
	}
	if attempts.Load() != 6 {
		t.Fatalf("attempts = %d, want 6", attempts.Load())
	}
	if tracked.calls != 6 || tracked.firstPtr == nil || !tracked.samePtr {
		t.Fatalf("expected all 6 attempts to reuse same cached gzip spool.Buffer: calls=%d samePtr=%v", tracked.calls, tracked.samePtr)
	}
	for i := 1; i < len(wireBodies); i++ {
		if contentLengths[i] != contentLengths[0] || !bytes.Equal(wireBodies[i], wireBodies[0]) {
			t.Fatalf("attempt %d wire gzip body differed from attempt 1", i+1)
		}
	}
	if decoded := gunzipBytes(t, wireBodies[0]); string(decoded) != largeJSON {
		t.Fatal("decoded wire body does not match original JSON")
	}
	// 原缓冲依旧是合法明文 JSON。
	var parsed map[string]any
	if err := json.NewDecoder(base.Section(0, base.Len())).Decode(&parsed); err != nil {
		t.Fatalf("original spool.Buffer is no longer plain JSON: %v", err)
	}
}

func TestRequestGzipRespectsInboundContentEncoding(t *testing.T) {
	// 预先构造一个 >= 2048 字节的已压缩体，确保客户端自带 Content-Encoding 时绝不二次压缩。
	preCompressedPayload := bytes.Repeat([]byte("precompressed-opaque-payload-"), 100) // > 2048 bytes

	for _, mode := range []string{
		config.ExpressHeadersDeepSeek,
		config.ExpressHeadersForward,
		config.ExpressHeadersNone,
	} {
		t.Run(mode+"/precompressed_gzip", func(t *testing.T) {
			var gotEnc []string
			var gotLen int64
			var gotBody []byte
			s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				gotEnc = append([]string(nil), r.Header.Values("Content-Encoding")...)
				gotLen = r.ContentLength
				gotBody, _ = io.ReadAll(r.Body)
				_, _ = io.WriteString(w, `{"candidates":[]}`)
			})
			settings.UpstreamHeaderMode = mode

			buf := spool.New()
			defer buf.Close()
			_, _ = buf.Write(preCompressedPayload)

			resp, _, err := s.Open(context.Background(), Request{
				SingleAttempt: true,
				Path:          "v1/projects/p/locations/global/publishers/google/models/m:generateContent",
				Body:          buf,
				Headers: http.Header{
					"Content-Type":     {"application/json"},
					"Content-Encoding": {"gzip"},
				},
			})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()

			if gotLen != int64(len(preCompressedPayload)) || !bytes.Equal(gotBody, preCompressedPayload) {
				t.Fatalf("mode=%s body was double-compressed or altered: len=%d want=%d", mode, gotLen, len(preCompressedPayload))
			}
			if mode == config.ExpressHeadersForward || mode == config.ExpressHeadersNone {
				if len(gotEnc) != 1 || gotEnc[0] != "gzip" {
					t.Fatalf("mode=%s inbound Content-Encoding not preserved: %v", mode, gotEnc)
				}
			}
		})

		t.Run(mode+"/inbound_identity_allows_gzip", func(t *testing.T) {
			largeJSON := makeLargeJSON(4096)
			var gotEnc []string
			var gotBody []byte
			s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				gotEnc = append([]string(nil), r.Header.Values("Content-Encoding")...)
				gotBody, _ = io.ReadAll(r.Body)
				_, _ = io.WriteString(w, `{"candidates":[]}`)
			})
			settings.UpstreamHeaderMode = mode

			resp, _, err := s.Open(context.Background(), Request{
				SingleAttempt: true,
				Path:          "v1/projects/p/locations/global/publishers/google/models/m:generateContent",
				Body:          payload(t, largeJSON),
				Headers: http.Header{
					"Content-Type":     {"application/json"},
					"Content-Encoding": {"identity"},
				},
			})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()

			if len(gotEnc) != 1 || gotEnc[0] != "gzip" {
				t.Fatalf("mode=%s Content-Encoding = %v, want [gzip]", mode, gotEnc)
			}
			if string(gunzipBytes(t, gotBody)) != largeJSON {
				t.Fatalf("mode=%s gunzipped body mismatch", mode)
			}
		})
	}
}

func TestBrowserUTLSLargeBodyGzipAndLoopbackHandshakeAllModes(t *testing.T) {
	t.Cleanup(func() { _, _ = fingerprint.Apply(fingerprint.Selection{}) })
	_, _ = fingerprint.Apply(fingerprint.Selection{
		Enabled: true,
		Mode:    fingerprint.ModePreset,
		Preset:  "chrome_158",
		Locale:  "en-US",
	})

	// 1. 全部 4 种模式的 VerifyLoopbackHandshake 均通过，且均声明 Accept-Encoding: gzip, deflate。
	for _, mode := range []string{
		config.ExpressHeadersDeepSeek,
		config.ExpressHeadersBrowser,
		config.ExpressHeadersForward,
		config.ExpressHeadersNone,
	} {
		report, err := VerifyLoopbackHandshake(context.Background(), config.ExpressSettings{
			Enabled:            true,
			UpstreamHeaderMode: mode,
		})
		if err != nil {
			t.Fatalf("VerifyLoopbackHandshake(%s): %v", mode, err)
		}
		if !report.OK {
			t.Fatalf("VerifyLoopbackHandshake(%s) not OK: %+v", mode, report)
		}
		if got := report.Headers["Accept-Encoding"]; got != "gzip, deflate" {
			t.Fatalf("VerifyLoopbackHandshake(%s) Accept-Encoding = %q, want %q", mode, got, "gzip, deflate")
		}
		if got := report.Headers["Content-Encoding"]; got != "" {
			t.Fatalf("VerifyLoopbackHandshake(%s) small probe should not set Content-Encoding, got %q", mode, got)
		}
	}

	// 2. browser uTLS 模式发送 >= 2048 字节大请求体到本机自签名 TLS + H2 靶机，验证请求压缩 + 响应解压。
	cert, err := loopbackCertOnce()
	if err != nil {
		t.Fatalf("loopbackCertOnce: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	largeJSON := makeLargeJSON(6144)
	wantResp := `{"candidates":[{"content":{"role":"model","parts":[{"text":"browser-utls-gzip-ok"}]},"finishReason":"STOP"}]}`

	var mu sync.Mutex
	var gotAE, gotCE string
	var gotCL int64
	var gotWire []byte

	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"h2", "http/1.1"},
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			gotAE = r.Header.Get("Accept-Encoding")
			gotCE = r.Header.Get("Content-Encoding")
			gotCL = r.ContentLength
			gotWire = raw
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			zw := gzip.NewWriter(w)
			_, _ = io.WriteString(zw, wantResp)
			_ = zw.Close()
		}),
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	go func() { _ = srv.ServeTLS(ln, "", "") }()

	settings := config.NormalizeExpressSettings(config.ExpressSettings{
		Enabled:            true,
		UpstreamHeaderMode: config.ExpressHeadersBrowser,
	})
	svc := New(Options{
		Direct:             true,
		InsecureSkipVerify: true,
		Endpoint:           "https://" + ln.Addr().String() + "/v1/publishers/google/models/",
		Settings:           func() config.ExpressSettings { return settings },
	})
	defer svc.Close()

	resp, _, err := svc.Open(context.Background(), Request{
		SingleAttempt:  true,
		UpstreamAPIKey: "test-key",
		Path:           "v1/projects/p/locations/global/publishers/google/models/gemini-4-argon:generateContent",
		Model:          "gemini-4-argon",
		Action:         "generateContent",
		Body:           payload(t, largeJSON),
		Headers:        http.Header{"Content-Type": {"application/json"}},
	})
	if err != nil {
		t.Fatalf("browser uTLS Open: %v", err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read browser response: %v", err)
	}
	if string(bodyBytes) != wantResp {
		t.Fatalf("browser decoded response = %q, want %q", string(bodyBytes), wantResp)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotAE != "gzip, deflate" {
		t.Fatalf("browser Accept-Encoding = %q, want gzip, deflate", gotAE)
	}
	if gotCE != "gzip" {
		t.Fatalf("browser Content-Encoding = %q, want gzip", gotCE)
	}
	if gotCL != int64(len(gotWire)) || gotCL >= int64(len(largeJSON)) {
		t.Fatalf("browser Content-Length = %d wire = %d, want < %d", gotCL, len(gotWire), len(largeJSON))
	}
	if string(gunzipBytes(t, gotWire)) != largeJSON {
		t.Fatal("browser uTLS gunzipped request body mismatch")
	}
}

func TestExpressGzipRequestWithDiagnosticsTransparentDecompression(t *testing.T) {
	largeJSON := `{"model":"gemini-4-carbon","generationConfig":{"temperature":0.42},"contents":[{"role":"user","parts":[{"text":"private-secret-prompt-` + strings.Repeat("xyz", 1000) + `"}]}]}`

	var wireLen int64
	s, _, settings := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		wireLen = int64(len(raw))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad request"}}`)
	})
	settings.UpstreamHeaderMode = config.ExpressHeadersForward

	inReq := httptest.NewRequest(http.MethodPost, "/express/yes/v1/chat/completions", nil)
	inReq, diag := diagnostics.Attach(inReq)

	_, _, err := s.Open(inReq.Context(), Request{
		SingleAttempt: true,
		Path:          "v1/projects/p/locations/global/publishers/google/models/gemini-4-carbon:generateContent",
		Model:         "gemini-4-carbon",
		Action:        "generateContent",
		Body:          payload(t, largeJSON),
		Headers:       http.Header{"Content-Type": {"application/json"}},
	})
	if err == nil {
		t.Fatal("expected 400 upstream error")
	}
	diagnostics.Finalize(inReq.Context(), false, 400, "OTHER", "bad_request", 1, false)
	entry, ok := diag.Failure(400, nil)
	if !ok {
		t.Fatal("expected diagnostic failure entry")
	}
	if wireLen <= 0 || wireLen >= int64(len(largeJSON)) {
		t.Fatalf("expected compressed wireLen < %d, got %d", len(largeJSON), wireLen)
	}
	for _, want := range []string{
		`"Content-Encoding":"gzip"`,
		`"content_length":` + strconv.FormatInt(wireLen, 10),
		`"temperature":0.42`,
		`"[聊天内容已脱敏]"`,
	} {
		if !strings.Contains(entry.Details, want) {
			t.Fatalf("diagnostic details missing %s:\n%s", want, entry.Details)
		}
	}
	if strings.Contains(entry.Details, "private-secret-prompt") {
		t.Fatalf("diagnostic details leaked private prompt:\n%s", entry.Details)
	}
}

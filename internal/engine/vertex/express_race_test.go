package vertex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/transport"
)

type raceOpenerFunc func(context.Context, express.Request) (*http.Response, express.Node, error)

type rotatingRaceOpener struct {
	open     raceOpenerFunc
	switches int
}

func (o *rotatingRaceOpener) Open(ctx context.Context, req express.Request) (*http.Response, express.Node, error) {
	return o.open(ctx, req)
}
func (o *rotatingRaceOpener) SwitchIfCurrent(_, _ string) error { o.switches++; return nil }

func TestExpressRaceOuterTimeoutRotatesButCancellationDoesNot(t *testing.T) {
	for _, kind := range []string{"headers", "metadata", "cancel", "incomplete", "body429"} {
		t.Run(kind, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceMode = "proxy"
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
			cfg.Express.AttemptWaitTimeoutSeconds = 1
			c := &VertexAIClient{cfg: config.StaticProvider(cfg)}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opener := &rotatingRaceOpener{}
			opener.open = func(attemptCtx context.Context, req express.Request) (*http.Response, express.Node, error) {
				node := express.Node{URI: "proxy-a", Name: "A"}
				req.OnStart(node)
				if kind == "incomplete" {
					return officialResponse(officialBody("partial", "MAX_TOKENS")), node, nil
				}
				if kind == "body429" {
					return officialResponse(`data: {"error":{"code":429,"message":"quota"}}`), node, nil
				}
				if kind == "metadata" {
					reader, writer := io.Pipe()
					go func() {
						defer writer.Close()
						_, _ = io.WriteString(writer, "data: {\"usageMetadata\":{\"totalTokenCount\":1}}\n\n")
						<-attemptCtx.Done()
					}()
					return &http.Response{StatusCode: 200, Body: reader}, node, nil
				}
				if kind == "cancel" {
					cancel()
				}
				<-attemptCtx.Done()
				return nil, express.Node{}, attemptCtx.Err()
			}
			c.expressRaceProxy = opener
			strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
			body, err := c.expressRaceBody(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, strategy)
			if err != nil {
				t.Fatal(err)
			}
			defer body.Close()
			err = c.expressRaceAttempt(ctx, "gemini-2.5-flash", body, kind != "incomplete", strategy, func(*transform.GeminiChunk, bool) bool { return true })
			want := 1
			if kind == "cancel" || kind == "body429" {
				want = 0
			}
			if err == nil || opener.switches != want {
				t.Fatalf("kind=%s err=%v switches=%d want=%d", kind, err, opener.switches, want)
			}
		})
	}
}

func (f raceOpenerFunc) Open(ctx context.Context, req express.Request) (*http.Response, express.Node, error) {
	return f(ctx, req)
}

func raceExpressClient() *VertexAIClient {
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-google-key"}}
	c := &VertexAIClient{cfg: config.StaticProvider(cfg)}
	c.expressRaceSleep = func(context.Context, time.Duration) error { return nil }
	return c
}

func TestRecordExpressThinkingDistinguishesUnspecifiedAndUnrecognized(t *testing.T) {
	defer withStats(t)()
	const reqID = "thinking-display"
	stats.StartReq(reqID, "gemini-4-argon", "", "", true)
	defer stats.StopReq(reqID)
	ctx := context.WithValue(context.Background(), RequestIDKey{}, reqID)
	include := true
	zero, automatic, budget := 0, -1, 4096
	for _, tc := range []struct {
		name       string
		generation *transform.GenerationConfig
		want       string
	}{
		{"no generation config", nil, "未指定"},
		{"no thinking config", &transform.GenerationConfig{}, "未指定"},
		{"include thoughts only", &transform.GenerationConfig{ThinkingConfig: &transform.ThinkingConfig{IncludeThoughts: &include}}, "未指定"},
		{"explicit level", &transform.GenerationConfig{ThinkingConfig: &transform.ThinkingConfig{ThinkingLevel: " high "}}, "HIGH"},
		{"zero budget", &transform.GenerationConfig{ThinkingConfig: &transform.ThinkingConfig{ThinkingBudget: &zero}}, "0 tokens"},
		{"automatic budget", &transform.GenerationConfig{ThinkingConfig: &transform.ThinkingConfig{ThinkingBudget: &automatic}}, "-1 tokens"},
		{"explicit budget", &transform.GenerationConfig{ThinkingConfig: &transform.ThinkingConfig{ThinkingBudget: &budget}}, "4096 tokens"},
		{"unrecognized level", &transform.GenerationConfig{ThinkingConfig: &transform.ThinkingConfig{ThinkingLevel: "future-level"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recordExpressThinking(ctx, tc.generation)
			if got := stats.RequestThinkingStrength(reqID); got != tc.want {
				t.Fatalf("thinking strength = %q, want %q", got, tc.want)
			}
		})
	}
}

func officialBody(text, finish string) string {
	return `{"candidates":[{"content":{"role":"model","parts":[{"text":"` + text + `"}]},"finishReason":"` + finish + `"}],"usageMetadata":{"totalTokenCount":5}}`
}
func officialResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestExpressCompleteWinnerRecordsActualExitAndWireFirstByteAfterRetry(t *testing.T) {
	defer withStats(t)()
	c := raceExpressClient()
	cfg := config.DefaultConfig()
	cfg.ExpressRaceMode = "proxy"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	c.cfg = config.StaticProvider(cfg)
	c.expressRaceSleep = func(ctx context.Context, _ time.Duration) error { return sleepCtx(ctx, 30*time.Millisecond) }
	calls := 0
	var wireAt time.Time
	c.expressRaceProxy = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls == 1 {
			return nil, express.Node{}, &express.UpstreamError{Status: 429}
		}
		node := express.Node{URI: "proxy-b", Name: "LA 2"}
		req.OnStart(node)
		time.Sleep(5 * time.Millisecond)
		wireAt = time.Now()
		req.OnFirstByte(wireAt)
		time.Sleep(20 * time.Millisecond) // Simulate JSON buffering after its first byte.
		return officialResponse(officialBody("winner", "STOP")), node, nil
	})
	timing := NewUpstreamTiming()
	ctx := WithUpstreamTiming(context.WithValue(context.Background(), RequestIDKey{}, "express-winner-display"), timing)
	stats.StartReq("express-winner-display", "test", "", "", false)
	defer stats.StopReq("express-winner-display")
	strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	_, err := RunRace(ctx, nil, c.cfg, expressRaceProxyURI, func(runCtx context.Context) (*transform.GeminiResponse, error) {
		return c.expressRaceComplete(runCtx, "gemini-2.5-flash", &transform.GeminiRequest{}, strategy)
	})
	if err != nil || calls != 2 || timing.winnerNano() != wireAt.UnixNano() {
		t.Fatal(err, calls, timing.winnerNano(), wireAt.UnixNano())
	}
	if timing.UpstreamTTFB(time.Now())-timing.AttemptTTFB() < 25*time.Millisecond {
		t.Fatal("retry wait included in per-attempt first byte")
	}
	name, uri := stats.TakeNodeInfo("express-winner-display")
	if name != "[Express] LA 2" || uri != "proxy-b" {
		t.Fatal(name, uri)
	}
	active := stats.ActiveRequests()
	if len(active) != 1 || active[0].NodeName != name {
		t.Fatal(active)
	}
}

func TestExpressRaceRetriesAndBuildsProjectGlobalRequest(t *testing.T) {
	c := raceExpressClient()
	var calls, waits int
	c.expressRaceSleep = func(_ context.Context, d time.Duration) error {
		waits++
		if d != 3*time.Second {
			t.Error("retry interval ignored")
		}
		return nil
	}
	c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if req.Path != "v1beta1/projects/test-project/locations/global/publishers/google/models/gemini-2.5-flash:streamGenerateContent" || req.Query.Get("alt") != "sse" {
			t.Error("wrong target", req.Path)
		}
		data, _ := io.ReadAll(req.Body.Section(0, req.Body.Len()))
		if !strings.Contains(string(data), "contents") || strings.Contains(string(data), "recaptchaToken") || req.Headers.Get("Authorization") != "" {
			t.Error("invalid Google payload/headers")
		}
		if calls == 1 {
			return nil, express.Node{}, &express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429}}`)}
		}
		if calls == 2 {
			return officialResponse(`data: {"error":{"code":403,"message":"blocked"}}`), express.Node{}, nil
		}
		return officialResponse("data: " + officialBody("success", "STOP") + "\n\n"), express.Node{}, nil
	})
	strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	var chunks, errs int
	for chunk := range c.expressRaceStream(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hello"}}}}}, strategy) {
		if chunk.Err != nil {
			errs++
		} else {
			chunks++
		}
	}
	if calls != 3 || waits != 2 || chunks != 1 || errs != 0 {
		t.Fatalf("calls=%d waits=%d chunks=%d errors=%d", calls, waits, chunks, errs)
	}
}

func TestExpressRaceDoesNotReplayPartialStream(t *testing.T) {
	c := raceExpressClient()
	var calls int
	c.expressRaceDirect = raceOpenerFunc(func(context.Context, express.Request) (*http.Response, express.Node, error) {
		calls++
		return officialResponse("data: " + officialBody("partial", "") + "\n\n"), express.Node{}, nil
	})
	strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	var data, failures int
	for chunk := range c.expressRaceStream(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, strategy) {
		if chunk.Err != nil {
			failures++
			if !chunk.Err.Truncated {
				t.Error("missing truncated marker")
			}
		} else {
			data++
		}
	}
	if calls != 1 || data != 1 || failures != 1 {
		t.Fatalf("calls=%d data=%d failures=%d", calls, data, failures)
	}
}

func TestExpressRaceCompleteRetriesIncompleteAndSelectsProxy(t *testing.T) {
	c := raceExpressClient()
	cfg := config.DefaultConfig()
	cfg.ExpressRaceMode = "proxy"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	c.cfg = config.StaticProvider(cfg)
	c.expressRaceDirect = raceOpenerFunc(func(context.Context, express.Request) (*http.Response, express.Node, error) {
		t.Error("direct used in proxy mode")
		return nil, express.Node{}, errors.New("wrong mode")
	})
	var calls int
	c.expressRaceProxy = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if req.Action != "generateContent" {
			t.Error("wrong complete action")
		}
		finish := "MAX_TOKENS"
		if calls > 1 {
			finish = "STOP"
		}
		return officialResponse(officialBody("answer", finish)), express.Node{}, nil
	})
	strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	response, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, strategy)
	if err != nil || response == nil || calls != 2 || c.expressRaceURI() != expressRaceProxyURI {
		t.Fatalf("calls=%d error=%v", calls, err)
	}
}

func TestExpressRaceCancellationClosesUpstreamBody(t *testing.T) {
	c := raceExpressClient()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opened := make(chan struct{})
	reader, writer := io.Pipe()
	defer writer.Close()
	c.expressRaceDirect = raceOpenerFunc(func(context.Context, express.Request) (*http.Response, express.Node, error) {
		close(opened)
		return &http.Response{StatusCode: 200, Body: reader}, express.Node{}, nil
	})
	ch := c.expressRaceStream(ctx, "gemini-2.5-flash", &transform.GeminiRequest{}, transform.SharedModelFamilyRouter().For("gemini-2.5-flash"))
	<-opened
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("unexpected output after cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("stream did not stop")
	}
}

func TestExpressRaceWinnerUsesPostWinTimeout(t *testing.T) {
	cfg := config.StaticProvider(config.AppConfig{WinnerTimeoutSeconds: 1})
	var text, failures int
	StreamParallel(context.Background(), nil, cfg, "gemini-2.5-flash", expressRaceDirectURI, func(ctx context.Context) <-chan StreamChunk {
		ch := make(chan StreamChunk, 1)
		ch <- StreamChunk{Data: decodeChunkTyped([]byte(officialBody("partial", "")))}
		return ch
	}, func(chunk StreamChunk) bool {
		if chunk.Err != nil {
			failures++
			if !chunk.Err.Truncated {
				t.Error("timeout not marked truncated")
			}
		} else {
			text++
		}
		return true
	}, nil)
	if text != 1 || failures != 1 {
		t.Fatalf("text=%d failures=%d", text, failures)
	}
}

func TestExpressRaceValidContentTimeoutIgnoresMetadataKeepalives(t *testing.T) {
	c := raceExpressClient()
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	cfg.Express.AttemptWaitTimeoutSeconds = 1
	c.cfg = config.StaticProvider(cfg)
	var calls int
	c.expressRaceDirect = raceOpenerFunc(func(ctx context.Context, _ express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls > 1 {
			return officialResponse("data: " + officialBody("success", "STOP") + "\n\n"), express.Node{}, nil
		}
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if _, err := writer.Write([]byte("data: {\"usageMetadata\":{\"totalTokenCount\":1}}\n\n")); err != nil {
						return
					}
				}
			}
		}()
		return &http.Response{StatusCode: 200, Body: reader}, express.Node{}, nil
	})
	var chunks int
	for chunk := range c.expressRaceStream(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, transform.SharedModelFamilyRouter().For("gemini-2.5-flash")) {
		if chunk.Err != nil {
			t.Error(chunk.Err)
		} else {
			chunks++
		}
	}
	if calls != 2 || chunks != 1 {
		t.Fatalf("metadata leaked or invalid attempt was kept: calls=%d chunks=%d", calls, chunks)
	}
}

func TestExpressRaceIntegratedClientStreamingAndComplete(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "complete", true: "stream"}[stream], func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
			c := NewVertexAIClient(config.StaticProvider(cfg), transport.NewNetworkClient(nil), nil)
			c.SetExpressRaceOpeners(raceOpenerFunc(func(ctx context.Context, req express.Request) (*http.Response, express.Node, error) {
				body := officialBody("official winner", "STOP")
				if stream {
					body = "data: " + body + "\n\n"
				}
				return officialResponse(body), express.Node{}, nil
			}), nil)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hello"}}}}}
			if stream {
				var got bool
				c.StreamChat(ctx, "gemini-2.5-flash", req, func(chunk StreamChunk) bool {
					if chunk.Err != nil {
						t.Error(chunk.Err)
					}
					if chunk.Data != nil && len(chunk.Data.Candidates) > 0 {
						got = true
					}
					return true
				}, nil)
				if !got {
					t.Fatal("Express did not deliver streaming chunk")
				}
			} else {
				resp, err := c.CompleteChat(ctx, "gemini-2.5-flash", req, nil)
				if err != nil || resp == nil || candidateFinishTyped(resp) != "STOP" {
					t.Fatal("Express did not deliver complete response", err)
				}
			}
		})
	}
}

func TestClientReturnsUnavailableWhenNoExpressCredentialsConfigured(t *testing.T) {
	cfg := config.DefaultConfig()
	c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
	req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hello"}}}}}

	_, completeErr := c.CompleteChat(context.Background(), "gemini-2.5-flash", req, nil)
	ve := asVertexError(completeErr)
	if ve == nil || ve.Code != http.StatusServiceUnavailable || ve.Kind != "unavailable" ||
		!strings.Contains(ve.Message, "服务端暂无可用的上游配置") ||
		strings.Contains(ve.Message, "个人项目池") || strings.Contains(ve.Message, "管理控制台") || strings.Contains(ve.Message, "->") {
		t.Fatalf("CompleteChat without credentials = %#v, want neutral 503 unavailable", completeErr)
	}

	var streamErr *VertexError
	c.StreamChat(context.Background(), "gemini-2.5-flash", req, func(chunk StreamChunk) bool {
		streamErr = chunk.Err
		return true
	}, nil)
	if streamErr == nil || streamErr.Code != http.StatusServiceUnavailable || streamErr.Kind != "unavailable" ||
		!strings.Contains(streamErr.Message, "服务端暂无可用的上游配置") ||
		strings.Contains(streamErr.Message, "个人项目池") || strings.Contains(streamErr.Message, "管理控制台") || strings.Contains(streamErr.Message, "->") {
		t.Fatalf("StreamChat without credentials = %#v, want neutral 503 unavailable", streamErr)
	}
}

func TestGlobalEndpointOnlyModelForcesGlobalLocationInPersonalAndPublicRoutes(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Express.Location = "us-central1"
	cfg.Express.Locations = []string{"us-central1", "europe-west4"}
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "personal-proj", APIKey: "personal-key"}}
	c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)

	var seenPath string
	c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		seenPath = req.Path
		imgBody := `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"image/png","data":"YWJj"}}]},"finishReason":"STOP"}]}`
		return officialResponse(imgBody), express.Node{}, nil
	}), nil)

	req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "draw"}}}}}
	if _, err := c.CompleteChat(context.Background(), "NanoBanana3", req, nil); err != nil {
		t.Fatalf("CompleteChat(NanoBanana3): %v", err)
	}
	want := "v1beta1/projects/personal-proj/locations/global/publishers/google/models/gemini-nano-banana-3:generateContent"
	if seenPath != want {
		t.Fatalf("seenPath=%q, want %q", seenPath, want)
	}
}

type quarantineRaceOpener struct {
	raceOpenerFunc
	quarantined []express.Node
}

func (o *quarantineRaceOpener) QuarantineExit(node express.Node) {
	o.quarantined = append(o.quarantined, node)
}

func TestExpressRaceIncompleteToolCallAtEOFDoesNotQuarantineExit(t *testing.T) {
	const model = "gemini-4-carbon"
	const tool = "vertex_emit_native"
	cfg := config.DefaultConfig()
	cfg.ExpressRaceMode = "proxy"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	client := &VertexAIClient{cfg: config.StaticProvider(cfg)}
	strategy := transform.SharedModelFamilyRouter().For(model)
	ctx := context.Background()
	body, err := client.expressRaceBody(ctx, model, &transform.GeminiRequest{}, strategy)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()

	node := express.Node{URI: "proxy-a", Name: "A"}
	opener := &quarantineRaceOpener{raceOpenerFunc: func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		req.OnStart(node)
		frame := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"vertex_emit_native","partialArgs":[{"jsonPath":"$.content","stringValue":"partial","willContinue":true}],"willContinue":true}}]}}]}`
		return officialResponse("data: " + frame + "\n\n"), node, nil
	}}
	client.expressRaceProxy = opener
	err = client.expressRaceAttempt(ctx, model, body, true, strategy, func(*transform.GeminiChunk, bool) bool { return true }, tool)
	if err == nil || NormalizeError(err).Code != http.StatusBadGateway || len(opener.quarantined) != 0 {
		t.Fatalf("error=%v quarantined=%v", err, opener.quarantined)
	}
}

func TestExpressRaceFinishGraceClosesOpenStreamAfterSTOPWithoutUsageMetadata(t *testing.T) {
	origGrace := expressFinishGraceTimeout
	expressFinishGraceTimeout = 40 * time.Millisecond
	defer func() { expressFinishGraceTimeout = origGrace }()

	c := raceExpressClient()
	node := express.Node{URI: "proxy-a", Name: "A"}
	strategy := transform.SharedModelFamilyRouter().For("gemini-4-argon")
	body, err := c.expressRaceBody(context.Background(), "gemini-4-argon", &transform.GeminiRequest{}, strategy)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()

	pr, pw := io.Pipe()
	c.expressRaceDirect = raceOpenerFunc(func(reqCtx context.Context, _ express.Request) (*http.Response, express.Node, error) {
		go func() {
			defer pw.Close()
			_, _ = io.WriteString(pw, "data: "+`{"candidates":[{"content":{"parts":[{"text":"final tail"}]},"finishReason":"STOP"}]}`+"\n\n")
			<-reqCtx.Done()
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: pr}, node, nil
	})

	start := time.Now()
	var text strings.Builder
	err = c.expressRaceAttempt(context.Background(), "gemini-4-argon", body, true, strategy, func(chunk *transform.GeminiChunk, _ bool) bool {
		for _, cand := range chunk.Candidates {
			if cand != nil && cand.Content != nil {
				for _, p := range cand.Content.Parts {
					text.WriteString(p.Text)
				}
			}
		}
		return true
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected clean exit after finish grace, got err=%v", err)
	}
	if text.String() != "final tail" {
		t.Fatalf("got text=%q", text.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("waited too long instead of finish grace timeout: %v", elapsed)
	}
}

func TestExpressErrNoNodesTerminatesImmediatelyWithoutRetry(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceMode = "proxy"
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "personal-proj", APIKey: "personal-key"}}
			c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
			calls := 0
			c.expressRaceSleep = func(context.Context, time.Duration) error {
				t.Fatal("ErrNoNodes must not retry or sleep")
				return nil
			}
			c.SetExpressRaceOpeners(nil, raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
				calls++
				return nil, express.Node{}, express.ErrNoNodes
			}))
			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}
			var gotErr error
			if stream {
				c.StreamChat(context.Background(), "gemini-2.5-flash", req, func(chunk StreamChunk) bool {
					if chunk.Err != nil {
						gotErr = chunk.Err
					}
					return true
				}, nil)
			} else {
				_, gotErr = c.CompleteChat(context.Background(), "gemini-2.5-flash", req, nil)
			}
			ve := asVertexError(gotErr)
			if calls != 1 || ve == nil || ve.Code != 503 || ve.Kind != "unavailable" || ve.Message != "当前无可用出口线路" || !errors.Is(ve, express.ErrNoNodes) {
				t.Fatalf("calls=%d err=%#v", calls, gotErr)
			}
		})
	}
}

func TestExpressRetryTimeoutPreservesLastUpstreamFailure(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceMode = "direct"
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "personal-secret-proj", APIKey: "sk-personal-secret"}}
			c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
			var ctxCancel context.CancelCauseFunc
			ctx, cancel := context.WithCancelCause(context.Background())
			ctxCancel = cancel
			defer cancel(nil)

			attempts := 0
			c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
				attempts++
				if attempts == 1 {
					return nil, express.Node{URI: "socks5://user:pass@10.0.0.2:1080", Name: "SecretNode-A"},
						&express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota hit on projects/personal-secret-proj with sk-personal-secret"}}`)}
				}
				return nil, express.Node{URI: "socks5://user:pass@10.0.0.3:1080", Name: "SecretNode-B"},
					&express.UpstreamError{Status: 503, Body: []byte(`{"error":{"code":503,"status":"UNAVAILABLE","message":"backend overloaded on projects/9988776655"}}`)}
			}), nil)
			c.expressRaceSleep = func(sleepCtx context.Context, _ time.Duration) error {
				if attempts >= 2 {
					ctxCancel(context.DeadlineExceeded)
					return sleepCtx.Err()
				}
				return nil
			}

			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}
			var gotErr error
			if stream {
				c.StreamChat(ctx, "gemini-2.5-flash", req, func(chunk StreamChunk) bool {
					if chunk.Err != nil {
						gotErr = chunk.Err
					}
					return true
				}, nil)
			} else {
				_, gotErr = c.CompleteChat(ctx, "gemini-2.5-flash", req, nil)
			}

			ve := asVertexError(gotErr)
			if ve == nil {
				t.Fatalf("expected *VertexError, got %v", gotErr)
			}
			if !errors.Is(ve, context.DeadlineExceeded) {
				t.Fatalf("expected DeadlineExceeded cause, got %#v", ve)
			}
			if ve.RetryCount != 2 || ve.LastUpstreamStatus != 503 {
				t.Fatalf("expected RetryCount=2 LastUpstreamStatus=503, got RetryCount=%d LastUpstreamStatus=%d", ve.RetryCount, ve.LastUpstreamStatus)
			}
			if !strings.Contains(ve.LastUpstreamError, "backend overloaded") {
				t.Fatalf("unexpected LastUpstreamError: %q", ve.LastUpstreamError)
			}
			for _, forbidden := range []string{"personal-secret-proj", "9988776655", "sk-personal-secret", "SecretNode", "socks5://", "10.0.0."} {
				if strings.Contains(ve.LastUpstreamError, forbidden) {
					t.Errorf("LastUpstreamError leaked %q: %q", forbidden, ve.LastUpstreamError)
				}
			}
			if NormalizeError(ve) != ve {
				t.Fatal("NormalizeError must preserve retry context *VertexError")
			}
		})
	}
}

func TestPersonalProjectIDRedactedWhilePublicPreserved(t *testing.T) {
	strategy := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	errBody := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad request for projects/my-proj-id and projects/123456789 with key secret-api-key","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID","metadata":{"consumer":"projects/my-proj-id","num":"projects/123456789","token":"secret-api-key"}},{"@type":"type.googleapis.com/google.rpc.Help","description":"my-proj-id"}]}}`

	t.Run("personal_redacts_project_id_and_details_list", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.ExpressRaceMode = "direct"
		cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "my-proj-id", APIKey: "secret-api-key"}}
		c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
		c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
			return nil, express.Node{}, express.ResponseFailure(400, []byte(errBody), "")
		}), nil)
		_, err := c.CompleteChat(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}, strategy)
		ve := asVertexError(err)
		if ve == nil || len(ve.DetailsList) != 2 {
			t.Fatalf("expected *VertexError with 2 details, got %#v", err)
		}
		for _, forbidden := range []string{"my-proj-id", "123456789", "secret-api-key"} {
			if strings.Contains(ve.Message, forbidden) || strings.Contains(ve.UpstreamResponse, forbidden) {
				t.Errorf("personal error leaked %q: msg=%q upstream=%q", forbidden, ve.Message, ve.UpstreamResponse)
			}
		}
		if !strings.Contains(ve.Message, "projects/[REDACTED]") {
			t.Errorf("expected projects/[REDACTED] in message, got %q", ve.Message)
		}
		detailsJSON := marshalStr(ve.DetailsList)
		for _, forbidden := range []string{"my-proj-id", "123456789", "secret-api-key"} {
			if strings.Contains(detailsJSON, forbidden) {
				t.Errorf("personal DetailsList leaked %q: %s", forbidden, detailsJSON)
			}
		}
	})

	t.Run("public_preserves_user_project_id_and_redacts_key", func(t *testing.T) {
		pool := express.NewPublicPool(express.Options{
			Direct:   true,
			Settings: func() config.ExpressSettings { return config.DefaultExpressSettings() },
		}, "")
		ctx, closePub := WithPublicAccounts(context.Background(), []PublicAccount{{ProjectID: "user-pub-proj", Key: "secret-pub-key"}}, false, pool)
		defer closePub()

		pub := PublicRaceFrom(ctx)
		pubBody := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad request for projects/user-pub-proj with secret-pub-key","details":[{"reason":"BAD","metadata":{"consumer":"projects/user-pub-proj","continuationToken":"tok-xyz","key":"secret-pub-key"}}]}}`
		ve := publicRaceError(express.RedactPublicFailure(express.ResponseFailure(400, []byte(pubBody), ""), pub.redact))
		if !strings.Contains(ve.Message, "projects/user-pub-proj") {
			t.Errorf("public error should keep user project_id, got %q", ve.Message)
		}
		if strings.Contains(ve.Message, "secret-pub-key") || strings.Contains(ve.UpstreamResponse, "secret-pub-key") || strings.Contains(ve.UpstreamResponse, "tok-xyz") {
			t.Errorf("public error leaked secret or continuationToken: %q", ve.UpstreamResponse)
		}
	})
}

func TestExpressSafetyPreservesBlockReasonMessage(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceMode = "direct"
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "proj-a", APIKey: "key-a"}}
			c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
			c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
				payload := `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT","blockReasonMessage":"Custom policy reason from upstream"}}`
				if stream {
					return officialResponse("data: " + payload + "\n\n"), express.Node{}, nil
				}
				return officialResponse(payload), express.Node{}, nil
			}), nil)
			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}
			var gotErr error
			if stream {
				c.StreamChat(context.Background(), "gemini-2.5-flash", req, func(chunk StreamChunk) bool {
					if chunk.Err != nil {
						gotErr = chunk.Err
					}
					return true
				}, nil)
			} else {
				_, gotErr = c.CompleteChat(context.Background(), "gemini-2.5-flash", req, nil)
			}
			ve := asVertexError(gotErr)
			if ve == nil || ve.Kind != "safety" || ve.Status != "PROHIBITED_CONTENT" || ve.Message != "Custom policy reason from upstream" {
				t.Fatalf("expected safety error preserving BlockReasonMessage, got %#v", gotErr)
			}
		})
	}
}

func TestSanitizeRetryErrorSummary_RedactsAllTokenPrefixesAndIPv6(t *testing.T) {
	raw := "proxyconnect tcp: dial tcp [::1]:1080: read tcp [2001:db8::1]:54321->[2001:db8::2]:443: dial tcp 2001:db8::9: " +
		"tokens AIzaSyD1234567890_abc-def ya29.a0AfH6SMC_999.xyz vxe1.payload_abc.sig123 dp1.pass_abc.sig456 " +
		"AQ.Ab8RN6L_test.999 sk-secret-999 vx1.old.888 x-goog-api-key: hdr-secret-val ?api-key=query-secret-val"
	got := sanitizeRetryErrorSummary(raw)

	for _, forbidden := range []string{
		"[::1]", "1080", "2001:db8::1", "54321", "2001:db8::2", "2001:db8::9",
		"AIzaSyD1234567890_abc-def", "ya29.a0AfH6SMC_999.xyz",
		"vxe1.payload_abc.sig123", "dp1.pass_abc.sig456",
		"AQ.Ab8RN6L_test.999", "sk-secret-999", "vx1.old.888",
		"hdr-secret-val", "query-secret-val",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("sanitizeRetryErrorSummary leaked %q in %q", forbidden, got)
		}
	}
	if !strings.Contains(got, "network connection") || !strings.Contains(got, "[REDACTED]") {
		t.Errorf("expected redacted summary markers, got %q", got)
	}

	// 端到端验证重试撞超时时 LastUpstreamError 自身不泄露 IPv6 与各类凭证前缀
	cfg := config.DefaultConfig()
	cfg.ExpressRaceMode = "direct"
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "p-secret", APIKey: "AIzaSyPersonalSecret12345"}}
	c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
		return nil, express.Node{URI: "socks5://[::1]:1080", Name: "IPv6Node"},
			errors.New("dial tcp [::1]:1080: upstream rejected ya29.oauth-secret.123 vxe1.bundle.456 dp1.pass.789 AIzaSyLeakedKey98765")
	}), nil)
	c.expressRaceSleep = func(sleepCtx context.Context, _ time.Duration) error {
		cancel(context.DeadlineExceeded)
		return sleepCtx.Err()
	}

	_, err := c.CompleteChat(ctx, "gemini-2.5-flash", &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}, nil)
	ve := asVertexError(err)
	if ve == nil || ve.RetryCount != 1 {
		t.Fatalf("expected retry timeout *VertexError, got %#v", err)
	}
	for _, forbidden := range []string{"[::1]", "1080", "ya29.", "vxe1.", "dp1.", "AIzaSy", "IPv6Node"} {
		if strings.Contains(ve.LastUpstreamError, forbidden) {
			t.Errorf("LastUpstreamError leaked %q: %q", forbidden, ve.LastUpstreamError)
		}
	}
}

func TestExpressRetryTimeoutWithDeadlineCausePreservesDetailsAndMetadata(t *testing.T) {
	errCustomMaxDuration := errors.New("custom max duration deadline reached")
	errBody := `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Quota exceeded for projects/user-pub-proj with key AIzaSySecretKey1234567890","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED","domain":"googleapis.com","metadata":{"consumer":"projects/user-pub-proj","proxy":"socks5://10.0.0.9:1080"}},{"@type":"type.googleapis.com/google.rpc.Help","links":[{"url":"https://console.cloud.google.com/apis/api/aiplatform.googleapis.com"}]}]}}`

	for _, mode := range []string{"stream", "collect", "complete"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceMode = "direct"
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "user-pub-proj", APIKey: "AIzaSySecretKey1234567890"}}
			c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)

			attempts := 0
			c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
				attempts++
				return nil, express.Node{URI: "direct", Name: "Direct"}, express.ResponseFailure(http.StatusTooManyRequests, []byte(errBody), "")
			}), nil)

			// 使用 WithDeadlineCause 注入自定义 cause（与 api 层 errGracefulMaxDuration 一致），
			// 验证流式/聚合/非流式均不会吞掉重试元数据与 DetailsList/Details。
			ctx, cancel := context.WithDeadlineCause(context.Background(), time.Now().Add(180*time.Millisecond), errCustomMaxDuration)
			defer cancel()

			c.expressRaceSleep = func(sleepCtx context.Context, _ time.Duration) error {
				if attempts >= 2 {
					<-sleepCtx.Done()
					return sleepCtx.Err()
				}
				return nil
			}

			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}
			var gotErr error
			switch mode {
			case "stream":
				c.StreamChat(ctx, "gemini-2.5-flash", req, func(chunk StreamChunk) bool {
					if chunk.Err != nil {
						gotErr = chunk.Err
					}
					return true
				}, nil)
			case "collect":
				_, _, gotErr = c.StreamChatCollect(ctx, "gemini-2.5-flash", req, nil)
			case "complete":
				_, gotErr = c.CompleteChat(ctx, "gemini-2.5-flash", req, nil)
			}

			ve := asVertexError(gotErr)
			if ve == nil {
				t.Fatalf("mode=%s: expected *VertexError, got %v", mode, gotErr)
			}
			if !errors.Is(ve, context.DeadlineExceeded) {
				t.Fatalf("mode=%s: expected DeadlineExceeded in cause chain, got %#v", mode, ve)
			}
			if !errors.Is(ve, errCustomMaxDuration) {
				t.Fatalf("mode=%s: expected custom deadline cause in cause chain, got %#v", mode, ve)
			}
			if ve.Code != http.StatusGatewayTimeout || ve.Status != "DEADLINE_EXCEEDED" || ve.Kind != "timeout" {
				t.Fatalf("mode=%s: unexpected timeout metadata: code=%d status=%q kind=%q", mode, ve.Code, ve.Status, ve.Kind)
			}
			if ve.RetryCount < 2 || ve.LastUpstreamStatus != http.StatusTooManyRequests {
				t.Fatalf("mode=%s: expected RetryCount>=2 LastUpstreamStatus=429, got RetryCount=%d LastUpstreamStatus=%d", mode, ve.RetryCount, ve.LastUpstreamStatus)
			}
			if !strings.Contains(ve.LastUpstreamError, "Quota exceeded") {
				t.Fatalf("mode=%s: unexpected LastUpstreamError: %q", mode, ve.LastUpstreamError)
			}
			if len(ve.DetailsList) != 2 || ve.Details == nil {
				t.Fatalf("mode=%s: expected DetailsList(2) and Details preserved, got list=%d details=%#v", mode, len(ve.DetailsList), ve.Details)
			}
			detailsJSON := marshalStr(ve.DetailsList)
			if !strings.Contains(detailsJSON, "RATE_LIMIT_EXCEEDED") {
				t.Fatalf("mode=%s: expected RATE_LIMIT_EXCEEDED in DetailsList, got %s", mode, detailsJSON)
			}
			if !strings.Contains(detailsJSON, "https://console.cloud.google.com/apis/api/aiplatform.googleapis.com") {
				t.Fatalf("mode=%s: expected Google help link preserved in DetailsList, got %s", mode, detailsJSON)
			}
			for _, forbidden := range []string{"AIzaSySecretKey1234567890", "socks5://10.0.0.9:1080", "user-pub-proj"} {
				if strings.Contains(ve.LastUpstreamError, forbidden) || strings.Contains(detailsJSON, forbidden) {
					t.Errorf("mode=%s: personal retry error leaked %q: err=%q details=%s", mode, forbidden, ve.LastUpstreamError, detailsJSON)
				}
			}
		})
	}
}

package vertex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

func encodeTestSpoolJSON(t *testing.T, v any) *spool.Buffer {
	t.Helper()
	b := spool.New()
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		_ = b.Close()
		t.Fatal(err)
	}
	return b
}

func TestExpressContinuationLogsLatestCheckpointOnRejectedResume(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	client := raceExpressClient()
	original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"hello"}})
	defer original.Close()
	tokens := []string{"checkpoint-secret-first", "checkpoint-secret-latest"}
	node := express.Node{URI: "proxy-a", Name: "A"}
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls == 1 {
			frames := `{"candidates":[{"content":{"parts":[{"text":"hello"}]},"continuationToken":"` + tokens[0] + `"}]}` + "\n" +
				`{"candidates":[{"continuationToken":"` + tokens[1] + `"}]}` + "\n" +
				`{"candidates":[{"continuationToken":"incomplete-secret`
			return officialResponse(frames), node, nil
		}
		var sent map[string]any
		if err := json.NewDecoder(req.Body.Section(0, req.Body.Len())).Decode(&sent); err != nil {
			t.Fatal(err)
		}
		if sent["continuationToken"] != tokens[1] {
			t.Fatalf("resume did not use latest complete checkpoint")
		}
		return nil, node, &express.UpstreamError{Status: 400, Body: []byte(`{"error":{"code":400,"message":"Request contains an invalid argument."}}`)}
	})
	err := client.expressRaceAttempt(context.Background(), "gemini-4-carbon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-carbon"), func(*transform.GeminiChunk, bool) bool { return true })
	if err == nil || calls != 2 {
		t.Fatalf("calls=%d err=%v, want terminal resume rejection", calls, err)
	}
	for _, expected := range []string{
		"checkpoint_seen=true checkpoint_seq=1 token_sha256=" + continuationTokenDigest(tokens[0]),
		"checkpoint_seen=true checkpoint_seq=2 token_sha256=" + continuationTokenDigest(tokens[1]),
		"ended=true", "checkpoints=2 had_checkpoint=true", "resuming=true",
		"source_segment=0 checkpoints=2 checkpoint_seq=2 checkpoint_age_ms=",
		"latest_token_sha256=" + continuationTokenDigest(tokens[1]),
		"sending=true source_segment=0 checkpoint_seq=2 checkpoint_age_ms=",
		"sent_token_sha256=" + continuationTokenDigest(tokens[1]),
	} {
		if !strings.Contains(logs.String(), expected) {
			t.Errorf("missing continuation observation %q", expected)
		}
	}
	for _, secret := range append(tokens, "incomplete-secret") {
		if strings.Contains(logs.String(), secret) {
			t.Error("continuation logs leaked token")
		}
	}
}

func TestExtractContinuationToken(t *testing.T) {
	tests := []struct {
		name, frame, want string
	}{
		{"candidate camelCase", `{"candidates":[{"finishReason":"CONTINUATION","continuationToken":"opaque"}]}`, "opaque"},
		{"candidate snake_case", `{"candidates":[{"continuation_token":"opaque"}]}`, "opaque"},
		{"top level fallback", `{"continuationToken":"opaque"}`, "opaque"},
		{"top level snake_case", `{"continuation_token":"opaque"}`, "opaque"},
		{"missing token", `{"candidates":[{"finishReason":"CONTINUATION"}]}`, ""},
		{"invalid token values", `{"candidates":[{"continuationToken":null},{"continuationToken":""},{"continuationToken":123}]}`, ""},
		{"tool args ignored", `{"candidates":[{"content":{"parts":[{"functionCall":{"args":{"continuationToken":"not a checkpoint"}}}]}}]}`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractContinuationToken([]byte(tc.frame)); got != tc.want {
				t.Fatalf("extractContinuationToken() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExpressCanResumeUsesSentinelAndErrors(t *testing.T) {
	readErr := NewNetworkError(errors.Join(ErrStreamRead, io.ErrUnexpectedEOF))
	if !expressCanResume(true, "", readErr) {
		t.Fatal("stream ErrStreamRead should be resumable")
	}
	if expressCanResume(false, "", readErr) {
		t.Fatal("unary read error without CONTINUATION must not resume")
	}
	if !expressCanResume(false, "CONTINUATION", nil) {
		t.Fatal("unary CONTINUATION boundary should resume")
	}
	if !expressCanResume(true, "", express.ErrIdleTimeout) {
		t.Fatal("stream ErrIdleTimeout should resume")
	}
	if !expressCanResume(true, "", NewUnavailableError("503", nil)) {
		t.Fatal("stream 503 should resume")
	}
	if expressCanResume(true, "STOP", nil) || expressCanResume(true, "MAX_TOKENS", nil) {
		t.Fatal("terminal finish reasons must not resume")
	}
}

type failingReader struct {
	data []byte
	err  error
	read bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.read && len(r.data) > 0 {
		r.read = true
		n := copy(p, r.data)
		return n, nil
	}
	return 0, r.err
}

func (r *failingReader) Close() error { return nil }

func TestExpressContinuationDoesNotProactivelyCutHealthyStream(t *testing.T) {
	client := raceExpressClient()
	original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"hello"}})
	defer original.Close()
	node := express.Node{URI: "proxy-a", Name: "A"}
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if !strings.HasPrefix(req.Path, "v1beta1/") {
			t.Fatalf("expected v1beta1 path, got %q", req.Path)
		}
		stream := strings.Join([]string{
			`{"candidates":[{"content":{"parts":[{"text":"part1"}]},"continuationToken":"cp-1"}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"-part2"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`,
		}, "\n")
		return officialResponse(stream), node, nil
	})
	timing := NewUpstreamTiming()
	ctx := WithUpstreamTiming(context.Background(), timing)
	var text strings.Builder
	var segmentStarts int
	err := client.expressRaceAttempt(ctx, "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(chunk *transform.GeminiChunk, segmentStart bool) bool {
		if segmentStart {
			segmentStarts++
		}
		for _, c := range chunk.Candidates {
			if c != nil && c.Content != nil {
				for _, p := range c.Content.Parts {
					text.WriteString(p.Text)
				}
			}
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || text.String() != "part1-part2" || segmentStarts != 0 {
		t.Fatalf("calls=%d text=%q segmentStarts=%d", calls, text.String(), segmentStarts)
	}
	if strings.Contains(text.String(), "触发长解码续传") {
		t.Fatalf("unexpected continuation banner in text: %q", text.String())
	}
	if triggered, segs := timing.WinnerContinuation(); triggered || segs != 0 {
		t.Fatalf("WinnerContinuation() = (%v, %d), want (false, 0)", triggered, segs)
	}
}

func TestExpressContinuationPassiveResumeAndToolContinuity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		firstFn  func() *http.Response
		wantText string
	}{
		{
			name: "formal CONTINUATION boundary",
			firstFn: func() *http.Response {
				frame := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit_test","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"first ","willContinue":true}],"willContinue":true}}]},"finishReason":"CONTINUATION","continuationToken":"tok-1"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":40,"totalTokenCount":140}}`
				return officialResponse(frame)
			},
			wantText: "first second",
		},
		{
			name: "clean EOF after checkpoint",
			firstFn: func() *http.Response {
				frame := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit_test","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"first ","willContinue":true}],"willContinue":true}}]},"continuationToken":"tok-1"}]}`
				return officialResponse(frame)
			},
			wantText: "first second",
		},
		{
			name: "stream read error after checkpoint",
			firstFn: func() *http.Response {
				frame := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit_test","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"first ","willContinue":true}],"willContinue":true}}]},"continuationToken":"tok-1"}]}` + "\n"
				return &http.Response{StatusCode: http.StatusOK, Body: &failingReader{data: []byte(frame), err: io.ErrUnexpectedEOF}}
			},
			wantText: "first second",
		},
		{
			name: "idle timeout after checkpoint",
			firstFn: func() *http.Response {
				frame := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit_test","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"first ","willContinue":true}],"willContinue":true}}]},"continuationToken":"tok-1"}]}` + "\n"
				return &http.Response{StatusCode: http.StatusOK, Body: &failingReader{data: []byte(frame), err: express.ErrIdleTimeout}}
			},
			wantText: "first second",
		},
		{
			name: "inline 503 after checkpoint",
			firstFn: func() *http.Response {
				frame := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit_test","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"first ","willContinue":true}],"willContinue":true}}]},"continuationToken":"tok-1"}]}` + "\n" + `{"error":{"code":503,"status":"UNAVAILABLE","message":"upstream reset"}}`
				return officialResponse(frame)
			},
			wantText: "first second",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := raceExpressClient()
			original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"original"}, "tools": []string{"emit_test"}, "generationConfig": map[string]int{"maxOutputTokens": 960000}})
			defer original.Close()
			node := express.Node{URI: "proxy-a", Name: "A"}
			calls := 0
			var first express.Request
			client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
				calls++
				if calls == 1 {
					first = req
					if !strings.HasPrefix(req.Path, "v1beta1/") {
						t.Fatalf("first segment path = %q, want v1beta1/", req.Path)
					}
					return tc.firstFn(), node, nil
				}
				if calls > 2 || req.ResumeOn != node || req.Path != first.Path || req.UpstreamAPIKey != first.UpstreamAPIKey || req.ContinuationSegment != 1 {
					t.Fatalf("wrong continuation request: hop=%d resumeOn=%v path=%s seg=%d", calls, req.ResumeOn, req.Path, req.ContinuationSegment)
				}
				if len(req.RedactSecrets) != 1 || req.RedactSecrets[0] != "tok-1" {
					t.Fatalf("RedactSecrets = %v, want [tok-1]", req.RedactSecrets)
				}
				if req.AttemptWaitTimeout < 300*time.Second {
					t.Fatalf("continuation AttemptWaitTimeout = %v, want >= 300s", req.AttemptWaitTimeout)
				}
				var got, want map[string]any
				if err := json.NewDecoder(req.Body.Section(0, req.Body.Len())).Decode(&got); err != nil {
					t.Fatal(err)
				}
				if err := json.NewDecoder(original.Section(0, original.Len())).Decode(&want); err != nil {
					t.Fatal(err)
				}
				want["continuationToken"] = "tok-1"
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("continuation payload = %v, want %v", got, want)
				}
				return officialResponse(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call-1","partialArgs":[{"stringValue":"second"}],"willContinue":false}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":30,"totalTokenCount":150}}`), node, nil
			})
			timing := NewUpstreamTiming()
			ctx := WithUpstreamTiming(context.Background(), timing)
			var text strings.Builder
			var finishes []string
			var segmentStarts int
			unwrap := transform.NewForcedToolUnwrapper("emit_test", true)
			model := "gemini-4-argon"
			err := client.expressRaceAttempt(ctx, model, original, true, transform.SharedModelFamilyRouter().For(model), func(chunk *transform.GeminiChunk, segmentStart bool) bool {
				if segmentStart {
					segmentStarts++
					unwrap.BeginContinuationSegment()
				}
				unwrap.Rewrite(chunk)
				for _, candidate := range chunk.Candidates {
					if candidate.FinishReason != "" {
						finishes = append(finishes, candidate.FinishReason)
					}
					if candidate.Content != nil {
						for _, part := range candidate.Content.Parts {
							text.WriteString(part.Text)
						}
					}
				}
				return true
			}, "emit_test")
			if err != nil {
				t.Fatal(err)
			}
			if text.String() != tc.wantText || !reflect.DeepEqual(finishes, []string{"STOP"}) || calls != 2 || segmentStarts != 1 {
				t.Fatalf("calls=%d segmentStarts=%d text=%q finishes=%v", calls, segmentStarts, text.String(), finishes)
			}
			if triggered, segs := timing.WinnerContinuation(); !triggered || segs != 1 {
				t.Fatalf("WinnerContinuation() = (%v, %d), want (true, 1)", triggered, segs)
			}
		})
	}
}

func TestExpressContinuationUnaryCompleteMergesSegments(t *testing.T) {
	client := raceExpressClient()
	node := express.Node{URI: "proxy-a", Name: "A"}
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if req.Action != "generateContent" || !strings.HasPrefix(req.Path, "v1beta1/") {
			t.Fatalf("unexpected unary request: action=%s path=%s", req.Action, req.Path)
		}
		if calls == 1 {
			return officialResponse(`{"candidates":[{"content":{"role":"model","parts":[{"text":"alpha "}]},"finishReason":"CONTINUATION","continuationToken":"unary-tok-1"}],"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":20,"totalTokenCount":70}}`), node, nil
		}
		if req.ContinuationSegment != 1 {
			t.Fatalf("ContinuationSegment = %d, want 1", req.ContinuationSegment)
		}
		return officialResponse(`{"candidates":[{"content":{"role":"model","parts":[{"text":"beta"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":60,"candidatesTokenCount":15,"totalTokenCount":75}}`), node, nil
	})
	timing := NewUpstreamTiming()
	ctx := WithUpstreamTiming(context.Background(), timing)
	resp, err := client.expressRaceComplete(ctx, "gemini-4-argon", &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}, transform.SharedModelFamilyRouter().For("gemini-4-argon"))
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || candidateFinishTyped(resp) != "STOP" {
		t.Fatalf("calls=%d finish=%q", calls, candidateFinishTyped(resp))
	}
	if got := resp.Candidates[0].Content.Parts[0].Text; got != "alpha beta" {
		t.Fatalf("merged unary text = %q, want %q", got, "alpha beta")
	}
	if resp.UsageMetadata == nil || resp.UsageMetadata.PromptTokenCount != 110 || resp.UsageMetadata.CandidatesTokenCount != 35 || resp.UsageMetadata.TotalTokenCount != 145 {
		t.Fatalf("merged unary usage = %+v", resp.UsageMetadata)
	}
	if triggered, segs := timing.WinnerContinuation(); !triggered || segs != 1 {
		t.Fatalf("WinnerContinuation() = (%v, %d), want (true, 1)", triggered, segs)
	}
}

func TestExpressContinuationOpenRetriesWithExitFallback(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	cfg.ExpressRaceMode = "proxy"
	cfg.Express.RetryIntervalSeconds = 3
	client := &VertexAIClient{cfg: config.StaticProvider(cfg)}
	var delays []time.Duration
	client.expressRaceSleep = func(_ context.Context, d time.Duration) error {
		delays = append(delays, d)
		return nil
	}
	original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"hello"}})
	defer original.Close()
	nodeA := express.Node{URI: "proxy-a", Name: "A"}
	nodeB := express.Node{URI: "proxy-b", Name: "B"}
	nodeC := express.Node{URI: "proxy-c", Name: "C"}
	pool := []express.Node{nodeA, nodeB, nodeC}
	curIdx := 0
	var calls int
	var resumeTargets []string
	var switchedFrom []string
	client.expressRaceProxy = &mockRotatableOpener{
		openFn: func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
			calls++
			resumeTargets = append(resumeTargets, req.ResumeOn.URI)
			chosen := pool[curIdx]
			if req.ResumeOn.URI != "" {
				chosen = req.ResumeOn
			}
			switch calls {
			case 1:
				// Segment 0 succeeds on nodeA and emits CONTINUATION
				return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"one"}]},"finishReason":"CONTINUATION","continuationToken":"tok-fallback"}]}`), nodeA, nil
			case 2, 3, 4, 5, 6:
				// Segment 1: tries 1..3 prefer original nodeA, try 4 uses rotated nodeB (429), try 5 uses rotated nodeC (429)
				return nil, chosen, &express.UpstreamError{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`)}
			case 7:
				// Try 6 succeeds! (proves >3 retries, fixed retry_interval_seconds, and node rotation after 3rd try)
				return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"two"}]},"finishReason":"STOP"}]}`), chosen, nil
			default:
				t.Fatalf("unexpected call %d", calls)
				return nil, express.Node{}, nil
			}
		},
		switchFn: func(_ string, previous string) error {
			switchedFrom = append(switchedFrom, previous)
			if pool[curIdx].URI == previous {
				curIdx = (curIdx + 1) % len(pool)
			}
			return nil
		},
	}
	var text strings.Builder
	err := client.expressRaceAttempt(context.Background(), "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(chunk *transform.GeminiChunk, _ bool) bool {
		for _, c := range chunk.Candidates {
			if c != nil && c.Content != nil {
				for _, p := range c.Content.Parts {
					text.WriteString(p.Text)
				}
			}
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	// Segment 0: "", Segment 1 tries 1..3: "proxy-a", tries 4..6: ""
	wantResume := []string{"", "proxy-a", "proxy-a", "proxy-a", "", "", ""}
	if text.String() != "onetwo" || !reflect.DeepEqual(resumeTargets, wantResume) {
		t.Fatalf("text=%q resumeTargets=%v, want %v", text.String(), resumeTargets, wantResume)
	}
	// Rotations triggered on try 3 (from A -> B), try 4 (from B -> C), try 5 (from C -> A)
	wantSwitched := []string{"proxy-a", "proxy-b", "proxy-c"}
	if !reflect.DeepEqual(switchedFrom, wantSwitched) {
		t.Fatalf("switchedFrom=%v, want %v", switchedFrom, wantSwitched)
	}
	// All 5 retry sleeps must use fixed RetryIntervalSeconds (3s), without linear/exponential growth
	for i, d := range delays {
		if d != 3*time.Second {
			t.Fatalf("delay[%d] = %v, want fixed 3s", i, d)
		}
	}
}

type mockRotatableOpener struct {
	openFn   func(context.Context, express.Request) (*http.Response, express.Node, error)
	switchFn func(project, previous string) error
}

func (m *mockRotatableOpener) Open(ctx context.Context, req express.Request) (*http.Response, express.Node, error) {
	return m.openFn(ctx, req)
}

func (m *mockRotatableOpener) SwitchIfCurrent(project, previous string) error {
	if m.switchFn != nil {
		return m.switchFn(project, previous)
	}
	return nil
}

func TestExpressContinuationStopsOnQueueTimeout(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	cfg.Express.RetryIntervalSeconds = 1
	client := &VertexAIClient{cfg: config.StaticProvider(cfg)}
	original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"hello"}})
	defer original.Close()
	nodeA := express.Node{URI: "proxy-a", Name: "A"}
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls == 1 {
			return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"seg0"}]},"finishReason":"CONTINUATION","continuationToken":"tok-q"}]}`), nodeA, nil
		}
		return nil, nodeA, &express.UpstreamError{Status: http.StatusTooManyRequests, Body: []byte(`{"error":{"code":429,"message":"quota"}}`)}
	})
	ctx := WithExpressQueueTimeout(context.Background(), 150*time.Millisecond)
	err := client.expressRaceAttempt(ctx, "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(*transform.GeminiChunk, bool) bool { return true })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected queue timeout DeadlineExceeded, got %v", err)
	}
	if calls < 2 {
		t.Fatalf("expected continuation retry before queue timeout, got calls=%d", calls)
	}
}

func TestExpressContinuationTerminal400StopsImmediatelyAndRedactsSecret(t *testing.T) {
	client := raceExpressClient()
	node := express.Node{URI: "proxy-a", Name: "A"}
	const secretToken = "super-secret-cont-token-999"
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls == 1 {
			return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"first"}]},"finishReason":"CONTINUATION","continuationToken":"` + secretToken + `"}]}`), node, nil
		}
		body := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Invalid continuationToken ` + secretToken + ` for key test-google-key","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"continuationToken","description":"maxOutputTokens exceeded"}]}]}}`
		return nil, node, &express.UpstreamError{Status: http.StatusBadRequest, Body: []byte(body)}
	})
	var gotErr *VertexError
	for chunk := range client.expressRaceStream(context.Background(), "gemini-4-argon", &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}, transform.SharedModelFamilyRouter().For("gemini-4-argon")) {
		if chunk.Err != nil {
			gotErr = chunk.Err
		}
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (no retry on terminal 400)", calls)
	}
	if gotErr == nil || gotErr.Code != http.StatusBadRequest || !gotErr.Truncated {
		t.Fatalf("gotErr = %+v, want 400 truncated", gotErr)
	}
	if strings.Contains(gotErr.Message, secretToken) || strings.Contains(gotErr.UpstreamResponse, secretToken) || strings.Contains(gotErr.UpstreamResponse, "test-google-key") {
		t.Fatalf("secret leaked in error: msg=%q upstream=%q", gotErr.Message, gotErr.UpstreamResponse)
	}
	if !strings.Contains(gotErr.UpstreamResponse, "INVALID_ARGUMENT") || !strings.Contains(gotErr.UpstreamResponse, "maxOutputTokens exceeded") {
		t.Fatalf("diagnostic details lost: %q", gotErr.UpstreamResponse)
	}
}

func TestExpressContinuationUsageSegmentZeroMergeAndCrossSegmentSum(t *testing.T) {
	client := raceExpressClient()
	original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"hello"}})
	defer original.Close()
	node := express.Node{URI: "proxy-a", Name: "A"}
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls == 1 {
			frames := strings.Join([]string{
				`{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"trafficType":"ON_DEMAND"}}`,
				`{"candidates":[{"finishReason":"CONTINUATION","continuationToken":"tok-u1"}],"usageMetadata":{"candidatesTokenCount":40,"thoughtsTokenCount":10,"totalTokenCount":150}}`,
			}, "\n")
			return officialResponse(frames), node, nil
		}
		return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"b"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":30,"thoughtsTokenCount":5,"cachedContentTokenCount":80,"totalTokenCount":155}}`), node, nil
	})
	timing := NewUpstreamTiming()
	ctx := WithUpstreamTiming(context.Background(), timing)
	var usages []*transform.UsageMetadata
	err := client.expressRaceAttempt(ctx, "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(chunk *transform.GeminiChunk, _ bool) bool {
		if chunk.UsageMetadata != nil {
			usages = append(usages, chunk.UsageMetadata)
		}
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(usages) != 3 {
		t.Fatalf("usage frames = %d, want 3", len(usages))
	}
	// Segment 0 frame 2 must carry merged promptTokenCount from frame 1.
	if usages[1].PromptTokenCount != 100 || usages[1].CandidatesTokenCount != 40 || usages[1].ThoughtsTokenCount != 10 || usages[1].TotalTokenCount != 150 {
		t.Fatalf("segment 0 merged usage = %+v", usages[1])
	}
	// Segment 1 final usage must sum both segments and keep knownTotal == TotalTokenCount.
	final := usages[2]
	if final.PromptTokenCount != 220 || final.CandidatesTokenCount != 70 || final.ThoughtsTokenCount != 15 || final.CachedContentTokenCount != 100 || final.TotalTokenCount != 305 || final.TrafficType != "ON_DEMAND" || len(final.Raw) != 0 {
		t.Fatalf("final summed usage = %+v", final)
	}
	reported, ok := timing.WinnerUsage()
	if !ok || reported == nil || reported.TotalTokenCount != 305 || reported.PromptTokenCount != 220 {
		t.Fatalf("WinnerUsage() = (%+v, %v)", reported, ok)
	}
}

func TestExpressContinuationWinnerTimeoutRenewedAcrossSegments(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
	cfg.WinnerTimeoutSeconds = 1
	client := &VertexAIClient{cfg: config.StaticProvider(cfg)}
	client.expressRaceSleep = func(context.Context, time.Duration) error { return nil }
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
		calls++
		pr, pw := io.Pipe()
		seg := calls
		go func() {
			defer pw.Close()
			if seg == 1 {
				for range 3 {
					_, _ = io.WriteString(pw, `{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`+"\n")
					time.Sleep(400 * time.Millisecond)
				}
				_, _ = io.WriteString(pw, `{"candidates":[{"finishReason":"CONTINUATION","continuationToken":"renew-tok"}]}`+"\n")
				return
			}
			time.Sleep(400 * time.Millisecond)
			_, _ = io.WriteString(pw, `{"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}]}`+"\n")
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: pr}, express.Node{URI: "proxy-a", Name: "A"}, nil
	})
	var text strings.Builder
	var gotErr *VertexError
	client.StreamChat(context.Background(), "gemini-4-argon", &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "go"}}}}}, func(ch StreamChunk) bool {
		if ch.Err != nil {
			gotErr = ch.Err
			return false
		}
		if ch.Data != nil {
			for _, c := range ch.Data.Candidates {
				if c != nil && c.Content != nil {
					for _, p := range c.Content.Parts {
						text.WriteString(p.Text)
					}
				}
			}
		}
		return true
	}, transform.SharedModelFamilyRouter().For("gemini-4-argon"))
	if gotErr != nil || calls != 2 || text.String() != "xxxdone" {
		t.Fatalf("calls=%d text=%q err=%v", calls, text.String(), gotErr)
	}
}

func TestUpstreamTimingWinnerContinuationIsolatedToWinner(t *testing.T) {
	reqTiming := NewUpstreamTiming()
	loser := NewUpstreamTiming()
	loser.MarkFirstByte(time.Now().UnixNano())
	loser.ObserveContinuation(3)

	winner := NewUpstreamTiming()
	winner.MarkFirstByte(time.Now().UnixNano())
	reqTiming.MarkWinner(winner)
	if triggered, segs := reqTiming.WinnerContinuation(); triggered || segs != 0 {
		t.Fatalf("loser leaked continuation into winner: (%v, %d)", triggered, segs)
	}
	winner.ObserveContinuation(2)
	if triggered, segs := reqTiming.WinnerContinuation(); !triggered || segs != 2 {
		t.Fatalf("winner continuation = (%v, %d), want (true, 2)", triggered, segs)
	}
}

func TestExpressContinuationStopsOnRepeatedTokenAndUpdatesActiveStats(t *testing.T) {
	defer withStats(t)()
	client := raceExpressClient()
	original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"hello"}})
	defer original.Close()
	reqID := "cont-active-stats-test"
	stats.StartReq(reqID, "gemini-4-argon", "", "", true)
	defer stats.StopReq(reqID)
	calls := 0
	client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
		calls++
		if calls == 1 {
			return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"hello"}]},"finishReason":"CONTINUATION","continuationToken":"same-tok"}]}`), express.Node{URI: "proxy-a", Name: "A"}, nil
		}
		return officialResponse(`{"candidates":[{"finishReason":"CONTINUATION","continuationToken":"same-tok"}]}`), express.Node{URI: "proxy-a", Name: "A"}, nil
	})
	ctx := context.WithValue(context.Background(), RequestIDKey{}, reqID)
	err := client.expressRaceAttempt(ctx, "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(*transform.GeminiChunk, bool) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "previously used checkpoint") {
		t.Fatalf("expected repeated checkpoint error, got %v", err)
	}
	active := stats.ActiveRequests()
	if len(active) != 1 || !active[0].ContinuationTriggered || active[0].ContinuationSegments != 1 {
		t.Fatalf("active continuation stats = %+v", active)
	}
}

func TestScanStreamInvalidJSONDoesNotLeakContinuationToken(t *testing.T) {
	malformed := `{"candidates":[{"continuationToken":"secret-malformed-token",}]}`
	err := scanStream(context.Background(), strings.NewReader(malformed), func([]byte) (bool, error) {
		t.Fatal("malformed frame should not reach callback")
		return false, nil
	}, nil)
	if err == nil {
		t.Fatal("expected error on malformed JSON object")
	}
	msg := err.Error()
	if !strings.Contains(msg, "raw_len=") {
		t.Fatalf("expected raw_len in error, got %q", msg)
	}
	if strings.Contains(msg, "secret-malformed-token") || strings.Contains(msg, "preview=") {
		t.Fatalf("error leaked raw frame preview or token: %q", msg)
	}
}

func TestExpressContinuationMalformedFunctionCallRecovery(t *testing.T) {
	t.Run("resumes from prior checkpoint when MALFORMED_FUNCTION_CALL interrupts tool stream", func(t *testing.T) {
		var logBuf bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(prevOut)

		client := raceExpressClient()
		original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"original"}, "tools": []string{"emit_test"}})
		defer original.Close()
		secretToken := "malformed-cut-secret-tok-1"
		node := express.Node{URI: "proxy-a", Name: "A"}
		calls := 0
		client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, req express.Request) (*http.Response, express.Node, error) {
			calls++
			if calls == 1 {
				seg1 := `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"emit_test","id":"call-1","partialArgs":[{"jsonPath":"$.content","stringValue":"first ","willContinue":true}],"willContinue":true}}]},"continuationToken":"` + secretToken + `"}]}` + "\n" +
					`{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":40,"totalTokenCount":140}}`
				return officialResponse(seg1), node, nil
			}
			return officialResponse(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call-1","partialArgs":[{"stringValue":"second"}],"willContinue":false}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":30,"totalTokenCount":150}}`), node, nil
		})
		timing := NewUpstreamTiming()
		ctx := WithUpstreamTiming(context.Background(), timing)
		var argsOut strings.Builder
		var reasons []string
		err := client.expressRaceAttempt(ctx, "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(chunk *transform.GeminiChunk, _ bool) bool {
			for _, cand := range chunk.Candidates {
				if cand == nil {
					continue
				}
				if cand.FinishReason != "" {
					reasons = append(reasons, cand.FinishReason)
				}
				if cand.Content != nil {
					for _, p := range cand.Content.Parts {
						if p.FunctionCall != nil {
							if s, ok := p.FunctionCall.Args.(string); ok {
								argsOut.WriteString(s)
							}
						}
					}
				}
			}
			return true
		}, "emit_test")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calls != 2 {
			t.Fatalf("calls=%d, want 2", calls)
		}
		var parsed struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal([]byte(argsOut.String()), &parsed); err != nil || parsed.Content != "first second" {
			t.Fatalf("decoded tool args = %q (err=%v), want content=\"first second\"", argsOut.String(), err)
		}
		for _, r := range reasons {
			if r == "MALFORMED_FUNCTION_CALL" {
				t.Fatalf("unexpected leaked intermediate finishReason: %v", reasons)
			}
		}
		if len(reasons) == 0 || reasons[len(reasons)-1] != "STOP" {
			t.Fatalf("finishReasons = %v, want trailing STOP", reasons)
		}
		if triggered, segs := timing.WinnerContinuation(); !triggered || segs != 1 {
			t.Fatalf("WinnerContinuation() = (%v, %d), want (true, 1)", triggered, segs)
		}
		logs := logBuf.String()
		if !strings.Contains(logs, "checkpoint_seen=true") || !strings.Contains(logs, "resuming=true") {
			t.Fatalf("missing expected continuation observation logs: %s", logs)
		}
		if strings.Contains(logs, secretToken) {
			t.Fatalf("logs leaked checkpoint secret: %s", logs)
		}
	})

	t.Run("logs ended summary without resuming when MALFORMED_FUNCTION_CALL has no checkpoint", func(t *testing.T) {
		var logBuf bytes.Buffer
		prevOut := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(prevOut)

		client := raceExpressClient()
		original := encodeTestSpoolJSON(t, map[string]any{"contents": []string{"original"}})
		defer original.Close()
		calls := 0
		client.expressRaceDirect = raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
			calls++
			return officialResponse(`{"candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"MALFORMED_FUNCTION_CALL"}]}`), express.Node{URI: "proxy-a", Name: "A"}, nil
		})
		var reasons []string
		err := client.expressRaceAttempt(context.Background(), "gemini-4-argon", original, true, transform.SharedModelFamilyRouter().For("gemini-4-argon"), func(chunk *transform.GeminiChunk, _ bool) bool {
			for _, cand := range chunk.Candidates {
				if cand != nil && cand.FinishReason != "" {
					reasons = append(reasons, cand.FinishReason)
				}
			}
			return true
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calls != 1 || len(reasons) != 1 || reasons[0] != "MALFORMED_FUNCTION_CALL" {
			t.Fatalf("calls=%d reasons=%v", calls, reasons)
		}
		logs := logBuf.String()
		if !strings.Contains(logs, `ended=true finish_reason="MALFORMED_FUNCTION_CALL" checkpoints=0 had_checkpoint=false`) {
			t.Fatalf("missing ended diagnostic log: %s", logs)
		}
	})
}

func TestRedactContinuationErrorDetailsInPlaceRecursive(t *testing.T) {
	origDetails := map[string]any{
		"reason":            "INVALID_ARGUMENT",
		"continuationToken": "opaque-secret-value",
		"nested": map[string]any{
			"continuation_token": "snake-secret-value",
			"hint":               "failed with api-key-xyz and token-abc",
		},
		"violations": []any{
			map[string]any{"description": "bad token token-abc"},
			"raw api-key-xyz",
		},
	}
	ve := NewInvalidArgumentError("failed with token-abc and api-key-xyz", nil)
	ve.Details = origDetails

	sanitized := redactContinuationError(ve, "token-abc", "api-key-xyz")
	got := asVertexError(sanitized)
	if got == nil {
		t.Fatalf("expected *VertexError, got %T", sanitized)
	}
	if strings.Contains(got.Message, "token-abc") || strings.Contains(got.Message, "api-key-xyz") {
		t.Fatalf("message leaked secret: %q", got.Message)
	}
	if got.Details["continuationToken"] != "[REDACTED]" {
		t.Fatalf("continuationToken detail not redacted: %#v", got.Details["continuationToken"])
	}
	nested := got.Details["nested"].(map[string]any)
	if nested["continuation_token"] != "[REDACTED]" {
		t.Fatalf("nested continuation_token not redacted: %#v", nested["continuation_token"])
	}
	if strings.Contains(nested["hint"].(string), "api-key-xyz") || strings.Contains(nested["hint"].(string), "token-abc") {
		t.Fatalf("nested hint leaked secret: %q", nested["hint"])
	}
	violations := got.Details["violations"].([]any)
	if strings.Contains(violations[0].(map[string]any)["description"].(string), "token-abc") || strings.Contains(violations[1].(string), "api-key-xyz") {
		t.Fatalf("slice detail leaked secret: %#v", violations)
	}
	// Copy-on-write：不篡改原错误对象引用的 Details map。
	if origDetails["continuationToken"] != "opaque-secret-value" {
		t.Fatalf("original details map was mutated in place")
	}
}

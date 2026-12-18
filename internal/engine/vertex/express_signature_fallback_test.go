package vertex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/spool"
)

func TestSignatureFallbackRetriesAttemptTimeouts(t *testing.T) {
	newPatchedCtx := func() context.Context {
		return context.WithValue(context.Background(), expressSignatureFallbackKey{}, &signatureFallbackState{})
	}
	canceledBase := newPatchedCtx()
	canceled, cancel := context.WithCancel(canceledBase)
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		stop bool
	}{
		{"race wait", newPatchedCtx(), errCandidateRaceTimeout, false},
		{"transport wait", newPatchedCtx(), fmt.Errorf("open: %w", express.ErrAttemptWaitTimeout), false},
		{"body idle", newPatchedCtx(), NewNetworkError(express.ErrIdleTimeout), false},
		{"rate limit", newPatchedCtx(), &express.UpstreamError{Status: 429}, false},
		{"invalid request", newPatchedCtx(), &express.UpstreamError{Status: 400}, true},
		{"unauthorized", newPatchedCtx(), &express.UpstreamError{Status: 401}, true},
		{"forbidden", newPatchedCtx(), &express.UpstreamError{Status: 403}, true},
		{"first upstream gateway timeout retries", newPatchedCtx(), &express.UpstreamError{Status: 504}, false},
		{"first network failure retries", newPatchedCtx(), NewNetworkError(fmt.Errorf("connection reset")), false},
		{"infra error terminates", newPatchedCtx(), &VertexError{Code: 503, Kind: "infra", Message: "pool empty"}, true},
		{"no accounts terminates", newPatchedCtx(), errNoExpressRaceAccounts, true},
		{"public terminal 503 terminates", newPatchedCtx(), &express.PublicTerminalError{}, true},
		{"winner timeout", newPatchedCtx(), errWinnerTimeout, true},
		{"request deadline", newPatchedCtx(), context.DeadlineExceeded, true},
		{"request canceled", canceled, express.ErrAttemptWaitTimeout, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stopAfterSignatureFallback(tc.ctx, tc.err); got != tc.stop {
				t.Fatalf("stopAfterSignatureFallback(%v) = %t, want %t", tc.err, got, tc.stop)
			}
		})
	}
}

func TestSignatureFallbackRetries5xxAtMostThreeTimes(t *testing.T) {
	st := &signatureFallbackState{}
	ctx := context.WithValue(context.Background(), expressSignatureFallbackKey{}, st)

	// 429 与排队/空闲超时绝不消耗 3 次 5xx 额度
	for range 5 {
		if stopAfterSignatureFallback(ctx, &express.UpstreamError{Status: http.StatusTooManyRequests}) {
			t.Fatal("429 should never stop or consume 5xx budget")
		}
		if stopAfterSignatureFallback(ctx, errCandidateRaceTimeout) {
			t.Fatal("errCandidateRaceTimeout should never stop or consume 5xx budget")
		}
		if stopAfterSignatureFallback(ctx, express.ErrAttemptWaitTimeout) {
			t.Fatal("ErrAttemptWaitTimeout should never stop or consume 5xx budget")
		}
		if stopAfterSignatureFallback(ctx, express.ErrIdleTimeout) {
			t.Fatal("ErrIdleTimeout should never stop or consume 5xx budget")
		}
	}
	if got := st.retries5xx.Load(); got != 0 {
		t.Fatalf("exempted errors consumed 5xx budget: %d", got)
	}

	// 第 1、2、3 次 5xx/网络故障放行（stop == false）
	errs := []error{
		&express.UpstreamError{Status: http.StatusBadGateway, Body: []byte(`{"error":{"code":502,"message":"bad gateway"}}`)},
		NewNetworkError(errors.New("timeout: no recent network activity")),
		&express.UpstreamError{Status: http.StatusServiceUnavailable, Body: []byte(`{"error":{"code":503,"message":"unavailable"}}`)},
	}
	for i, err := range errs {
		if stopAfterSignatureFallback(ctx, err) {
			t.Fatalf("5xx retry #%d unexpectedly stopped", i+1)
		}
	}
	if got := st.retries5xx.Load(); got != 3 {
		t.Fatalf("retries5xx = %d, want 3", got)
	}

	// 中间再穿插 429 仍放行
	if stopAfterSignatureFallback(ctx, &express.UpstreamError{Status: http.StatusTooManyRequests}) {
		t.Fatal("429 after 3x 5xx should still continue")
	}

	// 第 4 次 5xx 立即止损返回 PublicTerminal
	term := signatureFallbackTerminal(ctx, &express.UpstreamError{Status: http.StatusBadGateway, Body: []byte(`{"error":{"code":502,"message":"fourth 502"}}`)})
	if term == nil || !term.PublicTerminal || term.Code != http.StatusBadGateway {
		t.Fatalf("expected PublicTerminal 502 on 4th 5xx failure, got %+v", term)
	}
}

func TestExplicitMissingExpressToolSignature(t *testing.T) {
	for _, tc := range []struct {
		status  int
		message string
		want    bool
	}{
		{400, "Function call is missing a thought_signature in functionCall parts.", true},
		{400, "Unable to submit request because function call `default_api:context` in the 2. content block is missing a `thought_signature`.", true},
		{400, "Missing a thought_signature in a text part.", false},
		{400, "Function call thought_signature is invalid.", false},
		{400, "Unknown name thought_signature in functionCall.", false},
		{429, "Function call is missing a thought_signature in functionCall parts.", false},
	} {
		raw, err := json.Marshal(map[string]any{"error": map[string]any{"code": tc.status, "message": tc.message}})
		if err != nil {
			t.Fatal(err)
		}
		err = &express.UpstreamError{Status: tc.status, Body: raw}
		if got := missingExpressToolSignature(err); got != tc.want {
			t.Errorf("HTTP %d, %q: got %t, want %t", tc.status, tc.message, got, tc.want)
		}
	}
	if missingExpressToolSignature(&express.UpstreamError{Status: http.StatusBadRequest, Body: []byte("Function call is missing a thought_signature")}) {
		t.Fatal("an unstructured 400 does not identify a Google validation error")
	}
}

func TestPatchExpressToolSignaturesOnlyCurrentTurnParallelHeads(t *testing.T) {
	body := spool.NewLimited(1 << 20)
	defer body.Close()
	_, _ = body.Write([]byte(`{
		"unknownInput":{"retained":true},
		"contents":[
			{"role":"user","parts":[{"text":"previous turn"}]},
			{"role":"model","parts":[{"functionCall":{"name":"old"}}]},
			{"role":"user","parts":[{"functionResponse":{"name":"old"}}]},
			{"role":"user","parts":[{"text":"active turn"}]},
			{"role":"model","parts":[
				{"text":"keep the thought","thought":true,"thoughtSignature":"keep-thinking"},
				{"functionCall":{"name":"first","id":"id-first","args":{"value":"<keep>"}},"futurePartField":23},
				{"functionCall":{"name":"sibling"}}
			]},
			{"role":"user","parts":[{"functionResponse":{"name":"first"}},{"functionResponse":{"name":"sibling"}}]},
			{"role":"model","parts":[{"functionCall":{"name":"signed"},"thoughtSignature":"real"},{"functionCall":{"name":"second-sibling"}}]},
			{"role":"tool","parts":[{"functionResponse":{"name":"signed"}},{"functionResponse":{"name":"second-sibling"}}]},
			{"role":"model","parts":[{"function_call":{"name":"last"},"thought_signature":""}]},
			{"role":"user","parts":[{"function_response":{"name":"last"}}]}
		]
	}`))
	patched, count, err := patchExpressToolSignatures(body, "")
	if err != nil || count != 2 || patched == nil {
		t.Fatalf("expected two patched marks, got %d, %v", count, err)
	}
	defer patched.Close()
	var got struct {
		UnknownInput map[string]bool `json:"unknownInput"`
		Contents     []struct {
			Parts []map[string]any
		}
	}
	if err = json.NewDecoder(patched.Section(0, patched.Len())).Decode(&got); err != nil {
		t.Fatal(err)
	}
	head := got.Contents[4].Parts[1]
	call := head["functionCall"].(map[string]any)
	if !got.UnknownInput["retained"] || head["futurePartField"] != float64(23) ||
		call["id"] != "id-first" || call["args"].(map[string]any)["value"] != "<keep>" ||
		head["thoughtSignature"] != transform.SkipThoughtSentinel ||
		got.Contents[4].Parts[2]["thoughtSignature"] != nil ||
		got.Contents[4].Parts[0]["thoughtSignature"] != "keep-thinking" ||
		got.Contents[1].Parts[0]["thoughtSignature"] != nil ||
		got.Contents[6].Parts[0]["thoughtSignature"] != "real" ||
		got.Contents[6].Parts[1]["thoughtSignature"] != nil ||
		got.Contents[8].Parts[0]["thought_signature"] != transform.SkipThoughtSentinel {
		t.Fatalf("unexpected patched payload: %+v", got)
	}
	if next, count, err := patchExpressToolSignatures(patched, ""); next != nil || count != 0 || err != nil {
		t.Fatalf("repatch unexpectedly modified %d calls: %v", count, err)
	}
}

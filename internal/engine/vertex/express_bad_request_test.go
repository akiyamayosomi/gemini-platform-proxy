package vertex

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestExpressBadRequestEndsWithOriginalDetailsEvenWithoutTerminalWrapper(t *testing.T) {
	const raw = `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Unknown name fixture_field","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"fixture_field","description":"fixture explanation"}]}]}}`
	for _, stream := range []bool{false, true} {
		for _, typed := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/typed=%t", stream, typed), func(t *testing.T) {
				cfg := config.DefaultConfig()
				cfg.ExpressRaceMode = "proxy"
				cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "fixture-project", APIKey: "fixture-key"}}
				c := &VertexAIClient{cfg: config.StaticProvider(cfg)}
				calls, sleeps := 0, 0
				c.expressRaceProxy = raceOpenerFunc(func(context.Context, express.Request) (*http.Response, express.Node, error) {
					calls++
					if typed {
						return nil, express.Node{}, parseErrorResponse(raw)
					}
					return nil, express.Node{}, &express.UpstreamError{Status: 400, Body: []byte(raw)}
				})
				c.expressRaceSleep = func(context.Context, time.Duration) error {
					sleeps++
					return fmt.Errorf("unexpected retry")
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				strategy := transform.SharedModelFamilyRouter().For("gemini-4-argon")
				var result error
				if stream {
					for chunk := range c.expressRaceStream(ctx, "gemini-4-argon", &transform.GeminiRequest{}, strategy) {
						result = chunk.Err
					}
				} else {
					_, result = c.expressRaceComplete(ctx, "gemini-4-argon", &transform.GeminiRequest{}, strategy)
				}
				ve := asVertexError(result)
				wantRaw := raw
				if typed {
					wantRaw = parseErrorResponse(raw).UpstreamResponse
				}
				if calls != 1 || sleeps != 0 || ve == nil || !ve.PublicTerminal || ve.Code != 400 || ve.Message != "Unknown name fixture_field" || ve.UpstreamResponse != wantRaw {
					t.Fatalf("calls=%d sleeps=%d error=%+v", calls, sleeps, ve)
				}
			})
		}
	}
}

func TestExpressBadRequestFallbackKeepsExistingRetryClasses(t *testing.T) {
	for _, err := range []error{
		&express.UpstreamError{Status: 400, Body: []byte(`{"error":{"code":400,"message":"User location is not supported for the API use."}}`)},
		parseErrorResponse(`{"error":{"code":400,"message":"User location is not supported for the API use."}}`),
		NewRateLimitError("quota", 0, nil),
		NewUnavailableError("unavailable", nil),
		newToolTransportError(fmt.Errorf("fixture tool stream failure")),
	} {
		if terminal := expressRaceTerminalError(err); terminal != nil {
			t.Fatalf("existing retry became terminal: %+v", terminal)
		}
	}
}

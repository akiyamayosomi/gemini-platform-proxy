package vertex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestExpressSafetyEndsRequestWithoutRetryOrExitRotation(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		for _, blocked := range []string{
			`{"candidates":[{"finishReason":"SAFETY"}]}`,
			`{"promptFeedback":{"blockReason":"SAFETY","blockReasonMessage":"blocked"}}`,
		} {
			t.Run(fmt.Sprintf("stream=%t/%s", streaming, blocked), func(t *testing.T) {
				cfg := config.DefaultConfig()
				cfg.ExpressRaceMode = "proxy"
				cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "project-a", APIKey: "key-a"}, {ID: "b", ProjectID: "project-b", APIKey: "key-b"}}
				c := &VertexAIClient{cfg: config.StaticProvider(cfg)}
				calls, sleeps := 0, 0
				opener := &rotatingRaceOpener{open: func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
					calls++
					node := express.Node{URI: "proxy-a", Name: "A"}
					r.OnStart(node)
					if calls > 1 {
						return nil, node, errors.New("unexpected retry after safety block")
					}
					return officialResponse(blocked), node, nil
				}}
				c.expressRaceProxy = opener
				c.expressRaceSleep = func(context.Context, time.Duration) error {
					sleeps++
					return errors.New("unexpected retry wait")
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				strategy := transform.SharedModelFamilyRouter().For("gemini-4-carbon")
				var result error
				if streaming {
					for chunk := range c.expressRaceStream(ctx, "gemini-4-carbon", &transform.GeminiRequest{}, strategy) {
						if chunk.Data != nil {
							t.Error("rejected attempt emitted model output")
						}
						result = chunk.Err
					}
				} else {
					_, result = c.expressRaceComplete(ctx, "gemini-4-carbon", &transform.GeminiRequest{}, strategy)
				}
				ve := asVertexError(result)
				if ve == nil || ve.Kind != "safety" || ve.Status != "SAFETY" {
					t.Fatalf("expected terminal SAFETY, got %v", result)
				}
				if calls != 1 || sleeps != 0 || opener.switches != 0 {
					t.Fatalf("calls=%d sleeps=%d exit rotations=%d", calls, sleeps, opener.switches)
				}
			})
		}
	}
}

func TestClientSafetyEndsCompleteAndStreamImmediately(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", streaming), func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.ExpressRaceMode = "direct"
			cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "test-project", APIKey: "test-key"}}
			c := NewVertexAIClient(config.StaticProvider(cfg), nil, nil)
			var calls atomic.Int32
			c.SetExpressRaceOpeners(raceOpenerFunc(func(_ context.Context, _ express.Request) (*http.Response, express.Node, error) {
				calls.Add(1)
				return officialResponse(`{"candidates":[{"finishReason":"SAFETY"}]}`), express.Node{}, nil
			}), nil)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			req := &transform.GeminiRequest{Contents: []transform.Content{{Role: "user", Parts: []transform.Part{{Text: "hi"}}}}}
			var gotErr error
			if streaming {
				c.StreamChat(ctx, "gemini-4-carbon", req, func(chunk StreamChunk) bool {
					if chunk.Err != nil {
						gotErr = chunk.Err
					}
					return true
				}, nil)
			} else {
				_, gotErr = c.CompleteChat(ctx, "gemini-4-carbon", req, nil)
			}
			ve := asVertexError(gotErr)
			if ve == nil || ve.Kind != "safety" || ve.Status != "SAFETY" || calls.Load() != 1 {
				t.Fatalf("calls=%d err=%v, want 1 call with SAFETY", calls.Load(), gotErr)
			}
		})
	}
}

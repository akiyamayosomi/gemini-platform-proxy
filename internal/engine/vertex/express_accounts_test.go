package vertex

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/transform"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func multiAccountClient() *VertexAIClient {
	c := raceExpressClient()
	cfg := config.DefaultConfig()
	cfg.PersonalProjectRotation = config.ProjectRotationSequential
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "project-a", APIKey: "secret-a"}, {ID: "b", ProjectID: "project-b", APIKey: "secret-b"}}
	c.cfg = config.StaticProvider(cfg)
	return c
}

func TestExpressAccountsRotateEveryRetryAndNextRequest(t *testing.T) {
	c := multiAccountClient()
	var seen []string
	c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
		seen = append(seen, r.UpstreamAPIKey)
		project := "project-a"
		if r.UpstreamAPIKey == "secret-b" {
			project = "project-b"
		}
		if !strings.Contains(r.Path, "/projects/"+project+"/locations/global/") {
			t.Error("key/project mismatch", r.Path)
		}
		if len(seen) < 3 {
			return nil, express.Node{}, &express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429}}`)}
		}
		return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
	})
	s := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	for chunk := range c.expressRaceStream(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s) {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
	}
	if len(seen) != 3 || strings.Join(seen, ",") != "secret-a,secret-b,secret-a" {
		t.Fatal("retries did not rotate", seen)
	}
	if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 4 || seen[3] != "secret-b" {
		t.Fatal("cursor reset across requests", seen)
	}
}

func TestExpressAccountsConcurrentSelectionAndHotEditSnapshot(t *testing.T) {
	c := multiAccountClient()
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := map[string]int{}
	for range 512 {
		wg.Go(func() {
			a, e := c.nextExpressRaceAccount()
			if e != nil {
				t.Error(e)
				return
			}
			if a.APIKey != "secret-"+a.ID || a.ProjectID != "project-"+a.ID {
				t.Error("mismatched pair")
			}
			mu.Lock()
			counts[a.ID]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if counts["a"] != 256 || counts["b"] != 256 {
		t.Fatal(counts)
	}
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "project-a", APIKey: "secret-a"}}
	c.cfg = config.StaticProvider(cfg)
	c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
		cfg.ExpressRaceAccounts[0].APIKey = "edited-key"
		cfg.ExpressRaceAccounts[0].ProjectID = "edited-project"
		c.cfg = config.StaticProvider(cfg)
		if r.UpstreamAPIKey != "secret-a" || !strings.Contains(r.Path, "/projects/project-a/") {
			t.Error("in-flight credential changed")
		}
		return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
	})
	s := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")
	if _, e := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); e != nil {
		t.Fatal(e)
	}
	a, e := c.nextExpressRaceAccount()
	if e != nil || a.APIKey != "edited-key" || a.ProjectID != "edited-project" {
		t.Fatal("next attempt did not hot reload", a.ID, e)
	}
	cfg.ExpressRaceAccounts = nil
	c.cfg = config.StaticProvider(cfg)
	if _, e = c.nextExpressRaceAccount(); !errors.Is(e, errNoExpressRaceAccounts) {
		t.Fatal("empty custom list restored legacy key", e)
	}
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{{ID: "a", ProjectID: "a", APIKey: "key", Disabled: true}}
	c.cfg = config.StaticProvider(cfg)
	if c.expressRaceURI() != "" {
		t.Fatal("disabled account participates")
	}
}

func TestExpressAccountsCancelDoesNotAdvanceAndPartialDoesNotReplay(t *testing.T) {
	c := multiAccountClient()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.expressRaceDirect = raceOpenerFunc(func(context.Context, express.Request) (*http.Response, express.Node, error) {
		t.Error("canceled attempt reached transport")
		return nil, express.Node{}, context.Canceled
	})
	b, err := c.expressRaceBody(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, transform.SharedModelFamilyRouter().For("gemini-2.5-flash"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	_ = c.expressRaceAttempt(ctx, "gemini-2.5-flash", b, true, transform.SharedModelFamilyRouter().For("gemini-2.5-flash"), func(*transform.GeminiChunk, bool) bool { return true })
	if c.expressLastAccount != "" {
		t.Fatal("canceled attempt consumed a turn")
	}
	calls := 0
	c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
		calls++
		return officialResponse(officialBody("partial", "")), express.Node{}, nil
	})
	for range c.expressRaceStream(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, transform.SharedModelFamilyRouter().For("gemini-2.5-flash")) {
	}
	if calls != 1 {
		t.Fatal("partial stream replayed with another project", calls)
	}
}

func TestPersonalProjectRotationModes(t *testing.T) {
	accounts := []config.ExpressRaceAccount{
		{ID: "a", ProjectID: "project-a", APIKey: "secret-a"},
		{ID: "b", ProjectID: "project-b", APIKey: "secret-b"},
		{ID: "c", ProjectID: "project-c", APIKey: "secret-c"},
	}
	s := transform.SharedModelFamilyRouter().For("gemini-2.5-flash")

	t.Run("random_start_default", func(t *testing.T) {
		c := raceExpressClient()
		cfg := config.DefaultConfig() // 默认 random_start
		cfg.ExpressRaceAccounts = accounts
		c.cfg = config.StaticProvider(cfg)

		starts := map[string]bool{}
		keyToIdx := map[string]int{"secret-a": 0, "secret-b": 1, "secret-c": 2}
		idxToKey := []string{"secret-a", "secret-b", "secret-c"}
		for range 64 {
			var reqSeen []string
			c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
				reqSeen = append(reqSeen, r.UpstreamAPIKey)
				if len(reqSeen) < 4 {
					return nil, express.Node{}, &express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429}}`)}
				}
				return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
			})
			if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
				t.Fatal(err)
			}
			if len(reqSeen) != 4 {
				t.Fatalf("expected 4 attempts, got %v", reqSeen)
			}
			startIdx := keyToIdx[reqSeen[0]]
			starts[reqSeen[0]] = true
			for attempt := range 4 {
				want := idxToKey[(startIdx+attempt)%3]
				if reqSeen[attempt] != want {
					t.Fatalf("attempt %d got %s, want %s (seq=%v)", attempt, reqSeen[attempt], want, reqSeen)
				}
			}
		}
		if len(starts) < 2 {
			t.Fatalf("random_start did not randomize initial project across requests: %v", starts)
		}
	})

	t.Run("random_avoids_consecutive_duplicate_on_retry", func(t *testing.T) {
		c := raceExpressClient()
		cfg := config.DefaultConfig()
		cfg.PersonalProjectRotation = config.ProjectRotationRandom
		cfg.ExpressRaceAccounts = accounts[:2] // 仅 2 组时更能严格检验不连续撞同一项目
		c.cfg = config.StaticProvider(cfg)

		var reqSeen []string
		c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
			reqSeen = append(reqSeen, r.UpstreamAPIKey)
			if len(reqSeen) < 24 {
				return nil, express.Node{}, &express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429}}`)}
			}
			return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
		})
		if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
			t.Fatal(err)
		}
		for i := 1; i < len(reqSeen); i++ {
			if reqSeen[i] == reqSeen[i-1] {
				t.Fatalf("random retry picked same project consecutively at %d: %v", i, reqSeen)
			}
		}
	})

	t.Run("sequential_single_attempt_advances_across_requests", func(t *testing.T) {
		c := raceExpressClient()
		cfg := config.DefaultConfig()
		cfg.PersonalProjectRotation = config.ProjectRotationSequential
		cfg.ExpressRaceAccounts = accounts
		c.cfg = config.StaticProvider(cfg)

		var seen []string
		c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
			seen = append(seen, r.UpstreamAPIKey)
			return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
		})
		for range 5 {
			if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
				t.Fatal(err)
			}
		}
		want := "secret-a,secret-b,secret-c,secret-a,secret-b"
		if got := strings.Join(seen, ","); got != want {
			t.Fatalf("sequential single-call requests=%q, want %q", got, want)
		}
	})
}

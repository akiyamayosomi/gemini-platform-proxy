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

	t.Run("continue_advances_shared_cursor_across_retries_and_new_requests", func(t *testing.T) {
		c := raceExpressClient()
		cfg := config.DefaultConfig()
		cfg.PersonalProjectRotation = config.ProjectRotationContinue
		cfg.ExpressRaceAccounts = accounts
		c.cfg = config.StaticProvider(cfg)

		// 请求 1 首发命中 a，遇 429 重试命中 b 成功；
		// 下一新请求 2 必须紧接 b 的下一个 c 开始（区别于 sequential 会再撞 b）。
		var req1Seen []string
		c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
			req1Seen = append(req1Seen, r.UpstreamAPIKey)
			if len(req1Seen) == 1 {
				return nil, express.Node{}, &express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429}}`)}
			}
			return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
		})
		if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(req1Seen, ","); got != "secret-a,secret-b" {
			t.Fatalf("continue req1=%q, want secret-a,secret-b", got)
		}

		// 请求 2 经历 2 次 429 后在第 3 次成功：应依次使用 c -> a -> b。
		var req2Seen []string
		c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
			req2Seen = append(req2Seen, r.UpstreamAPIKey)
			if len(req2Seen) < 3 {
				return nil, express.Node{}, &express.UpstreamError{Status: 429, Body: []byte(`{"error":{"code":429}}`)}
			}
			return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
		})
		if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(req2Seen, ","); got != "secret-c,secret-a,secret-b" {
			t.Fatalf("continue req2=%q, want secret-c,secret-a,secret-b", got)
		}

		// 请求 3 单次成功：必须从 b 的下一个 c 开始。
		var req3Seen []string
		c.expressRaceDirect = raceOpenerFunc(func(_ context.Context, r express.Request) (*http.Response, express.Node, error) {
			req3Seen = append(req3Seen, r.UpstreamAPIKey)
			return officialResponse(officialBody("ok", "STOP")), express.Node{}, nil
		})
		if _, err := c.expressRaceComplete(context.Background(), "gemini-2.5-flash", &transform.GeminiRequest{}, s); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(req3Seen, ","); got != "secret-c" {
			t.Fatalf("continue req3=%q, want secret-c", got)
		}
	})

	t.Run("continue_concurrent_requests_distribute_without_race_or_first_key_stampede", func(t *testing.T) {
		c := raceExpressClient()
		cfg := config.DefaultConfig()
		cfg.PersonalProjectRotation = config.ProjectRotationContinue
		cfg.ExpressRaceAccounts = accounts
		c.cfg = config.StaticProvider(cfg)

		var wg sync.WaitGroup
		var mu sync.Mutex
		counts := map[string]int{}
		for range 300 {
			wg.Go(func() {
				ctx := c.withPersonalAccountRotation(context.Background())
				a1, err := c.selectExpressRaceAccount(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				a2, err := c.selectExpressRaceAccount(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				counts[a1.ID]++
				counts[a2.ID]++
				mu.Unlock()
			})
		}
		wg.Wait()
		if counts["a"] != 200 || counts["b"] != 200 || counts["c"] != 200 {
			t.Fatalf("continue concurrent distribution uneven: %v", counts)
		}
	})

	t.Run("continue_dynamic_account_disable_add_and_single_boundary", func(t *testing.T) {
		c := raceExpressClient()
		cfg := config.DefaultConfig()
		cfg.PersonalProjectRotation = config.ProjectRotationContinue
		cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{
			{ID: "a", ProjectID: "project-a", APIKey: "secret-a"},
			{ID: "b", ProjectID: "project-b", APIKey: "secret-b"},
			{ID: "c", ProjectID: "project-c", APIKey: "secret-c"},
		}
		c.cfg = config.StaticProvider(cfg)

		// 依次消耗 a -> b
		a1, err := c.nextExpressRaceAccount()
		if err != nil || a1.ID != "a" {
			t.Fatalf("step1 got %+v err=%v", a1, err)
		}
		a2, err := c.nextExpressRaceAccount()
		if err != nil || a2.ID != "b" {
			t.Fatalf("step2 got %+v err=%v", a2, err)
		}

		// 禁用 a（变为 [b, c]）：上次刚试了 b，下一次应选 c 而非再次撞 b
		cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{
			{ID: "a", ProjectID: "project-a", APIKey: "secret-a", Disabled: true},
			{ID: "b", ProjectID: "project-b", APIKey: "secret-b"},
			{ID: "c", ProjectID: "project-c", APIKey: "secret-c"},
		}
		c.cfg = config.StaticProvider(cfg)
		a3, err := c.nextExpressRaceAccount()
		if err != nil || a3.ID != "c" {
			t.Fatalf("after disabling a, got %+v want c (err=%v)", a3, err)
		}

		// 禁用刚用过的 c 并新增 d（变为 [b, d]）：应安全取模无越界并继续在 b/d 轮询
		cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{
			{ID: "b", ProjectID: "project-b", APIKey: "secret-b"},
			{ID: "d", ProjectID: "project-d", APIKey: "secret-d"},
		}
		c.cfg = config.StaticProvider(cfg)
		a4, err := c.nextExpressRaceAccount()
		if err != nil || (a4.ID != "b" && a4.ID != "d") {
			t.Fatalf("after disabling last account, got %+v err=%v", a4, err)
		}
		a5, err := c.nextExpressRaceAccount()
		if err != nil || a5.ID == a4.ID {
			t.Fatalf("subsequent continue call repeated %+v -> %+v (err=%v)", a4, a5, err)
		}

		// 缩减到单账号边界
		cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{
			{ID: "only", ProjectID: "project-only", APIKey: "secret-only"},
		}
		c.cfg = config.StaticProvider(cfg)
		for range 3 {
			only, err := c.nextExpressRaceAccount()
			if err != nil || only.ID != "only" {
				t.Fatalf("single account boundary failed: %+v err=%v", only, err)
			}
		}
	})
}

package vertex

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestPublicAccountsRandomStartThenSequentialRotation(t *testing.T) {
	accounts := []PublicAccount{{ProjectID: "identity-project", Key: "key-a"}, {ProjectID: "project-b", Key: "key-b"}, {ProjectID: "project-c", Key: "key-c"}}
	pool := express.NewPublicPool(express.Options{}, "")
	starts := map[int]bool{}
	for range 128 {
		ctx, closeRequest := WithPublicAccounts(context.Background(), accounts, false, pool)
		request := PublicRaceFrom(ctx)
		start := request.next
		if start < 0 || start >= len(accounts) || request.Project != accounts[0].ProjectID {
			t.Fatalf("invalid start or changed public identity: start=%d identity=%s", start, request.Project)
		}
		starts[start] = true
		for attempt := range 7 {
			account, _, _, err := request.nextAccount()
			index := (start + attempt) % len(accounts)
			if err != nil || account.ID != fmt.Sprint(index+1) || account.ProjectID != accounts[index].ProjectID || account.APIKey != accounts[index].Key {
				t.Fatalf("attempt %d did not rotate sequentially from %d: %v", attempt, start, err)
			}
		}
		closeRequest()
		if _, _, _, err := request.nextAccount(); err != context.Canceled {
			t.Fatalf("closed request reused credentials: %v", err)
		}
	}
	// A fixed first-group implementation must fail; the probability that a
	// correct three-way random choice repeats one start 128 times is negligible.
	if len(starts) < 2 {
		t.Fatal("new requests always started with the same credential group")
	}
	if accounts[0].ProjectID != "identity-project" || accounts[1].ProjectID != "project-b" {
		t.Fatal("rotation reordered the caller's credential list")
	}
}

func TestPublicAccountsCursorsAreIndependentAndSingleGroupIsStable(t *testing.T) {
	pool := express.NewPublicPool(express.Options{}, "")
	accounts := []PublicAccount{{ProjectID: "identity", Key: "key-a"}, {ProjectID: "other", Key: "key-b"}}
	a, closeA := WithPublicAccounts(context.Background(), accounts, true, pool)
	defer closeA()
	b, closeB := WithPublicAccounts(context.Background(), accounts, true, pool)
	defer closeB()
	first, second := PublicRaceFrom(a), PublicRaceFrom(b)
	secondStart := second.next
	for range 3 {
		if _, _, _, err := first.nextAccount(); err != nil {
			t.Fatal(err)
		}
	}
	if second.next != secondStart {
		t.Fatal("one request advanced another request's cursor")
	}
	single, closeSingle := WithPublicAccounts(context.Background(), accounts[:1], false, pool)
	defer closeSingle()
	for range 3 {
		account, _, _, err := PublicRaceFrom(single).nextAccount()
		if err != nil || account.ID != "1" || account.APIKey != accounts[0].Key {
			t.Fatalf("single-group rotation changed: %v", err)
		}
	}
}

func TestPublicLocationsRandomStartOrderedRotationAndRequestSnapshot(t *testing.T) {
	pool := express.NewPublicPool(express.Options{}, "")
	accounts := []PublicAccount{{ProjectID: "identity", Key: "key-a"}}
	locations := []string{"global", "us", "europe-west1"}
	starts := map[int]bool{}
	for range 64 {
		ctx, closeRequest := WithPublicAccounts(context.Background(), accounts, false, pool, locations)
		request := PublicRaceFrom(ctx)
		start := request.nextLocation
		starts[start] = true
		for attempt := range 8 {
			_, _, location, err := request.nextAccount()
			if err != nil || location != locations[(start+attempt)%len(locations)] {
				t.Fatalf("region rotation mismatch at attempt %d: %s %v", attempt, location, err)
			}
		}
		closeRequest()
	}
	if len(starts) < 2 {
		t.Fatal("all requests used a fixed location start")
	}
	a, closeA := WithPublicAccounts(context.Background(), accounts, false, pool, locations)
	defer closeA()
	b, closeB := WithPublicAccounts(context.Background(), accounts, false, pool, locations)
	defer closeB()
	first, second := PublicRaceFrom(a), PublicRaceFrom(b)
	before := second.nextLocation
	locations[0] = "changed-setting"
	for range 4 {
		_, _, location, err := first.nextAccount()
		if err != nil || location == "changed-setting" {
			t.Fatal("live region configuration changed a request snapshot")
		}
	}
	if second.nextLocation != before {
		t.Fatal("one request advanced another request's region cursor")
	}
}

func TestPublicAccountsSequentialAndRandomModes(t *testing.T) {
	pool := express.NewPublicPool(express.Options{}, "")

	t.Run("sequential_rotates_across_requests_per_user_and_within_retries", func(t *testing.T) {
		userA := []PublicAccount{
			{ProjectID: "user-a-seq-p1", Key: "key-1"},
			{ProjectID: "user-a-seq-p2", Key: "key-2"},
			{ProjectID: "user-a-seq-p3", Key: "key-3"},
		}
		userB := []PublicAccount{
			{ProjectID: "user-b-seq-p1", Key: "b-key-1"},
			{ProjectID: "user-b-seq-p2", Key: "b-key-2"},
		}
		var firstCalls []string
		for i := range 4 {
			baseCtx := WithPublicProjectRotation(context.Background(), config.ProjectRotationSequential)
			ctxA, closeA := WithPublicAccounts(baseCtx, userA, false, pool)
			acc, _, _, err := PublicRaceFrom(ctxA).nextAccount()
			if err != nil {
				t.Fatal(err)
			}
			firstCalls = append(firstCalls, acc.APIKey)
			if i == 1 {
				// 第 2 次请求（起点为 key-2）若继续重试，必须依次使用 key-3、key-1
				acc2, _, _, _ := PublicRaceFrom(ctxA).nextAccount()
				acc3, _, _, _ := PublicRaceFrom(ctxA).nextAccount()
				if acc2.APIKey != "key-3" || acc3.APIKey != "key-1" {
					t.Fatalf("sequential retry order mismatch: got %s, %s", acc2.APIKey, acc3.APIKey)
				}
				// 混入另一个用户的请求不应打乱 userA 的游标
				ctxB, closeB := WithPublicAccounts(baseCtx, userB, false, pool)
				bAcc, _, _, _ := PublicRaceFrom(ctxB).nextAccount()
				closeB()
				if bAcc.APIKey != "b-key-1" {
					t.Fatalf("userB first sequential key=%s, want b-key-1", bAcc.APIKey)
				}
			}
			closeA()
		}
		if got := strings.Join(firstCalls, ","); got != "key-1,key-2,key-3,key-1" {
			t.Fatalf("userA sequential starts=%q, want key-1,key-2,key-3,key-1", got)
		}
	})

	t.Run("random_avoids_consecutive_duplicate_on_retry", func(t *testing.T) {
		accounts := []PublicAccount{
			{ProjectID: "user-rand-p1", Key: "rand-k1"},
			{ProjectID: "user-rand-p2", Key: "rand-k2"},
		}
		starts := map[string]bool{}
		for range 32 {
			baseCtx := WithPublicProjectRotation(context.Background(), config.ProjectRotationRandom)
			ctx, closeReq := WithPublicAccounts(baseCtx, accounts, false, pool)
			race := PublicRaceFrom(ctx)
			var prev string
			for attempt := range 16 {
				acc, _, _, err := race.nextAccount()
				if err != nil {
					t.Fatal(err)
				}
				if attempt == 0 {
					starts[acc.APIKey] = true
				} else if acc.APIKey == prev {
					t.Fatalf("random mode hit consecutive duplicate %q at attempt %d", acc.APIKey, attempt)
				}
				prev = acc.APIKey
			}
			closeReq()
		}
		if len(starts) < 2 {
			t.Fatalf("random mode always picked same initial key: %v", starts)
		}
	})
}

func TestPublicAccountsContinueMode(t *testing.T) {
	pool := express.NewPublicPool(express.Options{}, "")

	t.Run("continues_from_next_after_last_attempt_across_retries_and_requests", func(t *testing.T) {
		userA := []PublicAccount{
			{ProjectID: "user-a-cont-p1", Key: "cont-k1"},
			{ProjectID: "user-a-cont-p2", Key: "cont-k2"},
			{ProjectID: "user-a-cont-p3", Key: "cont-k3"},
		}
		userB := []PublicAccount{
			{ProjectID: "user-b-cont-p1", Key: "cont-b1"},
			{ProjectID: "user-b-cont-p2", Key: "cont-b2"},
		}
		baseCtx := WithPublicProjectRotation(context.Background(), config.ProjectRotationContinue)

		// 请求 1：首发 cont-k1，429 重试 cont-k2
		ctx1, close1 := WithPublicAccounts(baseCtx, userA, false, pool)
		r1a1, _, _, err := PublicRaceFrom(ctx1).nextAccount()
		if err != nil {
			t.Fatal(err)
		}
		r1a2, _, _, err := PublicRaceFrom(ctx1).nextAccount()
		if err != nil {
			t.Fatal(err)
		}
		close1()
		if r1a1.APIKey != "cont-k1" || r1a2.APIKey != "cont-k2" {
			t.Fatalf("req1 attempts=%s,%s want cont-k1,cont-k2", r1a1.APIKey, r1a2.APIKey)
		}

		// 另一用户独立桶不打乱 userA
		ctxB, closeB := WithPublicAccounts(baseCtx, userB, false, pool)
		bAcc, _, _, err := PublicRaceFrom(ctxB).nextAccount()
		closeB()
		if err != nil || bAcc.APIKey != "cont-b1" {
			t.Fatalf("userB first continue key=%s err=%v, want cont-b1", bAcc.APIKey, err)
		}

		// 创建一个从未调用 nextAccount 的请求，不得白白消耗游标
		_, closeUnused := WithPublicAccounts(baseCtx, userA, false, pool)
		closeUnused()

		// 请求 2：首发必须紧接 cont-k2 的下一个 cont-k3，重试 cont-k1
		ctx2, close2 := WithPublicAccounts(baseCtx, userA, false, pool)
		r2a1, _, _, err := PublicRaceFrom(ctx2).nextAccount()
		if err != nil {
			t.Fatal(err)
		}
		r2a2, _, _, err := PublicRaceFrom(ctx2).nextAccount()
		if err != nil {
			t.Fatal(err)
		}
		close2()
		if r2a1.APIKey != "cont-k3" || r2a2.APIKey != "cont-k1" {
			t.Fatalf("req2 attempts=%s,%s want cont-k3,cont-k1", r2a1.APIKey, r2a2.APIKey)
		}

		// 请求 3：采用先 WithPublicAccounts 再 WithPublicProjectRotation(continue) 顺序，首发应接 cont-k2
		ctx3, close3 := WithPublicAccounts(context.Background(), userA, false, pool)
		ctx3 = WithPublicProjectRotation(ctx3, config.ProjectRotationContinue)
		r3a1, _, _, err := PublicRaceFrom(ctx3).nextAccount()
		close3()
		if err != nil || r3a1.APIKey != "cont-k2" {
			t.Fatalf("req3 late-rotation first key=%s err=%v, want cont-k2", r3a1.APIKey, err)
		}
	})

	t.Run("concurrent_requests_do_not_stampede_first_key", func(t *testing.T) {
		accounts := []PublicAccount{
			{ProjectID: "user-conc-cont-p1", Key: "ck-1"},
			{ProjectID: "user-conc-cont-p2", Key: "ck-2"},
			{ProjectID: "user-conc-cont-p3", Key: "ck-3"},
		}
		baseCtx := WithPublicProjectRotation(context.Background(), config.ProjectRotationContinue)
		var wg sync.WaitGroup
		var mu sync.Mutex
		counts := map[string]int{}
		for range 150 {
			wg.Go(func() {
				ctx, closeReq := WithPublicAccounts(baseCtx, accounts, false, pool)
				defer closeReq()
				race := PublicRaceFrom(ctx)
				for range 2 {
					acc, _, _, err := race.nextAccount()
					if err != nil {
						t.Error(err)
						return
					}
					mu.Lock()
					counts[acc.APIKey]++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if counts["ck-1"] != 100 || counts["ck-2"] != 100 || counts["ck-3"] != 100 {
			t.Fatalf("concurrent continue distribution uneven: %v", counts)
		}
	})

	t.Run("account_count_changes_safely_modulo", func(t *testing.T) {
		baseCtx := WithPublicProjectRotation(context.Background(), config.ProjectRotationContinue)
		three := []PublicAccount{
			{ProjectID: "user-resize-p1", Key: "rk-1"},
			{ProjectID: "user-resize-p2", Key: "rk-2"},
			{ProjectID: "user-resize-p3", Key: "rk-3"},
		}
		two := three[:2]
		one := three[:1]
		four := append(append([]PublicAccount(nil), three...), PublicAccount{ProjectID: "user-resize-p4", Key: "rk-4"})

		for _, group := range [][]PublicAccount{three, two, four, one, three} {
			ctx, closeReq := WithPublicAccounts(baseCtx, group, false, pool)
			race := PublicRaceFrom(ctx)
			for range len(group) + 2 {
				acc, _, _, err := race.nextAccount()
				if err != nil {
					closeReq()
					t.Fatalf("resize group len=%d failed: %v", len(group), err)
				}
				found := false
				for _, g := range group {
					if g.Key == acc.APIKey && g.ProjectID == acc.ProjectID {
						found = true
						break
					}
				}
				if !found {
					closeReq()
					t.Fatalf("selected account %+v not in active group %+v", acc, group)
				}
			}
			closeReq()
		}
	})
}

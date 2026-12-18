package vertex

import (
	"context"
	"fmt"
	"strings"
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

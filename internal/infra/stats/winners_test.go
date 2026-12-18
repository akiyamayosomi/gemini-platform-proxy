package stats

import (
	"encoding/json"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"testing"
	"time"
)

func TestWinnersTransitionCompletionReplacementAndExpiry(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	Init(store)
	defer Close()
	StartReq("winner-one", "gemini-test", "same-user", "auth", true)
	UpdateReq("winner-one", func(a *ActiveRequest) { a.UpstreamTTFBMs = 12345 })
	if len(RecentWinners()) != 0 {
		t.Fatal("upstream preview is not client output")
	}
	UpdateReq("winner-one", func(a *ActiveRequest) { a.OutputStarted = true })
	rows := RecentWinners()
	if len(rows) != 1 || rows[0].FirstMs != 12345 || rows[0].Username != "same-user" {
		t.Fatal(rows)
	}
	at := rows[0].WonAt
	UpdateReq("winner-one", func(a *ActiveRequest) { a.TTFBMs = 13000; a.Model = "gemini-actual" })
	StopReq("winner-one")
	StartReq("winner-two", "gemini-test", "same-user", "auth", true)
	defer StopReq("winner-two")
	UpdateReq("winner-two", func(a *ActiveRequest) { a.TTFBMs = 100; a.UpstreamTTFBMs = 90 })
	rows = RecentWinners()
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	found := false
	for _, w := range rows {
		if w.ReqID == "winner-one" {
			found = true
			if w.WonAt != at || w.Model != "gemini-actual" || w.FinishedAt == 0 {
				t.Fatal(w)
			}
		}
	}
	if !found {
		t.Fatal(rows)
	}
	activeMu.Lock()
	e := recentWinners["winner-one"]
	e.finishedAt = time.Now().Add(-61 * time.Second).UnixMilli()
	recentWinners["winner-one"] = e
	activeMu.Unlock()
	if len(RecentWinners()) != 1 {
		t.Fatal("expired winner retained")
	}
}

func TestLongOutputWinnerSurvivesUntilSixtySecondsAfterStop(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	Init(store)
	defer Close()
	StartReq("long-output-winner", "gemini-test", "user", "auth", true)
	UpdateReq("long-output-winner", func(a *ActiveRequest) { a.OutputStarted = true })
	activeMu.Lock()
	e := recentWinners["long-output-winner"]
	e.at = time.Now().Add(-20 * time.Minute).UnixMilli()
	recentWinners["long-output-winner"] = e
	activeMu.Unlock()
	rows := RecentWinners()
	if len(rows) != 1 || rows[0].FinishedAt != 0 {
		t.Fatal("still-outputting winner expired", rows)
	}
	StopReq("long-output-winner")
	rows = RecentWinners()
	if len(rows) != 1 || rows[0].FinishedAt == 0 {
		t.Fatal(rows)
	}
	finished := rows[0].FinishedAt
	StopReq("long-output-winner")
	if RecentWinners()[0].FinishedAt != finished {
		t.Fatal("duplicate cleanup extended retention")
	}
	activeMu.Lock()
	e = recentWinners["long-output-winner"]
	e.finishedAt = time.Now().Add(-61 * time.Second).UnixMilli()
	recentWinners["long-output-winner"] = e
	activeMu.Unlock()
	if len(RecentWinners()) != 0 {
		t.Fatal("finished winner did not expire")
	}
}

func TestAbsorbWinnersHandoverDedupAndExpiry(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err := Init(store); err != nil {
		t.Fatal(err)
	}
	defer Close()

	now := time.Now().UnixMilli()

	// 本地先登记一条真实胜者，验证 AbsorbWinners 绝不覆盖本地记录
	StartReq("local-win", "gemini-local", "alice", "k1", true)
	defer StopReq("local-win")
	UpdateReq("local-win", func(a *ActiveRequest) {
		a.UpstreamTTFBMs = 321
		a.OutputStarted = true
	})

	// 准备移交数据：1 条未过期已结束、1 条未结束输出中、1 条已过期(>60s)、1 条与本地冲突的旧快照
	incoming := []RecentWinner{
		{
			ReqID:      "peer-finished",
			Username:   "bob",
			Model:      "gemini-2.5-pro",
			FirstMs:    888,
			WonAt:      now - 20_000,
			FinishedAt: now - 10_000,
		},
		{
			ReqID:      "peer-streaming",
			Username:   "carol",
			Model:      "gemini-2.5-flash",
			FirstMs:    456,
			WonAt:      now - 5_000,
			FinishedAt: 0,
		},
		{
			ReqID:      "peer-expired",
			Username:   "dave",
			Model:      "gemini-old",
			FirstMs:    100,
			WonAt:      now - 90_000,
			FinishedAt: now - 61_000,
		},
		{
			ReqID:      "local-win",
			Username:   "evil-overwrite",
			Model:      "wrong-model",
			FirstMs:    9999,
			WonAt:      now - 1000,
			FinishedAt: now - 500,
		},
	}

	// 验证 JSON 编解码往返（peer HTTP 移交依赖小写 JSON tags）
	raw, err := json.Marshal(incoming)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded []RecentWinner
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	AbsorbWinners(decoded)

	byID := map[string]RecentWinner{}
	for _, w := range RecentWinners() {
		byID[w.ReqID] = w
	}
	if len(byID) != 3 {
		t.Fatalf("expected 3 winners (local + 2 valid peer), got %+v", byID)
	}
	if _, exists := byID["peer-expired"]; exists {
		t.Fatal("expired winner must not be absorbed")
	}
	if w := byID["local-win"]; w.Username != "alice" || w.Model != "gemini-local" || w.FinishedAt != 0 {
		t.Fatalf("local winner was overwritten: %+v", w)
	}
	if w := byID["peer-finished"]; w.Username != "bob" || w.FirstMs != 888 || w.WonAt != now-20_000 || w.FinishedAt != now-10_000 {
		t.Fatalf("peer-finished fields altered: %+v", w)
	}

	// 再次吸收：
	// 1) peer-finished 传更晚的 FinishedAt 不应覆盖/延长留榜窗口
	// 2) peer-streaming 由未结束转为已结束应正确更新并保留原 WonAt
	AbsorbWinners([]RecentWinner{
		{
			ReqID:      "peer-finished",
			Username:   "bob-changed",
			Model:      "other",
			FirstMs:    1,
			WonAt:      now,
			FinishedAt: now,
		},
		{
			ReqID:      "peer-streaming",
			Username:   "carol",
			Model:      "gemini-2.5-flash-final",
			FirstMs:    456,
			WonAt:      now - 5_000,
			FinishedAt: now - 1_000,
		},
	})

	byID = map[string]RecentWinner{}
	for _, w := range RecentWinners() {
		byID[w.ReqID] = w
	}
	if w := byID["peer-finished"]; w.Username != "bob" || w.FinishedAt != now-10_000 {
		t.Fatalf("finished absorbed winner was overwritten: %+v", w)
	}
	if w := byID["peer-streaming"]; w.Model != "gemini-2.5-flash-final" || w.WonAt != now-5_000 || w.FinishedAt != now-1_000 {
		t.Fatalf("streaming absorbed winner did not transition to finished: %+v", w)
	}

	// 超过 60 秒后，移交胜者自动过期移除
	activeMu.Lock()
	e := recentWinners["peer-finished"]
	e.finishedAt = now - 61_000
	recentWinners["peer-finished"] = e
	activeMu.Unlock()

	for _, w := range RecentWinners() {
		if w.ReqID == "peer-finished" {
			t.Fatal("absorbed winner did not expire after 60s")
		}
	}
}

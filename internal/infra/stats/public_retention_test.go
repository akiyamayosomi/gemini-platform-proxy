package stats

import (
	"context"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"testing"
	"time"
)

func TestPublicCompletionRetentionReplacementExpirationAndOutOfOrder(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	Init(store)
	defer Close()
	StartReq("retained-one", "gemini-test", "retained-user", "auth", true)
	recordPublicCompletion(db.UsageRecord{ReqID: "retained-one", UseID: "retained-user", Model: "gemini-test", Success: false, StatusCode: 499, TotalMs: 2400})
	StopReq("retained-one")
	find := func(id string) *ActiveRequest {
		for _, a := range PublicRequests() {
			if a.ReqID == id {
				return &a
			}
		}
		return nil
	}
	if a := find("retained-one"); a == nil || a.Status != "已取消" || a.FinishedAt == 0 || a.ElapsedMs != 2400 {
		t.Fatal("ended cancellation not retained", a)
	}
	StartReq("retained-two", "gemini-test", "retained-user", "auth", true)
	if find("retained-one") != nil {
		t.Fatal("new request did not replace completed row")
	}
	StartReq("retained-three", "gemini-test", "retained-user", "auth", true)
	recordPublicCompletion(db.UsageRecord{ReqID: "retained-three", UseID: "retained-user", Success: true, StatusCode: 200})
	StopReq("retained-three")
	recordPublicCompletion(db.UsageRecord{ReqID: "retained-two", UseID: "retained-user", Success: false, StatusCode: 502})
	StopReq("retained-two")
	if find("retained-three") == nil || find("retained-two") != nil {
		t.Fatal("older completion overwrote newer request")
	}
	activeMu.Lock()
	a := publicCompleted["retained-user"]
	a.FinishedAt = time.Now().Add(-time.Hour - time.Second).Unix()
	publicCompleted["retained-user"] = a
	activeMu.Unlock()
	if find("retained-three") != nil {
		t.Fatal("completed row remained after one hour")
	}
}

func TestPublicRetryHidesCanceledRequestBeforeTeardown(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	Init(store)
	defer Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	StartReq("old", "gemini-test", "same-user", "auth", true)
	defer StopReq("old")
	SetReqCancel("old", ctx, cancel)
	StartReq("parallel", "gemini-test", "same-user", "auth", true)
	defer StopReq("parallel")
	cancel()
	StartReq("retry", "gemini-test", "", "auth", true)
	defer StopReq("retry")
	UpdateReq("retry", func(a *ActiveRequest) { a.UseID = "same-user" })

	assertRows := func() {
		t.Helper()
		rows := PublicRequests()
		if len(rows) != 2 || rows[0].ReqID != "retry" || rows[1].ReqID != "parallel" {
			t.Fatalf("public rows should contain only retry and parallel: %+v", rows)
		}
	}
	assertRows()
	if len(ActiveRequests()) != 3 {
		t.Fatal("internal tracking removed a request before teardown")
	}
	recordPublicCompletion(db.UsageRecord{ReqID: "old", UseID: "same-user", StatusCode: 499})
	StopReq("old")
	assertRows()
}

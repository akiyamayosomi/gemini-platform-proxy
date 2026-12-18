package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
)

func TestProjectNicknameVerification(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.PublicService.Enabled = config.BoolPtr(true)
	cfg.PublicService.Mode = "proxy"
	cfg.Express.Enabled = true
	fx := newTestServerCustomMock(t, func(http.ResponseWriter, *http.Request) {}, nil)
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/projects/test-project/locations/global/publishers/google/models/gemini-3.5-flash-lite:generateContent" || r.Header.Get("X-Goog-Api-Key") != "test-upstream-key" {
			t.Error("probe sent to wrong project or with wrong key")
		}
		w.WriteHeader(429)
		if calls == 1 {
			_, _ = io.WriteString(w, "proxy rate limit")
		} else {
			_, _ = io.WriteString(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}`)
		}
	}))
	defer up.Close()
	pool := express.NewPublicPool(express.Options{Endpoint: up.URL, Dialer: publicTestDialer{}, Nodes: func() []express.Node {
		return []express.Node{{URI: "proxy-a"}, {URI: "proxy-b"}}
	}}, "")
	app := NewServer(ServerDeps{Cfg: config.StaticProvider(cfg), Keys: fx.keys, Stats: store, Public: pool})
	validBundle, err := sealCredentialBundle(app.mw.cfg.PublicService().PublicKey, []credentialAccount{{ProjectID: "test-project", Key: "test-upstream-key"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, nickname := range []string{"昵称", "新昵称", ""} {
		body, _ := json.Marshal(map[string]string{"bundle": validBundle, "nickname": nickname})
		req := httptest.NewRequest("POST", "/credentials", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `{"ok":true}`) || strings.Contains(rec.Body.String(), "test-upstream-key") {
			t.Fatal(rec.Code, rec.Body.String())
		}
		names, err := store.ProjectNicknames(context.Background())
		if err != nil || names["test-project"] != nickname {
			t.Fatal(names, err)
		}
	}

	// 校验空 bundle(400)、个人专属 sk- 密钥(403)、非 vxe1.(401) 与错钥加密 vxe1.(401)
	_, otherPub, _ := config.GeneratePublicServiceKeyPair()
	wrongBundle, _ := sealCredentialBundle(otherPub, []credentialAccount{{ProjectID: "test-project", Key: "test-upstream-key"}})
	for _, tc := range []struct {
		bundle string
		want   int
	}{
		{"", 400},
		{"sk-test-key", 403},
		{"vx1.eyJ2IjoxfQ", 401},
		{app.mw.cfg.PublicService().PublicKey, 401},
		{wrongBundle, 401},
	} {
		body, _ := json.Marshal(map[string]string{"bundle": tc.bundle, "nickname": "x"})
		req := httptest.NewRequest("POST", "/credentials", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("POST /credentials bundle=%q got %d, want %d (%s)", tc.bundle, rec.Code, tc.want, rec.Body.String())
		}
	}
	if calls != 4 {
		t.Fatal("unexpected number of upstream probes", calls)
	}
}

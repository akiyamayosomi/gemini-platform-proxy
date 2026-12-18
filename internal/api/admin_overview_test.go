package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/node/exitpool"
)

func TestLiveOverviewDoesNotRequireDatabase(t *testing.T) {
	adm := &AdminHandler{peer: &PeerBridge{version: "v1.0.0-test"}}
	recorder := httptest.NewRecorder()
	adm.adminGetLiveOverview(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/stats/live?monitor=1&resources=1", nil))
	if recorder.Code != http.StatusOK || recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("live memory snapshot failed: %d %s", recorder.Code, recorder.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["run"] == nil || body["active"] == nil {
		t.Fatalf("missing live sections: %s", recorder.Body.String())
	}
	if body["rt"] != nil {
		t.Fatalf("retired rt section must not appear: %s", recorder.Body.String())
	}
	var resources struct {
		Version                  string `json:"version"`
		Nodes                    int    `json:"nodes"`
		NodesEnabled             int    `json:"nodes_enabled"`
		NodesDisabled            int    `json:"nodes_disabled"`
		PersonalGatewayEnabled   bool   `json:"personal_gateway_enabled"`
		PersonalAccountsTotal    int    `json:"personal_accounts_total"`
		PersonalAccountsEnabled  int    `json:"personal_accounts_enabled"`
		PersonalAccountsDisabled int    `json:"personal_accounts_disabled"`
		PersonalAccountsActive   int    `json:"personal_accounts_active"`
	}
	if err := json.Unmarshal(body["resources"], &resources); err != nil ||
		resources.Version != "v1.0.0-test" ||
		!resources.PersonalGatewayEnabled ||
		resources.PersonalAccountsTotal != 0 ||
		resources.PersonalAccountsEnabled != 0 ||
		resources.PersonalAccountsDisabled != 0 ||
		resources.PersonalAccountsActive != 0 {
		t.Fatalf("resource fields unexpected: %s, %v", body["resources"], err)
	}

	recorder = httptest.NewRecorder()
	adm.adminGetLiveOverview(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/stats/live", nil))
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	// json.Unmarshal reuses maps, so inspect the raw response for unwanted sections.
	var compact map[string]json.RawMessage
	if err := json.Unmarshal(recorder.Body.Bytes(), &compact); err != nil {
		t.Fatal(err)
	}
	if len(compact) != 2 || compact["run"] == nil || compact["public_run"] == nil {
		t.Fatalf("summary-tab polling should only return its requested data: %s", recorder.Body.String())
	}
}

func TestResetRunPreservesHistoryAndActiveRequests(t *testing.T) {
	store, err := db.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stats.Close()
	stats.Init(store)
	defer stats.Close()
	stats.StartReq("overview-inflight", "model", "", "", true)
	defer stats.StopReq("overview-inflight")
	stats.Record(db.UsageRecord{TS: time.Now().Unix(), ReqID: "completed", Success: true, TotalTokens: 12})
	if stats.RunSnapshot().Requests != 1 {
		t.Fatal("in-memory panel must include unflushed requests")
	}
	adm := &AdminHandler{handler: handler{deps: ServerDeps{Stats: store}}}
	recorder := httptest.NewRecorder()
	adm.adminResetRun(recorder, httptest.NewRequest(http.MethodPost, "/api/admin/stats/run/reset", nil))
	if recorder.Code != http.StatusOK || stats.RunSnapshot().Requests != 0 {
		t.Fatalf("reset failed: %s", recorder.Body.String())
	}
	if len(stats.ActiveRequests()) != 1 {
		t.Fatal("reset must not cancel or remove in-flight requests")
	}
	stats.StopReq("overview-inflight")
	stats.Close() // Flush the record queued before reset.
	summary, err := store.Aggregate(0, time.Now().Unix()+1)
	if err != nil || summary.Requests != 1 || summary.TotalTokens != 12 {
		t.Fatalf("reset deleted persistent or queued history: %+v, %v", summary, err)
	}
}

func TestLiveOverviewRoutesRequireAuthAndCorrectMethods(t *testing.T) {
	useTempConfigForSessionTest(t)
	viewers := &publicViewers{}
	viewers.count("0123456789abcdef0123456789abcdef", time.Now())
	adm := &AdminHandler{viewers: viewers}
	token := issueAdminToken()
	defer dropAdminToken(token)
	for _, tc := range []struct {
		path   string
		method string
		auth   bool
		want   int
	}{
		{"/stats/live", http.MethodGet, false, http.StatusUnauthorized},
		{"/stats/run/reset", http.MethodPost, false, http.StatusUnauthorized},
		{"/stats/live", http.MethodPost, true, http.StatusMethodNotAllowed},
		{"/stats/run/reset", http.MethodGet, true, http.StatusMethodNotAllowed},
		{"/stats/live", http.MethodGet, true, http.StatusOK},
	} {
		r := httptest.NewRequest(tc.method, "/api/admin"+tc.path, nil)
		if tc.auth {
			r.AddCookie(&http.Cookie{Name: adminCookieName, Value: token})
		}
		w := httptest.NewRecorder()
		adm.handleAdminAPI(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s auth=%v: got %d, want %d", tc.method, tc.path, tc.auth, w.Code, tc.want)
		}
		hasCount := strings.Contains(w.Body.String(), `"pvp_lobby_viewers":1`)
		if hasCount != (tc.path == "/stats/live" && tc.want == http.StatusOK) {
			t.Errorf("%s %s auth=%v: unexpected viewer count visibility", tc.method, tc.path, tc.auth)
		}
	}
}

func TestLiveOverviewResourcesNodeAndPersonalAccountCounts(t *testing.T) {
	exitMgr := exitpool.NewManager(nil, nil, exitpool.Hooks{}, nil)
	exitMgr.MergeNodes([]exitpool.Node{
		{RawURI: "http://127.0.0.1:1080#n1", Name: "n1", Disabled: false},
		{RawURI: "http://127.0.0.1:1081#n2", Name: "n2", Disabled: true},
		{RawURI: "http://127.0.0.1:1082#n3", Name: "n3", Disabled: false},
	})
	cfg := config.DefaultConfig()
	cfg.ExpressRaceAccounts = []config.ExpressRaceAccount{
		{ID: "p1", ProjectID: "proj-one", APIKey: "AIzaKeyOne", Disabled: false},
		{ID: "p2", ProjectID: "proj-two", APIKey: "AIzaKeyTwo", Disabled: true},
		{ID: "p3", ProjectID: "proj-three", APIKey: "AIzaKeyThree", Disabled: false},
	}
	adm := &AdminHandler{
		handler: handler{
			cfg:  config.StaticProvider(cfg),
			deps: ServerDeps{Exit: exitMgr},
		},
		peer: &PeerBridge{version: "v4.0.0"},
	}
	rec := httptest.NewRecorder()
	adm.adminGetLiveOverview(rec, httptest.NewRequest(http.MethodGet, "/api/admin/stats/live?resources=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Resources struct {
			Nodes                    int `json:"nodes"`
			NodesEnabled             int `json:"nodes_enabled"`
			NodesDisabled            int `json:"nodes_disabled"`
			PersonalAccountsTotal    int `json:"personal_accounts_total"`
			PersonalAccountsEnabled  int `json:"personal_accounts_enabled"`
			PersonalAccountsDisabled int `json:"personal_accounts_disabled"`
			PersonalAccountsActive   int `json:"personal_accounts_active"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	r := resp.Resources
	if r.Nodes != 3 || r.NodesEnabled != 2 || r.NodesDisabled != 1 {
		t.Fatalf("node counts mismatch: %+v", r)
	}
	if r.PersonalAccountsTotal != 3 || r.PersonalAccountsEnabled != 2 || r.PersonalAccountsDisabled != 1 || r.PersonalAccountsActive != 2 {
		t.Fatalf("personal account counts mismatch: %+v", r)
	}
}

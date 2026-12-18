package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestExpressAccountsMaskedCRUDAndEmptyAllowed(t *testing.T) {
	fx := newTestServerCustomMock(t, func(w http.ResponseWriter, r *http.Request) {}, func(c *config.AppConfig) {
		c.ExpressRaceAccounts = []config.ExpressRaceAccount{{
			ID:        "legacy",
			Name:      "原有项目",
			ProjectID: "old-project",
			APIKey:    "old-secret",
		}}
	})
	resp, err := http.Get(fx.server.URL + "/api/admin/express/race-accounts")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("missing admin authentication", resp.StatusCode)
	}
	adm := &AdminHandler{handler: handler{cfg: config.GetProvider()}}
	call := func(method, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		adm.adminExpressRaceAccounts(w, httptest.NewRequest(method, "/api/admin/express/race-accounts", strings.NewReader(body)))
		return w
	}
	get := func() (string, []map[string]any) {
		t.Helper()
		w := call("GET", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "old-secret") || strings.Contains(w.Body.String(), "new-secret") {
			t.Fatal("credential echoed", w.Code)
		}
		var b map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
			t.Fatal(err)
		}
		if _, hasEnabled := b["enabled"]; hasEnabled {
			t.Fatalf("obsolete enabled flag should not be returned: %v", b)
		}
		mode, _ := b["mode"].(string)
		rawRows, _ := b["accounts"].([]any)
		rows := make([]map[string]any, 0, len(rawRows))
		for _, item := range rawRows {
			rows = append(rows, item.(map[string]any))
		}
		return mode, rows
	}
	_, rows := get()
	if len(rows) != 1 || rows[0]["id"] != "legacy" || rows[0]["api_key_configured"] != true {
		t.Fatal(rows)
	}
	w := call("PUT", `{"mode":"proxy","accounts":[{"id":"legacy","name":"old","project_id":"old-project"},{"name":"new","project_id":"new-project","api_key":"new-secret"}]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	saved := config.Load()
	if saved.ExpressRaceMode != "proxy" || len(saved.ExpressRaceAccounts) != 2 || saved.ExpressRaceAccounts[0].APIKey != "old-secret" {
		t.Fatal("legacy credential or mode not preserved")
	}
	mode, rows := get()
	if mode != "proxy" {
		t.Fatalf("mode=%q, want proxy", mode)
	}
	id := rows[1]["id"].(string)
	// 允许全部禁用保存！
	w = call("PUT", `{"accounts":[{"id":"`+id+`","project_id":"new-project","disabled":true},{"id":"legacy","project_id":"old-project","disabled":true}]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	saved = config.Load()
	if saved.ExpressRaceAccounts[0].APIKey != "new-secret" || saved.ExpressRaceAccounts[1].APIKey != "old-secret" {
		t.Fatal("blank key copied across groups")
	}
	before, _ := os.ReadFile(config.ConfigPath())
	for _, body := range []string{`{}`, `{"accounts":null}`, `{"mode":"invalid"}`, `{"accounts":[{"project_id":"bad/path","api_key":"new-secret"}]}`, `{"accounts":[{"project_id":"brand-new-project"}]}`, `{"accounts":[{"project_id":"AIzaDummyMisplacedKey12345","api_key":"new-secret"}]}`, `{"accounts":[{"project_id":"old-project","api_key":"AIza····corrupted"}]}`, `{"accounts":[{"id":"unknown","project_id":"new-project","api_key":"x"}]}`, `{"accounts":[{"id":"legacy","project_id":"old-project"},{"id":"legacy","project_id":"old-project"}]}`} {
		w = call("PUT", body)
		if w.Code != 400 {
			t.Fatal("invalid config accepted", w.Code, body)
		}
		after, _ := os.ReadFile(config.ConfigPath())
		if string(after) != string(before) {
			t.Fatal("invalid edit changed config")
		}
	}
	w = httptest.NewRecorder()
	adm.adminGetSettings(w, httptest.NewRequest("GET", "/api/admin/settings", nil))
	if strings.Contains(w.Body.String(), "new-secret") || strings.Contains(w.Body.String(), "old-secret") {
		t.Fatal("general settings leaked a key")
	}
	// 允许完全清空保存！
	if w = call("PUT", `{"accounts":[]}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if _, rows = get(); len(rows) != 0 || len(config.ExpressRaceAccounts(config.GetProvider())) != 0 {
		t.Fatal("empty custom list did not persist cleanly")
	}
	// 验证在 /api/admin/settings 保存 express_race_mode 后，race-accounts 不传 mode 或传空串 mode 均保留已有 mode！
	wSet := httptest.NewRecorder()
	adm.adminPutSettings(wSet, httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"settings":{"express_race_mode":"proxy","personal_project_rotation":"sequential"}}`)))
	if wSet.Code != http.StatusOK {
		t.Fatalf("PUT settings express_race_mode failed: %d %s", wSet.Code, wSet.Body.String())
	}
	for _, payload := range []string{
		`{"accounts":[{"name":"only-acc","project_id":"proj-keep-mode","api_key":"AIzaKeepModeKey12345"}]}`,
		`{"mode":"","accounts":[{"name":"only-acc-2","project_id":"proj-keep-mode-2","api_key":"AIzaKeepModeKey67890"}]}`,
	} {
		if w = call("PUT", payload); w.Code != http.StatusOK {
			t.Fatalf("PUT race-accounts without/empty mode failed (%d): %s", w.Code, w.Body.String())
		}
		if gotMode := config.GetProvider().ExpressRaceSettings().Mode; gotMode != "proxy" {
			t.Fatalf("express_race_mode overwritten to %q, want proxy", gotMode)
		}
	}
}

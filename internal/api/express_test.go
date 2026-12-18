package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func TestExpressSettingsSingleSourceAndHeartbeatRoundTrip(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	original := `{"port_api":2156,"custom":{"unchanged":true},"express":{"enabled":true,"api_key":"private-test-key","models":["obsolete-model"],"adjust_upstream_headers":false,"retry_interval_seconds":3,"switch_after_429":8,"attempt_timeout_seconds":180,"override_routing":true,"project_id":"obsolete","location":"us-central1"}}`
	if err := os.WriteFile(file, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GPP_CONFIG", file)
	config.InvalidateCache()
	defer config.InvalidateCache()
	adm := NewServer(ServerDeps{Cfg: config.GetProvider()}).admin
	request := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/admin/express/"+path, strings.NewReader(body))
		if auth {
			r.AddCookie(&http.Cookie{Name: adminCookieName, Value: issueAdminToken()})
		}
		w := httptest.NewRecorder()
		adm.handleAdminAPI(w, r)
		return w
	}
	if w := request("GET", "settings", "", false); w.Code != 401 {
		t.Fatal("missing admin auth")
	}
	w := request("GET", "settings", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-test-key") || strings.Contains(w.Body.String(), "carbon_attempt_wait_timeout_seconds") {
		t.Fatal("settings leaked key or retired carbon timeout", w.Body.String())
	}
	if w = request("PUT", "settings", `{"winner_timeout_seconds":0,"stream_heartbeat_seconds":9,"upstream_header_mode":"browser","retry_interval_seconds":1000001,"switch_after_429":1000002,"stream_idle_timeout_seconds":1000003,"response_idle_timeout_seconds":1000004,"attempt_wait_timeout_seconds":1000005,"location":"us-central1"}`, true); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if config.GetProvider().WinnerTimeoutSeconds() != 0 || config.GetProvider().StreamHeartbeatSeconds() != 9 {
		t.Fatal("winner or stream_heartbeat_seconds not persisted")
	}
	if w = request("GET", "settings", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"stream_heartbeat_seconds":9`) || !strings.Contains(w.Body.String(), `"upstream_header_mode":"browser"`) {
		t.Fatal("stream_heartbeat_seconds or upstream_header_mode did not round trip", w.Body.String())
	}
	if w = request("PUT", "settings", `{"stream_heartbeat_seconds":-1}`, true); w.Code != 400 {
		t.Fatal("negative stream_heartbeat_seconds accepted")
	}
	updated := config.GetProvider().ExpressSettings()
	if updated.Location != "us-central1" || updated.RetryIntervalSeconds != 1000001 || updated.SwitchAfter429 != 1000002 || updated.StreamIdleTimeoutSeconds != 1000003 || updated.ResponseIdleTimeoutSeconds != 1000004 || updated.AttemptWaitTimeoutSeconds != 1000005 {
		t.Fatal("express settings not persisted properly")
	}
	data, _ := os.ReadFile(file)
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"override_routing", "project_id", "attempt_timeout_seconds", "api_key", "models", "adjust_upstream_headers"} {
		if _, ok := got["express"].(map[string]any)[key]; ok {
			t.Fatal("obsolete express settings survived save", key)
		}
	}
	if got["port_api"] != float64(2156) || got["custom"] == nil {
		t.Fatal("unrelated config modified")
	}
	if w = request("PUT", "settings", `{"retry_interval_seconds":-1}`, true); w.Code != 400 {
		t.Fatal("negative interval accepted")
	}
	if w = request("PUT", "settings", `{"retry_interval_seconds":1.5}`, true); w.Code != 400 {
		t.Fatal("fraction accepted")
	}
	if w = request("PUT", "settings", `{"attempt_wait_timeout_seconds":0}`, true); w.Code != 400 {
		t.Fatal("zero wait timeout accepted")
	}
	if w = request("PUT", "settings", `{"locations":[" US ","global","us"]}`, true); w.Code != 200 {
		t.Fatal("location list rejected", w.Code)
	}
	locations := config.GetProvider().ExpressSettings()
	if locations.Location != "us" || len(locations.Locations) != 2 || locations.Locations[1] != "global" {
		t.Fatal("location list order or legacy primary lost", locations.Locations)
	}
	if w = request("PUT", "settings", `{"locations":["global/other"]}`, true); w.Code != 400 {
		t.Fatal("unsafe location accepted", w.Code)
	}
	if w = request("PUT", "settings", `{"location":"global"}`, true); w.Code != 200 || len(config.GetProvider().ExpressSettings().Locations) != 1 {
		t.Fatal("legacy location update did not reset rotation")
	}
	if w = request("DELETE", "status", "", true); w.Code != 405 {
		t.Fatal("method guard missing: status")
	}
}

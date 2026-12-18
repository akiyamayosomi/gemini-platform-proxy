package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// adminGetLiveOverview 直接从内存快照返回实时运行概览，不查询 SQLite 统计库。
func (adm *AdminHandler) adminGetLiveOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	body := map[string]any{
		"run":        stats.RunSnapshot(),
		"public_run": stats.PublicRunSnapshot(),
	}
	if adm.viewers != nil {
		body["pvp_lobby_viewers"] = adm.viewers.count("", time.Now())
	}
	if r.URL.Query().Get("resources") == "1" {
		ps := config.PublicServiceOf(adm.cfg)
		keys, nodes, nodesEnabled, nodesDisabled := 0, 0, 0, 0
		if adm.keys != nil {
			keys = adm.keys.Count()
		}
		if adm.deps.Exit != nil {
			nodes, nodesEnabled, nodesDisabled = adm.deps.Exit.CountByState()
		}
		personalEnabled := true
		personalTotal, personalEnabledCount, personalDisabledCount := 0, 0, 0
		if adm.cfg != nil {
			personalEnabled = adm.cfg.PersonalGatewayEnabled()
			accounts := config.ExpressRaceAccounts(adm.cfg)
			personalTotal = len(accounts)
			for _, a := range accounts {
				if !a.Disabled && express.ValidProjectID(strings.TrimSpace(a.ProjectID)) && strings.TrimSpace(a.APIKey) != "" {
					personalEnabledCount++
				} else {
					personalDisabledCount++
				}
			}
		}
		body["resources"] = map[string]any{
			"version":                    adm.peer.Version(),
			"keys":                       keys,
			"nodes":                      nodes,
			"nodes_enabled":              nodesEnabled,
			"nodes_disabled":             nodesDisabled,
			"models":                     len(config.BaseModels()),
			"public_service_enabled":     ps.Enabled,
			"public_service_mode":        ps.Mode,
			"status_page_enabled":        ps.StatusPageEnabled,
			"credentials_page_enabled":   ps.CredentialsPageEnabled,
			"personal_gateway_enabled":   personalEnabled,
			"personal_accounts_total":    personalTotal,
			"personal_accounts_enabled":  personalEnabledCount,
			"personal_accounts_disabled": personalDisabledCount,
			"personal_accounts_active":   personalEnabledCount,
		}
		body["public"] = map[string]any{
			"enabled":                  ps.Enabled,
			"mode":                     ps.Mode,
			"status_page_enabled":      ps.StatusPageEnabled,
			"credentials_page_enabled": ps.CredentialsPageEnabled,
		}
	}
	if r.URL.Query().Get("monitor") == "1" {
		body["active"] = adm.mergedActiveRequests()
	}
	writeJSON(w, http.StatusOK, body)
}

func (adm *AdminHandler) mergedActiveRequests() []stats.ActiveRequest {
	if adm != nil && adm.peer != nil {
		return adm.peer.MergedActiveRequests()
	}
	return stats.ActiveRequests()
}

// adminGetMergedActiveRequests 返回本机与排干槽位合并去重后的在途请求列表。
func (adm *AdminHandler) adminGetMergedActiveRequests(w http.ResponseWriter, _ *http.Request) {
	active := adm.mergedActiveRequests()
	writeJSON(w, http.StatusOK, map[string]any{"active": active, "count": len(active)})
}

func (adm *AdminHandler) adminResetRun(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	summary, err := stats.ResetRunChecked()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("运行概况重置保存失败，统计未清空"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run": summary, "public_run": stats.PublicRunSnapshot()})
}

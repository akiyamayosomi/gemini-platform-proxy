package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/db"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/stats"
)

// adminActiveRequestView 在 stats.ActiveRequest 基础上追加项目昵称与 Discord 昵称展示字段，
// 保持原有全部 JSON 字段完全向下兼容。
type adminActiveRequestView struct {
	stats.ActiveRequest
	ProjectNickname    string `json:"project_nickname,omitempty"`
	DiscordDisplayName string `json:"discord_display_name,omitempty"`
	DiscordUsername    string `json:"discord_username,omitempty"`
}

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
		body["active"] = adm.enrichedActiveRequests(r.Context())
	}
	writeJSON(w, http.StatusOK, body)
}

func (adm *AdminHandler) mergedActiveRequests() []stats.ActiveRequest {
	if adm != nil && adm.peer != nil {
		return adm.peer.MergedActiveRequests()
	}
	return stats.ActiveRequests()
}

// enrichedActiveRequests 获取合并后的在途请求并单次批量补齐项目昵称与 Discord 展示名（零 N+1）。
// 若当前无在途请求或未注入统计存储，则直接返回内存视图而不触碰数据库。
func (adm *AdminHandler) enrichedActiveRequests(ctx context.Context) []adminActiveRequestView {
	raw := adm.mergedActiveRequests()
	out := make([]adminActiveRequestView, len(raw))
	if len(raw) == 0 {
		return out
	}
	projectIDs := make([]string, 0, len(raw)*2)
	discordIDs := make([]string, 0, len(raw))
	for i, item := range raw {
		out[i] = adminActiveRequestView{ActiveRequest: item}
		if item.UseID != "" {
			projectIDs = append(projectIDs, item.UseID)
		}
		if item.ExpressProject != "" && item.ExpressProject != item.UseID {
			projectIDs = append(projectIDs, item.ExpressProject)
		}
		if item.DiscordUserID != "" {
			discordIDs = append(discordIDs, item.DiscordUserID)
		}
	}

	nicknames, dcUsers := adm.batchLookupDisplayNames(ctx, adm.deps.Stats, projectIDs, discordIDs)
	for i := range out {
		if nick := nicknames[out[i].UseID]; nick != "" {
			out[i].ProjectNickname = nick
		} else if nick := nicknames[out[i].ExpressProject]; nick != "" {
			out[i].ProjectNickname = nick
		}
		if uid := out[i].DiscordUserID; uid != "" {
			if info, ok := dcUsers[uid]; ok {
				out[i].DiscordDisplayName = discordDisplayName(info.Username, info.GlobalName, info.GuildNick, info.DiscordUserID)
				out[i].DiscordUsername = info.Username
			}
		}
	}
	return out
}

// batchLookupDisplayNames 单次批量查询项目昵称与 Discord 展示名，供在途监控与请求历史共用（零 N+1）。
func (adm *AdminHandler) batchLookupDisplayNames(
	ctx context.Context,
	store *db.UsageStore,
	projectIDs []string,
	discordIDs []string,
) (map[string]string, map[string]db.DiscordUserDisplayInfo) {
	if store == nil || (len(projectIDs) == 0 && len(discordIDs) == 0) {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	queryCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	var (
		nicknames map[string]string
		dcUsers   map[string]db.DiscordUserDisplayInfo
	)
	if len(projectIDs) > 0 {
		if res, err := store.ProjectNicknamesByIDs(queryCtx, projectIDs); err == nil {
			nicknames = res
		}
	}
	if len(discordIDs) > 0 {
		if res, err := store.GetDiscordUsersDisplayByIDs(queryCtx, discordIDs); err == nil {
			dcUsers = res
		}
	}
	return nicknames, dcUsers
}

// adminGetMergedActiveRequests 返回本机与排干槽位合并去重后的在途请求列表（附带昵称与来源 IP）。
func (adm *AdminHandler) adminGetMergedActiveRequests(w http.ResponseWriter, r *http.Request) {
	active := adm.enrichedActiveRequests(r.Context())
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

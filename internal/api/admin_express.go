package api

import (
	"net/http"
	"strings"
	"sync"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

//nolint:gochecknoglobals // 串行化脱敏密钥的读取-修改-写回流程
var expressSettingsMu sync.Mutex

func (adm *AdminHandler) adminExpress(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "no-store")
	if path == "/express/race-accounts" {
		adm.adminExpressRaceAccounts(w, r)
		return
	}
	if path == "/express/settings" {
		switch r.Method {
		case http.MethodGet:
			settings := config.PublicExpressSettings(adm.cfg)
			settings.UpstreamHeaderMode = settings.HeaderMode()
			writeJSON(w, 200, map[string]any{
				"settings":                 settings,
				"winner_timeout_seconds":   adm.cfg.WinnerTimeoutSeconds(),
				"stream_heartbeat_seconds": adm.cfg.StreamHeartbeatSeconds(),
			})
		case http.MethodPut:
			expressSettingsMu.Lock()
			defer expressSettingsMu.Unlock()
			var body struct {
				Location           *string   `json:"location"`
				Locations          *[]string `json:"locations"`
				PrivateEnabled     *bool     `json:"private_enabled"`
				PrivatePath        *string   `json:"private_path"`
				Enabled            *bool     `json:"enabled"`
				UpstreamHeaderMode *string   `json:"upstream_header_mode"`
				Retry              *int      `json:"retry_interval_seconds"`
				Threshold          *int      `json:"switch_after_429"`
				AttemptWait        *int      `json:"attempt_wait_timeout_seconds"`
				StreamIdle         *int      `json:"stream_idle_timeout_seconds"`
				ResponseIdle       *int      `json:"response_idle_timeout_seconds"`
				ExitCooldown            *int  `json:"exit_cooldown_seconds"`
				ExitExplorationInterval *int  `json:"exit_exploration_interval"`
				ExitSuccessWindowHours  *int  `json:"exit_success_window_hours"`
				ExitRank2Threshold      *int  `json:"exit_rank2_threshold"`
				ExitRank3Threshold      *int  `json:"exit_rank3_threshold"`
				ExitAllowBorrowCooling  *bool `json:"exit_allow_borrow_cooling"`
				Winner                  *int  `json:"winner_timeout_seconds"`
				StreamHeartbeat         *int  `json:"stream_heartbeat_seconds"`
			}
			if !adm.decodeAdminBody(w, r, &body) {
				return
			}
			next := config.PublicExpressSettings(adm.cfg)
			if body.Location != nil || body.Locations != nil {
				var values []string
				if body.Locations != nil {
					values = *body.Locations
				} else {
					values = []string{*body.Location}
				}
				locations, err := config.ParseExpressLocations(values)
				if err != nil {
					writeJSON(w, 400, adminErr("location 列表格式无效，请每行填写一个地区，例如 global 或 us-central1"))
					return
				}
				next.Location, next.Locations = locations[0], locations
			}
			if body.PrivateEnabled != nil {
				next.PrivateEnabled = *body.PrivateEnabled
			}
			if body.PrivatePath != nil {
				if !config.ValidPrivateExpressPath(*body.PrivatePath) || *body.PrivatePath == strings.TrimPrefix(adminBaseFrom(r), "/") {
					writeJSON(w, 400, adminErr("私用入口路径应为 1–64 位字母、数字、下划线或连字符，且不能与已有入口相同"))
					return
				}
				next.PrivatePath = *body.PrivatePath
			}
			for _, v := range []*int{body.Retry, body.Threshold, body.AttemptWait, body.StreamIdle, body.ResponseIdle} {
				if v != nil && *v < 1 {
					writeJSON(w, 400, adminErr("重试间隔、429 阈值和各项超时必须是正整数"))
					return
				}
			}
			if body.Winner != nil && *body.Winner < 0 {
				writeJSON(w, 400, adminErr("胜出后超时不能为负数，0 表示不限"))
				return
			}
			if body.ExitCooldown != nil && *body.ExitCooldown < 0 {
				writeJSON(w, 400, adminErr("节点冷却时间不能为负数，0 表示不冷却"))
				return
			}
			if body.ExitExplorationInterval != nil && (*body.ExitExplorationInterval < 0 || *body.ExitExplorationInterval > 1000) {
				writeJSON(w, 400, adminErr("探索触发间隔必须是 0–1000 之间的整数（0 表示关闭主动探索）"))
				return
			}
			if body.ExitSuccessWindowHours != nil && (*body.ExitSuccessWindowHours < 1 || *body.ExitSuccessWindowHours > 720) {
				writeJSON(w, 400, adminErr("成功历史统计窗口必须是 1–720 之间的整数（小时）"))
				return
			}
			if body.ExitRank2Threshold != nil && (*body.ExitRank2Threshold < 1 || *body.ExitRank2Threshold > 1000) {
				writeJSON(w, 400, adminErr("中级节点晋升门槛必须是 1–1000 之间的整数"))
				return
			}
			if body.ExitRank3Threshold != nil && (*body.ExitRank3Threshold < 1 || *body.ExitRank3Threshold > 10000) {
				writeJSON(w, 400, adminErr("高级节点晋升门槛必须是 1–10000 之间的整数"))
				return
			}
			if body.ExitRank2Threshold != nil || body.ExitRank3Threshold != nil {
				effRank2, effRank3 := next.ExitRankThresholds()
				if body.ExitRank2Threshold != nil {
					effRank2 = *body.ExitRank2Threshold
				}
				if body.ExitRank3Threshold != nil {
					effRank3 = *body.ExitRank3Threshold
				}
				if effRank3 < effRank2 {
					writeJSON(w, 400, adminErr("高级节点晋升门槛必须大于或等于中级节点晋升门槛"))
					return
				}
			}
			if body.StreamHeartbeat != nil && *body.StreamHeartbeat < 0 {
				writeJSON(w, 400, adminErr("流式保活心跳秒数不能为负数，0 表示关闭"))
				return
			}
			if body.Enabled != nil {
				next.Enabled = *body.Enabled
			}
			if body.UpstreamHeaderMode != nil {
				if !config.ValidExpressHeaderMode(*body.UpstreamHeaderMode) {
					writeJSON(w, 400, adminErr("无效的 Express 出站请求头模式"))
					return
				}
				next.UpstreamHeaderMode = *body.UpstreamHeaderMode
			}
			if body.Retry != nil {
				next.RetryIntervalSeconds = *body.Retry
			}
			if body.Threshold != nil {
				next.SwitchAfter429 = *body.Threshold
			}
			if body.StreamIdle != nil {
				next.StreamIdleTimeoutSeconds = *body.StreamIdle
			}
			if body.AttemptWait != nil {
				next.AttemptWaitTimeoutSeconds = *body.AttemptWait
			}
			if body.ResponseIdle != nil {
				next.ResponseIdleTimeoutSeconds = *body.ResponseIdle
			}
			if body.ExitCooldown != nil {
				next.ExitCooldownSeconds = config.IntPtr(*body.ExitCooldown)
			}
			if body.ExitExplorationInterval != nil {
				next.ExitExplorationInterval = config.IntPtr(*body.ExitExplorationInterval)
			}
			if body.ExitSuccessWindowHours != nil {
				next.ExitSuccessWindowHours = config.IntPtr(*body.ExitSuccessWindowHours)
			}
			if body.ExitRank2Threshold != nil {
				next.ExitRank2Threshold = config.IntPtr(*body.ExitRank2Threshold)
			}
			if body.ExitRank3Threshold != nil {
				next.ExitRank3Threshold = config.IntPtr(*body.ExitRank3Threshold)
			}
			if body.ExitAllowBorrowCooling != nil {
				next.ExitAllowBorrowCooling = config.BoolPtr(*body.ExitAllowBorrowCooling)
			}
			updates := map[string]any{"express": next}
			if body.Winner != nil {
				updates["winner_timeout_seconds"] = *body.Winner
			}
			if body.StreamHeartbeat != nil {
				updates["stream_heartbeat_seconds"] = *body.StreamHeartbeat
			}
			if err := config.WriteSettings(updates); err != nil {
				writeJSON(w, 500, adminErr("Express 设置保存失败"))
				return
			}
			ApplyRuntimeHotSettings(adm.cfg)
			if adm.onSettingsSaved != nil {
				adm.onSettingsSaved()
			}
			writeJSON(w, 200, map[string]bool{"ok": true})
		default:
			adm.adminMethodNotAllowed(w)
		}
		return
	}
	if path == "/express/status" {
		if r.Method != http.MethodGet {
			adm.adminMethodNotAllowed(w)
			return
		}
		mergedProjects := make([]map[string]any, 0)
		if adm.deps.Public != nil {
			mergedProjects = append(mergedProjects, adm.deps.Public.Projects()...)
		}
		if adm.deps.PublicDirect != nil && adm.deps.PublicDirect != adm.deps.Public {
			mergedProjects = append(mergedProjects, adm.deps.PublicDirect.Projects()...)
		}
		writeJSON(w, 200, map[string]any{
			"enabled":     adm.cfg.ExpressSettings().Enabled,
			"public_mode": config.PublicServiceOf(adm.cfg).Mode,
			"projects":    mergedProjects,
		})
		return
	}
	writeJSON(w, 404, adminErr("接口不存在"))
}

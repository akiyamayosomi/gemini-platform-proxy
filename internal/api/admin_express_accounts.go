package api

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func maskGoogleKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	dots := strings.Repeat("•", 20)
	runes := []rune(key)
	switch {
	case len(runes) >= 12:
		return string(runes[:6]) + dots + string(runes[len(runes)-4:])
	case len(runes) >= 6:
		return string(runes[:2]) + dots + string(runes[len(runes)-2:])
	default:
		return dots
	}
}

func legacyMaskGoogleKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "····"
	}
	return key[:4] + "····" + key[len(key)-4:]
}

func isUnchangedMaskedGoogleKey(submitted, existing string) bool {
	if existing == "" {
		return false
	}
	return submitted == "" || submitted == maskGoogleKey(existing) || submitted == legacyMaskGoogleKey(existing)
}

func looksLikeMisplacedKeyInProjectID(projectID string) bool {
	lower := strings.ToLower(strings.TrimSpace(projectID))
	return strings.HasPrefix(lower, "aiza") ||
		strings.HasPrefix(lower, "aq.") ||
		strings.HasPrefix(lower, "vxe1.") ||
		strings.HasPrefix(lower, "vx1.") ||
		strings.HasPrefix(lower, "vpriv1.") ||
		strings.HasPrefix(lower, "vpub1.") ||
		strings.HasPrefix(lower, "sk-")
}

func (adm *AdminHandler) adminExpressRaceAccounts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		race := adm.cfg.ExpressRaceSettings()
		rows := []map[string]any{}
		for _, a := range config.ExpressRaceAccounts(adm.cfg) {
			rows = append(rows, map[string]any{
				"id":                 a.ID,
				"name":               a.Name,
				"project_id":         a.ProjectID,
				"has_key":            a.APIKey != "",
				"api_key_configured": a.APIKey != "",
				"key_masked":         maskGoogleKey(a.APIKey),
				"disabled":           a.Disabled,
			})
		}
		writeJSON(w, 200, map[string]any{
			"mode":     race.Mode,
			"accounts": rows,
		})
	case http.MethodPut:
		expressSettingsMu.Lock()
		defer expressSettingsMu.Unlock()
		var body struct {
			Mode     *string                      `json:"mode"`
			Accounts *[]config.ExpressRaceAccount `json:"accounts"`
		}
		if !adm.decodeAdminBody(w, r, &body) {
			return
		}
		if body.Mode == nil && body.Accounts == nil {
			writeJSON(w, 400, adminErr("缺少要更新的项目池配置字段"))
			return
		}
		updates := map[string]any{}
		curMode := "direct"
		if adm.cfg != nil {
			curMode = adm.cfg.ExpressRaceSettings().Mode
		}
		if body.Mode != nil {
			mode := strings.ToLower(strings.TrimSpace(*body.Mode))
			if mode == "" {
				mode = curMode
			} else if mode != "direct" && mode != "proxy" {
				writeJSON(w, 400, adminErr("个人服务出站网络方式须为 direct 或 proxy"))
				return
			}
			updates["express_race_mode"] = mode
		} else {
			updates["express_race_mode"] = curMode
		}

		effectiveAccounts := config.ExpressRaceAccounts(adm.cfg)
		if body.Accounts != nil {
			existingByID := make(map[string]config.ExpressRaceAccount, len(effectiveAccounts))
			projectCount := make(map[string]int, len(effectiveAccounts))
			existingByProject := make(map[string]config.ExpressRaceAccount, len(effectiveAccounts))
			for _, a := range effectiveAccounts {
				existingByID[a.ID] = a
				if a.ProjectID != "" {
					projectCount[a.ProjectID]++
					existingByProject[a.ProjectID] = a
				}
			}
			next := make([]config.ExpressRaceAccount, 0, len(*body.Accounts))
			seen := map[string]bool{}
			usedProjectInherit := map[string]bool{}
			for i, a := range *body.Accounts {
				a.ID = strings.TrimSpace(a.ID)
				a.Name = strings.TrimSpace(a.Name)
				a.ProjectID = strings.TrimSpace(a.ProjectID)
				a.APIKey = strings.TrimSpace(a.APIKey)
				if looksLikeMisplacedKeyInProjectID(a.ProjectID) {
					writeJSON(w, 400, adminErr(fmt.Sprintf("第 %d 组的项目 ID 疑似填写了 API 密钥，请填写 Google Cloud Project ID", i+1)))
					return
				}
				if a.ID == "" {
					if projectCount[a.ProjectID] == 1 && !usedProjectInherit[a.ProjectID] {
						if prev, ok := existingByProject[a.ProjectID]; ok && isUnchangedMaskedGoogleKey(a.APIKey, prev.APIKey) {
							a.APIKey = prev.APIKey
							usedProjectInherit[a.ProjectID] = true
						}
					}
					var token [12]byte
					if _, err := rand.Read(token[:]); err != nil {
						writeJSON(w, 500, adminErr("生成项目组编号失败"))
						return
					}
					a.ID = hex.EncodeToString(token[:])
				} else {
					old, ok := existingByID[a.ID]
					if !ok || seen[a.ID] {
						writeJSON(w, 400, adminErr("项目组编号无效或重复，请刷新后重试"))
						return
					}
					if isUnchangedMaskedGoogleKey(a.APIKey, old.APIKey) {
						a.APIKey = old.APIKey
					}
				}
				if a.Name == "" {
					a.Name = fmt.Sprintf("项目组 %d", i+1)
				}
				if a.APIKey != "" && (strings.ContainsRune(a.APIKey, '•') || strings.ContainsRune(a.APIKey, '·') || strings.IndexFunc(a.APIKey, func(r rune) bool { return r < '!' || r > '~' }) >= 0) {
					writeJSON(w, 400, adminErr(fmt.Sprintf("第 %d 组 Google Key 包含脱敏掩码或非法字符，请清空后重新填写完整密钥", i+1)))
					return
				}
				if !express.ValidProjectID(a.ProjectID) || containsControlChars(a.APIKey) || (!a.Disabled && a.APIKey == "") {
					writeJSON(w, 400, adminErr(fmt.Sprintf("第 %d 组需要有效的项目 ID 和 Google Key；已保存的 Key 留空则保留", i+1)))
					return
				}
				seen[a.ID] = true
				next = append(next, a)
			}
			updates["express_race_accounts"] = next
		}
		if err := config.WriteSettings(updates); err != nil {
			writeJSON(w, 500, adminErr("项目池配置保存失败"))
			return
		}
		if adm.onSettingsSaved != nil {
			adm.onSettingsSaved()
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	default:
		adm.adminMethodNotAllowed(w)
	}
}

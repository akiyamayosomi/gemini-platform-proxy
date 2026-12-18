package api

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
)

func (adm *AdminHandler) adminGetKeys(w http.ResponseWriter, _ *http.Request) {
	entries, err := adm.keys.List()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("读取密钥列表失败"))
		return
	}
	out := make([]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, map[string]any{
			"name":        e.Name,
			"key_masked":  maskKey(e.Key),
			"description": e.Description,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

func (adm *AdminHandler) adminAddKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Key         string `json:"key"`
		Description string `json:"description"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	if containsControlChars(body.Name) || containsControlChars(body.Key) || containsControlChars(body.Description) {
		writeJSON(w, http.StatusBadRequest, adminErr("名称、密钥或描述不能包含换行或控制字符"))
		return
	}
	name := strings.TrimSpace(body.Name)
	key := strings.TrimSpace(body.Key)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, adminErr("密钥名称不能为空"))
		return
	}
	if strings.Contains(name, ":") {
		writeJSON(w, http.StatusBadRequest, adminErr("密钥名称不能包含冒号"))
		return
	}
	if key == "" {
		key = generateAPIKey()
	} else if !validManagedServiceKey(key) {
		writeJSON(w, http.StatusBadRequest, adminErr("密钥应以 sk- 开头，或为 16 至 128 位字母、数字、下划线和短横线"))
		return
	}
	if err := adm.keys.Add(name, key, body.Description); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存密钥失败"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": key})
}

func (adm *AdminHandler) adminDeleteKey(w http.ResponseWriter, r *http.Request, rawName string) {
	if r.Method != http.MethodDelete {
		adm.adminMethodNotAllowed(w)
		return
	}
	name := rawName
	if dec, err := url.PathUnescape(rawName); err == nil {
		name = dec
	}
	ok, err := adm.keys.Delete(name)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("删除密钥失败"))
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, adminErr("未找到该密钥"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (adm *AdminHandler) adminGetModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"models":           config.BaseModels(),
		"alias_map":        config.AliasMap(),
		"specs":            config.CustomModelSpecs(),
		"builtin_specs":    config.BuiltinModelSpecs(),
		"effective_specs":  config.EffectiveModelSpecs(),
		"presets":          config.ModelSpecPresets(),
		"variant_switches": config.CurrentVariantSwitches(),
	})
}

func (adm *AdminHandler) adminPutModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Models          []string                     `json:"models"`
		AliasMap        map[string]string            `json:"alias_map"`
		Specs           *map[string]config.ModelSpec `json:"specs,omitempty"`
		VariantSwitches *config.VariantSwitches      `json:"variant_switches,omitempty"`
	}
	if !adm.decodeAdminBody(w, r, &body) {
		return
	}
	cleaned := make([]string, 0, len(body.Models))
	modelSet := make(map[string]bool, len(body.Models))
	for _, m := range body.Models {
		if m = strings.TrimSpace(m); m != "" {
			cleaned = append(cleaned, m)
			modelSet[m] = true
		}
	}
	if len(cleaned) == 0 {
		writeJSON(w, http.StatusBadRequest, adminErr("模型列表不能为空"))
		return
	}

	aliasKeys := make([]string, 0, len(body.AliasMap))
	for k := range body.AliasMap {
		aliasKeys = append(aliasKeys, k)
	}
	slices.Sort(aliasKeys)

	alias := map[string]string{}
	targetOwners := map[string]string{}
	for _, rawKey := range aliasKeys {
		rawVal := body.AliasMap[rawKey]
		if rawKey == "" && strings.TrimSpace(rawVal) == "" {
			continue
		}
		if strings.IndexFunc(rawKey, unicode.IsSpace) >= 0 {
			writeJSON(w, http.StatusBadRequest, adminErr("模型别名不能包含空格或空白字符"))
			return
		}
		target := strings.TrimSpace(rawVal)
		if rawKey == "" || target == "" {
			continue
		}
		if modelSet[rawKey] {
			writeJSON(w, http.StatusBadRequest, adminErr(fmt.Sprintf("模型别名 %q 不能与已有模型真实 ID 重名", rawKey)))
			return
		}
		if prevAlias, exists := targetOwners[target]; exists && prevAlias != rawKey {
			writeJSON(w, http.StatusBadRequest, adminErr("每个模型最多只能设置一个唯一别名"))
			return
		}
		targetOwners[target] = rawKey
		alias[rawKey] = target
	}

	if body.Specs == nil {
		if err := config.WriteModelsFull(cleaned, alias, nil, body.VariantSwitches); err != nil {
			writeJSON(w, http.StatusInternalServerError, adminErr("保存模型配置失败"))
			return
		}
		if adm.onSettingsSaved != nil {
			adm.onSettingsSaved()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	rawSpecs := *body.Specs
	keys := make([]string, 0, len(rawSpecs))
	for k := range rawSpecs {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	validatedSpecs := make(map[string]config.ModelSpec, len(rawSpecs))
	for _, rawKey := range keys {
		normKey := config.NormalizeModelSpecKey(rawKey)
		if normKey == "" {
			writeJSON(w, http.StatusBadRequest, adminErr("模型规格名称不能为空"))
			return
		}
		if _, dup := validatedSpecs[normKey]; dup {
			writeJSON(w, http.StatusBadRequest, adminErr(fmt.Sprintf("模型规格名称 %q 重复", normKey)))
			return
		}
		normSpec, err := config.ValidateAndNormalizeModelSpec(rawSpecs[rawKey])
		if err != nil {
			writeJSON(w, http.StatusBadRequest, adminErr(fmt.Sprintf("模型 %q 规格无效: %v", normKey, err)))
			return
		}
		validatedSpecs[normKey] = normSpec
	}

	if err := config.WriteModelsFull(cleaned, alias, validatedSpecs, body.VariantSwitches); err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("保存模型配置失败"))
		return
	}
	if adm.onSettingsSaved != nil {
		adm.onSettingsSaved()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

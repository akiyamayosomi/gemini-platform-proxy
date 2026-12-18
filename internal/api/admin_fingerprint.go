package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/akiyamayosomi/gemini-platform-proxy/internal/engine/express"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/config"
	"github.com/akiyamayosomi/gemini-platform-proxy/internal/infra/fingerprint"
)

// fingerprintHeadersView 将指纹头信息转换为展示用字典。
func fingerprintHeadersView(b fingerprint.Bundle) map[string]string {
	return map[string]string{
		"user_agent":                  b.UA,
		"sec_ch_ua":                   b.SecCHUA,
		"sec_ch_ua_full_version":      b.SecCHUAFullVersion,
		"sec_ch_ua_full_version_list": b.SecCHUAFullVersionList,
		"sec_ch_ua_platform":          b.SecCHUAPlatform,
		"sec_ch_ua_platform_version":  b.SecCHUAPlatformVersion,
		"sec_ch_ua_arch":              b.SecCHUAArch,
		"sec_ch_ua_bitness":           b.SecCHUABitness,
		"sec_ch_ua_mobile":            b.SecCHUAMobile,
		"sec_ch_ua_model":             b.SecCHUAModel,
		"sec_ch_ua_wow64":             b.SecCHUAWow64,
		"sec_ch_ua_form_factors":      b.SecCHUAFormFactors,
		"accept_language":             b.AcceptLanguage,
		"locale":                      b.Locale,
		"timezone":                    b.Timezone,
	}
}

// adminGetFingerprint 返回浏览器指纹页所需数据。
func (adm *AdminHandler) adminGetFingerprint(w http.ResponseWriter, _ *http.Request) {
	presets := fingerprint.Presets()
	presetViews := make([]map[string]any, 0, len(presets))
	for i := range presets {
		p := presets[i]
		presetViews = append(presetViews, map[string]any{
			"name":     p.Name,
			"verified": p.Verified,
			"tls_pool": p.TLSPool,
			"headers":  fingerprintHeadersView(p),
		})
	}

	policy := fingerprint.TLSPolicy{
		Mode:   adm.cfg.BrowserFingerprintTLSMode(),
		Single: adm.cfg.BrowserFingerprintTLSProfile(),
		Min:    adm.cfg.BrowserFingerprintTLSMin(),
		Max:    adm.cfg.BrowserFingerprintTLSMax(),
		Pool:   adm.cfg.BrowserFingerprintTLSPool(),
	}
	presetTLS := fingerprint.DefaultTLSProfile
	if fingerprint.IsPreset(adm.cfg.BrowserFingerprintPreset()) {
		presetTLS = fingerprint.PresetByName(adm.cfg.BrowserFingerprintPreset()).TLSPool[0]
	}
	resolvedPool := fingerprint.ResolveTLSPool(policy, presetTLS)

	effective := map[string]any{"active": false, "source": "legacy"}
	if b := fingerprint.Active(); b != nil {
		source := "preset"
		if b.Name == "custom" {
			source = "custom"
		}
		effective = map[string]any{
			"active":   true,
			"source":   source,
			"name":     b.Name,
			"tls_pool": b.TLSPool,
			"ua":       b.UA,
			"verified": b.Verified,
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": adm.cfg.BrowserFingerprintEnabled() || adm.cfg.ExpressSettings().HeaderMode() == config.ExpressHeadersBrowser,
		"mode":    adm.cfg.BrowserFingerprintMode(),
		"preset":  adm.cfg.BrowserFingerprintPreset(),
		"custom":  adm.cfg.BrowserFingerprintCustom(),
		"tls": map[string]any{
			"mode":          policy.Mode,
			"profile":       policy.Single,
			"min":           policy.Min,
			"max":           policy.Max,
			"pool":          policy.Pool,
			"resolved_pool": resolvedPool,
		},
		"locale":       adm.cfg.BrowserFingerprintLocale(),
		"locales":      fingerprint.LocalePresetNames(),
		"tls_profiles": fingerprint.TLSProfileNames(),
		"presets":      presetViews,
		"effective":    effective,
	})
}

// adminVerifyFingerprint 在本机启动临时 TLS + HTTP/2 测试服务，发起握手并返回 TLS 参数与实际出站请求头。
func (adm *AdminHandler) adminVerifyFingerprint(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	settings := adm.cfg.ExpressSettings()
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			var body struct {
				UpstreamHeaderMode string `json:"upstream_header_mode"`
				Mode               string `json:"mode"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				writeJSON(w, http.StatusBadRequest, adminErr("请求 JSON 格式错误"))
				return
			}
			override := strings.TrimSpace(body.UpstreamHeaderMode)
			if override == "" {
				override = strings.TrimSpace(body.Mode)
			}
			if override != "" {
				if !config.ValidExpressHeaderMode(override) {
					writeJSON(w, http.StatusBadRequest, adminErr("无效的 Express 出站请求头模式"))
					return
				}
				settings.UpstreamHeaderMode = override
			}
		}
	}

	// 确保当前进程指纹状态与最新配置一致
	if settings.HeaderMode() == config.ExpressHeadersBrowser && fingerprint.Active() == nil {
		sel := FingerprintSelection(adm.cfg)
		sel.Enabled = true
		_, _ = fingerprint.Apply(sel)
	}

	report, err := express.VerifyLoopbackHandshake(r.Context(), settings)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, adminErr("本地指纹握手自检失败: "+err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// FingerprintSelection 从当前配置组装浏览器指纹选项；出站请求头模式为 browser 时自动启用。
func FingerprintSelection(cfg config.ConfigProvider) fingerprint.Selection {
	enabled := cfg.BrowserFingerprintEnabled() || cfg.ExpressSettings().HeaderMode() == config.ExpressHeadersBrowser
	return fingerprint.Selection{
		Enabled: enabled,
		Mode:    cfg.BrowserFingerprintMode(),
		Preset:  cfg.BrowserFingerprintPreset(),
		Custom:  cfg.BrowserFingerprintCustom(),
		Locale:  cfg.BrowserFingerprintLocale(),
		TLS: fingerprint.TLSPolicy{
			Mode:   cfg.BrowserFingerprintTLSMode(),
			Single: cfg.BrowserFingerprintTLSProfile(),
			Min:    cfg.BrowserFingerprintTLSMin(),
			Max:    cfg.BrowserFingerprintTLSMax(),
			Pool:   cfg.BrowserFingerprintTLSPool(),
		},
	}
}

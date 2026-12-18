// Package fingerprint 管理上游请求的浏览器指纹配置：TLS ClientHello 由 TLSPolicy 决定，HTTP 请求头由 Bundle 决定。
package fingerprint

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/bogdanfinn/tls-client/profiles"
)

// 请求头（Bundle）来源模式：预设（只读）或手动导入包（可编辑）。
const (
	ModePreset = "preset"
	ModeCustom = "custom"
)

// TLS 策略模式：TLS 与请求头解耦，各自独立选择。
const (
	// TLSModeFollow 跟随所选预设的 TLS（默认，等价于"预设成套切换"）。
	TLSModeFollow = "follow"
	// TLSModeLegacy 使用 Chrome 144/146 随机池，与请求头选择无关。
	TLSModeLegacy = "legacy"
	// TLSModeSingle 单值：固定用 TLSProfile 指定的一个 profile。
	TLSModeSingle = "single"
	// TLSModeRange 版本区间：取 [Min, Max] 内所有可用 profile 成随机池。
	TLSModeRange = "range"
	// TLSModeList 显式列表：Pool 中列出的 profile 成随机池。
	TLSModeList = "list"
)

const (
	// DefaultPreset 是预设模式的默认预设（2026 现代 Chrome 158 基线）。
	DefaultPreset = "chrome_158"
	// DefaultTLSProfile 是默认现代 TLS 1.3 PSK/GREASE 客户端指纹。
	DefaultTLSProfile = "chrome_154_psk"
	// DefaultTLSMode 默认 TLS 策略：跟随预设，行为与"预设成套切换"一致。
	DefaultTLSMode = TLSModeFollow
	// DefaultLocale 默认地区语言预设。
	DefaultLocale = "zh-CN"
)

// maxCustomJSONBytes 限制手动导入包体积，防御性上限（实际头集远小于此）。
const maxCustomJSONBytes = 16 << 10

// legacyTLSPool 是 TLSModeLegacy 模式使用的 TLS profile 列表。
var legacyTLSPool = []string{"chrome_144", "chrome_146"}

// TLSPolicy 决定 TLS ClientHello 的选择方式，与请求头来源完全独立。
type TLSPolicy struct {
	Mode   string   // follow|legacy|single|range|list
	Single string   // single 模式的 profile 名
	Min    int      // range 下界（含）
	Max    int      // range 上界（含）
	Pool   []string // list 模式的 profile 名
}

// Bundle 是一个完整的浏览器指纹包（请求头侧）。字段值均为上线后逐字节原样
// 发送的 wire 值（sec-ch-ua 系列本身含双引号）。
type Bundle struct {
	Name string // 标识：预设名或 "custom"

	// 版本类：与浏览器主版本强绑定，切换时须整体切换。
	UA                     string
	SecCHUA                string
	SecCHUAFullVersion     string
	SecCHUAFullVersionList string

	// 平台描述类：与浏览器主版本无关，但与 SecCHUAPlatform 必须自洽
	// （改 platform 不改 arch/bitness 会自相矛盾）。
	SecCHUAPlatform        string
	SecCHUAPlatformVersion string
	SecCHUAArch            string
	SecCHUABitness         string
	SecCHUAMobile          string
	SecCHUAModel           string
	SecCHUAWow64           string
	SecCHUAFormFactors     string

	// 地区语言类：Accept-Language / Locale / Timezone 同源配置。
	AcceptLanguage string
	Locale         string
	Timezone       string

	// TLSPool 是本包生效时的 TLS 随机池；空表示由调用方按 follow 语义处理。
	TLSPool  []string
	Verified bool // 头集是否为完整自洽的现代 Chrome 校准基线
}

// tlsClientProfiles 是允许被 TLS 策略引用的 tls-client profile 清单（v1.18.1）。
//
//nolint:gochecknoglobals // Constant-like profile registry
var tlsClientProfiles = map[string]profiles.ClientProfile{
	"chrome_144":     profiles.Chrome_144,
	"chrome_146":     profiles.Chrome_146,
	"chrome_150":     profiles.Chrome_150,
	"chrome_152":     profiles.Chrome_152,
	"chrome_152_psk": profiles.Chrome_152_PSK,
	"chrome_154":     profiles.Chrome_154,
	"chrome_154_psk": profiles.Chrome_154_PSK,
}

// TLSProfileNames 返回允许的 tls-client profile 名（按版本号升序），供校验提示与 UI。
func TLSProfileNames() []string {
	return []string{"chrome_144", "chrome_146", "chrome_150", "chrome_152", "chrome_152_psk", "chrome_154", "chrome_154_psk"}
}

// IsTLSProfile 报告 name 是否为允许的 tls-client profile。
func IsTLSProfile(name string) bool { _, ok := tlsClientProfiles[name]; return ok }

// ProfileByName 返回指定名称的 tls-client ClientProfile；未命中时回退 DefaultTLSProfile。
func ProfileByName(name string) profiles.ClientProfile {
	if p, ok := tlsClientProfiles[name]; ok {
		return p
	}
	return tlsClientProfiles[DefaultTLSProfile]
}

// versionOf 从 profile 名提取主版本号（chrome_152_psk → 152），非数字时返回 false。
func versionOf(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, "chrome_")
	if !ok {
		return 0, false
	}
	rest, _ = strings.CutSuffix(rest, "_psk")
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0, false
	}
	return n, true
}

// ResolveTLSPool 把 TLS 策略解析为实际随机池（已过滤非法项、去重、按版本升序）。
// presetTLS 是所选预设自带的 TLS profile，供 follow 模式使用。
// 任何模式下解析结果为空都回退为 [presetTLS]（若 presetTLS 非法再回退 [DefaultTLSProfile]）。
func ResolveTLSPool(p TLSPolicy, presetTLS string) []string {
	switch p.Mode {
	case TLSModeLegacy:
		return append([]string(nil), legacyTLSPool...)
	case TLSModeSingle:
		if IsTLSProfile(p.Single) {
			return []string{p.Single}
		}
	case TLSModeRange:
		minV, maxV := p.Min, p.Max
		if minV > maxV {
			minV, maxV = maxV, minV
		}
		pool := make([]string, 0, len(tlsClientProfiles))
		for _, name := range TLSProfileNames() {
			v, ok := versionOf(name)
			if ok && v >= minV && v <= maxV {
				pool = append(pool, name)
			}
		}
		if len(pool) > 0 {
			return pool
		}
	case TLSModeList:
		seen := make(map[string]bool, len(p.Pool))
		pool := make([]string, 0, len(p.Pool))
		for _, name := range p.Pool {
			if IsTLSProfile(name) {
				seen[name] = true
			}
		}
		for _, name := range TLSProfileNames() { // 按升序输出，便于 UI 稳定展示
			if seen[name] {
				pool = append(pool, name)
			}
		}
		if len(pool) > 0 {
			return pool
		}
	}
	// follow 模式或解析结果为空时使用预设 TLS。
	if IsTLSProfile(presetTLS) {
		return []string{presetTLS}
	}
	return []string{DefaultTLSProfile}
}

// PickName 按本包的 TLS 随机池随机返回一个合法 profile 名称；池为空时回退 DefaultTLSProfile。
func (b Bundle) PickName() string {
	pool := b.TLSPool
	if len(pool) == 0 {
		return DefaultTLSProfile
	}
	picked := pool[rand.IntN(len(pool))]
	if IsTLSProfile(picked) {
		return picked
	}
	return DefaultTLSProfile
}

// Pick 按本包的 TLS 随机池随机返回一个 ClientProfile。池为空时回退默认现代 PSK profile。
func (b Bundle) Pick() profiles.ClientProfile {
	return ProfileByName(b.PickName())
}

// LocalePreset 是地区语言预设：同源的一组值。
type LocalePreset struct {
	Name           string
	AcceptLanguage string
	Locale         string
	Timezone       string
}

//nolint:gochecknoglobals // Constant-like presets
var localePresets = []LocalePreset{
	{
		Name:           "zh-CN",
		AcceptLanguage: "zh-CN,zh;q=0.9,en;q=0.8,en-GB;q=0.7,en-US;q=0.6",
		Locale:         "zh_CN",
		Timezone:       "Asia/Hong_Kong",
	},
	{
		Name:           "en-US",
		AcceptLanguage: "en-US,en;q=0.9",
		Locale:         "en_US",
		Timezone:       "America/Los_Angeles",
	},
	{
		Name:           "ja-JP",
		AcceptLanguage: "ja,en-US;q=0.9,en;q=0.8",
		Locale:         "ja_JP",
		Timezone:       "Asia/Tokyo",
	},
}

// LocalePresetNames 返回可用地区预设名（稳定顺序）。
func LocalePresetNames() []string {
	out := make([]string, 0, len(localePresets))
	for _, p := range localePresets {
		out = append(out, p.Name)
	}
	return out
}

// IsLocale 报告 name 是否为可用地区预设。
func IsLocale(name string) bool {
	for _, p := range localePresets {
		if p.Name == name {
			return true
		}
	}
	return false
}

func localePresetByName(name string) (LocalePreset, bool) {
	for _, p := range localePresets {
		if p.Name == name {
			return p, true
		}
	}
	return LocalePreset{}, false
}

// baselineLocale 是所有预设与手动包的地区基线（zh-CN）。
var baselineLocale = localePresets[0]

func makeChromePreset(name, major, fullVersion, brandToken, brandVer, tlsProfile string, verified bool) Bundle {
	brandFull := brandVer + ".0.0.0"
	return Bundle{
		Name:                   name,
		UA:                     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + major + ".0.0.0 Safari/537.36",
		SecCHUA:                `"` + brandToken + `";v="` + brandVer + `", "Chromium";v="` + major + `", "Google Chrome";v="` + major + `"`,
		SecCHUAFullVersion:     `"` + fullVersion + `"`,
		SecCHUAFullVersionList: `"` + brandToken + `";v="` + brandFull + `", "Chromium";v="` + fullVersion + `", "Google Chrome";v="` + fullVersion + `"`,

		SecCHUAPlatform:        `"Windows"`,
		SecCHUAPlatformVersion: `"19.0.0"`,
		SecCHUAArch:            `"x86"`,
		SecCHUABitness:         `"64"`,
		SecCHUAMobile:          `?0`,
		SecCHUAModel:           `""`,
		SecCHUAWow64:           `?0`,
		SecCHUAFormFactors:     `"Desktop"`,

		AcceptLanguage: baselineLocale.AcceptLanguage,
		Locale:         baselineLocale.Locale,
		Timezone:       baselineLocale.Timezone,

		TLSPool:  []string{tlsProfile},
		Verified: verified,
	}
}

// presetChrome158 是现代 Chrome 158 默认基线，绑定 Chrome_154_PSK（TLS 1.3 PSK/GREASE）。
//
//nolint:gochecknoglobals // Constant-like preset
var presetChrome158 = makeChromePreset("chrome_158", "158", "158.0.8214.42", "Not;A=Brand", "99", "chrome_154_psk", true)

//nolint:gochecknoglobals // Constant-like presets
var presets = []Bundle{
	presetChrome158,
	makeChromePreset("chrome_156", "156", "156.0.8098.35", "Not;A=Brand", "99", "chrome_154_psk", true),
	makeChromePreset("chrome_152", "152", "152.0.7942.51", "Not;A=Brand", "8", "chrome_152_psk", true),
	makeChromePreset("chrome_150", "150", "150.0.7871.13", "Not;A=Brand", "8", "chrome_150", true),
	makeChromePreset("chrome_146", "146", "146.0.7680.66", "Not;A=Brand", "24", "chrome_146", false),
}

// Presets 按固定顺序返回全部内置预设的深拷贝。
func Presets() []Bundle {
	out := make([]Bundle, len(presets))
	for i := range presets {
		out[i] = presets[i]
		out[i].TLSPool = append([]string(nil), presets[i].TLSPool...)
	}
	return out
}

// IsPreset 报告 name 是否为内置预设名。
func IsPreset(name string) bool {
	for i := range presets {
		if presets[i].Name == name {
			return true
		}
	}
	return false
}

// PresetByName 返回指定预设的副本；未命中时返回默认预设（调用方可先用 IsPreset 判定）。
func PresetByName(name string) Bundle {
	for i := range presets {
		if presets[i].Name == name {
			cp := presets[i]
			cp.TLSPool = append([]string(nil), presets[i].TLSPool...)
			return cp
		}
	}
	cp := presets[0]
	cp.TLSPool = append([]string(nil), presets[0].TLSPool...)
	return cp
}

// customOverlayFields 是手动指纹包允许覆盖的字段名列表；未提供的字段继承默认预设。
var customOverlayFields = []string{
	"user_agent", "sec_ch_ua", "sec_ch_ua_full_version", "sec_ch_ua_full_version_list",
	"sec_ch_ua_platform", "sec_ch_ua_platform_version", "sec_ch_ua_arch", "sec_ch_ua_bitness",
	"sec_ch_ua_mobile", "sec_ch_ua_model", "sec_ch_ua_wow64", "sec_ch_ua_form_factors",
	"accept_language", "locale", "timezone",
}

const errTLSProfileUnsupported = "手动指纹包不支持 tls_profile 字段，请通过「TLS 策略」独立配置"

// ParseCustom 解析并校验手动指纹包 JSON，未知字段与 tls_profile 均返回错误。
func ParseCustom(raw string) (Bundle, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Bundle{}, errors.New("手动导入包为空")
	}
	if len(raw) > maxCustomJSONBytes {
		return Bundle{}, fmt.Errorf("手动导入包过大（%d 字节，上限 %d）", len(raw), maxCustomJSONBytes)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return Bundle{}, fmt.Errorf("JSON 解析失败: %w", err)
	}
	out := PresetByName(DefaultPreset)
	out.Name = "custom"
	out.Verified = false
	for k, v := range fields {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return Bundle{}, fmt.Errorf("字段 %s 需为字符串", k)
		}
		s = strings.TrimSpace(s)
		switch k {
		case "user_agent":
			out.UA = s
		case "sec_ch_ua":
			out.SecCHUA = s
		case "sec_ch_ua_full_version":
			out.SecCHUAFullVersion = s
		case "sec_ch_ua_full_version_list":
			out.SecCHUAFullVersionList = s
		case "sec_ch_ua_platform":
			out.SecCHUAPlatform = s
		case "sec_ch_ua_platform_version":
			out.SecCHUAPlatformVersion = s
		case "sec_ch_ua_arch":
			out.SecCHUAArch = s
		case "sec_ch_ua_bitness":
			out.SecCHUABitness = s
		case "sec_ch_ua_mobile":
			out.SecCHUAMobile = s
		case "sec_ch_ua_model":
			out.SecCHUAModel = s
		case "sec_ch_ua_wow64":
			out.SecCHUAWow64 = s
		case "sec_ch_ua_form_factors":
			out.SecCHUAFormFactors = s
		case "accept_language":
			out.AcceptLanguage = s
		case "locale":
			out.Locale = s
		case "timezone":
			out.Timezone = s
		case "recaptcha_hl", "x_browser_year":
			// 忽略未使用的扩展键。
		case "tls_profile":
			return Bundle{}, errors.New(errTLSProfileUnsupported)
		default:
			return Bundle{}, fmt.Errorf("未知字段 %q（允许: %s）", k, strings.Join(customOverlayFields, ", "))
		}
	}
	return out, nil
}

// Selection 是一次"生效计算"的输入：请求头来源与 TLS 策略相互独立。
type Selection struct {
	Enabled bool
	Mode    string    // 请求头来源：preset | custom
	Preset  string    // 预设名
	Custom  string    // 手动包 JSON
	Locale  string    // 地区语言预设（可选）
	TLS     TLSPolicy // TLS 策略（与请求头独立）
}

// active 当前生效的指纹包；nil 表示未启用显式浏览器指纹覆盖。
//
//nolint:gochecknoglobals // Process-wide active bundle singleton
var active atomic.Pointer[Bundle]

// Active 返回当前生效的指纹包；未启用时返回 nil。
func Active() *Bundle { return active.Load() }

// ActiveOrLegacy 返回当前生效包；未启用时返回默认现代基线。
func ActiveOrLegacy() Bundle {
	if b := active.Load(); b != nil {
		cp := *b
		cp.TLSPool = append([]string(nil), b.TLSPool...)
		return cp
	}
	return PresetByName(DefaultPreset)
}

// Apply 解析并发布浏览器指纹配置；未启用或手动指纹包无效时置空并返回错误。
func Apply(sel Selection) (bool, error) {
	if !sel.Enabled {
		active.Store(nil)
		return false, nil
	}
	if sel.Mode == ModeCustom {
		b, err := ParseCustom(sel.Custom)
		if err != nil {
			active.Store(nil)
			return false, err
		}
		var rawFields map[string]json.RawMessage
		_ = json.Unmarshal([]byte(sel.Custom), &rawFields)
		if lp, ok := localePresetByName(sel.Locale); ok {
			if _, hasAL := rawFields["accept_language"]; !hasAL {
				b.AcceptLanguage = lp.AcceptLanguage
			}
			if _, hasLoc := rawFields["locale"]; !hasLoc {
				b.Locale = lp.Locale
			}
			if _, hasTZ := rawFields["timezone"]; !hasTZ {
				b.Timezone = lp.Timezone
			}
		}
		b.TLSPool = ResolveTLSPool(sel.TLS, DefaultTLSProfile)
		active.Store(&b)
		return true, nil
	}
	// ModePreset 及未知值：preset 非法时回退默认预设（与 config.Load 归一口径一致）。
	name := sel.Preset
	if !IsPreset(name) {
		name = DefaultPreset
	}
	b := PresetByName(name)
	if lp, ok := localePresetByName(sel.Locale); ok {
		b.AcceptLanguage = lp.AcceptLanguage
		b.Locale = lp.Locale
		b.Timezone = lp.Timezone
	}
	// TLS 与请求头解耦：池由策略决定，follow 时取预设自带值。
	b.TLSPool = ResolveTLSPool(sel.TLS, b.TLSPool[0])
	active.Store(&b)
	return true, nil
}

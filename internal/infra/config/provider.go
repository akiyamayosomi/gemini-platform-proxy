package config

import "slices"

type ConfigProvider interface {
	BatchTestSettings() BatchTestSettings
	ExpressSettings() ExpressSettings
	ExpressRaceSettings() ExpressRaceSettings
	PublicService() EffectivePublicService
	PersonalGatewayEnabled() bool
	PersonalSendPriorityHeaders() bool
	PersonalProjectRotation() string
	PortAPI() int
	AdminPassword() string
	DebugMode() bool
	AdminAPILogEnabled() bool

	ForceMaxOutputTokens() bool
	ForceReturnThoughts() bool
	StripTrailingThoughts() bool
	NonStreamMode() string
	UnsupportedThinkingPolicy() string
	MixedToolsPolicy() string
	AntiTruncateOtherToolsPolicy() string
	InjectStreamToolArgs() bool
	ForceConvertTrailingSystem() bool
	ErrorResponseMode() string
	KeywordBlockEnabled() bool
	KeywordBlockRules() string
	KeywordBlockMode() string
	KeywordBlockMessage() string
	MaxInputTokens() int
	MaxInputChars() int
	MaxInputMode() string
	MaxInputMessage() string
	MaxDurationSeconds() int
	MaxDurationMode() string
	MaxDurationNotice() string
	TakeoverModeSettings() TakeoverModeSettings
	RequestPolicy() EffectiveRequestPolicy
	SafetySettingsMode() string
	SafetySettings() map[string]string
	ForcedToolSettings() ForcedToolSettings

	MaxRequestMB() int
	WinnerTimeoutSeconds() int
	RequestTotalTimeoutSeconds() int
	MaxSpillMB() int

	MaxConcurrent() int

	BackgroundImage() string
	FontSize() string
	FontColorType() string
	FontColor() string
	CustomBgPresets() []string
	VeilOpacity() int
	CardOpacity() int
	GlassBlur() int
	BgBrightness() int
	BgSaturate() int
	BgBlur() int
	BgZoom() int
	BgOffsetX() float64
	BgOffsetY() float64
	BgSize() string
	BgPositionX() string
	BgPosition() string
	BgFocusX() float64
	BgFocusY() float64
	MobileBgCustom() bool
	MobileBgSize() string
	MobileBgFocusX() float64
	MobileBgFocusY() float64
	MobileBgZoom() int
	MobileBgOffsetX() float64
	MobileBgOffsetY() float64
	CardRadius() int

	BaseModels() []string
	AliasMap() map[string]string
	ModelsWithVariants() []string
	FakePrefixes() []string
	AntiTruncatePrefixes() []string
	ResolveModelName(string) string

	ConfigDir() string
	ConfigPath() string

	DefaultImageSize() string
	DefaultThinkingLevel() string
	DefaultResponseModalities() string

	ForceNodeIPv6() bool
	HostIPv6Interface() string
	HostIPv6Address() string

	HistoryRetentionDays() int

	Timezone() string
	RuntimeLogRetentionDays() int

	HTTPLogEnabled() bool
	HTTPLogIncludeProbe() bool
	HTTPLogRedactSensitive() bool
	HTTPLogRetentionDays() int
	HTTPLogBodyCapKB() int
	FailureDiagnosticRetentionDays() int
	FailureDiagnosticMaxKB() int

	StreamHeartbeatSeconds() int

	HealthDisableThreshold() int

	BrowserFingerprintEnabled() bool
	BrowserFingerprintMode() string
	BrowserFingerprintPreset() string
	BrowserFingerprintCustom() string
	BrowserFingerprintTLSMode() string
	BrowserFingerprintTLSProfile() string
	BrowserFingerprintTLSMin() int
	BrowserFingerprintTLSMax() int
	BrowserFingerprintTLSPool() []string
	BrowserFingerprintLocale() string
}

type configAccessor struct {
	load func() *AppConfig
}

type dynamicConfig struct {
	configAccessor
}

func GetProvider() ConfigProvider { return dynamicConfig{configAccessor{load: LoadPtr}} }

func StaticProvider(c AppConfig) ConfigProvider {
	return configAccessor{load: func() *AppConfig { return &c }}
}

func cloneStrings(s []string) []string {
	if len(s) == 0 {
		return []string{}
	}
	return slices.Clone(s)
}

func (a configAccessor) PortAPI() int                     { return a.load().PortAPI }
func (a configAccessor) AdminPassword() string            { return a.load().AdminPassword }
func (a configAccessor) DebugMode() bool                  { return a.load().DebugMode }
func (a configAccessor) AdminAPILogEnabled() bool         { return a.load().AdminAPILogEnabled }
func (a configAccessor) ForceMaxOutputTokens() bool       { return a.load().ForceMaxOutputTokens }
func (a configAccessor) ForceReturnThoughts() bool        { return a.load().ForceReturnThoughts }
func (a configAccessor) StripTrailingThoughts() bool      { return a.load().StripTrailingThoughts }
func (a configAccessor) NonStreamMode() string {
	return NormalizeNonStreamMode(a.load().NonStreamMode)
}
func (a configAccessor) UnsupportedThinkingPolicy() string {
	return NormalizeUnsupportedThinkingPolicy(a.load().UnsupportedThinkingPolicy)
}
func (a configAccessor) MixedToolsPolicy() string {
	return NormalizeMixedToolsPolicy(a.load().MixedToolsPolicy)
}
func (a configAccessor) AntiTruncateOtherToolsPolicy() string {
	return NormalizeAntiTruncateOtherToolsPolicy(a.load().AntiTruncateOtherToolsPolicy)
}
func (a configAccessor) InjectStreamToolArgs() bool {
	return a.load().InjectStreamToolArgs
}
func (a configAccessor) ForceConvertTrailingSystem() bool {
	return a.load().ForceConvertTrailingSystem
}
func (a configAccessor) ErrorResponseMode() string {
	return NormalizeErrorResponseMode(a.load().ErrorResponseMode)
}
func (a configAccessor) KeywordBlockEnabled() bool {
	return a.load().KeywordBlockEnabled
}
func (a configAccessor) KeywordBlockRules() string {
	return NormalizeKeywordBlockRules(a.load().KeywordBlockRules)
}
func (a configAccessor) KeywordBlockMode() string {
	return NormalizeInterceptMode(a.load().KeywordBlockMode)
}
func (a configAccessor) KeywordBlockMessage() string {
	return a.load().KeywordBlockMessage
}
func (a configAccessor) MaxInputTokens() int {
	return NormalizeNonNegativeInt(a.load().MaxInputTokens)
}
func (a configAccessor) MaxInputChars() int {
	return NormalizeNonNegativeInt(a.load().MaxInputChars)
}
func (a configAccessor) MaxInputMode() string {
	return NormalizeInterceptMode(a.load().MaxInputMode)
}
func (a configAccessor) MaxInputMessage() string {
	return a.load().MaxInputMessage
}
func (a configAccessor) MaxDurationSeconds() int {
	return NormalizeMaxDurationSeconds(a.load().MaxDurationSeconds)
}
func (a configAccessor) MaxDurationMode() string {
	return NormalizeMaxDurationMode(a.load().MaxDurationMode)
}
func (a configAccessor) MaxDurationNotice() string {
	return a.load().MaxDurationNotice
}
func (a configAccessor) TakeoverModeSettings() TakeoverModeSettings {
	return NormalizeTakeoverModeSettings(a.load().TakeoverMode)
}
func (a configAccessor) RequestPolicy() EffectiveRequestPolicy {
	return RegularRequestPolicyFromAppConfig(a.load())
}
func (a configAccessor) SafetySettingsMode() string {
	return NormalizeSafetySettingsMode(a.load().SafetySettingsMode)
}
func (a configAccessor) SafetySettings() map[string]string {
	c := a.load()
	if c.SafetySettings == nil {
		return DefaultSafetySettings()
	}
	return cloneStringMap(NormalizeSafetySettingsMap(c.SafetySettings))
}
func (a configAccessor) ForcedToolSettings() ForcedToolSettings {
	return ForcedToolSettingsFromConfig(a.load())
}
func (a configAccessor) MaxRequestMB() int                { return a.load().MaxRequestMB }
func (a configAccessor) WinnerTimeoutSeconds() int        { return a.load().WinnerTimeoutSeconds }
func (a configAccessor) RequestTotalTimeoutSeconds() int  { return a.load().RequestTotalTimeoutSeconds }
func (a configAccessor) MaxSpillMB() int                  { return a.load().MaxSpillMB }
func (a configAccessor) MaxConcurrent() int               { return a.load().MaxConcurrent }
func (a configAccessor) BackgroundImage() string          { return a.load().BackgroundImage }
func (a configAccessor) FontSize() string                 { return a.load().FontSize }
func (a configAccessor) FontColorType() string            { return a.load().FontColorType }
func (a configAccessor) FontColor() string                { return a.load().FontColor }
func (a configAccessor) CustomBgPresets() []string        { return cloneStrings(a.load().CustomBgPresets) }
func (a configAccessor) VeilOpacity() int                 { return clampAppearanceInt(a.load().VeilOpacity, DefaultVeilOpacity, 0, 90) }
func (a configAccessor) CardOpacity() int                 { return clampAppearanceInt(a.load().CardOpacity, DefaultCardOpacity, 10, 95) }
func (a configAccessor) GlassBlur() int                   { return clampAppearanceInt(a.load().GlassBlur, DefaultGlassBlur, 0, 40) }
func (a configAccessor) BgBrightness() int {
	return clampAppearanceInt(a.load().BgBrightness, DefaultBgBrightness, 20, 150)
}
func (a configAccessor) BgSaturate() int {
	return clampAppearanceInt(a.load().BgSaturate, DefaultBgSaturate, 0, 180)
}
func (a configAccessor) BgBlur() int {
	return clampAppearanceInt(a.load().BgBlur, DefaultBgBlur, 0, 24)
}
func (a configAccessor) BgZoom() int {
	return clampAppearanceInt(a.load().BgZoom, DefaultBgZoom, 10, 500)
}
func (a configAccessor) BgOffsetX() float64 {
	return clampAppearanceFloat(a.load().BgOffsetX, DefaultBgOffsetX, -100, 100)
}
func (a configAccessor) BgOffsetY() float64 {
	return clampAppearanceFloat(a.load().BgOffsetY, DefaultBgOffsetY, -100, 100)
}
func (a configAccessor) BgSize() string      { return normalizeBgSize(a.load().BgSize) }
func (a configAccessor) BgPositionX() string { return normalizeBgPositionX(a.load().BgPositionX) }
func (a configAccessor) BgPosition() string  { return normalizeBgPosition(a.load().BgPosition) }
func (a configAccessor) BgFocusX() float64 {
	c := a.load()
	return clampAppearanceFloat(c.BgFocusX, BgPositionXToFocus(c.BgPositionX), 0, 100)
}
func (a configAccessor) BgFocusY() float64 {
	c := a.load()
	return clampAppearanceFloat(c.BgFocusY, BgPositionToFocus(c.BgPosition), 0, 100)
}
func (a configAccessor) MobileBgCustom() bool {
	c := a.load()
	return c.MobileBgCustom != nil && *c.MobileBgCustom
}
func (a configAccessor) MobileBgSize() string {
	return normalizeBgSize(a.load().MobileBgSize)
}
func (a configAccessor) MobileBgFocusX() float64 {
	c := a.load()
	return clampAppearanceFloat(c.MobileBgFocusX, a.BgFocusX(), 0, 100)
}
func (a configAccessor) MobileBgFocusY() float64 {
	c := a.load()
	return clampAppearanceFloat(c.MobileBgFocusY, a.BgFocusY(), 0, 100)
}
func (a configAccessor) MobileBgZoom() int {
	return clampAppearanceInt(a.load().MobileBgZoom, DefaultMobileBgZoom, 10, 500)
}
func (a configAccessor) MobileBgOffsetX() float64 {
	return clampAppearanceFloat(a.load().MobileBgOffsetX, DefaultMobileBgOffsetX, -100, 100)
}
func (a configAccessor) MobileBgOffsetY() float64 {
	return clampAppearanceFloat(a.load().MobileBgOffsetY, DefaultMobileBgOffsetY, -100, 100)
}
func (a configAccessor) CardRadius() int {
	return clampAppearanceInt(a.load().CardRadius, DefaultCardRadius, 0, 32)
}
func (a configAccessor) BaseModels() []string             { return BaseModels() }
func (a configAccessor) AliasMap() map[string]string      { return AliasMap() }
func (a configAccessor) ModelsWithVariants() []string     { return ModelsWithVariants() }
func (a configAccessor) FakePrefixes() []string           { return FakePrefixes() }
func (a configAccessor) AntiTruncatePrefixes() []string   { return AntiTruncatePrefixes() }
func (a configAccessor) ResolveModelName(s string) string { return ResolveModelName(s) }
func (a configAccessor) DefaultImageSize() string         { return a.load().DefaultImageSize }
func (a configAccessor) DefaultThinkingLevel() string     { return a.load().DefaultThinkingLevel }
func (a configAccessor) DefaultResponseModalities() string {
	return a.load().DefaultResponseModalities
}
func (a configAccessor) ForceNodeIPv6() bool            { return a.load().ForceNodeIPv6 }
func (a configAccessor) HostIPv6Interface() string      { return a.load().HostIPv6Interface }
func (a configAccessor) HostIPv6Address() string        { return a.load().HostIPv6Address }
func (a configAccessor) HistoryRetentionDays() int      { return a.load().HistoryRetentionDays }
func (a configAccessor) Timezone() string               { return NormalizeTimezone(a.load().Timezone) }
func (a configAccessor) RuntimeLogRetentionDays() int {
	return clampRuntimeLogRetentionDays(a.load().RuntimeLogRetentionDays)
}
func (a configAccessor) HTTPLogEnabled() bool      { return a.load().HTTPLogEnabled }
func (a configAccessor) HTTPLogIncludeProbe() bool { return a.load().HTTPLogIncludeProbe }
func (a configAccessor) HTTPLogRedactSensitive() bool {
	return effectiveHTTPLogRedactSensitive(a.load().HTTPLogRedactSensitive)
}
func (a configAccessor) HTTPLogRetentionDays() int { return a.load().HTTPLogRetentionDays }
func (a configAccessor) HTTPLogBodyCapKB() int     { return a.load().HTTPLogBodyCapKB }
func (a configAccessor) FailureDiagnosticRetentionDays() int {
	return clampFailureDiagnosticRetentionDays(a.load().FailureDiagnosticRetentionDays)
}
func (a configAccessor) FailureDiagnosticMaxKB() int {
	return clampFailureDiagnosticMaxKB(a.load().FailureDiagnosticMaxKB)
}
func (a configAccessor) ConfigDir() string              { return ConfigDir() }
func (a configAccessor) ConfigPath() string             { return ConfigPath() }
func (a configAccessor) StreamHeartbeatSeconds() int    { return max(0, a.load().StreamHeartbeatSeconds) }
func (a configAccessor) HealthDisableThreshold() int    { return a.load().HealthDisableThreshold }
func (a configAccessor) BrowserFingerprintEnabled() bool {
	return a.load().BrowserFingerprintEnabled
}
func (a configAccessor) BrowserFingerprintMode() string   { return a.load().BrowserFingerprintMode }
func (a configAccessor) BrowserFingerprintPreset() string { return a.load().BrowserFingerprintPreset }
func (a configAccessor) BrowserFingerprintCustom() string { return a.load().BrowserFingerprintCustom }
func (a configAccessor) BrowserFingerprintTLSMode() string {
	return a.load().BrowserFingerprintTLSMode
}
func (a configAccessor) BrowserFingerprintTLSProfile() string {
	return a.load().BrowserFingerprintTLSProfile
}
func (a configAccessor) BrowserFingerprintTLSMin() int    { return a.load().BrowserFingerprintTLSMin }
func (a configAccessor) BrowserFingerprintTLSMax() int    { return a.load().BrowserFingerprintTLSMax }
func (a configAccessor) BrowserFingerprintLocale() string { return a.load().BrowserFingerprintLocale }
func (a configAccessor) BrowserFingerprintTLSPool() []string {
	return cloneStrings(a.load().BrowserFingerprintTLSPool)
}

func (d dynamicConfig) ConfigChanges() <-chan struct{} { return ChangeSignal() }

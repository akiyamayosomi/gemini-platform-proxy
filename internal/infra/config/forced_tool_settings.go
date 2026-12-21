package config

import (
	"fmt"
	"regexp"
)

const DefaultForcedToolName = "vertex_emit_"
const ForcedToolRandomSuffixLength = 16
const ForcedToolNameMaxLength = 128
const DefaultForcedToolPrompt = "请只通过工具 {{tool_name}} 回复：把你需要对用户说的全部内容完整放进它的 content 参数，不要在工具调用之外输出任何文字。"
const DefaultForcedToolDescription = "把你要对用户说的全部内容原样、完整、逐字地放进 content 字段。" +
	"不要总结、不要省略、不要改写、不要加任何前后缀或额外说明。" +
	"content 字段的内容会直接展示给用户，调用之外不要输出任何内容。"

type ForcedToolSettings struct {
	Name          string
	RandomSuffix  bool
	Prompt        string
	PromptEnabled bool
	Description   string
}

var forcedToolNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]*$`)

func DefaultForcedToolSettings() ForcedToolSettings {
	return ForcedToolSettings{
		Name:          DefaultForcedToolName,
		RandomSuffix:  true,
		Prompt:        DefaultForcedToolPrompt,
		PromptEnabled: true,
		Description:   DefaultForcedToolDescription,
	}
}

func ForcedToolSettingsFromConfig(c *AppConfig) ForcedToolSettings {
	def := DefaultForcedToolSettings()
	if c == nil {
		return def
	}
	if c.ForcedToolName != nil {
		if trimmed := *c.ForcedToolName; trimmed != "" {
			def.Name = trimmed
		}
	}
	if c.ForcedToolRandomSuffix != nil {
		def.RandomSuffix = *c.ForcedToolRandomSuffix
	}
	if c.ForcedToolPromptEnabled != nil {
		def.PromptEnabled = *c.ForcedToolPromptEnabled
	}
	if c.ForcedToolPrompt != nil {
		def.Prompt = *c.ForcedToolPrompt
	}
	if c.ForcedToolDescription != nil {
		def.Description = *c.ForcedToolDescription
	}
	if ValidateForcedToolSettings(def) != nil {
		def.Name = DefaultForcedToolName
		def.RandomSuffix = true
	}
	return def
}

func ValidateForcedToolSettings(settings ForcedToolSettings) error {
	if !forcedToolNamePattern.MatchString(settings.Name) {
		return fmt.Errorf("工具名须以英文字母或下划线开头，且仅包含英文字母、数字、下划线、点、冒号或连字符")
	}
	length := len(settings.Name)
	if settings.RandomSuffix {
		length += ForcedToolRandomSuffixLength
	}
	if length > ForcedToolNameMaxLength {
		if settings.RandomSuffix {
			return fmt.Errorf("工具名加上 %d 位随机后缀后不能超过 %d 个字符", ForcedToolRandomSuffixLength, ForcedToolNameMaxLength)
		}
		return fmt.Errorf("工具名长度不能超过 %d 个字符", ForcedToolNameMaxLength)
	}
	return nil
}

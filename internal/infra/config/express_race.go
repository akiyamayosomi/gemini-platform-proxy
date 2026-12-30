package config

import (
	"slices"
	"strings"
)

const (
	ProjectRotationRandomStart = "random_start"
	ProjectRotationRandom      = "random"
	ProjectRotationSequential  = "sequential"
	ProjectRotationContinue    = "continue"
	DefaultProjectRotation     = ProjectRotationSequential
)

func ValidProjectRotation(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ProjectRotationRandomStart, ProjectRotationRandom, ProjectRotationSequential, ProjectRotationContinue:
		return true
	default:
		return false
	}
}

func NormalizeProjectRotation(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ProjectRotationRandomStart:
		return ProjectRotationRandomStart
	case ProjectRotationRandom:
		return ProjectRotationRandom
	case ProjectRotationSequential:
		return ProjectRotationSequential
	case ProjectRotationContinue:
		return ProjectRotationContinue
	default:
		return DefaultProjectRotation
	}
}

type ExpressRaceAccount struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id"`
	APIKey    string `json:"api_key"`
	Disabled  bool   `json:"disabled"`
}

type ExpressRaceSettings struct {
	Mode     string
	Accounts []ExpressRaceAccount
}

func expressRaceSettings(c *AppConfig) ExpressRaceSettings {
	mode := strings.TrimSpace(c.ExpressRaceMode)
	if mode != "proxy" {
		mode = "direct"
	}
	accounts := slices.Clone(c.ExpressRaceAccounts)
	for i := range accounts {
		a := &accounts[i]
		a.ID = strings.TrimSpace(a.ID)
		a.Name = strings.TrimSpace(a.Name)
		a.ProjectID = strings.TrimSpace(a.ProjectID)
		a.APIKey = strings.TrimSpace(a.APIKey)
	}
	return ExpressRaceSettings{
		Mode:     mode,
		Accounts: accounts,
	}
}

func (a configAccessor) ExpressRaceSettings() ExpressRaceSettings {
	return expressRaceSettings(a.load())
}

// ExpressRaceAccounts 返回个人项目池凭据列表。
func ExpressRaceAccounts(c ConfigProvider) []ExpressRaceAccount {
	if c == nil {
		return nil
	}
	return c.ExpressRaceSettings().Accounts
}

// ExpressRaceUpstreamSettings 返回个人网关生效的 Express 配置。
func ExpressRaceUpstreamSettings(c ConfigProvider) ExpressSettings {
	s := c.ExpressSettings()
	s.Enabled = c.PersonalGatewayEnabled()
	return s
}

// PublicExpressSettings 返回公开服务生效的 Express 配置。
func PublicExpressSettings(c ConfigProvider) ExpressSettings {
	return c.ExpressSettings()
}

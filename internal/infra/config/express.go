package config

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const DefaultExpressExitCooldownSeconds = 60
const DefaultPrivateExpressPath = "temp"

type ExpressSettings struct {
	Location                   string   `json:"location"`
	Locations                  []string `json:"locations,omitempty"`
	PrivateEnabled             bool     `json:"private_enabled"`
	PrivatePath                string   `json:"private_path"`
	Enabled                    bool     `json:"enabled"`
	UpstreamHeaderMode         string   `json:"upstream_header_mode,omitempty"`
	RetryIntervalSeconds       int      `json:"retry_interval_seconds"`
	SwitchAfter429             int      `json:"switch_after_429"`
	AttemptWaitTimeoutSeconds  int      `json:"attempt_wait_timeout_seconds"`
	StreamIdleTimeoutSeconds   int      `json:"stream_idle_timeout_seconds"`
	ResponseIdleTimeoutSeconds int      `json:"response_idle_timeout_seconds"`
	ExitCooldownSeconds        *int     `json:"exit_cooldown_seconds,omitempty"`
}

const (
	ExpressHeadersDeepSeek = "deepseek"
	ExpressHeadersBrowser  = "browser"
	ExpressHeadersForward  = "forward"
	ExpressHeadersNone     = "none"
)

func ValidExpressHeaderMode(mode string) bool {
	return mode == ExpressHeadersDeepSeek ||
		mode == ExpressHeadersBrowser ||
		mode == ExpressHeadersForward ||
		mode == ExpressHeadersNone
}

func (s ExpressSettings) HeaderMode() string {
	if ValidExpressHeaderMode(s.UpstreamHeaderMode) {
		return s.UpstreamHeaderMode
	}
	return ExpressHeadersDeepSeek
}

func (s ExpressSettings) ExitCooldownSecs() int {
	if s.ExitCooldownSeconds == nil || *s.ExitCooldownSeconds < 0 {
		return DefaultExpressExitCooldownSeconds
	}
	return *s.ExitCooldownSeconds
}

func (s ExpressSettings) ExitCooldownDuration() time.Duration {
	return Duration(s.ExitCooldownSecs(), time.Second)
}

func DefaultExpressSettings() ExpressSettings {
	return ExpressSettings{
		Location:                   "global",
		Locations:                  []string{"global"},
		PrivateEnabled:             false,
		PrivatePath:                DefaultPrivateExpressPath,
		Enabled:                    true,
		UpstreamHeaderMode:         ExpressHeadersForward,
		RetryIntervalSeconds:       3,
		SwitchAfter429:             3,
		AttemptWaitTimeoutSeconds:  600,
		StreamIdleTimeoutSeconds:   600,
		ResponseIdleTimeoutSeconds: 1200,
		ExitCooldownSeconds:        IntPtr(DefaultExpressExitCooldownSeconds),
	}
}

func NormalizeExpressSettings(s ExpressSettings) ExpressSettings {
	s.Locations = s.LocationList()
	s.Location = s.Locations[0]
	if !ValidPrivateExpressPath(s.PrivatePath) {
		s.PrivatePath = DefaultPrivateExpressPath
	}
	s.UpstreamHeaderMode = s.HeaderMode()
	if s.AttemptWaitTimeoutSeconds < 1 {
		s.AttemptWaitTimeoutSeconds = 600
	}
	if s.RetryIntervalSeconds < 1 {
		s.RetryIntervalSeconds = 3
	}
	if s.SwitchAfter429 < 1 {
		s.SwitchAfter429 = 3
	}
	if s.StreamIdleTimeoutSeconds < 1 {
		s.StreamIdleTimeoutSeconds = 600
	}
	if s.ResponseIdleTimeoutSeconds < 1 {
		s.ResponseIdleTimeoutSeconds = 1200
	}
	s.ExitCooldownSeconds = IntPtr(s.ExitCooldownSecs())
	return s
}

func (a configAccessor) ExpressSettings() ExpressSettings {
	return NormalizeExpressSettings(a.load().Express)
}

var privateExpressPath = regexp.MustCompile("^[-A-Za-z0-9_]{1,64}$")

func ValidPrivateExpressPath(path string) bool {
	if !privateExpressPath.MatchString(path) {
		return false
	}
	switch path {
	case "express", "status", "credentials", "admin", "assets":
		return false
	}
	return true
}

var expressLocation = regexp.MustCompile("^[a-z][a-z0-9-]*$")

func ValidExpressLocation(location string) bool {
	return expressLocation.MatchString(location)
}

// ParseExpressLocations 校验并去重区域列表，保持输入顺序。
func ParseExpressLocations(values []string) ([]string, error) {
	var locations []string
	seen := map[string]bool{}
	for _, value := range values {
		for _, location := range strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune(",;，；", r)
		}) {
			if !ValidExpressLocation(location) {
				return nil, fmt.Errorf("区域格式无效：%s", location)
			}
			if !seen[location] {
				seen[location] = true
				locations = append(locations, location)
			}
		}
	}
	if len(locations) == 0 {
		locations = []string{"global"}
	}
	return locations, nil
}

func (s ExpressSettings) LocationList() []string {
	values := s.Locations
	if len(values) == 0 {
		values = []string{s.Location}
	}
	locations, err := ParseExpressLocations(values)
	if err != nil {
		return []string{"global"}
	}
	return locations
}

package config

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	DefaultExpressExitCooldownSeconds     = 60
	DefaultExpressExitExplorationInterval = 5
	DefaultExpressExitSuccessWindowHours  = 168
	DefaultExpressExitRank2Threshold      = 3
	DefaultExpressExitRank3Threshold      = 10
	DefaultExpressExitAllowBorrowCooling  = true
	DefaultPrivateExpressPath             = "temp"
)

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
	ExitExplorationInterval    *int     `json:"exit_exploration_interval,omitempty"`
	ExitSuccessWindowHours     *int     `json:"exit_success_window_hours,omitempty"`
	ExitRank2Threshold         *int     `json:"exit_rank2_threshold,omitempty"`
	ExitRank3Threshold         *int     `json:"exit_rank3_threshold,omitempty"`
	ExitAllowBorrowCooling     *bool    `json:"exit_allow_borrow_cooling,omitempty"`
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

func (s ExpressSettings) ExitExplorationIntervalVal() int {
	if s.ExitExplorationInterval == nil || *s.ExitExplorationInterval < 0 {
		return DefaultExpressExitExplorationInterval
	}
	if *s.ExitExplorationInterval > 1000 {
		return 1000
	}
	return *s.ExitExplorationInterval
}

func (s ExpressSettings) ExitSuccessWindowHoursVal() int {
	if s.ExitSuccessWindowHours == nil || *s.ExitSuccessWindowHours < 1 {
		return DefaultExpressExitSuccessWindowHours
	}
	if *s.ExitSuccessWindowHours > 720 {
		return 720
	}
	return *s.ExitSuccessWindowHours
}

func (s ExpressSettings) ExitSuccessWindowDuration() time.Duration {
	return Duration(s.ExitSuccessWindowHoursVal(), time.Hour)
}

func (s ExpressSettings) ExitRankThresholds() (int, int) {
	rank2 := DefaultExpressExitRank2Threshold
	if s.ExitRank2Threshold != nil && *s.ExitRank2Threshold >= 1 {
		rank2 = *s.ExitRank2Threshold
		if rank2 > 1000 {
			rank2 = 1000
		}
	}
	rank3 := DefaultExpressExitRank3Threshold
	if s.ExitRank3Threshold != nil && *s.ExitRank3Threshold >= 1 {
		rank3 = *s.ExitRank3Threshold
		if rank3 > 10000 {
			rank3 = 10000
		}
	}
	if rank3 < rank2 {
		rank3 = rank2
	}
	return rank2, rank3
}

func (s ExpressSettings) ExitAllowBorrowCoolingVal() bool {
	return boolOr(s.ExitAllowBorrowCooling, DefaultExpressExitAllowBorrowCooling)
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
		ExitExplorationInterval:    IntPtr(DefaultExpressExitExplorationInterval),
		ExitSuccessWindowHours:     IntPtr(DefaultExpressExitSuccessWindowHours),
		ExitRank2Threshold:         IntPtr(DefaultExpressExitRank2Threshold),
		ExitRank3Threshold:         IntPtr(DefaultExpressExitRank3Threshold),
		ExitAllowBorrowCooling:     BoolPtr(DefaultExpressExitAllowBorrowCooling),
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
	rank2, rank3 := s.ExitRankThresholds()
	s.ExitCooldownSeconds = IntPtr(s.ExitCooldownSecs())
	s.ExitExplorationInterval = IntPtr(s.ExitExplorationIntervalVal())
	s.ExitSuccessWindowHours = IntPtr(s.ExitSuccessWindowHoursVal())
	s.ExitRank2Threshold = IntPtr(rank2)
	s.ExitRank3Threshold = IntPtr(rank3)
	s.ExitAllowBorrowCooling = BoolPtr(s.ExitAllowBorrowCoolingVal())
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

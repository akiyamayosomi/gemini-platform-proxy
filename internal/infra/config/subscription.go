package config

import (
	"slices"
	"strings"
	"time"
)

const DefaultSubscriptionDailyTime = "16:30"

func ValidSubscriptionDailyTime(value string) bool {
	parsed, err := time.Parse("15:04", value)
	return err == nil && parsed.Format("15:04") == value
}

func NormalizeSubscriptionDailyTimes(times []string, fallbackSingle string) []string {
	out := make([]string, 0, len(times))
	for _, raw := range times {
		trimmed := strings.TrimSpace(raw)
		if ValidSubscriptionDailyTime(trimmed) {
			out = append(out, trimmed)
		}
	}
	if len(out) > 0 {
		slices.Sort(out)
		return slices.Compact(out)
	}
	single := strings.TrimSpace(fallbackSingle)
	if ValidSubscriptionDailyTime(single) {
		return []string{single}
	}
	return []string{DefaultSubscriptionDailyTime}
}

type SubscriptionSettings struct {
	AutoRefresh     bool     `json:"auto_refresh"`
	DailyTime       string   `json:"daily_time"`
	DailyTimes      []string `json:"daily_times,omitempty"`
	EnableAndTest   bool     `json:"enable_and_test"`
	DeleteThreshold int      `json:"delete_threshold"`
	DeleteMode      string   `json:"delete_mode"`
}

func (c AppConfig) SubscriptionSettings() SubscriptionSettings {
	times := NormalizeSubscriptionDailyTimes(c.SubscriptionDailyTimes, c.SubscriptionDailyTime)
	s := SubscriptionSettings{
		AutoRefresh:     c.SubscriptionAutoRefresh,
		DailyTime:       times[0],
		DailyTimes:      times,
		EnableAndTest:   true,
		DeleteThreshold: c.ProbeDeleteThreshold,
		DeleteMode:      c.ProbeDeleteMode,
	}
	if c.SubscriptionEnableAndTest != nil {
		s.EnableAndTest = *c.SubscriptionEnableAndTest
	}
	if s.DeleteThreshold < 0 {
		s.DeleteThreshold = 0
	}
	if s.DeleteMode != "total" {
		s.DeleteMode = "consecutive"
	}
	return s
}
func (a configAccessor) SubscriptionSettings() SubscriptionSettings {
	return a.load().SubscriptionSettings()
}
func Subscription(c ConfigProvider) SubscriptionSettings {
	if p, ok := c.(interface{ SubscriptionSettings() SubscriptionSettings }); ok {
		return p.SubscriptionSettings()
	}
	return DefaultConfig().SubscriptionSettings()
}

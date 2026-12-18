package api

import "strings"

type publicThinkingKey struct{}

func parsePublicThinking(value string) string {
	level := strings.ToUpper(value)
	switch level {
	case "MINIMAL", "LOW", "MEDIUM", "HIGH", "XHIGH":
		return level
	default:
		return ""
	}
}

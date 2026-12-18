package config

import (
	"strings"
	"testing"
)

func TestDefaultForcedToolSettings(t *testing.T) {
	defaults := DefaultForcedToolSettings()
	if defaults.Name != DefaultForcedToolName || !defaults.RandomSuffix || !defaults.PromptEnabled || defaults.Prompt == "" || defaults.Description == "" {
		t.Fatalf("unexpected DefaultForcedToolSettings: %+v", defaults)
	}
}

func TestForcedToolNameProtocolValidationIncludesSuffixLength(t *testing.T) {
	for _, test := range []struct {
		name   string
		random bool
		valid  bool
	}{
		{"custom", false, true}, {"_tool.Part:final-1", true, true},
		{"", false, false}, {"1tool", false, false}, {"bad name", false, false}, {"工具名", false, false},
		{strings.Repeat("a", 112), true, true}, {strings.Repeat("a", 113), true, false},
		{strings.Repeat("a", 128), false, true}, {strings.Repeat("a", 129), false, false},
	} {
		settings := DefaultForcedToolSettings()
		settings.Name, settings.RandomSuffix = test.name, test.random
		if valid := ValidateForcedToolSettings(settings); (valid == nil) != test.valid {
			t.Fatalf("name=%q random=%t valid=%v", test.name, test.random, valid)
		}
	}
}

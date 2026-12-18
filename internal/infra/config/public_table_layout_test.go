package config

import "testing"

func TestPublicTableLayoutValidation(t *testing.T) {
	for _, bad := range []any{nil, "bad", map[string]any{"row_height": -2}, map[string]any{"overflow_mode": "unknown"}, map[string]any{"row_height": 1.2}, map[string]any{"active_widths": map[string]any{"unknown": 123}}, map[string]any{"history_widths": map[string]any{"model": 0}}} {
		if _, err := ParsePublicTableLayout(bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	v, err := ParsePublicTableLayout(map[string]any{"active_widths": map[string]any{"model": 200}, "history_widths": map[string]any{"model": 170}, "row_height": 70})
	if err != nil || v.ActiveWidths["model"] != 200 || v.HistoryWidths["model"] != 170 {
		t.Fatal(v, err)
	}
	got := PublicTableLayout(StaticProvider(AppConfig{PublicTableLayout: v}))
	if got.RowHeight != 70 || got.FontSize != 13 || got.PageWidth != 1400 {
		t.Fatal(got)
	}
}

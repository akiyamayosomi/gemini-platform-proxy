package config

import (
	"encoding/json"
	"fmt"
)

type PublicTableLayoutSettings struct {
	OverflowMode     string          `json:"overflow_mode,omitempty"`
	ShrinkLong       bool            `json:"shrink_long,omitempty"`
	ActiveWidths     map[string]int  `json:"active_widths"`
	HistoryWidths    map[string]int  `json:"history_widths"`
	ActiveEllipsis   map[string]bool `json:"active_ellipsis,omitempty"`
	HistoryEllipsis  map[string]bool `json:"history_ellipsis,omitempty"`
	ActiveSmallFont  map[string]bool `json:"active_small_font,omitempty"`
	HistorySmallFont map[string]bool `json:"history_small_font,omitempty"`
	PageWidth        int             `json:"page_width"`
	RowHeight        int             `json:"row_height"`
	HeaderHeight     int             `json:"header_height"`
	FontSize         int             `json:"font_size"`
	SmallFontSize    int             `json:"small_font_size"`
	HeaderFontSize   int             `json:"header_font_size"`
	CellPadding      int             `json:"cell_padding"`
}

func DefaultPublicTableLayout() PublicTableLayoutSettings {
	return PublicTableLayoutSettings{
		OverflowMode:   "wrap3",
		PageWidth:      1400,
		RowHeight:      0,
		HeaderHeight:   60,
		FontSize:       13,
		SmallFontSize:  11,
		HeaderFontSize: 13,
		CellPadding:    13,
		ActiveWidths: map[string]int{
			"elapsed_ms":    80,
			"express_group": 100,
			"first_ms":      80,
			"node_name":     120,
			"started_at":    100,
			"username":      100,
		},
	}
}

func (a configAccessor) PublicTableLayout() PublicTableLayoutSettings {
	return a.load().PublicTableLayout
}
func PublicTableLayout(c ConfigProvider) PublicTableLayoutSettings {
	var v PublicTableLayoutSettings
	if p, ok := c.(interface {
		PublicTableLayout() PublicTableLayoutSettings
	}); ok {
		v = p.PublicTableLayout()
	}
	if v.PageWidth <= 0 {
		v.PageWidth = 1400
	}

	if v.FontSize <= 0 {
		v.FontSize = 13
	}
	if v.SmallFontSize <= 0 {
		v.SmallFontSize = 11
	}
	if v.HeaderFontSize <= 0 {
		v.HeaderFontSize = 13
	}
	if v.CellPadding <= 0 {
		v.CellPadding = 13
	}
	return v
}
func ParsePublicTableLayout(value any) (PublicTableLayoutSettings, error) {
	var v PublicTableLayoutSettings
	b, err := json.Marshal(value)
	if err != nil {
		return v, err
	}
	if value == nil {
		return v, fmt.Errorf("表格布局配置必须为对象")
	}
	if err = json.Unmarshal(b, &v); err != nil {
		return v, fmt.Errorf("表格尺寸必须为整数")
	}
	for _, n := range []int{v.PageWidth, v.HeaderHeight, v.FontSize, v.SmallFontSize, v.HeaderFontSize, v.CellPadding} {
		if n < 0 {
			return v, fmt.Errorf("表格尺寸不能为负数")
		}
	}
	if v.RowHeight < -1 {
		return v, fmt.Errorf("表格行高无效")
	}
	switch v.OverflowMode {
	case "", "wrap3", "ellipsis3", "ellipsis1", "scroll":
	default:
		return v, fmt.Errorf("字段溢出策略无效")
	}
	for _, group := range []struct {
		widths map[string]int
		active bool
	}{{v.ActiveWidths, true}, {v.HistoryWidths, false}} {
		for id, n := range group.widths {
			if !ValidPublicField(group.active, id) || n < 1 {
				return v, fmt.Errorf("列宽设置无效：%s", id)
			}
		}
	}
	for _, group := range []struct {
		flags  map[string]bool
		active bool
	}{{v.ActiveEllipsis, true}, {v.HistoryEllipsis, false}, {v.ActiveSmallFont, true}, {v.HistorySmallFont, false}} {
		for id := range group.flags {
			if !ValidPublicField(group.active, id) {
				return v, fmt.Errorf("字段设置无效：%s", id)
			}
		}
	}
	return v, nil
}

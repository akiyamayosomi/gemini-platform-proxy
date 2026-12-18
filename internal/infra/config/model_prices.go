package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

func FloatPtr(v float64) *float64 { return &v }

// ModelPrice 定义单个模型的百万 Token 单价；指针为 nil 表示未定价，为 0 表示免费。
type ModelPrice struct {
	Model                 string   `json:"model"`
	InputPerMillion       *float64 `json:"input_per_million"`
	OutputPerMillion      *float64 `json:"output_per_million"`
	CachedInputPerMillion *float64 `json:"cached_input_per_million"`
}

func cloneModelPrices(in []ModelPrice) []ModelPrice {
	if len(in) == 0 {
		return slices.Clone(in)
	}
	out := make([]ModelPrice, len(in))
	for i, p := range in {
		out[i] = ModelPrice{
			Model:                 p.Model,
			InputPerMillion:       cloneFloat64Ptr(p.InputPerMillion),
			OutputPerMillion:      cloneFloat64Ptr(p.OutputPerMillion),
			CachedInputPerMillion: cloneFloat64Ptr(p.CachedInputPerMillion),
		}
	}
	return out
}

func DefaultModelPrices() []ModelPrice {
	return []ModelPrice{
		{
			Model:                 "gemini-4-argon",
			InputPerMillion:       FloatPtr(4),
			OutputPerMillion:      FloatPtr(20),
			CachedInputPerMillion: FloatPtr(0.2),
		},
		{
			Model:                 "gemini-4-carbon",
			InputPerMillion:       FloatPtr(4),
			OutputPerMillion:      FloatPtr(20),
			CachedInputPerMillion: FloatPtr(0.2),
		},
		{
			Model:                 "gemini-3.8-flash",
			InputPerMillion:       FloatPtr(0.75),
			OutputPerMillion:      FloatPtr(3.75),
			CachedInputPerMillion: FloatPtr(0.075),
		},
		{
			Model:                 "gemini-4-hydrogen",
			InputPerMillion:       FloatPtr(1.5),
			OutputPerMillion:      FloatPtr(7.5),
			CachedInputPerMillion: FloatPtr(0.075),
		},
		{
			Model:                 "gemini-4-neon",
			InputPerMillion:       FloatPtr(3),
			OutputPerMillion:      FloatPtr(15),
			CachedInputPerMillion: FloatPtr(0.15),
		},
	}
}

func ParseModelPrices(value any) ([]ModelPrice, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(data, []byte("null")) {
		return []ModelPrice{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var prices []ModelPrice
	if err := decoder.Decode(&prices); err != nil {
		return nil, fmt.Errorf("模型价格配置格式无效，应为数组: %w", err)
	}
	seen := make(map[string]bool)
	for i := range prices {
		p := &prices[i]
		p.Model = strings.TrimSpace(p.Model)
		if p.Model == "" || seen[p.Model] {
			return nil, fmt.Errorf("模型名不能为空且不能重复: %q", p.Model)
		}
		seen[p.Model] = true
		for _, rate := range []*float64{p.InputPerMillion, p.OutputPerMillion, p.CachedInputPerMillion} {
			if rate != nil && (*rate < 0 || math.IsInf(*rate, 0) || math.IsNaN(*rate)) {
				return nil, fmt.Errorf("模型单价必须为非负有限数值，留空表示未定价")
			}
		}
	}
	return prices, nil
}

func ModelPrices(c ConfigProvider) []ModelPrice {
	if p, ok := c.(interface{ ModelPrices() []ModelPrice }); ok {
		return p.ModelPrices()
	}
	return []ModelPrice{}
}
func (a configAccessor) ModelPrices() []ModelPrice { return cloneModelPrices(a.load().ModelPrices) }
